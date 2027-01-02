package page

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/infoflow/infoflow/backend/internal/modules/pageext"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

type Handler struct {
	db            *db.Manager
	broker        *realtime.Broker
	store         storage.ObjectStore
	svc           storage.Service
	signingSecret string
}

func NewHandler(db *db.Manager, broker *realtime.Broker) *Handler {
	return &Handler{db: db, broker: broker}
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

type AuthorSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
}

type Page struct {
	ID          uuid.UUID      `json:"id"`
	WorkspaceID uuid.UUID      `json:"workspace_id"`
	ProjectID   *uuid.UUID     `json:"project_id"`
	ParentID    *uuid.UUID     `json:"parent_id"`
	Title       string         `json:"title"`
	Content     string         `json:"content"`
	IsLocked    bool           `json:"is_locked"`
	AuthorID    uuid.UUID      `json:"author_id"`
	Author      *AuthorSummary `json:"author"`
	UpdatedBy   uuid.UUID      `json:"updated_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type optionalString struct {
	set   bool
	value *string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.value = &s
	return nil
}

type createRequest struct {
	ProjectID *uuid.UUID `json:"project_id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Title     string     `json:"title"`
	Content   string     `json:"content"`
	IsLocked  bool       `json:"is_locked"`
}

type updateRequest struct {
	ParentID optionalString `json:"parent_id"`
	Title    *string        `json:"title"`
	Content  *string        `json:"content"`
	IsLocked *bool          `json:"is_locked"`
}

type scopeAccess struct {
	canRead    bool
	canWrite   bool
	canAdmin   bool
	isArchived bool
}

func (h *Handler) resolveScopeAccess(ctx context.Context, wsID uuid.UUID, projectID *uuid.UUID, userID uuid.UUID) (scopeAccess, error) {
	if projectID == nil {
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil {
			return scopeAccess{}, err
		}
		if wsRole == auth.RoleGuest {
			return scopeAccess{canRead: false, canWrite: false, canAdmin: false}, nil
		}
		return scopeAccess{
			canRead:  true,
			canWrite: true,
			canAdmin: auth.IsWorkspaceManager(wsRole),
		}, nil
	}
	access, err := auth.GetProjectAccess(ctx, h.db, wsID, *projectID, userID)
	if err != nil {
		return scopeAccess{}, err
	}
	return scopeAccess{
		canRead:    access.CanRead,
		canWrite:   access.CanWrite,
		canAdmin:   access.CanAdmin,
		isArchived: access.IsArchived,
	}, nil
}

const pageAncestorCycleSQL = `
	WITH RECURSIVE ancestors (id, parent_id) AS (
		SELECT id, parent_id FROM pages WHERE id = $1 AND workspace_id = $2
		UNION ALL
		SELECT p.id, p.parent_id
		FROM pages p
		JOIN ancestors a ON p.id = a.parent_id
		WHERE p.workspace_id = $2
	) CYCLE id SET is_cycle USING path
	SELECT EXISTS(SELECT 1 FROM ancestors WHERE id = $3 OR is_cycle)
`

