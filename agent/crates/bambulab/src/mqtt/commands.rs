use printer_core::{ExtrusionCalibrationProfile, PrintOptions, PrinterOptions};
use serde_json::{json, Value};

use crate::models::BambuModel;

/// Parameters for `print.ams_filament_drying` matching `BambuStudio.dll` (`0x31ed430`/`0x31ed9d0`
/// + helper `0x31edf40` which writes `"ams_id"`).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AmsDryingParams {
    /// Target AMS unit ID (`"ams_id"`, written by `0x31edf40` for both start and stop).
    pub ams_id: u8,
    /// `1` = start drying, `0` = stop drying.
    pub mode: i32,
    pub filament: String,
    pub temp: u16,
    /// Drying duration in integer hours (confirmed from `AMSDryControl.cpp` `'%d-%d h'`).
    pub duration: u16,
    pub humidity: u16,
    pub rotate_tray: bool,
    pub cooling_temp: u16,
    pub close_power_conflict: bool,
}

impl Default for AmsDryingParams {
    fn default() -> Self {
        Self {
            ams_id: 0,
            mode: 1,
            filament: String::new(),
            temp: 0,
            duration: 0,
            humidity: 0,
            rotate_tray: false,
            cooling_temp: 0,
            close_power_conflict: false,
        }
    }
}

/// Parameters for `print.ams_filament_setting` matching `BambuStudio.dll` (`0x285a8f0`).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AmsFilamentSettingParams {
    pub ams_id: u8,
    pub slot_id: u8,
    pub tray_id: u8,
    pub tray_info_idx: String,
    pub setting_id: String,
    pub tray_color: String,
    pub nozzle_temp_min: u16,
    pub nozzle_temp_max: u16,
    pub tray_type: String,
    pub cols: Vec<String>,
    pub ctype: i32,
}

/// Parameters for `print.ams_user_setting` matching `BambuStudio.dll` (`0x285c340`).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AmsUserSettingParams {
    pub ams_id: i32,
    pub startup_read_option: bool,
    pub tray_read_option: bool,
    pub calibrate_remain_flag: bool,
    pub filament_tab_auto_read_rfid: bool,
}

impl Default for AmsUserSettingParams {
    fn default() -> Self {
        Self {
            ams_id: -1,
            startup_read_option: true,
            tray_read_option: true,
            calibrate_remain_flag: false,
            filament_tab_auto_read_rfid: false,
        }
    }
}

/// Parameters for `print.ams_change_filament` matching `BambuStudio.dll` (`0x28595b0`).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AmsChangeFilamentParams {
    pub temper_check: bool,
    pub curr_temp: u16,
    pub tar_temp: u16,
    pub ams_id: u8,
    pub target: u8,
    pub slot_id: u8,
    pub extruder_id: u8,
}

impl Default for AmsChangeFilamentParams {
    fn default() -> Self {
        Self {
            temper_check: true,
            curr_temp: 0,
            tar_temp: 0,
            ams_id: 0,
            target: 255,
            slot_id: 255,
            extruder_id: 0,
        }
    }
}

/// Optional plate/bed parameters for `print.project_file`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProjectFileParams {
    /// 1-based plate index mapped to `param: "Metadata/plate_<plate_idx>.gcode"`.
    pub plate_idx: u32,
    /// Plate bed type string (e.g. `"auto"`, `"cool_plate"`, `"textured_plate"`).
    pub bed_type: String,
}

impl Default for ProjectFileParams {
    fn default() -> Self {
        Self {
            plate_idx: 1,
            bed_type: "auto".to_string(),
        }
    }
}

/// Parameters for `print.extrusion_cali_get` matching `BambuStudio.dll` (`0x285f330`).
#[derive(Debug, Clone, PartialEq)]
pub struct ExtrusionCaliGetParams {
    pub filament_id: String,
    pub extruder_id: i32,
    pub nozzle_id: String,
    pub nozzle_diameter: f32,
    pub nozzle_pos: i32,
    pub nozzle_sn: String,
}

impl Default for ExtrusionCaliGetParams {
    fn default() -> Self {
        Self {
            filament_id: String::new(),
            extruder_id: 0,
            nozzle_id: String::new(),
            nozzle_diameter: 0.4,
            nozzle_pos: 0,
            nozzle_sn: String::new(),
        }
    }
}

/// Parameters for `print.extrusion_cali_sel` matching `BambuStudio.dll` (`0x286b660`).
#[derive(Debug, Clone, PartialEq)]
pub struct ExtrusionCaliSelParams {
    pub tray_id: u8,
    pub ams_id: u8,
    pub slot_id: u8,
    pub cali_idx: i32,
    pub filament_id: String,
    pub nozzle_pos: i32,
    pub nozzle_sn: String,
    pub nozzle_diameter: f32,
}

impl Default for ExtrusionCaliSelParams {
    fn default() -> Self {
        Self {
            tray_id: 0,
            ams_id: 0,
            slot_id: 0,
            cali_idx: -1,
            filament_id: String::new(),
            nozzle_pos: 0,
            nozzle_sn: String::new(),
            nozzle_diameter: 0.4,
        }
    }
}

