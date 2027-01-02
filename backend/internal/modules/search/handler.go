package search

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	maxResultsPerType = 20
	maxSearchLimit    = 100
	maxSearchTokens   = 8
)

type Handler struct {
	db *db.Manager
}

func NewHandler(db *db.Manager) *Handler {
	return &Handler{db: db}
}

type IssueHit struct {
	ID                uuid.UUID `json:"id"`
	ProjectID         uuid.UUID `json:"project_id"`
	ProjectIdentifier string    `json:"project_identifier"`
	SequenceID        int       `json:"sequence_id"`
	Identifier        string    `json:"identifier"`
	Title             string    `json:"title"`
	Priority          string    `json:"priority"`
	StateID           uuid.UUID `json:"state_id"`
	StateName         string    `json:"state_name"`
	StateColor        string    `json:"state_color"`
	StateGroup        string    `json:"state_group"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type PageHit struct {
	ID        uuid.UUID  `json:"id"`
	ProjectID *uuid.UUID `json:"project_id"`
	Title     string     `json:"title"`
	Snippet   string     `json:"snippet"`
	IsLocked  bool       `json:"is_locked"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type ChannelMessageHit struct {
	ID          uuid.UUID  `json:"id"`
	ChannelID   uuid.UUID  `json:"channel_id"`
	ChannelName string     `json:"channel_name"`
	ProjectID   *uuid.UUID `json:"project_id"`
	AuthorID    *uuid.UUID `json:"author_id"`
	AuthorName  string     `json:"author_name"`
	Snippet     string     `json:"snippet"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type Response struct {
	Issues               []IssueHit          `json:"issues"`
	Pages                []PageHit           `json:"pages"`
	ChannelMessages      []ChannelMessageHit `json:"channel_messages"`
	TotalIssues          int64               `json:"total_issues"`
	TotalPages           int64               `json:"total_pages"`
	TotalChannelMessages int64               `json:"total_channel_messages"`
	Limit                int                 `json:"limit"`
	Offset               int                 `json:"offset"`
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// tokenizeQuery splits a search query into deduplicated whitespace-delimited
// tokens capped at maxSearchTokens so multi-word CJK/ASCII queries match with
// AND semantics without unbounded SQL expansion.
func tokenizeQuery(q string) []string {
	fields := strings.Fields(q)
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(fields))
	tokens := make([]string, 0, min(len(fields), maxSearchTokens))
	for _, f := range fields {
		key := strings.ToLower(f)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		tokens = append(tokens, f)
		if len(tokens) >= maxSearchTokens {
			break
		}
	}
	return tokens
}

func likePattern(term string) string {
	return "%" + escapeLike(term) + "%"
}

func buildIssueSearchArgs(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
	includeRankArgs bool,
) (scope, matchClause, allTitleRank string, qIdx, fullPatIdx int, args []any) {
	args = []any{wsID}
	scope = "i.workspace_id = $1"
	switch {
	case filterProjID != nil:
		args = append(args, *filterProjID)
		scope += fmt.Sprintf(" AND i.project_id = $%d", len(args))
	case allProjects:
		// workspace-scoped across all projects
	default:
		args = append(args, allowedSlice)
		scope += fmt.Sprintf(" AND i.project_id = ANY($%d)", len(args))
	}

	args = append(args, q)
	qIdx = len(args)

	if includeRankArgs {
		args = append(args, likePattern(q))
		fullPatIdx = len(args)
	}

	tokenMatchParts := make([]string, 0, len(tokens))
	tokenTitleParts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		args = append(args, likePattern(tok))
		pIdx := len(args)
		tokenMatchParts = append(tokenMatchParts, fmt.Sprintf(
			`(i.identifier ILIKE $%d ESCAPE '\' OR i.title ILIKE $%d ESCAPE '\' OR i.description ILIKE $%d ESCAPE '\')`,
			pIdx, pIdx, pIdx,
		))
		tokenTitleParts = append(tokenTitleParts, fmt.Sprintf(`i.title ILIKE $%d ESCAPE '\'`, pIdx))
	}

	matchClause = fmt.Sprintf(`i.search_vec @@ plainto_tsquery('simple', $%d)`, qIdx)
	if len(tokenMatchParts) > 0 {
		matchClause = fmt.Sprintf("(%s OR (%s))", matchClause, strings.Join(tokenMatchParts, " AND "))
	}

	allTitleRank = fmt.Sprintf(`CASE WHEN i.title ILIKE $%d ESCAPE '\' THEN 0 ELSE 1 END`, fullPatIdx)
	if len(tokenTitleParts) > 1 {
		allTitleRank = fmt.Sprintf("CASE WHEN (%s) THEN 0 ELSE 1 END", strings.Join(tokenTitleParts, " AND "))
	}
	return scope, matchClause, allTitleRank, qIdx, fullPatIdx, args
}

