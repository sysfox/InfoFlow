use std::collections::BTreeSet;
use std::io::{Cursor, Write};
use std::net::{IpAddr, Ipv4Addr};
use std::sync::Arc;

use bambulab::cloud::{
    BambuCloudClient, BambuRegion, DEFAULT_CLIENT_NAME, DEFAULT_CLIENT_TYPE,
    DEFAULT_CLIENT_VERSION, DEFAULT_DEVICE_ID, DEFAULT_LANGUAGE, DEFAULT_OS_TYPE,
    DEFAULT_OS_VERSION, DEFAULT_USER_AGENT,
};
use bambulab::discovery::{build_msearch_packet_for_port, SSDP_PORT_PRIMARY, SSDP_PORT_SECONDARY};
use bambulab::mqtt::commands::{
    self, AmsChangeFilamentParams, AmsDryingParams, AmsFilamentSettingParams, AmsUserSettingParams,
    ExtrusionCaliGetParams, ExtrusionCaliSelParams, ExtrusionCaliSetFilament,
    ExtrusionCaliSetLegacyParams,
};
use bambulab::tls::install_ring_provider;
use bambulab::{
    command_qos, extract_plate_md5, extract_plate_thumbnail, format_bed_gcode,
    format_chamber_gcode, format_fan_gcode, format_home_gcode, format_jog_gcode,
    format_nozzle_gcode, inspect_3mf, md5_hex, resolve_upload_md5, BambuModel, BambuMqttClient,
    BambuMqttConfig, DEFAULT_JOG_FEEDRATE_E, DEFAULT_JOG_FEEDRATE_XYZ, INITIAL_SEQUENCE_ID,
};
use printer_core::{Axis, PrintOptions, PrinterOptions};
use rcgen::generate_simple_self_signed;
use rumqttc::QoS;
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer};
use serde_json::{json, Value};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio_rustls::TlsAcceptor;
use zip::write::SimpleFileOptions;
use zip::ZipWriter;

fn keys_of(val: &Value) -> BTreeSet<String> {
    val.as_object()
        .expect("expected JSON object")
        .keys()
        .cloned()
        .collect()
}

fn expected_keys(keys: &[&str]) -> BTreeSet<String> {
    keys.iter().map(|s| (*s).to_string()).collect()
}

