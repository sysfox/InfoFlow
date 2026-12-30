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

    let server = tokio::spawn(async move {
        for _ in 0..10 {
            let Ok((mut sock, _)) = listener.accept().await else {
                break;
            };
            let (hdrs, body) = read_http_request(&mut sock).await;
            let first = hdrs.lines().next().unwrap_or("");
            if first.starts_with("POST /product ") {
                write_json_response(&mut sock, json!({ "code": 0, "product": { "nozzleCnt": 1 } }))
                    .await;
            } else if first.starts_with("POST /detail ") {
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
    let _ = server.await;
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
    let hub = PrinterHub::new(tx);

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

    // 3. Bambu Cloud mock
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let srv = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let _ = read_http_request(&mut sock).await;
        write_json_response(
            &mut sock,
            json!({ "devices": [{ "dev_id": "01S123", "name": "Office P1S", "online": true }] }),
        )
        .await;
    });
    let cloud = hub
        .handle_rpc(
            "printer_cloud_bambu",
            Some(json!({
                "action": "get_bound_devices",
                "base_url": format!("http://127.0.0.1:{port}"),
                "token": "tok_demo"
            })),
        )
        .await;
    assert!(cloud.ok, "cloud failed: {:?}", cloud.error);
    assert_eq!(cloud.payload.unwrap()["devices"][0]["dev_id"], "01S123");
    let _ = srv.await;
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
