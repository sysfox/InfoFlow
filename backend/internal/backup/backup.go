package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	TriggerManual       = "manual"
	TriggerScheduled    = "scheduled"
	TriggerPreMigration = "pre_migration"
	TriggerCLI          = "cli"

	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"

	archiveFormatVersion = "1"
)

// Options configures backup storage, scheduling, and retention behavior.
type Options struct {
	BackupDir      string
	UploadDir      string
	Enabled        bool
	Interval       time.Duration
	Jitter         time.Duration
	RetentionCount int
	RetentionDays  int
	IncludeUploads bool
}

// ManifestEntry records integrity metadata for a single file inside a backup archive.
type ManifestEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Rows   int64  `json:"rows,omitempty"`
	SHA256 string `json:"sha256"`
}

// Manifest describes the full contents of an InfoFlow .tar.gz backup archive.
type Manifest struct {
	FormatVersion   string          `json:"format_version"`
	BackupID        string          `json:"backup_id"`
	CreatedAt       time.Time       `json:"created_at"`
	TriggerType     string          `json:"trigger_type"`
	SchemaVersion   string          `json:"schema_version"`
	DBNode          string          `json:"db_node"`
	IncludeUploads  bool            `json:"include_uploads"`
	ExternalS3Count int64           `json:"external_s3_count,omitempty"`
	Note            string          `json:"note,omitempty"`
	Tables          []ManifestEntry `json:"tables"`
	Uploads         []ManifestEntry `json:"uploads"`
}

// Record represents a backup stored on disk and/or tracked in backup_records.
type Record struct {
	ID              uuid.UUID        `json:"id"`
	Filename        string           `json:"filename"`
	TriggerType     string           `json:"trigger_type"`
	Status          string           `json:"status"`
	SizeBytes       int64            `json:"size_bytes"`
	ChecksumSHA256  string           `json:"checksum_sha256"`
	SchemaVersion   string           `json:"schema_version"`
	DBNode          string           `json:"db_node"`
	IncludeUploads  bool             `json:"include_uploads"`
	UploadCount     int              `json:"upload_count"`
	ExternalS3Count int64            `json:"external_s3_count,omitempty"`
	TableCounts     map[string]int64 `json:"table_counts"`
	Note            string           `json:"note,omitempty"`
	ErrorMessage    string           `json:"error_message,omitempty"`
	StartedAt       time.Time        `json:"started_at"`
	CompletedAt     *time.Time       `json:"completed_at,omitempty"`
	OnDisk          bool             `json:"on_disk"`
	StorageBackend  string           `json:"storage_backend,omitempty"`
	StorageBucket   string           `json:"storage_bucket,omitempty"`
	StorageKey      string           `json:"storage_key,omitempty"`
}

// CreateOptions overrides defaults for an individual backup run.
type CreateOptions struct {
	Trigger        string
	Note           string
	IncludeUploads *bool
}

// VerifyResult reports archive integrity validation results.
type VerifyResult struct {
	ArchivePath    string   `json:"archive_path"`
	Valid          bool     `json:"valid"`
	SchemaVersion  string   `json:"schema_version,omitempty"`
	TablesChecked  int      `json:"tables_checked"`
	UploadsChecked int      `json:"uploads_checked"`
	ArchiveSHA256  string   `json:"archive_sha256"`
	Errors         []string `json:"errors,omitempty"`
}

// RestoreOptions controls archive restoration behavior.
type RestoreOptions struct {
	RestoreUploads bool
}

// RestoreResult summarizes a completed restore operation.
type RestoreResult struct {
	SchemaVersion    string           `json:"schema_version"`
	TablesRestored   int              `json:"tables_restored"`
	RowsRestored     int64            `json:"rows_restored"`
	UploadsRestored  int              `json:"uploads_restored"`
	TableCounts      map[string]int64 `json:"table_counts"`
	DurationMS       int64            `json:"duration_ms"`
}

// Summary provides a compact snapshot for reports and overview dashboards.
type Summary struct {
	Enabled          bool       `json:"enabled"`
	BackupDir        string     `json:"backup_dir"`
	TotalArchives    int        `json:"total_archives"`
	TotalSizeBytes   int64      `json:"total_size_bytes"`
	ExternalS3Count  int64      `json:"external_s3_count,omitempty"`
	ExternalS3Notice string     `json:"external_s3_notice,omitempty"`
	LastBackupAt     *time.Time `json:"last_backup_at,omitempty"`
	LastStatus       string     `json:"last_status,omitempty"`
	LastFilename     string     `json:"last_filename,omitempty"`
	LastError        string     `json:"last_error,omitempty"`
	Interval         string     `json:"interval,omitempty"`
	Jitter           string     `json:"jitter,omitempty"`
	RetentionCount   int        `json:"retention_count"`
	RetentionDays    int        `json:"retention_days"`
}

// Service manages backup creation, verification, restoration, listing, pruning, and scheduling.
type Service struct {
	db              *db.Manager
	opts            Options
	storage         storage.Service
	externalCounter func(context.Context) int64

	opMu sync.Mutex

	stateMu      sync.RWMutex
	lastBackupAt *time.Time
	lastStatus   string
	lastFilename string
	lastError    string
	nowFn        func() time.Time
}

// WithExternalObjectCounter registers an optional callback reporting the count of objects
// stored externally (e.g. S3/COS) that are excluded from local backup archives.
func (s *Service) WithExternalObjectCounter(fn func(context.Context) int64) *Service {
	s.externalCounter = fn
	return s
}

type backupUsageProvider struct {
	db *db.Manager
}

func (p backupUsageProvider) Name() string { return "backups" }