func buildIssueSearchQuery(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
	limit, offset int,
) (string, []any) {
	scope, matchClause, allTitleRank, qIdx, fullPatIdx, args := buildIssueSearchArgs(
		wsID, filterProjID, allProjects, allowedSlice, q, tokens, true,
	)
	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	sql := fmt.Sprintf(`
		SELECT i.id, i.project_id, p.identifier, i.sequence_id, i.identifier, i.title,
		       i.priority, s.id, s.name, s.color, s.state_group, i.updated_at
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN states s ON s.id = i.state_id
		WHERE %s
		  AND %s
		ORDER BY
		    (CASE WHEN i.identifier ILIKE $%d ESCAPE '\' THEN 0 ELSE 1 END),
		    (CASE WHEN i.title ILIKE $%d ESCAPE '\' THEN 0 ELSE 1 END),
		    (%s),
		    ts_rank(i.search_vec, plainto_tsquery('simple', $%d)) DESC,
		    i.updated_at DESC
		LIMIT $%d OFFSET $%d
	`, scope, matchClause, fullPatIdx, fullPatIdx, allTitleRank, qIdx, limitIdx, offsetIdx)
	return sql, args
}

func buildIssueCountQuery(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
) (string, []any) {
	scope, matchClause, _, _, _, args := buildIssueSearchArgs(
		wsID, filterProjID, allProjects, allowedSlice, q, tokens, false,
	)
	return fmt.Sprintf(`SELECT COUNT(*) FROM issues i WHERE %s AND %s`, scope, matchClause), args
}

func buildPageSearchArgs(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
	includeRankArgs bool,
) (scope, matchClause, allTitleRank string, qIdx, fullPatIdx int, args []any) {
	args = []any{wsID}
	scope = "pg.workspace_id = $1"
	switch {
	case filterProjID != nil:
		args = append(args, *filterProjID)
		scope += fmt.Sprintf(" AND pg.project_id = $%d", len(args))
	case allProjects:
		// workspace-scoped across all pages
	case wsRole == auth.RoleGuest:
		args = append(args, allowedSlice)
		scope += fmt.Sprintf(" AND pg.project_id = ANY($%d)", len(args))
	default:
		args = append(args, allowedSlice)
		scope += fmt.Sprintf(" AND (pg.project_id IS NULL OR pg.project_id = ANY($%d))", len(args))
	}

	args = append(args, q)
	qIdx = len(args)

	if includeRankArgs {
		args = append(args, likePattern(q))
		fullPatIdx = len(args)
	}

	tokenMatchParts := make([]string, 0, len(tokens))
	tokenTitleParts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		args = append(args, likePattern(tok))
		pIdx := len(args)
		tokenMatchParts = append(tokenMatchParts, fmt.Sprintf(
			`(pg.title ILIKE $%d ESCAPE '\' OR pg.content ILIKE $%d ESCAPE '\')`,
			pIdx, pIdx,
		))
		tokenTitleParts = append(tokenTitleParts, fmt.Sprintf(`pg.title ILIKE $%d ESCAPE '\'`, pIdx))
	}

	matchClause = fmt.Sprintf(`pg.search_vec @@ plainto_tsquery('simple', $%d)`, qIdx)
	if len(tokenMatchParts) > 0 {
		matchClause = fmt.Sprintf("(%s OR (%s))", matchClause, strings.Join(tokenMatchParts, " AND "))
	}

	allTitleRank = fmt.Sprintf(`CASE WHEN pg.title ILIKE $%d ESCAPE '\' THEN 0 ELSE 1 END`, fullPatIdx)
	if len(tokenTitleParts) > 1 {
		allTitleRank = fmt.Sprintf("CASE WHEN (%s) THEN 0 ELSE 1 END", strings.Join(tokenTitleParts, " AND "))
	}
	return scope, matchClause, allTitleRank, qIdx, fullPatIdx, args
}

