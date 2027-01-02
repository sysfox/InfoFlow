package myissues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	dateLayout    = "2006-01-02"
	maxBulkIssues = 200
)

var validScopes = map[string]bool{
	"assigned":   true,
	"created":    true,
	"subscribed": true,
	"all":        true,
}

var validStateGroups = map[string]bool{
	"backlog":   true,
	"unstarted": true,
	"started":   true,
	"completed": true,
	"cancelled": true,
}

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

// Handler serves cross-project my-issues queries and bulk issue mutations.
type Handler struct {
	db     *db.Manager
	broker *realtime.Broker
	redis  *redisx.Client
	store  storage.ObjectStore
	svc    storage.Service
}

// NewHandler creates a new myissues Handler.
func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

// WithRedis enables project metadata cache invalidation after bulk mutations.
func (h *Handler) WithRedis(rdb *redisx.Client) *Handler {
	h.redis = rdb
	return h
}

// WithStorage sets the local object store used to remove orphaned attachments.
func (h *Handler) WithStorage(store storage.ObjectStore) *Handler {
	h.store = store
	return h
}

// WithStorageService sets the storage service (S3/local) used to remove orphaned attachments.
func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	return h
}

func (h *Handler) invalidateProjectMetaCache(ctx context.Context, projID uuid.UUID) {
	if h.redis != nil {
		h.redis.Del(ctx, "if:cache:proj:"+projID.String()+":meta")
	}
}

func (h *Handler) deleteStoredRefs(ctx context.Context, refs []storage.ObjectRef) {
	if (h.store == nil && h.svc == nil) || len(refs) == 0 {
		return
	}
	for _, ref := range refs {
		if ref.Backend == "" {
			ref.Backend = storage.BackendLocal
		}
		var err error
		if h.svc != nil && (ref.Backend == storage.BackendS3 || h.store == nil) {
			err = h.svc.DeleteObject(ctx, ref)
		} else if h.store != nil && ref.Backend == storage.BackendLocal {
			err = h.store.Delete(ctx, ref.Key)
		}
		if err != nil {
			slog.Warn("failed to remove orphaned attachment object", "storage_backend", ref.Backend, "storage_key", ref.Key, "err", err)
		}
	}
}

// RegisterRoutes mounts my-issues and bulk mutation routes on the provided authenticated router.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/workspaces/{wsId}/my-issues", h.ListMyIssues)
	r.Post("/workspaces/{wsId}/projects/{projId}/issues/bulk", h.BulkMutate)
}

type StateSummary struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Color      string    `json:"color"`
	StateGroup string    `json:"state_group"`
}

type LabelSummary struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Color string    `json:"color"`
}

type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
}

