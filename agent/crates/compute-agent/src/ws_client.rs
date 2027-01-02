use crate::conda_ops;
use crate::config::ComputeAgentConfig;
use crate::executor::{self, JobDispatchPayload, JobExecutor};
use crate::files;
use crate::gc::{self, GcPolicy};
use crate::telemetry::{self, ComputeTelemetryCollector};
use crate::updater;
use agent_common::protocol::{
    clamp_telemetry_interval_ms, CameraClosePayload, CameraOpenPayload, Envelope, RpcRequest,
    RpcResponse, TelemetryControlPayload, UpdateCommandPayload,
};
use printer_kit::hub::PrinterHub;
use futures_util::{SinkExt, StreamExt};
use serde::Deserialize;
use serde_json::json;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;
use tokio::sync::{mpsc, watch, Notify, RwLock};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::HeaderValue;
use tokio_tungstenite::tungstenite::Message;
use tracing::{debug, info, warn};

const WS_CONNECT_TIMEOUT: Duration = Duration::from_secs(15);
const WS_PING_INTERVAL: Duration = Duration::from_secs(20);
const WS_IDLE_READ_TIMEOUT: Duration = Duration::from_secs(70);
const GC_INTERVAL: Duration = Duration::from_secs(3600);
const CAPABILITIES_RESCAN_INTERVAL: Duration = Duration::from_secs(60);

pub fn capabilities_fingerprint(caps: &agent_common::protocol::ComputeCapabilities) -> String {
    let gpu_ids: Vec<(i32, &str)> = caps
        .gpus
        .iter()
        .map(|g| (g.index, g.name.as_str()))
        .collect();
    serde_json::to_string(&json!({
        "conda_available": caps.conda_available,
        "conda_bin": caps.conda_bin,
        "cuda_version": caps.cuda_version,
        "os_family": caps.os_family,
        "has_desktop": caps.has_desktop,
        "agent_platform": caps.agent_platform,
        "slicer": caps.slicer,
        "s3_transfer": caps.s3_transfer,
        "gpus": gpu_ids,
        "envs": caps.envs,
    }))
    .unwrap_or_default()
}

#[derive(Debug, Deserialize)]
struct BundleReceivePayload {
    bundle_id: String,
    workspace_id: String,
    #[serde(default)]
    ext: String,
    #[serde(default)]
    max_bytes: u64,
    transfer_url: String,
}

#[derive(Debug, Deserialize)]
struct ArtifactStreamPayload {
    job_id: String,
    workspace_id: String,
    #[serde(default)]
    path: String,
    #[serde(default = "default_output_subdir")]
    output_subdir: String,
    #[serde(default)]
    mode: String,
    #[serde(default)]
    max_bytes: u64,
    #[serde(default)]
    ticket: String,
    transfer_url: String,
    #[serde(default)]
    task_dir: String,
}

fn default_output_subdir() -> String {
    "outputs".to_string()
}

fn default_one_u32() -> u32 {
    1
}

#[derive(Debug, Deserialize)]
struct ArchiveArtifactsPayload {
    job_id: String,
    #[serde(default)]
    workspace_id: String,
    #[serde(default = "default_output_subdir")]
    output_subdir: String,
    #[serde(default)]
    task_dir: String,
    #[serde(default)]
    batch_index: u32,
    #[serde(default = "default_one_u32")]
    #[allow(dead_code)]
    total_batches: u32,
    #[serde(default)]
    files: Vec<files::ArchiveArtifactFile>,
}

pub struct ComputeRuntime {
    pub cfg: Arc<RwLock<ComputeAgentConfig>>,
    pub config_path: PathBuf,
    pub executor: JobExecutor,
    pub envs: Arc<RwLock<Vec<agent_common::protocol::ComputeEnvPreset>>>,
    pub last_caps_fp: Arc<RwLock<String>>,
    pub connected: Arc<RwLock<bool>>,
    pub out_tx: Arc<RwLock<Option<mpsc::Sender<Envelope>>>>,
    pub config_changed: Arc<Notify>,
    pub update_state: Arc<RwLock<updater::LocalUpdateState>>,
    pub slicer_install: Arc<RwLock<crate::slicer::SlicerInstallState>>,
    pub conda_ops: conda_ops::CondaOpManager,
    pub local_allow_printer_control: Arc<RwLock<bool>>,
}

impl ComputeRuntime {
    pub fn new(cfg: ComputeAgentConfig, config_path: PathBuf) -> Self {
        let local_allow_printer_control = Arc::new(RwLock::new(cfg.allow_printer_control));
        let envs = Arc::new(RwLock::new(crate::env_probe::detect_environments_with_config(
            Some(&cfg.data_root_path()),
            &cfg.env_read_only_overrides,
            &cfg.env_name_overrides,
        )));
        let cfg_lock = Arc::new(RwLock::new(cfg));
        let executor = JobExecutor::new(cfg_lock.clone(), envs.clone());
        Self {
            cfg: cfg_lock,
            config_path,
            executor,
            envs,
            last_caps_fp: Arc::new(RwLock::new(String::new())),
            connected: Arc::new(RwLock::new(false)),
            out_tx: Arc::new(RwLock::new(None)),
            config_changed: Arc::new(Notify::new()),
            update_state: Arc::new(RwLock::new(updater::LocalUpdateState::default())),
            slicer_install: Arc::new(RwLock::new(crate::slicer::SlicerInstallState::default())),
            conda_ops: conda_ops::CondaOpManager::new(),
            local_allow_printer_control,
        }
    }

    /// Effective local capability ceiling for 3D printer control.
    /// Remote sync messages may only restrict further, never enable above this value.
    pub async fn effective_allow_printer_control(&self) -> bool {
        *self.local_allow_printer_control.read().await && self.cfg.read().await.allow_printer_control
    }

    pub fn notify_config_changed(&self) {
        self.config_changed.notify_waiters();
    }

    pub async fn rescan_capabilities(&self) -> agent_common::protocol::ComputeCapabilities {
        let (data_root, orca_bin, overrides, name_overrides) = {
            let g = self.cfg.read().await;
            (
                g.data_root_path(),
                g.orca_slicer_bin.clone(),
                g.env_read_only_overrides.clone(),
                g.env_name_overrides.clone(),
            )
        };
        let caps = tokio::task::spawn_blocking(move || {
            telemetry::collect_capabilities(&data_root, &orca_bin, &overrides, &name_overrides)
        })
        .await
        .unwrap_or_default();
        *self.envs.write().await = caps.envs.clone();
        *self.last_caps_fp.write().await = capabilities_fingerprint(&caps);
        if let Some(tx) = self.out_tx.read().await.clone() {
            let _ = tx
                .send(Envelope {
                    msg_type: "compute.capabilities".to_string(),
                    id: None,
                    payload: serde_json::to_value(&caps).ok(),
                })
                .await;
        }
        caps
    }

    pub async fn rescan_envs(&self) -> Vec<agent_common::protocol::ComputeEnvPreset> {
        self.rescan_capabilities().await.envs
    }

    pub async fn push_capabilities(&self) {
        let _ = self.rescan_capabilities().await;
    }

    pub async fn push_config_report(&self) {
        let tx = self.out_tx.read().await.clone();
        let Some(tx) = tx else { return };
        let report = self.cfg.read().await.to_report();
        let _ = tx
            .send(Envelope {
                msg_type: "compute.config".to_string(),
                id: None,
                payload: serde_json::to_value(report).ok(),
            })
            .await;
    }

    pub async fn set_paused(&self, paused: bool) -> Result<(), String> {
        {
            let mut g = self.cfg.write().await;
            g.paused = paused;
            g.save_atomic(&self.config_path)?;
        }
        self.push_config_report().await;
        Ok(())
    }

    pub async fn trigger_gc(&self) -> gc::GcReport {
        let (data_root, retention, watermark) = {
            let g = self.cfg.read().await;
            (
                g.data_root_path(),
                g.gc_retention_days,
                g.gc_disk_high_watermark_pct,
            )
        };
        let active = self.executor.active_job_ids().await;
        let policy = GcPolicy::from_config(retention, watermark);
        let report = tokio::task::spawn_blocking(move || gc::run_gc_pass(&data_root, &policy, &active))
            .await
            .unwrap_or_default();

        if let Some(tx) = self.out_tx.read().await.clone() {
            let _ = tx
                .send(Envelope {
                    msg_type: "compute.gc_report".to_string(),
                    id: None,
                    payload: serde_json::to_value(&report).ok(),
                })
                .await;
        }
        report
    }
}

