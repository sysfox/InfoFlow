package node

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	terminalTicketTTL    = 30 * time.Second
	terminalIdleLimit    = 30 * time.Minute
	maxTerminalFrameSz   = 1 << 20
	ptyOutboundQueueSize = 256
	ptyWriteTimeout      = 10 * time.Second
)

type terminalClientMsg struct {
	Type string `json:"type"`           // input, resize, ping
	Data string `json:"data,omitempty"` // base64 for input
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}

type wsExitNotice struct {
	exitCode int
	reason   string
}

// wsPTYBridge decouples agent WS reads from browser WS writes via a bounded
// outbound channel and dedicated writer goroutine so slow browser terminals
// can never stall an agent's read loop.
type wsPTYBridge struct {
	conn     *websocket.Conn
	outCh    chan []byte
	exitCh   chan wsExitNotice
	done     chan struct{}
	closed   chan struct{}
	stopOnce sync.Once
}

func newWSPTYBridge(conn *websocket.Conn) *wsPTYBridge {
	b := &wsPTYBridge{
		conn:   conn,
		outCh:  make(chan []byte, ptyOutboundQueueSize),
		exitCh: make(chan wsExitNotice, 1),
		done:   make(chan struct{}),
		closed: make(chan struct{}),
	}
	go b.writeLoop()
	return b
}

func (b *wsPTYBridge) writeLoop() {
	defer close(b.closed)
	for {
		select {
		case <-b.done:
			return
		case ex := <-b.exitCh:
			b.drainQueuedOutput()
			raw, _ := json.Marshal(map[string]any{
				"type":      "exit",
				"exit_code": ex.exitCode,
				"reason":    ex.reason,
			})
			_ = b.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = b.conn.WriteMessage(websocket.TextMessage, raw)
			_ = b.conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "pty exited"),
				time.Now().Add(2*time.Second),
			)
			b.Close()
			return
		case raw := <-b.outCh:
			_ = b.conn.SetWriteDeadline(time.Now().Add(ptyWriteTimeout))
			if err := b.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				b.Close()
				return
			}
		}
	}
}

func (b *wsPTYBridge) drainQueuedOutput() {
	for {
		select {
		case <-b.done:
			return
		case raw := <-b.outCh:
			_ = b.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := b.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				return
			}
		default:
			return
		}
	}
}

func (b *wsPTYBridge) writeJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case <-b.done:
		return
	default:
	}
	select {
	case <-b.done:
		return
	case b.outCh <- raw:
	default:
		// Outbound buffer full (slow browser client): disconnect without blocking caller.
		b.Close()
	}
}

func (b *wsPTYBridge) OnOutput(dataB64 string) {
	b.writeJSON(map[string]any{
		"type": "output",
		"data": dataB64,
	})
}

func (b *wsPTYBridge) OnExit(exitCode int, reason string) {
	select {
	case <-b.done:
		return
	default:
	}
	select {
	case b.exitCh <- wsExitNotice{exitCode: exitCode, reason: reason}:
	default:
	}
}

func (b *wsPTYBridge) Close() {
	b.stopOnce.Do(func() {
		close(b.done)
		_ = b.conn.Close()
	})
}

// CreateTerminalTicket issues a single-use short-lived WebSocket ticket for opening a WebSSH PTY.
// Requires interactive session (PAT rejected) and workspace owner/admin role.
func (h *Handler) CreateTerminalTicket(w http.ResponseWriter, r *http.Request) {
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
	if p.AuthKind != auth.AuthCookie {
		httpx.WriteError(w, httpx.Forbidden("SESSION_REQUIRED", "interactive session is required to open a terminal"))
		return
	}
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, err := getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if dto.Status == StatusRevoked {
		httpx.WriteError(w, httpx.Forbidden("NODE_REVOKED", "node is revoked"))
		return
	}
	if dto.NodeKind == NodeKindCompute {
		if err := h.requireSystemAdmin(r.Context(), p.UserID, "system admin privileges are required to open a compute node terminal"); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if !dto.AllowTerminal {
		httpx.WriteError(w, httpx.Forbidden("TERMINAL_DISABLED", "interactive terminal is disabled on this node"))
		return
	}
	if !h.hub.IsOnline(nodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "node is currently offline"))
		return
	}

	ticket := h.hub.CreateTicket(p.UserID, wsID, nodeID, terminalTicketTTL)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"ticket":     ticket,
		"expires_in": int(terminalTicketTTL.Seconds()),
	})
}