fn build_test_3mf(include_md5: bool) -> Vec<u8> {
    let mut cursor = Cursor::new(Vec::new());
    {
        let mut zw = ZipWriter::new(&mut cursor);
        let opts = SimpleFileOptions::default();
        zw.start_file("Metadata/plate_1.gcode", opts).unwrap();
        zw.write_all(b"; plate 1 gcode\nG28 \n").unwrap();
        if include_md5 {
            zw.start_file("Metadata/plate_1.gcode.md5", opts).unwrap();
            zw.write_all(b"abcdef0123456789abcdef0123456789\r\n")
                .unwrap();
        }
        zw.start_file("Metadata/plate_2.gcode", opts).unwrap();
        zw.write_all(b"; plate 2 gcode\n").unwrap();
        if include_md5 {
            zw.start_file("Metadata/plate_2.gcode.md5", opts).unwrap();
            zw.write_all(b"11223344556677889900aabbccddeeff").unwrap();
        }
        zw.start_file("Metadata/plate_1.png", opts).unwrap();
        zw.write_all(b"\x89PNG\r\n\x1a\nplate1").unwrap();
        zw.start_file("Metadata/plate_2.png", opts).unwrap();
        zw.write_all(b"\x89PNG\r\n\x1a\nplate2").unwrap();
        zw.start_file("Metadata/plate_1.json", opts).unwrap();
        zw.write_all(br#"{"bbox_objects":[{"id":1,"name":"PartA"}]}"#)
            .unwrap();
        zw.start_file("Metadata/plate_2.json", opts).unwrap();
        zw.write_all(br#"{"bbox_objects":[{"id":2,"name":"PartB"}]}"#)
            .unwrap();
        zw.finish().unwrap();
    }
    cursor.into_inner()
}

#[test]
fn sequence_id_starts_at_20000_matching_bambustudio() {
    assert_eq!(INITIAL_SEQUENCE_ID, 20000);
    let client = BambuMqttClient::new(BambuMqttConfig::lan(
        IpAddr::V4(Ipv4Addr::new(127, 0, 0, 1)),
        "01S00A000000000",
        "12345678",
    ));
    assert_eq!(client.next_seq(), 20000);
    assert_eq!(client.next_seq(), 20001);
}

#[test]
fn pause_resume_stop_print_speed_and_gcode_line_exact_schema() {
    let pause = commands::pause(20000);
    assert_eq!(
        pause,
        json!({"print":{"command":"pause","param":"","sequence_id":"20000"}})
    );
    assert_eq!(keys_of(&pause["print"]), expected_keys(&["command", "param", "sequence_id"]));

    let resume = commands::resume(20001);
    assert_eq!(
        resume,
        json!({"print":{"command":"resume","param":"","sequence_id":"20001"}})
    );
    assert_eq!(keys_of(&resume["print"]), expected_keys(&["command", "param", "sequence_id"]));

    let stop = commands::stop(20002);
    assert_eq!(
        stop,
        json!({"print":{"command":"stop","param":"","sequence_id":"20002"}})
    );
    assert_eq!(keys_of(&stop["print"]), expected_keys(&["command", "param", "sequence_id"]));

    let speed = commands::print_speed(20003, 3);
    assert_eq!(
        speed,
        json!({"print":{"command":"print_speed","sequence_id":"20003","param":"3"}})
    );
    assert!(speed["print"]["param"].is_string());
    assert!(speed["print"]["sequence_id"].is_string());
    assert_eq!(commands::print_speed(20003, 0)["print"]["param"], "1");
    assert_eq!(commands::print_speed(20003, 9)["print"]["param"], "4");

    let gline = commands::gcode_line(20004, "M104 S210\n");
    assert_eq!(
        gline,
        json!({"print":{"command":"gcode_line","param":"M104 S210\n","sequence_id":"20004","user_id":""}})
    );
    assert_eq!(
        keys_of(&gline["print"]),
        expected_keys(&["command", "param", "sequence_id", "user_id"])
    );

    let gline_user = commands::gcode_line_with_user(20005, "M140 S60\n", "1234567");
    assert_eq!(gline_user["print"]["user_id"], "1234567");
}

#[test]
fn gcode_templates_match_bambustudio_exact_bytes() {
    assert_eq!(format_nozzle_gcode(false, 0, 220.4), "M104 S220\n");
    assert_eq!(format_nozzle_gcode(true, 1, 215.6), "M104 T1 S216\n");
    assert_eq!(format_bed_gcode(60.0), "M140 S60\n");
    assert_eq!(format_chamber_gcode(55.0), "M141 S55\n");
    assert_eq!(format_fan_gcode(1, 50), "M106 P1 S127 \n");
    assert_eq!(format_fan_gcode(2, 100), "M106 P2 S255 \n");
    assert_eq!(format_fan_gcode(3, 0), "M106 P3 S0 \n");
    assert_eq!(format_home_gcode(&[]), "G28 \n");
    assert_eq!(format_home_gcode(&[Axis::E]), "G28 \n");
    assert_eq!(format_home_gcode(&[Axis::X]), "G28 X\n");
    assert_eq!(format_home_gcode(&[Axis::X, Axis::Y]), "G28 X Y\n");
    assert_eq!(
        format_jog_gcode(Axis::X, 10.0, DEFAULT_JOG_FEEDRATE_XYZ),
        "M211 S \nM211 X1 Y1 Z1\nM1002 push_ref_mode\nG91 \nG1 X10.0 F3000\nM1002 pop_ref_mode\nM211 R\n"
    );
    assert_eq!(
        format_jog_gcode(Axis::E, 5.25, DEFAULT_JOG_FEEDRATE_E),
        "M83 \nG0 E5.2 F900\n"
    );
}

#[test]
fn ams_schemas_match_bambustudio_exact_keys_and_types() {
    let drying = commands::ams_filament_drying_with_params(
        20010,
        &AmsDryingParams {
            ams_id: 2,
            mode: 1,
            filament: "PLA".into(),
            temp: 55,
            duration: 8,
            humidity: 20,
            rotate_tray: true,
            cooling_temp: 45,
            close_power_conflict: false,
        },
    );
    assert_eq!(
        keys_of(&drying["print"]),
        expected_keys(&[
            "command",
            "sequence_id",
            "ams_id",
            "mode",
            "filament",
            "temp",
            "duration",
            "humidity",
            "rotate_tray",
            "cooling_temp",
            "close_power_conflict",
        ])
    );
    assert!(drying["print"].get("action").is_none());
    assert!(drying["print"].get("hours").is_none());
    assert_eq!(drying["print"]["ams_id"], 2);
    assert_eq!(drying["print"]["mode"], 1);
    assert_eq!(drying["print"]["filament"], "PLA");
    assert_eq!(drying["print"]["temp"], 55);
    assert_eq!(drying["print"]["duration"], 8);
    assert_eq!(drying["print"]["humidity"], 20);
    assert_eq!(drying["print"]["rotate_tray"], true);
    assert_eq!(drying["print"]["cooling_temp"], 45);
    assert_eq!(drying["print"]["close_power_conflict"], false);

    let stop_dry = commands::ams_filament_drying(20011, 3, "stop", 0, 0, false);
    assert_eq!(stop_dry["print"]["ams_id"], 3);
    assert_eq!(stop_dry["print"]["mode"], 0);
    assert!(stop_dry["print"].get("action").is_none());
    assert!(stop_dry["print"].get("hours").is_none());

    let fset = commands::ams_filament_setting_with_params(
        20012,
        &AmsFilamentSettingParams {
            ams_id: 0,
            slot_id: 2,
            tray_id: 2,
            tray_info_idx: "GFA00".into(),
            setting_id: "GFSA00".into(),
            tray_color: "FF0000FF".into(),
            nozzle_temp_min: 190,
            nozzle_temp_max: 240,
            tray_type: "PLA".into(),
            cols: vec!["FF0000FF".into()],
            ctype: 0,
        },
    );
    assert_eq!(
        keys_of(&fset["print"]),
        expected_keys(&[
            "command",
            "sequence_id",
            "ams_id",
            "slot_id",
            "tray_id",
            "tray_info_idx",
            "setting_id",
            "tray_color",
            "nozzle_temp_min",
            "nozzle_temp_max",
            "tray_type",
            "cols",
            "ctype",
        ])
    );
    assert_eq!(fset["print"]["cols"], json!(["FF0000FF"]));
    assert_eq!(fset["print"]["setting_id"], "GFSA00");
    assert_eq!(fset["print"]["ctype"], 0);

    let uset = commands::ams_user_setting_with_params(
        20013,
        &AmsUserSettingParams {
            calibrate_remain_flag: true,
            filament_tab_auto_read_rfid: true,
            ..Default::default()
        },
    );
    assert_eq!(
        keys_of(&uset["print"]),
        expected_keys(&[
            "command",
            "sequence_id",
            "ams_id",
            "startup_read_option",
            "tray_read_option",
            "calibrate_remain_flag",
            "filament_tab_auto_read_rfid",
        ])
    );
    assert_eq!(uset["print"]["ams_id"], -1);
    assert_eq!(uset["print"]["calibrate_remain_flag"], true);
    assert_eq!(uset["print"]["filament_tab_auto_read_rfid"], true);

    let change = commands::ams_change_filament_with_params(
        20014,
        &AmsChangeFilamentParams {
            temper_check: true,
            curr_temp: 220,
            tar_temp: 240,
            ams_id: 1,
            target: 6,
            slot_id: 2,
            extruder_id: 0,
        },
    );
    assert_eq!(
        keys_of(&change["print"]),
        expected_keys(&[
            "command",
            "sequence_id",
            "temper_check",
            "curr_temp",
            "tar_temp",
            "ams_id",
            "target",
            "slot_id",
            "extruder_id",
        ])
    );
    assert_eq!(change["print"]["temper_check"], true);
    assert_eq!(change["print"]["slot_id"], 2);
    assert_eq!(change["print"]["extruder_id"], 0);

    let change_compat = commands::ams_change_filament(20015, 6, 200, 220);
    assert_eq!(change_compat["print"]["ams_id"], 1);
    assert_eq!(change_compat["print"]["slot_id"], 2);
    assert_eq!(change_compat["print"]["target"], 6);
    assert_eq!(change_compat["print"]["temper_check"], true);

    let change_ext = commands::ams_change_filament(20016, 254, 200, 220);
    assert_eq!(change_ext["print"]["ams_id"], 255);
    assert_eq!(change_ext["print"]["slot_id"], 255);

    let ctrl = commands::ams_control(20017, "resume");
    assert_eq!(
        keys_of(&ctrl["print"]),
        expected_keys(&["command", "sequence_id", "param", "mc_remind_disable"])
    );
    assert_eq!(ctrl["print"]["mc_remind_disable"], false);
}

#[test]
fn ledctrl_xcam_and_upgrade_schemas_match_bambustudio() {
    let led = commands::ledctrl(20020, "chamber_light", "on");
    assert_eq!(
        keys_of(&led["system"]),
        expected_keys(&[
            "command",
            "led_node",
            "sequence_id",
            "led_mode",
            "led_on_time",
            "led_off_time",
            "loop_times",
            "interval_time",
        ])
    );
    assert_eq!(led["system"]["led_on_time"], 500);
    assert_eq!(led["system"]["led_off_time"], 500);
    assert_eq!(led["system"]["loop_times"], 1);
    assert_eq!(led["system"]["interval_time"], 1000);

    let xcam = commands::xcam_control_set(20021, "spaghetti_detector", true);
    assert_eq!(
        keys_of(&xcam["xcam"]),
        expected_keys(&["command", "sequence_id", "module_name", "control", "enable", "print_halt"])
    );
    assert_eq!(xcam["xcam"]["control"], true);
    assert_eq!(xcam["xcam"]["enable"], true);
    assert_eq!(xcam["xcam"]["print_halt"], true);

    let xcam_sens = commands::xcam_control_with_sensitivity(20022, "spaghetti_detector", false, "high");
    assert_eq!(xcam_sens["xcam"]["control"], false);
    assert_eq!(xcam_sens["xcam"]["enable"], false);
    assert_eq!(xcam_sens["xcam"]["print_halt"], true);
    assert_eq!(xcam_sens["xcam"]["halt_print_sensitivity"], "high");

    let uc = commands::upgrade_confirm(20023, "ota", "01.08.00.00");
    assert_eq!(
        uc,
        json!({"upgrade":{"command":"upgrade_confirm","sequence_id":"20023","src_id":1}})
    );
    assert_eq!(
        keys_of(&uc["upgrade"]),
        expected_keys(&["command", "sequence_id", "src_id"])
    );

    let cc = commands::consistency_confirm(20024);
    assert_eq!(
        cc,
        json!({"upgrade":{"command":"consistency_confirm","sequence_id":"20024","src_id":1}})
    );

    let us = commands::upgrade_start(20025, "https://example.com/ota.bin", "ota", "01.08.00.00", 1);
    assert_eq!(
        keys_of(&us["upgrade"]),
        expected_keys(&["command", "sequence_id", "url", "module", "version", "src_id"])
    );
}

#[test]
fn threemf_plate_md5_thumbnail_and_project_file_propagation() {
    let data = build_test_3mf(true);
    let raw_zip_md5 = md5_hex(&data).to_ascii_uppercase();
    let meta = inspect_3mf(&data).unwrap();

    assert_eq!(meta.plate_indices(), vec![1, 2]);
    assert_eq!(meta.plate_md5(1), Some("ABCDEF0123456789ABCDEF0123456789"));
    assert_eq!(meta.plate_md5(2), Some("11223344556677889900AABBCCDDEEFF"));
    assert_eq!(meta.effective_md5(2), "11223344556677889900AABBCCDDEEFF");
    assert_ne!(resolve_upload_md5("job.gcode.3mf", &data, 1), raw_zip_md5);
    assert_eq!(
        resolve_upload_md5("job.gcode.3mf", &data, 1),
        "ABCDEF0123456789ABCDEF0123456789"
    );
    assert_eq!(
        resolve_upload_md5("job.gcode.3mf", &data, 2),
        "11223344556677889900AABBCCDDEEFF"
    );
    assert_eq!(
        extract_plate_thumbnail(&data, 2).unwrap().as_deref(),
        Some(b"\x89PNG\r\n\x1a\nplate2".as_slice())
    );
    assert_eq!(
        extract_plate_md5(&data, 2).unwrap().as_deref(),
        Some("11223344556677889900AABBCCDDEEFF")
    );

    let data_no_md5 = build_test_3mf(false);
    let fallback_zip_md5 = md5_hex(&data_no_md5).to_ascii_uppercase();
    assert_eq!(
        resolve_upload_md5("job.gcode.3mf", &data_no_md5, 1),
        fallback_zip_md5
    );

    let pf = commands::project_file_for_model(
        20030,
        BambuModel::X1C,
        "benchy.gcode.3mf",
        &PrintOptions::default(),
        &resolve_upload_md5("benchy.gcode.3mf", &data, 2),
        2,
        "textured_plate",
    );
    assert_eq!(pf["print"]["url"], "file:///sdcard/benchy.gcode.3mf");
    assert_eq!(pf["print"]["param"], "Metadata/plate_2.gcode");
    assert_eq!(pf["print"]["bed_type"], "textured_plate");
    assert_eq!(pf["print"]["md5"], "11223344556677889900AABBCCDDEEFF");
}

#[test]
fn ssdp_msearch_host_header_matches_target_port() {
    let p1990 = String::from_utf8(build_msearch_packet_for_port(SSDP_PORT_SECONDARY)).unwrap();
    assert!(p1990.contains("HOST: 239.255.255.250:1990\r\n"));
    let p2021 = String::from_utf8(build_msearch_packet_for_port(SSDP_PORT_PRIMARY)).unwrap();
    assert!(p2021.contains("HOST: 239.255.255.250:2021\r\n"));
}

#[tokio::test]
async fn cloud_http_requests_include_bambu_identity_headers() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = [0u8; 4096];
        let n = sock.read(&mut buf).await.unwrap();
        let req = String::from_utf8_lossy(&buf[..n]).to_ascii_lowercase();
        assert!(
            req.contains(&format!("x-bbl-client-type: {DEFAULT_CLIENT_TYPE}\r\n")),
            "missing X-BBL-Client-Type in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "x-bbl-client-name: {}\r\n",
                DEFAULT_CLIENT_NAME.to_ascii_lowercase()
            )),
            "missing X-BBL-Client-Name in:\n{req}"
        );
        assert!(
            req.contains(&format!("x-bbl-client-version: {DEFAULT_CLIENT_VERSION}\r\n")),
            "missing X-BBL-Client-Version in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "x-bbl-os-type: {}\r\n",
                DEFAULT_OS_TYPE.to_ascii_lowercase()
            )),
            "missing X-BBL-OS-Type in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "x-bbl-os-version: {}\r\n",
                DEFAULT_OS_VERSION.to_ascii_lowercase()
            )),
            "missing X-BBL-OS-Version in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "x-bbl-device-id: {}\r\n",
                DEFAULT_DEVICE_ID.to_ascii_lowercase()
            )),
            "missing X-BBL-Device-ID in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "x-bbl-language: {}\r\n",
                DEFAULT_LANGUAGE.to_ascii_lowercase()
            )),
            "missing X-BBL-Language in:\n{req}"
        );
        assert!(
            req.contains(&format!(
                "user-agent: {}\r\n",
                DEFAULT_USER_AGENT.to_ascii_lowercase()
            )),
            "missing User-Agent in:\n{req}"
        );
        let body = r#"{"devices":[]}"#;
        let resp = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        );
        sock.write_all(resp.as_bytes()).await.unwrap();
    });

    let cloud = BambuCloudClient::new(BambuRegion::Global)
        .with_base_url(format!("http://127.0.0.1:{port}"))
        .with_token("jwt-test");
    let devices = cloud.get_bound_devices().await.unwrap();
    assert!(devices.is_empty());
    server.await.unwrap();
}