pub async fn run_agent_loop(rt: Arc<ComputeRuntime>) {
    let mut backoff_secs = 1u64;
    loop {
        let cfg = rt.cfg.read().await.clone();
        if !cfg.is_enrolled() {
            *rt.connected.write().await = false;
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(3)) => {}
                _ = rt.config_changed.notified() => {}
            }
            continue;
        }

        let res = connect_and_serve(rt.clone(), &cfg).await;
        *rt.connected.write().await = false;
        *rt.out_tx.write().await = None;

        match res {
            Ok(()) => {
                backoff_secs = 1;
                info!("compute agent session closed cleanly; reconnecting");
                continue;
            }
            Err(e) => {
                if e.contains("NODE_REVOKED") || e.contains("403") {
                    backoff_secs = 60;
                } else {
                    backoff_secs = (backoff_secs * 2).min(30);
                }
                warn!(error = %e, retry_in_sec = backoff_secs, "compute agent WS disconnected");
                rt.executor
                    .push_agent_log(format!("WS disconnected: {}", e))
                    .await;
            }
        }
        let jitter = (uuid::Uuid::new_v4().as_bytes()[0] as u64 * 1000) / 1024;
        tokio::select! {
            _ = tokio::time::sleep(Duration::from_secs(backoff_secs) + Duration::from_millis(jitter)) => {}
            _ = rt.config_changed.notified() => {
                backoff_secs = 1;
            }
        }
    }
}

