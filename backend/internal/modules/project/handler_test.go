package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestIdentifierAndColorRegex(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"AB", "AB"},
		{"  GEN  ", "GEN"},
		{"gen", "gen"},
		{"MyProj", "MyProj"},
		{"INFO2026", "INFO2026"},
		{"01", "01"},
		{"2026-Q1", "2026-Q1"},
		{"AB-1", "AB-1"},
		{"AB_1", "AB_1"},
		{"my.proj#1", "my.proj#1"},
		{"core team", "core team"},
		{"A", "A"},
		{"ABCDEFGHI", "ABCDEFGHI"},
		{"核心平台", "核心平台"},
		{"🚀-AI", "🚀-AI"},
		{"プロジェクト", "プロジェクト"},
		{strings.Repeat("项", maxIdentifierRunes), strings.Repeat("项", maxIdentifierRunes)},
	} {
		got, err := validateIdentifier(tc.in)
		if err != nil {
			t.Errorf("validateIdentifier(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("validateIdentifier(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{
		"",
		"   ",
		"a/b",
		`a\b`,
		"a\nb",
		"a\rb",
		"a\tb",
		"a\x00b",
		"a\x7fb",
		strings.Repeat("a", maxIdentifierRunes+1),
		strings.Repeat("项", maxIdentifierRunes+1),
	} {
		if got, err := validateIdentifier(bad); err == nil {
			t.Errorf("validateIdentifier(%q) = %q, want error", bad, got)
		}
	}

	for _, ok := range []string{"#fff", "#ABC", "#3f76ff", "#000000", "#123456"} {
		if !hexColorRe.MatchString(ok) {
			t.Errorf("hexColorRe.MatchString(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "3f76ff", "#12", "#1234", "#12345", "#1234567", "#gggggg", "#xyz"} {
		if hexColorRe.MatchString(bad) {
			t.Errorf("hexColorRe.MatchString(%q) = true, want false", bad)
		}
	}
}

func TestValidationHelpers(t *testing.T) {
	for _, r := range []string{auth.ProjectRoleAdmin, auth.ProjectRoleMember, auth.ProjectRoleViewer} {
		if !isValidProjectRole(r) {
			t.Errorf("isValidProjectRole(%q) = false, want true", r)
		}
	}
	for _, r := range []string{"", "owner", "guest", "ADMIN", "editor"} {
		if isValidProjectRole(r) {
			t.Errorf("isValidProjectRole(%q) = true, want false", r)
		}
	}

	for _, g := range []string{"backlog", "unstarted", "started", "completed", "cancelled"} {
		if !isValidStateGroup(g) {
			t.Errorf("isValidStateGroup(%q) = false, want true", g)
		}
	}
	for _, g := range []string{"", "todo", "done", "canceled", "STARTED"} {
		if isValidStateGroup(g) {
			t.Errorf("isValidStateGroup(%q) = true, want false", g)
		}
	}
}

func TestNextPositionMonotonicity(t *testing.T) {
	if got := nextPosition(nil); got != "a0" {
		t.Fatalf("nextPosition(nil) = %q, want a0", got)
	}
	empty := ""
	if got := nextPosition(&empty); got != "a0" {
		t.Fatalf("nextPosition(\"\") = %q, want a0", got)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"a0", "a1"},
		{"a8", "a9"},
		{"a9", "aa"},
		{"aa", "ab"},
		{"ay", "az"},
		{"az", "az0"},
		{"aZ", "aZ0"},
	}
	for _, tc := range cases {
		in := tc.in
		got := nextPosition(&in)
		if got != tc.want {
			t.Errorf("nextPosition(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got <= tc.in {
			t.Errorf("nextPosition(%q) = %q is not strictly greater", tc.in, got)
		}
	}
}

func TestIsUniqueViolation(t *testing.T) {
	if isUniqueViolation(nil) {
		t.Fatal("nil error should not be unique violation")
	}
	if isUniqueViolation(errors.New("plain error")) {
		t.Fatal("plain error should not be unique violation")
	}
	if isUniqueViolation(&pgconn.PgError{Code: "23503"}) {
		t.Fatal("FK violation 23503 should not be unique violation")
	}
	if !isUniqueViolation(&pgconn.PgError{Code: "23505"}) {
		t.Fatal("23505 should be detected as unique violation")
	}
	if !isUniqueViolation(fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23505"})) {
		t.Fatal("wrapped 23505 should be detected as unique violation")
	}
}

func TestMetaCacheInvalidationAndWithStorage(t *testing.T) {
	ctx := context.Background()
	projID := uuid.New()

	if got, want := metaCacheKey(projID), "if:cache:proj:"+projID.String()+":meta"; got != want {
		t.Fatalf("metaCacheKey = %q, want %q", got, want)
	}

	// Nil redis should never panic.
	hNil := NewHandler(nil, nil, nil)
	hNil.invalidateMetaCache(ctx, projID)

	rdb, err := redisx.ConnectOptional(ctx, "", redisx.Options{})
	if err != nil {
		t.Fatalf("ConnectOptional: %v", err)
	}
	defer func() { _ = rdb.Close() }()

	store, err := storage.NewLocalDiskStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}
	h := NewHandler(nil, rdb, nil).WithStorage(store)
	if h.store != store {
		t.Fatal("WithStorage did not attach store")
	}

	key := metaCacheKey(projID)
	rdb.SetJSON(ctx, key, cachedProjectMeta{Project: Project{ID: projID, Name: "Core"}}, 5*time.Minute)

	var cached cachedProjectMeta
	if !rdb.GetJSON(ctx, key, &cached) || cached.Project.Name != "Core" {
		t.Fatal("expected cached project metadata before invalidation")
	}
	h.invalidateMetaCache(ctx, projID)
	if rdb.GetJSON(ctx, key, &cached) {
		t.Fatal("expected cached project metadata to be invalidated")
	}
}

func TestHandlerRejectsInvalidUUIDParams(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/projects", h.List)
	r.Post("/workspaces/{wsId}/projects", h.Create)
	r.Get("/workspaces/{wsId}/projects/{projId}", h.Get)
	r.Patch("/workspaces/{wsId}/projects/{projId}", h.Update)
	r.Delete("/workspaces/{wsId}/projects/{projId}", h.Delete)
	r.Get("/workspaces/{wsId}/projects/{projId}/members", h.ListMembers)
	r.Post("/workspaces/{wsId}/projects/{projId}/members", h.AddMember)
	r.Patch("/workspaces/{wsId}/projects/{projId}/members/{userId}", h.UpdateMember)
	r.Delete("/workspaces/{wsId}/projects/{projId}/members/{userId}", h.RemoveMember)
	r.Get("/workspaces/{wsId}/projects/{projId}/states", h.ListStates)
	r.Post("/workspaces/{wsId}/projects/{projId}/states", h.CreateState)
	r.Patch("/workspaces/{wsId}/projects/{projId}/states/{stateId}", h.UpdateState)
	r.Delete("/workspaces/{wsId}/projects/{projId}/states/{stateId}", h.DeleteState)
	r.Get("/workspaces/{wsId}/projects/{projId}/labels", h.ListLabels)
	r.Post("/workspaces/{wsId}/projects/{projId}/labels", h.CreateLabel)
	r.Patch("/workspaces/{wsId}/projects/{projId}/labels/{labelId}", h.UpdateLabel)
	r.Delete("/workspaces/{wsId}/projects/{projId}/labels/{labelId}", h.DeleteLabel)

	valid := uuid.New().String()
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"List bad wsId", http.MethodGet, "/workspaces/bad/projects"},
		{"Create bad wsId", http.MethodPost, "/workspaces/bad/projects"},
		{"Get bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid},
		{"Get bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad"},
		{"Update bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid},
		{"Update bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad"},
		{"Delete bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid},
		{"Delete bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad"},
		{"ListMembers bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/members"},
		{"ListMembers bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/members"},
		{"AddMember bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/members"},
		{"AddMember bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/members"},
		{"UpdateMember bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid + "/members/" + valid},
		{"UpdateMember bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad/members/" + valid},
		{"UpdateMember bad userId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/members/bad"},
		{"RemoveMember bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/members/" + valid},
		{"RemoveMember bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/members/" + valid},
		{"RemoveMember bad userId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/members/bad"},
		{"ListStates bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/states"},
		{"ListStates bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/states"},
		{"CreateState bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/states"},
		{"CreateState bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/states"},
		{"UpdateState bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid + "/states/" + valid},
		{"UpdateState bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad/states/" + valid},
		{"UpdateState bad stateId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/states/bad"},
		{"DeleteState bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/states/" + valid},
		{"DeleteState bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/states/" + valid},
		{"DeleteState bad stateId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/states/bad"},
		{"ListLabels bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/labels"},
		{"ListLabels bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/labels"},
		{"CreateLabel bad wsId", http.MethodPost, "/workspaces/bad/projects/" + valid + "/labels"},
		{"CreateLabel bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/labels"},
		{"UpdateLabel bad wsId", http.MethodPatch, "/workspaces/bad/projects/" + valid + "/labels/" + valid},
		{"UpdateLabel bad projId", http.MethodPatch, "/workspaces/" + valid + "/projects/bad/labels/" + valid},
		{"UpdateLabel bad labelId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/labels/bad"},
		{"DeleteLabel bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/labels/" + valid},
		{"DeleteLabel bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/labels/" + valid},
		{"DeleteLabel bad labelId", http.MethodDelete, "/workspaces/" + valid + "/projects/" + valid + "/labels/bad"},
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
