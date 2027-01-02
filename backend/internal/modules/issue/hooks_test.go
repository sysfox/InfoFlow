package issue

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type stubHookRow struct {
	scan func(dest ...any) error
}

func (r stubHookRow) Scan(dest ...any) error { return r.scan(dest...) }

type stubRecipientQuerier struct {
	isActive bool
	err      error
	lastSQL  string
}

func (q *stubRecipientQuerier) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	q.lastSQL = sql
	return stubHookRow{scan: func(dest ...any) error {
		if q.err != nil {
			return q.err
		}
		*(dest[0].(*bool)) = q.isActive
		return nil
	}}
}

func TestCanNotifyUserForProject(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	projID := uuid.New()
	userID := uuid.New()

	allowAccess := func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) bool { return true }
	denyAccess := func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) bool { return false }

	t.Run("nil querier or nil user denied", func(t *testing.T) {
		if canNotifyUserForProject(ctx, nil, allowAccess, wsID, projID, userID) {
			t.Fatal("expected false for nil querier")
		}
		q := &stubRecipientQuerier{isActive: true}
		if canNotifyUserForProject(ctx, q, allowAccess, wsID, projID, uuid.Nil) {
			t.Fatal("expected false for nil user ID")
		}
	})

	t.Run("inactive user denied even with project access", func(t *testing.T) {
		q := &stubRecipientQuerier{isActive: false}
		if canNotifyUserForProject(ctx, q, allowAccess, wsID, projID, userID) {
			t.Fatal("expected inactive user to be denied")
		}
		if !strings.Contains(q.lastSQL, "is_active") {
			t.Fatalf("expected is_active check in SQL, got %q", q.lastSQL)
		}
	})

	t.Run("active user without project access denied", func(t *testing.T) {
		q := &stubRecipientQuerier{isActive: true}
		if canNotifyUserForProject(ctx, q, denyAccess, wsID, projID, userID) {
			t.Fatal("expected user without project access to be denied")
		}
	})

	t.Run("query error fails closed", func(t *testing.T) {
		q := &stubRecipientQuerier{isActive: true, err: errors.New("db down")}
		if canNotifyUserForProject(ctx, q, allowAccess, wsID, projID, userID) {
			t.Fatal("expected query error to fail closed")
		}
	})

	t.Run("active user with project access allowed", func(t *testing.T) {
		q := &stubRecipientQuerier{isActive: true}
		if !canNotifyUserForProject(ctx, q, allowAccess, wsID, projID, userID) {
			t.Fatal("expected active user with project access to be allowed")
		}
	})

	t.Run("handler guard fails closed when db is nil", func(t *testing.T) {
		h := NewHandler(nil, nil)
		if h.canNotifyIssueRecipient(ctx, wsID, projID, userID) {
			t.Fatal("expected false when handler db is nil")
		}
	})
}

type stubWatcherExecer struct {
	called  bool
	lastSQL string
	args    []any
	err     error
}

func (e *stubWatcherExecer) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	e.called = true
	e.lastSQL = sql
	e.args = append([]any(nil), args...)
	return pgconn.CommandTag{}, e.err
}

func TestAddIssueWatcher(t *testing.T) {
	ctx := context.Background()
	issueID := uuid.New()
	userID := uuid.New()

	t.Run("inserts watcher with ON CONFLICT DO NOTHING", func(t *testing.T) {
		ex := &stubWatcherExecer{}
		if err := addIssueWatcher(ctx, ex, issueID, userID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ex.called {
			t.Fatal("expected Exec to be called")
		}
		if !strings.Contains(ex.lastSQL, "INSERT INTO issue_watchers") || !strings.Contains(ex.lastSQL, "ON CONFLICT (issue_id, user_id) DO NOTHING") {
			t.Fatalf("unexpected SQL: %s", ex.lastSQL)
		}
		if len(ex.args) != 2 || ex.args[0] != issueID || ex.args[1] != userID {
			t.Fatalf("unexpected args: %v", ex.args)
		}
	})

	t.Run("skips nil execer or nil ids", func(t *testing.T) {
		if err := addIssueWatcher(ctx, nil, issueID, userID); err != nil {
			t.Fatalf("expected nil error for nil execer, got %v", err)
		}
		ex := &stubWatcherExecer{}
		if err := addIssueWatcher(ctx, ex, uuid.Nil, userID); err != nil {
			t.Fatalf("expected nil error for nil issueID, got %v", err)
		}
		if err := addIssueWatcher(ctx, ex, issueID, uuid.Nil); err != nil {
			t.Fatalf("expected nil error for nil userID, got %v", err)
		}
		if ex.called {
			t.Fatal("expected Exec not to be called for nil ids")
		}
	})
}