func validateParent(ctx context.Context, q db.Querier, wsID uuid.UUID, projectID *uuid.UUID, selfID uuid.UUID, parentID *uuid.UUID) error {
	if parentID == nil {
		return nil
	}
	if selfID != uuid.Nil && *parentID == selfID {
		return httpx.BadRequest("INVALID_PARENT", "page cannot be its own parent")
	}

	var parentProjID *uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT project_id FROM pages WHERE id = $1 AND workspace_id = $2
	`, *parentID, wsID).Scan(&parentProjID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.BadRequest("INVALID_PARENT", "parent page not found")
		}
		return err
	}

	sameScope := (projectID == nil && parentProjID == nil) ||
		(projectID != nil && parentProjID != nil && *projectID == *parentProjID)
	if !sameScope {
		return httpx.BadRequest("INVALID_PARENT", "parent page must belong to the same scope")
	}

	if selfID != uuid.Nil {
		var createsCycle bool
		err = q.QueryRow(ctx, pageAncestorCycleSQL, *parentID, wsID, selfID).Scan(&createsCycle)
		if err != nil {
			return err
		}
		if createsCycle {
			return httpx.BadRequest("INVALID_PARENT", "parent assignment would create a cycle")
		}
	}
	return nil
}

const pageSelectSQL = `
	SELECT p.id, p.workspace_id, p.project_id, p.parent_id,
	       p.title, p.content, p.is_locked,
	       p.author_id, u.name, u.avatar_color,
	       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
	       p.updated_by, p.created_at, p.updated_at
	FROM pages p
	JOIN users u ON u.id = p.author_id
`

func scanPage(row pgx.Row) (Page, error) {
	return scanPageWithAvatar(context.Background(), row, nil, "")
}

func scanPageWithAvatar(ctx context.Context, row pgx.Row, svc storage.Service, signingSecret string) (Page, error) {
	var p Page
	var authorName, authorColor string
	var avBackend, avBucket, avKey, avCT string
	err := row.Scan(
		&p.ID, &p.WorkspaceID, &p.ProjectID, &p.ParentID,
		&p.Title, &p.Content, &p.IsLocked,
		&p.AuthorID, &authorName, &authorColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return Page{}, err
	}
	p.Author = &AuthorSummary{
		ID:          p.AuthorID,
		Name:        authorName,
		AvatarColor: authorColor,
		AvatarURL:   storage.ResolveAvatarURL(ctx, svc, signingSecret, p.AuthorID, avBackend, avBucket, avKey, avCT),
	}
	return p, nil
}

func (h *Handler) fetchPage(ctx context.Context, wsID, pageID uuid.UUID) (Page, error) {
	row := h.db.QueryRow(ctx, pageSelectSQL+`
		WHERE p.id = $1 AND p.workspace_id = $2
	`, pageID, wsID)
	p, err := scanPageWithAvatar(ctx, row, h.svc, h.signingSecret)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Page{}, httpx.NotFound("page not found")
		}
		return Page{}, err
	}
	return p, nil
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))

	var rows pgx.Rows
	if rawProjID != "" {
		projID, parseErr := id.Parse(rawProjID)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id"))
			return
		}
		if _, err := auth.GetProjectAccess(r.Context(), h.db, wsID, projID, principal.UserID); err != nil {
			httpx.WriteError(w, err)
			return
		}
		rows, err = h.db.Query(r.Context(), pageSelectSQL+`
			WHERE p.workspace_id = $1 AND p.project_id = $2
			ORDER BY p.updated_at DESC
		`, wsID, projID)
	} else {
		allowedIDs, allProjects, wsRole, aclErr := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
		if aclErr != nil {
			httpx.WriteError(w, aclErr)
			return
		}
		switch {
		case allProjects:
			rows, err = h.db.Query(r.Context(), pageSelectSQL+`
				WHERE p.workspace_id = $1
				ORDER BY p.updated_at DESC
			`, wsID)
		case wsRole == auth.RoleGuest:
			projIDs := make([]uuid.UUID, 0, len(allowedIDs))
			for pid := range allowedIDs {
				projIDs = append(projIDs, pid)
			}
			if len(projIDs) == 0 {
				httpx.WriteJSON(w, http.StatusOK, make([]Page, 0))
				return
			}
			rows, err = h.db.Query(r.Context(), pageSelectSQL+`
				WHERE p.workspace_id = $1 AND p.project_id = ANY($2)
				ORDER BY p.updated_at DESC
			`, wsID, projIDs)
		default:
			projIDs := make([]uuid.UUID, 0, len(allowedIDs))
			for pid := range allowedIDs {
				projIDs = append(projIDs, pid)
			}
			rows, err = h.db.Query(r.Context(), pageSelectSQL+`
				WHERE p.workspace_id = $1 AND (p.project_id IS NULL OR p.project_id = ANY($2))
				ORDER BY p.updated_at DESC
			`, wsID, projIDs)
		}
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]Page, 0)
	for rows.Next() {
		p, scanErr := scanPageWithAvatar(r.Context(), rows, h.svc, h.signingSecret)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	access, err := h.resolveScopeAccess(r.Context(), wsID, req.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create pages"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}
	if req.IsLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only admins can create locked pages"))
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 300 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 300 characters"))
		return
	}
	if err := validateParent(r.Context(), h.db, wsID, req.ProjectID, uuid.Nil, req.ParentID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	pageID := id.New()
	_, err = h.db.Exec(r.Context(), `
		INSERT INTO pages (id, workspace_id, project_id, parent_id, title, content, is_locked, author_id, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
	`, pageID, wsID, req.ProjectID, req.ParentID, title, req.Content, req.IsLocked, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchPage(r.Context(), wsID, pageID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(r.Context(), realtime.Event{
		Type:        "page.created",
		WorkspaceID: wsID,
		ProjectID:   created.ProjectID,
		EntityID:    &pageID,
	})
	if err := pageext.SyncLinksFromMarkdownForUser(r.Context(), h.db, wsID, pageID, principal.UserID, req.Content); err != nil {
		slog.Warn("page backlink sync failed on create", "page_id", pageID, "err", err)
	}
	if strings.TrimSpace(req.Content) != "" {
		if _, err := inbox.ResolveAndNotifyMentions(r.Context(), h.db, h.broker, inbox.MentionInput{
			WorkspaceID: wsID,
			ProjectID:   created.ProjectID,
			ActorID:     &principal.UserID,
			Text:        req.Content,
			EntityType:  inbox.EntityPage,
			EntityID:    &pageID,
			Title:       "Mentioned in page: " + created.Title,
		}); err != nil {
			slog.Warn("page mention notify failed on create", "page_id", pageID, "err", err)
		}
	}
	httpx.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pageID, err := httpx.ParseUUIDParam(r, "pageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	p, err := h.fetchPage(r.Context(), wsID, pageID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(r.Context(), wsID, p.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("page not found"))
		return
	}
	httpx.SetETag(w, httpx.WeakETag(p.ID.String(), p.UpdatedAt))
	httpx.WriteJSON(w, http.StatusOK, p)
}

const maxWikiLinkRenamePages = 500

func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// replaceWikiLinksInMarkdown updates exact [[oldTitle]] and [[oldTitle|alias]] references
// to newTitle using literal string replacement (no regex, zero ReDoS risk).
// Fenced and inline code spans are left untouched, and a newTitle that would
// break out of the link syntax ("[[", "]]", "|", newline) is never inserted.
func replaceWikiLinksInMarkdown(content, oldTitle, newTitle string) (string, bool) {
	if oldTitle == "" || newTitle == "" || oldTitle == newTitle || !strings.Contains(content, "[["+oldTitle) {
		return content, false
	}
	if strings.ContainsAny(newTitle, "|\r\n") || strings.Contains(newTitle, "[[") || strings.Contains(newTitle, "]]") {
		return content, false
	}
	repl := strings.NewReplacer(
		"[["+oldTitle+"]]", "[["+newTitle+"]]",
		"[["+oldTitle+"|", "[["+newTitle+"|",
	)
	var out strings.Builder
	out.Grow(len(content))
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.SplitAfter(content, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		indentOK := len(line)-len(trimmed) <= 3
		if fenceLen > 0 {
			out.WriteString(line)
			if indentOK {
				if n := leadingRun(trimmed, fenceChar); n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					fenceLen = 0
				}
			}
			continue
		}
		if indentOK && len(trimmed) > 0 && (trimmed[0] == '`' || trimmed[0] == '~') {
			if n := leadingRun(trimmed, trimmed[0]); n >= 3 && (trimmed[0] == '~' || !strings.Contains(trimmed[n:], "`")) {
				fenceChar, fenceLen = trimmed[0], n
				out.WriteString(line)
				continue
			}
		}
		out.WriteString(replaceOutsideInlineCode(line, repl))
	}
	updated := out.String()
	return updated, updated != content
}

