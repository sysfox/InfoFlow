package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const migrationAdvisoryLockID int64 = 7364920184752

// Migration represents a paired up/down SQL migration embedded in the binary.
type Migration struct {
	Version      string
	Description  string
	UpSQL        string
	DownSQL      string
	UpChecksum   string
	DownChecksum string
}

// AppliedMigration captures the persisted state of an applied migration.
type AppliedMigration struct {
	Version     string    `json:"version"`
	Description string    `json:"description"`
	Checksum    string    `json:"checksum"`
	ExecutionMS int64     `json:"execution_ms"`
	Dirty       bool      `json:"dirty"`
	AppliedAt   time.Time `json:"applied_at"`
}

// MigrationHistoryEntry records an individual up/down execution event.
type MigrationHistoryEntry struct {
	ID           int64     `json:"id"`
	Version      string    `json:"version"`
	Direction    string    `json:"direction"`
	Status       string    `json:"status"`
	Checksum     string    `json:"checksum"`
	ExecutionMS  int64     `json:"execution_ms"`
	ErrorMessage string    `json:"error_message,omitempty"`
	ExecutedAt   time.Time `json:"executed_at"`
}

// MigrationResult reports the outcome of applying or rolling back one migration.
type MigrationResult struct {
	Version     string `json:"version"`
	Direction   string `json:"direction"`
	ExecutionMS int64  `json:"execution_ms"`
	Checksum    string `json:"checksum"`
}

// MigrationPlanItem describes a planned step during dry-run or execution.
type MigrationPlanItem struct {
	Version     string `json:"version"`
	Description string `json:"description"`
	Direction   string `json:"direction"`
	Checksum    string `json:"checksum"`
}

// ChecksumMismatch reports a difference between stored and embedded migration SQL.
type ChecksumMismatch struct {
	Version          string `json:"version"`
	AppliedChecksum  string `json:"applied_checksum"`
	EmbeddedChecksum string `json:"embedded_checksum"`
}

// MigrationStatusReport summarizes the current database migration state.
type MigrationStatusReport struct {
	CurrentVersion     string                  `json:"current_version"`
	Dirty              bool                    `json:"dirty"`
	Applied            []AppliedMigration      `json:"applied"`
	Pending            []MigrationPlanItem     `json:"pending"`
	ChecksumMismatches []ChecksumMismatch      `json:"checksum_mismatches"`
	History            []MigrationHistoryEntry `json:"history"`
}

// NormalizeMigrationVersion strips legacy ".sql" (and ".up.sql"/".down.sql") suffixes.
func NormalizeMigrationVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimSuffix(v, ".up.sql")
	v = strings.TrimSuffix(v, ".down.sql")
	v = strings.TrimSuffix(v, ".sql")
	return v
}

func descriptionFromVersion(version string) string {
	if idx := strings.IndexByte(version, '_'); idx >= 0 && idx+1 < len(version) {
		return strings.ReplaceAll(version[idx+1:], "_", " ")
	}
	return version
}

func checksumSQL(sql string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(sql, "\r\n", "\n")))
	return hex.EncodeToString(sum[:])
}

// LoadMigrations parses and validates all paired embedded *.up.sql / *.down.sql files.
func LoadMigrations() ([]Migration, error) {
	return loadMigrationsFromFS(migrationsFS, "migrations")
}

