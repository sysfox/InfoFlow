package authmod

import "testing"

func TestResolveSetupDefaults(t *testing.T) {
	ws, proj, ident := resolveSetupDefaults(setupRequest{}, "en-US,en;q=0.9")
	if ws != defaultWorkspaceName || proj != defaultProjectName || ident != defaultProjectIdent {
		t.Fatalf("en defaults = (%q, %q, %q)", ws, proj, ident)
	}

	ws, proj, ident = resolveSetupDefaults(setupRequest{}, "zh-CN,zh;q=0.9,en;q=0.8")
	if ws != "我的工作区" || proj != "常规" || ident != defaultProjectIdent {
		t.Fatalf("zh defaults = (%q, %q, %q)", ws, proj, ident)
	}

	ws, proj, ident = resolveSetupDefaults(setupRequest{
		WorkspaceName:     "  Acme HQ  ",
		ProjectName:       "  Platform  ",
		ProjectIdentifier: " plt ",
	}, "zh-CN")
	if ws != "Acme HQ" || proj != "Platform" || ident != "PLT" {
		t.Fatalf("explicit overrides = (%q, %q, %q)", ws, proj, ident)
	}
}
