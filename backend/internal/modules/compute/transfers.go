package compute

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/jackc/pgx/v5"
)

const (
	defaultTransferTTL   = 60 * time.Second
	defaultMaxTransfers  = 256
	defaultMaxBundleMB   = int64(1024) // 1 GiB
	defaultRetentionDays = 30
	maxRetentionDays     = 3650 // cap ~10 years to avoid time.Duration overflow
	bundleAckTimeout     = 60 * time.Second
	streamBufSize        = 32 * 1024
	maxTicketLen         = 512
)

var (
	ErrTransferExpired  = errors.New("transfer ticket expired")
	ErrTransferAborted  = errors.New("transfer aborted")
	ErrTransferTooLarge = errors.New("transfer exceeds maximum allowed size")
	ErrTransferFull     = errors.New("transfer registry at capacity")
)

// TransferDirection identifies whether the agent pulls from or pushes to the server.
type TransferDirection string

const (
	TransferPull TransferDirection = "pull" // Server -> Agent (bundle upload)
	TransferPush TransferDirection = "push" // Agent -> Server (artifact download / archive)
)

// TransferMeta holds server-side metadata bound to a single-use HMAC transfer ticket.
type TransferMeta struct {
	ID          uuid.UUID         `json:"id"`
	Direction   TransferDirection `json:"direction"`
	NodeID      uuid.UUID         `json:"node_id"`
	WorkspaceID uuid.UUID         `json:"workspace_id"`
	BundleID    *uuid.UUID        `json:"bundle_id,omitempty"`
	JobID       *uuid.UUID        `json:"job_id,omitempty"`
	Filename    string            `json:"filename,omitempty"`
	RelPath     string            `json:"rel_path,omitempty"`
	SizeBytes   int64             `json:"size_bytes,omitempty"`
	MaxBytes    int64             `json:"max_bytes,omitempty"`
	SHA256      string            `json:"sha256,omitempty"`
}

type transferEntry struct {
	tokenID   string
	meta      TransferMeta
	reader    io.ReadCloser
	writer    io.WriteCloser
	onHeaders func(http.Header)
	expiresAt time.Time
}

func (e *transferEntry) closeWithErr(err error) {
	if e.reader != nil {
		closeStreamWithErr(e.reader, err)
	}
	if e.writer != nil {
		closeStreamWithErr(e.writer, err)
	}
}

func closeStreamWithErr(c io.Closer, err error) {
	if c == nil {
		return
	}
	if err != nil {
		if ce, ok := c.(interface{ CloseWithError(error) error }); ok {
			_ = ce.CloseWithError(err)
			return
		}
	}
	_ = c.Close()
}

// TransferRegistry manages bounded, single-use, HMAC-signed zero-disk streaming transfers.
type TransferRegistry struct {
	secret     []byte
	maxEntries int
	ttl        time.Duration
	nowFn      func() time.Time

	mu      sync.Mutex
	entries map[string]*transferEntry
}

// NewTransferRegistry creates a TransferRegistry signed with secret and capped at maxEntries.
// If secret is empty, a random 32-byte ephemeral key is generated.
func NewTransferRegistry(secret string, maxEntries int) *TransferRegistry {
	var key []byte
	if secret != "" {
		key = []byte(secret)
	} else {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("crypto/rand unavailable: " + err.Error())
		}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxTransfers
	}
	return &TransferRegistry{
		secret:     key,
		maxEntries: maxEntries,
		ttl:        defaultTransferTTL,
		nowFn:      time.Now,
		entries:    make(map[string]*transferEntry),
	}
}

