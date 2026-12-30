package node

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
)

var agentUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	// Agents authenticate via Bearer token header, not browser cookies.
	CheckOrigin: func(_ *http.Request) bool { return true },
}

// AgentWS handles persistent bidirectional WebSocket sessions from Linux Rust agents.
func (h *Handler) AgentWS(w http.ResponseWriter, r *http.Request) {
	agentAuth, err := h.authenticateAgent(r.Context(), r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	conn, err := agentUpgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("agent websocket upgrade failed", "node_id", agentAuth.ID, "err", err)
		return
	}

	conn.SetReadLimit(MaxRPCSize)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(_ string) error {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})

	ac := newAgentConn(agentAuth.ID, agentAuth.WorkspaceID, conn)
	ac.NodeKind = agentAuth.NodeKind
	h.hub.Register(ac)

	clientIP := httpx.ClientIP(r)
	bgCtx := context.Background()
	evalCtx, cancelEval := context.WithCancel(bgCtx)
	tag, err := h.db.Exec(bgCtx, `
		UPDATE nodes SET status = 'online', public_ip = $2, last_seen_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND status != 'revoked'
	`, agentAuth.ID, clientIP)
	if err != nil || tag.RowsAffected() == 0 {
		cancelEval()
		h.hub.Unregister(ac)
		ac.Close(websocket.ClosePolicyViolation, "node revoked")
		return
	}
	h.publishEvent(bgCtx, agentAuth.WorkspaceID, "node.online", agentAuth.ID)

	if agentAuth.NodeKind == NodeKindCompute {
		if h.onComputeOnline != nil {
			h.onComputeOnline(bgCtx, agentAuth.ID)
		}
	} else if h.onOnline != nil {
		h.onOnline(bgCtx, agentAuth.WorkspaceID, agentAuth.ID, agentAuth.Name)
	}

	// Send initial welcome config + active monitors (gateway nodes only).
	monitors := []MonitorSpec{}
	if agentAuth.NodeKind != NodeKindCompute {
		monitors = h.loadMonitorsForNode(bgCtx, agentAuth.WorkspaceID, agentAuth.ID)
	}
	desiredIntervalMs := DefaultTelemetryIntervalMs
	if h.telemetry != nil {
		desiredIntervalMs = h.telemetry.DesiredIntervalForNode(bgCtx, agentAuth.ID, agentAuth.WorkspaceID, agentAuth.NodeKind)
	}
	welcomeBytes, _ := json.Marshal(WelcomePayload{
		NodeID:               agentAuth.ID.String(),
		TelemetryIntervalSec: DefaultTelemetryIntervalSec,
		TelemetryIntervalMS:  desiredIntervalMs,
		AutoUpdate:           agentAuth.AutoUpdate,
		AllowRemoteExec:      agentAuth.AllowRemoteExec,
		AllowTerminal:        agentAuth.AllowTerminal,
		AllowFileManage:      agentAuth.AllowFileManage,
		Monitors:             monitors,
		ServerTime:           time.Now().UTC(),
	})
	_ = ac.Send(Envelope{Type: "welcome", Payload: welcomeBytes})
	if h.telemetry != nil {
		h.telemetry.OnNodeOnline(bgCtx, agentAuth.WorkspaceID, agentAuth.ID, agentAuth.NodeKind)
	}

	// Ping watchdog goroutine.
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ac.done:
				return
			case <-ticker.C:
				if err := ac.SendPing(); err != nil {
					ac.Close(websocket.CloseGoingAway, "ping failed")
					return
				}
			}
		}
	}()

	defer func() {
		cancelEval()
		ac.Close(websocket.CloseNormalClosure, "")
		ac.stopPendingAlertEval()
		<-pingDone
		if h.hub.Unregister(ac) {
			if h.telemetry != nil {
				h.telemetry.OnNodeOffline(agentAuth.ID)
			}
			_, _ = h.db.Exec(context.Background(), `
				UPDATE nodes SET status = 'offline', updated_at = NOW()
				WHERE id = $1 AND status = 'online'
			`, agentAuth.ID)
			h.publishEvent(context.Background(), agentAuth.WorkspaceID, "node.offline", agentAuth.ID)
			if agentAuth.NodeKind == NodeKindCompute {
				if h.onComputeOffline != nil {
					h.onComputeOffline(context.Background(), agentAuth.ID)
				}
			} else if h.onOffline != nil {
				h.onOffline(context.Background(), agentAuth.WorkspaceID, agentAuth.ID, agentAuth.Name)
			}
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				slog.Debug("agent websocket closed", "node_id", agentAuth.ID, "err", err)
			}
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))

		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			slog.Warn("invalid agent envelope JSON", "node_id", agentAuth.ID, "err", err)
			continue
		}

		if strings.HasPrefix(env.Type, "compute.") {
			if agentAuth.NodeKind == NodeKindCompute && h.computeMsgHandler != nil {
				h.computeMsgHandler(bgCtx, agentAuth.ID, agentAuth.WorkspaceID, env.Type, env.Payload)
			}
			continue
		}

		switch env.Type {
		case "hello":
			h.handleAgentHello(bgCtx, agentAuth, env.Payload)
		case "telemetry":
			h.handleAgentTelemetry(evalCtx, ac, agentAuth, env.Payload)
		case "response":
			var resp RPCResponse
			if err := json.Unmarshal(env.Payload, &resp); err == nil {
				ac.resolveRPC(env.ID, resp)
			}
		case "pty_output":
			var out PTYOutputPayload
			if err := json.Unmarshal(env.Payload, &out); err == nil {
				h.hub.DispatchPTYOutput(ac.NodeID, out)
			}
		case "pty_exit":
			var ex PTYExitPayload
			if err := json.Unmarshal(env.Payload, &ex); err == nil {
				h.hub.DispatchPTYExit(ac.NodeID, ex)
			}
		case "camera_frame":
			var cf CameraFramePayload
			if err := json.Unmarshal(env.Payload, &cf); err == nil {
				h.hub.DispatchCameraFrame(ac.NodeID, cf)
			}
		case "camera_exit":
			var ce CameraExitPayload
			if err := json.Unmarshal(env.Payload, &ce); err == nil {
				h.hub.DispatchCameraExit(ac.NodeID, ce)
			}
		case "printer_status":
			if agentAuth.NodeKind != NodeKindCompute {
				h.handlePrinterStatusPush(bgCtx, ac, agentAuth, env.Payload)
			}
		case "monitor_result":
			if agentAuth.NodeKind == NodeKindCompute {
				continue
			}
			var mr MonitorResultPayload
			if err := json.Unmarshal(env.Payload, &mr); err == nil {
				h.handleMonitorResult(bgCtx, agentAuth, mr)
			}
		case "update_status":
			var us UpdateStatusPayload
			if err := json.Unmarshal(env.Payload, &us); err == nil {
				h.handleUpdateStatus(bgCtx, agentAuth, us)
			}
		case "ping":
			_ = ac.Send(Envelope{Type: "pong"})
		default:
			slog.Debug("unknown agent message type", "node_id", agentAuth.ID, "type", env.Type)
		}
	}
}

