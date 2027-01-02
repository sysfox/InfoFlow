package telemetry

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/redisx"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

const (
	ReportTriggerScheduled = "scheduled"
	ReportTriggerManual    = "manual"
	ReportTriggerCLI       = "cli"

	staleRunningTimeout = 15 * time.Minute
)

// RuntimeStats summarizes Go runtime and realtime stream metrics.
type RuntimeStats struct {
	UptimeSeconds int64   `json:"uptime_seconds"`
	Goroutines    int     `json:"goroutines"`
	HeapAllocMB   float64 `json:"heap_alloc_mb"`
	SysMB         float64 `json:"sys_mb"`
	NumGC         uint32  `json:"num_gc"`
	ActiveSSE     int64   `json:"active_sse"`
}

// UserStats summarizes instance user account metrics.
type UserStats struct {
	Total        int64 `json:"total"`
	Active       int64 `json:"active"`
	Disabled     int64 `json:"disabled"`
	NewInPeriod  int64 `json:"new_in_period"`
	SystemAdmins int64 `json:"system_admins"`
}

// EntityCounts summarizes high-level business entity volumes and period deltas.
type EntityCounts struct {
	Users                   int64 `json:"users"`
	Workspaces              int64 `json:"workspaces"`
	Projects                int64 `json:"projects"`
	Issues                  int64 `json:"issues"`
	Pages                   int64 `json:"pages"`
	Attachments             int64 `json:"attachments"`
	WorkspacesNewInPeriod   int64 `json:"workspaces_new_in_period"`
	ProjectsNewInPeriod     int64 `json:"projects_new_in_period"`
	IssuesCreatedInPeriod   int64 `json:"issues_created_in_period"`
	IssuesCompletedInPeriod int64 `json:"issues_completed_in_period"`
	IssuesOpen              int64 `json:"issues_open"`
	PagesUpdatedInPeriod    int64 `json:"pages_updated_in_period"`
	StorageBytes            int64 `json:"storage_bytes"`
}

// InfraStats summarizes managed nodes, 3D printers, compute jobs, and alert activity.
type InfraStats struct {
	NodesTotal                 int64 `json:"nodes_total"`
	NodesOnline                int64 `json:"nodes_online"`
	NodesOffline               int64 `json:"nodes_offline"`
	NodesRevoked               int64 `json:"nodes_revoked"`
	ComputeNodesTotal          int64 `json:"compute_nodes_total"`
	ComputeNodesOnline         int64 `json:"compute_nodes_online"`
	PrintersTotal              int64 `json:"printers_total"`
	PrintersOnline             int64 `json:"printers_online"`
	PrintersOffline            int64 `json:"printers_offline"`
	PrintersPrinting           int64 `json:"printers_printing"`
	PrintersError              int64 `json:"printers_error"`
	NodeTaskRunsInPeriod       int64 `json:"node_task_runs_in_period"`
	NodeTaskRunsFailedInPeriod int64 `json:"node_task_runs_failed_in_period"`
	ComputeJobsInPeriod        int64 `json:"compute_jobs_in_period"`
	ComputeJobsSucceeded       int64 `json:"compute_jobs_succeeded_in_period"`
	ComputeJobsFailed          int64 `json:"compute_jobs_failed_in_period"`
	AlertEventsFiring          int64 `json:"alert_events_firing"`
	AlertEventsInPeriod        int64 `json:"alert_events_in_period"`
}

// ActionCount represents an aggregated action volume in system_logs.
type ActionCount struct {
	Action string `json:"action"`
	Count  int64  `json:"count"`
}

// SystemLogReportStats summarizes persisted system_logs rows within the report window.
type SystemLogReportStats struct {
	TotalInPeriod int64         `json:"total_in_period"`
	Info          int64         `json:"info"`
	Warn          int64         `json:"warn"`
	Error         int64         `json:"error"`
	Security      int64         `json:"security"`
	FailedAuth    int64         `json:"failed_auth"`
	RateLimited   int64         `json:"rate_limited"`
	TopActions    []ActionCount `json:"top_actions"`
}

// SystemReport is the complete operational report payload for a time window.
type SystemReport struct {
	PeriodStart    time.Time            `json:"period_start"`
	PeriodEnd      time.Time            `json:"period_end"`
	HTTP           HTTPMetricsSnapshot  `json:"http"`
	Logs           LogStatsSnapshot     `json:"logs"`
	Runtime        RuntimeStats         `json:"runtime"`
	Database       db.ClusterStatus     `json:"database"`
	Users          UserStats            `json:"users"`
	Entities       EntityCounts         `json:"entities"`
	Infrastructure InfraStats           `json:"infrastructure"`
	SystemLogs     SystemLogReportStats `json:"system_logs"`
	Redis          redisx.Stats         `json:"redis"`
	Backup         backup.Summary       `json:"backup"`
}

