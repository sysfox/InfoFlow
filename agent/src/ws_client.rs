use crate::config::AgentConfig;
use crate::exec::run_command;
use crate::files;
use crate::monitor::MonitorRunner;
use crate::process;
use crate::protocol::{
    ConfigSyncPayload, Envelope, ExecRequestPayload, MonitorSpec, PtyClosePayload, PtyInputPayload,
    PtyOpenPayload, PtyResizePayload, RpcRequest, RpcResponse, UpdateCommandPayload,
    WelcomePayload,
};
use crate::pty::PtyManager;
use crate::telemetry::{collect_host_info, TelemetryCollector};
use crate::updater;
use futures_util::{SinkExt, StreamExt};
use serde_json::json;
use std::path::PathBuf;
use std::process::Command;
use std::sync::Arc;
use std::time::Duration;
use tokio::sync::{mpsc, RwLock};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::HeaderValue;
use tokio_tungstenite::tungstenite::Message;
use tracing::{debug, error, info, warn};

pub async fn run_agent_loop(initial_cfg: AgentConfig, config_path: PathBuf) {
    let local_policy = initial_cfg.clone();
    let cfg = Arc::new(RwLock::new(initial_cfg));
    let mut backoff_secs = 1u64;

    loop {
        let snap_cfg = cfg.read().await.clone();
        match connect_and_serve(cfg.clone(), &local_policy, &config_path, &snap_cfg).await {
            Ok(()) => {
                info!("agent session ended normally; reconnecting soon");
                backoff_secs = 1;
            }
            Err(e) => {
                warn!(error = %e, retry_in_sec = backoff_secs, "agent connection failed");
                if e.contains("NODE_REVOKED") || e.contains("403") {
                    error!("node credentials were revoked by master; stopping retry backoff longer");
                    backoff_secs = 60;
                }
            }
        }
        tokio::time::sleep(Duration::from_secs(backoff_secs)).await;
        backoff_secs = (backoff_secs * 2).min(30);
    }
}

