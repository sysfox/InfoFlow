package node

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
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
	cameraTicketTTL       = 30 * time.Second
	cameraOutboundBufSize = 4
	cameraWriteTimeout    = 5 * time.Second
	cameraIdleLimit       = 15 * time.Minute
)

// wsCameraBridge decouples agent WS reads from browser WS writes and drops stale
// frames when the browser is slow so live video never stalls agent control traffic.
type wsCameraBridge struct {
	conn     *websocket.Conn
	outCh    chan []byte
	exitCh   chan string
	done     chan struct{}
	stopOnce sync.Once
}

func newWSCameraBridge(conn *websocket.Conn) *wsCameraBridge {
	b := &wsCameraBridge{
		conn:   conn,
		outCh:  make(chan []byte, cameraOutboundBufSize),
		exitCh: make(chan string, 1),
		done:   make(chan struct{}),
	}
	go b.writeLoop()
	return b
}

func (b *wsCameraBridge) writeLoop() {
	for {
		select {
		case <-b.done:
			return
		case reason := <-b.exitCh:
			raw, _ := json.Marshal(map[string]any{
				"type":   "exit",
				"reason": reason,
			})
			_ = b.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			_ = b.conn.WriteMessage(websocket.TextMessage, raw)
			_ = b.conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "camera closed"),
				time.Now().Add(2*time.Second),
			)
			b.Close()
			return
		case raw := <-b.outCh:
			_ = b.conn.SetWriteDeadline(time.Now().Add(cameraWriteTimeout))
			if err := b.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
				b.Close()
				return
			}
		}
	}
}

func (b *wsCameraBridge) OnFrame(jpegB64 string, timestampMS uint64) {
	raw, err := json.Marshal(map[string]any{
		"type":         "frame",
		"jpeg_b64":     jpegB64,
		"timestamp_ms": timestampMS,
	})
	if err != nil {
		return
	}
	select {
	case <-b.done:
		return
	default:
	}
	// Non-blocking send: drop oldest frame if buffer full.
	select {
	case b.outCh <- raw:
	default:
		select {
		case <-b.outCh:
		default:
		}
		select {
		case b.outCh <- raw:
		default:
		}
	}
}

func (b *wsCameraBridge) OnExit(reason string) {
	select {
	case <-b.done:
		return
	default:
	}
	select {
	case b.exitCh <- reason:
	default:
	}
}

func (b *wsCameraBridge) Close() {
	b.stopOnce.Do(func() {
		close(b.done)
		_ = b.conn.Close()
	})
}

// CreatePrinterCameraTicket issues a short-lived single-use WS ticket for viewing a live camera stream.
func (h *Handler) CreatePrinterCameraTicket(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !h.hub.IsOnline(rec.dto.NodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "sub-node is currently offline"))
		return
	}
	ticket := h.hub.CreateCameraTicket(p.UserID, wsID, printerID, cameraTicketTTL)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"ticket":     ticket,
		"expires_in": int(cameraTicketTTL.Seconds()),
	})
}

// PrinterCameraWS streams live JPEG frames from a sub-node printer camera to the browser.
func (h *Handler) PrinterCameraWS(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	printerID, err := httpx.ParseUUIDParam(r, "printerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !httpx.IsSameOriginOrAllowedRequest(r, origin, h.allowedOrigins, h.requireHTTPS) {
		httpx.WriteError(w, httpx.Forbidden("CSRF_REJECTED", "cross-site WebSocket origin rejected"))
		return
	}

	ticketStr := strings.TrimSpace(r.URL.Query().Get("ticket"))
	var actorUserID uuid.UUID
	if ticketStr != "" {
		t, ok := h.hub.ConsumeCameraTicket(ticketStr, wsID, printerID)
		if !ok {
			httpx.WriteError(w, httpx.Unauthorized("invalid or expired camera ticket"))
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
			httpx.WriteError(w, httpx.Unauthorized("camera ticket or interactive session required"))
			return
		}
		actorUserID = p.UserID
	}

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
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, actorUserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rec, err := h.getPrinterRecord(r.Context(), wsID, printerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !h.hub.IsOnline(rec.dto.NodeID) {
		httpx.WriteError(w, httpx.Conflict("NODE_OFFLINE", "sub-node is currently offline"))
		return
	}
	targetMap, err := h.buildPrinterTarget(rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetBytes, _ := json.Marshal(targetMap)

	fps := 5
	if rawFPS := strings.TrimSpace(r.URL.Query().Get("fps")); rawFPS != "" {
		if v, pErr := strconv.Atoi(rawFPS); pErr == nil && v >= 1 && v <= 10 {
			fps = v
		}
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 16384,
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
		slog.Warn("printer camera websocket upgrade failed", "printer_id", printerID, "err", err)
		return
	}
	conn.SetReadLimit(64 << 10)
	_ = conn.SetReadDeadline(time.Now().Add(cameraIdleLimit))
	conn.SetPongHandler(func(_ string) error {
		_ = conn.SetReadDeadline(time.Now().Add(cameraIdleLimit))
		return nil
	})

	sessID := id.New().String()
	bridge := newWSCameraBridge(conn)
	h.hub.RegisterCamera(sessID, rec.dto.NodeID, bridge)

	if err := h.hub.SendEnvelope(rec.dto.NodeID, "camera_open", CameraOpenPayload{
		SessionID: sessID,
		Target:    targetBytes,
		FPS:       fps,
	}); err != nil {
		h.hub.UnregisterCamera(sessID)
		bridge.OnExit("failed to open printer camera: " + err.Error())
		return
	}

	defer func() {
		h.hub.UnregisterCamera(sessID)
		_ = h.hub.SendEnvelope(rec.dto.NodeID, "camera_close", CameraClosePayload{SessionID: sessID})
		bridge.Close()
	}()

	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(cameraIdleLimit))
	}
}