type MyIssueItem struct {
	ID                uuid.UUID      `json:"id"`
	WorkspaceID       uuid.UUID      `json:"workspace_id"`
	ProjectID         uuid.UUID      `json:"project_id"`
	ProjectName       string         `json:"project_name"`
	ProjectIdentifier string         `json:"project_identifier"`
	SequenceID        int            `json:"sequence_id"`
	Identifier        string         `json:"identifier"`
	Title             string         `json:"title"`
	StateID           uuid.UUID      `json:"state_id"`
	State             StateSummary   `json:"state"`
	Priority          string         `json:"priority"`
	AssigneeID        *uuid.UUID     `json:"assignee_id"`
	Assignee          *UserSummary   `json:"assignee"`
	ReporterID        uuid.UUID      `json:"reporter_id"`
	StartDate         *string        `json:"start_date"`
	DueDate           *string        `json:"due_date"`
	Estimate          *int16         `json:"estimate"`
	Labels            []LabelSummary `json:"labels"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type BulkMutationRequest struct {
	IssueIDs       []uuid.UUID               `json:"issue_ids"`
	StateID        *uuid.UUID                `json:"state_id"`
	Priority       *string                   `json:"priority"`
	AssigneeID     issue.Optional[uuid.UUID] `json:"assignee_id"`
	AddLabelIDs    []uuid.UUID               `json:"add_label_ids"`
	RemoveLabelIDs []uuid.UUID               `json:"remove_label_ids"`
	CycleID        *uuid.UUID                `json:"cycle_id"`
	ModuleID       *uuid.UUID                `json:"module_id"`
	DueDate        issue.Optional[string]    `json:"due_date"`
	Delete         bool                      `json:"delete"`
}

type BulkMutationResponse struct {
	Updated  int         `json:"updated"`
	Deleted  int         `json:"deleted"`
	IssueIDs []uuid.UUID `json:"issue_ids"`
}

func parseCSVAllowlist(raw string, allow map[string]bool, errCode, errMsg string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		v := strings.TrimSpace(p)
		if v == "" {
			continue
		}
		if !allow[v] {
			return nil, httpx.BadRequest(errCode, errMsg)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}

func dedupeUUIDs(in []uuid.UUID) ([]uuid.UUID, bool) {
	seen := make(map[uuid.UUID]struct{}, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, u := range in {
		if u == uuid.Nil {
			return nil, false
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out, true
}

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func formatDatePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(dateLayout)
	return &s
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func hasProjectReadAccess(wsRole string, isPrivate bool, projRole *string) bool {
	switch wsRole {
	case auth.RoleOwner, auth.RoleAdmin:
		return true
	case auth.RoleMember:
		return !isPrivate || projRole != nil
	case auth.RoleGuest:
		return projRole != nil
	default:
		return false
	}
}

func mapToSlice(m map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (h *Handler) ListMyIssues(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	ctx := r.Context()

	allowedMap, allProjects, _, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 50, 200)
	q := r.URL.Query()

	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "assigned"
	}
	if !validScopes[scope] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_SCOPE", "scope must be one of assigned, created, subscribed, all"))
		return
	}

	if !allProjects && len(allowedMap) == 0 {
		httpx.WriteList(w, http.StatusOK, make([]MyIssueItem, 0), 0, limit, offset)
		return
	}

	clauses := []string{"i.workspace_id = $1"}
	args := []any{wsID}
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if !allProjects {
		clauses = append(clauses, "i.project_id = ANY("+addArg(mapToSlice(allowedMap))+")")
	}

	if rawProj := strings.TrimSpace(q.Get("project_id")); rawProj != "" {
		projID, parseErr := id.Parse(rawProj)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id identifier"))
			return
		}
		if !allProjects {
			if _, ok := allowedMap[projID]; !ok {
				httpx.WriteError(w, httpx.NotFound("project not found"))
				return
			}
		}
		clauses = append(clauses, "i.project_id = "+addArg(projID))
	}

	pUser := addArg(principal.UserID)
	switch scope {
	case "assigned":
		clauses = append(clauses, "i.assignee_id = "+pUser)
	case "created":
		clauses = append(clauses, "i.reporter_id = "+pUser)
	case "subscribed":
		clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM issue_watchers iw WHERE iw.issue_id = i.id AND iw.user_id = %s)", pUser))
	case "all":
		clauses = append(clauses, fmt.Sprintf(
			"(i.assignee_id = %s OR i.reporter_id = %s OR EXISTS (SELECT 1 FROM issue_watchers iw WHERE iw.issue_id = i.id AND iw.user_id = %s))",
			pUser, pUser, pUser,
		))
	}

	if rawSG := strings.TrimSpace(q.Get("state_group")); rawSG != "" {
		sgs, sgErr := parseCSVAllowlist(rawSG, validStateGroups, "INVALID_STATE_GROUP", "invalid state_group value")
		if sgErr != nil {
			httpx.WriteError(w, sgErr)
			return
		}
		if len(sgs) > 0 {
			clauses = append(clauses, "s.state_group = ANY("+addArg(sgs)+")")
		}
	}

	if rawPrio := strings.TrimSpace(q.Get("priority")); rawPrio != "" {
		prios, pErr := parseCSVAllowlist(rawPrio, validPriorities, "INVALID_PRIORITY", "invalid priority value")
		if pErr != nil {
			httpx.WriteError(w, pErr)
			return
		}
		if len(prios) > 0 {
			clauses = append(clauses, "i.priority = ANY("+addArg(prios)+")")
		}
	}

	if rawDue := strings.TrimSpace(q.Get("due_before")); rawDue != "" {
		if _, parseErr := time.Parse(dateLayout, rawDue); parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "due_before must be in YYYY-MM-DD format"))
			return
		}
		clauses = append(clauses, "i.due_date IS NOT NULL AND i.due_date <= "+addArg(rawDue)+"::date")
	}

	search := strings.TrimSpace(q.Get("search"))
	if search == "" {
		search = strings.TrimSpace(q.Get("q"))
	}
	if search != "" {
		pSearch := addArg(search)
		pLike := addArg("%" + escapeLikePattern(search) + "%")
		clauses = append(clauses, fmt.Sprintf(
			`(i.search_vec @@ plainto_tsquery('simple', %s) OR i.identifier ILIKE %s ESCAPE '\' OR i.title ILIKE %s ESCAPE '\')`,
			pSearch, pLike, pLike,
		))
	}

	whereSQL := strings.Join(clauses, " AND ")

	var orderBy string
	switch strings.TrimSpace(q.Get("sort")) {
	case "due_date":
		orderBy = "i.due_date ASC NULLS LAST, i.updated_at DESC"
	case "priority":
		orderBy = "CASE i.priority WHEN 'urgent' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 WHEN 'low' THEN 4 ELSE 5 END ASC, i.due_date ASC NULLS LAST, i.updated_at DESC"
	case "created_desc":
		orderBy = "i.created_at DESC, i.id DESC"
	default:
		orderBy = "i.updated_at DESC, i.id DESC"
	}

	countSQL := `
		SELECT COUNT(*)
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE ` + whereSQL
	var total int64
	if err := h.db.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	pLimit := addArg(limit)
	pOffset := addArg(offset)
	querySQL := fmt.Sprintf(`
		SELECT
			i.id, i.workspace_id, i.project_id, p.name, p.identifier,
			i.sequence_id, i.identifier, i.title, i.state_id,
			i.priority, i.assignee_id, i.reporter_id,
			i.start_date, i.due_date, i.estimate, i.created_at, i.updated_at,
			s.id, s.name, s.color, s.state_group,
			u.id, u.name, u.email, u.avatar_color
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN states s ON s.id = i.state_id
		LEFT JOIN users u ON u.id = i.assignee_id
		WHERE %s
		ORDER BY %s
		LIMIT %s OFFSET %s
	`, whereSQL, orderBy, pLimit, pOffset)

	rows, err := h.db.Query(ctx, querySQL, args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]MyIssueItem, 0)
	for rows.Next() {
		var (
			item      MyIssueItem
			startDate *time.Time
			dueDate   *time.Time
			aID       *uuid.UUID
			aName     *string
			aEmail    *string
			aColor    *string
		)
		if scanErr := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.ProjectID, &item.ProjectName, &item.ProjectIdentifier,
			&item.SequenceID, &item.Identifier, &item.Title, &item.StateID,
			&item.Priority, &item.AssigneeID, &item.ReporterID,
			&startDate, &dueDate, &item.Estimate, &item.CreatedAt, &item.UpdatedAt,
			&item.State.ID, &item.State.Name, &item.State.Color, &item.State.StateGroup,
			&aID, &aName, &aEmail, &aColor,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		item.StartDate = formatDatePtr(startDate)
		item.DueDate = formatDatePtr(dueDate)
		if aID != nil {
			item.Assignee = &UserSummary{
				ID:          *aID,
				Name:        derefString(aName),
				Email:       derefString(aEmail),
				AvatarColor: derefString(aColor),
			}
		}
		item.Labels = make([]LabelSummary, 0)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := h.enrichLabels(ctx, items); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

func (h *Handler) enrichLabels(ctx context.Context, items []MyIssueItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(items))
	idx := make(map[uuid.UUID]int, len(items))
	for i := range items {
		ids[i] = items[i].ID
		idx[items[i].ID] = i
	}
	rows, err := h.db.Query(ctx, `
		SELECT il.issue_id, l.id, l.name, l.color
		FROM issue_labels il
		JOIN labels l ON l.id = il.label_id
		WHERE il.issue_id = ANY($1)
		ORDER BY l.name ASC
	`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID uuid.UUID
		var l LabelSummary
		if err := rows.Scan(&issueID, &l.ID, &l.Name, &l.Color); err != nil {
			return err
		}
		if i, ok := idx[issueID]; ok {
			items[i].Labels = append(items[i].Labels, l)
		}
	}
	return rows.Err()
}

