package workspace

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

// ProjectInsight summarizes issue metrics for a single visible project inside a workspace.
type ProjectInsight struct {
	ID              uuid.UUID `json:"id"`
	Identifier      string    `json:"identifier"`
	Name            string    `json:"name"`
	IsPrivate       bool      `json:"is_private"`
	TotalIssues     int       `json:"total_issues"`
	OpenIssues      int       `json:"open_issues"`
	CompletedIssues int       `json:"completed_issues"`
	OverdueIssues   int       `json:"overdue_issues"`
}

// WorkspaceInsights is the portfolio-level rollup returned by GET /workspaces/{wsId}/insights.
type WorkspaceInsights struct {
	ProjectCount        int              `json:"project_count"`
	OpenIssueCount      int              `json:"open_issue_count"`
	CompletedIssueCount int              `json:"completed_issue_count"`
	OverdueIssueCount   int              `json:"overdue_issue_count"`
	TotalIssueCount     int              `json:"total_issue_count"`
	PendingIntakeCount  int              `json:"pending_intake_count"`
	PerProject          []ProjectInsight `json:"per_project"`
}

// projectVisibilitySQL returns the WHERE predicate enforcing workspace/project RBAC,
// matching project/handler.go: owner/admin see all non-archived projects in the
// workspace; guests only see explicit project memberships; members see public
// projects plus private projects where they are explicit members.
func projectVisibilitySQL(wsRole string) string {
	switch wsRole {
	case auth.RoleOwner, auth.RoleAdmin:
		return "p.workspace_id = $1 AND p.is_archived = FALSE"
	case auth.RoleGuest:
		return "p.workspace_id = $1 AND p.is_archived = FALSE AND pm.user_id IS NOT NULL"
	default:
		return "p.workspace_id = $1 AND p.is_archived = FALSE AND (p.is_private = FALSE OR pm.user_id IS NOT NULL)"
	}
}

// buildWorkspaceInsights aggregates per-project metrics into workspace totals.
func buildWorkspaceInsights(items []ProjectInsight, pendingIntake int) WorkspaceInsights {
	if items == nil {
		items = []ProjectInsight{}
	}
	out := WorkspaceInsights{
		ProjectCount:       len(items),
		PendingIntakeCount: pendingIntake,
		PerProject:         items,
	}
	for _, p := range items {
		out.TotalIssueCount += p.TotalIssues
		out.OpenIssueCount += p.OpenIssues
		out.CompletedIssueCount += p.CompletedIssues
		out.OverdueIssueCount += p.OverdueIssues
	}
	return out
}

// Insights handles GET /api/v1/workspaces/{wsId}/insights.
func (h *Handler) Insights(w http.ResponseWriter, r *http.Request) {
	principal := auth.MustPrincipal(r.Context())

	wsID, err := uuid.Parse(chi.URLParam(r, "wsId"))
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid workspace id"))
		return
	}

	wsRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	whereClause := projectVisibilitySQL(wsRole)

	query := `
		SELECT p.id, p.identifier, p.name, p.is_private,
		       COUNT(i.id) AS total_issues,
		       COUNT(i.id) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled')) AS open_issues,
		       COUNT(i.id) FILTER (WHERE s.state_group = 'completed') AS completed_issues,
		       COUNT(i.id) FILTER (
		           WHERE i.due_date IS NOT NULL
		             AND i.due_date < CURRENT_DATE
		             AND s.state_group NOT IN ('completed', 'cancelled')
		       ) AS overdue_issues
		FROM projects p
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
		LEFT JOIN issues i ON i.project_id = p.id
		LEFT JOIN states s ON s.id = i.state_id
		WHERE ` + whereClause + `
		GROUP BY p.id
		ORDER BY p.created_at ASC
	`

	rows, err := h.db.Query(r.Context(), query, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := []ProjectInsight{}
	for rows.Next() {
		var p ProjectInsight
		if err := rows.Scan(
			&p.ID, &p.Identifier, &p.Name, &p.IsPrivate,
			&p.TotalIssues, &p.OpenIssues, &p.CompletedIssues, &p.OverdueIssues,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var pendingIntake int
	intakeQuery := `
		SELECT COUNT(*)
		FROM issue_intake ii
		JOIN projects p ON p.id = ii.project_id
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = $2
		WHERE ii.workspace_id = $1 AND ii.status = 'pending' AND ` + whereClause
	if err := h.db.QueryRow(r.Context(), intakeQuery, wsID, principal.UserID).Scan(&pendingIntake); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, buildWorkspaceInsights(items, pendingIntake))
}
