package sysaudit

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

func TestRedactDetailsRemovesSecretsAndBoundsSize(t *testing.T) {
	input := map[string]any{
		"password":         "SuperSecret123!",
		"new_password":     "AnotherSecret!",
		"password_hash":    "$argon2id$v=19$...",
		"raw_token":        "if_pat_abcdef123456",
		"token_prefix":     "if_pat_abcde",
		"cookie":           "infoflow_session=xyz",
		"auth_code":        "123456",
		"access_key_id":    "AKID-REAL-KEY-123456",
		"user_id":          "u-12345",
		"workspace_id":     "ws-98765",
		"access_code_hint": "****56",
		"secret_configured": true,
		"note":             "Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
		"safe_field":       "hello world",
		"nested": map[string]any{
			"api_key": "sk-12345",
			"ok":      42,
			"list":    []any{"if_sess_should_hide", "visible"},
		},
	}

	out := RedactDetails(input)
	if out["password"] != redactedValue {
		t.Fatalf("password not redacted: %v", out["password"])
	}
	if out["new_password"] != redactedValue {
		t.Fatalf("new_password not redacted: %v", out["new_password"])
	}
	if out["password_hash"] != redactedValue {
		t.Fatalf("password_hash not redacted: %v", out["password_hash"])
	}
	if out["raw_token"] != redactedValue {
		t.Fatalf("raw_token not redacted: %v", out["raw_token"])
	}
	if out["token_prefix"] != "if_pat_abcde" {
		t.Fatalf("token_prefix should be preserved, got: %v", out["token_prefix"])
	}
	if out["cookie"] != redactedValue {
		t.Fatalf("cookie not redacted: %v", out["cookie"])
	}
	if out["auth_code"] != redactedValue {
		t.Fatalf("auth_code not redacted: %v", out["auth_code"])
	}
	if out["access_key_id"] != redactedValue {
		t.Fatalf("access_key_id not redacted: %v", out["access_key_id"])
	}
	if out["user_id"] != "u-12345" {
		t.Fatalf("user_id should be preserved, got: %v", out["user_id"])
	}
	if out["workspace_id"] != "ws-98765" {
		t.Fatalf("workspace_id should be preserved, got: %v", out["workspace_id"])
	}
	if out["access_code_hint"] != "****56" {
		t.Fatalf("access_code_hint should be preserved, got: %v", out["access_code_hint"])
	}
	if out["secret_configured"] != true {
		t.Fatalf("secret_configured should be preserved, got: %v", out["secret_configured"])
	}
	if out["note"] != redactedValue {
		t.Fatalf("bearer value not redacted: %v", out["note"])
	}
	if out["safe_field"] != "hello world" {
		t.Fatalf("safe_field altered: %v", out["safe_field"])
	}

	nested := out["nested"].(map[string]any)
	if nested["api_key"] != redactedValue {
		t.Fatalf("nested api_key not redacted: %v", nested["api_key"])
	}
	if nested["ok"] != 42 {
		t.Fatalf("nested ok altered: %v", nested["ok"])
	}
	list := nested["list"].([]any)
	if list[0] != redactedValue || list[1] != "visible" {
		t.Fatalf("nested list sanitization wrong: %+v", list)
	}

	// Ensure original map was not mutated.
	if input["password"] != "SuperSecret123!" {
		t.Fatal("input map was mutated")
	}

	// Long string truncation
	longStr := strings.Repeat("a", maxStringLen+100)
	got := RedactString(longStr)
	if !strings.HasSuffix(got, "...(truncated)") {
		t.Fatalf("expected truncated suffix, got len=%d", len(got))
	}
}

