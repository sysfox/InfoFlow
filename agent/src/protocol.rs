use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};

pub use agent_common::protocol::{
    CameraClosePayload, CameraExitPayload, CameraFramePayload, CameraOpenPayload,
    ComputeCapabilities, ComputeConfigReport, ComputeEnvPreset, ConfigSyncPayload, DiskMount,
    Envelope, ExecRequestPayload, ExecResultPayload, GpuMetric, HostInfo, MonitorResultPayload,
    MonitorSpec, PtyClosePayload, PtyExitPayload, PtyInputPayload, PtyOpenPayload,
    PtyOutputPayload, PtyResizePayload, RpcRequest, RpcResponse, SharedDataDir,
    TelemetryControlPayload, TempReading, UpdateCommandPayload, UpdateStatusPayload,
    WelcomePayload, PrinterStatusPushPayload,
};

/// Gateway telemetry snapshot (kept without `gpus` so `agent/src/telemetry.rs` stays unchanged).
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
}