func (h *Handler) handleAgentHello(ctx context.Context, a nodeRowAuth, raw json.RawMessage) {
	var info HostInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return
	}
	ipsJSON, _ := json.Marshal(info.IPAddresses)
	if len(ipsJSON) == 0 || string(ipsJSON) == "null" {
		ipsJSON = []byte("[]")
	}
	_, err := h.db.Exec(ctx, `
		UPDATE nodes SET
			hostname = CASE WHEN $2 <> '' THEN $2 ELSE hostname END,
			os_name = CASE WHEN $3 <> '' THEN $3 ELSE os_name END,
			os_version = CASE WHEN $4 <> '' THEN $4 ELSE os_version END,
			kernel_version = CASE WHEN $5 <> '' THEN $5 ELSE kernel_version END,
			arch = CASE WHEN $6 <> '' THEN $6 ELSE arch END,
			platform = CASE WHEN $7 <> '' THEN $7 ELSE platform END,
			virtualization = CASE WHEN $8 <> '' THEN $8 ELSE virtualization END,
			cpu_model = CASE WHEN $9 <> '' THEN $9 ELSE cpu_model END,
			cpu_cores = CASE WHEN $10::int > 0 THEN $10::int ELSE cpu_cores END,
			mem_total_bytes = CASE WHEN $11::bigint > 0 THEN $11::bigint ELSE mem_total_bytes END,
			swap_total_bytes = CASE WHEN $12::bigint > 0 THEN $12::bigint ELSE swap_total_bytes END,
			disk_total_bytes = CASE WHEN $13::bigint > 0 THEN $13::bigint ELSE disk_total_bytes END,
			ip_addresses = $14,
			agent_version = CASE WHEN $15 <> '' THEN $15 ELSE agent_version END,
			last_seen_at = NOW(),
			updated_at = NOW()
		WHERE id = $1
	`, a.ID,
		strings.TrimSpace(info.Hostname),
		strings.TrimSpace(info.OSName),
		strings.TrimSpace(info.OSVersion),
		strings.TrimSpace(info.KernelVersion),
		strings.TrimSpace(info.Arch),
		strings.TrimSpace(info.Platform),
		strings.TrimSpace(info.Virtualization),
		strings.TrimSpace(info.CPUModel),
		info.CPUCores,
		info.MemTotalBytes,
		info.SwapTotalBytes,
		info.DiskTotalBytes,
		ipsJSON,
		strings.TrimSpace(info.AgentVersion),
	)
	if err != nil {
		slog.Warn("failed to update node hello info", "node_id", a.ID, "err", err)
		return
	}

	if ver := strings.TrimSpace(info.AgentVersion); ver != "" {
		h.hub.MarkUpdateSucceededIfMatching(a.ID, ver)
	}

	if a.AutoUpdate && h.otaSvc != nil && strings.TrimSpace(info.AgentVersion) != "" {
		arch := normalizeNodeArch(info.Arch)
		ver := strings.TrimSpace(info.AgentVersion)
		go h.otaSvc.HandleNodeConnected(context.Background(), a.WorkspaceID, a.ID, arch, ver)
	}
}

