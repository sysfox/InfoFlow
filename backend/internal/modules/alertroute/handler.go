package alertroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/intake"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const (
	maxNameLen        = 200
	maxCooldownSec    = 86400
	maxSeverityCount  = 10
	maxNodeIDsCount   = 200
	maxCooldownMapCap = 4096
)

var validSourceTypes = map[string]bool{
	"node_alert":   true,
	"printer_fail": true,
	"compute_fail": true,
	"any":          true,
}

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

var validEntityTypes = map[string]bool{
	"node":           true,
	"printer":        true,
	"compute_job":    true,
	"compute_bundle": true,
	"page":           true,
	"alert_event":    true,
	"task_run":       true,
}

// Bounded in-memory cooldown tracker to prevent alert storms while capping memory usage.
type cooldownTracker struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

var defaultCooldowns = &cooldownTracker{
	entries: make(map[string]time.Time),
}

func (ct *cooldownTracker) inCooldown(key string, now time.Time) bool {
	ct.mu.Lock()
	defer ct.mu.Unlock()

	if exp, ok := ct.entries[key]; ok {
		if now.Before(exp) {
			return true
		}
		delete(ct.entries, key)
	}
	return false
}

func (ct *cooldownTracker) mark(key string, cooldown time.Duration, now time.Time) {
	if cooldown <= 0 {
		return
	}
	ct.mu.Lock()
	defer ct.mu.Unlock()

	if len(ct.entries) >= maxCooldownMapCap {
		for k, exp := range ct.entries {
			if !now.Before(exp) {
				delete(ct.entries, k)
			}
		}
		if len(ct.entries) >= maxCooldownMapCap {
			// Evict oldest arbitrary entry to enforce strict memory bound.
			for k := range ct.entries {
				delete(ct.entries, k)
				break
			}
		}
	}
	ct.entries[key] = now.Add(cooldown)
}

func (ct *cooldownTracker) allow(key string, cooldown time.Duration, now time.Time) bool {
	if cooldown <= 0 {
		return true
	}
	if ct.inCooldown(key, now) {
		return false
	}
	ct.mark(key, cooldown, now)
	return true
}

// Handler serves alert-to-triage routing rule endpoints.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

// NewHandler creates a new alertroute Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts alert route CRUD endpoints on the provided authenticated router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/alert-routes", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/alert-routes", h.Create)
	r.Patch("/workspaces/{wsId}/projects/{projId}/alert-routes/{routeId}", h.Update)
	r.Delete("/workspaces/{wsId}/projects/{projId}/alert-routes/{routeId}", h.Delete)
}

// AlertRoute represents a row in project_alert_routes.
type AlertRoute struct {
	ID                uuid.UUID   `json:"id"`
	WorkspaceID       uuid.UUID   `json:"workspace_id"`
	ProjectID         uuid.UUID   `json:"project_id"`
	Name              string      `json:"name"`
	SourceType        string      `json:"source_type"`
	SeverityFilter    []string    `json:"severity_filter"`
	NodeIDs           []uuid.UUID `json:"node_ids"`
	DefaultPriority   string      `json:"default_priority"`
	AutoCreateIssue   bool        `json:"auto_create_issue"`
	DefaultStateID    *uuid.UUID  `json:"default_state_id"`
	DefaultAssigneeID *uuid.UUID  `json:"default_assignee_id"`
	IsEnabled         bool        `json:"is_enabled"`
	CooldownSec       int         `json:"cooldown_sec"`
	CreatedBy         *uuid.UUID  `json:"created_by"`
	CreatedAt         time.Time   `json:"created_at"`
	UpdatedAt         time.Time   `json:"updated_at"`
}

// AlertEvent describes an operational event dispatched through RouteEvent.
type AlertEvent struct {
	WorkspaceID uuid.UUID
	SourceType  string // node_alert | printer_fail | compute_fail
	Severity    string // info | warning | critical | ""
	NodeID      *uuid.UUID
	EntityType  string // optional: node | printer | compute_job | alert_event | task_run
	EntityID    *uuid.UUID
	Title       string
	Description string
	Metadata    json.RawMessage
	ActorID     *uuid.UUID
}

