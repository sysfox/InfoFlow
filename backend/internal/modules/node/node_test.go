package node

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
}