func (p backupUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil || p.db.ActivePool() == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM backup_records
		WHERE storage_backend = 's3' AND ($1 = '' OR storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

// WithStorage attaches the unified object storage service so new backups are uploaded
// to COS/S3 when enabled, while preserving local disk fallback and reads for existing backups.
func (s *Service) WithStorage(svc storage.Service) *Service {
	s.storage = svc
	if svc != nil {
		svc.RegisterUsageProvider(backupUsageProvider{db: s.db})
	}
	return s
}

func (s *Service) countExternalObjects(ctx context.Context) int64 {
	if s.externalCounter == nil {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n := s.externalCounter(cctx)
	if n < 0 {
		return 0
	}
	return n
}

// NewService creates a backup Service and ensures backupDir exists.
func NewService(dbMgr *db.Manager, opts Options) (*Service, error) {
	if opts.BackupDir == "" {
		opts.BackupDir = "./data/backups"
	}
	absBackup, err := filepath.Abs(opts.BackupDir)
	if err != nil {
		return nil, fmt.Errorf("resolve backup dir: %w", err)
	}
	if err := os.MkdirAll(absBackup, 0o750); err != nil {
		return nil, fmt.Errorf("create backup dir: %w", err)
	}
	opts.BackupDir = absBackup
	if opts.UploadDir != "" {
		if absUpload, err := filepath.Abs(opts.UploadDir); err == nil {
			opts.UploadDir = absUpload
		}
	}
	if opts.RetentionCount <= 0 {
		opts.RetentionCount = 14
	}
	if opts.RetentionDays <= 0 {
		opts.RetentionDays = 30
	}
	return &Service{
		db:    dbMgr,
		opts:  opts,
		nowFn: time.Now,
	}, nil
}

// BackupDir returns the resolved local backup directory.
func (s *Service) BackupDir() string {
	return s.opts.BackupDir
}

// CreateBackup exports all BusinessTables (and optionally uploads) into a verified .tar.gz archive.
func (s *Service) CreateBackup(ctx context.Context, createOpts CreateOptions) (*Record, error) {
	if !s.opMu.TryLock() {
		return nil, errors.New("another backup operation is already running")
	}
	defer s.opMu.Unlock()

	trigger := createOpts.Trigger
	if trigger == "" {
		trigger = TriggerManual
	}
	includeUploads := s.opts.IncludeUploads
	if createOpts.IncludeUploads != nil {
		includeUploads = *createOpts.IncludeUploads
	}

	now := s.nowFn().UTC()
	recID := id.New()
	shortID := strings.ReplaceAll(recID.String(), "-", "")[:8]
	filename := fmt.Sprintf("infoflow-backup-%s-%s-%s.tar.gz",
		now.Format("20060102-150405"), shortID, trigger)
	finalPath := filepath.Join(s.opts.BackupDir, filename)
	tmpPath := finalPath + ".tmp"

	rec := &Record{
		ID:             recID,
		Filename:       filename,
		TriggerType:    trigger,
		Status:         StatusRunning,
		DBNode:         string(s.db.ActiveRole()),
		IncludeUploads: includeUploads,
		TableCounts:    map[string]int64{},
		Note:           strings.TrimSpace(createOpts.Note),
		StartedAt:      now,
		OnDisk:         false,
		StorageBackend: storage.BackendLocal,
	}

	fail := func(err error) (*Record, error) {
		_ = os.Remove(tmpPath)
		done := s.nowFn().UTC()
		rec.Status = StatusFailed
		rec.ErrorMessage = err.Error()
		rec.CompletedAt = &done
		rec.OnDisk = false
		s.updateLastState(done, StatusFailed, filename, err.Error())
		s.persistRecord(ctx, rec)
		return rec, err
	}

	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return fail(fmt.Errorf("create temp backup file: %w", err))
	}
	gzw := gzip.NewWriter(outFile)
	tw := tar.NewWriter(gzw)

	manifest := Manifest{
		FormatVersion:  archiveFormatVersion,
		BackupID:       recID.String(),
		CreatedAt:      now,
		TriggerType:    trigger,
		DBNode:         rec.DBNode,
		IncludeUploads: includeUploads,
		Note:           rec.Note,
		Tables:         []ManifestEntry{},
		Uploads:        []ManifestEntry{},
	}

	// 1. Export consistent database snapshot (REPEATABLE READ READ ONLY).
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = outFile.Close()
		return fail(fmt.Errorf("begin backup snapshot tx: %w", err))
	}
	defer func() { _ = tx.Rollback(ctx) }()

	migExists, err := db.TableExists(ctx, tx, "schema_migrations")
	if err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = outFile.Close()
		return fail(fmt.Errorf("check schema_migrations: %w", err))
	}
	var schemaVersion string
	if migExists {
		if err := tx.QueryRow(ctx, "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1").Scan(&schemaVersion); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("read schema_migrations version: %w", err))
		}
	}
	manifest.SchemaVersion = schemaVersion
	rec.SchemaVersion = schemaVersion

	for _, spec := range db.BusinessTables {
		exists, err := db.TableExists(ctx, tx, spec.Name)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("check table %s: %w", spec.Name, err))
		}
		if !exists {
			continue
		}
		cols, err := db.TableColumns(ctx, tx, spec.Name)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("inspect columns for %s: %w", spec.Name, err))
		}
		if len(cols) == 0 {
			continue
		}
		quotedCols := make([]string, len(cols))
		for i, c := range cols {
			quotedCols[i] = db.QuoteIdent(c)
		}
		query := fmt.Sprintf("SELECT row_to_json(t)::text FROM (SELECT %s FROM %s) t",
			strings.Join(quotedCols, ", "), db.QuoteIdent(spec.Name))
		rows, err := tx.Query(ctx, query)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("export table %s: %w", spec.Name, err))
		}

		var buf bytes.Buffer
		var rowCount int64
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				_ = tw.Close()
				_ = gzw.Close()
				_ = outFile.Close()
				return fail(fmt.Errorf("scan row from %s: %w", spec.Name, err))
			}
			buf.WriteString(line)
			buf.WriteByte('\n')
			rowCount++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("iterate table %s: %w", spec.Name, err))
		}
		rows.Close()

		entryPath := path.Join("database", spec.Name+".jsonl")
		data := buf.Bytes()
		sum := sha256Hex(data)
		if err := writeTarBytes(tw, entryPath, data, now); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("write tar entry %s: %w", entryPath, err))
		}
		manifest.Tables = append(manifest.Tables, ManifestEntry{
			Name:   spec.Name,
			Path:   entryPath,
			Size:   int64(len(data)),
			Rows:   rowCount,
			SHA256: sum,
		})
		rec.TableCounts[spec.Name] = rowCount
	}
	_ = tx.Commit(ctx)

	// 2. Archive uploaded attachments (optional).
	if includeUploads && s.opts.UploadDir != "" {
		uploadEntries, err := addUploadsToTar(tw, s.opts.UploadDir, now)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			_ = outFile.Close()
			return fail(fmt.Errorf("archive uploads: %w", err))
		}
		manifest.Uploads = uploadEntries
		rec.UploadCount = len(uploadEntries)
	}

	if extCount := s.countExternalObjects(ctx); extCount > 0 {
		manifest.ExternalS3Count = extCount
		rec.ExternalS3Count = extCount
	}

	// 3. Write manifest.json inside archive.
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = outFile.Close()
		return fail(fmt.Errorf("marshal manifest: %w", err))
	}
	if err := writeTarBytes(tw, "manifest.json", manifestBytes, now); err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		_ = outFile.Close()
		return fail(fmt.Errorf("write manifest.json: %w", err))
	}

	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		_ = outFile.Close()
		return fail(fmt.Errorf("close tar writer: %w", err))
	}
	if err := gzw.Close(); err != nil {
		_ = outFile.Close()
		return fail(fmt.Errorf("close gzip writer: %w", err))
	}
	if err := outFile.Close(); err != nil {
		return fail(fmt.Errorf("close temp backup file: %w", err))
	}

	info, err := os.Stat(tmpPath)
	if err != nil {
		return fail(fmt.Errorf("stat backup file: %w", err))
	}
	archiveSum, err := fileSHA256(tmpPath)
	if err != nil {
		return fail(fmt.Errorf("checksum backup file: %w", err))
	}

	uploadedToS3 := false
	if s.storage != nil && s.storage.IsWriteS3() {
		key, buildErr := s.storage.BuildKey(storage.KeySpec{
			Domain:    storage.DomainBackups,
			CreatedAt: now,
			ObjectID:  strings.TrimSuffix(filename, ".tar.gz"),
			Ext:       ".tar.gz",
		})
		if buildErr != nil {
			slog.Warn("failed to build COS key for backup; falling back to local disk", "filename", filename, "err", buildErr)
		} else if f, openErr := os.Open(tmpPath); openErr != nil {
			slog.Warn("failed to open temp backup for COS upload; falling back to local disk", "filename", filename, "err", openErr)
		} else {
			ref, _, putErr := s.storage.PutObject(ctx, key, f, storage.PutOptions{
				ContentType:        "application/gzip",
				ContentDisposition: storage.BuildContentDisposition("attachment", filename),
			})
			_ = f.Close()
			if putErr != nil {
				slog.Warn("failed to upload backup to COS; falling back to local disk", "filename", filename, "key", key, "err", putErr)
			} else {
				_ = os.Remove(tmpPath)
				rec.StorageBackend = storage.BackendS3
				rec.StorageBucket = ref.Bucket
				rec.StorageKey = ref.Key
				rec.OnDisk = false
				uploadedToS3 = true
			}
		}
	}

	if !uploadedToS3 {
		if err := os.Rename(tmpPath, finalPath); err != nil {
			return fail(fmt.Errorf("finalize backup file: %w", err))
		}
		rec.StorageBackend = storage.BackendLocal
		rec.StorageBucket = ""
		rec.StorageKey = ""
		rec.OnDisk = true
	}

	done := s.nowFn().UTC()
	rec.Status = StatusCompleted
	rec.SizeBytes = info.Size()
	rec.ChecksumSHA256 = archiveSum
	rec.CompletedAt = &done
	s.updateLastState(done, StatusCompleted, filename, "")
	s.persistRecord(ctx, rec)

	// Apply retention policy best-effort.
	if deleted, pruneErr := s.Prune(); pruneErr != nil {
		slog.Warn("backup retention prune failed", "err", pruneErr)
	} else if len(deleted) > 0 {
		slog.Info("pruned old backups", "count", len(deleted), "files", deleted)
	}

	slog.Info("backup completed",
		"id", rec.ID,
		"filename", rec.Filename,
		"trigger", rec.TriggerType,
		"size_bytes", rec.SizeBytes,
		"storage_backend", rec.StorageBackend,
		"tables", len(manifest.Tables),
		"uploads", rec.UploadCount,
	)
	return rec, nil
}

