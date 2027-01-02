package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/jackc/pgx/v5"
)

type stubRow struct {
	scan func(dest ...any) error
}

func (r stubRow) Scan(dest ...any) error { return r.scan(dest...) }

type stubQuerier struct {
	lastSQL  string
	lastArgs []any
	row      pgx.Row
}

func (q *stubQuerier) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.lastSQL = sql
	q.lastArgs = args
	return q.row
}

func TestIsInstanceOwnerChecksSystemAdminColumn(t *testing.T) {
	uid := uuid.New()

	t.Run("active system admin returns true", func(t *testing.T) {
		q := &stubQuerier{
			row: stubRow{scan: func(dest ...any) error {
				*(dest[0].(*bool)) = true
				return nil
			}},
		}
		ok, err := isInstanceOwner(context.Background(), q, uid)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ok {
			t.Fatal("expected true for system admin")
		}
		lowerSQL := strings.ToLower(q.lastSQL)
		if !strings.Contains(lowerSQL, "is_system_admin") || !strings.Contains(lowerSQL, "is_active = true") {
			t.Fatalf("expected query to check is_system_admin and is_active = TRUE, got: %s", q.lastSQL)
		}
		if strings.Contains(lowerSQL, "workspace_members") {
			t.Fatalf("query must not grant instance ownership via workspace_members: %s", q.lastSQL)
		}
	})

	t.Run("non-admin workspace owner returns false", func(t *testing.T) {
		q := &stubQuerier{
			row: stubRow{scan: func(dest ...any) error {
				*(dest[0].(*bool)) = false
				return nil
			}},
		}
		ok, err := isInstanceOwner(context.Background(), q, uid)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ok {
			t.Fatal("expected false for non-system-admin user")
		}
	})

	t.Run("missing or disabled user returns false without error", func(t *testing.T) {
		q := &stubQuerier{
			row: stubRow{scan: func(dest ...any) error {
				return pgx.ErrNoRows
			}},
		}
		ok, err := isInstanceOwner(context.Background(), q, uid)
		if err != nil {
			t.Fatalf("expected nil error on ErrNoRows, got: %v", err)
		}
		if ok {
			t.Fatal("expected false on ErrNoRows")
		}
	})

	t.Run("database error propagates", func(t *testing.T) {
		boom := errors.New("connection lost")
		q := &stubQuerier{
			row: stubRow{scan: func(dest ...any) error { return boom }},
		}
		ok, err := isInstanceOwner(context.Background(), q, uid)
		if !errors.Is(err, boom) {
			t.Fatalf("expected %v, got %v", boom, err)
		}
		if ok {
			t.Fatal("expected false on error")
		}
	})
}

func TestRequireSystemOwnerMiddleware(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("unauthenticated rejected with 401", func(t *testing.T) {
		mw := requireSystemOwnerFunc(func(context.Context, uuid.UUID) (bool, error) {
			t.Fatal("check should not be called without principal")
			return false, nil
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
		rec := httptest.NewRecorder()
		mw(next).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("non-admin user rejected with 403 ADMIN_REQUIRED", func(t *testing.T) {
		mw := requireSystemOwnerFunc(func(context.Context, uuid.UUID) (bool, error) {
			return false, nil
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
		req = req.WithContext(ContextWithPrincipal(req.Context(), Principal{
			UserID:   uuid.New(),
			AuthKind: AuthCookie,
		}))
		rec := httptest.NewRecorder()
		mw(next).ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rec.Code)
		}
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error body: %v", err)
		}
		if body.Error.Code != "ADMIN_REQUIRED" {
			t.Fatalf("expected ADMIN_REQUIRED, got %q", body.Error.Code)
		}
	})

	t.Run("system admin allowed", func(t *testing.T) {
		mw := requireSystemOwnerFunc(func(context.Context, uuid.UUID) (bool, error) {
			return true, nil
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/overview", nil)
		req = req.WithContext(ContextWithPrincipal(req.Context(), Principal{
			UserID:   uuid.New(),
			AuthKind: AuthCookie,
		}))
		rec := httptest.NewRecorder()
		mw(next).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestRequireProjectWritable(t *testing.T) {
	if err := RequireProjectWritable(ProjectAccess{CanWrite: true, IsArchived: false}); err != nil {
		t.Fatalf("expected active writable project to pass, got %v", err)
	}

	err := RequireProjectWritable(ProjectAccess{CanWrite: false, IsArchived: false})
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Code != "FORBIDDEN" {
		t.Fatalf("expected 403 FORBIDDEN for read-only access, got %v", err)
	}

	err = RequireProjectWritable(ProjectAccess{CanWrite: true, IsArchived: true})
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Code != "PROJECT_ARCHIVED" {
		t.Fatalf("expected 409 PROJECT_ARCHIVED for archived project, got %v", err)
	}
}
