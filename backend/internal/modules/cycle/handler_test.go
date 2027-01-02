package cycle

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestValidStatus(t *testing.T) {
	valid := []string{"upcoming", "active", "completed"}
	for _, s := range valid {
		if !validStatus(s) {
			t.Errorf("validStatus(%q) = false, want true", s)
		}
	}

	invalid := []string{"", "UPCOMING", "Active", "planned", "cancelled", "done", " active "}
	for _, s := range invalid {
		if validStatus(s) {
			t.Errorf("validStatus(%q) = true, want false", s)
		}
	}
}

func TestParseDatePtr(t *testing.T) {
	if got, err := parseDatePtr(nil, "start_date"); err != nil || got != nil {
		t.Fatalf("parseDatePtr(nil) = (%v, %v), want (nil, nil)", got, err)
	}

	blank := "   "
	if got, err := parseDatePtr(&blank, "start_date"); err != nil || got != nil {
		t.Fatalf("parseDatePtr(blank) = (%v, %v), want (nil, nil)", got, err)
	}

	raw := " 2026-04-15 "
	got, err := parseDatePtr(&raw, "start_date")
	if err != nil {
		t.Fatalf("parseDatePtr(valid) unexpected error: %v", err)
	}
	if got == nil || *got != "2026-04-15" {
		t.Fatalf("parseDatePtr(valid) = %v, want 2026-04-15", got)
	}

	for _, bad := range []string{"2026/04/15", "15-04-2026", "2026-13-01", "2026-02-30", "not-a-date"} {
		v := bad
		_, err := parseDatePtr(&v, "end_date")
		if err == nil {
			t.Errorf("parseDatePtr(%q) expected error, got nil", bad)
			continue
		}
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_DATE" {
			t.Errorf("parseDatePtr(%q) error = %v, want 400 INVALID_DATE", bad, err)
		}
		if !strings.Contains(apiErr.Message, "end_date") {
			t.Errorf("parseDatePtr(%q) message %q should mention field name", bad, apiErr.Message)
		}
	}
}

func TestValidateDateRange(t *testing.T) {
	d1 := "2026-04-01"
	d2 := "2026-04-15"

	if err := validateDateRange(nil, nil); err != nil {
		t.Fatalf("nil/nil unexpected err: %v", err)
	}
	if err := validateDateRange(&d1, nil); err != nil {
		t.Fatalf("start/nil unexpected err: %v", err)
	}
	if err := validateDateRange(nil, &d2); err != nil {
		t.Fatalf("nil/end unexpected err: %v", err)
	}
	if err := validateDateRange(&d1, &d1); err != nil {
		t.Fatalf("equal dates unexpected err: %v", err)
	}
	if err := validateDateRange(&d1, &d2); err != nil {
		t.Fatalf("ordered dates unexpected err: %v", err)
	}

	err := validateDateRange(&d2, &d1)
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_DATE_RANGE" {
		t.Fatalf("reversed range err = %v, want 400 INVALID_DATE_RANGE", err)
	}
}

func TestOptionalStringUnmarshalJSON(t *testing.T) {
	t.Run("omitted field stays unset", func(t *testing.T) {
		var req updateRequest
		if err := json.Unmarshal([]byte(`{"name":"Sprint 1"}`), &req); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if req.StartDate.set || req.StartDate.value != nil {
			t.Fatalf("expected StartDate unset, got set=%v val=%v", req.StartDate.set, req.StartDate.value)
		}
	})

	t.Run("explicit null marks set with nil value", func(t *testing.T) {
		var req updateRequest
		if err := json.Unmarshal([]byte(`{"start_date":null}`), &req); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !req.StartDate.set || req.StartDate.value != nil {
			t.Fatalf("expected StartDate set=true value=nil, got set=%v val=%v", req.StartDate.set, req.StartDate.value)
		}
	})

	t.Run("string value marks set with pointer", func(t *testing.T) {
		var req updateRequest
		if err := json.Unmarshal([]byte(`{"end_date":"2026-05-01"}`), &req); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !req.EndDate.set || req.EndDate.value == nil || *req.EndDate.value != "2026-05-01" {
			t.Fatalf("unexpected EndDate: set=%v val=%v", req.EndDate.set, req.EndDate.value)
		}
	})

	t.Run("non-string type returns error", func(t *testing.T) {
		var req updateRequest
		if err := json.Unmarshal([]byte(`{"start_date":12345}`), &req); err == nil {
			t.Fatal("expected error for numeric start_date")
		}
	})
}

type mockRow struct {
	values []any
	err    error
}

func (m mockRow) Scan(dest ...any) error {
	if m.err != nil {
		return m.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *uuid.UUID:
			*d = m.values[i].(uuid.UUID)
		case *string:
			*d = m.values[i].(string)
		case **string:
			if m.values[i] == nil {
				*d = nil
			} else {
				v := m.values[i].(string)
				*d = &v
			}
		case *int64:
			*d = m.values[i].(int64)
		case *time.Time:
			*d = m.values[i].(time.Time)
		}
	}
	return nil
}