func (r *TransferRegistry) now() time.Time {
	if r.nowFn != nil {
		return r.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (r *TransferRegistry) sign(payload string) string {
	mac := hmac.New(sha256.New, r.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func (r *TransferRegistry) verifyMAC(payload, sigHex string) bool {
	got, err := hex.DecodeString(sigHex)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, r.secret)
	mac.Write([]byte(payload))
	return hmac.Equal(got, mac.Sum(nil))
}

func randomTokenID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (r *TransferRegistry) collectExpiredLocked(now time.Time) []*transferEntry {
	var expired []*transferEntry
	for k, e := range r.entries {
		if now.After(e.expiresAt) {
			expired = append(expired, e)
			delete(r.entries, k)
		}
	}
	return expired
}

func clampTransferTTL(ttl time.Duration, fallback time.Duration) time.Duration {
	if ttl <= 0 {
		return fallback
	}
	if ttl < 10*time.Second {
		return 10 * time.Second
	}
	if ttl > 15*time.Minute {
		return 15 * time.Minute
	}
	return ttl
}

func (r *TransferRegistry) registerWithTTL(meta TransferMeta, reader io.ReadCloser, writer io.WriteCloser, ttl time.Duration) (string, time.Time, error) {
	return r.registerWithHeaders(meta, reader, writer, ttl, nil)
}

func (r *TransferRegistry) registerWithHeaders(meta TransferMeta, reader io.ReadCloser, writer io.WriteCloser, ttl time.Duration, onHeaders func(http.Header)) (string, time.Time, error) {
	tokenID, err := randomTokenID()
	if err != nil {
		return "", time.Time{}, err
	}
	if meta.ID == uuid.Nil {
		meta.ID = id.New()
	}

	now := r.now()
	if ttl <= 0 {
		ttl = r.ttl
	}
	expiresAt := now.Add(ttl)

	r.mu.Lock()
	expired := r.collectExpiredLocked(now)
	if len(r.entries) >= r.maxEntries {
		r.mu.Unlock()
		for _, e := range expired {
			e.closeWithErr(ErrTransferExpired)
		}
		return "", time.Time{}, ErrTransferFull
	}
	r.entries[tokenID] = &transferEntry{
		tokenID:   tokenID,
		meta:      meta,
		reader:    reader,
		writer:    writer,
		onHeaders: onHeaders,
		expiresAt: expiresAt,
	}
	r.mu.Unlock()

	for _, e := range expired {
		e.closeWithErr(ErrTransferExpired)
	}

	payload := tokenID + "." + strconv.FormatInt(expiresAt.UnixNano(), 10) + "." + string(meta.Direction)
	return payload + "." + r.sign(payload), expiresAt, nil
}

func (r *TransferRegistry) register(meta TransferMeta, reader io.ReadCloser, writer io.WriteCloser) (string, time.Time, error) {
	return r.registerWithTTL(meta, reader, writer, r.ttl)
}

// CreatePullTicket registers a server->agent stream (GET) and returns its single-use HMAC ticket.
func (r *TransferRegistry) CreatePullTicket(meta TransferMeta, reader io.ReadCloser) (string, time.Time, error) {
	if reader == nil {
		return "", time.Time{}, errors.New("pull transfer reader must not be nil")
	}
	meta.Direction = TransferPull
	return r.register(meta, reader, nil)
}

// CreatePullTicketWithTTL registers a server->agent stream (GET) with a bounded TTL (10s..15m).
func (r *TransferRegistry) CreatePullTicketWithTTL(meta TransferMeta, reader io.ReadCloser, ttl time.Duration) (string, time.Time, error) {
	if reader == nil {
		return "", time.Time{}, errors.New("pull transfer reader must not be nil")
	}
	meta.Direction = TransferPull
	return r.registerWithTTL(meta, reader, nil, clampTransferTTL(ttl, r.ttl))
}

// CreatePushTicket registers an agent->server stream (PUT) and returns its single-use HMAC ticket.
func (r *TransferRegistry) CreatePushTicket(meta TransferMeta, writer io.WriteCloser) (string, time.Time, error) {
	if writer == nil {
		return "", time.Time{}, errors.New("push transfer writer must not be nil")
	}
	meta.Direction = TransferPush
	return r.register(meta, nil, writer)
}

// CreatePushTicketWithTTL registers an agent->server stream (PUT) with a bounded TTL (10s..15m).
func (r *TransferRegistry) CreatePushTicketWithTTL(meta TransferMeta, writer io.WriteCloser, ttl time.Duration) (string, time.Time, error) {
	return r.CreatePushTicketWithHeaders(meta, writer, ttl, nil)
}

// CreatePushTicketWithHeaders registers an agent->server stream (PUT) with a bounded TTL
// and an optional callback invoked with a clone of the incoming request headers before body copy begins.
func (r *TransferRegistry) CreatePushTicketWithHeaders(meta TransferMeta, writer io.WriteCloser, ttl time.Duration, onHeaders func(http.Header)) (string, time.Time, error) {
	if writer == nil {
		return "", time.Time{}, errors.New("push transfer writer must not be nil")
	}
	meta.Direction = TransferPush
	return r.registerWithHeaders(meta, nil, writer, clampTransferTTL(ttl, r.ttl), onHeaders)
}

// Len returns the number of unclaimed tickets currently held in memory.
func (r *TransferRegistry) Len() int {
	r.mu.Lock()
	n := len(r.entries)
	r.mu.Unlock()
	return n
}

// Abort removes an unclaimed ticket and closes its attached pipe with err
// (defaulting to ErrTransferAborted when err is nil). Returns true if a live
// ticket entry was found and aborted.
func (r *TransferRegistry) Abort(ticket string, err error) bool {
	tokenID, _, _, ok := splitTicketParts(ticket)
	if !ok {
		return false
	}
	r.mu.Lock()
	e := r.entries[tokenID]
	delete(r.entries, tokenID)
	r.mu.Unlock()
	if e == nil {
		return false
	}
	if err == nil {
		err = ErrTransferAborted
	}
	e.closeWithErr(err)
	return true
}

// AbortPushForNode verifies ticket signature, push direction, node ownership, and
// optional jobID before removing an unclaimed push ticket and closing its pipe writer with err.
func (r *TransferRegistry) AbortPushForNode(nodeID uuid.UUID, ticket string, jobID uuid.UUID, err error) bool {
	tokenID, dir, _, parseErr := r.parseAndVerifyTicket(ticket)
	if parseErr != nil || dir != TransferPush {
		return false
	}
	r.mu.Lock()
	e := r.entries[tokenID]
	if e == nil || e.meta.Direction != TransferPush || e.meta.NodeID != nodeID {
		r.mu.Unlock()
		return false
	}
	if jobID != uuid.Nil && (e.meta.JobID == nil || *e.meta.JobID != jobID) {
		r.mu.Unlock()
		return false
	}
	delete(r.entries, tokenID)
	r.mu.Unlock()
	if err == nil {
		err = ErrTransferAborted
	}
	e.closeWithErr(err)
	return true
}

// AbortAll removes all unclaimed tickets and closes their attached pipes.
func (r *TransferRegistry) AbortAll() {
	r.mu.Lock()
	list := make([]*transferEntry, 0, len(r.entries))
	for k, e := range r.entries {
		list = append(list, e)
		delete(r.entries, k)
	}
	r.mu.Unlock()
	for _, e := range list {
		e.closeWithErr(ErrTransferAborted)
	}
}

// CleanupExpired sweeps expired unclaimed entries and closes their pipes outside the lock.
func (r *TransferRegistry) CleanupExpired() {
	now := r.now()
	r.mu.Lock()
	expired := r.collectExpiredLocked(now)
	r.mu.Unlock()
	for _, e := range expired {
		e.closeWithErr(ErrTransferExpired)
	}
}

func splitTicketParts(ticket string) (tokenID, expStr, dir string, ok bool) {
	if ticket == "" || len(ticket) > maxTicketLen {
		return "", "", "", false
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

func (r *TransferRegistry) parseAndVerifyTicket(ticket string) (tokenID string, dir TransferDirection, expiresAt time.Time, err error) {
	if ticket == "" || len(ticket) > maxTicketLen {
		return "", "", time.Time{}, httpx.Forbidden("INVALID_TICKET", "invalid transfer ticket")
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != 4 {
		return "", "", time.Time{}, httpx.Forbidden("INVALID_TICKET", "invalid transfer ticket")
	}
	tokenID, expStr, dirRaw, sigHex := parts[0], parts[1], parts[2], parts[3]
	if dirRaw != string(TransferPull) && dirRaw != string(TransferPush) {
		return "", "", time.Time{}, httpx.Forbidden("INVALID_TICKET", "invalid transfer ticket")
	}
	payload := tokenID + "." + expStr + "." + dirRaw
	if !r.verifyMAC(payload, sigHex) {
		return "", "", time.Time{}, httpx.Forbidden("INVALID_TICKET", "invalid transfer ticket signature")
	}
	expNano, parseErr := strconv.ParseInt(expStr, 10, 64)
	if parseErr != nil {
		return "", "", time.Time{}, httpx.Forbidden("INVALID_TICKET", "invalid transfer ticket expiry")
	}
	expiresAt = time.Unix(0, expNano).UTC()
	return tokenID, TransferDirection(dirRaw), expiresAt, nil
}

// ServeAgentTransfer handles GET (pull bundle) and PUT (push artifact) streaming transfers
// authenticated by a single-use HMAC ticket with zero disk buffering on the master server.
func (r *TransferRegistry) ServeAgentTransfer(w http.ResponseWriter, req *http.Request) {
	// Disable per-request read deadline so main.go's ReadTimeout (30s) does not abort large streams.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	ticket := strings.TrimSpace(chi.URLParam(req, "ticket"))
	tokenID, dir, expiresAt, err := r.parseAndVerifyTicket(ticket)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	now := r.now()
	if now.After(expiresAt) {
		r.mu.Lock()
		e := r.entries[tokenID]
		delete(r.entries, tokenID)
		r.mu.Unlock()
		if e != nil {
			e.closeWithErr(ErrTransferExpired)
		}
		httpx.WriteError(w, httpx.Forbidden("TICKET_EXPIRED", "transfer ticket has expired"))
		return
	}

	if dir == TransferPull && req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpx.WriteError(w, httpx.NewError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET is required for pull transfers"))
		return
	}
	if dir == TransferPush && req.Method != http.MethodPut {
		w.Header().Set("Allow", http.MethodPut)
		httpx.WriteError(w, httpx.NewError(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "PUT is required for push transfers"))
		return
	}

	r.mu.Lock()
	entry, ok := r.entries[tokenID]
	if !ok {
		r.mu.Unlock()
		httpx.WriteError(w, httpx.NotFound("transfer ticket not found or already consumed"))
		return
	}
	if entry.meta.Direction != dir {
		r.mu.Unlock()
		httpx.WriteError(w, httpx.Forbidden("INVALID_TICKET", "transfer direction mismatch"))
		return
	}
	if hdrNodeID := strings.TrimSpace(req.Header.Get("X-Node-ID")); hdrNodeID != "" && hdrNodeID != entry.meta.NodeID.String() {
		r.mu.Unlock()
		httpx.WriteError(w, httpx.Forbidden("NODE_MISMATCH", "node ID does not match transfer ticket"))
		return
	}
	if now.After(entry.expiresAt) {
		delete(r.entries, tokenID)
		r.mu.Unlock()
		entry.closeWithErr(ErrTransferExpired)
		httpx.WriteError(w, httpx.Forbidden("TICKET_EXPIRED", "transfer ticket has expired"))
		return
	}
	// Single-use claim: delete before starting stream so replays fail immediately with 404.
	delete(r.entries, tokenID)
	r.mu.Unlock()

	if dir == TransferPull {
		servePullStream(w, req, entry)
		return
	}
	servePushStream(w, req, entry)
}

func servePullStream(w http.ResponseWriter, req *http.Request, entry *transferEntry) {
	done := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-req.Context().Done():
			closeStreamWithErr(entry.reader, req.Context().Err())
		case <-done:
		}
	}()
	defer func() {
		close(done)
		<-watcherDone
		_ = entry.reader.Close()
	}()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if entry.meta.Filename != "" {
		if cd := mime.FormatMediaType("attachment", map[string]string{"filename": entry.meta.Filename}); cd != "" {
			w.Header().Set("Content-Disposition", cd)
		}
	}
	w.WriteHeader(http.StatusOK)

	buf := make([]byte, streamBufSize)
	_, _ = io.CopyBuffer(w, entry.reader, buf)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func servePushStream(w http.ResponseWriter, req *http.Request, entry *transferEntry) {
	defer func() { _ = req.Body.Close() }()

	if entry.onHeaders != nil {
		entry.onHeaders(req.Header.Clone())
	}

	done := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-req.Context().Done():
			closeStreamWithErr(entry.writer, req.Context().Err())
		case <-done:
		}
	}()
	defer func() {
		close(done)
		<-watcherDone
	}()

	buf := make([]byte, streamBufSize)
	var written int64
	var copyErr error

	if entry.meta.MaxBytes > 0 {
		written, copyErr = io.CopyBuffer(entry.writer, io.LimitReader(req.Body, entry.meta.MaxBytes), buf)
		if copyErr == nil {
			var extra [1]byte
			nExtra, peekErr := req.Body.Read(extra[:])
			if nExtra > 0 {
				closeStreamWithErr(entry.writer, ErrTransferTooLarge)
				httpx.WriteError(w, httpx.NewError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
					fmt.Sprintf("transfer exceeds maximum allowed size of %d bytes", entry.meta.MaxBytes)))
				return
			}
			if peekErr != nil && !errors.Is(peekErr, io.EOF) {
				copyErr = peekErr
			}
		}
	} else {
		written, copyErr = io.CopyBuffer(entry.writer, req.Body, buf)
	}

	if copyErr != nil {
		closeStreamWithErr(entry.writer, copyErr)
		if req.Context().Err() != nil {
			return
		}
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to stream transfer body"))
		return
	}
	if err := req.Context().Err(); err != nil {
		closeStreamWithErr(entry.writer, err)
		return
	}
	if err := entry.writer.Close(); err != nil {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "TRANSFER_FAILED", "failed to finalize transfer stream"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"bytes": written})
}

// ServeAgentTransfer delegates GET/PUT /api/v1/agent/compute/transfers/{ticket} to the handler's TransferRegistry.
func (h *Handler) ServeAgentTransfer(w http.ResponseWriter, r *http.Request) {
	h.transfers.ServeAgentTransfer(w, r)
}

type pendingBundleAck struct {
	nodeID uuid.UUID
	ch     chan BundleAckPayload
	onFail func(error)
}

// BundleAckPayload is sent by a compute agent after completing a compute.bundle_receive pull.
type BundleAckPayload struct {
	BundleID  string     `json:"bundle_id"`
	OK        bool       `json:"ok"`
	SHA256    string     `json:"sha256"`
	SizeBytes int64      `json:"size_bytes"`
	Error     string     `json:"error,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (h *Handler) registerBundleAck(bundleID, nodeID uuid.UUID) (chan BundleAckPayload, error) {
	ch := make(chan BundleAckPayload, 1)
	h.bundleAcksMu.Lock()
	defer h.bundleAcksMu.Unlock()
	if len(h.bundleAcks) >= defaultMaxTransfers {
		return nil, ErrTransferFull
	}
	h.bundleAcks[bundleID] = pendingBundleAck{nodeID: nodeID, ch: ch}
	return ch, nil
}

func (h *Handler) setBundleAckFailHook(bundleID uuid.UUID, onFail func(error)) {
	h.bundleAcksMu.Lock()
	if pending, ok := h.bundleAcks[bundleID]; ok {
		pending.onFail = onFail
		h.bundleAcks[bundleID] = pending
	}
	h.bundleAcksMu.Unlock()
}

func (h *Handler) unregisterBundleAck(bundleID uuid.UUID) {
	h.bundleAcksMu.Lock()
	delete(h.bundleAcks, bundleID)
	h.bundleAcksMu.Unlock()
}

func (h *Handler) resolveBundleAck(nodeID uuid.UUID, ack BundleAckPayload) {
	bundleID, err := id.Parse(strings.TrimSpace(ack.BundleID))
	if err != nil {
		return
	}
	h.bundleAcksMu.Lock()
	pending, ok := h.bundleAcks[bundleID]
	h.bundleAcksMu.Unlock()
	if !ok || pending.nodeID != nodeID {
		return
	}
	select {
	case pending.ch <- ack:
	default:
	}
	if !ack.OK && pending.onFail != nil {
		msg := strings.TrimSpace(ack.Error)
		if msg == "" {
			msg = "compute node rejected bundle transfer"
		}
		pending.onFail(errors.New(msg))
	}
}

func sanitizeBundleFilename(name string) (string, string, error) {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	base := path.Base(name)
	var b strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || r == '"' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		cleaned = "bundle.zip"
	}
	runes := []rune(cleaned)
	if len(runes) > 200 {
		cleaned = string(runes[:200])
	}
	ext := bundleArchiveExt(cleaned)
	if ext == "" {
		return "", "", httpx.BadRequest("INVALID_BUNDLE_FORMAT", "bundle must be a .zip, .tar.gz, .tgz, or .tar archive")
	}
	return cleaned, ext, nil
}

func bundleArchiveExt(filename string) string {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		return ".tar.gz"
	case strings.HasSuffix(lower, ".tgz"):
		return ".tgz"
	case strings.HasSuffix(lower, ".tar"):
		return ".tar"
	case strings.HasSuffix(lower, ".zip"):
		return ".zip"
	default:
		return ""
	}
}

func (h *Handler) effectiveMaxBundleBytes(nodeCfg *node.ComputeConfig) int64 {
	maxMB := h.opts.MaxBundleMB
	if maxMB <= 0 {
		maxMB = defaultMaxBundleMB
	}
	if nodeCfg != nil && nodeCfg.MaxBundleMB > 0 && nodeCfg.MaxBundleMB < maxMB {
		maxMB = nodeCfg.MaxBundleMB
	}
	return maxMB << 20
}

func (h *Handler) loadNodeComputeConfig(ctx context.Context, nodeID uuid.UUID) (*node.ComputeConfig, error) {
	if h.db == nil || h.db.ActivePool() == nil {
		return nil, nil
	}
	var raw []byte
	err := h.db.QueryRow(ctx, `SELECT compute_config FROM nodes WHERE id = $1`, nodeID).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("compute node not found")
		}
		return nil, err
	}
	if len(raw) <= 2 {
		return nil, nil
	}
	var cfg node.ComputeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, nil
	}
	return &cfg, nil
}

const workspaceArtifactBytesSQL = `
	SELECT LEAST(
		COALESCE(SUM(
			CASE
				WHEN (artifacts_summary->>'total_bytes') ~ '^[0-9]{1,18}$'
				 AND length(artifacts_summary->>'total_bytes') <= 18
				THEN (artifacts_summary->>'total_bytes')::bigint
				ELSE 0
			END
		), 0),
		9223372036854775807::numeric
	)::bigint
	FROM compute_jobs
	WHERE workspace_id = $1 AND node_id = $2 AND artifacts_purged = FALSE AND artifacts_storage_backend = 'node'
`

func (h *Handler) queryWorkspaceUsedBytes(ctx context.Context, wsID, nodeID uuid.UUID) (int64, error) {
	if h.db == nil || h.db.ActivePool() == nil {
		return 0, nil
	}
	var bundleBytes, artifactBytes int64
	if err := h.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(size_bytes), 0)::bigint
		FROM compute_bundles
		WHERE workspace_id = $1 AND node_id = $2 AND storage_mode = 'node_cached'
	`, wsID, nodeID).Scan(&bundleBytes); err != nil {
		return 0, err
	}
	if err := h.db.QueryRow(ctx, workspaceArtifactBytesSQL, wsID, nodeID).Scan(&artifactBytes); err != nil {
		return 0, err
	}
	return bundleBytes + artifactBytes, nil
}

