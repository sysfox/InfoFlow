package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestOptionalTypesUnmarshalJSON(t *testing.T) {
	t.Run("optionalString omitted null value invalid", func(t *testing.T) {
		var req updateMilestoneRequest
		if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if req.TargetDate.set || req.TargetDate.value != nil {
			t.Fatalf("expected unset, got set=%v val=%v", req.TargetDate.set, req.TargetDate.value)
		}

		if err := json.Unmarshal([]byte(`{"target_date":null}`), &req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !req.TargetDate.set || req.TargetDate.value != nil {
			t.Fatalf("expected set nil, got set=%v val=%v", req.TargetDate.set, req.TargetDate.value)
		}

		if err := json.Unmarshal([]byte(`{"target_date":"2026-06-01"}`), &req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !req.TargetDate.set || req.TargetDate.value == nil || *req.TargetDate.value != "2026-06-01" {
			t.Fatalf("unexpected value: %+v", req.TargetDate)
		}

		if err := json.Unmarshal([]byte(`{"target_date":123}`), &req); err == nil {
			t.Fatal("expected error for non-string target_date")
		}
	})

	t.Run("optionalUUID omitted null blank valid invalid", func(t *testing.T) {
		uid := uuid.New()
		var req updateInitiativeRequest
		if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if req.LeadID.set || req.LeadID.value != nil {
			t.Fatalf("expected unset")
		}

		if err := json.Unmarshal([]byte(`{"lead_id":null}`), &req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !req.LeadID.set || req.LeadID.value != nil {
			t.Fatalf("expected set nil")
		}

		var blankReq updateInitiativeRequest
		if err := json.Unmarshal([]byte(`{"lead_id":"   "}`), &blankReq); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !blankReq.LeadID.set || blankReq.LeadID.value != nil {
			t.Fatalf("expected blank to set nil")
		}

		var validReq updateInitiativeRequest
		if err := json.Unmarshal([]byte(`{"lead_id":" `+uid.String()+` "}`), &validReq); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !validReq.LeadID.set || validReq.LeadID.value == nil || *validReq.LeadID.value != uid {
			t.Fatalf("expected %s, got %+v", uid, validReq.LeadID)
		}

		var badReq updateInitiativeRequest
		if err := json.Unmarshal([]byte(`{"lead_id":"not-a-uuid"}`), &badReq); err == nil {
			t.Fatal("expected error for invalid UUID")
		}
	})
}

func TestDateAndColorHelpers(t *testing.T) {
	if got, err := parseDatePtr(nil, "start_date"); err != nil || got != nil {
		t.Fatalf("nil = (%v, %v)", got, err)
	}
	blank := "  "
	if got, err := parseDatePtr(&blank, "start_date"); err != nil || got != nil {
		t.Fatalf("blank = (%v, %v)", got, err)
	}
	raw := " 2026-04-15 "
	got, err := parseDatePtr(&raw, "start_date")
	if err != nil || got == nil || *got != "2026-04-15" {
		t.Fatalf("valid = (%v, %v)", got, err)
	}
	bad := "2026-02-30"
	_, err = parseDatePtr(&bad, "target_date")
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "INVALID_DATE" {
		t.Fatalf("expected INVALID_DATE, got %v", err)
	}

	d1, d2 := "2026-04-01", "2026-04-15"
	if err := validateDateRange(&d1, &d2); err != nil {
		t.Fatalf("ordered dates err: %v", err)
	}
	if err := validateDateRange(&d2, &d2); err != nil {
		t.Fatalf("equal dates err: %v", err)
	}
	if err := validateDateRange(&d2, &d1); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_DATE_RANGE" {
		t.Fatalf("expected INVALID_DATE_RANGE, got %v", err)
	}

	for _, c := range []string{"#000000", "#3f76ff", "#ABCDEF", "#a1B2c3"} {
		if !isValidHexColor(c) {
			t.Errorf("isValidHexColor(%q) = false, want true", c)
		}
	}
	for _, c := range []string{"", "#fff", "3f76ff", "#gggggg", "#1234567"} {
		if isValidHexColor(c) {
			t.Errorf("isValidHexColor(%q) = true, want false", c)
		}
	}
	if c, err := normalizeColor("  ", "#3f76ff"); err != nil || c != "#3f76ff" {
		t.Fatalf("normalizeColor blank = (%q, %v)", c, err)
	}
	if c, err := normalizeColor(" #112233 ", "#3f76ff"); err != nil || c != "#112233" {
		t.Fatalf("normalizeColor valid = (%q, %v)", c, err)
	}
	if _, err := normalizeColor("blue", "#3f76ff"); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_COLOR" {
		t.Fatalf("expected INVALID_COLOR, got %v", err)
	}
}

func TestParseOptionalUUIDParamAndQuery(t *testing.T) {
	if got, err := parseOptionalUUIDParam("  ", "cycle_id"); err != nil || got != nil {
		t.Fatalf("blank = (%v, %v)", got, err)
	}
	uid := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/?cycle_id="+uid.String(), nil)
	if got, err := parseQueryUUID(req, "cycle_id"); err != nil || got == nil || *got != uid {
		t.Fatalf("valid query uuid = (%v, %v)", got, err)
	}
	badReq := httptest.NewRequest(http.MethodGet, "/?cycle_id=bad", nil)
	var apiErr *httpx.APIError
	if _, err := parseQueryUUID(badReq, "cycle_id"); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_ID" {
		t.Fatalf("expected INVALID_ID, got %v", err)
	}
}