#[test]
fn mqtt_qos_table_matches_bambustudio_exact_r8d() {
    // 13 proven qos=1 commands (plus command_dont_remind_next_time)
    for payload in [
        commands::get_version(20000),
        commands::pause(20001),
        commands::resume(20002),
        commands::stop(20003),
        commands::skip_objects(20004, &[1, 2]),
        commands::set_nozzle_temp_cmd(20005, 0, 220),
        commands::set_ctt_cmd(20006, 55),
        json!({"print":{"command":"select_extruder","sequence_id":"20007","extruder_index":0}}),
        json!({"print":{"command":"buzzer_ctrl","sequence_id":"20008","mode":1}}),
        json!({"print":{"command":"refresh_nozzle","sequence_id":"20009"}}),
        json!({"print":{"command":"close_air_filt","sequence_id":"20010"}}),
        json!({"print":{"command":"ignore","sequence_id":"20011"}}),
        json!({"print":{"command":"idle_ignore","sequence_id":"20012"}}),
        json!({"print":{"command":"command_dont_remind_next_time","sequence_id":"20013"}}),
    ] {
        assert_eq!(
            command_qos(&payload),
            QoS::AtLeastOnce,
            "expected QoS 1 for {payload}"
        );
    }

    // Commands that must use qos=0
    for payload in [
        commands::pushall(20020),
        commands::gcode_line(20021, "M104 S220\n"),
        commands::print_speed(20022, 2),
        commands::ledctrl(20023, "chamber_light", "on"),
        commands::set_bed_temp_cmd(20024, 60),
        commands::set_fan_cmd(20025, 1, 100),
        commands::ams_control(20026, "resume"),
        commands::ams_change_filament(20027, 0, 220, 220),
        commands::xcam_control_set(20028, "spaghetti_detector", true),
        commands::upgrade_confirm(20029, "ota", "01.08.00.00"),
    ] {
        assert_eq!(
            command_qos(&payload),
            QoS::AtMostOnce,
            "expected QoS 0 for {payload}"
        );
    }
}

