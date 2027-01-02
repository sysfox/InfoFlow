package issuerelation

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var validRelationTypes = map[string]bool{
	"blocks":       true,
	"blocked_by":   true,
	"relates_to":   true,
	"duplicate_of": true,
}

// Handler serves issue relation and dependency endpoints.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
}

// NewHandler creates a new issuerelation Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// RegisterRoutes mounts issue relation routes on the provided authenticated router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/relations", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/relations", h.Create)
	r.Delete("/workspaces/{wsId}/projects/{projId}/issues/{issueId}/relations/{relationId}", h.Delete)
}

type StateSummary struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Color      string    `json:"color"`
	StateGroup string    `json:"state_group"`
}

type IssueSummary struct {
	ID         uuid.UUID    `json:"id"`
	Identifier string       `json:"identifier"`
	Title      string       `json:"title"`
	Priority   string       `json:"priority"`
	ProjectID  uuid.UUID    `json:"project_id"`
	State      StateSummary `json:"state"`
}

type RelationItem struct {
	ID            uuid.UUID    `json:"id"`
	WorkspaceID   uuid.UUID    `json:"workspace_id"`
	ProjectID     uuid.UUID    `json:"project_id"`
	SourceIssueID uuid.UUID    `json:"source_issue_id"`
	TargetIssueID uuid.UUID    `json:"target_issue_id"`
	RelationType  string       `json:"relation_type"`
	CreatedBy     *uuid.UUID   `json:"created_by"`
	CreatedAt     time.Time    `json:"created_at"`
	Issue         IssueSummary `json:"issue"`
}

type RelationsResponse struct {
	Outgoing []RelationItem `json:"outgoing"`
	Incoming []RelationItem `json:"incoming"`
}

type createRequest struct {
	TargetIssueID uuid.UUID `json:"target_issue_id"`
	RelationType  string    `json:"relation_type"`
}

func (h *Handler) requireIssueAccess(r *http.Request, write bool) (wsID, projID, issueID uuid.UUID, principal auth.Principal, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	projID, err = httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	issueID, err = httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	principal = auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	if !access.CanRead {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.NotFound("project not found")
	}
	if write && !access.CanWrite {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.Forbidden("FORBIDDEN", "insufficient project permissions")
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, err
	}
	if !exists {
		return uuid.Nil, uuid.Nil, uuid.Nil, principal, httpx.NotFound("issue not found")
	}
	return wsID, projID, issueID, principal, nil
}

