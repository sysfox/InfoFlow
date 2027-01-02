use crate::config::AgentConfig;
use crate::exec::run_command;
use crate::files;
use crate::monitor::MonitorRunner;
use crate::printers::PrinterHub;
use crate::process;
use crate::protocol::{
    CameraClosePayload, CameraOpenPayload, ConfigSyncPayload, Envelope, ExecRequestPayload,
    MonitorSpec, PtyClosePayload, PtyInputPayload, PtyOpenPayload, PtyResizePayload, RpcRequest,
    RpcResponse, TelemetryControlPayload, UpdateCommandPayload, WelcomePayload,
};
use crate::pty::PtyManager;
use crate::telemetry::{collect_host_info, TelemetryCollector};
use crate::updater;
use futures_util::{SinkExt, StreamExt};
use serde_json::json;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::{mpsc, watch, RwLock};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::HeaderValue;
use tokio_tungstenite::tungstenite::Message;
use tracing::{debug, error, info, warn};

const BASE_BACKOFF_SECS: u64 = 1;
const MAX_BACKOFF_SECS: u64 = 30;
const REVOKED_BACKOFF_SECS: u64 = 60;
const HEALTHY_SESSION_THRESHOLD: Duration = Duration::from_secs(15);
const WS_CONNECT_TIMEOUT: Duration = Duration::from_secs(15);
const WS_PING_INTERVAL: Duration = Duration::from_secs(20);
const WS_IDLE_READ_TIMEOUT: Duration = Duration::from_secs(70);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum SessionOutcome {
    CleanEnd,
    DisconnectedAfterHealthy,
    Error,
    Revoked,
}

#[derive(Debug)]
pub struct SessionReport {
    pub result: Result<(), String>,
    pub was_healthy: bool,
}

/// Computes `(sleep_secs, next_backoff_secs)` given the current backoff and session outcome.
fn compute_reconnect_backoff(current_backoff: u64, outcome: SessionOutcome) -> (u64, u64) {
    match outcome {
        SessionOutcome::CleanEnd | SessionOutcome::DisconnectedAfterHealthy => {
            (BASE_BACKOFF_SECS, BASE_BACKOFF_SECS)
        }
        SessionOutcome::Revoked => (REVOKED_BACKOFF_SECS, REVOKED_BACKOFF_SECS),
        SessionOutcome::Error => {
            let sleep = current_backoff.clamp(BASE_BACKOFF_SECS, MAX_BACKOFF_SECS);
            let next = sleep.saturating_mul(2).min(MAX_BACKOFF_SECS);
            (sleep, next)
        }
    }
}

fn add_backoff_jitter(base: Duration) -> Duration {
    let r = uuid::Uuid::new_v4().as_bytes()[0] as u64; // 0..=255
    let jitter_ms = (base.as_millis() as u64 * r) / 1024; // 0%..~25%
    base + Duration::from_millis(jitter_ms)
}

fn parse_rpc_request(payload: Option<serde_json::Value>) -> Result<RpcRequest, RpcResponse> {
    let Some(p) = payload else {
        return Err(RpcResponse::err("missing RPC request payload"));
    };
    serde_json::from_value::<RpcRequest>(p)
        .map_err(|e| RpcResponse::err(format!("invalid RPC request payload: {}", e)))
}