#[test]
fn structured_temp_and_fan_commands_match_bambustudio() {
    let nt = commands::set_nozzle_temp_cmd(20040, 1, 235);
    assert_eq!(
        nt,
        json!({"print":{"sequence_id":"20040","command":"set_nozzle_temp","extruder_index":1,"target_temp":235}})
    );
    assert_eq!(
        keys_of(&nt["print"]),
        expected_keys(&["sequence_id", "command", "extruder_index", "target_temp"])
    );

    let bt = commands::set_bed_temp_cmd(20041, 65);
    assert_eq!(
        bt,
        json!({"print":{"command":"set_bed_temp","temp":65,"sequence_id":"20041"}})
    );
    assert_eq!(
        keys_of(&bt["print"]),
        expected_keys(&["command", "temp", "sequence_id"])
    );

    let ctt = commands::set_ctt_cmd(20042, 50);
    assert_eq!(
        ctt,
        json!({"print":{"sequence_id":"20042","command":"set_ctt","ctt_val":50}})
    );
    assert_eq!(
        keys_of(&ctt["print"]),
        expected_keys(&["sequence_id", "command", "ctt_val"])
    );

    let fan = commands::set_fan_cmd(20043, 1, 80);
    assert_eq!(
        fan,
        json!({"print":{"command":"set_fan","sequence_id":"20043","fan_index":1,"speed":80}})
    );
    assert_eq!(
        keys_of(&fan["print"]),
        expected_keys(&["command", "sequence_id", "fan_index", "speed"])
    );
}

