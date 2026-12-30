package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/infoflow/infoflow/backend/internal/telemetry"
	"github.com/jackc/pgx/v5"
)

// Handler exposes protected operational endpoints under /api/v1/admin/*.
type Handler struct {
	db                      *db.Manager
	redis                   *redisx.Client
	backup                  *backup.Service
	reporter                *telemetry.Reporter
	ota                     *ota.Service
	storage                 storage.Service
	localStorage            storage.LocalObjectAccess
	signingSecretPersistent bool
	maxUploadBytes          int64
	migration               *migrationRunner
}

// NewHandler constructs an admin operations Handler.
func NewHandler(dbMgr *db.Manager, rdb *redisx.Client, backupSvc *backup.Service, reporter *telemetry.Reporter) *Handler {
	return &Handler{
		db:        dbMgr,
		redis:     rdb,
		backup:    backupSvc,
		reporter:  reporter,
		migration: newMigrationRunner(),
	}
}

// WithOTA attaches the sub-node agent OTA service.
func (h *Handler) WithOTA(svc *ota.Service) *Handler {
	h.ota = svc
	return h
}

// WithStorage attaches the unified object storage service, local file reader for migrations,
// and whether INFOFLOW_SIGNING_SECRET is explicitly persisted in the environment.
func (h *Handler) WithStorage(svc storage.Service, local storage.LocalObjectAccess, signingSecretPersistent bool) *Handler {
	h.storage = svc
	h.localStorage = local
	h.signingSecretPersistent = signingSecretPersistent
	return h
}

// WithMaxUploadBytes sets the attachment max upload size passed to background migrations.
func (h *Handler) WithMaxUploadBytes(maxBytes int64) *Handler {
	h.maxUploadBytes = maxBytes
	return h
}

// Overview returns a consolidated health and ops snapshot.
func (h *Handler) Overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var migStatus *db.MigrationStatusReport
	if activePool := h.db.ActivePool(); activePool != nil {
		if st, err := db.GetMigrationStatus(ctx, activePool); err == nil {
			migStatus = st
		}
	}
	var backupSummary backup.Summary
	if h.backup != nil {
		backupSummary = h.backup.Summary()
	}
	var live telemetry.SystemReport
	if h.reporter != nil {
		live = h.reporter.LiveSnapshot(ctx)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"database":   h.db.Status(),
		"redis":      h.redis.Stats(),
		"migrations": migStatus,
		"backup":     backupSummary,
		"runtime":    live.Runtime,
		"http":       live.HTTP,
		"logs":       live.Logs,
		"entities":   live.Entities,
	})
}

// Migrations returns current migration state, checksum status, and recent execution history.
func (h *Handler) Migrations(w http.ResponseWriter, r *http.Request) {
	pool := h.db.ActivePool()
	if pool == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("no active database pool available"))
		return
	}
	report, err := db.GetMigrationStatus(r.Context(), pool)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, report)
}

// DBStatus returns dual-database cluster health and failover history.
func (h *Handler) DBStatus(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, h.db.Status())
}

type failoverRequest struct {
	Target string `json:"target"`
	Force  bool   `json:"force"`
}