// RouteResult summarizes the action taken for each matching alert route.
type RouteResult struct {
	RouteID   uuid.UUID  `json:"route_id"`
	ProjectID uuid.UUID  `json:"project_id"`
	Action    string     `json:"action"` // intake_created | issue_created | skipped_cooldown
	IntakeID  *uuid.UUID `json:"intake_id,omitempty"`
	IssueID   *uuid.UUID `json:"issue_id,omitempty"`
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		o.value = nil
		return nil
	}
	u, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

type createRequest struct {
	Name              string      `json:"name"`
	SourceType        string      `json:"source_type"`
	SeverityFilter    []string    `json:"severity_filter"`
	NodeIDs           []uuid.UUID `json:"node_ids"`
	DefaultPriority   string      `json:"default_priority"`
	AutoCreateIssue   bool        `json:"auto_create_issue"`
	DefaultStateID    *uuid.UUID  `json:"default_state_id"`
	DefaultAssigneeID *uuid.UUID  `json:"default_assignee_id"`
	IsEnabled         *bool       `json:"is_enabled"`
	CooldownSec       *int        `json:"cooldown_sec"`
}

type updateRequest struct {
	Name              *string      `json:"name"`
	SourceType        *string      `json:"source_type"`
	SeverityFilter    *[]string    `json:"severity_filter"`
	NodeIDs           *[]uuid.UUID `json:"node_ids"`
	DefaultPriority   *string      `json:"default_priority"`
	AutoCreateIssue   *bool        `json:"auto_create_issue"`
	DefaultStateID    optionalUUID `json:"default_state_id"`
	DefaultAssigneeID optionalUUID `json:"default_assignee_id"`
	IsEnabled         *bool        `json:"is_enabled"`
	CooldownSec       *int         `json:"cooldown_sec"`
}

func normalizeSeverities(in []string) ([]string, error) {
	if len(in) > maxSeverityCount {
		return nil, httpx.BadRequest("INVALID_SEVERITY_FILTER", "too many severity filter entries")
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		v := strings.ToLower(strings.TrimSpace(s))
		if v == "" {
			continue
		}
		if len(v) > 32 {
			return nil, httpx.BadRequest("INVALID_SEVERITY_FILTER", "severity value too long")
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}

func normalizeNodeIDs(in []uuid.UUID) ([]uuid.UUID, error) {
	if len(in) > maxNodeIDsCount {
		return nil, httpx.BadRequest("INVALID_NODE_IDS", "too many node_ids entries")
	}
	out := make([]uuid.UUID, 0, len(in))
	seen := make(map[uuid.UUID]struct{}, len(in))
	for _, u := range in {
		if u == uuid.Nil {
			return nil, httpx.BadRequest("INVALID_NODE_IDS", "node_ids cannot contain nil UUID")
		}
		if _, dup := seen[u]; !dup {
			seen[u] = struct{}{}
			out = append(out, u)
		}
	}
	return out, nil
}

func (h *Handler) requireProjectAccess(r *http.Request, write bool) (wsID, projID uuid.UUID, principal auth.Principal, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, err
	}
	projID, err = httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, err
	}
	principal = auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, err
	}
	if !access.CanRead {
		return uuid.Nil, uuid.Nil, principal, httpx.NotFound("project not found")
	}
	if write && !access.CanWrite {
		return uuid.Nil, uuid.Nil, principal, httpx.Forbidden("FORBIDDEN", "insufficient project permissions")
	}
	return wsID, projID, principal, nil
}

