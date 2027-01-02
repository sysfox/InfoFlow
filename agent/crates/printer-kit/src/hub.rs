use crate::{
    Axis, Brand, CameraClient, ConnectionMode, ExtrusionCalibrationProfile, FanStatus, FanTarget,
    HmsDecodedAlert, PairedPrinter, PrintOptions, PrinterClient, PrinterOptions, PrinterState,
    PrinterStatus, Temperature, UnifiedPrinter,
};
use agent_common::protocol::{
    CameraExitPayload, CameraFramePayload, CameraOpenPayload, Envelope, PrinterStatusPushPayload,
    RpcResponse,
};
use bambulab::{
    extract_plate_thumbnail, mqtt::commands as bambu_commands, resolve_upload_md5,
    AmsChangeFilamentParams, AmsDryingParams, AmsFilamentSettingParams, AmsUserSettingParams,
    BambuClient, BambuCloudClient, BambuModel, BambuRegion, ExtrusionCaliGetParams,
    ExtrusionCaliSelParams, ExtrusionCaliSetFilament, ExtrusionCaliSetLegacyParams, HmsCatalog,
    RtspsCameraInfo, DEFAULT_JOG_FEEDRATE_E, DEFAULT_JOG_FEEDRATE_XYZ,
};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use flashforge::{
    FlashForgeClient, FlashForgeCloudClient, FlashForgeModel, LegacyTcpClient, MaterialMapping,
    MjpegCameraClient, PrinterDetail, FDM_CLOUD_BASE,
};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{json, Value};
use std::collections::{BTreeMap, HashMap};
use std::io::{Read, Seek, SeekFrom};
use std::net::{IpAddr, SocketAddr};
use std::path::PathBuf;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::io::AsyncWriteExt;
use tokio::sync::{mpsc, watch, Mutex, RwLock};
use tokio::task::JoinHandle;
use tracing::{debug, info, warn};

const MAX_UPLOAD_BYTES: usize = 100 * 1024 * 1024; // 100 MiB
const DEFAULT_CAMERA_FPS: u8 = 5;
const MAX_CAMERA_FPS: u8 = 10;
const MAX_CACHED_MD5S: usize = 256;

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

const MAX_STAGED_FILES: usize = 32;
const STAGED_FILE_TTL: Duration = Duration::from_secs(30 * 60);
const MAX_DOWNLOAD_BYTES: u64 = 256 * 1024 * 1024;

struct StagedFile {
    path: PathBuf,
    filename: String,
    size_bytes: usize,
    created_at: Instant,
}

impl Drop for StagedFile {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.path);
    }
}

fn prune_staged_files(map: &mut HashMap<String, StagedFile>) {
    let now = Instant::now();
    map.retain(|_, f| now.duration_since(f.created_at) < STAGED_FILE_TTL);
}

fn create_secure_temp_file(path: &std::path::Path) -> Result<std::fs::File, String> {
    let mut opts = std::fs::OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600).custom_flags(libc::O_NOFOLLOW);
    }
    opts.open(path)
        .map_err(|e| format!("failed to create staging file: {}", e))
}

struct LivePrinterTask {
    fingerprint: String,
    handle: JoinHandle<()>,
}

const PRINTER_LIVE_MIN_INTERVAL: Duration = Duration::from_millis(200);
const BAMBU_LIVE_HEARTBEAT_TIMEOUT: Duration = Duration::from_secs(45);
const FF_LIVE_BASE_INTERVAL: Duration = Duration::from_millis(1000);
const FF_LIVE_MAX_INTERVAL: Duration = Duration::from_secs(5);
const FF_LIVE_RPC_TIMEOUT: Duration = Duration::from_secs(8);
const FF_OFFLINE_THRESHOLD: u32 = 3;

fn printer_state_wire_name(state: &PrinterState) -> String {
    match state {
        PrinterState::Idle => "idle".to_string(),
        PrinterState::Preparing => "preparing".to_string(),
        PrinterState::Printing => "printing".to_string(),
        PrinterState::Paused => "paused".to_string(),
        PrinterState::Finished => "finished".to_string(),
        PrinterState::Cancelled => "cancelled".to_string(),
        PrinterState::Error => "error".to_string(),
        PrinterState::Offline => "offline".to_string(),
        PrinterState::Unknown(s) => s.to_ascii_lowercase(),
    }
}

fn next_ff_backoff(current_err_streak: u32, elapsed: Duration, failed: bool) -> Duration {
    if failed {
        let shift = current_err_streak.min(4);
        let ms = 1000u64
            .saturating_mul(1u64 << shift)
            .min(FF_LIVE_MAX_INTERVAL.as_millis() as u64);
        return Duration::from_millis(ms);
    }
    if elapsed >= Duration::from_millis(500) {
        let scaled = Duration::from_millis(((elapsed.as_millis() as f64) * 1.5) as u64);
        return scaled.clamp(FF_LIVE_BASE_INTERVAL, FF_LIVE_MAX_INTERVAL);
    }
    FF_LIVE_BASE_INTERVAL
}

/// Resolve the FTPS port for Bambu LAN pairing verification.
/// Never pass MQTT port `8883` (returned by `PairedPrinter::port`) as the FTPS port.
pub fn resolve_bambu_ftps_port(port: Option<u16>) -> u16 {
    match port {
        Some(p) if p != BambuModel::default_mqtt_port() => p,
        _ => BambuModel::default_ftps_port(),
    }
}

fn flashforge_status_from_detail(d: &PrinterDetail, progress_is_int: bool) -> PrinterStatus {
    let mut nozzles = Vec::new();
    if let (Some(c), Some(t)) = (d.right_temp, d.right_target_temp) {
        nozzles.push(Temperature::new(c, t));
    } else if let Some(c) = d.right_temp {
        nozzles.push(Temperature::new(c, 0.0));
    }
    if let (Some(c), Some(t)) = (d.left_temp, d.left_target_temp) {
        nozzles.push(Temperature::new(c, t));
    } else if let Some(c) = d.left_temp {
        nozzles.push(Temperature::new(c, 0.0));
    }
    let chamber_temp = d
        .chamber_temp
        .map(|c| Temperature::new(c, d.chamber_target_temp.unwrap_or(0.0)));
    let progress_percent = d
        .print_progress
        .map(|p| if progress_is_int || p > 1.0 { p } else { p * 100.0 });
    let remaining_time_secs = d
        .estimated_time
        .map(|est| est.max(0.0) as u64)
        .map(|total| total.saturating_sub(d.print_duration.unwrap_or(0)));
    PrinterStatus {
        state: d.parsed_state(),
        nozzle_temps: nozzles,
        bed_temp: Temperature::new(
            d.plat_temp.unwrap_or(0.0),
            d.plat_target_temp.unwrap_or(0.0),
        ),
        chamber_temp,
        progress_percent,
        current_layer: d.print_layer,
        total_layers: d.target_print_layer,
        remaining_time_secs,
        current_file: d.print_file_name.clone().filter(|s| !s.is_empty()),
        fans: FanStatus {
            part_cooling_percent: d.cooling_fan_speed,
            aux_percent: d.cooling_fan_left_speed,
            chamber_percent: d.chamber_fan_speed,
            heatbreak_percent: None,
        },
        light_on: d.light_status.as_deref().map(|s| s == "open"),
        speed_percent: d.print_speed_adjust,
        material_system: d.matl_station_info.as_ref().map(|m| m.to_unified()),
        errors: d.alerts(),
    }
}

fn normalize_md5_cache_key(printer_id: &str, filename: &str, plate_idx: u32) -> (String, String, u32) {
    let trimmed = filename.trim();
    let normalized = if trimmed.starts_with('/') {
        trimmed.to_string()
    } else {
        format!("/{trimmed}")
    };
    (printer_id.to_string(), normalized, plate_idx.max(1))
}

/// Manages active LAN printer sessions, staged uploads/downloads, HMS decoding, and camera streams.
pub struct PrinterHub {
    out_tx: mpsc::Sender<Envelope>,
    sessions: Mutex<HashMap<String, Arc<ManagedSession>>>,
    uploads: Mutex<HashMap<String, StagedFile>>,
    downloads: Mutex<HashMap<String, StagedFile>>,
    cameras: Mutex<HashMap<String, JoinHandle<()>>>,
    live_tasks: Mutex<HashMap<String, LivePrinterTask>>,
    uploaded_md5s: Mutex<HashMap<(String, String, u32), String>>,
    hms_catalog: RwLock<HmsCatalog>,
    allow_loopback_camera: bool,
}

impl PrinterHub {
    /// Test-only knob: permit loopback camera URLs so integration tests can use local mocks.
    /// Never reachable from remote RPC; production hubs always reject loopback targets.
    #[doc(hidden)]
    pub fn with_loopback_camera_for_tests(mut self) -> Self {
        self.allow_loopback_camera = true;
        self
    }

    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        bambulab::tls::install_ring_provider();
        Self {
            allow_loopback_camera: false,
            out_tx,
            sessions: Mutex::new(HashMap::new()),
            uploads: Mutex::new(HashMap::new()),
            downloads: Mutex::new(HashMap::new()),
            cameras: Mutex::new(HashMap::new()),
            live_tasks: Mutex::new(HashMap::new()),
            uploaded_md5s: Mutex::new(HashMap::new()),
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
        self.uploaded_md5s.lock().await.clear();
    }

    /// Stop live polling tasks and active camera streams (keeps sessions/staged files clean on disable).
    pub async fn stop_active_streams(&self) {
        let live: Vec<LivePrinterTask> =
            self.live_tasks.lock().await.drain().map(|(_, t)| t).collect();
        for t in live {
            t.handle.abort();
        }
        let cams: Vec<JoinHandle<()>> = self.cameras.lock().await.drain().map(|(_, h)| h).collect();
        for h in cams {
            h.abort();
        }
    }

    async fn cache_upload_md5(&self, printer_id: &str, filename: &str, plate_idx: u32, md5: &str) {
        if md5.trim().is_empty() {
            return;
        }
        let key = normalize_md5_cache_key(printer_id, filename, plate_idx);
        let mut guard = self.uploaded_md5s.lock().await;
        if guard.len() >= MAX_CACHED_MD5S && !guard.contains_key(&key) {
            if let Some(evict) = guard.keys().next().cloned() {
                guard.remove(&evict);
            }
        }
        guard.insert(key, md5.trim().to_ascii_uppercase());
    }