// DBFailover performs a manual switchover to primary or secondary.
func (h *Handler) DBFailover(w http.ResponseWriter, r *http.Request) {
	var req failoverRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	target := db.NodeRole(strings.ToLower(strings.TrimSpace(req.Target)))
	if target != db.RolePrimary && target != db.RoleSecondary {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET", "target must be 'primary' or 'secondary'"))
		return
	}
	if err := h.db.SwitchTo(r.Context(), target, req.Force); err != nil {
		httpx.WriteError(w, httpx.Conflict("SWITCHOVER_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.db.Status())
}

// DBSync triggers an immediate logical snapshot sync to the standby database.
func (h *Handler) DBSync(w http.ResponseWriter, r *http.Request) {
	report, err := h.db.SyncStandby(r.Context())
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("SYNC_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, report)
}

// ListBackups lists backup records merged with on-disk archives.
func (h *Handler) ListBackups(w http.ResponseWriter, r *http.Request) {
	if h.backup == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("backup service unavailable"))
		return
	}
	list, err := h.backup.ListBackups(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

type createBackupRequest struct {
	Note           string `json:"note"`
	IncludeUploads *bool  `json:"include_uploads"`
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	_ = r.Body.Close()
	if err != nil {
		return httpx.BadRequest("INVALID_JSON", "failed to read request body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if dec.More() {
		return httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

// CreateBackup triggers an immediate ad-hoc backup archive.
func (h *Handler) CreateBackup(w http.ResponseWriter, r *http.Request) {
	if h.backup == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("backup service unavailable"))
		return
	}
	var req createBackupRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.backup.CreateBackup(r.Context(), backup.CreateOptions{
		Trigger:        backup.TriggerManual,
		Note:           req.Note,
		IncludeUploads: req.IncludeUploads,
	})
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("BACKUP_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, rec)
}

// VerifyBackup validates the SHA-256 integrity of a stored backup archive.
func (h *Handler) VerifyBackup(w http.ResponseWriter, r *http.Request) {
	if h.backup == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("backup service unavailable"))
		return
	}
	backupID := chi.URLParam(r, "backupId")
	full, _, err := h.backup.ResolveBackupPath(r.Context(), backupID)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_BACKUP", err.Error()))
		return
	}
	res, err := backup.VerifyArchive(full)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// DownloadBackup streams a .tar.gz backup archive safely as an attachment.
func (h *Handler) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	if h.backup == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("backup service unavailable"))
		return
	}
	backupID := chi.URLParam(r, "backupId")
	full, _, err := h.backup.ResolveBackupPath(r.Context(), backupID)
	if err != nil {
		httpx.WriteError(w, httpx.NotFound(err.Error()))
		return
	}
	f, err := os.Open(full)
	if err != nil {
		httpx.WriteError(w, httpx.NotFound("backup file not found"))
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !info.Mode().IsRegular() {
		httpx.WriteError(w, httpx.NotFound("backup file not found"))
		return
	}
	name := filepath.Base(full)
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if cd == "" {
		cd = "attachment"
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", cd)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// DeleteBackup removes a backup archive and its database record.
func (h *Handler) DeleteBackup(w http.ResponseWriter, r *http.Request) {
	if h.backup == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("backup service unavailable"))
		return
	}
	backupID := chi.URLParam(r, "backupId")
	if err := h.backup.DeleteBackup(r.Context(), backupID); err != nil {
		httpx.WriteError(w, httpx.BadRequest("DELETE_FAILED", err.Error()))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// LiveMetrics returns the non-resetting real-time metrics, log stats, and infra snapshot.
func (h *Handler) LiveMetrics(w http.ResponseWriter, r *http.Request) {
	if h.reporter == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("telemetry reporter unavailable"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.reporter.LiveSnapshot(r.Context()))
}

// ListReports returns paginated historical system reports.
func (h *Handler) ListReports(w http.ResponseWriter, r *http.Request) {
	if h.reporter == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("telemetry reporter unavailable"))
		return
	}
	limit, offset := httpx.ParsePagination(r, 20, 100)
	list, total, err := h.reporter.ListReports(r.Context(), limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, total, limit, offset)
}

// GetReport returns a persisted report as JSON (or text/markdown when ?format=markdown).
func (h *Handler) GetReport(w http.ResponseWriter, r *http.Request) {
	if h.reporter == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("telemetry reporter unavailable"))
		return
	}
	reportID, err := httpx.ParseUUIDParam(r, "reportId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rep, err := h.reporter.GetReport(r.Context(), reportID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("report not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if strings.EqualFold(r.URL.Query().Get("format"), "markdown") {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(rep.SummaryMarkdown))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

// GenerateReport creates, saves, and dispatches an immediate operational report.
func (h *Handler) GenerateReport(w http.ResponseWriter, r *http.Request) {
	if h.reporter == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("telemetry reporter unavailable"))
		return
	}
	rep, err := h.reporter.GenerateAndDispatch(r.Context(), telemetry.ReportTriggerManual, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, rep)
}

// AgentOTAStatus returns sub-node agent OTA status and settings.
func (h *Handler) AgentOTAStatus(w http.ResponseWriter, r *http.Request) {
	if h.ota == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.ota.Status(r.Context()))
}

// UpdateAgentOTASettings persists sub-node agent OTA settings.
func (h *Handler) UpdateAgentOTASettings(w http.ResponseWriter, r *http.Request) {
	if h.ota == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	var patch ota.SettingsPatch
	if err := httpx.DecodeJSON(r, &patch); err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	updated, err := h.ota.SaveSettings(r.Context(), &p.UserID, patch)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_OTA_SETTINGS", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// CheckAgentOTA triggers an immediate check against the configured release source.
func (h *Handler) CheckAgentOTA(w http.ResponseWriter, r *http.Request) {
	if h.ota == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	snap, err := h.ota.CheckNow(r.Context())
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("OTA_CHECK_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, snap)
}

type adminSyncAgentRequest struct {
	DispatchOnline bool `json:"dispatch_online"`
}

// SyncAgentReleases downloads verified linux agent binaries and imports them into node_releases.
func (h *Handler) SyncAgentReleases(w http.ResponseWriter, r *http.Request) {
	if h.ota == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	var req adminSyncAgentRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	syncCtx := r.Context()
	if host := strings.TrimSpace(r.Host); host != "" {
		scheme := "http"
		if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto == "https" || proto == "http" {
			scheme = proto
		} else if r.TLS != nil {
			scheme = "https"
		}
		syncCtx = ota.WithPublicURL(syncCtx, scheme+"://"+host)
	}
	res, err := h.ota.SyncAgents(syncCtx, req.DispatchOnline, &p.UserID)
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("OTA_SYNC_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
