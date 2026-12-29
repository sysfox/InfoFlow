package workspace

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type mockUUIDRows struct {
	ids []uuid.UUID
	idx int
}

func (r *mockUUIDRows) Close()                                       {}
func (r *mockUUIDRows) Err() error                                   { return nil }
func (r *mockUUIDRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *mockUUIDRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *mockUUIDRows) Next() bool {
	r.idx++
	return r.idx < len(r.ids)
}
func (r *mockUUIDRows) Scan(dest ...any) error {
	*(dest[0].(*uuid.UUID)) = r.ids[r.idx]
	return nil
}
func (r *mockUUIDRows) Values() ([]any, error) { return nil, nil }
func (r *mockUUIDRows) RawValues() [][]byte    { return nil }
func (r *mockUUIDRows) Conn() *pgx.Conn        { return nil }

type mockOwnerTx struct {
	owners   []uuid.UUID
	querySQL string
	execSQL  string
	execArgs []any
}

func (m *mockOwnerTx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	m.querySQL = sql
	return &mockUUIDRows{ids: m.owners, idx: -1}, nil
}

func (m *mockOwnerTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.execSQL = sql
	m.execArgs = args
	return pgconn.CommandTag{}, nil
}

func TestLockRemainingOwnersAndReassignWorkspaceOwner(t *testing.T) {
	ctx := context.Background()
	wsID := uuid.New()
	owner1 := uuid.New()
	owner2 := uuid.New()
	owner3 := uuid.New()

	t.Run("last owner returns empty remaining slice", func(t *testing.T) {
		tx := &mockOwnerTx{owners: []uuid.UUID{owner1}}
		rem, err := lockRemainingOwners(ctx, tx, wsID, owner1)
		if err != nil {
			t.Fatalf("lockRemainingOwners: %v", err)
		}
		if len(rem) != 0 {
			t.Fatalf("expected 0 remaining owners, got %d", len(rem))
		}
		if !strings.Contains(tx.querySQL, "ORDER BY joined_at ASC") || !strings.Contains(tx.querySQL, "FOR UPDATE") {
			t.Fatalf("expected deterministic ORDER BY joined_at ASC ... FOR UPDATE, got: %s", tx.querySQL)
		}
	})

	t.Run("demoting or removing original owner reassigns workspaces.owner_id to earliest remaining owner", func(t *testing.T) {
		tx := &mockOwnerTx{owners: []uuid.UUID{owner1, owner2, owner3}}
		rem, err := lockRemainingOwners(ctx, tx, wsID, owner1)
		if err != nil {
			t.Fatalf("lockRemainingOwners: %v", err)
		}
		if len(rem) != 2 || rem[0] != owner2 || rem[1] != owner3 {
			t.Fatalf("expected remaining [%s, %s], got %v", owner2, owner3, rem)
		}

		if err := reassignWorkspaceOwnerIfNeeded(ctx, tx, wsID, owner1, rem[0]); err != nil {
			t.Fatalf("reassignWorkspaceOwnerIfNeeded: %v", err)
		}
		if !strings.Contains(tx.execSQL, "UPDATE workspaces") || !strings.Contains(tx.execSQL, "WHERE id = $1 AND owner_id = $2") {
			t.Fatalf("unexpected reassign SQL: %s", tx.execSQL)
		}
		if len(tx.execArgs) != 3 || tx.execArgs[0] != wsID || tx.execArgs[1] != owner1 || tx.execArgs[2] != owner2 {
			t.Fatalf("unexpected reassign args: %#v", tx.execArgs)
		}
	})
}
