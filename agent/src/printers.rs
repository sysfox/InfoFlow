use crate::protocol::{CameraExitPayload, CameraFramePayload, CameraOpenPayload, Envelope, RpcResponse};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use printer_kit::bambulab::{
    BambuClient, BambuCloudClient, BambuModel, BambuRegion, HmsCatalog, RtspsCameraInfo,
};
use printer_kit::flashforge::{
    FlashForgeClient, FlashForgeCloudClient, FlashForgeModel, LegacyTcpClient, MaterialMapping,
    MjpegCameraClient, FDM_CLOUD_BASE,
};
use printer_kit::{
    Axis, Brand, CameraClient, ConnectionMode, ExtrusionCalibrationProfile, FanTarget,
    HmsDecodedAlert, PairedPrinter, PrintOptions, PrinterClient, PrinterOptions, UnifiedPrinter,
};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{json, Value};
use std::collections::{BTreeMap, HashMap};
use std::io::{Read, Seek, SeekFrom, Write};
use std::net::{IpAddr, SocketAddr};
use std::path::PathBuf;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::{mpsc, Mutex, RwLock};
use tokio::task::JoinHandle;
use tracing::{debug, info, warn};

const MAX_UPLOAD_BYTES: usize = 100 * 1024 * 1024; // 100 MiB
const DEFAULT_CAMERA_FPS: u8 = 5;
const MAX_CAMERA_FPS: u8 = 10;

/// Target descriptor sent by master for printer RPCs and camera streams.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PrinterTarget {
    pub printer_id: String,
    #[serde(deserialize_with = "deserialize_brand")]
    pub brand: Brand,
    #[serde(default)]
    pub model: Option<String>,
    pub ip: IpAddr,
    #[serde(default)]
    pub port: Option<u16>,
    #[serde(default)]
    pub tcp_port: Option<u16>,
    #[serde(default)]
    pub serial: Option<String>,
    #[serde(default)]
    pub access_code: Option<String>,
    #[serde(default)]
    pub camera_stream_url: Option<String>,
}

fn deserialize_brand<'de, D>(deserializer: D) -> Result<Brand, D::Error>
where
    D: Deserializer<'de>,
{
    let raw = String::deserialize(deserializer)?;
    parse_brand(&raw).map_err(serde::de::Error::custom)
}

fn brand_wire_name(b: Brand) -> &'static str {
    match b {
        Brand::FlashForge => "flashforge",
        Brand::BambuLab => "bambulab",
    }
}

impl PrinterTarget {
    fn fingerprint(&self) -> String {
        format!(
            "{:?}|{}|{}|{}|{}|{}|{}",
            self.brand,
            self.model.as_deref().unwrap_or(""),
            self.ip,
            self.port.unwrap_or(0),
            self.tcp_port.unwrap_or(0),
            self.serial.as_deref().unwrap_or(""),
            self.access_code.as_deref().unwrap_or("")
        )
    }
}

struct ManagedSession {
    fingerprint: String,
    printer: UnifiedPrinter,
}

struct StagedFile {
    path: PathBuf,
    filename: String,
    size_bytes: usize,
}

impl Drop for StagedFile {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.path);
    }
}

struct LivePrinterTask {
    fingerprint: String,
    handle: JoinHandle<()>,
}

const PRINTER_LIVE_MIN_INTERVAL: Duration = Duration::from_millis(200);
const FF_LIVE_BASE_INTERVAL: Duration = Duration::from_millis(250);
const FF_LIVE_MAX_INTERVAL: Duration = Duration::from_secs(5);
const FF_LIVE_RPC_TIMEOUT: Duration = Duration::from_secs(2);
const FF_OFFLINE_THRESHOLD: u32 = 3;

fn printer_state_wire_name(state: &printer_kit::PrinterState) -> String {
    match state {
        printer_kit::PrinterState::Idle => "idle".to_string(),
        printer_kit::PrinterState::Preparing => "preparing".to_string(),
        printer_kit::PrinterState::Printing => "printing".to_string(),
        printer_kit::PrinterState::Paused => "paused".to_string(),
        printer_kit::PrinterState::Finished => "finished".to_string(),
        printer_kit::PrinterState::Cancelled => "cancelled".to_string(),
        printer_kit::PrinterState::Error => "error".to_string(),
        printer_kit::PrinterState::Offline => "offline".to_string(),
        printer_kit::PrinterState::Unknown(s) => s.to_ascii_lowercase(),
    }
}

fn next_ff_backoff(current_err_streak: u32, elapsed: Duration, failed: bool) -> Duration {
    if failed {
        let shift = current_err_streak.min(4);
        let ms = 500u64.saturating_mul(1u64 << shift).min(FF_LIVE_MAX_INTERVAL.as_millis() as u64);
        return Duration::from_millis(ms);
    }
    if elapsed >= Duration::from_millis(200) {
        let scaled = Duration::from_millis(((elapsed.as_millis() as f64) * 1.5) as u64);
        return scaled.clamp(FF_LIVE_BASE_INTERVAL, FF_LIVE_MAX_INTERVAL);
    }
    FF_LIVE_BASE_INTERVAL
}

/// Manages active LAN printer sessions, staged uploads/downloads, HMS decoding, and camera streams.
pub struct PrinterHub {
    out_tx: mpsc::Sender<Envelope>,
    sessions: Mutex<HashMap<String, Arc<ManagedSession>>>,
    uploads: Mutex<HashMap<String, StagedFile>>,
    downloads: Mutex<HashMap<String, StagedFile>>,
    cameras: Mutex<HashMap<String, JoinHandle<()>>>,
    live_tasks: Mutex<HashMap<String, LivePrinterTask>>,
    hms_catalog: RwLock<HmsCatalog>,
}