func (s *Service) updateLastState(at time.Time, status, filename, errMsg string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	t := at
	s.lastBackupAt = &t
	s.lastStatus = status
	s.lastFilename = filename
	s.lastError = errMsg
}

func (s *Service) persistRecord(ctx context.Context, rec *Record) {
	if s.db == nil {
		return
	}
	countsJSON, _ := json.Marshal(rec.TableCounts)
	persistCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	backend := rec.StorageBackend
	if backend == "" {
		backend = storage.BackendLocal
	}
	_, err := s.db.Exec(persistCtx, `
		INSERT INTO backup_records (
			id, filename, trigger_type, status, size_bytes, checksum_sha256,
			schema_version, db_node, include_uploads, upload_count,
			table_counts, note, error_message, started_at, completed_at,
			storage_backend, storage_bucket, storage_key
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			size_bytes = EXCLUDED.size_bytes,
			checksum_sha256 = EXCLUDED.checksum_sha256,
			schema_version = EXCLUDED.schema_version,
			upload_count = EXCLUDED.upload_count,
			table_counts = EXCLUDED.table_counts,
			error_message = EXCLUDED.error_message,
			completed_at = EXCLUDED.completed_at,
			storage_backend = EXCLUDED.storage_backend,
			storage_bucket = EXCLUDED.storage_bucket,
			storage_key = EXCLUDED.storage_key
	`, rec.ID, rec.Filename, rec.TriggerType, rec.Status, rec.SizeBytes, rec.ChecksumSHA256,
		rec.SchemaVersion, rec.DBNode, rec.IncludeUploads, rec.UploadCount,
		countsJSON, rec.Note, rec.ErrorMessage, rec.StartedAt, rec.CompletedAt,
		backend, rec.StorageBucket, rec.StorageKey)
	if err != nil {
		// Expected during read-only failover survival mode; archive on disk is still valid.
		slog.Warn("failed to persist backup_records metadata (archive kept on disk)", "filename", rec.Filename, "err", err)
	}
}

