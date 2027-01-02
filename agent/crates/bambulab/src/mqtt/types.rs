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
    #[serde(default, deserialize_with = "deserialize_opt_u64")]
    pub print_error: Option<u64>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub mc_percent: Option<f32>,
    #[serde(default, deserialize_with = "deserialize_opt_u64")]
    pub mc_remaining_time: Option<u64>,
    #[serde(default, deserialize_with = "deserialize_opt_u32")]
    pub layer_num: Option<u32>,
    #[serde(default, deserialize_with = "deserialize_opt_u32")]
    pub total_layer_num: Option<u32>,
    #[serde(default, deserialize_with = "deserialize_opt_i32")]
    pub mc_print_stage: Option<i32>,
    #[serde(default, deserialize_with = "deserialize_opt_i32")]
    pub mc_print_sub_stage: Option<i32>,
    #[serde(default, deserialize_with = "deserialize_opt_i32")]
    pub gcode_file_prepare_percent: Option<i32>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub nozzle_temper: Option<f32>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub nozzle_target_temper: Option<f32>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub bed_temper: Option<f32>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub bed_target_temper: Option<f32>,
    #[serde(default, deserialize_with = "deserialize_opt_f32")]
    pub chamber_temper: Option<f32>,
    #[serde(default)]
    pub cooling_fan_speed: Option<Value>,
    #[serde(default)]
    pub big_fan1_speed: Option<Value>,
    #[serde(default)]
    pub big_fan2_speed: Option<Value>,
    #[serde(default)]
    pub heatbreak_fan_speed: Option<Value>,
    #[serde(default, deserialize_with = "deserialize_opt_u8")]
    pub spd_lvl: Option<u8>,
    #[serde(default, deserialize_with = "deserialize_opt_u32")]
    pub spd_mag: Option<u32>,
    #[serde(default, deserialize_with = "deserialize_opt_i32")]
    pub stg_cur: Option<i32>,
    #[serde(default)]
    pub subtask_name: Option<String>,
    #[serde(default)]
    pub gcode_file: Option<String>,
    #[serde(default)]
    pub wifi_signal: Option<String>,
    #[serde(default, deserialize_with = "deserialize_vec_or_null")]
    pub lights_report: Vec<LightReport>,
    #[serde(default, deserialize_with = "deserialize_vec_or_null")]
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
    #[serde(default, deserialize_with = "deserialize_u64")]
    pub attr: u64,
    #[serde(default, deserialize_with = "deserialize_u64")]
    pub code: u64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AmsContainer {
    #[serde(default, deserialize_with = "deserialize_vec_or_null")]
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
    #[serde(default, deserialize_with = "deserialize_string_or_number")]
    pub id: String,
    #[serde(default)]
    pub humidity: Option<String>,
    #[serde(default)]
    pub temp: Option<String>,
    #[serde(default, deserialize_with = "deserialize_vec_or_null")]
    pub tray: Vec<AmsTray>,
    /// AMS 2 Pro / AMS HT remaining drying minutes if reported.
    #[serde(default, deserialize_with = "deserialize_opt_u32")]
    pub dry_time: Option<u32>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AmsTray {
    #[serde(default, deserialize_with = "deserialize_string_or_number")]
    pub id: String,
    #[serde(default)]
    pub tray_type: Option<String>,
    #[serde(default)]
    pub tray_color: Option<String>,
    #[serde(default)]
    pub tray_info_idx: Option<String>,
    #[serde(default, deserialize_with = "deserialize_opt_i32")]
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

        let pe = p.print_error.unwrap_or(0);
        if pe > 0 && !is_user_cancel_error(pe) {
            errors.push(PrinterAlert {
                code: format!("0x{:08X}", pe),
                message: None,
                url: None,
            });
        }

        let gcode_state = p.gcode_state.as_deref().unwrap_or("").trim().to_ascii_uppercase();
        let state = match gcode_state.as_str() {
            "IDLE" => PrinterState::Idle,
            "PREPARE" => {
                if is_prepare_actually_printing(p) {
                    PrinterState::Printing
                } else {
                    PrinterState::Preparing
                }
            }
            "RUNNING" => PrinterState::Printing,
            "PAUSE" => PrinterState::Paused,
            "FINISH" => PrinterState::Finished,
            "FAILED" => {
                if p.hms.is_empty() && is_user_cancel_error(pe) {
                    PrinterState::Cancelled
                } else {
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

/// Returns `true` when Bambu firmware still reports `gcode_state == "PREPARE"` even though
/// the job has already transitioned into active printing.
///
/// Per Bambu Studio's `DeviceManager::get_stage_string`:
/// - `stg_cur == 0` means `"Printing"`
/// - `stg_cur == -1` or `255` means idle / unset
/// - other positive values denote active pre-print, calibration, filament, or pause stages
pub(crate) fn is_prepare_actually_printing(p: &PrintReport) -> bool {
    let has_active_progress = p.layer_num.unwrap_or(0) >= 1
        || p.mc_percent.is_some_and(|pct| pct > 0.0 && pct < 100.0);

    // Actively downloading/preparing the gcode file (1..=99%) -> still preparing unless
    // live layer/percent progress proves printing has already begun (e.g. missed final 100 delta).
    if let Some(prep_pct) = p.gcode_file_prepare_percent {
        if (1..100).contains(&prep_pct) && !has_active_progress {
            return false;
        }
    }

    match p.stg_cur {
        Some(0) => true,
        Some(s) if s > 0 && s != 255 => false,
        // Guard `< 100.0` (via `has_active_progress`) so stale 100% from a prior finish cannot promote.
        _ => has_active_progress,
    }
}

/// Pause `stg_cur` IDs from Bambu Studio's `DeviceManager::get_stage_string`.
pub(crate) fn is_pause_stage(stage: i32) -> bool {
    matches!(stage, 5 | 6 | 16 | 17 | 20 | 21 | 23 | 26..=28 | 30 | 32..=35)
}

pub(crate) fn parse_value_i32(v: &Value) -> Option<i32> {
    match v {
        Value::Number(n) => n
            .as_i64()
            .and_then(|i| i32::try_from(i).ok())
            .or_else(|| {
                n.as_f64()
                    .filter(|f| f.is_finite() && *f >= i32::MIN as f64 && *f <= i32::MAX as f64)
                    .map(|f| f.trunc() as i32)
            }),
        Value::String(s) => s.trim().parse::<i32>().ok(),
        _ => None,
    }
}

pub(crate) fn parse_value_u32(v: &Value) -> Option<u32> {
    match v {
        Value::Number(n) => n
            .as_u64()
            .and_then(|i| u32::try_from(i).ok())
            .or_else(|| {
                n.as_f64()
                    .filter(|f| f.is_finite() && *f >= 0.0 && *f <= u32::MAX as f64)
                    .map(|f| f.trunc() as u32)
            }),
        Value::String(s) => s.trim().parse::<u32>().ok(),
        _ => None,
    }
}

pub(crate) fn parse_value_u64(v: &Value) -> Option<u64> {
    match v {
        Value::Number(n) => n.as_u64().or_else(|| {
            n.as_f64()
                .filter(|f| f.is_finite() && *f >= 0.0 && *f <= u64::MAX as f64)
                .map(|f| f.trunc() as u64)
        }),
        Value::String(s) => s.trim().parse::<u64>().ok(),
        _ => None,
    }
}

pub(crate) fn parse_value_f32(v: &Value) -> Option<f32> {
    match v {
        Value::Number(n) => n.as_f64().filter(|f| f.is_finite()).map(|f| f as f32),
        Value::String(s) => s.trim().parse::<f32>().ok().filter(|f| f.is_finite()),
        _ => None,
    }
}

fn deserialize_opt_i32<'de, D>(deserializer: D) -> Result<Option<i32>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref().and_then(parse_value_i32))
}

fn deserialize_opt_u32<'de, D>(deserializer: D) -> Result<Option<u32>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref().and_then(parse_value_u32))
}

fn deserialize_opt_u64<'de, D>(deserializer: D) -> Result<Option<u64>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref().and_then(parse_value_u64))
}

fn deserialize_opt_f32<'de, D>(deserializer: D) -> Result<Option<f32>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref().and_then(parse_value_f32))
}

fn deserialize_opt_u8<'de, D>(deserializer: D) -> Result<Option<u8>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref()
        .and_then(parse_value_u32)
        .and_then(|n| u8::try_from(n).ok()))
}

