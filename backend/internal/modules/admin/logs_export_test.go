package admin

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
)

func TestNeutralizeCSVCell(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"normal text", "normal text"},
		{"=CMD|'/C calc'!A0", "'=CMD|'/C calc'!A0"},
		{"+1+2", "'+1+2"},
		{"-1-2", "'-1-2"},
		{"@SUM(A1:A2)", "'@SUM(A1:A2)"},
		{"\t=1+1", "'\t=1+1"},
		{"  =1+1", "'  =1+1"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := neutralizeCSVCell(tc.in); got != tc.want {
			t.Errorf("neutralizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExportSystemLogs(t *testing.T) {
	origQuery := querySystemLogsPageFn
	origAudit := recordExportAuditFn
	t.Cleanup(func() {
		querySystemLogsPageFn = origQuery
		recordExportAuditFn = origAudit
	})

	status := 403
	sample := []sysaudit.Event{
		{
			ID:         uuid.MustParse("01a2b3c4-d5e6-4f7a-8b9c-0d1e2f3a4b5c"),
			Level:      sysaudit.LevelSecurity,
			Category:   sysaudit.CategoryAuth,
			Action:     "login.failed",
			Outcome:    sysaudit.OutcomeDenied,
			Message:    "=cmd|' /C calc'!A0",
			ActorEmail: "attacker@example.com",
			IPAddress:  "203.0.113.5",
			HTTPStatus: &status,
			Details:    map[string]any{"reason": "bad_password"},
			CreatedAt:  time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC),
		},
	}

	var auditedEvents []sysaudit.Event
	querySystemLogsPageFn = func(_ context.Context, _ *db.Manager, _ sysaudit.Filter) ([]sysaudit.Event, int64, error) {
		return sample, int64(len(sample)), nil
	}
	recordExportAuditFn = func(_ *http.Request, ev sysaudit.Event) {
		auditedEvents = append(auditedEvents, ev)
	}

	h := NewHandler(nil, nil, nil, nil)
	r := chi.NewRouter()
	r.With(auth.RequireSessionOnly).Get("/api/v1/admin/logs/export", h.ExportSystemLogs)

	adminID := uuid.New()
	withSession := func(req *http.Request) *http.Request {
		return req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
			UserID:   adminID,
			Email:    "admin@infoflow.test",
			AuthKind: auth.AuthCookie,
		}))
	}

	t.Run("rejects PAT with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/export?format=csv", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
			UserID:   adminID,
			Email:    "admin@infoflow.test",
			AuthKind: auth.AuthPAT,
		}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for PAT, got %d", rec.Code)
		}
	})

	t.Run("rejects invalid format with 400", func(t *testing.T) {
		req := withSession(httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/export?format=xml", nil))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid format, got %d", rec.Code)
		}
	})

	t.Run("exports CSV with security headers, formula neutralization, and audit event", func(t *testing.T) {
		auditedEvents = nil
		req := withSession(httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/export?format=csv&level=security", nil))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("expected nosniff, got %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("expected no-store, got %q", got)
		}
		if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename=") || !strings.HasSuffix(got, `.csv"`) {
			t.Fatalf("unexpected Content-Disposition: %q", got)
		}
		rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
		if err != nil {
			t.Fatalf("invalid CSV: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("expected header + 1 row, got %d rows", len(rows))
		}
		if rows[1][6] != "'=cmd|' /C calc'!A0" {
			t.Fatalf("expected neutralized CSV formula cell, got %q", rows[1][6])
		}
		if len(auditedEvents) != 1 || auditedEvents[0].Action != "system_logs.export" {
			t.Fatalf("expected system_logs.export audit event, got %+v", auditedEvents)
		}
	})

	t.Run("exports JSON with metadata", func(t *testing.T) {
		auditedEvents = nil
		req := withSession(httptest.NewRequest(http.MethodGet, "/api/v1/admin/logs/export?format=json", nil))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
			t.Fatalf("unexpected Content-Type: %q", got)
		}
		var payload struct {
			Data      []sysaudit.Event `json:"data"`
			Exported  int              `json:"exported"`
			Total     int64            `json:"total"`
			Truncated bool             `json:"truncated"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if payload.Exported != 1 || payload.Total != 1 || payload.Truncated || len(payload.Data) != 1 {
			t.Fatalf("unexpected JSON payload: %+v", payload)
		}
		if len(auditedEvents) != 1 || auditedEvents[0].Action != "system_logs.export" {
			t.Fatalf("expected system_logs.export audit event, got %+v", auditedEvents)
		}
	})
}
