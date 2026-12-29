package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// AgentConn represents one live WebSocket connection to a Linux sub-node agent.
type AgentConn struct {
	NodeID      uuid.UUID
	WorkspaceID uuid.UUID
	Conn        *websocket.Conn
	ConnectedAt time.Time

	writeMu          sync.Mutex
	lastPersistAt    time.Time
	lastSeenUpdateAt time.Time
	closed           bool
	closeOnce        sync.Once
	done             chan struct{}

	pendingMu sync.Mutex
	pending   map[string]chan RPCResponse
}

func newAgentConn(nodeID, wsID uuid.UUID, conn *websocket.Conn) *AgentConn {
	return &AgentConn{
		NodeID:      nodeID,
		WorkspaceID: wsID,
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
	mu      sync.RWMutex
	conns   map[uuid.UUID]*AgentConn
	metrics map[uuid.UUID]TelemetrySnapshot

	ptyMu sync.RWMutex
	ptys  map[string]ptyEntry

	ticketMu sync.Mutex
	tickets  map[string]TerminalTicket
}

type ptyEntry struct {
	nodeID uuid.UUID
	bridge PTYBridge
}

func NewHub() *Hub {
	return &Hub{
		conns:   make(map[uuid.UUID]*AgentConn),
		metrics: make(map[uuid.UUID]TelemetrySnapshot),
		ptys:    make(map[string]ptyEntry),
		tickets: make(map[string]TerminalTicket),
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
	h.mu.Unlock()
}

func (h *Hub) DisconnectNode(nodeID uuid.UUID, reason string) {
	h.mu.RLock()
	ac := h.conns[nodeID]
	h.mu.RUnlock()
	if ac != nil {
		ac.Close(websocket.ClosePolicyViolation, reason)
	}
}

func (h *Hub) SendEnvelope(nodeID uuid.UUID, msgType string, payload any) error {
	ac := h.GetConn(nodeID)
	if ac == nil {
		return ErrNodeOffline
	}
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return ac.Send(Envelope{Type: msgType, Payload: raw})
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
				SELECT id, workspace_id, name
				FROM nodes
				WHERE status = 'online' AND (last_seen_at IS NULL OR last_seen_at < NOW() - INTERVAL '90 seconds')
			`)
			if err != nil {
				continue
			}
			type stale struct {
				id   uuid.UUID
				wsID uuid.UUID
				name string
			}
			var list []stale
			for rows.Next() {
				var s stale
				if rows.Scan(&s.id, &s.wsID, &s.name) == nil && !h.hub.IsOnline(s.id) {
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
					if h.onOffline != nil {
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