func TestStatusAndMetricValidators(t *testing.T) {
	for _, s := range []string{"planned", "in_progress", "at_risk", "completed", "cancelled"} {
		if !validInitiativeStatus(s) {
			t.Errorf("validInitiativeStatus(%q) = false", s)
		}
	}
	if validInitiativeStatus("done") {
		t.Error("validInitiativeStatus(done) = true")
	}

	for _, s := range []string{"open", "achieved", "missed"} {
		if !validMilestoneStatus(s) {
			t.Errorf("validMilestoneStatus(%q) = false", s)
		}
	}
	if validMilestoneStatus("closed") {
		t.Error("validMilestoneStatus(closed) = true")
	}

	for _, s := range []string{"on_track", "at_risk", "off_track"} {
		if !validHealth(s) {
			t.Errorf("validHealth(%q) = false", s)
		}
	}
	if validHealth("yellow") {
		t.Error("validHealth(yellow) = true")
	}

	for _, s := range []string{"on_track", "at_risk", "behind", "completed", "cancelled"} {
		if !validObjectiveStatus(s) {
			t.Errorf("validObjectiveStatus(%q) = false", s)
		}
	}
	if validObjectiveStatus("open") {
		t.Error("validObjectiveStatus(open) = true")
	}

	for _, s := range []string{"number", "percentage", "currency", "boolean"} {
		if !validMetricType(s) {
			t.Errorf("validMetricType(%q) = false", s)
		}
	}
	if validMetricType("ratio") {
		t.Error("validMetricType(ratio) = true")
	}
}

func TestComputeKRProgress(t *testing.T) {
	cases := []struct {
		name               string
		metric             string
		start, cur, target float64
		want               float64
	}{
		{"boolean incomplete", "boolean", 0, 0, 1, 0},
		{"boolean complete", "boolean", 0, 1, 1, 100},
		{"boolean equal start/target met", "boolean", 1, 1, 1, 100},
		{"boolean equal start/target unmet", "boolean", 1, 0, 1, 0},
		{"zero span met", "number", 10, 10, 10, 100},
		{"zero span unmet", "number", 10, 9, 10, 0},
		{"midpoint", "number", 0, 50, 100, 50},
		{"fractional rounding", "percentage", 0, 1, 3, 33.33},
		{"reverse metric", "number", 100, 25, 0, 75},
		{"clamped low", "number", 10, 0, 100, 0},
		{"clamped high", "number", 0, 150, 100, 100},
		{"NaN returns zero", "number", 0, math.NaN(), 100, 0},
		{"Inf returns zero", "number", 0, math.Inf(1), 100, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeKRProgress(tc.metric, tc.start, tc.cur, tc.target); got != tc.want {
				t.Fatalf("computeKRProgress(%q, %v, %v, %v) = %v, want %v", tc.metric, tc.start, tc.cur, tc.target, got, tc.want)
			}
		})
	}
}