async fn connect_and_serve(rt: Arc<ComputeRuntime>, cfg: &ComputeAgentConfig) -> Result<(), String> {
    let ws_url = cfg.ws_url()?;
    let mut req = ws_url
        .as_str()
        .into_client_request()
        .map_err(|e| format!("invalid WS URL: {}", e))?;
    req.headers_mut().insert(
        "Authorization",
        HeaderValue::from_str(&format!("Bearer {}", cfg.node_token))
            .map_err(|e| e.to_string())?,
    );
    req.headers_mut().insert(
        "X-Node-ID",
        HeaderValue::from_str(&cfg.node_id).map_err(|e| e.to_string())?,
    );

    info!(url = %ws_url, node_id = %cfg.node_id, "connecting compute agent");
    let (ws_stream, _) =
        agent_common::ws_connect::connect_ws_happy_eyeballs(req, WS_CONNECT_TIMEOUT).await?;

    *rt.connected.write().await = true;
    rt.executor.push_agent_log("connected to InfoFlow master").await;

    let (mut ws_write, mut ws_read) = ws_stream.split();
    let (out_tx, mut out_rx) = mpsc::channel::<Envelope>(256);
    *rt.out_tx.write().await = Some(out_tx.clone());
    let printer_hub = Arc::new(PrinterHub::new(out_tx.clone()));
    let remote_allow_printer_control = Arc::new(std::sync::atomic::AtomicBool::new(true));

    let mut writer = tokio::spawn(async move {
        let mut ping = tokio::time::interval(WS_PING_INTERVAL);
        ping.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        ping.tick().await;
        loop {
            tokio::select! {
                maybe_env = out_rx.recv() => {
                    let Some(env) = maybe_env else { break };
                    if let Ok(text) = serde_json::to_string(&env) {
                        if ws_write.send(Message::Text(text.into())).await.is_err() {
                            break;
                        }
                    }
                }
                _ = ping.tick() => {
                    if ws_write.send(Message::Ping(Vec::new().into())).await.is_err() {
                        break;
                    }
                }
            }
        }
    });

    // Send hello, config mirror, and active job sync_state immediately; probe capabilities off the read loop.
    let data_root = cfg.data_root_path();
    let _ = out_tx
        .send(Envelope {
            msg_type: "hello".to_string(),
            id: None,
            payload: serde_json::to_value(telemetry::collect_host_info(&data_root)).ok(),
        })
        .await;
    let caps_task = {
        let rt_c = rt.clone();
        tokio::spawn(async move {
            let _ = rt_c.rescan_capabilities().await;
        })
    };
    let env_watch_task = {
        let rt_c = rt.clone();
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(CAPABILITIES_RESCAN_INTERVAL);
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            ticker.tick().await;
            loop {
                ticker.tick().await;
                let (data_root, orca_bin, overrides, name_overrides) = {
                    let g = rt_c.cfg.read().await;
                    (
                        g.data_root_path(),
                        g.orca_slicer_bin.clone(),
                        g.env_read_only_overrides.clone(),
                        g.env_name_overrides.clone(),
                    )
                };
                let caps = tokio::task::spawn_blocking(move || {
                    telemetry::collect_capabilities(
                        &data_root,
                        &orca_bin,
                        &overrides,
                        &name_overrides,
                    )
                })
                .await
                .unwrap_or_default();
                *rt_c.envs.write().await = caps.envs.clone();
                let fp = capabilities_fingerprint(&caps);
                let changed = {
                    let cur = rt_c.last_caps_fp.read().await;
                    *cur != fp
                };
                if changed {
                    *rt_c.last_caps_fp.write().await = fp;
                    let _ = tx
                        .send(Envelope {
                            msg_type: "compute.capabilities".to_string(),
                            id: None,
                            payload: serde_json::to_value(caps).ok(),
                        })
                        .await;
                }
            }
        })
    };
    rt.push_config_report().await;
    let sync_payload = rt.executor.sync_state_payload().await;
    let _ = out_tx
        .send(Envelope {
            msg_type: "compute.sync_state".to_string(),
            id: None,
            payload: Some(sync_payload),
        })
        .await;

    let initial_ms = clamp_telemetry_interval_ms(
        cfg.telemetry_interval_sec.clamp(1, 3600).saturating_mul(1000),
    );
    let (interval_tx, mut interval_rx) = watch::channel(initial_ms);
    let gpu_sampler = crate::gpu::GpuSampler::new();
    let gpu_sampler_cleanup = gpu_sampler.clone();
    let tel_task = {
        let rt_c = rt.clone();
        let tx = out_tx.clone();
        let collector = Arc::new(std::sync::Mutex::new(
            ComputeTelemetryCollector::with_gpu_sampler(data_root.clone(), gpu_sampler),
        ));
        tokio::spawn(async move {
            let mut cur_ms = *interval_rx.borrow_and_update();
            let mut ticker = tokio::time::interval(Duration::from_millis(cur_ms));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            loop {
                tokio::select! {
                    _ = ticker.tick() => {
                        let root = rt_c.cfg.read().await.data_root_path();
                        let col = collector.clone();
                        let iv = cur_ms;
                        let snap = tokio::task::spawn_blocking(move || {
                            let mut g = col.lock().unwrap_or_else(|e| e.into_inner());
                            g.set_data_root(root);
                            g.collect_with_interval(iv)
                        })
                        .await;
                        if let Ok(s) = snap {
                            if tx
                                .send(Envelope {
                                    msg_type: "telemetry".to_string(),
                                    id: None,
                                    payload: serde_json::to_value(s).ok(),
                                })
                                .await
                                .is_err()
                            {
                                break;
                            }
                        }
                    }
                    changed = interval_rx.changed() => {
                        if changed.is_err() {
                            break;
                        }
                        let next_ms = clamp_telemetry_interval_ms(*interval_rx.borrow_and_update());
                        if next_ms != cur_ms {
                            cur_ms = next_ms;
                            ticker = tokio::time::interval(Duration::from_millis(cur_ms));
                            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
                            let col = collector.clone();
                            let _ = tokio::task::spawn_blocking(move || {
                                let g = col.lock().unwrap_or_else(|e| e.into_inner());
                                g.gpu_sampler().set_interval_ms(next_ms);
                            })
                            .await;
                        }
                    }
                }
            }
        })
    };

    let gc_task = {
        let rt_c = rt.clone();
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(GC_INTERVAL);
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            loop {
                ticker.tick().await;
                let report = rt_c.trigger_gc().await;
                if !report.purged_job_ids.is_empty() {
                    info!(count = report.purged_job_ids.len(), "compute GC purged finished jobs");
                }
            }
        })
    };

    let update_task = {
        let rt_c = rt.clone();
        let tx = out_tx.clone();
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(Duration::from_secs(
                rt_c.cfg.read().await.auto_update_check_sec.max(60),
            ));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            ticker.tick().await;
            loop {
                ticker.tick().await;
                let cur = rt_c.cfg.read().await.clone();
                if cur.auto_update {
                    if let Err(e) = updater::check_and_apply_latest(
                        &cur,
                        &rt_c.config_path,
                        &tx,
                        Some(&rt_c.update_state),
                    )
                    .await
                    {
                        warn!(error = %e, "compute auto-update check failed");
                    }
                }
            }
        })
    };

    let result = loop {
        let next_msg = tokio::select! {
            _ = rt.config_changed.notified() => {
                info!("compute agent config changed; reconnecting WS session");
                break Ok(());
            }
            res = tokio::time::timeout(WS_IDLE_READ_TIMEOUT, ws_read.next()) => {
                match res {
                    Ok(m) => m,
                    Err(_) => break Err("WebSocket idle read timeout".to_string()),
                }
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
                            if let Some(ms) = p.get("telemetry_interval_ms").and_then(|v| v.as_u64()).filter(|&v| v > 0) {
                                let _ = interval_tx.send(clamp_telemetry_interval_ms(ms));
                            } else if let Some(sec) = p.get("telemetry_interval_sec").and_then(|v| v.as_u64()).filter(|&v| v > 0) {
                                let _ = interval_tx.send(clamp_telemetry_interval_ms(
                                    sec.clamp(1, 3600).saturating_mul(1000),
                                ));
                            }
                            if let Some(ap) = p.get("allow_printer_control").and_then(|v| v.as_bool()) {
                                // Remote welcome may only restrict, never elevate above local ceiling.
                                remote_allow_printer_control.store(ap, std::sync::atomic::Ordering::Release);
                                if !ap {
                                    printer_hub.stop_active_streams().await;
                                }
                            }
                        }
                    }
                    "telemetry_control" => {
                        if let Some(p) = env.payload {
                            if let Ok(ctrl) = serde_json::from_value::<TelemetryControlPayload>(p) {
                                if let Some(ms) = ctrl.telemetry_interval_ms.filter(|&v| v > 0) {
                                    let _ = interval_tx.send(clamp_telemetry_interval_ms(ms));
                                }
                                if let Some(raw_targets) = ctrl.printer_live_targets {
                                    let allowed = rt.effective_allow_printer_control().await
                                        && remote_allow_printer_control.load(std::sync::atomic::Ordering::Acquire);
                                    if allowed {
                                        printer_hub.set_live_targets_json(raw_targets).await;
                                    } else {
                                        printer_hub.set_live_targets_json(Vec::new()).await;
                                    }
                                }
                            }
                        }
                    }
                    "compute.bundle_receive" => {
                        if let Some(p) = env.payload {
                            if let Ok(req) = serde_json::from_value::<BundleReceivePayload>(p) {
                                let rt_c = rt.clone();
                                let tx = out_tx.clone();
                                tokio::spawn(async move {
                                    handle_bundle_receive(rt_c, req, tx).await;
                                });
                            }
                        }
                    }
                    "compute.artifact_stream" => {
                        if let Some(p) = env.payload {
                            if let Ok(req) = serde_json::from_value::<ArtifactStreamPayload>(p) {
                                let rt_c = rt.clone();
                                let tx = out_tx.clone();
                                tokio::spawn(async move {
                                    handle_artifact_stream(rt_c, req, tx).await;
                                });
                            }
                        }
                    }
                    "compute.archive_artifacts" => {
                        if let Some(p) = env.payload {
                            if let Ok(req) = serde_json::from_value::<ArchiveArtifactsPayload>(p) {
                                let rt_c = rt.clone();
                                let tx = out_tx.clone();
                                tokio::spawn(async move {
                                    handle_archive_artifacts(rt_c, req, tx).await;
                                });
                            }
                        }
                    }
                    "compute.job_dispatch" => {
                        if let Some(p) = env.payload {
                            if let Ok(job) = serde_json::from_value::<JobDispatchPayload>(p) {
                                rt.executor.dispatch_job(job, out_tx.clone()).await;
                            }
                        }
                    }
                    "compute.job_cancel" => {
                        if let Some(p) = env.payload {
                            if let Some(job_id) = p.get("job_id").and_then(|v| v.as_str()) {
                                let rt_c = rt.clone();
                                let jid = job_id.to_string();
                                tokio::spawn(async move {
                                    let _ = rt_c.executor.cancel_job(&jid).await;
                                });
                            }
                        }
                    }
                    "request" => {
                        let req_id = env.id.clone().unwrap_or_default();
                        let tx = out_tx.clone();
                        let rt_c = rt.clone();
                        let p_hub = printer_hub.clone();
                        let remote_ap = remote_allow_printer_control.clone();
                        tokio::spawn(async move {
                            let resp = match env.payload.and_then(|v| serde_json::from_value::<RpcRequest>(v).ok()) {
                                Some(rpc) if rpc.op.starts_with("printer_") => {
                                    let allowed = rt_c.effective_allow_printer_control().await
                                        && remote_ap.load(std::sync::atomic::Ordering::Acquire);
                                    if !allowed {
                                        RpcResponse::err("printer control disabled on this node")
                                    } else {
                                        p_hub.handle_rpc(&rpc.op, rpc.payload).await
                                    }
                                }
                                Some(rpc) => handle_rpc(rt_c, rpc).await,
                                None => RpcResponse::err("invalid RPC request"),
                            };
                            let _ = tx
                                .send(Envelope {
                                    msg_type: "response".to_string(),
                                    id: Some(req_id),
                                    payload: serde_json::to_value(resp).ok(),
                                })
                                .await;
                        });
                    }
                    "camera_open" => {
                        let allowed = rt.effective_allow_printer_control().await
                            && remote_allow_printer_control.load(std::sync::atomic::Ordering::Acquire);
                        if let Some(p) = env.payload {
                            if let Ok(open_req) = serde_json::from_value::<CameraOpenPayload>(p) {
                                if !allowed {
                                    let _ = out_tx.try_send(Envelope {
                                        msg_type: "camera_exit".to_string(),
                                        id: None,
                                        payload: Some(json!({
                                            "session_id": open_req.session_id,
                                            "reason": "printer control disabled on this node"
                                        })),
                                    });
                                } else if let Err(e) = printer_hub.open_camera_stream(open_req.clone()).await {
                                    let _ = out_tx.try_send(Envelope {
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
                                let cur = rt.cfg.read().await.clone();
                                let cp = rt.config_path.clone();
                                let tx = out_tx.clone();
                                let state = rt.update_state.clone();
                                tokio::spawn(async move {
                                    if let Err(e) = updater::perform_update_with_options(
                                        &cur,
                                        &cp,
                                        cmd,
                                        Some(&tx),
                                        Some(&state),
                                        false,
                                        "remote",
                                    )
                                    .await
                                    {
                                        warn!(error = %e, "compute update failed");
                                    }
                                });
                            }
                        }
                    }
                    "config_sync" => {
                        if let Some(p) = env.payload {
                            let mut stop_printers = false;
                            let changed = {
                                let mut g = rt.cfg.write().await;
                                let mut dirty = false;
                                // Local ceiling rule: remote config_sync may only disable auto_update, never enable it.
                                if let Some(au) = p.get("auto_update").and_then(|v| v.as_bool()) {
                                    if !au && g.auto_update {
                                        g.auto_update = false;
                                        dirty = true;
                                    }
                                }
                                // Local ceiling rule: remote config_sync may only restrict printer control,
                                // never enable above the local config ceiling (and never persists over local config).
                                if let Some(ap) = p.get("allow_printer_control").and_then(|v| v.as_bool()) {
                                    remote_allow_printer_control.store(ap, std::sync::atomic::Ordering::Release);
                                    if !ap {
                                        stop_printers = true;
                                    }
                                }
                                if dirty {
                                    g.normalize();
                                    if let Err(e) = g.save_atomic(&rt.config_path) {
                                        warn!(error = %e, "failed to save config after config_sync");
                                    }
                                }
                                dirty
                            };
                            if stop_printers {
                                printer_hub.stop_active_streams().await;
                            }
                            if changed {
                                rt.push_config_report().await;
                            }
                        }
                    }
                    "pong" => {}
                    other => debug!(msg_type = other, "unhandled compute WS message"),
                }
            }
            Some(Ok(Message::Ping(_))) | Some(Ok(Message::Pong(_))) => {}
            Some(Ok(Message::Close(f))) => {
                break Err(f
                    .map(|fr| format!("closed: {} {}", fr.code, fr.reason))
                    .unwrap_or_else(|| "closed by master".to_string()));
            }
            Some(Err(e)) => break Err(format!("WebSocket read error: {}", e)),
            None => break Ok(()),
            _ => {}
        }
    };

    caps_task.abort();
    env_watch_task.abort();
    tel_task.abort();
    gc_task.abort();
    update_task.abort();
    printer_hub.close_all().await;
    drop(printer_hub);
    let _ = tokio::task::spawn_blocking(move || gpu_sampler_cleanup.stop()).await;
    drop(out_tx);
    let _ = tokio::time::timeout(Duration::from_secs(2), &mut writer).await;
    result
}