func resolveBundleStreamLimit(sizeHint, maxBundleBytes, remainingQuota int64) (streamLimit int64, limitMsg string, err error) {
	if sizeHint > maxBundleBytes {
		return 0, "", httpx.NewError(http.StatusRequestEntityTooLarge, "QUOTA_EXCEEDED",
			fmt.Sprintf("bundle exceeds maximum allowed size of %d bytes", maxBundleBytes))
	}
	if remainingQuota <= 0 || (sizeHint > 0 && sizeHint > remainingQuota) {
		return 0, "", httpx.NewError(http.StatusRequestEntityTooLarge, "QUOTA_EXCEEDED",
			"workspace storage quota exceeded on this compute node")
	}
	streamLimit = maxBundleBytes
	limitMsg = fmt.Sprintf("bundle exceeds maximum allowed size of %d bytes", maxBundleBytes)
	if remainingQuota < streamLimit {
		streamLimit = remainingQuota
		limitMsg = "workspace storage quota exceeded on this compute node"
	}
	return streamLimit, limitMsg, nil
}

func clampRetentionDays(days int) int {
	if days <= 0 {
		return defaultRetentionDays
	}
	if days > maxRetentionDays {
		return maxRetentionDays
	}
	return days
}

const insertBundleSQL = `
	INSERT INTO compute_bundles (
		id, workspace_id, node_id, uploaded_by, filename, size_bytes, sha256,
		storage_mode, storage_backend, storage_key, storage_bucket, upload_status, expires_at
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7,
		'node_cached', 'local', '', '', 'ready', $8
	)
	RETURNING ` + bundleSelectCols