const maxAgentPastSkew = 5 * time.Minute

// clampAgentTimestamp prevents future or excessively backdated client timestamps
// from poisoning time-series retention or latest-status ordering.
func clampAgentTimestamp(ts, now time.Time) time.Time {
	now = now.UTC()
	if ts.IsZero() {
		return now
	}
	ts = ts.UTC()
	if ts.After(now) || now.Sub(ts) > maxAgentPastSkew {
		return now
	}
	return ts
}

func aggregateGPUPercent(gpus []GPUMetric) (gpuPct, gpuMemPct float64) {
	for _, g := range gpus {
		if g.UtilPercent > gpuPct {
			gpuPct = g.UtilPercent
		}
		mp := g.MemPercent
		if mp == 0 && g.MemTotalMB > 0 {
			mp = float64(g.MemUsedMB) * 100.0 / float64(g.MemTotalMB)
		}
		if mp > gpuMemPct {
			gpuMemPct = mp
		}
	}
	return gpuPct, gpuMemPct
}

func (h *Handler) handleAgentTelemetry(ctx context.Context, ac *AgentConn, a nodeRowAuth, raw json.RawMessage) {
	var snap TelemetrySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	now := time.Now().UTC()
	snap.Timestamp = clampAgentTimestamp(snap.Timestamp, now)
	h.hub.SetLatestMetrics(a.ID, snap)
	if h.telemetry != nil {
		h.telemetry.PublishNodeTelemetry(ctx, a.ID, a.WorkspaceID, a.NodeKind, snap)
	}

	// Update live row in nodes every >= 1.5 seconds (decoupled from 5Hz browser stream).
	if now.Sub(ac.lastSeenUpdateAt) >= 1500*time.Millisecond {
		ac.lastSeenUpdateAt = now
		snapBytes, _ := json.Marshal(snap)
		tag, err := h.db.Exec(ctx, `
			UPDATE nodes SET
				status = 'online',
				latest_metrics = $2,
				net_total_in = GREATEST(net_total_in, $3::bigint),
				net_total_out = GREATEST(net_total_out, $4::bigint),
				last_seen_at = NOW(),
				updated_at = NOW()
			WHERE id = $1 AND status != 'revoked'
		`, a.ID, snapBytes, snap.NetTotalIn, snap.NetTotalOut)
		if err == nil && tag.RowsAffected() == 0 {
			ac.Close(websocket.ClosePolicyViolation, "node revoked")
			return
		}
	}

	// Persist historical sample every MetricsPersistInterval (15s).
	if ac.lastPersistAt.IsZero() || now.Sub(ac.lastPersistAt) >= MetricsPersistInterval {
		ac.lastPersistAt = now
		gpuPct, gpuMemPct := aggregateGPUPercent(snap.GPUs)
		_, err := h.db.Exec(ctx, `
			INSERT INTO node_metrics (
				node_id, recorded_at, cpu_percent, mem_percent, swap_percent, disk_percent,
				load1, load5, load15, net_in_speed, net_out_speed, net_total_in, net_total_out,
				disk_read_speed, disk_write_speed, tcp_conns, udp_conns, process_count, uptime_sec,
				gpu_percent, gpu_mem_percent
			) VALUES (
				$1, $2, $3, $4, $5, $6,
				$7, $8, $9, $10, $11, $12, $13,
				$14, $15, $16, $17, $18, $19,
				$20, $21
			)
		`, a.ID, snap.Timestamp, snap.CPUPercent, snap.MemPercent, snap.SwapPercent, snap.DiskPercent,
			snap.Load1, snap.Load5, snap.Load15, snap.NetInSpeed, snap.NetOutSpeed, snap.NetTotalIn, snap.NetTotalOut,
			snap.DiskReadSpeed, snap.DiskWriteSpeed, snap.TCPConns, snap.UDPConns, snap.ProcessCount, snap.UptimeSec,
			gpuPct, gpuMemPct)
		if err != nil {
			slog.Warn("failed to persist node telemetry", "node_id", a.ID, "err", err)
		}
	}

	h.scheduleTelemetryAlertEval(ctx, ac, a, snap, now)
}

