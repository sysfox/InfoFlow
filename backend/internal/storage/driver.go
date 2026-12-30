package storage

import (
	"context"
	"io"
	"time"
)

// ObjectDriver defines the low-level storage backend contract implemented by local and S3 drivers.
type ObjectDriver interface {
	Put(ctx context.Context, key string, r io.Reader, opts PutOptions) (int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Head(ctx context.Context, key string) (HeadResult, error)
	Delete(ctx context.Context, key string) error
	DeletePrefix(ctx context.Context, prefix string) (int, error)
	PresignPut(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error)
	PresignGet(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error)
	CreateMultipartUpload(ctx context.Context, key string, opts PresignOptions) (string, error)
	PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, ttl time.Duration) (string, error)
	CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) error
	AbortMultipartUpload(ctx context.Context, key, uploadID string) error
}
