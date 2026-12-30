package sysaudit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/id"
)

const (
	LevelDebug    = "debug"
	LevelInfo     = "info"
	LevelWarn     = "warn"
	LevelError    = "error"
	LevelSecurity = "security"

	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeDenied  = "denied"

	CategoryAuth      = "auth"
	CategoryUser      = "user"
	CategoryWorkspace = "workspace"
	CategoryProject   = "project"
	CategoryNode      = "node"
	CategoryPrinter   = "printer"
	CategoryCompute   = "compute"
	CategoryBackup    = "backup"
	CategoryConfig    = "config"
	CategoryRelease   = "release"
	CategorySecurity  = "security"
	CategoryReport    = "report"
	CategorySystem    = "system"

	defaultQueueSize     = 2048
	defaultRetentionDays = 90
	cleanupBatchSize     = 5000
	maxUserAgentLen      = 256
	maxMessageLen        = 512
	maxFieldLen          = 160
)

// Event represents a single structured system log entry to persist.
type Event struct {
	ID          uuid.UUID      `json:"id"`
	Level       string         `json:"level"`
	Category    string         `json:"category"`
	Action      string         `json:"action"`
	Outcome     string         `json:"outcome"`
	Message     string         `json:"message"`
	ActorUserID *uuid.UUID     `json:"actor_user_id,omitempty"`
	ActorEmail  string         `json:"actor_email,omitempty"`
	ActorName   string         `json:"actor_name,omitempty"`
	WorkspaceID *uuid.UUID     `json:"workspace_id,omitempty"`
	TargetType  string         `json:"target_type,omitempty"`
	TargetID    string         `json:"target_id,omitempty"`
	TargetLabel string         `json:"target_label,omitempty"`
	IPAddress   string         `json:"ip_address,omitempty"`
	UserAgent   string         `json:"user_agent,omitempty"`
	RequestID   string         `json:"request_id,omitempty"`
	HTTPMethod  string         `json:"http_method,omitempty"`
	HTTPPath    string         `json:"http_path,omitempty"`
	HTTPStatus  *int           `json:"http_status,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// Options configures the asynchronous system log recorder.
type Options struct {
	QueueSize     int
	RetentionDays int
	ClientIPFunc  func(*http.Request) string
	RequestIDFunc func(*http.Request) string
}

// Recorder asynchronously persists structured system log events to PostgreSQL.
type Recorder struct {
	db            *db.Manager
	queue         chan Event
	retentionDays int
	clientIPFn    func(*http.Request) string
	requestIDFn   func(*http.Request) string

	dropped       atomic.Int64
	lastDropLogNs atomic.Int64
	writeErrors   atomic.Int64
	wg            sync.WaitGroup
	mu            sync.RWMutex
	closed        bool
}

var (
	defaultMu       sync.RWMutex
	defaultRecorder *Recorder
	defaultIPFn     func(*http.Request) string
	defaultReqIDFn  func(*http.Request) string
)

// ConfigureRequestExtractors registers functions used to read verified client IP and request ID
// from *http.Request without introducing import cycles with httpx.
func ConfigureRequestExtractors(clientIP func(*http.Request) string, requestID func(*http.Request) string) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	defaultIPFn = clientIP
	defaultReqIDFn = requestID
}

// SetDefault sets the package-wide system log recorder.
func SetDefault(r *Recorder) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	defaultRecorder = r
}

// Default returns the package-wide system log recorder (may be nil).
func Default() *Recorder {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultRecorder
}

// Record enqueues an event on the default recorder if configured.
func Record(ev Event) {
	if r := Default(); r != nil {
		r.Record(ev)
	}
}

// RecordFromRequest enriches ev with HTTP request metadata and enqueues it on the default recorder.
func RecordFromRequest(req *http.Request, ev Event) {
	if r := Default(); r != nil {
		r.RecordFromRequest(req, ev)
	}
}

// NewRecorder creates a new Recorder backed by dbMgr.
func NewRecorder(dbMgr *db.Manager, opts Options) *Recorder {
	qSize := opts.QueueSize
	if qSize <= 0 {
		qSize = defaultQueueSize
	}
	retDays := opts.RetentionDays
	if retDays <= 0 {
		retDays = defaultRetentionDays
	}
	return &Recorder{
		db:            dbMgr,
		queue:         make(chan Event, qSize),
		retentionDays: retDays,
		clientIPFn:    opts.ClientIPFunc,
		requestIDFn:   opts.RequestIDFunc,
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func normalizeEvent(ev Event) Event {
	if ev.ID == uuid.Nil {
		ev.ID = id.New()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	switch strings.ToLower(strings.TrimSpace(ev.Level)) {
	case LevelDebug:
		ev.Level = LevelDebug
	case LevelWarn, "warning":
		ev.Level = LevelWarn
	case LevelError:
		ev.Level = LevelError
	case LevelSecurity:
		ev.Level = LevelSecurity
	default:
		ev.Level = LevelInfo
	}
	ev.Category = truncate(strings.ToLower(strings.TrimSpace(ev.Category)), 64)
	if ev.Category == "" {
		ev.Category = CategorySystem
	}
	ev.Action = truncate(strings.TrimSpace(ev.Action), maxFieldLen)
	if ev.Action == "" {
		ev.Action = "system.event"
	}
	switch strings.ToLower(strings.TrimSpace(ev.Outcome)) {
	case OutcomeFailure, "failed", "error":
		ev.Outcome = OutcomeFailure
	case OutcomeDenied, "rejected", "forbidden":
		ev.Outcome = OutcomeDenied
	default:
		ev.Outcome = OutcomeSuccess
	}
	ev.Message = truncate(RedactString(strings.TrimSpace(ev.Message)), maxMessageLen)
	ev.ActorEmail = truncate(strings.TrimSpace(ev.ActorEmail), maxFieldLen)
	ev.ActorName = truncate(strings.TrimSpace(ev.ActorName), maxFieldLen)
	ev.TargetType = truncate(strings.TrimSpace(ev.TargetType), 64)
	ev.TargetID = truncate(strings.TrimSpace(ev.TargetID), maxFieldLen)
	ev.TargetLabel = truncate(strings.TrimSpace(ev.TargetLabel), maxFieldLen)
	ev.IPAddress = truncate(strings.TrimSpace(ev.IPAddress), 64)
	ev.UserAgent = truncate(strings.TrimSpace(ev.UserAgent), maxUserAgentLen)
	ev.RequestID = truncate(strings.TrimSpace(ev.RequestID), 64)
	ev.HTTPMethod = truncate(strings.ToUpper(strings.TrimSpace(ev.HTTPMethod)), 16)
	ev.HTTPPath = truncate(strings.TrimSpace(ev.HTTPPath), 256)
	ev.Details = RedactDetails(ev.Details)
	return ev
}

// Record sanitizes and enqueues an event without blocking callers.
func (r *Recorder) Record(ev Event) {
	if r == nil {
		return
	}
	norm := normalizeEvent(ev)
	r.mu.RLock()
	closed := r.closed
	if closed {
		r.mu.RUnlock()
		return
	}
	select {
	case r.queue <- norm:
		r.mu.RUnlock()
	default:
		r.mu.RUnlock()
		n := r.dropped.Add(1)
		nowNs := time.Now().UnixNano()
		last := r.lastDropLogNs.Load()
		if nowNs-last > int64(30*time.Second) && r.lastDropLogNs.CompareAndSwap(last, nowNs) {
			slog.Warn("system_logs queue full; dropping event", "dropped_total", n, "action", norm.Action)
		}
	}
}

// RecordFromRequest extracts safe HTTP metadata from req and enqueues ev.
func (r *Recorder) RecordFromRequest(req *http.Request, ev Event) {
	if r == nil {
		return
	}
	if req != nil {
		if ev.IPAddress == "" {
			ev.IPAddress = r.extractClientIP(req)
		}
		if ev.UserAgent == "" {
			ev.UserAgent = req.UserAgent()
		}
		if ev.RequestID == "" {
			ev.RequestID = r.extractRequestID(req)
		}
		if ev.HTTPMethod == "" {
			ev.HTTPMethod = req.Method
		}
		if ev.HTTPPath == "" && req.URL != nil {
			ev.HTTPPath = req.URL.Path
		}
	}
	r.Record(ev)
}

func (r *Recorder) extractClientIP(req *http.Request) string {
	if r.clientIPFn != nil {
		return r.clientIPFn(req)
	}
	defaultMu.RLock()
	fn := defaultIPFn
	defaultMu.RUnlock()
	if fn != nil {
		return fn(req)
	}
	host := req.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func (r *Recorder) extractRequestID(req *http.Request) string {
	if r.requestIDFn != nil {
		return r.requestIDFn(req)
	}
	defaultMu.RLock()
	fn := defaultReqIDFn
	defaultMu.RUnlock()
	if fn != nil {
		return fn(req)
	}
	return strings.TrimSpace(req.Header.Get("X-Request-ID"))
}

// DroppedCount returns the number of events dropped due to a full queue.
func (r *Recorder) DroppedCount() int64 {
	if r == nil {
		return 0
	}
	return r.dropped.Load()
}

// WriteErrorCount returns the number of database write failures.
func (r *Recorder) WriteErrorCount() int64 {
	if r == nil {
		return 0
	}
	return r.writeErrors.Load()
}

// QueueLen returns the current number of buffered events awaiting persistence.
func (r *Recorder) QueueLen() int {
	if r == nil {
		return 0
	}
	return len(r.queue)
}

// Start runs the background writer and daily retention cleanup loop until ctx is cancelled.
// On cancellation it drains any queued events using a short bounded shutdown context.
func (r *Recorder) Start(ctx context.Context) {
	if r == nil {
		return
	}
	r.wg.Add(1)
	defer r.wg.Done()

	cleanupTicker := time.NewTicker(24 * time.Hour)
	defer cleanupTicker.Stop()

	for {
		select {
		case ev := <-r.queue:
			r.persist(ctx, ev)
		case <-cleanupTicker.C:
			if r.retentionDays > 0 {
				if deleted, err := Cleanup(ctx, r.db, r.retentionDays); err != nil {
					slog.Warn("system_logs retention cleanup failed", "err", err)
				} else if deleted > 0 {
					slog.Info("purged expired system_logs rows", "count", deleted, "retention_days", r.retentionDays)
				}
			}
		case <-ctx.Done():
			r.drainOnShutdown()
			return
		}
	}
}

func (r *Recorder) drainOnShutdown() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()

	drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		select {
		case ev := <-r.queue:
			r.persist(drainCtx, ev)
		default:
			return
		}
	}
}

func (r *Recorder) persist(ctx context.Context, ev Event) {
	if r.db == nil || r.db.ActivePool() == nil {
		return
	}
	rawDetails, err := json.Marshal(ev.Details)
	if err != nil {
		rawDetails = []byte("{}")
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err = r.db.Exec(pctx, `
		INSERT INTO system_logs (
			id, level, category, action, outcome, message,
			actor_user_id, actor_email, actor_name, workspace_id,
			target_type, target_id, target_label,
			ip_address, user_agent, request_id, http_method, http_path, http_status,
			details, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13,
			$14, $15, $16, $17, $18, $19,
			$20, $21
		)
	`,
		ev.ID, ev.Level, ev.Category, ev.Action, ev.Outcome, ev.Message,
		ev.ActorUserID, ev.ActorEmail, ev.ActorName, ev.WorkspaceID,
		ev.TargetType, ev.TargetID, ev.TargetLabel,
		ev.IPAddress, ev.UserAgent, ev.RequestID, ev.HTTPMethod, ev.HTTPPath, ev.HTTPStatus,
		rawDetails, ev.CreatedAt,
	)
	if err != nil {
		r.writeErrors.Add(1)
		slog.Warn("failed to persist system_logs row", "action", ev.Action, "category", ev.Category, "err", err)
	}
}

// Cleanup deletes system_logs rows older than retentionDays in bounded batches.
func Cleanup(ctx context.Context, dbMgr *db.Manager, retentionDays int) (int64, error) {
	if dbMgr == nil || dbMgr.ActivePool() == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	var totalDeleted int64
	for {
		tag, err := dbMgr.Exec(ctx, `
			DELETE FROM system_logs
			WHERE id IN (
				SELECT id FROM system_logs
				WHERE created_at < $1
				ORDER BY created_at ASC
				LIMIT $2
			)
		`, cutoff, cleanupBatchSize)
		if err != nil {
			return totalDeleted, err
		}
		affected := tag.RowsAffected()
		totalDeleted += affected
		if affected < cleanupBatchSize {
			break
		}
		select {
		case <-ctx.Done():
			return totalDeleted, ctx.Err()
		default:
		}
	}
	return totalDeleted, nil
}

// CategoryFromNodeAction maps node_audit_logs action strings to system_logs categories.
func CategoryFromNodeAction(action string) string {
	lower := strings.ToLower(strings.TrimSpace(action))
	switch {
	case strings.HasPrefix(lower, "printer."):
		return CategoryPrinter
	case strings.HasPrefix(lower, "compute."), strings.HasPrefix(lower, "mcp."):
		return CategoryCompute
	case strings.HasPrefix(lower, "release."), strings.HasPrefix(lower, "ota."):
		return CategoryRelease
	case strings.HasPrefix(lower, "auth_code."), strings.HasPrefix(lower, "security."):
		return CategorySecurity
	default:
		return CategoryNode
	}
}

// IntPtr is a small helper returning a pointer to an int.
func IntPtr(v int) *int { return &v }
