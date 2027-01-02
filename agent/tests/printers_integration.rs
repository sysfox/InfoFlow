use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use infoflow_agent::printers::PrinterHub;
use infoflow_agent::protocol::{CameraOpenPayload, Envelope};
use serde_json::json;
use std::io::Cursor;
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio::sync::mpsc;
use tokio::time::timeout;

fn crc32_ieee(data: &[u8]) -> u32 {
    let mut crc = 0xFFFF_FFFFu32;
    for &b in data {
        crc ^= b as u32;
        for _ in 0..8 {
            crc = if crc & 1 != 0 {
                (crc >> 1) ^ 0xEDB8_8320
            } else {
                crc >> 1
            };
        }
    }
    !crc
}

async fn read_http_request(sock: &mut tokio::net::TcpStream) -> (String, String) {
    let mut buf = Vec::new();
    let mut tmp = [0u8; 4096];
    let header_end = loop {
        let n = sock.read(&mut tmp).await.unwrap();
        if n == 0 {
            return (String::new(), String::new());
        }
        buf.extend_from_slice(&tmp[..n]);
        if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos;
        }
    };
    let headers = String::from_utf8_lossy(&buf[..header_end]).to_string();
    let cl = headers
        .lines()
        .find_map(|l| {
            let (k, v) = l.split_once(':')?;
            k.eq_ignore_ascii_case("content-length")
                .then(|| v.trim().parse::<usize>().ok())
                .flatten()
        })
        .unwrap_or(0);
    while buf.len() < header_end + 4 + cl {
        let n = sock.read(&mut tmp).await.unwrap();
        if n == 0 {
            break;
        }
        buf.extend_from_slice(&tmp[..n]);
    }
    let body = String::from_utf8_lossy(&buf[header_end + 4..]).to_string();
    (headers, body)
}

async fn write_json_response(sock: &mut tokio::net::TcpStream, body: serde_json::Value) {
    let raw = serde_json::to_vec(&body).unwrap();
    let resp = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
        raw.len()
    );
    sock.write_all(resp.as_bytes()).await.unwrap();
    sock.write_all(&raw).await.unwrap();
}

#[tokio::test]
async fn flashforge_pair_status_commands_upload_and_thumbnail() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = listener.local_addr().unwrap().port();

    let server_detail_hits = std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let server_detail_hits_c = server_detail_hits.clone();
    let server = tokio::spawn(async move {
        loop {
            let Ok((mut sock, _)) = listener.accept().await else {
                break;
            };
            let (hdrs, body) = read_http_request(&mut sock).await;
            let first = hdrs.lines().next().unwrap_or("");
            if first.starts_with("POST /product ") {
                write_json_response(&mut sock, json!({ "code": 0, "product": { "nozzleCnt": 1 } }))
                    .await;
            } else if first.starts_with("POST /detail ") {
                server_detail_hits_c.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                write_json_response(
                    &mut sock,
                    json!({
                        "code": 0,
                        "detail": {
                            "name": "Lab 5M Pro",
                            "status": "printing",
                            "rightTemp": 218.0,
                            "rightTargetTemp": 220.0,
                            "platTemp": 59.0,
                            "platTargetTemp": 60.0,
                            "printProgress": 0.42,
                            "printLayer": 12,
                            "targetPrintLayer": 100
                        }
                    }),
                )
                .await;
            } else if first.starts_with("POST /control ") {
                assert!(
                    body.contains("lightControl_cmd")
                        || body.contains("printerCtl_cmd")
                        || body.contains("ms_cmd"),
                    "unexpected control body: {body}"
                );
                write_json_response(&mut sock, json!({ "code": 0, "message": "ok" })).await;
            } else if first.starts_with("POST /uploadGcode ") {
                write_json_response(&mut sock, json!({ "code": 0, "message": "uploaded" })).await;
            } else if first.starts_with("POST /gcodeThumb ") {
                let png = b"\x89PNG\r\n\x1a\nDEMO";
                write_json_response(&mut sock, json!({ "code": 0, "imageData": B64.encode(png) }))
                    .await;
            } else {
                write_json_response(&mut sock, json!({ "code": 0 })).await;
            }
        }
    });

    let (tx, _rx) = mpsc::channel::<Envelope>(16);
    let hub = PrinterHub::new(tx);

    // 1. Pair
    let pair_resp = hub
        .handle_rpc(
            "printer_pair",
            Some(json!({
                "brand": "flashforge",
                "ip": "127.0.0.1",
                "port": http_port,
                "tcp_port": 1,
                "serial": "SN-TEST-01",
                "access_code": "12345678",
                "model": "Adventurer5MPro",
                "verify": true
            })),
        )
        .await;
    assert!(pair_resp.ok, "pair failed: {:?}", pair_resp.error);
    let paired = pair_resp.payload.unwrap()["paired"].clone();
    assert_eq!(paired["serial"], "SN-TEST-01");
    assert_eq!(paired["verified"], true);

    let target = json!({
        "printer_id": "p-ff-1",
        "brand": "flashforge",
        "model": "Adventurer5MPro",
        "ip": "127.0.0.1",
        "port": http_port,
        "tcp_port": 1,
        "serial": "SN-TEST-01",
        "access_code": "12345678"
    });

    // 2. Status
    let status_resp = hub
        .handle_rpc(
            "printer_status",
            Some(json!({ "target": target, "include_raw": true })),
        )
        .await;
    assert!(status_resp.ok, "status failed: {:?}", status_resp.error);
    let sp = status_resp.payload.unwrap();
    assert_eq!(sp["status"]["state"], "printing");
    assert_eq!(sp["status"]["current_layer"], 12);

    // 3. Commands: light, speed, z-offset
    for (action, params) in [
        ("set_light", json!({ "on": true })),
        ("set_speed_adjust", json!({ "percent": 120 })),
        ("set_z_offset", json!({ "delta_mm": -0.05 })),
    ] {
        let r = hub
            .handle_rpc(
                "printer_command",
                Some(json!({ "target": target, "action": action, "params": params })),
            )
            .await;
        assert!(r.ok, "cmd {action} failed: {:?}", r.error);
    }

    // 4. Chunked upload
    let begin = hub
        .handle_rpc(
            "printer_upload_begin",
            Some(json!({ "filename": "cube.gcode" })),
        )
        .await;
    assert!(begin.ok);
    let upload_id = begin.payload.unwrap()["upload_id"]
        .as_str()
        .unwrap()
        .to_string();

    let chunk = hub
        .handle_rpc(
            "printer_upload_chunk",
            Some(json!({ "upload_id": upload_id, "chunk_b64": B64.encode(b"G28\nG1 X10\n") })),
        )
        .await;
    assert!(chunk.ok);

    let commit = hub
        .handle_rpc(
            "printer_upload_commit",
            Some(json!({
                "upload_id": upload_id,
                "target": target,
                "filename": "cube.gcode",
                "options": { "bed_leveling": true, "start_immediately": false }
            })),
        )
        .await;
    assert!(commit.ok, "commit failed: {:?}", commit.error);

    // 5. Thumbnail
    let thumb = hub
        .handle_rpc(
            "printer_fetch_thumbnail",
            Some(json!({ "target": target, "filename": "cube.gcode" })),
        )
        .await;
    assert!(thumb.ok, "thumb failed: {:?}", thumb.error);
    assert_eq!(thumb.payload.unwrap()["content_type"], "image/png");

    hub.close_all().await;
    server.abort();
    // 1x during pair + 1x during status(include_raw=true) — NOT 2x during status.
    assert_eq!(server_detail_hits.load(std::sync::atomic::Ordering::SeqCst), 2);
}