func loadMigrationsFromFS(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations directory: %w", err)
	}

	byVersion := make(map[string]*Migration)
	hasUp := make(map[string]bool)
	hasDown := make(map[string]bool)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}

		var version string
		var isUp bool
		switch {
		case strings.HasSuffix(name, ".up.sql"):
			version = strings.TrimSuffix(name, ".up.sql")
			isUp = true
		case strings.HasSuffix(name, ".down.sql"):
			version = strings.TrimSuffix(name, ".down.sql")
			isUp = false
		default:
			return nil, fmt.Errorf("migration file %q must end with .up.sql or .down.sql", name)
		}

		if version == "" {
			return nil, fmt.Errorf("migration file %q has empty version", name)
		}

		raw, err := fs.ReadFile(fsys, dir+"/"+name)
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		content := string(raw)

		m, ok := byVersion[version]
		if !ok {
			m = &Migration{
				Version:     version,
				Description: descriptionFromVersion(version),
			}
			byVersion[version] = m
		}

		if isUp {
			if hasUp[version] {
				return nil, fmt.Errorf("duplicate up migration for version %s", version)
			}
			hasUp[version] = true
			m.UpSQL = content
			m.UpChecksum = checksumSQL(content)
		} else {
			if hasDown[version] {
				return nil, fmt.Errorf("duplicate down migration for version %s", version)
			}
			hasDown[version] = true
			m.DownSQL = content
			m.DownChecksum = checksumSQL(content)
		}
	}

	versions := make([]string, 0, len(byVersion))
	for v := range byVersion {
		if !hasUp[v] {
			return nil, fmt.Errorf("migration %s is missing paired .up.sql file", v)
		}
		if !hasDown[v] {
			return nil, fmt.Errorf("migration %s is missing paired .down.sql file", v)
		}
		versions = append(versions, v)
	}
	sort.Strings(versions)

	out := make([]Migration, 0, len(versions))
	for _, v := range versions {
		out = append(out, *byVersion[v])
	}
	return out, nil
}

// VerifyChecksums returns an error if any applied migration is dirty or its stored checksum
// disagrees with the embedded up migration. Empty stored checksums are allowed for legacy rows.
func VerifyChecksums(applied []AppliedMigration, available []Migration) error {
	mismatches, dirty := detectChecksumsAndDirty(applied, available)
	if dirty {
		return errors.New("database has dirty migration state; inspect schema_migrations before proceeding")
	}
	if len(mismatches) > 0 {
		first := mismatches[0]
		return fmt.Errorf("migration checksum mismatch for %s (applied=%s, embedded=%s)",
			first.Version, first.AppliedChecksum, first.EmbeddedChecksum)
	}
	return nil
}

func detectChecksumsAndDirty(applied []AppliedMigration, available []Migration) ([]ChecksumMismatch, bool) {
	byVersion := make(map[string]Migration, len(available))
	for _, m := range available {
		byVersion[m.Version] = m
	}

	var mismatches []ChecksumMismatch
	dirty := false
	for _, a := range applied {
		if a.Dirty {
			dirty = true
		}
		if a.Checksum == "" {
			continue
		}
		if m, ok := byVersion[a.Version]; ok && a.Checksum != m.UpChecksum {
			mismatches = append(mismatches, ChecksumMismatch{
				Version:          a.Version,
				AppliedChecksum:  a.Checksum,
				EmbeddedChecksum: m.UpChecksum,
			})
		}
	}
	return mismatches, dirty
}

func planUp(applied []AppliedMigration, available []Migration) []Migration {
	appliedSet := make(map[string]struct{}, len(applied))
	for _, a := range applied {
		appliedSet[a.Version] = struct{}{}
	}
	var pending []Migration
	for _, m := range available {
		if _, ok := appliedSet[m.Version]; !ok {
			pending = append(pending, m)
		}
	}
	return pending
}

func planDown(applied []AppliedMigration, available []Migration, steps int) ([]Migration, error) {
	if steps <= 0 {
		steps = 1
	}
	byVersion := make(map[string]Migration, len(available))
	for _, m := range available {
		byVersion[m.Version] = m
	}

	sorted := make([]AppliedMigration, len(applied))
	copy(sorted, applied)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Version > sorted[j].Version
	})

	if steps > len(sorted) {
		steps = len(sorted)
	}

	out := make([]Migration, 0, steps)
	for _, a := range sorted[:steps] {
		m, ok := byVersion[a.Version]
		if !ok {
			return nil, fmt.Errorf("cannot roll back unknown migration %s (no embedded .down.sql)", a.Version)
		}
		out = append(out, m)
	}
	return out, nil
}

