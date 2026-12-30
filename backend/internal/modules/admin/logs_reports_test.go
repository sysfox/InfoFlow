package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
)

func TestParseSystemLogFilterValidation(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/logs?level=security&category=auth&outcome=denied&action=login&actor=alice&ip=10.0.0.1&request_id=r1&q=fail&from=2026-12-01T00:00:00Z&to=2026-12-30T00:00:00Z&limit=25&offset=50",
		nil,
	)
	f, err := ParseSystemLogFilter(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.Level != "security" || f.Category != "auth" || f.Outcome != "denied" || f.Limit != 25 || f.Offset != 50 {
		t.Fatalf("unexpected parsed filter: %+v", f)
	}
	if f.From == nil || f.To == nil {
		t.Fatal("expected parsed from/to timestamps")
	}

	// Invalid level
	reqBadLevel := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?level=fatal", nil)
	if _, err := ParseSystemLogFilter(reqBadLevel); err == nil {
		t.Fatal("expected error for invalid level")
	}

	// Invalid outcome
	reqBadOutcome := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?outcome=maybe", nil)
	if _, err := ParseSystemLogFilter(reqBadOutcome); err == nil {
		t.Fatal("expected error for invalid outcome")
	}

	// Inverted time range
	reqBadRange := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?from=2026-12-30&to=2026-12-01", nil)
	if _, err := ParseSystemLogFilter(reqBadRange); err == nil {
		t.Fatal("expected error when from > to")
	}

	// Invalid UUID filter
	reqBadUUID := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs?workspace_id=not-a-uuid", nil)
	if _, err := ParseSystemLogFilter(reqBadUUID); err == nil {
		t.Fatal("expected error for invalid workspace_id")
	}
}

func TestSystemLogsAndReportsRBACAndSessionOnly(t *testing.T) {
	rep := telemetry.NewReporter(telemetry.ReportOptions{}, telemetry.NewLogStats(), telemetry.NewHTTPCollector(0), nil, nil, nil, nil)
	h := NewHandler(nil, nil, nil, rep)

	r := chi.NewRouter()
	r.Route("/api/v1/admin", func(adm chi.Router) {
		adm.With(auth.RequireSessionOnly).Get("/logs", h.ListSystemLogs)
		adm.With(auth.RequireSessionOnly).Get("/logs/summary", h.GetSystemLogsSummary)
		adm.With(auth.RequireSessionOnly).Get("/logs/{logId}", h.GetSystemLog)
		adm.With(auth.RequireSessionOnly).Post("/reports/generate", h.GenerateReport)
		adm.With(auth.RequireSessionOnly).Delete("/reports/{reportId}", h.DeleteReport)
		adm.With(auth.RequireSessionOnly).Patch("/reports/schedule", h.UpdateReportSchedule)
	})

	patCtx := func(req *http.Request) *http.Request {
		return req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
			UserID:   uuid.New(),
			Email:    "admin@example.com",
			AuthKind: auth.AuthPAT,
		}))
	}

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/admin/logs", ""},
		{http.MethodGet, "/api/v1/admin/logs/summary", ""},
		{http.MethodGet, "/api/v1/admin/logs/" + uuid.NewString(), ""},
		{http.MethodPost, "/api/v1/admin/reports/generate", `{}`},
		{http.MethodDelete, "/api/v1/admin/reports/" + uuid.NewString(), ""},
		{http.MethodPatch, "/api/v1/admin/reports/schedule", `{"enabled":false}`},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req = patCtx(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with PAT: got %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Session principal succeeds on ListSystemLogs (empty DB -> 200 empty list).
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs", nil)
	reqOK = reqOK.WithContext(auth.ContextWithPrincipal(reqOK.Context(), auth.Principal{
		UserID:   uuid.New(),
		Email:    "admin@example.com",
		AuthKind: auth.AuthCookie,
	}))
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("GET /logs with session: got %d, want 200 (%s)", recOK.Code, recOK.Body.String())
	}

	// Manual generate with valid session returns 201.
	reqGen := httptest.NewRequest(http.MethodPost, "/api/v1/admin/reports/generate", bytes.NewBufferString(`{"period_type":"manual","title":"Check"}`))
	reqGen = reqGen.WithContext(auth.ContextWithPrincipal(reqGen.Context(), auth.Principal{
		UserID:   uuid.New(),
		Email:    "admin@example.com",
		AuthKind: auth.AuthCookie,
	}))
	recGen := httptest.NewRecorder()
	r.ServeHTTP(recGen, reqGen)
	if recGen.Code != http.StatusCreated {
		t.Fatalf("POST /reports/generate with session: got %d, want 201 (%s)", recGen.Code, recGen.Body.String())
	}

	// Invalid period_type returns 400.
	reqListBad := httptest.NewRequest(http.MethodGet, "/api/v1/admin/reports?period_type=decade", nil)
	recListBad := httptest.NewRecorder()
	h.ListReports(recListBad, reqListBad)
	if recListBad.Code != http.StatusBadRequest {
		t.Fatalf("GET /reports?period_type=decade: got %d, want 400", recListBad.Code)
	}
}
