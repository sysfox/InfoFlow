package mcp

import (
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestToolScopesCoverAllTools(t *testing.T) {
	for _, def := range toolDefinitions() {
		if _, ok := toolScopes[def.Name]; !ok {
			t.Errorf("tool %q has no entry in toolScopes", def.Name)
		}
	}
}

func TestMCPToolScopeEnforcement(t *testing.T) {
	userID := uuid.New()
	mk := func(scopes ...string) auth.Principal {
		return auth.Principal{UserID: userID, AuthKind: auth.AuthPAT, Scopes: scopes}
	}
	cases := []struct {
		name    string
		p       auth.Principal
		tool    string
		wantErr bool
	}{
		{"session passes write tool", auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}, "submit_compute_job", false},
		{"wildcard PAT passes", mk("*"), "submit_compute_job", false},
		{"read PAT cannot submit", mk("read"), "submit_compute_job", true},
		{"read PAT cannot cancel", mk("read"), "cancel_compute_job", true},
		{"read PAT cannot upload", mk("read"), "upload_compute_bundle", true},
		{"read PAT cannot list compute nodes", mk("read"), "list_compute_nodes", true},
		{"compute-only PAT can list nodes", mk("compute"), "list_compute_nodes", false},
		{"compute-only PAT cannot submit (needs write)", mk("compute"), "submit_compute_job", true},
		{"compute+write PAT can submit", mk("compute", "write"), "submit_compute_job", false},
		{"write-only PAT cannot submit (needs compute)", mk("write"), "submit_compute_job", true},
		{"read PAT can list inbox", mk("read"), "list_inbox", false},
		{"read PAT cannot mark inbox read", mk("read"), "mark_inbox_read", true},
		{"read PAT cannot accept intake", mk("read"), "accept_intake", true},
		{"write PAT can accept intake", mk("write"), "accept_intake", false},
		{"nodes PAT cannot list inbox", mk("nodes"), "list_inbox", true},
		{"unknown tool passes scope gate", mk("read"), "does_not_exist", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := requireToolScope(tc.p, tc.tool)
			if (err != nil) != tc.wantErr {
				t.Fatalf("requireToolScope(%v, %s) err=%v, wantErr=%v", tc.p.Scopes, tc.tool, err, tc.wantErr)
			}
		})
	}
}

func TestMCPReadOnlyPATForbiddenOnMutatingTool(t *testing.T) {
	fake := newFakeComputeService()
	userID := uuid.New()
	fake.activeUsers[userID] = true
	h := newTestMCPHandler(fake, "https://infoflow.example.com")
	p := auth.Principal{UserID: userID, AuthKind: auth.AuthPAT, Scopes: []string{"read"}}

	resp := callTool(t, h, p, "submit_compute_job", map[string]any{
		"workspace_id": uuid.New().String(),
		"node_id":      uuid.New().String(),
		"name":         "x",
		"command":      "echo hi",
	})
	if resp.Error == nil || resp.Error.Code != errCodeForbidden {
		t.Fatalf("expected forbidden JSON-RPC error, got %+v", resp.Error)
	}
}