/// Single filament entry for multi `print.extrusion_cali_set` (`BambuStudio.dll` `0x2864b60`).
#[derive(Debug, Clone, PartialEq)]
pub struct ExtrusionCaliSetFilament {
    pub tray_id: u8,
    pub cali_idx: i32,
    pub extruder_id: i32,
    pub nozzle_id: String,
    pub nozzle_diameter: f32,
    pub ams_id: u8,
    pub slot_id: u8,
    pub filament_id: String,
    pub setting_id: String,
    pub name: String,
    /// Formatted as C `%f` (`"{:.6}"`).
    pub k_value: f32,
    /// Formatted as C `%f` (`"{:.6}"`), or `"0.0"` when `None`.
    pub n_coef: Option<f32>,
    pub nozzle_pos: i32,
    pub nozzle_sn: String,
}

impl Default for ExtrusionCaliSetFilament {
    fn default() -> Self {
        Self {
            tray_id: 0,
            cali_idx: -1,
            extruder_id: 0,
            nozzle_id: String::new(),
            nozzle_diameter: 0.4,
            ams_id: 0,
            slot_id: 0,
            filament_id: String::new(),
            setting_id: String::new(),
            name: String::new(),
            k_value: 0.0,
            n_coef: None,
            nozzle_pos: 0,
            nozzle_sn: String::new(),
        }
    }
}

/// Parameters for legacy `print.extrusion_cali_set` (`BambuStudio.dll` `0x285e4f0`).
#[derive(Debug, Clone, PartialEq)]
pub struct ExtrusionCaliSetLegacyParams {
    pub tray_id: u8,
    pub k_value: f32,
    pub n_coef: f32,
    pub bed_temp: i32,
    pub nozzle_temp: i32,
    pub max_volumetric_speed: f32,
}

/// Build `pushing.pushall` command payload.
pub fn pushall(seq: u64) -> Value {
    json!({
        "pushing": {
            "sequence_id": seq.to_string(),
            "command": "pushall",
            "version": 1,
            "push_target": 1
        }
    })
}

/// Build `info.get_version` command payload.
pub fn get_version(seq: u64) -> Value {
    json!({
        "info": {
            "sequence_id": seq.to_string(),
            "command": "get_version"
        }
    })
}

/// Build `system.get_access_code` command payload (`QoS 0`, `BambuStudio.dll` `0x285eab0`).
///
/// Verified live on A1 `01.09.00.00`: replies with `result="success"` and keys
/// `access_code`, `command`, `reason`, `result`, `sequence_id`. Callers must not log
/// the returned `access_code` value.
pub fn get_access_code(seq: u64) -> Value {
    json!({
        "system": {
            "sequence_id": seq.to_string(),
            "command": "get_access_code"
        }
    })
}

/// Build `print.project_file` command payload to start printing an uploaded `.3mf`/`.gcode`.
///
/// Bare filenames default to `ftp:///<filename>` (matching P1P/P1S). For models expecting
/// `file:///sdcard/<filename>` (X1/A1/H2/P2/X2), pass a pre-qualified URL or call
/// [`project_file_for_model`].
///
/// `md5` should be the target plate G-code MD5 from `Metadata/plate_<N>.gcode.md5` when available.
/// Live A1 `01.09.00.00` echoed all 17 keys; keep `bed_leveling` (single `l`), `ams_mapping`,
/// and the model-specific `url` prefix. Fields assembled inside packed `bambu_networking.dll`
/// are intentionally not guessed here.
pub fn project_file(seq: u64, filename: &str, options: &PrintOptions, md5: &str) -> Value {
    project_file_with_params(seq, filename, options, md5, 1, "auto")
}

/// Build `print.project_file` command payload with explicit `plate_idx` (1-based) and `bed_type`.
pub fn project_file_with_params(
    seq: u64,
    filename: &str,
    options: &PrintOptions,
    md5: &str,
    plate_idx: u32,
    bed_type: &str,
) -> Value {
    let url = if filename.starts_with("ftp://") || filename.starts_with("file://") {
        filename.to_string()
    } else {
        let trimmed = filename.trim_start_matches('/');
        format!("ftp:///{trimmed}")
    };
    let basename = filename
        .rsplit('/')
        .next()
        .unwrap_or(filename)
        .trim_start_matches('/');
    let lower = basename.to_ascii_lowercase();
    let stripped = if lower.ends_with(".gcode.3mf") {
        &basename[..basename.len() - ".gcode.3mf".len()]
    } else if lower.ends_with(".3mf") {
        &basename[..basename.len() - ".3mf".len()]
    } else if lower.ends_with(".gcode") {
        &basename[..basename.len() - ".gcode".len()]
    } else {
        basename
    };
    let subtask_name = if stripped.is_empty() {
        basename
    } else {
        stripped
    };
    let md5_upper = md5.trim().to_ascii_uppercase();
    let plate = plate_idx.max(1);
    let bed = if bed_type.trim().is_empty() {
        "auto"
    } else {
        bed_type.trim()
    };
    let is_bare_gcode = lower.ends_with(".gcode") && !lower.ends_with(".gcode.3mf");
    let param = if is_bare_gcode {
        basename.to_string()
    } else {
        format!("Metadata/plate_{plate}.gcode")
    };
    let ams_mapping = if !options.use_material_system {
        Vec::new()
    } else {
        options.material_mapping.clone()
    };
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "project_file",
            "param": param,
            "project_id": "0",
            "profile_id": "0",
            "task_id": "0",
            "subtask_id": "0",
            "file": basename,
            "subtask_name": subtask_name,
            "file_type": "",
            "url": url,
            "md5": md5_upper,
            "use_ams": options.use_material_system,
            "ams_mapping": ams_mapping,
            "bed_leveling": options.bed_leveling,
            "flow_cali": options.flow_calibration,
            "vibration_cali": options.vibration_calibration,
            "layer_inspect": options.first_layer_inspection,
            "timelapse": options.timelapse,
            "bed_type": bed
        }
    })
}