fn clamp_bundle_max_bytes(requested: u64, max_bundle_mb: i64) -> u64 {
    let local_limit = (max_bundle_mb.max(1) as u64).saturating_mul(1024 * 1024);
    if requested > 0 {
        requested.min(local_limit)
    } else {
        local_limit
    }
}

async fn handle_bundle_receive(
    rt: Arc<ComputeRuntime>,
    req: BundleReceivePayload,
    out_tx: mpsc::Sender<Envelope>,
) {
    if !executor::is_safe_id(&req.workspace_id) || !executor::is_safe_id(&req.bundle_id) {
        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.bundle_ack".to_string(),
                id: None,
                payload: Some(json!({
                    "bundle_id": req.bundle_id,
                    "ok": false,
                    "error": "invalid workspace_id or bundle_id"
                })),
            })
            .await;
        return;
    }

    let cfg = rt.cfg.read().await.clone();
    let full_url = match resolve_and_validate_transfer_url(&cfg.master_url, &req.transfer_url) {
        Ok(u) => u,
        Err(e) => {
            let _ = out_tx
                .send(Envelope {
                    msg_type: "compute.bundle_ack".to_string(),
                    id: None,
                    payload: Some(json!({
                        "bundle_id": req.bundle_id,
                        "ok": false,
                        "error": e,
                    })),
                })
                .await;
            return;
        }
    };
    let ext = match req.ext.to_ascii_lowercase().as_str() {
        ".tar.gz" => ".tar.gz",
        ".tgz" => ".tgz",
        ".tar" => ".tar",
        _ => ".zip",
    };
    let cache_dir = cfg
        .workspace_root(&req.workspace_id)
        .join("cache")
        .join("bundles");
    let tmp_dest = cache_dir.join(format!("incoming-{}{}", req.bundle_id, ext));
    let max_bytes = clamp_bundle_max_bytes(req.max_bytes, cfg.max_bundle_mb);

    let dl = files::download_bundle_streaming(
        &full_url,
        &cfg.node_id,
        Some(&cfg.node_token),
        "",
        &tmp_dest,
        max_bytes,
    )
    .await;

    match dl {
        Ok((sha_hex, size_bytes)) => {
            let final_path = cache_dir.join(format!("{}{}", sha_hex, ext));
            if let Err(e) = std::fs::rename(&tmp_dest, &final_path) {
                let _ = std::fs::remove_file(&tmp_dest);
                let _ = out_tx
                    .send(Envelope {
                        msg_type: "compute.bundle_ack".to_string(),
                        id: None,
                        payload: Some(json!({
                            "bundle_id": req.bundle_id,
                            "ok": false,
                            "error": format!("failed to store bundle: {}", e),
                        })),
                    })
                    .await;
                return;
            }
            let expires_at =
                chrono::Utc::now() + chrono::Duration::days(cfg.gc_retention_days.max(1) as i64);
            let _ = out_tx
                .send(Envelope {
                    msg_type: "compute.bundle_ack".to_string(),
                    id: None,
                    payload: Some(json!({
                        "bundle_id": req.bundle_id,
                        "ok": true,
                        "sha256": sha_hex,
                        "size_bytes": size_bytes,
                        "expires_at": expires_at.to_rfc3339(),
                    })),
                })
                .await;
        }
        Err(err) => {
            let _ = std::fs::remove_file(&tmp_dest);
            let _ = out_tx
                .send(Envelope {
                    msg_type: "compute.bundle_ack".to_string(),
                    id: None,
                    payload: Some(json!({
                        "bundle_id": req.bundle_id,
                        "ok": false,
                        "error": err,
                    })),
                })
                .await;
        }
    }
}

fn extract_transfer_ticket(explicit: &str, transfer_url: &str) -> String {
    let trimmed = explicit.trim();
    if !trimmed.is_empty() {
        return trimmed.to_string();
    }
    let path = transfer_url.split('?').next().unwrap_or(transfer_url);
    path.trim_end_matches('/')
        .rsplit('/')
        .next()
        .unwrap_or("")
        .to_string()
}

async fn send_artifact_error(
    out_tx: &mpsc::Sender<Envelope>,
    ticket: &str,
    transfer_url: &str,
    job_id: &str,
    error: &str,
) {
    let ticket_val = extract_transfer_ticket(ticket, transfer_url);
    if ticket_val.is_empty() {
        return;
    }
    let _ = out_tx
        .send(Envelope {
            msg_type: "compute.artifact_error".to_string(),
            id: None,
            payload: Some(json!({
                "ticket": ticket_val,
                "job_id": job_id,
                "error": error,
            })),
        })
        .await;
}

async fn handle_artifact_stream(
    rt: Arc<ComputeRuntime>,
    req: ArtifactStreamPayload,
    out_tx: mpsc::Sender<Envelope>,
) {
    if !executor::is_safe_id(&req.workspace_id) || !executor::is_safe_id(&req.job_id) {
        send_artifact_error(
            &out_tx,
            &req.ticket,
            &req.transfer_url,
            &req.job_id,
            "invalid workspace_id or job_id",
        )
        .await;
        return;
    }
    let cfg = rt.cfg.read().await.clone();
    let full_url = match resolve_and_validate_transfer_url(&cfg.master_url, &req.transfer_url) {
        Ok(u) => u,
        Err(e) => {
            warn!(job_id = %req.job_id, error = %e, "refusing cross-origin artifact upload");
            send_artifact_error(&out_tx, &req.ticket, &req.transfer_url, &req.job_id, &e).await;
            return;
        }
    };
    let out_sub = files::validate_safe_rel_path(&req.output_subdir, true)
        .ok()
        .filter(|p| !p.as_os_str().is_empty())
        .unwrap_or_else(|| PathBuf::from("outputs"));
    let job_root = match JobExecutor::resolve_job_dir(
        &cfg.data_root_path(),
        &req.workspace_id,
        &req.job_id,
        &req.task_dir,
    ) {
        Ok(p) => p,
        Err(e) => {
            send_artifact_error(&out_tx, &req.ticket, &req.transfer_url, &req.job_id, &e).await;
            return;
        }
    };
    let outputs_dir = job_root.join(out_sub);
    let as_zip = req.mode.eq_ignore_ascii_case("archive");

    if let Err(e) = files::stream_artifact_upload(
        &full_url,
        &cfg.node_id,
        Some(&cfg.node_token),
        &outputs_dir,
        &req.path,
        as_zip,
        req.max_bytes,
    )
    .await
    {
        warn!(job_id = %req.job_id, error = %e, "artifact upload failed");
        send_artifact_error(&out_tx, &req.ticket, &req.transfer_url, &req.job_id, &e).await;
    }
}

async fn emit_archive_ack(
    out_tx: &mpsc::Sender<Envelope>,
    job_id: &str,
    batch_index: u32,
    ok: bool,
    uploaded_files: usize,
    error: String,
    failed_files: Vec<files::ArchiveFailedFile>,
) {
    let _ = out_tx
        .send(Envelope {
            msg_type: "compute.archive_artifacts_ack".to_string(),
            id: None,
            payload: Some(json!({
                "job_id": job_id,
                "batch_index": batch_index,
                "ok": ok,
                "uploaded_files": uploaded_files,
                "error": error,
                "failed_files": failed_files,
            })),
        })
        .await;
}

async fn handle_archive_artifacts(
    rt: Arc<ComputeRuntime>,
    req: ArchiveArtifactsPayload,
    out_tx: mpsc::Sender<Envelope>,
) {
    handle_archive_artifacts_with_options(
        rt,
        req,
        out_tx,
        files::DEFAULT_ARCHIVE_CONCURRENCY,
        files::DEFAULT_ARCHIVE_MAX_RETRIES,
        Duration::from_millis(files::DEFAULT_ARCHIVE_RETRY_BASE_MS),
    )
    .await;
}