func TestHasProjectReadAccess(t *testing.T) {
	memberRole := auth.ProjectRoleMember
	viewerRole := auth.ProjectRoleViewer
	cases := []struct {
		name      string
		wsRole    string
		isPrivate bool
		projRole  *string
		want      bool
	}{
		{"owner private unassigned", auth.RoleOwner, true, nil, true},
		{"admin private unassigned", auth.RoleAdmin, true, nil, true},
		{"member public unassigned", auth.RoleMember, false, nil, true},
		{"member private unassigned", auth.RoleMember, true, nil, false},
		{"member private assigned", auth.RoleMember, true, &memberRole, true},
		{"guest public unassigned", auth.RoleGuest, false, nil, false},
		{"guest private unassigned", auth.RoleGuest, true, nil, false},
		{"guest private assigned", auth.RoleGuest, true, &viewerRole, true},
		{"unknown role", "custom", false, &memberRole, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasProjectReadAccess(tc.wsRole, tc.isPrivate, tc.projRole); got != tc.want {
				t.Fatalf("hasProjectReadAccess(%q, %v, %v) = %v, want %v", tc.wsRole, tc.isPrivate, tc.projRole, got, tc.want)
			}
		})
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
		{"ListInitiatives bad wsId", http.MethodGet, "/workspaces/bad/initiatives"},
		{"CreateInitiative bad wsId", http.MethodPost, "/workspaces/bad/initiatives"},
		{"GetInitiative bad id", http.MethodGet, "/workspaces/" + valid + "/initiatives/bad"},
		{"UpdateInitiative bad id", http.MethodPatch, "/workspaces/" + valid + "/initiatives/bad"},
		{"DeleteInitiative bad id", http.MethodDelete, "/workspaces/" + valid + "/initiatives/bad"},
		{"AttachProject bad id", http.MethodPost, "/workspaces/" + valid + "/initiatives/bad/projects"},
		{"DetachProject bad projId", http.MethodDelete, "/workspaces/" + valid + "/initiatives/" + valid + "/projects/bad"},
		{"ListMilestones bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/milestones"},
		{"CreateMilestone bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/milestones"},
		{"UpdateMilestone bad milestoneId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/milestones/bad"},
		{"DeleteMilestone bad milestoneId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/milestones/bad"},
		{"ListObjectives bad wsId", http.MethodGet, "/workspaces/bad/objectives"},
		{"CreateObjective bad wsId", http.MethodPost, "/workspaces/bad/objectives"},
		{"GetObjective bad objId", http.MethodGet, "/workspaces/" + valid + "/objectives/bad"},
		{"UpdateObjective bad objId", http.MethodPatch, "/workspaces/" + valid + "/objectives/bad"},
		{"DeleteObjective bad objId", http.MethodDelete, "/workspaces/" + valid + "/objectives/bad"},
		{"CreateKeyResult bad objId", http.MethodPost, "/workspaces/" + valid + "/objectives/bad/key-results"},
		{"UpdateKeyResult bad krId", http.MethodPatch, "/workspaces/" + valid + "/objectives/" + valid + "/key-results/bad"},
		{"DeleteKeyResult bad krId", http.MethodDelete, "/workspaces/" + valid + "/objectives/" + valid + "/key-results/bad"},
		{"ListProjectUpdates bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/updates"},
		{"CreateProjectUpdate bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/updates"},
		{"UpdateProjectUpdate bad updateId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/updates/bad"},
		{"DeleteProjectUpdate bad updateId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/updates/bad"},
		{"ListHillChartDots bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/hill-chart"},
		{"CreateHillChartDot bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/hill-chart"},
		{"UpdateHillChartDot bad dotId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/hill-chart/bad"},
		{"DeleteHillChartDot bad dotId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/hill-chart/bad"},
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