impl PrinterHub {
    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        printer_kit::bambulab::tls::install_ring_provider();
        Self {
            out_tx,
            sessions: Mutex::new(HashMap::new()),
            uploads: Mutex::new(HashMap::new()),
            downloads: Mutex::new(HashMap::new()),
            cameras: Mutex::new(HashMap::new()),
            live_tasks: Mutex::new(HashMap::new()),
            hms_catalog: RwLock::new(HmsCatalog::new()),
        }
    }

    /// Gracefully tear down all active printer sessions, camera tasks, and staged temp files.
    pub async fn close_all(&self) {
        let live: Vec<LivePrinterTask> =
            self.live_tasks.lock().await.drain().map(|(_, t)| t).collect();
        for t in live {
            t.handle.abort();
        }
        let cams: Vec<JoinHandle<()>> = self.cameras.lock().await.drain().map(|(_, h)| h).collect();
        for h in cams {
            h.abort();
        }
        let sessions: Vec<Arc<ManagedSession>> =
            self.sessions.lock().await.drain().map(|(_, s)| s).collect();
        for s in sessions {
            let _ = s.printer.disconnect().await;
        }
        self.uploads.lock().await.clear();
        self.downloads.lock().await.clear();
    }

    /// Reconciles active live printer status push tasks against the master's desired target list.
    /// Existing tasks whose fingerprint matches stay alive uninterrupted.
    pub async fn set_live_targets_json(self: &Arc<Self>, raw_targets: Vec<Value>) {
        let mut desired: HashMap<String, PrinterTarget> = HashMap::new();
        for raw in raw_targets {
            match serde_json::from_value::<PrinterTarget>(raw) {
                Ok(t) => {
                    if !t.printer_id.trim().is_empty() {
                        desired.insert(t.printer_id.clone(), t);
                    }
                }
                Err(e) => {
                    warn!(error = %e, "ignoring invalid printer_live_targets entry");
                }
            }
        }

        let mut tasks = self.live_tasks.lock().await;
        // Abort tasks no longer requested or whose target fingerprint changed.
        let remove_ids: Vec<String> = tasks
            .iter()
            .filter(|(id, task)| match desired.get(*id) {
                Some(tgt) => tgt.fingerprint() != task.fingerprint,
                None => true,
            })
            .map(|(id, _)| id.clone())
            .collect();
        for id in remove_ids {
            if let Some(old) = tasks.remove(&id) {
                old.handle.abort();
            }
        }

        for (id, tgt) in desired {
            if tasks.contains_key(&id) {
                continue;
            }
            let fp = tgt.fingerprint();
            let hub = self.clone();
            let handle = tokio::spawn(async move {
                hub.run_live_printer_loop(tgt).await;
            });
            tasks.insert(id, LivePrinterTask { fingerprint: fp, handle });
        }
    }

    async fn emit_printer_status(
        &self,
        printer_id: &str,
        online: bool,
        state: &str,
        status: Option<Value>,
        hms_decoded: Vec<HmsDecodedAlert>,
    ) {
        let hms_val = hms_decoded
            .into_iter()
            .filter_map(|h| serde_json::to_value(h).ok())
            .collect::<Vec<_>>();
        let payload = agent_common::protocol::PrinterStatusPushPayload {
            printer_id: printer_id.to_string(),
            online,
            state: state.to_string(),
            status,
            hms_decoded: hms_val,
            ts: chrono::Utc::now(),
        };
        let env = Envelope {
            msg_type: "printer_status".to_string(),
            id: None,
            payload: serde_json::to_value(payload).ok(),
        };
        // Non-blocking send: drop stale telemetry frame if outbound WS queue is congested.
        let _ = self.out_tx.try_send(env);
    }

    async fn run_live_printer_loop(self: Arc<Self>, target: PrinterTarget) {
        let mut err_streak: u32 = 0;
        let mut reported_offline = false;
        let mut last_emit = Instant::now() - PRINTER_LIVE_MIN_INTERVAL;

        loop {
            let session = match self.get_or_create_session(&target).await {
                Ok(s) => s,
                Err(e) => {
                    err_streak = err_streak.saturating_add(1);
                    debug!(printer_id = %target.printer_id, error = %e, "live printer session init failed");
                    if err_streak >= FF_OFFLINE_THRESHOLD && !reported_offline {
                        reported_offline = true;
                        self.emit_printer_status(&target.printer_id, false, "offline", None, vec![])
                            .await;
                    }
                    tokio::time::sleep(next_ff_backoff(err_streak, Duration::ZERO, true)).await;
                    continue;
                }
            };

            match &session.printer {
                UnifiedPrinter::BambuLab(bl) => {
                    if let Err(e) = bl.connect().await {
                        err_streak = err_streak.saturating_add(1);
                        debug!(printer_id = %target.printer_id, error = %e, "bambu live connect failed");
                        if err_streak >= FF_OFFLINE_THRESHOLD && !reported_offline {
                            reported_offline = true;
                            self.emit_printer_status(
                                &target.printer_id,
                                false,
                                "offline",
                                None,
                                vec![],
                            )
                            .await;
                        }
                        tokio::time::sleep(next_ff_backoff(err_streak, Duration::ZERO, true)).await;
                        continue;
                    }
                    err_streak = 0;
                    reported_offline = false;

                    let mut rx = bl.mqtt().subscribe_state();
                    // Emit current state immediately if populated.
                    loop {
                        let state = bl.mqtt().current_state().await;
                        let has_data = state.print.gcode_state.is_some()
                            || state.print.nozzle_temper.is_some()
                            || state.print.bed_temper.is_some();
                        if has_data {
                            let elapsed = last_emit.elapsed();
                            if elapsed < PRINTER_LIVE_MIN_INTERVAL {
                                tokio::time::sleep(PRINTER_LIVE_MIN_INTERVAL - elapsed).await;
                            }
                            let latest = bl.mqtt().current_state().await;
                            let unified = latest.to_unified();
                            let state_str = printer_state_wire_name(&unified.state);
                            let cat = self.hms_catalog.read().await;
                            let hms_decoded: Vec<HmsDecodedAlert> = latest
                                .print
                                .hms
                                .iter()
                                .map(|h| cat.decode(h.attr, h.code))
                                .collect();
                            drop(cat);
                            last_emit = Instant::now();
                            self.emit_printer_status(
                                &target.printer_id,
                                state_str != "offline",
                                &state_str,
                                serde_json::to_value(&unified).ok(),
                                hms_decoded,
                            )
                            .await;
                        }

                        if rx.changed().await.is_err() {
                            break;
                        }
                    }
                    // Watch channel dropped (session replaced/disconnected); pause briefly before re-subscribing.
                    tokio::time::sleep(Duration::from_millis(500)).await;
                }
                UnifiedPrinter::FlashForge(ff) => {
                    let started = Instant::now();
                    match tokio::time::timeout(FF_LIVE_RPC_TIMEOUT, ff.status()).await {
                        Ok(Ok(status)) => {
                            err_streak = 0;
                            reported_offline = false;
                            let state_str = printer_state_wire_name(&status.state);
                            self.emit_printer_status(
                                &target.printer_id,
                                state_str != "offline",
                                &state_str,
                                serde_json::to_value(&status).ok(),
                                vec![],
                            )
                            .await;
                            let sleep_dur = next_ff_backoff(0, started.elapsed(), false);
                            tokio::time::sleep(sleep_dur).await;
                        }
                        Ok(Err(e)) => {
                            err_streak = err_streak.saturating_add(1);
                            debug!(printer_id = %target.printer_id, error = %e, "flashforge live poll failed");
                            if err_streak >= FF_OFFLINE_THRESHOLD && !reported_offline {
                                reported_offline = true;
                                self.emit_printer_status(
                                    &target.printer_id,
                                    false,
                                    "offline",
                                    None,
                                    vec![],
                                )
                                .await;
                            }
                            tokio::time::sleep(next_ff_backoff(err_streak, started.elapsed(), true))
                                .await;
                        }
                        Err(_) => {
                            err_streak = err_streak.saturating_add(1);
                            debug!(printer_id = %target.printer_id, "flashforge live poll timed out");
                            if err_streak >= FF_OFFLINE_THRESHOLD && !reported_offline {
                                reported_offline = true;
                                self.emit_printer_status(
                                    &target.printer_id,
                                    false,
                                    "offline",
                                    None,
                                    vec![],
                                )
                                .await;
                            }
                            tokio::time::sleep(next_ff_backoff(err_streak, started.elapsed(), true))
                                .await;
                        }
                    }
                }
            }
        }
    }

    /// Dispatch a `printer_*` RPC operation.
    pub async fn handle_rpc(&self, op: &str, payload: Option<Value>) -> RpcResponse {
        let started = Instant::now();
        let p = payload.unwrap_or_else(|| json!({}));
        let printer_id = p
            .get("target")
            .and_then(|t| t.get("printer_id"))
            .or_else(|| p.get("printer_id"))
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string();
        let action = p
            .get("action")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string();
        let filename = p
            .get("filename")
            .or_else(|| p.get("path"))
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string();

        let res = match op {
            "printer_discover" => self.rpc_discover(p).await,
            "printer_pair" => self.rpc_pair(p).await,
            "printer_connect" => self.rpc_connect(p).await,
            "printer_disconnect" => self.rpc_disconnect(p).await,
            "printer_status" => self.rpc_status(p).await,
            "printer_command" => self.rpc_command(p).await,
            "printer_list_files" => self.rpc_list_files(p).await,
            "printer_fetch_thumbnail" => self.rpc_fetch_thumbnail(p).await,
            "printer_start_print" => self.rpc_start_print(p).await,
            "printer_delete_file" => self.rpc_delete_file(p).await,
            "printer_upload_begin" => self.rpc_upload_begin(p).await,
            "printer_upload_chunk" => self.rpc_upload_chunk(p).await,
            "printer_upload_commit" => self.rpc_upload_commit(p).await,
            "printer_upload_abort" => self.rpc_upload_abort(p).await,
            "printer_timelapse_prepare" => self.rpc_timelapse_prepare(p).await,
            "printer_timelapse_read_chunk" => self.rpc_timelapse_read_chunk(p).await,
            "printer_timelapse_abort" => self.rpc_timelapse_abort(p).await,
            "printer_camera_snapshot" => self.rpc_camera_snapshot(p).await,
            "printer_hms_load" => self.rpc_hms_load(p).await,
            "printer_hms_decode" => self.rpc_hms_decode(p).await,
            "printer_cloud_bambu" => self.rpc_cloud_bambu(p).await,
            "printer_cloud_flashforge" => self.rpc_cloud_flashforge(p).await,
            other => Err(format!("unknown printer RPC operation: {}", other)),
        };
        let elapsed_ms = started.elapsed().as_millis() as u64;
        match res {
            Ok(v) => {
                if matches!(
                    op,
                    "printer_upload_commit"
                        | "printer_start_print"
                        | "printer_pair"
                        | "printer_connect"
                        | "printer_command"
                ) {
                    info!(
                        op,
                        printer_id = %printer_id,
                        action = %action,
                        filename = %filename,
                        elapsed_ms,
                        "printer RPC succeeded"
                    );
                }
                RpcResponse::success(v)
            }
            Err(e) => {
                warn!(
                    op,
                    printer_id = %printer_id,
                    action = %action,
                    filename = %filename,
                    elapsed_ms,
                    error = %e,
                    "printer RPC failed"
                );
                RpcResponse::err(e)
            }
        }
    }

    /// Start pushing JPEG camera frames for `session_id` over the agent WebSocket.
    pub async fn open_camera_stream(&self, req: CameraOpenPayload) -> Result<(), String> {
        let target: PrinterTarget = serde_json::from_value(req.target)
            .map_err(|e| format!("invalid camera target: {}", e))?;
        let fps = req.fps.unwrap_or(DEFAULT_CAMERA_FPS).clamp(1, MAX_CAMERA_FPS);
        let interval = Duration::from_millis((1000 / fps as u64).max(100));

        // Abort any pre-existing stream using the same session_id.
        if let Some(prev) = self.cameras.lock().await.remove(&req.session_id) {
            prev.abort();
        }

        let mut client = build_camera_client(&target)?;
        let out_tx = self.out_tx.clone();
        let session_id = req.session_id.clone();
        let handle = tokio::spawn(async move {
            let reason = loop {
                match tokio::time::timeout(Duration::from_secs(15), client.next_frame()).await {
                    Ok(Ok(frame)) => {
                        let payload = CameraFramePayload {
                            session_id: session_id.clone(),
                            jpeg_b64: B64.encode(&frame.jpeg_bytes),
                            timestamp_ms: frame.timestamp_ms,
                        };
                        let env = Envelope {
                            msg_type: "camera_frame".to_string(),
                            id: None,
                            payload: serde_json::to_value(payload).ok(),
                        };
                        // Drop frame on backpressure rather than stalling the agent WS loop.
                        let _ = out_tx.try_send(env);
                    }
                    Ok(Err(e)) => {
                        break e.to_string();
                    }
                    Err(_) => {
                        break "camera frame read timed out".to_string();
                    }
                }
                tokio::time::sleep(interval).await;
            };
            let exit = CameraExitPayload {
                session_id,
                reason,
            };
            let _ = out_tx
                .try_send(Envelope {
                    msg_type: "camera_exit".to_string(),
                    id: None,
                    payload: serde_json::to_value(exit).ok(),
                });
        });

        self.cameras.lock().await.insert(req.session_id, handle);
        Ok(())
    }

    pub async fn close_camera_stream(&self, session_id: &str) {
        if let Some(handle) = self.cameras.lock().await.remove(session_id) {
            handle.abort();
        }
    }

    async fn get_or_create_session(&self, target: &PrinterTarget) -> Result<Arc<ManagedSession>, String> {
        let fp = target.fingerprint();
        {
            let guard = self.sessions.lock().await;
            if let Some(existing) = guard.get(&target.printer_id) {
                if existing.fingerprint == fp {
                    return Ok(existing.clone());
                }
            }
        }
        let printer = build_unified_printer(target)?;
        let session = Arc::new(ManagedSession {
            fingerprint: fp,
            printer,
        });
        let old = self
            .sessions
            .lock()
            .await
            .insert(target.printer_id.clone(), session.clone());
        if let Some(prev) = old {
            let _ = prev.printer.disconnect().await;
        }
        Ok(session)
    }

    async fn rpc_discover(&self, p: Value) -> Result<Value, String> {
        let timeout_sec = p
            .get("timeout_sec")
            .and_then(Value::as_u64)
            .unwrap_or(6)
            .clamp(1, 15);
        let timeout = Duration::from_secs(timeout_sec);
        let brand = p
            .get("brand")
            .and_then(Value::as_str)
            .unwrap_or("all")
            .to_ascii_lowercase();

        let printers = match brand.as_str() {
            "flashforge" => printer_kit::flashforge::discover_printers(timeout)
                .await
                .map_err(|e| e.to_string())?,
            "bambulab" => printer_kit::bambulab::discover_printers(timeout)
                .await
                .map_err(|e| e.to_string())?,
            _ => printer_kit::discover_all(timeout).await,
        };
        let printers: Vec<Value> = printers
            .into_iter()
            .map(|dp| {
                let b = brand_wire_name(dp.brand);
                let mut v = serde_json::to_value(dp).unwrap_or(Value::Null);
                if let Some(obj) = v.as_object_mut() {
                    obj.insert("brand".into(), json!(b));
                }
                v
            })
            .collect();
        Ok(json!({ "printers": printers }))
    }

    async fn rpc_pair(&self, p: Value) -> Result<Value, String> {
        let brand_str = req_str(&p, "brand")?;
        let brand = parse_brand(&brand_str)?;
        let ip: IpAddr = req_str(&p, "ip")?
            .parse()
            .map_err(|e| format!("invalid ip: {}", e))?;
        let port = p.get("port").and_then(Value::as_u64).map(|v| v as u16);
        let tcp_port = p.get("tcp_port").and_then(Value::as_u64).map(|v| v as u16);
        let serial = opt_non_empty_str(&p, "serial");
        let access_code = opt_non_empty_str(&p, "access_code");
        let model_str = opt_non_empty_str(&p, "model");
        let verify = p.get("verify").and_then(Value::as_bool).unwrap_or(true);
        let timeout_sec = p
            .get("timeout_sec")
            .and_then(Value::as_u64)
            .unwrap_or(3)
            .clamp(0, 15);

        let paired = match brand {
            Brand::FlashForge => {
                let model_hint = model_str.as_deref().and_then(parse_flashforge_model);
                let is_legacy_only = model_hint
                    .map(|m| !m.supports_http_8898() && m.supports_tcp_8899())
                    .unwrap_or(false);

                if !verify {
                    let resolved = model_hint.unwrap_or(FlashForgeModel::Adventurer5MPro);
                    let sn = serial.unwrap_or_else(|| format!("FF-{}", ip));
                    PairedPrinter {
                        id: format!("flashforge:{sn}"),
                        brand: Brand::FlashForge,
                        model: Some(format!("{resolved:?}")),
                        name: format!("{resolved:?}"),
                        serial: sn,
                        ip: Some(ip),
                        port: Some(port.unwrap_or_else(|| {
                            if is_legacy_only {
                                FlashForgeModel::default_tcp_port()
                            } else {
                                FlashForgeModel::default_http_port()
                            }
                        })),
                        access_code,
                        connection_mode: ConnectionMode::Lan,
                        firmware_version: None,
                        verified: false,
                        extra: BTreeMap::new(),
                    }
                } else if is_legacy_only {
                    let resolved = model_hint.unwrap_or(FlashForgeModel::Adventurer3);
                    let tp = tcp_port
                        .or(port)
                        .unwrap_or_else(FlashForgeModel::default_tcp_port);
                    let tcp = LegacyTcpClient::new(SocketAddr::new(ip, tp));
                    tcp.connect().await.map_err(|e| e.to_string())?;
                    let info = tcp.machine_info().await.map_err(|e| e.to_string())?;
                    let _ = tcp.disconnect().await;
                    let sn = serial
                        .or(info.serial_number)
                        .unwrap_or_else(|| format!("FF-{}", ip));
                    let name = info.machine_name.unwrap_or_else(|| format!("{resolved:?}"));
                    let mut extra = BTreeMap::new();
                    if let Some(mac) = info.mac_address {
                        extra.insert("mac_addr".into(), mac);
                    }
                    if let Some(mt) = info.machine_type {
                        extra.insert("machine_type".into(), mt);
                    }
                    PairedPrinter {
                        id: format!("flashforge:{sn}"),
                        brand: Brand::FlashForge,
                        model: Some(format!("{resolved:?}")),
                        name,
                        serial: sn,
                        ip: Some(ip),
                        port: Some(tp),
                        access_code: None,
                        connection_mode: ConnectionMode::Lan,
                        firmware_version: info.firmware,
                        verified: true,
                        extra,
                    }
                } else {
                    let cc = access_code.ok_or_else(|| {
                        "FlashForge HTTP 8898 models require check_code (access_code)".to_string()
                    })?;
                    let http_port = port.unwrap_or_else(FlashForgeModel::default_http_port);
                    let tp = tcp_port.unwrap_or_else(FlashForgeModel::default_tcp_port);
                    printer_kit::flashforge::add_printer_by_check_code_with_ports(
                        ip,
                        http_port,
                        tp,
                        serial,
                        cc,
                        model_hint,
                    )
                    .await
                    .map_err(|e| e.to_string())?
                }
            }
            Brand::BambuLab => {
                let model_hint = model_str
                    .as_deref()
                    .and_then(|s| BambuModel::from_dev_model(s).or_else(|| parse_bambu_model_variant(s)));
                let code = access_code.ok_or_else(|| {
                    "Bambu Lab LAN mode requires an 8-character access_code".to_string()
                })?;
                if !verify {
                    let resolved = model_hint.unwrap_or(BambuModel::P1S);
                    let sn = serial.ok_or_else(|| {
                        "Bambu Lab requires serial when verify=false".to_string()
                    })?;
                    let mut extra = BTreeMap::new();
                    extra.insert("dev_model".into(), resolved.dev_model_code().into());
                    PairedPrinter {
                        id: format!("bambulab:{sn}"),
                        brand: Brand::BambuLab,
                        model: Some(format!("{resolved:?}")),
                        name: format!("{resolved:?}"),
                        serial: sn,
                        ip: Some(ip),
                        port: Some(port.unwrap_or_else(BambuModel::default_mqtt_port)),
                        access_code: Some(code),
                        connection_mode: ConnectionMode::Lan,
                        firmware_version: None,
                        verified: false,
                        extra,
                    }
                } else {
                    let ftps_port = port.unwrap_or_else(BambuModel::default_ftps_port);
                    printer_kit::bambulab::add_printer_by_access_code_with_ftps_port(
                        ip,
                        ftps_port,
                        serial,
                        code,
                        model_hint,
                        Duration::from_secs(timeout_sec),
                    )
                    .await
                    .map_err(|e| e.to_string())?
                }
            }
        };

        let b = brand_wire_name(paired.brand);
        let mut paired_val = serde_json::to_value(paired).unwrap_or(Value::Null);
        if let Some(obj) = paired_val.as_object_mut() {
            obj.insert("brand".into(), json!(b));
        }
        Ok(json!({ "paired": paired_val }))
    }

    async fn rpc_connect(&self, p: Value) -> Result<Value, String> {
        let target: PrinterTarget = serde_json::from_value(
            p.get("target").cloned().unwrap_or(p),
        )
        .map_err(|e| format!("invalid target: {}", e))?;
        let session = self.get_or_create_session(&target).await?;
        session.printer.connect().await.map_err(|e| e.to_string())?;
        Ok(json!({ "connected": true, "camera_info": camera_info_for_target(&target) }))
    }

    async fn rpc_disconnect(&self, p: Value) -> Result<Value, String> {
        let printer_id = req_str(&p, "printer_id")?;
        if let Some(session) = self.sessions.lock().await.remove(&printer_id) {
            let _ = session.printer.disconnect().await;
        }
        Ok(json!({ "disconnected": true }))
    }

    async fn rpc_status(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let include_raw = p.get("include_raw").and_then(Value::as_bool).unwrap_or(false);
        let force_pushall = p.get("force_pushall").and_then(Value::as_bool).unwrap_or(false);
        let session = self.get_or_create_session(&target).await?;

        match &session.printer {
            UnifiedPrinter::BambuLab(bl) => {
                let mut rx = bl.mqtt().subscribe_state();
                let before = bl.mqtt().current_state().await;
                let was_empty = before.print.gcode_state.is_none()
                    && before.print.nozzle_temper.is_none()
                    && before.print.bed_temper.is_none();
                bl.connect().await.map_err(|e| e.to_string())?;
                if force_pushall {
                    let _ = bl.mqtt().pushall(true).await;
                }
                if was_empty || force_pushall {
                    let _ = tokio::time::timeout(Duration::from_secs(2), rx.changed()).await;
                }
                let state = bl.mqtt().current_state().await;
                let status = state.to_unified();
                let cat = self.hms_catalog.read().await;
                let hms_decoded: Vec<HmsDecodedAlert> = state
                    .print
                    .hms
                    .iter()
                    .map(|h| cat.decode(h.attr, h.code))
                    .collect();
                drop(cat);
                let mut out = json!({
                    "status": status,
                    "camera_info": camera_info_for_target(&target),
                    "hms_decoded": hms_decoded,
                });
                if include_raw {
                    out["raw"] = serde_json::to_value(&state).unwrap_or(Value::Null);
                }
                Ok(out)
            }
            UnifiedPrinter::FlashForge(ff) => {
                let status = ff.status().await.map_err(|e| e.to_string())?;
                let mut out = json!({
                    "status": status,
                    "camera_info": camera_info_for_target(&target),
                    "hms_decoded": [],
                });
                if include_raw {
                    if let Some(http) = ff.http() {
                        let detail = http.detail().await.ok();
                        let product = http.product().await.ok();
                        out["raw"] = json!({
                            "detail": detail,
                            "product": product,
                        });
                    }
                }
                Ok(out)
            }
        }
    }

    async fn rpc_command(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let action = req_str(&p, "action")?;
        let params = p.get("params").cloned().unwrap_or_else(|| json!({}));
        let session = self.get_or_create_session(&target).await?;

        // Ensure connected before issuing command.
        if matches!(&session.printer, UnifiedPrinter::BambuLab(_)) {
            session.printer.connect().await.map_err(|e| e.to_string())?;
        } else if let UnifiedPrinter::FlashForge(ff) = &session.printer {
            if let Some(tcp) = ff.tcp() {
                if matches!(
                    action.as_str(),
                    "send_gcode" | "set_fan_speed" | "pause" | "resume" | "cancel" | "home" | "jog"
                ) && ff.http().is_none()
                {
                    tcp.connect().await.map_err(|e| e.to_string())?;
                }
            }
        }

        // Unified actions
        match action.as_str() {
            "pause" => {
                session.printer.pause().await.map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "resume" => {
                session.printer.resume().await.map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "cancel" => {
                session.printer.cancel().await.map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_nozzle_temp" => {
                let idx = params.get("extruder_index").and_then(Value::as_u64).unwrap_or(0) as usize;
                let temp = req_f32(&params, "temp_c")?;
                session
                    .printer
                    .set_nozzle_temp(idx, temp)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_bed_temp" => {
                let temp = req_f32(&params, "temp_c")?;
                session
                    .printer
                    .set_bed_temp(temp)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_chamber_temp" => {
                let temp = req_f32(&params, "temp_c")?;
                session
                    .printer
                    .set_chamber_temp(temp)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_fan_speed" => {
                let target_fan = parse_fan_target(&req_str(&params, "target")?)?;
                let percent = params.get("percent").and_then(Value::as_u64).unwrap_or(0).min(100) as u8;
                session
                    .printer
                    .set_fan_speed(target_fan, percent)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_light" => {
                let on = params.get("on").and_then(Value::as_bool).unwrap_or(false);
                session.printer.set_light(on).await.map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "home" => {
                let mut axes = Vec::new();
                if let Some(arr) = params.get("axes").and_then(Value::as_array) {
                    for v in arr {
                        if let Some(s) = v.as_str() {
                            axes.push(parse_axis(s)?);
                        }
                    }
                }
                session.printer.home(&axes).await.map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "jog" => {
                let axis = parse_axis(&req_str(&params, "axis")?)?;
                let distance_mm = req_f32(&params, "distance_mm")?;
                let feedrate = params
                    .get("feedrate_mm_per_min")
                    .and_then(Value::as_f64)
                    .unwrap_or(3000.0) as f32;
                session
                    .printer
                    .jog(axis, distance_mm, feedrate)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "send_gcode" => {
                let gcode = req_str(&params, "gcode")?;
                let response = session
                    .printer
                    .send_gcode(&gcode)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true, "response": response }));
            }
            _ => {}
        }

        // Brand-specific commands
        match &session.printer {
            UnifiedPrinter::FlashForge(ff) => exec_flashforge_command(ff, &action, &params).await,
            UnifiedPrinter::BambuLab(bl) => exec_bambu_command(bl, &action, &params).await,
        }
    }

    async fn rpc_list_files(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let dir = p.get("dir").and_then(Value::as_str).unwrap_or("/");
        let session = self.get_or_create_session(&target).await?;

        let files = match &session.printer {
            UnifiedPrinter::BambuLab(bl) => match dir {
                "/timelapse" | "timelapse" => bl.list_timelapses().await,
                "/cache" | "cache" => bl.list_cache().await,
                _ => bl.list_files().await,
            },
            UnifiedPrinter::FlashForge(ff) => {
                if ff.http().is_none() {
                    ff.connect().await.map_err(|e| e.to_string())?;
                }
                ff.list_files().await
            }
        }
        .map_err(|e| e.to_string())?;

        Ok(json!({ "dir": dir, "files": files }))
    }

    async fn rpc_fetch_thumbnail(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let filename = req_str(&p, "filename")?;
        let session = self.get_or_create_session(&target).await?;
        if matches!(&session.printer, UnifiedPrinter::FlashForge(ff) if ff.http().is_none()) {
            session.printer.connect().await.map_err(|e| e.to_string())?;
        }
        let bytes = session
            .printer
            .fetch_thumbnail(&filename)
            .await
            .map_err(|e| e.to_string())?;
        let content_type = detect_image_mime(&bytes);
        Ok(json!({
            "content_b64": B64.encode(&bytes),
            "content_type": content_type,
        }))
    }

    async fn rpc_start_print(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let filename = req_str(&p, "filename")?;
        let options = parse_print_options(p.get("options"));
        let session = self.get_or_create_session(&target).await?;

        match &session.printer {
            UnifiedPrinter::FlashForge(ff) => {
                if let Some(http) = ff.http() {
                    let mappings = parse_material_mappings(p.get("material_mappings"));
                    http.print_gcode(&filename, &options, mappings.as_deref())
                        .await
                        .map_err(|e| e.to_string())?;
                } else {
                    ff.connect().await.map_err(|e| e.to_string())?;
                    ff.start_print(&filename, &options)
                        .await
                        .map_err(|e| e.to_string())?;
                }
            }
            UnifiedPrinter::BambuLab(bl) => {
                bl.connect().await.map_err(|e| e.to_string())?;
                let project_url = bl.project_file_url(&filename);
                let md5 = p
                    .get("md5")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .trim()
                    .to_ascii_uppercase();
                let dual_mapping = parse_ams_mapping2(p.get("ams_mapping2"));
                if !dual_mapping.is_empty() {
                    bl.mqtt()
                        .start_project_file_dual(&project_url, &options, &dual_mapping, &md5)
                        .await
                        .map_err(|e| e.to_string())?;
                } else {
                    bl.mqtt()
                        .start_project_file(&project_url, &options, &md5)
                        .await
                        .map_err(|e| e.to_string())?;
                }
            }
        }
        Ok(json!({ "ok": true }))
    }

    async fn rpc_delete_file(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let path = req_str(&p, "path")?;
        let session = self.get_or_create_session(&target).await?;
        match &session.printer {
            UnifiedPrinter::BambuLab(bl) => {
                bl.delete_sd_file(&path).await.map_err(|e| e.to_string())?;
                Ok(json!({ "ok": true }))
            }
            UnifiedPrinter::FlashForge(_) => {
                Err("deleting files is not supported on FlashForge LAN protocol".into())
            }
        }
    }

    async fn rpc_upload_begin(&self, p: Value) -> Result<Value, String> {
        let filename = req_str(&p, "filename")?;
        let safe_name = sanitize_filename(&filename);
        let upload_id = uuid::Uuid::new_v4().to_string();
        let path = std::env::temp_dir().join(format!("infoflow-printer-up-{}.tmp", upload_id));
        std::fs::File::create(&path)
            .map_err(|e| format!("failed to create staging file: {}", e))?;
        self.uploads.lock().await.insert(
            upload_id.clone(),
            StagedFile {
                path,
                filename: safe_name,
                size_bytes: 0,
            },
        );
        Ok(json!({ "upload_id": upload_id }))
    }

    async fn rpc_upload_chunk(&self, p: Value) -> Result<Value, String> {
        let upload_id = req_str(&p, "upload_id")?;
        let chunk_b64 = req_str(&p, "chunk_b64")?;
        let chunk = B64
            .decode(&chunk_b64)
            .map_err(|e| format!("invalid base64 chunk: {}", e))?;
        let mut guard = self.uploads.lock().await;
        let staged = guard
            .get_mut(&upload_id)
            .ok_or_else(|| "upload_id not found".to_string())?;
        let next_size = staged.size_bytes.saturating_add(chunk.len());
        if next_size > MAX_UPLOAD_BYTES {
            guard.remove(&upload_id);
            return Err("uploaded file exceeds 100 MiB limit".into());
        }
        let mut f = std::fs::OpenOptions::new()
            .append(true)
            .open(&staged.path)
            .map_err(|e| format!("failed to open staging file: {}", e))?;
        f.write_all(&chunk)
            .map_err(|e| format!("failed to write chunk: {}", e))?;
        staged.size_bytes = next_size;
        Ok(json!({ "received_bytes": staged.size_bytes }))
    }

    async fn rpc_upload_commit(&self, p: Value) -> Result<Value, String> {
        let upload_id = req_str(&p, "upload_id")?;
        let staged = self
            .uploads
            .lock()
            .await
            .remove(&upload_id)
            .ok_or_else(|| "upload_id not found".to_string())?;
        let filename = opt_non_empty_str(&p, "filename").unwrap_or_else(|| staged.filename.clone());
        let filename = sanitize_filename(&filename);
        let inspect_only = p.get("inspect_only").and_then(Value::as_bool).unwrap_or(false);

        let data = std::fs::read(&staged.path)
            .map_err(|e| format!("failed to read staged upload: {}", e))?;
        drop(staged);

        let threemf_meta = if filename.to_ascii_lowercase().ends_with(".3mf") {
            match printer_kit::bambulab::inspect_3mf(&data) {
                Ok(m) => Some(json!({
                    "plates": m.plates,
                    "md5_hex": m.md5_hex,
                    "thumbnail_png_b64": m.thumbnail_png.as_ref().map(|b| B64.encode(b)),
                    "object_ids": m.object_ids.iter().map(|(id, name)| json!({ "id": id, "name": name })).collect::<Vec<_>>(),
                })),
                Err(e) => {
                    debug!("3mf inspect skipped: {}", e);
                    None
                }
            }
        } else {
            None
        };

        if inspect_only {
            return Ok(json!({
                "filename": filename,
                "size_bytes": data.len(),
                "threemf": threemf_meta,
            }));
        }

        let target = parse_target(&p)?;
        let options = parse_print_options(p.get("options"));
        let session = self.get_or_create_session(&target).await?;

        match &session.printer {
            UnifiedPrinter::FlashForge(ff) => {
                if let Some(http) = ff.http() {
                    let mappings = parse_material_mappings(p.get("material_mappings"));
                    http.upload_gcode(&filename, &data, &options, mappings.as_deref())
                        .await
                        .map_err(|e| e.to_string())?;
                } else {
                    ff.connect().await.map_err(|e| e.to_string())?;
                    ff.upload_file(&filename, &data, &options)
                        .await
                        .map_err(|e| e.to_string())?;
                }
            }
            UnifiedPrinter::BambuLab(bl) => {
                let remote = if filename.starts_with('/') {
                    filename.clone()
                } else {
                    format!("/{filename}")
                };
                bl.ftps()
                    .upload_file(&remote, &data)
                    .await
                    .map_err(|e| e.to_string())?;
                if options.start_immediately {
                    bl.connect().await.map_err(|e| e.to_string())?;
                    let project_url = bl.project_file_url(&remote);
                    let md5 = printer_kit::bambulab::md5_hex(&data).to_ascii_uppercase();
                    let dual_mapping = parse_ams_mapping2(p.get("ams_mapping2"));
                    if !dual_mapping.is_empty() {
                        bl.mqtt()
                            .start_project_file_dual(&project_url, &options, &dual_mapping, &md5)
                            .await
                            .map_err(|e| e.to_string())?;
                    } else {
                        bl.mqtt()
                            .start_project_file(&project_url, &options, &md5)
                            .await
                            .map_err(|e| e.to_string())?;
                    }
                }
            }
        }

        Ok(json!({
            "uploaded": true,
            "filename": filename,
            "size_bytes": data.len(),
            "started": options.start_immediately,
            "threemf": threemf_meta,
        }))
    }

    async fn rpc_upload_abort(&self, p: Value) -> Result<Value, String> {
        let upload_id = req_str(&p, "upload_id")?;
        self.uploads.lock().await.remove(&upload_id);
        Ok(json!({ "aborted": true }))
    }

    async fn rpc_timelapse_prepare(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let filename = req_str(&p, "filename")?;
        let safe_name = sanitize_filename(&filename);
        let session = self.get_or_create_session(&target).await?;
        let bytes = match &session.printer {
            UnifiedPrinter::BambuLab(bl) => bl
                .download_timelapse(&filename)
                .await
                .map_err(|e| e.to_string())?,
            UnifiedPrinter::FlashForge(_) => {
                return Err("LAN timelapse download is only supported on Bambu Lab printers".into());
            }
        };
        let download_id = uuid::Uuid::new_v4().to_string();
        let path = std::env::temp_dir().join(format!("infoflow-printer-tl-{}.tmp", download_id));
        std::fs::write(&path, &bytes)
            .map_err(|e| format!("failed to stage timelapse: {}", e))?;
        let size_bytes = bytes.len();
        self.downloads.lock().await.insert(
            download_id.clone(),
            StagedFile {
                path,
                filename: safe_name.clone(),
                size_bytes,
            },
        );
        Ok(json!({
            "download_id": download_id,
            "size_bytes": size_bytes,
            "filename": safe_name,
        }))
    }

    async fn rpc_timelapse_read_chunk(&self, p: Value) -> Result<Value, String> {
        let download_id = req_str(&p, "download_id")?;
        let offset = p.get("offset").and_then(Value::as_u64).unwrap_or(0);
        let max_bytes = p
            .get("max_bytes")
            .and_then(Value::as_u64)
            .unwrap_or(2 * 1024 * 1024)
            .clamp(1024, 4 * 1024 * 1024) as usize;

        let (chunk, eof, total_bytes) = {
            let guard = self.downloads.lock().await;
            let staged = guard
                .get(&download_id)
                .ok_or_else(|| "download_id not found".to_string())?;
            let total = staged.size_bytes as u64;
            let mut f = std::fs::File::open(&staged.path)
                .map_err(|e| format!("failed to open staged timelapse: {}", e))?;
            f.seek(SeekFrom::Start(offset))
                .map_err(|e| format!("failed to seek staged timelapse: {}", e))?;
            let mut buf = vec![0u8; max_bytes];
            let n = f
                .read(&mut buf)
                .map_err(|e| format!("failed to read staged timelapse: {}", e))?;
            buf.truncate(n);
            let done = offset.saturating_add(n as u64) >= total || n == 0;
            (buf, done, total)
        };
        if eof {
            self.downloads.lock().await.remove(&download_id);
        }
        Ok(json!({
            "chunk_b64": B64.encode(&chunk),
            "eof": eof,
            "total_bytes": total_bytes,
        }))
    }

    async fn rpc_timelapse_abort(&self, p: Value) -> Result<Value, String> {
        let download_id = req_str(&p, "download_id")?;
        self.downloads.lock().await.remove(&download_id);
        Ok(json!({ "aborted": true }))
    }

    async fn rpc_camera_snapshot(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let info = camera_info_for_target(&target);
        if info["protocol"].as_str() == Some("rtsps_322") {
            return Ok(json!({
                "unsupported_snapshot": true,
                "camera_info": info,
            }));
        }
        let mut client = build_camera_client(&target)?;
        let frame = tokio::time::timeout(Duration::from_secs(12), client.snapshot())
            .await
            .map_err(|_| "camera snapshot timed out".to_string())?
            .map_err(|e| e.to_string())?;
        Ok(json!({
            "jpeg_b64": B64.encode(&frame.jpeg_bytes),
            "timestamp_ms": frame.timestamp_ms,
            "camera_info": info,
        }))
    }

    async fn rpc_hms_load(&self, p: Value) -> Result<Value, String> {
        let json_str = req_str(&p, "json_str")?;
        let lang = p.get("lang").and_then(Value::as_str).unwrap_or("zh-cn");
        let mut cat = self.hms_catalog.write().await;
        let loaded = cat
            .load_json_str(&json_str, lang)
            .map_err(|e| e.to_string())?;
        Ok(json!({ "loaded": loaded, "total": cat.len() }))
    }

    async fn rpc_hms_decode(&self, p: Value) -> Result<Value, String> {
        let (attr, code) = if let (Some(a), Some(c)) = (
            p.get("attr").and_then(Value::as_u64),
            p.get("code").and_then(Value::as_u64),
        ) {
            (a, c)
        } else if let Some(ecode) = p.get("ecode").and_then(Value::as_str) {
            parse_hms_ecode_string(ecode)?
        } else {
            return Err("either (attr, code) or ecode is required".into());
        };
        let cat = self.hms_catalog.read().await;
        let decoded = cat.decode(attr, code);
        Ok(json!({ "alert": decoded }))
    }

    async fn rpc_cloud_bambu(&self, p: Value) -> Result<Value, String> {
        let action = req_str(&p, "action")?;
        let params = p.get("params").cloned().unwrap_or_else(|| json!({}));
        let region = match p
            .get("region")
            .and_then(Value::as_str)
            .unwrap_or("china")
            .to_ascii_lowercase()
            .as_str()
        {
            "global" | "us" | "eu" => BambuRegion::Global,
            _ => BambuRegion::China,
        };
        let mut cloud = BambuCloudClient::new(region);
        if let Some(base) = opt_non_empty_str(&p, "base_url") {
            cloud = cloud.with_base_url(base);
        }
        if let Some(tok) = opt_non_empty_str(&p, "token") {
            cloud = cloud.with_token(tok);
        }

        match action.as_str() {
            "login" => {
                let account = req_str(&params, "account")?;
                let password = req_str(&params, "password")?;
                let resp = cloud.login(&account, &password).await.map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(resp).unwrap_or(Value::Null))
            }
            "verify_code" => {
                let account = req_str(&params, "account")?;
                let code = req_str(&params, "code")?;
                let resp = cloud.verify_code(&account, &code).await.map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(resp).unwrap_or(Value::Null))
            }
            "get_bound_devices" => {
                let list = cloud.get_bound_devices().await.map_err(|e| e.to_string())?;
                Ok(json!({ "devices": list }))
            }
            "bind_device_with_pin" => {
                let device_id = req_str(&params, "device_id")?;
                let device_name = req_str(&params, "device_name")?;
                let bind_code = req_str(&params, "bind_code")?;
                cloud
                    .bind_device_with_pin(&device_id, &device_name, &bind_code)
                    .await
                    .map_err(|e| e.to_string())
            }
            "unbind_device" => {
                let dev_id = req_str(&params, "dev_id")?;
                cloud.unbind_device(&dev_id).await.map_err(|e| e.to_string())
            }
            "rename_device" => {
                let dev_id = req_str(&params, "dev_id")?;
                let new_name = req_str(&params, "new_name")?;
                cloud
                    .rename_device(&dev_id, &new_name)
                    .await
                    .map_err(|e| e.to_string())
            }
            "get_ttcode" => {
                let dev_id = req_str(&params, "dev_id")?;
                cloud.get_ttcode(&dev_id).await.map_err(|e| e.to_string())
            }
            "list_tasks" => {
                let limit = params.get("limit").and_then(Value::as_u64).unwrap_or(20) as u32;
                let tasks = cloud.list_tasks(limit).await.map_err(|e| e.to_string())?;
                Ok(json!({ "tasks": tasks }))
            }
            "list_projects" => cloud.list_projects().await.map_err(|e| e.to_string()),
            "create_project" => cloud.create_project(&params).await.map_err(|e| e.to_string()),
            "get_slicer_settings" => cloud.get_slicer_settings().await.map_err(|e| e.to_string()),
            "get_user_uid" => {
                let uid = cloud.get_user_uid().await.map_err(|e| e.to_string())?;
                Ok(json!({ "uid": uid }))
            }
            "get_device_versions" => cloud.get_device_versions().await.map_err(|e| e.to_string()),
            "cloud_mqtt_config" => {
                let user_id = req_str(&params, "user_id")?;
                let serial = req_str(&params, "serial")?;
                let cfg = cloud
                    .cloud_mqtt_config(user_id, serial)
                    .map_err(|e| e.to_string())?;
                Ok(json!({
                    "host": cfg.host,
                    "port": cfg.port,
                    "serial": cfg.serial,
                    "username": cfg.username,
                    "report_topic": cfg.report_topic(),
                    "request_topic": cfg.request_topic(),
                }))
            }
            other => Err(format!("unsupported Bambu cloud action: {}", other)),
        }
    }

    async fn rpc_cloud_flashforge(&self, p: Value) -> Result<Value, String> {
        let action = req_str(&p, "action")?;
        let params = p.get("params").cloned().unwrap_or_else(|| json!({}));
        let base_url = opt_non_empty_str(&p, "base_url").unwrap_or_else(|| FDM_CLOUD_BASE.to_string());
        let mut cloud = FlashForgeCloudClient::new(base_url);
        if let Some(tok) = opt_non_empty_str(&p, "token") {
            cloud = cloud.with_token(tok);
        }

        match action.as_str() {
            "oauth_password_login" => {
                let client_id = req_str(&params, "client_id")?;
                let username = req_str(&params, "username")?;
                let password = req_str(&params, "password")?;
                let tok = cloud
                    .oauth_password_login(&client_id, &username, &password)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(tok).unwrap_or(Value::Null))
            }
            "send_mobile_captcha" => {
                let account = req_str(&params, "account")?;
                cloud
                    .send_mobile_captcha(&account)
                    .await
                    .map_err(|e| e.to_string())
            }
            "oauth_captcha_login" => {
                let client_id = req_str(&params, "client_id")?;
                let username = req_str(&params, "username")?;
                let captcha = req_str(&params, "captcha")?;
                let tok = cloud
                    .oauth_captcha_login(&client_id, &username, &captcha)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(tok).unwrap_or(Value::Null))
            }
            "oauth_refresh_token" => {
                let client_id = req_str(&params, "client_id")?;
                let refresh_token = req_str(&params, "refresh_token")?;
                let tok = cloud
                    .oauth_refresh_token(&client_id, &refresh_token)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(tok).unwrap_or(Value::Null))
            }
            "list_devices" => cloud.list_devices().await.map_err(|e| e.to_string()),
            "list_devices_paged" => {
                let current_page = params.get("current_page").and_then(Value::as_u64).unwrap_or(1) as u32;
                let page_size = params.get("page_size").and_then(Value::as_u64).unwrap_or(20) as u32;
                let app_id = params.get("app_id").and_then(Value::as_i64).unwrap_or(0);
                let platform = params.get("platform").and_then(Value::as_i64).unwrap_or(0);
                cloud
                    .list_devices_paged(current_page, page_size, app_id, platform)
                    .await
                    .map_err(|e| e.to_string())
            }
            "device_details" => cloud.device_details().await.map_err(|e| e.to_string()),
            "device_details_by_id" => {
                let device_id = req_str(&params, "device_id")?;
                cloud
                    .device_details_by_id(&device_id)
                    .await
                    .map_err(|e| e.to_string())
            }
            "bind_device" => {
                let sn = req_str(&params, "serial_number")?;
                let cc = req_str(&params, "check_code")?;
                let name = req_str(&params, "device_name")?;
                cloud
                    .bind_device(&sn, &cc, &name)
                    .await
                    .map_err(|e| e.to_string())
            }
            "unbind_device" => {
                let device_id = req_str(&params, "device_id")?;
                cloud
                    .unbind_device(&device_id)
                    .await
                    .map_err(|e| e.to_string())
            }
            "mqtt_config" => {
                let cfg = cloud.mqtt_config().await.map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(cfg).unwrap_or(Value::Null))
            }
            "create_command" => cloud.create_command(&params).await.map_err(|e| e.to_string()),
            "list_local_files" => {
                let device_id = req_str(&params, "device_id")?;
                cloud
                    .list_local_files(&device_id)
                    .await
                    .map_err(|e| e.to_string())
            }
            "start_local_job" => cloud.start_local_job(&params).await.map_err(|e| e.to_string()),
            "list_timelapse_videos" => {
                let device_id = req_str(&params, "device_id")?;
                let page_size = params.get("page_size").and_then(Value::as_u64).unwrap_or(20) as u32;
                let videos = cloud
                    .list_timelapse_videos(&device_id, page_size)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(json!({ "videos": videos }))
            }
            "batch_timelapse" => cloud.batch_timelapse(&params).await.map_err(|e| e.to_string()),
            "get_upload_config" => cloud.get_upload_config().await.map_err(|e| e.to_string()),
            "create_cloud_slicer_job" => cloud
                .create_cloud_slicer_job(&params)
                .await
                .map_err(|e| e.to_string()),
            "list_print_history" => cloud.list_print_history().await.map_err(|e| e.to_string()),
            "check_software_update" => cloud
                .check_software_update()
                .await
                .map_err(|e| e.to_string()),
            other => Err(format!("unsupported FlashForge cloud action: {}", other)),
        }
    }
}

