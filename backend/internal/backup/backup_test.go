package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	svc, err := NewService(nil, Options{BackupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.ResolveBackupPath(context.Background(), "../secret.tar.gz")
	if err == nil || !strings.Contains(err.Error(), "invalid backup filename") {
		t.Fatalf("expected traversal rejection, got: %v", err)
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
