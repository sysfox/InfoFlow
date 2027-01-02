package pageext

import (
	"context"
	"errors"
	"net/http"
	"regexp"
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
	"github.com/jackc/pgx/v5"
)

const (
	TargetPage       = "page"
	TargetIssue      = "issue"
	TargetCycle      = "cycle"
	TargetModule     = "module"
	TargetNode       = "node"
	TargetPrinter    = "printer"
	TargetComputeJob = "compute_job"

	maxLinksPerPage = 200
)

var validLinkTargets = map[string]bool{
	TargetPage:       true,
	TargetIssue:      true,
	TargetCycle:      true,
	TargetModule:     true,
	TargetNode:       true,
	TargetPrinter:    true,
	TargetComputeJob: true,
}

var (
	fencedCodeRe  = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~")
	inlineCodeRe  = regexp.MustCompile("`[^`\\n]*`")
	wikiLinkRe    = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)
	issueIdentRe  = regexp.MustCompile(`([\p{L}\p{N}][\p{L}\p{N}_.-]{0,63}-[0-9]{1,8})`)
)

type linkKey struct {
	targetType string
	targetID   uuid.UUID
}

// PageLinkItem represents an outgoing link from a page with optional target metadata.
type PageLinkItem struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	SourcePageID uuid.UUID  `json:"source_page_id"`
	TargetType   string     `json:"target_type"`
	TargetID     uuid.UUID  `json:"target_id"`
	TargetTitle  string     `json:"target_title"`
	TargetSub    string     `json:"target_sub,omitempty"`
	ProjectID    *uuid.UUID `json:"project_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// BacklinkItem represents an incoming link from a readable source page.
type BacklinkItem struct {
	LinkID       uuid.UUID  `json:"link_id"`
	SourcePageID uuid.UUID  `json:"source_page_id"`
	Title        string     `json:"title"`
	ProjectID    *uuid.UUID `json:"project_id"`
	UpdatedAt    time.Time  `json:"updated_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

type putLinkInput struct {
	TargetType string    `json:"target_type"`
	TargetID   uuid.UUID `json:"target_id"`
}

type putLinksRequest struct {
	Links []putLinkInput `json:"links"`
}

func stripMarkdownCode(md string) string {
	s := fencedCodeRe.ReplaceAllString(md, " ")
	s = inlineCodeRe.ReplaceAllString(s, " ")
	return s
}

func extractMarkdownRefs(md string) (pageUUIDs []uuid.UUID, pageTitles []string, issueIdents []string) {
	if strings.TrimSpace(md) == "" {
		return nil, nil, nil
	}
	cleaned := stripMarkdownCode(md)

	seenUUID := make(map[uuid.UUID]struct{})
	seenTitle := make(map[string]struct{})
	for _, m := range wikiLinkRe.FindAllStringSubmatch(cleaned, maxLinksPerPage*2) {
		raw := strings.TrimSpace(m[1])
		if idx := strings.IndexByte(raw, '|'); idx >= 0 {
			raw = strings.TrimSpace(raw[:idx])
		}
		if idx := strings.IndexByte(raw, '#'); idx >= 0 {
			raw = strings.TrimSpace(raw[:idx])
		}
		if raw == "" || utf8.RuneCountInString(raw) > maxTitleRunes {
			continue
		}
		if u, err := id.Parse(raw); err == nil {
			if _, ok := seenUUID[u]; !ok {
				seenUUID[u] = struct{}{}
				pageUUIDs = append(pageUUIDs, u)
			}
			continue
		}
		lower := strings.ToLower(raw)
		if _, ok := seenTitle[lower]; !ok {
			seenTitle[lower] = struct{}{}
			pageTitles = append(pageTitles, lower)
		}
	}

	seenIdent := make(map[string]struct{})
	addIdent := func(ident string) {
		if ident == "" {
			return
		}
		if _, ok := seenIdent[ident]; !ok {
			seenIdent[ident] = struct{}{}
			issueIdents = append(issueIdents, ident)
		}
	}
	for _, idx := range issueIdentRe.FindAllStringSubmatchIndex(cleaned, maxLinksPerPage*2) {
		start, end := idx[2], idx[3]
		if !isIdentBoundaryBefore(cleaned, start) || !isIdentBoundaryAfter(cleaned, end) {
			continue
		}
		ident := cleaned[start:end]
		addIdent(ident)
		// For hyphenated tokens like "fix-FE-CORE-42", also emit hyphen-boundary suffixes
		// ("FE-CORE-42", "CORE-42") while keeping the full identifier first.
		numSep := strings.LastIndexByte(ident, '-')
		for i := 0; i < numSep; i++ {
			if ident[i] == '-' && i+1 < numSep {
				addIdent(ident[i+1:])
			}
		}
	}
	return pageUUIDs, pageTitles, issueIdents
}

