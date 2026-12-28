package storage

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

func TestLocalDiskStoreAndSigning(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalDiskStore(dir)
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}

	ctx := context.Background()
	n, err := store.Put(ctx, "file-1.txt", bytes.NewBufferString("hello infoflow"), 1024)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if n != 14 {
		t.Fatalf("expected 14 bytes, got %d", n)
	}

	rc, err := store.Open(ctx, "file-1.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello infoflow" {
		t.Fatalf("unexpected content: %q", string(got))
	}

	if _, err := store.Put(ctx, "../escape.txt", bytes.NewBufferString("bad"), 1024); err == nil {
		t.Fatal("expected path traversal rejection")
	}

	if _, err := store.Put(ctx, "too-big.txt", bytes.NewBufferString("0123456789"), 5); err == nil {
		t.Fatal("expected max size rejection")
	}

	if err := store.Delete(ctx, "file-1.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	exp := time.Now().Add(time.Minute).Unix()
	sig := SignAttachment("secret", "ws1", "att1", exp)
	expStr := formatInt64(exp)
	if !VerifyAttachmentSignature("secret", "ws1", "att1", expStr, sig) {
		t.Fatal("expected valid signature")
	}
	if VerifyAttachmentSignature("wrong", "ws1", "att1", expStr, sig) {
		t.Fatal("expected invalid signature with wrong secret")
	}
}

func formatInt64(n int64) string {
	return string(appendInt(nil, n))
}

func appendInt(b []byte, n int64) []byte {
	if n == 0 {
		return append(b, '0')
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return append(b, buf[i:]...)
}