// StoredReport represents a persisted report row returned via API/CLI.
type StoredReport struct {
	ID              uuid.UUID    `json:"id"`
	Title           string       `json:"title"`
	PeriodType      string       `json:"period_type"`
	PeriodKey       string       `json:"period_key,omitempty"`
	TriggerType     string       `json:"trigger_type"`
	Status          string       `json:"status"`
	ErrorMessage    string       `json:"error_message,omitempty"`
	GeneratedBy     *uuid.UUID   `json:"generated_by,omitempty"`
	PeriodStart     time.Time    `json:"period_start"`
	PeriodEnd       time.Time    `json:"period_end"`
	SummaryMarkdown string       `json:"summary_markdown"`
	Payload         SystemReport `json:"payload"`
	WebhookStatus   string       `json:"webhook_status"`
	WebhookError    string       `json:"webhook_error,omitempty"`
	StorageBackend  string       `json:"storage_backend,omitempty"`
	StorageBucket   string       `json:"storage_bucket,omitempty"`
	StorageKeyMD    string       `json:"storage_key_md,omitempty"`
	StorageKeyJSON  string       `json:"storage_key_json,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
}

// ReportOptions configures periodic reporting, disk output, and webhook delivery.
type ReportOptions struct {
	Enabled       bool
	Interval      time.Duration
	ReportDir     string
	WebhookURL    string
	WebhookSecret string
}

// Reporter coordinates periodic statistics aggregation, persistence, Markdown rendering, and webhook dispatch.
type Reporter struct {
	opts       ReportOptions
	logStats   *LogStats
	httpCol    *HTTPCollector
	db         *db.Manager
	redis      *redisx.Client
	backupSvc  *backup.Service
	storage    storage.Service
	sseCountFn func() int64
	startedAt  time.Time
	httpClient *http.Client

	mu            sync.Mutex
	periodStart   time.Time
	manualRunning atomic.Bool
}

// NewReporter constructs a Reporter instance.
func NewReporter(
	opts ReportOptions,
	logStats *LogStats,
	httpCol *HTTPCollector,
	dbMgr *db.Manager,
	rdb *redisx.Client,
	backupSvc *backup.Service,
	sseCountFn func() int64,
) *Reporter {
	now := time.Now().UTC()
	if opts.ReportDir != "" {
		if abs, err := filepath.Abs(opts.ReportDir); err == nil {
			opts.ReportDir = abs
		}
		_ = os.MkdirAll(opts.ReportDir, 0o750)
	}
	return &Reporter{
		opts:        opts,
		logStats:    logStats,
		httpCol:     httpCol,
		db:          dbMgr,
		redis:       rdb,
		backupSvc:   backupSvc,
		sseCountFn:  sseCountFn,
		startedAt:   now,
		periodStart: now,
		httpClient:  &http.Client{Timeout: 5 * time.Second},
	}
}

type reportUsageProvider struct {
	db *db.Manager
}

func (p reportUsageProvider) Name() string { return "reports" }

func (p reportUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil || p.db.ActivePool() == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM system_reports
		WHERE storage_backend = 's3' AND ($1 = '' OR storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

// WithStorage attaches the unified object storage service so generated system report
// artifacts (.md and .json) are uploaded to COS/S3 when enabled.
func (r *Reporter) WithStorage(svc storage.Service) *Reporter {
	r.storage = svc
	if svc != nil {
		svc.RegisterUsageProvider(reportUsageProvider{db: r.db})
	}
	return r
}

func (r *Reporter) deleteReportObjects(ctx context.Context, backend, bucket, keyMD, keyJSON string) {
	if backend != storage.BackendS3 || r.storage == nil {
		return
	}
	for _, key := range []string{keyMD, keyJSON} {
		if key == "" {
			continue
		}
		if err := r.storage.DeleteObject(ctx, storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  bucket,
			Key:     key,
		}); err != nil && !errors.Is(err, storage.ErrObjectNotFound) && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("failed to delete system report object from COS", "key", key, "err", err)
		}
	}
}

func (r *Reporter) collectForWindow(ctx context.Context, start, end time.Time, resetWindow bool) SystemReport {
	now := time.Now().UTC()
	if end.IsZero() {
		end = now
	}
	if start.IsZero() {
		r.mu.Lock()
		start = r.periodStart
		if resetWindow {
			r.periodStart = now
		}
		r.mu.Unlock()
	} else if resetWindow {
		r.mu.Lock()
		r.periodStart = now
		r.mu.Unlock()
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	var sseCount int64
	if r.sseCountFn != nil {
		sseCount = r.sseCountFn()
	}

	rep := SystemReport{
		PeriodStart: start.UTC(),
		PeriodEnd:   end.UTC(),
		HTTP:        r.httpCol.Snapshot(resetWindow),
		Logs:        r.logStats.Snapshot(resetWindow),
		Runtime: RuntimeStats{
			UptimeSeconds: int64(now.Sub(r.startedAt).Seconds()),
			Goroutines:    runtime.NumGoroutine(),
			HeapAllocMB:   round2(float64(mem.HeapAlloc) / (1024 * 1024)),
			SysMB:         round2(float64(mem.Sys) / (1024 * 1024)),
			NumGC:         mem.NumGC,
			ActiveSSE:     sseCount,
		},
		SystemLogs: SystemLogReportStats{
			TopActions: []ActionCount{},
		},
		Redis: r.redis.Stats(),
	}
	if r.db != nil && r.db.ActivePool() != nil {
		rep.Database = r.db.Status()
		rep.Users = queryUserStats(ctx, r.db, start, end)
		rep.Entities = queryEntityCounts(ctx, r.db, start, end)
		rep.Infrastructure = queryInfraStats(ctx, r.db, start, end)
		rep.SystemLogs = querySystemLogStats(ctx, r.db, start, end)
	}
	if r.backupSvc != nil {
		rep.Backup = r.backupSvc.Summary()
	}
	return rep
}

func (r *Reporter) collect(ctx context.Context, resetWindow bool) SystemReport {
	return r.collectForWindow(ctx, time.Time{}, time.Time{}, resetWindow)
}

func queryUserStats(ctx context.Context, mgr *db.Manager, start, end time.Time) UserStats {
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var u UserStats
	err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE is_active = TRUE),
			COUNT(*) FILTER (WHERE is_active = FALSE),
			COUNT(*) FILTER (WHERE created_at >= $1 AND created_at < $2),
			COUNT(*) FILTER (WHERE is_system_admin = TRUE AND is_active = TRUE)
		FROM users
	`, start.UTC(), end.UTC()).Scan(&u.Total, &u.Active, &u.Disabled, &u.NewInPeriod, &u.SystemAdmins)
	if err != nil {
		slog.Warn("report queryUserStats failed", "err", err)
	}
	return u
}

