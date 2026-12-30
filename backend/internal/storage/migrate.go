package storage

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"
)

const maxMigrationErrorSamples = 100

// LocalAttachmentRecord represents a single attachments row still stored on local disk.
type LocalAttachmentRecord struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	Filename    string
	ContentType string
	SizeBytes   int64
	StorageKey  string
	CreatedAt   time.Time
}

// LocalObjectAccess is the minimal local store interface required by MigrateLocalAttachments.
type LocalObjectAccess interface {
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// AttachmentMigrationStore abstracts the DB queries used to migrate local attachments to S3.
type AttachmentMigrationStore interface {
	ListLocalAttachments(ctx context.Context, limit int, afterID *uuid.UUID) ([]LocalAttachmentRecord, error)
	MarkAttachmentMigrated(ctx context.Context, id uuid.UUID, bucket, key, category string) error
}

// MigrateOptions configures MigrateLocalAttachments.
type MigrateOptions struct {
	DryRun      bool
	DeleteLocal bool
	Concurrency int
	BatchSize   int
	MaxBytes    int64
	OnProgress  func(MigrationReport)
}

// MigrationReport summarizes an attachment migration run.
type MigrationReport struct {
	Total    int      `json:"total"`
	Migrated int      `json:"migrated"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors"`
}

func (r *MigrationReport) addError(msg string) {
	r.Failed++
	if len(r.Errors) < maxMigrationErrorSamples {
		r.Errors = append(r.Errors, msg)
	}
}

// MigrateLocalAttachments idempotently migrates attachments with storage_backend = 'local'
// into the currently active S3/COS backend using the top-level domain key layout.
// Local source files are kept unless opts.DeleteLocal is true.
func MigrateLocalAttachments(
	ctx context.Context,
	svc Service,
	local LocalObjectAccess,
	repo AttachmentMigrationStore,
	opts MigrateOptions,
) (*MigrationReport, error) {
	if !svc.IsWriteS3() {
		return nil, invalidSettingsError("S3 storage must be enabled before migrating local attachments")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	if opts.Concurrency > 16 {
		opts.Concurrency = 16
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 100
	}

	report := &MigrationReport{Errors: []string{}}
	var mu sync.Mutex
	var afterID *uuid.UUID

	for {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		batch, err := repo.ListLocalAttachments(ctx, opts.BatchSize, afterID)
		if err != nil {
			return report, fmt.Errorf("list local attachments: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		lastID := batch[len(batch)-1].ID
		afterID = &lastID

		mu.Lock()
		report.Total += len(batch)
		mu.Unlock()

		sem := make(chan struct{}, opts.Concurrency)
		var wg sync.WaitGroup

		for _, rec := range batch {
			rec := rec
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()

				status, errMsg := migrateOneAttachment(ctx, svc, local, repo, rec, opts)
				mu.Lock()
				switch status {
				case "migrated":
					report.Migrated++
				case "skipped":
					report.Skipped++
				case "failed":
					report.addError(fmt.Sprintf("%s: %s", rec.ID, errMsg))
				}
				snapshot := *report
				mu.Unlock()
				if opts.OnProgress != nil {
					opts.OnProgress(snapshot)
				}
			}()
		}
		wg.Wait()

		if len(batch) < opts.BatchSize {
			break
		}
	}

	return report, nil
}

func migrateOneAttachment(
	ctx context.Context,
	svc Service,
	local LocalObjectAccess,
	repo AttachmentMigrationStore,
	rec LocalAttachmentRecord,
	opts MigrateOptions,
) (status, errMsg string) {
	if ctx.Err() != nil {
		return "failed", ctx.Err().Error()
	}
	ext := SanitizedExt(rec.Filename)
	category := ClassifyAttachment(rec.ContentType, ext)
	newKey, err := svc.BuildKey(KeySpec{
		Domain:    DomainAttachments,
		Kind:      category,
		ScopeID:   rec.WorkspaceID.String(),
		CreatedAt: rec.CreatedAt,
		ObjectID:  rec.ID.String(),
		Ext:       ext,
	})
	if err != nil {
		return "failed", fmt.Sprintf("build key: %v", err)
	}

	if opts.DryRun {
		return "skipped", ""
	}

	rc, err := local.Open(ctx, rec.StorageKey)
	if err != nil {
		return "failed", fmt.Sprintf("open local file: %v", err)
	}
	safeCT, safeCD := SafeAttachmentHeaders(rec.ContentType, ext, rec.Filename)
	maxBytes := opts.MaxBytes
	if rec.SizeBytes > maxBytes {
		maxBytes = rec.SizeBytes
	}

	ref, uploadedBytes, err := svc.PutObject(ctx, newKey, rc, PutOptions{
		ContentType:        safeCT,
		ContentDisposition: safeCD,
		MaxBytes:           maxBytes,
	})
	_ = rc.Close()
	if err != nil {
		return "failed", fmt.Sprintf("upload to s3: %v", err)
	}

	head, err := svc.HeadObject(ctx, ref)
	if err != nil {
		_ = svc.DeleteObject(ctx, ref)
		return "failed", fmt.Sprintf("head uploaded object: %v", err)
	}
	if head.SizeBytes != uploadedBytes || (rec.SizeBytes > 0 && head.SizeBytes != rec.SizeBytes) {
		_ = svc.DeleteObject(ctx, ref)
		return "failed", fmt.Sprintf("size mismatch: local=%d uploaded=%d head=%d", rec.SizeBytes, uploadedBytes, head.SizeBytes)
	}

	if err := repo.MarkAttachmentMigrated(ctx, rec.ID, ref.Bucket, ref.Key, category); err != nil {
		return "failed", fmt.Sprintf("update db record: %v", err)
	}

	if opts.DeleteLocal {
		_ = local.Delete(ctx, rec.StorageKey)
	}
	return "migrated", ""
}