func TestScanCycle(t *testing.T) {
	cid := uuid.New()
	pid := uuid.New()
	uid := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	row := mockRow{values: []any{
		cid, pid, "Sprint 10", "Core release", "2026-04-01", nil, "active", uid,
		int64(12), int64(5), int64(3), now, now,
	}}
	got, err := scanCycle(row)
	if err != nil {
		t.Fatalf("scanCycle: %v", err)
	}
	if got.ID != cid || got.ProjectID != pid || got.Name != "Sprint 10" || got.Status != "active" {
		t.Fatalf("unexpected scanned cycle: %+v", got)
	}
	if got.StartDate == nil || *got.StartDate != "2026-04-01" || got.EndDate != nil {
		t.Fatalf("unexpected dates: start=%v end=%v", got.StartDate, got.EndDate)
	}
	if got.TotalIssues != 12 || got.CompletedIssues != 5 || got.StartedIssues != 3 {
		t.Fatalf("unexpected counts: %+v", got)
	}

	if _, err := scanCycle(mockRow{err: errors.New("boom")}); err == nil {
		t.Fatal("expected scan error to propagate")
	}
}

func TestHandlerRejectsInvalidUUIDParams(t *testing.T) {
	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/projects/{projId}/cycles", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/cycles", h.Create)
	r.Get("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", h.Get)
	r.Patch("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", h.Update)
	r.Delete("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}", h.Delete)
	r.Post("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/issues/{issueId}", h.AddIssue)
	r.Delete("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/issues/{issueId}", h.RemoveIssue)

	valid := uuid.New().String()
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"List bad wsId", http.MethodGet, "/workspaces/not-uuid/projects/" + valid + "/cycles"},
		{"List bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/not-uuid/cycles"},
		{"Create bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/cycles"},
		{"Create bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/cycles"},
		{"Get bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/cycles/" + valid},
		{"Get bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/cycles/" + valid},
		{"Get bad cycleId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad"},
		{"Update bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid + "/cycles/" + valid},
		{"Update bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad/cycles/" + valid},
		{"Update bad cycleId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad"},
		{"Delete bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/cycles/" + valid},
		{"Delete bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/cycles/" + valid},
		{"Delete bad cycleId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad"},
		{"AddIssue bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/cycles/" + valid + "/issues/" + valid},
		{"AddIssue bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/cycles/" + valid + "/issues/" + valid},
		{"AddIssue bad cycleId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad/issues/" + valid},
		{"AddIssue bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/cycles/" + valid + "/issues/bad"},
		{"RemoveIssue bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/cycles/" + valid + "/issues/" + valid},
		{"RemoveIssue bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/cycles/" + valid + "/issues/" + valid},
		{"RemoveIssue bad cycleId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad/issues/" + valid},
		{"RemoveIssue bad issueId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/cycles/" + valid + "/issues/bad"},
		{"Rollover bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/cycles/" + valid + "/rollover"},
		{"Rollover bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/cycles/" + valid + "/rollover"},
		{"Rollover bad cycleId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/cycles/bad/rollover"},
	}

	r.Post("/workspaces/{wsId}/projects/{projId}/cycles/{cycleId}/rollover", h.Rollover)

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
				t.Fatalf("expected INVALID_ID error code, got %s", rec.Body.String())
			}
		})
	}
}

func TestParseRolloverTarget(t *testing.T) {
	sourceID := uuid.New()
	targetID := uuid.New()

	t.Run("valid distinct target", func(t *testing.T) {
		got, err := parseRolloverTarget(sourceID, " "+targetID.String()+" ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != targetID {
			t.Fatalf("got %s, want %s", got, targetID)
		}
	})

	t.Run("missing or blank target", func(t *testing.T) {
		for _, raw := range []string{"", "   "} {
			_, err := parseRolloverTarget(sourceID, raw)
			var apiErr *httpx.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_TARGET_CYCLE" {
				t.Fatalf("parseRolloverTarget(%q) err = %v, want 400 INVALID_TARGET_CYCLE", raw, err)
			}
		}
	})

	t.Run("malformed UUID", func(t *testing.T) {
		_, err := parseRolloverTarget(sourceID, "not-a-uuid")
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_TARGET_CYCLE" {
			t.Fatalf("err = %v, want 400 INVALID_TARGET_CYCLE", err)
		}
	})

	t.Run("self rollover rejected", func(t *testing.T) {
		_, err := parseRolloverTarget(sourceID, sourceID.String())
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_ROLLOVER" {
			t.Fatalf("err = %v, want 400 INVALID_ROLLOVER", err)
		}
	})
}

func TestCycleRolloverSQLInvariants(t *testing.T) {
	sql := cycleRolloverSQL
	checks := []struct {
		desc string
		want string
	}{
		{"deletes from cycle_issues by source cycle", "DELETE FROM cycle_issues ci"},
		{"scopes issues to project", "i.project_id = $3"},
		{"excludes completed and cancelled states", "s.state_group NOT IN ('completed', 'cancelled')"},
		{"inserts into target cycle idempotently", "ON CONFLICT (cycle_id, issue_id) DO NOTHING"},
		{"returns moved count", "SELECT COUNT(*) FROM moved"},
	}
	for _, c := range checks {
		if !strings.Contains(sql, c.want) {
			t.Errorf("cycleRolloverSQL missing %s (%q)", c.desc, c.want)
		}
	}
}
