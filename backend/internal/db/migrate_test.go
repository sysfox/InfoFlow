package db

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestLoadMigrationsEmbedded(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	if len(migrations) == 0 {
		t.Fatal("expected at least one embedded migration")
	}
	if migrations[0].Version != "0001_init" {
		t.Fatalf("expected first migration 0001_init, got %q", migrations[0].Version)
	}
	foundSystemAdmin := false
	for i, m := range migrations {
		if m.UpSQL == "" || m.DownSQL == "" {
			t.Fatalf("migration %s missing up or down SQL", m.Version)
		}
		if len(m.UpChecksum) != 64 || len(m.DownChecksum) != 64 {
			t.Fatalf("migration %s has invalid sha256 checksum length", m.Version)
		}
		if i > 0 && migrations[i-1].Version >= m.Version {
			t.Fatalf("migrations not sorted: %s before %s", migrations[i-1].Version, m.Version)
		}
		if m.Version == "0006_system_admin" {
			foundSystemAdmin = true
			if !strings.Contains(m.UpSQL, "is_system_admin") || !strings.Contains(m.DownSQL, "is_system_admin") {
				t.Fatalf("0006_system_admin must add and drop is_system_admin")
			}
		}
	}
	if !foundSystemAdmin {
		t.Fatal("expected embedded migration 0006_system_admin")
	}
}

func TestLoadMigrationsRejectsUnpaired(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/0001_only_up.up.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	_, err := loadMigrationsFromFS(fsys, "migrations")
	if err == nil || !strings.Contains(err.Error(), "missing paired .down.sql") {
		t.Fatalf("expected unpaired error, got: %v", err)
	}

	fsysDown := fstest.MapFS{
		"migrations/0001_only_down.down.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	_, err = loadMigrationsFromFS(fsysDown, "migrations")
	if err == nil || !strings.Contains(err.Error(), "missing paired .up.sql") {
		t.Fatalf("expected unpaired up error, got: %v", err)
	}
}

func TestNormalizeMigrationVersion(t *testing.T) {
	cases := map[string]string{
		"0001_init.sql":      "0001_init",
		"0001_init.up.sql":   "0001_init",
		"0001_init.down.sql": "0001_init",
		" 0002_sessions ":    "0002_sessions",
	}
	for in, want := range cases {
		if got := NormalizeMigrationVersion(in); got != want {
			t.Errorf("NormalizeMigrationVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVerifyChecksums(t *testing.T) {
	available := []Migration{
		{Version: "0001_init", UpChecksum: "abc123"},
		{Version: "0002_next", UpChecksum: "def456"},
	}

	// Legacy empty checksum allowed
	if err := VerifyChecksums([]AppliedMigration{{Version: "0001_init", Checksum: ""}}, available); err != nil {
		t.Fatalf("expected empty legacy checksum to pass, got: %v", err)
	}

	// Matching checksum passes
	if err := VerifyChecksums([]AppliedMigration{{Version: "0001_init", Checksum: "abc123"}}, available); err != nil {
		t.Fatalf("expected matching checksum to pass, got: %v", err)
	}

	// Tampered SQL fails
	err := VerifyChecksums([]AppliedMigration{{Version: "0001_init", Checksum: "tampered"}}, available)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got: %v", err)
	}

	// Dirty flag fails
	err = VerifyChecksums([]AppliedMigration{{Version: "0001_init", Checksum: "abc123", Dirty: true}}, available)
	if err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("expected dirty error, got: %v", err)
	}
}

func TestMigrationPlans(t *testing.T) {
	available := []Migration{
		{Version: "0001_a"},
		{Version: "0002_b"},
		{Version: "0003_c"},
	}
	applied := []AppliedMigration{
		{Version: "0001_a"},
		{Version: "0002_b"},
	}

	up := planUp(applied, available)
	if len(up) != 1 || up[0].Version != "0003_c" {
		t.Fatalf("unexpected planUp: %+v", up)
	}

	down, err := planDown(applied, available, 1)
	if err != nil || len(down) != 1 || down[0].Version != "0002_b" {
		t.Fatalf("unexpected planDown: %+v, err=%v", down, err)
	}

	dir, to, err := planTo(applied, available, "0003_c")
	if err != nil || dir != "up" || len(to) != 1 || to[0].Version != "0003_c" {
		t.Fatalf("unexpected planTo up: dir=%s plan=%+v err=%v", dir, to, err)
	}

	dir, to, err = planTo(applied, available, "0001_a")
	if err != nil || dir != "down" || len(to) != 1 || to[0].Version != "0002_b" {
		t.Fatalf("unexpected planTo down: dir=%s plan=%+v err=%v", dir, to, err)
	}

	dir, to, err = planTo(applied, available, "0")
	if err != nil || dir != "down" || len(to) != 2 || to[0].Version != "0002_b" || to[1].Version != "0001_a" {
		t.Fatalf("unexpected planTo 0: dir=%s plan=%+v err=%v", dir, to, err)
	}
}

type readOnlyMigrationQuerier struct {
	t                 *testing.T
	hasMigrationsTbl  bool
	hasHistoryTbl     bool
	legacyColsOnly    bool
	applied           []AppliedMigration
	executedSQL       []string
}

func (q *readOnlyMigrationQuerier) assertReadOnly(sql string) {
	q.t.Helper()
	q.executedSQL = append(q.executedSQL, sql)
	if !IsReadOnlySQL(sql) {
		q.t.Fatalf("non-read-only SQL executed during migration inspection: %s", sql)
	}
}

func (q *readOnlyMigrationQuerier) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.assertReadOnly(sql)
	if strings.Contains(sql, "to_regclass") && len(args) == 1 {
		tbl, _ := args[0].(string)
		var val *string
		if tbl == "public.schema_migrations" && q.hasMigrationsTbl {
			v := "schema_migrations"
			val = &v
		} else if tbl == "public.schema_migration_history" && q.hasHistoryTbl {
			v := "schema_migration_history"
			val = &v
		}
		return mockDBRow{scan: func(dest ...any) error {
			*(dest[0].(**string)) = val
			return nil
		}}
	}
	q.t.Fatalf("unexpected QueryRow SQL: %s", sql)
	return mockDBRow{scan: func(...any) error { return nil }}
}

type migrationMockRows struct {
	rows [][]any
	idx  int
}

func (r *migrationMockRows) Close()                                       {}
func (r *migrationMockRows) Err() error                                   { return nil }
func (r *migrationMockRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *migrationMockRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *migrationMockRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}
func (r *migrationMockRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *int64:
			*d = row[i].(int64)
		case *bool:
			*d = row[i].(bool)
		case *time.Time:
			*d = row[i].(time.Time)
		}
	}
	return nil
}
func (r *migrationMockRows) Values() ([]any, error) { return nil, nil }
func (r *migrationMockRows) RawValues() [][]byte    { return nil }
func (r *migrationMockRows) Conn() *pgx.Conn        { return nil }
func (r *migrationMockRows) TypeMap() *pgtype.Map   { return nil }