// StreamBundleFromReader streams an input archive straight from r through an io.Pipe
// and a single-use HMAC pull ticket to an online compute node without writing to master disk.
// Shared by UploadBundle and MCP inline_files.
func (h *Handler) StreamBundleFromReader(
	ctx context.Context,
	wsID, nodeID, userID uuid.UUID,
	filename string,
	sizeHint int64,
	r io.Reader,
) (BundleDTO, error) {
	return h.streamBundleFromReader(ctx, wsID, nodeID, userID, filename, sizeHint, 0, r)
}

func (h *Handler) streamBundleFromReader(
	ctx context.Context,
	wsID, nodeID, userID uuid.UUID,
	filename string,
	sizeHint int64,
	maxBytesOverride int64,
	r io.Reader,
) (BundleDTO, error) {
	access, err := h.AuthorizeComputeAccess(ctx, wsID, nodeID, userID, false)
	if err != nil {
		return BundleDTO{}, err
	}
	if h.hub == nil || !h.hub.IsOnline(nodeID) {
		return BundleDTO{}, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
	}

	safeName, ext, err := sanitizeBundleFilename(filename)
	if err != nil {
		return BundleDTO{}, err
	}

	nodeCfg, err := h.loadNodeComputeConfig(ctx, nodeID)
	if err != nil {
		return BundleDTO{}, err
	}
	maxBundleBytes := h.effectiveMaxBundleBytes(nodeCfg)
	if maxBytesOverride > 0 && maxBytesOverride < maxBundleBytes {
		maxBundleBytes = maxBytesOverride
	}
	quotaBytes := int64(access.Binding.StorageQuotaGB) << 30
	usedBytes, err := h.queryWorkspaceUsedBytes(ctx, wsID, nodeID)
	if err != nil {
		return BundleDTO{}, err
	}
	remainingQuota := quotaBytes - usedBytes
	streamLimit, limitErrMsg, err := resolveBundleStreamLimit(sizeHint, maxBundleBytes, remainingQuota)
	if err != nil {
		return BundleDTO{}, err
	}
	limitErrCode := "QUOTA_EXCEEDED"

	bundleID := id.New()
	ackCh, err := h.registerBundleAck(bundleID, nodeID)
	if err != nil {
		return BundleDTO{}, httpx.NewError(http.StatusTooManyRequests, "TRANSFER_CAPACITY_EXCEEDED", "too many concurrent transfers")
	}
	defer h.unregisterBundleAck(bundleID)

	pr, pw := io.Pipe()
	ticket, expiresAt, err := h.transfers.CreatePullTicket(TransferMeta{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		BundleID:    &bundleID,
		Filename:    safeName,
		SizeBytes:   sizeHint,
		MaxBytes:    streamLimit,
	}, pr)
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		if errors.Is(err, ErrTransferFull) {
			return BundleDTO{}, httpx.NewError(http.StatusTooManyRequests, "TRANSFER_CAPACITY_EXCEEDED", "too many concurrent transfers")
		}
		return BundleDTO{}, err
	}
	h.setBundleAckFailHook(bundleID, func(failErr error) {
		h.transfers.Abort(ticket, failErr)
		_ = pw.CloseWithError(failErr)
	})

	wsPayload, err := json.Marshal(map[string]any{
		"bundle_id":    bundleID.String(),
		"workspace_id": wsID.String(),
		"filename":     safeName,
		"ext":          ext,
		"size_hint":    sizeHint,
		"max_bytes":    streamLimit,
		"ticket":       ticket,
		"transfer_url": "/api/v1/agent/compute/transfers/" + ticket,
		"expires_at":   expiresAt.UTC(),
	})
	if err != nil {
		h.transfers.Abort(ticket, err)
		_ = pw.Close()
		return BundleDTO{}, err
	}

	if err := h.hub.SendEnvelope(nodeID, node.Envelope{
		Type:    "compute.bundle_receive",
		ID:      bundleID.String(),
		Payload: wsPayload,
	}); err != nil {
		h.transfers.Abort(ticket, err)
		_ = pw.CloseWithError(err)
		if errors.Is(err, node.ErrNodeOffline) {
			return BundleDTO{}, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline")
		}
		return BundleDTO{}, err
	}

	stopWatch := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			h.transfers.Abort(ticket, ctx.Err())
			_ = pw.CloseWithError(ctx.Err())
		case <-stopWatch:
		}
	}()
	finishWatch := func() {
		close(stopWatch)
		<-watcherDone
	}

	hasher := sha256.New()
	buf := make([]byte, streamBufSize)
	written, copyErr := io.CopyBuffer(io.MultiWriter(pw, hasher), io.LimitReader(r, streamLimit), buf)
	if copyErr != nil {
		finishWatch()
		h.transfers.Abort(ticket, copyErr)
		_ = pw.CloseWithError(copyErr)
		if ctx.Err() != nil {
			return BundleDTO{}, ctx.Err()
		}
		// If the agent already sent a negative bundle_ack (aborting the pull early), surface its reason.
		select {
		case earlyAck := <-ackCh:
			if !earlyAck.OK {
				msg := strings.TrimSpace(earlyAck.Error)
				if msg == "" {
					msg = "compute node rejected bundle transfer"
				}
				return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_TRANSFER_FAILED", msg)
			}
		default:
		}
		return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_TRANSFER_FAILED", "failed to stream bundle to compute node")
	}

	// Peek 1 extra byte so oversized streams fail with 413 without forwarding past streamLimit.
	var extra [1]byte
	nExtra, peekErr := r.Read(extra[:])
	if nExtra > 0 {
		finishWatch()
		h.transfers.Abort(ticket, ErrTransferTooLarge)
		_ = pw.CloseWithError(ErrTransferTooLarge)
		return BundleDTO{}, httpx.NewError(http.StatusRequestEntityTooLarge, limitErrCode, limitErrMsg)
	}
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		finishWatch()
		h.transfers.Abort(ticket, peekErr)
		_ = pw.CloseWithError(peekErr)
		return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_TRANSFER_FAILED", "failed to read bundle stream")
	}

	if written == 0 {
		finishWatch()
		h.transfers.Abort(ticket, ErrTransferAborted)
		_ = pw.CloseWithError(errors.New("empty bundle"))
		return BundleDTO{}, httpx.BadRequest("EMPTY_BUNDLE", "bundle must not be empty")
	}

	_ = pw.Close()
	expectedSHA := hex.EncodeToString(hasher.Sum(nil))

	timer := time.NewTimer(bundleAckTimeout)
	defer timer.Stop()

	var ack BundleAckPayload
	select {
	case ack = <-ackCh:
		finishWatch()
	case <-ctx.Done():
		finishWatch()
		h.transfers.Abort(ticket, ctx.Err())
		return BundleDTO{}, ctx.Err()
	case <-timer.C:
		finishWatch()
		h.transfers.Abort(ticket, ErrTransferExpired)
		return BundleDTO{}, httpx.NewError(http.StatusGatewayTimeout, "BUNDLE_ACK_TIMEOUT", "timed out waiting for compute node bundle confirmation")
	}

	if !ack.OK {
		msg := strings.TrimSpace(ack.Error)
		if msg == "" {
			msg = "compute node rejected bundle transfer"
		}
		return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_TRANSFER_FAILED", msg)
	}
	gotSHA := strings.ToLower(strings.TrimSpace(ack.SHA256))
	if subtle.ConstantTimeCompare([]byte(gotSHA), []byte(expectedSHA)) != 1 {
		return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_HASH_MISMATCH", "bundle SHA-256 verification failed on compute node")
	}
	if ack.SizeBytes > 0 && ack.SizeBytes != written {
		return BundleDTO{}, httpx.NewError(http.StatusBadGateway, "BUNDLE_SIZE_MISMATCH", "bundle byte count verification failed on compute node")
	}

	retentionDays := defaultRetentionDays
	if nodeCfg != nil {
		retentionDays = clampRetentionDays(nodeCfg.GCRetentionDays)
	}
	bundleExpiresAt := time.Now().UTC().Add(time.Duration(retentionDays) * 24 * time.Hour)
	if ack.ExpiresAt != nil && !ack.ExpiresAt.IsZero() {
		bundleExpiresAt = ack.ExpiresAt.UTC()
	}

	dto, err := scanBundleDTO(h.db.QueryRow(ctx, insertBundleSQL,
		bundleID, wsID, nodeID, userID, safeName, written, expectedSHA, bundleExpiresAt,
	))
	if err != nil {
		return BundleDTO{}, err
	}
	return dto, nil
}