func writeTarBytes(tw *tar.Writer, name string, data []byte, modTime time.Time) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o640,
		Size:    int64(len(data)),
		ModTime: modTime,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func addUploadsToTar(tw *tar.Writer, uploadDir string, modTime time.Time) ([]ManifestEntry, error) {
	entries := []ManifestEntry{}
	info, err := os.Stat(uploadDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return entries, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return entries, nil
	}

	err = filepath.WalkDir(uploadDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != uploadDir && strings.HasPrefix(d.Name(), ".infoflow-restore-") {
				return filepath.SkipDir
			}
			return nil
		}
		// Skip symlinks, devices, sockets and FIFOs: only regular files are archived.
		if !d.Type().IsRegular() {
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".tmp") {
			return nil
		}
		rel, err := filepath.Rel(uploadDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, "..") {
			return errors.New("upload path escapes root")
		}
		entryPath := path.Join("uploads", relSlash)
		entry, err := addFileToTar(tw, p, entryPath, relSlash, modTime)
		if err != nil {
			return err
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
		return nil
	})
	return entries, err
}

func cleanArchiveEntryPath(name string) (string, bool) {
	if name == "" || strings.ContainsAny(name, "\\\x00") {
		return "", false
	}
	if strings.HasPrefix(name, "/") {
		return "", false
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

// VerifyArchive validates manifest presence and SHA-256 integrity of every archived table and upload.
func VerifyArchive(archivePath string) (*VerifyResult, error) {
	res := &VerifyResult{ArchivePath: archivePath}
	archiveSum, err := fileSHA256(archivePath)
	if err != nil {
		return nil, fmt.Errorf("read backup archive: %w", err)
	}
	res.ArchiveSHA256 = archiveSum

	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		res.Errors = append(res.Errors, "invalid gzip stream: "+err.Error())
		return res, nil
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	actualSums := make(map[string]string)
	actualSizes := make(map[string]int64)
	var manifestBytes []byte
	var expanded int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			res.Errors = append(res.Errors, "corrupt tar stream: "+err.Error())
			return res, nil
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			res.Errors = append(res.Errors, fmt.Sprintf("unsafe link archive entry %q", hdr.Name))
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := cleanArchiveEntryPath(hdr.Name)
		if !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("unsafe archive path %q", hdr.Name))
			continue
		}
		if hdr.Size < 0 || expanded+hdr.Size > maxArchiveExpandedBytes {
			res.Errors = append(res.Errors, fmt.Sprintf("archive exceeds %d byte expanded size limit", maxArchiveExpandedBytes))
			return res, nil
		}
		expanded += hdr.Size
		if clean == "manifest.json" {
			manifestBytes, err = readLimited(tr, maxManifestBytes)
			if err != nil {
				res.Errors = append(res.Errors, "failed to read manifest.json: "+err.Error())
				return res, nil
			}
			continue
		}
		h := sha256.New()
		n, err := io.Copy(h, tr)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("failed to read %s: %v", clean, err))
			return res, nil
		}
		actualSums[clean] = hex.EncodeToString(h.Sum(nil))
		actualSizes[clean] = n
	}

	if len(manifestBytes) == 0 {
		res.Errors = append(res.Errors, "missing manifest.json")
		return res, nil
	}

	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		res.Errors = append(res.Errors, "invalid manifest.json: "+err.Error())
		return res, nil
	}
	res.SchemaVersion = manifest.SchemaVersion

	expected := make(map[string]struct{}, len(manifest.Tables)+len(manifest.Uploads))
	for _, entry := range manifest.Tables {
		expected[entry.Path] = struct{}{}
		res.TablesChecked++
		sum, ok := actualSums[entry.Path]
		if !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("missing table entry %s", entry.Path))
			continue
		}
		if sum != entry.SHA256 {
			res.Errors = append(res.Errors, fmt.Sprintf("checksum mismatch for %s", entry.Path))
		}
		if actualSizes[entry.Path] != entry.Size {
			res.Errors = append(res.Errors, fmt.Sprintf("size mismatch for %s", entry.Path))
		}
	}
	for _, entry := range manifest.Uploads {
		expected[entry.Path] = struct{}{}
		res.UploadsChecked++
		sum, ok := actualSums[entry.Path]
		if !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("missing upload entry %s", entry.Path))
			continue
		}
		if sum != entry.SHA256 {
			res.Errors = append(res.Errors, fmt.Sprintf("checksum mismatch for %s", entry.Path))
		}
		if actualSizes[entry.Path] != entry.Size {
			res.Errors = append(res.Errors, fmt.Sprintf("size mismatch for %s", entry.Path))
		}
	}
	for p := range actualSums {
		if _, ok := expected[p]; !ok {
			res.Errors = append(res.Errors, fmt.Sprintf("unexpected extra entry %s", p))
		}
	}

	res.Valid = len(res.Errors) == 0
	return res, nil
}

