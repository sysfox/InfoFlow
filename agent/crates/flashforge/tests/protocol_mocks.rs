use std::net::{IpAddr, Ipv4Addr};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use flashforge::http_api::HttpApiClient;
use flashforge::legacy_tcp::{
    LegacyTcpClient, CHUNK_SIZE, HEADER_SIZE, M661_ENTRY_MAGIC, M661_LIST_MAGIC, M662_THUMB_MAGIC,
    PACKET_MAGIC,
};
use flashforge::models::{FlashForgeModel, MaterialMapping};
use flashforge::{
    FlashForgeClient, MjpegCameraClient, CLOUD_ACCEPT_LANGUAGE, CLOUD_CLIENT_TYPE, CLOUD_USER_AGENT,
};
use printer_core::{Axis, CameraClient, FanTarget, PrintOptions, PrinterClient, PrinterError};
use serde_json::{json, Value};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};

async fn read_raw_http_req(sock: &mut TcpStream) -> (Vec<u8>, Vec<u8>) {
    let mut req = Vec::new();
    let mut tmp = [0u8; 4096];
    let pos = loop {
        let n = sock.read(&mut tmp).await.unwrap();
        if n == 0 {
            panic!("connection closed before headers completed");
        }
        req.extend_from_slice(&tmp[..n]);
        if let Some(p) = req.windows(4).position(|w| w == b"\r\n\r\n") {
            break p;
        }
    };
    let hdrs = String::from_utf8_lossy(&req[..pos]).to_string();
    let cl = hdrs
        .lines()
        .find_map(|l| {
            let (k, v) = l.split_once(':')?;
            k.eq_ignore_ascii_case("content-length")
                .then(|| v.trim().parse::<usize>().ok())
                .flatten()
        })
        .unwrap_or(0);
    while req.len() < pos + 4 + cl {
        let n = sock.read(&mut tmp).await.unwrap();
        if n == 0 {
            break;
        }
        req.extend_from_slice(&tmp[..n]);
    }
    let body = req.split_off(pos + 4);
    req.truncate(pos);
    (req, body)
}

async fn read_http_req(sock: &mut TcpStream) -> String {
    let (head, body) = read_raw_http_req(sock).await;
    format!(
        "{}\r\n\r\n{}",
        String::from_utf8_lossy(&head),
        String::from_utf8_lossy(&body)
    )
}

async fn read_http_raw_json(sock: &mut TcpStream) -> (String, String) {
    let (head, body) = read_raw_http_req(sock).await;
    (
        String::from_utf8_lossy(&head).into_owned(),
        String::from_utf8(body).expect("UTF-8 JSON body"),
    )
}

fn assert_exact_json_headers(head: &str, expected_path: &str) {
    let lines: Vec<&str> = head.split("\r\n").collect();
    assert_eq!(lines[0], format!("POST {expected_path} HTTP/1.1"));
    assert!(lines[1].starts_with("Host: "), "expected Host line: {head}");
    assert_eq!(lines[2], "Accept: */*", "expected Accept: */* line: {head}");
    assert_eq!(
        lines[3], "Content-Type:application/json",
        "expected Content-Type:application/json line: {head}"
    );
    assert!(
        lines[4].starts_with("Content-Length: "),
        "expected Content-Length line: {head}"
    );
    assert_eq!(lines.len(), 5, "unexpected extra header (e.g. Connection: close):\n{head}");
}

async fn send_json_ok(sock: &mut TcpStream, body: Value) {
    let text = body.to_string();
    let resp = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{text}",
        text.len()
    );
    sock.write_all(resp.as_bytes()).await.unwrap();
}

#[tokio::test]
async fn mock_legacy_tcp_8899_session_and_binary_upload() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = vec![0u8; 8192];

        // 1. M601 S1
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M601 S1"));
        sock.write_all(b"CMD M601 Received.\r\nControl Success V2.1.\r\nok\r\n")
            .await
            .unwrap();

        // 2. M105
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M105"));
        sock.write_all(b"CMD M105 Received.\r\nT0:200.0/210.0 B:60.0/60.0\r\nok\r\n")
            .await
            .unwrap();

        // 3. M28
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M28 17 0:/user/test.gx"));
        sock.write_all(b"CMD M28 Received.\r\nWriting to file\r\nok\r\n")
            .await
            .unwrap();

        // 4. Framed binary packet (16 + 4096 = 4112 bytes)
        let mut pkt = vec![0u8; HEADER_SIZE + CHUNK_SIZE];
        sock.read_exact(&mut pkt).await.unwrap();
        assert_eq!(&pkt[0..4], &PACKET_MAGIC);
        assert_eq!(u32::from_be_bytes(pkt[4..8].try_into().unwrap()), 0);
        assert_eq!(u32::from_be_bytes(pkt[8..12].try_into().unwrap()), 17);
        let expected = b"G28\nM104 S200\nG1\n";
        let crc = crc32fast::hash(expected);
        assert_eq!(u32::from_be_bytes(pkt[12..16].try_into().unwrap()), crc);
        assert_eq!(&pkt[16..33], expected);
        sock.write_all(b"N0 ok\r\n").await.unwrap();

        // 5. M29
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M29"));
        sock.write_all(b"CMD M29 Received.\r\nDone saving file.\r\nok\r\n")
            .await
            .unwrap();

        // 6. M602
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M602"));
        sock.write_all(b"CMD M602 Received.\r\nControl Release.\r\nok\r\n")
            .await
            .unwrap();
    });

    let client = LegacyTcpClient::new(addr);
    client.connect().await.unwrap();
    let temps = client.temperatures().await.unwrap();
    assert!((temps.nozzles[0].target - 210.0).abs() < 0.01);
    client
        .upload_file("test.gx", b"G28\nM104 S200\nG1\n")
        .await
        .unwrap();
    client.disconnect().await.unwrap();
    server.await.unwrap();
}