async fn connect_and_serve(
    cfg_lock: Arc<RwLock<AgentConfig>>,
    local_policy: &AgentConfig,
    config_path: &PathBuf,
    cfg: &AgentConfig,
) -> Result<(), String> {
    let ws_url = cfg.ws_url()?;
    let mut req = ws_url
        .as_str()
        .into_client_request()
        .map_err(|e| format!("invalid WS URL {}: {}", ws_url, e))?;

    let auth_val = HeaderValue::from_str(&format!("Bearer {}", cfg.node_token))
        .map_err(|e| format!("invalid auth header: {}", e))?;
    let node_id_val = HeaderValue::from_str(&cfg.node_id)
        .map_err(|e| format!("invalid node ID header: {}", e))?;
    req.headers_mut().insert("Authorization", auth_val);
    req.headers_mut().insert("X-Node-ID", node_id_val);

    info!(url = %ws_url, node_id = %cfg.node_id, "connecting to InfoFlow master");
    let (ws_stream, _resp) = tokio_tungstenite::connect_async(req)
        .await
        .map_err(|e| format!("WebSocket connect error: {}", e))?;
    info!("connected to master WebSocket");

    let (mut ws_write, mut ws_read) = ws_stream.split();
    let (out_tx, mut out_rx) = mpsc::channel::<Envelope>(128);

    // Writer task
    let writer_handle = tokio::spawn(async move {
        while let Some(env) = out_rx.recv().await {
            if let Ok(text) = serde_json::to_string(&env) {
                if ws_write.send(Message::Text(text.into())).await.is_err() {
                    break;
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
    let monitor_runner = Arc::new(MonitorRunner::new(out_tx.clone()));

    let mon_task = {
        let mr = monitor_runner.clone();
        tokio::spawn(async move { mr.run_loop().await })
    };

    let telemetry_interval = cfg.telemetry_interval_sec.max(1);
    let tel_task = {
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let mut collector = TelemetryCollector::new();
            // Short warmup so first delta CPU/net reading is meaningful
            tokio::time::sleep(Duration::from_millis(500)).await;
            let mut ticker = tokio::time::interval(Duration::from_secs(telemetry_interval));
            loop {
                ticker.tick().await;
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
        })
    };

    let update_task = {
        let c_lock = cfg_lock.clone();
        let c_path = config_path.clone();
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let check_sec = { c_lock.read().await.auto_update_check_sec.max(60) };
            let mut ticker = tokio::time::interval(Duration::from_secs(check_sec));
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
        match ws_read.next().await {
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
                                if !allow_terminal {
                                    pty_mgr.close_all().await;
                                }
                                monitor_runner.sync(w.monitors).await;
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
                        if let Some(p) = env.payload {
                            if let Ok(rpc_req) = serde_json::from_value::<RpcRequest>(p) {
                                let tx = out_tx.clone();
                                let c_lock = cfg_lock.clone();
                                let c_path = config_path.clone();
                                tokio::spawn(async move {
                                    let resp = handle_rpc(rpc_req, c_lock, c_path).await;
                                    let reply = Envelope {
                                        msg_type: "response".to_string(),
                                        id: Some(req_id),
                                        payload: serde_json::to_value(resp).ok(),
                                    };
                                    let _ = tx.send(reply).await;
                                });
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
                                let cp = config_path.clone();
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
            Some(Ok(Message::Ping(_))) => {
                // tokio-tungstenite automatically replies with Pong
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

    tel_task.abort();
    mon_task.abort();
    update_task.abort();
    pty_mgr.close_all().await;
    drop(out_tx);
    let _ = writer_handle.await;

    result
}

async fn handle_rpc(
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
            match files::list_dir(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_read" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            match files::read_file(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_write" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            match files::write_file(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_mkdir" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            match files::mkdir(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_rename" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            match files::rename_path(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "file_delete" => {
            if !cur.allow_file_manage {
                return RpcResponse::err("file management disabled on this node");
            }
            match files::delete_path(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "process_list" => match process::list_processes() {
            Ok(v) => RpcResponse::success(v),
            Err(e) => RpcResponse::err(e),
        },
        "process_signal" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("process signaling requires remote exec permission");
            }
            match process::signal_process(req.payload) {
                Ok(v) => RpcResponse::success(v),
                Err(e) => RpcResponse::err(e),
            }
        }
        "service_list" => match process::list_services() {
            Ok(v) => RpcResponse::success(v),
            Err(e) => RpcResponse::err(e),
        },
        "service_action" => {
            if !cur.allow_remote_exec {
                return RpcResponse::err("service control requires remote exec permission");
            }
            match process::control_service(req.payload) {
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
                        let _ = Command::new("reboot").spawn().or_else(|_| Command::new("systemctl").arg("reboot").spawn());
                    });
                    RpcResponse::success(json!({ "status": "rebooting" }))
                }
                "shutdown" => {
                    tokio::spawn(async {
                        tokio::time::sleep(Duration::from_millis(500)).await;
                        let _ = Command::new("poweroff").spawn().or_else(|_| Command::new("systemctl").arg("poweroff").spawn());
                    });
                    RpcResponse::success(json!({ "status": "shutting_down" }))
                }
                "uninstall" => {
                    let cp = config_path.clone();
                    tokio::spawn(async move {
                        tokio::time::sleep(Duration::from_millis(500)).await;
                        let _ = std::fs::remove_file(&cp);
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

async fn apply_welcome_policy(
    cfg_lock: &RwLock<AgentConfig>,
    local_policy: &AgentConfig,
    w: &WelcomePayload,
) -> bool {
    // Local config.toml acts as an immutable capability ceiling:
    // Master can restrict further, never re-enable a locally disabled capability.
    let mut g = cfg_lock.write().await;
    g.auto_update = local_policy.auto_update && w.auto_update;
    g.allow_remote_exec = local_policy.allow_remote_exec && w.allow_remote_exec;
    g.allow_terminal = local_policy.allow_terminal && w.allow_terminal;
    g.allow_file_manage = local_policy.allow_file_manage && w.allow_file_manage;
    g.allow_terminal
}

async fn apply_config_sync(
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

        // Master cannot re-enable locally disabled auto_update or allow_remote_exec.
        let term = apply_welcome_policy(
            &cfg_lock,
            &local_policy,
            &WelcomePayload {
                node_id: "node-1".into(),
                telemetry_interval_sec: 5,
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
}
