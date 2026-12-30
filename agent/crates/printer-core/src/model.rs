use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::net::IpAddr;

/// Supported 3D printer brands.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Brand {
    FlashForge,
    BambuLab,
}

/// A printer discovered on the local network via UDP/SSDP discovery.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DiscoveredPrinter {
    pub brand: Brand,
    pub model: Option<String>,
    pub name: Option<String>,
    pub serial: Option<String>,
    pub ip: IpAddr,
    pub port: u16,
    pub protocol_version: Option<String>,
    #[serde(default)]
    pub extra: BTreeMap<String, String>,
}

/// Normalized high-level operational state of a printer.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum PrinterState {
    Idle,
    Preparing,
    Printing,
    Paused,
    Finished,
    Cancelled,
    Error,
    Offline,
    Unknown(String),
}

/// Current and target temperature in degrees Celsius.
#[derive(Debug, Clone, Copy, Default, PartialEq, Serialize, Deserialize)]
pub struct Temperature {
    pub current: f32,
    pub target: f32,
}

impl Temperature {
    pub fn new(current: f32, target: f32) -> Self {
        Self { current, target }
    }
}

/// Normalized fan speeds in percent (0..=100).
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct FanStatus {
    pub part_cooling_percent: Option<u8>,
    pub aux_percent: Option<u8>,
    pub chamber_percent: Option<u8>,
    pub heatbreak_percent: Option<u8>,
}

/// Single filament slot inside a multi-material unit (AMS / AMS Lite / AMS 2 Pro / AD5X IFS).
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct FilamentSlot {
    pub unit_id: u8,
    pub slot_id: u8,
    pub material: Option<String>,
    /// Hex RGBA or RGB color string (e.g. `"#FFFFFFFF"` or `"FFFFFFFF"`).
    pub color_rgba: Option<String>,
    pub remaining_percent: Option<u8>,
    pub nozzle_temp_min: Option<u16>,
    pub nozzle_temp_max: Option<u16>,
    pub active: bool,
    pub has_filament: bool,
}

/// Aggregated multi-material system status.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct MaterialSystemStatus {
    pub active_unit_id: Option<u8>,
    pub active_slot_id: Option<u8>,
    pub slots: Vec<FilamentSlot>,
}

/// Error/warning alert reported by the printer (HMS / FlashForge error code).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PrinterAlert {
    pub code: String,
    pub message: Option<String>,
    pub url: Option<String>,
}

/// Normalized real-time printer status snapshot.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PrinterStatus {
    pub state: PrinterState,
    pub nozzle_temps: Vec<Temperature>,
    pub bed_temp: Temperature,
    pub chamber_temp: Option<Temperature>,
    pub progress_percent: Option<f32>,
    pub current_layer: Option<u32>,
    pub total_layers: Option<u32>,
    pub remaining_time_secs: Option<u64>,
    pub current_file: Option<String>,
    pub fans: FanStatus,
    pub light_on: Option<bool>,
    pub speed_percent: Option<u32>,
    pub material_system: Option<MaterialSystemStatus>,
    #[serde(default)]
    pub errors: Vec<PrinterAlert>,
}

impl Default for PrinterStatus {
    fn default() -> Self {
        Self {
            state: PrinterState::Offline,
            nozzle_temps: Vec::new(),
            bed_temp: Temperature::default(),
            chamber_temp: None,
            progress_percent: None,
            current_layer: None,
            total_layers: None,
            remaining_time_secs: None,
            current_file: None,
            fans: FanStatus::default(),
            light_on: None,
            speed_percent: None,
            material_system: None,
            errors: Vec::new(),
        }
    }
}

/// Entry representing a printable file stored on the printer.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FileEntry {
    pub name: String,
    pub path: String,
    pub size_bytes: Option<u64>,
    pub modified: Option<String>,
}

/// Options applied when uploading or starting a print job.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct PrintOptions {
    #[serde(default = "default_true")]
    pub bed_leveling: bool,
    #[serde(default)]
    pub flow_calibration: bool,
    #[serde(default)]
    pub vibration_calibration: bool,
    #[serde(default)]
    pub first_layer_inspection: bool,
    #[serde(default)]
    pub timelapse: bool,
    #[serde(default)]
    pub use_material_system: bool,
    /// Mapping from logical tool/filament index to physical slot index.
    #[serde(default)]
    pub material_mapping: Vec<i32>,
    #[serde(default)]
    pub start_immediately: bool,
}

fn default_true() -> bool {
    true
}

impl Default for PrintOptions {
    fn default() -> Self {
        Self {
            bed_leveling: true,
            flow_calibration: false,
            vibration_calibration: false,
            first_layer_inspection: false,
            timelapse: false,
            use_material_system: false,
            material_mapping: Vec::new(),
            start_immediately: false,
        }
    }
}

/// A single decoded camera frame in JPEG format.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CameraFrame {
    pub jpeg_bytes: Vec<u8>,
    pub timestamp_ms: u64,
}

/// Motion axis identifier for jog/home operations.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "UPPERCASE")]
pub enum Axis {
    X,
    Y,
    Z,
    E,
}

/// Logical fan identifier.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum FanTarget {
    PartCooling,
    Auxiliary,
    Chamber,
    InternalFilter,
    ExternalFilter,
}

/// Timelapse video entry stored locally on the printer SD card or in the cloud.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct TimelapseEntry {
    pub name: String,
    pub path: Option<String>,
    pub size_bytes: Option<u64>,
    pub url: Option<String>,
    pub thumbnail_url: Option<String>,
    pub created_at: Option<String>,
}

/// Historical or active cloud print task record.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct PrintTaskRecord {
    pub task_id: String,
    pub title: Option<String>,
    pub device_id: Option<String>,
    pub status: Option<String>,
    pub cover_url: Option<String>,
    pub cost_time_secs: Option<u64>,
    pub weight_grams: Option<f32>,
    pub start_time: Option<String>,
}

/// Request flags for printer self-calibration routines.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct CalibrationRequest {
    pub bed_leveling: bool,
    pub vibration_compensation: bool,
    pub motor_noise_cancellation: bool,
    pub flow_dynamics: bool,
    pub pid: bool,
}

/// Firmware version and OTA upgrade status.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct FirmwareStatus {
    pub current_version: Option<String>,
    pub latest_version: Option<String>,
    pub update_available: bool,
    pub release_notes: Option<String>,
    pub progress_percent: Option<f32>,
}

/// Printer-level runtime options configurable from desktop/mobile apps.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct PrinterOptions {
    pub auto_recovery_step_loss: Option<bool>,
    pub filament_tangle_detect: Option<bool>,
    pub sound_enable: Option<bool>,
    pub auto_switch_filament: Option<bool>,
    pub air_purification: Option<bool>,
    pub auto_shutdown: Option<bool>,
    pub auto_shutdown_time_min: Option<u32>,
    pub first_layer_detect: Option<bool>,
    pub plate_detect: Option<bool>,
}

/// Extrusion / pressure-advance calibration profile (`k_value`, `n_coef`).
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ExtrusionCalibrationProfile {
    pub k_value: f32,
    pub n_coef: f32,
    pub filament_id: String,
    pub nozzle_diameter: f32,
    pub tray_id: Option<u8>,
}

/// Human-readable decoded HMS / firmware alert.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HmsDecodedAlert {
    pub ecode: String,
    pub module: String,
    pub severity: String,
    pub description: Option<String>,
}
