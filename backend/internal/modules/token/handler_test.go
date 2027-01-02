package token

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
)

func TestTokenHandlersRequirePrincipal(t *testing.T) {
	h := NewHandler(db.WrapSinglePool(nil))
	r := chi.NewRouter()
	r.Get("/tokens", h.List)
	r.Post("/tokens", h.Create)
	r.Delete("/tokens/{tokenId}", h.Delete)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/tokens"},
		{http.MethodPost, "/tokens"},
		{http.MethodDelete, "/tokens/" + uuid.New().String()},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{"name":"ci"}`))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (body=%s)", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		})
	}
}

func TestTokenRoutesRejectPATViaRequireSessionOnly(t *testing.T) {
	h := NewHandler(db.WrapSinglePool(nil))
	r := chi.NewRouter()
	r.Group(func(so chi.Router) {
		so.Use(auth.RequireSessionOnly)
		so.Get("/tokens", h.List)
		so.Post("/tokens", h.Create)
		so.Delete("/tokens/{tokenId}", h.Delete)
	})

	patPrincipal := auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthPAT,
	}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/tokens"},
		{http.MethodPost, "/tokens"},
		{http.MethodDelete, "/tokens/" + uuid.New().String()},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{"name":"ci"}`))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), patPrincipal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 SESSION_REQUIRED (body=%s)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"SESSION_REQUIRED"`) {
				t.Fatalf("expected SESSION_REQUIRED code, got %s", rec.Body.String())
			}
		})
	}
}

func TestCreateValidation(t *testing.T) {
	h := NewHandler(db.WrapSinglePool(nil))
	sessionPrincipal := auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthCookie,
	}

	tooLongASCII := strings.Repeat("a", maxNameRunes+1)
	tooLongUTF8 := strings.Repeat("测", maxNameRunes+1)

	cases := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"invalid JSON", `{bad`, "INVALID_JSON"},
		{"unknown field rejected", `{"name":"ci","extra":true}`, "INVALID_JSON"},
		{"empty name", `{"name":"   "}`, "VALIDATION_ERROR"},
		{"ASCII name > 100 runes", `{"name":"` + tooLongASCII + `"}`, "VALIDATION_ERROR"},
		{"UTF-8 name > 100 runes", `{"name":"` + tooLongUTF8 + `"}`, "VALIDATION_ERROR"},
		{"expires_in_days zero", `{"name":"ci","expires_in_days":0}`, "VALIDATION_ERROR"},
		{"expires_in_days negative", `{"name":"ci","expires_in_days":-10}`, "VALIDATION_ERROR"},
		{"expires_in_days over max", `{"name":"ci","expires_in_days":3651}`, "VALIDATION_ERROR"},
		{"invalid scope rejected", `{"name":"ci","scopes":["read","root"]}`, "INVALID_SCOPE"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewBufferString(tc.body))
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), sessionPrincipal))
			rec := httptest.NewRecorder()
			h.Create(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			var env struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if env.Error.Code != tc.wantCode {
				t.Fatalf("error code = %q, want %q", env.Error.Code, tc.wantCode)
			}
		})
	}

	// Valid 100-rune UTF-8 name + boundary expires_in_days=3650 passes validation and hits DB layer (500 on nil pool).
	validUTF8 := strings.Repeat("测", maxNameRunes)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewBufferString(`{"name":"`+validUTF8+`","expires_in_days":3650}`))
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), sessionPrincipal))
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected valid payload to pass validation and hit nil DB (500), got %d (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestDeleteRejectsInvalidUUID(t *testing.T) {
	h := NewHandler(db.WrapSinglePool(nil))
	r := chi.NewRouter()
	r.Delete("/api/v1/tokens/{tokenId}", h.Delete)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/tokens/not-a-uuid", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthCookie,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"INVALID_ID"`) {
		t.Fatalf("expected INVALID_ID error code, got %s", rec.Body.String())
	}
}