pub async fn run_agent_loop(initial_cfg: AgentConfig, config_path: PathBuf) {
    let local_policy = initial_cfg.clone();
    let cfg = Arc::new(RwLock::new(initial_cfg));
    let mut backoff_secs = BASE_BACKOFF_SECS;

    loop {
        let snap_cfg = cfg.read().await.clone();
        let report = connect_and_serve(cfg.clone(), &local_policy, &config_path, &snap_cfg).await;
        let outcome = match &report.result {
            Ok(()) => SessionOutcome::CleanEnd,
            Err(e) if e.contains("NODE_REVOKED") || e.contains("403") => SessionOutcome::Revoked,
            Err(_) if report.was_healthy => SessionOutcome::DisconnectedAfterHealthy,
            Err(_) => SessionOutcome::Error,
        };
        let (sleep_secs, next_backoff) = compute_reconnect_backoff(backoff_secs, outcome);
        backoff_secs = next_backoff;
        let sleep_dur = add_backoff_jitter(Duration::from_secs(sleep_secs));

        match report.result {
            Ok(()) => {
                info!(
                    retry_in_ms = sleep_dur.as_millis() as u64,
                    "agent session ended normally; reconnecting soon"
                );
            }
            Err(e) => {
                if outcome == SessionOutcome::Revoked {
                    error!(
                        error = %e,
                        retry_in_sec = sleep_secs,
                        "node credentials were revoked by master; backing off"
                    );
                } else {
                    warn!(
                        error = %e,
                        retry_in_sec = sleep_secs,
                        "agent connection failed"
                    );
                }
            }
        }
        tokio::time::sleep(sleep_dur).await;
    }
}