// RestoreArchive verifies an archive and restores all business tables (and optionally uploads).
func RestoreArchive(ctx context.Context, mgr *db.Manager, uploadDir, archivePath string, opts RestoreOptions) (*RestoreResult, error) {
	start := time.Now()
	verify, err := VerifyArchive(archivePath)
	if err != nil {
		return nil, err
	}
	if !verify.Valid {
		return nil, fmt.Errorf("backup archive integrity verification failed: %s", strings.Join(verify.Errors, "; "))
	}

	restoreUploads := opts.RestoreUploads && uploadDir != ""
	var absUpload string
	if restoreUploads {
		absUpload, err = filepath.Abs(uploadDir)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(absUpload, 0o750); err != nil {
			return nil, err
		}
	}

	// Stage every archive entry to disk (bounded) instead of holding the whole archive in memory.
	staged, err := stageArchive(archivePath, absUpload, restoreUploads)
	if err != nil {
		return nil, err
	}
	defer staged.Close()

	result := &RestoreResult{
		SchemaVersion: staged.manifest.SchemaVersion,
		TableCounts:   map[string]int64{},
	}

	tx, err := mgr.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin restore tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Clear business tables in reverse FK order.
	for i := len(db.BusinessTables) - 1; i >= 0; i-- {
		tbl := db.BusinessTables[i].Name
		if _, has := staged.tables[tbl]; !has {
			continue
		}
		exists, err := db.TableExists(ctx, tx, tbl)
		if err != nil {
			return nil, err
		}
		if exists {
			if _, err := tx.Exec(ctx, "DELETE FROM "+db.QuoteIdent(tbl)); err != nil {
				return nil, fmt.Errorf("clear table %s: %w", tbl, err)
			}
		}
	}

	// Restore in parent-before-child FK order with 2-pass self-ref handling.
	for _, spec := range db.BusinessTables {
		tablePath, ok := staged.tables[spec.Name]
		if !ok {
			continue
		}
		exists, err := db.TableExists(ctx, tx, spec.Name)
		if err != nil {
			return nil, fmt.Errorf("check table %s: %w", spec.Name, err)
		}
		if !exists {
			continue
		}
		cols, err := db.TableColumns(ctx, tx, spec.Name)
		if err != nil {
			return nil, fmt.Errorf("inspect columns for %s: %w", spec.Name, err)
		}
		if len(cols) == 0 {
			continue
		}
		quotedCols := make([]string, len(cols))
		for i, c := range cols {
			quotedCols[i] = db.QuoteIdent(c)
		}
		colList := strings.Join(quotedCols, ", ")
		tblIdent := db.QuoteIdent(spec.Name)

		var selfRefUpdates []struct {
			id       string
			parentID string
		}
		var count int64
		err = forEachJSONLine(tablePath, func(line string) error {
			insertLine := line
			if spec.SelfRefColumn != "" {
				var obj map[string]any
				if err := json.Unmarshal([]byte(line), &obj); err == nil {
					if parentVal, exists := obj[spec.SelfRefColumn]; exists && parentVal != nil {
						if idVal, hasID := obj["id"].(string); hasID {
							if pStr, isStr := parentVal.(string); isStr && pStr != "" {
								selfRefUpdates = append(selfRefUpdates, struct {
									id       string
									parentID string
								}{id: idVal, parentID: pStr})
								obj[spec.SelfRefColumn] = nil
								if stripped, mErr := json.Marshal(obj); mErr == nil {
									insertLine = string(stripped)
								}
							}
						}
					}
				}
			}

			stmt := fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM json_populate_record(NULL::%s, $1::json)",
				tblIdent, colList, colList, tblIdent)
			if _, err := tx.Exec(ctx, stmt, insertLine); err != nil {
				return fmt.Errorf("restore row in %s: %w", spec.Name, err)
			}
			count++
			return nil
		})
		if err != nil {
			return nil, err
		}
		for _, upd := range selfRefUpdates {
			stmt := fmt.Sprintf("UPDATE %s SET %s = $2 WHERE id = $1",
				tblIdent, db.QuoteIdent(spec.SelfRefColumn))
			if _, err := tx.Exec(ctx, stmt, upd.id, upd.parentID); err != nil {
				return nil, fmt.Errorf("restore self-ref %s.%s: %w", spec.Name, spec.SelfRefColumn, err)
			}
		}
		if err := db.ResetTableSequences(ctx, tx, spec.Name); err != nil {
			return nil, err
		}
		result.TablesRestored++
		result.RowsRestored += count
		result.TableCounts[spec.Name] = count
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit restore tx: %w", err)
	}

	// Restore uploads safely after DB commit.
	if restoreUploads && len(staged.uploads) > 0 {
		n, err := restoreStagedUploads(absUpload, staged.uploads)
		if err != nil {
			return nil, err
		}
		result.UploadsRestored = n
	}

	result.DurationMS = time.Since(start).Milliseconds()
	return result, nil
}

// ListBackups merges backup_records metadata with on-disk .tar.gz archives.
func (s *Service) ListBackups(ctx context.Context) ([]Record, error) {
	byName := make(map[string]Record)

	// 1. Load persisted metadata if DB is reachable.
	if s.db != nil {
		rows, err := s.db.Query(ctx, `
			SELECT id, filename, trigger_type, status, size_bytes, checksum_sha256,
			       schema_version, db_node, include_uploads, upload_count,
			       table_counts, note, error_message, started_at, completed_at,
			       storage_backend, storage_bucket, storage_key
			FROM backup_records
			ORDER BY started_at DESC
			LIMIT 200
		`)
		if err != nil {
			slog.Warn("failed to query backup_records; listing on-disk archives only", "err", err)
		} else {
			defer rows.Close()
			for rows.Next() {
				var r Record
				var countsRaw []byte
				if scanErr := rows.Scan(
					&r.ID, &r.Filename, &r.TriggerType, &r.Status, &r.SizeBytes, &r.ChecksumSHA256,
					&r.SchemaVersion, &r.DBNode, &r.IncludeUploads, &r.UploadCount,
					&countsRaw, &r.Note, &r.ErrorMessage, &r.StartedAt, &r.CompletedAt,
					&r.StorageBackend, &r.StorageBucket, &r.StorageKey,
				); scanErr != nil {
					return nil, fmt.Errorf("scan backup_records row: %w", scanErr)
				}
				if r.StorageBackend == "" {
					r.StorageBackend = storage.BackendLocal
				}
				if len(countsRaw) > 0 {
					if unmarshalErr := json.Unmarshal(countsRaw, &r.TableCounts); unmarshalErr != nil {
						slog.Warn("failed to unmarshal backup table_counts", "filename", r.Filename, "err", unmarshalErr)
					}
				}
				if r.TableCounts == nil {
					r.TableCounts = map[string]int64{}
				}
				byName[r.Filename] = r
			}
			if err := rows.Err(); err != nil {
				return nil, fmt.Errorf("iterate backup_records rows: %w", err)
			}
		}
	}

	// 2. Scan local BackupDir to mark OnDisk and include orphaned archives.
	entries, err := os.ReadDir(s.opts.BackupDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if rec, ok := byName[e.Name()]; ok {
			rec.OnDisk = true
			if rec.SizeBytes == 0 {
				rec.SizeBytes = info.Size()
			}
			byName[e.Name()] = rec
		} else {
			t := info.ModTime().UTC()
			byName[e.Name()] = Record{
				Filename:       e.Name(),
				TriggerType:    inferTriggerFromFilename(e.Name()),
				Status:         StatusCompleted,
				SizeBytes:      info.Size(),
				TableCounts:    map[string]int64{},
				StartedAt:      t,
				CompletedAt:    &t,
				OnDisk:         true,
				StorageBackend: storage.BackendLocal,
			}
		}
	}

	list := make([]Record, 0, len(byName))
	for _, r := range byName {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].StartedAt.After(list[j].StartedAt)
	})
	return list, nil
}

