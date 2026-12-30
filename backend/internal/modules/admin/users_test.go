package admin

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

func TestValidateStrongPassword(t *testing.T) {
	valid := []string{
		"Str0ng!Pass#123",
		"CorrectHorse9!",
		"Abcdefgh123$",
		"P@ssw0rdWithSymbols!",
	}
	for _, pw := range valid {
		if err := ValidateStrongPassword(pw); err != nil {
			t.Errorf("expected valid strong password %q, got err: %v", pw, err)
		}
	}

	invalid := []struct {
		name string
		pw   string
	}{
		{"too short", "Aa1!short"},
		{"11 chars", "Aa1!5678901"},
		{"no uppercase", "lowercase123!@#"},
		{"no lowercase", "UPPERCASE123!@#"},
		{"no digit", "NoDigitsHere!@#"},
		{"no special", "NoSpecialChar123"},
		{"only spaces as special", "Abcdefgh1234 "},
		{"contains null", "Abcdef123!\x00xy"},
		{"too long", strings.Repeat("Aa1!", 33)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateStrongPassword(tc.pw); err == nil {
				t.Errorf("expected error for %s (%q), got nil", tc.name, tc.pw)
			}
		})
	}
}

func TestAdminUsersHandlers_RejectPATAndInvalidInputs(t *testing.T) {
	h := NewHandler(nil, nil, nil, nil)
	r := chi.NewRouter()
	r.Post("/api/v1/admin/users", h.CreateUser)
	r.Patch("/api/v1/admin/users/{userId}", h.UpdateUser)
	r.Post("/api/v1/admin/users/{userId}/password", h.ResetUserPassword)

	actorID := uuid.New()
	targetID := uuid.New()
	patPrincipal := auth.Principal{UserID: actorID, AuthKind: auth.AuthPAT}
	sessionPrincipal := auth.Principal{UserID: actorID, AuthKind: auth.AuthCookie}

	t.Run("PAT rejected on ResetUserPassword", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/"+targetID.String()+"/password", bytes.NewBufferString(`{"new_password":"Str0ng!Pass#123"}`))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), patPrincipal))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for PAT, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("PAT rejected on CreateUser", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users", bytes.NewBufferString(`{"email":"a@b.com","name":"A","password":"Str0ng!Pass#123"}`))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), patPrincipal))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for PAT, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("PAT rejected on UpdateUser", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/users/"+targetID.String(), bytes.NewBufferString(`{"is_active":false}`))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), patPrincipal))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for PAT, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("ResetUserPassword rejects self-reset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/"+actorID.String()+"/password", bytes.NewBufferString(`{"new_password":"Str0ng!Pass#123"}`))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), sessionPrincipal))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for self password reset, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("ResetUserPassword rejects weak password", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/"+targetID.String()+"/password", bytes.NewBufferString(`{"new_password":"weakpassword"}`))
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), sessionPrincipal))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for weak password, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("UpdateUser rejects self-disable and self-demote", func(t *testing.T) {
		for _, body := range []string{`{"is_active":false}`, `{"is_system_admin":false}`} {
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/users/"+actorID.String(), bytes.NewBufferString(body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), sessionPrincipal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("expected 409 for %s, got %d: %s", body, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("ListUsers rejects invalid status/role filters", func(t *testing.T) {
		r2 := chi.NewRouter()
		r2.Get("/api/v1/admin/users", h.ListUsers)
		for _, q := range []string{"?status=banned", "?role=super"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users"+q, nil)
			rec := httptest.NewRecorder()
			r2.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", q, rec.Code, rec.Body.String())
			}
		}
	})
}
