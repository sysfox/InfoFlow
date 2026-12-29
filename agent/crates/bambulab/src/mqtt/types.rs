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
    pub print_error: Option<u64>,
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
        let mut errors: Vec<PrinterAlert> = p
            .hms
            .iter()
            .map(|h| PrinterAlert {
                code: format!("HMS_{:08X}_{:08X}", h.attr, h.code),
                message: None,
                url: None,
            })
            .collect();

        let state = match p.gcode_state.as_deref().unwrap_or("") {
            "IDLE" => PrinterState::Idle,
            "PREPARE" => PrinterState::Preparing,
            "RUNNING" => PrinterState::Printing,
            "PAUSE" => PrinterState::Paused,
            "FINISH" => PrinterState::Finished,
            "FAILED" => {
                let pe = p.print_error.unwrap_or(0);
                if p.hms.is_empty() && is_user_cancel_error(pe) {
                    PrinterState::Cancelled
                } else {
                    if pe > 0 && !is_user_cancel_error(pe) && errors.is_empty() {
                        errors.push(PrinterAlert {
                            code: format!("0x{:08X}", pe),
                            message: None,
                            url: None,
                        });
                    }
                    PrinterState::Error
                }
            }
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
                .filter(|s| !s.is_empty() && !s.contains("__no_such_file__"))
                .or_else(|| {
                    p.gcode_file
                        .clone()
                        .filter(|s| !s.is_empty() && !s.contains("__no_such_file__"))
                }),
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

fn is_user_cancel_error(code: u64) -> bool {
    if code == 0 {
        return true;
    }
    if matches!(code, 0x0500_4006 | 0x0300_400C | 0x0500_400C | 0x0500_402B) {
        return true;
    }
    let module = code >> 16;
    let sub = code & 0xFFFF;
    matches!(module, 0x0500 | 0x0300) && matches!(sub, 0x4006 | 0x400C)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn failed_state_maps_user_cancel_and_real_errors() {
        let mut st = BambuPrinterState::default();
        st.print.gcode_state = Some("FAILED".into());

        // print_error = None, no HMS -> Cancelled
        assert_eq!(st.to_unified().state, PrinterState::Cancelled);

        // print_error = 0, no HMS -> Cancelled
        st.print.print_error = Some(0);
        assert_eq!(st.to_unified().state, PrinterState::Cancelled);

        // User cancel error codes -> Cancelled
        for code in [0x0500_4006, 0x0300_400C, 0x0500_400C, 0x0500_402B] {
            st.print.print_error = Some(code);
            let u = st.to_unified();
            assert_eq!(u.state, PrinterState::Cancelled, "code=0x{code:08X}");
            assert!(u.errors.is_empty());
        }

        // Real print_error -> Error with alert
        st.print.print_error = Some(0x0300_0100);
        let err_u = st.to_unified();
        assert_eq!(err_u.state, PrinterState::Error);
        assert_eq!(err_u.errors.len(), 1);
        assert_eq!(err_u.errors[0].code, "0x03000100");

        // print_error = 0 but HMS present -> Error
        st.print.print_error = Some(0);
        st.print.hms.push(HmsEntry { attr: 0x0700_0100, code: 0x0001_0001 });
        assert_eq!(st.to_unified().state, PrinterState::Error);
    }

    #[test]
    fn filters_no_such_file_placeholder() {
        let mut st = BambuPrinterState::default();
        st.print.gcode_file = Some("__no_such_file__.gcode.3mf".into());
        assert_eq!(st.to_unified().current_file, None);

        st.print.subtask_name = Some("__no_such_file__".into());
        st.print.gcode_file = Some("real_part.gcode.3mf".into());
        assert_eq!(st.to_unified().current_file.as_deref(), Some("real_part.gcode.3mf"));
    }
}