#[test]
fn print_option_split_emits_one_message_per_key() {
    let mut seq = 20050u64;
    let msgs = commands::print_option_messages(
        || {
            let s = seq;
            seq += 1;
            s
        },
        &PrinterOptions {
            auto_recovery_step_loss: Some(true),
            auto_switch_filament: Some(false),
            sound_enable: Some(true),
            filament_tangle_detect: Some(false),
            air_purification: Some(true),
            ..Default::default()
        },
    );
    assert_eq!(msgs.len(), 5);
    assert_eq!(
        msgs[0],
        json!({"print":{"sequence_id":"20050","command":"print_option","option":0,"auto_recovery":true}})
    );
    assert_eq!(
        msgs[1],
        json!({"print":{"sequence_id":"20051","command":"print_option","auto_switch_filament":false}})
    );
    assert_eq!(
        msgs[2],
        json!({"print":{"sequence_id":"20052","command":"print_option","sound_enable":true}})
    );
    assert_eq!(
        msgs[3],
        json!({"print":{"sequence_id":"20053","command":"print_option","filament_tangle_detect":false}})
    );
    assert_eq!(
        msgs[4],
        json!({"print":{"sequence_id":"20054","command":"print_option","air_purification":1}})
    );

    assert_eq!(
        commands::print_option_air_print_detect(20055, true),
        json!({"print":{"sequence_id":"20055","command":"print_option","air_print_detect":true}})
    );
    assert_eq!(
        commands::print_option_air_printing_detection(20056, false),
        json!({"print":{"sequence_id":"20056","command":"print_option","air_printing_detection":false}})
    );
    assert_eq!(
        commands::print_option_nozzle_blob_detect(20057, true),
        json!({"print":{"sequence_id":"20057","command":"print_option","nozzle_blob_detect":true}})
    );
    assert_eq!(
        commands::print_option_nozzle_blob_detect_v2(20058, 2),
        json!({"print":{"sequence_id":"20058","command":"print_option","nozzle_blob_detect_v2":2}})
    );
}

#[test]
fn extrusion_cali_and_unload_schemas_match_bambustudio() {
    let get = commands::extrusion_cali_get_with_params(
        20060,
        &ExtrusionCaliGetParams {
            filament_id: "GFA00".into(),
            extruder_id: 0,
            nozzle_id: "N01".into(),
            nozzle_diameter: 0.4,
            nozzle_pos: 1,
            nozzle_sn: "SN123".into(),
        },
    );
    assert_eq!(
        keys_of(&get["print"]),
        expected_keys(&[
            "sequence_id",
            "command",
            "filament_id",
            "extruder_id",
            "nozzle_id",
            "nozzle_diameter",
            "nozzle_pos",
            "nozzle_sn",
        ])
    );
    assert_eq!(get["print"]["nozzle_diameter"], "0.4");

    let get_res = commands::extrusion_cali_get_result(20061, 0.6);
    assert_eq!(
        get_res,
        json!({"print":{"sequence_id":"20061","command":"extrusion_cali_get_result","nozzle_diameter":"0.6"}})
    );

    let sel = commands::extrusion_cali_sel_with_params(
        20062,
        &ExtrusionCaliSelParams {
            tray_id: 2,
            ams_id: 0,
            slot_id: 2,
            cali_idx: 5,
            filament_id: "GFA00".into(),
            nozzle_pos: 0,
            nozzle_sn: "SN123".into(),
            nozzle_diameter: 0.4,
        },
    );
    assert_eq!(
        keys_of(&sel["print"]),
        expected_keys(&[
            "sequence_id",
            "command",
            "tray_id",
            "ams_id",
            "slot_id",
            "cali_idx",
            "filament_id",
            "nozzle_pos",
            "nozzle_sn",
            "nozzle_diameter",
        ])
    );

    let set_multi = commands::extrusion_cali_set_multi(
        20063,
        0.4,
        &[ExtrusionCaliSetFilament {
            tray_id: 0,
            cali_idx: 1,
            extruder_id: 0,
            nozzle_id: "N01".into(),
            nozzle_diameter: 0.4,
            ams_id: 0,
            slot_id: 0,
            filament_id: "GFA00".into(),
            setting_id: "GFSA00".into(),
            name: "Bambu PLA".into(),
            k_value: 0.025,
            n_coef: None,
            nozzle_pos: 0,
            nozzle_sn: "SN123".into(),
        }],
    );
    assert_eq!(
        keys_of(&set_multi["print"]),
        expected_keys(&["sequence_id", "command", "nozzle_diameter", "filaments"])
    );
    let f = &set_multi["print"]["filaments"][0];
    assert_eq!(f["k_value"], "0.025000");
    assert_eq!(f["n_coef"], "0.0");
    assert!(f["k_value"].is_string());
    assert!(f["n_coef"].is_string());
    assert_eq!(
        keys_of(f),
        expected_keys(&[
            "tray_id",
            "cali_idx",
            "extruder_id",
            "nozzle_id",
            "nozzle_diameter",
            "ams_id",
            "slot_id",
            "filament_id",
            "setting_id",
            "name",
            "k_value",
            "n_coef",
            "nozzle_pos",
            "nozzle_sn",
        ])
    );

    let set_legacy = commands::extrusion_cali_set_legacy(
        20064,
        &ExtrusionCaliSetLegacyParams {
            tray_id: 0,
            k_value: 0.02,
            n_coef: 1.4,
            bed_temp: 60,
            nozzle_temp: 220,
            max_volumetric_speed: 21.0,
        },
    );
    assert_eq!(
        keys_of(&set_legacy["print"]),
        expected_keys(&[
            "sequence_id",
            "command",
            "tray_id",
            "k_value",
            "n_coef",
            "bed_temp",
            "nozzle_temp",
            "max_volumetric_speed",
        ])
    );

    let unload = commands::ams_unload_filament(20065, 0, 220, 220, 0);
    assert_eq!(unload["print"]["command"], "ams_change_filament");
    assert_eq!(unload["print"]["target"], 255);
    assert_eq!(unload["print"]["slot_id"], 255);
}

