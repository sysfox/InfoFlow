package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

const (
	defaultLogRingSize   = 128
	defaultLogSubBufSize = 64
	defaultMaxLogHubJobs = 1024
	defaultMaxSubsPerJob = 64
	defaultLogJobIdleTTL = 10 * time.Minute
	defaultLogKeepalive  = 20 * time.Second
	defaultLogTailLines  = 200
	maxLogTailQueryLines = 2000
	logTailRPCTimeout    = 10 * time.Second
)

var (
	loadJobForLogFn = func(h *Handler, ctx context.Context, wsID, jobID uuid.UUID) (JobDTO, error) {
		return h.queryJobInWorkspaceForWrite(ctx, wsID, jobID)
	}
	nodeIsOnlineFn = func(h *Handler, nodeID uuid.UUID) bool {
		return h.hub != nil && h.hub.IsOnline(nodeID)
	}
	callNodeRPCFn = func(h *Handler, ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (node.RPCResponse, error) {
		if h.hub == nil {
			return node.RPCResponse{}, node.ErrNodeOffline
		}
		return h.hub.CallRPC(ctx, nodeID, op, payload, timeout)
	}
	sendNodeEnvelopeFn = func(h *Handler, nodeID uuid.UUID, env node.Envelope) error {
		if h.hub == nil {
			return node.ErrNodeOffline
		}
		return h.hub.SendEnvelope(nodeID, env)
	}
)

type logSubscriber struct {
	ch chan LogChunk
}

type jobLogStream struct {
	ring         []LogChunk
	ringStart    int
	ringCount    int
	ringOverflow bool
	subs         map[*logSubscriber]struct{}
	closed       bool
	lastTouch    time.Time
}

func (s *jobLogStream) appendRing(chunk LogChunk, maxLen int) {
	if maxLen <= 0 {
		return
	}
	if len(s.ring) < maxLen {
		s.ring = make([]LogChunk, maxLen)
	}
	if s.ringCount < maxLen {
		idx := (s.ringStart + s.ringCount) % maxLen
		s.ring[idx] = chunk
		s.ringCount++
		return
	}
	s.ring[s.ringStart] = chunk
	s.ringStart = (s.ringStart + 1) % maxLen
	s.ringOverflow = true
}

func (s *jobLogStream) snapshotRing() ([]LogChunk, bool) {
	if s.ringCount == 0 {
		return nil, s.ringOverflow
	}
	out := make([]LogChunk, s.ringCount)
	n := len(s.ring)
	for i := 0; i < s.ringCount; i++ {
		out[i] = s.ring[(s.ringStart+i)%n]
	}
	return out, s.ringOverflow
}

// LogHub fans out compute job log chunks to per-job SSE subscribers using bounded
// rings and non-blocking channels that drop oldest entries with an overflow marker.
type LogHub struct {
	mu            sync.Mutex
	streams       map[uuid.UUID]*jobLogStream
	ringSize      int
	subBufSize    int
	maxJobs       int
	maxSubsPerJob int
	idleTTL       time.Duration
	keepalive     time.Duration
	nowFn         func() time.Time
}

// NewLogHub creates a bounded LogHub with default per-job ring and subscriber limits.
func NewLogHub() *LogHub {
	return &LogHub{
		streams:       make(map[uuid.UUID]*jobLogStream),
		ringSize:      defaultLogRingSize,
		subBufSize:    defaultLogSubBufSize,
		maxJobs:       defaultMaxLogHubJobs,
		maxSubsPerJob: defaultMaxSubsPerJob,
		idleTTL:       defaultLogJobIdleTTL,
		keepalive:     defaultLogKeepalive,
		nowFn:         time.Now,
	}
}

func (h *LogHub) now() time.Time {
	if h.nowFn != nil {
		return h.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (h *LogHub) evictIdleLocked(now time.Time, forceOne bool) {
	var (
		oldestIdleID uuid.UUID
		oldestTime   time.Time
		foundOldest  bool
	)
	for id, st := range h.streams {
		if len(st.subs) > 0 {
			continue
		}
		if now.Sub(st.lastTouch) >= h.idleTTL {
			delete(h.streams, id)
			continue
		}
		if forceOne && (!foundOldest || st.lastTouch.Before(oldestTime)) {
			oldestIdleID = id
			oldestTime = st.lastTouch
			foundOldest = true
		}
	}
	if forceOne && len(h.streams) >= h.maxJobs && foundOldest {
		delete(h.streams, oldestIdleID)
	}
}

// Publish broadcasts a log chunk to all subscribers of jobID without blocking.
// Under slow consumers, oldest buffered chunks are dropped and replaced with an overflow marker.
func (h *LogHub) Publish(jobID uuid.UUID, chunk LogChunk) {
	if h == nil {
		return
	}
	now := h.now()
	if chunk.JobID == uuid.Nil {
		chunk.JobID = jobID
	}
	if chunk.Timestamp.IsZero() {
		chunk.Timestamp = now
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	st, ok := h.streams[jobID]
	if !ok {
		if len(h.streams) >= h.maxJobs {
			h.evictIdleLocked(now, true)
		}
		if len(h.streams) >= h.maxJobs {
			// All slots hold active subscribers; drop unsubscribed ring retention to stay strictly bounded.
			return
		}
		st = &jobLogStream{
			subs:      make(map[*logSubscriber]struct{}),
			lastTouch: now,
		}
		h.streams[jobID] = st
	}

	// Drop late non-EOF frames once EOF has closed the stream so EOF cannot be evicted.
	if st.closed && !chunk.EOF {
		return
	}

	st.lastTouch = now
	if chunk.EOF {
		st.closed = true
	}
	st.appendRing(chunk, h.ringSize)

	marker := LogChunk{
		JobID:     jobID,
		Stream:    "system",
		Data:      "[log stream overflow: older chunks dropped]\n",
		Timestamp: now,
		Overflow:  true,
	}

	for sub := range st.subs {
		pushChunkNonBlocking(sub.ch, chunk, marker)
	}
}

func pushChunkNonBlocking(ch chan LogChunk, chunk, marker LogChunk) {
	select {
	case ch <- chunk:
		return
	default:
	}

	// Slow subscriber buffer is full: drop oldest chunk(s) to make room for overflow marker + newest chunk.
	if cap(ch) >= 2 {
		select {
		case <-ch:
		default:
		}
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- marker:
		default:
		}
		select {
		case ch <- chunk:
		default:
		}
		return
	}

	// Buffer size 1: drop oldest and retain the newest chunk marked with Overflow=true.
	select {
	case <-ch:
	default:
	}
	chunk.Overflow = true
	select {
	case ch <- chunk:
	default:
	}
}

func closedLogSub() ([]LogChunk, bool, <-chan LogChunk, func(), bool) {
	ch := make(chan LogChunk)
	close(ch)
	return nil, false, ch, func() {}, false
}

// Subscribe registers a live bounded subscriber channel for jobID.
// When maxJobs or maxSubsPerJob is exceeded, it returns a closed channel and a no-op unsubscribe.
// Calling unsubscribe removes the subscriber and closes its channel safely.
func (h *LogHub) Subscribe(jobID uuid.UUID) (<-chan LogChunk, func()) {
	_, _, ch, unsub, _ := h.subscribeInternal(jobID, false)
	return ch, unsub
}

// SubscribeWithReplay atomically snapshots the recent per-job ring and subscribes to future chunks.
// Returns ok=false when maxJobs or maxSubsPerJob prevents registering a new subscriber.
func (h *LogHub) SubscribeWithReplay(jobID uuid.UUID) ([]LogChunk, bool, <-chan LogChunk, func(), bool) {
	return h.subscribeInternal(jobID, true)
}

func (h *LogHub) subscribeInternal(jobID uuid.UUID, withReplay bool) ([]LogChunk, bool, <-chan LogChunk, func(), bool) {
	if h == nil {
		return closedLogSub()
	}
	now := h.now()

	h.mu.Lock()
	st, ok := h.streams[jobID]
	if !ok {
		if len(h.streams) >= h.maxJobs {
			h.evictIdleLocked(now, true)
		}
		if len(h.streams) >= h.maxJobs {
			h.mu.Unlock()
			return closedLogSub()
		}
		st = &jobLogStream{
			subs:      make(map[*logSubscriber]struct{}),
			lastTouch: now,
		}
		h.streams[jobID] = st
	} else if h.maxSubsPerJob > 0 && len(st.subs) >= h.maxSubsPerJob {
		h.mu.Unlock()
		return closedLogSub()
	}
	sub := &logSubscriber{
		ch: make(chan LogChunk, h.subBufSize),
	}
	st.lastTouch = now
	var (
		replay     []LogChunk
		overflowed bool
	)
	if withReplay {
		replay, overflowed = st.snapshotRing()
	}
	st.subs[sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if cur, exists := h.streams[jobID]; exists {
				if _, present := cur.subs[sub]; present {
					delete(cur.subs, sub)
					close(sub.ch)
				}
				cur.lastTouch = h.now()
				if cur.closed && len(cur.subs) == 0 {
					delete(h.streams, jobID)
				}
			}
			if len(h.streams) > h.maxJobs/2 {
				h.evictIdleLocked(h.now(), false)
			}
			h.mu.Unlock()
		})
	}
	return replay, overflowed, sub.ch, unsubscribe, true
}

// verifyStreamPrincipal checks that the caller's session/PAT and user account remain active
// during long-lived compute SSE streams. Returns true when DB is unavailable in unit tests
// without a configured pool (caller still re-runs ACL checks).
func (h *Handler) verifyStreamPrincipal(ctx context.Context, p auth.Principal) bool {
	if h.db == nil || h.db.ActivePool() == nil {
		return true
	}
	var active bool
	var err error
	switch {
	case p.AuthKind == auth.AuthCookie && p.SessionHash != "":
		err = h.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM user_sessions s
				JOIN users u ON u.id = s.user_id
				WHERE s.token_hash = $1
				  AND s.user_id = $2
				  AND s.expires_at > NOW()
				  AND u.is_active = TRUE
			)
		`, p.SessionHash, p.UserID).Scan(&active)
	case p.AuthKind == auth.AuthPAT && p.TokenHash != "":
		err = h.db.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM api_tokens t
				JOIN users u ON u.id = t.user_id
				WHERE t.token_hash = $1
				  AND t.user_id = $2
				  AND (t.expires_at IS NULL OR t.expires_at > NOW())
				  AND u.is_active = TRUE
			)
		`, p.TokenHash, p.UserID).Scan(&active)
	default:
		err = h.db.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND is_active = TRUE)
		`, p.UserID).Scan(&active)
	}
	return err == nil && active
}

func (h *Handler) authorizeJobLogAccess(ctx context.Context, wsID, jobID, userID uuid.UUID) (JobDTO, error) {
	wsRole, err := getWorkspaceRoleFn(ctx, h.db, wsID, userID)
	if err != nil {
		return JobDTO{}, err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return JobDTO{}, httpx.Forbidden("FORBIDDEN", "guests cannot access compute job logs")
	}

	job, err := loadJobForLogFn(h, ctx, wsID, jobID)
	if err != nil {
		return JobDTO{}, err
	}
	access, err := h.authorizeJobNodePtr(ctx, wsID, job, userID, false)
	if err != nil {
		return JobDTO{}, err
	}
	if !access.IsAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return JobDTO{}, httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can access this job's logs")
	}
	return job, nil
}

func parseTailParams(r *http.Request) (tailLines, maxBytes int) {
	tailLines = defaultLogTailLines
	if raw := strings.TrimSpace(r.URL.Query().Get("tail_lines")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > maxLogTailQueryLines {
				n = maxLogTailQueryLines
			}
			tailLines = n
		}
	}
	maxBytes = maxLogTailBytes
	if raw := strings.TrimSpace(r.URL.Query().Get("max_bytes")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > maxLogTailBytes {
				n = maxLogTailBytes
			}
			maxBytes = n
		}
	}
	return tailLines, maxBytes
}

func sliceLogTail(raw string, tailLines, maxBytes int) (string, bool) {
	if raw == "" {
		return "", false
	}
	truncated := false
	// Sanitize invalid UTF-8 before slicing so replacement runes cannot expand past maxBytes.
	out := strings.ToValidUTF8(raw, "\uFFFD")

	if tailLines > 0 {
		hasTrailingNL := strings.HasSuffix(out, "\n")
		trimmed := out
		if hasTrailingNL {
			trimmed = out[:len(out)-1]
		}
		lines := strings.Split(trimmed, "\n")
		if len(lines) > tailLines {
			lines = lines[len(lines)-tailLines:]
			out = strings.Join(lines, "\n")
			if hasTrailingNL {
				out += "\n"
			}
			truncated = true
		}
	}

	if maxBytes > 0 && len(out) > maxBytes {
		out = truncateLogTail(out, maxBytes)
		truncated = true
	}
	return out, truncated
}

func extractLogRPCPayload(raw json.RawMessage) (logs string, truncated bool) {
	if len(raw) == 0 {
		return "", false
	}
	var payload struct {
		Logs      string `json:"logs"`
		Data      string `json:"data"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", false
	}
	if payload.Logs != "" {
		return payload.Logs, payload.Truncated
	}
	return payload.Data, payload.Truncated
}

