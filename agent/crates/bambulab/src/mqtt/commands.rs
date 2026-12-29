use printer_core::{ExtrusionCalibrationProfile, PrintOptions, PrinterOptions};
use serde_json::{json, Value};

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

/// Build `print.project_file` command payload to start printing an uploaded `.3mf`/`.gcode`.
pub fn project_file(seq: u64, filename: &str, options: &PrintOptions, md5: &str) -> Value {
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
    let ams_mapping = if !options.use_material_system {
        Vec::new()
    } else if options.material_mapping.is_empty() {
        vec![0]
    } else {
        options.material_mapping.clone()
    };
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "project_file",
            "param": "Metadata/plate_1.gcode",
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
            "bed_type": "auto"
        }
    })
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
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "gcode_line",
            "param": gcode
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

/// Build `system.ledctrl` command payload.
pub fn ledctrl(seq: u64, node: &str, mode: &str) -> Value {
    json!({
        "system": {
            "sequence_id": seq.to_string(),
            "command": "ledctrl",
            "led_node": node,
            "led_mode": mode,
            "led_on_time": 500,
            "led_off_time": 500,
            "loop_times": 0,
            "interval_time": 0
        }
    })
}

/// Build `system.set_accessories` command payload for nozzle changes.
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

/// Build `print.ams_change_filament` command payload.
pub fn ams_change_filament(seq: u64, target_tray: u8, curr_temp: u16, tar_temp: u16) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_change_filament",
            "target": target_tray,
            "curr_temp": curr_temp,
            "tar_temp": tar_temp
        }
    })
}

/// Build `print.ams_filament_setting` command payload (for third-party spools).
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
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_filament_setting",
            "ams_id": ams_id,
            "tray_id": tray_id,
            "tray_info_idx": tray_info_idx,
            "tray_type": tray_type,
            "tray_color": tray_color_rrggbbaa,
            "nozzle_temp_min": nozzle_temp_min,
            "nozzle_temp_max": nozzle_temp_max
        }
    })
}

/// Build `print.ams_control` command (`"pause"`, `"resume"`, or `"reset"`).
pub fn ams_control(seq: u64, param: &str) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_control",
            "param": param
        }
    })
}

/// Build `print.ams_user_setting` command payload.
pub fn ams_user_setting(
    seq: u64,
    ams_id: u8,
    startup_read_option: bool,
    tray_read_option: bool,
) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_user_setting",
            "ams_id": ams_id,
            "startup_read_option": startup_read_option,
            "tray_read_option": tray_read_option
        }
    })
}

/// Build `print.unload_filament` command payload.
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

/// Build `print.ams_filament_drying` command payload (AMS 2 Pro / AMS HT).
pub fn ams_filament_drying(
    seq: u64,
    ams_id: u8,
    action: &str,
    temp_c: u16,
    hours: u16,
    rotate_tray: bool,
) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "ams_filament_drying",
            "ams_id": ams_id,
            "action": action,
            "temp": temp_c,
            "hours": hours,
            "rotate_tray": rotate_tray
        }
    })
}

/// Build `xcam.xcam_control_set` command payload.
pub fn xcam_control_set(seq: u64, module_name: &str, enable: bool) -> Value {
    json!({
        "xcam": {
            "sequence_id": seq.to_string(),
            "command": "xcam_control_set",
            "module_name": module_name,
            "control": if enable { "enable" } else { "disable" }
        }
    })
}

/// Build `xcam.xcam_control_set` with halt-print sensitivity (`"low"` / `"medium"` / `"high"`).
pub fn xcam_control_with_sensitivity(
    seq: u64,
    module_name: &str,
    enable: bool,
    sensitivity: &str,
) -> Value {
    json!({
        "xcam": {
            "sequence_id": seq.to_string(),
            "command": "xcam_control_set",
            "module_name": module_name,
            "control": if enable { "enable" } else { "disable" },
            "halt_print_sensitivity": sensitivity
        }
    })
}

/// Build `print.print_option` payload configuring runtime printer behaviors.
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

/// Build `print.extrusion_cali_get` command payload.
pub fn extrusion_cali_get(seq: u64, nozzle_diameter: f32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_get",
            "nozzle_diameter": format!("{nozzle_diameter:.1}")
        }
    })
}

/// Build `print.extrusion_cali_sel` command payload.
pub fn extrusion_cali_sel(seq: u64, tray_id: u8, cali_idx: i32) -> Value {
    json!({
        "print": {
            "sequence_id": seq.to_string(),
            "command": "extrusion_cali_sel",
            "tray_id": tray_id,
            "cali_idx": cali_idx
        }
    })
}

/// Build `print.extrusion_cali_set` command payload.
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

/// Build `upgrade.upgrade_confirm` payload to authorize downloading/installing OTA firmware.
pub fn upgrade_confirm(seq: u64, module: &str, version: &str) -> Value {
    json!({
        "upgrade": {
            "sequence_id": seq.to_string(),
            "command": "upgrade_confirm",
            "src_id": 2,
            "url": "",
            "module": module,
            "version": version
        }
    })
}

/// Build `upgrade.consistency_confirm` payload.
pub fn consistency_confirm(seq: u64) -> Value {
    json!({
        "upgrade": {
            "sequence_id": seq.to_string(),
            "command": "consistency_confirm",
            "src_id": 2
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
    let mut payload = project_file(seq, filename, options, md5);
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
        assert_eq!(uc["upgrade"]["version"], "01.07.01.00");

        let xc = xcam_control_with_sensitivity(13, "pileup_detector", true, "medium");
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

        let dry = ams_filament_drying(5, 0, "start", 55, 12, true);
        assert_eq!(dry["print"]["command"], "ams_filament_drying");
        assert_eq!(dry["print"]["rotate_tray"], true);
    }
}
