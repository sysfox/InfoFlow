package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	dateLayout       = "2006-01-02"
	maxIssueTitleLen = 500
)

var (
	getProjectAccessFn  = auth.GetProjectAccess
	isProjectArchivedFn = func(ctx context.Context, pool *db.Manager, wsID, projID uuid.UUID) (bool, error) {
		var archived bool
		err := pool.QueryRow(ctx, `SELECT is_archived FROM projects WHERE id = $1 AND workspace_id = $2`, projID, wsID).Scan(&archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, httpx.NotFound("project not found")
		}
		return archived, err
	}
)

const issueAncestorCycleSQL = `
	WITH RECURSIVE ancestors (id, parent_id) AS (
		SELECT id, parent_id FROM issues WHERE id = $1 AND project_id = $3
		UNION ALL
		SELECT i.id, i.parent_id FROM issues i
		JOIN ancestors a ON a.parent_id = i.id
		WHERE i.project_id = $3
	) CYCLE id SET is_cycle USING path
	SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = $2 OR is_cycle)
`

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

var validStateGroups = map[string]bool{
	"backlog":   true,
	"unstarted": true,
	"started":   true,
	"completed": true,
	"cancelled": true,
}

func parseCSVFilter(raw string, allowed map[string]bool, code, msg string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		if !allowed[v] {
			return nil, httpx.BadRequest(code, msg)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, httpx.BadRequest(code, msg)
	}
	return out, nil
}

func parseBoolQueryFilter(raw, param string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, httpx.BadRequest("INVALID_FILTER", "invalid "+param+" value (expected true or false)")
	}
}

type Handler struct {
	db            *db.Manager
	redis         *redisx.Client
	broker        *realtime.Broker
	store         storage.ObjectStore
	svc           storage.Service
	signingSecret string
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
}

func (h *Handler) WithRedis(rdb *redisx.Client) *Handler {
	h.redis = rdb
	return h
}

func (h *Handler) WithStorage(store storage.ObjectStore) *Handler {
	h.store = store
	return h
}

func (h *Handler) WithStorageService(svc storage.Service) *Handler {
	h.svc = svc
	return h
}

func (h *Handler) WithSigningSecret(secret string) *Handler {
	h.signingSecret = secret
	return h
}

func projectMetaCacheKey(projID uuid.UUID) string {
	return "if:cache:proj:" + projID.String() + ":meta"
}

func (h *Handler) invalidateProjectMetaCache(ctx context.Context, projID uuid.UUID) {
	if h.redis != nil {
		h.redis.Del(ctx, projectMetaCacheKey(projID))
	}
}

func orderedUUIDPair(a, b uuid.UUID) []uuid.UUID {
	if bytes.Compare(a[:], b[:]) <= 0 {
		return []uuid.UUID{a, b}
	}
	return []uuid.UUID{b, a}
}

func deleteStoredKeys(ctx context.Context, store storage.ObjectStore, keys []string) {
	if store == nil || len(keys) == 0 {
		return
	}
	refs := make([]storage.ObjectRef, 0, len(keys))
	for _, key := range keys {
		refs = append(refs, storage.ObjectRef{Backend: storage.BackendLocal, Key: key})
	}
	deleteStoredRefs(ctx, store, nil, refs)
}

func deleteStoredRefs(ctx context.Context, store storage.ObjectStore, svc storage.Service, refs []storage.ObjectRef) {
	if (store == nil && svc == nil) || len(refs) == 0 {
		return
	}
	for _, ref := range refs {
		if ref.Backend == "" {
			ref.Backend = storage.BackendLocal
		}
		var err error
		if svc != nil && (ref.Backend == storage.BackendS3 || store == nil) {
			err = svc.DeleteObject(ctx, ref)
		} else if store != nil && ref.Backend == storage.BackendLocal {
			err = store.Delete(ctx, ref.Key)
		}
		if err != nil {
			slog.Warn("failed to remove orphaned attachment object", "storage_backend", ref.Backend, "storage_key", ref.Key, "err", err)
		}
	}
}