/// Build `print.project_file` resolving bare filenames using `model.project_file_url(...)`.
pub fn project_file_for_model(
    seq: u64,
    model: BambuModel,
    filename: &str,
    options: &PrintOptions,
    md5: &str,
    plate_idx: u32,
    bed_type: &str,
) -> Value {
    let url = model.project_file_url(filename);
    project_file_with_params(seq, &url, options, md5, plate_idx, bed_type)
}

pub fn pause(seq: u64) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "pause",
            "param": ""
        }
    })
}

pub fn resume(seq: u64) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "resume",
            "param": ""
        }
    })
}

pub fn stop(seq: u64) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "stop",
            "param": ""
        }
    })
}

/// Build `print.gcode_line` command payload (multiple lines separated by `\n`).
pub fn gcode_line(seq: u64, gcode: &str) -> Value {
    gcode_line_with_user(seq, gcode, "")
}

/// Build `print.gcode_line` matching `BambuStudio.dll` (`0x2880310`) with explicit `user_id`.
pub fn gcode_line_with_user(seq: u64, gcode: &str, user_id: &str) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "gcode_line",
            "param": gcode,
            "user_id": user_id
        }
    })
}

/// Build `print.print_speed` command (`1`=Silent, `2`=Standard, `3`=Sport, `4`=Ludicrous).
pub fn print_speed(seq: u64, level: u8) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_speed",
            "param": level.clamp(1, 4).to_string()
        }
    })
}

/// Build `system.ledctrl` command payload matching `BambuStudio.dll` (`0x352e8e3`) defaults.
pub fn ledctrl(seq: u64, node: &str, mode: &str) -> Value {
    json!({
        "system": {
            "sequence_id": seq.to_string(),
            "command": "ledctrl",
            "led_node": node,
            "led_mode": mode,
            "led_on_time": 500,
            "led_off_time": 500,
            "loop_times": 1,
            "interval_time": 1000
        }
    })
}

/// Build `print.set_nozzle_temp` command payload matching `BambuStudio.dll` (`0x2864820`, QoS 1).
pub fn set_nozzle_temp_cmd(seq: u64, extruder_index: i32, target_temp: i32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "set_nozzle_temp",
            "extruder_index": extruder_index,
            "target_temp": target_temp
        }
    })
}

/// Build `print.set_bed_temp` command payload matching `BambuStudio.dll` (`0x2863a80`, QoS 0).
pub fn set_bed_temp_cmd(seq: u64, temp: i32) -> Value {
    json!({
        "print": {
            "command": "set_bed_temp",
            "temp": temp,
            "sequence_id": seq.to_string()
        }
    })
}

/// Build `print.set_ctt` chamber target temperature payload (`BambuStudio.dll` `0x352e620`, QoS 1).
pub fn set_ctt_cmd(seq: u64, ctt_val: i32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "set_ctt",
            "ctt_val": ctt_val
        }
    })
}

/// Build `print.set_fan` structured fan command payload (`BambuStudio.dll` `0x31e8690`, QoS 0).
pub fn set_fan_cmd(seq: u64, fan_index: i32, speed: i32) -> Value {
    json!({
        "print": {
            "command": "set_fan",
            "sequence_id": seq.to_string(),
            "fan_index": fan_index,
            "speed": speed
        }
    })
}

/// Build `system.set_accessories` command payload for nozzle changes.
///
/// Legacy command: literal `"set_accessories"` is absent from `BambuStudio.dll` `02.09.02.62`.
pub fn set_nozzle_accessory(seq: u64, diameter_mm: f32, nozzle_type: &str) -> Value {
    json!({
        "system": {
            "sequence_id": seq.to_string(),
            "command": "set_accessories",
            "accessory_type": "nozzle",
            "nozzle_diameter": diameter_mm,
            "nozzle_type": nozzle_type
        }
    })
}

/// Build `print.ams_change_filament` command payload (backward-compatible wrapper).
pub fn ams_change_filament(seq: u64, target_tray: u8, curr_temp: u16, tar_temp: u16) -> Value {
    let (ams_id, slot_id) = if target_tray >= 254 {
        (255, 255)
    } else {
        (target_tray / 4, target_tray % 4)
    };
    ams_change_filament_with_params(
        seq,
        &AmsChangeFilamentParams {
            temper_check: true,
            curr_temp,
            tar_temp,
            ams_id,
            target: target_tray,
            slot_id,
            extruder_id: 0,
        },
    )
}