#[tokio::test]
async fn mjpeg_snapshot_and_live_camera_stream() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let cam_port = listener.local_addr().unwrap().port();
    let fake_jpeg = b"\xFF\xD8FAKEJPEG\xFF\xD9".to_vec();

    let server = tokio::spawn(async move {
        for _ in 0..2 {
            let Ok((mut sock, _)) = listener.accept().await else {
                break;
            };
            let (hdrs, _) = read_http_request(&mut sock).await;
            if hdrs.contains("action=snapshot") {
                let head = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                    fake_jpeg.len()
                );
                sock.write_all(head.as_bytes()).await.unwrap();
                sock.write_all(&fake_jpeg).await.unwrap();
            } else {
                let head = "HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\nConnection: close\r\n\r\n";
                sock.write_all(head.as_bytes()).await.unwrap();
                for _ in 0..3 {
                    let part = format!(
                        "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: {}\r\n\r\n",
                        fake_jpeg.len()
                    );
                    if sock.write_all(part.as_bytes()).await.is_err() {
                        break;
                    }
                    if sock.write_all(&fake_jpeg).await.is_err() {
                        break;
                    }
                    let _ = sock.write_all(b"\r\n").await;
                    tokio::time::sleep(Duration::from_millis(50)).await;
                }
            }
        }
    });

    let (tx, mut rx) = mpsc::channel::<Envelope>(16);
    let hub = PrinterHub::new(tx).with_loopback_camera_for_tests();

    let target = json!({
        "printer_id": "p-cam-1",
        "brand": "flashforge",
        "model": "Adventurer5MPro",
        "ip": "127.0.0.1",
        "camera_stream_url": format!("http://127.0.0.1:{cam_port}/?action=stream")
    });

    // Snapshot
    let snap = hub
        .handle_rpc("printer_camera_snapshot", Some(json!({ "target": target })))
        .await;
    assert!(snap.ok, "snapshot failed: {:?}", snap.error);
    let decoded = B64
        .decode(snap.payload.unwrap()["jpeg_b64"].as_str().unwrap())
        .unwrap();
    assert!(decoded.starts_with(&[0xFF, 0xD8]));

    // Live stream
    hub.open_camera_stream(CameraOpenPayload {
        session_id: "cam-sess-1".into(),
        target,
        fps: Some(5),
    })
    .await
    .unwrap();

    let env = timeout(Duration::from_secs(3), rx.recv())
        .await
        .expect("timed out waiting for camera frame")
        .expect("channel closed");
    assert_eq!(env.msg_type, "camera_frame");
    assert_eq!(env.payload.unwrap()["session_id"], "cam-sess-1");

    hub.close_camera_stream("cam-sess-1").await;
    hub.close_all().await;
    let _ = server.await;
}

#[tokio::test]
async fn threemf_inspect_hms_and_cloud_mock() {
    // 1. HMS load & decode
    let (tx, _rx) = mpsc::channel::<Envelope>(8);
    let hub = PrinterHub::new(tx);
    let hms_json = r#"{
        "data": {
            "device_hms": {
                "zh-cn": [
                    { "ecode": "0C00020000010001", "intro": "激光器异常" }
                ]
            }
        }
    }"#;
    let loaded = hub
        .handle_rpc(
            "printer_hms_load",
            Some(json!({ "json_str": hms_json, "lang": "zh-cn" })),
        )
        .await;
    assert!(loaded.ok);
    assert_eq!(loaded.payload.unwrap()["loaded"], 1);

    let dec = hub
        .handle_rpc(
            "printer_hms_decode",
            Some(json!({ "ecode": "HMS_0C00_0200_0001_0001" })),
        )
        .await;
    assert!(dec.ok);
    assert_eq!(
        dec.payload.unwrap()["alert"]["description"],
        "激光器异常"
    );

    // 2. 3MF chunked inspect_only
    let mut cursor = Cursor::new(Vec::new());
    {
        // Build a minimal valid zip using stored entries without extra dev deps.
        let fname = b"Metadata/plate_1.gcode";
        let fdata = b"; test gcode";
        let crc = crc32_ieee(fdata);
        let mut out = Vec::new();
        out.extend_from_slice(&0x04034b50u32.to_le_bytes());
        out.extend_from_slice(&20u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes()); // store
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&crc.to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fname.len() as u16).to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(fname);
        out.extend_from_slice(fdata);
        let cd_offset = out.len() as u32;
        out.extend_from_slice(&0x02014b50u32.to_le_bytes());
        out.extend_from_slice(&20u16.to_le_bytes());
        out.extend_from_slice(&20u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&crc.to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fname.len() as u16).to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u32.to_le_bytes());
        out.extend_from_slice(&0u32.to_le_bytes());
        out.extend_from_slice(fname);
        let cd_size = (out.len() as u32) - cd_offset;
        out.extend_from_slice(&0x06054b50u32.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&1u16.to_le_bytes());
        out.extend_from_slice(&1u16.to_le_bytes());
        out.extend_from_slice(&cd_size.to_le_bytes());
        out.extend_from_slice(&cd_offset.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        std::io::Write::write_all(&mut cursor, &out).unwrap();
    }
    let zip_bytes = cursor.into_inner();
    let begin = hub
        .handle_rpc(
            "printer_upload_begin",
            Some(json!({ "filename": "part.gcode.3mf" })),
        )
        .await;
    let uid = begin.payload.unwrap()["upload_id"].as_str().unwrap().to_string();
    let _ = hub
        .handle_rpc(
            "printer_upload_chunk",
            Some(json!({ "upload_id": uid, "chunk_b64": B64.encode(&zip_bytes) })),
        )
        .await;
    let insp = hub
        .handle_rpc(
            "printer_upload_commit",
            Some(json!({ "upload_id": uid, "filename": "part.gcode.3mf", "inspect_only": true })),
        )
        .await;
    assert!(insp.ok, "inspect failed: {:?}", insp.error);
    let ip = insp.payload.unwrap();
    assert_eq!(ip["threemf"]["plates"], json!(["Metadata/plate_1.gcode"]));

    // 3. Cloud proxy must reject arbitrary base_url (SSRF protection)
    let bad_bambu = hub
        .handle_rpc(
            "printer_cloud_bambu",
            Some(json!({
                "action": "get_bound_devices",
                "base_url": "http://127.0.0.1:18080",
                "token": "tok_demo"
            })),
        )
        .await;
    assert!(!bad_bambu.ok, "arbitrary Bambu base_url must be rejected");

    let bad_imds = hub
        .handle_rpc(
            "printer_cloud_flashforge",
            Some(json!({
                "action": "list_devices",
                "base_url": "http://169.254.169.254/latest/meta-data",
                "token": "tok_demo"
            })),
        )
        .await;
    assert!(!bad_imds.ok, "IMDS FlashForge base_url must be rejected");

    let bad_cam = hub
        .handle_rpc(
            "printer_camera_snapshot",
            Some(json!({
                "target": {
                    "printer_id": "p-cam-ssrf",
                    "brand": "flashforge",
                    "ip": "192.168.1.50",
                    "extra": {},
                    "camera_stream_url": "http://169.254.169.254/latest/meta-data"
                }
            })),
        )
        .await;
    assert!(!bad_cam.ok, "IMDS camera_stream_url must be rejected");
}

