package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trySymlink(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestAddUploadsToTarSkipsSymlinksAndStreamsRegularFiles(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	trySymlink(t, outside, filepath.Join(root, "link.txt"))

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	entries, err := addUploadsToTar(tw, root, time.Now())
	if err != nil {
		t.Fatalf("addUploadsToTar: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "real.txt" || entries[0].Size != int64(len("payload")) {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	if entries[0].SHA256 != sha256Hex([]byte("payload")) {
		t.Fatalf("sha mismatch: %s", entries[0].SHA256)
	}
	tr := tar.NewReader(&buf)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "uploads/real.txt" {
		t.Fatalf("unexpected tar header %v err=%v", hdr, err)
	}
	body, _ := io.ReadAll(tr)
	if string(body) != "payload" {
		t.Fatalf("unexpected body %q", body)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatalf("expected single tar entry, got err=%v", err)
	}
}

func TestVerifyArchiveRejectsOversizedManifest(t *testing.T) {
	orig := maxManifestBytes
	maxManifestBytes = 16
	defer func() { maxManifestBytes = orig }()

	archive := filepath.Join(t.TempDir(), "big-manifest.tar.gz")
	createTestArchive(t, archive, false)
	res, err := VerifyArchive(archive)
	if err != nil {
		t.Fatal(err)
	}
	if res.Valid || !strings.Contains(strings.Join(res.Errors, ";"), "manifest.json") {
		t.Fatalf("expected manifest size error, got %+v", res)
	}
}

func TestVerifyArchiveRejectsExpandedSizeOverLimit(t *testing.T) {
	orig := maxArchiveExpandedBytes
	maxArchiveExpandedBytes = 8
	defer func() { maxArchiveExpandedBytes = orig }()

	archive := filepath.Join(t.TempDir(), "bomb.tar.gz")
	createTestArchive(t, archive, false)
	res, err := VerifyArchive(archive)
	if err != nil {
		t.Fatal(err)
	}
	if res.Valid {
		t.Fatalf("expected expanded size limit failure, got %+v", res)
	}
	if _, err := stageArchive(archive, "", true); err == nil {
		t.Fatal("stageArchive should reject archive over expanded size limit")
	}
}

func TestStageArchiveAndRestoreStagedUploads(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "ok.tar.gz")
	createTestArchive(t, archive, false)

	uploadRoot := t.TempDir()
	staged, err := stageArchive(archive, uploadRoot, true)
	if err != nil {
		t.Fatalf("stageArchive: %v", err)
	}
	if len(staged.tables) != 1 || len(staged.uploads) != 1 || staged.manifest.BackupID != "test-1" {
		t.Fatalf("unexpected staged archive: %+v", staged)
	}
	var rows int
	if err := forEachJSONLine(staged.tables["users"], func(string) error { rows++; return nil }); err != nil || rows != 1 {
		t.Fatalf("forEachJSONLine rows=%d err=%v", rows, err)
	}
	n, err := restoreStagedUploads(uploadRoot, staged.uploads)
	if err != nil || n != 1 {
		t.Fatalf("restoreStagedUploads n=%d err=%v", n, err)
	}
	got, err := os.ReadFile(filepath.Join(uploadRoot, "doc.txt"))
	if err != nil || string(got) != "hello attachment" {
		t.Fatalf("restored upload mismatch: %q err=%v", got, err)
	}
	dir := staged.dir
	staged.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("staging dir not cleaned up: %v", err)
	}

	// No stage without uploads requested.
	staged2, err := stageArchive(archive, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer staged2.Close()
	if len(staged2.uploads) != 0 {
		t.Fatalf("uploads staged despite wantUploads=false")
	}
}

func TestRestoreStagedUploadsRefusesSymlinks(t *testing.T) {
	outsideDir := t.TempDir()
	src := filepath.Join(t.TempDir(), "src.bin")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Symlinked directory component.
	root := t.TempDir()
	trySymlink(t, outsideDir, filepath.Join(root, "sub"))
	if _, err := restoreStagedUploads(root, map[string]string{"sub/evil.txt": src}); err == nil {
		t.Fatal("expected error writing through symlinked directory")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "evil.txt")); err == nil {
		t.Fatal("file escaped through symlinked directory")
	}

	// Symlinked final target.
	victim := filepath.Join(outsideDir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root2 := t.TempDir()
	trySymlink(t, victim, filepath.Join(root2, "file.txt"))
	if _, err := restoreStagedUploads(root2, map[string]string{"file.txt": src}); err == nil {
		t.Fatal("expected error overwriting symlink target")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("symlink target was overwritten: %q", b)
	}
}

func TestStageArchiveRejectsLinkEntries(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "link.tar.gz")
	f, _ := os.Create(archive)
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "uploads/x", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	_ = tw.Close()
	_ = gzw.Close()
	_ = f.Close()
	if _, err := stageArchive(archive, "", true); err == nil {
		t.Fatal("expected symlink entry to be rejected")
	}
}
