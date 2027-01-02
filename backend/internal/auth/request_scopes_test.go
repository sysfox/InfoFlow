package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPATAllowsRequest(t *testing.T) {
	ws := uuid.New().String()
	base := "/api/v1/workspaces/" + ws
	mk := func(scopes ...string) Principal {
		return Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: scopes}
	}
	session := Principal{UserID: uuid.New(), AuthKind: AuthCookie}

	cases := []struct {
		name   string
		p      Principal
		method string
		path   string
		want   bool
	}{
		{"session bypasses everything", session, http.MethodPost, base + "/nodes/n1/exec", true},
		{"wildcard PAT full access", mk("*"), http.MethodPost, base + "/nodes/n1/exec", true},
		{"legacy PAT empty scopes full access", mk(), http.MethodDelete, base + "/projects/p1", true},

		{"read PAT can GET projects", mk("read"), http.MethodGet, base + "/projects", true},
		{"read PAT can HEAD issues", mk("read"), http.MethodHead, base + "/projects/p/issues", true},
		{"read PAT cannot POST issue", mk("read"), http.MethodPost, base + "/projects/p/issues", false},
		{"read PAT cannot PATCH", mk("read"), http.MethodPatch, base + "/projects/p", false},
		{"read PAT cannot DELETE", mk("read"), http.MethodDelete, base + "/projects/p", false},
		{"read PAT cannot PUT links", mk("read"), http.MethodPut, base + "/pages/x/links", false},
		{"write PAT can POST issue", mk("write"), http.MethodPost, base + "/projects/p/issues", true},
		{"write PAT implies read", mk("write"), http.MethodGet, base + "/projects", true},

		{"read PAT cannot exec on node", mk("read"), http.MethodPost, base + "/nodes/n1/exec", false},
		{"read PAT cannot read node files", mk("read"), http.MethodGet, base + "/nodes/n1/files/read", false},
		{"write PAT cannot exec without nodes scope", mk("write"), http.MethodPost, base + "/nodes/n1/exec", false},
		{"nodes PAT can exec", mk("nodes"), http.MethodPost, base + "/nodes/n1/exec", true},
		{"nodes PAT cannot touch printers", mk("nodes"), http.MethodGet, base + "/printers", false},
		{"nodes PAT cannot read projects", mk("nodes"), http.MethodGet, base + "/projects", false},
		{"printers PAT can use printers", mk("printers"), http.MethodPost, base + "/printers/p1/command", true},
		{"printers PAT can use slicer", mk("printers"), http.MethodPost, base + "/slicer/compute-nodes/n/slice", true},
		{"read PAT cannot use slicer", mk("read"), http.MethodGet, base + "/slicer/compute-nodes", false},
		{"compute PAT can submit job", mk("compute"), http.MethodPost, base + "/compute/jobs", true},
		{"read+write PAT cannot use compute", mk("read", "write"), http.MethodPost, base + "/compute/jobs", false},

		{"read PAT cannot hit admin GET", mk("read"), http.MethodGet, "/api/v1/admin/backups", false},
		{"write PAT cannot hit admin POST", mk("write"), http.MethodPost, "/api/v1/admin/users", false},
		{"admin PAT can hit admin", mk("admin"), http.MethodGet, "/api/v1/admin/backups", true},

		{"any PAT may read /auth/me", mk("nodes"), http.MethodGet, "/api/v1/auth/me", true},
		{"PAT cannot mutate /auth/me without write", mk("read"), http.MethodPatch, "/api/v1/auth/me", false},

		{"read PAT may reach MCP endpoint", mk("read"), http.MethodPost, "/api/v1/mcp", true},
		{"compute PAT may reach MCP endpoint", mk("compute"), http.MethodPost, "/api/v1/mcp", true},
		{"nodes-only PAT cannot reach MCP endpoint", mk("nodes"), http.MethodPost, "/api/v1/mcp", false},

		{"case and slash variants stay gated", mk("read"), http.MethodPost, "/API/V1//workspaces/" + ws + "//NODES/n1/exec", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PATAllowsRequest(tc.p, tc.method, tc.path); got != tc.want {
				t.Fatalf("PATAllowsRequest(%v, %s %s) = %v, want %v", tc.p.Scopes, tc.method, tc.path, got, tc.want)
			}
		})
	}
}

func TestRequirePATRequestScopeMiddleware(t *testing.T) {
	ws := uuid.New().String()
	called := false
	h := RequirePATRequestScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	readPAT := Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"read"}}

	do := func(method, path string) *httptest.ResponseRecorder {
		called = false
		req := httptest.NewRequest(method, path, nil)
		req = req.WithContext(ContextWithPrincipal(req.Context(), readPAT))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/workspaces/" + ws + "/nodes/n1/exec"},
		{http.MethodDelete, "/api/v1/workspaces/" + ws + "/nodes/n1/files/delete"},
		{http.MethodPost, "/api/v1/workspaces/" + ws + "/projects/p/issues"},
		{http.MethodGet, "/api/v1/admin/overview"},
	} {
		rec := do(tc.method, tc.path)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "INSUFFICIENT_SCOPE") || called {
			t.Fatalf("read PAT %s %s: code=%d called=%v body=%s, want 403 INSUFFICIENT_SCOPE", tc.method, tc.path, rec.Code, called, rec.Body.String())
		}
	}
	if rec := do(http.MethodGet, "/api/v1/workspaces/"+ws+"/projects"); rec.Code != http.StatusNoContent || !called {
		t.Fatalf("read PAT GET projects: code=%d called=%v, want 204", rec.Code, called)
	}
}

func TestRequireScopeAdminBlocksReadPAT(t *testing.T) {
	h := RequireScope(ScopeAdmin)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
	req = req.WithContext(ContextWithPrincipal(req.Context(), Principal{UserID: uuid.New(), AuthKind: AuthPAT, Scopes: []string{"read"}}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read PAT on admin: got %d, want 403", rec.Code)
	}
}