async fn handle_archive_artifacts_with_options(
    rt: Arc<ComputeRuntime>,
    req: ArchiveArtifactsPayload,
    out_tx: mpsc::Sender<Envelope>,
    concurrency: usize,
    max_retries: usize,
    retry_base_backoff: Duration,
) {
    if !executor::is_safe_id(&req.job_id) {
        let failed = req
            .files
            .into_iter()
            .map(|f| files::ArchiveFailedFile {
                rel_path: f.rel_path,
                error: "invalid job_id".to_string(),
            })
            .collect();
        emit_archive_ack(
            &out_tx,
            &req.job_id,
            req.batch_index,
            false,
            0,
            "invalid job_id".to_string(),
            failed,
        )
        .await;
        return;
    }

    let data_root = rt.cfg.read().await.data_root_path();
    let outputs_res: Result<PathBuf, String> = if !req.workspace_id.trim().is_empty() {
        if !executor::is_safe_id(&req.workspace_id) {
            Err("invalid workspace_id".to_string())
        } else {
            let out_sub = files::validate_safe_rel_path(&req.output_subdir, true)
                .ok()
                .filter(|p| !p.as_os_str().is_empty())
                .unwrap_or_else(|| PathBuf::from("outputs"));
            JobExecutor::resolve_job_dir(&data_root, &req.workspace_id, &req.job_id, &req.task_dir)
                .and_then(|job_root| {
                    let job_root_canon = std::fs::canonicalize(&job_root)
                        .map_err(|_| "job directory not found".to_string())?;
                    files::check_no_symlink_components(&job_root_canon, &out_sub)?;
                    files::ensure_within_canonical_root(&job_root_canon, &job_root_canon.join(&out_sub))
                })
        }
    } else if let Some(loc) = rt.executor.lookup_job_location(&req.job_id).await {
        let out_sub = files::validate_safe_rel_path(&loc.output_subdir, true)
            .ok()
            .filter(|p| !p.as_os_str().is_empty())
            .unwrap_or_else(|| PathBuf::from("outputs"));
        JobExecutor::resolve_job_dir(&data_root, &loc.workspace_id, &req.job_id, &loc.task_dir)
            .and_then(|job_root| {
                let job_root_canon = std::fs::canonicalize(&job_root)
                    .map_err(|_| "job directory not found".to_string())?;
                files::check_no_symlink_components(&job_root_canon, &out_sub)?;
                files::ensure_within_canonical_root(&job_root_canon, &job_root_canon.join(&out_sub))
            })
    } else {
        let dr = data_root.clone();
        let jid = req.job_id.clone();
        let sub = req.output_subdir.clone();
        tokio::task::spawn_blocking(move || executor::find_job_outputs_dir_by_id(&dr, &jid, &sub))
            .await
            .unwrap_or_else(|_| Err("failed to resolve job outputs directory".to_string()))
    };

    let outputs_dir = match outputs_res {
        Ok(d) => d,
        Err(e) => {
            warn!(job_id = %req.job_id, batch_index = req.batch_index, error = %e, "archive artifacts outputs resolution failed");
            let failed = req
                .files
                .into_iter()
                .map(|f| files::ArchiveFailedFile {
                    rel_path: f.rel_path,
                    error: e.clone(),
                })
                .collect();
            emit_archive_ack(&out_tx, &req.job_id, req.batch_index, false, 0, e, failed).await;
            return;
        }
    };

    let (prog_tx, mut prog_rx) = mpsc::channel::<files::ArchiveProgress>(64);
    let tx_prog = out_tx.clone();
    let jid_prog = req.job_id.clone();
    let prog_task = tokio::spawn(async move {
        while let Some(p) = prog_rx.recv().await {
            let _ = tx_prog
                .send(Envelope {
                    msg_type: "compute.artifacts_archive_progress".to_string(),
                    id: None,
                    payload: Some(json!({
                        "job_id": jid_prog,
                        "uploaded_files": p.uploaded_files,
                        "total_files": p.total_files,
                        "uploaded_bytes": p.uploaded_bytes,
                        "total_bytes": p.total_bytes,
                    })),
                })
                .await;
        }
    });

    let file_count = req.files.len();
    let result = files::upload_archive_batch(
        &outputs_dir,
        req.files,
        concurrency,
        max_retries,
        retry_base_backoff,
        Some(prog_tx),
    )
    .await;
    let _ = prog_task.await;

    if !result.ok {
        warn!(
            job_id = %req.job_id,
            batch_index = req.batch_index,
            uploaded = result.uploaded_files,
            total = file_count,
            error = %result.error,
            "archive artifacts batch finished with errors"
        );
    }

    emit_archive_ack(
        &out_tx,
        &req.job_id,
        req.batch_index,
        result.ok,
        result.uploaded_files,
        result.error,
        result.failed_files,
    )
    .await;
}

