package node

import (
	"encoding/json"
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
)

const (
	terminalTicketTTL  = 30 * time.Second
	terminalIdleLimit  = 30 * time.Minute
	maxTerminalFrameSz = 1 << 20
)

type terminalClientMsg struct {
	Type string `json:"type"` // input, resize, ping
	Data string `json:"data,omitempty"` // base64 for input
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}

type wsPTYBridge struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
	closed  bool
}

func (b *wsPTYBridge) writeJSON(v any) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if b.closed {
		return
	}
	_ = b.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = b.conn.WriteJSON(v)
}

func (b *wsPTYBridge) OnOutput(dataB64 string) {
	b.writeJSON(map[string]any{
		"type": "output",
		"data": dataB64,
	})
}

func (b *wsPTYBridge) OnExit(exitCode int, reason string) {
	b.writeMu.Lock()
	if b.closed {
		b.writeMu.Unlock()
		return
	}
	b.closed = true
	_ = b.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = b.conn.WriteJSON(map[string]any{
		"type":      "exit",
		"exit_code": exitCode,
		"reason":    reason,
	})
	_ = b.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "pty exited"), time.Now().Add(2*time.Second))
	_ = b.conn.Close()
	b.writeMu.Unlock()
}

func (b *wsPTYBridge) Close() {
	b.writeMu.Lock()
	if b.closed {
		b.writeMu.Unlock()
		return
	}
	b.closed = true
	_ = b.conn.Close()
	b.writeMu.Unlock()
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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, err := h.getNodeDTO(r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if dto.Status == StatusRevoked {
		httpx.WriteError(w, httpx.Forbidden("NODE_REVOKED", "node is revoked"))
		return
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

	// Enforce CSRF Origin verification strictly on browser WebSocket endpoints.
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !httpx.IsSameOriginOrAllowed(origin, r.Host, h.allowedOrigins) {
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
		p, ok := auth.PrincipalFromContext(r.Context())
		if !ok || p.AuthKind != auth.AuthCookie {
			httpx.WriteError(w, httpx.Unauthorized("terminal ticket or interactive session required"))
			return
		}
		actorUserID = p.UserID
	}

	// Re-verify workspace permissions and node capability at connection time.
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, actorUserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}
	dto, err := h.getNodeDTO(r.Context(), wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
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
			return orig == "" || httpx.IsSameOriginOrAllowed(orig, req.Host, h.allowedOrigins)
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
	bridge := &wsPTYBridge{conn: conn}
	h.hub.RegisterPTY(sessID, nodeID, bridge)

	cols := 120
	rows := 36
	if err := h.hub.SendEnvelope(nodeID, "pty_open", PTYOpenPayload{
		SessionID: sessID,
		Cols:      cols,
		Rows:      rows,
	}); err != nil {
		h.hub.UnregisterPTY(sessID)
		bridge.OnExit(-1, "failed to open remote PTY: "+err.Error())
		return
	}

	sourceIP := httpx.ClientIP(r)
	h.recordAudit(r.Context(), wsID, &nodeID, &actorUserID, "terminal.open", dto.Name, map[string]any{
		"session_id": sessID,
	}, sourceIP)

	defer func() {
		h.hub.UnregisterPTY(sessID)
		_ = h.hub.SendEnvelope(nodeID, "pty_close", PTYClosePayload{SessionID: sessID})
		bridge.Close()
		h.recordAudit(r.Context(), wsID, &nodeID, &actorUserID, "terminal.close", dto.Name, map[string]any{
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
				if err := h.hub.SendEnvelope(nodeID, "pty_input", PTYInputPayload{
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
			_ = h.hub.SendEnvelope(nodeID, "pty_resize", PTYResizePayload{
				SessionID: sessID,
				Cols:      c,
				Rows:      rw,
			})
		case "ping":
			bridge.writeJSON(map[string]any{"type": "pong"})
		}
	}
}
