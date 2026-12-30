package channel

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
)

func TestComputeProjectChannelAccess(t *testing.T) {
	tests := []struct {
		name      string
		wsRole    string
		pa        auth.ProjectAccess
		isPrivate bool
		isCreator bool
		wantOK    bool
		wantRead  bool
		wantWrite bool
		wantAdmin bool
	}{
		{
			name:      "workspace owner accesses private channel as admin",
			wsRole:    auth.RoleOwner,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: true},
			isPrivate: true,
			wantOK:    true, wantRead: true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "project admin lists and manages private channel without being creator",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: true},
			isPrivate: true,
			isCreator: false,
			wantOK:    true, wantRead: true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "project member creator manages own private channel",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false},
			isPrivate: true,
			isCreator: true,
			wantOK:    true, wantRead: true, wantWrite: true, wantAdmin: true,
		},
		{
			name:      "project member non-creator cannot read private channel",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false},
			isPrivate: true,
			isCreator: false,
			wantOK:    false,
		},
		{
			name:      "project member non-creator reads and writes public channel without admin",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: true, CanAdmin: false},
			isPrivate: false,
			isCreator: false,
			wantOK:    true, wantRead: true, wantWrite: true, wantAdmin: false,
		},
		{
			name:      "creator downgraded to viewer loses admin on public channel",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isPrivate: false,
			isCreator: true,
			wantOK:    true, wantRead: true, wantWrite: false, wantAdmin: false,
		},
		{
			name:      "creator downgraded to viewer loses access to private channel",
			wsRole:    auth.RoleMember,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isPrivate: true,
			isCreator: true,
			wantOK:    false,
		},
		{
			name:      "creator downgraded to guest loses admin on public channel",
			wsRole:    auth.RoleGuest,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isPrivate: false,
			isCreator: true,
			wantOK:    true, wantRead: true, wantWrite: false, wantAdmin: false,
		},
		{
			name:      "creator downgraded to guest loses access to private channel",
			wsRole:    auth.RoleGuest,
			pa:        auth.ProjectAccess{CanRead: true, CanWrite: false, CanAdmin: false},
			isPrivate: true,
			isCreator: true,
			wantOK:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := computeProjectChannelAccess(tc.wsRole, tc.pa, tc.isPrivate, tc.isCreator)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got %+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.canRead != tc.wantRead || got.canWrite != tc.wantWrite || got.canAdmin != tc.wantAdmin {
				t.Fatalf("got (read=%v write=%v admin=%v), want (read=%v write=%v admin=%v)",
					got.canRead, got.canWrite, got.canAdmin, tc.wantRead, tc.wantWrite, tc.wantAdmin)
			}
		})
	}
}

func TestComputeWorkspaceChannelAccess(t *testing.T) {
	tests := []struct {
		name      string
		wsRole    string
		isPrivate bool
		isCreator bool
		wantOK    bool
		wantAdmin bool
	}{
		{"guest denied public", auth.RoleGuest, false, false, false, false},
		{"guest denied private even if creator", auth.RoleGuest, true, true, false, false},
		{"guest denied public even if creator", auth.RoleGuest, false, true, false, false},
		{"admin allowed private non-creator", auth.RoleAdmin, true, false, true, true},
		{"owner allowed public non-creator", auth.RoleOwner, false, false, true, true},
		{"member allowed private creator", auth.RoleMember, true, true, true, true},
		{"member denied private non-creator", auth.RoleMember, true, false, false, false},
		{"member allowed public non-creator without admin", auth.RoleMember, false, false, true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := computeWorkspaceChannelAccess(tc.wsRole, tc.isPrivate, tc.isCreator)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got.canAdmin != tc.wantAdmin {
				t.Fatalf("canAdmin = %v, want %v", got.canAdmin, tc.wantAdmin)
			}
		})
	}
}

