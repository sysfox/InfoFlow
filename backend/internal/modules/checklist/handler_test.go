package checklist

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

func TestIsValidBase62(t *testing.T) {
	for _, ok := range []string{"0", "a0", "AZaz09", strings.Repeat("Z", maxPositionLen)} {
		if !isValidBase62(ok) {
			t.Errorf("isValidBase62(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "a-0", "a_0", "a 0", "é", strings.Repeat("a", maxPositionLen+1)} {
		if isValidBase62(bad) {
			t.Errorf("isValidBase62(%q) = true, want false", bad)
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
		{"List bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/issues/" + valid + "/checklist"},
		{"Create bad projId", http.MethodPost, "/workspaces/" + valid + "/projects/bad/issues/" + valid + "/checklist"},
		{"Update bad issueId", http.MethodPatch, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/checklist/" + valid},
		{"Delete bad wsId", http.MethodDelete, "/workspaces/bad/projects/" + valid + "/issues/" + valid + "/checklist/" + valid},
		{"Reorder bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/checklist/reorder"},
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
