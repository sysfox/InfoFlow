package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/id"
)

var (
	ErrNodeOffline = errors.New("node is offline")
	ErrRPCTimeout  = errors.New("node RPC request timed out")
)

// PTYBridge receives output and exit events from an agent PTY session.
type PTYBridge interface {
	OnOutput(dataB64 string)
	OnExit(exitCode int, reason string)
}

// CameraBridge receives live JPEG frames and exit events from an agent camera stream.
type CameraBridge interface {
	OnFrame(jpegB64 string, timestampMS uint64)
	OnExit(reason string)
}

// CameraTicket is a short-lived, single-use WebSocket auth ticket for live camera streams.
type CameraTicket struct {
	UserID    uuid.UUID
	WsID      uuid.UUID
	PrinterID uuid.UUID
	ExpiresAt time.Time
}

// AgentConn represents one live WebSocket connection to a sub-node agent.
type AgentConn struct {
	NodeID      uuid.UUID
	WorkspaceID uuid.UUID
	NodeKind    string
	Conn        *websocket.Conn
	ConnectedAt time.Time

	writeMu           sync.Mutex
	lastPersistAt     time.Time
	lastSeenUpdateAt  time.Time
	alertEvalMu       sync.Mutex
	alertEvalRunMu    sync.Mutex
	alertEvalWG       sync.WaitGroup
	alertEvalGen      uint64
	lastAlertEvalAt   time.Time
	pendingAlertSnap  *TelemetrySnapshot
	pendingAlertTimer *time.Timer
	closed            bool
	closeOnce         sync.Once
	done              chan struct{}

	pendingMu sync.Mutex
	pending   map[string]chan RPCResponse
}

func newAgentConn(nodeID, wsID uuid.UUID, conn *websocket.Conn) *AgentConn {
	return &AgentConn{
		NodeID:      nodeID,
		WorkspaceID: wsID,
		NodeKind:    NodeKindGateway,
		Conn:        conn,
		ConnectedAt: time.Now().UTC(),
		done:        make(chan struct{}),
		pending:     make(map[string]chan RPCResponse),
	}
}

func (c *AgentConn) Send(env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return ErrNodeOffline
	}
	_ = c.Conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.Conn.WriteMessage(websocket.TextMessage, data)
}

func (c *AgentConn) SendPing() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return ErrNodeOffline
	}
	return c.Conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(5*time.Second))
}

func (c *AgentConn) Close(code int, reason string) {
	c.closeOnce.Do(func() {
		c.writeMu.Lock()
		c.closed = true
		if code > 0 {
			msg := websocket.FormatCloseMessage(code, reason)
			_ = c.Conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(2*time.Second))
		}
		_ = c.Conn.Close()
		c.writeMu.Unlock()

		c.pendingMu.Lock()
		for reqID, ch := range c.pending {
			select {
			case ch <- RPCResponse{OK: false, Error: "node disconnected"}:
			default:
			}
			delete(c.pending, reqID)
		}
		c.pendingMu.Unlock()

		close(c.done)
	})
}

func (c *AgentConn) resolveRPC(reqID string, resp RPCResponse) {
	c.pendingMu.Lock()
	ch, ok := c.pending[reqID]
	if ok {
		delete(c.pending, reqID)
	}
	c.pendingMu.Unlock()
	if ok {
		select {
		case ch <- resp:
		default:
		}
	}
}

// TerminalTicket is a short-lived, single-use WebSocket auth ticket for WebSSH.
type TerminalTicket struct {
	UserID    uuid.UUID
	WsID      uuid.UUID
	NodeID    uuid.UUID
	ExpiresAt time.Time
}

// Hub tracks all live agent connections, live telemetry snapshots, PTY bridges, and WS tickets.
type Hub struct {
	mu           sync.RWMutex
	conns        map[uuid.UUID]*AgentConn
	metrics      map[uuid.UUID]TelemetrySnapshot
	updateStatus map[uuid.UUID]NodeUpdateStatus

	ptyMu sync.RWMutex
	ptys  map[string]ptyEntry

	camMu   sync.RWMutex
	cameras map[string]cameraEntry

	ticketMu      sync.Mutex
	tickets       map[string]TerminalTicket
	cameraTickets map[string]CameraTicket
}

