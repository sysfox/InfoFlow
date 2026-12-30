package timelog

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestOptionalUUIDUnmarshalJSON(t *testing.T) {
	var req updatePlannerBlockRequest
	if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if req.IssueID.set || req.IssueID.value != nil {
		t.Fatal("expected unset")
	}

	if err := json.Unmarshal([]byte(`{"issue_id":null}`), &req); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !req.IssueID.set || req.IssueID.value != nil {
		t.Fatal("expected set nil")
	}

	var blank updatePlannerBlockRequest
	if err := json.Unmarshal([]byte(`{"issue_id":"  "}`), &blank); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !blank.IssueID.set || blank.IssueID.value != nil {
		t.Fatal("expected blank to set nil")
	}

	uid := uuid.New()
	var valid updatePlannerBlockRequest
	if err := json.Unmarshal([]byte(`{"issue_id":" `+uid.String()+` "}`), &valid); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !valid.IssueID.set || valid.IssueID.value == nil || *valid.IssueID.value != uid {
		t.Fatalf("unexpected issue_id: %+v", valid.IssueID)
	}

	var bad updatePlannerBlockRequest
	if err := json.Unmarshal([]byte(`{"issue_id":"invalid"}`), &bad); err == nil {
		t.Fatal("expected error for invalid UUID")
	}
}

func TestParseDateQueryAndHexColor(t *testing.T) {
	if got, err := parseDateQuery("   ", "from"); err != nil || got != nil {
		t.Fatalf("blank = (%v, %v)", got, err)
	}
	if got, err := parseDateQuery(" 2026-04-20 ", "from"); err != nil || got == nil || *got != "2026-04-20" {
		t.Fatalf("valid = (%v, %v)", got, err)
	}
	var apiErr *httpx.APIError
	if _, err := parseDateQuery("2026/04/20", "to"); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_DATE" {
		t.Fatalf("expected INVALID_DATE, got %v", err)
	}

	if !isValidHexColor("#3f76ff") || !isValidHexColor("#AABBCC") {
		t.Fatal("expected valid hex colors")
	}
	for _, bad := range []string{"", "#fff", "3f76ff", "#12345z", "#1234567"} {
		if isValidHexColor(bad) {
			t.Errorf("isValidHexColor(%q) = true, want false", bad)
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
		{"ListTimeLogs bad issueId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/time-logs"},
		{"CreateTimeLog bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/time-logs"},
		{"UpdateTimeLog bad logId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/issues/" + valid + "/time-logs/bad"},
		{"DeleteTimeLog bad logId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/issues/" + valid + "/time-logs/bad"},
		{"ProjectTimeSummary bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/time-summary"},
		{"ListPlannerBlocks bad wsId", http.MethodGet, "/workspaces/bad/planner/blocks"},
		{"CreatePlannerBlock bad wsId", http.MethodPost, "/workspaces/bad/planner/blocks"},
		{"UpdatePlannerBlock bad blockId", http.MethodPatch, "/workspaces/" + valid + "/planner/blocks/bad"},
		{"DeletePlannerBlock bad blockId", http.MethodDelete, "/workspaces/" + valid + "/planner/blocks/bad"},
		{"WorkspaceWorkload bad wsId", http.MethodGet, "/workspaces/bad/workload"},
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
}