func (h *Handler) validateRefs(ctx context.Context, wsID, projID uuid.UUID, nodeIDs []uuid.UUID, stateID, assigneeID *uuid.UUID) error {
	if len(nodeIDs) > 0 {
		var count int
		if err := h.db.QueryRow(ctx, `
			SELECT COUNT(DISTINCT n.id)
			FROM nodes n
			LEFT JOIN node_workspace_bindings nwb ON nwb.node_id = n.id AND nwb.workspace_id = $1
			WHERE n.id = ANY($2) AND (n.workspace_id = $1 OR nwb.workspace_id = $1)
		`, wsID, nodeIDs).Scan(&count); err != nil {
			return err
		}
		if count != len(nodeIDs) {
			return httpx.BadRequest("INVALID_NODE_IDS", "one or more node_ids do not belong to or are not bound to this workspace")
		}
	}
	if stateID != nil {
		var exists bool
		if err := h.db.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM states WHERE id = $1 AND project_id = $2)
		`, *stateID, projID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return httpx.BadRequest("INVALID_STATE", "default_state_id does not belong to this project")
		}
	}
	if assigneeID != nil {
		var exists bool
		if err := h.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM workspace_members wm
				JOIN users u ON u.id = wm.user_id
				WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
			)
		`, wsID, *assigneeID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return httpx.BadRequest("INVALID_ASSIGNEE", "default_assignee_id is not an active member of this workspace")
		}
		pa, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, *assigneeID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusForbidden) {
				return httpx.BadRequest("INVALID_ASSIGNEE", "default_assignee_id does not have access to this project")
			}
			return err
		}
		if !pa.CanRead {
			return httpx.BadRequest("INVALID_ASSIGNEE", "default_assignee_id does not have access to this project")
		}
	}
	return nil
}