#[tokio::test]
async fn legacy_tcp_m601_rejects_control_failed_busy_and_non_ok() {
    for (reply, expect_conn_on_eof) in [
        (b"CMD M601 Received.\r\nControl failed.\r\nok\r\n".as_slice(), false),
        (b"CMD M601 Received.\r\nPrinter busy\r\nok\r\n".as_slice(), false),
        (b"CMD M601 Received.\r\nAccess denied\r\nok\r\n".as_slice(), false),
        (b"CMD M601 Received.\r\n\r\n".as_slice(), true),
    ] {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut buf = [0u8; 256];
            let _ = sock.read(&mut buf).await.unwrap();
            sock.write_all(reply).await.unwrap();
        });

        let client = LegacyTcpClient::new(addr).with_timeout(std::time::Duration::from_millis(500));
        let err = client.connect().await.unwrap_err();
        if expect_conn_on_eof {
            assert!(
                matches!(err, PrinterError::Connection(_) | PrinterError::Rejected(_)),
                "expected Connection or Rejected for {:?}, got {err:?}",
                String::from_utf8_lossy(reply)
            );
        } else {
            assert!(
                matches!(err, PrinterError::Rejected(_)),
                "expected Rejected for {:?}, got {err:?}",
                String::from_utf8_lossy(reply)
            );
        }
        server.await.unwrap();
    }
}

#[tokio::test]
async fn legacy_tcp_m662_handles_embedded_ok_bytes_and_strips_framing() {
    let mut png = Vec::new();
    png.extend_from_slice(b"\x89PNG\r\n\x1a\n");
    png.extend_from_slice(b"chunk\nok\r\r\nok\rmore-binary-data");
    png.extend_from_slice(b"IEND\xaeB`\x82");
    let expected_png = png.clone();

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = [0u8; 256];
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M601 Received.\r\nControl Success V2.1.\r\nok\r\n")
            .await
            .unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M662 0:/user/benchy.gx"));

        let mut framed = b"CMD M662 Received.\r\n".to_vec();
        framed.extend_from_slice(&png);
        framed.extend_from_slice(b"\r\nok\r\n");
        let split = framed.windows(4).position(|w| w == b"\nok\r").unwrap() + 4;
        sock.write_all(&framed[..split]).await.unwrap();
        sock.flush().await.unwrap();
        tokio::time::sleep(std::time::Duration::from_millis(20)).await;
        sock.write_all(&framed[split..]).await.unwrap();
        sock.flush().await.unwrap();
    });

    let client = LegacyTcpClient::new(addr);
    client.connect().await.unwrap();
    let got = client.fetch_thumbnail("benchy.gx").await.unwrap();
    assert_eq!(got, expected_png);
    server.await.unwrap();
}

#[tokio::test]
async fn legacy_tcp_m661_and_m662_match_live_v521_binary_wire() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();

    let cjk_path = "/data/垫.3mf";
    assert_eq!(cjk_path.len(), 13);
    let ascii_path = "/data/rpi3b_v2_bottom_cool_sd_fixed.3mf";

    let mut png = Vec::new();
    png.extend_from_slice(b"\x89PNG\r\n\x1a\n");
    png.extend_from_slice(b"FAKE-512x512-IHDR-\nok\r-DATA");
    png.extend_from_slice(b"IEND\xaeB`\x82");
    let expected_png = png.clone();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = [0u8; 512];

        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M601 Received.\r\nControl Success V2.1.\r\nok\r\n")
            .await
            .unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(&buf[..n], b"~M661\r\n");
        sock.write_all(b"CMD M661 Received.\r\nok\r\n")
            .await
            .unwrap();
        sock.flush().await.unwrap();
        tokio::time::sleep(std::time::Duration::from_millis(15)).await;

        let mut list_frame = Vec::new();
        list_frame.extend_from_slice(&M661_LIST_MAGIC);
        list_frame.extend_from_slice(&2u32.to_be_bytes());
        for p in [ascii_path, cjk_path] {
            list_frame.extend_from_slice(&M661_ENTRY_MAGIC);
            list_frame.extend_from_slice(&(p.len() as u32).to_be_bytes());
            list_frame.extend_from_slice(p.as_bytes());
        }
        sock.write_all(&list_frame).await.unwrap();
        sock.flush().await.unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(
            String::from_utf8_lossy(&buf[..n]),
            format!("~M662 {ascii_path}\r\n")
        );
        sock.write_all(b"CMD M662 Received.\r\nok\r\n")
            .await
            .unwrap();
        sock.flush().await.unwrap();
        tokio::time::sleep(std::time::Duration::from_millis(15)).await;

        let mut thumb_frame = Vec::new();
        thumb_frame.extend_from_slice(&M662_THUMB_MAGIC);
        thumb_frame.extend_from_slice(&(png.len() as u32).to_be_bytes());
        thumb_frame.extend_from_slice(&png);
        sock.write_all(&thumb_frame).await.unwrap();
        sock.flush().await.unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(
            String::from_utf8_lossy(&buf[..n]),
            "~M662 /user/missing.3mf\r\n"
        );
        sock.write_all(b"CMD M662 Received.\r\nFile not exists\r\n")
            .await
            .unwrap();
        sock.flush().await.unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(&buf[..n], b"~M602\r\n");
        sock.write_all(b"CMD M602 Received.\r\nControl Release.\r\nok\r\n")
            .await
            .unwrap();
    });

    let client = LegacyTcpClient::new(addr).with_timeout(std::time::Duration::from_secs(2));
    client.connect().await.unwrap();

    let files = client.list_files().await.unwrap();
    assert_eq!(files.len(), 2);
    assert_eq!(files[0].path, ascii_path);
    assert_eq!(files[0].name, "rpi3b_v2_bottom_cool_sd_fixed.3mf");
    assert_eq!(files[1].path, cjk_path);
    assert_eq!(files[1].name, "垫.3mf");

    let thumb = client.fetch_thumbnail(&files[0].path).await.unwrap();
    assert_eq!(thumb, expected_png);

    let start = std::time::Instant::now();
    let err = client.fetch_thumbnail("/user/missing.3mf").await.unwrap_err();
    assert!(
        matches!(err, PrinterError::Rejected(_)),
        "expected Rejected for File not exists, got {err:?}"
    );
    assert!(start.elapsed() < std::time::Duration::from_millis(500));

    client.disconnect().await.unwrap();
    server.await.unwrap();
}

#[tokio::test]
async fn upload_gcode_chunked_response_ignores_embedded_zero_crlf_crlf() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let _ = read_raw_http_req(&mut sock).await;
        let part1 = b"{\"code\":0,\"msg\":\"0\r\n\r\n";
        let part2 = b"done\"}";
        let head = "HTTP/1.1 200 OK\r\nContent-Type: appliation/json\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n";
        sock.write_all(head.as_bytes()).await.unwrap();
        sock.write_all(format!("{:x}\r\n", part1.len()).as_bytes())
            .await
            .unwrap();
        sock.write_all(part1).await.unwrap();
        sock.write_all(b"\r\n").await.unwrap();
        sock.flush().await.unwrap();
        tokio::time::sleep(std::time::Duration::from_millis(20)).await;
        sock.write_all(format!("{:x}\r\n", part2.len()).as_bytes())
            .await
            .unwrap();
        sock.write_all(part2).await.unwrap();
        sock.write_all(b"\r\n0\r\n\r\n").await.unwrap();
        sock.flush().await.unwrap();
    });

    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN", "CC").unwrap();
    let res = cli
        .upload_gcode("a.gcode", b"G28\n", &PrintOptions::default(), None)
        .await;
    match res {
        Err(PrinterError::Serialization(_)) => {}
        other => panic!("expected full chunked decode followed by JSON error, got {other:?}"),
    }
    server.await.unwrap();
}