async fn read_mqtt_packet<R: tokio::io::AsyncRead + Unpin>(reader: &mut R) -> Option<(u8, Vec<u8>)> {
    let mut header = [0u8; 1];
    if reader.read_exact(&mut header).await.is_err() {
        return None;
    }
    let mut rem_len = 0usize;
    let mut mult = 1usize;
    loop {
        let mut b = [0u8; 1];
        if reader.read_exact(&mut b).await.is_err() {
            return None;
        }
        rem_len += ((b[0] & 0x7F) as usize) * mult;
        if (b[0] & 0x80) == 0 {
            break;
        }
        mult *= 128;
    }
    let mut payload = vec![0u8; rem_len];
    if rem_len > 0 && reader.read_exact(&mut payload).await.is_err() {
        return None;
    }
    Some((header[0], payload))
}

fn parse_mqtt_publish(first_byte: u8, body: &[u8]) -> (u8, bool, String, Value) {
    let qos = (first_byte & 0x06) >> 1;
    let retain = (first_byte & 0x01) != 0;
    let tlen = u16::from_be_bytes([body[0], body[1]]) as usize;
    let topic = String::from_utf8_lossy(&body[2..2 + tlen]).into_owned();
    let mut idx = 2 + tlen;
    if qos > 0 {
        idx += 2; // packet identifier
    }
    let json_val: Value = serde_json::from_slice(&body[idx..]).expect("valid MQTT JSON payload");
    (qos, retain, topic, json_val)
}

#[tokio::test]
async fn mqtt_wire_captures_exact_qos_retain_and_dual_ledctrl() {
    install_ring_provider();
    let cert = generate_simple_self_signed(vec!["localhost".into()]).unwrap();
    let cert_der = CertificateDer::from(cert.cert.der().to_vec());
    let key_der = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(cert.key_pair.serialize_der()));
    #[allow(deprecated)]
    let server_cfg = rustls::ServerConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .unwrap()
    .with_no_client_auth()
    .with_single_cert(vec![cert_der], key_der)
    .unwrap();
    let acceptor = TlsAcceptor::from(Arc::new(server_cfg));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let mut tls = acceptor.accept(tcp).await.unwrap();
        let mut captured = Vec::new();
        while let Some((first, body)) = read_mqtt_packet(&mut tls).await {
            let pkt_type = first >> 4;
            match pkt_type {
                1 => {
                    // CONNECT -> CONNACK
                    tls.write_all(&[0x20, 0x02, 0x00, 0x00]).await.unwrap();
                }
                8 => {
                    // SUBSCRIBE -> SUBACK (granted QoS 0)
                    tls.write_all(&[0x90, 0x03, body[0], body[1], 0x00])
                        .await
                        .unwrap();
                }
                3 => {
                    // PUBLISH
                    let qos = (first & 0x06) >> 1;
                    let tlen = u16::from_be_bytes([body[0], body[1]]) as usize;
                    if qos == 1 {
                        let pid_hi = body[2 + tlen];
                        let pid_lo = body[2 + tlen + 1];
                        tls.write_all(&[0x40, 0x02, pid_hi, pid_lo])
                            .await
                            .unwrap();
                    }
                    captured.push(parse_mqtt_publish(first, &body));
                    if captured.len() >= 5 {
                        break;
                    }
                }
                14 => break, // DISCONNECT
                _ => {}
            }
        }
        captured
    });

    let mut cfg = BambuMqttConfig::lan(
        IpAddr::V4(Ipv4Addr::LOCALHOST),
        "039TESTSERIAL",
        "12345678",
    );
    cfg.port = port;
    let mqtt = BambuMqttClient::new(cfg);
    mqtt.connect().await.unwrap(); // emits pushall (QoS 0)
    mqtt.pause().await.unwrap(); // QoS 1
    mqtt.set_nozzle_temp_cmd(0, 220).await.unwrap(); // QoS 1
    mqtt.set_chamber_lights_pair("on").await.unwrap(); // chamber_light + chamber_light2 (QoS 0)
    tokio::time::sleep(std::time::Duration::from_millis(100)).await;
    let _ = mqtt.disconnect().await;

    let captured = server.await.unwrap();
    assert_eq!(captured.len(), 5);

    // 1. pushall -> QoS 0, retain false
    assert_eq!(captured[0].0, 0);
    assert!(!captured[0].1);
    assert_eq!(captured[0].2, "device/039TESTSERIAL/request");
    assert_eq!(captured[0].3["pushing"]["command"], "pushall");
    assert_eq!(captured[0].3["pushing"]["sequence_id"], "20000");

    // 2. pause -> QoS 1, retain false
    assert_eq!(captured[1].0, 1);
    assert!(!captured[1].1);
    assert_eq!(captured[1].3["print"]["command"], "pause");

    // 3. set_nozzle_temp -> QoS 1, retain false
    assert_eq!(captured[2].0, 1);
    assert!(!captured[2].1);
    assert_eq!(captured[2].3["print"]["command"], "set_nozzle_temp");
    assert_eq!(captured[2].3["print"]["target_temp"], 220);

    // 4 & 5. chamber_light + chamber_light2 -> QoS 0, retain false
    assert_eq!(captured[3].0, 0);
    assert!(!captured[3].1);
    assert_eq!(captured[3].3["system"]["led_node"], "chamber_light");
    assert_eq!(captured[4].0, 0);
    assert!(!captured[4].1);
    assert_eq!(captured[4].3["system"]["led_node"], "chamber_light2");
}