func isIdentBoundaryBefore(s string, idx int) bool {
	if idx <= 0 {
		return true
	}
	r := rune(s[idx-1])
	if s[idx-1] >= 0x80 {
		// Decode previous UTF-8 rune for multi-byte chars.
		rs := []rune(s[:idx])
		r = rs[len(rs)-1]
	}
	return !(r == '_' || r == '.' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
}

func isIdentBoundaryAfter(s string, idx int) bool {
	if idx >= len(s) {
		return true
	}
	r := rune(s[idx])
	return !(r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
}

type linkScope struct {
	allProjects bool
	wsRole      string
	projIDs     []uuid.UUID
}

func buildPageLinkScopeClause(scope *linkScope, nextArg int) (clause string, args []any, skip bool) {
	if scope == nil || scope.allProjects {
		return "", nil, false
	}
	if scope.wsRole == auth.RoleGuest {
		if len(scope.projIDs) == 0 {
			return "", nil, true
		}
		return " AND project_id = ANY($" + string(rune('0'+nextArg)) + ")", []any{scope.projIDs}, false
	}
	return " AND (project_id IS NULL OR project_id = ANY($" + string(rune('0'+nextArg)) + "))", []any{scope.projIDs}, false
}

func buildIssueLinkScopeClause(scope *linkScope, nextArg int) (clause string, args []any, skip bool) {
	if scope == nil || scope.allProjects {
		return "", nil, false
	}
	if len(scope.projIDs) == 0 {
		return "", nil, true
	}
	return " AND project_id = ANY($" + string(rune('0'+nextArg)) + ")", []any{scope.projIDs}, false
}

// SyncLinksFromMarkdown parses [[...]] wiki links and issue identifiers (e.g. PROJ-123)
// from markdown and atomically replaces the outgoing links in page_links for pageID.
// Prefer SyncLinksFromMarkdownForUser when an editing userID is known so target resolution
// is scoped to projects readable by that user.
func SyncLinksFromMarkdown(ctx context.Context, pool *db.Manager, wsID, pageID uuid.UUID, markdown string) error {
	return syncLinksFromMarkdown(ctx, pool, wsID, pageID, markdown, nil)
}

// SyncLinksFromMarkdownForUser parses [[...]] wiki links and issue identifiers (e.g. PROJ-123)
// from markdown and atomically replaces the outgoing links in page_links for pageID, resolving
// target pages and issues only within projects readable by userID.
func SyncLinksFromMarkdownForUser(ctx context.Context, pool *db.Manager, wsID, pageID, userID uuid.UUID, markdown string) error {
	return syncLinksFromMarkdown(ctx, pool, wsID, pageID, markdown, &userID)
}

func syncLinksFromMarkdown(ctx context.Context, pool *db.Manager, wsID, pageID uuid.UUID, markdown string, userID *uuid.UUID) error {
	if pool == nil {
		return errors.New("database manager is required")
	}
	var scope *linkScope
	if userID != nil {
		allowedMap, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, pool, wsID, *userID)
		if err != nil {
			return err
		}
		scope = &linkScope{
			allProjects: allProjects,
			wsRole:      wsRole,
			projIDs:     mapKeys(allowedMap),
		}
	}

	pageUUIDs, pageTitles, issueIdents := extractMarkdownRefs(markdown)

	links := make([]linkKey, 0)
	seen := make(map[linkKey]struct{})
	addLink := func(tt string, tid uuid.UUID) {
		if len(links) >= maxLinksPerPage {
			return
		}
		if tt == TargetPage && tid == pageID {
			return
		}
		k := linkKey{targetType: tt, targetID: tid}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		links = append(links, k)
	}

	pageClause, pageScopeArgs, skipPages := buildPageLinkScopeClause(scope, 4)
	if !skipPages && len(pageUUIDs) > 0 {
		qArgs := append([]any{wsID, pageUUIDs, pageID}, pageScopeArgs...)
		rows, err := pool.Query(ctx, `
			SELECT id FROM pages
			WHERE workspace_id = $1 AND id = ANY($2) AND id <> $3`+pageClause, qArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pid uuid.UUID
			if err := rows.Scan(&pid); err != nil {
				rows.Close()
				return err
			}
			addLink(TargetPage, pid)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	if !skipPages && len(pageTitles) > 0 {
		qArgs := append([]any{wsID, pageTitles, pageID}, pageScopeArgs...)
		rows, err := pool.Query(ctx, `
			SELECT id FROM pages
			WHERE workspace_id = $1 AND LOWER(title) = ANY($2) AND id <> $3`+pageClause, qArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pid uuid.UUID
			if err := rows.Scan(&pid); err != nil {
				rows.Close()
				return err
			}
			addLink(TargetPage, pid)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	issueClause, issueScopeArgs, skipIssues := buildIssueLinkScopeClause(scope, 3)
	if !skipIssues && len(issueIdents) > 0 {
		qArgs := append([]any{wsID, issueIdents}, issueScopeArgs...)
		rows, err := pool.Query(ctx, `
			SELECT id FROM issues
			WHERE workspace_id = $1 AND identifier = ANY($2)`+issueClause, qArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var iid uuid.UUID
			if err := rows.Scan(&iid); err != nil {
				rows.Close()
				return err
			}
			addLink(TargetIssue, iid)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		DELETE FROM page_links WHERE workspace_id = $1 AND source_page_id = $2
	`, wsID, pageID); err != nil {
		return err
	}

	for _, lk := range links {
		if _, err := tx.Exec(ctx, `
			INSERT INTO page_links (id, workspace_id, source_page_id, target_type, target_id)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (source_page_id, target_type, target_id) DO NOTHING
		`, id.New(), wsID, pageID, lk.targetType, lk.targetID); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

func (h *Handler) checkEntityReadable(ctx context.Context, wsID uuid.UUID, userID uuid.UUID, targetType string, targetID uuid.UUID) (bool, *uuid.UUID, string, string, error) {
	switch targetType {
	case TargetPage:
		var projID *uuid.UUID
		var title string
		err := h.db.QueryRow(ctx, `
			SELECT project_id, title FROM pages WHERE id = $1 AND workspace_id = $2
		`, targetID, wsID).Scan(&projID, &title)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		access, err := h.resolveScopeAccess(ctx, wsID, projID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return access.canRead, projID, title, "", nil

	case TargetIssue:
		var projID uuid.UUID
		var title, ident string
		err := h.db.QueryRow(ctx, `
			SELECT project_id, title, identifier FROM issues WHERE id = $1 AND workspace_id = $2
		`, targetID, wsID).Scan(&projID, &title, &ident)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return access.CanRead, &projID, title, ident, nil

	case TargetCycle:
		var projID uuid.UUID
		var name, status string
		err := h.db.QueryRow(ctx, `
			SELECT c.project_id, c.name, c.status
			FROM cycles c
			JOIN projects p ON p.id = c.project_id
			WHERE c.id = $1 AND p.workspace_id = $2
		`, targetID, wsID).Scan(&projID, &name, &status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return access.CanRead, &projID, name, status, nil

	case TargetModule:
		var projID uuid.UUID
		var name, status string
		err := h.db.QueryRow(ctx, `
			SELECT m.project_id, m.name, m.status
			FROM modules m
			JOIN projects p ON p.id = m.project_id
			WHERE m.id = $1 AND p.workspace_id = $2
		`, targetID, wsID).Scan(&projID, &name, &status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		access, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, userID)
		if err != nil {
			var apiErr *httpx.APIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return access.CanRead, &projID, name, status, nil

	case TargetNode:
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil || wsRole == auth.RoleGuest {
			return false, nil, "", "", err
		}
		var name, status string
		err = h.db.QueryRow(ctx, `
			SELECT name, status FROM nodes
			WHERE id = $1 AND workspace_id = $2
			  AND (node_kind <> 'compute' OR `+compute.NodeAccessPredicate("nodes.workspace_id", "nodes.id", "$3", "$4")+`)
		`, targetID, wsID, auth.IsWorkspaceManager(wsRole), userID).Scan(&name, &status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return true, nil, name, status, nil

	case TargetPrinter:
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil || wsRole == auth.RoleGuest {
			return false, nil, "", "", err
		}
		var name, model string
		err = h.db.QueryRow(ctx, `
			SELECT name, model FROM node_printers WHERE id = $1 AND workspace_id = $2
		`, targetID, wsID).Scan(&name, &model)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return true, nil, name, model, nil

	case TargetComputeJob:
		wsRole, err := auth.GetWorkspaceRole(ctx, h.db, wsID, userID)
		if err != nil || wsRole == auth.RoleGuest {
			return false, nil, "", "", err
		}
		var name, status string
		err = h.db.QueryRow(ctx, `
			SELECT name, status FROM compute_jobs
			WHERE id = $1 AND workspace_id = $2
			  AND `+compute.NodeAccessPredicate("compute_jobs.workspace_id", "compute_jobs.node_id", "$3", "$4")+`
		`, targetID, wsID, auth.IsWorkspaceManager(wsRole), userID).Scan(&name, &status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, "", "", nil
			}
			return false, nil, "", "", err
		}
		return true, nil, name, status, nil

	default:
		return false, nil, "", "", httpx.BadRequest("INVALID_TARGET_TYPE", "unsupported target_type")
	}
}

// GetLinks returns readable outgoing links for a page.
func (h *Handler) GetLinks(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ctx := r.Context()
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, source_page_id, target_type, target_id, created_at
		FROM page_links
		WHERE workspace_id = $1 AND source_page_id = $2
		ORDER BY created_at ASC, id ASC
	`, pm.workspaceID, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	raw := make([]PageLinkItem, 0)
	for rows.Next() {
		var item PageLinkItem
		if scanErr := rows.Scan(&item.ID, &item.WorkspaceID, &item.SourcePageID, &item.TargetType, &item.TargetID, &item.CreatedAt); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		raw = append(raw, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	items := make([]PageLinkItem, 0, len(raw))
	for _, item := range raw {
		readable, projID, title, sub, checkErr := h.checkEntityReadable(ctx, pm.workspaceID, principal.UserID, item.TargetType, item.TargetID)
		if checkErr != nil {
			httpx.WriteError(w, checkErr)
			return
		}
		if !readable {
			continue
		}
		item.ProjectID = projID
		item.TargetTitle = title
		item.TargetSub = sub
		items = append(items, item)
	}

	httpx.WriteJSON(w, http.StatusOK, items)
}

// PutLinks replaces all outgoing links for a page after validating target access.
func (h *Handler) PutLinks(w http.ResponseWriter, r *http.Request) {
	pm, access, principal, err := h.requirePageAccess(r, true)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if pm.isLocked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be edited by admins"))
		return
	}

	var req putLinksRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if len(req.Links) > maxLinksPerPage {
		httpx.WriteError(w, httpx.BadRequest("TOO_MANY_LINKS", "at most 200 links per page are allowed"))
		return
	}

	ctx := r.Context()
	dedup := make([]linkKey, 0, len(req.Links))
	seen := make(map[linkKey]struct{}, len(req.Links))
	for _, in := range req.Links {
		tt := strings.TrimSpace(in.TargetType)
		if !validLinkTargets[tt] {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_TYPE", "unsupported target_type"))
			return
		}
		if in.TargetID == uuid.Nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET", "target_id is required"))
			return
		}
		if tt == TargetPage && in.TargetID == pm.id {
			httpx.WriteError(w, httpx.BadRequest("SELF_LINK", "page cannot link to itself"))
			return
		}
		k := linkKey{targetType: tt, targetID: in.TargetID}
		if _, ok := seen[k]; ok {
			continue
		}
		readable, _, _, _, checkErr := h.checkEntityReadable(ctx, pm.workspaceID, principal.UserID, tt, in.TargetID)
		if checkErr != nil {
			httpx.WriteError(w, checkErr)
			return
		}
		if !readable {
			httpx.WriteError(w, httpx.NotFound("link target not found"))
			return
		}
		seen[k] = struct{}{}
		dedup = append(dedup, k)
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `
		SELECT is_locked FROM pages WHERE id = $1 AND workspace_id = $2 FOR UPDATE
	`, pm.id, pm.workspaceID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("page not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if locked && !access.canAdmin {
		httpx.WriteError(w, httpx.Forbidden("PAGE_LOCKED", "page is locked and can only be edited by admins"))
		return
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM page_links WHERE workspace_id = $1 AND source_page_id = $2
	`, pm.workspaceID, pm.id); err != nil {
		httpx.WriteError(w, err)
		return
	}
	for _, lk := range dedup {
		if _, err := tx.Exec(ctx, `
			INSERT INTO page_links (id, workspace_id, source_page_id, target_type, target_id)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (source_page_id, target_type, target_id) DO NOTHING
		`, id.New(), pm.workspaceID, pm.id, lk.targetType, lk.targetID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.publishEvent(ctx, "page.links_updated", pm.workspaceID, pm.projectID, &pm.id)
	h.GetLinks(w, r)
}

func (h *Handler) queryBacklinks(ctx context.Context, wsID, userID uuid.UUID, targetType string, targetID uuid.UUID) ([]BacklinkItem, error) {
	allowedMap, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, userID)
	if err != nil {
		return nil, err
	}

	var rows pgx.Rows
	switch {
	case allProjects:
		rows, err = h.db.Query(ctx, `
			SELECT pl.id, p.id, p.title, p.project_id, p.updated_at, pl.created_at
			FROM page_links pl
			JOIN pages p ON p.id = pl.source_page_id
			WHERE pl.workspace_id = $1 AND pl.target_type = $2 AND pl.target_id = $3
			ORDER BY p.updated_at DESC, pl.created_at DESC
		`, wsID, targetType, targetID)
	case wsRole == auth.RoleGuest:
		projIDs := mapKeys(allowedMap)
		if len(projIDs) == 0 {
			return make([]BacklinkItem, 0), nil
		}
		rows, err = h.db.Query(ctx, `
			SELECT pl.id, p.id, p.title, p.project_id, p.updated_at, pl.created_at
			FROM page_links pl
			JOIN pages p ON p.id = pl.source_page_id
			WHERE pl.workspace_id = $1 AND pl.target_type = $2 AND pl.target_id = $3
			  AND p.project_id = ANY($4)
			ORDER BY p.updated_at DESC, pl.created_at DESC
		`, wsID, targetType, targetID, projIDs)
	default:
		projIDs := mapKeys(allowedMap)
		rows, err = h.db.Query(ctx, `
			SELECT pl.id, p.id, p.title, p.project_id, p.updated_at, pl.created_at
			FROM page_links pl
			JOIN pages p ON p.id = pl.source_page_id
			WHERE pl.workspace_id = $1 AND pl.target_type = $2 AND pl.target_id = $3
			  AND (p.project_id IS NULL OR p.project_id = ANY($4))
			ORDER BY p.updated_at DESC, pl.created_at DESC
		`, wsID, targetType, targetID, projIDs)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]BacklinkItem, 0)
	for rows.Next() {
		var item BacklinkItem
		if scanErr := rows.Scan(&item.LinkID, &item.SourcePageID, &item.Title, &item.ProjectID, &item.UpdatedAt, &item.CreatedAt); scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// GetBacklinks returns all readable pages linking to the specified page.
func (h *Handler) GetBacklinks(w http.ResponseWriter, r *http.Request) {
	pm, _, principal, err := h.requirePageAccess(r, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	items, err := h.queryBacklinks(r.Context(), pm.workspaceID, principal.UserID, TargetPage, pm.id)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

// GetEntityBacklinks returns all readable pages linking to an arbitrary workspace entity.
func (h *Handler) GetEntityBacklinks(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetType := strings.TrimSpace(chi.URLParam(r, "targetType"))
	if !validLinkTargets[targetType] {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET_TYPE", "unsupported target_type"))
		return
	}
	targetID, err := httpx.ParseUUIDParam(r, "targetId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	readable, _, _, _, err := h.checkEntityReadable(r.Context(), wsID, principal.UserID, targetType, targetID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !readable {
		httpx.WriteError(w, httpx.NotFound("entity not found"))
		return
	}

	items, err := h.queryBacklinks(r.Context(), wsID, principal.UserID, targetType, targetID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}
