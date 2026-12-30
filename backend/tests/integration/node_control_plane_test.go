//go:build integration

package integration_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

type mockAgent struct {
	t      *testing.T
	env    *testEnv
	nodeID uuid.UUID
	token  string
	conn   *websocket.Conn

	writeMu       sync.Mutex
	closed        chan struct{}
	closeOnce     sync.Once
	welcomeCh     chan node.WelcomePayload
	monitorsCh    chan []node.MonitorSpec
	ptyOpenCh     chan node.PTYOpenPayload
	ptyInputCh    chan node.PTYInputPayload
	ptyCloseCh    chan node.PTYClosePayload
	lastRPCMu     sync.Mutex
	receivedOps   []string
	rpcHandlers   map[string]func(json.RawMessage) node.RPCResponse
}

func connectMockAgent(t *testing.T, env *testEnv, nodeID uuid.UUID, nodeToken string) *mockAgent {
	t.Helper()
	hdr := http.Header{
		"Authorization": []string{"Bearer " + nodeToken},
		"X-Node-ID":     []string{nodeID.String()},
	}
	conn, resp, err := env.dialWS("/api/v1/agent/ws", hdr)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial /api/v1/agent/ws failed (status=%d): %v", status, err)
	}

	ag := &mockAgent{
		t:          t,
		env:        env,
		nodeID:     nodeID,
		token:      nodeToken,
		conn:       conn,
		closed:     make(chan struct{}),
		welcomeCh:  make(chan node.WelcomePayload, 1),
		monitorsCh: make(chan []node.MonitorSpec, 8),
		ptyOpenCh:  make(chan node.PTYOpenPayload, 8),
		ptyInputCh: make(chan node.PTYInputPayload, 8),
		ptyCloseCh: make(chan node.PTYClosePayload, 8),
		rpcHandlers: map[string]func(json.RawMessage) node.RPCResponse{
			"exec": func(raw json.RawMessage) node.RPCResponse {
				var req node.ExecRequestPayload
				_ = json.Unmarshal(raw, &req)
				b, _ := json.Marshal(node.ExecResultPayload{
					ExitCode:   0,
					Stdout:     "ran: " + req.Command,
					Stderr:     "",
					DurationMS: 12,
				})
				return node.RPCResponse{OK: true, Payload: b}
			},
			"file_list": func(raw json.RawMessage) node.RPCResponse {
				b, _ := json.Marshal(map[string]any{
					"path": "/etc",
					"entries": []map[string]any{
						{"name": "hosts", "is_dir": false, "size": 128},
					},
				})
				return node.RPCResponse{OK: true, Payload: b}
			},
			"process_list": func(_ json.RawMessage) node.RPCResponse {
				b, _ := json.Marshal(map[string]any{
					"processes": []map[string]any{
						{"pid": 1, "name": "systemd", "cpu_percent": 0.1},
						{"pid": 4242, "name": "infoflow-agent", "cpu_percent": 0.4},
					},
				})
				return node.RPCResponse{OK: true, Payload: b}
			},
			"power": func(raw json.RawMessage) node.RPCResponse {
				var req map[string]string
				_ = json.Unmarshal(raw, &req)
				b, _ := json.Marshal(map[string]any{"scheduled": true, "action": req["action"]})
				return node.RPCResponse{OK: true, Payload: b}
			},
		},
	}

	go ag.readLoop()
	t.Cleanup(ag.Close)

	select {
	case w := <-ag.welcomeCh:
		if w.NodeID != nodeID.String() {
			t.Fatalf("welcome node_id = %q, want %q", w.NodeID, nodeID.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for agent welcome envelope")
	}
	return ag
}

func (a *mockAgent) send(env node.Envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return a.conn.WriteMessage(websocket.TextMessage, raw)
}

func (a *mockAgent) sendTyped(msgType string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return a.send(node.Envelope{Type: msgType, Payload: b})
}

func (a *mockAgent) readLoop() {
	defer a.closeOnce.Do(func() { close(a.closed) })
	for {
		_, data, err := a.conn.ReadMessage()
		if err != nil {
			return
		}
		var env node.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		switch env.Type {
		case "welcome":
			var wp node.WelcomePayload
			if json.Unmarshal(env.Payload, &wp) == nil {
				select {
				case a.welcomeCh <- wp:
				default:
				}
			}
		case "request":
			var req node.RPCRequest
			if json.Unmarshal(env.Payload, &req) == nil {
				a.lastRPCMu.Lock()
				a.receivedOps = append(a.receivedOps, req.Op)
				fn := a.rpcHandlers[req.Op]
				a.lastRPCMu.Unlock()

				resp := node.RPCResponse{OK: false, Error: "unhandled op: " + req.Op}
				if fn != nil {
					resp = fn(req.Payload)
				}
				respBytes, _ := json.Marshal(resp)
				_ = a.send(node.Envelope{Type: "response", ID: env.ID, Payload: respBytes})
			}
		case "monitors_sync":
			var p struct {
				Monitors []node.MonitorSpec `json:"monitors"`
			}
			if json.Unmarshal(env.Payload, &p) == nil {
				select {
				case a.monitorsCh <- p.Monitors:
				default:
				}
			}
		case "pty_open":
			var p node.PTYOpenPayload
			if json.Unmarshal(env.Payload, &p) == nil {
				select {
				case a.ptyOpenCh <- p:
				default:
				}
			}
		case "pty_input":
			var p node.PTYInputPayload
			if json.Unmarshal(env.Payload, &p) == nil {
				select {
				case a.ptyInputCh <- p:
				default:
				}
			}
		case "pty_close":
			var p node.PTYClosePayload
			if json.Unmarshal(env.Payload, &p) == nil {
				select {
				case a.ptyCloseCh <- p:
				default:
				}
			}
		}
	}
}

func (a *mockAgent) Close() {
	_ = a.conn.Close()
	select {
	case <-a.closed:
	case <-time.After(3 * time.Second):
	}
	// Wait briefly for server AgentWS defer to unregister the node before DB/Redis cleanup.
	if a.env != nil && a.env.nodeH != nil {
		deadline := time.Now().Add(2 * time.Second)
		for a.env.nodeH.Hub().IsOnline(a.nodeID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestNodeControlPlane_AuthCodesAgentWSRPCTerminalAlertsMonitorsRevocation(t *testing.T) {
	env := newTestEnv(t)
	owner := env.setupOwner(t, "ops@infoflow.test", "Ops Owner", "StrongPass!123", "Infra Fleet")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// 1. Auth code lifecycle: create, single-use enrollment, exhausted rejection, revoke rejection, bogus rejection.
	var code1 struct {
		Code     string               `json:"code"`
		AuthCode node.NodeAuthCodeDTO `json:"auth_code"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{
		"label":            "prod-web-1",
		"node_group":       "prod",
		"max_uses":         1,
		"expires_in_hours": 24,
	}, &code1)

	var listedCodes []node.NodeAuthCodeDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/auth-codes", nil, &listedCodes)
	if len(listedCodes) != 1 || listedCodes[0].ID != code1.AuthCode.ID {
		t.Fatalf("unexpected listed auth codes: %+v", listedCodes)
	}

	// Enroll node 1 with single-use code.
	var enroll1 struct {
		NodeID    uuid.UUID `json:"node_id"`
		NodeToken string    `json:"node_token"`
	}
	env.newClient().mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code":     code1.Code,
		"name":          "web-01",
		"hostname":      "web-01.internal",
		"os_name":       "Ubuntu",
		"arch":          "amd64",
		"cpu_cores":     4,
		"agent_version": "0.1.0",
	}, &enroll1)

	// Reusing single-use auth code must fail with 403 AUTH_CODE_EXHAUSTED.
	env.newClient().expectError(t, http.StatusForbidden, "AUTH_CODE_EXHAUSTED", http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": code1.Code,
		"name":      "web-dup",
	})

	// Create a second auth code, delete it, and verify it is removed from the list and rejected on enroll.
	var code2 struct {
		Code     string               `json:"code"`
		AuthCode node.NodeAuthCodeDTO `json:"auth_code"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{
		"label": "to-delete", "max_uses": 5,
	}, &code2)
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, wsPath+"/nodes/auth-codes/"+code2.AuthCode.ID.String(), nil, nil)
	env.newClient().expectError(t, http.StatusForbidden, "INVALID_AUTH_CODE", http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": code2.Code,
		"name":      "deleted-attempt",
	})
	var afterDeleteCodes []node.NodeAuthCodeDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/auth-codes", nil, &afterDeleteCodes)
	for _, c := range afterDeleteCodes {
		if c.ID == code2.AuthCode.ID {
			t.Fatalf("expected deleted auth code %s to be removed from list", code2.AuthCode.ID)
		}
	}
	env.newClient().expectError(t, http.StatusForbidden, "INVALID_AUTH_CODE", http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": "ifac_completely_bogus_code",
		"name":      "bogus",
	})

	// Deleting a legacy pre-revoked auth code record must also succeed and remove it cleanly.
	var legacyCode struct {
		Code     string               `json:"code"`
		AuthCode node.NodeAuthCodeDTO `json:"auth_code"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{
		"label": "legacy-revoked", "max_uses": 2,
	}, &legacyCode)
	if _, err := env.pool.Exec(t.Context(), `UPDATE node_auth_codes SET revoked_at = NOW() WHERE id = $1`, legacyCode.AuthCode.ID); err != nil {
		t.Fatalf("mark legacy auth code revoked: %v", err)
	}
	env.newClient().expectError(t, http.StatusForbidden, "AUTH_CODE_REVOKED", http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": legacyCode.Code,
		"name":      "revoked-attempt",
	})
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodDelete, wsPath+"/nodes/auth-codes/"+legacyCode.AuthCode.ID.String(), nil, nil)
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/auth-codes", nil, &afterDeleteCodes)
	for _, c := range afterDeleteCodes {
		if c.ID == legacyCode.AuthCode.ID {
			t.Fatalf("expected deleted legacy revoked auth code %s to be removed from list", legacyCode.AuthCode.ID)
		}
	}

	// Create a 3rd auth code and enroll node 2 (for cross-node terminal ticket isolation check).
	var code3 struct {
		Code string `json:"code"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{
		"label": "prod-web-2", "max_uses": 1,
	}, &code3)
	var enroll2 struct {
		NodeID    uuid.UUID `json:"node_id"`
		NodeToken string    `json:"node_token"`
	}
	env.newClient().mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": code3.Code, "name": "web-02", "hostname": "web-02.internal", "arch": "amd64",
	}, &enroll2)

	// 2. Connect real WebSocket agents to /api/v1/agent/ws.
	ag1 := connectMockAgent(t, env, enroll1.NodeID, enroll1.NodeToken)
	ag2 := connectMockAgent(t, env, enroll2.NodeID, enroll2.NodeToken)
	_ = ag2

	// Send hello + telemetry from ag1 and verify live node details and persisted metrics.
	if err := ag1.sendTyped("hello", node.HostInfo{
		Hostname:      "web-01.prod",
		OSName:        "Ubuntu",
		OSVersion:     "24.04",
		Arch:          "amd64",
		CPUCores:      8,
		MemTotalBytes: 16 << 30,
		AgentVersion:  "0.2.0",
		IPAddresses:   []string{"10.0.1.10"},
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}
	if err := ag1.sendTyped("telemetry", node.TelemetrySnapshot{
		Timestamp:     time.Now().UTC(),
		CPUPercent:    42.5,
		MemPercent:    61.2,
		DiskPercent:   33.0,
		Load1:         1.25,
		NetInSpeed:    1024,
		NetOutSpeed:   2048,
		NetTotalIn:    100000,
		NetTotalOut:   200000,
		ProcessCount:  140,
		UptimeSec:     86400,
	}); err != nil {
		t.Fatalf("send telemetry: %v", err)
	}

	// Poll briefly for async WS frame processing -> DB persistence.
	var metrics []node.NodeMetricPointDTO
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/"+enroll1.NodeID.String()+"/metrics?range=1h", nil, &metrics)
		if len(metrics) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(metrics) == 0 || metrics[0].CPUPercent != 42.5 {
		t.Fatalf("expected persisted metric point with CPU=42.5, got %+v", metrics)
	}

	var nodeDetail node.NodeDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/"+enroll1.NodeID.String(), nil, &nodeDetail)
	if !nodeDetail.Connected || nodeDetail.Status != node.StatusOnline || nodeDetail.CPUCores != 8 {
		t.Fatalf("unexpected node detail after hello+telemetry: %+v", nodeDetail)
	}

	// 3. RPC round-trips: exec, files/list, processes, power.
	var execRun node.NodeTaskRunDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, wsPath+"/nodes/"+enroll1.NodeID.String()+"/exec", map[string]any{
		"command": "uname -a",
	}, &execRun)
	if execRun.Status != "succeeded" || execRun.Stdout != "ran: uname -a" {
		t.Fatalf("unexpected exec run result: %+v", execRun)
	}

	var fileList struct {
		Path    string `json:"path"`
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/"+enroll1.NodeID.String()+"/files/list?path=/etc", nil, &fileList)
	if fileList.Path != "/etc" || len(fileList.Entries) != 1 || fileList.Entries[0].Name != "hosts" {
		t.Fatalf("unexpected files/list RPC result: %+v", fileList)
	}

	var procList struct {
		Processes []struct {
			PID  int    `json:"pid"`
			Name string `json:"name"`
		} `json:"processes"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/"+enroll1.NodeID.String()+"/processes", nil, &procList)
	if len(procList.Processes) != 2 || procList.Processes[1].Name != "infoflow-agent" {
		t.Fatalf("unexpected processes RPC result: %+v", procList)
	}

	var powerRes struct {
		Scheduled bool   `json:"scheduled"`
		Action    string `json:"action"`
	}
	owner.Client.mustJSON(t, http.StatusOK, http.MethodPost, wsPath+"/nodes/"+enroll1.NodeID.String()+"/power", map[string]any{
		"action": "restart_agent",
	}, &powerRes)
	if !powerRes.Scheduled || powerRes.Action != "restart_agent" {
		t.Fatalf("unexpected power RPC result: %+v", powerRes)
	}

	// 4. WebSSH /terminal/ticket: single-use, replay blocked, cross-node ownership check, full PTY relay, Origin enforcement.
	var crossTicket struct {
		Ticket string `json:"ticket"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/"+enroll1.NodeID.String()+"/terminal/ticket", nil, &crossTicket)
	// Using node1's ticket against node2 MUST fail with 401!
	_, crossResp, err := env.dialWS(wsPath+"/nodes/"+enroll2.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(crossTicket.Ticket), nil)
	if err == nil || crossResp == nil || crossResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on cross-node ticket usage, got err=%v resp=%v", err, crossResp)
	}

	// Fresh ticket for node1 -> full WS upgrade + PTY input/output bridge.
	var termTicket struct {
		Ticket string `json:"ticket"`
	}
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/"+enroll1.NodeID.String()+"/terminal/ticket", nil, &termTicket)

	// Spoofed Origin is rejected BEFORE upgrade with 403 CSRF_REJECTED (does not consume ticket? Note: Origin check runs before ConsumeTicket!).
	_, badOrigResp, err := env.dialWS(wsPath+"/nodes/"+enroll1.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(termTicket.Ticket), http.Header{
		"Origin": []string{"https://evil.attacker.example"},
	})
	if err == nil || badOrigResp == nil || badOrigResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on spoofed Origin for terminal WS, got err=%v resp=%v", err, badOrigResp)
	}

	// Valid ticket upgrade succeeds and relays PTY frames end-to-end.
	termConn, _, err := env.dialWS(wsPath+"/nodes/"+enroll1.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(termTicket.Ticket), http.Header{
		"Origin": []string{"http://127.0.0.1:13000"},
	})
	if err != nil {
		t.Fatalf("dial terminal WS with valid ticket: %v", err)
	}

	var opened node.PTYOpenPayload
	select {
	case opened = <-ag1.ptyOpenCh:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not receive pty_open")
	}

	inputB64 := base64.StdEncoding.EncodeToString([]byte("echo hi\n"))
	if err := termConn.WriteJSON(map[string]any{"type": "input", "data": inputB64}); err != nil {
		t.Fatalf("write terminal input: %v", err)
	}
	select {
	case in := <-ag1.ptyInputCh:
		if in.SessionID != opened.SessionID || in.DataB64 != inputB64 {
			t.Fatalf("unexpected pty_input: %+v", in)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not receive pty_input")
	}

	outB64 := base64.StdEncoding.EncodeToString([]byte("hi\r\n"))
	if err := ag1.sendTyped("pty_output", node.PTYOutputPayload{
		SessionID: opened.SessionID,
		DataB64:   outB64,
	}); err != nil {
		t.Fatalf("send pty_output: %v", err)
	}

	_ = termConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var browserMsg map[string]any
	if err := termConn.ReadJSON(&browserMsg); err != nil {
		t.Fatalf("read terminal output: %v", err)
	}
	if browserMsg["type"] != "output" || browserMsg["data"] != outB64 {
		t.Fatalf("unexpected terminal browser frame: %+v", browserMsg)
	}
	_ = termConn.Close()

	select {
	case cl := <-ag1.ptyCloseCh:
		if cl.SessionID != opened.SessionID {
			t.Fatalf("unexpected pty_close session: %+v", cl)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not receive pty_close after browser disconnect")
	}

	// Replaying the already-consumed ticket MUST fail with 401!
	_, replayResp, err := env.dialWS(wsPath+"/nodes/"+enroll1.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(termTicket.Ticket), nil)
	if err == nil || replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed terminal ticket, got err=%v resp=%v", err, replayResp)
	}

	// 5. Webhook SSRF rejection (loopback, RFC1918, cloud metadata, IPv6 loopback, non-http scheme).
	ssrfTargets := []string{
		"http://127.0.0.1:8080/hook",
		"http://10.0.0.5/hook",
		"http://172.16.0.1/hook",
		"http://192.168.1.10/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
		"file:///etc/passwd",
	}
	for _, badURL := range ssrfTargets {
		owner.Client.expectError(t, http.StatusBadRequest, "INVALID_WEBHOOK", http.MethodPost, wsPath+"/nodes/alerts/rules", map[string]any{
			"name":        "SSRF Attempt",
			"metric":      "cpu",
			"operator":    "gt",
			"threshold":   80,
			"webhook_url": badURL,
		})
	}

	// 6. Monitors + monitor result persistence.
	var mon node.NodeMonitorDTO
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/monitors", map[string]any{
		"name":         "Cloudflare DNS",
		"monitor_type": "tcp",
		"target":       "1.1.1.1:443",
		"interval_sec": 30,
	}, &mon)
	select {
	case synced := <-ag1.monitorsCh:
		if len(synced) != 1 || synced[0].ID != mon.ID {
			t.Fatalf("unexpected monitors_sync payload: %+v", synced)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not receive monitors_sync")
	}

	if err := ag1.sendTyped("monitor_result", node.MonitorResultPayload{
		MonitorID: mon.ID,
		Success:   true,
		LatencyMS: 18,
		CheckedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("send monitor_result: %v", err)
	}
	var monResults []node.NodeMonitorResultDTO
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/monitors/"+mon.ID.String()+"/results", nil, &monResults)
		if len(monResults) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(monResults) == 0 || !monResults[0].Success || monResults[0].LatencyMS != 18 {
		t.Fatalf("expected persisted monitor result, got %+v", monResults)
	}

	// 7. Alert rules -> live telemetry triggers alert event -> resolve alert event.
	var rule node.NodeAlertRuleDTO
	owner.Client.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/alerts/rules", map[string]any{
		"name":         "High CPU",
		"metric":       "cpu",
		"operator":     "gt",
		"threshold":    80,
		"duration_sec": 0,
		"cooldown_sec": 60,
	}, &rule)

	if err := ag1.sendTyped("telemetry", node.TelemetrySnapshot{
		Timestamp:  time.Now().UTC(),
		CPUPercent: 96.4,
		MemPercent: 50.0,
	}); err != nil {
		t.Fatalf("send high-CPU telemetry: %v", err)
	}

	var alertEvents []node.NodeAlertEventDTO
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/alerts/events", nil, &alertEvents)
		if len(alertEvents) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(alertEvents) == 0 || alertEvents[0].Status != "firing" || alertEvents[0].Metric != "cpu" {
		t.Fatalf("expected firing CPU alert event, got %+v", alertEvents)
	}
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodPost, wsPath+"/nodes/alerts/events/"+alertEvents[0].ID.String()+"/resolve", nil, nil)

	// 8. Audit logs record key control plane actions.
	var auditLogs []node.NodeAuditLogDTO
	owner.Client.mustJSON(t, http.StatusOK, http.MethodGet, wsPath+"/nodes/audit-logs", nil, &auditLogs)
	seenActions := map[string]bool{}
	for _, l := range auditLogs {
		seenActions[l.Action] = true
	}
	for _, required := range []string{"auth_code.create", "node.enroll", "node.exec", "terminal.open", "monitor.create", "alert_rule.create"} {
		if !seenActions[required] {
			t.Errorf("expected audit log action %q, got actions: %v", required, seenActions)
		}
	}

	// 9. Node revocation immediately drops the active agent WS and blocks reconnection!
	owner.Client.mustJSON(t, http.StatusNoContent, http.MethodPost, wsPath+"/nodes/"+enroll1.NodeID.String()+"/revoke", nil, nil)
	select {
	case <-ag1.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("expected active agent WebSocket to close immediately upon node revocation")
	}

	_, reconnectResp, err := env.dialWS("/api/v1/agent/ws", http.Header{
		"Authorization": []string{"Bearer " + enroll1.NodeToken},
		"X-Node-ID":     []string{enroll1.NodeID.String()},
	})
	if err == nil || reconnectResp == nil || reconnectResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 NODE_REVOKED on revoked agent reconnect, got err=%v resp=%v", err, reconnectResp)
	}
}

