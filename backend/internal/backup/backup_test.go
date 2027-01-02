package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/infoflow/infoflow/backend/internal/storage"
)

func createTestArchive(t *testing.T, archivePath string, tamper bool) {
	t.Helper()
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gzw := gzip.NewWriter(f)
	defer gzw.Close()
	tw := tar.NewWriter(gzw)
	defer tw.Close()

	now := time.Now().UTC()
	tableData := []byte(`{"id":"1","name":"alice"}` + "\n")
	uploadData := []byte("hello attachment")

	manifest := Manifest{
		FormatVersion:  archiveFormatVersion,
		BackupID:       "test-1",
		CreatedAt:      now,
		TriggerType:    TriggerManual,
		SchemaVersion:  "0003_backup_records",
		DBNode:         "primary",
		IncludeUploads: true,
		Tables: []ManifestEntry{
			{Name: "users", Path: "database/users.jsonl", Size: int64(len(tableData)), Rows: 1, SHA256: sha256Hex(tableData)},
		},
		Uploads: []ManifestEntry{
			{Name: "doc.txt", Path: "uploads/doc.txt", Size: int64(len(uploadData)), SHA256: sha256Hex(uploadData)},
		},
	}

	writtenTable := tableData
	if tamper {
		writtenTable = []byte(`{"id":"1","name":"mallory"}` + "\n")
	}
	if err := writeTarBytes(tw, "database/users.jsonl", writtenTable, now); err != nil {
		t.Fatal(err)
	}
	if err := writeTarBytes(tw, "uploads/doc.txt", uploadData, now); err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(manifest)
	if err := writeTarBytes(tw, "manifest.json", mb, now); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyArchiveValidAndTampered(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.tar.gz")
	createTestArchive(t, good, false)

	res, err := VerifyArchive(good)
	if err != nil {
		t.Fatalf("VerifyArchive(good) error: %v", err)
	}
	if !res.Valid || res.TablesChecked != 1 || res.UploadsChecked != 1 || len(res.ArchiveSHA256) != 64 {
		t.Fatalf("unexpected valid verify result: %+v", res)
	}

	bad := filepath.Join(dir, "bad.tar.gz")
	createTestArchive(t, bad, true)
	resBad, err := VerifyArchive(bad)
	if err != nil {
		t.Fatalf("VerifyArchive(bad) error: %v", err)
	}
	if resBad.Valid || len(resBad.Errors) == 0 {
		t.Fatalf("expected tampered archive to fail verification: %+v", resBad)
	}
}

func TestPruneRetentionPolicy(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(nil, Options{
		BackupDir:      dir,
		RetentionCount: 2,
		RetentionDays:  7,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	svc.nowFn = func() time.Time { return now }

	// Create 4 archives with descending timestamps.
	names := []struct {
		name string
		age  time.Duration
	}{
		{"a-newest.tar.gz", 10 * 24 * time.Hour}, // even if older than RetentionDays, index 0 MUST survive
		{"b-second.tar.gz", 11 * 24 * time.Hour},
		{"c-third.tar.gz", 12 * 24 * time.Hour},
		{"d-fourth.tar.gz", 13 * 24 * time.Hour},
	}
	for _, n := range names {
		p := filepath.Join(dir, n.name)
		if err := os.WriteFile(p, []byte("x"), 0o640); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-n.age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	deleted, err := svc.Prune()
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(deleted) != 3 {
		t.Fatalf("expected 3 deleted files (keeping newest), got %v", deleted)
	}
	if _, err := os.Stat(filepath.Join(dir, "a-newest.tar.gz")); err != nil {
		t.Fatalf("newest backup must never be deleted: %v", err)
	}
}

func TestResolveBackupPathRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	// Create a valid archive, a .tmp file, and a subdirectory named like a .tar.gz.
	goodFile := filepath.Join(dir, "valid-backup.tar.gz")
	if err := os.WriteFile(goodFile, []byte("ok"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "partial.tar.gz.tmp"), []byte("tmp"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "fake.tar.gz"), 0o750); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(nil, Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	for _, bad := range []string{"../secret.tar.gz", ".", "..", "partial.tar.gz.tmp", "notes.txt", "sub/a.tar.gz", `sub\a.tar.gz`} {
		if _, _, err := svc.ResolveBackupPath(ctx, bad); err == nil {
			t.Fatalf("expected ResolveBackupPath(%q) to fail", bad)
		}
	}

	// Directory named *.tar.gz must also be rejected as non-regular file.
	if _, _, err := svc.ResolveBackupPath(ctx, "fake.tar.gz"); err == nil {
		t.Fatal("expected ResolveBackupPath to reject directory ending in .tar.gz")
	}

	// DeleteBackup(".") must never remove BackupDir.
	if err := svc.DeleteBackup(ctx, "."); err == nil {
		t.Fatal("expected DeleteBackup('.') to be rejected")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("BackupDir should still exist after DeleteBackup('.'): %v", err)
	}

	// Valid regular .tar.gz archive resolves cleanly.
	resolved, _, err := svc.ResolveBackupPath(ctx, "valid-backup.tar.gz")
	if err != nil {
		t.Fatalf("expected valid-backup.tar.gz to resolve, got: %v", err)
	}
	if resolved != goodFile {
		t.Fatalf("resolved = %q, want %q", resolved, goodFile)
	}
}

func TestVerifyArchiveRejectsBackslashTraversal(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "backslash.tar.gz")

	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	now := time.Now().UTC()
	payload := []byte("evil")
	if err := writeTarBytes(tw, `uploads\..\..\evil.txt`, payload, now); err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{
		FormatVersion: archiveFormatVersion,
		BackupID:      "bs-1",
		CreatedAt:     now,
		Uploads: []ManifestEntry{
			{Name: `..\..\evil.txt`, Path: `uploads\..\..\evil.txt`, Size: int64(len(payload)), SHA256: sha256Hex(payload)},
		},
	}
	mb, _ := json.Marshal(manifest)
	if err := writeTarBytes(tw, "manifest.json", mb, now); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := VerifyArchive(archivePath)
	if err != nil {
		t.Fatalf("VerifyArchive unexpected error: %v", err)
	}
	if res.Valid {
		t.Fatalf("expected VerifyArchive to reject backslash archive path, got Valid=true: %+v", res)
	}
	foundUnsafe := false
	for _, e := range res.Errors {
		if strings.Contains(e, "unsafe archive path") {
			foundUnsafe = true
			break
		}
	}
	if !foundUnsafe {
		t.Fatalf("expected unsafe archive path error, got: %v", res.Errors)
	}
}

func TestNextDelayJitter(t *testing.T) {
	base := 10 * time.Second
	if got := NextDelay(base, 0); got != base {
		t.Fatalf("expected exact base delay when jitter=0, got %v", got)
	}
	jitter := 5 * time.Second
	for i := 0; i < 20; i++ {
		got := NextDelay(base, jitter)
		if got < base || got > base+jitter {
			t.Fatalf("delay %v out of [%v, %v]", got, base, base+jitter)
		}
	}
}

func TestExternalObjectCounterInSummary(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(nil, Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	sumEmpty := svc.Summary()
	if sumEmpty.ExternalS3Count != 0 || sumEmpty.ExternalS3Notice != "" {
		t.Fatalf("expected zero external count without counter, got %+v", sumEmpty)
	}

	svc.WithExternalObjectCounter(func(_ context.Context) int64 { return 42 })
	sum := svc.Summary()
	if sum.ExternalS3Count != 42 || !strings.Contains(sum.ExternalS3Notice, "42") {
		t.Fatalf("expected ExternalS3Count=42 with notice, got %+v", sum)
	}
}

type stubBackupStorage struct {
	storage.Service
	providers []storage.UsageProvider
}

func (s *stubBackupStorage) RegisterUsageProvider(p storage.UsageProvider) {
	s.providers = append(s.providers, p)
}

func TestWithStorageRegistersProviderAndLocalOpenVerify(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "local-ok.tar.gz")
	createTestArchive(t, archive, false)

	svc, err := NewService(nil, Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubBackupStorage{}
	svc.WithStorage(stub)
	if len(stub.providers) != 1 || stub.providers[0].Name() != "backups" {
		t.Fatalf("expected backups usage provider to be registered, got %+v", stub.providers)
	}

	rc, name, size, _, err := svc.OpenBackup(context.Background(), "local-ok.tar.gz")
	if err != nil {
		t.Fatalf("OpenBackup failed: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if name != "local-ok.tar.gz" || size <= 0 || int64(len(data)) != size {
		t.Fatalf("unexpected OpenBackup result: name=%q size=%d read=%d", name, size, len(data))
	}

	res, err := svc.VerifyBackup(context.Background(), "local-ok.tar.gz")
	if err != nil || !res.Valid {
		t.Fatalf("VerifyBackup failed: res=%+v err=%v", res, err)
	}
}
