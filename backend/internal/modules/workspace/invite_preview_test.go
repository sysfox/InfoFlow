package workspace

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildInvitePreview(t *testing.T) {
	exp := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	email := "alice@example.com"

	p := buildInvitePreview("Acme", "acme", "guest", " Bob Admin ", &email, []string{"Core"}, exp)
	if p.InviterName != "Bob Admin" {
		t.Fatalf("InviterName = %q, want Bob Admin", p.InviterName)
	}
	if p.TargetProjectName != "Core" || len(p.ProjectNames) != 1 || p.ProjectNames[0] != "Core" {
		t.Fatalf("unexpected project fields: %+v", p)
	}
	if !p.EmailRequired || p.EmailHint == email || !strings.Contains(p.EmailHint, "***") {
		t.Fatalf("email must be masked, got %q", p.EmailHint)
	}

	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), email) {
		t.Fatalf("raw email leaked in preview JSON: %s", string(raw))
	}

	// Multiple projects omit singular target_project_name.
	multi := buildInvitePreview("Acme", "acme", "member", "", nil, []string{"Alpha", "Beta"}, exp)
	if multi.TargetProjectName != "" || len(multi.ProjectNames) != 2 {
		t.Fatalf("unexpected multi-project preview: %+v", multi)
	}
	if multi.EmailRequired || multi.EmailHint != "" {
		t.Fatalf("unexpected email fields on open invite: %+v", multi)
	}
}