#[tokio::test]
async fn load_and_unload_filament_reject_non_finite_length() {
    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 8898, "SN", "CC").unwrap();
    assert!(cli.load_filament(220, f32::NAN).await.is_err());
    assert!(cli.load_filament(220, f32::INFINITY).await.is_err());
    assert!(cli.unload_filament(220, f32::NEG_INFINITY).await.is_err());
}

#[tokio::test]
async fn raw_wire_upload_gcode_matches_flashnetwork_verbatim() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let payload = b"G28\nM105\nG0 X10\n";
    let mappings = vec![
        MaterialMapping {
            tool_id: 0,
            slot_id: 2,
            material_name: "PLA".into(),
            tool_material_color: "#F72224".into(),
            slot_material_color: "#F72224".into(),
        },
        MaterialMapping {
            tool_id: 1,
            slot_id: 4,
            material_name: "PETG".into(),
            tool_material_color: "#00FF00".into(),
            slot_material_color: "#00FF00".into(),
        },
    ];
    let mappings_expected = mappings.clone();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        // Small uploads (< 1 MiB) omit `Expect: 100-continue` (matching Flash Studio 1.7.24).
        let mut head_bytes = Vec::new();
        let mut tmp = [0u8; 4096];
        let hdr_end = loop {
            let n = sock.read(&mut tmp).await.unwrap();
            assert!(n > 0, "closed before headers");
            head_bytes.extend_from_slice(&tmp[..n]);
            if let Some(p) = head_bytes.windows(4).position(|w| w == b"\r\n\r\n") {
                break p;
            }
        };
        let head = String::from_utf8(head_bytes[..hdr_end].to_vec()).unwrap();
        let lines: Vec<&str> = head.split("\r\n").collect();
        assert_eq!(lines.len(), 16, "expected exact 16 lines (incl. request line, no Expect):\n{head}");
        assert_eq!(lines[0], "POST /uploadGcode HTTP/1.1");
        assert!(lines[1].starts_with("Host: "));
        assert_eq!(lines[2], "Accept: */*");
        assert_eq!(lines[3], "serialNumber:SN-TEST");
        assert_eq!(lines[4], "checkCode:CC-TEST");
        assert_eq!(lines[5], format!("fileSize:{}", payload.len()));
        assert_eq!(lines[6], "printNow:true");
        assert_eq!(lines[7], "levelingBeforePrint:false");
        assert_eq!(lines[8], "flowCalibration:true");
        assert_eq!(lines[9], "firstLayerInspection:false");
        assert_eq!(lines[10], "timeLapseVideo:true");
        assert_eq!(lines[11], "useMatlStation:true");
        assert_eq!(lines[12], "gcodeToolCnt:4");
        let b64_val = lines[13].strip_prefix("materialMappings:").expect("materialMappings:");
        let decoded: Vec<MaterialMapping> =
            serde_json::from_slice(&BASE64.decode(b64_val).unwrap()).unwrap();
        assert_eq!(decoded, mappings_expected);
        let cl: usize = lines[14]
            .strip_prefix("Content-Length: ")
            .expect("Content-Length before Content-Type")
            .parse()
            .unwrap();
        let boundary = lines[15]
            .strip_prefix("Content-Type: multipart/form-data; boundary=")
            .expect("Content-Type multipart header");
        assert!(
            boundary.starts_with("------------------------") && boundary.len() == 46,
            "unexpected libcurl-style boundary: {boundary}"
        );
        assert!(!head.contains("Expect:"), "small upload must omit Expect header:\n{head}");

        let mut raw_body = head_bytes.split_off(hdr_end + 4);
        while raw_body.len() < cl {
            let n = sock.read(&mut tmp).await.unwrap();
            if n == 0 {
                break;
            }
            raw_body.extend_from_slice(&tmp[..n]);
        }

        // Match libcurl default part Content-Type (0x303550) for `.gcode`/`.3mf`/`.gx`.
        let body_str = String::from_utf8_lossy(&raw_body);
        assert!(
            body_str.contains(
                "Content-Disposition: form-data; name=\"gcodeFile\"; filename=\"demo.gcode\"\r\nContent-Type: application/octet-stream\r\n\r\n"
            ),
            "expected gcodeFile part with Content-Type: application/octet-stream: {body_str}"
        );
        assert!(raw_body.windows(payload.len()).any(|w| w == payload));

        send_json_ok(&mut sock, json!({ "code": 0, "message": "Success" })).await;
    });

    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN-TEST", "CC-TEST")
        .unwrap();
    let opts = PrintOptions {
        start_immediately: true,
        bed_leveling: false,
        flow_calibration: true,
        first_layer_inspection: false,
        timelapse: true,
        use_material_system: true,
        ..Default::default()
    };
    cli.upload_gcode_with_tool_count(
        "nested/dir/demo.gcode",
        payload,
        &opts,
        Some(&mappings),
        Some(4),
    )
    .await
    .unwrap();
    server.await.unwrap();
}

#[tokio::test]
async fn upload_gcode_defaults_tool_cnt_0_and_handles_early_200_busy_on_expect_continue() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut head_bytes = Vec::new();
        let mut tmp = [0u8; 4096];
        let hdr_end = loop {
            let n = sock.read(&mut tmp).await.unwrap();
            head_bytes.extend_from_slice(&tmp[..n]);
            if let Some(p) = head_bytes.windows(4).position(|w| w == b"\r\n\r\n") {
                break p;
            }
        };
        let head = String::from_utf8(head_bytes[..hdr_end].to_vec()).unwrap();
        assert!(head.contains("\r\ngcodeToolCnt:0\r\n"), "expected gcodeToolCnt:0:\n{head}");
        assert!(head.contains("\r\nmaterialMappings:W10=\r\n"), "expected W10=:\n{head}");
        assert!(head.contains("\r\nExpect: 100-continue"));

        // Reply immediately with HTTP 200 code=2 Printer is busy (without 100 Continue).
        send_json_ok(&mut sock, json!({ "code": 2, "message": "Printer is busy" })).await;
    });

    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN", "CC").unwrap();
    // Large upload (>= 1 MiB) emits `Expect: 100-continue` and handles early 200 busy.
    let large_payload = vec![b' '; 1024 * 1024];
    let err = cli
        .upload_gcode("busy.gcode", &large_payload, &PrintOptions::default(), None)
        .await
        .unwrap_err();
    match err {
        PrinterError::Rejected(msg) => assert!(msg.contains("Printer is busy"), "got {msg}"),
        other => panic!("expected Rejected(Printer is busy), got {other:?}"),
    }
    server.await.unwrap();
}

