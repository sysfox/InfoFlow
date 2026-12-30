package admin

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
)

const defaultMigrationTimeout = 30 * time.Minute

type storageSettingsResponse struct {
	Settings                storage.PublicSettings `json:"settings"`
	EffectiveMode           string                 `json:"effective_mode"`
	SigningSecretPersistent bool                   `json:"signing_secret_persistent"`
	Usage                   map[string]int64       `json:"usage"`
}

type migrateLocalRequest struct {
	DryRun      bool `json:"dry_run"`
	DeleteLocal bool `json:"delete_local"`
	Concurrency int  `json:"concurrency"`
}

// MigrationStatus represents the live status returned by /admin/storage/migrate-local.
type MigrationStatus struct {
	Started  bool     `json:"started,omitempty"`
	Status   string   `json:"status"`
	Total    int      `json:"total"`
	Migrated int      `json:"migrated"`
	Skipped  int      `json:"skipped"`
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

type migrationRunner struct {
	mu      sync.Mutex
	running bool
	status  MigrationStatus
}

func newMigrationRunner() *migrationRunner {
	return &migrationRunner{
		status: MigrationStatus{
			Status: "idle",
			Errors: []string{},
		},
	}
}

func (mr *migrationRunner) snapshot() MigrationStatus {
	mr.mu.Lock()
	defer mr.mu.Unlock()
	cp := mr.status
	if mr.status.Errors != nil {
		cp.Errors = append([]string(nil), mr.status.Errors...)
	}
	return cp
}

func (mr *migrationRunner) tryStart(run func(onProgress func(storage.MigrationReport)) (*storage.MigrationReport, error)) (MigrationStatus, bool) {
	mr.mu.Lock()
	if mr.running {
		mr.mu.Unlock()
		return MigrationStatus{}, false
	}
	mr.running = true
	mr.status = MigrationStatus{
		Started: true,
		Status:  "running",
		Errors:  []string{},
	}
	snap := mr.status
	mr.mu.Unlock()

	go func() {
		report, err := run(func(progress storage.MigrationReport) {
			mr.mu.Lock()
			mr.status.Total = progress.Total
			mr.status.Migrated = progress.Migrated
			mr.status.Skipped = progress.Skipped
			mr.status.Failed = progress.Failed
			if progress.Errors != nil {
				mr.status.Errors = append([]string(nil), progress.Errors...)
			}
			mr.mu.Unlock()
		})

		mr.mu.Lock()
		defer mr.mu.Unlock()
		mr.running = false
		mr.status.Started = false
		if report != nil {
			mr.status.Total = report.Total
			mr.status.Migrated = report.Migrated
			mr.status.Skipped = report.Skipped
			mr.status.Failed = report.Failed
			if report.Errors != nil {
				mr.status.Errors = append([]string(nil), report.Errors...)
			}
		}
		if err != nil {
			mr.status.Status = "failed"
			if len(mr.status.Errors) < 100 {
				mr.status.Errors = append(mr.status.Errors, err.Error())
			}
		} else {
			mr.status.Status = "completed"
		}
	}()

	return snap, true
}

// PGAttachmentMigrationStore implements storage.AttachmentMigrationStore on PostgreSQL.
type PGAttachmentMigrationStore struct {
	db *db.Manager
}

// NewPGAttachmentMigrationStore constructs a PostgreSQL-backed migration store.
func NewPGAttachmentMigrationStore(dbMgr *db.Manager) *PGAttachmentMigrationStore {
	return &PGAttachmentMigrationStore{db: dbMgr}
}

func (s *PGAttachmentMigrationStore) ListLocalAttachments(ctx context.Context, limit int, afterID *uuid.UUID) ([]storage.LocalAttachmentRecord, error) {
	if s.db == nil {
		return nil, errors.New("database manager is not configured")
	}
	if limit <= 0 {
		limit = 100
	}
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Err() error
			Close()
		}
		err error
	)
	if afterID == nil {
		rows, err = s.db.Query(ctx, `
			SELECT id, workspace_id, filename, content_type, size_bytes, storage_key, created_at
			FROM attachments
			WHERE storage_backend = 'local'
			ORDER BY id ASC
			LIMIT $1
		`, limit)
	} else {
		rows, err = s.db.Query(ctx, `
			SELECT id, workspace_id, filename, content_type, size_bytes, storage_key, created_at
			FROM attachments
			WHERE storage_backend = 'local' AND id > $2
			ORDER BY id ASC
			LIMIT $1
		`, limit, *afterID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]storage.LocalAttachmentRecord, 0, limit)
	for rows.Next() {
		var rec storage.LocalAttachmentRecord
		if scanErr := rows.Scan(
			&rec.ID, &rec.WorkspaceID, &rec.Filename, &rec.ContentType,
			&rec.SizeBytes, &rec.StorageKey, &rec.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PGAttachmentMigrationStore) MarkAttachmentMigrated(ctx context.Context, id uuid.UUID, bucket, key, category string) error {
	if s.db == nil {
		return errors.New("database manager is not configured")
	}
	_, err := s.db.Exec(ctx, `
		UPDATE attachments
		SET storage_backend = 's3',
		    storage_bucket = $2,
		    storage_key = $3,
		    storage_category = $4
		WHERE id = $1
	`, id, bucket, key, category)
	return err
}

func (h *Handler) buildStorageSettingsResponse(ctx context.Context) storageSettingsResponse {
	usage, _ := h.storage.UsageSummary(ctx)
	if usage == nil {
		usage = map[string]int64{}
	}
	return storageSettingsResponse{
		Settings:                h.storage.CurrentSettings(),
		EffectiveMode:           h.storage.Mode(),
		SigningSecretPersistent: h.signingSecretPersistent,
		Usage:                   usage,
	}
}

// GetStorageSettings returns the secret-masked global object storage settings and usage summary.
func (h *Handler) GetStorageSettings(w http.ResponseWriter, r *http.Request) {
	if h.storage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("storage service unavailable"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.buildStorageSettingsResponse(r.Context()))
}

// UpdateStorageSettings validates, persists, and hot-switches global object storage settings.
func (h *Handler) UpdateStorageSettings(w http.ResponseWriter, r *http.Request) {
	if h.storage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("storage service unavailable"))
		return
	}
	var input storage.SettingsInput
	if err := httpx.DecodeJSON(r, &input); err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.storage.SaveSettings(r.Context(), input, &p.UserID); err != nil {
		if errors.Is(err, storage.ErrS3ObjectsExist) {
			httpx.WriteError(w, httpx.Conflict(storage.ErrS3ObjectsExist.Code, err.Error()))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryConfig,
		Action:      "storage.settings.updated",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     "updated object storage settings",
		ActorUserID: &p.UserID,
		ActorEmail:  p.Email,
		ActorName:   p.Name,
		TargetType:  "storage_settings",
		TargetID:    "singleton",
		Details:     map[string]any{"enabled": input.Enabled, "provider": input.Provider, "bucket": input.Bucket},
	})
	httpx.WriteJSON(w, http.StatusOK, h.buildStorageSettingsResponse(r.Context()))
}