func buildPageSearchQuery(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
	limit, offset int,
) (string, []any) {
	scope, matchClause, allTitleRank, qIdx, fullPatIdx, args := buildPageSearchArgs(
		wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens, true,
	)
	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	sql := fmt.Sprintf(`
		SELECT pg.id, pg.project_id, pg.title, pg.content, pg.is_locked, pg.updated_at
		FROM pages pg
		WHERE %s
		  AND %s
		ORDER BY
		    (CASE WHEN pg.title ILIKE $%d ESCAPE '\' THEN 0 ELSE 1 END),
		    (%s),
		    ts_rank(pg.search_vec, plainto_tsquery('simple', $%d)) DESC,
		    pg.updated_at DESC
		LIMIT $%d OFFSET $%d
	`, scope, matchClause, fullPatIdx, allTitleRank, qIdx, limitIdx, offsetIdx)
	return sql, args
}

func buildPageCountQuery(
	wsID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	q string,
	tokens []string,
) (string, []any) {
	scope, matchClause, _, _, _, args := buildPageSearchArgs(
		wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens, false,
	)
	return fmt.Sprintf(`SELECT COUNT(*) FROM pages pg WHERE %s AND %s`, scope, matchClause), args
}

func buildChannelMessageSearchArgs(
	wsID uuid.UUID,
	userID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	tokens []string,
) (scope, matchClause string, args []any) {
	isManager := auth.IsWorkspaceManager(wsRole)
	args = []any{wsID, userID, isManager}
	scope = "c.workspace_id = $1"

	// Private channel visibility matches channel.Handler.ListChannels:
	// - 1v1 DM channels (slug "dm:<u1>:<u2>"): strictly visible to the two participants only
	// - workspace managers see all non-DM private channels
	// - workspace private channel: creator only
	// - project private channel: project admin, or creator with project write role
	privClause := `(
		(c.project_id IS NULL AND c.slug LIKE 'dm:%' AND (SPLIT_PART(c.slug, ':', 2) = $2::uuid::text OR SPLIT_PART(c.slug, ':', 3) = $2::uuid::text))
		OR (c.slug NOT LIKE 'dm:%' AND (c.is_private = FALSE OR $3 = TRUE`
	if !isManager {
		privClause += ` OR (c.project_id IS NULL AND c.created_by = $2::uuid)`
		privClause += ` OR (c.project_id IS NOT NULL AND EXISTS (
			SELECT 1 FROM project_members pm
			WHERE pm.project_id = c.project_id AND pm.user_id = $2::uuid
			  AND (pm.role = 'admin' OR (pm.role = 'member' AND c.created_by = $2::uuid))
		))`
		// For public projects where member has no explicit project_members row,
		// they have implicit member (write) access and can see their own private channel.
		if wsRole != auth.RoleGuest {
			privClause += ` OR (c.project_id IS NOT NULL AND c.created_by = $2::uuid AND NOT EXISTS (
				SELECT 1 FROM project_members pm
				WHERE pm.project_id = c.project_id AND pm.user_id = $2::uuid
			))`
		}
	}
	privClause += `)))`
	scope += " AND " + privClause

	switch {
	case filterProjID != nil:
		args = append(args, *filterProjID)
		scope += fmt.Sprintf(" AND c.project_id = $%d", len(args))
	case allProjects:
		// workspace-scoped across all channels
	case wsRole == auth.RoleGuest:
		args = append(args, allowedSlice)
		scope += fmt.Sprintf(" AND c.project_id = ANY($%d)", len(args))
	default:
		args = append(args, allowedSlice)
		scope += fmt.Sprintf(" AND (c.project_id IS NULL OR c.project_id = ANY($%d))", len(args))
	}

	tokenParts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		args = append(args, likePattern(tok))
		pIdx := len(args)
		tokenParts = append(tokenParts, fmt.Sprintf(`m.body ILIKE $%d ESCAPE '\'`, pIdx))
	}
	matchClause = "TRUE"
	if len(tokenParts) > 0 {
		matchClause = "(" + strings.Join(tokenParts, " AND ") + ")"
	}
	return scope, matchClause, args
}

