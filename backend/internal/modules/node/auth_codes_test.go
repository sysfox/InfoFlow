package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestDeleteAuthCode_RejectsInvalidUUIDsAndUnauthorizedRole(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
	})

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Delete("/workspaces/{wsId}/nodes/auth-codes/{codeId}", h.DeleteAuthCode)

	t.Run("rejects invalid wsId", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/workspaces/not-a-uuid/nodes/auth-codes/"+uuid.NewString(), nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("rejects invalid codeId", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/workspaces/"+uuid.NewString()+"/nodes/auth-codes/bad-id", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("rejects non-manager role", func(t *testing.T) {
		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
			return "", httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions")
		}
		req := httptest.NewRequest(http.MethodDelete, "/workspaces/"+uuid.NewString()+"/nodes/auth-codes/"+uuid.NewString(), nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
			UserID:   uuid.New(),
			AuthKind: auth.AuthCookie,
		}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("expected Cache-Control=no-store, got %q", got)
		}
	})
}

func TestListAuthCodes_RestrictedToOwnerAndAdmin(t *testing.T) {
	origRole := requireWorkspaceRoleFn
	origList := listAuthCodesFn
	t.Cleanup(func() {
		requireWorkspaceRoleFn = origRole
		listAuthCodesFn = origList
	})

	wsID := uuid.New()
	listAuthCodesFn = func(_ *Handler, _ context.Context, _ uuid.UUID) ([]NodeAuthCodeDTO, error) {
		return []NodeAuthCodeDTO{{ID: uuid.New(), WorkspaceID: wsID, Label: "test-code", CodePrefix: "ifac_test"}}, nil
	}

	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/auth-codes", h.ListAuthCodes)

	t.Run("rejects member and guest with 403", func(t *testing.T) {
		var allowedRoles []string
		requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, allowed ...string) (string, error) {
			allowedRoles = append([]string(nil), allowed...)
			return "", httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions")
		}
		req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/auth-codes", nil)
		req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("expected Cache-Control=no-store, got %q", got)
		}
		if len(allowedRoles) != 2 || allowedRoles[0] != auth.RoleOwner || allowedRoles[1] != auth.RoleAdmin {
			t.Fatalf("expected ListAuthCodes to require [owner admin], got %v", allowedRoles)
		}
	})

	for _, role := range []string{auth.RoleOwner, auth.RoleAdmin} {
		t.Run("allows "+role, func(t *testing.T) {
			requireWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID, _ ...string) (string, error) {
				return role, nil
			}
			req := httptest.NewRequest(http.MethodGet, "/workspaces/"+wsID.String()+"/nodes/auth-codes", nil)
			req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{UserID: uuid.New(), AuthKind: auth.AuthCookie}))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for %s, got %d: %s", role, rec.Code, rec.Body.String())
			}
		})
	}
}