async fn handle_rpc(rt: Arc<ComputeRuntime>, req: RpcRequest) -> RpcResponse {
    let payload = req.payload.unwrap_or(json!({}));
    match req.op.as_str() {
        "compute.job_files" => {
            let ws_id = payload.get("workspace_id").and_then(|v| v.as_str()).unwrap_or("");
            let job_id = payload.get("job_id").and_then(|v| v.as_str()).unwrap_or("");
            let rel = payload.get("path").and_then(|v| v.as_str()).unwrap_or("");
            let out_sub = payload
                .get("output_subdir")
                .and_then(|v| v.as_str())
                .unwrap_or("outputs");
            if !executor::is_safe_id(ws_id) || !executor::is_safe_id(job_id) {
                return RpcResponse::err("invalid workspace_id or job_id");
            }
            let Ok(sub_path) = files::validate_safe_rel_path(out_sub, true) else {
                return RpcResponse::err("invalid output_subdir");
            };
            let sub_path = if sub_path.as_os_str().is_empty() {
                PathBuf::from("outputs")
            } else {
                sub_path
            };
            let task_dir = payload.get("task_dir").and_then(|v| v.as_str()).unwrap_or("");
            let data_root = rt.cfg.read().await.data_root_path();
            let job_root = match JobExecutor::resolve_job_dir(&data_root, ws_id, job_id, task_dir) {
                Ok(p) => p,
                Err(e) => return RpcResponse::err(e),
            };
            let outputs_dir = job_root.join(sub_path);
            let rel_owned = rel.to_string();
            match tokio::task::spawn_blocking(move || files::list_job_outputs(&outputs_dir, &rel_owned))
                .await
            {
                Ok(Ok(entries)) => RpcResponse::success(json!({ "entries": entries })),
                Ok(Err(e)) => RpcResponse::err(e),
                Err(e) => RpcResponse::err(e.to_string()),
            }
        }
        "compute.job_log_tail" => {
            let ws_id = payload.get("workspace_id").and_then(|v| v.as_str()).unwrap_or("");
            let job_id = payload.get("job_id").and_then(|v| v.as_str()).unwrap_or("");
            let tail_lines = payload
                .get("tail_lines")
                .and_then(|v| v.as_u64())
                .unwrap_or(200)
                .clamp(1, 2000) as usize;
            let max_bytes = payload
                .get("max_bytes")
                .and_then(|v| v.as_u64())
                .unwrap_or(65536)
                .clamp(1, 65536) as usize;
            if !executor::is_safe_id(ws_id) || !executor::is_safe_id(job_id) {
                return RpcResponse::err("invalid workspace_id or job_id");
            }
            let task_dir = payload.get("task_dir").and_then(|v| v.as_str()).unwrap_or("");
            let data_root = rt.cfg.read().await.data_root_path();
            let job_root = match JobExecutor::resolve_job_dir(&data_root, ws_id, job_id, task_dir) {
                Ok(p) => p,
                Err(e) => return RpcResponse::err(e),
            };
            let log_path = job_root.join("logs").join("output.log");
            let (logs, truncated) = files::read_log_tail(&log_path, tail_lines, max_bytes);
            RpcResponse::success(json!({ "logs": logs, "truncated": truncated }))
        }
        "compute.slicer_health" => {
            let (allow_slicer, orca_bin, data_root) = {
                let g = rt.cfg.read().await;
                (g.allow_slicer, g.orca_slicer_bin.clone(), g.data_root_path())
            };
            let install_state = rt.slicer_install.read().await.clone();
            if !allow_slicer {
                return RpcResponse::success(json!({
                    "ok": false,
                    "enabled": false,
                    "engine": "orcaslicer",
                    "version": "",
                    "install_state": install_state,
                    "error": "OrcaSlicer engine is disabled on this compute node",
                }));
            }
            let info = tokio::task::spawn_blocking(move || {
                crate::slicer::detect_orcaslicer(&data_root, &orca_bin)
            })
            .await
            .unwrap_or_default();
            if info.available {
                RpcResponse::success(json!({
                    "ok": true,
                    "enabled": true,
                    "engine": info.engine,
                    "version": info.version,
                    "path": info.path,
                    "install_state": install_state,
                }))
            } else {
                RpcResponse::success(json!({
                    "ok": false,
                    "enabled": true,
                    "engine": "orcaslicer",
                    "version": "",
                    "install_state": install_state,
                    "error": "OrcaSlicer is not installed on this compute node yet",
                }))
            }
        }
        "compute.slicer_install" => {
            let force = payload
                .get("force")
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            match crate::slicer::trigger_managed_install(rt, force).await {
                Ok(state) => RpcResponse::success(json!({ "state": state })),
                Err(e) => RpcResponse::err(e),
            }
        }
        "compute.slicer_slice" => crate::slicer::execute_slice_rpc(rt, payload).await,
        "compute.env_rescan" => {
            let caps = rt.rescan_capabilities().await;
            RpcResponse::success(json!({
                "envs": caps.envs,
                "conda_available": caps.conda_available,
                "conda_bin": caps.conda_bin,
                "cuda_version": caps.cuda_version,
            }))
        }
        "compute.config_update" => {
            let Some(raw) = payload.get("global_max_concurrency") else {
                return RpcResponse::err("global_max_concurrency is required");
            };
            let Some(val) = raw.as_i64() else {
                return RpcResponse::err("global_max_concurrency must be an integer between 1 and 64");
            };
            if !(1..=64).contains(&val) {
                return RpcResponse::err("global_max_concurrency must be between 1 and 64");
            }
            let conc = val as i32;
            let save_res = {
                let mut g = rt.cfg.write().await;
                g.global_max_concurrency = conc;
                g.normalize();
                g.save_atomic(&rt.config_path)
            };
            if let Err(e) = save_res {
                return RpcResponse::err(e);
            }
            rt.push_config_report().await;
            RpcResponse::success(json!({
                "global_max_concurrency": conc,
            }))
        }
        "compute.env_set_readonly" => {
            let allow = rt.cfg.read().await.allow_remote_env_manage;
            if !allow {
                return RpcResponse::err("remote environment management is disabled on this compute node");
            }
            let overrides_map = payload
                .get("overrides")
                .and_then(|v| serde_json::from_value::<std::collections::HashMap<String, bool>>(v.clone()).ok());
            let set_all = payload.get("set_all_readonly").and_then(|v| v.as_bool());
            let current_envs = rt.envs.read().await.clone();

            let save_res = {
                let mut g = rt.cfg.write().await;
                if let Some(all_ro) = set_all {
                    for env in &current_envs {
                        let k = env.kind.to_ascii_lowercase();
                        if matches!(k.as_str(), "conda" | "mamba" | "micromamba" | "python" | "venv") {
                            g.env_read_only_overrides.insert(env.id.clone(), all_ro);
                        }
                    }
                }
                if let Some(map) = overrides_map {
                    if map.len() > 256 {
                        return RpcResponse::err("too many environment overrides");
                    }
                    for (k, v) in map {
                        let trimmed = k.trim();
                        if trimmed.is_empty() || trimmed.len() > 160 || trimmed.chars().any(char::is_control) {
                            return RpcResponse::err("invalid environment id in overrides");
                        }
                        g.env_read_only_overrides.insert(trimmed.to_string(), v);
                    }
                }
                if g.env_read_only_overrides.len() > 256 {
                    return RpcResponse::err("environment override map exceeded limit (256)");
                }
                g.save_atomic(&rt.config_path)
            };
            if let Err(e) = save_res {
                return RpcResponse::err(e);
            }
            let envs = rt.rescan_envs().await;
            rt.push_config_report().await;
            let saved_overrides = rt.cfg.read().await.env_read_only_overrides.clone();
            RpcResponse::success(json!({
                "envs": envs,
                "env_read_only_overrides": saved_overrides,
            }))
        }
        "compute.env_conda_create" => {
            let Ok(req) = serde_json::from_value::<conda_ops::CondaCreateRequest>(payload) else {
                return RpcResponse::err("invalid conda create payload");
            };
            let Some(tx) = rt.out_tx.read().await.clone() else {
                return RpcResponse::err("agent is not connected");
            };
            match rt.conda_ops.start_create_op(rt.clone(), req, tx).await {
                Ok(state) => RpcResponse::success(state),
                Err(e) => RpcResponse::err(e),
            }
        }
        "compute.env_op_cancel" => {
            let op_id = payload
                .get("operation_id")
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if !executor::is_safe_id(op_id) {
                return RpcResponse::err("invalid operation_id");
            }
            let cancelled = rt.conda_ops.cancel_op(op_id).await;
            RpcResponse::success(json!({ "ok": true, "cancelled": cancelled }))
        }
        "compute.env_conda_delete" => {
            let env_id = payload.get("env_id").and_then(|v| v.as_str()).unwrap_or("");
            match rt.conda_ops.delete_shared_env(rt.clone(), env_id).await {
                Ok(()) => RpcResponse::success(json!({ "ok": true, "deleted": env_id })),
                Err(e) => RpcResponse::err(e),
            }
        }
        "compute.env_packages" => {
            let env_id = payload
                .get("env_id")
                .and_then(|v| v.as_str())
                .map(str::trim)
                .unwrap_or("");
            if env_id.is_empty() || env_id.len() > 160 || env_id.chars().any(char::is_control) {
                return RpcResponse::err("invalid env_id");
            }
            let preset = rt.envs.read().await.iter().find(|e| e.id == env_id).cloned();
            let Some(preset) = preset else {
                return RpcResponse::err(format!("environment not found: {}", env_id));
            };
            let kind = preset.kind.trim().to_ascii_lowercase();
            if !matches!(kind.as_str(), "conda" | "mamba" | "micromamba" | "python" | "venv") {
                return RpcResponse::err(format!("package inspection is not supported for {} environments", preset.kind));
            }
            let py_path = std::path::PathBuf::from(preset.path.trim());
            if preset.path.trim().is_empty() || !py_path.is_file() {
                if kind == "venv" {
                    return match serde_json::to_value(conda_ops::EnvPackagesResult {
                        env_id: preset.id,
                        env_name: preset.name,
                        python_version: None,
                        torch_cuda: None,
                        cuda_available: None,
                        host_cuda_version: tokio::task::spawn_blocking(crate::gpu::probe_nvidia_cuda_version)
                            .await
                            .ok()
                            .flatten(),
                        packages: Vec::new(),
                        truncated: false,
                        requirements_text: None,
                        requirements_source: None,
                    }) {
                        Ok(val) => RpcResponse::success(val),
                        Err(e) => RpcResponse::err(e.to_string()),
                    };
                }
                return RpcResponse::err("environment python executable not found");
            }
            let mut result = match conda_ops::inspect_env_packages(&preset.id, &preset.name, &py_path).await {
                Ok(res) => res,
                Err(e) => return RpcResponse::err(e),
            };

            let ws_id = payload.get("workspace_id").and_then(|v| v.as_str()).map(str::trim).unwrap_or("");
            let bundle_id = payload.get("bundle_id").and_then(|v| v.as_str()).map(str::trim).unwrap_or("");
            let bundle_sha = payload.get("bundle_sha256").and_then(|v| v.as_str()).map(|s| s.trim().to_ascii_lowercase()).unwrap_or_default();
            let bundle_filename = payload.get("bundle_filename").and_then(|v| v.as_str()).unwrap_or("");
            let working_subdir = payload.get("working_subdir").and_then(|v| v.as_str()).unwrap_or("");

            if !ws_id.is_empty() && executor::is_safe_id(ws_id) && (!bundle_id.is_empty() || !bundle_sha.is_empty()) {
                let data_root = rt.cfg.read().await.data_root_path();
                if let Ok(dr_canon) = std::fs::canonicalize(&data_root) {
                    let rel_cache = std::path::PathBuf::from("workspaces")
                        .join(ws_id)
                        .join("cache")
                        .join("bundles");
                    if crate::files::check_no_symlink_components(&dr_canon, &rel_cache).is_ok() {
                        let cache_dir = dr_canon.join(&rel_cache);
                        let lower_name = bundle_filename.to_ascii_lowercase();
                        let ext = if lower_name.ends_with(".tar.gz") {
                            ".tar.gz"
                        } else if lower_name.ends_with(".tgz") {
                            ".tgz"
                        } else if lower_name.ends_with(".tar") {
                            ".tar"
                        } else {
                            ".zip"
                        };
                        let mut candidates = Vec::new();
                        if !bundle_id.is_empty() && executor::is_safe_id(bundle_id) {
                            candidates.push(cache_dir.join(format!("{}{}", bundle_id, ext)));
                        }
                        if bundle_sha.len() == 64 && bundle_sha.chars().all(|c| c.is_ascii_hexdigit()) {
                            candidates.push(cache_dir.join(format!("{}{}", bundle_sha, ext)));
                        }
                        let ws_sub = working_subdir.to_string();
                        if let Ok(Ok(Some((src, text)))) = tokio::task::spawn_blocking(move || {
                            for p in candidates {
                                if p.is_file() {
                                    return crate::files::read_archive_requirements_txt(&p, &ws_sub);
                                }
                            }
                            Ok(None)
                        })
                        .await
                        {
                            result.requirements_source = Some(src);
                            result.requirements_text = Some(text);
                        }
                    }
                }
            }

            match serde_json::to_value(result) {
                Ok(val) => RpcResponse::success(val),
                Err(e) => RpcResponse::err(e.to_string()),
            }
        }
        other => RpcResponse::err(format!("unsupported compute RPC: {}", other)),
    }
}

