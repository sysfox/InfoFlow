package insights

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestBuildIdealLine(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	if got := buildIdealLine(nil, strPtr("2026-04-10"), 10, 20); len(got) != 0 {
		t.Fatalf("expected empty for nil start, got %d", len(got))
	}
	if got := buildIdealLine(strPtr("2026-04-01"), nil, 10, 20); len(got) != 0 {
		t.Fatalf("expected empty for nil end, got %d", len(got))
	}
	if got := buildIdealLine(strPtr("bad"), strPtr("2026-04-10"), 10, 20); len(got) != 0 {
		t.Fatalf("expected empty for invalid date, got %d", len(got))
	}
	if got := buildIdealLine(strPtr("2026-04-10"), strPtr("2026-04-01"), 10, 20); len(got) != 0 {
		t.Fatalf("expected empty for reversed range, got %d", len(got))
	}

	sameDay := buildIdealLine(strPtr("2026-04-05"), strPtr("2026-04-05"), 7, 14)
	if len(sameDay) != 1 || sameDay[0].Date != "2026-04-05" || sameDay[0].RemainingIssues != 7 || sameDay[0].RemainingPoints != 14 {
		t.Fatalf("unexpected same-day line: %+v", sameDay)
	}

	fourDay := buildIdealLine(strPtr("2026-04-01"), strPtr("2026-04-05"), 10, 20)
	if len(fourDay) != 5 {
		t.Fatalf("len = %d, want 5", len(fourDay))
	}
	if fourDay[0].RemainingIssues != 10 || fourDay[2].RemainingIssues != 5 || fourDay[4].RemainingIssues != 0 {
		t.Fatalf("unexpected issue burn: %+v", fourDay)
	}
	if fourDay[0].RemainingPoints != 20 || fourDay[2].RemainingPoints != 10 || fourDay[4].RemainingPoints != 0 {
		t.Fatalf("unexpected point burn: %+v", fourDay)
	}

	capped := buildIdealLine(strPtr("2025-01-01"), strPtr("2026-12-31"), 100, 100)
	if len(capped) != 181 {
		t.Fatalf("expected 181 points (180-day cap), got %d", len(capped))
	}
}

func TestStateGroupLabel(t *testing.T) {
	cases := []struct {
		key  string
		want string
	}{
		{"backlog", "Backlog"},
		{"unstarted", "Todo"},
		{"started", "In Progress"},
		{"completed", "Done"},
		{"cancelled", "Cancelled"},
		{"custom_group", "custom_group"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stateGroupLabel(tc.key); got != tc.want {
			t.Errorf("stateGroupLabel(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestHandlerRejectsInvalidUUIDParams(t *testing.T) {
	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	valid := uuid.New().String()
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"CycleVelocity bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/cycles/velocity"},
		{"CycleVelocity bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/cycles/velocity"},
		{"GetCycleBurndown bad cycleId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad/burndown"},
		{"CaptureCycleSnapshot bad cycleId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad/burndown"},
		{"ProjectInsights bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/insights"},
	}

	principal := auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{}`))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"INVALID_ID"`) {
				t.Fatalf("expected INVALID_ID, got %s", rec.Body.String())
			}
		})
	}

	// Ensure insights does not shadow cycle.Handler.Rollover.
	rolloverReq := httptest.NewRequest(http.MethodPost, "/workspaces/"+valid+"/projects/"+valid+"/cycles/"+valid+"/rollover", bytes.NewBufferString(`{}`))
	rolloverRec := httptest.NewRecorder()
	r.ServeHTTP(rolloverRec, rolloverReq)
	if rolloverRec.Code != http.StatusNotFound {
		t.Fatalf("insights RegisterRoutes must not register cycle rollover route; got status %d", rolloverRec.Code)
	}
}
