package page

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

type stubRow struct {
	scan func(dest ...any) error
}

func (r stubRow) Scan(dest ...any) error { return r.scan(dest...) }

type stubQuerier struct {
	parentProjID *uuid.UUID
	createsCycle bool
	lastCycleSQL string
}

func (q *stubQuerier) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, nil
}

func (q *stubQuerier) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if strings.Contains(sql, "WITH RECURSIVE") {
		q.lastCycleSQL = sql
		return stubRow{scan: func(dest ...any) error {
			*(dest[0].(*bool)) = q.createsCycle
			return nil
		}}
	}
	return stubRow{scan: func(dest ...any) error {
		*(dest[0].(**uuid.UUID)) = q.parentProjID
		return nil
	}}
}

func TestOrderedUUIDPairDeterministic(t *testing.T) {
	a := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	b := uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")

	p1 := orderedUUIDPair(a, b)
	p2 := orderedUUIDPair(b, a)
	if len(p1) != 2 || p1[0] != a || p1[1] != b {
		t.Fatalf("unexpected pair p1: %v", p1)
	}
	if len(p2) != 2 || p2[0] != a || p2[1] != b {
		t.Fatalf("expected deterministic pair p2 == [%s %s], got %v", a, b, p2)
	}
}

func TestValidateParentUsesCycleClauseAndRejectsCycles(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	projID := uuid.New()
	selfID := uuid.New()
	parentID := uuid.New()

	// Self-parent rejected immediately.
	if err := validateParent(ctx, &stubQuerier{}, wsID, &projID, selfID, &selfID); err == nil {
		t.Fatal("expected error for self-parent")
	}

	// Scope mismatch rejected.
	if err := validateParent(ctx, &stubQuerier{parentProjID: nil}, wsID, &projID, selfID, &parentID); err == nil {
		t.Fatal("expected error for scope mismatch")
	}

	// Cycle detected using PostgreSQL CYCLE clause.
	q := &stubQuerier{parentProjID: &projID, createsCycle: true}
	if err := validateParent(ctx, q, wsID, &projID, selfID, &parentID); err == nil {
		t.Fatal("expected error when parent assignment creates a cycle")
	}
	if !strings.Contains(q.lastCycleSQL, "CYCLE id SET is_cycle USING path") || !strings.Contains(q.lastCycleSQL, "OR is_cycle") {
		t.Fatalf("expected CYCLE clause in recursive CTE, got:\n%s", q.lastCycleSQL)
	}
}

func TestDeleteStoredKeysRemovesAttachmentFiles(t *testing.T) {
	store, err := storage.NewLocalDiskStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}
	ctx := context.Background()
	if _, err := store.Put(ctx, "page-att-1.png", bytes.NewReader([]byte("pngdata")), 1024); err != nil {
		t.Fatalf("Put: %v", err)
	}
	deleteStoredKeys(ctx, store, []string{"page-att-1.png"})
	if rc, err := store.Open(ctx, "page-att-1.png"); err == nil {
		_ = rc.Close()
		t.Fatal("expected attachment object to be deleted from storage")
	}
}

func TestReplaceWikiLinksInMarkdown(t *testing.T) {
	// Standard link + aliased link updated; similar longer title left untouched.
	in := "See [[Old Title]] and [[Old Title|custom alias]] but not [[Old Title Extra]]."
	got, changed := replaceWikiLinksInMarkdown(in, "Old Title", "New Title")
	want := "See [[New Title]] and [[New Title|custom alias]] but not [[Old Title Extra]]."
	if !changed || got != want {
		t.Fatalf("got=(%q, %v), want=(%q, true)", got, changed, want)
	}

	// Literal replacement safely handles regex metacharacters.
	metaIn := "Ref [[C++ (v2.0)]] and [[C++ (v2.0)|docs]]."
	metaGot, metaChanged := replaceWikiLinksInMarkdown(metaIn, "C++ (v2.0)", "C++ v3")
	metaWant := "Ref [[C++ v3]] and [[C++ v3|docs]]."
	if !metaChanged || metaGot != metaWant {
		t.Fatalf("meta got=(%q, %v), want=(%q, true)", metaGot, metaChanged, metaWant)
	}

	// No-op cases
	if out, ch := replaceWikiLinksInMarkdown(in, "Old Title", "Old Title"); ch || out != in {
		t.Fatalf("expected no-op for identical title, got (%q, %v)", out, ch)
	}
	if out, ch := replaceWikiLinksInMarkdown("plain text", "Old Title", "New Title"); ch || out != "plain text" {
		t.Fatalf("expected no-op when link absent, got (%q, %v)", out, ch)
	}
}

func TestEscapeLikePattern(t *testing.T) {
	if got := escapeLikePattern(`100%_a\b`); got != `100\%\_a\\b` {
		t.Fatalf("escapeLikePattern = %q, want %q", got, `100\%\_a\\b`)
	}
}

func TestPageETagIfMatchPrecondition(t *testing.T) {
	id := uuid.New().String()
	t1 := time.Date(2027, 1, 2, 12, 0, 0, 456, time.UTC)
	t2 := t1.Add(time.Second)
	etag1 := httpx.WeakETag(id, t1)
	etag2 := httpx.WeakETag(id, t2)

	reqNone := httptest.NewRequest(http.MethodPatch, "/pages/"+id, nil)
	if err := httpx.CheckIfMatch(reqNone, etag1); err != nil {
		t.Fatalf("expected nil without If-Match, got %v", err)
	}

	reqMatch := httptest.NewRequest(http.MethodPatch, "/pages/"+id, nil)
	reqMatch.Header.Set("If-Match", etag1)
	if err := httpx.CheckIfMatch(reqMatch, etag1); err != nil {
		t.Fatalf("expected nil on matching If-Match, got %v", err)
	}

	reqStale := httptest.NewRequest(http.MethodPatch, "/pages/"+id, nil)
	reqStale.Header.Set("If-Match", etag1)
	err := httpx.CheckIfMatch(reqStale, etag2)
	if err == nil || err.Status != http.StatusPreconditionFailed || err.Code != "PRECONDITION_FAILED" {
		t.Fatalf("expected 412 PRECONDITION_FAILED on stale If-Match, got %v", err)
	}
}

func TestReplaceWikiLinksInMarkdownSkipsCodeAndUnsafeTitles(t *testing.T) {
	in := "[[Old]] `[[Old]]` ``a `[[Old]]` b``\n```go\n[[Old]]\n```\n~~~\n[[Old]]\n~~~\n[[Old|x]]\n"
	want := "[[New]] `[[Old]]` ``a `[[Old]]` b``\n```go\n[[Old]]\n```\n~~~\n[[Old]]\n~~~\n[[New|x]]\n"
	got, changed := replaceWikiLinksInMarkdown(in, "Old", "New")
	if !changed || got != want {
		t.Fatalf("got=(%q, %v), want=(%q, true)", got, changed, want)
	}
	for _, bad := range []string{"A|B", "A]]B", "A[[B", "A\nB"} {
		if out, ch := replaceWikiLinksInMarkdown("[[Old]]", "Old", bad); ch || out != "[[Old]]" {
			t.Fatalf("title %q must not be inserted, got (%q, %v)", bad, out, ch)
		}
	}
}