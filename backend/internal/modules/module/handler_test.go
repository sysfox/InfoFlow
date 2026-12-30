package module

import (
	"bytes"
	"context"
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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestValidStatus(t *testing.T) {
	valid := []string{"planned", "in_progress", "paused", "completed", "cancelled"}
	for _, s := range valid {
		if !validStatus(s) {
			t.Errorf("validStatus(%q) = false, want true", s)
		}
	}

	invalid := []string{"", "PLANNED", "active", "upcoming", "canceled", " in_progress "}
	for _, s := range invalid {
		if validStatus(s) {
			t.Errorf("validStatus(%q) = true, want false", s)
		}
	}
}

func TestParseDatePtrAndValidateDateRange(t *testing.T) {
	if got, err := parseDatePtr(nil, "start_date"); err != nil || got != nil {
		t.Fatalf("parseDatePtr(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	empty := "  "
	if got, err := parseDatePtr(&empty, "target_date"); err != nil || got != nil {
		t.Fatalf("parseDatePtr(empty) = (%v, %v), want (nil, nil)", got, err)
	}

	good := " 2026-06-01 "
	parsed, err := parseDatePtr(&good, "start_date")
	if err != nil || parsed == nil || *parsed != "2026-06-01" {
		t.Fatalf("parseDatePtr(good) = (%v, %v), want 2026-06-01", parsed, err)
	}

	bad := "2026-02-31"
	_, err = parseDatePtr(&bad, "target_date")
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_DATE" {
		t.Fatalf("parseDatePtr(bad) = %v, want 400 INVALID_DATE", err)
	}

	start := "2026-06-10"
	target := "2026-06-01"
	if err := validateDateRange(&start, &start); err != nil {
		t.Fatalf("same date should be valid: %v", err)
	}
	if err := validateDateRange(&target, &start); err != nil {
		t.Fatalf("start <= target should be valid: %v", err)
	}
	err = validateDateRange(&start, &target)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_DATE_RANGE" {
		t.Fatalf("start > target = %v, want 400 INVALID_DATE_RANGE", err)
	}
}

func TestOptionalStringUnmarshalJSON(t *testing.T) {
	var req updateRequest
	if err := json.Unmarshal([]byte(`{"lead_id":null,"target_date":"2026-07-01"}`), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !req.LeadID.set || req.LeadID.value != nil {
		t.Fatalf("expected LeadID set=true value=nil, got set=%v val=%v", req.LeadID.set, req.LeadID.value)
	}
	if req.StartDate.set {
		t.Fatal("expected omitted StartDate to have set=false")
	}
	if !req.TargetDate.set || req.TargetDate.value == nil || *req.TargetDate.value != "2026-07-01" {
		t.Fatalf("unexpected TargetDate: set=%v val=%v", req.TargetDate.set, req.TargetDate.value)
	}

	var bad updateRequest
	if err := json.Unmarshal([]byte(`{"lead_id":true}`), &bad); err == nil {
		t.Fatal("expected error for boolean lead_id")
	}
}

type mockQuerier struct {
	exists bool
	err    error
}

type mockBoolRow struct {
	val bool
	err error
}

func (r mockBoolRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*bool)) = r.val
	return nil
}

func (q mockQuerier) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, errors.New("unused")
}
func (q mockQuerier) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return mockBoolRow{val: q.exists, err: q.err}
}
func (q mockQuerier) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unused")
}

func TestVerifyLeadMember(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	leadID := uuid.New()

	if err := verifyLeadMember(ctx, nil, wsID, nil); err != nil {
		t.Fatalf("nil leadID should skip DB check, got: %v", err)
	}
	if err := verifyLeadMember(ctx, mockQuerier{exists: true}, wsID, &leadID); err != nil {
		t.Fatalf("existing workspace member should pass, got: %v", err)
	}

	err := verifyLeadMember(ctx, mockQuerier{exists: false}, wsID, &leadID)
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest || apiErr.Code != "INVALID_LEAD" {
		t.Fatalf("non-member lead err = %v, want 400 INVALID_LEAD", err)
	}

	dbErr := errors.New("db unavailable")
	if err := verifyLeadMember(ctx, mockQuerier{err: dbErr}, wsID, &leadID); !errors.Is(err, dbErr) {
		t.Fatalf("expected dbErr to propagate, got: %v", err)
	}
}

type mockModuleRow struct {
	values []any
	err    error
}

