package search

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
	"github.com/infoflow/infoflow/backend/internal/db"
)

const maxResultsPerType = 20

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
	Issues []IssueHit `json:"issues"`
	Pages  []PageHit  `json:"pages"`
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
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

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	resp := Response{
		Issues: make([]IssueHit, 0),
		Pages:  make([]PageHit, 0),
	}
	if q == "" {
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	pattern := "%" + escapeLike(q) + "%"
	allowedSlice := make([]uuid.UUID, 0, len(allowedIDs))
	for pid := range allowedIDs {
		allowedSlice = append(allowedSlice, pid)
	}

	// Search issues within accessible projects.
	var issueRows pgx.Rows
	switch {
	case filterProjID != nil:
		issueRows, err = h.db.Query(r.Context(), `
			SELECT i.id, i.project_id, p.identifier, i.sequence_id, i.identifier, i.title,
			       i.priority, s.id, s.name, s.color, s.state_group, i.updated_at
			FROM issues i
			JOIN projects p ON p.id = i.project_id
			JOIN states s ON s.id = i.state_id
			WHERE i.workspace_id = $1 AND i.project_id = $2
			  AND (
			      i.search_vec @@ plainto_tsquery('simple', $3)
			      OR i.identifier ILIKE $4 ESCAPE '\'
			      OR i.title ILIKE $4 ESCAPE '\'
			      OR i.description ILIKE $4 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN i.identifier ILIKE $4 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(i.search_vec, plainto_tsquery('simple', $3)) DESC,
			    i.updated_at DESC
			LIMIT $5
		`, wsID, *filterProjID, q, pattern, maxResultsPerType)
	case allProjects:
		issueRows, err = h.db.Query(r.Context(), `
			SELECT i.id, i.project_id, p.identifier, i.sequence_id, i.identifier, i.title,
			       i.priority, s.id, s.name, s.color, s.state_group, i.updated_at
			FROM issues i
			JOIN projects p ON p.id = i.project_id
			JOIN states s ON s.id = i.state_id
			WHERE i.workspace_id = $1
			  AND (
			      i.search_vec @@ plainto_tsquery('simple', $2)
			      OR i.identifier ILIKE $3 ESCAPE '\'
			      OR i.title ILIKE $3 ESCAPE '\'
			      OR i.description ILIKE $3 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN i.identifier ILIKE $3 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(i.search_vec, plainto_tsquery('simple', $2)) DESC,
			    i.updated_at DESC
			LIMIT $4
		`, wsID, q, pattern, maxResultsPerType)
	case len(allowedSlice) > 0:
		issueRows, err = h.db.Query(r.Context(), `
			SELECT i.id, i.project_id, p.identifier, i.sequence_id, i.identifier, i.title,
			       i.priority, s.id, s.name, s.color, s.state_group, i.updated_at
			FROM issues i
			JOIN projects p ON p.id = i.project_id
			JOIN states s ON s.id = i.state_id
			WHERE i.workspace_id = $1 AND i.project_id = ANY($2)
			  AND (
			      i.search_vec @@ plainto_tsquery('simple', $3)
			      OR i.identifier ILIKE $4 ESCAPE '\'
			      OR i.title ILIKE $4 ESCAPE '\'
			      OR i.description ILIKE $4 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN i.identifier ILIKE $4 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(i.search_vec, plainto_tsquery('simple', $3)) DESC,
			    i.updated_at DESC
			LIMIT $5
		`, wsID, allowedSlice, q, pattern, maxResultsPerType)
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
	switch {
	case filterProjID != nil:
		pageRows, err = h.db.Query(r.Context(), `
			SELECT pg.id, pg.project_id, pg.title, pg.content, pg.is_locked, pg.updated_at
			FROM pages pg
			WHERE pg.workspace_id = $1 AND pg.project_id = $2
			  AND (
			      pg.search_vec @@ plainto_tsquery('simple', $3)
			      OR pg.title ILIKE $4 ESCAPE '\'
			      OR pg.content ILIKE $4 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN pg.title ILIKE $4 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(pg.search_vec, plainto_tsquery('simple', $3)) DESC,
			    pg.updated_at DESC
			LIMIT $5
		`, wsID, *filterProjID, q, pattern, maxResultsPerType)
	case allProjects:
		pageRows, err = h.db.Query(r.Context(), `
			SELECT pg.id, pg.project_id, pg.title, pg.content, pg.is_locked, pg.updated_at
			FROM pages pg
			WHERE pg.workspace_id = $1
			  AND (
			      pg.search_vec @@ plainto_tsquery('simple', $2)
			      OR pg.title ILIKE $3 ESCAPE '\'
			      OR pg.content ILIKE $3 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN pg.title ILIKE $3 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(pg.search_vec, plainto_tsquery('simple', $2)) DESC,
			    pg.updated_at DESC
			LIMIT $4
		`, wsID, q, pattern, maxResultsPerType)
	case wsRole == auth.RoleGuest:
		if len(allowedSlice) > 0 {
			pageRows, err = h.db.Query(r.Context(), `
				SELECT pg.id, pg.project_id, pg.title, pg.content, pg.is_locked, pg.updated_at
				FROM pages pg
				WHERE pg.workspace_id = $1 AND pg.project_id = ANY($2)
				  AND (
				      pg.search_vec @@ plainto_tsquery('simple', $3)
				      OR pg.title ILIKE $4 ESCAPE '\'
				      OR pg.content ILIKE $4 ESCAPE '\'
				  )
				ORDER BY
				    (CASE WHEN pg.title ILIKE $4 ESCAPE '\' THEN 0 ELSE 1 END),
				    ts_rank(pg.search_vec, plainto_tsquery('simple', $3)) DESC,
				    pg.updated_at DESC
				LIMIT $5
			`, wsID, allowedSlice, q, pattern, maxResultsPerType)
		}
	default:
		pageRows, err = h.db.Query(r.Context(), `
			SELECT pg.id, pg.project_id, pg.title, pg.content, pg.is_locked, pg.updated_at
			FROM pages pg
			WHERE pg.workspace_id = $1 AND (pg.project_id IS NULL OR pg.project_id = ANY($2))
			  AND (
			      pg.search_vec @@ plainto_tsquery('simple', $3)
			      OR pg.title ILIKE $4 ESCAPE '\'
			      OR pg.content ILIKE $4 ESCAPE '\'
			  )
			ORDER BY
			    (CASE WHEN pg.title ILIKE $4 ESCAPE '\' THEN 0 ELSE 1 END),
			    ts_rank(pg.search_vec, plainto_tsquery('simple', $3)) DESC,
			    pg.updated_at DESC
			LIMIT $5
		`, wsID, allowedSlice, q, pattern, maxResultsPerType)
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