async fn exec_flashforge_command(
    ff: &FlashForgeClient,
    action: &str,
    params: &Value,
) -> Result<Value, String> {
    let http = ff
        .http()
        .ok_or_else(|| format!("action '{}' requires FlashForge HTTP 8898", action))?;
    match action {
        "set_speed_adjust" => {
            let percent = params.get("percent").and_then(Value::as_u64).unwrap_or(100) as u32;
            http.set_speed_adjust(percent).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_z_offset" => {
            let delta = req_f32(params, "delta_mm")?;
            http.set_z_offset(delta).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_auto_shutdown" => {
            let enabled = params.get("enabled").and_then(Value::as_bool).unwrap_or(false);
            let delay = params.get("delay_minutes").and_then(Value::as_u64).unwrap_or(10) as u32;
            http.set_auto_shutdown(enabled, delay)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "clear_status" => {
            http.clear_status().await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "clear_error_code" => {
            http.clear_error_code().await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "load_filament" => {
            let temp = params.get("temp_c").and_then(Value::as_u64).unwrap_or(220) as u16;
            let len = params.get("length_mm").and_then(Value::as_f64).unwrap_or(50.0) as f32;
            http.load_filament(temp, len).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "unload_filament" => {
            let temp = params.get("temp_c").and_then(Value::as_u64).unwrap_or(220) as u16;
            let len = params.get("length_mm").and_then(Value::as_f64).unwrap_or(50.0) as f32;
            http.unload_filament(temp, len).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_circulation" => {
            let internal = params.get("internal_open").and_then(Value::as_bool).unwrap_or(false);
            let external = params.get("external_open").and_then(Value::as_bool).unwrap_or(false);
            http.set_circulation(internal, external)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_clear_fan" => {
            let open = params.get("open").and_then(Value::as_bool).unwrap_or(false);
            http.set_clear_fan(open).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_camera_stream" => {
            let open = params.get("open").and_then(Value::as_bool).unwrap_or(false);
            http.set_camera_stream(open).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_first_layer_detect" => {
            let open = params.get("open").and_then(Value::as_bool).unwrap_or(false);
            http.set_first_layer_detect(open)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_plate_detect" => {
            let open = params.get("open").and_then(Value::as_bool).unwrap_or(false);
            http.set_plate_detect(open).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_load_slot" => {
            let slot_id = params.get("slot_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            http.ifs_load_slot(slot_id).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_unload_slot" => {
            let slot_id = params.get("slot_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            http.ifs_unload_slot(slot_id).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_configure_slot" => {
            let slot_id = params.get("slot_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let material = req_str(params, "material_name")?;
            let color = req_str(params, "color_hex")?;
            http.ifs_configure_slot(slot_id, &material, &color)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_command" => {
            http.ifs_command(params.clone()).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_config" => {
            http.ifs_config(params.clone()).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ipd_ms_command" => {
            http.ipd_ms_command(params.clone())
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ipd_ms_config" => {
            http.ipd_ms_config(params.clone())
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "product_info" => {
            let info = http.product().await.map_err(|e| e.to_string())?;
            Ok(json!({ "product": info }))
        }
        "query_firmware_update" => {
            let val = http
                .query_firmware_update()
                .await
                .map_err(|e| e.to_string())?;
            Ok(val)
        }
        "trigger_log_upload" => {
            let feedback_id = req_str(params, "feedback_id")?;
            let client_type = params
                .get("client_type")
                .and_then(Value::as_str)
                .unwrap_or("infoflow-web");
            http.trigger_log_upload(&feedback_id, client_type)
                .await
                .map_err(|e| e.to_string())
        }
        "notify_wan_bind" => http
            .notify_wan_bind(params.clone())
            .await
            .map_err(|e| e.to_string()),
        "raw_control" => {
            let cmd = req_str(params, "cmd")?;
            let args = params.get("args").cloned().unwrap_or_else(|| json!({}));
            http.control(&cmd, args).await.map_err(|e| e.to_string())
        }
        other => Err(format!("unsupported FlashForge command: {}", other)),
    }
}

async fn exec_bambu_command(
    bl: &BambuClient,
    action: &str,
    params: &Value,
) -> Result<Value, String> {
    let mqtt = bl.mqtt();
    match action {
        "set_speed_level" => {
            let level = params.get("level").and_then(Value::as_u64).unwrap_or(2) as u8;
            mqtt.set_speed_level(level).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ledctrl" => {
            let node = params.get("node").and_then(Value::as_str).unwrap_or("chamber_light");
            let mode = params.get("mode").and_then(Value::as_str).unwrap_or("on");
            mqtt.set_light(node, mode).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "skip_objects" => {
            let ids: Vec<u32> = params
                .get("obj_ids")
                .and_then(Value::as_array)
                .map(|arr| {
                    arr.iter()
                        .filter_map(|v| v.as_u64().map(|n| n as u32))
                        .collect()
                })
                .unwrap_or_default();
            mqtt.skip_objects(&ids).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_ams_filament" => {
            let ams_id = params.get("ams_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let tray_id = params.get("tray_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let tray_info_idx = params
                .get("tray_info_idx")
                .and_then(Value::as_str)
                .unwrap_or("GFA00");
            let tray_type = params
                .get("tray_type")
                .and_then(Value::as_str)
                .unwrap_or("PLA");
            let tray_color = params
                .get("tray_color")
                .and_then(Value::as_str)
                .unwrap_or("FFFFFFFF");
            let min_t = params.get("nozzle_temp_min").and_then(Value::as_u64).unwrap_or(190) as u16;
            let max_t = params.get("nozzle_temp_max").and_then(Value::as_u64).unwrap_or(230) as u16;
            mqtt.set_ams_filament(ams_id, tray_id, tray_info_idx, tray_type, tray_color, min_t, max_t)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "start_ams_drying" => {
            let ams_id = params.get("ams_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let temp_c = params.get("temp_c").and_then(Value::as_u64).unwrap_or(55) as u16;
            let hours = params.get("hours").and_then(Value::as_u64).unwrap_or(8) as u16;
            let rotate = params.get("rotate_tray").and_then(Value::as_bool).unwrap_or(true);
            mqtt.start_ams_drying(ams_id, temp_c, hours, rotate)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "stop_ams_drying" => {
            let ams_id = params.get("ams_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            mqtt.stop_ams_drying(ams_id)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ams_control" => {
            let param = req_str(params, "param")?;
            mqtt.ams_control(&param).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ams_user_setting" => {
            let ams_id = params.get("ams_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let startup = params
                .get("startup_read_option")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            let tray = params
                .get("tray_read_option")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            mqtt.ams_user_setting(ams_id, startup, tray)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ams_change_filament" => {
            let target_tray = params.get("target_tray").and_then(Value::as_u64).unwrap_or(0) as u8;
            let curr_temp = params.get("curr_temp").and_then(Value::as_u64).unwrap_or(220) as u16;
            let tar_temp = params.get("tar_temp").and_then(Value::as_u64).unwrap_or(220) as u16;
            mqtt.ams_change_filament(target_tray, curr_temp, tar_temp)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "unload_filament" => {
            mqtt.unload_filament().await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_nozzle_accessory" => {
            let diameter = params
                .get("diameter_mm")
                .and_then(Value::as_f64)
                .unwrap_or(0.4) as f32;
            let nozzle_type = params
                .get("nozzle_type")
                .and_then(Value::as_str)
                .unwrap_or("hardened_steel");
            mqtt.set_nozzle_accessory(diameter, nozzle_type)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "run_calibration" => {
            let bitmask = params.get("option_bitmask").and_then(Value::as_u64).unwrap_or(0) as u32;
            mqtt.run_calibration(bitmask)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_print_options" => {
            let opts: PrinterOptions = serde_json::from_value(params.clone())
                .map_err(|e| format!("invalid print_options: {}", e))?;
            mqtt.set_print_options(&opts)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "extrusion_cali_get" => {
            let d = params
                .get("nozzle_diameter")
                .and_then(Value::as_f64)
                .unwrap_or(0.4) as f32;
            mqtt.extrusion_cali_get(d).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "extrusion_cali_sel" => {
            let tray_id = params.get("tray_id").and_then(Value::as_u64).unwrap_or(0) as u8;
            let cali_idx = params.get("cali_idx").and_then(Value::as_i64).unwrap_or(-1) as i32;
            mqtt.extrusion_cali_sel(tray_id, cali_idx)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "extrusion_cali_set" => {
            let profile: ExtrusionCalibrationProfile = serde_json::from_value(params.clone())
                .map_err(|e| format!("invalid extrusion calibration profile: {}", e))?;
            mqtt.extrusion_cali_set(&profile)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "xcam_control" => {
            let module = req_str(params, "module_name")?;
            let enable = params.get("enable").and_then(Value::as_bool).unwrap_or(false);
            if let Some(sens) = opt_non_empty_str(params, "sensitivity") {
                mqtt.xcam_control_with_sensitivity(&module, enable, &sens)
                    .await
                    .map_err(|e| e.to_string())?;
            } else {
                mqtt.xcam_control(&module, enable)
                    .await
                    .map_err(|e| e.to_string())?;
            }
            Ok(json!({ "ok": true }))
        }
        "pushall" => {
            let force = params.get("force").and_then(Value::as_bool).unwrap_or(true);
            mqtt.pushall(force).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "get_version" => {
            mqtt.get_version().await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "confirm_upgrade" => {
            let module = params.get("module").and_then(Value::as_str).unwrap_or("ota");
            let version = req_str(params, "version")?;
            mqtt.confirm_upgrade(module, &version)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "confirm_consistency" => {
            mqtt.confirm_consistency().await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        other => Err(format!("unsupported Bambu Lab command: {}", other)),
    }
}

fn build_unified_printer(target: &PrinterTarget) -> Result<UnifiedPrinter, String> {
    match target.brand {
        Brand::FlashForge => {
            let model = target
                .model
                .as_deref()
                .and_then(parse_flashforge_model)
                .unwrap_or(FlashForgeModel::Adventurer5MPro);
            let http_port = if model.supports_http_8898() {
                Some(target.port.unwrap_or_else(FlashForgeModel::default_http_port))
            } else {
                None
            };
            let tcp_port = if model.supports_tcp_8899() {
                Some(
                    target
                        .tcp_port
                        .or_else(|| if http_port.is_none() { target.port } else { None })
                        .unwrap_or_else(FlashForgeModel::default_tcp_port),
                )
            } else {
                None
            };
            let client = FlashForgeClient::with_ports(
                model,
                target.ip,
                http_port,
                tcp_port,
                target.serial.clone(),
                target.access_code.clone(),
            )
            .map_err(|e| e.to_string())?;
            Ok(UnifiedPrinter::FlashForge(client))
        }
        Brand::BambuLab => {
            let model = target
                .model
                .as_deref()
                .and_then(|s| BambuModel::from_dev_model(s).or_else(|| parse_bambu_model_variant(s)))
                .unwrap_or(BambuModel::P1S);
            let serial = target
                .serial
                .clone()
                .filter(|s| !s.trim().is_empty())
                .ok_or_else(|| "Bambu Lab printer requires serial".to_string())?;
            let access_code = target
                .access_code
                .clone()
                .filter(|s| !s.trim().is_empty())
                .ok_or_else(|| "Bambu Lab printer requires access_code".to_string())?;
            Ok(UnifiedPrinter::bambulab(model, target.ip, serial, access_code))
        }
    }
}

fn build_camera_client(target: &PrinterTarget) -> Result<Box<dyn CameraClient>, String> {
    match target.brand {
        Brand::FlashForge => {
            if let Some(url) = target.camera_stream_url.as_deref().filter(|s| !s.trim().is_empty()) {
                let snap_url = url.replace("action=stream", "action=snapshot");
                Ok(Box::new(MjpegCameraClient::new(url, snap_url)))
            } else {
                Ok(Box::new(MjpegCameraClient::from_ip(
                    target.ip,
                    FlashForgeModel::default_camera_port(),
                )))
            }
        }
        Brand::BambuLab => {
            let model = target
                .model
                .as_deref()
                .and_then(|s| BambuModel::from_dev_model(s).or_else(|| parse_bambu_model_variant(s)))
                .unwrap_or(BambuModel::P1S);
            let code = target
                .access_code
                .clone()
                .filter(|s| !s.trim().is_empty())
                .ok_or_else(|| "Bambu Lab camera requires access_code".to_string())?;
            match model.camera_protocol() {
                printer_kit::bambulab::CameraProtocol::Port6000Jpeg => Ok(Box::new(
                    printer_kit::bambulab::Port6000CameraClient::new(target.ip, code),
                )),
                printer_kit::bambulab::CameraProtocol::Rtsps322 => {
                    Err("RTSPS 322 models do not support direct JPEG frame capture".into())
                }
            }
        }
    }
}

fn camera_info_for_target(target: &PrinterTarget) -> Value {
    match target.brand {
        Brand::FlashForge => {
            let stream_url = target
                .camera_stream_url
                .clone()
                .filter(|s| !s.trim().is_empty())
                .unwrap_or_else(|| {
                    format!(
                        "http://{}:{}/?action=stream",
                        target.ip,
                        FlashForgeModel::default_camera_port()
                    )
                });
            json!({
                "supported": true,
                "protocol": "mjpeg_8080",
                "stream_url": stream_url,
            })
        }
        Brand::BambuLab => {
            let model = target
                .model
                .as_deref()
                .and_then(|s| BambuModel::from_dev_model(s).or_else(|| parse_bambu_model_variant(s)))
                .unwrap_or(BambuModel::P1S);
            match model.camera_protocol() {
                printer_kit::bambulab::CameraProtocol::Port6000Jpeg => json!({
                    "supported": true,
                    "protocol": "port_6000_jpeg",
                }),
                printer_kit::bambulab::CameraProtocol::Rtsps322 => {
                    let rtsps_url = target.access_code.as_deref().map(|code| {
                        RtspsCameraInfo::new(target.ip, code).url()
                    });
                    json!({
                        "supported": true,
                        "protocol": "rtsps_322",
                        "rtsps_url": rtsps_url,
                    })
                }
            }
        }
    }
}

fn parse_target(p: &Value) -> Result<PrinterTarget, String> {
    let raw = p
        .get("target")
        .cloned()
        .ok_or_else(|| "missing target".to_string())?;
    serde_json::from_value(raw).map_err(|e| format!("invalid target: {}", e))
}

fn parse_brand(s: &str) -> Result<Brand, String> {
    match s.trim().to_ascii_lowercase().replace(['_', '-'], "").as_str() {
        "flashforge" | "ff" => Ok(Brand::FlashForge),
        "bambulab" | "bambu" | "bl" => Ok(Brand::BambuLab),
        other => Err(format!("unsupported brand: {}", other)),
    }
}

pub fn parse_flashforge_model(s: &str) -> Option<FlashForgeModel> {
    match s.trim().to_ascii_lowercase().replace([' ', '_', '-'], "").as_str() {
        "adventurer3" => Some(FlashForgeModel::Adventurer3),
        "adventurer4" => Some(FlashForgeModel::Adventurer4),
        "guider2s" => Some(FlashForgeModel::Guider2s),
        "guider3ultra" => Some(FlashForgeModel::Guider3Ultra),
        "adventurer5m" | "ad5m" => Some(FlashForgeModel::Adventurer5M),
        "adventurer5mpro" | "ad5mpro" => Some(FlashForgeModel::Adventurer5MPro),
        "adventurera5" | "a5" => Some(FlashForgeModel::AdventurerA5),
        "ad5x" => Some(FlashForgeModel::Ad5x),
        "creator5" => Some(FlashForgeModel::Creator5),
        "creator5pro" => Some(FlashForgeModel::Creator5Pro),
        "guider4" => Some(FlashForgeModel::Guider4),
        "guider4pro" => Some(FlashForgeModel::Guider4Pro),
        _ => None,
    }
}

pub fn parse_bambu_model_variant(s: &str) -> Option<BambuModel> {
    match s.trim().to_ascii_lowercase().replace([' ', '_', '-'], "").as_str() {
        "x1" => Some(BambuModel::X1),
        "x1c" | "x1carbon" => Some(BambuModel::X1C),
        "x1e" => Some(BambuModel::X1E),
        "p1p" => Some(BambuModel::P1P),
        "p1s" => Some(BambuModel::P1S),
        "a1mini" => Some(BambuModel::A1Mini),
        "a1" => Some(BambuModel::A1),
        "h2d" => Some(BambuModel::H2D),
        "h2dpro" => Some(BambuModel::H2DPro),
        "h2s" => Some(BambuModel::H2S),
        "h2c" => Some(BambuModel::H2C),
        "p2s" => Some(BambuModel::P2S),
        "x2d" => Some(BambuModel::X2D),
        _ => None,
    }
}

fn parse_axis(s: &str) -> Result<Axis, String> {
    match s.trim().to_ascii_uppercase().as_str() {
        "X" => Ok(Axis::X),
        "Y" => Ok(Axis::Y),
        "Z" => Ok(Axis::Z),
        "E" => Ok(Axis::E),
        other => Err(format!("invalid axis: {}", other)),
    }
}

fn parse_fan_target(s: &str) -> Result<FanTarget, String> {
    match s.trim().to_ascii_lowercase().as_str() {
        "part_cooling" | "part" => Ok(FanTarget::PartCooling),
        "auxiliary" | "aux" => Ok(FanTarget::Auxiliary),
        "chamber" => Ok(FanTarget::Chamber),
        "internal_filter" | "internal" => Ok(FanTarget::InternalFilter),
        "external_filter" | "external" => Ok(FanTarget::ExternalFilter),
        other => Err(format!("invalid fan target: {}", other)),
    }
}

fn parse_print_options(val: Option<&Value>) -> PrintOptions {
    val.and_then(|v| serde_json::from_value(v.clone()).ok())
        .unwrap_or_default()
}

fn parse_material_mappings(val: Option<&Value>) -> Option<Vec<MaterialMapping>> {
    val.and_then(|v| serde_json::from_value::<Vec<MaterialMapping>>(v.clone()).ok())
        .filter(|v| !v.is_empty())
}

fn parse_ams_mapping2(val: Option<&Value>) -> Vec<(u8, u8)> {
    val.and_then(Value::as_array)
        .map(|arr| {
            arr.iter()
                .filter_map(|item| {
                    if let Some(pair) = item.as_array() {
                        if pair.len() == 2 {
                            return Some((
                                pair[0].as_u64()? as u8,
                                pair[1].as_u64()? as u8,
                            ));
                        }
                    }
                    let ams_id = item.get("ams_id")?.as_u64()? as u8;
                    let slot_id = item.get("slot_id")?.as_u64()? as u8;
                    Some((ams_id, slot_id))
                })
                .collect()
        })
        .unwrap_or_default()
}

fn parse_hms_ecode_string(raw: &str) -> Result<(u64, u64), String> {
    let hex_only: String = raw
        .trim()
        .strip_prefix("HMS_")
        .unwrap_or(raw.trim())
        .chars()
        .filter(|c| c.is_ascii_hexdigit())
        .collect();
    if hex_only.len() != 16 {
        return Err("ecode must contain 16 hexadecimal characters".into());
    }
    let attr = u64::from_str_radix(&hex_only[0..8], 16)
        .map_err(|e| format!("invalid attr hex: {}", e))?;
    let code = u64::from_str_radix(&hex_only[8..16], 16)
        .map_err(|e| format!("invalid code hex: {}", e))?;
    Ok((attr, code))
}

fn sanitize_filename(raw: &str) -> String {
    let base = raw
        .replace('\\', "/")
        .rsplit('/')
        .next()
        .unwrap_or("file.bin")
        .trim()
        .to_string();
    let cleaned: String = base
        .chars()
        .filter(|c| !c.is_control() && *c != '/' && *c != '\\' && *c != '"')
        .collect();
    if cleaned.is_empty() || cleaned == "." || cleaned == ".." {
        "file.bin".into()
    } else {
        cleaned
    }
}

fn detect_image_mime(bytes: &[u8]) -> &'static str {
    if bytes.starts_with(&[0x89, 0x50, 0x4E, 0x47]) {
        "image/png"
    } else if bytes.starts_with(&[0xFF, 0xD8]) {
        "image/jpeg"
    } else {
        "application/octet-stream"
    }
}

fn req_str(v: &Value, key: &str) -> Result<String, String> {
    v.get(key)
        .and_then(Value::as_str)
        .map(|s| s.to_string())
        .filter(|s| !s.is_empty())
        .ok_or_else(|| format!("missing required field '{}'", key))
}

fn opt_non_empty_str(v: &Value, key: &str) -> Option<String> {
    v.get(key)
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(String::from)
}

fn req_f32(v: &Value, key: &str) -> Result<f32, String> {
    v.get(key)
        .and_then(Value::as_f64)
        .map(|n| n as f32)
        .ok_or_else(|| format!("missing numeric field '{}'", key))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_models_and_hms_ecodes() {
        assert_eq!(parse_flashforge_model("ad5x"), Some(FlashForgeModel::Ad5x));
        assert_eq!(
            parse_flashforge_model("Adventurer 5M Pro"),
            Some(FlashForgeModel::Adventurer5MPro)
        );
        assert_eq!(
            parse_flashforge_model("Creator5Pro"),
            Some(FlashForgeModel::Creator5Pro)
        );
        assert_eq!(parse_bambu_model_variant("X1-Carbon"), Some(BambuModel::X1C));
        assert_eq!(parse_bambu_model_variant("A1 Mini"), Some(BambuModel::A1Mini));
        assert_eq!(parse_bambu_model_variant("H2DPro"), Some(BambuModel::H2DPro));

        let (attr, code) = parse_hms_ecode_string("HMS_0C00_0200_0001_0001").unwrap();
        assert_eq!(attr, 0x0C00_0200);
        assert_eq!(code, 0x0001_0001);
        assert!(parse_hms_ecode_string("bad").is_err());
    }

    #[test]
    fn sanitizes_filenames() {
        assert_eq!(sanitize_filename("../../evil/benchy.3mf"), "benchy.3mf");
        assert_eq!(sanitize_filename("C:\\tmp\\a.gcode"), "a.gcode");
        assert_eq!(sanitize_filename(".."), "file.bin");
    }

    #[test]
    fn flashforge_live_backoff_adapts() {
        assert_eq!(next_ff_backoff(0, Duration::from_millis(40), false), Duration::from_millis(250));
        assert_eq!(next_ff_backoff(0, Duration::from_millis(400), false), Duration::from_millis(600));
        assert_eq!(next_ff_backoff(0, Duration::from_secs(10), false), Duration::from_secs(5));
        assert_eq!(next_ff_backoff(1, Duration::ZERO, true), Duration::from_secs(1));
        assert_eq!(next_ff_backoff(2, Duration::ZERO, true), Duration::from_secs(2));
        assert_eq!(next_ff_backoff(5, Duration::ZERO, true), Duration::from_secs(5));
    }
}