func (m mockModuleRow) Scan(dest ...any) error {
	if m.err != nil {
		return m.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *uuid.UUID:
			*d = m.values[i].(uuid.UUID)
		case **uuid.UUID:
			if m.values[i] == nil {
				*d = nil
			} else {
				v := m.values[i].(uuid.UUID)
				*d = &v
			}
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

func TestScanModule(t *testing.T) {
	mid := uuid.New()
	pid := uuid.New()
	leadID := uuid.New()
	creatorID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("with lead populates LeadSummary", func(t *testing.T) {
		row := mockModuleRow{values: []any{
			mid, pid, "Auth Rewrite", "OAuth2 & PAT", "in_progress",
			leadID, "Alice", "alice@example.com", "#3f76ff",
			nil, nil, nil, nil,
			"2026-04-01", "2026-05-01", creatorID,
			int64(8), int64(2), int64(4), now, now,
		}}
		got, err := scanModule(row)
		if err != nil {
			t.Fatalf("scanModule: %v", err)
		}
		if got.Lead == nil || got.Lead.ID != leadID || got.Lead.Name != "Alice" || got.Lead.Email != "alice@example.com" || got.Lead.AvatarColor != "#3f76ff" || got.Lead.AvatarURL != "" {
			t.Fatalf("unexpected LeadSummary: %+v", got.Lead)
		}
		if got.TotalIssues != 8 || got.CompletedIssues != 2 || got.StartedIssues != 4 {
			t.Fatalf("unexpected counts: %+v", got)
		}
	})

	t.Run("with local avatar resolves signed avatar_url", func(t *testing.T) {
		row := mockModuleRow{values: []any{
			mid, pid, "Avatar Mod", "", "planned",
			leadID, "Alice", "alice@example.com", "#3f76ff",
			"local", "", "avatars/" + leadID.String() + "/av1.png", "image/png",
			nil, nil, creatorID,
			int64(0), int64(0), int64(0), now, now,
		}}
		got, err := scanModuleWithAvatar(context.Background(), row, nil, "test-secret")
		if err != nil {
			t.Fatalf("scanModuleWithAvatar: %v", err)
		}
		if got.Lead == nil || got.Lead.AvatarURL == "" {
			t.Fatalf("expected signed local avatar_url, got %+v", got.Lead)
		}
	})

	t.Run("without lead leaves Lead nil", func(t *testing.T) {
		row := mockModuleRow{values: []any{
			mid, pid, "Infra", "", "planned",
			nil, nil, nil, nil,
			nil, nil, nil, nil,
			nil, nil, creatorID,
			int64(0), int64(0), int64(0), now, now,
		}}
		got, err := scanModule(row)
		if err != nil {
			t.Fatalf("scanModule: %v", err)
		}
		if got.LeadID != nil || got.Lead != nil {
			t.Fatalf("expected nil Lead, got id=%v summary=%+v", got.LeadID, got.Lead)
		}
	})

	t.Run("propagates scan error", func(t *testing.T) {
		if _, err := scanModule(mockModuleRow{err: errors.New("scan failed")}); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestHandlerRejectsInvalidUUIDParams(t *testing.T) {
	h := NewHandler(nil, nil)
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/projects/{projId}/modules", h.List)
	r.Post("/workspaces/{wsId}/projects/{projId}/modules", h.Create)
	r.Get("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", h.Get)
	r.Patch("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", h.Update)
	r.Delete("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}", h.Delete)
	r.Post("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}/issues/{issueId}", h.AddIssue)
	r.Delete("/workspaces/{wsId}/projects/{projId}/modules/{moduleId}/issues/{issueId}", h.RemoveIssue)

	valid := uuid.New().String()
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"List bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/modules"},
		{"List bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/modules"},
		{"Create bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/modules"},
		{"Create bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/modules"},
		{"Get bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/modules/" + valid},
		{"Get bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/modules/" + valid},
		{"Get bad moduleId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/modules/bad"},
		{"Update bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid + "/modules/" + valid},
		{"Update bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad/modules/" + valid},
		{"Update bad moduleId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/modules/bad"},
		{"Delete bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/modules/" + valid},
		{"Delete bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/modules/" + valid},
		{"Delete bad moduleId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/modules/bad"},
		{"AddIssue bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/modules/" + valid + "/issues/" + valid},
		{"AddIssue bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/modules/" + valid + "/issues/" + valid},
		{"AddIssue bad moduleId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/modules/bad/issues/" + valid},
		{"AddIssue bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/modules/" + valid + "/issues/bad"},
		{"RemoveIssue bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/modules/" + valid + "/issues/" + valid},
		{"RemoveIssue bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/modules/" + valid + "/issues/" + valid},
		{"RemoveIssue bad moduleId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/modules/bad/issues/" + valid},
		{"RemoveIssue bad issueId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/modules/" + valid + "/issues/bad"},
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
				t.Fatalf("expected INVALID_ID error code, got %s", rec.Body.String())
			}
		})
	}
}
