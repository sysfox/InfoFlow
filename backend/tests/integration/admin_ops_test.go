//go:build integration

package integration_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/jackc/pgx/v5"
)

func TestAdminOpsHealthMigrationsBackupsMetricsAndReports(t *testing.T) {
	env := newTestEnv(t)
	anon := env.newClient()

	// 1. /healthz and /readyz with live Postgres + Redis.
	var health map[string]any
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/healthz", nil, &health)
	if health["status"] != "ok" {
		t.Fatalf("healthz = %+v", health)
	}

	var ready map[string]any
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/readyz", nil, &ready)
	if ready["status"] != "ok" || ready["postgres"] != true || ready["redis"] != true || ready["redis_mode"] != "healthy" {
		t.Fatalf("unexpected readyz payload: %+v", ready)
	}

	// 2. /api/v1/system/status transitions from initialized=false to initialized=true.
	var sysBefore map[string]any
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/system/status", nil, &sysBefore)
	if sysBefore["initialized"] != false || sysBefore["degraded"] != false {
		t.Fatalf("system/status before setup = %+v", sysBefore)
	}

	owner := env.setupOwner(t, "admin@ops.test", "Ops Admin", "StrongPass!123", "Ops HQ")

	var sysAfter map[string]any
	anon.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/system/status", nil, &sysAfter)
	if sysAfter["initialized"] != true {
		t.Fatalf("system/status after setup = %+v", sysAfter)
	}

	// 3. /api/v1/admin/overview returns full cluster, migration, backup, and entity snapshot.
	var overview struct {
		Database   db.ClusterStatus          `json:"database"`
		Migrations *db.MigrationStatusReport `json:"migrations"`
		Entities   telemetry.EntityCounts    `json:"entities"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/overview", nil, &overview)
	if overview.Database.State != db.StatePrimaryActive {
		t.Fatalf("overview db state = %q, want primary_active", overview.Database.State)
	}
	if overview.Migrations == nil || len(overview.Migrations.Applied) == 0 || len(overview.Migrations.Pending) != 0 {
		t.Fatalf("unexpected overview migrations: %+v", overview.Migrations)
	}
	if overview.Entities.Users != 1 || overview.Entities.Workspaces != 1 || overview.Entities.Projects != 1 {
		t.Fatalf("unexpected overview entities: %+v", overview.Entities)
	}

	// 4. /api/v1/admin/migrations is strictly read-only (no writes to schema_migrations or history).
	var histBefore int64
	if err := env.pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM schema_migration_history").Scan(&histBefore); err != nil {
		t.Fatalf("count migration history before: %v", err)
	}
	var migReport db.MigrationStatusReport
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/migrations", nil, &migReport)
	if migReport.Dirty || len(migReport.Pending) != 0 || len(migReport.ChecksumMismatches) != 0 || len(migReport.Applied) < 6 {
		t.Fatalf("unexpected migration status report: %+v", migReport)
	}
	var histAfter int64
	if err := env.pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM schema_migration_history").Scan(&histAfter); err != nil {
		t.Fatalf("count migration history after: %v", err)
	}
	if histAfter != histBefore {
		t.Fatalf("GET /admin/migrations mutated schema_migration_history: before=%d after=%d", histBefore, histAfter)
	}
	// Also confirm Postgres read-only transaction can query migration tables cleanly without write locks.
	roTx, err := env.pool.BeginTx(context.Background(), pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("BeginTx ReadOnly: %v", err)
	}
	var roApplied int64
	if err := roTx.QueryRow(context.Background(), "SELECT COUNT(*) FROM schema_migrations").Scan(&roApplied); err != nil {
		_ = roTx.Rollback(context.Background())
		t.Fatalf("read-only schema_migrations query: %v", err)
	}
	_ = roTx.Rollback(context.Background())
	if int(roApplied) != len(migReport.Applied) {
		t.Fatalf("schema_migrations count = %d, report applied = %d", roApplied, len(migReport.Applied))
	}

	// 5. /api/v1/admin/backups: upload an attachment, create backup, list, verify, download, reject path traversal, delete.
	upStatus, _ := owner.Client.doMultipart(
		t, http.MethodPost, "/api/v1/workspaces/"+owner.WorkspaceID.String()+"/attachments",
		map[string]string{"project_id": owner.DefaultProjectID.String()},
		"file", "backup-asset.txt", "text/plain", []byte("backup-included-content"),
	)
	if upStatus != http.StatusCreated {
		t.Fatalf("upload attachment for backup status = %d, want 201", upStatus)
	}

	var bRec backup.Record
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/admin/backups", map[string]any{
		"note": "integration test snapshot",
	}, &bRec)
	if bRec.Status != backup.StatusCompleted || bRec.SizeBytes <= 0 || bRec.ChecksumSHA256 == "" || bRec.UploadCount != 1 {
		t.Fatalf("unexpected backup record: %+v", bRec)
	}

	var bList []backup.Record
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/backups", nil, &bList)
	if len(bList) != 1 || !bList[0].OnDisk || bList[0].ID != bRec.ID {
		t.Fatalf("unexpected backup list: %+v", bList)
	}

	var verifyRes backup.VerifyResult
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, "/api/v1/admin/backups/"+bRec.ID.String()+"/verify", nil, &verifyRes)
	if !verifyRes.Valid || verifyRes.TablesChecked == 0 || verifyRes.UploadsChecked != 1 {
		t.Fatalf("backup verification failed: %+v", verifyRes)
	}

	dlResp, dlBytes := owner.Client.do(t, http.MethodGet, "/api/v1/admin/backups/"+bRec.ID.String()+"/download", nil, nil)
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("backup download status = %d, want 200", dlResp.StatusCode)
	}
	if ct := dlResp.Header.Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("backup download Content-Type = %q, want application/gzip", ct)
	}
	if int64(len(dlBytes)) != bRec.SizeBytes {
		t.Fatalf("downloaded archive bytes = %d, want %d", len(dlBytes), bRec.SizeBytes)
	}

	// Path traversal rejection on download, verify, and delete.
	owner.Client.expectError(t, http.StatusNotFound, "NOT_FOUND", http.MethodGet, "/api/v1/admin/backups/..%2F..%2Fetc%2Fpasswd/download", nil)
	owner.Client.expectError(t, http.StatusBadRequest, "INVALID_BACKUP", http.MethodPost, "/api/v1/admin/backups/..%2Fevil.tar.gz/verify", nil)
	owner.Client.expectError(t, http.StatusBadRequest, "DELETE_FAILED", http.MethodDelete, "/api/v1/admin/backups/..%2Fevil.tar.gz", nil)

	// Delete backup removes archive from disk and database.
	archivePath := filepath.Join(env.backupDir, bRec.Filename)
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, "/api/v1/admin/backups/"+bRec.ID.String(), nil, nil)
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("expected backup archive %s to be deleted, stat err=%v", archivePath, err)
	}

	// 6. /api/v1/admin/metrics/live
	var live telemetry.SystemReport
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/metrics/live", nil, &live)
	if live.HTTP.TotalRequests == 0 || live.Runtime.Goroutines == 0 || live.Redis.Mode != "healthy" {
		t.Fatalf("unexpected live metrics: %+v", live)
	}

	// 7. /api/v1/admin/reports: generate, list, get JSON, get Markdown.
	var generated telemetry.StoredReport
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/admin/reports/generate", nil, &generated)
	if generated.ID == uuid.Nil || generated.TriggerType != telemetry.ReportTriggerManual || !strings.Contains(generated.SummaryMarkdown, "# InfoFlow Operational Report") {
		t.Fatalf("unexpected generated report: %+v", generated)
	}

	var reports []telemetry.StoredReport
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/reports", nil, &reports)
	if len(reports) != 1 || reports[0].ID != generated.ID {
		t.Fatalf("unexpected reports list: %+v", reports)
	}

	var fetched telemetry.StoredReport
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, "/api/v1/admin/reports/"+generated.ID.String(), nil, &fetched)
	if fetched.ID != generated.ID {
		t.Fatalf("fetched report ID = %s, want %s", fetched.ID, generated.ID)
	}

	mdResp, mdBytes := owner.Client.do(t, http.MethodGet, "/api/v1/admin/reports/"+generated.ID.String()+"?format=markdown", nil, nil)
	if mdResp.StatusCode != http.StatusOK {
		t.Fatalf("markdown report status = %d, want 200", mdResp.StatusCode)
	}
	if ct := mdResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("markdown report Content-Type = %q", ct)
	}
	if !strings.Contains(string(mdBytes), "# InfoFlow Operational Report") {
		t.Fatalf("markdown report missing heading: %q", string(mdBytes))
	}
}
