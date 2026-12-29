package db

import (
	"strings"
	"testing"
	"testing/fstest"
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