func (q *readOnlyMigrationQuerier) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.assertReadOnly(sql)
	if strings.Contains(sql, "information_schema.columns") {
		cols := [][]any{{"version"}, {"applied_at"}}
		if !q.legacyColsOnly {
			cols = append(cols, []any{"description"}, []any{"checksum"}, []any{"execution_ms"}, []any{"dirty"})
		}
		return &migrationMockRows{rows: cols, idx: -1}, nil
	}
	if strings.Contains(sql, "FROM schema_migrations") {
		var out [][]any
		for _, a := range q.applied {
			if q.legacyColsOnly {
				out = append(out, []any{a.Version, a.AppliedAt})
			} else {
				out = append(out, []any{a.Version, a.Description, a.Checksum, a.ExecutionMS, a.Dirty, a.AppliedAt})
			}
		}
		return &migrationMockRows{rows: out, idx: -1}, nil
	}
	if strings.Contains(sql, "FROM schema_migration_history") {
		return &migrationMockRows{rows: nil, idx: -1}, nil
	}
	q.t.Fatalf("unexpected Query SQL: %s", sql)
	return &migrationMockRows{idx: -1}, nil
}

func TestGetMigrationStatusAndDryRunAreStrictlyReadOnly(t *testing.T) {
	all, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations: %v", err)
	}

	t.Run("uninitialized db without schema_migrations table", func(t *testing.T) {
		q := &readOnlyMigrationQuerier{t: t, hasMigrationsTbl: false, hasHistoryTbl: false}
		rep, err := getMigrationStatusReadOnly(context.Background(), q)
		if err != nil {
			t.Fatalf("getMigrationStatusReadOnly: %v", err)
		}
		if len(rep.Applied) != 0 || len(rep.Pending) != len(all) {
			t.Fatalf("expected 0 applied and %d pending, got applied=%d pending=%d", len(all), len(rep.Applied), len(rep.Pending))
		}

		plan, err := dryRunReadOnly(context.Background(), q, "up", 0)
		if err != nil {
			t.Fatalf("dryRunReadOnly: %v", err)
		}
		if len(plan) != len(all) {
			t.Fatalf("expected %d planned migrations, got %d", len(all), len(plan))
		}
	})

	t.Run("legacy v1 schema_migrations table normalized read-only", func(t *testing.T) {
		q := &readOnlyMigrationQuerier{
			t:                t,
			hasMigrationsTbl: true,
			hasHistoryTbl:    false,
			legacyColsOnly:   true,
			applied:          []AppliedMigration{{Version: "0001_init.sql", AppliedAt: time.Now().UTC()}},
		}
		rep, err := getMigrationStatusReadOnly(context.Background(), q)
		if err != nil {
			t.Fatalf("getMigrationStatusReadOnly: %v", err)
		}
		if len(rep.Applied) != 1 || rep.Applied[0].Version != "0001_init" {
			t.Fatalf("expected normalized 0001_init, got %+v", rep.Applied)
		}
		if len(rep.Pending) != len(all)-1 {
			t.Fatalf("expected %d pending, got %d", len(all)-1, len(rep.Pending))
		}
	})
}
