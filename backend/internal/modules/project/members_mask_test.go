package project

import (
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestMaskMemberEmailsForGuest(t *testing.T) {
	viewer, other := uuid.New(), uuid.New()
	build := func() []ProjectMember {
		return []ProjectMember{
			{UserID: viewer, Email: "guest@example.com"},
			{UserID: other, Email: "staff@example.com"},
		}
	}

	guest := build()
	maskMemberEmailsForGuest(guest, auth.RoleGuest, viewer)
	if guest[0].Email != "guest@example.com" {
		t.Fatalf("guest should keep own email, got %q", guest[0].Email)
	}
	if guest[1].Email != "" {
		t.Fatalf("guest must not see other members' email, got %q", guest[1].Email)
	}

	for _, role := range []string{auth.RoleOwner, auth.RoleAdmin, auth.RoleMember} {
		members := build()
		maskMemberEmailsForGuest(members, role, viewer)
		if members[1].Email != "staff@example.com" {
			t.Fatalf("role %s should see emails, got %q", role, members[1].Email)
		}
	}
}