func planTo(applied []AppliedMigration, available []Migration, targetVersion string) (direction string, plan []Migration, err error) {
	target := NormalizeMigrationVersion(targetVersion)
	if target == "" {
		return "", nil, errors.New("target version is required")
	}

	byVersion := make(map[string]Migration, len(available))
	for _, m := range available {
		byVersion[m.Version] = m
	}

	if target != "0" {
		if _, ok := byVersion[target]; !ok {
			return "", nil, fmt.Errorf("unknown target migration version %q", target)
		}
	}

	appliedSet := make(map[string]struct{}, len(applied))
	var sortedApplied []AppliedMigration
	for _, a := range applied {
		appliedSet[a.Version] = struct{}{}
		sortedApplied = append(sortedApplied, a)
	}
	sort.Slice(sortedApplied, func(i, j int) bool {
		return sortedApplied[i].Version > sortedApplied[j].Version
	})

	if target == "0" {
		out := make([]Migration, 0, len(sortedApplied))
		for _, a := range sortedApplied {
			m, ok := byVersion[a.Version]
			if !ok {
				return "", nil, fmt.Errorf("cannot roll back unknown migration %s", a.Version)
			}
			out = append(out, m)
		}
		return "down", out, nil
	}

	// Determine whether we need to roll down or migrate up.
	var toDown []Migration
	for _, a := range sortedApplied {
		if a.Version > target {
			m, ok := byVersion[a.Version]
			if !ok {
				return "", nil, fmt.Errorf("cannot roll back unknown migration %s", a.Version)
			}
			toDown = append(toDown, m)
		}
	}
	if len(toDown) > 0 {
		return "down", toDown, nil
	}

	var toUp []Migration
	for _, m := range available {
		if m.Version <= target {
			if _, ok := appliedSet[m.Version]; !ok {
				toUp = append(toUp, m)
			}
		}
	}
	return "up", toUp, nil
}

func withMigrationLock(ctx context.Context, pool *pgxpool.Pool, fn func(conn *pgxpool.Conn) error) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration conn: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationAdvisoryLockID); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", migrationAdvisoryLockID)
	}()

	return fn(conn)
}

func ensureMigrationTables(ctx context.Context, conn *pgxpool.Conn, available []Migration) error {
	_, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version      TEXT PRIMARY KEY,
			description  TEXT NOT NULL DEFAULT '',
			checksum     TEXT NOT NULL DEFAULT '',
			execution_ms BIGINT NOT NULL DEFAULT 0,
			dirty        BOOLEAN NOT NULL DEFAULT FALSE,
			applied_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`)
	if err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}

	// Upgrade pre-existing v1 schema_migrations tables transparently.
	alters := []string{
		"ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS execution_ms BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS dirty BOOLEAN NOT NULL DEFAULT FALSE",
	}
	for _, stmt := range alters {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("upgrade schema_migrations: %w", err)
		}
	}

	_, err = conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migration_history (
			id            BIGSERIAL PRIMARY KEY,
			version       TEXT NOT NULL,
			direction     TEXT NOT NULL CHECK (direction IN ('up', 'down')),
			status        TEXT NOT NULL CHECK (status IN ('applied', 'failed')),
			checksum      TEXT NOT NULL DEFAULT '',
			execution_ms  BIGINT NOT NULL DEFAULT 0,
			error_message TEXT NOT NULL DEFAULT '',
			executed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`)
	if err != nil {
		return fmt.Errorf("ensure schema_migration_history: %w", err)
	}

	// Legacy version normalization: strip trailing .sql suffixes (e.g. 0001_init.sql -> 0001_init).
	if _, err := conn.Exec(ctx, `
		UPDATE schema_migrations
		SET version = regexp_replace(version, '\.sql$', '')
		WHERE version LIKE '%.sql'
		  AND NOT EXISTS (
			  SELECT 1 FROM schema_migrations s2
			  WHERE s2.version = regexp_replace(schema_migrations.version, '\.sql$', '')
		  )
	`); err != nil {
		return fmt.Errorf("normalize legacy migration versions: %w", err)
	}

	// Backfill empty checksums/descriptions for legacy rows matching embedded migrations.
	for _, m := range available {
		if _, err := conn.Exec(ctx, `
			UPDATE schema_migrations
			SET checksum = CASE WHEN checksum = '' THEN $2 ELSE checksum END,
			    description = CASE WHEN description = '' THEN $3 ELSE description END
			WHERE version = $1 AND (checksum = '' OR description = '')
		`, m.Version, m.UpChecksum, m.Description); err != nil {
			return fmt.Errorf("backfill legacy migration metadata for %s: %w", m.Version, err)
		}
	}

	return nil
}