/// Build `print.ams_change_filament` matching `BambuStudio.dll` (`0x28595b0`).
pub fn ams_change_filament_with_params(seq: u64, params: &AmsChangeFilamentParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_change_filament",
            "temper_check": params.temper_check,
            "curr_temp": params.curr_temp,
            "tar_temp": params.tar_temp,
            "ams_id": params.ams_id,
            "target": params.target,
            "slot_id": params.slot_id,
            "extruder_id": params.extruder_id
        }
    })
}

/// Build `print.ams_filament_setting` command payload (backward-compatible wrapper).
#[allow(clippy::too_many_arguments)]
pub fn ams_filament_setting(
    seq: u64,
    ams_id: u8,
    tray_id: u8,
    tray_info_idx: &str,
    tray_type: &str,
    tray_color_rrggbbaa: &str,
    nozzle_temp_min: u16,
    nozzle_temp_max: u16,
) -> Value {
    ams_filament_setting_with_params(
        seq,
        &AmsFilamentSettingParams {
            ams_id,
            slot_id: tray_id,
            tray_id,
            tray_info_idx: tray_info_idx.to_string(),
            setting_id: String::new(),
            tray_color: tray_color_rrggbbaa.to_string(),
            nozzle_temp_min,
            nozzle_temp_max,
            tray_type: tray_type.to_string(),
            cols: vec![tray_color_rrggbbaa.to_string()],
            ctype: 0,
        },
    )
}

/// Build `print.ams_filament_setting` matching `BambuStudio.dll` (`0x285a8f0`).
pub fn ams_filament_setting_with_params(seq: u64, params: &AmsFilamentSettingParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_filament_setting",
            "ams_id": params.ams_id,
            "slot_id": params.slot_id,
            "tray_id": params.tray_id,
            "tray_info_idx": params.tray_info_idx,
            "setting_id": params.setting_id,
            "tray_color": params.tray_color,
            "nozzle_temp_min": params.nozzle_temp_min,
            "nozzle_temp_max": params.nozzle_temp_max,
            "tray_type": params.tray_type,
            "cols": params.cols,
            "ctype": params.ctype
        }
    })
}

/// Build `print.ams_control` command (`"resume"`, `"reset"`, `"pause"`, `"done"`, or `"abort"`).
pub fn ams_control(seq: u64, param: &str) -> Value {
    ams_control_with_options(seq, param, false)
}

/// Build `print.ams_control` matching `BambuStudio.dll` (`0x285a1a0`).
pub fn ams_control_with_options(seq: u64, param: &str, mc_remind_disable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_control",
            "param": param,
            "mc_remind_disable": mc_remind_disable
        }
    })
}

/// Build `print.ams_user_setting` command payload (backward-compatible wrapper).
pub fn ams_user_setting(
    seq: u64,
    ams_id: u8,
    startup_read_option: bool,
    tray_read_option: bool,
) -> Value {
    ams_user_setting_with_params(
        seq,
        &AmsUserSettingParams {
            ams_id: ams_id as i32,
            startup_read_option,
            tray_read_option,
            calibrate_remain_flag: false,
            filament_tab_auto_read_rfid: false,
        },
    )
}

/// Build `print.ams_user_setting` matching `BambuStudio.dll` (`0x285c340`).
pub fn ams_user_setting_with_params(seq: u64, params: &AmsUserSettingParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_user_setting",
            "ams_id": params.ams_id,
            "startup_read_option": params.startup_read_option,
            "tray_read_option": params.tray_read_option,
            "calibrate_remain_flag": params.calibrate_remain_flag,
            "filament_tab_auto_read_rfid": params.filament_tab_auto_read_rfid
        }
    })
}

/// Build `print.ams_change_filament` configured for unloading (`target: 255, slot_id: 255`).
pub fn ams_unload_filament(
    seq: u64,
    ams_id: u8,
    curr_temp: u16,
    tar_temp: u16,
    extruder_id: u8,
) -> Value {
    ams_change_filament_with_params(
        seq,
        &AmsChangeFilamentParams {
            temper_check: true,
            curr_temp,
            tar_temp,
            ams_id,
            target: 255,
            slot_id: 255,
            extruder_id,
        },
    )
}

/// Build `print.unload_filament` command payload.
///
/// Legacy command: literal `"unload_filament"` is absent from `BambuStudio.dll` `02.09.02.62`.
/// Official clients unload via [`ams_unload_filament`] (`ams_change_filament` with `target: 255, slot_id: 255`).
pub fn unload_filament(seq: u64) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "unload_filament"
        }
    })
}

/// Build `print.skip_objects` command payload.
pub fn skip_objects(seq: u64, obj_ids: &[u32]) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "skip_objects",
            "obj_list": obj_ids
        }
    })
}

/// Build `print.calibration` command payload.
pub fn calibration(seq: u64, option: u32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "calibration",
            "option": option
        }
    })
}