// TestStorageConnection runs a live connectivity probe against the candidate/current S3/COS config.
func (h *Handler) TestStorageConnection(w http.ResponseWriter, r *http.Request) {
	if h.storage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("storage service unavailable"))
		return
	}
	var input storage.SettingsInput
	if err := decodeOptionalJSON(r, &input); err != nil {
		httpx.WriteError(w, err)
		return
	}
	res, err := h.storage.TestConnection(r.Context(), input)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// TestModeration runs a live Tencent Cloud CI image moderation probe using the
// candidate (or currently saved) COS configuration.
func (h *Handler) TestModeration(w http.ResponseWriter, r *http.Request) {
	if h.storage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("storage service unavailable"))
		return
	}
	var input storage.SettingsInput
	if err := decodeOptionalJSON(r, &input); err != nil {
		httpx.WriteError(w, err)
		return
	}
	res, err := h.storage.TestModeration(r.Context(), &input)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// StartStorageMigration starts a bounded background migration of local attachments into S3/COS.
func (h *Handler) StartStorageMigration(w http.ResponseWriter, r *http.Request) {
	if h.storage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("storage service unavailable"))
		return
	}
	if !h.storage.IsWriteS3() {
		httpx.WriteError(w, httpx.BadRequest("STORAGE_S3_DISABLED", "S3 storage must be enabled before migrating local attachments"))
		return
	}
	if h.localStorage == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("local storage driver unavailable for migration"))
		return
	}
	if h.db == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("database manager unavailable for migration"))
		return
	}
	var req migrateLocalRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.migration == nil {
		h.migration = newMigrationRunner()
	}

	opts := storage.MigrateOptions{
		DryRun:      req.DryRun,
		DeleteLocal: req.DeleteLocal,
		Concurrency: req.Concurrency,
		MaxBytes:    h.maxUploadBytes,
	}
	repo := NewPGAttachmentMigrationStore(h.db)
	snap, started := h.migration.tryStart(func(onProgress func(storage.MigrationReport)) (*storage.MigrationReport, error) {
		ctx, cancel := context.WithTimeout(context.Background(), defaultMigrationTimeout)
		defer cancel()
		opts.OnProgress = onProgress
		return storage.MigrateLocalAttachments(ctx, h.storage, h.localStorage, repo, opts)
	})
	if !started {
		httpx.WriteError(w, httpx.Conflict("MIGRATION_IN_PROGRESS", "a storage migration is already running"))
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, snap)
}

// GetStorageMigrationStatus returns the live local-to-S3 migration status snapshot.
func (h *Handler) GetStorageMigrationStatus(w http.ResponseWriter, _ *http.Request) {
	if h.migration == nil {
		httpx.WriteJSON(w, http.StatusOK, MigrationStatus{
			Status: "idle",
			Errors: []string{},
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.migration.snapshot())
}
