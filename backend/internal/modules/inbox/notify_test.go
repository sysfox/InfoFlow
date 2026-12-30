package inbox

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestExtractMentionTokens(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string
	}{
		{name: "empty", text: "", want: nil},
		{name: "ignores emails", text: "Contact alice@example.com and bob.smith@corp.io", want: nil},
		{name: "extracts unique lowercased tokens", text: "Hi @Alice, please check with @bob_2 and @alice again. cc @carol-dev.", want: []string{"alice", "bob_2", "carol-dev"}},
		{name: "trims trailing punctuation", text: "Thanks @dave_ and @eve- and @frank.", want: []string{"dave", "eve", "frank"}},
		{name: "ignores non-alnum start", text: "@_bad @-bad @!bad @good", want: []string{"good"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractMentionTokens(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExtractMentionTokens(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}

	t.Run("caps at maxMentionTokens", func(t *testing.T) {
		var parts []string
		for i := 0; i < maxMentionTokens+10; i++ {
			parts = append(parts, "@u"+string(rune('a'+(i%26)))+string(rune('0'+(i/26))))
		}
		got := ExtractMentionTokens(strings.Join(parts, " "))
		if len(got) != maxMentionTokens {
			t.Fatalf("len(ExtractMentionTokens) = %d, want %d", len(got), maxMentionTokens)
		}
	})
}

func TestNormalizePayloadAndTruncation(t *testing.T) {
	for _, raw := range []string{"", "   ", "null"} {
		got, err := normalizePayload(json.RawMessage(raw))
		if err != nil || string(got) != "{}" {
			t.Fatalf("normalizePayload(%q) = (%q, %v), want ({}, nil)", raw, got, err)
		}
	}
	if _, err := normalizePayload(json.RawMessage(`[1,2,3]`)); err == nil {
		t.Fatal("expected error for JSON array payload")
	}
	if _, err := normalizePayload(json.RawMessage(`{"a":`)); err == nil {
		t.Fatal("expected error for invalid JSON payload")
	}
	big := `{"k":"` + strings.Repeat("x", maxPayloadBytes) + `"}`
	if _, err := normalizePayload(json.RawMessage(big)); err == nil {
		t.Fatal("expected error for oversized payload")
	}

	// Ensure truncateBytes never splits a multi-byte UTF-8 rune.
	s := "你好世界"
	trunc := truncateBytes(s, 5)
	if !utf8.ValidString(trunc) || trunc != "你" {
		t.Fatalf("truncateBytes(%q, 5) = %q, want %q", s, trunc, "你")
	}
	if got := truncateRunes("你好世界", 2); got != "你好" {
		t.Fatalf("truncateRunes = %q, want 你好", got)
	}
}

func TestMentionResolutionExcludesGuestsOnWorkspacePages(t *testing.T) {
	if !strings.Contains(mentionCandidatesSQL, "u.is_active = TRUE") {
		t.Fatalf("mentionCandidatesSQL must require active users, got:\n%s", mentionCandidatesSQL)
	}
	if !strings.Contains(mentionCandidatesSQL, "($3::boolean = FALSE OR wm.role <> 'guest')") {
		t.Fatalf("mentionCandidatesSQL must exclude guests when projectID is nil, got:\n%s", mentionCandidatesSQL)
	}

	projID := uuid.New()
	if !shouldSkipMentionForRole(nil, auth.RoleGuest) {
		t.Fatal("expected workspace-scoped mention to skip guest")
	}
	if shouldSkipMentionForRole(nil, auth.RoleMember) {
		t.Fatal("expected workspace-scoped mention to allow member")
	}
	if shouldSkipMentionForRole(nil, auth.RoleAdmin) {
		t.Fatal("expected workspace-scoped mention to allow admin")
	}
	// Project-scoped mentions defer to auth.GetProjectAccess.
	if shouldSkipMentionForRole(&projID, auth.RoleGuest) {
		t.Fatal("expected project-scoped mention to be decided by GetProjectAccess")
	}
}

func TestVisibilityClause(t *testing.T) {
	if got := visibilityClause(auth.RoleOwner, "$2"); got != "TRUE" {
		t.Fatalf("owner visibilityClause = %q, want TRUE", got)
	}
	if got := visibilityClause(auth.RoleAdmin, "$2"); got != "TRUE" {
		t.Fatalf("admin visibilityClause = %q, want TRUE", got)
	}
	guest := visibilityClause(auth.RoleGuest, "$2")
	if !strings.Contains(guest, "project_members") {
		t.Fatalf("guest visibilityClause must require project_members, got %q", guest)
	}
	member := visibilityClause(auth.RoleMember, "$2")
	if !strings.Contains(member, "is_private = FALSE") || !strings.Contains(member, "project_members") {
		t.Fatalf("member visibilityClause unexpected: %q", member)
	}
}

func TestNotifyAndResolveValidation(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	userID := uuid.New()

	if _, err := Notify(ctx, nil, nil, NotifyInput{WorkspaceID: wsID, UserID: userID}); err == nil {
		t.Fatal("expected error when mgr is nil")
	}
	if _, err := ResolveAndNotifyMentions(ctx, nil, nil, MentionInput{WorkspaceID: wsID, Text: "@alice"}); err == nil {
		t.Fatal("expected error when mgr is nil")
	}
}