func TestTerminalWSOriginSchemeEnforcementWhenHTTPSRequired(t *testing.T) {
	env := newTestEnv(t, withCookieSecure(true), withCORSOrigins("https://console.infoflow.test"))
	owner := env.setupOwner(t, "tls@infoflow.test", "TLS Admin", "StrongPass!123", "Secure WS")
	wsPath := "/api/v1/workspaces/" + owner.WorkspaceID.String()

	// Note: CookieSecure=true sets Secure flag on cookie, so over local httptest http:// the cookiejar won't
	// automatically attach the Secure cookie; use explicit Cookie header or Bearer session token.
	var loginRes struct {
		Token string `json:"token"`
	}
	anon := env.newClient()
	status, envLogin := anon.doJSON(t, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    owner.Email,
		"password": "StrongPass!123",
	}, &loginRes, map[string]string{"X-Auth-Mode": "bearer"})
	if status != http.StatusOK || loginRes.Token == "" {
		t.Fatalf("bearer session login failed: status=%d err=%+v", status, envLogin.Error)
	}
	bearerSess := env.newPATClient(loginRes.Token) // Bearer session has AuthKind=session!

	var codeRes struct {
		Code string `json:"code"`
	}
	bearerSess.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/auth-codes", map[string]any{"label": "tls-node"}, &codeRes)
	var enr struct {
		NodeID    uuid.UUID `json:"node_id"`
		NodeToken string    `json:"node_token"`
	}
	env.newClient().mustJSON(t, http.StatusCreated, http.MethodPost, "/api/v1/agent/enroll", map[string]any{
		"auth_code": codeRes.Code, "name": "tls-node", "arch": "amd64",
	}, &enr)
	_ = connectMockAgent(t, env, enr.NodeID, enr.NodeToken)

	var ticketRes struct {
		Ticket string `json:"ticket"`
	}
	bearerSess.mustJSON(t, http.StatusCreated, http.MethodPost, wsPath+"/nodes/"+enr.NodeID.String()+"/terminal/ticket", nil, &ticketRes)

	// Same host over http:// scheme MUST be rejected when CookieSecure/RequireHTTPS is true!
	u, _ := url.Parse(env.baseURL)
	_, resp, err := env.dialWS(wsPath+"/nodes/"+enr.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(ticketRes.Ticket), http.Header{
		"Origin": []string{"http://" + u.Host},
	})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF_REJECTED for http:// Origin when RequireHTTPS=true, got err=%v resp=%v", err, resp)
	}

	// Matching https:// Origin for same host passes scheme-aware check and upgrades!
	conn, _, err := env.dialWS(wsPath+"/nodes/"+enr.NodeID.String()+"/terminal/ws?ticket="+url.QueryEscape(ticketRes.Ticket), http.Header{
		"Origin": []string{"https://" + u.Host},
	})
	if err != nil {
		t.Fatalf("expected https:// same-host Origin to succeed, got err=%v", err)
	}
	_ = conn.Close()
}