func queryEntityCounts(ctx context.Context, mgr *db.Manager, start, end time.Time) EntityCounts {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var c EntityCounts
	s, e := start.UTC(), end.UTC()
	err := mgr.QueryRow(qctx, `
		SELECT
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM workspaces),
			(SELECT COUNT(*) FROM projects),
			(SELECT COUNT(*) FROM issues),
			(SELECT COUNT(*) FROM pages),
			(SELECT COUNT(*) FROM attachments),
			(SELECT COUNT(*) FROM workspaces WHERE created_at >= $1 AND created_at < $2),
			(SELECT COUNT(*) FROM projects WHERE created_at >= $1 AND created_at < $2),
			(SELECT COUNT(*) FROM issues WHERE created_at >= $1 AND created_at < $2),
			(SELECT COUNT(*) FROM issues i JOIN states st ON st.id = i.state_id
			  WHERE st.state_group = 'completed' AND i.updated_at >= $1 AND i.updated_at < $2),
			(SELECT COUNT(*) FROM issues i JOIN states st ON st.id = i.state_id
			  WHERE st.state_group NOT IN ('completed', 'cancelled')),
			(SELECT COUNT(*) FROM pages WHERE updated_at >= $1 AND updated_at < $2),
			(SELECT COALESCE(SUM(size_bytes), 0) FROM attachments)
	`, s, e).Scan(
		&c.Users, &c.Workspaces, &c.Projects, &c.Issues, &c.Pages, &c.Attachments,
		&c.WorkspacesNewInPeriod, &c.ProjectsNewInPeriod, &c.IssuesCreatedInPeriod,
		&c.IssuesCompletedInPeriod, &c.IssuesOpen, &c.PagesUpdatedInPeriod, &c.StorageBytes,
	)
	if err != nil {
		slog.Warn("report queryEntityCounts failed", "err", err)
	}
	return c
}

func queryInfraStats(ctx context.Context, mgr *db.Manager, start, end time.Time) InfraStats {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var st InfraStats
	s, e := start.UTC(), end.UTC()

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'online'),
			COUNT(*) FILTER (WHERE status = 'offline'),
			COUNT(*) FILTER (WHERE status = 'revoked'),
			COUNT(*) FILTER (WHERE node_kind = 'compute'),
			COUNT(*) FILTER (WHERE node_kind = 'compute' AND status = 'online')
		FROM nodes
	`).Scan(&st.NodesTotal, &st.NodesOnline, &st.NodesOffline, &st.NodesRevoked, &st.ComputeNodesTotal, &st.ComputeNodesOnline); err != nil {
		slog.Warn("report queryInfraStats nodes failed", "err", err)
	}

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE LOWER(last_state) NOT IN ('offline', 'disconnected', '')),
			COUNT(*) FILTER (WHERE LOWER(last_state) IN ('offline', 'disconnected', '')),
			COUNT(*) FILTER (WHERE LOWER(last_state) IN ('printing', 'running', 'busy', 'heating')),
			COUNT(*) FILTER (WHERE LOWER(last_state) IN ('error', 'failed', 'fault'))
		FROM node_printers
	`).Scan(&st.PrintersTotal, &st.PrintersOnline, &st.PrintersOffline, &st.PrintersPrinting, &st.PrintersError); err != nil {
		slog.Warn("report queryInfraStats printers failed", "err", err)
	}

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status IN ('failed', 'timeout', 'offline'))
		FROM node_task_runs
		WHERE created_at >= $1 AND created_at < $2
	`, s, e).Scan(&st.NodeTaskRunsInPeriod, &st.NodeTaskRunsFailedInPeriod); err != nil {
		slog.Warn("report queryInfraStats node_task_runs failed", "err", err)
	}

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'succeeded'),
			COUNT(*) FILTER (WHERE status IN ('failed', 'timeout'))
		FROM compute_jobs
		WHERE created_at >= $1 AND created_at < $2
	`, s, e).Scan(&st.ComputeJobsInPeriod, &st.ComputeJobsSucceeded, &st.ComputeJobsFailed); err != nil {
		slog.Warn("report queryInfraStats compute_jobs failed", "err", err)
	}

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*) FILTER (WHERE status = 'firing'),
			COUNT(*) FILTER (WHERE triggered_at >= $1 AND triggered_at < $2)
		FROM node_alert_events
	`, s, e).Scan(&st.AlertEventsFiring, &st.AlertEventsInPeriod); err != nil {
		slog.Warn("report queryInfraStats node_alert_events failed", "err", err)
	}

	return st
}

func querySystemLogStats(ctx context.Context, mgr *db.Manager, start, end time.Time) SystemLogReportStats {
	out := SystemLogReportStats{TopActions: []ActionCount{}}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s, e := start.UTC(), end.UTC()

	if err := mgr.QueryRow(qctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE level = 'info'),
			COUNT(*) FILTER (WHERE level = 'warn'),
			COUNT(*) FILTER (WHERE level = 'error'),
			COUNT(*) FILTER (WHERE level = 'security'),
			COUNT(*) FILTER (WHERE category = 'auth' AND outcome IN ('failure', 'denied')),
			COUNT(*) FILTER (WHERE action = 'security.rate_limited')
		FROM system_logs
		WHERE created_at >= $1 AND created_at < $2
	`, s, e).Scan(&out.TotalInPeriod, &out.Info, &out.Warn, &out.Error, &out.Security, &out.FailedAuth, &out.RateLimited); err != nil {
		slog.Warn("report querySystemLogStats counts failed", "err", err)
		return out
	}

	rows, err := mgr.Query(qctx, `
		SELECT action, COUNT(*) AS cnt
		FROM system_logs
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY action
		ORDER BY cnt DESC, action ASC
		LIMIT 8
	`, s, e)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ac ActionCount
		if scanErr := rows.Scan(&ac.Action, &ac.Count); scanErr != nil {
			break
		}
		out.TopActions = append(out.TopActions, ac)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("report querySystemLogStats top actions rows err", "err", err)
	}
	return out
}