func TestEffectiveProjectPermsMatchesChannelVisibility(t *testing.T) {
	cases := []struct {
		wsRole      string
		explicit    string
		hasExplicit bool
		wantWrite   bool
		wantAdmin   bool
	}{
		{auth.RoleOwner, "", false, true, true},
		{auth.RoleAdmin, auth.ProjectRoleViewer, true, true, true},
		{auth.RoleGuest, auth.ProjectRoleAdmin, true, false, false},
		{auth.RoleMember, "", false, true, false},
		{auth.RoleMember, auth.ProjectRoleAdmin, true, true, true},
		{auth.RoleMember, auth.ProjectRoleMember, true, true, false},
		{auth.RoleMember, auth.ProjectRoleViewer, true, false, false},
	}

	for _, c := range cases {
		cw, ca := effectiveProjectPerms(c.wsRole, c.explicit, c.hasExplicit)
		if cw != c.wantWrite || ca != c.wantAdmin {
			t.Fatalf("effectiveProjectPerms(%q, %q, %v) = (%v, %v), want (%v, %v)",
				c.wsRole, c.explicit, c.hasExplicit, cw, ca, c.wantWrite, c.wantAdmin)
		}
		pa := auth.ProjectAccess{CanRead: true, CanWrite: cw, CanAdmin: ca}
		for _, priv := range []bool{false, true} {
			for _, creator := range []bool{false, true} {
				_, getOK := computeProjectChannelAccess(c.wsRole, pa, priv, creator)
				listOK := canReadProjectChannel(auth.IsWorkspaceManager(c.wsRole), ca, cw, priv, creator)
				if getOK != listOK {
					t.Fatalf("visibility drift for wsRole=%q explicit=%q priv=%v creator=%v: get=%v list=%v",
						c.wsRole, c.explicit, priv, creator, getOK, listOK)
				}
			}
		}
	}
}

func TestNormalizeAttachments(t *testing.T) {
	t.Run("empty and null", func(t *testing.T) {
		for _, in := range []string{"", "null", "  null  "} {
			out, err := normalizeAttachments(json.RawMessage(in))
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", in, err)
			}
			if string(out) != "[]" {
				t.Fatalf("got %s, want []", string(out))
			}
		}
	})

	t.Run("valid structured items", func(t *testing.T) {
		in := `[{"id":"a1","name":"report.pdf","url":"https://example.com/report.pdf","size":1024,"inline":false},{"name":"local","url":"/api/v1/workspaces/1/attachments/2","download_url":"http://localhost:8080/f"}]`
		out, err := normalizeAttachments(json.RawMessage(in))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var parsed []map[string]any
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("output not valid JSON: %v", err)
		}
		if len(parsed) != 2 {
			t.Fatalf("got %d items, want 2", len(parsed))
		}
	})

	badCases := []struct {
		name string
		raw  string
	}{
		{"not an array", `{"url":"https://example.com"}`},
		{"primitive item", `["https://example.com"]`},
		{"null item", `[null]`},
		{"nested object", `[{"meta":{"nested":true}}]`},
		{"nested array", `[{"tags":["a"]}]`},
		{"javascript url", `[{"url":"javascript:alert(1)"}]`},
		{"uppercase javascript url", `[{"url":"JaVaScRiPt:alert(1)"}]`},
		{"data url", `[{"url":"data:text/html,<script>alert(1)</script>"}]`},
		{"vbscript url", `[{"url":"vbscript:msgbox(1)"}]`},
		{"file url", `[{"url":"file:///etc/passwd"}]`},
		{"ftp url", `[{"url":"ftp://example.com/file"}]`},
		{"protocol relative url", `[{"url":"//evil.example/x"}]`},
		{"backslash relative url", `[{"url":"/\\evil.example"}]`},
		{"empty url", `[{"url":"   "}]`},
		{"unsafe download_url", `[{"download_url":"javascript:void(0)"}]`},
		{"unsafe thumbnail_url", `[{"thumbnail_url":"data:image/svg+xml;base64,PHN2Zz4="}]`},
		{"url with control char", `[{"url":"https://example.com/a\nb"}]`},
		{"field with control char", `[{"name":"bad\u0000name"}]`},
		{"oversized url", `[{"url":"https://example.com/` + strings.Repeat("a", maxAttachmentURLLen) + `"}]`},
		{"oversized field", `[{"name":"` + strings.Repeat("a", maxAttachmentFieldLen+1) + `"}]`},
		{"oversized item", `[{"a":"` + strings.Repeat("x", maxAttachmentItemBytes) + `"}]`},
		{"oversized payload", `[{"a":"` + strings.Repeat("x", maxAttachmentsBytes) + `"}]`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeAttachments(json.RawMessage(tc.raw))
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			apiErr, ok := err.(*httpx.APIError)
			if !ok || apiErr.Status != http.StatusBadRequest {
				t.Fatalf("expected 400 APIError, got %T: %v", err, err)
			}
		})
	}

	t.Run("too many attachments", func(t *testing.T) {
		items := make([]string, maxAttachmentsCount+1)
		for i := range items {
			items[i] = `{"name":"f"}`
		}
		raw := "[" + strings.Join(items, ",") + "]"
		if _, err := normalizeAttachments(json.RawMessage(raw)); err == nil {
			t.Fatal("expected error for too many attachments")
		}
	})

	t.Run("too many keys", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`[{`)
		for i := 0; i <= maxAttachmentKeys; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`"k`)
			sb.WriteString(strings.Repeat("x", 1))
			sb.WriteByte(byte('a' + i))
			sb.WriteString(`":1`)
		}
		sb.WriteString(`}]`)
		if _, err := normalizeAttachments(json.RawMessage(sb.String())); err == nil {
			t.Fatal("expected error for too many keys")
		}
	})
}

