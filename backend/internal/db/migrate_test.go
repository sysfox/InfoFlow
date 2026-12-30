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

func TestMigration0010ComputeNodesSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}

	var m0010 *Migration
	for i := range migrations {
		if migrations[i].Version == "0010_compute_nodes" {
			m0010 = &migrations[i]
			break
		}
	}
	if m0010 == nil {
		t.Fatal("expected embedded migration 0010_compute_nodes")
	}

	up := m0010.UpSQL
	requiredUp := []string{
		"node_kind",
		"compute_config",
		"compute_capabilities",
		"agent_kind",
		"node_releases_os_check",
		"UNIQUE (agent_kind, version, os, arch)",
		"idx_node_releases_latest",
		"gpu_percent",
		"gpu_mem_percent",
		"CREATE TABLE IF NOT EXISTS node_workspace_bindings",
		"CREATE TABLE IF NOT EXISTS compute_node_members",
		"CREATE TABLE IF NOT EXISTS compute_bundles",
		"CREATE TABLE IF NOT EXISTS compute_jobs",
		"idx_compute_jobs_node_queue",
		"idx_compute_jobs_node_status",
		"idx_compute_jobs_ws_time",
		"idx_compute_jobs_submitter",
	}
	for _, needle := range requiredUp {
		if !strings.Contains(up, needle) {
			t.Errorf("0010_compute_nodes.up.sql missing %q", needle)
		}
	}
	if strings.Contains(up, "staging_path") {
		t.Errorf("0010_compute_nodes.up.sql must not contain staging_path")
	}

	down := m0010.DownSQL
	requiredDown := []string{
		"DROP TABLE IF EXISTS compute_jobs",
		"DROP TABLE IF EXISTS compute_bundles",
		"DROP TABLE IF EXISTS compute_node_members",
		"DROP TABLE IF EXISTS node_workspace_bindings",
		"DROP COLUMN IF EXISTS gpu_mem_percent",
		"DROP COLUMN IF EXISTS gpu_percent",
		"DROP COLUMN IF EXISTS agent_kind",
		"DROP COLUMN IF EXISTS node_kind",
		"DROP COLUMN IF EXISTS compute_capabilities",
		"DROP COLUMN IF EXISTS compute_config",
	}
	for _, needle := range requiredDown {
		if !strings.Contains(down, needle) {
			t.Errorf("0010_compute_nodes.down.sql missing %q", needle)
		}
	}

	indexOf := make(map[string]int, len(BusinessTables))
	for i, spec := range BusinessTables {
		indexOf[spec.Name] = i
	}
	nodesIdx, ok := indexOf["nodes"]
	if !ok {
		t.Fatal("BusinessTables missing nodes")
	}
	for _, tbl := range []string{
		"node_workspace_bindings",
		"compute_node_members",
		"compute_bundles",
		"compute_jobs",
	} {
		idx, exists := indexOf[tbl]
		if !exists {
			t.Fatalf("BusinessTables missing %s", tbl)
		}
		if idx <= nodesIdx {
			t.Errorf("BusinessTables %s (idx %d) must appear strictly after nodes (idx %d)", tbl, idx, nodesIdx)
		}
	}
	if indexOf["compute_jobs"] <= indexOf["compute_bundles"] {
		t.Errorf("BusinessTables compute_jobs must appear after compute_bundles")
	}
}

func TestMigration0011ComputeSlicerSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var m0011 *Migration
	for i := range migrations {
		if migrations[i].Version == "0011_compute_slicer" {
			m0011 = &migrations[i]
			break
		}
	}
	if m0011 == nil {
		t.Fatal("expected embedded migration 0011_compute_slicer")
	}
	if !strings.Contains(m0011.UpSQL, "allow_slicer") || !strings.Contains(m0011.UpSQL, "node_workspace_bindings") {
		t.Errorf("0011_compute_slicer.up.sql missing allow_slicer on node_workspace_bindings")
	}
	if !strings.Contains(m0011.DownSQL, "DROP COLUMN IF EXISTS allow_slicer") {
		t.Errorf("0011_compute_slicer.down.sql missing DROP COLUMN IF EXISTS allow_slicer")
	}
}