// LiveSnapshot returns a non-resetting real-time operational snapshot.
func (r *Reporter) LiveSnapshot(ctx context.Context) SystemReport {
	return r.collect(ctx, false)
}

// RenderMarkdown formats a SystemReport into a crisp operational Markdown summary.
func RenderMarkdown(rep *SystemReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# InfoFlow Operational Report\n\n")
	fmt.Fprintf(&b, "- **Period**: `%s` → `%s`\n", rep.PeriodStart.UTC().Format(time.RFC3339), rep.PeriodEnd.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Database**: state=`%s`, active=`%s`, secondary_configured=`%v`, secondary_healthy=`%v`, failovers=`%d`\n",
		rep.Database.State, rep.Database.ActiveNode, rep.Database.Secondary.Configured, rep.Database.Secondary.Healthy, rep.Database.FailoverCount)
	fmt.Fprintf(&b, "- **Redis**: mode=`%s`, circuit=`%s`, fallback_hits=`%d`\n",
		rep.Redis.Mode, rep.Redis.CircuitState, rep.Redis.FallbackHits)
	fmt.Fprintf(&b, "- **Backup**: enabled=`%v`, archives=`%d`, last_status=`%s`\n",
		rep.Backup.Enabled, rep.Backup.TotalArchives, emptyDash(rep.Backup.LastStatus))
	fmt.Fprintf(&b, "- **Runtime**: uptime=`%ds`, goroutines=`%d`, heap=`%.2f MB`, sse=`%d`\n\n",
		rep.Runtime.UptimeSeconds, rep.Runtime.Goroutines, rep.Runtime.HeapAllocMB, rep.Runtime.ActiveSSE)

	fmt.Fprintf(&b, "## Users & Workspace Activity\n")
	fmt.Fprintf(&b, "- Users: total=%d | active=%d | disabled=%d | new=%d | admins=%d\n",
		rep.Users.Total, rep.Users.Active, rep.Users.Disabled, rep.Users.NewInPeriod, rep.Users.SystemAdmins)
	fmt.Fprintf(&b, "- Workspaces: %d (+%d) | Projects: %d (+%d)\n",
		rep.Entities.Workspaces, rep.Entities.WorkspacesNewInPeriod, rep.Entities.Projects, rep.Entities.ProjectsNewInPeriod)
	fmt.Fprintf(&b, "- Issues: total=%d | open=%d | created=%d | completed=%d\n",
		rep.Entities.Issues, rep.Entities.IssuesOpen, rep.Entities.IssuesCreatedInPeriod, rep.Entities.IssuesCompletedInPeriod)
	fmt.Fprintf(&b, "- Pages: %d (updated=%d) | Attachments: %d (%.2f MB)\n\n",
		rep.Entities.Pages, rep.Entities.PagesUpdatedInPeriod, rep.Entities.Attachments, float64(rep.Entities.StorageBytes)/(1024*1024))

	fmt.Fprintf(&b, "## Infrastructure\n")
	fmt.Fprintf(&b, "- Nodes: total=%d | online=%d | offline=%d | revoked=%d | compute=%d (%d online)\n",
		rep.Infrastructure.NodesTotal, rep.Infrastructure.NodesOnline, rep.Infrastructure.NodesOffline, rep.Infrastructure.NodesRevoked,
		rep.Infrastructure.ComputeNodesTotal, rep.Infrastructure.ComputeNodesOnline)
	fmt.Fprintf(&b, "- Printers: total=%d | online=%d | offline=%d | printing=%d | error=%d\n",
		rep.Infrastructure.PrintersTotal, rep.Infrastructure.PrintersOnline, rep.Infrastructure.PrintersOffline,
		rep.Infrastructure.PrintersPrinting, rep.Infrastructure.PrintersError)
	fmt.Fprintf(&b, "- Node task runs: %d (failed=%d) | Compute jobs: %d (succeeded=%d, failed=%d)\n",
		rep.Infrastructure.NodeTaskRunsInPeriod, rep.Infrastructure.NodeTaskRunsFailedInPeriod,
		rep.Infrastructure.ComputeJobsInPeriod, rep.Infrastructure.ComputeJobsSucceeded, rep.Infrastructure.ComputeJobsFailed)
	fmt.Fprintf(&b, "- Alerts: firing=%d | triggered_in_period=%d\n\n",
		rep.Infrastructure.AlertEventsFiring, rep.Infrastructure.AlertEventsInPeriod)

	fmt.Fprintf(&b, "## System Logs\n")
	fmt.Fprintf(&b, "- Total: %d | info=%d | warn=%d | error=%d | security=%d | failed_auth=%d | rate_limited=%d\n\n",
		rep.SystemLogs.TotalInPeriod, rep.SystemLogs.Info, rep.SystemLogs.Warn, rep.SystemLogs.Error,
		rep.SystemLogs.Security, rep.SystemLogs.FailedAuth, rep.SystemLogs.RateLimited)

	fmt.Fprintf(&b, "## HTTP Traffic\n")
	fmt.Fprintf(&b, "- Total: **%d** (2xx: %d, 3xx: %d, 4xx: %d, 5xx: %d, error rate: **%.2f%%**)\n",
		rep.HTTP.TotalRequests, rep.HTTP.Status2xx, rep.HTTP.Status3xx, rep.HTTP.Status4xx, rep.HTTP.Status5xx, rep.HTTP.ErrorRatePct)
	fmt.Fprintf(&b, "- Auth errors (401/403): %d | Rate limited (429): %d | Slow (>=%dms): %d\n",
		rep.HTTP.AuthErrors, rep.HTTP.RateLimited, rep.HTTP.SlowThreshMS, rep.HTTP.SlowRequests)
	fmt.Fprintf(&b, "- Latency: P50=`%.2fms`, P95=`%.2fms`, P99=`%.2fms`\n\n",
		rep.HTTP.LatencyP50MS, rep.HTTP.LatencyP95MS, rep.HTTP.LatencyP99MS)

	fmt.Fprintf(&b, "## Structured Runtime Logs\n")
	fmt.Fprintf(&b, "- Debug: %d | Info: %d | Warn: %d | Error: %d\n",
		rep.Logs.Debug, rep.Logs.Info, rep.Logs.Warn, rep.Logs.Error)
	if len(rep.Logs.TopErrors) > 0 {
		fmt.Fprintf(&b, "- Top Errors:\n")
		for _, e := range rep.Logs.TopErrors {
			fmt.Fprintf(&b, "  - `%s`: %d\n", e.Message, e.Count)
		}
	}
	fmt.Fprintf(&b, "\n## Entity Counts\n")
	fmt.Fprintf(&b, "- Users: %d | Workspaces: %d | Projects: %d | Issues: %d | Pages: %d | Attachments: %d\n",
		rep.Entities.Users, rep.Entities.Workspaces, rep.Entities.Projects, rep.Entities.Issues, rep.Entities.Pages, rep.Entities.Attachments)
	return b.String()
}

func emptyDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// GenerateOptions controls manual or scheduled report generation.
type GenerateOptions struct {
	Trigger     string
	PeriodType  string
	PeriodKey   string
	PeriodStart time.Time
	PeriodEnd   time.Time
	Title       string
	GeneratedBy *uuid.UUID
	ResetWindow bool
}

// GenerateReport creates, saves, and dispatches a structured periodic report.
// When Trigger == ReportTriggerManual, a concurrency guard rejects overlapping runs with ErrReportAlreadyRunning.
// When PeriodKey != "", a unique partial index guarantees idempotency across restarts and replicas.
func (r *Reporter) GenerateReport(ctx context.Context, opts GenerateOptions) (*StoredReport, error) {
	if opts.Trigger == "" {
		opts.Trigger = ReportTriggerManual
	}
	if opts.PeriodType == "" {
		opts.PeriodType = PeriodManual
	}
	if opts.Trigger == ReportTriggerManual {
		if !r.manualRunning.CompareAndSwap(false, true) {
			return nil, ErrReportAlreadyRunning
		}
		defer r.manualRunning.Store(false)
	}

	now := time.Now().UTC()
	if opts.PeriodStart.IsZero() || opts.PeriodEnd.IsZero() {
		key, start, end, title := ComputePeriodWindow(opts.PeriodType, now)
		if opts.PeriodKey == "" {
			opts.PeriodKey = key
		}
		if opts.PeriodStart.IsZero() {
			opts.PeriodStart = start
		}
		if opts.PeriodEnd.IsZero() {
			opts.PeriodEnd = end
		}
		if opts.Title == "" {
			opts.Title = title
		}
	}
	if opts.Title == "" {
		opts.Title = fmt.Sprintf("System Report — %s", now.Format("2006-01-02 15:04 UTC"))
	}

	reportID := id.New()
	claimedInDB := false

	// Reserve scheduled period row atomically so restarts / multiple replicas never duplicate reports.
	// First mark any crashed/stale running reservation for this period_key as failed so it never blocks permanently.
	if opts.PeriodKey != "" && r.db != nil && r.db.ActivePool() != nil {
		staleCutoff := now.Add(-staleRunningTimeout)
		cctx, ccancel := context.WithTimeout(ctx, 5*time.Second)
		if _, staleErr := r.db.Exec(cctx, `
			UPDATE system_reports
			SET status = $2,
			    error_message = 'stale running report timed out'
			WHERE period_key = $1
			  AND status = $3
			  AND created_at < $4
		`, opts.PeriodKey, ReportStatusFailed, ReportStatusRunning, staleCutoff); staleErr != nil {
			slog.Warn("failed to clear stale running system_reports row", "period_key", opts.PeriodKey, "err", staleErr)
		}
		ccancel()

		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		tag, err := r.db.Exec(pctx, `
			INSERT INTO system_reports (
				id, title, period_type, period_key, trigger_type, status,
				period_start, period_end, summary_markdown, payload,
				webhook_status, webhook_error, generated_by, created_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'','{}'::jsonb,'skipped','',$9,$10)
			ON CONFLICT (period_key) WHERE period_key <> '' AND status IN ('running', 'completed') DO NOTHING
		`, reportID, opts.Title, opts.PeriodType, opts.PeriodKey, opts.Trigger, ReportStatusRunning,
			opts.PeriodStart.UTC(), opts.PeriodEnd.UTC(), opts.GeneratedBy, now)
		cancel()
		if err != nil {
			slog.Warn("failed to reserve system_reports period row", "period_key", opts.PeriodKey, "err", err)
		} else if tag.RowsAffected() == 0 {
			return nil, ErrReportDuplicatePeriod
		} else {
			claimedInDB = true
		}
	}

	payload := r.collectForWindow(ctx, opts.PeriodStart, opts.PeriodEnd, opts.ResetWindow)
	md := RenderMarkdown(&payload)

	rec := &StoredReport{
		ID:              reportID,
		Title:           opts.Title,
		PeriodType:      opts.PeriodType,
		PeriodKey:       opts.PeriodKey,
		TriggerType:     opts.Trigger,
		Status:          ReportStatusCompleted,
		GeneratedBy:     opts.GeneratedBy,
		PeriodStart:     payload.PeriodStart,
		PeriodEnd:       payload.PeriodEnd,
		SummaryMarkdown: md,
		Payload:         payload,
		WebhookStatus:   "skipped",
		CreatedAt:       now,
	}

	// 1. Save markdown & JSON report files to COS/S3 when enabled; fall back to local ReportDir.
	stamp := rec.CreatedAt.UTC().Format("20060102-150405")
	short := strings.ReplaceAll(rec.ID.String(), "-", "")[:6]
	baseName := fmt.Sprintf("report-%s-%s", stamp, short)
	rec.StorageBackend = storage.BackendLocal
	rawJSON, marshalErr := json.MarshalIndent(rec, "", "  ")
	if marshalErr != nil {
		slog.Warn("failed to marshal system report JSON", "report_id", rec.ID, "err", marshalErr)
	}
	uploadedToS3 := false
	if r.storage != nil && r.storage.IsWriteS3() {
		mdKey, mdErr := r.storage.BuildKey(storage.KeySpec{
			Domain:    storage.DomainReports,
			CreatedAt: rec.CreatedAt,
			ObjectID:  baseName,
			Ext:       ".md",
		})
		jsonKey, jsonErr := r.storage.BuildKey(storage.KeySpec{
			Domain:    storage.DomainReports,
			CreatedAt: rec.CreatedAt,
			ObjectID:  baseName,
			Ext:       ".json",
		})
		if mdErr != nil || jsonErr != nil {
			slog.Warn("failed to build COS keys for system report; falling back to local disk", "report_id", rec.ID)
		} else {
			mdRef, _, putMDErr := r.storage.PutObject(ctx, mdKey, strings.NewReader(md), storage.PutOptions{
				ContentType:        "text/markdown; charset=utf-8",
				ContentDisposition: storage.BuildContentDisposition("attachment", baseName+".md"),
			})
			if putMDErr != nil {
				slog.Warn("failed to upload markdown report to COS; falling back to local disk", "report_id", rec.ID, "err", putMDErr)
			} else {
				rec.StorageBackend = storage.BackendS3
				rec.StorageBucket = mdRef.Bucket
				rec.StorageKeyMD = mdRef.Key
				uploadedToS3 = true
				if marshalErr == nil {
					if jsonRef, _, putJSONErr := r.storage.PutObject(ctx, jsonKey, bytes.NewReader(rawJSON), storage.PutOptions{
						ContentType:        "application/json; charset=utf-8",
						ContentDisposition: storage.BuildContentDisposition("attachment", baseName+".json"),
					}); putJSONErr != nil {
						slog.Warn("failed to upload JSON report to COS", "report_id", rec.ID, "err", putJSONErr)
					} else {
						rec.StorageKeyJSON = jsonRef.Key
					}
				}
			}
		}
	}
	if !uploadedToS3 && r.opts.ReportDir != "" {
		base := filepath.Join(r.opts.ReportDir, baseName)
		_ = os.WriteFile(base+".md", []byte(md), 0o640)
		if marshalErr == nil {
			_ = os.WriteFile(base+".json", rawJSON, 0o640)
		}
	}

	// 2. Dispatch optional webhook with retry and HMAC-SHA256 signing.
	if r.opts.WebhookURL != "" {
		if err := r.sendWebhook(ctx, rec); err != nil {
			rec.WebhookStatus = "failed"
			rec.WebhookError = err.Error()
			slog.Warn("system report webhook dispatch failed", "report_id", rec.ID, "err", err)
		} else {
			rec.WebhookStatus = "delivered"
		}
	}

	// 3. Persist completed report to system_reports.
	if r.db != nil && r.db.ActivePool() != nil {
		if payloadBytes, err := json.Marshal(rec.Payload); err == nil {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			var dbErr error
			if claimedInDB {
				_, dbErr = r.db.Exec(pctx, `
					UPDATE system_reports
					SET status = $2,
					    summary_markdown = $3,
					    payload = $4,
					    webhook_status = $5,
					    webhook_error = $6,
					    error_message = '',
					    storage_backend = $7,
					    storage_bucket = $8,
					    storage_key_md = $9,
					    storage_key_json = $10
					WHERE id = $1
				`, rec.ID, ReportStatusCompleted, rec.SummaryMarkdown, payloadBytes, rec.WebhookStatus, rec.WebhookError,
					rec.StorageBackend, rec.StorageBucket, rec.StorageKeyMD, rec.StorageKeyJSON)
			} else {
				_, dbErr = r.db.Exec(pctx, `
					INSERT INTO system_reports (
						id, title, period_type, period_key, trigger_type, status,
						period_start, period_end, summary_markdown, payload,
						webhook_status, webhook_error, generated_by, created_at,
						storage_backend, storage_bucket, storage_key_md, storage_key_json
					) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
				`, rec.ID, rec.Title, rec.PeriodType, rec.PeriodKey, rec.TriggerType, rec.Status,
					rec.PeriodStart, rec.PeriodEnd, rec.SummaryMarkdown, payloadBytes,
					rec.WebhookStatus, rec.WebhookError, rec.GeneratedBy, rec.CreatedAt,
					rec.StorageBackend, rec.StorageBucket, rec.StorageKeyMD, rec.StorageKeyJSON)
			}
			cancel()
			if dbErr != nil {
				slog.Warn("failed to persist system_reports row", "report_id", rec.ID, "err", dbErr)
				if claimedInDB {
					fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
					_, _ = r.db.Exec(fctx, `
						UPDATE system_reports
						SET status = $2, error_message = $3
						WHERE id = $1
					`, rec.ID, ReportStatusFailed, dbErr.Error())
					fcancel()
				}
			}
		}
	}

	slog.Info("system_periodic_report",
		"report_id", rec.ID,
		"period_type", rec.PeriodType,
		"trigger", rec.TriggerType,
		"http_total", payload.HTTP.TotalRequests,
		"http_5xx", payload.HTTP.Status5xx,
		"p95_ms", payload.HTTP.LatencyP95MS,
		"log_errors", payload.Logs.Error,
		"log_warns", payload.Logs.Warn,
		"db_state", payload.Database.State,
		"redis_mode", payload.Redis.Mode,
		"webhook_status", rec.WebhookStatus,
	)

	return rec, nil
}