type ptyEntry struct {
	nodeID uuid.UUID
	bridge PTYBridge
}

type cameraEntry struct {
	nodeID uuid.UUID
	bridge CameraBridge
}

func NewHub() *Hub {
	return &Hub{
		conns:         make(map[uuid.UUID]*AgentConn),
		metrics:       make(map[uuid.UUID]TelemetrySnapshot),
		updateStatus:  make(map[uuid.UUID]NodeUpdateStatus),
		ptys:          make(map[string]ptyEntry),
		cameras:       make(map[string]cameraEntry),
		tickets:       make(map[string]TerminalTicket),
		cameraTickets: make(map[string]CameraTicket),
	}
}

func (h *Hub) Register(ac *AgentConn) {
	h.mu.Lock()
	prev := h.conns[ac.NodeID]
	h.conns[ac.NodeID] = ac
	h.mu.Unlock()
	if prev != nil && prev != ac {
		prev.Close(websocket.ClosePolicyViolation, "replaced by newer connection")
	}
}

func (h *Hub) Unregister(ac *AgentConn) bool {
	h.mu.Lock()
	current, ok := h.conns[ac.NodeID]
	isCurrent := ok && current == ac
	if isCurrent {
		delete(h.conns, ac.NodeID)
	}
	h.mu.Unlock()

	if isCurrent {
		// Notify any open PTY bridges attached to this node.
		h.ptyMu.Lock()
		for sessID, ent := range h.ptys {
			if ent.nodeID == ac.NodeID {
				delete(h.ptys, sessID)
				go ent.bridge.OnExit(-1, "node disconnected")
			}
		}
		h.ptyMu.Unlock()

		// Notify any open camera bridges attached to this node.
		h.camMu.Lock()
		for sessID, ent := range h.cameras {
			if ent.nodeID == ac.NodeID {
				delete(h.cameras, sessID)
				go ent.bridge.OnExit("node disconnected")
			}
		}
		h.camMu.Unlock()
	}
	return isCurrent
}

func (h *Hub) IsOnline(nodeID uuid.UUID) bool {
	h.mu.RLock()
	_, ok := h.conns[nodeID]
	h.mu.RUnlock()
	return ok
}

func (h *Hub) GetConn(nodeID uuid.UUID) *AgentConn {
	h.mu.RLock()
	c := h.conns[nodeID]
	h.mu.RUnlock()
	return c
}

func (h *Hub) OnlineNodeIDs(workspaceID uuid.UUID) []uuid.UUID {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]uuid.UUID, 0, len(h.conns))
	for nid, c := range h.conns {
		if workspaceID == uuid.Nil || c.WorkspaceID == workspaceID {
			out = append(out, nid)
		}
	}
	return out
}

func (h *Hub) OnlineGatewayNodeIDs(workspaceID uuid.UUID) []uuid.UUID {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]uuid.UUID, 0, len(h.conns))
	for nid, c := range h.conns {
		if c.NodeKind == NodeKindCompute {
			continue
		}
		if workspaceID == uuid.Nil || c.WorkspaceID == workspaceID {
			out = append(out, nid)
		}
	}
	return out
}

func (h *Hub) SetLatestMetrics(nodeID uuid.UUID, snap TelemetrySnapshot) {
	h.mu.Lock()
	h.metrics[nodeID] = snap
	h.mu.Unlock()
}

func (h *Hub) GetLatestMetrics(nodeID uuid.UUID) (TelemetrySnapshot, bool) {
	h.mu.RLock()
	snap, ok := h.metrics[nodeID]
	h.mu.RUnlock()
	return snap, ok
}

func (h *Hub) DeleteNodeCache(nodeID uuid.UUID) {
	h.mu.Lock()
	delete(h.metrics, nodeID)
	delete(h.updateStatus, nodeID)
	h.mu.Unlock()
}