func leadingRun(s string, ch byte) int {
	n := 0
	for n < len(s) && s[n] == ch {
		n++
	}
	return n
}

// replaceOutsideInlineCode applies repl to s except inside backtick code spans.
func replaceOutsideInlineCode(s string, repl *strings.Replacer) string {
	if !strings.Contains(s, "`") {
		return repl.Replace(s)
	}
	var out strings.Builder
	i := 0
	textStart := 0
	for i < len(s) {
		if s[i] != '`' {
			i++
			continue
		}
		n := leadingRun(s[i:], '`')
		closeAt := -1
		for j := i + n; j < len(s); {
			if s[j] != '`' {
				j++
				continue
			}
			m := leadingRun(s[j:], '`')
			if m == n {
				closeAt = j + m
				break
			}
			j += m
		}
		if closeAt < 0 {
			i += n
			continue
		}
		out.WriteString(repl.Replace(s[textStart:i]))
		out.WriteString(s[i:closeAt])
		i = closeAt
		textStart = closeAt
	}
	out.WriteString(repl.Replace(s[textStart:]))
	return out.String()
}

type renamedLinkPage struct {
	id        uuid.UUID
	projectID *uuid.UUID
}

// renameWikiLinksInWorkspace rewrites wiki links to a renamed page in other pages of the
// workspace. Only unlocked pages the actor can write (workspace scope, or projects where
// the actor has write access) are touched.
func renameWikiLinksInWorkspace(ctx context.Context, tx pgx.Tx, wsID, renamedPageID, actorID uuid.UUID, oldTitle, newTitle string) ([]renamedLinkPage, error) {
	if oldTitle == "" || newTitle == "" || oldTitle == newTitle {
		return nil, nil
	}
	var wsRole string
	if err := tx.QueryRow(ctx, `
		SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2
	`, wsID, actorID).Scan(&wsRole); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return nil, nil
	}
	pattern := "%[[" + escapeLikePattern(oldTitle) + "%"
	rows, err := tx.Query(ctx, `
		SELECT pg.id, pg.project_id, pg.content
		FROM pages pg
		LEFT JOIN projects pr ON pr.id = pg.project_id
		LEFT JOIN project_members pm ON pm.project_id = pg.project_id AND pm.user_id = $4
		WHERE pg.workspace_id = $1
		  AND pg.id <> $2
		  AND pg.is_locked = FALSE
		  AND pg.content LIKE $3 ESCAPE '\'
		  AND (
		    $5 IN ('owner', 'admin')
		    OR (
		      $5 = 'member'
		      AND (
		        pg.project_id IS NULL
		        OR (
		          (pr.is_private = FALSE OR pm.user_id IS NOT NULL)
		          AND COALESCE(pm.role, 'member') IN ('member', 'admin')
		        )
		      )
		    )
		  )
		ORDER BY pg.updated_at DESC
		LIMIT $6
		FOR UPDATE OF pg
	`, wsID, renamedPageID, pattern, actorID, wsRole, maxWikiLinkRenamePages)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id        uuid.UUID
		projectID *uuid.UUID
		content   string
	}
	var updates []candidate
	for rows.Next() {
		var c candidate
		if scanErr := rows.Scan(&c.id, &c.projectID, &c.content); scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		if next, changed := replaceWikiLinksInMarkdown(c.content, oldTitle, newTitle); changed {
			updates = append(updates, candidate{id: c.id, projectID: c.projectID, content: next})
		}
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return nil, rowsErr
	}

	updated := make([]renamedLinkPage, 0, len(updates))
	for _, u := range updates {
		if _, err := tx.Exec(ctx, `
			UPDATE pages
			SET content = $1, updated_by = $4, updated_at = NOW()
			WHERE id = $2 AND workspace_id = $3 AND is_locked = FALSE
		`, u.content, u.id, wsID, actorID); err != nil {
			return nil, err
		}
		updated = append(updated, renamedLinkPage{id: u.id, projectID: u.projectID})
	}
	return updated, nil
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pageID, err := httpx.ParseUUIDParam(r, "pageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	preCur, err := h.fetchPage(r.Context(), wsID, pageID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(r.Context(), wsID, preCur.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("page not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update pages"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}

	var req updateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var requestedParentID *uuid.UUID
	if req.ParentID.set && req.ParentID.value != nil && strings.TrimSpace(*req.ParentID.value) != "" {
		pid, parseErr := id.Parse(strings.TrimSpace(*req.ParentID.value))
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "invalid parent_id"))
			return
		}
		if pid == pageID {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "page cannot be its own parent"))
			return
		}
		requestedParentID = &pid
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize parent reparenting within the workspace/project scope to prevent 3+ node concurrent cycles.
	if requestedParentID != nil {
		lockScopeKey := "page-tree:" + wsID.String()
		if preCur.ProjectID != nil {
			lockScopeKey += ":" + preCur.ProjectID.String()
		}
		if _, lockErr := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockScopeKey); lockErr != nil {
			httpx.WriteError(w, lockErr)
			return
		}
		lockRows, lockErr := tx.Query(ctx, `
			SELECT id FROM pages
			WHERE workspace_id = $1 AND id = ANY($2)
			ORDER BY id ASC
			FOR UPDATE
		`, wsID, orderedUUIDPair(pageID, *requestedParentID))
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
		curProjectID *uuid.UUID
		curParentID  *uuid.UUID
		curTitle     string
		curContent   string
		curIsLocked  bool
		curUpdatedAt time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT project_id, parent_id, title, content, is_locked, updated_at
		FROM pages
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, pageID, wsID).Scan(&curProjectID, &curParentID, &curTitle, &curContent, &curIsLocked, &curUpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if preErr := httpx.CheckIfMatch(r, httpx.WeakETag(pageID.String(), curUpdatedAt)); preErr != nil {
		httpx.WriteError(w, preErr)
		return
	}

	if curIsLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be edited by admins"))
		return
	}
	if req.IsLocked != nil && *req.IsLocked != curIsLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only admins can lock or unlock pages"))
		return
	}

	oldTitle := curTitle
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || len(title) > 300 {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must be between 1 and 300 characters"))
			return
		}
		curTitle = title
	}
	if req.Content != nil {
		curContent = *req.Content
	}
	if req.IsLocked != nil {
		curIsLocked = *req.IsLocked
	}
	if req.ParentID.set {
		if requestedParentID == nil {
			curParentID = nil
		} else {
			if err := validateParent(ctx, tx, wsID, curProjectID, pageID, requestedParentID); err != nil {
				httpx.WriteError(w, err)
				return
			}
			curParentID = requestedParentID
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE pages
		SET parent_id = $1, title = $2, content = $3, is_locked = $4,
		    updated_by = $5, updated_at = NOW()
		WHERE id = $6 AND workspace_id = $7
	`, curParentID, curTitle, curContent, curIsLocked, principal.UserID, pageID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var renamedLinkPages []renamedLinkPage
	if curTitle != oldTitle {
		renamedLinkPages, err = renameWikiLinksInWorkspace(ctx, tx, wsID, pageID, principal.UserID, oldTitle, curTitle)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchPage(ctx, wsID, pageID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.broker.Publish(ctx, realtime.Event{
		Type:        "page.updated",
		WorkspaceID: wsID,
		ProjectID:   updated.ProjectID,
		EntityID:    &pageID,
	})
	for _, ref := range renamedLinkPages {
		idCopy := ref.id
		h.broker.Publish(ctx, realtime.Event{
			Type:        "page.updated",
			WorkspaceID: wsID,
			ProjectID:   ref.projectID,
			EntityID:    &idCopy,
		})
	}
	if req.Content != nil {
		if err := pageext.SyncLinksFromMarkdownForUser(ctx, h.db, wsID, pageID, principal.UserID, curContent); err != nil {
			slog.Warn("page backlink sync failed on update", "page_id", pageID, "err", err)
		}
		if curContent != preCur.Content && strings.TrimSpace(curContent) != "" {
			if _, err := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
				WorkspaceID: wsID,
				ProjectID:   updated.ProjectID,
				ActorID:     &principal.UserID,
				Text:        curContent,
				EntityType:  inbox.EntityPage,
				EntityID:    &pageID,
				Title:       "Mentioned in page: " + updated.Title,
			}); err != nil {
				slog.Warn("page mention notify failed on update", "page_id", pageID, "err", err)
			}
		}
	}
	httpx.SetETag(w, httpx.WeakETag(updated.ID.String(), updated.UpdatedAt))
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	pageID, err := httpx.ParseUUIDParam(r, "pageId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	cur, err := h.fetchPage(r.Context(), wsID, pageID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(r.Context(), wsID, cur.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("page not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete pages"))
		return
	}
	if access.isArchived {
		httpx.WriteError(w, httpx.Conflict("PROJECT_ARCHIVED", "project is archived"))
		return
	}
	if cur.IsLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be deleted by admins"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `
		SELECT is_locked FROM pages WHERE id = $1 AND workspace_id = $2 FOR UPDATE
	`, pageID, wsID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if locked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be deleted by admins"))
		return
	}

	// Remove page-only attachments inside the same transaction and collect refs for storage cleanup post-commit.
	attRows, err := tx.Query(ctx, `
		DELETE FROM attachments
		WHERE workspace_id = $1 AND page_id = $2 AND issue_id IS NULL
		RETURNING storage_backend, storage_bucket, storage_key
	`, wsID, pageID)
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
		DELETE FROM pages WHERE id = $1 AND workspace_id = $2
	`, pageID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	deleteStoredRefs(ctx, h.store, h.svc, storageRefs)

	h.broker.Publish(ctx, realtime.Event{
		Type:        "page.deleted",
		WorkspaceID: wsID,
		ProjectID:   cur.ProjectID,
		EntityID:    &pageID,
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": pageID})
}
