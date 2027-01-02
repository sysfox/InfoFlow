package pageext

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/inbox"
	"github.com/jackc/pgx/v5"
)

const (
	maxTemplateNameRunes = 200
	maxTemplateDescRunes = 1000
	maxCategoryLen       = 64
	maxIconLen           = 64
	maxTemplatesListCap  = 500
)

// PageTemplate represents a reusable page template.
type PageTemplate struct {
	ID              uuid.UUID  `json:"id"`
	WorkspaceID     uuid.UUID  `json:"workspace_id"`
	ProjectID       *uuid.UUID `json:"project_id"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Category        string     `json:"category"`
	Icon            string     `json:"icon"`
	TitleTemplate   string     `json:"title_template"`
	ContentTemplate string     `json:"content_template"`
	IsGlobal        bool       `json:"is_global"`
	CreatedBy       *uuid.UUID `json:"created_by"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type createTemplateRequest struct {
	ProjectID       *uuid.UUID `json:"project_id"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Category        string     `json:"category"`
	Icon            string     `json:"icon"`
	TitleTemplate   string     `json:"title_template"`
	ContentTemplate string     `json:"content_template"`
	IsGlobal        bool       `json:"is_global"`
}

type updateTemplateRequest struct {
	Name            *string `json:"name"`
	Description     *string `json:"description"`
	Category        *string `json:"category"`
	Icon            *string `json:"icon"`
	TitleTemplate   *string `json:"title_template"`
	ContentTemplate *string `json:"content_template"`
	IsGlobal        *bool   `json:"is_global"`
}

type instantiateTemplateRequest struct {
	ProjectID *uuid.UUID `json:"project_id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Title     *string    `json:"title"`
}

// InstantiatedPage represents the minimal page created from a template.
type InstantiatedPage struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   *uuid.UUID `json:"project_id"`
	ParentID    *uuid.UUID `json:"parent_id"`
	Title       string     `json:"title"`
	Content     string     `json:"content"`
	IsLocked    bool       `json:"is_locked"`
	AuthorID    uuid.UUID  `json:"author_id"`
	UpdatedBy   uuid.UUID  `json:"updated_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

const templateSelectSQL = `
	SELECT id, workspace_id, project_id, name, description, category, icon,
	       title_template, content_template, is_global, created_by, created_at, updated_at
	FROM page_templates
`

func scanTemplate(row pgx.Row) (PageTemplate, error) {
	var t PageTemplate
	err := row.Scan(
		&t.ID, &t.WorkspaceID, &t.ProjectID, &t.Name, &t.Description, &t.Category, &t.Icon,
		&t.TitleTemplate, &t.ContentTemplate, &t.IsGlobal, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
	)
	return t, err
}

func (h *Handler) fetchTemplate(ctx context.Context, wsID, templateID uuid.UUID) (PageTemplate, error) {
	t, err := scanTemplate(h.db.QueryRow(ctx, templateSelectSQL+`
		WHERE id = $1 AND workspace_id = $2
	`, templateID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PageTemplate{}, httpx.NotFound("page template not found")
		}
		return PageTemplate{}, err
	}
	return t, nil
}

func clampRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// truncateUTF8Bytes cuts s to at most max bytes without splitting a multi-byte rune.
func truncateUTF8Bytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// renderTemplateString performs a single-pass non-recursive placeholder substitution.
func renderTemplateString(tmpl, dateStr, authorStr, titleStr string) string {
	replacer := strings.NewReplacer(
		"{{date}}", dateStr,
		"{{author}}", authorStr,
		"{{title}}", titleStr,
	)
	return replacer.Replace(tmpl)
}

// ListTemplates returns page templates accessible to the caller.
func (h *Handler) ListTemplates(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())
	rawProjID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))

	ctx := r.Context()
	limit, offset := httpx.ParsePagination(r, maxTemplatesListCap, maxTemplatesListCap)

	clauses := []string{"workspace_id = $1"}
	args := []any{wsID}

	if rawProjID != "" {
		projID, parseErr := id.Parse(rawProjID)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id"))
			return
		}
		access, accessErr := auth.GetProjectAccess(ctx, h.db, wsID, projID, principal.UserID)
		if accessErr != nil {
			httpx.WriteError(w, accessErr)
			return
		}
		if !access.CanRead {
			httpx.WriteError(w, httpx.NotFound("project not found"))
			return
		}
		args = append(args, projID)
		if access.WorkspaceRole != auth.RoleGuest {
			clauses = append(clauses, "(project_id = $"+strconv.Itoa(len(args))+" OR (project_id IS NULL AND is_global = TRUE))")
		} else {
			clauses = append(clauses, "project_id = $"+strconv.Itoa(len(args)))
		}
	} else {
		allowedMap, allProjects, wsRole, aclErr := auth.AccessibleProjectIDs(ctx, h.db, wsID, principal.UserID)
		if aclErr != nil {
			httpx.WriteError(w, aclErr)
			return
		}
		switch {
		case allProjects:
		case wsRole == auth.RoleGuest:
			projIDs := mapKeys(allowedMap)
			if len(projIDs) == 0 {
				httpx.WriteJSON(w, http.StatusOK, make([]PageTemplate, 0))
				return
			}
			args = append(args, projIDs)
			clauses = append(clauses, "project_id = ANY($"+strconv.Itoa(len(args))+")")
		default:
			projIDs := mapKeys(allowedMap)
			args = append(args, projIDs)
			clauses = append(clauses, "(project_id IS NULL OR project_id = ANY($"+strconv.Itoa(len(args))+"))")
		}
	}

	if category != "" {
		args = append(args, category)
		clauses = append(clauses, "category = $"+strconv.Itoa(len(args)))
	}

	args = append(args, limit, offset)
	query := templateSelectSQL +
		" WHERE " + strings.Join(clauses, " AND ") +
		" ORDER BY is_global DESC, name ASC, created_at DESC" +
		" LIMIT $" + strconv.Itoa(len(args)-1) + " OFFSET $" + strconv.Itoa(len(args))

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PageTemplate, 0)
	for rows.Next() {
		t, scanErr := scanTemplate(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, t)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

// CreateTemplate creates a workspace or project page template.
func (h *Handler) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	var req createTemplateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	access, err := h.resolveScopeAccess(ctx, wsID, req.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create page templates"))
		return
	}
	if req.IsGlobal && !auth.IsWorkspaceManager(access.wsRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace managers can create global templates"))
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxTemplateNameRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
		return
	}
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(desc) > maxTemplateDescRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 1000 characters"))
		return
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "general"
	}
	if len(category) > maxCategoryLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_CATEGORY", "category must be at most 64 bytes"))
		return
	}
	icon := strings.TrimSpace(req.Icon)
	if icon == "" {
		icon = "file-text"
	}
	if len(icon) > maxIconLen {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ICON", "icon must be at most 64 bytes"))
		return
	}
	if utf8.RuneCountInString(req.TitleTemplate) > maxTitleRunes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE_TEMPLATE", "title_template must be at most 300 characters"))
		return
	}
	if len(req.ContentTemplate) > maxContentBytes {
		httpx.WriteError(w, httpx.BadRequest("INVALID_CONTENT_TEMPLATE", "content_template exceeds 512 KiB"))
		return
	}

	tmplID := id.New()
	if _, err := h.db.Exec(ctx, `
		INSERT INTO page_templates (
			id, workspace_id, project_id, name, description, category, icon,
			title_template, content_template, is_global, created_by
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, tmplID, wsID, req.ProjectID, name, desc, category, icon,
		req.TitleTemplate, req.ContentTemplate, req.IsGlobal, principal.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	created, err := h.fetchTemplate(ctx, wsID, tmplID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page_template.created", wsID, created.ProjectID, &tmplID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}

// UpdateTemplate modifies an existing page template.
func (h *Handler) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tmplID, err := httpx.ParseUUIDParam(r, "templateId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	ctx := r.Context()
	cur, err := h.fetchTemplate(ctx, wsID, tmplID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(ctx, wsID, cur.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("page template not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to update page templates"))
		return
	}
	if cur.IsGlobal && !auth.IsWorkspaceManager(access.wsRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace managers can modify global templates"))
		return
	}

	var req updateTemplateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || utf8.RuneCountInString(n) > maxTemplateNameRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters"))
			return
		}
		cur.Name = n
	}
	if req.Description != nil {
		d := strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(d) > maxTemplateDescRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_DESCRIPTION", "description must be at most 1000 characters"))
			return
		}
		cur.Description = d
	}
	if req.Category != nil {
		c := strings.TrimSpace(*req.Category)
		if c == "" {
			c = "general"
		}
		if len(c) > maxCategoryLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_CATEGORY", "category must be at most 64 bytes"))
			return
		}
		cur.Category = c
	}
	if req.Icon != nil {
		ic := strings.TrimSpace(*req.Icon)
		if ic == "" {
			ic = "file-text"
		}
		if len(ic) > maxIconLen {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ICON", "icon must be at most 64 bytes"))
			return
		}
		cur.Icon = ic
	}
	if req.TitleTemplate != nil {
		if utf8.RuneCountInString(*req.TitleTemplate) > maxTitleRunes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE_TEMPLATE", "title_template must be at most 300 characters"))
			return
		}
		cur.TitleTemplate = *req.TitleTemplate
	}
	if req.ContentTemplate != nil {
		if len(*req.ContentTemplate) > maxContentBytes {
			httpx.WriteError(w, httpx.BadRequest("INVALID_CONTENT_TEMPLATE", "content_template exceeds 512 KiB"))
			return
		}
		cur.ContentTemplate = *req.ContentTemplate
	}
	if req.IsGlobal != nil && *req.IsGlobal != cur.IsGlobal {
		if !auth.IsWorkspaceManager(access.wsRole) {
			httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace managers can change global template flag"))
			return
		}
		cur.IsGlobal = *req.IsGlobal
	}

	if _, err := h.db.Exec(ctx, `
		UPDATE page_templates
		SET name = $1, description = $2, category = $3, icon = $4,
		    title_template = $5, content_template = $6, is_global = $7, updated_at = NOW()
		WHERE id = $8 AND workspace_id = $9
	`, cur.Name, cur.Description, cur.Category, cur.Icon,
		cur.TitleTemplate, cur.ContentTemplate, cur.IsGlobal, tmplID, wsID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := h.fetchTemplate(ctx, wsID, tmplID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.publishEvent(ctx, "page_template.updated", wsID, updated.ProjectID, &tmplID)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// DeleteTemplate deletes a page template.
func (h *Handler) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tmplID, err := httpx.ParseUUIDParam(r, "templateId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	ctx := r.Context()
	cur, err := h.fetchTemplate(ctx, wsID, tmplID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.resolveScopeAccess(ctx, wsID, cur.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !access.canRead {
		httpx.WriteError(w, httpx.NotFound("page template not found"))
		return
	}
	if !access.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to delete page templates"))
		return
	}
	if cur.IsGlobal && !auth.IsWorkspaceManager(access.wsRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "only workspace managers can delete global templates"))
		return
	}

	tag, err := h.db.Exec(ctx, `
		DELETE FROM page_templates WHERE id = $1 AND workspace_id = $2
	`, tmplID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("page template not found"))
		return
	}

	h.publishEvent(ctx, "page_template.deleted", wsID, cur.ProjectID, &tmplID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": tmplID})
}

// InstantiateTemplate creates a new page from a template, safely replacing {{date}}, {{author}}, and {{title}}.
func (h *Handler) InstantiateTemplate(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tmplID, err := httpx.ParseUUIDParam(r, "templateId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	ctx := r.Context()
	tmpl, err := h.fetchTemplate(ctx, wsID, tmplID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tmplAccess, err := h.resolveScopeAccess(ctx, wsID, tmpl.ProjectID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !tmplAccess.canRead {
		httpx.WriteError(w, httpx.NotFound("page template not found"))
		return
	}

	var req instantiateTemplateRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	targetProjID := tmpl.ProjectID
	if req.ProjectID != nil {
		targetProjID = req.ProjectID
	}
	targetAccess, err := h.resolveScopeAccess(ctx, wsID, targetProjID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !targetAccess.canWrite {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient permissions to create pages in target scope"))
		return
	}

	if req.ParentID != nil {
		var parentProjID *uuid.UUID
		err = h.db.QueryRow(ctx, `
			SELECT project_id FROM pages WHERE id = $1 AND workspace_id = $2
		`, *req.ParentID, wsID).Scan(&parentProjID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "parent page not found"))
				return
			}
			httpx.WriteError(w, err)
			return
		}
		sameScope := (targetProjID == nil && parentProjID == nil) ||
			(targetProjID != nil && parentProjID != nil && *targetProjID == *parentProjID)
		if !sameScope {
			httpx.WriteError(w, httpx.BadRequest("INVALID_PARENT", "parent page must belong to the same scope"))
			return
		}
	}

	dateStr := time.Now().UTC().Format("2006-01-02")
	authorStr := strings.TrimSpace(principal.Name)
	if authorStr == "" {
		authorStr = principal.Email
	}

	var title string
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		title = strings.TrimSpace(*req.Title)
	} else if strings.TrimSpace(tmpl.TitleTemplate) != "" {
		title = strings.TrimSpace(renderTemplateString(tmpl.TitleTemplate, dateStr, authorStr, tmpl.Name))
	} else {
		title = tmpl.Name
	}
	title = strings.TrimSpace(clampRunes(title, maxTitleRunes))
	if title == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TITLE", "title must not be empty"))
		return
	}

	content := renderTemplateString(tmpl.ContentTemplate, dateStr, authorStr, title)
	content = truncateUTF8Bytes(content, maxContentBytes)

	pageID := id.New()
	var created InstantiatedPage
	err = h.db.QueryRow(ctx, `
		INSERT INTO pages (id, workspace_id, project_id, parent_id, title, content, is_locked, author_id, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, FALSE, $7, $7)
		RETURNING id, workspace_id, project_id, parent_id, title, content, is_locked, author_id, updated_by, created_at, updated_at
	`, pageID, wsID, targetProjID, req.ParentID, title, content, principal.UserID).Scan(
		&created.ID, &created.WorkspaceID, &created.ProjectID, &created.ParentID,
		&created.Title, &created.Content, &created.IsLocked, &created.AuthorID,
		&created.UpdatedBy, &created.CreatedAt, &created.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if syncErr := SyncLinksFromMarkdownForUser(ctx, h.db, wsID, pageID, principal.UserID, content); syncErr != nil {
		slog.Warn("failed to sync page links after template instantiate", "page_id", pageID, "err", syncErr)
	}

	if strings.TrimSpace(content) != "" {
		if _, mentionErr := inbox.ResolveAndNotifyMentions(ctx, h.db, h.broker, inbox.MentionInput{
			WorkspaceID: wsID,
			ProjectID:   created.ProjectID,
			ActorID:     &principal.UserID,
			Text:        content,
			EntityType:  inbox.EntityPage,
			EntityID:    &pageID,
			Title:       "Mentioned in page: " + created.Title,
		}); mentionErr != nil {
			slog.Warn("page mention notify failed on template instantiate", "page_id", pageID, "err", mentionErr)
		}
	}

	h.publishEvent(ctx, "page.created", wsID, created.ProjectID, &pageID)
	httpx.WriteJSON(w, http.StatusCreated, created)
}
