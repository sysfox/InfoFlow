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
	})
}
