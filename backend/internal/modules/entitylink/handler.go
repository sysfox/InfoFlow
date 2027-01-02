package entitylink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	maxLabelLen      = 200
	maxMetadataBytes = 16 << 10
)

var validEntityTypes = map[string]bool{
	"node":           true,
	"printer":        true,
	"compute_job":    true,
	"compute_bundle": true,
	"page":           true,
	"alert_event":    true,
	"task_run":       true,
}

// Handler serves issue-to-infrastructure entity link endpoints.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

// NewHandler creates a new entitylink Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts entity link routes on the provided authenticated router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/entity-links", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/entity-links", h.Create)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/entity-links/{linkId}", h.Delete)
	r.Get("/workspaces/{wsId}/entities/{entityType}/{entityId}/issues", h.ListIssuesByEntity)
}

// EntitySnapshot contains live status enrichment for a linked entity.
type EntitySnapshot struct {
	Exists    bool       `json:"exists"`
	Name      string     `json:"name,omitempty"`
	Status    string     `json:"status,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// EntityLink represents a row in issue_entity_links enriched with live entity state.
type EntityLink struct {
	ID          uuid.UUID       `json:"id"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	ProjectID   uuid.UUID       `json:"project_id"`
	IssueID     uuid.UUID       `json:"issue_id"`
	EntityType  string          `json:"entity_type"`
	EntityID    uuid.UUID       `json:"entity_id"`
	Label       string          `json:"label"`
	Metadata    json.RawMessage `json:"metadata"`
	CreatedBy   *uuid.UUID      `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	Live        *EntitySnapshot `json:"live,omitempty"`
}

// LinkedIssueSummary represents an issue linked to an entity (reverse lookup).
type LinkedIssueSummary struct {
	LinkID     uuid.UUID `json:"link_id"`
	IssueID    uuid.UUID `json:"issue_id"`
	ProjectID  uuid.UUID `json:"project_id"`
	Identifier string    `json:"identifier"`
	Title      string    `json:"title"`
	Priority   string    `json:"priority"`
	StateName  string    `json:"state_name"`
	StateColor string    `json:"state_color"`
	StateGroup string    `json:"state_group"`
	Label      string    `json:"label"`
	CreatedAt  time.Time `json:"created_at"`
}

type createRequest struct {
	EntityType string          `json:"entity_type"`
	EntityID   uuid.UUID       `json:"entity_id"`
	Label      string          `json:"label"`
	Metadata   json.RawMessage `json:"metadata"`
}

func normalizeMetadata(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxMetadataBytes {
		return nil, httpx.BadRequest("INVALID_METADATA", fmt.Sprintf("metadata exceeds %d bytes", maxMetadataBytes))
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata must be a valid JSON object")
	}
	return json.RawMessage(trimmed), nil
}

func mapToSlice(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (h *Handler) requireIssueAccess(r *http.Request, write bool) (wsID, projID, issueID uuid.UUID, principal auth.Principal, access auth.ProjectAccess, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, err
	}
	projID, err = httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, err
	}
	issueID, err = httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, err
	}
	principal = auth.MustPrincipal(r.Context())
	access, err = auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, err
	}
	if !access.CanRead {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, httpx.NotFound("project not found")
	}
	if write && !access.CanWrite {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, httpx.Forbidden("FORBIDDEN", "insufficient project permissions")
	}
	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, err
	}
	if !exists {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, access, httpx.NotFound("issue not found")
	}
	return wsID, projID, issueID, principal, access, nil
}

func (h *Handler) ensureEntityAccessible(ctx context.Context, wsID uuid.UUID, userID uuid.UUID, wsRole, entityType string, entityID uuid.UUID) (string, error) {
	if entityType != "page" && wsRole == auth.RoleGuest {
		return "", httpx.Forbidden("FORBIDDEN", "guests cannot link infrastructure entities")
	}
	switch entityType {
	case "node":
		var name string
		err := h.db.QueryRow(ctx, `
			SELECT name FROM nodes
			WHERE id = $1 AND workspace_id = $2
			  AND (node_kind <> 'compute' OR `+compute.NodeAccessPredicate("nodes.workspace_id", "nodes.id", "$3", "$4")+`)
		`, entityID, wsID, auth.IsWorkspaceManager(wsRole), userID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("node not found")
		}
		return name, err
	case "printer":
		var name string
		err := h.db.QueryRow(ctx, `SELECT name FROM node_printers WHERE id = $1 AND workspace_id = $2`, entityID, wsID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("printer not found")
		}
		return name, err
	case "compute_job":
		var name string
		err := h.db.QueryRow(ctx, `
			SELECT name FROM compute_jobs
			WHERE id = $1 AND workspace_id = $2
			  AND `+compute.NodeAccessPredicate("compute_jobs.workspace_id", "compute_jobs.node_id", "$3", "$4")+`
		`, entityID, wsID, auth.IsWorkspaceManager(wsRole), userID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("compute job not found")
		}
		return name, err
	case "compute_bundle":
		var name string
		err := h.db.QueryRow(ctx, `
			SELECT filename FROM compute_bundles
			WHERE id = $1 AND workspace_id = $2
			  AND `+compute.NodeAccessPredicate("compute_bundles.workspace_id", "compute_bundles.node_id", "$3", "$4")+`
		`, entityID, wsID, auth.IsWorkspaceManager(wsRole), userID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("compute bundle not found")
		}
		return name, err
	case "page":
		var title string
		var pageProjID *uuid.UUID
		err := h.db.QueryRow(ctx, `SELECT title, project_id FROM pages WHERE id = $1 AND workspace_id = $2`, entityID, wsID).Scan(&title, &pageProjID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("page not found")
		}
		if err != nil {
			return "", err
		}
		if pageProjID != nil {
			pAccess, pErr := auth.GetProjectAccess(ctx, h.db, wsID, *pageProjID, userID)
			if pErr != nil || !pAccess.CanRead {
				return "", httpx.NotFound("page not found")
			}
		} else if wsRole == auth.RoleGuest {
			return "", httpx.NotFound("page not found")
		}
		return title, nil
	case "alert_event":
		var msg string
		err := h.db.QueryRow(ctx, `SELECT message FROM node_alert_events WHERE id = $1 AND workspace_id = $2`, entityID, wsID).Scan(&msg)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("alert event not found")
		}
		return msg, err
	case "task_run":
		var cmd string
		err := h.db.QueryRow(ctx, `SELECT command FROM node_task_runs WHERE id = $1 AND workspace_id = $2`, entityID, wsID).Scan(&cmd)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("task run not found")
		}
		return cmd, err
	default:
		return "", httpx.BadRequest("INVALID_ENTITY_TYPE", "unsupported entity_type")
	}
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func (h *Handler) enrichSnapshots(ctx context.Context, wsID uuid.UUID, userID uuid.UUID, wsRole string, links []EntityLink) ([]EntityLink, error) {
	if len(links) == 0 {
		return links, nil
	}

	byType := make(map[string][]uuid.UUID)
	seen := make(map[string]map[uuid.UUID]bool)
	for _, l := range links {
		if _, ok := seen[l.EntityType]; !ok {
			seen[l.EntityType] = make(map[uuid.UUID]bool)
		}
		if !seen[l.EntityType][l.EntityID] {
			seen[l.EntityType][l.EntityID] = true
			byType[l.EntityType] = append(byType[l.EntityType], l.EntityID)
		}
	}

	snaps := make(map[string]map[uuid.UUID]*EntitySnapshot)
	getMap := func(t string) map[uuid.UUID]*EntitySnapshot {
		if snaps[t] == nil {
			snaps[t] = make(map[uuid.UUID]*EntitySnapshot)
		}
		return snaps[t]
	}

	if ids := byType["node"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, name, status, hostname, os_name, arch, agent_version, COALESCE(last_seen_at, updated_at)
			FROM nodes WHERE workspace_id = $1 AND id = ANY($2)
			  AND (node_kind <> 'compute' OR `+compute.NodeAccessPredicate("nodes.workspace_id", "nodes.id", "$3", "$4")+`)
		`, wsID, ids, auth.IsWorkspaceManager(wsRole), userID)
		if err != nil {
			return nil, err
		}
		m := getMap("node")
		for rows.Next() {
			var eid uuid.UUID
			var name, status, hostname, osName, arch, ver string
			var ts time.Time
			if err := rows.Scan(&eid, &name, &status, &hostname, &osName, &arch, &ver, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			parts := make([]string, 0, 3)
			if hostname != "" {
				parts = append(parts, hostname)
			}
			if osName != "" || arch != "" {
				parts = append(parts, strings.TrimSpace(osName+" "+arch))
			}
			if ver != "" {
				parts = append(parts, "v"+ver)
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: name, Status: status, Summary: strings.Join(parts, " · "), UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if ids := byType["printer"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, name, last_state, brand, model, COALESCE(last_seen_at, updated_at)
			FROM node_printers WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, ids)
		if err != nil {
			return nil, err
		}
		m := getMap("printer")
		for rows.Next() {
			var eid uuid.UUID
			var name, state, brand, model string
			var ts time.Time
			if err := rows.Scan(&eid, &name, &state, &brand, &model, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: name, Status: state, Summary: strings.TrimSpace(brand + " " + model), UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if ids := byType["compute_job"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, name, status, exit_code, COALESCE(finished_at, started_at, updated_at)
			FROM compute_jobs WHERE workspace_id = $1 AND id = ANY($2)
			  AND `+compute.NodeAccessPredicate("compute_jobs.workspace_id", "compute_jobs.node_id", "$3", "$4")+`
		`, wsID, ids, auth.IsWorkspaceManager(wsRole), userID)
		if err != nil {
			return nil, err
		}
		m := getMap("compute_job")
		for rows.Next() {
			var eid uuid.UUID
			var name, status string
			var exitCode *int
			var ts time.Time
			if err := rows.Scan(&eid, &name, &status, &exitCode, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			summary := status
			if exitCode != nil {
				summary = fmt.Sprintf("exit %d", *exitCode)
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: name, Status: status, Summary: summary, UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if ids := byType["compute_bundle"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, filename, storage_mode, size_bytes, created_at
			FROM compute_bundles WHERE workspace_id = $1 AND id = ANY($2)
			  AND `+compute.NodeAccessPredicate("compute_bundles.workspace_id", "compute_bundles.node_id", "$3", "$4")+`
		`, wsID, ids, auth.IsWorkspaceManager(wsRole), userID)
		if err != nil {
			return nil, err
		}
		m := getMap("compute_bundle")
		for rows.Next() {
			var eid uuid.UUID
			var filename, mode string
			var sizeBytes int64
			var ts time.Time
			if err := rows.Scan(&eid, &filename, &mode, &sizeBytes, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: filename, Status: mode, Summary: fmt.Sprintf("%d bytes", sizeBytes), UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	hiddenPages := make(map[uuid.UUID]bool)
	if ids := byType["page"]; len(ids) > 0 {
		allowedMap, allProjects, _, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, userID)
		if err != nil {
			return nil, err
		}
		rows, err := h.db.Query(ctx, `
			SELECT id, project_id, title, is_locked, updated_at
			FROM pages WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, ids)
		if err != nil {
			return nil, err
		}
		m := getMap("page")
		for rows.Next() {
			var eid uuid.UUID
			var pageProjID *uuid.UUID
			var title string
			var isLocked bool
			var ts time.Time
			if err := rows.Scan(&eid, &pageProjID, &title, &isLocked, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			visible := false
			if pageProjID == nil {
				visible = wsRole != auth.RoleGuest
			} else if allProjects {
				visible = true
			} else {
				_, visible = allowedMap[*pageProjID]
			}
			if !visible {
				hiddenPages[eid] = true
				continue
			}
			status := "active"
			if isLocked {
				status = "locked"
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: title, Status: status, UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if ids := byType["alert_event"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, message, status, severity, metric, COALESCE(resolved_at, triggered_at)
			FROM node_alert_events WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, ids)
		if err != nil {
			return nil, err
		}
		m := getMap("alert_event")
		for rows.Next() {
			var eid uuid.UUID
			var msg, status, severity, metric string
			var ts time.Time
			if err := rows.Scan(&eid, &msg, &status, &severity, &metric, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			m[eid] = &EntitySnapshot{
				Exists:    true,
				Name:      truncateRunes(msg, 120),
				Status:    status,
				Summary:   fmt.Sprintf("%s · %s", severity, metric),
				UpdatedAt: &ts,
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	if ids := byType["task_run"]; len(ids) > 0 && wsRole != auth.RoleGuest {
		rows, err := h.db.Query(ctx, `
			SELECT id, command, status, exit_code, COALESCE(finished_at, started_at, created_at)
			FROM node_task_runs WHERE workspace_id = $1 AND id = ANY($2)
		`, wsID, ids)
		if err != nil {
			return nil, err
		}
		m := getMap("task_run")
		for rows.Next() {
			var eid uuid.UUID
			var cmd, status string
			var exitCode *int
			var ts time.Time
			if err := rows.Scan(&eid, &cmd, &status, &exitCode, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			summary := status
			if exitCode != nil {
				summary = fmt.Sprintf("exit %d", *exitCode)
			}
			m[eid] = &EntitySnapshot{Exists: true, Name: truncateRunes(cmd, 120), Status: status, Summary: summary, UpdatedAt: &ts}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	out := make([]EntityLink, 0, len(links))
	for _, l := range links {
		if l.EntityType != "page" && wsRole == auth.RoleGuest {
			continue
		}
		if l.EntityType == "page" && hiddenPages[l.EntityID] {
			continue
		}
		if m := snaps[l.EntityType]; m != nil {
			if snap, ok := m[l.EntityID]; ok {
				l.Live = snap
			} else {
				l.Live = &EntitySnapshot{Exists: false}
			}
		} else {
			l.Live = &EntitySnapshot{Exists: false}
		}
		out = append(out, l)
	}
	return out, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, access, err := h.requireIssueAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, project_id, issue_id, entity_type, entity_id,
		       label, metadata, created_by, created_at
		FROM issue_entity_links
		WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3
		ORDER BY created_at ASC, id ASC
	`, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	links := make([]EntityLink, 0)
	for rows.Next() {
		var l EntityLink
		if scanErr := rows.Scan(
			&l.ID, &l.WorkspaceID, &l.ProjectID, &l.IssueID,
			&l.EntityType, &l.EntityID, &l.Label, &l.Metadata,
			&l.CreatedBy, &l.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	enriched, err := h.enrichSnapshots(ctx, wsID, principal.UserID, access.WorkspaceRole, links)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, enriched)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, access, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	entityType := strings.TrimSpace(req.EntityType)
	if !validEntityTypes[entityType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ENTITY_TYPE", "invalid entity_type"))
		return
	}
	if req.EntityID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ENTITY_ID", "entity_id is required"))
		return
	}
	label := strings.TrimSpace(req.Label)
	if utf8.RuneCountInString(label) > maxLabelLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL", "label must be at most 200 characters"))
		return
	}
	meta, err := normalizeMetadata(req.Metadata)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	defaultLabel, err := h.ensureEntityAccessible(ctx, wsID, principal.UserID, access.WorkspaceRole, entityType, req.EntityID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if label == "" {
		label = truncateRunes(defaultLabel, maxLabelLen)
	}

	linkID := id.New()
	var created EntityLink
	err = h.db.QueryRow(ctx, `
		INSERT INTO issue_entity_links (id, workspace_id, project_id, issue_id, entity_type, entity_id, label, metadata, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, workspace_id, project_id, issue_id, entity_type, entity_id, label, metadata, created_by, created_at
	`, linkID, wsID, projID, issueID, entityType, req.EntityID, label, meta, principal.UserID).Scan(
		&created.ID, &created.WorkspaceID, &created.ProjectID, &created.IssueID,
		&created.EntityType, &created.EntityID, &created.Label, &created.Metadata,
		&created.CreatedBy, &created.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			httpx.WriteError(w, httpx.Conflict("DUPLICATE_ENTITY_LINK", "entity is already linked to this issue"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	enriched, err := h.enrichSnapshots(ctx, wsID, principal.UserID, access.WorkspaceRole, []EntityLink{created})
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(enriched) > 0 {
		created = enriched[0]
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.entity_link_created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, _, _, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	linkID, err := httpx.ParseUUIDParam(r, "linkId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM issue_entity_links
		WHERE id = $1 AND issue_id = $2 AND project_id = $3 AND workspace_id = $4
	`, linkID, issueID, projID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("entity link not found"))
		return
	}

	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "issue.entity_link_deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": linkID})
}

func (h *Handler) ListIssuesByEntity(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	entityType := strings.TrimSpace(chi.URLParam(r, "entityType"))
	if !validEntityTypes[entityType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ENTITY_TYPE", "invalid entity_type"))
		return
	}
	entityID, err := httpx.ParseUUIDParam(r, "entityId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()
	allowedMap, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if entityType != "page" && wsRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot inspect infrastructure entity links"))
		return
	}
	if entityType == "page" {
		if _, err := h.ensureEntityAccessible(ctx, wsID, principal.UserID, wsRole, entityType, entityID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if !allProjects && len(allowedMap) == 0 {
		httpx.WriteJSON(w, http.StatusOK, make([]LinkedIssueSummary, 0))
		return
	}

	query := `
		SELECT el.id, i.id, i.project_id, i.identifier, i.title, i.priority,
		       s.name, s.color, s.state_group, el.label, el.created_at
		FROM issue_entity_links el
		JOIN issues i ON i.id = el.issue_id
		JOIN states s ON s.id = i.state_id
		WHERE el.workspace_id = $1 AND el.entity_type = $2 AND el.entity_id = $3`
	args := []any{wsID, entityType, entityID}
	if !allProjects {
		query += ` AND i.project_id = ANY($4)`
		args = append(args, mapToSlice(allowedMap))
	}
	query += ` ORDER BY el.created_at DESC, el.id DESC LIMIT 500`

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]LinkedIssueSummary, 0)
	for rows.Next() {
		var item LinkedIssueSummary
		if scanErr := rows.Scan(
			&item.LinkID, &item.IssueID, &item.ProjectID, &item.Identifier,
			&item.Title, &item.Priority, &item.StateName, &item.StateColor,
			&item.StateGroup, &item.Label, &item.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}