/// Build `print.ams_filament_drying` command payload (backward-compatible wrapper).
///
/// Uses the exact `BambuStudio.dll` (`0x31ed430`/`0x31ed9d0` + `0x31edf40`) schema,
/// mapping `"stop"` -> `mode: 0` and any other action -> `mode: 1`, with `duration` in hours.
pub fn ams_filament_drying(
    seq: u64,
    ams_id: u8,
    action: &str,
    temp_c: u16,
    hours: u16,
    rotate_tray: bool,
) -> Value {
    let mode = if action.eq_ignore_ascii_case("stop") {
        0
    } else {
        1
    };
    ams_filament_drying_with_params(
        seq,
        &AmsDryingParams {
            ams_id,
            mode,
            filament: String::new(),
            temp: temp_c,
            duration: hours,
            humidity: 0,
            rotate_tray,
            cooling_temp: 0,
            close_power_conflict: false,
        },
    )
}

/// Build `print.ams_filament_drying` matching `BambuStudio.dll` (`0x31ed430`/`0x31ed9d0` + `0x31edf40`).
pub fn ams_filament_drying_with_params(seq: u64, params: &AmsDryingParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_filament_drying",
            "ams_id": params.ams_id,
            "mode": params.mode,
            "filament": params.filament,
            "temp": params.temp,
            "duration": params.duration,
            "humidity": params.humidity,
            "rotate_tray": params.rotate_tray,
            "cooling_temp": params.cooling_temp,
            "close_power_conflict": params.close_power_conflict
        }
    })
}

/// Build `xcam.xcam_control_set` command payload matching `BambuStudio.dll` (`0x31f8ba0`).
pub fn xcam_control_set(seq: u64, module_name: &str, enable: bool) -> Value {
    xcam_control_full(seq, module_name, enable, enable, true, None)
}

/// Build `xcam.xcam_control_set` with halt-print sensitivity (`"low"` / `"medium"` / `"high"`).
pub fn xcam_control_with_sensitivity(
    seq: u64,
    module_name: &str,
    enable: bool,
    sensitivity: &str,
) -> Value {
    xcam_control_full(seq, module_name, enable, enable, true, Some(sensitivity))
}

/// Build `xcam.xcam_control_set` with explicit `control`, `enable`, `print_halt`, and sensitivity.
pub fn xcam_control_full(
    seq: u64,
    module_name: &str,
    control: bool,
    enable: bool,
    print_halt: bool,
    halt_print_sensitivity: Option<&str>,
) -> Value {
    let mut obj = json!({
        "sequence_id": seq.to_string(),
        "command": "xcam_control_set",
        "module_name": module_name,
        "control": control,
        "enable": enable,
        "print_halt": print_halt
    });
    if let (Some(sens), Value::Object(map)) = (halt_print_sensitivity, &mut obj) {
        map.insert("halt_print_sensitivity".into(), json!(sens));
    }
    json!({ "xcam": obj })
}

/// Build `print.print_option` payload configuring runtime printer behaviors (backward-compatible).
///
/// Note: `BambuStudio.dll` emits one separate `print_option` message per option; use
/// [`print_option_messages`] or the single-option `print_option_*` builders for byte-exact parity.
pub fn print_option(seq: u64, options: &PrinterOptions) -> Value {
    let mut obj = json!({
        "sequence_id": seq.to_string(),
        "command": "print_option",
    });
    if let Value::Object(map) = &mut obj {
        if let Some(v) = options.auto_recovery_step_loss {
            map.insert("auto_recovery".into(), json!(v));
        }
        if let Some(v) = options.auto_switch_filament {
            map.insert("auto_switch_filament".into(), json!(v));
        }
        if let Some(v) = options.sound_enable {
            map.insert("sound_enable".into(), json!(v));
        }
        if let Some(v) = options.filament_tangle_detect {
            map.insert("filament_tangle_detect".into(), json!(v));
        }
        if let Some(v) = options.air_purification {
            map.insert("air_purification".into(), json!(v));
        }
    }
    json!({ "print": obj })
}

/// Build `print.print_option` for `air_print_detect` (`BambuStudio.dll` `0x2859190`).
pub fn print_option_air_print_detect(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "air_print_detect": enable
        }
    })
}

/// Build `print.print_option` for `auto_switch_filament` (`BambuStudio.dll` `0x285bff0`).
pub fn print_option_auto_switch_filament(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "auto_switch_filament": enable
        }
    })
}

/// Build `print.print_option` for `auto_recovery` with `option` int (`BambuStudio.dll` `0x2866010`/`0x31f7cb0`).
pub fn print_option_auto_recovery(seq: u64, option: i32, auto_recovery: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "option": option,
            "auto_recovery": auto_recovery
        }
    })
}

/// Build `print.print_option` for `air_printing_detection` (`BambuStudio.dll` `0x31f71e0`).
pub fn print_option_air_printing_detection(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "air_printing_detection": enable
        }
    })
}

/// Build `print.print_option` for `nozzle_blob_detect` (`BambuStudio.dll` `0x31f74a0`).
pub fn print_option_nozzle_blob_detect(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "nozzle_blob_detect": enable
        }
    })
}

/// Build `print.print_option` for `nozzle_blob_detect_v2` (`BambuStudio.dll` `0x31f88b0`).
pub fn print_option_nozzle_blob_detect_v2(seq: u64, mode: i32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "nozzle_blob_detect_v2": mode
        }
    })
}

/// Build `print.print_option` for `filament_tangle_detect` (`BambuStudio.dll` `0x31f7a10`).
pub fn print_option_filament_tangle_detect(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "filament_tangle_detect": enable
        }
    })
}

