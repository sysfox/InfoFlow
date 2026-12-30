package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalDriver implements ObjectDriver backed by the local filesystem.
// It supports both flat legacy attachment keys ("{uuid}{ext}") and nested domain keys,
// while strictly rejecting path traversal, backslashes, symlinks, and escaping root.
type LocalDriver struct {
	root  string
	store *LocalDiskStore
}

// NewLocalDriver creates a LocalDriver rooted at root (creating the directory if needed).
func NewLocalDriver(root string) (*LocalDriver, error) {
	store, err := NewLocalDiskStore(root)
	if err != nil {
		return nil, err
	}
	return &LocalDriver{
		root:  store.root,
		store: store,
	}, nil
}

// Root returns the absolute root directory path.
func (d *LocalDriver) Root() string {
	return d.root
}

func (d *LocalDriver) safePath(key string) (string, error) {
	cleaned, err := ValidateObjectKey(key)
	if err != nil {
		return "", err
	}
	full := filepath.Join(d.root, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(d.root, full)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", invalidKeyError("storage path escapes root")
	}
	if err := ensureNoSymlinkPrefix(d.root, rel); err != nil {
		return "", err
	}
	return full, nil
}

func ensureNoSymlinkPrefix(root, rel string) error {
	cur := root
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return invalidKeyError("storage path must not traverse symlinks")
		}
	}
	return nil
}

func (d *LocalDriver) Put(_ context.Context, key string, r io.Reader, opts PutOptions) (int64, error) {
	full, err := d.safePath(key)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return 0, fmt.Errorf("create parent dir: %w", err)
	}
	maxBytes := opts.MaxBytes
	tmpFile, err := os.CreateTemp(filepath.Dir(full), ".upload-*.tmp")
	if err != nil {
		return 0, err
	}
	tmp := tmpFile.Name()
	cleanupTmp := func() {
		_ = os.Remove(tmp)
	}

	var reader io.Reader = r
	if maxBytes > 0 {
		reader = io.LimitReader(r, maxBytes+1)
	}
	n, err := io.Copy(tmpFile, reader)
	closeErr := tmpFile.Close()
	if err != nil {
		cleanupTmp()
		return 0, err
	}
	if closeErr != nil {
		cleanupTmp()
		return 0, closeErr
	}
	if maxBytes > 0 && n > maxBytes {
		cleanupTmp()
		return 0, fmt.Errorf("file exceeds maximum allowed size of %d bytes", maxBytes)
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		cleanupTmp()
		return 0, err
	}
	if err := os.Rename(tmp, full); err != nil {
		cleanupTmp()
		return 0, err
	}
	return n, nil
}

func (d *LocalDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := d.safePath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrObjectNotFound
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, invalidKeyError("storage path is not a regular file")
	}
	return f, nil
}

func (d *LocalDriver) Head(_ context.Context, key string) (HeadResult, error) {
	full, err := d.safePath(key)
	if err != nil {
		return HeadResult{}, err
	}
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return HeadResult{}, ErrObjectNotFound
		}
		return HeadResult{}, err
	}
	if !info.Mode().IsRegular() {
		return HeadResult{}, invalidKeyError("storage path is not a regular file")
	}
	return HeadResult{
		SizeBytes: info.Size(),
	}, nil
}

func (d *LocalDriver) Delete(_ context.Context, key string) error {
	full, err := d.safePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (d *LocalDriver) DeletePrefix(_ context.Context, prefix string) (int, error) {
	trimmed := strings.TrimRight(strings.TrimLeft(prefix, "/"), "/")
	if trimmed == "" {
		return 0, invalidKeyError("delete prefix must not be empty")
	}
	full, err := d.safePath(trimmed)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, invalidKeyError("delete prefix must not be a symlink")
	}
	if !info.IsDir() {
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		return 1, nil
	}
	var count int
	err = filepath.WalkDir(full, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return invalidKeyError("delete prefix contains symlink")
		}
		if !entry.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := os.RemoveAll(full); err != nil {
		return 0, err
	}
	return count, nil
}

func (d *LocalDriver) PresignPut(_ context.Context, _ string, _ PresignOptions) (string, time.Time, error) {
	return "", time.Time{}, ErrUnsupportedOperation
}

func (d *LocalDriver) PresignGet(_ context.Context, _ string, _ PresignOptions) (string, time.Time, error) {
	return "", time.Time{}, ErrUnsupportedOperation
}

func (d *LocalDriver) CreateMultipartUpload(_ context.Context, _ string, _ PresignOptions) (string, error) {
	return "", ErrUnsupportedOperation
}

func (d *LocalDriver) PresignUploadPart(_ context.Context, _, _ string, _ int32, _ time.Duration) (string, error) {
	return "", ErrUnsupportedOperation
}

func (d *LocalDriver) CompleteMultipartUpload(_ context.Context, _, _ string, _ []CompletedPart) error {
	return ErrUnsupportedOperation
}

func (d *LocalDriver) AbortMultipartUpload(_ context.Context, _, _ string) error {
	return ErrUnsupportedOperation
}