pub async fn connect_and_serve(
    cfg_lock: Arc<RwLock<AgentConfig>>,
    local_policy: &AgentConfig,
    config_path: &Path,
    cfg: &AgentConfig,
) -> SessionReport {
    let ws_url = match cfg.ws_url() {
        Ok(u) => u,
        Err(e) => {
            return SessionReport {
                result: Err(e),
                was_healthy: false,
            }
        }
    };
    let mut req = match ws_url.as_str().into_client_request() {
        Ok(r) => r,
        Err(e) => {
            return SessionReport {
                result: Err(format!("invalid WS URL {}: {}", ws_url, e)),
                was_healthy: false,
            }
        }
    };

    let auth_val = match HeaderValue::from_str(&format!("Bearer {}", cfg.node_token)) {
        Ok(v) => v,
        Err(e) => {
            return SessionReport {
                result: Err(format!("invalid auth header: {}", e)),
                was_healthy: false,
            }
        }
    };
    let node_id_val = match HeaderValue::from_str(&cfg.node_id) {
        Ok(v) => v,
        Err(e) => {
            return SessionReport {
                result: Err(format!("invalid node ID header: {}", e)),
                was_healthy: false,
            }
        }
    };
    req.headers_mut().insert("Authorization", auth_val);
    req.headers_mut().insert("X-Node-ID", node_id_val);

    info!(url = %ws_url, node_id = %cfg.node_id, "connecting to InfoFlow master");
    let (ws_stream, _resp) =
        match agent_common::ws_connect::connect_ws_happy_eyeballs(req, WS_CONNECT_TIMEOUT).await {
            Ok(pair) => pair,
            Err(e) => {
                return SessionReport {
                    result: Err(e),
                    was_healthy: false,
                }
            }
        };
    let connected_at = Instant::now();
    info!("connected to master WebSocket");

    let (mut ws_write, mut ws_read) = ws_stream.split();
    let (out_tx, mut out_rx) = mpsc::channel::<Envelope>(128);

    // Writer task with periodic WebSocket keepalive Ping frames
    let mut writer_handle = tokio::spawn(async move {
        let mut ping_ticker = tokio::time::interval(WS_PING_INTERVAL);
        ping_ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        // Skip immediate tick
        ping_ticker.tick().await;
        loop {
            tokio::select! {
                maybe_env = out_rx.recv() => {
                    let Some(env) = maybe_env else { break; };
                    if let Ok(text) = serde_json::to_string(&env) {
                        if ws_write.send(Message::Text(text.into())).await.is_err() {
                            break;
                        }
                    }
                }
                _ = ping_ticker.tick() => {
                    if ws_write.send(Message::Ping(Vec::new().into())).await.is_err() {
                        break;
                    }
                }
            }
        }
    });

    // Send hello static host info immediately
    let hello_env = Envelope {
        msg_type: "hello".to_string(),
        id: None,
        payload: serde_json::to_value(collect_host_info()).ok(),
    };
    let _ = out_tx.send(hello_env).await;

    let pty_mgr = Arc::new(PtyManager::new(out_tx.clone()));
    let printer_hub = Arc::new(PrinterHub::new(out_tx.clone()));
    let monitor_runner = Arc::new(MonitorRunner::new(out_tx.clone()));

    let mon_task = {
        let mr = monitor_runner.clone();
        tokio::spawn(async move { mr.run_loop().await })
    };

    let initial_interval_ms = agent_common::protocol::clamp_telemetry_interval_ms(
        cfg.telemetry_interval_sec.clamp(1, 3600).saturating_mul(1000),
    );
    let (telemetry_interval_tx, mut telemetry_interval_rx) = watch::channel(initial_interval_ms);
    let tel_task = {
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let mut collector = TelemetryCollector::new();
            // Short warmup so first delta CPU/net reading is meaningful
            tokio::time::sleep(Duration::from_millis(250)).await;
            let mut current_ms = *telemetry_interval_rx.borrow_and_update();
            let mut ticker = tokio::time::interval(Duration::from_millis(current_ms));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            loop {
                tokio::select! {
                    _ = ticker.tick() => {
                        let snap = collector.collect();
                        let env = Envelope {
                            msg_type: "telemetry".to_string(),
                            id: None,
                            payload: serde_json::to_value(snap).ok(),
                        };
                        if tx.send(env).await.is_err() {
                            break;
                        }
                    }
                    changed = telemetry_interval_rx.changed() => {
                        if changed.is_err() {
                            break;
                        }
                        let next_ms = agent_common::protocol::clamp_telemetry_interval_ms(
                            *telemetry_interval_rx.borrow_and_update(),
                        );
                        if next_ms != current_ms {
                            current_ms = next_ms;
                            ticker = tokio::time::interval(Duration::from_millis(current_ms));
                            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
                        }
                    }
                }
            }
        })
    };

    let update_task = {
        let c_lock = cfg_lock.clone();
        let c_path = config_path.to_path_buf();
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let check_sec = { c_lock.read().await.auto_update_check_sec.max(60) };
            let mut ticker = tokio::time::interval(Duration::from_secs(check_sec));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            // Skip immediate tick so startup stays instant
            ticker.tick().await;
            loop {
                ticker.tick().await;
                let cur = c_lock.read().await.clone();
                if !cur.auto_update {
                    continue;
                }
                if let Err(e) = updater::check_and_apply_latest(&cur, &c_path, &tx).await {
                    warn!(error = %e, "periodic auto-update check failed");
                }
            }
        })
    };

    let result = loop {
        let next_msg = match tokio::time::timeout(WS_IDLE_READ_TIMEOUT, ws_read.next()).await {
            Ok(m) => m,
            Err(_) => {
                break Err(format!(
                    "WebSocket idle read timeout after {}s",
                    WS_IDLE_READ_TIMEOUT.as_secs()
                ));
            }
        };
        match next_msg {
            Some(Ok(Message::Text(text))) => {
                let Ok(env) = serde_json::from_str::<Envelope>(&text) else {
                    debug!("ignoring non-JSON WS message");
                    continue;
                };
                match env.msg_type.as_str() {
                    "welcome" => {
                        if let Some(p) = env.payload {
                            if let Ok(w) = serde_json::from_value::<WelcomePayload>(p) {
                                let allow_terminal =
                                    apply_welcome_policy(&cfg_lock, local_policy, &w).await;
                                if let Some(ms) = w.telemetry_interval_ms.filter(|&v| v > 0) {
                                    let _ = telemetry_interval_tx.send(
                                        agent_common::protocol::clamp_telemetry_interval_ms(ms),
                                    );
                                } else if w.telemetry_interval_sec > 0 {
                                    let _ = telemetry_interval_tx.send(
                                        agent_common::protocol::clamp_telemetry_interval_ms(
                                            w.telemetry_interval_sec.clamp(1, 3600).saturating_mul(1000),
                                        ),
                                    );
                                }
                                if !allow_terminal {
                                    pty_mgr.close_all().await;
                                }
                                monitor_runner.sync(w.monitors).await;
                            }
                        }
                    }
                    "telemetry_control" => {
                        if let Some(p) = env.payload {
                            if let Ok(ctrl) = serde_json::from_value::<TelemetryControlPayload>(p) {
                                if let Some(ms) = ctrl.telemetry_interval_ms.filter(|&v| v > 0) {
                                    let clamped =
                                        agent_common::protocol::clamp_telemetry_interval_ms(ms);
                                    let _ = telemetry_interval_tx.send(clamped);
                                }
                                if let Some(raw_targets) = ctrl.printer_live_targets {
                                    if cfg_lock.read().await.allow_printer_control {
                                        printer_hub.set_live_targets_json(raw_targets).await;
                                    } else {
                                        printer_hub.set_live_targets_json(Vec::new()).await;
                                    }
                                }
                            }
                        }
                    }
                    "config_sync" => {
                        if let Some(p) = env.payload {
                            if let Ok(cs) = serde_json::from_value::<ConfigSyncPayload>(p) {
                                let allow_terminal =
                                    apply_config_sync(&cfg_lock, local_policy, &cs).await;
                                if !allow_terminal {
                                    pty_mgr.close_all().await;
                                }
                            }
                        }
                    }
                    "monitors_sync" => {
                        if let Some(p) = env.payload {
                            if let Some(arr) = p.get("monitors") {
                                if let Ok(specs) = serde_json::from_value::<Vec<MonitorSpec>>(arr.clone()) {
                                    monitor_runner.sync(specs).await;
                                }
                            }
                        }
                    }
                    "request" => {
                        let req_id = env.id.clone().unwrap_or_default();
                        match parse_rpc_request(env.payload) {
                            Ok(rpc_req) => {
                                let tx = out_tx.clone();
                                let c_lock = cfg_lock.clone();
                                let c_path = config_path.to_path_buf();
                                let p_hub = printer_hub.clone();
                                tokio::spawn(async move {
                                    let resp = if rpc_req.op.starts_with("printer_") {
                                        if !c_lock.read().await.allow_printer_control {
                                            RpcResponse::err("printer control disabled on this node")
                                        } else {
                                            p_hub.handle_rpc(&rpc_req.op, rpc_req.payload).await
                                        }
                                    } else {
                                        handle_rpc(rpc_req, c_lock, c_path).await
                                    };
                                    let reply = Envelope {
                                        msg_type: "response".to_string(),
                                        id: Some(req_id),
                                        payload: serde_json::to_value(resp).ok(),
                                    };
                                    let _ = tx.send(reply).await;
                                });
                            }
                            Err(err_resp) => {
                                let reply = Envelope {
                                    msg_type: "response".to_string(),
                                    id: Some(req_id),
                                    payload: serde_json::to_value(err_resp).ok(),
                                };
                                let _ = out_tx.send(reply).await;
                            }
                        }
                    }
                    "pty_open" => {
                        let allowed = cfg_lock.read().await.allow_terminal;
                        if let Some(p) = env.payload {
                            if let Ok(open_req) = serde_json::from_value::<PtyOpenPayload>(p) {
                                if !allowed {
                                    let _ = out_tx
                                        .send(Envelope {
                                            msg_type: "pty_exit".to_string(),
                                            id: None,
                                            payload: Some(json!({
                                                "session_id": open_req.session_id,
                                                "exit_code": -1,
                                                "reason": "terminal disabled on node"
                                            })),
                                        })
                                        .await;
                                } else if let Err(e) = pty_mgr.open(open_req.clone()).await {
                                    let _ = out_tx
                                        .send(Envelope {
                                            msg_type: "pty_exit".to_string(),
                                            id: None,
                                            payload: Some(json!({
                                                "session_id": open_req.session_id,
                                                "exit_code": -1,
                                                "reason": e
                                            })),
                                        })
                                        .await;
                                }
                            }
                        }
                    }
                    "pty_input" => {
                        if !cfg_lock.read().await.allow_terminal {
                            pty_mgr.close_all().await;
                            continue;
                        }
                        if let Some(p) = env.payload {
                            if let Ok(inp) = serde_json::from_value::<PtyInputPayload>(p) {
                                pty_mgr.write(&inp.session_id, &inp.data_b64).await;
                            }
                        }
                    }
                    "pty_resize" => {
                        if !cfg_lock.read().await.allow_terminal {
                            continue;
                        }
                        if let Some(p) = env.payload {
                            if let Ok(rs) = serde_json::from_value::<PtyResizePayload>(p) {
                                pty_mgr.resize(rs).await;
                            }
                        }
                    }
                    "pty_close" => {
                        if let Some(p) = env.payload {
                            if let Ok(cl) = serde_json::from_value::<PtyClosePayload>(p) {
                                pty_mgr.close(&cl.session_id).await;
                            }
                        }
                    }
                    "camera_open" => {
                        let allowed = cfg_lock.read().await.allow_printer_control;
                        if let Some(p) = env.payload {
                            if let Ok(open_req) = serde_json::from_value::<CameraOpenPayload>(p) {
                                if !allowed {
                                    let _ = out_tx
                                        .try_send(Envelope {
                                            msg_type: "camera_exit".to_string(),
                                            id: None,
                                            payload: Some(json!({
                                                "session_id": open_req.session_id,
                                                "reason": "printer control disabled on this node"
                                            })),
                                        });
                                } else if let Err(e) = printer_hub.open_camera_stream(open_req.clone()).await {
                                    let _ = out_tx
                                        .try_send(Envelope {
                                            msg_type: "camera_exit".to_string(),
                                            id: None,
                                            payload: Some(json!({
                                                "session_id": open_req.session_id,
                                                "reason": e
                                            })),
                                        });
                                }
                            }
                        }
                    }
                    "camera_close" => {
                        if let Some(p) = env.payload {
                            if let Ok(cl) = serde_json::from_value::<CameraClosePayload>(p) {
                                printer_hub.close_camera_stream(&cl.session_id).await;
                            }
                        }
                    }
                    "update" => {
                        if let Some(p) = env.payload {
                            if let Ok(cmd) = serde_json::from_value::<UpdateCommandPayload>(p) {
                                let c = cfg_lock.read().await.clone();
                                if !local_policy.auto_update || !c.auto_update {
                                    warn!(
                                        version = %cmd.version,
                                        "rejecting master-pushed update because auto_update is disabled"
                                    );
                                    let _ = out_tx
                                        .send(Envelope {
                                            msg_type: "update_status".to_string(),
                                            id: None,
                                            payload: Some(json!({
                                                "release_id": if cmd.release_id.is_empty() { None } else { Some(cmd.release_id) },
                                                "version": cmd.version,
                                                "stage": "failed",
                                                "message": "auto-update disabled on this node"
                                            })),
                                        })
                                        .await;
                                    continue;
                                }
                                let cp = config_path.to_path_buf();
                                let tx = out_tx.clone();
                                tokio::spawn(async move {
                                    if let Err(e) = updater::perform_update(&c, &cp, cmd, &tx).await {
                                        warn!(error = %e, "update failed");
                                    }
                                });
                            }
                        }
                    }
                    "pong" => {}
                    other => debug!(msg_type = other, "unhandled message from master"),
                }
            }
            Some(Ok(Message::Ping(_))) | Some(Ok(Message::Pong(_))) => {
                // Keepalive traffic received; idle read deadline resets on next iteration.
            }
            Some(Ok(Message::Close(frame))) => {
                let msg = frame
                    .map(|f| format!("closed by master: {} {}", f.code, f.reason))
                    .unwrap_or_else(|| "closed by master".to_string());
                break Err(msg);
            }
            Some(Err(e)) => break Err(format!("WebSocket read error: {}", e)),
            None => break Ok(()),
            _ => {}
        }
    };

    let was_healthy = connected_at.elapsed() >= HEALTHY_SESSION_THRESHOLD;
    tel_task.abort();
    mon_task.abort();
    update_task.abort();
    pty_mgr.close_all().await;
    printer_hub.close_all().await;
    drop(pty_mgr);
    drop(printer_hub);
    drop(monitor_runner);
    let _ = tel_task.await;
    let _ = mon_task.await;
    let _ = update_task.await;
    drop(out_tx);
    if tokio::time::timeout(Duration::from_secs(2), &mut writer_handle)
        .await
        .is_err()
    {
        writer_handle.abort();
        let _ = writer_handle.await;
    }

    SessionReport {
        result,
        was_healthy,
    }
}