/// Build `print.print_option` for `sound_enable` (`BambuStudio.dll` `0x31f7fc0`).
pub fn print_option_sound_enable(seq: u64, enable: bool) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "sound_enable": enable
        }
    })
}

/// Build `print.print_option` for `air_purification` (`0` / `1` / `2`, `BambuStudio.dll` `0x31f8260`).
pub fn print_option_air_purification(seq: u64, mode: i32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "print_option",
            "air_purification": mode
        }
    })
}

/// Split a [`PrinterOptions`] struct into individual `BambuStudio.dll`-exact `print_option` payloads.
pub fn print_option_messages(mut next_seq: impl FnMut() -> u64, options: &PrinterOptions) -> Vec<Value> {
    let mut out = Vec::new();
    if let Some(v) = options.auto_recovery_step_loss {
        out.push(print_option_auto_recovery(next_seq(), 0, v));
    }
    if let Some(v) = options.auto_switch_filament {
        out.push(print_option_auto_switch_filament(next_seq(), v));
    }
    if let Some(v) = options.sound_enable {
        out.push(print_option_sound_enable(next_seq(), v));
    }
    if let Some(v) = options.filament_tangle_detect {
        out.push(print_option_filament_tangle_detect(next_seq(), v));
    }
    if let Some(v) = options.air_purification {
        out.push(print_option_air_purification(next_seq(), if v { 1 } else { 0 }));
    }
    out
}

/// Build `print.extrusion_cali_get` command payload (backward-compatible wrapper).
///
/// Matches `BambuStudio.dll` (`0x285f330`) keys; for just `nozzle_diameter` use
/// [`extrusion_cali_get_result`].
pub fn extrusion_cali_get(seq: u64, nozzle_diameter: f32) -> Value {
    extrusion_cali_get_with_params(
        seq,
        &ExtrusionCaliGetParams {
            nozzle_diameter,
            ..Default::default()
        },
    )
}

/// Build `print.extrusion_cali_get` matching `BambuStudio.dll` (`0x285f330`).
///
/// Note: on live A1 `01.09.00.00`, this 6-key `extrusion_cali_get` payload returned
/// `result="fail"` / `"error string"`; use [`extrusion_cali_get_result`] to fetch stored
/// `k_value`/`n_coef` values (`result="success"`).
pub fn extrusion_cali_get_with_params(seq: u64, params: &ExtrusionCaliGetParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_get",
            "filament_id": params.filament_id,
            "extruder_id": params.extruder_id,
            "nozzle_id": params.nozzle_id,
            "nozzle_diameter": format!("{:.1}", params.nozzle_diameter),
            "nozzle_pos": params.nozzle_pos,
            "nozzle_sn": params.nozzle_sn
        }
    })
}

/// Build `print.extrusion_cali_get_result` matching `BambuStudio.dll` (`0x285efc0`).
///
/// Verified live on A1 `01.09.00.00`: `nozzle_diameter = "0.4"` returns `result="success"`
/// with stored `k_value`/`n_coef` entries (unlike the 6-key `extrusion_cali_get`).
pub fn extrusion_cali_get_result(seq: u64, nozzle_diameter: f32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_get_result",
            "nozzle_diameter": format!("{nozzle_diameter:.1}")
        }
    })
}

/// Build `print.extrusion_cali_sel` command payload (backward-compatible wrapper).
pub fn extrusion_cali_sel(seq: u64, tray_id: u8, cali_idx: i32) -> Value {
    let (ams_id, slot_id) = if tray_id >= 254 {
        (255, 255)
    } else {
        (tray_id / 4, tray_id % 4)
    };
    extrusion_cali_sel_with_params(
        seq,
        &ExtrusionCaliSelParams {
            tray_id,
            ams_id,
            slot_id,
            cali_idx,
            ..Default::default()
        },
    )
}

/// Build `print.extrusion_cali_sel` matching `BambuStudio.dll` (`0x286b660`).
pub fn extrusion_cali_sel_with_params(seq: u64, params: &ExtrusionCaliSelParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_sel",
            "tray_id": params.tray_id,
            "ams_id": params.ams_id,
            "slot_id": params.slot_id,
            "cali_idx": params.cali_idx,
            "filament_id": params.filament_id,
            "nozzle_pos": params.nozzle_pos,
            "nozzle_sn": params.nozzle_sn,
            "nozzle_diameter": format!("{:.1}", params.nozzle_diameter)
        }
    })
}

/// Build `print.extrusion_cali_set` command payload (backward-compatible wrapper).
///
/// For byte-exact `BambuStudio.dll` parity use [`extrusion_cali_set_multi`] (`0x2864b60`)
/// or [`extrusion_cali_set_legacy`] (`0x285e4f0`).
pub fn extrusion_cali_set(seq: u64, profile: &ExtrusionCalibrationProfile) -> Value {
    let mut obj = json!({
        "sequence_id": seq.to_string(),
        "command": "extrusion_cali_set",
        "k_value": profile.k_value,
        "n_coef": profile.n_coef,
        "filament_id": profile.filament_id,
        "nozzle_diameter": format!("{:.1}", profile.nozzle_diameter)
    });
    if let (Some(tray_id), Value::Object(map)) = (profile.tray_id, &mut obj) {
        map.insert("tray_id".into(), json!(tray_id));
    }
    json!({ "print": obj })
}