// JobLogsDTO represents bounded tail log text returned for a compute job.
type JobLogsDTO struct {
	JobID     uuid.UUID `json:"job_id"`
	Status    string    `json:"status"`
	Stream    string    `json:"stream"`
	Logs      string    `json:"logs"`
	Truncated bool      `json:"truncated"`
	Source    string    `json:"source"`
}

// TruncateLogTail sanitizes invalid UTF-8 and returns the last maxBytes bytes on a valid rune boundary.
func TruncateLogTail(s string, maxBytes int) string {
	return truncateLogTail(strings.ToValidUTF8(s, "\uFFFD"), maxBytes)
}

// GetJobLogsData authorizes access and returns up to 64 KiB of tail logs for a compute job.
func (h *Handler) GetJobLogsData(ctx context.Context, wsID, jobID, userID uuid.UUID, tailLines, maxBytes int) (JobLogsDTO, error) {
	job, err := h.authorizeJobLogAccess(ctx, wsID, jobID, userID)
	if err != nil {
		return JobLogsDTO{}, err
	}

	if tailLines <= 0 {
		tailLines = defaultLogTailLines
	} else if tailLines > maxLogTailQueryLines {
		tailLines = maxLogTailQueryLines
	}
	if maxBytes <= 0 || maxBytes > maxLogTailBytes {
		maxBytes = maxLogTailBytes
	}

	if job.Status == "queued" {
		return JobLogsDTO{
			JobID:     job.ID,
			Status:    job.Status,
			Stream:    "combined",
			Logs:      "",
			Truncated: false,
			Source:    "queued",
		}, nil
	}

	if !isTerminalJobStatus(job.Status) && job.NodeID != nil && nodeIsOnlineFn(h, *job.NodeID) {
		resp, rpcErr := callNodeRPCFn(h, ctx, *job.NodeID, "compute.job_log_tail", map[string]any{
			"job_id":       job.ID.String(),
			"workspace_id": wsID.String(),
			"task_dir":     job.TaskDir,
			"tail_lines":   tailLines,
			"max_bytes":    maxBytes,
		}, logTailRPCTimeout)
		if rpcErr == nil && resp.OK {
			rawLogs, rpcTrunc := extractLogRPCPayload(resp.Payload)
			sliced, localTrunc := sliceLogTail(rawLogs, tailLines, maxBytes)
			return JobLogsDTO{
				JobID:     job.ID,
				Status:    job.Status,
				Stream:    "combined",
				Logs:      sliced,
				Truncated: rpcTrunc || localTrunc,
				Source:    "agent_rpc",
			}, nil
		}
		if errors.Is(rpcErr, context.Canceled) || errors.Is(rpcErr, context.DeadlineExceeded) {
			return JobLogsDTO{}, httpx.NewError(http.StatusGatewayTimeout, "NODE_TIMEOUT", "timed out fetching job logs")
		}
	}

	source := "db_tail"
	rawTail := job.LogTail
	if rawTail == "" && h.logHub != nil {
		replay, _ := h.snapshotJobRing(job.ID)
		if len(replay) > 0 {
			var b strings.Builder
			for _, ch := range replay {
				if ch.Data != "" {
					b.WriteString(ch.Data)
				}
			}
			rawTail = b.String()
			source = "buffer"
		}
	}
	sliced, truncated := sliceLogTail(rawTail, tailLines, maxBytes)
	return JobLogsDTO{
		JobID:     job.ID,
		Status:    job.Status,
		Stream:    "combined",
		Logs:      sliced,
		Truncated: truncated,
		Source:    source,
	}, nil
}