func (c *AgentConn) stopPendingAlertEval() {
	c.alertEvalMu.Lock()
	c.alertEvalGen++
	if c.pendingAlertTimer != nil {
		if c.pendingAlertTimer.Stop() {
			c.alertEvalWG.Done()
		}
		c.pendingAlertTimer = nil
	}
	c.pendingAlertSnap = nil
	c.alertEvalMu.Unlock()
	c.alertEvalWG.Wait()
}

// scheduleTelemetryAlertEval throttles alert evaluation to at most once per AlertEvalMinInterval
// using a leading + trailing edge window so transient or final spikes inside a burst are never dropped.
func (h *Handler) scheduleTelemetryAlertEval(ctx context.Context, ac *AgentConn, a nodeRowAuth, snap TelemetrySnapshot, now time.Time) {
	if a.NodeKind == NodeKindCompute || h.onTelemetry == nil {
		return
	}

	ac.alertEvalMu.Lock()
	elapsed := now.Sub(ac.lastAlertEvalAt)
	if ac.lastAlertEvalAt.IsZero() || elapsed >= AlertEvalMinInterval {
		ac.alertEvalGen++
		if ac.pendingAlertTimer != nil {
			if ac.pendingAlertTimer.Stop() {
				ac.alertEvalWG.Done()
			}
			ac.pendingAlertTimer = nil
		}
		ac.pendingAlertSnap = nil
		ac.lastAlertEvalAt = now
		ac.alertEvalMu.Unlock()

		ac.alertEvalRunMu.Lock()
		h.onTelemetry(ctx, a.WorkspaceID, a.ID, a.Name, snap)
		ac.alertEvalRunMu.Unlock()
		return
	}

	snapCopy := snap
	ac.pendingAlertSnap = &snapCopy
	if ac.pendingAlertTimer == nil {
		delay := AlertEvalMinInterval - elapsed
		if delay <= 0 {
			delay = time.Millisecond
		}
		ac.alertEvalGen++
		gen := ac.alertEvalGen
		ac.alertEvalWG.Add(1)
		ac.pendingAlertTimer = time.AfterFunc(delay, func() {
			defer ac.alertEvalWG.Done()
			select {
			case <-ac.done:
				return
			default:
			}
			ac.alertEvalRunMu.Lock()
			defer ac.alertEvalRunMu.Unlock()
			select {
			case <-ac.done:
				return
			default:
			}
			ac.alertEvalMu.Lock()
			if ac.alertEvalGen != gen || ac.pendingAlertSnap == nil {
				ac.alertEvalMu.Unlock()
				return
			}
			pending := ac.pendingAlertSnap
			ac.pendingAlertSnap = nil
			ac.pendingAlertTimer = nil
			ac.lastAlertEvalAt = time.Now().UTC()
			ac.alertEvalMu.Unlock()

			if ctx.Err() != nil {
				return
			}
			h.onTelemetry(ctx, a.WorkspaceID, a.ID, a.Name, *pending)
		})
	}
	ac.alertEvalMu.Unlock()
}

