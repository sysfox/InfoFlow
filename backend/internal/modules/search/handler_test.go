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
