package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/auth"
)

func TestHubRPCMultiplexing(t *testing.T) {
	hub := NewHub()
	nodeID := uuid.New()
	wsID := uuid.New()

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		ac := newAgentConn(nodeID, wsID, conn)
		hub.Register(ac)
		defer func() {
			ac.Close(websocket.CloseNormalClosure, "")
			hub.Unregister(ac)
		}()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env Envelope
			if json.Unmarshal(data, &env) == nil && env.Type == "response" {
				var resp RPCResponse
				if json.Unmarshal(env.Payload, &resp) == nil {
					ac.resolveRPC(env.ID, resp)
				}
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer clientConn.Close()

	// Wait until server registers agent conn
	deadline := time.Now().Add(2 * time.Second)
	for !hub.IsOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !hub.IsOnline(nodeID) {
		t.Fatal("expected node to be online in hub")
	}

	// Simulate agent replying to RPC request
	go func() {
		_, data, err := clientConn.ReadMessage()
		if err != nil {
			return
		}
		var env Envelope
		_ = json.Unmarshal(data, &env)
		if env.Type != "request" {
			return
		}
		respBytes, _ := json.Marshal(RPCResponse{
			OK:      true,
			Payload: json.RawMessage(`{"stdout":"hello-world"}`),
		})
		reply, _ := json.Marshal(Envelope{
			Type:    "response",
			ID:      env.ID,
			Payload: respBytes,
		})
		_ = clientConn.WriteMessage(websocket.TextMessage, reply)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := hub.SendRequest(ctx, nodeID, "exec", map[string]any{"command": "echo hello-world"}, 2*time.Second)
	if err != nil {
		t.Fatalf("SendRequest failed: %v", err)
	}
	if !resp.OK || !strings.Contains(string(resp.Payload), "hello-world") {
		t.Fatalf("unexpected RPC response: %+v", resp)
	}
}

func TestHubTicketSingleUseAndScope(t *testing.T) {
	hub := NewHub()
	u := uuid.New()
	ws1 := uuid.New()
	ws2 := uuid.New()
	n1 := uuid.New()

	ticket := hub.CreateTicket(u, ws1, n1, 30*time.Second)
	if !strings.HasPrefix(ticket, "ifwt_") {
		t.Fatalf("expected ifwt_ ticket prefix, got %q", ticket)
	}

	// Wrong workspace must fail AND consume ticket
	if _, ok := hub.ConsumeTicket(ticket, ws2, n1); ok {
		t.Fatal("ticket must not validate against different workspace")
	}
	// Replay must fail
	if _, ok := hub.ConsumeTicket(ticket, ws1, n1); ok {
		t.Fatal("ticket must be single-use")
	}

	// Valid consumption
	ticket2 := hub.CreateTicket(u, ws1, n1, 30*time.Second)
	got, ok := hub.ConsumeTicket(ticket2, ws1, n1)
	if !ok || got.UserID != u {
		t.Fatalf("expected valid ticket consumption, got ok=%v ticket=%+v", ok, got)
	}
	if _, ok := hub.ConsumeTicket(ticket2, ws1, n1); ok {
		t.Fatal("second use of ticket2 must fail")
	}
}

func TestAuthCodePrefixAndHash(t *testing.T) {
	raw, hash, err := auth.GenerateOpaqueToken(AuthCodePrefix)
	if err != nil {
		t.Fatalf("GenerateOpaqueToken failed: %v", err)
	}
	if !strings.HasPrefix(raw, AuthCodePrefix) {
		t.Fatalf("expected prefix %s, got %s", AuthCodePrefix, raw)
	}
	if len(hash) != 64 || hash == raw {
		t.Fatalf("invalid hash produced: %q", hash)
	}
}

func TestSanitizeHost(t *testing.T) {
	if got := sanitizeHost("master.example.com:8080"); got != "master.example.com:8080" {
		t.Fatalf("unexpected sanitizeHost: %q", got)
	}
	if got := sanitizeHost("evil.com\r\n;rm -rf /"); strings.ContainsAny(got, "\r\n; /") {
		t.Fatalf("sanitizeHost leaked unsafe chars: %q", got)
	}
}

func TestInstallScriptParityAndHardening(t *testing.T) {
	embeddedPath := filepath.Join("install_agent.sh")
	repoScriptPath := filepath.Join("..", "..", "..", "..", "scripts", "install-agent.sh")

	embeddedBytes, err := os.ReadFile(embeddedPath)
	if err != nil {
		t.Fatalf("failed to read embedded install_agent.sh: %v", err)
	}
	repoBytes, err := os.ReadFile(repoScriptPath)
	if err != nil {
		t.Fatalf("failed to read scripts/install-agent.sh: %v", err)
	}

	if !bytes.Equal(embeddedBytes, repoBytes) {
		t.Fatalf("install_agent.sh (%d bytes) and scripts/install-agent.sh (%d bytes) diverged; they must be byte-for-byte identical", len(embeddedBytes), len(repoBytes))
	}
	if bytes.Contains(embeddedBytes, []byte{'\r'}) {
		t.Fatal("install_agent.sh contains CR (\\r) bytes; must use Unix LF line endings")
	}
	if bytes.Contains(repoBytes, []byte{'\r'}) {
		t.Fatal("scripts/install-agent.sh contains CR (\\r) bytes; must use Unix LF line endings")
	}

	content := string(embeddedBytes)
	if strings.Contains(content, `rm -rf "$CONFIG_DIR"`) {
		t.Fatal("installer must not run destructive rm -rf \"$CONFIG_DIR\"")
	}
	if !strings.Contains(content, `ExecStart=${INSTALL_BIN} run --config "${CONFIG_PATH}"`) {
		t.Fatal("systemd unit ExecStart must quote CONFIG_PATH")
	}
	if !strings.Contains(content, `curl --proto "$curl_proto"`) {
		t.Fatal("download_binary must enforce curl --proto scheme restriction")
	}
	if !strings.Contains(content, `expected_prefix="${master}/api/v1/agent/releases/"`) {
		t.Fatal("download_binary must enforce master release URL prefix")
	}
	if strings.Contains(content, "skipping checksum verification") {
		t.Fatal("download_binary must fail closed when SHA-256 verification tools are absent")
	}
	if !strings.Contains(content, `INFOFLOW_AUTH_CODE="$AUTH_CODE" "$INSTALL_BIN"`) {
		t.Fatal("installer must pass auth code via INFOFLOW_AUTH_CODE environment variable")
	}
	if strings.Contains(content, `--auth-code "$AUTH_CODE"`) {
		t.Fatal("installer must not pass auth code via CLI argv (--auth-code)")
	}
}

type spyPTYBridge struct {
	outputs []string
	exited  bool
	code    int
	reason  string
}

func (s *spyPTYBridge) OnOutput(dataB64 string) {
	s.outputs = append(s.outputs, dataB64)
}

func (s *spyPTYBridge) OnExit(exitCode int, reason string) {
	s.exited = true
	s.code = exitCode
	s.reason = reason
}

func TestHubPTYOwnershipIsolation(t *testing.T) {
	hub := NewHub()
	ownerNode := uuid.New()
	attackerNode := uuid.New()
	sessID := "sess-1"
	spy := &spyPTYBridge{}

	hub.RegisterPTY(sessID, ownerNode, spy)

	// Another node must not inject output or terminate owner's PTY session.
	hub.DispatchPTYOutput(attackerNode, PTYOutputPayload{SessionID: sessID, DataB64: "c3Bvb2Y="})
	hub.DispatchPTYExit(attackerNode, PTYExitPayload{SessionID: sessID, ExitCode: 137, Reason: "spoofed"})
	if len(spy.outputs) != 0 || spy.exited {
		t.Fatalf("attacker node affected owner PTY: outputs=%v exited=%v", spy.outputs, spy.exited)
	}

	// Session must still be registered and functional for the true owning node.
	hub.DispatchPTYOutput(ownerNode, PTYOutputPayload{SessionID: sessID, DataB64: "b2s="})
	if len(spy.outputs) != 1 || spy.outputs[0] != "b2s=" {
		t.Fatalf("owner output was not delivered: %v", spy.outputs)
	}

	hub.DispatchPTYExit(ownerNode, PTYExitPayload{SessionID: sessID, ExitCode: 0, Reason: "done"})
	if !spy.exited || spy.code != 0 || spy.reason != "done" {
		t.Fatalf("owner exit was not delivered: exited=%v code=%d reason=%q", spy.exited, spy.code, spy.reason)
	}
}

func TestWSPTYBridgeNonBlockingOnSlowClient(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	bridgeCh := make(chan *wsPTYBridge, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		bridgeCh <- newWSPTYBridge(conn)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	// Dial and intentionally never read so TCP buffers/queue fill up.
	clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer clientConn.Close()

	var bridge *wsPTYBridge
	select {
	case bridge = <-bridgeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bridge")
	}
	defer bridge.Close()

	chunk := strings.Repeat("A", 16*1024)
	start := time.Now()
	for i := 0; i < ptyOutboundQueueSize*4; i++ {
		bridge.OnOutput(chunk)
	}
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("OnOutput blocked for %v on slow client", elapsed)
	}

	// OnExit must also never block.
	exitStart := time.Now()
	bridge.OnExit(0, "eof")
	if time.Since(exitStart) > 200*time.Millisecond {
		t.Fatalf("OnExit blocked for %v", time.Since(exitStart))
	}
}

func TestCreateTerminalTicketRejectsPAT(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{})
	r := chi.NewRouter()
	r.Post("/workspaces/{wsId}/nodes/{nodeId}/terminal/ticket", h.CreateTerminalTicket)

	wsID := uuid.New()
	nodeID := uuid.New()
	req := httptest.NewRequest(http.MethodPost, "/workspaces/"+wsID.String()+"/nodes/"+nodeID.String()+"/terminal/ticket", nil)
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   uuid.New(),
		AuthKind: auth.AuthPAT,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for PAT, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "SESSION_REQUIRED") {
		t.Fatalf("expected SESSION_REQUIRED error, got %s", rec.Body.String())
	}
}

