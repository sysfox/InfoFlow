package search

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestEscapeLike(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"hello", "hello"},
		{"100%", `100\%`},
		{"snake_case", `snake\_case`},
		{`path\to\file`, `path\\to\\file`},
		{`50% of foo_bar\baz`, `50\% of foo\_bar\\baz`},
		{"", ""},
	}
	for _, tc := range cases {
		if got := escapeLike(tc.in); got != tc.want {
			t.Errorf("escapeLike(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMakeSnippet(t *testing.T) {
	if got := makeSnippet("   \n\t  ", 20); got != "" {
		t.Fatalf("blank input = %q, want empty", got)
	}

	if got := makeSnippet("hello   world\n\tfrom   infoflow", 100); got != "hello world from infoflow" {
		t.Fatalf("whitespace collapse = %q", got)
	}

	exact := "12345"
	if got := makeSnippet(exact, 5); got != "12345" {
		t.Fatalf("exact length = %q, want 12345", got)
	}

	if got := makeSnippet("123456", 5); got != "12345..." {
		t.Fatalf("truncated ASCII = %q, want 12345...", got)
	}

	// Verify multi-byte UTF-8 truncation preserves valid UTF-8 runes.
	utf8Input := "项目知识库文档搜索测试内容非常长"
	got := makeSnippet(utf8Input, 6)
	if !utf8.ValidString(got) {
		t.Fatalf("snippet is invalid UTF-8: %q", got)
	}
	if got != "项目知识库文..." {
		t.Fatalf("UTF-8 snippet = %q, want %q", got, "项目知识库文...")
	}
}

func TestSearchRejectsInvalidWorkspaceUUID(t *testing.T) {
	h := NewHandler(nil)
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/search", h.Search)

	req := httptest.NewRequest(http.MethodGet, "/workspaces/not-a-uuid/search?q=test", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthCookie,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"INVALID_ID"`) {
		t.Fatalf("expected INVALID_ID error code, got %s", rec.Body.String())
	}
}

func TestTokenizeQuery(t *testing.T) {
	if got := tokenizeQuery("   \t\n "); got != nil {
		t.Fatalf("blank query tokens = %#v, want nil", got)
	}

	// Multi-word CJK + ASCII deduplication (case-insensitive)
	got := tokenizeQuery("多维筛选   中文检索  API api  性能")
	want := []string{"多维筛选", "中文检索", "API", "性能"}
	if len(got) != len(want) {
		t.Fatalf("tokens len = %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("token[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	// Adversarial long query is capped at maxSearchTokens
	many := tokenizeQuery("t1 t2 t3 t4 t5 t6 t7 t8 t9 t10 t11")
	if len(many) != maxSearchTokens {
		t.Fatalf("capped tokens len = %d, want %d", len(many), maxSearchTokens)
	}
}

func TestBuildChannelMessageSearchQuery_ACLAndEscaping(t *testing.T) {
	wsID := uuid.New()
	userID := uuid.New()
	projA := uuid.New()
	tokens := tokenizeQuery(`release 50%_done`)

	// Guest: restricted to project channels only, never workspace channels.
	guestSQL, guestArgs := buildChannelMessageSearchQuery(wsID, userID, nil, false, auth.RoleGuest, []uuid.UUID{projA}, tokens, 20, 0)
	if !strings.Contains(guestSQL, "c.project_id = ANY($4)") {
		t.Fatalf("expected guest project channel restriction:\n%s", guestSQL)
	}
	if strings.Contains(guestSQL, "c.project_id IS NULL OR c.project_id = ANY") {
		t.Fatalf("guest must not include workspace channels:\n%s", guestSQL)
	}
	if !strings.Contains(guestSQL, `m.body ILIKE $5 ESCAPE '\'`) || !strings.Contains(guestSQL, `m.body ILIKE $6 ESCAPE '\'`) {
		t.Fatalf("expected escaped ILIKE clauses:\n%s", guestSQL)
	}
	if guestArgs[2] != false {
		t.Fatalf("expected isManager=false for guest, got %v", guestArgs[2])
	}
	if guestArgs[5] != `%50\%\_done%` {
		t.Fatalf("expected escaped LIKE arg, got %v", guestArgs[5])
	}

	// Member: allowed workspace channels + accessible projects, with private channel guard.
	memSQL, _ := buildChannelMessageSearchQuery(wsID, userID, nil, false, auth.RoleMember, []uuid.UUID{projA}, tokens, 10, 5)
	if !strings.Contains(memSQL, "c.project_id IS NULL OR c.project_id = ANY($4)") {
		t.Fatalf("expected member workspace+project channel filter:\n%s", memSQL)
	}
	if !strings.Contains(memSQL, "c.is_private = FALSE") || !strings.Contains(memSQL, "LIMIT $7 OFFSET $8") {
		t.Fatalf("expected private channel guard and pagination:\n%s", memSQL)
	}

	// Owner: isManager=true sees all channels.
	_, ownerArgs := buildChannelMessageSearchQuery(wsID, userID, nil, true, auth.RoleOwner, nil, tokens, 20, 0)
	if ownerArgs[2] != true {
		t.Fatalf("expected isManager=true for owner, got %v", ownerArgs[2])
	}
}

func TestBuildIssueSearchQuery_MultiWordCJKAndEscaping(t *testing.T) {
	wsID := uuid.New()
	projA := uuid.New()
	q := `多维筛选 100%_val\x`
	tokens := tokenizeQuery(q)

	sql, args := buildIssueSearchQuery(wsID, nil, false, []uuid.UUID{projA}, q, tokens, maxResultsPerType, 40)

	// Preserves project ACL
	if !strings.Contains(sql, "i.project_id = ANY($2)") {
		t.Fatalf("expected project ACL filter in SQL:\n%s", sql)
	}
	if !strings.Contains(sql, "LIMIT $7 OFFSET $8") {
		t.Fatalf("expected LIMIT/OFFSET pagination in SQL:\n%s", sql)
	}
	// Multi-word AND semantics across parameterized ILIKE terms
	if !strings.Contains(sql, "AND (i.identifier ILIKE $6") {
		t.Fatalf("expected second token AND condition in SQL:\n%s", sql)
	}
	// Identifier + title-first ranking
	if !strings.Contains(sql, "CASE WHEN i.identifier ILIKE $4 ESCAPE '\\' THEN 0 ELSE 1 END") {
		t.Fatalf("expected identifier rank boost in SQL:\n%s", sql)
	}
	if !strings.Contains(sql, "CASE WHEN i.title ILIKE $4 ESCAPE '\\' THEN 0 ELSE 1 END") {
		t.Fatalf("expected title phrase rank boost in SQL:\n%s", sql)
	}
	if !strings.Contains(sql, "CASE WHEN (i.title ILIKE $5 ESCAPE '\\' AND i.title ILIKE $6 ESCAPE '\\') THEN 0 ELSE 1 END") {
		t.Fatalf("expected all-tokens-in-title rank boost in SQL:\n%s", sql)
	}
	// Args: wsID, allowedSlice, q, fullPat, tok1Pat, tok2Pat, limit, offset
	if len(args) != 8 {
		t.Fatalf("args len = %d, want 8 (%#v)", len(args), args)
	}
	if args[6] != maxResultsPerType || args[7] != 40 {
		t.Fatalf("unexpected limit/offset args: %#v", args[6:])
	}
	if args[4] != "%多维筛选%" {
		t.Fatalf("token 1 pattern = %q, want %q", args[4], "%多维筛选%")
	}
	if args[5] != `%100\%\_val\\x%` {
		t.Fatalf("token 2 escaped pattern = %q, want %q", args[5], `%100\%\_val\\x%`)
	}

	cntSQL, cntArgs := buildIssueCountQuery(wsID, nil, false, []uuid.UUID{projA}, q, tokens)
	if !strings.Contains(cntSQL, "SELECT COUNT(*) FROM issues i") || len(cntArgs) != 5 {
		t.Fatalf("unexpected count query: %s (%#v)", cntSQL, cntArgs)
	}
	for i := 1; i <= len(cntArgs); i++ {
		ph := "$" + string(rune('0'+i))
		if !strings.Contains(cntSQL, ph) {
			t.Fatalf("unreferenced SQL parameter %s in issue count query: %s", ph, cntSQL)
		}
	}
}

func TestBuildPageSearchQuery_GuestACLAndTitleRanking(t *testing.T) {
	wsID := uuid.New()
	projA := uuid.New()
	q := "设计 系统"
	tokens := tokenizeQuery(q)

	guestSQL, guestArgs := buildPageSearchQuery(wsID, nil, false, auth.RoleGuest, []uuid.UUID{projA}, q, tokens, maxResultsPerType, 20)
	if strings.Contains(guestSQL, "pg.project_id IS NULL") {
		t.Fatalf("guest query must not expose workspace-level pages:\n%s", guestSQL)
	}
	if !strings.Contains(guestSQL, "pg.project_id = ANY($2)") {
		t.Fatalf("guest query must filter to allowed projects:\n%s", guestSQL)
	}
	if !strings.Contains(guestSQL, "LIMIT $7 OFFSET $8") {
		t.Fatalf("expected LIMIT/OFFSET pagination in page SQL:\n%s", guestSQL)
	}
	if !strings.Contains(guestSQL, "CASE WHEN (pg.title ILIKE $5 ESCAPE '\\' AND pg.title ILIKE $6 ESCAPE '\\') THEN 0 ELSE 1 END") {
		t.Fatalf("expected all-tokens-in-title ranking in page SQL:\n%s", guestSQL)
	}
	if len(guestArgs) != 8 || guestArgs[7] != 20 {
		t.Fatalf("guestArgs len = %d (%#v), want 8 with offset 20", len(guestArgs), guestArgs)
	}

	cntSQL, cntArgs := buildPageCountQuery(wsID, nil, false, auth.RoleGuest, []uuid.UUID{projA}, q, tokens)
	if !strings.Contains(cntSQL, "SELECT COUNT(*) FROM pages pg") || strings.Contains(cntSQL, "pg.project_id IS NULL") || len(cntArgs) != 5 {
		t.Fatalf("unexpected guest page count query: %s (%#v)", cntSQL, cntArgs)
	}
	for i := 1; i <= len(cntArgs); i++ {
		ph := "$" + string(rune('0'+i))
		if !strings.Contains(cntSQL, ph) {
			t.Fatalf("unreferenced SQL parameter %s in page count query: %s", ph, cntSQL)
		}
	}

	memberSQL, _ := buildPageSearchQuery(wsID, nil, false, auth.RoleMember, []uuid.UUID{projA}, q, tokens, maxResultsPerType, 0)
	if !strings.Contains(memberSQL, "pg.project_id IS NULL OR pg.project_id = ANY($2)") {
		t.Fatalf("member query should include workspace pages and allowed project pages:\n%s", memberSQL)
	}
}