func (h *Hub) SetUpdateStatus(nodeID uuid.UUID, st NodeUpdateStatus) {
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = time.Now().UTC()
	}
	h.mu.Lock()
	h.updateStatus[nodeID] = st
	h.mu.Unlock()
}

func updateStatusTTL(stage string) time.Duration {
	switch stage {
	case "succeeded", "up_to_date":
		return 2 * time.Minute
	case "failed":
		return 10 * time.Minute
	default:
		return 5 * time.Minute
	}
}

func (h *Hub) GetUpdateStatus(nodeID uuid.UUID) (NodeUpdateStatus, bool) {
	h.mu.RLock()
	st, ok := h.updateStatus[nodeID]
	h.mu.RUnlock()
	if !ok {
		return NodeUpdateStatus{}, false
	}
	if time.Since(st.UpdatedAt) > updateStatusTTL(st.Stage) {
		h.mu.Lock()
		if cur, exists := h.updateStatus[nodeID]; exists && cur.UpdatedAt.Equal(st.UpdatedAt) {
			delete(h.updateStatus, nodeID)
		}
		h.mu.Unlock()
		return NodeUpdateStatus{}, false
	}
	return st, true
}

func (h *Hub) MarkUpdateSucceededIfMatching(nodeID uuid.UUID, currentVersion string) {
	ver := strings.TrimSpace(currentVersion)
	if ver == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.updateStatus[nodeID]
	if !ok || st.Stage == "failed" || st.Stage == "succeeded" || st.Stage == "up_to_date" {
		return
	}
	if strings.TrimPrefix(strings.TrimSpace(st.TargetVersion), "v") == strings.TrimPrefix(ver, "v") {
		st.Stage = "succeeded"
		st.Message = ""
		st.UpdatedAt = time.Now().UTC()
		h.updateStatus[nodeID] = st
	}
}

func (h *Hub) DisconnectNode(nodeID uuid.UUID, reason string) {
	h.mu.RLock()
	ac := h.conns[nodeID]
	h.mu.RUnlock()
	if ac != nil {
		ac.Close(websocket.ClosePolicyViolation, reason)
	}
}

// SendEnvelope delivers a pre-built Envelope frame to a connected agent.
func (h *Hub) SendEnvelope(nodeID uuid.UUID, env Envelope) error {
	ac := h.GetConn(nodeID)
	if ac == nil {
		return ErrNodeOffline
	}
	return ac.Send(env)
}

func (h *Hub) sendMessage(nodeID uuid.UUID, msgType string, payload any) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return h.SendEnvelope(nodeID, Envelope{Type: msgType, Payload: raw})
}

