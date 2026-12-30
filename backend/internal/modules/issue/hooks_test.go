package issue

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
