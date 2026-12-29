use printer_core::{
    FanStatus, FilamentSlot, MaterialSystemStatus, PrinterAlert, PrinterState, PrinterStatus,
    Temperature,
};
use serde::{Deserialize, Serialize};
use serde_json::Value;

/// Complete merged Bambu Lab MQTT state snapshot derived from `device/{serial}/report`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct BambuPrinterState {
    #[serde(default)]
    pub print: PrintReport,
    #[serde(default)]
    pub info: Option<Value>,
}

/// Core `print` object inside `device/{serial}/report`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct PrintReport {
    #[serde(default)]
    pub gcode_state: Option<String>,
    #[serde(default)]
    pub mc_percent: Option<f32>,
    #[serde(default)]
    pub mc_remaining_time: Option<u64>,
    #[serde(default)]
    pub layer_num: Option<u32>,
    #[serde(default)]
    pub total_layer_num: Option<u32>,
    #[serde(default)]
    pub nozzle_temper: Option<f32>,
    #[serde(default)]
    pub nozzle_target_temper: Option<f32>,
    #[serde(default)]
    pub bed_temper: Option<f32>,
    #[serde(default)]
    pub bed_target_temper: Option<f32>,
    #[serde(default)]
    pub chamber_temper: Option<f32>,
    #[serde(default)]
    pub cooling_fan_speed: Option<Value>,
    #[serde(default)]
    pub big_fan1_speed: Option<Value>,
    #[serde(default)]
    pub big_fan2_speed: Option<Value>,
    #[serde(default)]
    pub heatbreak_fan_speed: Option<Value>,
    #[serde(default)]
    pub spd_lvl: Option<u8>,
    #[serde(default)]
    pub spd_mag: Option<u32>,
    #[serde(default)]
    pub stg_cur: Option<i32>,
    #[serde(default)]
    pub subtask_name: Option<String>,
    #[serde(default)]
    pub gcode_file: Option<String>,
    #[serde(default)]
    pub wifi_signal: Option<String>,
    #[serde(default)]
    pub lights_report: Vec<LightReport>,
    #[serde(default)]
    pub hms: Vec<HmsEntry>,
    #[serde(default)]
    pub ams: Option<AmsContainer>,
    #[serde(default)]
    pub vt_tray: Option<AmsTray>,
    #[serde(default)]
    pub xcam: Option<Value>,
    #[serde(default)]
    pub upgrade_state: Option<Value>,
    /// H2D / X2D extended device telemetry (dual extruders, CTC chamber control, etc.).
    #[serde(default)]
    pub device: Option<Value>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct LightReport {
    pub node: String,
    pub mode: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct HmsEntry {
    pub attr: u64,
    pub code: u64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AmsContainer {
    #[serde(default)]
    pub ams: Vec<AmsUnit>,
    #[serde(default)]
    pub tray_now: Option<String>,
    #[serde(default)]
    pub tray_tar: Option<String>,
    #[serde(default)]
    pub tray_pre: Option<String>,
    #[serde(default)]
    pub ams_exist_bits: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AmsUnit {
    pub id: String,
    #[serde(default)]
    pub humidity: Option<String>,
    #[serde(default)]
    pub temp: Option<String>,
    #[serde(default)]
    pub tray: Vec<AmsTray>,
    /// AMS 2 Pro / AMS HT remaining drying minutes if reported.
    #[serde(default)]
    pub dry_time: Option<u32>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AmsTray {
    pub id: String,
    #[serde(default)]
    pub tray_type: Option<String>,
    #[serde(default)]
    pub tray_color: Option<String>,
    #[serde(default)]
    pub tray_info_idx: Option<String>,
    #[serde(default)]
    pub remain: Option<i32>,
    #[serde(default)]
    pub nozzle_temp_min: Option<String>,
    #[serde(default)]
    pub nozzle_temp_max: Option<String>,
}

impl BambuPrinterState {
    /// Convert merged Bambu MQTT state into `printer_core::PrinterStatus`.
    pub fn to_unified(&self) -> PrinterStatus {
        let p = &self.print;
        let state = match p.gcode_state.as_deref().unwrap_or("") {
            "IDLE" => PrinterState::Idle,
            "PREPARE" => PrinterState::Preparing,
            "RUNNING" => PrinterState::Printing,
            "PAUSE" => PrinterState::Paused,
            "FINISH" => PrinterState::Finished,
            "FAILED" => PrinterState::Error,
            "" => PrinterState::Unknown(String::new()),
            other => PrinterState::Unknown(other.to_string()),
        };

        let mut nozzle_temps = Vec::new();
        if let Some(c) = p.nozzle_temper {
            nozzle_temps.push(Temperature::new(c, p.nozzle_target_temper.unwrap_or(0.0)));
        }

        let chamber_temp = p.chamber_temper.map(|c| Temperature::new(c, 0.0));
        let light_on = p
            .lights_report
            .iter()
            .find(|l| l.node == "chamber_light")
            .map(|l| l.mode == "on" || l.mode == "flashing");

        let material_system = p.ams.as_ref().map(|container| {
            let active_global = container
                .tray_now
                .as_deref()
                .and_then(|s| s.parse::<u8>().ok());
            let mut slots = Vec::new();
            for unit in &container.ams {
                let unit_id = unit.id.parse::<u8>().unwrap_or(0);
                for tray in &unit.tray {
                    let slot_id = tray.id.parse::<u8>().unwrap_or(0);
                    let global_idx = unit_id.saturating_mul(4).saturating_add(slot_id);
                    let has_filament = tray
                        .tray_type
                        .as_deref()
                        .map(|t| !t.is_empty())
                        .unwrap_or(false);
                    slots.push(FilamentSlot {
                        unit_id,
                        slot_id,
                        material: tray.tray_type.clone().filter(|s| !s.is_empty()),
                        color_rgba: tray.tray_color.clone().filter(|s| !s.is_empty()),
                        remaining_percent: tray.remain.and_then(|r| (r >= 0).then_some(r.min(100) as u8)),
                        nozzle_temp_min: tray
                            .nozzle_temp_min
                            .as_deref()
                            .and_then(|s| s.parse().ok()),
                        nozzle_temp_max: tray
                            .nozzle_temp_max
                            .as_deref()
                            .and_then(|s| s.parse().ok()),
                        active: active_global == Some(global_idx),
                        has_filament,
                    });
                }
            }
            MaterialSystemStatus {
                active_unit_id: active_global.filter(|&i| i < 16).map(|i| i / 4),
                active_slot_id: active_global.filter(|&i| i < 16).map(|i| i % 4),
                slots,
            }
        });

        let errors = p
            .hms
            .iter()
            .map(|h| PrinterAlert {
                code: format!("HMS_{:08X}_{:08X}", h.attr, h.code),
                message: None,
                url: None,
            })
            .collect();

        PrinterStatus {
            state,
            nozzle_temps,
            bed_temp: Temperature::new(
                p.bed_temper.unwrap_or(0.0),
                p.bed_target_temper.unwrap_or(0.0),
            ),
            chamber_temp,
            progress_percent: p.mc_percent,
            current_layer: p.layer_num,
            total_layers: p.total_layer_num,
            remaining_time_secs: p.mc_remaining_time.map(|m| m * 60),
            current_file: p
                .subtask_name
                .clone()
                .filter(|s| !s.is_empty())
                .or_else(|| p.gcode_file.clone().filter(|s| !s.is_empty())),
            fans: FanStatus {
                part_cooling_percent: fan_val_to_percent(p.cooling_fan_speed.as_ref()),
                aux_percent: fan_val_to_percent(p.big_fan1_speed.as_ref()),
                chamber_percent: fan_val_to_percent(p.big_fan2_speed.as_ref()),
                heatbreak_percent: fan_val_to_percent(p.heatbreak_fan_speed.as_ref()),
            },
            light_on,
            speed_percent: p.spd_mag,
            material_system,
            errors,
        }
    }
}

/// Bambu reports fan speeds on a `0..=15` scale (as either string or integer).
fn fan_val_to_percent(v: Option<&Value>) -> Option<u8> {
    let raw = match v? {
        Value::Number(n) => n.as_u64()?,
        Value::String(s) => s.trim().parse::<u64>().ok()?,
        _ => return None,
    };
    Some(((raw.min(15) * 100) / 15) as u8)
}
