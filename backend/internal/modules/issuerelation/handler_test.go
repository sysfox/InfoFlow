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

func TestNormalizeBlockingEdge(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	bl, bd, ok := normalizeBlockingEdge(a, b, "blocks")
	if !ok || bl != a || bd != b {
		t.Fatalf("blocks edge = (%v, %v, %v), want (%v, %v, true)", bl, bd, ok, a, b)
	}
	bl, bd, ok = normalizeBlockingEdge(a, b, "blocked_by")
	if !ok || bl != b || bd != a {
		t.Fatalf("blocked_by edge = (%v, %v, %v), want (%v, %v, true)", bl, bd, ok, b, a)
	}
	if _, _, ok := normalizeBlockingEdge(a, b, "relates_to"); ok {
		t.Fatal("relates_to must not produce a blocking edge")
	}
}

func TestWouldCreateBlockingCycle(t *testing.T) {
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// Existing chain: A -> B -> C
	edges := []blockingEdge{
		{Blocker: a, Blocked: b},
		{Blocker: b, Blocked: c},
	}

	// Self loop
	if !wouldCreateBlockingCycle(edges, a, a) {
		t.Fatal("expected self edge to be detected as cycle")
	}
	// Direct reverse C -> B
	if !wouldCreateBlockingCycle(edges, c, b) {
		t.Fatal("expected direct reverse C->B to be detected as cycle")
	}
	// Transitive cycle C -> A (since A -> B -> C)
	if !wouldCreateBlockingCycle(edges, c, a) {
		t.Fatal("expected transitive cycle C->A to be detected")
	}
	// Valid extension C -> D and parallel edge A -> C
	if wouldCreateBlockingCycle(edges, c, d) {
		t.Fatal("unexpected cycle for C->D")
	}
	if wouldCreateBlockingCycle(edges, a, c) {
		t.Fatal("unexpected cycle for diamond/parallel A->C")
	}
}