func mapToSlice(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func scanRelationItem(rows pgx.Rows) (RelationItem, error) {
	var item RelationItem
	err := rows.Scan(
		&item.ID, &item.WorkspaceID, &item.ProjectID,
		&item.SourceIssueID, &item.TargetIssueID,
		&item.RelationType, &item.CreatedBy, &item.CreatedAt,
		&item.Issue.ID, &item.Issue.Identifier, &item.Issue.Title,
		&item.Issue.Priority, &item.Issue.ProjectID,
		&item.Issue.State.ID, &item.Issue.State.Name,
		&item.Issue.State.Color, &item.Issue.State.StateGroup,
	)
	return item, err
}

func (h *Handler) fetchRelationSummary(ctx context.Context, wsID, relID uuid.UUID) (RelationItem, error) {
	row := h.db.QueryRow(ctx, `
		SELECT r.id, r.workspace_id, r.project_id,
		       r.source_issue_id, r.target_issue_id,
		       r.relation_type, r.created_by, r.created_at,
		       ti.id, ti.identifier, ti.title, ti.priority, ti.project_id,
		       s.id, s.name, s.color, s.state_group
		FROM issue_relations r
		JOIN issues ti ON ti.id = r.target_issue_id
		JOIN states s ON s.id = ti.state_id
		WHERE r.id = $1 AND r.workspace_id = $2
	`, relID, wsID)
	var item RelationItem
	err := row.Scan(
		&item.ID, &item.WorkspaceID, &item.ProjectID,
		&item.SourceIssueID, &item.TargetIssueID,
		&item.RelationType, &item.CreatedBy, &item.CreatedAt,
		&item.Issue.ID, &item.Issue.Identifier, &item.Issue.Title,
		&item.Issue.Priority, &item.Issue.ProjectID,
		&item.Issue.State.ID, &item.Issue.State.Name,
		&item.Issue.State.Color, &item.Issue.State.StateGroup,
	)
	return item, err
}

func (h *Handler) queryRelations(ctx context.Context, wsID, issueID uuid.UUID, outgoing bool, allowedProjIDs []uuid.UUID, allProjects bool) ([]RelationItem, error) {
	items := make([]RelationItem, 0)
	if !allProjects && len(allowedProjIDs) == 0 {
		return items, nil
	}

	var (
		joinCol  string
		whereCol string
	)
	if outgoing {
		joinCol = "r.target_issue_id"
		whereCol = "r.source_issue_id"
	} else {
		joinCol = "r.source_issue_id"
		whereCol = "r.target_issue_id"
	}

	query := `
		SELECT r.id, r.workspace_id, r.project_id,
		       r.source_issue_id, r.target_issue_id,
		       r.relation_type, r.created_by, r.created_at,
		       oi.id, oi.identifier, oi.title, oi.priority, oi.project_id,
		       s.id, s.name, s.color, s.state_group
		FROM issue_relations r
		JOIN issues oi ON oi.id = ` + joinCol + `
		JOIN states s ON s.id = oi.state_id
		WHERE r.workspace_id = $1 AND ` + whereCol + ` = $2`

	args := []any{wsID, issueID}
	if !allProjects {
		query += ` AND oi.project_id = ANY($3)`
		args = append(args, allowedProjIDs)
	}
	query += ` ORDER BY r.created_at ASC, r.id ASC`

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		item, scanErr := scanRelationItem(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, _, issueID, principal, err := h.requireIssueAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	allowedMap, allProjects, _, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	allowedSlice := mapToSlice(allowedMap)

	outgoing, err := h.queryRelations(ctx, wsID, issueID, true, allowedSlice, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	incoming, err := h.queryRelations(ctx, wsID, issueID, false, allowedSlice, allProjects)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, RelationsResponse{
		Outgoing: outgoing,
		Incoming: incoming,
	})
}

type blockingEdge struct {
	Blocker uuid.UUID
	Blocked uuid.UUID
}

// normalizeBlockingEdge maps blocks/blocked_by to a directed (blocker -> blocked) edge.
func normalizeBlockingEdge(sourceID, targetID uuid.UUID, relType string) (blocker, blocked uuid.UUID, ok bool) {
	switch relType {
	case "blocks":
		return sourceID, targetID, true
	case "blocked_by":
		return targetID, sourceID, true
	default:
		return uuid.Nil, uuid.Nil, false
	}
}

// wouldCreateBlockingCycle reports whether adding (newBlocker -> newBlocked) introduces a cycle.
func wouldCreateBlockingCycle(edges []blockingEdge, newBlocker, newBlocked uuid.UUID) bool {
	if newBlocker == newBlocked {
		return true
	}
	adj := make(map[uuid.UUID][]uuid.UUID, len(edges))
	for _, e := range edges {
		adj[e.Blocker] = append(adj[e.Blocker], e.Blocked)
	}
	visited := map[uuid.UUID]bool{newBlocked: true}
	queue := []uuid.UUID{newBlocked}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, next := range adj[curr] {
			if next == newBlocker {
				return true
			}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

func (h *Handler) hasBlockingCycle(ctx context.Context, tx pgx.Tx, wsID, sourceID, targetID uuid.UUID, relType string) (bool, error) {
	newBlocker, newBlocked, ok := normalizeBlockingEdge(sourceID, targetID, relType)
	if !ok {
		return false, nil
	}
	var createsCycle bool
	err := tx.QueryRow(ctx, `
		WITH RECURSIVE blocking_edges(blocker_id, blocked_id) AS (
			SELECT
				CASE WHEN relation_type = 'blocks' THEN source_issue_id ELSE target_issue_id END,
				CASE WHEN relation_type = 'blocks' THEN target_issue_id ELSE source_issue_id END
			FROM issue_relations
			WHERE workspace_id = $1 AND relation_type IN ('blocks', 'blocked_by')
		),
		walk(node_id) AS (
			SELECT $2::uuid
			UNION ALL
			SELECT e.blocked_id
			FROM walk w
			JOIN blocking_edges e ON e.blocker_id = w.node_id
		) CYCLE node_id SET is_cycle USING cycle_path
		SELECT EXISTS (SELECT 1 FROM walk WHERE node_id = $3::uuid AND NOT is_cycle)
	`, wsID, newBlocked, newBlocker).Scan(&createsCycle)
	return createsCycle, err
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.TargetIssueID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET", "target_issue_id is required"))
		return
	}
	if req.TargetIssueID == issueID {
		httpx.WriteError(w, httpx.BadRequest("SELF_RELATION", "an issue cannot be related to itself"))
		return
	}
	relType := strings.TrimSpace(req.RelationType)
	if !validRelationTypes[relType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_RELATION_TYPE", "relation_type must be one of blocks, blocked_by, relates_to, duplicate_of"))
		return
	}

	ctx := r.Context()
	var targetProjID uuid.UUID
	err = h.db.QueryRow(ctx, `
		SELECT project_id FROM issues WHERE id = $1 AND workspace_id = $2
	`, req.TargetIssueID, wsID).Scan(&targetProjID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("target issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	targetAccess, err := auth.GetProjectAccess(ctx, h.db, wsID, targetProjID, principal.UserID)
	if err != nil || !targetAccess.CanRead {
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				httpx.WriteError(w, httpx.NotFound("target issue not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		httpx.WriteError(w, httpx.NotFound("target issue not found"))
		return
	}
	if !targetAccess.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions on target project"))
		return
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if relType == "blocks" || relType == "blocked_by" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('issuerelation:' || $1::text))`, wsID.String()); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if createsCycle, err := h.hasBlockingCycle(ctx, tx, wsID, issueID, req.TargetIssueID, relType); err != nil {
			httpx.WriteError(w, err)
			return
		} else if createsCycle {
			httpx.WriteError(w, httpx.Conflict("RELATION_CYCLE", "circular blocking dependency detected"))
			return
		}
	}

	relID := id.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO issue_relations (id, workspace_id, project_id, source_issue_id, target_issue_id, relation_type, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, relID, wsID, projID, issueID, req.TargetIssueID, relType, principal.UserID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			if pgErr.Code == "23505" {
				httpx.WriteError(w, httpx.Conflict("DUPLICATE_RELATION", "relation already exists"))
				return
			}
			if pgErr.Code == "23514" {
				httpx.WriteError(w, httpx.BadRequest("INVALID_RELATION", "invalid issue relation"))
				return
			}
		}
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchRelationSummary(ctx, wsID, relID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.relation_created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})
	if targetProjID != projID {
		h.broker.Publish(ctx, realtime.Event{
			Type:        "issue.relation_created",
			WorkspaceID: wsID,
			ProjectID:   &targetProjID,
			EntityID:    &req.TargetIssueID,
		})
	}

	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, projID, issueID, principal, err := h.requireIssueAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relID, err := httpx.ParseUUIDParam(r, "relationId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	var (
		relProjID     uuid.UUID
		sourceIssueID uuid.UUID
		targetIssueID uuid.UUID
		targetProjID  uuid.UUID
	)
	err = h.db.QueryRow(ctx, `
		SELECT r.project_id, r.source_issue_id, r.target_issue_id, ti.project_id
		FROM issue_relations r
		JOIN issues ti ON ti.id = r.target_issue_id
		WHERE r.id = $1 AND r.workspace_id = $2
		  AND (r.source_issue_id = $3 OR r.target_issue_id = $3)
	`, relID, wsID, issueID).Scan(&relProjID, &sourceIssueID, &targetIssueID, &targetProjID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("relation not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	// Both endpoints' projects must be writable by the caller (mirrors Create).
	for _, otherProjID := range []uuid.UUID{relProjID, targetProjID} {
		if otherProjID == projID {
			continue
		}
		otherAccess, accessErr := auth.GetProjectAccess(ctx, h.db, wsID, otherProjID, principal.UserID)
		if accessErr != nil {
			var apiErr *httpx.APIError
			if errors.As(accessErr, &apiErr) && apiErr.Status != http.StatusNotFound {
				httpx.WriteError(w, accessErr)
				return
			}
			httpx.WriteError(w, httpx.NotFound("relation not found"))
			return
		}
		if !otherAccess.CanRead {
			httpx.WriteError(w, httpx.NotFound("relation not found"))
			return
		}
		if !otherAccess.CanWrite {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete this relation"))
			return
		}
	}

	tag, err := h.db.Exec(ctx, `
		DELETE FROM issue_relations WHERE id = $1 AND workspace_id = $2
	`, relID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("relation not found"))
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.relation_deleted",
		WorkspaceID: wsID,
		ProjectID:   &relProjID,
		EntityID:    &sourceIssueID,
	})
	if targetProjID != relProjID {
		h.broker.Publish(ctx, realtime.Event{
			Type:        "issue.relation_deleted",
			WorkspaceID: wsID,
			ProjectID:   &targetProjID,
			EntityID:    &targetIssueID,
		})
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": relID})
}
