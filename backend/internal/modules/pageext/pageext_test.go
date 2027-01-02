package pageext

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
)

func TestValidateCanCreateShare(t *testing.T) {
	tests := []struct {
		name       string
		locked     bool
		access     scopeAccess
		wantStatus int
		wantCode   string
	}{
		{
			name:   "member with write access can share unlocked page",
			locked: false,
			access: scopeAccess{wsRole: auth.RoleMember, canRead: true, canWrite: true, canAdmin: false},
		},
		{
			name:   "workspace admin can share unlocked page",
			locked: false,
			access: scopeAccess{wsRole: auth.RoleAdmin, canRead: true, canWrite: true, canAdmin: true},
		},
		{
			name:       "member cannot share locked page",
			locked:     true,
			access:     scopeAccess{wsRole: auth.RoleMember, canRead: true, canWrite: true, canAdmin: false},
			wantStatus: http.StatusForbidden,
			wantCode:   "PAGE_LOCKED",
		},
		{
			name:       "admin cannot share locked page",
			locked:     true,
			access:     scopeAccess{wsRole: auth.RoleAdmin, canRead: true, canWrite: true, canAdmin: true},
			wantStatus: http.StatusForbidden,
			wantCode:   "PAGE_LOCKED",
		},
		{
			name:       "guest cannot share even if flags set",
			locked:     false,
			access:     scopeAccess{wsRole: auth.RoleGuest, canRead: true, canWrite: true, canAdmin: false},
			wantStatus: http.StatusForbidden,
			wantCode:   "FORBIDDEN",
		},
		{
			name:       "viewer cannot share",
			locked:     false,
			access:     scopeAccess{wsRole: auth.RoleMember, canRead: true, canWrite: false, canAdmin: false},
			wantStatus: http.StatusForbidden,
			wantCode:   "FORBIDDEN",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCanCreateShare(pageMeta{isLocked: tc.locked}, tc.access)
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			apiErr, ok := err.(*httpx.APIError)
			if !ok {
				t.Fatalf("expected *httpx.APIError, got %T: %v", err, err)
			}
			if apiErr.Status != tc.wantStatus || apiErr.Code != tc.wantCode {
				t.Fatalf("got (%d, %q), want (%d, %q)", apiErr.Status, apiErr.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

func TestShareTokenGenerationAndHashing(t *testing.T) {
	t1, h1, err := auth.GenerateOpaqueToken(ShareTokenPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken: %v", err)
	}
	t2, h2, err := auth.GenerateOpaqueToken(ShareTokenPrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken #2: %v", err)
	}
	if !strings.HasPrefix(t1, ShareTokenPrefix) {
		t.Fatalf("token %q missing prefix %q", t1, ShareTokenPrefix)
	}
	if t1 == t2 || h1 == h2 {
		t.Fatal("generated tokens/hashes must be unique")
	}
	if t1 == h1 {
		t.Fatal("token hash must not equal plaintext token")
	}
	if auth.HashToken(t1) != h1 {
		t.Fatal("HashToken(raw) must match generated token hash")
	}
}

func TestPublicPageViewJSONFields(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	raw, err := json.Marshal(PublicPageView{
		Title:     "Spec",
		Content:   "Hello",
		UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(m) != 3 {
		t.Fatalf("unexpected fields in PublicPageView: %v", m)
	}
	for _, k := range []string{"title", "content", "updated_at"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing key %q in PublicPageView", k)
		}
	}
}

func TestExtractMarkdownRefs(t *testing.T) {
	// Deterministic UUID whose second segment contains letters so it cannot flake against issueIdentRe.
	targetID := uuid.MustParse("01a2b3c4-d5e6-4f7a-8b9c-0d1e2f3a4b5c")
	cjkTitle := strings.Repeat("文", 150) // 450 UTF-8 bytes, 150 runes (<= maxTitleRunes)
	md := strings.Join([]string{
		"See [[" + targetID.String() + "|Alias]] and [[Design Doc#Section]].",
		"Also [[design doc]] duplicate and issue PROJ-42 plus OPS_1-7 plus my.proj-3 plus 项目-8.",
		"Renamed: [[R2 Level 4 Leaf (Renamed)]] and [[" + cjkTitle + "]].",
		"```md",
		"[[Ignored Page]] IGN-99",
		"```",
		"~~~",
		"[[Also Ignored]] TILDE-1",
		"~~~",
		"Inline `[[Inline Ignored]] INL-12`.",
		"[[" + strings.Repeat("x", maxTitleRunes+1) + "]]",
	}, "\n")

	uuids, titles, idents := extractMarkdownRefs(md)
	if len(uuids) != 1 || uuids[0] != targetID {
		t.Fatalf("uuids = %v, want [%s]", uuids, targetID)
	}
	if len(titles) != 3 || titles[0] != "design doc" || titles[1] != "r2 level 4 leaf (renamed)" || titles[2] != cjkTitle {
		t.Fatalf("titles = %v, want [design doc, r2 level 4 leaf (renamed), 150-rune CJK title]", titles)
	}
	if len(idents) != 4 || idents[0] != "PROJ-42" || idents[1] != "OPS_1-7" || idents[2] != "my.proj-3" || idents[3] != "项目-8" {
		t.Fatalf("idents = %v, want [PROJ-42 OPS_1-7 my.proj-3 项目-8]", idents)
	}
}

func TestBuildLinkScopeClauses(t *testing.T) {
	pid := uuid.New()

	t.Run("nil scope unfiltered", func(t *testing.T) {
		c, args, skip := buildPageLinkScopeClause(nil, 4)
		if skip || c != "" || len(args) != 0 {
			t.Fatalf("page nil scope = (%q, %v, %v)", c, args, skip)
		}
		c, args, skip = buildIssueLinkScopeClause(nil, 3)
		if skip || c != "" || len(args) != 0 {
			t.Fatalf("issue nil scope = (%q, %v, %v)", c, args, skip)
		}
	})

	t.Run("all projects unfiltered", func(t *testing.T) {
		s := &linkScope{allProjects: true, wsRole: auth.RoleAdmin}
		if c, _, skip := buildPageLinkScopeClause(s, 4); skip || c != "" {
			t.Fatalf("unexpected page clause: %q skip=%v", c, skip)
		}
		if c, _, skip := buildIssueLinkScopeClause(s, 3); skip || c != "" {
			t.Fatalf("unexpected issue clause: %q skip=%v", c, skip)
		}
	})

	t.Run("guest with no projects skips both", func(t *testing.T) {
		s := &linkScope{wsRole: auth.RoleGuest}
		if _, _, skip := buildPageLinkScopeClause(s, 4); !skip {
			t.Fatal("expected guest page lookup to be skipped")
		}
		if _, _, skip := buildIssueLinkScopeClause(s, 3); !skip {
			t.Fatal("expected guest issue lookup to be skipped")
		}
	})

	t.Run("guest with projects restricted to assigned projects only", func(t *testing.T) {
		s := &linkScope{wsRole: auth.RoleGuest, projIDs: []uuid.UUID{pid}}
		c, args, skip := buildPageLinkScopeClause(s, 4)
		if skip || c != " AND project_id = ANY($4)" || len(args) != 1 {
			t.Fatalf("guest page clause = (%q, %v, %v)", c, args, skip)
		}
		c, args, skip = buildIssueLinkScopeClause(s, 3)
		if skip || c != " AND project_id = ANY($3)" || len(args) != 1 {
			t.Fatalf("guest issue clause = (%q, %v, %v)", c, args, skip)
		}
	})

	t.Run("member with no projects sees workspace pages only and skips issues", func(t *testing.T) {
		s := &linkScope{wsRole: auth.RoleMember}
		c, args, skip := buildPageLinkScopeClause(s, 4)
		if skip || c != " AND (project_id IS NULL OR project_id = ANY($4))" || len(args) != 1 {
			t.Fatalf("member page clause = (%q, %v, %v)", c, args, skip)
		}
		if _, _, skip := buildIssueLinkScopeClause(s, 3); !skip {
			t.Fatal("expected member with no projects to skip issue lookup")
		}
	})

	t.Run("member with assigned projects filters both", func(t *testing.T) {
		s := &linkScope{wsRole: auth.RoleMember, projIDs: []uuid.UUID{pid}}
		c, args, skip := buildPageLinkScopeClause(s, 4)
		if skip || c != " AND (project_id IS NULL OR project_id = ANY($4))" || len(args) != 1 {
			t.Fatalf("member page clause = (%q, %v, %v)", c, args, skip)
		}
		c, args, skip = buildIssueLinkScopeClause(s, 3)
		if skip || c != " AND project_id = ANY($3)" || len(args) != 1 {
			t.Fatalf("member issue clause = (%q, %v, %v)", c, args, skip)
		}
	})
}

func TestRenderTemplateStringAndClampRunes(t *testing.T) {
	got := renderTemplateString("{{date}} - {{title}} by {{author}}", "2026-12-30", "Alice", "{{author}} Notes")
	want := "2026-12-30 - {{author}} Notes by Alice"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if clamped := clampRunes("你好世界abc", 4); clamped != "你好世界" {
		t.Fatalf("clampRunes = %q, want 你好世界", clamped)
	}
}

func TestValidateAnchorMeta(t *testing.T) {
	if out, err := validateAnchorMeta(nil); err != nil || string(out) != "{}" {
		t.Fatalf("nil = (%s, %v), want ({}, nil)", out, err)
	}
	if out, err := validateAnchorMeta(json.RawMessage(`null`)); err != nil || string(out) != "{}" {
		t.Fatalf("null = (%s, %v), want ({}, nil)", out, err)
	}
	if out, err := validateAnchorMeta(json.RawMessage(`{"from":1,"to":5}`)); err != nil || string(out) != `{"from":1,"to":5}` {
		t.Fatalf("valid = (%s, %v)", out, err)
	}
	for _, bad := range []string{`[]`, `"str"`, `{invalid`, `{"x":"` + strings.Repeat("a", maxAnchorMetaBytes) + `"}`} {
		if _, err := validateAnchorMeta(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for %s", bad[:min(len(bad), 24)])
		}
	}
}