pub fn resolve_and_validate_transfer_url(
    master_url: &str,
    transfer_url: &str,
) -> Result<String, String> {
    let full = join_master_url(master_url, transfer_url);
    agent_common::ota::validate_download_origin(&full, master_url)?;
    Ok(full)
}

fn join_master_url(master_url: &str, path: &str) -> String {
    if path.starts_with("http://") || path.starts_with("https://") {
        return path.to_string();
    }
    let base = master_url.trim_end_matches('/');
    if path.starts_with('/') {
        format!("{}{}", base, path)
    } else {
        format!("{}/{}", base, path)
    }
}

pub fn config_parent_dir(config_path: &Path) -> PathBuf {
    config_path
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| PathBuf::from("."))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rejects_cross_origin_transfer_url() {
        assert!(resolve_and_validate_transfer_url(
            "https://panel.example.com",
            "/api/v1/agent/compute/transfers/abc"
        )
        .is_ok());
        assert!(resolve_and_validate_transfer_url(
            "https://panel.example.com",
            "https://panel.example.com/api/v1/agent/compute/transfers/abc"
        )
        .is_ok());
        assert!(resolve_and_validate_transfer_url(
            "https://panel.example.com",
            "https://evil.example/api/v1/agent/compute/transfers/abc"
        )
        .is_err());
        assert!(resolve_and_validate_transfer_url(
            "https://panel.example.com",
            "http://panel.example.com/api/v1/agent/compute/transfers/abc"
        )
        .is_err());
        assert!(resolve_and_validate_transfer_url(
            "https://panel.example.com",
            "https://panel.example.com@evil.example/steal"
        )
        .is_err());
    }

    #[tokio::test]
    async fn handle_artifact_stream_emits_artifact_error_on_failure() {
        let root = std::env::temp_dir().join(format!("infoflow-ws-err-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir_all(&root).unwrap();

        let mut cfg = ComputeAgentConfig::default();
        cfg.master_url = "https://panel.example.com".to_string();
        cfg.node_id = "node-1".to_string();
        cfg.data_root = root.to_string_lossy().into_owned();
        let rt = Arc::new(ComputeRuntime::new(cfg, root.join("config.toml")));

        let (tx, mut rx) = mpsc::channel::<Envelope>(8);

        // 1. Cross-origin transfer URL rejection extracts ticket from URL path.
        handle_artifact_stream(
            rt.clone(),
            ArtifactStreamPayload {
                job_id: "job-1".to_string(),
                workspace_id: "ws-1".to_string(),
                path: "result.log".to_string(),
                output_subdir: "outputs".to_string(),
                mode: "file".to_string(),
                max_bytes: 1024,
                ticket: String::new(),
                transfer_url: "https://evil.example/api/v1/agent/compute/transfers/tok-url-123".to_string(),
                task_dir: String::new(),
            },
            tx.clone(),
        )
        .await;

        let env1 = rx.recv().await.expect("expected compute.artifact_error envelope");
        assert_eq!(env1.msg_type, "compute.artifact_error");
        let p1 = env1.payload.expect("expected payload");
        assert_eq!(p1.get("ticket").and_then(|v| v.as_str()), Some("tok-url-123"));
        assert_eq!(p1.get("job_id").and_then(|v| v.as_str()), Some("job-1"));
        assert!(!p1.get("error").and_then(|v| v.as_str()).unwrap_or("").is_empty());

        // 2. stream_artifact_upload failure (missing outputs dir) sends explicit ticket.
        handle_artifact_stream(
            rt,
            ArtifactStreamPayload {
                job_id: "job-2".to_string(),
                workspace_id: "ws-1".to_string(),
                path: "missing.log".to_string(),
                output_subdir: "outputs".to_string(),
                mode: "file".to_string(),
                max_bytes: 1024,
                ticket: "tok-explicit-456".to_string(),
                transfer_url: "/api/v1/agent/compute/transfers/tok-explicit-456".to_string(),
                task_dir: String::new(),
            },
            tx,
        )
        .await;

        let env2 = rx.recv().await.expect("expected second compute.artifact_error envelope");
        assert_eq!(env2.msg_type, "compute.artifact_error");
        let p2 = env2.payload.expect("expected payload");
        assert_eq!(p2.get("ticket").and_then(|v| v.as_str()), Some("tok-explicit-456"));
        assert_eq!(p2.get("job_id").and_then(|v| v.as_str()), Some("job-2"));
        assert!(p2
            .get("error")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .contains("outputs"));

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn capabilities_fingerprint_ignores_volatile_metrics_and_detects_env_changes() {
        use agent_common::protocol::{ComputeCapabilities, ComputeEnvPreset, GpuMetric};
        let base = ComputeCapabilities {
            gpus: vec![GpuMetric {
                index: 0,
                name: "RTX 4090".to_string(),
                util_percent: 10.0,
                mem_used_mb: 1000,
                mem_total_mb: 24576,
                mem_percent: 4.0,
                temp_c: 40.0,
                power_w: 50.0,
            }],
            envs: vec![ComputeEnvPreset {
                id: "venv".to_string(),
                kind: "venv".to_string(),
                name: "Workspace venv".to_string(),
                version: String::new(),
                path: String::new(),
                read_only: false,
                is_default: true,
                managed: false,
            }],
            disk_free_bytes: 100_000,
            conda_available: false,
            ..Default::default()
        };
        let mut volatile = base.clone();
        volatile.disk_free_bytes = 999_999;
        volatile.gpus[0].util_percent = 99.0;
        volatile.gpus[0].temp_c = 80.0;
        assert_eq!(
            capabilities_fingerprint(&base),
            capabilities_fingerprint(&volatile)
        );

        let mut env_added = base.clone();
        env_added.conda_available = true;
        env_added.envs.push(ComputeEnvPreset {
            id: "conda:rl".to_string(),
            kind: "conda".to_string(),
            name: "Conda (rl)".to_string(),
            version: "Python 3.11".to_string(),
            path: "/opt/conda/envs/rl/bin/python".to_string(),
            read_only: true,
            is_default: false,
            managed: false,
        });
        assert_ne!(
            capabilities_fingerprint(&base),
            capabilities_fingerprint(&env_added)
        );

        let mut cuda_changed = base.clone();
        cuda_changed.cuda_version = "12.6".to_string();
        assert_ne!(
            capabilities_fingerprint(&base),
            capabilities_fingerprint(&cuda_changed)
        );

        let mut s3_changed = base.clone();
        s3_changed.s3_transfer = true;
        assert_ne!(
            capabilities_fingerprint(&base),
            capabilities_fingerprint(&s3_changed)
        );

        let caps = telemetry::collect_capabilities(
            Path::new("."),
            "",
            &std::collections::HashMap::new(),
            &std::collections::HashMap::new(),
        );
        assert!(caps.s3_transfer);
    }

    #[tokio::test]
    async fn handle_archive_artifacts_emits_progress_and_ack() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let root = std::env::temp_dir().join(format!("infoflow-ws-arch-{}", uuid::Uuid::new_v4()));
        let out_dir = root.join("workspaces").join("ws-1").join("jobs").join("job-arch-1").join("outputs");
        std::fs::create_dir_all(&out_dir).unwrap();
        std::fs::write(out_dir.join("res.txt"), b"result").unwrap();

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut req_buf = Vec::new();
            let mut chunk = [0u8; 2048];
            let header_end = loop {
                let n = sock.read(&mut chunk).await.unwrap_or(0);
                if n == 0 {
                    break None;
                }
                req_buf.extend_from_slice(&chunk[..n]);
                if let Some(pos) = req_buf.windows(4).position(|w| w == b"\r\n\r\n") {
                    break Some(pos + 4);
                }
            };
            if let Some(end) = header_end {
                let headers = String::from_utf8_lossy(&req_buf[..end]);
                let content_len = headers
                    .lines()
                    .find_map(|line| {
                        let (k, v) = line.split_once(':')?;
                        if k.trim().eq_ignore_ascii_case("content-length") {
                            v.trim().parse::<usize>().ok()
                        } else {
                            None
                        }
                    })
                    .unwrap_or(0);
                let mut body_read = req_buf.len() - end;
                while body_read < content_len {
                    let n = sock.read(&mut chunk).await.unwrap_or(0);
                    if n == 0 {
                        break;
                    }
                    body_read += n;
                }
            }
            sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                .await
                .unwrap();
            let _ = sock.shutdown().await;
        });

        let mut cfg = ComputeAgentConfig::default();
        cfg.master_url = "https://panel.example.com".to_string();
        cfg.node_id = "node-1".to_string();
        cfg.data_root = root.to_string_lossy().into_owned();
        let rt = Arc::new(ComputeRuntime::new(cfg, root.join("config.toml")));

        let (tx, mut rx) = mpsc::channel::<Envelope>(16);
        // Deliberately omit workspace_id to verify discovery fallback.
        handle_archive_artifacts_with_options(
            rt,
            ArchiveArtifactsPayload {
                job_id: "job-arch-1".to_string(),
                workspace_id: String::new(),
                output_subdir: "outputs".to_string(),
                task_dir: String::new(),
                batch_index: 2,
                total_batches: 3,
                files: vec![files::ArchiveArtifactFile {
                    rel_path: "res.txt".to_string(),
                    upload_url: format!("http://{}/outputs/res.txt?sig=XYZ", addr),
                    size_bytes: 6,
                    content_type: "text/plain".to_string(),
                    content_disposition: "attachment".to_string(),
                }],
            },
            tx,
            3,
            1,
            Duration::from_millis(5),
        )
        .await;

        let env_prog = rx.recv().await.expect("expected progress envelope");
        assert_eq!(env_prog.msg_type, "compute.artifacts_archive_progress");
        let p = env_prog.payload.unwrap();
        assert_eq!(p.get("job_id").and_then(|v| v.as_str()), Some("job-arch-1"));
        assert_eq!(p.get("uploaded_files").and_then(|v| v.as_u64()), Some(1));
        assert_eq!(p.get("total_files").and_then(|v| v.as_u64()), Some(1));
        assert_eq!(p.get("uploaded_bytes").and_then(|v| v.as_u64()), Some(6));
        assert_eq!(p.get("total_bytes").and_then(|v| v.as_u64()), Some(6));

        let env_ack = rx.recv().await.expect("expected ack envelope");
        assert_eq!(env_ack.msg_type, "compute.archive_artifacts_ack");
        let a = env_ack.payload.unwrap();
        assert_eq!(a.get("job_id").and_then(|v| v.as_str()), Some("job-arch-1"));
        assert_eq!(a.get("batch_index").and_then(|v| v.as_u64()), Some(2));
        assert_eq!(a.get("ok").and_then(|v| v.as_bool()), Some(true));
        assert_eq!(a.get("uploaded_files").and_then(|v| v.as_u64()), Some(1));
        assert_eq!(a.get("error").and_then(|v| v.as_str()), Some(""));
        assert_eq!(a.get("failed_files").and_then(|v| v.as_array()).unwrap().len(), 0);

        let _ = server.await;
        let _ = std::fs::remove_dir_all(&root);
    }

    #[tokio::test]
    async fn config_update_rpc_validates_and_persists_global_max_concurrency() {
        let root = std::env::temp_dir().join(format!(
            "infoflow-cfg-update-test-{}",
            uuid::Uuid::new_v4()
        ));
        std::fs::create_dir_all(&root).unwrap();
        let cfg_path = root.join("config.toml");

        let mut cfg = ComputeAgentConfig::default();
        cfg.master_url = "https://panel.example.com".to_string();
        cfg.node_id = "node-1".to_string();
        cfg.data_root = root.to_string_lossy().into_owned();
        cfg.global_max_concurrency = 1;
        let rt = Arc::new(ComputeRuntime::new(cfg, cfg_path.clone()));

        let (tx, mut rx) = mpsc::channel::<Envelope>(8);
        *rt.out_tx.write().await = Some(tx);

        let call = |payload: serde_json::Value| {
            let rt = rt.clone();
            async move {
                handle_rpc(
                    rt,
                    RpcRequest {
                        op: "compute.config_update".to_string(),
                        payload: Some(payload),
                    },
                )
                .await
            }
        };

        // Missing field rejected
        let r_missing = call(json!({})).await;
        assert!(!r_missing.ok);

        // Out of range rejected
        let r_low = call(json!({ "global_max_concurrency": 0 })).await;
        assert!(!r_low.ok);
        let r_high = call(json!({ "global_max_concurrency": 65 })).await;
        assert!(!r_high.ok);

        // Non-integer rejected
        let r_float = call(json!({ "global_max_concurrency": 2.5 })).await;
        assert!(!r_float.ok);

        // Valid value saved to memory, disk, and pushed as compute.config
        let r_ok = call(json!({ "global_max_concurrency": 4 })).await;
        assert!(r_ok.ok, "unexpected error: {:?}", r_ok.error);
        assert_eq!(
            r_ok.payload
                .as_ref()
                .and_then(|v| v.get("global_max_concurrency"))
                .and_then(|v| v.as_i64()),
            Some(4)
        );
        assert_eq!(rt.cfg.read().await.global_max_concurrency, 4);

        let reloaded = ComputeAgentConfig::load(&cfg_path).unwrap();
        assert_eq!(reloaded.global_max_concurrency, 4);

        let env = rx.recv().await.expect("expected compute.config push");
        assert_eq!(env.msg_type, "compute.config");
        assert_eq!(
            env.payload
                .as_ref()
                .and_then(|v| v.get("global_max_concurrency"))
                .and_then(|v| v.as_i64()),
            Some(4)
        );

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn clamp_bundle_max_bytes_enforces_local_config_limit() {
        let ten_mb = 10 * 1024 * 1024u64;
        // Requested larger than local limit is clamped down.
        assert_eq!(clamp_bundle_max_bytes(ten_mb * 5, 10), ten_mb);
        // Requested smaller than local limit is preserved.
        assert_eq!(clamp_bundle_max_bytes(1024, 10), 1024);
        // Zero / unset requested defaults to local limit.
        assert_eq!(clamp_bundle_max_bytes(0, 10), ten_mb);
        // Non-positive config clamps to at least 1 MiB.
        assert_eq!(clamp_bundle_max_bytes(10 * 1024 * 1024, 0), 1024 * 1024);
        assert_eq!(clamp_bundle_max_bytes(0, -5), 1024 * 1024);
    }

    #[tokio::test]
    async fn printer_control_capability_defaults_false_and_enforces_local_ceiling() {
        let root = std::env::temp_dir().join(format!("infoflow-printer-cap-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir_all(&root).unwrap();
        let cfg = ComputeAgentConfig::default();
        assert!(!cfg.allow_printer_control);
        let rt = Arc::new(ComputeRuntime::new(cfg, root.join("config.toml")));
        assert!(!rt.effective_allow_printer_control().await);

        // Even if config.toml field were flipped without updating local ceiling, ceiling holds.
        rt.cfg.write().await.allow_printer_control = true;
        assert!(!rt.effective_allow_printer_control().await);

        // When local ceiling is explicitly enabled, effective becomes true.
        *rt.local_allow_printer_control.write().await = true;
        assert!(rt.effective_allow_printer_control().await);

        let _ = std::fs::remove_dir_all(&root);
    }
}