fn deserialize_u64<'de, D>(deserializer: D) -> Result<u64, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(v.as_ref().and_then(parse_value_u64).unwrap_or(0))
}

fn deserialize_string_or_number<'de, D>(deserializer: D) -> Result<String, D::Error>
where
    D: serde::Deserializer<'de>,
{
    let v = Option::<Value>::deserialize(deserializer)?;
    Ok(match v {
        Some(Value::String(s)) => s,
        Some(Value::Number(n)) => n.to_string(),
        _ => String::new(),
    })
}

fn deserialize_vec_or_null<'de, D, T>(deserializer: D) -> Result<Vec<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    let v = Option::<Vec<T>>::deserialize(deserializer)?;
    Ok(v.unwrap_or_default())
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

pub(crate) fn is_user_cancel_error(code: u64) -> bool {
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

        // print_error = None or 0 without explicit cancel code -> Error (do not silently report Cancelled)
        assert_eq!(st.to_unified().state, PrinterState::Error);
        assert!(st.to_unified().errors.is_empty());

        st.print.print_error = Some(0);
        assert_eq!(st.to_unified().state, PrinterState::Error);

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

        // Real print_error AND HMS present -> BOTH alerts preserved
        st.print.hms.push(HmsEntry { attr: 0x0700_0100, code: 0x0001_0001 });
        let both_u = st.to_unified();
        assert_eq!(both_u.state, PrinterState::Error);
        assert_eq!(both_u.errors.len(), 2);
        assert!(both_u.errors.iter().any(|e| e.code == "0x03000100"));
        assert!(both_u.errors.iter().any(|e| e.code == "HMS_07000100_00010001"));

        // Non-FAILED state with real print_error also surfaces the alert
        st.print.hms.clear();
        st.print.gcode_state = Some("PAUSE".into());
        st.print.print_error = Some(0x0500_4001);
        let pause_u = st.to_unified();
        assert_eq!(pause_u.state, PrinterState::Paused);
        assert_eq!(pause_u.errors.len(), 1);
        assert_eq!(pause_u.errors[0].code, "0x05004001");

        // print_error = 0 but HMS present -> Error
        st.print.gcode_state = Some("FAILED".into());
        st.print.print_error = Some(0);
        st.print.hms.push(HmsEntry { attr: 0x0700_0100, code: 0x0001_0001 });
        assert_eq!(st.to_unified().state, PrinterState::Error);
    }

    #[test]
    fn deserializes_null_arrays_and_stringified_temps_and_ams_fields() {
        let raw = serde_json::json!({
            "print": {
                "gcode_state": "RUNNING",
                "nozzle_temper": "220.5",
                "nozzle_target_temper": "225",
                "bed_temper": "60.2",
                "bed_target_temper": "65",
                "chamber_temper": "38.0",
                "spd_lvl": "2",
                "spd_mag": "100",
                "lights_report": null,
                "hms": null,
                "ams": {
                    "ams": [{
                        "id": 0,
                        "dry_time": "120",
                        "tray": [{
                            "id": 1,
                            "tray_type": "PLA",
                            "remain": "75"
                        }]
                    }]
                }
            }
        });
        let st: BambuPrinterState = serde_json::from_value(raw).unwrap();
        assert_eq!(st.print.nozzle_temper, Some(220.5));
        assert_eq!(st.print.nozzle_target_temper, Some(225.0));
        assert_eq!(st.print.bed_temper, Some(60.2));
        assert_eq!(st.print.chamber_temper, Some(38.0));
        assert_eq!(st.print.spd_lvl, Some(2));
        assert_eq!(st.print.spd_mag, Some(100));
        assert!(st.print.lights_report.is_empty());
        assert!(st.print.hms.is_empty());
        let unit = &st.print.ams.unwrap().ams[0];
        assert_eq!(unit.id, "0");
        assert_eq!(unit.dry_time, Some(120));
        assert_eq!(unit.tray[0].id, "1");
        assert_eq!(unit.tray[0].remain, Some(75));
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

    #[test]
    fn prepare_promotes_to_printing_on_stg_cur_zero() {
        let mut st = BambuPrinterState::default();
        st.print.gcode_state = Some("PREPARE".into());
        st.print.stg_cur = Some(0);
        st.print.gcode_file_prepare_percent = Some(100);
        assert_eq!(st.to_unified().state, PrinterState::Printing);
    }

    #[test]
    fn prepare_promotes_to_printing_on_layer_or_progress_without_active_prep_stage() {
        for stg in [None, Some(-1), Some(255)] {
            let mut by_layer = BambuPrinterState::default();
            by_layer.print.gcode_state = Some("PREPARE".into());
            by_layer.print.stg_cur = stg;
            by_layer.print.layer_num = Some(1);
            by_layer.print.mc_percent = Some(0.0);
            assert_eq!(by_layer.to_unified().state, PrinterState::Printing, "stg={stg:?}");

            let mut by_pct = BambuPrinterState::default();
            by_pct.print.gcode_state = Some("PREPARE".into());
            by_pct.print.stg_cur = stg;
            by_pct.print.layer_num = Some(0);
            by_pct.print.mc_percent = Some(2.0);
            assert_eq!(by_pct.to_unified().state, PrinterState::Printing, "stg={stg:?}");
        }
    }

    #[test]
    fn prepare_stays_preparing_during_active_prep_stages_and_file_prepare() {
        for prep_stg in [1, 2, 3, 4, 7, 8, 9, 10, 11, 12, 13, 14, 15, 22, 24, 25] {
            let mut st = BambuPrinterState::default();
            st.print.gcode_state = Some("PREPARE".into());
            st.print.stg_cur = Some(prep_stg);
            st.print.layer_num = Some(0);
            st.print.mc_percent = Some(0.0);
            assert_eq!(
                st.to_unified().state,
                PrinterState::Preparing,
                "stg_cur={prep_stg}"
            );
        }

        // Still downloading/preparing gcode file -> Preparing even if stg_cur is 0
        let mut downloading = BambuPrinterState::default();
        downloading.print.gcode_state = Some("PREPARE".into());
        downloading.print.stg_cur = Some(0);
        downloading.print.gcode_file_prepare_percent = Some(45);
        assert_eq!(downloading.to_unified().state, PrinterState::Preparing);

        // Default/unset gcode_file_prepare_percent == 0 must not block promotion once printing starts
        let mut default_zero_prep = BambuPrinterState::default();
        default_zero_prep.print.gcode_state = Some("PREPARE".into());
        default_zero_prep.print.stg_cur = Some(0);
        default_zero_prep.print.gcode_file_prepare_percent = Some(0);
        assert_eq!(default_zero_prep.to_unified().state, PrinterState::Printing);

        // Missed final 100% prepare delta must not block promotion when live layer/progress advances
        let mut missed_prep_done = BambuPrinterState::default();
        missed_prep_done.print.gcode_state = Some("PREPARE".into());
        missed_prep_done.print.stg_cur = Some(0);
        missed_prep_done.print.gcode_file_prepare_percent = Some(45);
        missed_prep_done.print.layer_num = Some(1);
        assert_eq!(missed_prep_done.to_unified().state, PrinterState::Printing);

        // Explicit ABL stage guards against stale layer/percent from an un-merged snapshot
        let mut stale_with_abl = BambuPrinterState::default();
        stale_with_abl.print.gcode_state = Some("PREPARE".into());
        stale_with_abl.print.stg_cur = Some(1);
        stale_with_abl.print.layer_num = Some(50);
        stale_with_abl.print.mc_percent = Some(100.0);
        assert_eq!(stale_with_abl.to_unified().state, PrinterState::Preparing);

        // Stale 100% without layer or stg_cur==0 must not falsely promote
        let mut stale_100 = BambuPrinterState::default();
        stale_100.print.gcode_state = Some("PREPARE".into());
        stale_100.print.stg_cur = Some(255);
        stale_100.print.layer_num = Some(0);
        stale_100.print.mc_percent = Some(100.0);
        assert_eq!(stale_100.to_unified().state, PrinterState::Preparing);
    }

    #[test]
    fn deserializes_numeric_strings_and_normalizes_gcode_state() {
        let raw = serde_json::json!({
            "print": {
                "gcode_state": " prepare ",
                "stg_cur": "0",
                "mc_print_stage": "2",
                "mc_print_sub_stage": "0",
                "gcode_file_prepare_percent": "100",
                "layer_num": "1",
                "total_layer_num": "120",
                "mc_percent": "3.5",
                "mc_remaining_time": "42",
                "print_error": "0"
            }
        });
        let st: BambuPrinterState = serde_json::from_value(raw).unwrap();
        assert_eq!(st.print.stg_cur, Some(0));
        assert_eq!(st.print.mc_print_stage, Some(2));
        assert_eq!(st.print.mc_print_sub_stage, Some(0));
        assert_eq!(st.print.gcode_file_prepare_percent, Some(100));
        assert_eq!(st.print.layer_num, Some(1));
        assert_eq!(st.print.total_layer_num, Some(120));
        assert_eq!(st.print.mc_percent, Some(3.5));
        assert_eq!(st.print.mc_remaining_time, Some(42));
        assert_eq!(st.print.print_error, Some(0));
        assert_eq!(st.to_unified().state, PrinterState::Printing);
    }
}