    async fn lookup_upload_md5(&self, printer_id: &str, filename: &str, plate_idx: u32) -> Option<String> {
        let key = normalize_md5_cache_key(printer_id, filename, plate_idx);
        self.uploaded_md5s.lock().await.get(&key).cloned()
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
        let payload = PrinterStatusPushPayload {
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
                    let mut conn_rx = bl.mqtt().subscribe_conn_state();
                    let _ = conn_rx.borrow_and_update();
                    loop {
                        if !bl.mqtt().is_connected() {
                            if !reported_offline {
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
                            break;
                        }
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

                        let disconnected = tokio::select! {
                            res = rx.changed() => res.is_err(),
                            conn_res = conn_rx.changed() => {
                                match conn_res {
                                    Ok(()) => !matches!(*conn_rx.borrow_and_update(), Some(Ok(()))),
                                    Err(_) => true,
                                }
                            }
                            _ = tokio::time::sleep(BAMBU_LIVE_HEARTBEAT_TIMEOUT) => {
                                !bl.mqtt().is_connected()
                            }
                        };
                        if disconnected {
                            if !reported_offline {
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
                            break;
                        }
                    }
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
    /// Continuously drains frames into a latest-only watch slot so slow WS intervals never build lag.
    pub async fn open_camera_stream(&self, req: CameraOpenPayload) -> Result<(), String> {
        let target: PrinterTarget = serde_json::from_value(req.target)
            .map_err(|e| format!("invalid camera target: {}", e))?;
        let fps = req.fps.unwrap_or(DEFAULT_CAMERA_FPS).clamp(1, MAX_CAMERA_FPS);
        let interval = Duration::from_millis((1000 / fps as u64).max(100));

        if let Some(prev) = self.cameras.lock().await.remove(&req.session_id) {
            prev.abort();
        }

        let mut client = build_camera_client(&target, self.allow_loopback_camera)?;
        let out_tx = self.out_tx.clone();
        let session_id = req.session_id.clone();

        let (frame_tx, mut frame_rx) = watch::channel(None::<printer_core::CameraFrame>);
        let handle = tokio::spawn(async move {
            let mut reader_handle = tokio::spawn(async move {
                loop {
                    match tokio::time::timeout(Duration::from_secs(15), client.next_frame()).await {
                        Ok(Ok(frame)) => {
                            if frame_tx.send(Some(frame)).is_err() {
                                return String::new();
                            }
                        }
                        Ok(Err(e)) => return e.to_string(),
                        Err(_) => return "camera frame read timed out".to_string(),
                    }
                }
            });

            let mut ticker = tokio::time::interval(interval);
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            let reason = loop {
                tokio::select! {
                    res = &mut reader_handle => {
                        break res.unwrap_or_else(|e| format!("camera reader task failed: {e}"));
                    }
                    _ = ticker.tick() => {
                        if let Some(frame) = frame_rx.borrow_and_update().clone() {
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
                    }
                }
            };
            reader_handle.abort();
            let exit = CameraExitPayload { session_id, reason };
            let _ = out_tx.try_send(Envelope {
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

    async fn get_or_create_session(
        &self,
        target: &PrinterTarget,
    ) -> Result<Arc<ManagedSession>, String> {
        let fp = target.fingerprint();
        let (session, old) = {
            let mut guard = self.sessions.lock().await;
            if let Some(existing) = guard.get(&target.printer_id) {
                if existing.fingerprint == fp {
                    return Ok(existing.clone());
                }
            }
            let printer = build_unified_printer(target)?;
            let session = Arc::new(ManagedSession {
                fingerprint: fp,
                printer,
            });
            let old = guard.insert(target.printer_id.clone(), session.clone());
            (session, old)
        };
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
            "flashforge" => flashforge::discover_printers(timeout)
                .await
                .map_err(|e| e.to_string())?,
            "bambulab" => bambulab::discover_printers(timeout)
                .await
                .map_err(|e| e.to_string())?,
            _ => crate::discover_all(timeout).await,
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
        let port = opt_u16_checked(&p, "port", 0)?;
        let port = (port != 0).then_some(port);
        let tcp_port = opt_u16_checked(&p, "tcp_port", 0)?;
        let tcp_port = (tcp_port != 0).then_some(tcp_port);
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
                    flashforge::add_printer_by_check_code_with_ports(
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
                let model_hint = model_str.as_deref().and_then(|s| {
                    BambuModel::from_dev_model(s).or_else(|| parse_bambu_model_variant(s))
                });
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
                    let ftps_port = resolve_bambu_ftps_port(port);
                    bambulab::add_printer_by_access_code_with_ftps_port(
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
        let target: PrinterTarget =
            serde_json::from_value(p.get("target").cloned().unwrap_or(p))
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
                let mut warnings: Vec<String> = Vec::new();
                let mut pushall_err: Option<String> = None;
                if force_pushall {
                    if let Err(e) = bl.mqtt().pushall(true).await {
                        let msg = format!("pushall failed: {e}");
                        warn!(printer_id = %target.printer_id, error = %e, "bambu pushall failed during status");
                        pushall_err = Some(msg.clone());
                        warnings.push(msg);
                    }
                }
                if was_empty || force_pushall {
                    if tokio::time::timeout(Duration::from_secs(2), rx.changed())
                        .await
                        .is_err()
                    {
                        let msg = "timed out waiting for fresh Bambu status update".to_string();
                        warn!(printer_id = %target.printer_id, "{msg}");
                        warnings.push(msg);
                    }
                }
                let state = bl.mqtt().current_state().await;
                let still_empty = state.print.gcode_state.is_none()
                    && state.print.nozzle_temper.is_none()
                    && state.print.bed_temper.is_none();
                if still_empty {
                    if let Some(err) = pushall_err {
                        return Err(err);
                    }
                }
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
                if !warnings.is_empty() {
                    out["warnings"] = json!(warnings);
                }
                if include_raw {
                    out["raw"] = serde_json::to_value(&state).unwrap_or(Value::Null);
                }
                Ok(out)
            }
            UnifiedPrinter::FlashForge(ff) => {
                if include_raw {
                    if let Some(http) = ff.http() {
                        let (detail, progress_is_int) = http
                            .detail_with_progress_hint()
                            .await
                            .map_err(|e| e.to_string())?;
                        let status = flashforge_status_from_detail(&detail, progress_is_int);
                        let product = http.product().await.ok();
                        return Ok(json!({
                            "status": status,
                            "camera_info": camera_info_for_target(&target),
                            "hms_decoded": [],
                            "raw": {
                                "detail": detail,
                                "product": product,
                            },
                        }));
                    }
                }
                let status = ff.status().await.map_err(|e| e.to_string())?;
                Ok(json!({
                    "status": status,
                    "camera_info": camera_info_for_target(&target),
                    "hms_decoded": [],
                }))
            }
        }
    }

    async fn rpc_command(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let action = req_str(&p, "action")?;
        let params = p.get("params").cloned().unwrap_or_else(|| json!({}));
        let session = self.get_or_create_session(&target).await?;

        let mut temp_tcp_for_gcode = false;
        if matches!(&session.printer, UnifiedPrinter::BambuLab(_)) {
            session.printer.connect().await.map_err(|e| e.to_string())?;
        } else if let UnifiedPrinter::FlashForge(ff) = &session.printer {
            if let Some(tcp) = ff.tcp() {
                let needs_tcp = action == "send_gcode"
                    || (ff.http().is_none()
                        && matches!(
                            action.as_str(),
                            "set_nozzle_temp"
                                | "set_bed_temp"
                                | "set_fan_speed"
                                | "pause"
                                | "resume"
                                | "cancel"
                                | "set_light"
                                | "home"
                                | "jog"
                        ));
                if needs_tcp {
                    tcp.connect().await.map_err(|e| e.to_string())?;
                    temp_tcp_for_gcode = action == "send_gcode" && ff.http().is_some();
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
                let idx = opt_usize_checked(&params, "extruder_index", 0)?;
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
                let percent = req_u8_checked(&params, "percent")?;
                if percent > 100 {
                    return Err(format!("invalid percent: value {percent} out of range (0..=100)"));
                }
                session
                    .printer
                    .set_fan_speed(target_fan, percent)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "set_light" => {
                let on = req_bool(&params, "on")?;
                session
                    .printer
                    .set_light(on)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "home" => {
                let mut axes = Vec::new();
                if let Some(arr) = params.get("axes").and_then(Value::as_array) {
                    for v in arr {
                        let s = v
                            .as_str()
                            .ok_or_else(|| "invalid axes entry: expected string".to_string())?;
                        axes.push(parse_axis(s)?);
                    }
                } else if params.get("axes").is_some_and(|v| !v.is_null()) {
                    return Err("invalid axes: expected array of strings".into());
                }
                session
                    .printer
                    .home(&axes)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "jog" => {
                let axis = parse_axis(&req_str(&params, "axis")?)?;
                let distance_mm = req_f32(&params, "distance_mm")?;
                let default_feed = match (&session.printer, axis) {
                    (UnifiedPrinter::BambuLab(_), Axis::E) => DEFAULT_JOG_FEEDRATE_E,
                    _ => DEFAULT_JOG_FEEDRATE_XYZ,
                };
                let mut feedrate = opt_f32_checked(&params, "feedrate_mm_per_min", default_feed)?;
                if feedrate <= 0.0 {
                    return Err("invalid feedrate_mm_per_min: must be positive".into());
                }
                if matches!((&session.printer, axis), (UnifiedPrinter::BambuLab(_), Axis::E))
                    && feedrate > DEFAULT_JOG_FEEDRATE_E
                {
                    warn!(
                        requested_feedrate = feedrate,
                        capped_feedrate = DEFAULT_JOG_FEEDRATE_E,
                        "capping unsafe Bambu E-axis jog feedrate"
                    );
                    feedrate = DEFAULT_JOG_FEEDRATE_E;
                }
                session
                    .printer
                    .jog(axis, distance_mm, feedrate)
                    .await
                    .map_err(|e| e.to_string())?;
                return Ok(json!({ "ok": true }));
            }
            "send_gcode" => {
                let gcode = req_str(&params, "gcode")?;
                let res = if let UnifiedPrinter::BambuLab(bl) = &session.printer {
                    if let Some(user_id) = params.get("user_id").and_then(Value::as_str) {
                        bl.mqtt()
                            .gcode_line_with_user(&gcode, user_id)
                            .await
                            .map(|_| String::new())
                            .map_err(|e| e.to_string())
                    } else {
                        session.printer.send_gcode(&gcode).await.map_err(|e| e.to_string())
                    }
                } else {
                    session.printer.send_gcode(&gcode).await.map_err(|e| e.to_string())
                };
                if temp_tcp_for_gcode {
                    if let UnifiedPrinter::FlashForge(ff) = &session.printer {
                        if let Some(tcp) = ff.tcp() {
                            let _ = tcp.disconnect().await;
                        }
                    }
                }
                let response = res?;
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
        let filename = validate_printer_remote_path(&req_str(&p, "filename")?)?;
        let plate_idx = parse_plate_idx(&p)?;
        let session = self.get_or_create_session(&target).await?;
        if matches!(&session.printer, UnifiedPrinter::FlashForge(ff) if ff.http().is_none()) {
            session.printer.connect().await.map_err(|e| e.to_string())?;
        }
        let mut bytes = session
            .printer
            .fetch_thumbnail(&filename)
            .await
            .map_err(|e| e.to_string())?;
        if bytes.starts_with(b"PK\x03\x04") {
            bytes = tokio::task::spawn_blocking(move || extract_plate_thumbnail(&bytes, plate_idx))
                .await
                .map_err(|e| format!("thumbnail extract task failed: {e}"))?
                .map_err(|e| format!("failed to extract .3mf thumbnail: {e}"))?
                .ok_or_else(|| {
                    format!("no Metadata/plate_{plate_idx}.png thumbnail found in {filename}")
                })?;
        }
        let content_type = detect_image_mime(&bytes);
        Ok(json!({
            "content_b64": B64.encode(&bytes),
            "content_type": content_type,
        }))
    }

    async fn rpc_start_print(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let filename = validate_printer_remote_path(&req_str(&p, "filename")?)?;
        let options = parse_print_options(p.get("options"))?;
        let session = self.get_or_create_session(&target).await?;

        match &session.printer {
            UnifiedPrinter::FlashForge(ff) => {
                let explicit_mappings = parse_material_mappings(p.get("material_mappings"))?;
                let gcode_tool_cnt = parse_gcode_tool_cnt(&p)?;
                let resolved_mappings = if explicit_mappings.is_some() {
                    explicit_mappings
                } else if let Some(http) = ff.http() {
                    if options.use_material_system && !options.material_mapping.is_empty() {
                        let detail = http.detail().await.ok();
                        FlashForgeClient::resolve_mappings_from_detail(&options, detail.as_ref())
                    } else {
                        None
                    }
                } else {
                    None
                };
                if ff.http().is_none() {
                    ff.connect().await.map_err(|e| e.to_string())?;
                }
                ff.start_print_with_mappings(
                    &filename,
                    &options,
                    resolved_mappings.as_deref(),
                    gcode_tool_cnt,
                )
                .await
                .map_err(|e| e.to_string())?;
            }
            UnifiedPrinter::BambuLab(bl) => {
                let plate_idx = parse_plate_idx(&p)?;
                let bed_type = opt_non_empty_str(&p, "bed_type").unwrap_or_else(|| "auto".into());
                let dual_mapping = parse_ams_mapping2(p.get("ams_mapping2"))?;
                if let Some(uid) = opt_non_empty_str(&p, "user_id") {
                    debug!(
                        user_id = %uid,
                        "user_id provided for project_file; bambulab crate does not attach user_id on project_file"
                    );
                }
                bl.connect().await.map_err(|e| e.to_string())?;
                let project_url = bl.project_file_url(&filename);
                let explicit_md5 = p
                    .get("md5")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .trim()
                    .to_ascii_uppercase();
                let md5 = if !explicit_md5.is_empty() {
                    explicit_md5
                } else {
                    let cached = self
                        .lookup_upload_md5(&target.printer_id, &filename, plate_idx)
                        .await
                        .unwrap_or_default();
                    if cached.is_empty() {
                        warn!(
                            printer_id = %target.printer_id,
                            filename = %filename,
                            plate_idx,
                            "starting Bambu project_file without md5 digest"
                        );
                    }
                    cached
                };
                if !dual_mapping.is_empty() {
                    bl.mqtt()
                        .start_project_file_dual_with_params(
                            &project_url,
                            &options,
                            &dual_mapping,
                            &md5,
                            plate_idx,
                            &bed_type,
                        )
                        .await
                        .map_err(|e| e.to_string())?;
                } else {
                    bl.mqtt()
                        .start_project_file_with_params(
                            &project_url,
                            &options,
                            &md5,
                            plate_idx,
                            &bed_type,
                        )
                        .await
                        .map_err(|e| e.to_string())?;
                }
            }
        }
        Ok(json!({ "ok": true }))
    }

    async fn rpc_delete_file(&self, p: Value) -> Result<Value, String> {
        let target = parse_target(&p)?;
        let path = validate_printer_remote_path(&req_str(&p, "path")?)?;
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
        {
            let mut guard = self.uploads.lock().await;
            prune_staged_files(&mut guard);
            if guard.len() >= MAX_STAGED_FILES {
                return Err("too many concurrent printer uploads".into());
            }
            let _f = create_secure_temp_file(&path)?;
            guard.insert(
                upload_id.clone(),
                StagedFile {
                    path,
                    filename: safe_name,
                    size_bytes: 0,
                    created_at: Instant::now(),
                },
            );
        }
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
        let mut f = tokio::fs::OpenOptions::new()
            .append(true)
            .open(&staged.path)
            .await
            .map_err(|e| format!("failed to open staging file: {}", e))?;
        f.write_all(&chunk)
            .await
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

        let staged_path = staged.path.clone();
        let fname_for_inspect = filename.clone();
        // Offload staged file read & 3MF inspection off the async runtime workers.
        // Note: bambulab::ftps::upload_file and flashforge::http_api::upload_gcode_with_tool_count
        // currently require &[u8]; keeping staged dropped immediately after read frees disk promptly.
        let (data, threemf_meta, plate_md5_map) = tokio::task::spawn_blocking(move || {
            let data = std::fs::read(&staged_path)
                .map_err(|e| format!("failed to read staged upload: {}", e))?;
            if data.len() > MAX_UPLOAD_BYTES {
                return Err("uploaded file exceeds 100 MiB limit".to_string());
            }
            let (meta, md5s) = if fname_for_inspect.to_ascii_lowercase().ends_with(".3mf") {
                match bambulab::inspect_3mf(&data) {
                    Ok(m) => {
                        let md5s = m.plate_md5s.clone();
                        let meta = Some(json!({
                            "plates": m.plates,
                            "plate_md5s": m.plate_md5s,
                            "md5_hex": m.md5_hex,
                            "thumbnail_png_b64": m.thumbnail_png.as_ref().map(|b| B64.encode(b)),
                            "object_ids": m.object_ids.iter().map(|(id, name)| json!({ "id": id, "name": name })).collect::<Vec<_>>(),
                        }));
                        (meta, md5s)
                    }
                    Err(e) => {
                        debug!("3mf inspect skipped: {}", e);
                        (None, BTreeMap::new())
                    }
                }
            } else {
                (None, BTreeMap::new())
            };
            Ok((data, meta, md5s))
        })
        .await
        .map_err(|e| format!("upload read task failed: {e}"))??;
        drop(staged);

        let data_len = data.len();
        if inspect_only {
            return Ok(json!({
                "filename": filename,
                "size_bytes": data_len,
                "threemf": threemf_meta,
            }));
        }

        let target = parse_target(&p)?;
        let options = parse_print_options(p.get("options"))?;
        let session = self.get_or_create_session(&target).await?;

        match &session.printer {
            UnifiedPrinter::FlashForge(ff) => {
                let explicit_mappings = parse_material_mappings(p.get("material_mappings"))?;
                let gcode_tool_cnt = parse_gcode_tool_cnt(&p)?;
                let resolved_mappings = if explicit_mappings.is_some() {
                    explicit_mappings
                } else if let Some(http) = ff.http() {
                    if options.use_material_system && !options.material_mapping.is_empty() {
                        let detail = http.detail().await.ok();
                        FlashForgeClient::resolve_mappings_from_detail(&options, detail.as_ref())
                    } else {
                        None
                    }
                } else {
                    None
                };
                if ff.http().is_none() {
                    ff.connect().await.map_err(|e| e.to_string())?;
                }
                ff.upload_file_with_mappings(
                    &filename,
                    &data,
                    &options,
                    resolved_mappings.as_deref(),
                    gcode_tool_cnt,
                )
                .await
                .map_err(|e| e.to_string())?;
            }
            UnifiedPrinter::BambuLab(bl) => {
                let plate_idx = parse_plate_idx(&p)?;
                let bed_type = opt_non_empty_str(&p, "bed_type").unwrap_or_else(|| "auto".into());
                let dual_mapping = parse_ams_mapping2(p.get("ams_mapping2"))?;
                if let Some(uid) = opt_non_empty_str(&p, "user_id") {
                    debug!(
                        user_id = %uid,
                        "user_id provided for project_file; bambulab crate does not attach user_id on project_file"
                    );
                }
                let remote = if filename.starts_with('/') {
                    filename.clone()
                } else {
                    format!("/{filename}")
                };
                bl.ftps()
                    .upload_file(&remote, &data)
                    .await
                    .map_err(|e| e.to_string())?;

                // Cache resolved plate MD5s so subsequent `printer_start_print` calls can reuse them.
                for (&idx, plate_md5) in &plate_md5_map {
                    self.cache_upload_md5(&target.printer_id, &remote, idx, plate_md5)
                        .await;
                }
                let md5 = {
                    let data_arc = data;
                    let fname_md5 = filename.clone();
                    let (data_back, computed) = tokio::task::spawn_blocking(move || {
                        let m = resolve_upload_md5(&fname_md5, &data_arc, plate_idx);
                        (data_arc, m)
                    })
                    .await
                    .map_err(|e| format!("md5 task failed: {e}"))?;
                    let _ = data_back;
                    computed
                };
                self.cache_upload_md5(&target.printer_id, &remote, plate_idx, &md5)
                    .await;

                if options.start_immediately {
                    bl.connect().await.map_err(|e| e.to_string())?;
                    let project_url = bl.project_file_url(&remote);
                    if !dual_mapping.is_empty() {
                        bl.mqtt()
                            .start_project_file_dual_with_params(
                                &project_url,
                                &options,
                                &dual_mapping,
                                &md5,
                                plate_idx,
                                &bed_type,
                            )
                            .await
                            .map_err(|e| e.to_string())?;
                    } else {
                        bl.mqtt()
                            .start_project_file_with_params(
                                &project_url,
                                &options,
                                &md5,
                                plate_idx,
                                &bed_type,
                            )
                            .await
                            .map_err(|e| e.to_string())?;
                    }
                }
            }
        }

        Ok(json!({
            "uploaded": true,
            "filename": filename,
            "size_bytes": data_len,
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
        {
            let mut guard = self.downloads.lock().await;
            prune_staged_files(&mut guard);
            if guard.len() >= MAX_STAGED_FILES {
                return Err("too many concurrent printer downloads".into());
            }
        }
        let session = self.get_or_create_session(&target).await?;
        let download_id = uuid::Uuid::new_v4().to_string();
        let path = std::env::temp_dir().join(format!("infoflow-printer-tl-{}.tmp", download_id));
        let std_file = create_secure_temp_file(&path)?;
        let mut async_file = tokio::fs::File::from_std(std_file);
        let size_bytes = match &session.printer {
            UnifiedPrinter::BambuLab(bl) => {
                match bl
                    .download_timelapse_to_writer(&safe_name, &mut async_file, MAX_DOWNLOAD_BYTES)
                    .await
                {
                    Ok(n) => n as usize,
                    Err(e) => {
                        drop(async_file);
                        let _ = std::fs::remove_file(&path);
                        return Err(e.to_string());
                    }
                }
            }
            UnifiedPrinter::FlashForge(_) => {
                drop(async_file);
                let _ = std::fs::remove_file(&path);
                return Err("LAN timelapse download is only supported on Bambu Lab printers".into());
            }
        };
        drop(async_file);
        self.downloads.lock().await.insert(
            download_id.clone(),
            StagedFile {
                path,
                filename: safe_name.clone(),
                size_bytes,
                created_at: Instant::now(),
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

        let (path, total_bytes) = {
            let guard = self.downloads.lock().await;
            let staged = guard
                .get(&download_id)
                .ok_or_else(|| "download_id not found".to_string())?;
            (staged.path.clone(), staged.size_bytes as u64)
        };

        let (chunk, eof) = tokio::task::spawn_blocking(move || {
            let mut f = std::fs::File::open(&path)
                .map_err(|e| format!("failed to open staged timelapse: {}", e))?;
            f.seek(SeekFrom::Start(offset))
                .map_err(|e| format!("failed to seek staged timelapse: {}", e))?;
            let mut buf = vec![0u8; max_bytes];
            let n = f
                .read(&mut buf)
                .map_err(|e| format!("failed to read staged timelapse: {}", e))?;
            buf.truncate(n);
            let done = offset.saturating_add(n as u64) >= total_bytes || n == 0;
            Ok::<_, String>((buf, done))
        })
        .await
        .map_err(|e| format!("timelapse read task failed: {e}"))??;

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
        let mut client = build_camera_client(&target, self.allow_loopback_camera)?;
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
        if let Some(raw_base) = p.get("base_url").filter(|v| !v.is_null()) {
            let base = raw_base
                .as_str()
                .ok_or_else(|| "base_url must be a string".to_string())?;
            if !base.trim().is_empty() {
                let validated = bambulab::cloud::validate_cloud_base_url(base)
                    .map_err(|e| e.to_string())?;
                cloud = cloud.with_base_url(validated);
            }
        }
        if let Some(tok) = opt_non_empty_str(&p, "token") {
            cloud = cloud.with_token(tok);
        }

        match action.as_str() {
            "login" => {
                let account = req_str(&params, "account")?;
                let password = req_str(&params, "password")?;
                let resp = cloud
                    .login(&account, &password)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(resp).unwrap_or(Value::Null))
            }
            "verify_code" => {
                let account = req_str(&params, "account")?;
                let code = req_str(&params, "code")?;
                let resp = cloud
                    .verify_code(&account, &code)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(serde_json::to_value(resp).unwrap_or(Value::Null))
            }
            "get_bound_devices" => {
                let list = cloud
                    .get_bound_devices()
                    .await
                    .map_err(|e| e.to_string())?;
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
                cloud
                    .unbind_device(&dev_id)
                    .await
                    .map_err(|e| e.to_string())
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
            "create_project" => cloud
                .create_project(&params)
                .await
                .map_err(|e| e.to_string()),
            "get_slicer_settings" => cloud
                .get_slicer_settings()
                .await
                .map_err(|e| e.to_string()),
            "get_user_uid" => {
                let uid = cloud.get_user_uid().await.map_err(|e| e.to_string())?;
                Ok(json!({ "uid": uid }))
            }
            "get_device_versions" => cloud
                .get_device_versions()
                .await
                .map_err(|e| e.to_string()),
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
        let base_url = match p.get("base_url").filter(|v| !v.is_null()) {
            Some(raw_base) => {
                let base = raw_base
                    .as_str()
                    .ok_or_else(|| "base_url must be a string".to_string())?;
                if base.trim().is_empty() {
                    FDM_CLOUD_BASE.to_string()
                } else {
                    flashforge::cloud::validate_cloud_base_url(base).map_err(|e| e.to_string())?
                }
            }
            None => FDM_CLOUD_BASE.to_string(),
        };
        let mut cloud = FlashForgeCloudClient::new(base_url);
        if let Some(tok) = opt_non_empty_str(&p, "token") {
            cloud = cloud.with_token(tok);
        }
        if let Some(cid) =
            opt_non_empty_str(&p, "client_id").or_else(|| opt_non_empty_str(&params, "client_id"))
        {
            cloud = cloud.with_client_id(cid);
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
                let current_page = params
                    .get("current_page")
                    .and_then(Value::as_u64)
                    .unwrap_or(1) as u32;
                let page_size = params
                    .get("page_size")
                    .and_then(Value::as_u64)
                    .unwrap_or(20) as u32;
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
            "create_command" => cloud
                .create_command(&params)
                .await
                .map_err(|e| e.to_string()),
            "list_local_files" => {
                let device_id = req_str(&params, "device_id")?;
                cloud
                    .list_local_files(&device_id)
                    .await
                    .map_err(|e| e.to_string())
            }
            "start_local_job" => cloud
                .start_local_job(&params)
                .await
                .map_err(|e| e.to_string()),
            "list_timelapse_videos" => {
                let device_id = req_str(&params, "device_id")?;
                let page_size = params
                    .get("page_size")
                    .and_then(Value::as_u64)
                    .unwrap_or(20) as u32;
                let videos = cloud
                    .list_timelapse_videos(&device_id, page_size)
                    .await
                    .map_err(|e| e.to_string())?;
                Ok(json!({ "videos": videos }))
            }
            "batch_timelapse" => cloud
                .batch_timelapse(&params)
                .await
                .map_err(|e| e.to_string()),
            "get_upload_config" => cloud.get_upload_config().await.map_err(|e| e.to_string()),
            "create_cloud_slicer_job" => cloud
                .create_cloud_slicer_job(&params)
                .await
                .map_err(|e| e.to_string()),
            "list_print_history" => cloud
                .list_print_history()
                .await
                .map_err(|e| e.to_string()),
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
            let percent = req_u32_checked(params, "percent")?;
            http.set_speed_adjust(percent)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_z_offset" => {
            let delta = req_f32(params, "delta_mm")?;
            http.set_z_offset(delta).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_auto_shutdown" => {
            let enabled = req_bool(params, "enabled")?;
            let delay = opt_u32_checked(params, "delay_minutes", 10)?;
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
            if let Some(code) = opt_non_empty_str(params, "error_code") {
                http.clear_error_code_by_id(&code)
                    .await
                    .map_err(|e| e.to_string())?;
            } else {
                http.clear_error_code().await.map_err(|e| e.to_string())?;
            }
            Ok(json!({ "ok": true }))
        }
        "load_filament" => {
            let temp_f = opt_f32_checked(params, "temp_c", 0.0)?;
            if temp_f < 0.0 {
                return Err("invalid temp_c: must be non-negative".into());
            }
            let temp = if temp_f > 0.0 {
                temp_f.round() as u16
            } else {
                0
            };
            let len = opt_f32_checked(params, "length_mm", 50.0)?;
            if len <= 0.0 {
                return Err("invalid length_mm: must be positive".into());
            }
            if temp > 0 {
                let extruder = opt_usize_checked(params, "extruder_index", 0)?;
                http.set_nozzle_temp(extruder, temp as f32)
                    .await
                    .map_err(|e| e.to_string())?;
            }
            http.load_filament(temp, len)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "unload_filament" => {
            let temp_f = opt_f32_checked(params, "temp_c", 0.0)?;
            if temp_f < 0.0 {
                return Err("invalid temp_c: must be non-negative".into());
            }
            let temp = if temp_f > 0.0 {
                temp_f.round() as u16
            } else {
                0
            };
            let len = opt_f32_checked(params, "length_mm", 50.0)?;
            if len <= 0.0 {
                return Err("invalid length_mm: must be positive".into());
            }
            if temp > 0 {
                let extruder = opt_usize_checked(params, "extruder_index", 0)?;
                http.set_nozzle_temp(extruder, temp as f32)
                    .await
                    .map_err(|e| e.to_string())?;
            }
            http.unload_filament(temp, len)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_circulation" => {
            let internal = req_bool(params, "internal_open")?;
            let external = req_bool(params, "external_open")?;
            http.set_circulation(internal, external)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_clear_fan" => {
            let open = req_bool(params, "open")?;
            http.set_clear_fan(open).await.map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_camera_stream" => {
            let open = req_bool(params, "open")?;
            http.set_camera_stream(open)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_first_layer_detect" => {
            let open = req_bool(params, "open")?;
            http.set_first_layer_detect(open)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "set_plate_detect" => {
            let open = req_bool(params, "open")?;
            http.set_plate_detect(open)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_load_slot" => {
            let slot_id = req_u8_checked(params, "slot_id")?;
            http.ifs_load_slot(slot_id)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_unload_slot" => {
            let slot_id = req_u8_checked(params, "slot_id")?;
            http.ifs_unload_slot(slot_id)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_configure_slot" => {
            let slot_id = req_u8_checked(params, "slot_id")?;
            let material = req_str(params, "material_name")?;
            let color = req_str(params, "color_hex")?;
            http.ifs_configure_slot(slot_id, &material, &color)
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_command" => {
            http.ifs_command(params.clone())
                .await
                .map_err(|e| e.to_string())?;
            Ok(json!({ "ok": true }))
        }
        "ifs_config" => {
            http.ifs_config(params.clone())
                .await
                .map_err(|e| e.to_string())?;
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
        "query_firmware_update" => http
            .query_firmware_update()
            .await
            .map_err(|e| e.to_string()),
        "trigger_log_upload" => {
            let feedback_id = req_str(params, "feedback_id")?;
            let client_type = params
                .get("client_type")
                .and_then(Value::as_str)
                .unwrap_or("pc");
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

fn req_bool(params: &Value, key: &str) -> Result<bool, String> {
    params
        .get(key)
        .and_then(Value::as_bool)
        .ok_or_else(|| format!("missing or invalid boolean field '{key}'"))
}

fn req_u8_checked(params: &Value, key: &str) -> Result<u8, String> {
    let v = params
        .get(key)
        .ok_or_else(|| format!("missing required field '{key}'"))?;
    parse_u8_value(v, key)
}

fn req_u32_checked(params: &Value, key: &str) -> Result<u32, String> {
    let v = params
        .get(key)
        .ok_or_else(|| format!("missing required field '{key}'"))?;
    let n = v
        .as_u64()
        .ok_or_else(|| format!("invalid {key}: expected unsigned integer"))?;
    u32::try_from(n).map_err(|_| format!("invalid {key}: value {n} out of range"))
}

fn opt_usize_checked(params: &Value, key: &str, default: usize) -> Result<usize, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => {
            let n = v
                .as_u64()
                .ok_or_else(|| format!("invalid {key}: expected unsigned integer"))?;
            usize::try_from(n).map_err(|_| format!("invalid {key}: value {n} out of range"))
        }
    }
}

fn opt_u8_checked(params: &Value, key: &str, default: u8) -> Result<u8, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => parse_u8_value(v, key),
    }
}

fn opt_u8_alt_checked(params: &Value, keys: &[&str]) -> Result<Option<u8>, String> {
    for &key in keys {
        if let Some(v) = params.get(key) {
            if !v.is_null() {
                return parse_u8_value(v, key).map(Some);
            }
        }
    }
    Ok(None)
}

fn opt_u16_checked(params: &Value, key: &str, default: u16) -> Result<u16, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => {
            let n = v
                .as_u64()
                .ok_or_else(|| format!("invalid {key}: expected unsigned integer"))?;
            u16::try_from(n).map_err(|_| format!("invalid {key}: value {n} out of range (0..=65535)"))
        }
    }
}

fn opt_u16_alt_checked(params: &Value, keys: &[&str], default: u16) -> Result<u16, String> {
    for &key in keys {
        if let Some(v) = params.get(key) {
            if !v.is_null() {
                let n = v
                    .as_u64()
                    .ok_or_else(|| format!("invalid {key}: expected unsigned integer"))?;
                return u16::try_from(n)
                    .map_err(|_| format!("invalid {key}: value {n} out of range (0..=65535)"));
            }
        }
    }
    Ok(default)
}

fn opt_u32_checked(params: &Value, key: &str, default: u32) -> Result<u32, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => {
            let n = v
                .as_u64()
                .ok_or_else(|| format!("invalid {key}: expected unsigned integer"))?;
            u32::try_from(n).map_err(|_| format!("invalid {key}: value {n} out of range"))
        }
    }
}

fn opt_i32_checked(params: &Value, key: &str, default: i32) -> Result<i32, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => {
            let n = v
                .as_i64()
                .ok_or_else(|| format!("invalid {key}: expected integer"))?;
            i32::try_from(n).map_err(|_| format!("invalid {key}: value {n} out of range"))
        }
    }
}

fn opt_f32_checked(params: &Value, key: &str, default: f32) -> Result<f32, String> {
    match params.get(key) {
        None | Some(Value::Null) => Ok(default),
        Some(v) => {
            let n = v
                .as_f64()
                .ok_or_else(|| format!("invalid {key}: expected number"))?;
            let f = n as f32;
            if !n.is_finite() || !f.is_finite() {
                return Err(format!("invalid {key}: must be finite"));
            }
            Ok(f)
        }
    }
}

fn build_print_option_payloads(
    params: &Value,
    next_seq: &mut impl FnMut() -> u64,
) -> Result<Vec<Value>, String> {
    let mut out = Vec::new();
    let has_direct_auto_recovery = params.get("auto_recovery").is_some_and(|v| !v.is_null());

    let air_purif_raw = params.get("air_purification").filter(|v| !v.is_null());
    let mut base_params = params.clone();
    if let (Some(Value::Number(_)), Some(map)) = (air_purif_raw, base_params.as_object_mut()) {
        map.remove("air_purification");
    }
    let opts: PrinterOptions = serde_json::from_value(base_params)
        .map_err(|e| format!("invalid print_options: {}", e))?;
    let base_opts = PrinterOptions {
        auto_recovery_step_loss: if has_direct_auto_recovery {
            None
        } else {
            opts.auto_recovery_step_loss
        },
        air_purification: match air_purif_raw {
            Some(Value::Number(_)) => None,
            _ => opts.air_purification,
        },
        ..opts
    };
    out.extend(bambu_commands::print_option_messages(&mut *next_seq, &base_opts));

    if has_direct_auto_recovery {
        let enabled = params
            .get("auto_recovery")
            .and_then(Value::as_bool)
            .ok_or_else(|| "invalid auto_recovery: expected boolean".to_string())?;
        let option = opt_i32_checked(params, "option", 0)?;
        out.push(bambu_commands::print_option_auto_recovery(
            next_seq(),
            option,
            enabled,
        ));
    }
    if let Some(Value::Number(n)) = air_purif_raw {
        let mode = n
            .as_i64()
            .and_then(|v| i32::try_from(v).ok())
            .ok_or_else(|| "invalid air_purification: expected integer mode".to_string())?;
        out.push(bambu_commands::print_option_air_purification(
            next_seq(),
            mode,
        ));
    }
    if let Some(v) = params.get("air_print_detect").filter(|v| !v.is_null()) {
        let enable = v
            .as_bool()
            .ok_or_else(|| "invalid air_print_detect: expected boolean".to_string())?;
        out.push(bambu_commands::print_option_air_print_detect(
            next_seq(),
            enable,
        ));
    }
    if let Some(v) = params.get("air_printing_detection").filter(|v| !v.is_null()) {
        let enable = v
            .as_bool()
            .ok_or_else(|| "invalid air_printing_detection: expected boolean".to_string())?;
        out.push(bambu_commands::print_option_air_printing_detection(
            next_seq(),
            enable,
        ));
    }
    if let Some(v) = params.get("nozzle_blob_detect").filter(|v| !v.is_null()) {
        let enable = v
            .as_bool()
            .ok_or_else(|| "invalid nozzle_blob_detect: expected boolean".to_string())?;
        out.push(bambu_commands::print_option_nozzle_blob_detect(
            next_seq(),
            enable,
        ));
    }
    if let Some(v) = params.get("nozzle_blob_detect_v2").filter(|v| !v.is_null()) {
        let mode = v
            .as_i64()
            .and_then(|n| i32::try_from(n).ok())
            .ok_or_else(|| "invalid nozzle_blob_detect_v2: expected integer".to_string())?;
        out.push(bambu_commands::print_option_nozzle_blob_detect_v2(
            next_seq(),
            mode,
        ));
    }
    if out.is_empty() {
        return Err("set_print_options requires at least one supported option field".into());
    }
    Ok(out)
}

fn parse_extrusion_cali_filament(v: &Value, idx: usize) -> Result<ExtrusionCaliSetFilament, String> {
    let obj = v
        .as_object()
        .ok_or_else(|| format!("invalid filaments[{idx}]: expected object"))?;
    let label = |k: &str| format!("filaments[{idx}].{k}");
    let tray_id = match obj.get("tray_id").filter(|x| !x.is_null()) {
        Some(x) => parse_u8_value(x, &label("tray_id"))?,
        None => 0,
    };
    let (derived_ams, derived_slot) = if tray_id >= 254 {
        (255u8, 255u8)
    } else {
        (tray_id / 4, tray_id % 4)
    };
    let ams_id = match obj.get("ams_id").filter(|x| !x.is_null()) {
        Some(x) => parse_u8_value(x, &label("ams_id"))?,
        None => derived_ams,
    };
    let slot_id = match obj.get("slot_id").filter(|x| !x.is_null()) {
        Some(x) => parse_u8_value(x, &label("slot_id"))?,
        None => derived_slot,
    };
    let n_coef = match obj.get("n_coef") {
        None | Some(Value::Null) => None,
        Some(x) => {
            let f = x
                .as_f64()
                .ok_or_else(|| format!("invalid {}: expected number", label("n_coef")))?;
            let f32v = f as f32;
            if !f.is_finite() || !f32v.is_finite() {
                return Err(format!("invalid {}: must be finite", label("n_coef")));
            }
            Some(f32v)
        }
    };
    Ok(ExtrusionCaliSetFilament {
        tray_id,
        cali_idx: opt_i32_checked(v, "cali_idx", -1)?,
        extruder_id: opt_i32_checked(v, "extruder_id", 0)?,
        nozzle_id: obj
            .get("nozzle_id")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string(),
        nozzle_diameter: opt_f32_checked(v, "nozzle_diameter", 0.4)?,
        ams_id,
        slot_id,
        filament_id: obj
            .get("filament_id")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string(),
        setting_id: obj
            .get("setting_id")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string(),
        name: obj
            .get("name")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string(),
        k_value: opt_f32_checked(v, "k_value", 0.0)?,
        n_coef,
        nozzle_pos: opt_i32_checked(v, "nozzle_pos", 0)?,
        nozzle_sn: obj
            .get("nozzle_sn")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string(),
    })
}

/// Build one or more official-format Bambu Lab MQTT command JSON payloads for a gateway `printer_command`.
pub fn build_bambu_command_payloads(
    action: &str,
    params: &Value,
    mut next_seq: impl FnMut() -> u64,
) -> Result<Vec<Value>, String> {
    match action {
        "ledctrl" => {
            let mode = params.get("mode").and_then(Value::as_str).unwrap_or("on");
            if let Some(node) = opt_non_empty_str(params, "node") {
                Ok(vec![bambu_commands::ledctrl(next_seq(), &node, mode)])
            } else {
                Ok(vec![
                    bambu_commands::ledctrl(next_seq(), "chamber_light", mode),
                    bambu_commands::ledctrl(next_seq(), "chamber_light2", mode),
                ])
            }
        }
        "set_print_options" => build_print_option_payloads(params, &mut next_seq),
        _ => build_bambu_command_payload(action, params, next_seq()).map(|v| vec![v]),
    }
}

/// Build the official-format Bambu Lab MQTT command JSON payload for a gateway `printer_command`.
pub fn build_bambu_command_payload(
    action: &str,
    params: &Value,
    seq: u64,
) -> Result<Value, String> {
    match action {
        "set_speed_level" => {
            let level = opt_u8_checked(params, "level", 2)?;
            Ok(bambu_commands::print_speed(seq, level))
        }
        "ledctrl" => {
            let node = params
                .get("node")
                .and_then(Value::as_str)
                .unwrap_or("chamber_light");
            let mode = params.get("mode").and_then(Value::as_str).unwrap_or("on");
            Ok(bambu_commands::ledctrl(seq, node, mode))
        }
        "skip_objects" => {
            let ids: Vec<u32> = match params.get("obj_ids") {
                None | Some(Value::Null) => Vec::new(),
                Some(Value::Array(arr)) => {
                    let mut out = Vec::with_capacity(arr.len());
                    for (i, v) in arr.iter().enumerate() {
                        let n = v.as_u64().ok_or_else(|| {
                            format!("invalid obj_ids[{i}]: expected unsigned integer")
                        })?;
                        out.push(u32::try_from(n).map_err(|_| {
                            format!("invalid obj_ids[{i}]: value {n} out of range")
                        })?);
                    }
                    out
                }
                Some(_) => return Err("invalid obj_ids: expected array".into()),
            };
            Ok(bambu_commands::skip_objects(seq, &ids))
        }
        "set_ams_filament" | "ams_filament_setting" => {
            let ams_id = opt_u8_checked(params, "ams_id", 0)?;
            let tray_id = opt_u8_checked(params, "tray_id", 0)?;
            let slot_id = opt_u8_checked(params, "slot_id", tray_id)?;
            let tray_info_idx = params
                .get("tray_info_idx")
                .and_then(Value::as_str)
                .unwrap_or("GFA00")
                .to_string();
            let setting_id = params
                .get("setting_id")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            let tray_type = params
                .get("tray_type")
                .and_then(Value::as_str)
                .unwrap_or("PLA")
                .to_string();
            let tray_color = params
                .get("tray_color")
                .and_then(Value::as_str)
                .unwrap_or("FFFFFFFF")
                .to_string();
            let cols = match params.get("cols") {
                Some(Value::Array(arr)) => {
                    let mut out = Vec::with_capacity(arr.len());
                    for (i, v) in arr.iter().enumerate() {
                        let s = v
                            .as_str()
                            .ok_or_else(|| format!("invalid cols[{i}]: expected string"))?;
                        out.push(s.to_string());
                    }
                    out
                }
                Some(Value::Null) | None => vec![tray_color.clone()],
                Some(_) => return Err("invalid cols: expected array of strings".into()),
            };
            let ctype = opt_i32_checked(params, "ctype", 0)?;
            let nozzle_temp_min = opt_u16_checked(params, "nozzle_temp_min", 190)?;
            let nozzle_temp_max = opt_u16_checked(params, "nozzle_temp_max", 230)?;
            Ok(bambu_commands::ams_filament_setting_with_params(
                seq,
                &AmsFilamentSettingParams {
                    ams_id,
                    slot_id,
                    tray_id,
                    tray_info_idx,
                    setting_id,
                    tray_color,
                    nozzle_temp_min,
                    nozzle_temp_max,
                    tray_type,
                    cols,
                    ctype,
                },
            ))
        }
        "ams_filament_drying" | "start_ams_drying" | "stop_ams_drying" => {
            let mode = match action {
                "stop_ams_drying" => 0,
                "start_ams_drying" => 1,
                _ => {
                    if let Some(v) = params.get("mode").filter(|v| !v.is_null()) {
                        let m = v
                            .as_i64()
                            .ok_or_else(|| "invalid mode: expected integer".to_string())?;
                        i32::try_from(m)
                            .map_err(|_| format!("invalid mode: value {m} out of range"))?
                    } else if params
                        .get("action")
                        .and_then(Value::as_str)
                        .is_some_and(|a| a.eq_ignore_ascii_case("stop"))
                    {
                        0
                    } else {
                        1
                    }
                }
            };
            let ams_id = opt_u8_checked(params, "ams_id", 0)?;
            let filament = params
                .get("filament")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            let temp =
                opt_u16_alt_checked(params, &["temp", "temp_c"], if mode == 0 { 0 } else { 55 })?;
            let duration =
                opt_u16_alt_checked(params, &["duration", "hours"], if mode == 0 { 0 } else { 8 })?;
            let humidity = opt_u16_checked(params, "humidity", 0)?;
            let rotate_tray = params
                .get("rotate_tray")
                .and_then(Value::as_bool)
                .unwrap_or(mode != 0);
            let cooling_temp = opt_u16_checked(params, "cooling_temp", 0)?;
            let close_power_conflict = params
                .get("close_power_conflict")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            Ok(bambu_commands::ams_filament_drying_with_params(
                seq,
                &AmsDryingParams {
                    ams_id,
                    mode,
                    filament,
                    temp,
                    duration,
                    humidity,
                    rotate_tray,
                    cooling_temp,
                    close_power_conflict,
                },
            ))
        }
        "ams_control" => {
            let param = req_str(params, "param")?;
            let mc_remind_disable = params
                .get("mc_remind_disable")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            Ok(bambu_commands::ams_control_with_options(
                seq,
                &param,
                mc_remind_disable,
            ))
        }
        "ams_user_setting" => {
            let ams_id = opt_i32_checked(params, "ams_id", -1)?;
            let startup_read_option = params
                .get("startup_read_option")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            let tray_read_option = params
                .get("tray_read_option")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            let calibrate_remain_flag = params
                .get("calibrate_remain_flag")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            let filament_tab_auto_read_rfid = params
                .get("filament_tab_auto_read_rfid")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            Ok(bambu_commands::ams_user_setting_with_params(
                seq,
                &AmsUserSettingParams {
                    ams_id,
                    startup_read_option,
                    tray_read_option,
                    calibrate_remain_flag,
                    filament_tab_auto_read_rfid,
                },
            ))
        }
        "ams_change_filament" => {
            let target_opt = opt_u8_alt_checked(params, &["target", "target_tray"])?;
            let (derived_ams, derived_slot) = match target_opt {
                Some(t) if t >= 254 => (255u8, 255u8),
                Some(t) => (t / 4, t % 4),
                None => (0u8, 255u8),
            };
            let ams_id = opt_u8_checked(params, "ams_id", derived_ams)?;
            let slot_id = opt_u8_checked(params, "slot_id", derived_slot)?;
            let target = target_opt.unwrap_or(255);
            let temper_check = params
                .get("temper_check")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            let curr_temp = opt_u16_checked(params, "curr_temp", 220)?;
            let tar_temp = opt_u16_checked(params, "tar_temp", 220)?;
            let extruder_id = opt_u8_checked(params, "extruder_id", 0)?;
            Ok(bambu_commands::ams_change_filament_with_params(
                seq,
                &AmsChangeFilamentParams {
                    temper_check,
                    curr_temp,
                    tar_temp,
                    ams_id,
                    target,
                    slot_id,
                    extruder_id,
                },
            ))
        }
        "unload_filament" => {
            // Emit official `ams_change_filament` unload (`target: 255, slot_id: 255`)
            // rather than the legacy `"unload_filament"` literal absent from BambuStudio.dll.
            let ams_id = opt_u8_checked(params, "ams_id", 255)?;
            let curr_temp = opt_u16_checked(params, "curr_temp", 220)?;
            let tar_temp = opt_u16_checked(params, "tar_temp", 220)?;
            let extruder_id = opt_u8_checked(params, "extruder_id", 0)?;
            Ok(bambu_commands::ams_unload_filament(
                seq,
                ams_id,
                curr_temp,
                tar_temp,
                extruder_id,
            ))
        }
        "set_nozzle_accessory" => {
            let diameter = opt_f32_checked(params, "diameter_mm", 0.4)?;
            let nozzle_type = params
                .get("nozzle_type")
                .and_then(Value::as_str)
                .unwrap_or("hardened_steel");
            Ok(bambu_commands::set_nozzle_accessory(
                seq,
                diameter,
                nozzle_type,
            ))
        }
        "run_calibration" => {
            let bitmask = opt_u32_checked(params, "option_bitmask", 0)?;
            Ok(bambu_commands::calibration(seq, bitmask))
        }
        "set_print_options" => {
            let mut next = seq;
            let mut msgs = build_print_option_payloads(params, &mut || {
                let cur = next;
                next += 1;
                cur
            })?;
            Ok(msgs.remove(0))
        }
        "extrusion_cali_get" => {
            if params
                .get("result_only")
                .and_then(Value::as_bool)
                .unwrap_or(false)
            {
                let d = opt_f32_checked(params, "nozzle_diameter", 0.4)?;
                return Ok(bambu_commands::extrusion_cali_get_result(seq, d));
            }
            let p = ExtrusionCaliGetParams {
                filament_id: params
                    .get("filament_id")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                extruder_id: opt_i32_checked(params, "extruder_id", 0)?,
                nozzle_id: params
                    .get("nozzle_id")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                nozzle_diameter: opt_f32_checked(params, "nozzle_diameter", 0.4)?,
                nozzle_pos: opt_i32_checked(params, "nozzle_pos", 0)?,
                nozzle_sn: params
                    .get("nozzle_sn")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
            };
            Ok(bambu_commands::extrusion_cali_get_with_params(seq, &p))
        }
        "extrusion_cali_get_result" => {
            let d = opt_f32_checked(params, "nozzle_diameter", 0.4)?;
            Ok(bambu_commands::extrusion_cali_get_result(seq, d))
        }
        "extrusion_cali_sel" => {
            let tray_id = opt_u8_checked(params, "tray_id", 0)?;
            let (derived_ams, derived_slot) = if tray_id >= 254 {
                (255u8, 255u8)
            } else {
                (tray_id / 4, tray_id % 4)
            };
            let p = ExtrusionCaliSelParams {
                tray_id,
                ams_id: opt_u8_checked(params, "ams_id", derived_ams)?,
                slot_id: opt_u8_checked(params, "slot_id", derived_slot)?,
                cali_idx: opt_i32_checked(params, "cali_idx", -1)?,
                filament_id: params
                    .get("filament_id")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                nozzle_pos: opt_i32_checked(params, "nozzle_pos", 0)?,
                nozzle_sn: params
                    .get("nozzle_sn")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string(),
                nozzle_diameter: opt_f32_checked(params, "nozzle_diameter", 0.4)?,
            };
            Ok(bambu_commands::extrusion_cali_sel_with_params(seq, &p))
        }
        "extrusion_cali_set_multi" => {
            let nozzle_diameter = opt_f32_checked(params, "nozzle_diameter", 0.4)?;
            let arr = params
                .get("filaments")
                .and_then(Value::as_array)
                .ok_or_else(|| {
                    "invalid extrusion_cali_set_multi: missing filaments array".to_string()
                })?;
            let mut filaments = Vec::with_capacity(arr.len());
            for (i, v) in arr.iter().enumerate() {
                filaments.push(parse_extrusion_cali_filament(v, i)?);
            }
            Ok(bambu_commands::extrusion_cali_set_multi(
                seq,
                nozzle_diameter,
                &filaments,
            ))
        }
        "extrusion_cali_set_legacy" => {
            let p = ExtrusionCaliSetLegacyParams {
                tray_id: opt_u8_checked(params, "tray_id", 0)?,
                k_value: opt_f32_checked(params, "k_value", 0.0)?,
                n_coef: opt_f32_checked(params, "n_coef", 0.0)?,
                bed_temp: opt_i32_checked(params, "bed_temp", 0)?,
                nozzle_temp: opt_i32_checked(params, "nozzle_temp", 0)?,
                max_volumetric_speed: opt_f32_checked(params, "max_volumetric_speed", 0.0)?,
            };
            Ok(bambu_commands::extrusion_cali_set_legacy(seq, &p))
        }
        "extrusion_cali_set" => {
            if params.get("filaments").is_some_and(Value::is_array) {
                let nozzle_diameter = opt_f32_checked(params, "nozzle_diameter", 0.4)?;
                let arr = params["filaments"].as_array().unwrap();
                let mut filaments = Vec::with_capacity(arr.len());
                for (i, v) in arr.iter().enumerate() {
                    filaments.push(parse_extrusion_cali_filament(v, i)?);
                }
                Ok(bambu_commands::extrusion_cali_set_multi(
                    seq,
                    nozzle_diameter,
                    &filaments,
                ))
            } else if params.get("bed_temp").is_some_and(|v| !v.is_null())
                || params.get("nozzle_temp").is_some_and(|v| !v.is_null())
                || params
                    .get("max_volumetric_speed")
                    .is_some_and(|v| !v.is_null())
            {
                let p = ExtrusionCaliSetLegacyParams {
                    tray_id: opt_u8_checked(params, "tray_id", 0)?,
                    k_value: opt_f32_checked(params, "k_value", 0.0)?,
                    n_coef: opt_f32_checked(params, "n_coef", 0.0)?,
                    bed_temp: opt_i32_checked(params, "bed_temp", 0)?,
                    nozzle_temp: opt_i32_checked(params, "nozzle_temp", 0)?,
                    max_volumetric_speed: opt_f32_checked(params, "max_volumetric_speed", 0.0)?,
                };
                Ok(bambu_commands::extrusion_cali_set_legacy(seq, &p))
            } else {
                let profile: ExtrusionCalibrationProfile = serde_json::from_value(params.clone())
                    .map_err(|e| format!("invalid extrusion calibration profile: {}", e))?;
                Ok(bambu_commands::extrusion_cali_set(seq, &profile))
            }
        }
        "xcam_control" => {
            let module = req_str(params, "module_name")?;
            let enable = params
                .get("enable")
                .and_then(Value::as_bool)
                .unwrap_or(false);
            let control = params
                .get("control")
                .and_then(Value::as_bool)
                .unwrap_or(enable);
            let print_halt = params
                .get("print_halt")
                .and_then(Value::as_bool)
                .unwrap_or(true);
            let sens = opt_non_empty_str(params, "halt_print_sensitivity")
                .or_else(|| opt_non_empty_str(params, "sensitivity"));
            Ok(bambu_commands::xcam_control_full(
                seq,
                &module,
                control,
                enable,
                print_halt,
                sens.as_deref(),
            ))
        }
        "get_version" => Ok(bambu_commands::get_version(seq)),
        "confirm_upgrade" | "upgrade_confirm" => {
            let module = params
                .get("module")
                .and_then(Value::as_str)
                .unwrap_or("ota");
            if let Some(url) = opt_non_empty_str(params, "url") {
                let version = req_str(params, "version")?;
                let src_id = opt_i32_checked(params, "src_id", 1)?;
                Ok(bambu_commands::upgrade_start(
                    seq, &url, module, &version, src_id,
                ))
            } else {
                let version = params.get("version").and_then(Value::as_str).unwrap_or("");
                Ok(bambu_commands::upgrade_confirm(seq, module, version))
            }
        }
        "upgrade_start" => {
            let url = req_str(params, "url")?;
            let module = params
                .get("module")
                .and_then(Value::as_str)
                .unwrap_or("ota");
            let version = req_str(params, "version")?;
            let src_id = opt_i32_checked(params, "src_id", 1)?;
            Ok(bambu_commands::upgrade_start(
                seq, &url, module, &version, src_id,
            ))
        }
        "confirm_consistency" => Ok(bambu_commands::consistency_confirm(seq)),
        "send_gcode" => {
            let gcode = req_str(params, "gcode")?;
            let user_id = params.get("user_id").and_then(Value::as_str).unwrap_or("");
            Ok(bambu_commands::gcode_line_with_user(seq, &gcode, user_id))
        }
        other => Err(format!("unsupported Bambu Lab command: {}", other)),
    }
}

async fn exec_bambu_command(
    bl: &BambuClient,
    action: &str,
    params: &Value,
) -> Result<Value, String> {
    let mqtt = bl.mqtt();
    if action == "pushall" {
        let force = params.get("force").and_then(Value::as_bool).unwrap_or(true);
        mqtt.pushall(force).await.map_err(|e| e.to_string())?;
        return Ok(json!({ "ok": true }));
    }
    let payloads = build_bambu_command_payloads(action, params, || mqtt.next_seq())?;
    for payload in payloads {
        mqtt.publish_command(payload)
            .await
            .map_err(|e| e.to_string())?;
    }
    Ok(json!({ "ok": true }))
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
            let model = resolve_bambu_model(target.model.as_deref())?;
            if let Some(port) = target.port {
                if port != BambuModel::default_mqtt_port() && port != BambuModel::default_ftps_port()
                {
                    warn!(
                        printer_id = %target.printer_id,
                        port,
                        "BambuClient::lan uses fixed MQTT 8883 / FTPS 990; custom target.port is ignored"
                    );
                }
            }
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

fn is_blocked_camera_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            if v4.is_loopback() || v4.is_link_local() || v4.is_unspecified() || v4.is_multicast() {
                return true;
            }
            let octets = v4.octets();
            octets[0] == 100 && (octets[1] & 0xC0) == 64
        }
        IpAddr::V6(v6) => {
            if let Some(v4) = v6.to_ipv4_mapped() {
                return is_blocked_camera_ip(IpAddr::V4(v4));
            }
            let segs = v6.segments();
            let is_nat64 = segs[0] == 0x0064
                && segs[1] == 0xff9b
                && ((segs[2] == 0 && segs[3] == 0 && segs[4] == 0 && segs[5] == 0)
                    || segs[2] == 1);
            let is_link_local = (segs[0] & 0xffc0) == 0xfe80;
            v6.is_loopback() || v6.is_unspecified() || v6.is_multicast() || is_link_local || is_nat64
        }
    }
}

fn normalize_ip(ip: IpAddr) -> IpAddr {
    match ip {
        IpAddr::V6(v6) => v6.to_ipv4_mapped().map(IpAddr::V4).unwrap_or(IpAddr::V6(v6)),
        v4 => v4,
    }
}

pub fn validate_camera_stream_url(raw: &str, printer_ip: IpAddr) -> Result<String, String> {
    validate_camera_stream_url_opts(raw, printer_ip, false)
}

fn validate_camera_stream_url_opts(
    raw: &str,
    printer_ip: IpAddr,
    allow_loopback: bool,
) -> Result<String, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err("camera_stream_url must not be empty".into());
    }
    if trimmed.chars().any(|c| c.is_control()) {
        return Err("camera_stream_url contains invalid control characters".into());
    }
    let parsed = url::Url::parse(trimmed).map_err(|e| format!("invalid camera_stream_url: {e}"))?;
    let scheme = parsed.scheme();
    if !matches!(scheme, "http" | "https" | "rtsp") {
        return Err(format!("disallowed camera_stream_url scheme: {scheme}"));
    }
    if !parsed.username().is_empty() || parsed.password().is_some() {
        return Err("camera_stream_url must not contain userinfo".into());
    }
    let cam_ip: IpAddr = match parsed.host() {
        Some(url_host) => url_host
            .to_string()
            .trim_matches(['[', ']'])
            .parse::<IpAddr>()
            .map_err(|_| {
                "camera_stream_url host must be a literal IP matching the printer".to_string()
            })?,
        None => return Err("camera_stream_url must include a host".into()),
    };
    if is_blocked_camera_ip(cam_ip) && !(allow_loopback && cam_ip.is_loopback()) {
        return Err("camera_stream_url target IP is not allowed".into());
    }
    if normalize_ip(cam_ip) != normalize_ip(printer_ip) {
        return Err("camera_stream_url host must match the registered printer IP".into());
    }
    Ok(trimmed.to_string())
}

fn build_camera_client(
    target: &PrinterTarget,
    allow_loopback: bool,
) -> Result<Box<dyn CameraClient>, String> {
    match target.brand {
        Brand::FlashForge => {
            if let Some(raw_url) = target
                .camera_stream_url
                .as_deref()
                .filter(|s| !s.trim().is_empty())
            {
                let url = validate_camera_stream_url_opts(raw_url, target.ip, allow_loopback)?;
                if url.to_ascii_lowercase().starts_with("rtsp://") {
                    return Err("MJPEG camera client only supports http/https URLs".into());
                }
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
            let model = resolve_bambu_model(target.model.as_deref())?;
            let code = target
                .access_code
                .clone()
                .filter(|s| !s.trim().is_empty())
                .ok_or_else(|| "Bambu Lab camera requires access_code".to_string())?;
            match model.camera_protocol() {
                bambulab::CameraProtocol::Port6000Jpeg => Ok(Box::new(
                    bambulab::Port6000CameraClient::new(target.ip, code),
                )),
                bambulab::CameraProtocol::Rtsps322 => {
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
                .as_deref()
                .filter(|s| !s.trim().is_empty())
                .and_then(|u| validate_camera_stream_url(u, target.ip).ok())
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
            let model = match resolve_bambu_model(target.model.as_deref()) {
                Ok(m) => m,
                Err(e) => {
                    return json!({
                        "supported": false,
                        "error": e,
                    });
                }
            };
            match model.camera_protocol() {
                bambulab::CameraProtocol::Port6000Jpeg => json!({
                    "supported": true,
                    "protocol": "port_6000_jpeg",
                }),
                bambulab::CameraProtocol::Rtsps322 => {
                    // Never expose the raw LAN access_code inside camera_info.rtsps_url.
                    let info = RtspsCameraInfo::new(target.ip, "");
                    let redacted_url =
                        format!("rtsps://bblp:***@{}:{}/streaming/live/1", info.ip, info.port);
                    json!({
                        "supported": true,
                        "protocol": "rtsps_322",
                        "rtsps_url": redacted_url,
                        "auth_required": true,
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
    match s
        .trim()
        .to_ascii_lowercase()
        .replace([' ', '_', '-'], "")
        .as_str()
    {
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
    match s
        .trim()
        .to_ascii_lowercase()
        .replace([' ', '_', '-'], "")
        .as_str()
    {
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

fn resolve_bambu_model(model: Option<&str>) -> Result<BambuModel, String> {
    match model.map(str::trim).filter(|s| !s.is_empty()) {
        Some(s) => BambuModel::from_dev_model(s)
            .or_else(|| parse_bambu_model_variant(s))
            .ok_or_else(|| format!("unknown Bambu Lab model: '{s}'")),
        None => {
            warn!("target.model omitted for Bambu Lab printer; defaulting to P1S");
            Ok(BambuModel::P1S)
        }
    }
}

fn parse_print_options(val: Option<&Value>) -> Result<PrintOptions, String> {
    match val {
        None | Some(Value::Null) => Ok(PrintOptions::default()),
        Some(v) => {
            serde_json::from_value(v.clone()).map_err(|e| format!("invalid print options: {e}"))
        }
    }
}

fn parse_material_mappings(val: Option<&Value>) -> Result<Option<Vec<MaterialMapping>>, String> {
    match val {
        None | Some(Value::Null) => Ok(None),
        Some(v) => {
            let mappings: Vec<MaterialMapping> = serde_json::from_value(v.clone())
                .map_err(|e| format!("invalid material_mappings: {e}"))?;
            if mappings.is_empty() {
                Ok(None)
            } else {
                Ok(Some(mappings))
            }
        }
    }
}

fn parse_ams_mapping2(val: Option<&Value>) -> Result<Vec<(u8, u8)>, String> {
    match val {
        None | Some(Value::Null) => Ok(Vec::new()),
        Some(v) => {
            let arr = v
                .as_array()
                .ok_or_else(|| "invalid ams_mapping2: expected array".to_string())?;
            let mut out = Vec::with_capacity(arr.len());
            for (idx, item) in arr.iter().enumerate() {
                if let Some(pair) = item.as_array() {
                    if pair.len() != 2 {
                        return Err(format!(
                            "invalid ams_mapping2[{idx}]: expected 2-element [ams_id, slot_id] array"
                        ));
                    }
                    let ams_id = parse_u8_value(&pair[0], &format!("ams_mapping2[{idx}][0]"))?;
                    let slot_id = parse_u8_value(&pair[1], &format!("ams_mapping2[{idx}][1]"))?;
                    out.push((ams_id, slot_id));
                } else if let Some(obj) = item.as_object() {
                    let ams_id = obj
                        .get("ams_id")
                        .ok_or_else(|| format!("invalid ams_mapping2[{idx}]: missing ams_id"))
                        .and_then(|x| parse_u8_value(x, &format!("ams_mapping2[{idx}].ams_id")))?;
                    let slot_id = obj
                        .get("slot_id")
                        .ok_or_else(|| format!("invalid ams_mapping2[{idx}]: missing slot_id"))
                        .and_then(|x| parse_u8_value(x, &format!("ams_mapping2[{idx}].slot_id")))?;
                    out.push((ams_id, slot_id));
                } else {
                    return Err(format!(
                        "invalid ams_mapping2[{idx}]: expected [ams_id, slot_id] or {{ams_id, slot_id}}"
                    ));
                }
            }
            Ok(out)
        }
    }
}

fn parse_u8_value(v: &Value, label: &str) -> Result<u8, String> {
    let n = v
        .as_u64()
        .ok_or_else(|| format!("invalid {label}: expected unsigned integer"))?;
    u8::try_from(n).map_err(|_| format!("invalid {label}: value {n} out of range (0..=255)"))
}

fn parse_plate_idx(p: &Value) -> Result<u32, String> {
    match p.get("plate_idx") {
        None | Some(Value::Null) => Ok(1),
        Some(v) => {
            let n = v
                .as_u64()
                .ok_or_else(|| "invalid plate_idx: expected positive integer".to_string())?;
            if n == 0 {
                return Err("invalid plate_idx: must be >= 1".into());
            }
            u32::try_from(n).map_err(|_| "invalid plate_idx: out of range".into())
        }
    }
}

fn parse_gcode_tool_cnt(p: &Value) -> Result<Option<u32>, String> {
    match p.get("gcode_tool_cnt").or_else(|| p.get("gcodeToolCnt")) {
        None | Some(Value::Null) => Ok(None),
        Some(v) => {
            let n = v
                .as_u64()
                .ok_or_else(|| "invalid gcode_tool_cnt: expected unsigned integer".to_string())?;
            Ok(Some(
                u32::try_from(n).map_err(|_| "invalid gcode_tool_cnt: out of range".to_string())?,
            ))
        }
    }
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

fn validate_printer_remote_path(raw: &str) -> Result<String, String> {
    let s = raw.trim();
    if s.is_empty() {
        return Err("path must not be empty".into());
    }
    if s.chars().any(|c| c.is_control()) {
        return Err("path contains forbidden control characters".into());
    }
    if s.contains('\\') || s.split('/').any(|seg| seg == "..") {
        return Err("path traversal rejected".into());
    }
    Ok(s.to_string())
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
    if bytes.starts_with(&[0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]) {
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
    let n = v
        .get(key)
        .and_then(Value::as_f64)
        .ok_or_else(|| format!("missing numeric field '{}'", key))?;
    let f = n as f32;
    if !n.is_finite() || !f.is_finite() {
        return Err(format!("field '{}' must be finite", key));
    }
    Ok(f)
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
    fn validates_printer_remote_paths() {
        assert_eq!(
            validate_printer_remote_path(" /cache/a.3mf ").unwrap(),
            "/cache/a.3mf"
        );
        assert_eq!(validate_printer_remote_path("benchy.gx").unwrap(), "benchy.gx");
        assert!(validate_printer_remote_path("").is_err());
        assert!(validate_printer_remote_path("../etc/passwd").is_err());
        assert!(validate_printer_remote_path("/timelapse/../x").is_err());
        assert!(validate_printer_remote_path("a\r\nDELE /b").is_err());
        assert!(validate_printer_remote_path("a\0b").is_err());
        assert!(validate_printer_remote_path("a\\b").is_err());
    }

    #[test]
    fn flashforge_live_backoff_adapts() {
        assert_eq!(
            next_ff_backoff(0, Duration::from_millis(40), false),
            Duration::from_millis(1000)
        );
        assert_eq!(
            next_ff_backoff(0, Duration::from_millis(800), false),
            Duration::from_millis(1200)
        );
        assert_eq!(
            next_ff_backoff(0, Duration::from_secs(10), false),
            Duration::from_secs(5)
        );
        assert_eq!(next_ff_backoff(1, Duration::ZERO, true), Duration::from_secs(2));
        assert_eq!(next_ff_backoff(2, Duration::ZERO, true), Duration::from_secs(4));
        assert_eq!(next_ff_backoff(5, Duration::ZERO, true), Duration::from_secs(5));
    }

    #[test]
    fn validates_camera_stream_url_against_ssrf_and_host_mismatch() {
        let lan: IpAddr = "192.168.1.50".parse().unwrap();
        assert!(validate_camera_stream_url("http://192.168.1.50:8080/?action=stream", lan).is_ok());
        assert!(validate_camera_stream_url("https://192.168.1.50:8443/stream", lan).is_ok());
        assert!(validate_camera_stream_url("rtsp://192.168.1.50:554/stream", lan).is_ok());
        assert!(validate_camera_stream_url("RTSP://192.168.1.50:554/stream", lan).is_ok());

        assert!(
            validate_camera_stream_url("http://127.0.0.1:8080/", "127.0.0.1".parse().unwrap())
                .is_err()
        );
        assert!(validate_camera_stream_url(
            "http://169.254.169.254/latest/meta-data",
            "169.254.169.254".parse().unwrap()
        )
        .is_err());
        assert!(validate_camera_stream_url(
            "http://100.100.100.200/latest/meta-data",
            "100.100.100.200".parse().unwrap()
        )
        .is_err());
        assert!(
            validate_camera_stream_url("http://[::1]:8080/", "::1".parse().unwrap()).is_err()
        );
        assert!(validate_camera_stream_url(
            "http://[64:ff9b::169.254.169.254]/",
            "64:ff9b::169.254.169.254".parse().unwrap()
        )
        .is_err());
        assert!(
            validate_camera_stream_url("http://[fe80::1]/", "fe80::1".parse().unwrap()).is_err()
        );
        assert!(validate_camera_stream_url("http://192.168.1.51:8080/?action=stream", lan).is_err());
        assert!(validate_camera_stream_url("http://cam.local:8080/?action=stream", lan).is_err());
        assert!(validate_camera_stream_url("http://user:pass@192.168.1.50:8080/", lan).is_err());
        assert!(validate_camera_stream_url("file:///etc/passwd", lan).is_err());
    }

    #[test]
    fn resolve_bambu_ftps_port_never_uses_mqtt_8883() {
        assert_eq!(resolve_bambu_ftps_port(None), 990);
        assert_eq!(resolve_bambu_ftps_port(Some(8883)), 990);
        assert_eq!(resolve_bambu_ftps_port(Some(990)), 990);
        assert_eq!(resolve_bambu_ftps_port(Some(19990)), 19990);
    }

    #[test]
    fn req_f32_and_checked_helpers_reject_bad_types_and_non_finite() {
        assert!(req_f32(&json!({ "temp_c": 1e40 }), "temp_c").is_err());
        assert!(req_f32(&json!({ "temp_c": "200" }), "temp_c").is_err());
        assert_eq!(req_f32(&json!({ "temp_c": 215.5 }), "temp_c").unwrap(), 215.5);
        assert!(req_u8_checked(&json!({ "percent": 50.0 }), "percent").is_err());
        assert!(req_u8_checked(&json!({}), "percent").is_err());
        assert_eq!(req_u8_checked(&json!({ "percent": 50 }), "percent").unwrap(), 50);
        assert!(req_bool(&json!({ "on": "true" }), "on").is_err());
        assert!(req_bool(&json!({}), "on").is_err());
        assert!(req_u32_checked(&json!({ "percent": 100.5 }), "percent").is_err());
    }

    #[test]
    fn camera_info_redacts_bambu_access_code_and_rejects_uppercase_rtsp_for_mjpeg() {
        let target = PrinterTarget {
            printer_id: "p-x1c".into(),
            brand: Brand::BambuLab,
            model: Some("X1C".into()),
            ip: "192.168.1.40".parse().unwrap(),
            port: None,
            tcp_port: None,
            serial: Some("00M00A".into()),
            access_code: Some("SECRET99".into()),
            camera_stream_url: None,
        };
        let info = camera_info_for_target(&target);
        let url = info["rtsps_url"].as_str().unwrap();
        assert!(!url.contains("SECRET99"), "access_code leaked in rtsps_url: {url}");
        assert!(url.contains("bblp:***@192.168.1.40:322"));
        assert_eq!(info["auth_required"], true);

        let ff_target = PrinterTarget {
            printer_id: "p-ff".into(),
            brand: Brand::FlashForge,
            model: Some("Adventurer5MPro".into()),
            ip: "192.168.1.41".parse().unwrap(),
            port: None,
            tcp_port: None,
            serial: Some("SN".into()),
            access_code: Some("12345678".into()),
            camera_stream_url: Some("RTSP://192.168.1.41:554/stream".into()),
        };
        assert!(build_camera_client(&ff_target, false).is_err());
    }

    #[test]
    fn unload_filament_emits_ams_unload_command() {
        let payload = build_bambu_command_payload("unload_filament", &json!({}), 42).unwrap();
        assert_eq!(payload["print"]["command"], "ams_change_filament");
        assert_eq!(payload["print"]["target"], 255);
        assert_eq!(payload["print"]["slot_id"], 255);
        assert_eq!(payload["print"]["ams_id"], 255);
        assert_eq!(payload["print"]["sequence_id"], "42");
    }
}