/// Build legacy `print.extrusion_cali_set` matching `BambuStudio.dll` (`0x285e4f0`).
pub fn extrusion_cali_set_legacy(seq: u64, params: &ExtrusionCaliSetLegacyParams) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_set",
            "tray_id": params.tray_id,
            "k_value": params.k_value,
            "n_coef": params.n_coef,
            "bed_temp": params.bed_temp,
            "nozzle_temp": params.nozzle_temp,
            "max_volumetric_speed": params.max_volumetric_speed
        }
    })
}

/// Build multi-filament `print.extrusion_cali_set` matching `BambuStudio.dll` (`0x2864b60`).
///
/// `k_value` and `n_coef` are formatted as C `%f` strings (`"{:.6}"`, defaulting `n_coef` to `"0.0"`).
pub fn extrusion_cali_set_multi(
    seq: u64,
    nozzle_diameter: f32,
    filaments: &[ExtrusionCaliSetFilament],
) -> Value {
    let entries: Vec<Value> = filaments
        .iter()
        .map(|f| {
            let n_coef = match f.n_coef {
                Some(v) => format!("{v:.6}"),
                None => "0.0".to_string(),
            };
            json!({
                "tray_id": f.tray_id,
                "cali_idx": f.cali_idx,
                "extruder_id": f.extruder_id,
                "nozzle_id": f.nozzle_id,
                "nozzle_diameter": format!("{:.1}", f.nozzle_diameter),
                "ams_id": f.ams_id,
                "slot_id": f.slot_id,
                "filament_id": f.filament_id,
                "setting_id": f.setting_id,
                "name": f.name,
                "k_value": format!("{:.6}", f.k_value),
                "n_coef": n_coef,
                "nozzle_pos": f.nozzle_pos,
                "nozzle_sn": f.nozzle_sn
            })
        })
        .collect();
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_set",
            "nozzle_diameter": format!("{nozzle_diameter:.1}"),
            "filaments": entries
        }
    })
}

/// Build `upgrade.upgrade_confirm` payload matching `BambuStudio.dll` (`0x35a9c50`).
///
/// `_module` and `_version` are kept for signature compatibility; `BambuStudio.dll` emits only
/// `command`, `sequence_id`, and `src_id: 1` (no empty `url`). Use [`upgrade_start`] to initiate
/// downloading a specific firmware package.
pub fn upgrade_confirm(seq: u64, _module: &str, _version: &str) -> Value {
    json!({
        "upgrade": {
            "sequence_id": seq.to_string(),
            "command": "upgrade_confirm",
            "src_id": 1
        }
    })
}

/// Build `upgrade.consistency_confirm` payload matching `BambuStudio.dll` (`0x35a9ef0`).
pub fn consistency_confirm(seq: u64) -> Value {
    json!({
        "upgrade": {
            "sequence_id": seq.to_string(),
            "command": "consistency_confirm",
            "src_id": 1
        }
    })
}

/// Build `upgrade.start` payload matching `BambuStudio.dll` (`0x35aa190`).
pub fn upgrade_start(seq: u64, url: &str, module: &str, version: &str, src_id: i32) -> Value {
    json!({
        "upgrade": {
            "sequence_id": seq.to_string(),
            "command": "start",
            "url": url,
            "module": module,
            "version": version,
            "src_id": src_id
        }
    })
}

/// Build dual-extruder `print.project_file` command (`ams_mapping2`) for H2D / H2D Pro / X2D.
pub fn project_file_dual(
    seq: u64,
    filename: &str,
    options: &PrintOptions,
    ams_mapping2: &[(u8, u8)],
    md5: &str,
) -> Value {
    project_file_dual_with_params(seq, filename, options, ams_mapping2, md5, 1, "auto")
}