func (s *Service) findBackupRecord(ctx context.Context, idOrFilename string) (*Record, error) {
	key := strings.TrimSpace(idOrFilename)
	if key == "" {
		return nil, errors.New("backup identifier is required")
	}
	list, err := s.ListBackups(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Filename == key || (list[i].ID != uuid.Nil && list[i].ID.String() == key) {
			cp := list[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// ResolveBackupPath safely resolves a backup ID or filename inside BackupDir.
func (s *Service) ResolveBackupPath(ctx context.Context, idOrFilename string) (string, *Record, error) {
	key := strings.TrimSpace(idOrFilename)
	if key == "" {
		return "", nil, errors.New("backup identifier is required")
	}
	matched, err := s.findBackupRecord(ctx, key)
	if err != nil {
		return "", nil, err
	}

	filename := key
	if matched != nil {
		filename = matched.Filename
	}
	if filename == "" || filename == "." || filename == ".." ||
		!strings.HasSuffix(filename, ".tar.gz") ||
		strings.Contains(filename, "..") || strings.ContainsAny(filename, `/\`) {
		return "", nil, errors.New("invalid backup filename")
	}
	full := filepath.Join(s.opts.BackupDir, filename)
	rel, err := filepath.Rel(s.opts.BackupDir, full)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "..") {
		return "", nil, errors.New("backup path escapes backup directory")
	}
	info, err := os.Lstat(full)
	if err != nil {
		return "", matched, fmt.Errorf("backup archive not found on disk: %s", filename)
	}
	if !info.Mode().IsRegular() {
		return "", matched, fmt.Errorf("backup path is not a regular archive file: %s", filename)
	}
	return full, matched, nil
}

// OpenBackup opens a backup archive stream from COS/S3 or local disk.
func (s *Service) OpenBackup(ctx context.Context, idOrFilename string) (io.ReadCloser, string, int64, *Record, error) {
	rec, err := s.findBackupRecord(ctx, idOrFilename)
	if err != nil {
		return nil, "", 0, nil, err
	}
	if rec != nil && rec.StorageBackend == storage.BackendS3 && rec.StorageKey != "" {
		if s.storage == nil {
			return nil, "", 0, rec, storage.ErrNotConfigured
		}
		ref := storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  rec.StorageBucket,
			Key:     rec.StorageKey,
		}
		rc, openErr := s.storage.OpenObject(ctx, ref)
		if openErr != nil {
			return nil, "", 0, rec, openErr
		}
		size := rec.SizeBytes
		if size <= 0 {
			if head, hErr := s.storage.HeadObject(ctx, ref); hErr == nil && head.SizeBytes > 0 {
				size = head.SizeBytes
			}
		}
		return rc, rec.Filename, size, rec, nil
	}

	full, matched, err := s.ResolveBackupPath(ctx, idOrFilename)
	if err != nil {
		return nil, "", 0, matched, err
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, "", 0, matched, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, "", 0, matched, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, "", 0, matched, fmt.Errorf("backup path is not a regular archive file: %s", filepath.Base(full))
	}
	return f, filepath.Base(full), info.Size(), matched, nil
}

// VerifyBackup validates a backup archive stored either in COS/S3 or on local disk.
func (s *Service) VerifyBackup(ctx context.Context, idOrFilename string) (*VerifyResult, error) {
	rec, err := s.findBackupRecord(ctx, idOrFilename)
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.StorageBackend == storage.BackendS3 && rec.StorageKey != "" {
		if s.storage == nil {
			return nil, storage.ErrNotConfigured
		}
		rc, openErr := s.storage.OpenObject(ctx, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  rec.StorageBucket,
			Key:     rec.StorageKey,
		})
		if openErr != nil {
			return nil, openErr
		}
		defer rc.Close()

		tmp, tmpErr := os.CreateTemp("", "infoflow-backup-verify-*.tar.gz")
		if tmpErr != nil {
			return nil, tmpErr
		}
		tmpPath := tmp.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		if _, copyErr := io.Copy(tmp, io.LimitReader(rc, maxArchiveExpandedBytes+1)); copyErr != nil {
			_ = tmp.Close()
			return nil, copyErr
		}
		if closeErr := tmp.Close(); closeErr != nil {
			return nil, closeErr
		}
		res, verifyErr := VerifyArchive(tmpPath)
		if res != nil {
			res.ArchivePath = rec.StorageKey
		}
		return res, verifyErr
	}

	full, _, err := s.ResolveBackupPath(ctx, idOrFilename)
	if err != nil {
		return nil, err
	}
	return VerifyArchive(full)
}

// DeleteBackup removes a backup archive from COS/S3 or disk and its record from backup_records.
func (s *Service) DeleteBackup(ctx context.Context, idOrFilename string) error {
	rec, err := s.findBackupRecord(ctx, idOrFilename)
	if err != nil {
		return err
	}
	if rec != nil && rec.StorageBackend == storage.BackendS3 && rec.StorageKey != "" {
		if s.storage == nil {
			return storage.ErrNotConfigured
		}
		err := s.storage.DeleteObject(ctx, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  rec.StorageBucket,
			Key:     rec.StorageKey,
		})
		if err != nil && !errors.Is(err, storage.ErrObjectNotFound) && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if s.db != nil {
			_, _ = s.db.Exec(ctx, "DELETE FROM backup_records WHERE id = $1", rec.ID)
		}
		return nil
	}
	full, matched, err := s.ResolveBackupPath(ctx, idOrFilename)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.db != nil {
		if matched != nil && matched.ID != uuid.Nil {
			_, _ = s.db.Exec(ctx, "DELETE FROM backup_records WHERE id = $1", matched.ID)
		} else {
			_, _ = s.db.Exec(ctx, "DELETE FROM backup_records WHERE filename = $1", filepath.Base(full))
		}
	}
	return nil
}

// Prune enforces RetentionCount and RetentionDays across local and COS/S3 backups,
// always keeping the single newest backup archive.
func (s *Service) Prune() ([]string, error) {
	type archiveCandidate struct {
		id      uuid.UUID
		name    string
		modTime time.Time
		backend string
		bucket  string
		key     string
	}
	var all []archiveCandidate

	if entries, err := os.ReadDir(s.opts.BackupDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			all = append(all, archiveCandidate{
				name:    e.Name(),
				modTime: info.ModTime().UTC(),
				backend: storage.BackendLocal,
			})
		}
	}

	if s.db != nil && s.db.ActivePool() != nil && s.storage != nil {
		qctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		rows, err := s.db.Query(qctx, `
			SELECT id, filename, started_at, storage_bucket, storage_key
			FROM backup_records
			WHERE storage_backend = 's3' AND status = 'completed' AND storage_key <> ''
			ORDER BY started_at DESC
		`)
		if err == nil {
			for rows.Next() {
				var c archiveCandidate
				c.backend = storage.BackendS3
				if scanErr := rows.Scan(&c.id, &c.name, &c.modTime, &c.bucket, &c.key); scanErr == nil {
					c.modTime = c.modTime.UTC()
					all = append(all, c)
				}
			}
			rows.Close()
		}
		cancel()
	}

	if len(all) <= 1 {
		return nil, nil
	}

	// Sort newest first.
	sort.Slice(all, func(i, j int) bool {
		return all[i].modTime.After(all[j].modTime)
	})

	cutoff := s.nowFn().UTC().AddDate(0, 0, -s.opts.RetentionDays)
	var deleted []string
	for i, f := range all {
		if i == 0 {
			// Never delete the single newest backup.
			continue
		}
		overCount := s.opts.RetentionCount > 0 && i >= s.opts.RetentionCount
		expired := s.opts.RetentionDays > 0 && f.modTime.Before(cutoff)
		if !overCount && !expired {
			continue
		}
		if f.backend == storage.BackendS3 {
			dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := s.storage.DeleteObject(dctx, storage.ObjectRef{
				Backend: storage.BackendS3,
				Bucket:  f.bucket,
				Key:     f.key,
			})
			if err == nil || errors.Is(err, storage.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist) {
				if s.db != nil {
					_, _ = s.db.Exec(dctx, "DELETE FROM backup_records WHERE id = $1", f.id)
				}
				deleted = append(deleted, f.name)
			}
			cancel()
		} else {
			if err := os.Remove(filepath.Join(s.opts.BackupDir, f.name)); err == nil {
				deleted = append(deleted, f.name)
			}
		}
	}
	return deleted, nil
}

// Summary returns a compact backup status summary for dashboards and periodic reports.
func (s *Service) Summary() Summary {
	sum := Summary{
		Enabled:        s.opts.Enabled,
		BackupDir:      s.opts.BackupDir,
		RetentionCount: s.opts.RetentionCount,
		RetentionDays:  s.opts.RetentionDays,
	}
	if s.opts.Interval > 0 {
		sum.Interval = s.opts.Interval.String()
	}
	if s.opts.Jitter > 0 {
		sum.Jitter = s.opts.Jitter.String()
	}

	if entries, err := os.ReadDir(s.opts.BackupDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
				continue
			}
			if info, err := e.Info(); err == nil {
				sum.TotalArchives++
				sum.TotalSizeBytes += info.Size()
			}
		}
	}

	if s.db != nil && s.db.ActivePool() != nil {
		qctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var s3Count int64
		var s3Bytes int64
		if err := s.db.QueryRow(qctx, `
			SELECT COUNT(*), COALESCE(SUM(size_bytes), 0)
			FROM backup_records
			WHERE storage_backend = 's3' AND status = 'completed'
		`).Scan(&s3Count, &s3Bytes); err == nil {
			sum.TotalArchives += int(s3Count)
			sum.TotalSizeBytes += s3Bytes
		}
		cancel()
	}

	if extCount := s.countExternalObjects(context.Background()); extCount > 0 {
		sum.ExternalS3Count = extCount
		sum.ExternalS3Notice = fmt.Sprintf("%d object(s) stored in external S3/COS are not included in local backup archives", extCount)
	}

	s.stateMu.RLock()
	sum.LastBackupAt = s.lastBackupAt
	sum.LastStatus = s.lastStatus
	sum.LastFilename = s.lastFilename
	sum.LastError = s.lastError
	s.stateMu.RUnlock()
	return sum
}

func inferTriggerFromFilename(name string) string {
	for _, tr := range []string{TriggerPreMigration, TriggerScheduled, TriggerManual, TriggerCLI} {
		if strings.Contains(name, "-"+tr+".tar.gz") {
			return tr
		}
	}
	return TriggerManual
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Limits applied while reading untrusted archives. Variables so tests can lower them.
var (
	maxManifestBytes        int64 = 64 << 20
	maxArchiveExpandedBytes int64 = 64 << 30
	maxJSONLRowBytes              = 256 << 20
)

// readLimited reads at most max bytes from r and fails if the stream is larger.
func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("entry exceeds %d byte limit", max)
	}
	return data, nil
}

// addFileToTar streams a regular file into tw while hashing it. It returns (nil, nil) when the
// path is not a regular file (symlink, device, socket, fifo) so callers can skip it.
func addFileToTar(tw *tar.Writer, p, entryPath, name string, modTime time.Time) (*ManifestEntry, error) {
	linfo, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Guard against a regular file being swapped for a symlink/special file between Lstat and Open.
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, nil
	}
	size := finfo.Size()
	hdr := &tar.Header{Name: entryPath, Mode: 0o640, Size: size, ModTime: modTime}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(f, size))
	if err != nil {
		return nil, err
	}
	if n != size {
		return nil, fmt.Errorf("upload %s changed while archiving", name)
	}
	return &ManifestEntry{
		Name:   name,
		Path:   entryPath,
		Size:   size,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// stagedArchive holds archive entries extracted to a private temp directory.
type stagedArchive struct {
	dir      string
	manifest Manifest
	tables   map[string]string // table name -> staged .jsonl path
	uploads  map[string]string // relative upload path -> staged file path
}

func (s *stagedArchive) Close() {
	if s != nil && s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
}

// stageArchive streams a verified archive into stageRoot (or the OS temp dir when empty),
// enforcing per-entry and total size limits and rejecting unsafe entries.
func stageArchive(archivePath, stageRoot string, wantUploads bool) (*stagedArchive, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gzr.Close()

	dir, err := os.MkdirTemp(stageRoot, ".infoflow-restore-*")
	if err != nil {
		return nil, fmt.Errorf("create restore staging dir: %w", err)
	}
	st := &stagedArchive{
		dir:     dir,
		tables:  map[string]string{},
		uploads: map[string]string{},
	}
	ok := false
	defer func() {
		if !ok {
			st.Close()
		}
	}()

	tr := tar.NewReader(gzr)
	var expanded int64
	seq := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("unsafe link archive entry %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, okPath := cleanArchiveEntryPath(hdr.Name)
		if !okPath {
			return nil, fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		if hdr.Size < 0 || expanded+hdr.Size > maxArchiveExpandedBytes {
			return nil, fmt.Errorf("archive exceeds %d byte expanded size limit", maxArchiveExpandedBytes)
		}
		expanded += hdr.Size

		switch {
		case clean == "manifest.json":
			if hdr.Size > maxManifestBytes {
				return nil, fmt.Errorf("manifest.json exceeds %d byte limit", maxManifestBytes)
			}
			data, err := readLimited(tr, maxManifestBytes)
			if err != nil {
				return nil, fmt.Errorf("read manifest.json: %w", err)
			}
			if err := json.Unmarshal(data, &st.manifest); err != nil {
				return nil, fmt.Errorf("parse manifest.json: %w", err)
			}
		case strings.HasPrefix(clean, "database/") && strings.HasSuffix(clean, ".jsonl"):
			tbl := strings.TrimSuffix(strings.TrimPrefix(clean, "database/"), ".jsonl")
			seq++
			dst := filepath.Join(dir, fmt.Sprintf("t%06d.jsonl", seq))
			if err := copyEntryToFile(dst, tr, hdr.Size); err != nil {
				return nil, fmt.Errorf("stage table %s: %w", tbl, err)
			}
			st.tables[tbl] = dst
		case wantUploads && strings.HasPrefix(clean, "uploads/"):
			rel := strings.TrimPrefix(clean, "uploads/")
			seq++
			dst := filepath.Join(dir, fmt.Sprintf("u%06d.bin", seq))
			if err := copyEntryToFile(dst, tr, hdr.Size); err != nil {
				return nil, fmt.Errorf("stage upload %s: %w", rel, err)
			}
			st.uploads[rel] = dst
		}
	}
	ok = true
	return st, nil
}

func copyEntryToFile(dst string, r io.Reader, size int64) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, size))
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// forEachJSONLine calls fn for every non-empty line of a JSONL file without loading it entirely.
func forEachJSONLine(path string, fn func(line string) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxJSONLRowBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if err := fn(line); err != nil {
			return err
		}
	}
	return sc.Err()
}

// restoreStagedUploads copies staged upload files under root without following symlinks:
// every existing path component must be a real directory and the final target, if present,
// must be a regular file. Files are written to a temp file and renamed into place.
func restoreStagedUploads(root string, uploads map[string]string) (int, error) {
	restored := 0
	for rel, src := range uploads {
		target := filepath.Join(root, filepath.FromSlash(rel))
		check, err := filepath.Rel(root, target)
		if err != nil || check == "." || strings.HasPrefix(check, "..") || filepath.IsAbs(check) {
			return restored, fmt.Errorf("upload restore path escapes root: %s", rel)
		}
		parent := filepath.Dir(target)
		if err := mkdirAllNoSymlink(root, parent); err != nil {
			return restored, fmt.Errorf("prepare upload dir for %s: %w", rel, err)
		}
		if info, err := os.Lstat(target); err == nil {
			if !info.Mode().IsRegular() {
				return restored, fmt.Errorf("refusing to overwrite non-regular upload target: %s", rel)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return restored, err
		}
		if err := copyFileAtomic(src, parent, target); err != nil {
			return restored, fmt.Errorf("restore upload %s: %w", rel, err)
		}
		restored++
	}
	return restored, nil
}

// mkdirAllNoSymlink creates dir (which must be inside root) one segment at a time,
// failing if any existing segment is a symlink or not a directory.
func mkdirAllNoSymlink(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("path escapes root: %s", dir)
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("unsafe non-directory path component: %s", cur)
			}
		case errors.Is(err, os.ErrNotExist):
			if err := os.Mkdir(cur, 0o750); err != nil {
				return err
			}
		default:
			return err
		}
	}
	return nil
}

func copyFileAtomic(src, dir, target string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".restore-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o640); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