func (h *Handler) requireProjectAccess(r *http.Request, write bool) (wsID, projID uuid.UUID, principal auth.Principal, access auth.ProjectAccess, err error) {
	wsID, err = httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, access, err
	}
	projID, err = httpx.ParseUUIDParam(r, "projId")
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, access, err
	}
	principal = auth.MustPrincipal(r.Context())
	access, err = getProjectAccessFn(r.Context(), h.db, wsID, projID, principal.UserID)
	if err != nil {
		return uuid.Nil, uuid.Nil, principal, access, err
	}
	if !access.CanRead {
		return uuid.Nil, uuid.Nil, principal, access, httpx.NotFound("project not found")
	}
	if write && !access.CanWrite {
		return uuid.Nil, uuid.Nil, principal, access, httpx.Forbidden("FORBIDDEN", "insufficient project permissions")
	}
	if write {
		archived, archErr := isProjectArchivedFn(r.Context(), h.db, wsID, projID)
		if archErr != nil {
			return uuid.Nil, uuid.Nil, principal, access, archErr
		}
		if archived {
			return uuid.Nil, uuid.Nil, principal, access, httpx.Conflict("PROJECT_ARCHIVED", "cannot modify resources in an archived project")
		}
	}
	return wsID, projID, principal, access, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, _, err := h.requireProjectAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 200, 500)
	q := r.URL.Query()

	clauses := []string{"i.workspace_id = $1", "i.project_id = $2"}
	args := []any{wsID, projID}
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if raw := strings.TrimSpace(q.Get("state_id")); raw != "" {
		stateID, parseErr := id.Parse(raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid state_id identifier"))
			return
		}
		clauses = append(clauses, "i.state_id = "+addArg(stateID))
	}

	if raw := strings.TrimSpace(q.Get("priority")); raw != "" {
		priorities, parseErr := parseCSVFilter(raw, validPriorities, "INVALID_PRIORITY", "invalid priority value")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		if len(priorities) == 1 {
			clauses = append(clauses, "i.priority = "+addArg(priorities[0]))
		} else {
			clauses = append(clauses, "i.priority = ANY("+addArg(priorities)+")")
		}
	}

	if raw := strings.TrimSpace(q.Get("state_group")); raw != "" {
		groups, parseErr := parseCSVFilter(raw, validStateGroups, "INVALID_STATE_GROUP", "invalid state_group value")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		if len(groups) == 1 {
			p := addArg(groups[0])
			clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM states sf WHERE sf.id = i.state_id AND sf.state_group = %s)", p))
		} else {
			p := addArg(groups)
			clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM states sf WHERE sf.id = i.state_id AND sf.state_group = ANY(%s))", p))
		}
	}

	if raw := strings.TrimSpace(q.Get("due_before")); raw != "" {
		d, parseErr := time.Parse(dateLayout, raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "invalid due_before date (expected YYYY-MM-DD)"))
			return
		}
		clauses = append(clauses, "i.due_date <= "+addArg(d))
	}

	if raw := strings.TrimSpace(q.Get("due_after")); raw != "" {
		d, parseErr := time.Parse(dateLayout, raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "invalid due_after date (expected YYYY-MM-DD)"))
			return
		}
		clauses = append(clauses, "i.due_date >= "+addArg(d))
	}

	if raw := strings.TrimSpace(q.Get("overdue")); raw != "" {
		overdue, parseErr := parseBoolQueryFilter(raw, "overdue")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		if overdue {
			today := time.Now().UTC().Format(dateLayout)
			pToday := addArg(today)
			clauses = append(clauses, fmt.Sprintf(
				"i.due_date IS NOT NULL AND i.due_date < %s AND EXISTS (SELECT 1 FROM states so WHERE so.id = i.state_id AND so.state_group NOT IN ('completed', 'cancelled'))",
				pToday,
			))
		}
	}

	if raw := strings.TrimSpace(q.Get("missing_due")); raw != "" {
		missingDue, parseErr := parseBoolQueryFilter(raw, "missing_due")
		if parseErr != nil {
			httpx.WriteError(w, parseErr)
			return
		}
		if missingDue {
			clauses = append(clauses, "i.due_date IS NULL")
		}
	}

	if raw := strings.TrimSpace(q.Get("assignee_id")); raw != "" {
		if raw == "unassigned" {
			clauses = append(clauses, "i.assignee_id IS NULL")
		} else {
			assigneeID, parseErr := id.Parse(raw)
			if parseErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid assignee_id identifier"))
				return
			}
			clauses = append(clauses, "i.assignee_id = "+addArg(assigneeID))
		}
	}

	if raw := strings.TrimSpace(q.Get("label_id")); raw != "" {
		labelID, parseErr := id.Parse(raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid label_id identifier"))
			return
		}
		p := addArg(labelID)
		clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM issue_labels il WHERE il.issue_id = i.id AND il.label_id = %s)", p))
	}

	if raw := strings.TrimSpace(q.Get("cycle_id")); raw != "" {
		cycleID, parseErr := id.Parse(raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid cycle_id identifier"))
			return
		}
		p := addArg(cycleID)
		clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM cycle_issues ci WHERE ci.issue_id = i.id AND ci.cycle_id = %s)", p))
	}

	if raw := strings.TrimSpace(q.Get("module_id")); raw != "" {
		moduleID, parseErr := id.Parse(raw)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid module_id identifier"))
			return
		}
		p := addArg(moduleID)
		clauses = append(clauses, fmt.Sprintf("EXISTS (SELECT 1 FROM module_issues mi WHERE mi.issue_id = i.id AND mi.module_id = %s)", p))
	}

	if raw := strings.TrimSpace(q.Get("parent_id")); raw != "" {
		if raw == "root" {
			clauses = append(clauses, "i.parent_id IS NULL")
		} else {
			parentID, parseErr := id.Parse(raw)
			if parseErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid parent_id identifier"))
				return
			}
			clauses = append(clauses, "i.parent_id = "+addArg(parentID))
		}
	}

	if search := strings.TrimSpace(q.Get("q")); search != "" {
		pSearch := addArg(search)
		pLike := addArg("%" + escapeLikePattern(search) + "%")
		clauses = append(clauses, fmt.Sprintf(
			`(i.search_vec @@ plainto_tsquery('simple', %s) OR i.identifier ILIKE %s ESCAPE '\' OR i.title ILIKE %s ESCAPE '\' OR i.description ILIKE %s ESCAPE '\')`,
			pSearch, pLike, pLike, pLike,
		))
	}

	whereSQL := strings.Join(clauses, " AND ")

	var orderBy string
	switch strings.TrimSpace(q.Get("sort")) {
	case "created_desc":
		orderBy = `i.created_at DESC, i.sequence_id DESC`
	case "updated_desc":
		orderBy = `i.updated_at DESC, i.sequence_id DESC`
	case "priority":
		orderBy = `CASE i.priority WHEN 'urgent' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 WHEN 'low' THEN 4 ELSE 5 END ASC, i.position COLLATE "C" ASC, i.sequence_id ASC`
	case "due_date":
		orderBy = `i.due_date ASC NULLS LAST, i.position COLLATE "C" ASC, i.sequence_id ASC`
	case "sequence_desc":
		orderBy = `i.sequence_id DESC`
	default:
		orderBy = `i.position COLLATE "C" ASC, i.sequence_id ASC`
	}

	ctx := r.Context()
	var total int64
	if err := h.db.QueryRow(ctx, "SELECT COUNT(*) FROM issues i WHERE "+whereSQL, args...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	pLimit := addArg(limit)
	pOffset := addArg(offset)
	querySQL := fmt.Sprintf(`
		SELECT
			i.id, i.workspace_id, i.project_id, i.sequence_id, i.identifier,
			i.title, i.description, i.state_id, i.priority, i.assignee_id,
			i.reporter_id, i.parent_id, i.position, i.start_date, i.due_date,
			i.estimate, i.created_at, i.updated_at,
			s.id, s.name, s.color, s.state_group,
			u.id, u.name, u.email, u.avatar_color,
			u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
		FROM issues i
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

	items := make([]Issue, 0)
	for rows.Next() {
		item, scanErr := scanIssueRowWithAvatar(ctx, rows, h.svc, h.signingSecret)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := h.enrichIssues(ctx, items); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req CreateIssueRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "title is required"))
		return
	}
	if utf8.RuneCountInString(title) > maxIssueTitleLen {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", fmt.Sprintf("title must be at most %d characters", maxIssueTitleLen)))
		return
	}
	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = "none"
	}
	if !validPriorities[priority] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid priority value"))
		return
	}
	if req.Estimate != nil && *req.Estimate < 0 {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "estimate must be non-negative"))
		return
	}

	startDate, err := parseOptionalDate(req.StartDate)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "start_date must be YYYY-MM-DD"))
		return
	}
	dueDate, err := parseOptionalDate(req.DueDate)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "due_date must be YYYY-MM-DD"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var seq int
	var projKey string
	err = tx.QueryRow(ctx, `
		UPDATE projects
		SET issue_counter = issue_counter + 1, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING issue_counter, identifier
	`, projID, wsID).Scan(&seq, &projKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	identifier := fmt.Sprintf("%s-%d", projKey, seq)

	var stateID uuid.UUID
	if req.StateID != nil {
		err = tx.QueryRow(ctx, `SELECT id FROM states WHERE id = $1 AND project_id = $2`, *req.StateID, projID).Scan(&stateID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_STATE", "state does not belong to this project"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	} else {
		err = tx.QueryRow(ctx, `
			SELECT id FROM states
			WHERE project_id = $1
			ORDER BY is_default DESC, position COLLATE "C" ASC
			LIMIT 1
		`, projID).Scan(&stateID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("NO_STATES", "project has no workflow states"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	}

	if req.AssigneeID != nil {
		if err := ensureWorkspaceMember(ctx, tx, wsID, *req.AssigneeID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if req.ParentID != nil {
		var exists bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2)`, *req.ParentID, projID).Scan(&exists)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "parent issue does not belong to this project"))
			return
		}
	}

	var maxPos string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(position COLLATE "C"), '') FROM issues WHERE project_id = $1 AND state_id = $2`, projID, stateID).Scan(&maxPos); err != nil {
		httpx.WriteError(w, err)
		return
	}
	position := PositionBetween(maxPos, "")

	issueID := id.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO issues (
			id, workspace_id, project_id, sequence_id, identifier,
			title, description, state_id, priority, assignee_id,
			reporter_id, parent_id, position, start_date, due_date, estimate
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16
		)
	`,
		issueID, wsID, projID, seq, identifier,
		title, req.Description, stateID, priority, req.AssigneeID,
		principal.UserID, req.ParentID, position, startDate, dueDate, req.Estimate,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if len(req.LabelIDs) > 0 {
		labelIDs := dedupeUUIDs(req.LabelIDs)
		if err := ensureProjectLabels(ctx, tx, projID, labelIDs); err != nil {
			httpx.WriteError(w, err)
			return
		}
		for _, lid := range labelIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, issueID, lid); err != nil {
				httpx.WriteError(w, err)
				return
			}
		}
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
		if _, err := tx.Exec(ctx, `INSERT INTO cycle_issues (cycle_id, issue_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, *req.CycleID, issueID); err != nil {
			httpx.WriteError(w, err)
			return
		}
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
		if _, err := tx.Exec(ctx, `INSERT INTO module_issues (module_id, issue_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, *req.ModuleID, issueID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := addIssueWatcher(ctx, tx, issueID, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := insertActivity(ctx, tx, issueID, &principal.UserID, "issue.created", "", nil, map[string]any{
		"identifier": identifier,
		"title":      title,
		"state_id":   stateID,
		"priority":   priority,
	}); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.invalidateProjectMetaCache(ctx, projID)
	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	created, err := h.loadIssue(ctx, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.afterIssueCreated(ctx, wsID, projID, issueID, principal.UserID, created.Identifier, title, req.Description, stateID, priority, req.AssigneeID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, _, err := h.requireProjectAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	item, err := h.loadIssue(ctx, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	subIssues, err := h.loadSubIssues(ctx, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	attachments, err := h.loadAttachments(ctx, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.SetETag(w, httpx.WeakETag(item.ID.String(), item.UpdatedAt))
	httpx.WriteJSON(w, http.StatusOK, IssueDetail{
		Issue:       item,
		SubIssues:   subIssues,
		Attachments: attachments,
	})
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req UpdateIssueRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.ParentID.Set && req.ParentID.Value != nil && *req.ParentID.Value == issueID {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "an issue cannot be its own parent"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	// Lock child and target parent in deterministic UUID order to prevent concurrent A->B / B->A cycles & deadlocks.
	if req.ParentID.Set && req.ParentID.Value != nil {
		// Serialize every parent change in this project: row locks on {self, newParent} alone cannot stop
		// disjoint concurrent edits (B->A, D->C, then A->D and C->B) from closing a cycle.
		if _, lockErr := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "issue-hierarchy:"+projID.String()); lockErr != nil {
			httpx.WriteError(w, lockErr)
			return
		}
		lockRows, lockErr := tx.Query(ctx, `
			SELECT id FROM issues
			WHERE project_id = $1 AND workspace_id = $2 AND id = ANY($3)
			ORDER BY id ASC
			FOR UPDATE
		`, projID, wsID, orderedUUIDPair(issueID, *req.ParentID.Value))
		if lockErr != nil {
			httpx.WriteError(w, lockErr)
			return
		}
		for lockRows.Next() {
		}
		if err := lockRows.Err(); err != nil {
			lockRows.Close()
			httpx.WriteError(w, err)
			return
		}
		lockRows.Close()
	}

	var (
		curTitle      string
		curDesc       string
		curStateID    uuid.UUID
		curPriority   string
		curAssigneeID *uuid.UUID
		curParentID   *uuid.UUID
		curPosition   string
		curStartDate  *time.Time
		curDueDate    *time.Time
		curEstimate   *int16
		curUpdatedAt  time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT title, description, state_id, priority, assignee_id, parent_id, position, start_date, due_date, estimate, updated_at
		FROM issues
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, issueID, projID, wsID).Scan(
		&curTitle, &curDesc, &curStateID, &curPriority, &curAssigneeID,
		&curParentID, &curPosition, &curStartDate, &curDueDate, &curEstimate, &curUpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if preErr := httpx.CheckIfMatch(r, httpx.WeakETag(issueID.String(), curUpdatedAt)); preErr != nil {
		httpx.WriteError(w, preErr)
		return
	}

	newTitle := curTitle
	newDesc := curDesc
	newStateID := curStateID
	newPriority := curPriority
	newAssigneeID := curAssigneeID
	newParentID := curParentID
	newPosition := curPosition
	newStartDate := curStartDate
	newDueDate := curDueDate
	newEstimate := curEstimate

	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if trimmed == "" {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "title cannot be empty"))
			return
		}
		if utf8.RuneCountInString(trimmed) > maxIssueTitleLen {
			httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", fmt.Sprintf("title must be at most %d characters", maxIssueTitleLen)))
			return
		}
		newTitle = trimmed
	}

	if req.Description != nil {
		newDesc = *req.Description
	}

	if req.StateID != nil && *req.StateID != curStateID {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM states WHERE id = $1 AND project_id = $2)`, *req.StateID, projID).Scan(&exists); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if !exists {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATE", "state does not belong to this project"))
			return
		}
		newStateID = *req.StateID

		var maxPos string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(position COLLATE "C"), '') FROM issues WHERE project_id = $1 AND state_id = $2`, projID, newStateID).Scan(&maxPos); err != nil {
			httpx.WriteError(w, err)
			return
		}
		newPosition = PositionBetween(maxPos, "")
	}

	if req.Priority != nil {
		p := strings.TrimSpace(*req.Priority)
		if !validPriorities[p] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "invalid priority value"))
			return
		}
		newPriority = p
	}

	if req.AssigneeID.Set {
		if req.AssigneeID.Value != nil {
			if err := ensureWorkspaceMember(ctx, tx, wsID, *req.AssigneeID.Value); err != nil {
				httpx.WriteError(w, err)
				return
			}
			v := *req.AssigneeID.Value
			newAssigneeID = &v
		} else {
			newAssigneeID = nil
		}
	}

	if req.ParentID.Set {
		if req.ParentID.Value != nil {
			pid := *req.ParentID.Value
			if pid == issueID {
				httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "an issue cannot be its own parent"))
				return
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2)`, pid, projID).Scan(&exists); err != nil {
				httpx.WriteError(w, err)
				return
			}
			if !exists {
				httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "parent issue does not belong to this project"))
				return
			}
			var createsCycle bool
			if err := tx.QueryRow(ctx, issueAncestorCycleSQL, pid, issueID, projID).Scan(&createsCycle); err != nil {
				httpx.WriteError(w, err)
				return
			}
			if createsCycle {
				httpx.WriteError(w, httpx.BadRequest("PARENT_CYCLE", "parent assignment would create a cycle"))
				return
			}
			newParentID = &pid
		} else {
			newParentID = nil
		}
	}

	if req.StartDate.Set {
		parsed, parseErr := parseOptionalDate(req.StartDate.Value)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "start_date must be YYYY-MM-DD"))
			return
		}
		newStartDate = parsed
	}

	if req.DueDate.Set {
		parsed, parseErr := parseOptionalDate(req.DueDate.Value)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DATE", "due_date must be YYYY-MM-DD"))
			return
		}
		newDueDate = parsed
	}

	if req.Estimate.Set {
		if req.Estimate.Value != nil {
			if *req.Estimate.Value < 0 {
				httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "estimate must be non-negative"))
				return
			}
			v := *req.Estimate.Value
			newEstimate = &v
		} else {
			newEstimate = nil
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE issues
		SET title = $1, description = $2, state_id = $3, priority = $4,
		    assignee_id = $5, parent_id = $6, position = $7,
		    start_date = $8, due_date = $9, estimate = $10, updated_at = NOW()
		WHERE id = $11 AND project_id = $12 AND workspace_id = $13
	`,
		newTitle, newDesc, newStateID, newPriority,
		newAssigneeID, newParentID, newPosition,
		newStartDate, newDueDate, newEstimate,
		issueID, projID, wsID,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.LabelIDs != nil {
		labelIDs := dedupeUUIDs(*req.LabelIDs)
		if len(labelIDs) > 0 {
			if err := ensureProjectLabels(ctx, tx, projID, labelIDs); err != nil {
				httpx.WriteError(w, err)
				return
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM issue_labels WHERE issue_id = $1`, issueID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		for _, lid := range labelIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES ($1, $2)`, issueID, lid); err != nil {
				httpx.WriteError(w, err)
				return
			}
		}
	}

	// Record activities for tracked field changes.
	if newTitle != curTitle {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "issue.updated", "title", curTitle, newTitle); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if newStateID != curStateID {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "state.changed", "state_id", curStateID, newStateID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if newPriority != curPriority {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "priority.changed", "priority", curPriority, newPriority); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if !equalUUIDPtr(curAssigneeID, newAssigneeID) {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "assignee.changed", "assignee_id", curAssigneeID, newAssigneeID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	oldDueStr := formatDatePtr(curDueDate)
	newDueStr := formatDatePtr(newDueDate)
	if !equalStringPtr(oldDueStr, newDueStr) {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "due_date.changed", "due_date", oldDueStr, newDueStr); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if !equalInt16Ptr(curEstimate, newEstimate) {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "estimate.changed", "estimate", curEstimate, newEstimate); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if newStateID != curStateID {
		h.invalidateProjectMetaCache(ctx, projID)
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	updated, err := h.loadIssue(ctx, wsID, projID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.afterIssueUpdated(ctx, wsID, projID, issueID, principal.UserID, updated.Identifier, newTitle, curDesc, newDesc, curStateID, newStateID, curPriority, newPriority, curAssigneeID, newAssigneeID)
	httpx.SetETag(w, httpx.WeakETag(updated.ID.String(), updated.UpdatedAt))
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var existsID uuid.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id FROM issues
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, issueID, projID, wsID).Scan(&existsID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	// Remove issue-only attachments before deleting the issue (avoiding ON DELETE SET NULL orphans).
	attRows, err := tx.Query(ctx, `
		DELETE FROM attachments
		WHERE workspace_id = $1 AND issue_id = $2 AND page_id IS NULL
		RETURNING storage_backend, storage_bucket, storage_key
	`, wsID, issueID)
	if err != nil {
		httpx.WriteError(w, err)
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
	if err := attRows.Err(); err != nil {
		attRows.Close()
		httpx.WriteError(w, err)
		return
	}
	attRows.Close()

	if _, err := tx.Exec(ctx, `
		DELETE FROM issues
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
	`, issueID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	deleteStoredRefs(ctx, h.store, h.svc, storageRefs)
	h.invalidateProjectMetaCache(ctx, projID)
	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) Move(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req MoveIssueRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.StateID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "state_id is required"))
		return
	}
	if req.AfterIssueID != nil && *req.AfterIssueID == issueID {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NEIGHBOR", "after_issue_id cannot equal the moved issue"))
		return
	}
	if req.BeforeIssueID != nil && *req.BeforeIssueID == issueID {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NEIGHBOR", "before_issue_id cannot equal the moved issue"))
		return
	}
	if req.AfterIssueID != nil && req.BeforeIssueID != nil && *req.AfterIssueID == *req.BeforeIssueID {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NEIGHBOR", "after_issue_id and before_issue_id cannot be the same"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var oldStateID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT state_id FROM issues
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, issueID, projID, wsID).Scan(&oldStateID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("issue not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var stateExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM states WHERE id = $1 AND project_id = $2)`, req.StateID, projID).Scan(&stateExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !stateExists {
		httpx.WriteError(w, httpx.BadRequest("INVALID_STATE", "state does not belong to this project"))
		return
	}

	var afterPos, beforePos string
	if req.AfterIssueID != nil {
		err = tx.QueryRow(ctx, `
			SELECT position FROM issues
			WHERE id = $1 AND project_id = $2 AND state_id = $3
		`, *req.AfterIssueID, projID, req.StateID).Scan(&afterPos)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_NEIGHBOR", "after_issue_id not found in target state"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	}
	if req.BeforeIssueID != nil {
		err = tx.QueryRow(ctx, `
			SELECT position FROM issues
			WHERE id = $1 AND project_id = $2 AND state_id = $3
		`, *req.BeforeIssueID, projID, req.StateID).Scan(&beforePos)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_NEIGHBOR", "before_issue_id not found in target state"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
	}

	if req.AfterIssueID == nil && req.BeforeIssueID == nil {
		// Append to the end of the target column instead of duplicating PositionBetween("", "") == "V".
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(MAX(position COLLATE "C"), '')
			FROM issues
			WHERE project_id = $1 AND state_id = $2 AND id <> $3
		`, projID, req.StateID, issueID).Scan(&afterPos); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if afterPos != "" && beforePos != "" && afterPos >= beforePos {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ORDER", "after_issue_id must precede before_issue_id"))
		return
	}

	newPos := PositionBetween(afterPos, beforePos)

	if _, err := tx.Exec(ctx, `
		UPDATE issues
		SET state_id = $1, position = $2, updated_at = NOW()
		WHERE id = $3 AND project_id = $4 AND workspace_id = $5
	`, req.StateID, newPos, issueID, projID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if NeedsRebalance(newPos) {
		newPos, err = rebalanceColumn(ctx, tx, projID, req.StateID, issueID)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if oldStateID != req.StateID {
		if err := insertActivity(ctx, tx, issueID, &principal.UserID, "state.changed", "state_id", oldStateID, req.StateID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if oldStateID != req.StateID {
		h.invalidateProjectMetaCache(ctx, projID)
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "issue.moved",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	httpx.WriteJSON(w, http.StatusOK, MoveIssueResponse{
		ID:       issueID,
		StateID:  req.StateID,
		Position: newPos,
	})
}

func (h *Handler) ListComments(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, _, err := h.requireProjectAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	ctx := r.Context()
	if err := h.ensureIssueInProject(ctx, wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 200, 500)
	var total int64
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM issue_comments WHERE issue_id = $1`, issueID).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT c.id, c.issue_id, c.author_id, c.body, c.created_at, c.updated_at,
		       u.id, u.name, u.email, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
		FROM issue_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.issue_id = $1
		ORDER BY c.created_at ASC, c.id ASC
		LIMIT $2 OFFSET $3
	`, issueID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	comments := make([]Comment, 0)
	for rows.Next() {
		var c Comment
		var avBackend, avBucket, avKey, avCT string
		if err := rows.Scan(
			&c.ID, &c.IssueID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
			&c.Author.ID, &c.Author.Name, &c.Author.Email, &c.Author.AvatarColor,
			&avBackend, &avBucket, &avKey, &avCT,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		c.Author.AvatarURL = storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, c.Author.ID, avBackend, avBucket, avKey, avCT)
		comments = append(comments, c)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, comments, total, limit, offset)
}

func (h *Handler) CreateComment(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, _, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req CreateCommentRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "body is required"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)`, issueID, projID, wsID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("issue not found"))
		return
	}

	commentID := id.New()
	var c Comment
	err = tx.QueryRow(ctx, `
		INSERT INTO issue_comments (id, issue_id, author_id, body)
		VALUES ($1, $2, $3, $4)
		RETURNING id, issue_id, author_id, body, created_at, updated_at
	`, commentID, issueID, principal.UserID, body).Scan(
		&c.ID, &c.IssueID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var avBackend, avBucket, avKey, avCT string
	if err := tx.QueryRow(ctx, `
		SELECT id, name, email, avatar_color,
		       avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type
		FROM users WHERE id = $1
	`, principal.UserID).
		Scan(&c.Author.ID, &c.Author.Name, &c.Author.Email, &c.Author.AvatarColor, &avBackend, &avBucket, &avKey, &avCT); err != nil {
		httpx.WriteError(w, err)
		return
	}
	c.Author.AvatarURL = storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, c.Author.ID, avBackend, avBucket, avKey, avCT)

	if err := insertActivity(ctx, tx, issueID, &principal.UserID, "comment.created", "comment", nil, map[string]any{
		"comment_id": commentID,
	}); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "comment.created",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	h.afterCommentCreated(ctx, wsID, projID, issueID, commentID, principal.UserID, body)

	httpx.WriteJSON(w, http.StatusCreated, c)
}

func canMutateComment(access auth.ProjectAccess, authorID, principalID uuid.UUID) bool {
	if !access.CanWrite {
		return false
	}
	return authorID == principalID || access.CanAdmin
}

func (h *Handler) UpdateComment(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, access, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req UpdateCommentRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		httpx.WriteError(w, httpx.BadRequest("VALIDATION_ERROR", "body is required"))
		return
	}

	ctx := r.Context()
	var authorID uuid.UUID
	err = h.db.QueryRow(ctx, `
		SELECT c.author_id
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE c.id = $1 AND c.issue_id = $2 AND i.project_id = $3 AND i.workspace_id = $4
	`, commentID, issueID, projID, wsID).Scan(&authorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("comment not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !canMutateComment(access, authorID, principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or a project admin can edit this comment"))
		return
	}

	var c Comment
	var avBackend, avBucket, avKey, avCT string
	err = h.db.QueryRow(ctx, `
		UPDATE issue_comments c
		SET body = $1, updated_at = NOW()
		FROM users u
		WHERE c.id = $2 AND c.issue_id = $3 AND u.id = c.author_id
		RETURNING c.id, c.issue_id, c.author_id, c.body, c.created_at, c.updated_at,
		          u.id, u.name, u.email, u.avatar_color,
		          u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
	`, body, commentID, issueID).Scan(
		&c.ID, &c.IssueID, &c.AuthorID, &c.Body, &c.CreatedAt, &c.UpdatedAt,
		&c.Author.ID, &c.Author.Name, &c.Author.Email, &c.Author.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	c.Author.AvatarURL = storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, c.Author.ID, avBackend, avBucket, avKey, avCT)

	h.broker.Publish(ctx, realtime.Event{
		Type:        "comment.updated",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	httpx.WriteJSON(w, http.StatusOK, c)
}

func (h *Handler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	wsID, projID, principal, access, err := h.requireProjectAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	commentID, err := httpx.ParseUUIDParam(r, "commentId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	var authorID uuid.UUID
	err = h.db.QueryRow(ctx, `
		SELECT c.author_id
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE c.id = $1 AND c.issue_id = $2 AND i.project_id = $3 AND i.workspace_id = $4
	`, commentID, issueID, projID, wsID).Scan(&authorID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("comment not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !canMutateComment(access, authorID, principal.UserID) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only the author or a project admin can delete this comment"))
		return
	}

	if _, err := h.db.Exec(ctx, `DELETE FROM issue_comments WHERE id = $1 AND issue_id = $2`, commentID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.broker.Publish(ctx, realtime.Event{
		Type:        "comment.deleted",
		WorkspaceID: wsID,
		ProjectID:   &projID,
		EntityID:    &issueID,
	})

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListActivities(w http.ResponseWriter, r *http.Request) {
	wsID, projID, _, _, err := h.requireProjectAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	issueID, err := httpx.ParseUUIDParam(r, "issueId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	if err := h.ensureIssueInProject(ctx, wsID, projID, issueID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 100, 500)
	var total int64
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM issue_activities WHERE issue_id = $1`, issueID).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT a.id, a.issue_id, a.actor_id, a.action, a.field, a.old_value, a.new_value, a.created_at,
		       u.id, u.name, u.email, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
		FROM issue_activities a
		LEFT JOIN users u ON u.id = a.actor_id
		WHERE a.issue_id = $1
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT $2 OFFSET $3
	`, issueID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	activities := make([]Activity, 0)
	for rows.Next() {
		var a Activity
		var oldVal, newVal []byte
		var actorUID *uuid.UUID
		var actorName, actorEmail, actorColor *string
		var avBackend, avBucket, avKey, avCT *string
		if err := rows.Scan(
			&a.ID, &a.IssueID, &a.ActorID, &a.Action, &a.Field, &oldVal, &newVal, &a.CreatedAt,
			&actorUID, &actorName, &actorEmail, &actorColor,
			&avBackend, &avBucket, &avKey, &avCT,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		if len(oldVal) > 0 {
			a.OldValue = json.RawMessage(oldVal)
		}
		if len(newVal) > 0 {
			a.NewValue = json.RawMessage(newVal)
		}
		if actorUID != nil {
			a.Actor = &UserSummary{
				ID:          *actorUID,
				Name:        derefString(actorName),
				Email:       derefString(actorEmail),
				AvatarColor: derefString(actorColor),
				AvatarURL: storage.ResolveAvatarURL(
					ctx, h.svc, h.signingSecret, *actorUID,
					derefString(avBackend), derefString(avBucket), derefString(avKey), derefString(avCT),
				),
			}
		}
		activities = append(activities, a)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, activities, total, limit, offset)
}

// --- helpers ---

func (h *Handler) ensureIssueInProject(ctx context.Context, wsID, projID, issueID uuid.UUID) error {
	var exists bool
	err := h.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("issue not found")
	}
	return nil
}

func (h *Handler) loadIssue(ctx context.Context, wsID, projID, issueID uuid.UUID) (Issue, error) {
	rows, err := h.db.Query(ctx, `
		SELECT
			i.id, i.workspace_id, i.project_id, i.sequence_id, i.identifier,
			i.title, i.description, i.state_id, i.priority, i.assignee_id,
			i.reporter_id, i.parent_id, i.position, i.start_date, i.due_date,
			i.estimate, i.created_at, i.updated_at,
			s.id, s.name, s.color, s.state_group,
			u.id, u.name, u.email, u.avatar_color,
			u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
		FROM issues i
		JOIN states s ON s.id = i.state_id
		LEFT JOIN users u ON u.id = i.assignee_id
		WHERE i.id = $1 AND i.project_id = $2 AND i.workspace_id = $3
	`, issueID, projID, wsID)
	if err != nil {
		return Issue{}, err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Issue{}, err
		}
		return Issue{}, httpx.NotFound("issue not found")
	}
	item, err := scanIssueRowWithAvatar(ctx, rows, h.svc, h.signingSecret)
	if err != nil {
		return Issue{}, err
	}
	if err := rows.Err(); err != nil {
		return Issue{}, err
	}
	rows.Close()

	slice := []Issue{item}
	if err := h.enrichIssues(ctx, slice); err != nil {
		return Issue{}, err
	}
	return slice[0], nil
}

func scanIssueRow(rows pgx.Rows) (Issue, error) {
	return scanIssueRowWithAvatar(context.Background(), rows, nil, "")
}

func scanIssueRowWithAvatar(ctx context.Context, rows pgx.Rows, svc storage.Service, signingSecret string) (Issue, error) {
	var (
		item       Issue
		startDate  *time.Time
		dueDate    *time.Time
		assigneeID *uuid.UUID
		aName      *string
		aEmail     *string
		aColor     *string
		avBackend  *string
		avBucket   *string
		avKey      *string
		avCT       *string
	)
	err := rows.Scan(
		&item.ID, &item.WorkspaceID, &item.ProjectID, &item.SequenceID, &item.Identifier,
		&item.Title, &item.Description, &item.StateID, &item.Priority, &item.AssigneeID,
		&item.ReporterID, &item.ParentID, &item.Position, &startDate, &dueDate,
		&item.Estimate, &item.CreatedAt, &item.UpdatedAt,
		&item.State.ID, &item.State.Name, &item.State.Color, &item.State.StateGroup,
		&assigneeID, &aName, &aEmail, &aColor,
		&avBackend, &avBucket, &avKey, &avCT,
	)
	if err != nil {
		return Issue{}, err
	}
	item.StartDate = formatDatePtr(startDate)
	item.DueDate = formatDatePtr(dueDate)
	if assigneeID != nil {
		item.Assignee = &UserSummary{
			ID:          *assigneeID,
			Name:        derefString(aName),
			Email:       derefString(aEmail),
			AvatarColor: derefString(aColor),
			AvatarURL: storage.ResolveAvatarURL(
				ctx, svc, signingSecret, *assigneeID,
				derefString(avBackend), derefString(avBucket), derefString(avKey), derefString(avCT),
			),
		}
	}
	item.Labels = make([]LabelSummary, 0)
	item.CycleIDs = make([]uuid.UUID, 0)
	item.ModuleIDs = make([]uuid.UUID, 0)
	return item, nil
}

func (h *Handler) enrichIssues(ctx context.Context, items []Issue) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(items))
	idx := make(map[uuid.UUID]int, len(items))
	for i := range items {
		ids[i] = items[i].ID
		idx[items[i].ID] = i
	}

	// Labels
	lRows, err := h.db.Query(ctx, `
		SELECT il.issue_id, l.id, l.name, l.color
		FROM issue_labels il
		JOIN labels l ON l.id = il.label_id
		WHERE il.issue_id = ANY($1)
		ORDER BY l.name ASC
	`, ids)
	if err != nil {
		return err
	}
	for lRows.Next() {
		var issueID uuid.UUID
		var l LabelSummary
		if err := lRows.Scan(&issueID, &l.ID, &l.Name, &l.Color); err != nil {
			lRows.Close()
			return err
		}
		if i, ok := idx[issueID]; ok {
			items[i].Labels = append(items[i].Labels, l)
		}
	}
	lRows.Close()
	if err := lRows.Err(); err != nil {
		return err
	}

	// Comment counts
	cRows, err := h.db.Query(ctx, `
		SELECT issue_id, COUNT(*)
		FROM issue_comments
		WHERE issue_id = ANY($1)
		GROUP BY issue_id
	`, ids)
	if err != nil {
		return err
	}
	for cRows.Next() {
		var issueID uuid.UUID
		var cnt int
		if err := cRows.Scan(&issueID, &cnt); err != nil {
			cRows.Close()
			return err
		}
		if i, ok := idx[issueID]; ok {
			items[i].CommentCount = cnt
		}
	}
	cRows.Close()
	if err := cRows.Err(); err != nil {
		return err
	}

	// Sub-issue counts
	sRows, err := h.db.Query(ctx, `
		SELECT parent_id, COUNT(*)
		FROM issues
		WHERE parent_id = ANY($1)
		GROUP BY parent_id
	`, ids)
	if err != nil {
		return err
	}
	for sRows.Next() {
		var parentID uuid.UUID
		var cnt int
		if err := sRows.Scan(&parentID, &cnt); err != nil {
			sRows.Close()
			return err
		}
		if i, ok := idx[parentID]; ok {
			items[i].SubIssueCount = cnt
		}
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return err
	}

	// Cycle IDs
	cyRows, err := h.db.Query(ctx, `
		SELECT issue_id, cycle_id
		FROM cycle_issues
		WHERE issue_id = ANY($1)
		ORDER BY added_at ASC
	`, ids)
	if err != nil {
		return err
	}
	for cyRows.Next() {
		var issueID, cycleID uuid.UUID
		if err := cyRows.Scan(&issueID, &cycleID); err != nil {
			cyRows.Close()
			return err
		}
		if i, ok := idx[issueID]; ok {
			items[i].CycleIDs = append(items[i].CycleIDs, cycleID)
		}
	}
	cyRows.Close()
	if err := cyRows.Err(); err != nil {
		return err
	}

	// Module IDs
	mRows, err := h.db.Query(ctx, `
		SELECT issue_id, module_id
		FROM module_issues
		WHERE issue_id = ANY($1)
		ORDER BY added_at ASC
	`, ids)
	if err != nil {
		return err
	}
	for mRows.Next() {
		var issueID, moduleID uuid.UUID
		if err := mRows.Scan(&issueID, &moduleID); err != nil {
			mRows.Close()
			return err
		}
		if i, ok := idx[issueID]; ok {
			items[i].ModuleIDs = append(items[i].ModuleIDs, moduleID)
		}
	}
	mRows.Close()
	return mRows.Err()
}

func (h *Handler) loadSubIssues(ctx context.Context, projID, parentID uuid.UUID) ([]SubIssueSummary, error) {
	rows, err := h.db.Query(ctx, `
		SELECT i.id, i.sequence_id, i.identifier, i.title, i.priority, i.state_id, i.position,
		       s.id, s.name, s.color, s.state_group,
		       u.id, u.name, u.email, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type
		FROM issues i
		JOIN states s ON s.id = i.state_id
		LEFT JOIN users u ON u.id = i.assignee_id
		WHERE i.project_id = $1 AND i.parent_id = $2
		ORDER BY i.position COLLATE "C" ASC, i.sequence_id ASC
	`, projID, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	subs := make([]SubIssueSummary, 0)
	for rows.Next() {
		var sub SubIssueSummary
		var aID *uuid.UUID
		var aName, aEmail, aColor *string
		var avBackend, avBucket, avKey, avCT *string
		if err := rows.Scan(
			&sub.ID, &sub.SequenceID, &sub.Identifier, &sub.Title, &sub.Priority, &sub.StateID, &sub.Position,
			&sub.State.ID, &sub.State.Name, &sub.State.Color, &sub.State.StateGroup,
			&aID, &aName, &aEmail, &aColor,
			&avBackend, &avBucket, &avKey, &avCT,
		); err != nil {
			return nil, err
		}
		if aID != nil {
			sub.Assignee = &UserSummary{
				ID:          *aID,
				Name:        derefString(aName),
				Email:       derefString(aEmail),
				AvatarColor: derefString(aColor),
				AvatarURL: storage.ResolveAvatarURL(
					ctx, h.svc, h.signingSecret, *aID,
					derefString(avBackend), derefString(avBucket), derefString(avKey), derefString(avCT),
				),
			}
		}
		subs = append(subs, sub)
	}
	return subs, rows.Err()
}

func (h *Handler) loadAttachments(ctx context.Context, wsID, projID, issueID uuid.UUID) ([]AttachmentSummary, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, filename, content_type, size_bytes, uploaded_by, created_at
		FROM attachments
		WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3
		ORDER BY created_at DESC, id DESC
	`, wsID, projID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	atts := make([]AttachmentSummary, 0)
	for rows.Next() {
		var a AttachmentSummary
		if err := rows.Scan(&a.ID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.UploadedBy, &a.CreatedAt); err != nil {
			return nil, err
		}
		atts = append(atts, a)
	}
	return atts, rows.Err()
}

func rebalanceColumn(ctx context.Context, tx pgx.Tx, projID, stateID, movedID uuid.UUID) (string, error) {
	rows, err := tx.Query(ctx, `
		SELECT id FROM issues
		WHERE project_id = $1 AND state_id = $2
		ORDER BY position COLLATE "C" ASC, sequence_id ASC
		FOR UPDATE
	`, projID, stateID)
	if err != nil {
		return "", err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var issueID uuid.UUID
		if err := rows.Scan(&issueID); err != nil {
			rows.Close()
			return "", err
		}
		ids = append(ids, issueID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}

	positions := InitialPositions(len(ids))
	var movedPos string
	for i, issueID := range ids {
		if _, err := tx.Exec(ctx, `UPDATE issues SET position = $1 WHERE id = $2`, positions[i], issueID); err != nil {
			return "", err
		}
		if issueID == movedID {
			movedPos = positions[i]
		}
	}
	return movedPos, nil
}

func ensureWorkspaceMember(ctx context.Context, tx pgx.Tx, wsID, userID uuid.UUID) error {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)
	`, wsID, userID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return httpx.BadRequest("INVALID_ASSIGNEE", "assignee is not a member of this workspace")
	}
	return nil
}

func ensureProjectLabels(ctx context.Context, tx pgx.Tx, projID uuid.UUID, labelIDs []uuid.UUID) error {
	var count int
	err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM labels WHERE project_id = $1 AND id = ANY($2)
	`, projID, labelIDs).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(labelIDs) {
		return httpx.BadRequest("INVALID_LABEL", "one or more labels do not belong to this project")
	}
	return nil
}

func insertActivity(ctx context.Context, tx pgx.Tx, issueID uuid.UUID, actorID *uuid.UUID, action, field string, oldVal, newVal any) error {
	var oldJSON, newJSON []byte
	var err error
	if oldVal != nil {
		oldJSON, err = json.Marshal(oldVal)
		if err != nil {
			return err
		}
	}
	if newVal != nil {
		newJSON, err = json.Marshal(newVal)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO issue_activities (id, issue_id, actor_id, action, field, old_value, new_value)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, id.New(), issueID, actorID, action, field, oldJSON, newJSON)
	return err
}

func parseOptionalDate(raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func formatDatePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(dateLayout)
	return &s
}

func dedupeUUIDs(in []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(in))
	for _, u := range in {
		if u == uuid.Nil || slices.Contains(out, u) {
			continue
		}
		out = append(out, u)
	}
	return out
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func equalUUIDPtr(a, b *uuid.UUID) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func equalStringPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func equalInt16Ptr(a, b *int16) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