func (h *Handler) handlePrinterStatusPush(ctx context.Context, ac *AgentConn, a nodeRowAuth, raw json.RawMessage) {
	if h.telemetry == nil {
		return
	}
	var push PrinterStatusPushPayload
	if err := json.Unmarshal(raw, &push); err != nil {
		return
	}
	printerID, err := id.Parse(strings.TrimSpace(push.PrinterID))
	if err != nil {
		return
	}
	if _, ok := h.telemetry.resolvePrinterOwner(ctx, printerID, ac.NodeID, a.WorkspaceID); !ok {
		return
	}
	now := time.Now().UTC()
	push.Timestamp = clampAgentTimestamp(push.Timestamp, now)
	if strings.TrimSpace(push.State) == "" {
		if len(push.Status) > 0 {
			push.State = extractPrinterState(push.Status)
		} else if !push.Online {
			push.State = "offline"
		} else {
			push.State = "unknown"
		}
	}
	h.telemetry.PublishPrinterStatus(a.WorkspaceID, printerID, push)

	shouldPersist, stateChanged := h.telemetry.shouldPersistPrinter(printerID, push.State, now)
	if !shouldPersist {
		return
	}
	if len(push.Status) > 0 {
		_, _ = h.db.Exec(ctx, `
			UPDATE node_printers
			SET last_state = $3, last_status = $4::jsonb, last_seen_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, printerID, a.WorkspaceID, push.State, string(push.Status))
	} else {
		_, _ = h.db.Exec(ctx, `
			UPDATE node_printers
			SET last_state = $3, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, printerID, a.WorkspaceID, push.State)
	}
	if stateChanged {
		h.publishEvent(ctx, a.WorkspaceID, "printer.updated", printerID)
	}
}

func (h *Handler) handleUpdateStatus(ctx context.Context, a nodeRowAuth, us UpdateStatusPayload) {
	slog.Info("agent update status", "node_id", a.ID, "version", us.Version, "stage", us.Stage, "msg", us.Message)
	h.hub.SetUpdateStatus(a.ID, NodeUpdateStatus{
		TargetVersion: strings.TrimSpace(us.Version),
		Stage:         strings.TrimSpace(us.Stage),
		Message:       strings.TrimSpace(us.Message),
		UpdatedAt:     time.Now().UTC(),
	})
	h.recordAudit(ctx, a.WorkspaceID, &a.ID, nil, "node.update_status", us.Version, map[string]any{
		"release_id": us.ReleaseID,
		"stage":      us.Stage,
		"message":    us.Message,
	}, "")
	h.publishEvent(ctx, a.WorkspaceID, "node.updated", a.ID)
}