#[tokio::test]
async fn flashforge_status_fails_when_printer_goes_offline() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let (hdrs, _) = read_http_request(&mut sock).await;
        let first = hdrs.lines().next().unwrap_or("");
        assert!(first.starts_with("POST /detail "));
        write_json_response(
            &mut sock,
            json!({
                "code": 0,
                "detail": {
                    "name": "Lab 5M Pro",
                    "status": "ready",
                    "rightTemp": 25.0,
                    "rightTargetTemp": 0.0,
                    "platTemp": 24.0,
                    "platTargetTemp": 0.0
                }
            }),
        )
        .await;
        drop(sock);
        drop(listener);
    });

    let (tx, _rx) = mpsc::channel::<Envelope>(16);
    let hub = PrinterHub::new(tx);
    let target = json!({
        "printer_id": "p-ff-offline",
        "brand": "flashforge",
        "model": "Adventurer5MPro",
        "ip": "127.0.0.1",
        "port": http_port,
        "tcp_port": 1,
        "serial": "SN-OFFLINE-01",
        "access_code": "12345678"
    });

    // First poll succeeds while the mock printer is reachable.
    let ok_resp = hub
        .handle_rpc("printer_status", Some(json!({ "target": target })))
        .await;
    assert!(ok_resp.ok, "initial status failed: {:?}", ok_resp.error);
    server.await.unwrap();

    // Once the printer stops listening, status must fail rather than return stale data.
    let offline_resp = hub
        .handle_rpc("printer_status", Some(json!({ "target": target })))
        .await;
    assert!(!offline_resp.ok, "expected offline status RPC to fail");
}

