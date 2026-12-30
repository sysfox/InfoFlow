package backup

import (
	"archive/tar"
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
		OnDisk:         true,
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

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return fail(fmt.Errorf("finalize backup file: %w", err))
	}

	info, err := os.Stat(finalPath)
	if err != nil {
		return fail(fmt.Errorf("stat backup file: %w", err))
	}
	archiveSum, err := fileSHA256(finalPath)
	if err != nil {
		return fail(fmt.Errorf("checksum backup file: %w", err))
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
	_, err := s.db.Exec(persistCtx, `
		INSERT INTO backup_records (
			id, filename, trigger_type, status, size_bytes, checksum_sha256,
			schema_version, db_node, include_uploads, upload_count,
			table_counts, note, error_message, started_at, completed_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (id) DO UPDATE SET
			status = EXCLUDED.status,
			size_bytes = EXCLUDED.size_bytes,
			checksum_sha256 = EXCLUDED.checksum_sha256,
			schema_version = EXCLUDED.schema_version,
			upload_count = EXCLUDED.upload_count,
			table_counts = EXCLUDED.table_counts,
			error_message = EXCLUDED.error_message,
			completed_at = EXCLUDED.completed_at
	`, rec.ID, rec.Filename, rec.TriggerType, rec.Status, rec.SizeBytes, rec.ChecksumSHA256,
		rec.SchemaVersion, rec.DBNode, rec.IncludeUploads, rec.UploadCount,
		countsJSON, rec.Note, rec.ErrorMessage, rec.StartedAt, rec.CompletedAt)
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
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		entryPath := path.Join("uploads", relSlash)
		if err := writeTarBytes(tw, entryPath, data, modTime); err != nil {
			return err
		}
		entries = append(entries, ManifestEntry{
			Name:   relSlash,
			Path:   entryPath,
			Size:   int64(len(data)),
			SHA256: sha256Hex(data),
		})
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
		if clean == "manifest.json" {
			manifestBytes, err = io.ReadAll(tr)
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

	tr := tar.NewReader(gzr)
	tableData := make(map[string][]byte)
	uploadData := make(map[string][]byte)
	var manifest Manifest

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
		clean, ok := cleanArchiveEntryPath(hdr.Name)
		if !ok {
			return nil, fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		switch {
		case clean == "manifest.json":
			if err := json.Unmarshal(data, &manifest); err != nil {
				return nil, fmt.Errorf("parse manifest.json: %w", err)
			}
		case strings.HasPrefix(clean, "database/") && strings.HasSuffix(clean, ".jsonl"):
			tbl := strings.TrimSuffix(strings.TrimPrefix(clean, "database/"), ".jsonl")
			tableData[tbl] = data
		case strings.HasPrefix(clean, "uploads/"):
			rel := strings.TrimPrefix(clean, "uploads/")
			uploadData[rel] = data
		}
	}

	result := &RestoreResult{
		SchemaVersion: manifest.SchemaVersion,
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
		if _, has := tableData[tbl]; !has {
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
		raw, ok := tableData[spec.Name]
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
		for _, lineBytes := range bytes.Split(raw, []byte{'\n'}) {
			line := strings.TrimSpace(string(lineBytes))
			if line == "" {
				continue
			}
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
				return nil, fmt.Errorf("restore row in %s: %w", spec.Name, err)
			}
			count++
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
	if opts.RestoreUploads && uploadDir != "" && len(uploadData) > 0 {
		absUpload, err := filepath.Abs(uploadDir)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(absUpload, 0o750); err != nil {
			return nil, err
		}
		for rel, data := range uploadData {
			target := filepath.Join(absUpload, filepath.FromSlash(rel))
			check, err := filepath.Rel(absUpload, target)
			if err != nil || strings.HasPrefix(check, "..") {
				return nil, fmt.Errorf("upload restore path escapes root: %s", rel)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return nil, err
			}
			if err := os.WriteFile(target, data, 0o640); err != nil {
				return nil, err
			}
			result.UploadsRestored++
		}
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
			       table_counts, note, error_message, started_at, completed_at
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
				); scanErr != nil {
					return nil, fmt.Errorf("scan backup_records row: %w", scanErr)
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
				Filename:    e.Name(),
				TriggerType: inferTriggerFromFilename(e.Name()),
				Status:      StatusCompleted,
				SizeBytes:   info.Size(),
				TableCounts: map[string]int64{},
				StartedAt:   t,
				CompletedAt: &t,
				OnDisk:      true,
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

// ResolveBackupPath safely resolves a backup ID or filename inside BackupDir.
func (s *Service) ResolveBackupPath(ctx context.Context, idOrFilename string) (string, *Record, error) {
	key := strings.TrimSpace(idOrFilename)
	if key == "" {
		return "", nil, errors.New("backup identifier is required")
	}

	list, err := s.ListBackups(ctx)
	if err != nil {
		return "", nil, err
	}
	var matched *Record
	for i := range list {
		if list[i].Filename == key || (list[i].ID != uuid.Nil && list[i].ID.String() == key) {
			cp := list[i]
			matched = &cp
			break
		}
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

// DeleteBackup removes a backup archive from disk and its record from backup_records.
func (s *Service) DeleteBackup(ctx context.Context, idOrFilename string) error {
	full, rec, err := s.ResolveBackupPath(ctx, idOrFilename)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.db != nil {
		if rec != nil && rec.ID != uuid.Nil {
			_, _ = s.db.Exec(ctx, "DELETE FROM backup_records WHERE id = $1", rec.ID)
		} else {
			_, _ = s.db.Exec(ctx, "DELETE FROM backup_records WHERE filename = $1", filepath.Base(full))
		}
	}
	return nil
}

// Prune enforces RetentionCount and RetentionDays, always keeping the newest backup archive.
func (s *Service) Prune() ([]string, error) {
	entries, err := os.ReadDir(s.opts.BackupDir)
	if err != nil {
		return nil, err
	}
	type diskBackup struct {
		name    string
		modTime time.Time
	}
	var files []diskBackup
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, diskBackup{name: e.Name(), modTime: info.ModTime().UTC()})
	}
	if len(files) <= 1 {
		return nil, nil
	}

	// Sort newest first.
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})

	cutoff := s.nowFn().UTC().AddDate(0, 0, -s.opts.RetentionDays)
	var deleted []string
	for i, f := range files {
		if i == 0 {
			// Never delete the single newest backup.
			continue
		}
		overCount := s.opts.RetentionCount > 0 && i >= s.opts.RetentionCount
		expired := s.opts.RetentionDays > 0 && f.modTime.Before(cutoff)
		if overCount || expired {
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