#[tokio::test]
async fn get_current_thumbnail_matches_captured_get_thum_wire() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let bmp: Vec<u8> = vec![b'B', b'M', 0x36, 0x00, 0x0C, 0x00, 0xFF, 0xFE, 0x80, 0x00];
    let bmp_expected = bmp.clone();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let (raw_head, _) = read_raw_http_req(&mut sock).await;
        let head = String::from_utf8(raw_head).unwrap();
        let lines: Vec<&str> = head.split("\r\n").collect();
        assert_eq!(lines.len(), 4, "unexpected GET /getThum headers:\n{head}");
        assert_eq!(lines[0], "GET /getThum HTTP/1.1");
        assert!(lines[1].starts_with("Host: "));
        assert_eq!(lines[2], "Accept: */*");
        assert_eq!(lines[3], "Accept-Encoding: identity");

        let resp_hdr = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: image/bmp\r\nContent-Length: {}\r\n\r\n",
            bmp.len()
        );
        sock.write_all(resp_hdr.as_bytes()).await.unwrap();
        sock.write_all(&bmp).await.unwrap();
    });

    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN", "CC").unwrap();
    let got = cli.get_current_thumbnail().await.unwrap();
    assert_eq!(got, bmp_expected);
    server.await.unwrap();
}

#[tokio::test]
async fn raw_wire_exact_json_key_order_content_type_and_full_5_key_preservation() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. POST /product
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/product");
        assert_eq!(b, r#"{"serialNumber":"SN-CTL","checkCode":"CC-CTL"}"#);
        send_json_ok(&mut s, json!({ "code": 0, "product": { "nozzleCnt": 1 } })).await;

        // 2. POST /detail (seeds active heaters/fans/speed/zOffset/jobID/circulation)
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/detail");
        assert_eq!(b, r#"{"serialNumber":"SN-CTL","checkCode":"CC-CTL"}"#);
        send_json_ok(
            &mut s,
            json!({
                "code": 0,
                "detail": {
                    "status": "printing",
                    "jobID": "JOB-98765",
                    "platTargetTemp": 60.0,
                    "rightTargetTemp": 210.0,
                    "leftTargetTemp": 195.0,
                    "chamberTargetTemp": 40.0,
                    "zAxisCompensation": -0.05,
                    "printSpeedAdjust": 110,
                    "chamberFanSpeed": 25,
                    "coolingFanSpeed": 70,
                    "coolingFanLeftSpeed": 35,
                    "internalFanStatus": "close",
                    "externalFanStatus": "open",
                    "matlStationInfo": {
                        "slotInfos": [
                            {
                                "slotId": 2,
                                "hasFilament": true,
                                "materialName": "PLA",
                                "materialColor": "#112233"
                            }
                        ]
                    }
                }
            }),
        )
        .await;

        // 3. POST /gcodeList
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/gcodeList");
        assert_eq!(b, r#"{"serialNumber":"SN-CTL","checkCode":"CC-CTL"}"#);
        send_json_ok(&mut s, json!({ "code": 0, "gcodeList": [] })).await;

        // 4. POST /gcodeThumb
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/gcodeThumb");
        assert_eq!(
            b,
            r#"{"serialNumber":"SN-CTL","checkCode":"CC-CTL","fileName":"benchy.gcode"}"#
        );
        send_json_ok(&mut s, json!({ "code": 0, "imageData": BASE64.encode(b"PNG") })).await;

        // 5. All POST /control commands — exact Boost.JSON byte-for-byte payload order!
        let expected: Vec<(&str, &str)> = vec![
            ("jobCtl_cmd", r#"{"jobID":"JOB-98765","action":"pause"}"#),
            ("jobCtl_cmd", r#"{"jobID":"JOB-EXPLICIT","action":"continue"}"#),
            ("lightControl_cmd", r#"{"status":"open"}"#),
            ("circulateCtl_cmd", r#"{"internal":"open","external":"open"}"#),
            ("circulateCtl_cmd", r#"{"internal":"open","external":"close"}"#),
            ("clearFan_cmd", r#"{"status":"open"}"#),
            ("streamCtrl_cmd", r#"{"action":"close"}"#),
            // Full 5-key temperatureCtl_cmd preserving untouched targets from /detail & previous calls:
            ("temperatureCtl_cmd", r#"{"platform":60,"rightNozzle":215,"leftNozzle":195,"chamber":40,"nozzles":[]}"#),
            ("temperatureCtl_cmd", r#"{"platform":60,"rightNozzle":215,"leftNozzle":200,"chamber":40,"nozzles":[]}"#),
            ("temperatureCtl_cmd", r#"{"platform":65,"rightNozzle":215,"leftNozzle":200,"chamber":40,"nozzles":[]}"#),
            ("temperatureCtl_cmd", r#"{"platform":65,"rightNozzle":215,"leftNozzle":200,"chamber":45,"nozzles":[]}"#),
            // Full 5-key printerCtl_cmd preserving untouched fields from /detail & previous calls:
            ("printerCtl_cmd", r#"{"zAxisCompensation":-0.05,"speed":120,"chamberFan":25,"coolingFan":70,"coolingLeftFan":35}"#),
            ("printerCtl_cmd", r#"{"zAxisCompensation":-0.125,"speed":120,"chamberFan":25,"coolingFan":70,"coolingLeftFan":35}"#),
            ("printerCtl_cmd", r#"{"zAxisCompensation":-0.125,"speed":120,"chamberFan":55,"coolingFan":70,"coolingLeftFan":35}"#),
            ("printerCtl_cmd", r#"{"zAxisCompensation":-0.125,"speed":120,"chamberFan":55,"coolingFan":80,"coolingLeftFan":35}"#),
            ("printerCtl_cmd", r#"{"zAxisCompensation":-0.125,"speed":120,"chamberFan":55,"coolingFan":80,"coolingLeftFan":30}"#),
            ("homingCtrl_cmd", r#"{}"#),
            ("moveCtrl_cmd", r#"{"axis":"X","delta":12.345}"#),
            ("extrudeCtrl_cmd", r#"{"axis":"E","delta":-4.5}"#),
            ("extrudeCtrl_cmd", r#"{"axis":"E","delta":50.0}"#),
            ("extrudeCtrl_cmd", r#"{"axis":"E","delta":-25.0}"#),
            ("firstLayerDetectControl_cmd", r#"{"action":"open"}"#),
            ("plateDetectControl_cmd", r#"{"action":"close"}"#),
            ("ms_cmd", r#"{"slot":2,"action":"load"}"#),
            ("ms_cmd", r#"{"slot":2,"action":"unload"}"#),
            ("msConfig_cmd", r##"{"slot":1,"mt":"PLA","rgb":"#FFFFFF"}"##),
            ("ipdMs_cmd", r#"{"action":"purge"}"#),
            ("ipdMsConfig_cmd", r##"{"mt":"ABS","rgb":"#000000"}"##),
            ("stateCtrl_cmd", r#"{"action":"setClearPlatform"}"#),
            ("errorCodeCtrl_cmd", r#"{"action":"clearErrorCode","errorCode":"E101"}"#),
        ];

        for (cmd, args_json) in expected {
            let (mut s, _) = listener.accept().await.unwrap();
            let (h, b) = read_http_raw_json(&mut s).await;
            assert_exact_json_headers(&h, "/control");
            let want = format!(
                r#"{{"serialNumber":"SN-CTL","checkCode":"CC-CTL","payload":{{"cmd":"{cmd}","args":{args_json}}}}}"#
            );
            assert_eq!(b, want, "raw JSON byte mismatch for {cmd}");
            send_json_ok(&mut s, json!({ "code": 0 })).await;
        }

        // 6. POST /notifyWanBind (no checkCode, serialNumber not overwritten)
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/notifyWanBind");
        assert_eq!(b, r#"{"serialNumber":"SN-CTL","bindStatus":1}"#);
        send_json_ok(&mut s, json!({ "code": 0 })).await;

        // 7. POST /printGcode exact Boost.JSON key order
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, b) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/printGcode");
        assert_eq!(
            b,
            r#"{"serialNumber":"SN-CTL","checkCode":"CC-CTL","fileName":"benchy.gcode","levelingBeforePrint":true,"flowCalibration":false,"firstLayerInspection":false,"timeLapseVideo":false,"useMatlStation":false,"gcodeToolCnt":3,"materialMappings":[]}"#
        );
        send_json_ok(&mut s, json!({ "code": 0 })).await;
    });

    let http = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN-CTL", "CC-CTL")
        .unwrap();
    let _ = http.product().await.unwrap();
    let detail = http.detail().await.unwrap();
    assert_eq!(detail.job_id.as_deref(), Some("JOB-98765"));
    assert_eq!(detail.z_axis_compensation, Some(-0.05));
    let _ = http.gcode_list().await.unwrap();
    assert_eq!(http.gcode_thumb("benchy.gcode").await.unwrap(), b"PNG");

    let opts = PrintOptions {
        use_material_system: true,
        material_mapping: vec![2],
        ..Default::default()
    };
    let resolved = FlashForgeClient::resolve_mappings_from_detail(&opts, Some(&detail)).unwrap();
    assert_eq!(resolved[0].material_name, "PLA");
    assert_eq!(resolved[0].tool_material_color, "#112233");

    http.pause_job().await.unwrap();
    http.job_control_with_id("JOB-EXPLICIT", "continue").await.unwrap();
    http.set_light(true).await.unwrap();
    http.set_internal_filter(true).await.unwrap();
    http.set_external_filter(false).await.unwrap();
    http.set_clear_fan(true).await.unwrap();
    http.set_camera_stream(false).await.unwrap();
    http.set_nozzle_temp(0, 214.6).await.unwrap();
    http.set_nozzle_temp(1, 200.2).await.unwrap();
    http.set_bed_temp(64.8).await.unwrap();
    http.set_chamber_temp(44.9).await.unwrap();
    http.set_speed_adjust(120).await.unwrap();
    http.set_z_offset(-0.125).await.unwrap();
    http.set_chamber_fan(55).await.unwrap();
    http.set_cooling_fan(80).await.unwrap();
    http.set_cooling_left_fan(30).await.unwrap();
    http.home_all().await.unwrap();
    http.move_delta("X", 12.345).await.unwrap();
    http.extrude_delta("E", -4.5).await.unwrap();
    http.load_filament(220, 50.0).await.unwrap();
    http.unload_filament(220, 25.0).await.unwrap();
    http.set_first_layer_detect(true).await.unwrap();
    http.set_plate_detect(false).await.unwrap();
    http.ifs_load_slot(2).await.unwrap();
    http.ifs_unload_slot(2).await.unwrap();
    http.ifs_configure_slot(1, "PLA", "#FFFFFF").await.unwrap();
    http.ipd_ms_action("purge").await.unwrap();
    http.ipd_ms_configure("ABS", "#000000").await.unwrap();
    http.clear_status().await.unwrap();
    http.clear_error_code_by_id("E101").await.unwrap();
    http.notify_wan_bind(json!({
        "bindStatus": 1,
        "serialNumber": "ATTACKER-OVERRIDE",
        "checkCode": "LEAKED-CODE"
    }))
    .await
    .unwrap();
    http.print_gcode_with_tool_count("benchy.gcode", &PrintOptions::default(), None, Some(3))
        .await
        .unwrap();

    server.await.unwrap();
}

#[tokio::test]
async fn ad5m_pro_routes_all_controls_over_http_8898_without_opening_tcp_8899() {
    let tcp_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let tcp_port = tcp_listener.local_addr().unwrap().port();
    let http_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = http_listener.local_addr().unwrap().port();

    let tcp_hits = Arc::new(AtomicUsize::new(0));
    let tcp_hits_srv = tcp_hits.clone();
    let tcp_guard = tokio::spawn(async move {
        if tokio::time::timeout(std::time::Duration::from_millis(400), tcp_listener.accept())
            .await
            .is_ok()
        {
            tcp_hits_srv.fetch_add(1, Ordering::SeqCst);
        }
    });

    let http_server = tokio::spawn(async move {
        // connect() -> /detail
        let (mut s, _) = http_listener.accept().await.unwrap();
        let (h, _) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/detail");
        send_json_ok(
            &mut s,
            json!({
                "code": 0,
                "detail": {
                    "status": "printing",
                    "jobID": "J1",
                    "platTargetTemp": 60,
                    "rightTargetTemp": 200,
                    "printSpeedAdjust": 100
                }
            }),
        )
        .await;

        let expected_cmds = [
            "temperatureCtl_cmd",
            "temperatureCtl_cmd",
            "temperatureCtl_cmd",
            "printerCtl_cmd",
            "lightControl_cmd",
            "homingCtrl_cmd",
            "moveCtrl_cmd",
            "extrudeCtrl_cmd",
            "jobCtl_cmd",
            "jobCtl_cmd",
            "jobCtl_cmd",
        ];
        for cmd in expected_cmds {
            let (mut s, _) = http_listener.accept().await.unwrap();
            let (h, b) = read_http_raw_json(&mut s).await;
            assert_exact_json_headers(&h, "/control");
            assert!(b.contains(&format!(r#""cmd":"{cmd}""#)), "expected {cmd}, got {b}");
            send_json_ok(&mut s, json!({ "code": 0 })).await;
        }
    });

    let client = FlashForgeClient::with_ports(
        FlashForgeModel::Adventurer5MPro,
        IpAddr::V4(Ipv4Addr::LOCALHOST),
        Some(http_port),
        Some(tcp_port),
        Some("SN-5MP".into()),
        Some("CC-5MP".into()),
    )
    .unwrap();

    client.connect().await.unwrap();
    client.set_nozzle_temp(0, 215.0).await.unwrap();
    client.set_bed_temp(65.0).await.unwrap();
    client.set_chamber_temp(40.0).await.unwrap();
    client.set_fan_speed(FanTarget::PartCooling, 75).await.unwrap();
    client.set_light(true).await.unwrap();
    client.home(&[]).await.unwrap();
    client.jog(Axis::Y, 10.5, 3000.0).await.unwrap();
    client.jog(Axis::E, 2.25, 300.0).await.unwrap();
    client.pause().await.unwrap();
    client.resume().await.unwrap();
    client.cancel().await.unwrap();
    client.disconnect().await.unwrap();

    http_server.await.unwrap();
    tcp_guard.await.unwrap();
    assert_eq!(
        tcp_hits.load(Ordering::SeqCst),
        0,
        "TCP 8899 must NOT be opened for normal HTTP controls on Adventurer 5M Pro"
    );
}

#[tokio::test]
async fn camera_snapshot_prefers_mjpeg_stream_without_hitting_snapshot_endpoint() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let jpeg = b"\xFF\xD8FAKEJPEG\xFF\xD9";

    let server = tokio::spawn(async move {
        // Default MjpegCameraClient::new goes straight to /?action=stream (never /?action=snapshot).
        let (mut s1, _) = listener.accept().await.unwrap();
        let req1 = read_http_req(&mut s1).await;
        assert!(
            req1.starts_with("GET /?action=stream HTTP/1.1"),
            "expected stream-first GET /?action=stream, got: {req1}"
        );
        s1.write_all(
            b"HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\nConnection: close\r\n\r\n--frame\r\nContent-Type: image/jpeg\r\n\r\n",
        )
        .await
        .unwrap();
        s1.write_all(jpeg).await.unwrap();
        s1.write_all(b"\r\n--frame--\r\n").await.unwrap();
    });

    let mut cam = MjpegCameraClient::new(
        format!("http://127.0.0.1:{port}/?action=stream"),
        format!("http://127.0.0.1:{port}/?action=snapshot"),
    );
    let frame = cam.snapshot().await.unwrap();
    assert_eq!(frame.jpeg_bytes, jpeg);
    server.await.unwrap();
}

#[tokio::test]
async fn camera_snapshot_times_out_hanging_snapshot_and_falls_back_to_mjpeg() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let jpeg = b"\xFF\xD8HANGFALLBACK\xFF\xD9";

    let server = tokio::spawn(async move {
        // 1. Explicit /?action=snapshot accepts connection and hangs silently without responding.
        let (mut s1, _) = listener.accept().await.unwrap();
        let req1 = read_http_req(&mut s1).await;
        assert!(req1.starts_with("GET /?action=snapshot HTTP/1.1"));
        let _hang = tokio::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_secs(10)).await;
            drop(s1);
        });

        // 2. /?action=stream serves MJPEG multipart frame.
        let (mut s2, _) = listener.accept().await.unwrap();
        let req2 = read_http_req(&mut s2).await;
        assert!(req2.starts_with("GET /?action=stream HTTP/1.1"));
        s2.write_all(
            b"HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\nConnection: close\r\n\r\n--frame\r\nContent-Type: image/jpeg\r\n\r\n",
        )
        .await
        .unwrap();
        s2.write_all(jpeg).await.unwrap();
        s2.write_all(b"\r\n--frame--\r\n").await.unwrap();
    });

    let mut cam = MjpegCameraClient::new(
        format!("http://127.0.0.1:{port}/?action=stream"),
        format!("http://127.0.0.1:{port}/?action=snapshot"),
    )
    .with_snapshot_url(format!("http://127.0.0.1:{port}/?action=snapshot"));
    let start = std::time::Instant::now();
    let frame = cam.snapshot().await.unwrap();
    assert_eq!(frame.jpeg_bytes, jpeg);
    assert!(
        start.elapsed() < std::time::Duration::from_secs(4),
        "expected snapshot fallback within <4s, took {:?}",
        start.elapsed()
    );
    server.await.unwrap();
}

#[tokio::test]
async fn add_printer_by_check_code_auto_reads_sn_and_verifies() {
    let tcp_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let tcp_port = tcp_listener.local_addr().unwrap().port();
    let http_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_port = http_listener.local_addr().unwrap().port();

    let tcp_server = tokio::spawn(async move {
        let (mut sock, _) = tcp_listener.accept().await.unwrap();
        let mut buf = [0u8; 1024];
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M601 Received.\r\nControl Success V2.1.\r\nok\r\n")
            .await
            .unwrap();
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(
            b"CMD M115 Received.\r\nMachine Type: Flashforge Adventurer 5M Pro\r\nMachine Name: Studio-5MP\r\nFirmware: v3.1.2\r\nSN: SN5MPRO999\r\nok\r\n",
        )
        .await
        .unwrap();
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M602 Received.\r\nControl Release.\r\nok\r\n")
            .await
            .unwrap();
    });

    let http_server = tokio::spawn(async move {
        let (mut s1, _) = http_listener.accept().await.unwrap();
        let req1 = read_http_req(&mut s1).await;
        assert!(req1.starts_with("POST /product HTTP/1.1"));
        assert!(req1.contains("SN5MPRO999"));
        assert!(req1.contains("CHK8888"));
        send_json_ok(&mut s1, json!({ "code": 0, "product": { "nozzleCnt": 1 } })).await;

        let (mut s2, _) = http_listener.accept().await.unwrap();
        let req2 = read_http_req(&mut s2).await;
        assert!(req2.starts_with("POST /detail HTTP/1.1"));
        send_json_ok(
            &mut s2,
            json!({
                "code": 0,
                "detail": { "name": "Studio-5MP", "status": "ready", "firmwareVersion": "3.1.2" }
            }),
        )
        .await;
    });

    let paired = flashforge::add_printer_by_check_code_with_ports(
        IpAddr::V4(Ipv4Addr::LOCALHOST),
        http_port,
        tcp_port,
        None,
        "CHK8888",
        None,
    )
    .await
    .unwrap();
    assert!(paired.verified);
    assert_eq!(paired.serial, "SN5MPRO999");
    assert_eq!(paired.name, "Studio-5MP");
    assert_eq!(paired.model.as_deref(), Some("Adventurer5MPro"));
    assert_eq!(paired.access_code.as_deref(), Some("CHK8888"));

    tcp_server.await.unwrap();
    http_server.await.unwrap();
}

#[tokio::test]
async fn cloud_headers_match_flashnetwork_and_upload_omits_expect() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. bind_device
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("POST /api/v2/external/truck/device/create HTTP/1.1"));
        let r_lower = r.to_ascii_lowercase();
        assert!(r_lower.contains(&format!("user-agent: {}", CLOUD_USER_AGENT.to_ascii_lowercase())));
        assert!(r_lower.contains("accept: application/json"));
        assert!(r_lower.contains(&format!(
            "accept-language: {}",
            CLOUD_ACCEPT_LANGUAGE.to_ascii_lowercase()
        )));
        assert!(r_lower.contains(&format!("clienttype: {}", CLOUD_CLIENT_TYPE.to_ascii_lowercase())));
        assert!(r_lower.contains("clientid: cid-123"));
        assert!(r.contains("SN-CLOUD-1"));
        assert!(r.contains("CODE-123"));
        send_json_ok(&mut s, json!({ "code": 0, "data": { "id": "dev-1" } })).await;

        // 2. list_devices uses FlashNetwork.dll default query params
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with(
            "GET /api/v2/external/truck/device/list?currentPage=1&pageSize=100&appId=0&platform=0 HTTP/1.1"
        ));
        send_json_ok(&mut s, json!({ "code": 0, "data": [] })).await;

        // 3. list_timelapse_videos
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("GET /api/v2/external/truck/device/delay_video/list?id=dev-1"));
        send_json_ok(
            &mut s,
            json!({
                "code": 0,
                "data": {
                    "videos": [{ "file_name": "benchy.mp4", "videoUrl": "https://cdn.example/b.mp4" }]
                }
            }),
        )
        .await;

        // 4. unbind_device
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("DELETE /api/v2/external/truck/device/delete?id=dev-1"));
        send_json_ok(&mut s, json!({ "code": 0 })).await;

        // 5. upload_to_cloud_url must NOT emit Expect: header.
        let (mut s, _) = listener.accept().await.unwrap();
        let (head, body) = read_raw_http_req(&mut s).await;
        let head_str = String::from_utf8_lossy(&head);
        assert!(head_str.starts_with("PUT /upload.zip HTTP/1.1"));
        assert!(!head_str.to_ascii_lowercase().contains("\nexpect:"));
        assert!(head_str.to_ascii_lowercase().contains("content-type: application/zip"));
        assert_eq!(body, b"ZIPDATA");
        send_json_ok(&mut s, json!({ "code": 0 })).await;
    });

    let cloud = flashforge::FlashForgeCloudClient::new(format!("http://127.0.0.1:{port}"))
        .with_token("tok")
        .with_client_id("cid-123");
    let bind = cloud.bind_device("SN-CLOUD-1", "CODE-123", "My AD5X").await.unwrap();
    assert_eq!(bind["code"], 0);
    let list = cloud.list_devices().await.unwrap();
    assert_eq!(list["code"], 0);
    let vids = cloud.list_timelapse_videos("dev-1", 20).await.unwrap();
    assert_eq!(vids.len(), 1);
    assert_eq!(vids[0].name, "benchy.mp4");
    cloud.unbind_device("dev-1").await.unwrap();
    cloud
        .upload_to_cloud_url(&format!("http://127.0.0.1:{port}/upload.zip"), b"ZIPDATA".to_vec())
        .await
        .unwrap();

    server.await.unwrap();
}

#[tokio::test]
async fn legacy_tcp_cancel_safety_drops_stream_on_timeout_and_partial_eof() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = [0u8; 256];
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M601 Received.\r\nControl Success.\r\nok\r\n")
            .await
            .unwrap();
        // Receive ~M105, send partial reply without `ok`, and stall until cancelled.
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M105 Received.\r\n").await.unwrap();
        sock.flush().await.unwrap();
        tokio::time::sleep(std::time::Duration::from_secs(2)).await;
    });

    let client = LegacyTcpClient::new(addr).with_timeout(std::time::Duration::from_secs(5));
    client.connect().await.unwrap();

    let cancelled = tokio::time::timeout(
        std::time::Duration::from_millis(120),
        client.temperatures(),
    )
    .await;
    assert!(cancelled.is_err(), "expected external timeout cancellation");

    // Stream must have been dropped on cancellation so next command fails cleanly
    // instead of reading the stale reply.
    let err = client.pause().await.unwrap_err();
    assert!(
        matches!(err, PrinterError::Connection(_)),
        "expected Connection error after cancelled read, got {err:?}"
    );
    server.abort();
}

#[tokio::test]
async fn legacy_tcp_read_until_ok_errors_on_partial_timeout_and_partial_eof() {
    for close_early in [true, false] {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut buf = [0u8; 256];
            let _ = sock.read(&mut buf).await.unwrap();
            sock.write_all(b"CMD M601 Received.\r\nControl Success.\r\nok\r\n")
                .await
                .unwrap();
            let _ = sock.read(&mut buf).await.unwrap();
            sock.write_all(b"CMD M23 Received.\r\n").await.unwrap();
            sock.flush().await.unwrap();
            if close_early {
                let _ = sock.shutdown().await;
            } else {
                tokio::time::sleep(std::time::Duration::from_secs(1)).await;
            }
        });

        let client = LegacyTcpClient::new(addr).with_timeout(std::time::Duration::from_millis(150));
        client.connect().await.unwrap();
        let err = client.start_print("test.gx").await.unwrap_err();
        if close_early {
            assert!(matches!(err, PrinterError::Connection(_)), "got {err:?}");
        } else {
            assert!(matches!(err, PrinterError::Timeout(_)), "got {err:?}");
        }
        server.abort();
    }
}

#[tokio::test]
async fn legacy_tcp_control_errors_and_atomic_jog_restores_g90_on_g1_reject() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();

    let server = tokio::spawn(async move {
        let (mut sock, _) = listener.accept().await.unwrap();
        let mut buf = [0u8; 512];
        let _ = sock.read(&mut buf).await.unwrap();
        sock.write_all(b"CMD M601 Received.\r\nControl Success.\r\nok\r\n")
            .await
            .unwrap();

        // start_print rejected
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M23"));
        sock.write_all(b"CMD M23 Received.\r\nFile not found\r\nok\r\n")
            .await
            .unwrap();

        // jog: ~G91 ok, ~G1 rejected, ~G90 MUST still arrive
        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(&buf[..n], b"~G91\r\n");
        sock.write_all(b"CMD G91 Received.\r\nok\r\n").await.unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~G1 X10.000"));
        sock.write_all(b"CMD G1 Received.\r\nError: limit hit\r\nok\r\n")
            .await
            .unwrap();

        let n = sock.read(&mut buf).await.unwrap();
        assert_eq!(&buf[..n], b"~G90\r\n");
        sock.write_all(b"CMD G90 Received.\r\nok\r\n").await.unwrap();

        // upload_file rejected on M28 SD card full
        let n = sock.read(&mut buf).await.unwrap();
        assert!(String::from_utf8_lossy(&buf[..n]).contains("~M28"));
        sock.write_all(b"CMD M28 Received.\r\nSD card full\r\nok\r\n")
            .await
            .unwrap();
    });

    let client = LegacyTcpClient::new(addr);
    client.connect().await.unwrap();
    assert!(matches!(
        client.start_print("missing.gx").await,
        Err(PrinterError::Rejected(_))
    ));
    assert!(matches!(
        client.jog('X', 10.0, 1200.0).await,
        Err(PrinterError::Rejected(_))
    ));
    assert!(matches!(
        client.upload_file("big.gx", b"G28\n").await,
        Err(PrinterError::Rejected(_))
    ));
    server.await.unwrap();
}

#[tokio::test]
async fn http_state_lock_prevents_concurrent_heater_clobber_and_invalidates_job_id() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. initial /detail
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, _) = read_http_raw_json(&mut s).await;
        send_json_ok(
            &mut s,
            json!({
                "code": 0,
                "detail": {
                    "jobID": "OLD-JOB",
                    "platTargetTemp": 0.0,
                    "rightTargetTemp": 0.0,
                    "leftTargetTemp": 0.0,
                    "chamberTargetTemp": 0.0
                }
            }),
        )
        .await;

        // 2. first temperatureCtl_cmd (serialized by state_lock)
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, b1) = read_http_raw_json(&mut s).await;
        send_json_ok(&mut s, json!({ "code": 0 })).await;

        // 3. second temperatureCtl_cmd MUST see the target updated by call 2
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, b2) = read_http_raw_json(&mut s).await;
        send_json_ok(&mut s, json!({ "code": 0 })).await;
        assert!(
            b2.contains(r#""platform":65"#) && b2.contains(r#""rightNozzle":215"#),
            "concurrent temperature update clobbered previous target: b1={b1}, b2={b2}"
        );

        // 4. printGcode invalidates cached jobID & detail
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, _) = read_http_raw_json(&mut s).await;
        send_json_ok(&mut s, json!({ "code": 0 })).await;

        // 5. pause_job must re-fetch /detail (must NOT send OLD-JOB)
        let (mut s, _) = listener.accept().await.unwrap();
        let (h, _) = read_http_raw_json(&mut s).await;
        assert_exact_json_headers(&h, "/detail");
        send_json_ok(
            &mut s,
            json!({ "code": 0, "detail": { "jobID": "NEW-JOB" } }),
        )
        .await;

        // 6. jobCtl_cmd receives NEW-JOB
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, b6) = read_http_raw_json(&mut s).await;
        assert!(b6.contains(r#""jobID":"NEW-JOB""#), "got {b6}");
        send_json_ok(&mut s, json!({ "code": 0 })).await;
    });

    let http = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN", "CC").unwrap();
    let _ = http.detail().await.unwrap();
    let (r1, r2) = tokio::join!(http.set_nozzle_temp(0, 215.0), http.set_bed_temp(65.0));
    r1.unwrap();
    r2.unwrap();
    http.print_gcode("next.gcode", &PrintOptions::default(), None)
        .await
        .unwrap();
    http.pause_job().await.unwrap();
    server.await.unwrap();
}

#[tokio::test]
async fn http_set_temp_errors_when_detail_unavailable_and_handles_int_progress() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. /detail returns code=1 -> set_bed_temp must NOT silently send rightNozzle=0
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, _) = read_http_raw_json(&mut s).await;
        send_json_ok(&mut s, json!({ "code": 1, "message": "busy" })).await;

        // 2. integer printProgress: 1 -> 1.0% (NOT 100.0%)
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, _) = read_http_raw_json(&mut s).await;
        send_json_ok(
            &mut s,
            json!({ "code": 0, "detail": { "status": "printing", "printProgress": 1 } }),
        )
        .await;

        // 3. float printProgress: 1.0 -> 100.0%
        let (mut s, _) = listener.accept().await.unwrap();
        let (_, _) = read_http_raw_json(&mut s).await;
        send_json_ok(
            &mut s,
            json!({ "code": 0, "detail": { "status": "completed", "printProgress": 1.0 } }),
        )
        .await;
    });

    let client = FlashForgeClient::with_ports(
        FlashForgeModel::Adventurer5MPro,
        IpAddr::V4(Ipv4Addr::LOCALHOST),
        Some(port),
        None,
        Some("SN".into()),
        Some("CC".into()),
    )
    .unwrap();
    assert!(client.set_bed_temp(60.0).await.is_err());

    let st_int = client.status().await.unwrap();
    assert_eq!(st_int.progress_percent, Some(1.0));

    let st_flt = client.status().await.unwrap();
    assert_eq!(st_flt.progress_percent, Some(100.0));
    server.await.unwrap();
}