// CallRPC invokes a request/response RPC operation on a connected agent.
func (h *Hub) CallRPC(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (RPCResponse, error) {
	return h.SendRequest(ctx, nodeID, op, payload, timeout)
}

func (h *Hub) SendRequest(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (RPCResponse, error) {
	ac := h.GetConn(nodeID)
	if ac == nil {
		return RPCResponse{}, ErrNodeOffline
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	var rawPayload json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return RPCResponse{}, err
		}
		rawPayload = b
	}
	reqBytes, err := json.Marshal(RPCRequest{Op: op, Payload: rawPayload})
	if err != nil {
		return RPCResponse{}, err
	}

	reqID := id.New().String()
	ch := make(chan RPCResponse, 1)

	ac.pendingMu.Lock()
	ac.pending[reqID] = ch
	ac.pendingMu.Unlock()

	defer func() {
		ac.pendingMu.Lock()
		delete(ac.pending, reqID)
		ac.pendingMu.Unlock()
	}()

	if err := ac.Send(Envelope{Type: "request", ID: reqID, Payload: reqBytes}); err != nil {
		return RPCResponse{}, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		return RPCResponse{}, ctx.Err()
	case <-ac.done:
		return RPCResponse{}, ErrNodeOffline
	case <-timer.C:
		return RPCResponse{}, fmt.Errorf("%w (%s after %s)", ErrRPCTimeout, op, timeout)
	}
}

func (h *Hub) RegisterPTY(sessionID string, nodeID uuid.UUID, bridge PTYBridge) {
	h.ptyMu.Lock()
	h.ptys[sessionID] = ptyEntry{nodeID: nodeID, bridge: bridge}
	h.ptyMu.Unlock()
}

func (h *Hub) UnregisterPTY(sessionID string) {
	h.ptyMu.Lock()
	delete(h.ptys, sessionID)
	h.ptyMu.Unlock()
}

func (h *Hub) DispatchPTYOutput(nodeID uuid.UUID, p PTYOutputPayload) {
	h.ptyMu.RLock()
	ent, ok := h.ptys[p.SessionID]
	h.ptyMu.RUnlock()
	if !ok || ent.nodeID != nodeID || ent.bridge == nil {
		return
	}
	ent.bridge.OnOutput(p.DataB64)
}

func (h *Hub) DispatchPTYExit(nodeID uuid.UUID, p PTYExitPayload) {
	h.ptyMu.Lock()
	ent, ok := h.ptys[p.SessionID]
	if !ok || ent.nodeID != nodeID {
		h.ptyMu.Unlock()
		return
	}
	delete(h.ptys, p.SessionID)
	h.ptyMu.Unlock()
	if ent.bridge != nil {
		ent.bridge.OnExit(p.ExitCode, p.Reason)
	}
}

func (h *Hub) CreateTicket(userID, wsID, nodeID uuid.UUID, ttl time.Duration) string {
	token, _, err := auth.GenerateOpaqueToken("ifwt_")
	if err != nil {
		token = id.New().String() + "-" + id.New().String()
	}
	h.ticketMu.Lock()
	// Prune expired tickets lazily
	now := time.Now()
	for k, v := range h.tickets {
		if now.After(v.ExpiresAt) {
			delete(h.tickets, k)
		}
	}
	h.tickets[token] = TerminalTicket{
		UserID:    userID,
		WsID:      wsID,
		NodeID:    nodeID,
		ExpiresAt: now.Add(ttl),
	}
	h.ticketMu.Unlock()
	return token
}

func (h *Hub) ConsumeTicket(token string, wsID, nodeID uuid.UUID) (TerminalTicket, bool) {
	if token == "" {
		return TerminalTicket{}, false
	}
	h.ticketMu.Lock()
	defer h.ticketMu.Unlock()
	t, ok := h.tickets[token]
	if !ok {
		return TerminalTicket{}, false
	}
	delete(h.tickets, token)
	if time.Now().After(t.ExpiresAt) || t.WsID != wsID || t.NodeID != nodeID {
		return TerminalTicket{}, false
	}
	return t, true
}

func (h *Hub) RegisterCamera(sessionID string, nodeID uuid.UUID, bridge CameraBridge) {
	h.camMu.Lock()
	h.cameras[sessionID] = cameraEntry{nodeID: nodeID, bridge: bridge}
	h.camMu.Unlock()
}

func (h *Hub) UnregisterCamera(sessionID string) {
	h.camMu.Lock()
	delete(h.cameras, sessionID)
	h.camMu.Unlock()
}

func (h *Hub) DispatchCameraFrame(nodeID uuid.UUID, p CameraFramePayload) {
	h.camMu.RLock()
	ent, ok := h.cameras[p.SessionID]
	h.camMu.RUnlock()
	if !ok || ent.nodeID != nodeID || ent.bridge == nil {
		return
	}
	ent.bridge.OnFrame(p.JPEGB64, p.TimestampMS)
}

func (h *Hub) DispatchCameraExit(nodeID uuid.UUID, p CameraExitPayload) {
	h.camMu.Lock()
	ent, ok := h.cameras[p.SessionID]
	if !ok || ent.nodeID != nodeID {
		h.camMu.Unlock()
		return
	}
	delete(h.cameras, p.SessionID)
	h.camMu.Unlock()
	if ent.bridge != nil {
		ent.bridge.OnExit(p.Reason)
	}
}

func (h *Hub) CreateCameraTicket(userID, wsID, printerID uuid.UUID, ttl time.Duration) string {
	token, _, err := auth.GenerateOpaqueToken("ifct_")
	if err != nil {
		token = id.New().String() + "-" + id.New().String()
	}
	h.ticketMu.Lock()
	now := time.Now()
	for k, v := range h.cameraTickets {
		if now.After(v.ExpiresAt) {
			delete(h.cameraTickets, k)
		}
	}
	h.cameraTickets[token] = CameraTicket{
		UserID:    userID,
		WsID:      wsID,
		PrinterID: printerID,
		ExpiresAt: now.Add(ttl),
	}
	h.ticketMu.Unlock()
	return token
}

func (h *Hub) ConsumeCameraTicket(token string, wsID, printerID uuid.UUID) (CameraTicket, bool) {
	if token == "" {
		return CameraTicket{}, false
	}
	h.ticketMu.Lock()
	defer h.ticketMu.Unlock()
	t, ok := h.cameraTickets[token]
	if !ok {
		return CameraTicket{}, false
	}
	delete(h.cameraTickets, token)
	if time.Now().After(t.ExpiresAt) || t.WsID != wsID || t.PrinterID != printerID {
		return CameraTicket{}, false
	}
	return t, true
}

// StartSweeper periodically marks stale online nodes offline and prunes old metrics/monitor rows.
func (h *Handler) StartSweeper(ctx context.Context) {
	// On startup, mark any previously 'online' nodes without live connections as offline.
	if _, err := h.db.Exec(ctx, `UPDATE nodes SET status = 'offline', updated_at = NOW() WHERE status = 'online'`); err != nil {
		slog.Warn("failed to reset stale node online statuses on startup", "err", err)
	}

	ticker := time.NewTicker(30 * time.Second)
	retentionTicker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	defer retentionTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rows, err := h.db.Query(ctx, `
				SELECT id, workspace_id, name, node_kind
				FROM nodes
				WHERE status = 'online' AND (last_seen_at IS NULL OR last_seen_at < NOW() - INTERVAL '90 seconds')
			`)
			if err != nil {
				continue
			}
			type stale struct {
				id       uuid.UUID
				wsID     uuid.UUID
				name     string
				nodeKind string
			}
			var list []stale
			for rows.Next() {
				var s stale
				if rows.Scan(&s.id, &s.wsID, &s.name, &s.nodeKind) == nil && !h.hub.IsOnline(s.id) {
					list = append(list, s)
				}
			}
			if rErr := rows.Err(); rErr != nil {
				slog.Warn("node sweeper row iteration failed", "err", rErr)
			}
			rows.Close()

			for _, s := range list {
				if h.hub.IsOnline(s.id) {
					continue
				}
				tag, uErr := h.db.Exec(ctx, `
					UPDATE nodes SET status = 'offline', updated_at = NOW()
					WHERE id = $1
					  AND status = 'online'
					  AND (last_seen_at IS NULL OR last_seen_at < NOW() - INTERVAL '90 seconds')
				`, s.id)
				if uErr == nil && tag.RowsAffected() > 0 {
					h.publishEvent(ctx, s.wsID, "node.offline", s.id)
					if s.nodeKind == NodeKindCompute {
						if h.onComputeOffline != nil {
							h.onComputeOffline(ctx, s.id)
						}
					} else if h.onOffline != nil {
						h.onOffline(ctx, s.wsID, s.id, s.name)
					}
				}
			}
		case <-retentionTicker.C:
			if _, err := h.db.Exec(ctx, `DELETE FROM node_metrics WHERE recorded_at < NOW() - INTERVAL '7 days'`); err != nil {
				slog.Warn("node_metrics retention cleanup failed", "err", err)
			}
			if _, err := h.db.Exec(ctx, `DELETE FROM node_monitor_results WHERE checked_at < NOW() - INTERVAL '14 days'`); err != nil {
				slog.Warn("node_monitor_results retention cleanup failed", "err", err)
			}
		}
	}
}