func TestTerminalWSOriginEnforcement(t *testing.T) {
	h := NewHandler(nil, nil, nil, Options{AllowedOrigins: []string{"https://panel.example.com"}})
	r := chi.NewRouter()
	r.Get("/workspaces/{wsId}/nodes/{nodeId}/terminal/ws", h.TerminalWS)

	wsID := uuid.New()
	nodeID := uuid.New()
	userID := uuid.New()
	basePath := "/workspaces/" + wsID.String() + "/nodes/" + nodeID.String() + "/terminal/ws"

	// 1. Cookie auth with empty Origin must be rejected.
	req := httptest.NewRequest(http.MethodGet, basePath, nil)
	req.Host = "panel.example.com"
	req = req.WithContext(auth.ContextWithPrincipal(req.Context(), auth.Principal{
		UserID:   userID,
		AuthKind: auth.AuthCookie,
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "CSRF_REJECTED") {
		t.Fatalf("expected 403 CSRF_REJECTED for empty Origin cookie WS, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Cross-site Origin must be rejected BEFORE consuming a valid ticket.
	ticket := h.hub.CreateTicket(userID, wsID, nodeID, 30*time.Second)
	req2 := httptest.NewRequest(http.MethodGet, basePath+"?ticket="+ticket, nil)
	req2.Host = "panel.example.com"
	req2.Header.Set("Origin", "https://evil.example.com")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden || !strings.Contains(rec2.Body.String(), "CSRF_REJECTED") {
		t.Fatalf("expected 403 CSRF_REJECTED for cross-site Origin, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if _, ok := h.hub.ConsumeTicket(ticket, wsID, nodeID); !ok {
		t.Fatal("cross-site origin rejection must happen before ticket consumption")
	}

	// 3. Scheme-aware downgrade check: http:// Origin must be rejected when RequireHTTPS is set.
	hHTTPS := NewHandler(nil, nil, nil, Options{RequireHTTPS: true})
	rHTTPS := chi.NewRouter()
	rHTTPS.Get("/workspaces/{wsId}/nodes/{nodeId}/terminal/ws", hHTTPS.TerminalWS)

	ticketHTTPS := hHTTPS.hub.CreateTicket(userID, wsID, nodeID, 30*time.Second)
	reqDowngrade := httptest.NewRequest(http.MethodGet, basePath+"?ticket="+ticketHTTPS, nil)
	reqDowngrade.Host = "panel.example.com"
	reqDowngrade.Header.Set("Origin", "http://panel.example.com")
	recDowngrade := httptest.NewRecorder()
	rHTTPS.ServeHTTP(recDowngrade, reqDowngrade)
	if recDowngrade.Code != http.StatusForbidden || !strings.Contains(recDowngrade.Body.String(), "CSRF_REJECTED") {
		t.Fatalf("expected 403 CSRF_REJECTED for http Origin under RequireHTTPS, got %d: %s", recDowngrade.Code, recDowngrade.Body.String())
	}
	if _, ok := hHTTPS.hub.ConsumeTicket(ticketHTTPS, wsID, nodeID); !ok {
		t.Fatal("scheme-downgrade rejection must happen before ticket consumption")
	}

	// 4. Same-host https:// Origin under RequireHTTPS passes origin check (reaches ticket check -> 401).
	reqValidHTTPS := httptest.NewRequest(http.MethodGet, basePath+"?ticket=ifwt_invalid", nil)
	reqValidHTTPS.Host = "panel.example.com"
	reqValidHTTPS.Header.Set("Origin", "https://panel.example.com")
	recValidHTTPS := httptest.NewRecorder()
	rHTTPS.ServeHTTP(recValidHTTPS, reqValidHTTPS)
	if recValidHTTPS.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after passing https Origin check, got %d: %s", recValidHTTPS.Code, recValidHTTPS.Body.String())
	}

	// 5. Direct TLS request rejects http:// Origin even when RequireHTTPS option is false.
	hTLS := NewHandler(nil, nil, nil, Options{})
	rTLS := chi.NewRouter()
	rTLS.Get("/workspaces/{wsId}/nodes/{nodeId}/terminal/ws", hTLS.TerminalWS)
	reqTLS := httptest.NewRequest(http.MethodGet, basePath+"?ticket=ifwt_invalid", nil)
	reqTLS.Host = "panel.example.com"
	reqTLS.TLS = &tls.ConnectionState{}
	reqTLS.Header.Set("Origin", "http://panel.example.com")
	recTLS := httptest.NewRecorder()
	rTLS.ServeHTTP(recTLS, reqTLS)
	if recTLS.Code != http.StatusForbidden || !strings.Contains(recTLS.Body.String(), "CSRF_REJECTED") {
		t.Fatalf("expected 403 CSRF_REJECTED for http Origin on TLS request, got %d: %s", recTLS.Code, recTLS.Body.String())
	}
}

func TestClampAgentTimestamp(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	if got := clampAgentTimestamp(time.Time{}, now); !got.Equal(now) {
		t.Fatalf("zero timestamp should clamp to now, got %v", got)
	}
	if got := clampAgentTimestamp(now.Add(24*time.Hour), now); !got.Equal(now) {
		t.Fatalf("future timestamp should clamp to now, got %v", got)
	}
	if got := clampAgentTimestamp(now.Add(-10*time.Minute), now); !got.Equal(now) {
		t.Fatalf("stale timestamp >5m should clamp to now, got %v", got)
	}
	recent := now.Add(-30 * time.Second)
	if got := clampAgentTimestamp(recent, now); !got.Equal(recent) {
		t.Fatalf("recent timestamp within 5m should be preserved, got %v", got)
	}
}