func scanAlertRoute(row pgx.Row) (AlertRoute, error) {
	var rt AlertRoute
	err := row.Scan(
		&rt.ID, &rt.WorkspaceID, &rt.ProjectID, &rt.Name, &rt.SourceType,
		&rt.SeverityFilter, &rt.NodeIDs, &rt.DefaultPriority, &rt.AutoCreateIssue,
		&rt.DefaultStateID, &rt.DefaultAssigneeID, &rt.IsEnabled, &rt.CooldownSec,
		&rt.CreatedBy, &rt.CreatedAt, &rt.UpdatedAt,
	)
	if rt.SeverityFilter == nil {
		rt.SeverityFilter = []string{}
	}
	if rt.NodeIDs == nil {
		rt.NodeIDs = []uuid.UUID{}
	}
	return rt, err
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, err := h.requireProjectAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
		       default_priority, auto_create_issue, default_state_id, default_assignee_id,
		       is_enabled, cooldown_sec, created_by, created_at, updated_at
		FROM project_alert_routes
		WHERE workspace_id = $1 AND project_id = $2
		ORDER BY created_at ASC, id ASC
	`, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]AlertRoute, 0)
	for rows.Next() {
		rt, scanErr := scanAlertRoute(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, rt)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	sourceType := strings.TrimSpace(req.SourceType)
	if !validSourceTypes[sourceType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_SOURCE_TYPE", "source_type must be one of node_alert, printer_fail, compute_fail, any"))
		return
	}
	priority := strings.TrimSpace(req.DefaultPriority)
	if priority == "" {
		priority = "high"
	}
	if !validPriorities[priority] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid default_priority"))
		return
	}
	severities, err := normalizeSeverities(req.SeverityFilter)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeIDs, err := normalizeNodeIDs(req.NodeIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	isEnabled := true
	if req.IsEnabled != nil {
		isEnabled = *req.IsEnabled
	}
	cooldownSec := 300
	if req.CooldownSec != nil {
		if *req.CooldownSec < 0 || *req.CooldownSec > maxCooldownSec {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COOLDOWN", "cooldown_sec must be between 0 and 86400"))
			return
		}
		cooldownSec = *req.CooldownSec
	}

	ctx := r.Context()
	if err := h.validateRefs(ctx, wsID, projID, nodeIDs, req.DefaultStateID, req.DefaultAssigneeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	routeID := id.New()
	rt, err := scanAlertRoute(h.db.QueryRow(ctx, `
		INSERT INTO project_alert_routes (
			id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
			default_priority, auto_create_issue, default_state_id, default_assignee_id,
			is_enabled, cooldown_sec, created_by
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14
		)
		RETURNING id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
		          default_priority, auto_create_issue, default_state_id, default_assignee_id,
		          is_enabled, cooldown_sec, created_by, created_at, updated_at
	`, routeID, wsID, projID, name, sourceType, severities, nodeIDs,
		priority, req.AutoCreateIssue, req.DefaultStateID, req.DefaultAssigneeID,
		isEnabled, cooldownSec, principal.UserID))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "alert_route.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &routeID,
	})
	httpx.WriteJSON(w, http.StatusCreated, rt)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	routeID, err := httpx.ParseUUIDParam(r, "routeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanAlertRoute(tx.QueryRow(ctx, `
		SELECT id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
		       default_priority, auto_create_issue, default_state_id, default_assignee_id,
		       is_enabled, cooldown_sec, created_by, created_at, updated_at
		FROM project_alert_routes
		WHERE id = $1 AND workspace_id = $2 AND project_id = $3
		FOR UPDATE
	`, routeID, wsID, projID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("alert route not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > maxNameLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
			return
		}
		cur.Name = name
	}
	if req.SourceType != nil {
		st := strings.TrimSpace(*req.SourceType)
		if !validSourceTypes[st] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_SOURCE_TYPE", "invalid source_type"))
			return
		}
		cur.SourceType = st
	}
	if req.SeverityFilter != nil {
		sevs, sErr := normalizeSeverities(*req.SeverityFilter)
		if sErr != nil {
			httpx.WriteError(w, sErr)
			return
		}
		cur.SeverityFilter = sevs
	}
	if req.NodeIDs != nil {
		nids, nErr := normalizeNodeIDs(*req.NodeIDs)
		if nErr != nil {
			httpx.WriteError(w, nErr)
			return
		}
		cur.NodeIDs = nids
	}
	if req.DefaultPriority != nil {
		p := strings.TrimSpace(*req.DefaultPriority)
		if !validPriorities[p] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid default_priority"))
			return
		}
		cur.DefaultPriority = p
	}
	if req.AutoCreateIssue != nil {
		cur.AutoCreateIssue = *req.AutoCreateIssue
	}
	if req.DefaultStateID.set {
		cur.DefaultStateID = req.DefaultStateID.value
	}
	if req.DefaultAssigneeID.set {
		cur.DefaultAssigneeID = req.DefaultAssigneeID.value
	}
	if req.IsEnabled != nil {
		cur.IsEnabled = *req.IsEnabled
	}
	if req.CooldownSec != nil {
		if *req.CooldownSec < 0 || *req.CooldownSec > maxCooldownSec {
			httpx.WriteError(w, httpx.BadRequest("INVALID_COOLDOWN", "cooldown_sec must be between 0 and 86400"))
			return
		}
		cur.CooldownSec = *req.CooldownSec
	}

	if err := h.validateRefs(ctx, wsID, projID, cur.NodeIDs, cur.DefaultStateID, cur.DefaultAssigneeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := scanAlertRoute(tx.QueryRow(ctx, `
		UPDATE project_alert_routes
		SET name = $1, source_type = $2, severity_filter = $3, node_ids = $4,
		    default_priority = $5, auto_create_issue = $6,
		    default_state_id = $7, default_assignee_id = $8,
		    is_enabled = $9, cooldown_sec = $10, updated_at = NOW()
		WHERE id = $11 AND workspace_id = $12 AND project_id = $13
		RETURNING id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
		          default_priority, auto_create_issue, default_state_id, default_assignee_id,
		          is_enabled, cooldown_sec, created_by, created_at, updated_at
	`, cur.Name, cur.SourceType, cur.SeverityFilter, cur.NodeIDs,
		cur.DefaultPriority, cur.AutoCreateIssue,
		cur.DefaultStateID, cur.DefaultAssigneeID,
		cur.IsEnabled, cur.CooldownSec,
		routeID, wsID, projID))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "alert_route.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &routeID,
	})
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	routeID, err := httpx.ParseUUIDParam(r, "routeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM project_alert_routes
		WHERE id = $1 AND workspace_id = $2 AND project_id = $3
	`, routeID, wsID, projID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("alert route not found"))
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "alert_route.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &routeID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": routeID})
}

func matchesSeverity(filter []string, severity string) bool {
	if len(filter) == 0 {
		return true
	}
	sev := strings.ToLower(strings.TrimSpace(severity))
	for _, f := range filter {
		if strings.ToLower(f) == sev {
			return true
		}
	}
	return false
}

