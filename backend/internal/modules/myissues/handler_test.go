package myissues

import (
	"bytes"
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

func TestParseCSVAllowlist(t *testing.T) {
	got, err := parseCSVAllowlist(" high, , medium, high , urgent ", validPriorities, "INVALID_PRIORITY", "bad")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if strings.Join(got, ",") != "high,medium,urgent" {
		t.Fatalf("got %v, want [high medium urgent]", got)
	}

	var apiErr *httpx.APIError
	if _, err := parseCSVAllowlist("high,blocker", validPriorities, "INVALID_PRIORITY", "bad"); !errors.As(err, &apiErr) || apiErr.Code != "INVALID_PRIORITY" {
		t.Fatalf("expected INVALID_PRIORITY, got %v", err)
	}
}

func TestDedupeUUIDs(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	got, ok := dedupeUUIDs([]uuid.UUID{a, b, a})
	if !ok || len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("got (%v, %v), want ([%s %s], true)", got, ok, a, b)
	}
	if _, ok := dedupeUUIDs([]uuid.UUID{a, uuid.Nil}); ok {
		t.Fatal("expected false for nil UUID")
	}
}

func TestStringAndDateHelpers(t *testing.T) {
	if got := escapeLikePattern(`a\b%c_d`); got != `a\\b\%c\_d` {
		t.Fatalf("escapeLikePattern = %q", got)
	}
	if got := formatDatePtr(nil); got != nil {
		t.Fatalf("expected nil, got %v", *got)
	}
	tm := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	if got := formatDatePtr(&tm); got == nil || *got != "2026-04-15" {
		t.Fatalf("formatDatePtr = %v", got)
	}
	if got := derefString(nil); got != "" {
		t.Fatalf("derefString(nil) = %q", got)
	}
	s := "hello"
	if got := derefString(&s); got != "hello" {
		t.Fatalf("derefString = %q", got)
	}
	if got := mapToSlice(map[uuid.UUID]struct{}{uuid.New(): {}}); len(got) != 1 {
		t.Fatalf("mapToSlice len = %d", len(got))
	}
}

func TestHasProjectReadAccess(t *testing.T) {
	viewer := auth.ProjectRoleViewer
	member := auth.ProjectRoleMember
	cases := []struct {
		name      string
		wsRole    string
		isPrivate bool
		projRole  *string
		want      bool
	}{
		{"owner private", auth.RoleOwner, true, nil, true},
		{"admin private", auth.RoleAdmin, true, nil, true},
		{"member public", auth.RoleMember, false, nil, true},
		{"member private unassigned", auth.RoleMember, true, nil, false},
		{"member private assigned", auth.RoleMember, true, &member, true},
		{"guest public unassigned", auth.RoleGuest, false, nil, false},
		{"guest private assigned", auth.RoleGuest, true, &viewer, true},
		{"unknown role", "other", false, &member, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasProjectReadAccess(tc.wsRole, tc.isPrivate, tc.projRole); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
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
		{"ListMyIssues bad wsId", http.MethodGet, "/workspaces/bad/my-issues"},
		{"BulkMutate bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/issues/bulk"},
		{"BulkMutate bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/issues/bulk"},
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