func TestNormalizeSlugAndValidateEmoji(t *testing.T) {
	if got := normalizeSlug("  My Channel!! ", ""); got != "my-channel" {
		t.Fatalf("normalizeSlug = %q, want my-channel", got)
	}
	if got := normalizeSlug("", "General Chat"); got != "general-chat" {
		t.Fatalf("normalizeSlug fallback = %q, want general-chat", got)
	}

	chID := id.New()
	if got, err := resolveCreateChannelSlug("", chID); err != nil || got != chID.String() {
		t.Fatalf("resolveCreateChannelSlug empty = (%q, %v), want (%q, nil)", got, err, chID.String())
	} else if !slugRe.MatchString(got) {
		t.Fatalf("uuid slug %q does not match slugRe", got)
	}
	if got, err := resolveCreateChannelSlug("   ", chID); err != nil || got != chID.String() {
		t.Fatalf("resolveCreateChannelSlug whitespace = (%q, %v), want (%q, nil)", got, err, chID.String())
	}
	if got, err := resolveCreateChannelSlug("  My Channel!! ", chID); err != nil || got != "my-channel" {
		t.Fatalf("resolveCreateChannelSlug custom = (%q, %v), want (my-channel, nil)", got, err)
	}
	if _, err := resolveCreateChannelSlug("中文频道", chID); err == nil {
		t.Fatal("expected error for invalid explicit non-ASCII slug")
	}
	if _, err := uuid.Parse(chID.String()); err != nil {
		t.Fatalf("generated channel id is not a valid uuid: %v", err)
	}
	if _, err := validateEmoji("   "); err == nil {
		t.Fatal("expected empty emoji error")
	}
	if _, err := validateEmoji(strings.Repeat("a", maxEmojiRunes+1)); err == nil {
		t.Fatal("expected too-long emoji error")
	}
	if got, err := validateEmoji(" 👍 "); err != nil || got != "👍" {
		t.Fatalf("validateEmoji = (%q, %v), want (👍, nil)", got, err)
	}
}