func ensureProjectLabels(ctx context.Context, tx pgx.Tx, projID uuid.UUID, labelIDs []uuid.UUID) error {
	if len(labelIDs) == 0 {
		return nil
	}
	var count int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM labels WHERE project_id = $1 AND id = ANY($2)
	`, projID, labelIDs).Scan(&count); err != nil {
		return err
	}
	if count != len(labelIDs) {
		return httpx.BadRequest("INVALID_LABEL", "one or more labels do not belong to this project")
	}
	return nil
}

func (h *Handler) BulkMutate(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	projID, err := httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	access, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.CanRead {
		httpx.WriteError(w, httpx.NotFound("project not found"))
		return
	}
	if !access.CanWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient project permissions"))
		return
	}
	var archived bool
	if err := h.db.QueryRow(r.Context(), `SELECT is_archived FROM projects WHERE id = $1 AND workspace_id = $2`, projID, wsID).Scan(&archived); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if archived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "cannot modify resources in an archived project"))
		return
	}

	var req BulkMutationRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueIDs, ok := dedupeUUIDs(req.IssueIDs)
	if !ok {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ISSUE_ID", "issue_ids cannot contain nil UUID"))
		return
	}
	if len(issueIDs) == 0 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ISSUE_IDS", "issue_ids must not be empty"))
		return
	}
	if len(issueIDs) > maxBulkIssues {
		httpx.WriteError(w, httpx.BadRequest("TOO_MANY_ISSUES", fmt.Sprintf("bulk mutation supports at most %d issues per request", maxBulkIssues)))
		return
	}

	var (
		priorityVal    *string
		dueDateVal     *string
		addLabelIDs    []uuid.UUID
		removeLabelIDs []uuid.UUID
	)
	if !req.Delete {
		if req.Priority != nil {
			p := strings.TrimSpace(*req.Priority)
			if !validPriorities[p] {
				httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid priority value"))
				return
			}
			priorityVal = &p
		}
		if req.DueDate.Set && req.DueDate.Value != nil {
			trimmed := strings.TrimSpace(*req.DueDate.Value)
			if trimmed != "" {
				if _, parseErr := time.Parse(dateLayout, trimmed); parseErr != nil {
					httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "due_date must be in YYYY-MM-DD format"))
					return
				}
				dueDateVal = &trimmed
			}
		}
		if len(req.AddLabelIDs) > 0 {
			addLabelIDs, ok = dedupeUUIDs(req.AddLabelIDs)
			if !ok {
				httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL_ID", "add_label_ids cannot contain nil UUID"))
				return
			}
		}
		if len(req.RemoveLabelIDs) > 0 {
			removeLabelIDs, ok = dedupeUUIDs(req.RemoveLabelIDs)
			if !ok {
				httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL_ID", "remove_label_ids cannot contain nil UUID"))
				return
			}
		}
		hasChange := req.StateID != nil || priorityVal != nil || req.AssigneeID.Set ||
			req.DueDate.Set || len(addLabelIDs) > 0 || len(removeLabelIDs) > 0 ||
			req.CycleID != nil || req.ModuleID != nil
		if !hasChange {
			httpx.WriteError(w, httpx.BadRequest("NO_CHANGES", "at least one mutation field must be specified"))
			return
		}
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock target issues in deterministic order and verify all belong to this project & workspace.
	rows, err := tx.Query(ctx, `
		SELECT id FROM issues
		WHERE workspace_id = $1 AND project_id = $2 AND id = ANY($3)
		ORDER BY id ASC
		FOR UPDATE
	`, wsID, projID, issueIDs)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	matched := make([]uuid.UUID, 0, len(issueIDs))
	for rows.Next() {
		var iid uuid.UUID
		if scanErr := rows.Scan(&iid); scanErr != nil {
			rows.Close()
			httpx.WriteError(w, scanErr)
			return
		}
		matched = append(matched, iid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(matched) != len(issueIDs) {
		httpx.WriteError(w, httpx.NotFound("one or more issues were not found in this project"))
		return
	}

	if req.Delete {
		// Remove issue-only attachments first (attachments.issue_id is ON DELETE SET NULL).
		attRows, attErr := tx.Query(ctx, `
			DELETE FROM attachments
			WHERE workspace_id = $1 AND issue_id = ANY($2) AND page_id IS NULL
			RETURNING storage_backend, storage_bucket, storage_key
		`, wsID, matched)
		if attErr != nil {
			httpx.WriteError(w, attErr)
			return
		}
		var storageRefs []storage.ObjectRef
		for attRows.Next() {
			var ref storage.ObjectRef
			if scanErr := attRows.Scan(&ref.Backend, &ref.Bucket, &ref.Key); scanErr != nil {
				attRows.Close()
				httpx.WriteError(w, scanErr)
				return
			}
			storageRefs = append(storageRefs, ref)
		}
		attRows.Close()
		if err := attRows.Err(); err != nil {
			httpx.WriteError(w, err)
			return
		}
		tag, delErr := tx.Exec(ctx, `
			DELETE FROM issues WHERE workspace_id = $1 AND project_id = $2 AND id = ANY($3)
		`, wsID, projID, matched)
		if delErr != nil {
			httpx.WriteError(w, delErr)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			httpx.WriteError(w, err)
			return
		}
		h.deleteStoredRefs(ctx, storageRefs)
		h.invalidateProjectMetaCache(ctx, projID)
		h.broker.Publish(ctx, realtime.Event{
			Type:        "issue.bulk_deleted",
			WorkspaceID: wsID,
			ProjectID:   &projID,
		})
		httpx.WriteJSON(w, http.StatusOK, BulkMutationResponse{
			Updated:  0,
			Deleted:  int(tag.RowsAffected()),
			IssueIDs: matched,
		})
		return
	}

	// Validate foreign keys inside the same transaction.
	changedFields := make(map[string]any)
	if req.StateID != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM states WHERE id = $1 AND project_id = $2)`, *req.StateID, projID).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATE", "state does not belong to this project"))
			return
		}
		changedFields["state_id"] = *req.StateID
	}
	if req.AssigneeID.Set && req.AssigneeID.Value != nil {
		var (
			wsRole    string
			isPrivate bool
			projRole  *string
		)
		err := tx.QueryRow(ctx, `
			SELECT wm.role, p.is_private, pm.role
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			JOIN projects p ON p.id = $3 AND p.workspace_id = $1
			LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
		`, wsID, *req.AssigneeID.Value, projID).Scan(&wsRole, &isPrivate, &projRole)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_ASSIGNEE", "assignee is not an active member with access to this project"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		if !hasProjectReadAccess(wsRole, isPrivate, projRole) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ASSIGNEE", "assignee is not an active member with access to this project"))
			return
		}
		changedFields["assignee_id"] = *req.AssigneeID.Value
	} else if req.AssigneeID.Set {
		changedFields["assignee_id"] = nil
	}
	if err := ensureProjectLabels(ctx, tx, projID, addLabelIDs); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := ensureProjectLabels(ctx, tx, projID, removeLabelIDs); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.CycleID != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cycles WHERE id = $1 AND project_id = $2)`, *req.CycleID, projID).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_CYCLE", "cycle does not belong to this project"))
			return
		}
		changedFields["cycle_id"] = *req.CycleID
	}
	if req.ModuleID != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM modules WHERE id = $1 AND project_id = $2)`, *req.ModuleID, projID).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MODULE", "module does not belong to this project"))
			return
		}
		changedFields["module_id"] = *req.ModuleID
	}

	// Build scalar UPDATE on issues.
	sets := make([]string, 0, 5)
	updateArgs := make([]any, 0, 8)
	addUpdArg := func(v any) string {
		updateArgs = append(updateArgs, v)
		return fmt.Sprintf("$%d", len(updateArgs))
	}
	if req.StateID != nil {
		sets = append(sets, "state_id = "+addUpdArg(*req.StateID))
	}
	if priorityVal != nil {
		sets = append(sets, "priority = "+addUpdArg(*priorityVal))
		changedFields["priority"] = *priorityVal
	}
	if req.AssigneeID.Set {
		if req.AssigneeID.Value != nil {
			sets = append(sets, "assignee_id = "+addUpdArg(*req.AssigneeID.Value))
		} else {
			sets = append(sets, "assignee_id = NULL")
		}
	}
	if req.DueDate.Set {
		if dueDateVal != nil {
			sets = append(sets, "due_date = "+addUpdArg(*dueDateVal)+"::date")
			changedFields["due_date"] = *dueDateVal
		} else {
			sets = append(sets, "due_date = NULL")
			changedFields["due_date"] = nil
		}
	}
	sets = append(sets, "updated_at = NOW()")

	pWs := addUpdArg(wsID)
	pProj := addUpdArg(projID)
	pIDs := addUpdArg(matched)
	updateSQL := fmt.Sprintf(
		"UPDATE issues SET %s WHERE workspace_id = %s AND project_id = %s AND id = ANY(%s)",
		strings.Join(sets, ", "), pWs, pProj, pIDs,
	)
	if _, err := tx.Exec(ctx, updateSQL, updateArgs...); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if len(removeLabelIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM issue_labels WHERE issue_id = ANY($1) AND label_id = ANY($2)
		`, matched, removeLabelIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
		changedFields["remove_label_ids"] = removeLabelIDs
	}
	if len(addLabelIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_labels (issue_id, label_id)
			SELECT i, l
			FROM UNNEST($1::uuid[]) AS i
			CROSS JOIN UNNEST($2::uuid[]) AS l
			ON CONFLICT DO NOTHING
		`, matched, addLabelIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
		changedFields["add_label_ids"] = addLabelIDs
	}
	if req.CycleID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO cycle_issues (cycle_id, issue_id)
			SELECT $1, i
			FROM UNNEST($2::uuid[]) AS i
			ON CONFLICT DO NOTHING
		`, *req.CycleID, matched); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if req.ModuleID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO module_issues (module_id, issue_id)
			SELECT $1, i
			FROM UNNEST($2::uuid[]) AS i
			ON CONFLICT DO NOTHING
		`, *req.ModuleID, matched); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	metaJSON, err := json.Marshal(changedFields)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	activityIDs := make([]uuid.UUID, len(matched))
	for i := range matched {
		activityIDs[i] = id.New()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
		SELECT a_id, i_id, $3, 'issue.bulk_updated', 'bulk', $4::jsonb
		FROM UNNEST($1::uuid[], $2::uuid[]) AS t(a_id, i_id)
	`, activityIDs, matched, principal.UserID, metaJSON); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.bulk_updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
	})
	httpx.WriteJSON(w, http.StatusOK, BulkMutationResponse{
		Updated:  len(matched),
		Deleted:  0,
		IssueIDs: matched,
	})
}