pub async fn handle_rpc(
    req: RpcRequest,
    cfg_lock: Arc<RwLock<AgentConfig>>,
    config_path: PathBuf,
) -> RpcResponse {
    let cur = cfg_lock.read().await.clone();
    match req.op.as_str() {
        "exec" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("remote execution disabled on this node");
            }
            let Some(p) = req.payload else {
                return RpcResponse::err("missing exec payload");
            };
            let Ok(exec_req) = serde_json::from_value::<ExecRequestPayload>(p) else {
                return RpcResponse::err("invalid exec payload");
            };
            match run_command(exec_req).await {
                Ok(res) => RpcResponse::success(serde_json::to_value(res).unwrap_or(json!({}))),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_list" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::list_dir(payload)).await
        }
        "file_read" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::read_file(payload)).await
        }
        "file_write" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::write_file(payload)).await
        }
        "file_mkdir" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::mkdir(payload)).await
        }
        "file_rename" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::rename_path(payload)).await
        }
        "file_delete" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            let payload = req.payload;
            run_blocking_rpc(move || files::delete_path(payload)).await
        }
        "process_list" => run_blocking_rpc(process::list_processes).await,
        "process_signal" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("process signaling requires remote exec permission");
            }
            let payload = req.payload;
            run_blocking_rpc(move || process::signal_process(payload)).await
        }
        "service_list" => match process::list_services().await {
            Ok(v) => RpcResponse::success(v),
            Err(e) => RpcResponse::err(e),
        },
        "service_action" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("service control requires remote exec permission");
            }
            match process::control_service(req.payload).await {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "power" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("power actions require remote exec permission");
            }
            let action = req
                .payload
                .as_ref()
                .and_then(|v| v.get("action"))
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_lowercase();
            let exe = std::env::current_exe().ok();
            match action.as_str() {
                "restart_agent" => {
                    tokio::spawn(async move {
                        tokio::time::sleep(Duration::from_millis(400)).await;
                        if let Some(e) = exe {
                            updater::restart_agent_process(&e, &config_path);
                        }
                    });
                    RpcResponse::success(json!({ "status": "restarting" }))
                }
                "reboot" => {
                    tokio::spawn(async {
                        tokio::time::sleep(Duration::from_millis(500)).await;
                        let _ = Command::new("reboot")
                            .spawn()
                            .or_else(|_| Command::new("systemctl").arg("reboot").spawn());
                    });
                    RpcResponse::success(json!({ "status": "rebooting" }))
                }
                "shutdown" => {
                    tokio::spawn(async {
                        tokio::time::sleep(Duration::from_millis(500)).await;
                        let _ = Command::new("poweroff")
                            .spawn()
                            .or_else(|_| Command::new("systemctl").arg("poweroff").spawn());
                    });
                    RpcResponse::success(json!({ "status": "shutting_down" }))
                }
                "uninstall" => {
                    let cp = config_path.clone();
                    tokio::spawn(async move {
                        tokio::time::sleep(Duration::from_millis(500)).await;
                        let _ = std::fs::remove_file(&cp);
                        #[cfg(unix)]
                        if std::env::var_os("INVOCATION_ID").is_some() {
                            // Disable and stop the systemd unit so `Restart=always` does not loop every 5s.
                            let _ = tokio::task::spawn_blocking(|| {
                                let _ = Command::new("systemctl")
                                    .args(["disable", "infoflow-agent"])
                                    .status();
                                let _ = Command::new("systemctl")
                                    .args(["stop", "infoflow-agent"])
                                    .status();
                            })
                            .await;
                        }
                        std::process::exit(0);
                    });
                    RpcResponse::success(json!({ "status": "uninstalling" }))
                }
                other => RpcResponse::err(format!("unsupported power action: {}", other)),
            }
        }
        other => RpcResponse::err(format!("unknown RPC operation: {}", other)),
    }
}