fn build_stored_zip(entries: &[(&[u8], &[u8])]) -> Vec<u8> {
    let mut out = Vec::new();
    let mut central = Vec::new();
    for &(fname, fdata) in entries {
        let local_offset = out.len() as u32;
        let crc = crc32_ieee(fdata);
        out.extend_from_slice(&0x04034b50u32.to_le_bytes());
        out.extend_from_slice(&20u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(&crc.to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        out.extend_from_slice(&(fname.len() as u16).to_le_bytes());
        out.extend_from_slice(&0u16.to_le_bytes());
        out.extend_from_slice(fname);
        out.extend_from_slice(fdata);

        central.extend_from_slice(&0x02014b50u32.to_le_bytes());
        central.extend_from_slice(&20u16.to_le_bytes());
        central.extend_from_slice(&20u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&crc.to_le_bytes());
        central.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        central.extend_from_slice(&(fdata.len() as u32).to_le_bytes());
        central.extend_from_slice(&(fname.len() as u16).to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u16.to_le_bytes());
        central.extend_from_slice(&0u32.to_le_bytes());
        central.extend_from_slice(&local_offset.to_le_bytes());
        central.extend_from_slice(fname);
    }
    let cd_offset = out.len() as u32;
    let cd_size = central.len() as u32;
    out.extend_from_slice(&central);
    out.extend_from_slice(&0x06054b50u32.to_le_bytes());
    out.extend_from_slice(&0u16.to_le_bytes());
    out.extend_from_slice(&0u16.to_le_bytes());
    out.extend_from_slice(&(entries.len() as u16).to_le_bytes());
    out.extend_from_slice(&(entries.len() as u16).to_le_bytes());
    out.extend_from_slice(&cd_size.to_le_bytes());
    out.extend_from_slice(&cd_offset.to_le_bytes());
    out.extend_from_slice(&0u16.to_le_bytes());
    out
}

#[test]
fn partial_print_options_preserves_flags_and_rejects_invalid_json() {
    use printer_kit::PrintOptions;

    let o1: PrintOptions = serde_json::from_value(json!({ "bed_leveling": false })).unwrap();
    assert!(!o1.bed_leveling);
    assert!(!o1.start_immediately);
    assert!(!o1.flow_calibration);
    assert!(o1.material_mapping.is_empty());

    let o2: PrintOptions = serde_json::from_value(json!({ "start_immediately": true })).unwrap();
    assert!(o2.bed_leveling); // omitted -> Default::default().bed_leveling == true
    assert!(o2.start_immediately);
    assert!(!o2.timelapse);

    let o3: PrintOptions = serde_json::from_value(json!({
        "flow_calibration": true,
        "vibration_calibration": true,
        "use_material_system": true,
        "material_mapping": [2, 0]
    }))
    .unwrap();
    assert!(o3.bed_leveling);
    assert!(o3.flow_calibration);
    assert!(o3.vibration_calibration);
    assert!(o3.use_material_system);
    assert_eq!(o3.material_mapping, vec![2, 0]);
    assert!(!o3.start_immediately);

    assert!(serde_json::from_value::<PrintOptions>(json!({ "bed_leveling": "yes" })).is_err());
}

#[tokio::test]
async fn gateway_rejects_invalid_options_ams_mapping2_and_unknown_bambu_model() {
    let (tx, _rx) = mpsc::channel::<Envelope>(8);
    let hub = PrinterHub::new(tx);

    let ff_target = json!({
        "printer_id": "p-val-ff",
        "brand": "flashforge",
        "model": "Creator5",
        "ip": "127.0.0.1",
        "port": 1,
        "serial": "SN-VAL",
        "access_code": "12345678"
    });

    // Invalid PrintOptions on start_print
    let bad_opt = hub
        .handle_rpc(
            "printer_start_print",
            Some(json!({
                "target": ff_target,
                "filename": "cube.gcode",
                "options": { "bed_leveling": "not-a-bool" }
            })),
        )
        .await;
    assert!(!bad_opt.ok);
    assert!(bad_opt.error.unwrap_or_default().contains("invalid print options"));

    // Invalid material_mappings on start_print
    let bad_mm = hub
        .handle_rpc(
            "printer_start_print",
            Some(json!({
                "target": ff_target,
                "filename": "cube.gcode",
                "material_mappings": [{ "toolId": "bad" }]
            })),
        )
        .await;
    assert!(!bad_mm.ok);
    assert!(bad_mm.error.unwrap_or_default().contains("invalid material_mappings"));

    // Unknown Bambu model rejected explicitly (not silently routed to P1S)
    let bad_model = hub
        .handle_rpc(
            "printer_connect",
            Some(json!({
                "target": {
                    "printer_id": "p-bl-bad",
                    "brand": "bambulab",
                    "model": "UNKNOWN_FUTURE_MODEL",
                    "ip": "127.0.0.1",
                    "serial": "01S000",
                    "access_code": "12345678"
                }
            })),
        )
        .await;
    assert!(!bad_model.ok);
    assert!(bad_model.error.unwrap_or_default().contains("unknown Bambu Lab model"));

    // Invalid ams_mapping2 on start_print
    let bad_am2 = hub
        .handle_rpc(
            "printer_start_print",
            Some(json!({
                "target": {
                    "printer_id": "p-bl-am2",
                    "brand": "bambulab",
                    "model": "H2D",
                    "ip": "127.0.0.1",
                    "serial": "01S000",
                    "access_code": "12345678"
                },
                "filename": "dual.gcode.3mf",
                "ams_mapping2": [{ "ams_id": 0 }]
            })),
        )
        .await;
    assert!(!bad_am2.ok);
    assert!(bad_am2.error.unwrap_or_default().contains("ams_mapping2"));
}

#[tokio::test]
async fn bambu_gateway_payloads_and_plate_md5_match_official_schema() {
    use infoflow_agent::printers::build_bambu_command_payload;
    use printer_kit::bambulab::{md5_hex, mqtt::commands, resolve_upload_md5, BambuModel};
    use printer_kit::PrintOptions;

    // 1. 3MF plate MD5 resolution (never raw zip MD5 when Metadata/plate_N.gcode.md5 exists)
    let zip_bytes = build_stored_zip(&[
        (b"Metadata/plate_1.gcode", b"; plate 1\nG28 \n"),
        (b"Metadata/plate_1.gcode.md5", b"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
        (b"Metadata/plate_2.gcode", b"; plate 2\nG28 \n"),
        (b"Metadata/plate_2.gcode.md5", b"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
        (b"Metadata/plate_1.png", b"\x89PNG\r\n\x1a\nTHUMB1"),
    ]);
    let raw_zip_md5 = md5_hex(&zip_bytes).to_ascii_uppercase();
    let p1_md5 = resolve_upload_md5("multi.gcode.3mf", &zip_bytes, 1);
    let p2_md5 = resolve_upload_md5("multi.gcode.3mf", &zip_bytes, 2);
    assert_eq!(p1_md5, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA");
    assert_eq!(p2_md5, "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB");
    assert_ne!(p1_md5, raw_zip_md5);

    // inspect_only exposes plate_md5s through PrinterHub
    let (tx, _rx) = mpsc::channel::<Envelope>(8);
    let hub = PrinterHub::new(tx);
    let begin = hub
        .handle_rpc("printer_upload_begin", Some(json!({ "filename": "multi.gcode.3mf" })))
        .await;
    let uid = begin.payload.unwrap()["upload_id"].as_str().unwrap().to_string();
    let _ = hub
        .handle_rpc(
            "printer_upload_chunk",
            Some(json!({ "upload_id": uid, "chunk_b64": B64.encode(&zip_bytes) })),
        )
        .await;
    let insp = hub
        .handle_rpc(
            "printer_upload_commit",
            Some(json!({ "upload_id": uid, "filename": "multi.gcode.3mf", "inspect_only": true })),
        )
        .await;
    assert!(insp.ok, "inspect failed: {:?}", insp.error);
    let plate_md5s = insp.payload.unwrap()["threemf"]["plate_md5s"].clone();
    assert_eq!(plate_md5s["1"], "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA");
    assert_eq!(plate_md5s["2"], "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB");

    // project_file_for_model carries plate_idx & bed_type & plate MD5
    let pf = commands::project_file_for_model(
        20001,
        BambuModel::X1C,
        "multi.gcode.3mf",
        &PrintOptions {
            bed_leveling: false,
            flow_calibration: true,
            ..Default::default()
        },
        &p2_md5,
        2,
        "textured_plate",
    );
    assert_eq!(pf["print"]["url"], "file:///sdcard/multi.gcode.3mf");
    assert_eq!(pf["print"]["param"], "Metadata/plate_2.gcode");
    assert_eq!(pf["print"]["md5"], "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB");
    assert_eq!(pf["print"]["bed_type"], "textured_plate");
    assert_eq!(pf["print"]["bed_leveling"], false);
    assert_eq!(pf["print"]["flow_cali"], true);

    // 2. Official-format gateway command builders
    let dry = build_bambu_command_payload(
        "ams_filament_drying",
        &json!({
            "ams_id": 1,
            "mode": 1,
            "filament": "PLA",
            "temp": 55,
            "duration": 6,
            "humidity": 15,
            "rotate_tray": true,
            "cooling_temp": 45,
            "close_power_conflict": true
        }),
        20002,
    )
    .unwrap();
    assert_eq!(
        dry,
        json!({
            "print": {
                "sequence_id": "20002",
                "command": "ams_filament_drying",
                "ams_id": 1,
                "mode": 1,
                "filament": "PLA",
                "temp": 55,
                "duration": 6,
                "humidity": 15,
                "rotate_tray": true,
                "cooling_temp": 45,
                "close_power_conflict": true
            }
        })
    );

    // Backward-compat start_ams_drying with `hours` & `temp_c`
    let dry_compat = build_bambu_command_payload(
        "start_ams_drying",
        &json!({ "ams_id": 0, "temp_c": 60, "hours": 8, "rotate_tray": false }),
        20003,
    )
    .unwrap();
    assert_eq!(dry_compat["print"]["ams_id"], 0);
    assert_eq!(dry_compat["print"]["mode"], 1);
    assert_eq!(dry_compat["print"]["temp"], 60);
    assert_eq!(dry_compat["print"]["duration"], 8);
    assert_eq!(dry_compat["print"]["rotate_tray"], false);

    let led = build_bambu_command_payload(
        "ledctrl",
        &json!({ "node": "chamber_light", "mode": "on" }),
        20004,
    )
    .unwrap();
    assert_eq!(
        led,
        json!({
            "system": {
                "sequence_id": "20004",
                "command": "ledctrl",
                "led_node": "chamber_light",
                "led_mode": "on",
                "led_on_time": 500,
                "led_off_time": 500,
                "loop_times": 1,
                "interval_time": 1000
            }
        })
    );

    let gline = build_bambu_command_payload(
        "send_gcode",
        &json!({ "gcode": "M104 S210\n", "user_id": "12345" }),
        20005,
    )
    .unwrap();
    assert_eq!(
        gline,
        json!({
            "print": {
                "sequence_id": "20005",
                "command": "gcode_line",
                "param": "M104 S210\n",
                "user_id": "12345"
            }
        })
    );

    let up_confirm = build_bambu_command_payload(
        "confirm_upgrade",
        &json!({ "module": "ota", "version": "01.08.00.00" }),
        20006,
    )
    .unwrap();
    assert_eq!(
        up_confirm,
        json!({
            "upgrade": {
                "sequence_id": "20006",
                "command": "upgrade_confirm",
                "src_id": 1
            }
        })
    );
    assert!(up_confirm["upgrade"].get("url").is_none());

    let up_start = build_bambu_command_payload(
        "confirm_upgrade",
        &json!({ "url": "https://cdn.example/fw.bin", "module": "ota", "version": "01.08.00.00" }),
        20007,
    )
    .unwrap();
    assert_eq!(
        up_start,
        json!({
            "upgrade": {
                "sequence_id": "20007",
                "command": "start",
                "url": "https://cdn.example/fw.bin",
                "module": "ota",
                "version": "01.08.00.00",
                "src_id": 1
            }
        })
    );

    let xcam = build_bambu_command_payload(
        "xcam_control",
        &json!({
            "module_name": "pileup_detector",
            "enable": true,
            "print_halt": false,
            "halt_print_sensitivity": "high"
        }),
        20008,
    )
    .unwrap();
    assert_eq!(xcam["xcam"]["control"], true);
    assert_eq!(xcam["xcam"]["enable"], true);
    assert_eq!(xcam["xcam"]["print_halt"], false);
    assert_eq!(xcam["xcam"]["halt_print_sensitivity"], "high");

    let ams_set = build_bambu_command_payload(
        "ams_filament_setting",
        &json!({
            "ams_id": 0,
            "slot_id": 2,
            "tray_id": 2,
            "setting_id": "GFSA00",
            "cols": ["FF0000FF"],
            "ctype": 1
        }),
        20009,
    )
    .unwrap();
    assert_eq!(ams_set["print"]["slot_id"], 2);
    assert_eq!(ams_set["print"]["setting_id"], "GFSA00");
    assert_eq!(ams_set["print"]["cols"], json!(["FF0000FF"]));
    assert_eq!(ams_set["print"]["ctype"], 1);

    let ams_user = build_bambu_command_payload(
        "ams_user_setting",
        &json!({
            "calibrate_remain_flag": true,
            "filament_tab_auto_read_rfid": true
        }),
        20010,
    )
    .unwrap();
    assert_eq!(ams_user["print"]["ams_id"], -1);
    assert_eq!(ams_user["print"]["calibrate_remain_flag"], true);
    assert_eq!(ams_user["print"]["filament_tab_auto_read_rfid"], true);

    let ams_ctrl = build_bambu_command_payload(
        "ams_control",
        &json!({ "param": "resume", "mc_remind_disable": true }),
        20011,
    )
    .unwrap();
    assert_eq!(ams_ctrl["print"]["mc_remind_disable"], true);

    let ams_chg = build_bambu_command_payload(
        "ams_change_filament",
        &json!({
            "temper_check": false,
            "ams_id": 1,
            "slot_id": 3,
            "target": 7,
            "extruder_id": 1,
            "curr_temp": 200,
            "tar_temp": 230
        }),
        20012,
    )
    .unwrap();
    assert_eq!(ams_chg["print"]["temper_check"], false);
    assert_eq!(ams_chg["print"]["ams_id"], 1);
    assert_eq!(ams_chg["print"]["slot_id"], 3);
    assert_eq!(ams_chg["print"]["extruder_id"], 1);
}

#[tokio::test]
async fn flashforge_wire_headers_and_official_control_payloads() {
    use std::sync::{Arc, Mutex};

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = listener.local_addr().unwrap().port();
    let captured: Arc<Mutex<Vec<(String, String)>>> = Arc::new(Mutex::new(Vec::new()));
    let cap_srv = captured.clone();

    let server = tokio::spawn(async move {
        loop {
            let Ok((mut sock, _)) = listener.accept().await else {
                break;
            };
            let (hdrs, body) = read_http_request(&mut sock).await;
            let first = hdrs.lines().next().unwrap_or("").to_string();
            cap_srv.lock().unwrap().push((hdrs, body));
            if first.starts_with("POST /detail ") {
                write_json_response(
                    &mut sock,
                    json!({
                        "code": 0,
                        "detail": {
                            "name": "Lab Creator5",
                            "status": "printing",
                            "jobID": "JOB-42-XYZ"
                        }
                    }),
                )
                .await;
            } else {
                write_json_response(&mut sock, json!({ "code": 0, "message": "ok" })).await;
            }
        }
    });

    let (tx, _rx) = mpsc::channel::<Envelope>(16);
    let hub = PrinterHub::new(tx);
    // Creator5 is HTTP-only so set_nozzle_temp/set_bed_temp emit temperatureCtl_cmd over HTTP.
    let target = json!({
        "printer_id": "p-ff-wire",
        "brand": "flashforge",
        "model": "Creator5",
        "ip": "127.0.0.1",
        "port": http_port,
        "serial": "SN-C5-01",
        "access_code": "CHECK999"
    });

    // 1. Upload with partial PrintOptions + explicit material_mappings + gcode_tool_cnt
    let begin = hub
        .handle_rpc("printer_upload_begin", Some(json!({ "filename": "wire.gcode" })))
        .await;
    let uid = begin.payload.unwrap()["upload_id"].as_str().unwrap().to_string();
    let _ = hub
        .handle_rpc(
            "printer_upload_chunk",
            Some(json!({ "upload_id": uid, "chunk_b64": B64.encode(b"G28\n") })),
        )
        .await;
    let commit = hub
        .handle_rpc(
            "printer_upload_commit",
            Some(json!({
                "upload_id": uid,
                "target": target,
                "filename": "wire.gcode",
                "options": { "bed_leveling": false, "flow_calibration": true, "start_immediately": true },
                "gcode_tool_cnt": 2,
                "material_mappings": [{
                    "toolId": 0,
                    "slotId": 1,
                    "materialName": "PLA",
                    "toolMaterialColor": "#FF0000",
                    "slotMaterialColor": "#FF0000"
                }]
            })),
        )
        .await;
    assert!(commit.ok, "commit failed: {:?}", commit.error);

    // 2. Official /control payloads: nozzle, bed, speed, z-offset, pause (real jobID), load_filament without temp
    for (action, params) in [
        ("set_nozzle_temp", json!({ "extruder_index": 0, "temp_c": 215.4 })),
        ("set_bed_temp", json!({ "temp_c": 60.6 })),
        ("set_speed_adjust", json!({ "percent": 125 })),
        ("set_z_offset", json!({ "delta_mm": -0.05 })),
        ("pause", json!({})),
        ("load_filament", json!({ "length_mm": 40.0 })),
    ] {
        let r = hub
            .handle_rpc(
                "printer_command",
                Some(json!({ "target": target, "action": action, "params": params })),
            )
            .await;
        assert!(r.ok, "cmd {action} failed: {:?}", r.error);
    }

    hub.close_all().await;
    server.abort();

    let reqs = captured.lock().unwrap();
    // Verify raw /uploadGcode header block matches captured official Flash Studio Desktop traffic:
    // Accept: */*, 11 camelCase Name:value headers, Content-Length before Content-Type, no Expect (< 1 MiB), no Connection: close.
    let (up_hdrs, _) = reqs
        .iter()
        .find(|(h, _)| h.starts_with("POST /uploadGcode "))
        .expect("missing /uploadGcode request");
    let hdr_lines: Vec<&str> = up_hdrs.lines().skip(1).collect();
    let hdr_map: std::collections::HashMap<String, String> = hdr_lines
        .iter()
        .filter_map(|line| {
            let (k, v) = line.split_once(':')?;
            Some((k.to_string(), v.trim().to_string()))
        })
        .collect();
    assert_eq!(hdr_map.get("Accept").map(String::as_str), Some("*/*"), "headers: {up_hdrs}");
    assert!(
        !hdr_map.keys().any(|k| k.eq_ignore_ascii_case("expect")),
        "small upload (< 1 MiB) must omit Expect header: {up_hdrs}"
    );
    assert!(
        !hdr_map.keys().any(|k| k.eq_ignore_ascii_case("connection")),
        "must not send Connection: close header: {up_hdrs}"
    );
    let cl_idx = hdr_lines.iter().position(|l| l.starts_with("Content-Length:")).expect("missing Content-Length");
    let ct_idx = hdr_lines.iter().position(|l| l.starts_with("Content-Type: multipart/form-data; boundary=")).expect("missing Content-Type");
    assert!(cl_idx < ct_idx, "Content-Length must precede Content-Type: {up_hdrs}");
    assert_eq!(hdr_map.get("serialNumber").map(String::as_str), Some("SN-C5-01"), "headers: {up_hdrs}");
    assert_eq!(hdr_map.get("checkCode").map(String::as_str), Some("CHECK999"), "headers: {up_hdrs}");
    assert_eq!(hdr_map.get("printNow").map(String::as_str), Some("true"), "partial start_immediately dropped! headers: {up_hdrs}");
    assert_eq!(hdr_map.get("levelingBeforePrint").map(String::as_str), Some("false"), "partial bed_leveling reset! headers: {up_hdrs}");
    assert_eq!(hdr_map.get("flowCalibration").map(String::as_str), Some("true"), "headers: {up_hdrs}");
    assert_eq!(hdr_map.get("gcodeToolCnt").map(String::as_str), Some("2"), "headers: {up_hdrs}");
    assert!(hdr_map.contains_key("materialMappings"), "headers: {up_hdrs}");

    let ctrl_payloads: Vec<serde_json::Value> = reqs
        .iter()
        .filter(|(h, _)| h.starts_with("POST /control "))
        .map(|(_, b)| serde_json::from_str(b).unwrap())
        .collect();

    // Exact /control order: nozzle temp, bed temp, speed, z-offset, pause (with real jobID), load_filament (NO preheat temp!)
    assert_eq!(ctrl_payloads.len(), 6, "unexpected control count: {ctrl_payloads:#?}");
    assert_eq!(ctrl_payloads[0]["payload"]["cmd"], "temperatureCtl_cmd");
    assert_eq!(ctrl_payloads[0]["payload"]["args"]["rightNozzle"], 215);
    assert_eq!(ctrl_payloads[1]["payload"]["cmd"], "temperatureCtl_cmd");
    assert_eq!(ctrl_payloads[1]["payload"]["args"]["platform"], 61);
    assert_eq!(ctrl_payloads[2]["payload"]["cmd"], "printerCtl_cmd");
    assert_eq!(ctrl_payloads[2]["payload"]["args"]["speed"], 125);
    assert_eq!(ctrl_payloads[3]["payload"]["cmd"], "printerCtl_cmd");
    assert!((ctrl_payloads[3]["payload"]["args"]["zAxisCompensation"].as_f64().unwrap() - (-0.05)).abs() < 1e-6);
    assert_eq!(ctrl_payloads[4]["payload"]["cmd"], "jobCtl_cmd");
    assert_eq!(ctrl_payloads[4]["payload"]["args"]["jobID"], "JOB-42-XYZ");
    assert_eq!(ctrl_payloads[4]["payload"]["args"]["action"], "pause");
    assert_eq!(ctrl_payloads[5]["payload"]["cmd"], "extrudeCtrl_cmd");
    assert_eq!(ctrl_payloads[5]["payload"]["args"]["axis"], "E");
    assert_eq!(ctrl_payloads[5]["payload"]["args"]["delta"], 40.0);

    // Verify multipart gcodeFile part includes Content-Type: application/octet-stream (FlashNetwork.dll 0x303550 / live v5.2.1)
    let (_, up_body) = reqs
        .iter()
        .find(|(h, _)| h.starts_with("POST /uploadGcode "))
        .unwrap();
    assert!(
        up_body.contains(
            "Content-Disposition: form-data; name=\"gcodeFile\"; filename=\"wire.gcode\"\r\nContent-Type: application/octet-stream\r\n\r\n"
        ),
        "multipart gcodeFile part missing Content-Type: application/octet-stream: {up_body:?}"
    );
}

#[tokio::test]
async fn flashforge_http_first_routing_5key_preservation_and_log_client_type() {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex};

    // Bind a dummy TCP 8899 listener to prove HTTP-capable AD5M Pro NEVER opens it for controls.
    let tcp_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let tcp_port = tcp_listener.local_addr().unwrap().port();
    let tcp_hits = Arc::new(AtomicUsize::new(0));
    let tcp_hits_srv = tcp_hits.clone();
    let tcp_srv = tokio::spawn(async move {
        while let Ok((_s, _)) = tcp_listener.accept().await {
            tcp_hits_srv.fetch_add(1, Ordering::SeqCst);
        }
    });

    let http_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = http_listener.local_addr().unwrap().port();
    let captured: Arc<Mutex<Vec<(String, String)>>> = Arc::new(Mutex::new(Vec::new()));
    let cap_srv = captured.clone();

    let http_srv = tokio::spawn(async move {
        loop {
            let Ok((mut sock, _)) = http_listener.accept().await else {
                break;
            };
            let (hdrs, body) = read_http_request(&mut sock).await;
            let first = hdrs.lines().next().unwrap_or("").to_string();
            cap_srv.lock().unwrap().push((hdrs, body));
            if first.starts_with("POST /detail ") {
                write_json_response(
                    &mut sock,
                    json!({
                        "code": 0,
                        "detail": {
                            "name": "Lab 5M Pro",
                            "status": "printing",
                            "jobID": "JOB-HTTP-1",
                            "platTargetTemp": 65.0,
                            "rightTargetTemp": 210.0,
                            "leftTargetTemp": 0.0,
                            "chamberTargetTemp": 40.0,
                            "zAxisCompensation": -0.12,
                            "printSpeedAdjust": 110,
                            "chamberFanSpeed": 30,
                            "coolingFanSpeed": 80,
                            "coolingFanLeftSpeed": 25
                        }
                    }),
                )
                .await;
            } else {
                write_json_response(&mut sock, json!({ "code": 0, "message": "ok" })).await;
            }
        }
    });

    let (tx, _rx) = mpsc::channel::<Envelope>(16);
    let hub = PrinterHub::new(tx);
    let target = json!({
        "printer_id": "p-ff-http-first",
        "brand": "flashforge",
        "model": "Adventurer5MPro",
        "ip": "127.0.0.1",
        "port": http_port,
        "tcp_port": tcp_port,
        "serial": "SN-5M-HTTP",
        "access_code": "CHECK555"
    });

    for (action, params) in [
        ("set_nozzle_temp", json!({ "extruder_index": 0, "temp_c": 225.0 })),
        ("set_bed_temp", json!({ "temp_c": 70.0 })),
        ("set_fan_speed", json!({ "target": "part_cooling", "percent": 90 })),
        ("home", json!({ "axes": ["X", "Y"] })),
        ("jog", json!({ "axis": "X", "distance_mm": 5.0 })),
        ("pause", json!({})),
        ("set_light", json!({ "on": true })),
        ("trigger_log_upload", json!({ "feedback_id": "FB-123" })),
    ] {
        let r = hub
            .handle_rpc(
                "printer_command",
                Some(json!({ "target": target, "action": action, "params": params })),
            )
            .await;
        assert!(r.ok, "cmd {action} failed: {:?}", r.error);
    }

    hub.close_all().await;
    http_srv.abort();
    tcp_srv.abort();

    assert_eq!(
        tcp_hits.load(Ordering::SeqCst),
        0,
        "HTTP-capable AD5M Pro must NOT open TCP 8899 for controls"
    );

    let reqs = captured.lock().unwrap();
    // Every JSON POST must use exact Title-Case Content-Type:application/json (no space)
    for (hdrs, _) in reqs.iter() {
        assert!(
            hdrs.contains("\r\nContent-Type:application/json\r\n")
                || hdrs.ends_with("\r\nContent-Type:application/json"),
            "missing exact Content-Type:application/json header:\n{hdrs}"
        );
    }

    let detail_body = reqs
        .iter()
        .find(|(h, _)| h.starts_with("POST /detail "))
        .map(|(_, b)| b.as_str())
        .expect("missing /detail");
    assert_eq!(
        detail_body,
        r#"{"serialNumber":"SN-5M-HTTP","checkCode":"CHECK555"}"#
    );

    let ctrl_bodies: Vec<&str> = reqs
        .iter()
        .filter(|(h, _)| h.starts_with("POST /control "))
        .map(|(_, b)| b.as_str())
        .collect();
    assert_eq!(ctrl_bodies.len(), 8, "bodies: {ctrl_bodies:#?}");

    // 1. set_nozzle_temp preserves untouched platform/left/chamber from live /detail, exact key order
    assert_eq!(
        ctrl_bodies[0],
        r#"{"serialNumber":"SN-5M-HTTP","checkCode":"CHECK555","payload":{"cmd":"temperatureCtl_cmd","args":{"platform":65,"rightNozzle":225,"leftNozzle":0,"chamber":40,"nozzles":[]}}}"#
    );
    // 2. set_bed_temp preserves rightNozzle=225 from updated cache
    assert_eq!(
        ctrl_bodies[1],
        r#"{"serialNumber":"SN-5M-HTTP","checkCode":"CHECK555","payload":{"cmd":"temperatureCtl_cmd","args":{"platform":70,"rightNozzle":225,"leftNozzle":0,"chamber":40,"nozzles":[]}}}"#
    );
    // 3. set_fan_speed(part_cooling) preserves zAxisCompensation, speed, chamberFan, coolingLeftFan
    assert_eq!(
        ctrl_bodies[2],
        r#"{"serialNumber":"SN-5M-HTTP","checkCode":"CHECK555","payload":{"cmd":"printerCtl_cmd","args":{"zAxisCompensation":-0.12,"speed":110,"chamberFan":30,"coolingFan":90,"coolingLeftFan":25}}}"#
    );
    // 4. home, jog, pause (real jobID), light, trigger_log_upload (defaults clientType="pc")
    assert!(ctrl_bodies[3].contains(r#""cmd":"homingCtrl_cmd","args":{}"#));
    assert!(ctrl_bodies[4].contains(r#""cmd":"moveCtrl_cmd","args":{"axis":"X","delta":5.0}"#));
    assert_eq!(
        ctrl_bodies[5],
        r#"{"serialNumber":"SN-5M-HTTP","checkCode":"CHECK555","payload":{"cmd":"jobCtl_cmd","args":{"jobID":"JOB-HTTP-1","action":"pause"}}}"#
    );
    assert!(ctrl_bodies[6].contains(r#""cmd":"lightControl_cmd","args":{"status":"open"}"#));
    assert!(
        ctrl_bodies[7].contains(r#""cmd":"upload_log_cmd""#)
            && ctrl_bodies[7].contains(r#""clientType":"pc""#),
        "expected default clientType 'pc', got: {}",
        ctrl_bodies[7]
    );
}

#[test]
fn bambu_split_print_options_extrusion_cali_led_pair_and_checked_ranges() {
    use infoflow_agent::printers::{build_bambu_command_payload, build_bambu_command_payloads};

    // 1. ledctrl emits unconditional chamber_light + chamber_light2 pair when node omitted
    let mut seq = 20000u64;
    let mut next = || {
        let s = seq;
        seq += 1;
        s
    };
    let pair = build_bambu_command_payloads("ledctrl", &json!({ "mode": "on" }), &mut next).unwrap();
    assert_eq!(pair.len(), 2);
    assert_eq!(pair[0]["system"]["led_node"], "chamber_light");
    assert_eq!(pair[0]["system"]["sequence_id"], "20000");
    assert_eq!(pair[1]["system"]["led_node"], "chamber_light2");
    assert_eq!(pair[1]["system"]["sequence_id"], "20001");

    // Explicit node emits single ledctrl
    let single = build_bambu_command_payloads(
        "ledctrl",
        &json!({ "node": "work_light", "mode": "off" }),
        &mut next,
    )
    .unwrap();
    assert_eq!(single.len(), 1);
    assert_eq!(single[0]["system"]["led_node"], "work_light");

    // 2. set_print_options splits into separate single-option MQTT messages
    let opts = build_bambu_command_payloads(
        "set_print_options",
        &json!({
            "auto_recovery": true,
            "option": 2,
            "auto_switch_filament": true,
            "sound_enable": false,
            "filament_tangle_detect": true,
            "air_purification": 2,
            "air_print_detect": true,
            "air_printing_detection": false,
            "nozzle_blob_detect": true,
            "nozzle_blob_detect_v2": 1
        }),
        &mut next,
    )
    .unwrap();
    assert_eq!(opts.len(), 9, "expected 9 split print_option msgs, got: {opts:#?}");
    assert!(opts.iter().any(|m| m["print"]["option"] == 2 && m["print"]["auto_recovery"] == true));
    assert!(opts.iter().any(|m| m["print"]["auto_switch_filament"] == true));
    assert!(opts.iter().any(|m| m["print"]["sound_enable"] == false));
    assert!(opts.iter().any(|m| m["print"]["filament_tangle_detect"] == true));
    assert!(opts.iter().any(|m| m["print"]["air_purification"] == 2));
    assert!(opts.iter().any(|m| m["print"]["air_print_detect"] == true));
    assert!(opts.iter().any(|m| m["print"]["air_printing_detection"] == false));
    assert!(opts.iter().any(|m| m["print"]["nozzle_blob_detect"] == true));
    assert!(opts.iter().any(|m| m["print"]["nozzle_blob_detect_v2"] == 1));
    for m in &opts {
        assert_eq!(m["print"]["command"], "print_option");
    }

    // 3. extrusion_cali_* exact schemas + "%f" strings
    let ec_get = build_bambu_command_payload(
        "extrusion_cali_get",
        &json!({
            "filament_id": "GFA00",
            "extruder_id": 1,
            "nozzle_id": "HS00",
            "nozzle_diameter": 0.4,
            "nozzle_pos": 0,
            "nozzle_sn": "SN-NOZ-1"
        }),
        20020,
    )
    .unwrap();
    assert_eq!(
        ec_get,
        json!({
            "print": {
                "sequence_id": "20020",
                "command": "extrusion_cali_get",
                "filament_id": "GFA00",
                "extruder_id": 1,
                "nozzle_id": "HS00",
                "nozzle_diameter": "0.4",
                "nozzle_pos": 0,
                "nozzle_sn": "SN-NOZ-1"
            }
        })
    );

    let ec_res = build_bambu_command_payload(
        "extrusion_cali_get_result",
        &json!({ "nozzle_diameter": 0.6 }),
        20021,
    )
    .unwrap();
    assert_eq!(
        ec_res,
        json!({
            "print": {
                "sequence_id": "20021",
                "command": "extrusion_cali_get_result",
                "nozzle_diameter": "0.6"
            }
        })
    );

    let ec_sel = build_bambu_command_payload(
        "extrusion_cali_sel",
        &json!({
            "tray_id": 5,
            "cali_idx": 3,
            "filament_id": "GFA00",
            "nozzle_pos": 1,
            "nozzle_sn": "SN-NOZ-2",
            "nozzle_diameter": 0.4
        }),
        20022,
    )
    .unwrap();
    assert_eq!(ec_sel["print"]["ams_id"], 1);
    assert_eq!(ec_sel["print"]["slot_id"], 1);
    assert_eq!(ec_sel["print"]["filament_id"], "GFA00");
    assert_eq!(ec_sel["print"]["nozzle_sn"], "SN-NOZ-2");
    assert_eq!(ec_sel["print"]["nozzle_diameter"], "0.4");

    let ec_multi = build_bambu_command_payload(
        "extrusion_cali_set",
        &json!({
            "nozzle_diameter": 0.4,
            "filaments": [{
                "tray_id": 0,
                "cali_idx": 1,
                "filament_id": "GFA00",
                "k_value": 0.025
            }]
        }),
        20023,
    )
    .unwrap();
    assert_eq!(ec_multi["print"]["command"], "extrusion_cali_set");
    assert_eq!(ec_multi["print"]["nozzle_diameter"], "0.4");
    assert_eq!(ec_multi["print"]["filaments"][0]["k_value"], "0.025000");
    assert_eq!(ec_multi["print"]["filaments"][0]["n_coef"], "0.0");

    let ec_legacy = build_bambu_command_payload(
        "extrusion_cali_set",
        &json!({
            "tray_id": 1,
            "k_value": 0.02,
            "n_coef": 1.4,
            "bed_temp": 60,
            "nozzle_temp": 220,
            "max_volumetric_speed": 21.0
        }),
        20024,
    )
    .unwrap();
    assert_eq!(ec_legacy["print"]["bed_temp"], 60);
    assert_eq!(ec_legacy["print"]["nozzle_temp"], 220);

    // 4. Checked integer ranges reject out-of-range / negative values instead of wrapping
    assert!(build_bambu_command_payload("ams_filament_drying", &json!({ "ams_id": 300 }), 1).is_err());
    assert!(build_bambu_command_payload("ams_filament_drying", &json!({ "ams_id": -1 }), 1).is_err());
    assert!(build_bambu_command_payload("ams_filament_drying", &json!({ "temp": 70000 }), 1).is_err());
    assert!(build_bambu_command_payload("ams_filament_drying", &json!({ "duration": -5 }), 1).is_err());
    assert!(build_bambu_command_payload("set_ams_filament", &json!({ "tray_id": 256 }), 1).is_err());
    assert!(build_bambu_command_payload("ams_change_filament", &json!({ "slot_id": 999 }), 1).is_err());
    assert!(build_bambu_command_payload("set_speed_level", &json!({ "level": 300 }), 1).is_err());
}
