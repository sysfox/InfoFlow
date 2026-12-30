package issuerelation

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

func TestValidRelationTypesAndMapToSlice(t *testing.T) {
	for _, rt := range []string{"blocks", "blocked_by", "relates_to", "duplicate_of"} {
		if !validRelationTypes[rt] {
			t.Errorf("expected %q to be valid", rt)
		}
	}
	if validRelationTypes["parent_of"] {
		t.Error("unexpected valid relation type parent_of")
	}

	m := map[uuid.UUID]struct{}{uuid.New(): {}, uuid.New(): {}}
	if got := mapToSlice(m); len(got) != 2 {
		t.Fatalf("mapToSlice len = %d, want 2", len(got))
	}
	if got := mapToSlice(nil); len(got) != 0 {
		t.Fatalf("mapToSlice(nil) len = %d, want 0", len(got))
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
		{"List bad wsId", http.MethodGet, "/workspaces/bad/projects/" + valid + "/issues/" + valid + "/relations"},
		{"List bad projId", http.MethodGet, "/workspaces/" + valid + "/projects/bad/issues/" + valid + "/relations"},
		{"List bad issueId", http.MethodGet, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/relations"},
		{"Create bad issueId", http.MethodPost, "/workspaces/" + valid + "/projects/" + valid + "/issues/bad/relations"},
		{"Delete bad projId", http.MethodDelete, "/workspaces/" + valid + "/projects/bad/issues/" + valid + "/relations/" + valid},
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
