package workspace

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestProjectVisibilitySQL(t *testing.T) {
	t.Run("guest only sees explicit project memberships", func(t *testing.T) {
		sql := projectVisibilitySQL(auth.RoleGuest)
		if strings.Contains(sql, "is_private = FALSE") {
			t.Fatalf("guest visibility must NOT include implicit public projects: %s", sql)
		}
		if !strings.Contains(sql, "pm.user_id IS NOT NULL") {
			t.Fatalf("guest visibility must require explicit project membership: %s", sql)
		}
		if !strings.Contains(sql, "p.is_archived = FALSE") {
			t.Fatalf("guest visibility must exclude archived projects: %s", sql)
		}
	})

	for _, role := range []string{auth.RoleOwner, auth.RoleAdmin} {
		t.Run(role+" sees all non-archived projects including private", func(t *testing.T) {
			sql := projectVisibilitySQL(role)
			if sql != "p.workspace_id = $1 AND p.is_archived = FALSE" {
				t.Fatalf("unexpected visibility predicate for %s: %s", role, sql)
			}
		})
	}

	t.Run("member sees public and explicitly assigned private projects", func(t *testing.T) {
		sql := projectVisibilitySQL(auth.RoleMember)
		if !strings.Contains(sql, "(p.is_private = FALSE OR pm.user_id IS NOT NULL)") {
			t.Fatalf("unexpected visibility predicate for member: %s", sql)
		}
		if !strings.Contains(sql, "p.is_archived = FALSE") {
			t.Fatalf("expected archived exclusion for member: %s", sql)
		}
	})
}

func TestBuildWorkspaceInsights(t *testing.T) {
	t.Run("nil slice returns empty non-nil per_project array", func(t *testing.T) {
		got := buildWorkspaceInsights(nil, 0)
		if got.PerProject == nil || len(got.PerProject) != 0 {
			t.Fatalf("expected non-nil empty per_project slice, got %#v", got.PerProject)
		}
		if got.ProjectCount != 0 || got.TotalIssueCount != 0 || got.PendingIntakeCount != 0 {
			t.Fatalf("expected zero totals, got %+v", got)
		}
	})

	t.Run("rolls up counts accurately across multiple projects", func(t *testing.T) {
		p1 := ProjectInsight{
			ID: uuid.New(), Identifier: "CORE", Name: "Core Launch", IsPrivate: false,
			TotalIssues: 10, OpenIssues: 7, CompletedIssues: 2, OverdueIssues: 1,
		}
		p2 := ProjectInsight{
			ID: uuid.New(), Identifier: "EXEC", Name: "Executive Secret", IsPrivate: true,
			TotalIssues: 4, OpenIssues: 3, CompletedIssues: 1, OverdueIssues: 2,
		}
		got := buildWorkspaceInsights([]ProjectInsight{p1, p2}, 5)
		if got.ProjectCount != 2 {
			t.Fatalf("project_count = %d, want 2", got.ProjectCount)
		}
		if got.TotalIssueCount != 14 {
			t.Fatalf("total_issue_count = %d, want 14", got.TotalIssueCount)
		}
		if got.OpenIssueCount != 10 {
			t.Fatalf("open_issue_count = %d, want 10", got.OpenIssueCount)
		}
		if got.CompletedIssueCount != 3 {
			t.Fatalf("completed_issue_count = %d, want 3", got.CompletedIssueCount)
		}
		if got.OverdueIssueCount != 3 {
			t.Fatalf("overdue_issue_count = %d, want 3", got.OverdueIssueCount)
		}
		if got.PendingIntakeCount != 5 {
			t.Fatalf("pending_intake_count = %d, want 5", got.PendingIntakeCount)
		}
	})
}

func TestInsightsRejectsInvalidWorkspaceID(t *testing.T) {
	h := NewHandler(nil, nil, nil, auth.CookieConfig{}, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/not-a-uuid/insights", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("wsId", "not-a-uuid")
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = auth.ContextWithPrincipal(ctx, auth.Principal{UserID: uuid.New()})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	h.Insights(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid wsId, got %d (%s)", rec.Code, rec.Body.String())
	}
}