// GetJobLogs returns up to 64 KiB of tail logs for a compute job from the live agent RPC
// (when active and online) or from the persisted compute_jobs.log_tail column.
func (h *Handler) GetJobLogs(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	tailLines, maxBytes := parseTailParams(r)
	res, err := h.GetJobLogsData(r.Context(), wsID, jobID, p.UserID, tailLines, maxBytes)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) snapshotJobRing(jobID uuid.UUID) ([]LogChunk, bool) {
	if h.logHub == nil {
		return nil, false
	}
	h.logHub.mu.Lock()
	defer h.logHub.mu.Unlock()
	st, ok := h.logHub.streams[jobID]
	if !ok {
		return nil, false
	}
	return st.snapshotRing()
}

func writeSSELogEvent(w http.ResponseWriter, flusher http.Flusher, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// StreamJobLogsSSE streams live log chunks for a single compute job over Server-Sent Events.
// Strictly restricted to the job submitter or workspace owner/admin.
func (h *Handler) StreamJobLogsSSE(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	job, err := h.authorizeJobLogAccess(r.Context(), wsID, jobID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteError(w, httpx.NewError(http.StatusInternalServerError, "STREAM_UNSUPPORTED", "streaming is not supported by response writer"))
		return
	}
	if h.logHub == nil {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "LOG_HUB_UNAVAILABLE", "live log hub is unavailable"))
		return
	}

	// Subscribe before committing SSE headers so capacity rejections return clean JSON 503
	// and no concurrent chunks are lost before emitting the initial snapshot.
	var (
		replay     []LogChunk
		overflowed bool
		ch         <-chan LogChunk
		unsub      func()
		subscribed bool
	)
	if !isTerminalJobStatus(job.Status) {
		replay, overflowed, ch, unsub, subscribed = h.logHub.SubscribeWithReplay(job.ID)
		if !subscribed {
			httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "LOG_STREAM_BUSY", "log stream capacity exceeded, please retry"))
			return
		}
		defer unsub()
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	if isTerminalJobStatus(job.Status) {
		if job.LogTail != "" {
			_ = writeSSELogEvent(w, flusher, "log", LogChunk{
				JobID:  job.ID,
				Stream: "stdout",
				Data:   strings.ToValidUTF8(job.LogTail, "\uFFFD"),
				EOF:    true,
			})
		}
		_ = writeSSELogEvent(w, flusher, "done", map[string]any{
			"job_id": job.ID,
			"status": job.Status,
		})
		return
	}

	if overflowed {
		if err := writeSSELogEvent(w, flusher, "log", LogChunk{
			JobID:     job.ID,
			Stream:    "system",
			Data:      "[log stream overflow: older chunks dropped]\n",
			Timestamp: time.Now().UTC(),
			Overflow:  true,
		}); err != nil {
			return
		}
	}
	for _, chunk := range replay {
		if err := writeSSELogEvent(w, flusher, "log", chunk); err != nil {
			return
		}
		if chunk.EOF {
			_ = writeSSELogEvent(w, flusher, "done", map[string]any{"job_id": job.ID})
			return
		}
	}

	keepaliveInterval := h.logHub.keepalive
	if keepaliveInterval <= 0 {
		keepaliveInterval = defaultLogKeepalive
	}
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !h.verifyStreamPrincipal(r.Context(), p) {
				return
			}
			if _, err := h.authorizeJobLogAccess(r.Context(), wsID, jobID, p.UserID); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case chunk, open := <-ch:
			if !open {
				return
			}
			if err := writeSSELogEvent(w, flusher, "log", chunk); err != nil {
				return
			}
			if chunk.EOF {
				_ = writeSSELogEvent(w, flusher, "done", map[string]any{"job_id": job.ID})
				return
			}
		}
	}
}