func buildChannelMessageSearchQuery(
	wsID uuid.UUID,
	userID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	tokens []string,
	limit, offset int,
) (string, []any) {
	scope, matchClause, args := buildChannelMessageSearchArgs(
		wsID, userID, filterProjID, allProjects, wsRole, allowedSlice, tokens,
	)
	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)
	sql := fmt.Sprintf(`
		SELECT m.id, m.channel_id, c.name, c.project_id, m.author_id, COALESCE(u.name, ''),
		       m.body, m.created_at, m.updated_at
		FROM channel_messages m
		JOIN channels c ON c.id = m.channel_id
		LEFT JOIN users u ON u.id = m.author_id
		WHERE %s
		  AND %s
		ORDER BY m.created_at DESC
		LIMIT $%d OFFSET $%d
	`, scope, matchClause, limitIdx, offsetIdx)
	return sql, args
}

func buildChannelMessageCountQuery(
	wsID uuid.UUID,
	userID uuid.UUID,
	filterProjID *uuid.UUID,
	allProjects bool,
	wsRole string,
	allowedSlice []uuid.UUID,
	tokens []string,
) (string, []any) {
	scope, matchClause, args := buildChannelMessageSearchArgs(
		wsID, userID, filterProjID, allProjects, wsRole, allowedSlice, tokens,
	)
	return fmt.Sprintf(`
		SELECT COUNT(*)
		FROM channel_messages m
		JOIN channels c ON c.id = m.channel_id
		WHERE %s AND %s
	`, scope, matchClause), args
}

func makeSnippet(content string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(content), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	return string(runes[:maxRunes]) + "..."
}