// GenerateAndDispatch preserves the legacy Reporter API used by CLI and existing callers.
func (r *Reporter) GenerateAndDispatch(ctx context.Context, trigger string, resetWindow bool) (*StoredReport, error) {
	if trigger == "" {
		trigger = ReportTriggerManual
	}
	periodType := PeriodManual
	if trigger == ReportTriggerScheduled {
		periodType = PeriodDaily
	}
	return r.GenerateReport(ctx, GenerateOptions{
		Trigger:     trigger,
		PeriodType:  periodType,
		ResetWindow: resetWindow,
	})
}

func (r *Reporter) sendWebhook(ctx context.Context, rec *StoredReport) error {
	body, err := json.Marshal(map[string]any{
		"event":    "infoflow.system_report",
		"report":   rec,
		"markdown": rec.SummaryMarkdown,
	})
	if err != nil {
		return err
	}
	sig := ""
	if r.opts.WebhookSecret != "" {
		mac := hmac.New(sha256.New, []byte(r.opts.WebhookSecret))
		mac.Write(body)
		sig = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.opts.WebhookURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "InfoFlow-Reporter/1.0")
		if sig != "" {
			req.Header.Set("X-InfoFlow-Signature-256", sig)
		}
		resp, err := r.httpClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return lastErr
}