#[test]
fn get_access_code_schema_and_qos0() {
    let payload = commands::get_access_code(20070);
    assert_eq!(
        payload,
        json!({"system":{"command":"get_access_code","sequence_id":"20070"}})
    );
    assert_eq!(
        keys_of(&payload["system"]),
        expected_keys(&["command", "sequence_id"])
    );
    assert_eq!(command_qos(&payload), QoS::AtMostOnce);
}

fn encode_mqtt_publish(topic: &str, payload: &Value) -> Vec<u8> {
    let body_json = serde_json::to_vec(payload).unwrap();
    let tbytes = topic.as_bytes();
    let rem_len = 2 + tbytes.len() + body_json.len();
    let mut pkt = Vec::with_capacity(1 + 4 + rem_len);
    pkt.push(0x30); // PUBLISH QoS 0
    let mut x = rem_len;
    loop {
        let mut enc = (x % 128) as u8;
        x /= 128;
        if x > 0 {
            enc |= 0x80;
        }
        pkt.push(enc);
        if x == 0 {
            break;
        }
    }
    pkt.extend_from_slice(&(tbytes.len() as u16).to_be_bytes());
    pkt.extend_from_slice(tbytes);
    pkt.extend_from_slice(&body_json);
    pkt
}

#[tokio::test]
async fn mqtt_checked_command_detects_rejection_and_integer_sequence_id() {
    install_ring_provider();
    let cert = generate_simple_self_signed(vec!["localhost".into()]).unwrap();
    let cert_der = CertificateDer::from(cert.cert.der().to_vec());
    let key_der = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(cert.key_pair.serialize_der()));
    #[allow(deprecated)]
    let server_cfg = rustls::ServerConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .unwrap()
    .with_no_client_auth()
    .with_single_cert(vec![cert_der], key_der)
    .unwrap();
    let acceptor = TlsAcceptor::from(Arc::new(server_cfg));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let mut tls = acceptor.accept(tcp).await.unwrap();
        let mut saw_ams_unload = false;
        while let Some((first, body)) = read_mqtt_packet(&mut tls).await {
            match first >> 4 {
                1 => {
                    tls.write_all(&[0x20, 0x02, 0x00, 0x00]).await.unwrap();
                }
                8 => {
                    tls.write_all(&[0x90, 0x03, body[0], body[1], 0x00])
                        .await
                        .unwrap();
                }
                3 => {
                    let qos = (first & 0x06) >> 1;
                    let tlen = u16::from_be_bytes([body[0], body[1]]) as usize;
                    if qos == 1 {
                        let pid_hi = body[2 + tlen];
                        let pid_lo = body[2 + tlen + 1];
                        tls.write_all(&[0x40, 0x02, pid_hi, pid_lo])
                            .await
                            .unwrap();
                    }
                    let (_, _, _, val) = parse_mqtt_publish(first, &body);
                    let cmd = val["print"]["command"].as_str().unwrap_or("");
                    let seq_num = val["print"]["sequence_id"]
                        .as_str()
                        .unwrap_or("0")
                        .parse::<u64>()
                        .unwrap_or(0);
                    if cmd == "gcode_line" {
                        // Echo sequence_id as an integer and reject (simulating ACS/Dev Mode failure).
                        let reply = json!({
                            "print": {
                                "command": "gcode_line",
                                "sequence_id": seq_num,
                                "result": "fail",
                                "reason": "MQTT Command verification failed",
                                "err_code": 84033543
                            }
                        });
                        tls.write_all(&encode_mqtt_publish("device/039ACS/report", &reply))
                            .await
                            .unwrap();
                    } else if cmd == "project_file" {
                        // Echo integer sequence_id with fail result.
                        let reply = json!({
                            "print": {
                                "command": "project_file",
                                "sequence_id": seq_num,
                                "result": "fail",
                                "reason": "invalid plate"
                            }
                        });
                        tls.write_all(&encode_mqtt_publish("device/039ACS/report", &reply))
                            .await
                            .unwrap();
                    } else if cmd == "ams_change_filament" {
                        if val["print"]["target"] == 255 && val["print"]["slot_id"] == 255 {
                            saw_ams_unload = true;
                        }
                        let reply = json!({
                            "print": {
                                "command": "ams_change_filament",
                                "sequence_id": seq_num.to_string(),
                                "result": "success"
                            }
                        });
                        tls.write_all(&encode_mqtt_publish("device/039ACS/report", &reply))
                            .await
                            .unwrap();
                    }
                }
                14 => break,
                _ => {}
            }
        }
        saw_ams_unload
    });

    let mut cfg = BambuMqttConfig::lan(IpAddr::V4(Ipv4Addr::LOCALHOST), "039ACS", "12345678");
    cfg.port = port;
    let mqtt = BambuMqttClient::new(cfg);
    mqtt.connect().await.unwrap();

    // Checked gcode_line with integer sequence_id must surface rejection error.
    let err = mqtt
        .publish_command_checked(
            commands::gcode_line(mqtt.next_seq(), "M104 S200\n"),
            std::time::Duration::from_secs(3),
        )
        .await
        .unwrap_err();
    assert!(
        err.to_string().contains("MQTT Command verification failed"),
        "unexpected error: {err}"
    );
    assert!(
        err.to_string().contains("err_code=84033543"),
        "missing err_code: {err}"
    );

    // project_file with integer sequence_id and result="fail" must return Err.
    let pf_err = mqtt
        .start_project_file("file:///sdcard/test.gcode.3mf", &PrintOptions::default(), "ABCD")
        .await
        .unwrap_err();
    assert!(pf_err.to_string().contains("invalid plate"), "got: {pf_err}");

    // Checked command with no reply must return Err(Timeout), never Ok.
    let timeout_err = mqtt
        .publish_command_checked(
            commands::print_speed(mqtt.next_seq(), 2),
            std::time::Duration::from_millis(150),
        )
        .await
        .unwrap_err();
    assert!(
        matches!(timeout_err, printer_core::PrinterError::Timeout(_)),
        "expected Timeout, got: {timeout_err}"
    );

    // unload_filament must use official ams_change_filament (target=255, slot_id=255).
    mqtt.unload_filament().await.unwrap();
    tokio::time::sleep(std::time::Duration::from_millis(100)).await;
    let _ = mqtt.disconnect().await;
    assert!(server.await.unwrap(), "unload_filament did not emit ams_change_filament(255, 255)");
}

