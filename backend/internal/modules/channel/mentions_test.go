package channel

import (
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestDiffMentionTokens(t *testing.T) {
	tokens, hasAll := diffMentionTokens("hi @alice and @bob @all", "")
	if !hasAll {
		t.Fatal("expected hasAll=true")
	}
	if len(tokens) != 2 || tokens[0] != "alice" || tokens[1] != "bob" {
		t.Fatalf("tokens = %v, want [alice bob]", tokens)
	}

	// Editing a message only notifies newly added mentions.
	tokens, hasAll = diffMentionTokens("hi @alice @bob @carol @all", "hi @alice and @bob @all")
	if hasAll {
		t.Fatal("expected hasAll=false when @all was already present")
	}
	if len(tokens) != 1 || tokens[0] != "carol" {
		t.Fatalf("tokens = %v, want [carol]", tokens)
	}

	// Emails must not trigger mentions.
	tokens, hasAll = diffMentionTokens("contact alice@example.com please", "")
	if hasAll || len(tokens) != 0 {
		t.Fatalf("expected no mentions for email, got tokens=%v hasAll=%v", tokens, hasAll)
	}
}

func TestCanBroadcastMentionAll(t *testing.T) {
	if !canBroadcastMentionAll(auth.RoleOwner) {
		t.Fatal("owner should be able to @all")
	}
	if !canBroadcastMentionAll(auth.RoleAdmin) {
		t.Fatal("admin should be able to @all")
	}
	if canBroadcastMentionAll(auth.RoleMember) {
		t.Fatal("member must not broadcast @all")
	}
	if canBroadcastMentionAll(auth.RoleGuest) {
		t.Fatal("guest must not broadcast @all")
	}
}

func TestIsUserAllowedInChannel(t *testing.T) {
	creator := uuid.New()
	other := uuid.New()
	projID := uuid.New()

	wsPriv := Channel{ID: uuid.New(), WorkspaceID: uuid.New(), IsPrivate: true, CreatedBy: &creator}
	if isUserAllowedInChannel(wsPriv, other, auth.RoleMember, nil) {
		t.Fatal("non-creator member must not be notified in private workspace channel")
	}
	if !isUserAllowedInChannel(wsPriv, creator, auth.RoleMember, nil) {
		t.Fatal("creator should be allowed in private workspace channel")
	}
	if !isUserAllowedInChannel(wsPriv, other, auth.RoleAdmin, nil) {
		t.Fatal("workspace admin should be allowed in private workspace channel")
	}

	wsPub := Channel{ID: uuid.New(), WorkspaceID: uuid.New(), IsPrivate: false, CreatedBy: &creator}
	if isUserAllowedInChannel(wsPub, other, auth.RoleGuest, nil) {
		t.Fatal("guest must not be notified in workspace-scoped channel")
	}

	projPriv := Channel{ID: uuid.New(), WorkspaceID: uuid.New(), ProjectID: &projID, IsPrivate: true, CreatedBy: &creator}
	readOnly := auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false}
	writer := auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false}
	projAdmin := auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: true}

	if isUserAllowedInChannel(projPriv, other, auth.RoleMember, nil) {
		t.Fatal("user without project access must not be notified")
	}
	if isUserAllowedInChannel(projPriv, other, auth.RoleMember, &writer) {
		t.Fatal("non-creator writer must not be notified in private project channel")
	}
	if isUserAllowedInChannel(projPriv, creator, auth.RoleGuest, &readOnly) {
		t.Fatal("downgraded guest creator must not be notified in private project channel")
	}
	if !isUserAllowedInChannel(projPriv, other, auth.RoleMember, &projAdmin) {
		t.Fatal("project admin should be allowed in private project channel")
	}
}