// ListReports returns paginated persisted system reports.
func (r *Reporter) ListReports(ctx context.Context, limit, offset int) ([]StoredReport, int64, error) {
	return r.ListReportsFiltered(ctx, ReportFilter{Limit: limit, Offset: offset})
}

// ListReportsFiltered returns paginated system reports matching filter.
func (r *Reporter) ListReportsFiltered(ctx context.Context, f ReportFilter) ([]StoredReport, int64, error) {
	if r.db == nil || r.db.ActivePool() == nil {
		return []StoredReport{}, 0, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	clauses := make([]string, 0, 5)
	args := make([]any, 0, 7)
	add := func(cond string, val any) {
		args = append(args, val)
		clauses = append(clauses, fmt.Sprintf(cond, len(args)))
	}
	if v := strings.ToLower(strings.TrimSpace(f.PeriodType)); v != "" {
		add("period_type = $%d", v)
	}
	if v := strings.ToLower(strings.TrimSpace(f.Status)); v != "" {
		add("status = $%d", v)
	}
	if v := strings.TrimSpace(f.Query); v != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)
		add("title ILIKE '%%' || $%d || '%%' ESCAPE '\\'", esc)
	}
	if f.From != nil {
		add("created_at >= $%d", f.From.UTC())
	}
	if f.To != nil {
		add("created_at <= $%d", f.To.UTC())
	}
	whereSQL := "TRUE"
	if len(clauses) > 0 {
		whereSQL = strings.Join(clauses, " AND ")
	}

	var total int64
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM system_reports WHERE "+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	listArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT id, title, period_type, period_key, trigger_type, status, error_message,
		       generated_by, period_start, period_end, summary_markdown,
		       payload, webhook_status, webhook_error, created_at,
		       storage_backend, storage_bucket, storage_key_md, storage_key_json
		FROM system_reports
		WHERE %s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereSQL, len(args)+1, len(args)+2), listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := []StoredReport{}
	for rows.Next() {
		var rep StoredReport
		var raw []byte
		if err := rows.Scan(
			&rep.ID, &rep.Title, &rep.PeriodType, &rep.PeriodKey, &rep.TriggerType,
			&rep.Status, &rep.ErrorMessage, &rep.GeneratedBy,
			&rep.PeriodStart, &rep.PeriodEnd, &rep.SummaryMarkdown,
			&raw, &rep.WebhookStatus, &rep.WebhookError, &rep.CreatedAt,
			&rep.StorageBackend, &rep.StorageBucket, &rep.StorageKeyMD, &rep.StorageKeyJSON,
		); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(raw, &rep.Payload)
		list = append(list, rep)
	}
	return list, total, rows.Err()
}