func matchesNode(filter []uuid.UUID, nodeID *uuid.UUID) bool {
	if len(filter) == 0 {
		return true
	}
	if nodeID == nil {
		return false
	}
	for _, id := range filter {
		if id == *nodeID {
			return true
		}
	}
	return false
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func createIssueForRoute(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, rt AlertRoute, evt AlertEvent) (uuid.UUID, error) {
	tx, err := mgr.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var seq int
	var projKey string
	var projCreator uuid.UUID
	err = tx.QueryRow(ctx, `
		UPDATE projects
		SET issue_counter = issue_counter + 1, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING issue_counter, identifier, created_by
	`, rt.ProjectID, rt.WorkspaceID).Scan(&seq, &projKey, &projCreator)
	if err != nil {
		return uuid.Nil, err
	}

	var stateID uuid.UUID
	if rt.DefaultStateID != nil {
		err = tx.QueryRow(ctx, `SELECT id FROM states WHERE id = $1 AND project_id = $2`, *rt.DefaultStateID, rt.ProjectID).Scan(&stateID)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
			stateID = uuid.Nil
		} else if err != nil {
			return uuid.Nil, err
		}
	}
	if stateID == uuid.Nil {
		err = tx.QueryRow(ctx, `
			SELECT id FROM states
			WHERE project_id = $1
			ORDER BY is_default DESC, position COLLATE "C" ASC
			LIMIT 1
		`, rt.ProjectID).Scan(&stateID)
		if err != nil {
			return uuid.Nil, err
		}
	}

	reporterID := projCreator
	if evt.ActorID != nil && *evt.ActorID != uuid.Nil {
		reporterID = *evt.ActorID
	}

	var maxPos string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(position COLLATE "C"), '') FROM issues WHERE project_id = $1 AND state_id = $2
	`, rt.ProjectID, stateID).Scan(&maxPos); err != nil {
		return uuid.Nil, err
	}
	pos := issue.PositionBetween(maxPos, "")

	title := truncateRunes(strings.TrimSpace(evt.Title), 300)
	if title == "" {
		title = fmt.Sprintf("[%s] alert", evt.SourceType)
	}
	issueID := id.New()
	identifier := fmt.Sprintf("%s-%d", projKey, seq)

	_, err = tx.Exec(ctx, `
		INSERT INTO issues (
			id, workspace_id, project_id, sequence_id, identifier,
			title, description, state_id, priority, assignee_id,
			reporter_id, position
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, issueID, rt.WorkspaceID, rt.ProjectID, seq, identifier,
		title, evt.Description, stateID, rt.DefaultPriority, rt.DefaultAssigneeID,
		reporterID, pos)
	if err != nil {
		return uuid.Nil, err
	}

	actJSON, _ := json.Marshal(map[string]any{
		"source_type": evt.SourceType,
		"route_id":    rt.ID,
		"identifier":  identifier,
		"title":       title,
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
		VALUES ($1, $2, $3, 'issue.created_from_alert', '', $4::jsonb)
	`, id.New(), issueID, evt.ActorID, actJSON); err != nil {
		return uuid.Nil, err
	}

	if evt.EntityID != nil && *evt.EntityID != uuid.Nil && validEntityTypes[evt.EntityType] {
		meta := evt.Metadata
		if len(meta) == 0 || !json.Valid(meta) {
			meta = json.RawMessage(`{}`)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_entity_links (id, workspace_id, project_id, issue_id, entity_type, entity_id, label, metadata, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (issue_id, entity_type, entity_id) DO NOTHING
		`, id.New(), rt.WorkspaceID, rt.ProjectID, issueID, evt.EntityType, *evt.EntityID, truncateRunes(title, 200), meta, evt.ActorID); err != nil {
			return uuid.Nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, err
	}

	broker.Publish(ctx, realtime.Event{
		Type:        "issue.created",
		WorkspaceID: rt.WorkspaceID,
		ProjectID:   &rt.ProjectID,
		EntityID:    &issueID,
	})
	return issueID, nil
}