func TestTruncateUTF8MultiByteSafe(t *testing.T) {
	cjk := strings.Repeat("系统日志测试", 100) // 1800 bytes of 3-byte UTF-8 runes
	got := truncate(cjk, 10)
	if len(got) > 10 {
		t.Fatalf("truncate exceeded max bytes: got %d", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncate produced invalid UTF-8: %q", got)
	}
	if got != "系统日志测"[:9] {
		t.Fatalf("expected exact 3-rune prefix, got %q", got)
	}
	if gotLong := RedactString(cjk); !utf8.ValidString(gotLong) || !strings.HasSuffix(gotLong, "...(truncated)") {
		t.Fatalf("RedactString produced invalid UTF-8 or missing suffix")
	}
	if gotExact := truncate("ab", 2); gotExact != "ab" {
		t.Fatalf("expected exact string preserved, got %q", gotExact)
	}
	if gotZero := truncate("中", 2); gotZero != "" {
		t.Fatalf("expected empty string when first rune exceeds maxBytes, got %q", gotZero)
	}
}

func TestRecorderBoundedQueueDropsGracefully(t *testing.T) {
	rec := NewRecorder(nil, Options{QueueSize: 2})
	rec.Record(Event{Category: CategoryAuth, Action: "a1"})
	rec.Record(Event{Category: CategoryAuth, Action: "a2"})
	rec.Record(Event{Category: CategoryAuth, Action: "a3"})

	if rec.QueueLen() != 2 {
		t.Fatalf("expected queue len 2, got %d", rec.QueueLen())
	}
	if rec.DroppedCount() != 1 {
		t.Fatalf("expected dropped count 1, got %d", rec.DroppedCount())
	}

	// RecordFromRequest populates HTTP metadata safely.
	req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	req.Header.Set("User-Agent", "InfoFlowTest/1.0")
	req.Header.Set("X-Request-ID", "req-abc")
	rec2 := NewRecorder(nil, Options{QueueSize: 4})
	rec2.RecordFromRequest(req, Event{Category: CategoryAuth, Action: "auth.login.failed", Outcome: OutcomeFailure})
	ev := <-rec2.queue
	if ev.IPAddress != "203.0.113.10" || ev.RequestID != "req-abc" || ev.HTTPMethod != "POST" || ev.HTTPPath != "/api/v1/auth/login" {
		t.Fatalf("unexpected request metadata: %+v", ev)
	}

	// Start/cancel exits cleanly without hanging even when db is nil.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rec2.Start(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Recorder.Start did not exit after ctx cancel")
	}
}

func TestBuildWhereClauseAndEscaping(t *testing.T) {
	now := time.Now().UTC()
	from := now.Add(-24 * time.Hour)
	actorID := uuid.New()
	wsID := uuid.New()

	where, args := BuildWhereClause(Filter{
		Level:       "SECURITY",
		Category:    "auth",
		Action:      "login_%\\",
		Outcome:     "denied",
		ActorUserID: &actorID,
		Actor:       "alice",
		WorkspaceID: &wsID,
		Target:      "node-1",
		IP:          "192.0.2.",
		RequestID:   "req-123",
		From:        &from,
		To:          &now,
		Query:       "rate_limit",
	})

	for _, want := range []string{
		"level = $1",
		"category = $2",
		"ESCAPE '\\'",
		"outcome = $4",
		"actor_user_id = $5",
		"workspace_id = $7",
		"request_id = $10",
		"created_at >= $11",
		"created_at <= $12",
	} {
		if !strings.Contains(where, want) {
			t.Fatalf("where clause missing %q: %s", want, where)
		}
	}
	if len(args) != 13 {
		t.Fatalf("expected 13 args, got %d (%v)", len(args), args)
	}
	if args[2] != `login\_\%\\` {
		t.Fatalf("expected escaped ILIKE action, got %q", args[2])
	}

	if got := ResolveOrderBy("malicious; DROP TABLE users", "invalid"); got != "created_at DESC, id DESC" {
		t.Fatalf("unexpected fallback ORDER BY: %s", got)
	}
	if got := ResolveOrderBy("level", "asc"); got != "level ASC, id ASC" {
		t.Fatalf("unexpected ORDER BY: %s", got)
	}
}

func TestCategoryFromNodeAction(t *testing.T) {
	cases := map[string]string{
		"printer.command":    CategoryPrinter,
		"compute.job.submit": CategoryCompute,
		"mcp.job.create":     CategoryCompute,
		"release.upload":     CategoryRelease,
		"ota.sync":           CategoryRelease,
		"auth_code.created":  CategorySecurity,
		"node.exec":          CategoryNode,
		"node.power":         CategoryNode,
	}
	for action, want := range cases {
		if got := CategoryFromNodeAction(action); got != want {
			t.Errorf("CategoryFromNodeAction(%q) = %q, want %q", action, got, want)
		}
	}
}
