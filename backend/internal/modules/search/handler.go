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

type Response struct {
	Issues      []IssueHit `json:"issues"`
	Pages       []PageHit  `json:"pages"`
	TotalIssues int64      `json:"total_issues"`
	TotalPages  int64      `json:"total_pages"`
	Limit       int        `json:"limit"`
	Offset      int        `json:"offset"`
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

	args = append(args, likePattern(q))
	fullPatIdx = len(args)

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
		wsID, filterProjID, allProjects, allowedSlice, q, tokens,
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
		wsID, filterProjID, allProjects, allowedSlice, q, tokens,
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

	args = append(args, likePattern(q))
	fullPatIdx = len(args)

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
		wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens,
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
		wsID, filterProjID, allProjects, wsRole, allowedSlice, q, tokens,
	)
	return fmt.Sprintf(`SELECT COUNT(*) FROM pages pg WHERE %s AND %s`, scope, matchClause), args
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
		Issues: make([]IssueHit, 0),
		Pages:  make([]PageHit, 0),
		Limit:  limit,
		Offset: offset,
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
		defer pageRows.Close()
		for pageRows.Next() {
			var hit PageHit
			var content string
			if scanErr := pageRows.Scan(
				&hit.ID, &hit.ProjectID, &hit.Title, &content, &hit.IsLocked, &hit.UpdatedAt,
			); scanErr != nil {
				httpx.WriteError(w, scanErr)
				return
			}
			hit.Snippet = makeSnippet(content, 160)
			resp.Pages = append(resp.Pages, hit)
		}
		if err := pageRows.Err(); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	httpx.WriteJSON(w, http.StatusOK, resp)
}