// RouteEvent evaluates all enabled alert routes for a workspace event and creates
// intake items (or issues when auto_create_issue is true) subject to per-route cooldowns.
func RouteEvent(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, evt AlertEvent) ([]RouteResult, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	if evt.WorkspaceID == uuid.Nil {
		return nil, errors.New("workspace_id is required")
	}
	sourceType := strings.TrimSpace(evt.SourceType)
	if sourceType != "node_alert" && sourceType != "printer_fail" && sourceType != "compute_fail" {
		return nil, fmt.Errorf("unsupported alert source_type %q", sourceType)
	}

	rows, err := mgr.Query(ctx, `
		SELECT id, workspace_id, project_id, name, source_type, severity_filter, node_ids,
		       default_priority, auto_create_issue, default_state_id, default_assignee_id,
		       is_enabled, cooldown_sec, created_by, created_at, updated_at
		FROM project_alert_routes
		WHERE workspace_id = $1 AND is_enabled = TRUE
		  AND (source_type = $2 OR source_type = 'any')
		ORDER BY created_at ASC, id ASC
	`, evt.WorkspaceID, sourceType)
	if err != nil {
		return nil, err
	}
	routes := make([]AlertRoute, 0)
	for rows.Next() {
		rt, scanErr := scanAlertRoute(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		routes = append(routes, rt)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return routeEventWith(
		ctx,
		routes,
		evt,
		defaultCooldowns,
		time.Now().UTC(),
		func(c context.Context, rt AlertRoute, e AlertEvent) (uuid.UUID, error) {
			return createIssueForRoute(c, mgr, broker, rt, e)
		},
		func(c context.Context, rt AlertRoute, e AlertEvent, meta json.RawMessage) (uuid.UUID, error) {
			item, sErr := intake.Submit(c, mgr, broker, intake.SubmitInput{
				WorkspaceID: e.WorkspaceID,
				ProjectID:   rt.ProjectID,
				Source:      sourceType,
				Title:       e.Title,
				Description: e.Description,
				Priority:    rt.DefaultPriority,
				ReporterID:  e.ActorID,
				Metadata:    meta,
			})
			if sErr != nil {
				return uuid.Nil, sErr
			}
			return item.ID, nil
		},
	)
}

func routeEventWith(
	ctx context.Context,
	routes []AlertRoute,
	evt AlertEvent,
	cooldowns *cooldownTracker,
	now time.Time,
	createIssue func(ctx context.Context, rt AlertRoute, evt AlertEvent) (uuid.UUID, error),
	submitIntake func(ctx context.Context, rt AlertRoute, evt AlertEvent, meta json.RawMessage) (uuid.UUID, error),
) ([]RouteResult, error) {
	sourceType := strings.TrimSpace(evt.SourceType)
	results := make([]RouteResult, 0, len(routes))
	var errs []error
	for _, rt := range routes {
		if !matchesSeverity(rt.SeverityFilter, evt.Severity) || !matchesNode(rt.NodeIDs, evt.NodeID) {
			continue
		}

		nodeKey := ""
		if evt.NodeID != nil {
			nodeKey = evt.NodeID.String()
		}
		entKey := ""
		if evt.EntityID != nil {
			entKey = evt.EntityID.String()
		}
		cdKey := fmt.Sprintf("%s:%s:%s:%s", rt.ID, sourceType, nodeKey, entKey)
		cdDur := time.Duration(rt.CooldownSec) * time.Second
		if cooldowns != nil && cdDur > 0 && cooldowns.inCooldown(cdKey, now) {
			results = append(results, RouteResult{
				RouteID:   rt.ID,
				ProjectID: rt.ProjectID,
				Action:    "skipped_cooldown",
			})
			continue
		}

		if rt.AutoCreateIssue {
			issueID, cErr := createIssue(ctx, rt, evt)
			if cErr != nil {
				errs = append(errs, fmt.Errorf("route %s: %w", rt.ID, cErr))
				continue
			}
			if cooldowns != nil {
				cooldowns.mark(cdKey, cdDur, now)
			}
			results = append(results, RouteResult{
				RouteID:   rt.ID,
				ProjectID: rt.ProjectID,
				Action:    "issue_created",
				IssueID:   &issueID,
			})
			continue
		}

		meta := evt.Metadata
		if len(meta) == 0 || !json.Valid(meta) {
			meta = json.RawMessage(`{}`)
		}
		intakeID, sErr := submitIntake(ctx, rt, evt, meta)
		if sErr != nil {
			errs = append(errs, fmt.Errorf("route %s: %w", rt.ID, sErr))
			continue
		}
		if cooldowns != nil {
			cooldowns.mark(cdKey, cdDur, now)
		}
		results = append(results, RouteResult{
			RouteID:   rt.ID,
			ProjectID: rt.ProjectID,
			Action:    "intake_created",
			IntakeID:  &intakeID,
		})
	}
	return results, errors.Join(errs...)
}
