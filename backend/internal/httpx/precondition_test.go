package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestETagGenerators(t *testing.T) {
	t1 := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Nanosecond)

	w1 := WeakETag("issue-1", t1)
	w1b := WeakETag("issue-1", t1)
	w2 := WeakETag("issue-1", t2)
	if !strings.HasPrefix(w1, `W/"`) || !strings.HasSuffix(w1, `"`) {
		t.Fatalf("WeakETag format invalid: %q", w1)
	}
	if w1 != w1b {
		t.Fatalf("WeakETag not deterministic: %q != %q", w1, w1b)
	}
	if w1 == w2 {
		t.Fatalf("WeakETag should change with updatedAt: %q == %q", w1, w2)
	}

	s1 := StrongETag("page-1", []byte("hello"))
	s2 := StrongETag("page-1", []byte("world"))
	if !strings.HasPrefix(s1, `"`) || strings.HasPrefix(s1, `W/"`) {
		t.Fatalf("StrongETag format invalid: %q", s1)
	}
	if s1 == s2 {
		t.Fatalf("StrongETag should change with content: %q == %q", s1, s2)
	}

	rec := httptest.NewRecorder()
	SetETag(rec, s1)
	if got := rec.Header().Get("ETag"); got != s1 {
		t.Fatalf("SetETag header = %q, want %q", got, s1)
	}
}

func TestCheckIfMatch(t *testing.T) {
	etag := StrongETag("issue-42", []byte("v1"))
	weakSame := "W/" + etag
	other := StrongETag("issue-42", []byte("v2"))

	cases := []struct {
		name      string
		header    string
		wantError bool
	}{
		{"absent header passes", "", false},
		{"wildcard passes", "*", false},
		{"exact strong match passes", etag, false},
		{"weak match passes", weakSame, false},
		{"list with matching tag passes", other + ", " + etag, false},
		{"mismatch returns 412", other, true},
		{"empty quotes returns 412", `""`, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/test", nil)
			if tc.header != "" {
				req.Header.Set("If-Match", tc.header)
			}
			err := CheckIfMatch(req, etag)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected 412 error, got nil")
				}
				if err.Status != http.StatusPreconditionFailed || err.Code != "PRECONDITION_FAILED" {
					t.Fatalf("got (%d, %q), want (412, PRECONDITION_FAILED)", err.Status, err.Code)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
