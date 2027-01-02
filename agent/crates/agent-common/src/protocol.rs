use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use serde_json::Value;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Envelope {
    #[serde(rename = "type")]
    pub msg_type: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub payload: Option<Value>,
}

pub const MIN_TELEMETRY_INTERVAL_MS: u64 = 200;
pub const DEFAULT_TELEMETRY_INTERVAL_MS: u64 = 2000;
pub const MAX_TELEMETRY_INTERVAL_MS: u64 = 3_600_000;

pub fn clamp_telemetry_interval_ms(ms: u64) -> u64 {
    ms.clamp(MIN_TELEMETRY_INTERVAL_MS, MAX_TELEMETRY_INTERVAL_MS)
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WelcomePayload {
    pub node_id: String,
    pub telemetry_interval_sec: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub telemetry_interval_ms: Option<u64>,
    #[serde(default = "default_true")]
    pub auto_update: bool,
    #[serde(default = "default_true")]
    pub allow_remote_exec: bool,
    #[serde(default = "default_true")]
    pub allow_terminal: bool,
    #[serde(default = "default_true")]
    pub allow_file_manage: bool,
    #[serde(default)]
    pub monitors: Vec<MonitorSpec>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct TelemetryControlPayload {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub telemetry_interval_ms: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub printer_live_targets: Option<Vec<Value>>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PrinterStatusPushPayload {
    pub printer_id: String,
    pub online: bool,
    pub state: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub status: Option<Value>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub hms_decoded: Vec<Value>,
    pub ts: DateTime<Utc>,
}

fn default_true() -> bool {
    true
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ConfigSyncPayload {
    pub auto_update: Option<bool>,
    pub allow_remote_exec: Option<bool>,
    pub allow_terminal: Option<bool>,
    pub allow_file_manage: Option<bool>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HostInfo {
    pub hostname: String,
    pub os_name: String,
    pub os_version: String,
    pub kernel_version: String,
    pub arch: String,
    pub platform: String,
    pub virtualization: String,
    pub cpu_model: String,
    pub cpu_cores: i32,
    pub mem_total_bytes: i64,
    pub swap_total_bytes: i64,
    pub disk_total_bytes: i64,
    pub ip_addresses: Vec<String>,
    pub agent_version: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DiskMount {
    pub mount_point: String,
    pub device: String,
    pub fs_type: String,
    pub total_bytes: i64,
    pub used_bytes: i64,
    pub avail_bytes: i64,
    pub used_percent: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TempReading {
    pub label: String,
    pub celsius: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct GpuMetric {
    pub index: i32,
    pub name: String,
    pub util_percent: f64,
    pub mem_used_mb: i64,
    pub mem_total_mb: i64,
    pub mem_percent: f64,
    pub temp_c: f64,
    pub power_w: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ComputeEnvPreset {
    pub id: String,
    pub kind: String,
    pub name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub version: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[serde(default)]
    pub read_only: bool,
    #[serde(default)]
    pub is_default: bool,
    #[serde(default)]
    pub managed: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default, PartialEq, Eq)]
pub struct ComputeSlicerInfo {
    #[serde(default)]
    pub available: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub engine: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub version: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ComputeCapabilities {
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub gpus: Vec<GpuMetric>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub envs: Vec<ComputeEnvPreset>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub os_family: String,
    #[serde(default)]
    pub has_desktop: bool,
    #[serde(default)]
    pub disk_free_bytes: i64,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub agent_platform: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub slicer: Option<ComputeSlicerInfo>,
    #[serde(default)]
    pub conda_available: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub conda_bin: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub cuda_version: String,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub s3_transfer: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ComputeConfigReport {
    pub global_max_concurrency: i32,
    pub gc_retention_days: i32,
    pub gc_disk_high_watermark_pct: i32,
    pub data_root: String,
    pub paused: bool,
    pub default_timeout_sec: i32,
    pub max_bundle_mb: i64,
    #[serde(default = "default_true")]
    pub allow_slicer: bool,
    #[serde(default)]
    pub allow_printer_control: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub orca_slicer_bin: String,
    #[serde(default = "default_true")]
    pub allow_remote_env_manage: bool,
    #[serde(default, skip_serializing_if = "std::collections::HashMap::is_empty")]
    pub env_read_only_overrides: std::collections::HashMap<String, bool>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct SharedDataDir {
    pub alias: String,
    pub path: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TelemetrySnapshot {
    pub ts: DateTime<Utc>,
    pub cpu_percent: f64,
    pub mem_used_bytes: i64,
    pub mem_total_bytes: i64,
    pub mem_percent: f64,
    pub swap_used_bytes: i64,
    pub swap_total_bytes: i64,
    pub swap_percent: f64,
    pub disk_used_bytes: i64,
    pub disk_total_bytes: i64,
    pub disk_percent: f64,
    pub disks: Vec<DiskMount>,
    pub load1: f64,
    pub load5: f64,
    pub load15: f64,
    pub net_in_speed: i64,
    pub net_out_speed: i64,
    pub net_total_in: i64,
    pub net_total_out: i64,
    pub disk_read_speed: i64,
    pub disk_write_speed: i64,
    pub tcp_conns: i32,
    pub udp_conns: i32,
    pub process_count: i32,
    pub uptime_sec: i64,
    pub temps: Vec<TempReading>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub gpus: Vec<GpuMetric>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RpcRequest {
    pub op: String,
    #[serde(default)]
    pub payload: Option<Value>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RpcResponse {
    pub ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub payload: Option<Value>,
}

impl RpcResponse {
    pub fn success(payload: Value) -> Self {
        Self {
            ok: true,
            error: None,
            payload: Some(payload),
        }
    }

    pub fn err(msg: impl Into<String>) -> Self {
        Self {
            ok: false,
            error: Some(msg.into()),
            payload: None,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExecRequestPayload {
    pub command: String,
    #[serde(default)]
    pub working_dir: String,
    #[serde(default = "default_timeout")]
    pub timeout_sec: u64,
}

fn default_timeout() -> u64 {
    60
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExecResultPayload {
    pub exit_code: i32,
    pub stdout: String,
    pub stderr: String,
    pub duration_ms: i64,
    pub timed_out: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyOpenPayload {
    pub session_id: String,
    #[serde(default = "default_cols")]
    pub cols: u16,
    #[serde(default = "default_rows")]
    pub rows: u16,
    #[serde(default)]
    pub shell: Option<String>,
}

fn default_cols() -> u16 {
    120
}
fn default_rows() -> u16 {
    36
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyInputPayload {
    pub session_id: String,
    pub data_b64: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyResizePayload {
    pub session_id: String,
    pub cols: u16,
    pub rows: u16,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyClosePayload {
    pub session_id: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyOutputPayload {
    pub session_id: String,
    pub data_b64: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PtyExitPayload {
    pub session_id: String,
    pub exit_code: i32,
    #[serde(default)]
    pub reason: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MonitorSpec {
    pub id: String,
    pub name: String,
    pub monitor_type: String,
    pub target: String,
    pub interval_sec: u64,
    pub timeout_sec: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MonitorResultPayload {
    pub monitor_id: String,
    pub success: bool,
    pub latency_ms: i32,
    pub status_code: i32,
    pub error_msg: String,
    pub checked_at: DateTime<Utc>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct UpdateCommandPayload {
    #[serde(default)]
    pub release_id: String,
    pub version: String,
    pub download_url: String,
    pub sha256: String,
    #[serde(default)]
    pub signature: String,
    #[serde(default)]
    pub size_bytes: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct UpdateStatusPayload {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub release_id: Option<String>,
    pub version: String,
    pub stage: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub message: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CameraOpenPayload {
    pub session_id: String,
    pub target: Value,
    #[serde(default)]
    pub fps: Option<u8>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CameraClosePayload {
    pub session_id: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CameraFramePayload {
    pub session_id: String,
    pub jpeg_b64: String,
    pub timestamp_ms: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CameraExitPayload {
    pub session_id: String,
    #[serde(default)]
    pub reason: String,
}