async fn run_blocking_rpc<F>(f: F) -> RpcResponse
where
    F: FnOnce() -> Result<serde_json::Value, String> + Send + 'static,
{
    match tokio::task::spawn_blocking(f).await {
        Ok(Ok(v)) => RpcResponse::success(v),
        Ok(Err(e)) => RpcResponse::err(e),
        Err(e) => RpcResponse::err(format!("blocking task failed: {}", e)),
    }
}

pub async fn apply_welcome_policy(
    cfg_lock: &RwLock<AgentConfig>,
    local_policy: &AgentConfig,
    w: &WelcomePayload,
) -> bool {
    // Local config.toml acts as an immutable capability ceiling:
    // Master can restrict further, never re-enable a locally disabled capability.
    let mut g = cfg_lock.write().await;
    if w.telemetry_interval_sec > 0 {
        g.telemetry_interval_sec = w.telemetry_interval_sec.clamp(1, 3600);
    }
    g.auto_update = local_policy.auto_update && w.auto_update;
    g.allow_remote_exec = local_policy.allow_remote_exec && w.allow_remote_exec;
    g.allow_terminal = local_policy.allow_terminal && w.allow_terminal;
    g.allow_file_manage = local_policy.allow_file_manage && w.allow_file_manage;
    g.allow_terminal
}