/// Build dual-extruder `print.project_file` with explicit `plate_idx` (1-based) and `bed_type`.
pub fn project_file_dual_with_params(
    seq: u64,
    filename: &str,
    options: &PrintOptions,
    ams_mapping2: &[(u8, u8)],
    md5: &str,
    plate_idx: u32,
    bed_type: &str,
) -> Value {
    let mut payload = project_file_with_params(seq, filename, options, md5, plate_idx, bed_type);
    let mapping2: Vec<Value> = ams_mapping2
        .iter()
        .map(|(ams_id, slot_id)| json!({ "ams_id": ams_id, "slot_id": slot_id }))
        .collect();
    if let Some(obj) = payload.get_mut("print").and_then(Value::as_object_mut) {
        obj.insert("ams_mapping2".into(), Value::Array(mapping2));
    }
    payload
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn extended_app_commands_serialize_correctly() {
        let po = print_option(
            10,
            &PrinterOptions {
                auto_recovery_step_loss: Some(true),
                sound_enable: Some(false),
                filament_tangle_detect: Some(true),
                ..Default::default()
            },
        );
        assert_eq!(po["print"]["command"], "print_option");
        assert_eq!(po["print"]["auto_recovery"], true);
        assert_eq!(po["print"]["sound_enable"], false);

        let ec = extrusion_cali_set(
            11,
            &ExtrusionCalibrationProfile {
                k_value: 0.025,
                n_coef: 1.4,
                filament_id: "GFA00".into(),
                nozzle_diameter: 0.4,
                tray_id: Some(0),
            },
        );
        assert_eq!(ec["print"]["command"], "extrusion_cali_set");
        assert_eq!(ec["print"]["filament_id"], "GFA00");

        let uc = upgrade_confirm(12, "ota", "01.07.01.00");
        assert_eq!(uc["upgrade"]["command"], "upgrade_confirm");
        assert_eq!(uc["upgrade"]["src_id"], 1);
        assert!(uc["upgrade"].get("url").is_none());

        let cc = consistency_confirm(15);
        assert_eq!(cc["upgrade"]["command"], "consistency_confirm");
        assert_eq!(cc["upgrade"]["src_id"], 1);

        let us = upgrade_start(16, "https://cdn.example/fw.bin", "ota", "01.07.01.00", 1);
        assert_eq!(us["upgrade"]["command"], "start");
        assert_eq!(us["upgrade"]["url"], "https://cdn.example/fw.bin");
        assert_eq!(us["upgrade"]["module"], "ota");
        assert_eq!(us["upgrade"]["version"], "01.07.01.00");
        assert_eq!(us["upgrade"]["src_id"], 1);

        let xc = xcam_control_with_sensitivity(13, "pileup_detector", true, "medium");
        assert_eq!(xc["xcam"]["control"], true);
        assert_eq!(xc["xcam"]["enable"], true);
        assert_eq!(xc["xcam"]["print_halt"], true);
        assert_eq!(xc["xcam"]["halt_print_sensitivity"], "medium");

        let dual = project_file_dual(
            14,
            "dual.gcode.3mf",
            &PrintOptions::default(),
            &[(0, 0), (1, 2)],
            "abcd",
        );
        assert_eq!(dual["print"]["ams_mapping2"][1]["ams_id"], 1);
        assert_eq!(dual["print"]["ams_mapping2"][1]["slot_id"], 2);
    }

    #[test]
    fn command_payloads_match_open_bambu_spec() {
        let p = pushall(1);
        assert_eq!(p["pushing"]["command"], "pushall");
        assert_eq!(p["pushing"]["version"], 1);

        let l = ledctrl(2, "chamber_light", "on");
        assert_eq!(l["system"]["command"], "ledctrl");
        assert_eq!(l["system"]["led_node"], "chamber_light");
        assert_eq!(l["system"]["led_mode"], "on");
        assert_eq!(l["system"]["led_on_time"], 500);
        assert_eq!(l["system"]["led_off_time"], 500);
        assert_eq!(l["system"]["loop_times"], 1);
        assert_eq!(l["system"]["interval_time"], 1000);

        let s = print_speed(3, 9);
        assert_eq!(s["print"]["param"], "4");

        let pf = project_file(
            4,
            "benchy.gcode.3mf",
            &PrintOptions {
                use_material_system: true,
                material_mapping: vec![0, 2],
                ..Default::default()
            },
            "deadbeef",
        );
        assert_eq!(pf["print"]["command"], "project_file");
        assert_eq!(pf["print"]["url"], "ftp:///benchy.gcode.3mf");
        assert_eq!(pf["print"]["file"], "benchy.gcode.3mf");
        assert_eq!(pf["print"]["subtask_name"], "benchy");
        assert_eq!(pf["print"]["md5"], "DEADBEEF");
        assert_eq!(pf["print"]["ams_mapping"], json!([0, 2]));

        let pf_sd = project_file(
            6,
            "file:///sdcard/test.gcode.3mf",
            &PrintOptions {
                use_material_system: false,
                material_mapping: vec![0],
                ..Default::default()
            },
            "a1b2c3d4",
        );
        assert_eq!(pf_sd["print"]["url"], "file:///sdcard/test.gcode.3mf");
        assert_eq!(pf_sd["print"]["file"], "test.gcode.3mf");
        assert_eq!(pf_sd["print"]["subtask_name"], "test");
        assert_eq!(pf_sd["print"]["md5"], "A1B2C3D4");
        assert_eq!(pf_sd["print"]["use_ams"], false);
        assert_eq!(pf_sd["print"]["ams_mapping"], json!([]));

        let pf_bare_gcode = project_file(
            7,
            "file:///sdcard/test.gcode",
            &PrintOptions {
                use_material_system: true,
                material_mapping: Vec::new(),
                ..Default::default()
            },
            "deadbeef",
        );
        assert_eq!(pf_bare_gcode["print"]["param"], "test.gcode");
        assert_eq!(pf_bare_gcode["print"]["ams_mapping"], json!([]));

        let dry = ams_filament_drying(5, 0, "start", 55, 12, true);
        assert_eq!(dry["print"]["command"], "ams_filament_drying");
        assert_eq!(dry["print"]["ams_id"], 0);
        assert_eq!(dry["print"]["mode"], 1);
        assert_eq!(dry["print"]["duration"], 12);
        assert_eq!(dry["print"]["rotate_tray"], true);
        assert!(dry["print"].get("action").is_none());
        assert!(dry["print"].get("hours").is_none());
    }
}