func TestMigration0015S3StorageSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var m0015 *Migration
	for i := range migrations {
		if migrations[i].Version == "0015_s3_storage" {
			m0015 = &migrations[i]
			break
		}
	}
	if m0015 == nil {
		t.Fatal("expected embedded migration 0015_s3_storage")
	}

	up := m0015.UpSQL
	requiredUp := []string{
		"CREATE TABLE IF NOT EXISTS storage_settings",
		"CHECK (cdn_auth_mode IN ('edgeone_type_a', 'edgeone_type_d', 'presigned_s3'))",
		"storage_backend",
		"storage_category",
		"storage_bucket",
		"s3_stored",
		"ON DELETE SET NULL",
		"node_name_snapshot",
		"artifacts_storage_backend",
		"artifacts_storage_prefix",
		"artifacts_archive_status",
		"artifacts_manifest",
		"WHERE status = 'queued' AND node_id IS NOT NULL",
	}
	for _, needle := range requiredUp {
		if !strings.Contains(up, needle) {
			t.Errorf("0015_s3_storage.up.sql missing %q", needle)
		}
	}
	if strings.Contains(up, "'none'") && strings.Contains(up, "cdn_auth_mode IN") {
		// Ensure 'none' is NOT allowed in cdn_auth_mode CHECK constraint.
		if strings.Contains(up, "('edgeone_type_a', 'edgeone_type_d', 'presigned_s3', 'none')") {
			t.Errorf("0015_s3_storage.up.sql must not allow cdn_auth_mode='none'")
		}
	}

	down := m0015.DownSQL
	requiredDown := []string{
		"DROP TABLE IF EXISTS storage_settings",
		"DROP COLUMN IF EXISTS storage_backend",
		"DROP COLUMN IF EXISTS artifacts_manifest",
		"DROP COLUMN IF EXISTS node_name_snapshot",
	}
	for _, needle := range requiredDown {
		if !strings.Contains(down, needle) {
			t.Errorf("0015_s3_storage.down.sql missing %q", needle)
		}
	}

	for _, spec := range BusinessTables {
		if spec.Name == "storage_settings" {
			t.Fatal("storage_settings must NOT be in BusinessTables")
		}
	}
	foundApp := false
	for _, spec := range ApplicationTables {
		if spec.Name == "storage_settings" {
			foundApp = true
			break
		}
	}
	if !foundApp {
		t.Fatal("storage_settings must be registered in ApplicationTables")
	}
}

func TestMigration0016AvatarAndModerationSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var m0016 *Migration
	for i := range migrations {
		if migrations[i].Version == "0016_avatar_and_moderation" {
			m0016 = &migrations[i]
			break
		}
	}
	if m0016 == nil {
		t.Fatal("expected embedded migration 0016_avatar_and_moderation")
	}

	up := m0016.UpSQL
	requiredUp := []string{
		"moderation_enabled",
		"moderation_biz_type",
		"moderation_block_suspect",
		"moderation_fail_open",
		"moderation_timeout_sec",
		"CHECK (moderation_timeout_sec >= 1 AND moderation_timeout_sec <= 30)",
		"avatar_storage_backend",
		"CHECK (avatar_storage_backend IN ('', 'local', 's3'))",
		"avatar_storage_bucket",
		"avatar_storage_key",
		"avatar_content_type",
		"avatar_updated_at",
	}
	for _, needle := range requiredUp {
		if !strings.Contains(up, needle) {
			t.Errorf("0016_avatar_and_moderation.up.sql missing %q", needle)
		}
	}

	down := m0016.DownSQL
	requiredDown := []string{
		"DROP COLUMN IF EXISTS moderation_enabled",
		"DROP COLUMN IF EXISTS moderation_biz_type",
		"DROP COLUMN IF EXISTS moderation_block_suspect",
		"DROP COLUMN IF EXISTS moderation_fail_open",
		"DROP COLUMN IF EXISTS moderation_timeout_sec",
		"DROP COLUMN IF EXISTS avatar_storage_backend",
		"DROP COLUMN IF EXISTS avatar_storage_bucket",
		"DROP COLUMN IF EXISTS avatar_storage_key",
		"DROP COLUMN IF EXISTS avatar_content_type",
		"DROP COLUMN IF EXISTS avatar_updated_at",
	}
	for _, needle := range requiredDown {
		if !strings.Contains(down, needle) {
			t.Errorf("0016_avatar_and_moderation.down.sql missing %q", needle)
		}
	}
}

func TestMigration0022WorkspaceProjectLogoSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var m0022 *Migration
	for i := range migrations {
		if migrations[i].Version == "0022_workspace_project_logo" {
			m0022 = &migrations[i]
			break
		}
	}
	if m0022 == nil {
		t.Fatal("expected embedded migration 0022_workspace_project_logo")
	}

	up := m0022.UpSQL
	for _, needle := range []string{
		"ALTER TABLE workspaces",
		"ALTER TABLE projects",
		"logo_storage_backend",
		"CHECK (logo_storage_backend IN ('', 'local', 's3'))",
		"logo_storage_bucket",
		"logo_storage_key",
		"logo_content_type",
		"logo_updated_at",
	} {
		if !strings.Contains(up, needle) {
			t.Errorf("0022_workspace_project_logo.up.sql missing %q", needle)
		}
	}

	down := m0022.DownSQL
	for _, needle := range []string{
		"DROP COLUMN IF EXISTS logo_storage_backend",
		"DROP COLUMN IF EXISTS logo_storage_bucket",
		"DROP COLUMN IF EXISTS logo_storage_key",
		"DROP COLUMN IF EXISTS logo_content_type",
		"DROP COLUMN IF EXISTS logo_updated_at",
	} {
		if !strings.Contains(down, needle) {
			t.Errorf("0022_workspace_project_logo.down.sql missing %q", needle)
		}
	}
}

func TestMigration0023SystemLogsAndReportsSchema(t *testing.T) {
	migrations, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations failed: %v", err)
	}
	var m0023 *Migration
	for i := range migrations {
		if migrations[i].Version == "0023_system_logs_and_reports" {
			m0023 = &migrations[i]
			break
		}
	}
	if m0023 == nil {
		t.Fatal("expected embedded migration 0023_system_logs_and_reports")
	}

	requiredUp := []string{
		"CREATE TABLE IF NOT EXISTS system_logs",
		"idx_system_logs_created",
		"idx_system_logs_level_created",
		"idx_system_logs_category_created",
		"idx_system_logs_request_id",
		"ALTER TABLE system_reports",
		"period_type",
		"period_key",
		"idx_system_reports_period_key_unique",
		"CREATE TABLE IF NOT EXISTS report_schedule_settings",
		"INSERT INTO report_schedule_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING",
	}
	for _, needle := range requiredUp {
		if !strings.Contains(m0023.UpSQL, needle) {
			t.Errorf("0023_system_logs_and_reports.up.sql missing %q", needle)
		}
	}

	requiredDown := []string{
		"DROP TABLE IF EXISTS report_schedule_settings",
		"DROP INDEX IF EXISTS idx_system_reports_period_key_unique",
		"DROP COLUMN IF EXISTS period_key",
		"DROP TABLE IF EXISTS system_logs",
	}
	for _, needle := range requiredDown {
		if !strings.Contains(m0023.DownSQL, needle) {
			t.Errorf("0023_system_logs_and_reports.down.sql missing %q", needle)
		}
	}

	for _, spec := range BusinessTables {
		if spec.Name == "system_logs" || spec.Name == "report_schedule_settings" {
			t.Fatalf("%s must NOT be in BusinessTables", spec.Name)
		}
	}
	foundLogs := false
	foundSched := false
	for _, spec := range ApplicationTables {
		if spec.Name == "system_logs" {
			foundLogs = true
		}
		if spec.Name == "report_schedule_settings" {
			foundSched = true
		}
	}
	if !foundLogs || !foundSched {
		t.Fatalf("ApplicationTables missing system_logs=%v report_schedule_settings=%v", foundLogs, foundSched)
	}
}