pub async fn apply_config_sync(
    cfg_lock: &RwLock<AgentConfig>,
    local_policy: &AgentConfig,
    cs: &ConfigSyncPayload,
) -> bool {
    let mut g = cfg_lock.write().await;
    if let Some(v) = cs.auto_update {
        g.auto_update = local_policy.auto_update && v;
    }
    if let Some(v) = cs.allow_remote_exec {
        g.allow_remote_exec = local_policy.allow_remote_exec && v;
    }
    if let Some(v) = cs.allow_terminal {
        g.allow_terminal = local_policy.allow_terminal && v;
    }
    if let Some(v) = cs.allow_file_manage {
        g.allow_file_manage = local_policy.allow_file_manage && v;
    }
    g.allow_terminal
}

#[cfg(test)]
mod tests {
    use super::*;

    fn test_config(allow_exec: bool, allow_term: bool, auto_update: bool) -> AgentConfig {
        AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "node-1".into(),
            node_token: "ifnd_tok".into(),
            telemetry_interval_sec: 2,
            auto_update,
            auto_update_check_sec: 3600,
            allow_remote_exec: allow_exec,
            allow_terminal: allow_term,
            allow_file_manage: true,
            allow_printer_control: false,
        }
    }

    #[tokio::test]
    async fn test_rpc_power_rejected_when_exec_disabled() {
        let cfg = Arc::new(RwLock::new(test_config(false, false, false)));
        for action in ["restart_agent", "reboot", "shutdown", "uninstall"] {
            let resp = handle_rpc(
                RpcRequest {
                    op: "power".into(),
                    payload: Some(json!({ "action": action })),
                },
                cfg.clone(),
                PathBuf::from("/tmp/config.toml"),
            )
            .await;
            assert!(!resp.ok, "expected power action {} to be rejected", action);
            assert!(
                resp.error
                    .as_deref()
                    .unwrap_or("")
                    .contains("remote exec"),
                "unexpected error for {}: {:?}",
                action,
                resp.error
            );
        }
    }

    #[tokio::test]
    async fn test_config_sync_and_welcome_enforce_local_ceiling() {
        let local_policy = test_config(false, true, false);
        let cfg_lock = RwLock::new(local_policy.clone());

        // Master cannot re-enable locally disabled auto_update or allow_remote_exec,
        // while welcome.telemetry_interval_sec is propagated.
        let term = apply_welcome_policy(
            &cfg_lock,
            &local_policy,
            &WelcomePayload {
                node_id: "node-1".into(),
                telemetry_interval_sec: 5,
                telemetry_interval_ms: None,
                auto_update: true,
                allow_remote_exec: true,
                allow_terminal: true,
                allow_file_manage: true,
                monitors: vec![],
            },
        )
        .await;
        assert!(term);
        {
            let g = cfg_lock.read().await;
            assert!(!g.auto_update);
            assert!(!g.allow_remote_exec);
            assert!(g.allow_terminal);
            assert_eq!(g.telemetry_interval_sec, 5);
        }

        // Master CAN restrict allow_terminal -> false, returning false so active PTYs are closed.
        let term_after = apply_config_sync(
            &cfg_lock,
            &local_policy,
            &ConfigSyncPayload {
                auto_update: Some(true),
                allow_remote_exec: Some(true),
                allow_terminal: Some(false),
                allow_file_manage: None,
            },
        )
        .await;
        assert!(!term_after);
        {
            let g = cfg_lock.read().await;
            assert!(!g.auto_update);
            assert!(!g.allow_remote_exec);
            assert!(!g.allow_terminal);
        }
    }

    #[test]
    fn test_reconnect_backoff_clamping_and_reset() {
        // Revoked must stay at 60s and never be clamped down to 30s.
        let (sleep, next) = compute_reconnect_backoff(1, SessionOutcome::Revoked);
        assert_eq!(sleep, 60);
        assert_eq!(next, 60);
        let (sleep2, next2) = compute_reconnect_backoff(next, SessionOutcome::Revoked);
        assert_eq!(sleep2, 60);
        assert_eq!(next2, 60);

        // Clean session end sleeps 1s and resets next backoff to 1s (not 2s).
        assert_eq!(
            compute_reconnect_backoff(30, SessionOutcome::CleanEnd),
            (1, 1)
        );
        // Healthy session ending with transient error resets backoff to 1s.
        assert_eq!(
            compute_reconnect_backoff(30, SessionOutcome::DisconnectedAfterHealthy),
            (1, 1)
        );

        // Consecutive errors double up to 30s cap.
        let mut cur = 1;
        let expected_sleeps = [1, 2, 4, 8, 16, 30, 30];
        for &exp in &expected_sleeps {
            let (s, nxt) = compute_reconnect_backoff(cur, SessionOutcome::Error);
            assert_eq!(s, exp);
            cur = nxt;
        }
    }

    #[test]
    fn test_parse_rpc_request_returns_error_response_on_malformed() {
        let missing = parse_rpc_request(None).unwrap_err();
        assert!(!missing.ok);
        assert!(missing.error.unwrap_or_default().contains("missing"));

        let malformed = parse_rpc_request(Some(json!({ "wrong": 123 }))).unwrap_err();
        assert!(!malformed.ok);
        assert!(malformed.error.unwrap_or_default().contains("invalid"));

        let valid = parse_rpc_request(Some(json!({ "op": "process_list" }))).unwrap();
        assert_eq!(valid.op, "process_list");
    }
}