// UploadBundle streams a multipart or raw archive directly to an online compute node (zero disk on master).
func (h *Handler) UploadBundle(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})

	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	// Authorize and check node online status BEFORE consuming any upload body.
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, false); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.hub == nil || !h.hub.IsOnline(nodeID) {
		httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var (
		bundle   BundleDTO
		filename string
		sizeHint int64
	)

	if strings.HasPrefix(ct, "multipart/") {
		// Use MultipartReader (never ParseMultipartForm) so large bundles never spill to master disk.
		mr, mErr := r.MultipartReader()
		if mErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "invalid multipart stream: "+mErr.Error()))
			return
		}
		var found bool
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				httpx.WriteError(w, httpx.BadRequest("INVALID_MULTIPART", "failed to read multipart upload: "+pErr.Error()))
				return
			}
			if part.FormName() != "file" {
				_ = part.Close()
				continue
			}
			found = true
			filename = part.FileName()
			if rawSize := strings.TrimSpace(r.Header.Get("X-Bundle-Size")); rawSize != "" {
				if n, nErr := strconv.ParseInt(rawSize, 10, 64); nErr == nil && n > 0 {
					sizeHint = n
				}
			}
			bundle, err = h.StreamBundleFromReader(r.Context(), wsID, nodeID, p.UserID, filename, sizeHint, part)
			_ = part.Close()
			break
		}
		if !found {
			httpx.WriteError(w, httpx.BadRequest("MISSING_FILE", "multipart field 'file' is required"))
			return
		}
	} else {
		defer func() { _ = r.Body.Close() }()
		filename = strings.TrimSpace(r.URL.Query().Get("filename"))
		if filename == "" {
			filename = strings.TrimSpace(r.Header.Get("X-Filename"))
		}
		if filename == "" {
			filename = "bundle.zip"
		}
		if r.ContentLength > 0 {
			sizeHint = r.ContentLength
		}
		bundle, err = h.StreamBundleFromReader(r.Context(), wsID, nodeID, p.UserID, filename, sizeHint, r.Body)
	}
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.bundle.upload", bundle.Filename, map[string]any{
		"bundle_id":  bundle.ID.String(),
		"size_bytes": bundle.SizeBytes,
		"sha256":     bundle.SHA256,
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusCreated, bundle)
}

// ListBundles lists compute bundles registered for a workspace on a specific compute node.
func (h *Handler) ListBundles(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, false); err != nil {
		var apiErr *httpx.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "NODE_DISABLED" {
			if _, adminErr := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, true); adminErr != nil {
				httpx.WriteError(w, err)
				return
			}
		} else {
			httpx.WriteError(w, err)
			return
		}
	}

	limit, offset := httpx.ParsePagination(r, 50, 200)
	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*) FROM compute_bundles WHERE workspace_id = $1 AND node_id = $2
	`, wsID, nodeID).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT `+bundleSelectCols+`
		FROM compute_bundles
		WHERE workspace_id = $1 AND node_id = $2
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
	`, wsID, nodeID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]BundleDTO, 0)
	for rows.Next() {
		dto, scanErr := scanBundleDTO(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}
