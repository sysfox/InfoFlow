package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/jackc/pgx/v5"
)

type stubRow struct {
	scan func(dest ...any) error
}

func (r stubRow) Scan(dest ...any) error { return r.scan(dest...) }

type stubAssigneeQuerier struct {
	exists  bool
	err     error
	lastSQL string
}

func (q *stubAssigneeQuerier) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	q.lastSQL = sql
	return stubRow{scan: func(dest ...any) error {
		if q.err != nil {
			return q.err
		}
		*(dest[0].(*bool)) = q.exists
		return nil
	}}
}

func TestNormalizeMetadataAndHelpers(t *testing.T) {
	for _, raw := range []string{"", " ", "null"} {
		got, err := normalizeMetadata(json.RawMessage(raw))
		if err != nil || string(got) != "{}" {
			t.Fatalf("normalizeMetadata(%q) = (%q, %v), want ({}, nil)", raw, got, err)
		}
	}
	if _, err := normalizeMetadata(json.RawMessage(`["bad"]`)); err == nil {
		t.Fatal("expected error for array metadata")
	}
	if _, err := normalizeMetadata(json.RawMessage(`{"k":"` + strings.Repeat("a", maxMetadataBytes) + `"}`)); err == nil {
		t.Fatal("expected error for oversized metadata")
	}

	u1 := uuid.New()
	u2 := uuid.New()
	got := dedupeUUIDs([]uuid.UUID{u1, uuid.Nil, u2, u1})
	if len(got) != 2 || got[0] != u1 || got[1] != u2 {
		t.Fatalf("dedupeUUIDs = %v, want [%s %s]", got, u1, u2)
	}
	if esc := escapeLike(`a_b%c\d`); esc != `a\_b\%c\\d` {
		t.Fatalf("escapeLike = %q", esc)
	}
}

func TestValidateActiveProjectAssignee(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	projID := uuid.New()
	assigneeID := uuid.New()

	allowProj := func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error { return nil }
	denyProj := func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error { return httpx.NotFound("project not found") }

	q := &stubAssigneeQuerier{exists: false}
	if err := validateActiveProjectAssignee(ctx, q, allowProj, wsID, projID, assigneeID); err == nil {
		t.Fatal("expected error for inactive or non-member assignee")
	}
	if !strings.Contains(q.lastSQL, "u.is_active = TRUE") {
		t.Fatalf("expected active user check in SQL, got:\n%s", q.lastSQL)
	}

	q = &stubAssigneeQuerier{exists: true}
	if err := validateActiveProjectAssignee(ctx, q, denyProj, wsID, projID, assigneeID); err == nil {
		t.Fatal("expected error when assignee lacks project access")
	}

	q = &stubAssigneeQuerier{exists: true, err: errors.New("db error")}
	if err := validateActiveProjectAssignee(ctx, q, allowProj, wsID, projID, assigneeID); err == nil {
		t.Fatal("expected db error to propagate")
	}

	q = &stubAssigneeQuerier{exists: true}
	if err := validateActiveProjectAssignee(ctx, q, allowProj, wsID, projID, assigneeID); err != nil {
		t.Fatalf("expected active project member to pass, got %v", err)
	}
}

func TestSubmitPublicFormRateLimit_PerIPAndPerToken(t *testing.T) {
	r := chi.NewRouter()
	h := NewHandler(nil, nil) // nil Redis exercises bounded in-memory fallback
	h.RegisterPublicRoutes(r)

	t.Run("rejects empty or oversized tokens", func(t *testing.T) {
		longTok := strings.Repeat("a", 257)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/intake/forms/"+longTok+"/submit", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		r2 := chi.NewRouter()
		r2.Route("/api/v1", func(api chi.Router) { h.RegisterPublicRoutes(api) })
		r2.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("enforces per-IP limit with 429 and Retry-After", func(t *testing.T) {
		// Invalid JSON stops before DB query while exercising the full HTTP path + rate limiter.
		for i := 0; i < publicIntakeIPRateLimitPerMin; i++ {
			req := httptest.NewRequest(http.MethodPost, "/intake/forms/if_intake_testtoken1/submit", strings.NewReader(`{`))
			req.RemoteAddr = "198.51.100.10:12345"
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("req %d status = %d, want 400", i+1, rec.Code)
			}
		}

		req := httptest.NewRequest(http.MethodPost, "/intake/forms/if_intake_testtoken1/submit", strings.NewReader(`{`))
		req.RemoteAddr = "198.51.100.10:12345"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("over-limit status = %d, want 429", rec.Code)
		}
		if rec.Header().Get("Retry-After") != "60" {
			t.Fatalf("Retry-After = %q, want 60", rec.Header().Get("Retry-After"))
		}
	})

	t.Run("enforces per-token limit across distinct IPs", func(t *testing.T) {
		h2 := NewHandler(nil, nil)
		r2 := chi.NewRouter()
		h2.RegisterPublicRoutes(r2)

		for i := 0; i < publicIntakeTokenRateLimitPerMin; i++ {
			req := httptest.NewRequest(http.MethodPost, "/intake/forms/if_intake_hottoken/submit", strings.NewReader(`{`))
			req.RemoteAddr = fmt.Sprintf("203.0.113.%d:1000", i+1)
			rec := httptest.NewRecorder()
			r2.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("req %d status = %d, want 400", i+1, rec.Code)
			}
		}

		req := httptest.NewRequest(http.MethodPost, "/intake/forms/if_intake_hottoken/submit", strings.NewReader(`{`))
		req.RemoteAddr = "192.0.2.99:1000"
		rec := httptest.NewRecorder()
		r2.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("token over-limit status = %d, want 429", rec.Code)
		}
	})
}