#[tokio::test]
async fn mqtt_project_file_ignores_stale_print_error_and_user_cancel() {
    install_ring_provider();
    let cert = generate_simple_self_signed(vec!["localhost".into()]).unwrap();
    let cert_der = CertificateDer::from(cert.cert.der().to_vec());
    let key_der = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(cert.key_pair.serialize_der()));
    #[allow(deprecated)]
    let server_cfg = rustls::ServerConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .unwrap()
    .with_no_client_auth()
    .with_single_cert(vec![cert_der], key_der)
    .unwrap();
    let acceptor = TlsAcceptor::from(Arc::new(server_cfg));

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let mut tls = acceptor.accept(tcp).await.unwrap();
        while let Some((first, body)) = read_mqtt_packet(&mut tls).await {
            match first >> 4 {
                1 => {
                    tls.write_all(&[0x20, 0x02, 0x00, 0x00]).await.unwrap();
                }
                8 => {
                    tls.write_all(&[0x90, 0x03, body[0], body[1], 0x00])
                        .await
                        .unwrap();
                }
                3 => {
                    let (_, _, _, val) = parse_mqtt_publish(first, &body);
                    if val["pushing"]["command"].as_str() == Some("pushall") {
                        // Seed shadow state with a stale print_error from a previous failed job.
                        let status = json!({
                            "print": {
                                "command": "push_status",
                                "gcode_state": "IDLE",
                                "print_error": 0x0300_0100u64
                            }
                        });
                        tls.write_all(&encode_mqtt_publish("device/039STALE/report", &status))
                            .await
                            .unwrap();
                    } else if val["print"]["command"].as_str() == Some("project_file") {
                        let seq = val["print"]["sequence_id"].as_str().unwrap_or("0");
                        // Stale print_error and user cancel code must not falsely fail start.
                        for pe in [0x0300_0100u64, 0x0500_4006u64] {
                            let stale = json!({
                                "print": {
                                    "command": "push_status",
                                    "gcode_state": "IDLE",
                                    "print_error": pe
                                }
                            });
                            tls.write_all(&encode_mqtt_publish("device/039STALE/report", &stale))
                                .await
                                .unwrap();
                        }
                        let ack = json!({
                            "print": {
                                "command": "project_file",
                                "sequence_id": seq,
                                "result": "success"
                            }
                        });
                        let prep = json!({
                            "print": {
                                "command": "push_status",
                                "gcode_state": "PREPARE",
                                "gcode_file_prepare_percent": 10
                            }
                        });
                        tls.write_all(&encode_mqtt_publish("device/039STALE/report", &ack))
                            .await
                            .unwrap();
                        tls.write_all(&encode_mqtt_publish("device/039STALE/report", &prep))
                            .await
                            .unwrap();
                    }
                }
                14 => break,
                _ => {}
            }
        }
    });

    let mut cfg = BambuMqttConfig::lan(IpAddr::V4(Ipv4Addr::LOCALHOST), "039STALE", "12345678");
    cfg.port = port;
    let mqtt = BambuMqttClient::new(cfg);
    mqtt.connect().await.unwrap();
    tokio::time::sleep(std::time::Duration::from_millis(100)).await;
    mqtt.start_project_file("file:///sdcard/ok.gcode.3mf", &PrintOptions::default(), "ABCD")
        .await
        .unwrap();
    let _ = mqtt.disconnect().await;
    server.await.unwrap();
}
