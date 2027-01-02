package db

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
)

var createTableRe = regexp.MustCompile(`(?im)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:public\.)?"?([a-z_][a-z0-9_]*)"?`)

// operationalTables are created by migrations but intentionally excluded from BusinessTables:
// they hold operational history, telemetry, or instance-level settings that must survive
// a business snapshot restore / standby sync. Each one must still be listed in ApplicationTables.
var operationalTables = map[string]bool{
	"node_metrics":             true,
	"node_monitor_results":     true,
	"backup_records":           true,
	"system_reports":           true,
	"system_logs":              true,
	"report_schedule_settings": true,
	"agent_ota_settings":       true,
	"storage_settings":         true,
	"ai_settings":              true,
	"automation_logs":          true,
}

// TestEveryMigrationTableIsRegistered guards against forgetting to register a new table in
// BusinessTables. An unregistered child of workspaces is silently wiped by the cascading
// DELETE FROM workspaces during RestoreArchive and SyncStandby.
func TestEveryMigrationTableIsRegistered(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("migrations", "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migration files found: %v", err)
	}

	created := map[string]string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range createTableRe.FindAllStringSubmatch(string(raw), -1) {
			created[m[1]] = filepath.Base(f)
		}
	}
	if len(created) == 0 {
		t.Fatal("no CREATE TABLE statements parsed from migrations")
	}

	business := map[string]bool{}
	for _, spec := range BusinessTables {
		if business[spec.Name] {
			t.Errorf("table %q is registered twice in BusinessTables", spec.Name)
		}
		business[spec.Name] = true
	}
	application := map[string]bool{}
	for _, spec := range ApplicationTables {
		application[spec.Name] = true
	}

	var missing []string
	for name, file := range created {
		switch {
		case business[name]:
			if operationalTables[name] {
				t.Errorf("table %q is in both BusinessTables and the operational exempt set", name)
			}
		case operationalTables[name]:
			if !application[name] {
				t.Errorf("operational table %q (%s) must be listed in ApplicationTables", name, file)
			}
		default:
			missing = append(missing, name+" ("+file+")")
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("migration table not registered in db.BusinessTables (or operational exempt set): %s", m)
	}

	for name := range business {
		if _, ok := created[name]; !ok {
			t.Errorf("BusinessTables entry %q has no CREATE TABLE in migrations", name)
		}
	}
}

// TestBusinessTablesSlicerAfterWorkspaces pins the FK ordering for the slicer tables.
func TestBusinessTablesSlicerAfterWorkspaces(t *testing.T) {
	idx := map[string]int{}
	for i, spec := range BusinessTables {
		idx[spec.Name] = i
	}
	for _, name := range []string{"slicer_presets", "slicer_workers"} {
		i, ok := idx[name]
		if !ok {
			t.Fatalf("%s missing from BusinessTables", name)
		}
		if i < idx["workspaces"] || i < idx["users"] {
			t.Fatalf("%s must come after users and workspaces", name)
		}
	}
}
