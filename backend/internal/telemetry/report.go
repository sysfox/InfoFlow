package telemetry

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/backup"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/redisx"
)

const (
	ReportTriggerScheduled = "scheduled"
	ReportTriggerManual    = "manual"
	ReportTriggerCLI       = "cli"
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

// EntityCounts summarizes high-level business entity volumes.
type EntityCounts struct {
	Users       int64 `json:"users"`
	Workspaces  int64 `json:"workspaces"`
	Projects    int64 `json:"projects"`
	Issues      int64 `json:"issues"`
	Pages       int64 `json:"pages"`
	Attachments int64 `json:"attachments"`
}

// SystemReport is the complete operational report payload for a time window.
type SystemReport struct {
	PeriodStart time.Time           `json:"period_start"`
	PeriodEnd   time.Time           `json:"period_end"`
	HTTP        HTTPMetricsSnapshot `json:"http"`
	Logs        LogStatsSnapshot    `json:"logs"`
	Runtime     RuntimeStats        `json:"runtime"`
	Database    db.ClusterStatus    `json:"database"`
	Entities    EntityCounts        `json:"entities"`
	Redis       redisx.Stats        `json:"redis"`
	Backup      backup.Summary      `json:"backup"`
}

// StoredReport represents a persisted report row returned via API/CLI.
type StoredReport struct {
	ID              uuid.UUID    `json:"id"`
	TriggerType     string       `json:"trigger_type"`
	PeriodStart     time.Time    `json:"period_start"`
	PeriodEnd       time.Time    `json:"period_end"`
	SummaryMarkdown string       `json:"summary_markdown"`
	Payload         SystemReport `json:"payload"`
	WebhookStatus   string       `json:"webhook_status"`
	WebhookError    string       `json:"webhook_error,omitempty"`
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
	sseCountFn func() int64
	startedAt  time.Time
	httpClient *http.Client

	mu          sync.Mutex
	periodStart time.Time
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

func (r *Reporter) collect(ctx context.Context, resetWindow bool) SystemReport {
	now := time.Now().UTC()
	r.mu.Lock()
	start := r.periodStart
	if resetWindow {
		r.periodStart = now
	}
	r.mu.Unlock()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	var sseCount int64
	if r.sseCountFn != nil {
		sseCount = r.sseCountFn()
	}

	rep := SystemReport{
		PeriodStart: start,
		PeriodEnd:   now,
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
		Redis: r.redis.Stats(),
	}
	if r.db != nil {
		rep.Database = r.db.Status()
		rep.Entities = queryEntityCounts(ctx, r.db)
	}
	if r.backupSvc != nil {
		rep.Backup = r.backupSvc.Summary()
	}
	return rep
}

func queryEntityCounts(ctx context.Context, mgr *db.Manager) EntityCounts {
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var c EntityCounts
	_ = mgr.QueryRow(qctx, `
		SELECT
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM workspaces),
			(SELECT COUNT(*) FROM projects),
			(SELECT COUNT(*) FROM issues),
			(SELECT COUNT(*) FROM pages),
			(SELECT COUNT(*) FROM attachments)
	`).Scan(&c.Users, &c.Workspaces, &c.Projects, &c.Issues, &c.Pages, &c.Attachments)
	return c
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

	fmt.Fprintf(&b, "## HTTP Traffic\n")
	fmt.Fprintf(&b, "- Total: **%d** (2xx: %d, 3xx: %d, 4xx: %d, 5xx: %d, error rate: **%.2f%%**)\n",
		rep.HTTP.TotalRequests, rep.HTTP.Status2xx, rep.HTTP.Status3xx, rep.HTTP.Status4xx, rep.HTTP.Status5xx, rep.HTTP.ErrorRatePct)
	fmt.Fprintf(&b, "- Auth errors (401/403): %d | Rate limited (429): %d | Slow (>=%dms): %d\n",
		rep.HTTP.AuthErrors, rep.HTTP.RateLimited, rep.HTTP.SlowThreshMS, rep.HTTP.SlowRequests)
	fmt.Fprintf(&b, "- Latency: P50=`%.2fms`, P95=`%.2fms`, P99=`%.2fms`\n\n",
		rep.HTTP.LatencyP50MS, rep.HTTP.LatencyP95MS, rep.HTTP.LatencyP99MS)

	fmt.Fprintf(&b, "## Structured Logs\n")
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

// GenerateAndDispatch collects a report, writes it to disk, persists it, logs a summary, and dispatches webhook.
func (r *Reporter) GenerateAndDispatch(ctx context.Context, trigger string, resetWindow bool) (*StoredReport, error) {
	if trigger == "" {
		trigger = ReportTriggerManual
	}
	payload := r.collect(ctx, resetWindow)
	md := RenderMarkdown(&payload)

	rec := &StoredReport{
		ID:              id.New(),
		TriggerType:     trigger,
		PeriodStart:     payload.PeriodStart,
		PeriodEnd:       payload.PeriodEnd,
		SummaryMarkdown: md,
		Payload:         payload,
		WebhookStatus:   "skipped",
		CreatedAt:       payload.PeriodEnd,
	}

	// 1. Save local markdown & JSON report files if configured.
	if r.opts.ReportDir != "" {
		stamp := rec.CreatedAt.UTC().Format("20060102-150405")
		short := strings.ReplaceAll(rec.ID.String(), "-", "")[:6]
		base := filepath.Join(r.opts.ReportDir, fmt.Sprintf("report-%s-%s", stamp, short))
		_ = os.WriteFile(base+".md", []byte(md), 0o640)
		if raw, err := json.MarshalIndent(rec, "", "  "); err == nil {
			_ = os.WriteFile(base+".json", raw, 0o640)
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

	// 3. Persist best-effort to system_reports.
	if r.db != nil {
		if payloadBytes, err := json.Marshal(rec.Payload); err == nil {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, dbErr := r.db.Exec(pctx, `
				INSERT INTO system_reports (
					id, trigger_type, period_start, period_end,
					summary_markdown, payload, webhook_status, webhook_error, created_at
				) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			`, rec.ID, rec.TriggerType, rec.PeriodStart, rec.PeriodEnd,
				rec.SummaryMarkdown, payloadBytes, rec.WebhookStatus, rec.WebhookError, rec.CreatedAt)
			cancel()
			if dbErr != nil {
				slog.Warn("failed to persist system_reports row", "report_id", rec.ID, "err", dbErr)
			}
		}
	}

	// 4. Emit compact structured log summary.
	slog.Info("system_periodic_report",
		"report_id", rec.ID,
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
	if r.db == nil {
		return []StoredReport{}, 0, nil
	}
	var total int64
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM system_reports").Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, trigger_type, period_start, period_end, summary_markdown,
		       payload, webhook_status, webhook_error, created_at
		FROM system_reports
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := []StoredReport{}
	for rows.Next() {
		var rep StoredReport
		var raw []byte
		if err := rows.Scan(
			&rep.ID, &rep.TriggerType, &rep.PeriodStart, &rep.PeriodEnd,
			&rep.SummaryMarkdown, &raw, &rep.WebhookStatus, &rep.WebhookError, &rep.CreatedAt,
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
	var rep StoredReport
	var raw []byte
	err := r.db.QueryRow(ctx, `
		SELECT id, trigger_type, period_start, period_end, summary_markdown,
		       payload, webhook_status, webhook_error, created_at
		FROM system_reports
		WHERE id = $1
	`, reportID).Scan(
		&rep.ID, &rep.TriggerType, &rep.PeriodStart, &rep.PeriodEnd,
		&rep.SummaryMarkdown, &raw, &rep.WebhookStatus, &rep.WebhookError, &rep.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &rep.Payload)
	return &rep, nil
}

// StartScheduler runs periodic report generation and dispatch until ctx is cancelled.
func (r *Reporter) StartScheduler(ctx context.Context) {
	if r == nil || !r.opts.Enabled || r.opts.Interval <= 0 {
		slog.Info("periodic reporting disabled")
		return
	}
	slog.Info("starting periodic report scheduler",
		"interval", r.opts.Interval.String(),
		"dir", r.opts.ReportDir,
		"webhook_enabled", r.opts.WebhookURL != "",
	)
	ticker := time.NewTicker(r.opts.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.GenerateAndDispatch(ctx, ReportTriggerScheduled, true); err != nil {
				slog.Error("periodic report generation failed", "err", err)
			}
		}
	}
}