func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	principal := auth.MustPrincipal(r.Context())

	allowedIDs, allProjects, wsRole, err := auth.AccessibleProjectIDs(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var filterProjID *uuid.UUID
	if rawProj := strings.TrimSpace(r.URL.Query().Get("project_id")); rawProj != "" {
		pid, parseErr := id.Parse(rawProj)
		if parseErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid project_id"))
			return
		}
		if !allProjects {
			if _, ok := allowedIDs[pid]; !ok {
				httpx.WriteError(w, httpx.NotFound("project not found"))
				return
			}
		}
		filterProjID = &pid
	}

	limit, offset := httpx.ParsePagination(r, maxResultsPerType, maxSearchLimit)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	resp := Response{
		Issues:          make([]IssueHit, 0),
		Pages:           make([]PageHit, 0),
		ChannelMessages: make([]ChannelMessageHit, 0),
		Limit:           limit,
		Offset:          offset,
	}
	if q == "" {
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	tokens := tokenizeQuery(q)
	allowedSlice := make([]uuid.UUID, 0, len(allowedIDs))
	for pid := range allowedIDs {
		allowedSlice = append(allowedSlice, pid)
	}

	// Search issues within accessible projects.
	var issueRows pgx.Rows
	if filterProjID != nil || allProjects || len(allowedSlice) > 0 {
		cntSQL, cntArgs := buildIssueCountQuery(wsID, filterProjID, allProjects, allowedSlice, q, tokens)
		if err := h.db.QueryRow(r.Context(), cntSQL, cntArgs...).Scan(&resp.TotalIssues); err != nil {
			httpx.WriteError(w, err)
			return
		}
		sql, args := buildIssueSearchQuery(wsID, filterProjID, allProjects, allowedSlice, q, tokens, limit, offset)
		issueRows, err = h.db.Query(r.Context(), sql, args...)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if issueRows != nil {
		for issueRows.Next() {
			var hit IssueHit
			if scanErr := issueRows.Scan(
				&hit.ID, &hit.ProjectID, &hit.ProjectIdentifier, &hit.SequenceID, &hit.Identifier, &hit.Title,
				&hit.Priority, &hit.StateID, &hit.StateName, &hit.StateColor, &hit.StateGroup, &hit.UpdatedAt,
			); scanErr != nil {
				issueRows.Close()
				httpx.WriteError(w, scanErr)
				return
			}
			resp.Issues = append(resp.Issues, hit)
		}
		rowsErr := issueRows.Err()
		issueRows.Close()
		if rowsErr != nil {
			httpx.WriteError(w, rowsErr)
			return
		}
	}

	// Search pages respecting project ACL and hiding workspace pages from guests.
	var pageRows pgx.Rows
	if filterProjID != nil || allProjects || wsRole != auth.RoleGuest || len(allowedSlice) > 0 {
		cntSQL, cntArgs := buildPageCountQuery(wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens)
		if err := h.db.QueryRow(r.Context(), cntSQL, cntArgs...).Scan(&resp.TotalPages); err != nil {
			httpx.WriteError(w, err)
			return
		}
		sql, args := buildPageSearchQuery(wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens, limit, offset)
		pageRows, err = h.db.Query(r.Context(), sql, args...)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if pageRows != nil {
		for pageRows.Next() {
			var hit PageHit
			var content string
			if scanErr := pageRows.Scan(
				&hit.ID, &hit.ProjectID, &hit.Title, &content, &hit.IsLocked, &hit.UpdatedAt,
			); scanErr != nil {
				pageRows.Close()
				httpx.WriteError(w, scanErr)
				return
			}
			hit.Snippet = makeSnippet(content, 160)
			resp.Pages = append(resp.Pages, hit)
		}
		rowsErr := pageRows.Err()
		pageRows.Close()
		if rowsErr != nil {
			httpx.WriteError(w, rowsErr)
			return
		}
	}

	// Search channel messages respecting workspace/project and private channel ACLs.
	if filterProjID != nil || allProjects || wsRole != auth.RoleGuest || len(allowedSlice) > 0 {
		cntSQL, cntArgs := buildChannelMessageCountQuery(wsID, principal.UserID, filterProjID, allProjects, wsRole, allowedSlice, tokens)
		if err := h.db.QueryRow(r.Context(), cntSQL, cntArgs...).Scan(&resp.TotalChannelMessages); err != nil {
			httpx.WriteError(w, err)
			return
		}
		sql, args := buildChannelMessageSearchQuery(wsID, principal.UserID, filterProjID, allProjects, wsRole, allowedSlice, tokens, limit, offset)
		chRows, chErr := h.db.Query(r.Context(), sql, args...)
		if chErr != nil {
			httpx.WriteError(w, chErr)
			return
		}
		defer chRows.Close()
		for chRows.Next() {
			var hit ChannelMessageHit
			var body string
			if scanErr := chRows.Scan(
				&hit.ID, &hit.ChannelID, &hit.ChannelName, &hit.ProjectID,
				&hit.AuthorID, &hit.AuthorName, &body, &hit.CreatedAt, &hit.UpdatedAt,
			); scanErr != nil {
				httpx.WriteError(w, scanErr)
				return
			}
			hit.Snippet = makeSnippet(body, 160)
			resp.ChannelMessages = append(resp.ChannelMessages, hit)
		}
		if err := chRows.Err(); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	httpx.WriteJSON(w, http.StatusOK, resp)
}
