package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type ObjectStore interface {
	Put(ctx context.Context, key string, r io.Reader, maxBytes int64) (int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

type LocalDiskStore struct {
	root string
}

func NewLocalDiskStore(root string) (*LocalDiskStore, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve upload dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("create upload dir: %w", err)
	}
	return &LocalDiskStore{root: abs}, nil
}

func (s *LocalDiskStore) safePath(key string) (string, error) {
	if key == "" || strings.Contains(key, "..") || strings.ContainsAny(key, `/\`) {
		return "", errors.New("invalid storage key")
	}
	full := filepath.Join(s.root, key)
	rel, err := filepath.Rel(s.root, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("storage path escapes root")
	}
	return full, nil
}

func (s *LocalDiskStore) Put(_ context.Context, key string, r io.Reader, maxBytes int64) (int64, error) {
	full, err := s.safePath(key)
	if err != nil {
		return 0, err
	}
	tmp := full + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxBytes+1))
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return 0, closeErr
	}
	if n > maxBytes {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("file exceeds maximum allowed size of %d bytes", maxBytes)
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

func (s *LocalDiskStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := s.safePath(key)
	if err != nil {
		return nil, err
	}
	linfo, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, errors.New("storage path is not a regular file")
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	// Re-check the opened handle to close the Lstat/Open race window.
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, errors.New("storage path is not a regular file")
	}
	return f, nil
}

func (s *LocalDiskStore) Delete(_ context.Context, key string) error {
	full, err := s.safePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SignAttachment computes an HMAC-SHA256 signature for short-lived inline image URLs.
func SignAttachment(secret, workspaceID, attachmentID string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(workspaceID + ":" + attachmentID + ":" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyAttachmentSignature(secret, workspaceID, attachmentID, expRaw, sig string) bool {
	if expRaw == "" || sig == "" {
		return false
	}
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	expected := SignAttachment(secret, workspaceID, attachmentID, exp)
	return hmac.Equal([]byte(expected), []byte(sig))
}