// GetReport fetches a single persisted report by UUID.
func (r *Reporter) GetReport(ctx context.Context, reportID uuid.UUID) (*StoredReport, error) {
	if r.db == nil || r.db.ActivePool() == nil {
		return nil, pgx.ErrNoRows
	}
	var rep StoredReport
	var raw []byte
	err := r.db.QueryRow(ctx, `
		SELECT id, title, period_type, period_key, trigger_type, status, error_message,
		       generated_by, period_start, period_end, summary_markdown,
		       payload, webhook_status, webhook_error, created_at,
		       storage_backend, storage_bucket, storage_key_md, storage_key_json
		FROM system_reports
		WHERE id = $1
	`, reportID).Scan(
		&rep.ID, &rep.Title, &rep.PeriodType, &rep.PeriodKey, &rep.TriggerType,
		&rep.Status, &rep.ErrorMessage, &rep.GeneratedBy,
		&rep.PeriodStart, &rep.PeriodEnd, &rep.SummaryMarkdown,
		&raw, &rep.WebhookStatus, &rep.WebhookError, &rep.CreatedAt,
		&rep.StorageBackend, &rep.StorageBucket, &rep.StorageKeyMD, &rep.StorageKeyJSON,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &rep.Payload)
	return &rep, nil
}

// DeleteReport deletes a persisted system report on the write pool and removes any COS artifacts.
func (r *Reporter) DeleteReport(ctx context.Context, reportID uuid.UUID) error {
	if r.db == nil || r.db.ActivePool() == nil {
		return pgx.ErrNoRows
	}
	var backend, bucket, keyMD, keyJSON string
	err := r.db.QueryRow(ctx, `
		DELETE FROM system_reports WHERE id = $1
		RETURNING storage_backend, storage_bucket, storage_key_md, storage_key_json
	`, reportID).Scan(&backend, &bucket, &keyMD, &keyJSON)
	if err != nil {
		return err
	}
	r.deleteReportObjects(ctx, backend, bucket, keyMD, keyJSON)
	return nil
}

// StartScheduler evaluates persisted report schedule settings periodically and cleans expired reports.
// It is resilient without Redis and uses DB period_key uniqueness for multi-replica idempotency.
func (r *Reporter) StartScheduler(ctx context.Context) {
	if r == nil {
		return
	}
	slog.Info("starting periodic report scheduler",
		"dir", r.opts.ReportDir,
		"webhook_enabled", r.opts.WebhookURL != "",
	)

	checkSchedule := func() {
		cfg, err := r.GetScheduleSettings(ctx)
		if err != nil {
			slog.Warn("failed to load report schedule settings", "err", err)
			return
		}
		due, periodKey, start, end, title := IsScheduleDue(cfg, time.Now().UTC())
		if !due {
			return
		}
		_, genErr := r.GenerateReport(ctx, GenerateOptions{
			Trigger:     ReportTriggerScheduled,
			PeriodType:  cfg.PeriodType,
			PeriodKey:   periodKey,
			PeriodStart: start,
			PeriodEnd:   end,
			Title:       title,
			ResetWindow: true,
		})
		if genErr != nil {
			if errors.Is(genErr, ErrReportDuplicatePeriod) {
				return
			}
			slog.Error("periodic report generation failed", "period_key", periodKey, "err", genErr)
			r.recordScheduleRun(ctx, periodKey, ReportStatusFailed, genErr.Error())
			return
		}
		r.recordScheduleRun(ctx, periodKey, ReportStatusCompleted, "")
	}

	ticker := time.NewTicker(time.Minute)
	cleanupTicker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	defer cleanupTicker.Stop()

	// Run one initial check shortly after startup so missed scheduled runs catch up safely.
	initTimer := time.NewTimer(15 * time.Second)
	defer initTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
			checkSchedule()
		case <-ticker.C:
			checkSchedule()
		case <-cleanupTicker.C:
			if cfg, err := r.GetScheduleSettings(ctx); err == nil && cfg.RetentionDays > 0 {
				if deleted, cErr := r.CleanupExpiredReports(ctx, cfg.RetentionDays); cErr != nil {
					slog.Warn("system_reports retention cleanup failed", "err", cErr)
				} else if deleted > 0 {
					slog.Info("purged expired system_reports rows", "count", deleted, "retention_days", cfg.RetentionDays)
				}
			}
		}
	}
}