// TerminalWS bridges an authenticated browser WebSocket to a real Linux PTY on the target node.
func (h *Handler) TerminalWS(w http.ResponseWriter, r *http.Request) {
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

	// Enforce scheme-aware CSRF Origin verification strictly on browser WebSocket endpoints.
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !httpx.IsSameOriginOrAllowedRequest(r, origin, h.allowedOrigins, h.requireHTTPS) {
		httpx.WriteError(w, httpx.Forbidden("CSRF_REJECTED", "cross-site WebSocket origin rejected"))
		return
	}

	ticketStr := strings.TrimSpace(r.URL.Query().Get("ticket"))
	var actorUserID uuid.UUID
	if ticketStr != "" {
		t, ok := h.hub.ConsumeTicket(ticketStr, wsID, nodeID)
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("invalid or expired terminal ticket"))
			return
		}
		actorUserID = t.UserID
	} else {
		if origin == "" {
			httpx.WriteError(w, httpx.Forbidden("CSRF_REJECTED", "Origin header is required for cookie-authenticated WebSocket connections"))
			return
		}
		p, ok := auth.PrincipalFromContext(r.Context())
		if !ok || p.AuthKind != auth.AuthCookie {
			httpx.WriteError(w, httpx.Unauthorized("terminal ticket or interactive session required"))
			return
		}
		actorUserID = p.UserID
	}

	// Re-verify active account status, workspace permissions, and node capability at connection time.
	var isActive bool
	if err := h.db.QueryRow(r.Context(), `SELECT is_active FROM users WHERE id = $1`, actorUserID).Scan(&isActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Unauthorized("account not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !isActive {
		httpx.WriteError(w, httpx.Unauthorized("account is disabled"))
		return
	}
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, actorUserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	dto, err := getNodeDTOFn(h, r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if dto.NodeKind == NodeKindCompute {
		if err := h.requireSystemAdmin(r.Context(), actorUserID, "system admin privileges are required to open a compute node terminal"); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	if dto.Status == StatusRevoked || !dto.AllowTerminal {
		httpx.WriteError(w, httpx.Forbidden("TERMINAL_DISABLED", "interactive terminal is not permitted on this node"))
		return
	}
	if !h.hub.IsOnline(nodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "node is currently offline"))
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  8192,
		WriteBufferSize: 8192,
		CheckOrigin: func(req *http.Request) bool {
			orig := strings.TrimSpace(req.Header.Get("Origin"))
			if orig == "" {
				return ticketStr != ""
			}
			return httpx.IsSameOriginOrAllowedRequest(req, orig, h.allowedOrigins, h.requireHTTPS)
		},
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("terminal websocket upgrade failed", "node_id", nodeID, "err", err)
		return
	}
	conn.SetReadLimit(maxTerminalFrameSz)
	_ = conn.SetReadDeadline(time.Now().Add(terminalIdleLimit))
	conn.SetPongHandler(func(_ string) error {
		_ = conn.SetReadDeadline(time.Now().Add(terminalIdleLimit))
		return nil
	})

	sessID := id.New().String()
	bridge := newWSPTYBridge(conn)
	h.hub.RegisterPTY(sessID, nodeID, bridge)

	cols := 120
	rows := 36
	if err := h.hub.sendMessage(nodeID, "pty_open", PTYOpenPayload{
		SessionID: sessID,
		Cols:      cols,
		Rows:      rows,
	}); err != nil {
		h.hub.UnregisterPTY(sessID)
		bridge.OnExit(-1, "failed to open remote PTY: "+err.Error())
		return
	}

	sourceIP := httpx.ClientIP(r)
	openAuditCtx, openAuditCancel := context.WithTimeout(context.Background(), 5*time.Second)
	h.recordAudit(openAuditCtx, wsID, &nodeID, &actorUserID, "terminal.open", dto.Name, map[string]any{
		"session_id": sessID,
	}, sourceIP)
	openAuditCancel()

	defer func() {
		h.hub.UnregisterPTY(sessID)
		_ = h.hub.sendMessage(nodeID, "pty_close", PTYClosePayload{SessionID: sessID})
		bridge.Close()
		closeAuditCtx, closeAuditCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeAuditCancel()
		h.recordAudit(closeAuditCtx, wsID, &nodeID, &actorUserID, "terminal.close", dto.Name, map[string]any{
			"session_id": sessID,
		}, sourceIP)
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(terminalIdleLimit))

		var msg terminalClientMsg
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "input":
			if msg.Data != "" {
				if err := h.hub.sendMessage(nodeID, "pty_input", PTYInputPayload{
					SessionID: sessID,
					DataB64:   msg.Data,
				}); err != nil {
					return
				}
			}
		case "resize":
			c, rw := msg.Cols, msg.Rows
			if c < 10 {
				c = 80
			} else if c > 500 {
				c = 500
			}
			if rw < 4 {
				rw = 24
			} else if rw > 200 {
				rw = 200
			}
			_ = h.hub.sendMessage(nodeID, "pty_resize", PTYResizePayload{
				SessionID: sessID,
				Cols:      c,
				Rows:      rw,
			})
		case "ping":
			bridge.writeJSON(map[string]any{"type": "pong"})
		}
	}
}
