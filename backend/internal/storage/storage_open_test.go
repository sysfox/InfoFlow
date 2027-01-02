package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalDiskStoreOpenRejectsSymlinkAndDirectory(t *testing.T) {
	root := t.TempDir()
	store, err := NewLocalDiskStore(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(root, "ok.bin"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc, err := store.Open(ctx, "ok.bin")
	if err != nil {
		t.Fatalf("open regular file: %v", err)
	}
	_ = rc.Close()

	if _, err := store.Open(ctx, "missing.bin"); !os.IsNotExist(err) {
		t.Fatalf("expected not-exist error, got %v", err)
	}

	if err := os.Mkdir(filepath.Join(root, "adir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(ctx, "adir"); err == nil {
		t.Fatal("expected directory to be rejected")
	}

	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link.bin")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := store.Open(ctx, "link.bin"); err == nil {
		t.Fatal("expected symlink to be rejected")
	}
}