func fetchAppliedMigrations(ctx context.Context, conn *pgxpool.Conn) ([]AppliedMigration, error) {
	rows, err := conn.Query(ctx, `
		SELECT version, description, checksum, execution_ms, dirty, applied_at
		FROM schema_migrations
		ORDER BY version ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query applied migrations: %w", err)
	}
	defer rows.Close()

	var applied []AppliedMigration
	for rows.Next() {
		var a AppliedMigration
		if err := rows.Scan(&a.Version, &a.Description, &a.Checksum, &a.ExecutionMS, &a.Dirty, &a.AppliedAt); err != nil {
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		applied = append(applied, a)
	}
	return applied, rows.Err()
}

func recordHistory(ctx context.Context, conn *pgxpool.Conn, version, direction, status, checksum string, execMS int64, errMsg string) {
	_, _ = conn.Exec(ctx, `
		INSERT INTO schema_migration_history (version, direction, status, checksum, execution_ms, error_message)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, version, direction, status, checksum, execMS, errMsg)
}

func applyUpOne(ctx context.Context, conn *pgxpool.Conn, m Migration) (MigrationResult, error) {
	start := time.Now()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return MigrationResult{}, fmt.Errorf("begin migration %s: %w", m.Version, err)
	}
	if _, err := tx.Exec(ctx, m.UpSQL); err != nil {
		_ = tx.Rollback(ctx)
		execMS := time.Since(start).Milliseconds()
		recordHistory(ctx, conn, m.Version, "up", "failed", m.UpChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("exec up migration %s: %w", m.Version, err)
	}
	execMS := time.Since(start).Milliseconds()
	if _, err := tx.Exec(ctx, `
		INSERT INTO schema_migrations (version, description, checksum, execution_ms, dirty)
		VALUES ($1, $2, $3, $4, FALSE)
	`, m.Version, m.Description, m.UpChecksum, execMS); err != nil {
		_ = tx.Rollback(ctx)
		recordHistory(ctx, conn, m.Version, "up", "failed", m.UpChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("record migration %s: %w", m.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		recordHistory(ctx, conn, m.Version, "up", "failed", m.UpChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("commit migration %s: %w", m.Version, err)
	}
	recordHistory(ctx, conn, m.Version, "up", "applied", m.UpChecksum, execMS, "")
	slog.Info("applied migration", "version", m.Version, "direction", "up", "execution_ms", execMS)
	return MigrationResult{
		Version:     m.Version,
		Direction:   "up",
		ExecutionMS: execMS,
		Checksum:    m.UpChecksum,
	}, nil
}

func applyDownOne(ctx context.Context, conn *pgxpool.Conn, m Migration) (MigrationResult, error) {
	start := time.Now()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return MigrationResult{}, fmt.Errorf("begin rollback %s: %w", m.Version, err)
	}
	if _, err := tx.Exec(ctx, m.DownSQL); err != nil {
		_ = tx.Rollback(ctx)
		execMS := time.Since(start).Milliseconds()
		recordHistory(ctx, conn, m.Version, "down", "failed", m.DownChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("exec down migration %s: %w", m.Version, err)
	}
	execMS := time.Since(start).Milliseconds()
	if _, err := tx.Exec(ctx, "DELETE FROM schema_migrations WHERE version = $1", m.Version); err != nil {
		_ = tx.Rollback(ctx)
		recordHistory(ctx, conn, m.Version, "down", "failed", m.DownChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("delete migration record %s: %w", m.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		recordHistory(ctx, conn, m.Version, "down", "failed", m.DownChecksum, execMS, err.Error())
		return MigrationResult{}, fmt.Errorf("commit rollback %s: %w", m.Version, err)
	}
	recordHistory(ctx, conn, m.Version, "down", "applied", m.DownChecksum, execMS, "")
	slog.Info("rolled back migration", "version", m.Version, "direction", "down", "execution_ms", execMS)
	return MigrationResult{
		Version:     m.Version,
		Direction:   "down",
		ExecutionMS: execMS,
		Checksum:    m.DownChecksum,
	}, nil
}

// MigrateUp applies all pending up migrations after verifying checksums and dirty flags.
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) ([]MigrationResult, error) {
	available, err := LoadMigrations()
	if err != nil {
		return nil, err
	}

	var results []MigrationResult
	err = withMigrationLock(ctx, pool, func(conn *pgxpool.Conn) error {
		if err := ensureMigrationTables(ctx, conn, available); err != nil {
			return err
		}
		applied, err := fetchAppliedMigrations(ctx, conn)
		if err != nil {
			return err
		}
		if err := VerifyChecksums(applied, available); err != nil {
			return err
		}
		pending := planUp(applied, available)
		for _, m := range pending {
			res, err := applyUpOne(ctx, conn, m)
			if err != nil {
				return err
			}
			results = append(results, res)
		}
		return nil
	})
	return results, err
}

// MigrateDown rolls back the most recent `steps` applied migrations (default 1).
func MigrateDown(ctx context.Context, pool *pgxpool.Pool, steps int) ([]MigrationResult, error) {
	if steps <= 0 {
		steps = 1
	}
	available, err := LoadMigrations()
	if err != nil {
		return nil, err
	}

	var results []MigrationResult
	err = withMigrationLock(ctx, pool, func(conn *pgxpool.Conn) error {
		if err := ensureMigrationTables(ctx, conn, available); err != nil {
			return err
		}
		applied, err := fetchAppliedMigrations(ctx, conn)
		if err != nil {
			return err
		}
		if err := VerifyChecksums(applied, available); err != nil {
			return err
		}
		plan, err := planDown(applied, available, steps)
		if err != nil {
			return err
		}
		for _, m := range plan {
			res, err := applyDownOne(ctx, conn, m)
			if err != nil {
				return err
			}
			results = append(results, res)
		}
		return nil
	})
	return results, err
}

// MigrateTo upgrades or rolls back the schema to reach targetVersion ("0" rolls back all).
func MigrateTo(ctx context.Context, pool *pgxpool.Pool, targetVersion string) ([]MigrationResult, error) {
	available, err := LoadMigrations()
	if err != nil {
		return nil, err
	}

	var results []MigrationResult
	err = withMigrationLock(ctx, pool, func(conn *pgxpool.Conn) error {
		if err := ensureMigrationTables(ctx, conn, available); err != nil {
			return err
		}
		applied, err := fetchAppliedMigrations(ctx, conn)
		if err != nil {
			return err
		}
		if err := VerifyChecksums(applied, available); err != nil {
			return err
		}
		direction, plan, err := planTo(applied, available, targetVersion)
		if err != nil {
			return err
		}
		for _, m := range plan {
			var res MigrationResult
			if direction == "up" {
				res, err = applyUpOne(ctx, conn, m)
			} else {
				res, err = applyDownOne(ctx, conn, m)
			}
			if err != nil {
				return err
			}
			results = append(results, res)
		}
		return nil
	})
	return results, err
}

// fetchAppliedMigrationsReadOnly inspects schema_migrations using strictly read-only queries
// (no CREATE/ALTER/UPDATE/advisory locks), supporting uninitialized DBs, legacy v1 schemas, and
// read-only streaming replicas.
func fetchAppliedMigrationsReadOnly(ctx context.Context, q Querier) ([]AppliedMigration, error) {
	exists, err := TableExists(ctx, q, "schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("check schema_migrations existence: %w", err)
	}
	if !exists {
		return nil, nil
	}

	cols, err := TableColumns(ctx, q, "schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("inspect schema_migrations columns: %w", err)
	}
	hasCol := make(map[string]bool, len(cols))
	for _, c := range cols {
		hasCol[c] = true
	}

	fullSchema := hasCol["description"] && hasCol["checksum"] && hasCol["execution_ms"] && hasCol["dirty"]
	if !fullSchema {
		rows, err := q.Query(ctx, `
			SELECT version, applied_at
			FROM schema_migrations
			ORDER BY version ASC
		`)
		if err != nil {
			return nil, fmt.Errorf("query legacy applied migrations: %w", err)
		}
		defer rows.Close()

		var applied []AppliedMigration
		for rows.Next() {
			var a AppliedMigration
			if err := rows.Scan(&a.Version, &a.AppliedAt); err != nil {
				return nil, fmt.Errorf("scan legacy applied migration: %w", err)
			}
			a.Version = NormalizeMigrationVersion(a.Version)
			applied = append(applied, a)
		}
		return applied, rows.Err()
	}

	rows, err := q.Query(ctx, `
		SELECT version, description, checksum, execution_ms, dirty, applied_at
		FROM schema_migrations
		ORDER BY version ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query applied migrations: %w", err)
	}
	defer rows.Close()

	var applied []AppliedMigration
	for rows.Next() {
		var a AppliedMigration
		if err := rows.Scan(&a.Version, &a.Description, &a.Checksum, &a.ExecutionMS, &a.Dirty, &a.AppliedAt); err != nil {
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		a.Version = NormalizeMigrationVersion(a.Version)
		applied = append(applied, a)
	}
	return applied, rows.Err()
}

// GetMigrationStatus returns applied, pending, dirty, checksum mismatch, and recent history data
// using strictly read-only queries so it works safely in read-only replica survival mode.
func GetMigrationStatus(ctx context.Context, pool *pgxpool.Pool) (*MigrationStatusReport, error) {
	if pool == nil {
		return nil, errors.New("database pool is nil")
	}
	return getMigrationStatusReadOnly(ctx, pool)
}

func getMigrationStatusReadOnly(ctx context.Context, q Querier) (*MigrationStatusReport, error) {
	available, err := LoadMigrations()
	if err != nil {
		return nil, err
	}

	report := &MigrationStatusReport{
		Applied:            []AppliedMigration{},
		Pending:            []MigrationPlanItem{},
		ChecksumMismatches: []ChecksumMismatch{},
		History:            []MigrationHistoryEntry{},
	}

	applied, err := fetchAppliedMigrationsReadOnly(ctx, q)
	if err != nil {
		return nil, err
	}
	if applied != nil {
		report.Applied = applied
	}
	if len(applied) > 0 {
		report.CurrentVersion = applied[len(applied)-1].Version
	}
	mismatches, dirty := detectChecksumsAndDirty(applied, available)
	report.Dirty = dirty
	if mismatches != nil {
		report.ChecksumMismatches = mismatches
	}
	for _, m := range planUp(applied, available) {
		report.Pending = append(report.Pending, MigrationPlanItem{
			Version:     m.Version,
			Description: m.Description,
			Direction:   "up",
			Checksum:    m.UpChecksum,
		})
	}

	histExists, err := TableExists(ctx, q, "schema_migration_history")
	if err != nil {
		return nil, fmt.Errorf("check schema_migration_history existence: %w", err)
	}
	if histExists {
		rows, err := q.Query(ctx, `
			SELECT id, version, direction, status, checksum, execution_ms, error_message, executed_at
			FROM schema_migration_history
			ORDER BY executed_at DESC, id DESC
			LIMIT 50
		`)
		if err != nil {
			return nil, fmt.Errorf("query migration history: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var h MigrationHistoryEntry
			if err := rows.Scan(&h.ID, &h.Version, &h.Direction, &h.Status, &h.Checksum, &h.ExecutionMS, &h.ErrorMessage, &h.ExecutedAt); err != nil {
				return nil, fmt.Errorf("scan migration history: %w", err)
			}
			report.History = append(report.History, h)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	return report, nil
}

// DryRun computes the planned migrations for up or down strictly read-only without modifying the database.
func DryRun(ctx context.Context, pool *pgxpool.Pool, direction string, steps int) ([]MigrationPlanItem, error) {
	if pool == nil {
		return nil, errors.New("database pool is nil")
	}
	return dryRunReadOnly(ctx, pool, direction, steps)
}

func dryRunReadOnly(ctx context.Context, q Querier, direction string, steps int) ([]MigrationPlanItem, error) {
	available, err := LoadMigrations()
	if err != nil {
		return nil, err
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	if dir == "" {
		dir = "up"
	}
	if dir != "up" && dir != "down" {
		return nil, fmt.Errorf("invalid dry-run direction %q (must be up or down)", direction)
	}

	applied, err := fetchAppliedMigrationsReadOnly(ctx, q)
	if err != nil {
		return nil, err
	}

	items := []MigrationPlanItem{}
	if dir == "up" {
		for _, m := range planUp(applied, available) {
			items = append(items, MigrationPlanItem{
				Version:     m.Version,
				Description: m.Description,
				Direction:   "up",
				Checksum:    m.UpChecksum,
			})
		}
		return items, nil
	}
	plan, err := planDown(applied, available, steps)
	if err != nil {
		return nil, err
	}
	for _, m := range plan {
		items = append(items, MigrationPlanItem{
			Version:     m.Version,
			Description: m.Description,
			Direction:   "down",
			Checksum:    m.DownChecksum,
		})
	}
	return items, nil
}
