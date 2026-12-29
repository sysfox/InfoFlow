use std::net::{IpAddr, Ipv4Addr};

use flashforge::http_api::HttpApiClient;
use flashforge::legacy_tcp::{LegacyTcpClient, CHUNK_SIZE, HEADER_SIZE, PACKET_MAGIC};
use printer_core::PrintOptions;
use serde_json::json;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;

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
async fn mock_http_8898_detail_control_and_upload_gcode() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        for expected_path in ["/detail", "/control", "/uploadGcode"] {
            let (mut sock, _) = listener.accept().await.unwrap();
            let mut req = Vec::new();
            let mut tmp = [0u8; 4096];
            loop {
                let n = sock.read(&mut tmp).await.unwrap();
                if n == 0 {
                    break;
                }
                req.extend_from_slice(&tmp[..n]);
                if let Some(pos) = req.windows(4).position(|w| w == b"\r\n\r\n") {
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
                    if req.len() >= pos + 4 + cl {
                        break;
                    }
                }
            }
            let text = String::from_utf8_lossy(&req);
            assert!(
                text.starts_with(&format!("POST {expected_path} HTTP/1.1")),
                "unexpected request line: {}",
                text.lines().next().unwrap_or("")
            );
            let body = if expected_path == "/detail" {
                json!({
                    "code": 0,
                    "detail": { "status": "ready", "rightTemp": 25.0, "platTemp": 24.0 }
                })
                .to_string()
            } else {
                if expected_path == "/uploadGcode" {
                    let lower = text.to_ascii_lowercase();
                    assert!(lower.contains("serialnumber: sn-test"));
                    assert!(lower.contains("checkcode: cc-test"));
                    assert!(lower.contains("filesize: 11"));
                    assert!(!lower.contains("100-continue"));
                    assert!(text.contains("gcodeFile"));
                }
                json!({ "code": 0, "message": "Success" }).to_string()
            };
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            sock.write_all(resp.as_bytes()).await.unwrap();
        }
    });

    let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN-TEST", "CC-TEST")
        .unwrap();
    let d = cli.detail().await.unwrap();
    assert_eq!(d.status.as_deref(), Some("ready"));
    cli.set_light(true).await.unwrap();
    cli.upload_gcode("demo.gcode", b"G28\nM105\nG0", &PrintOptions::default(), None)
        .await
        .unwrap();
    server.await.unwrap();
}

async fn read_http_req(sock: &mut tokio::net::TcpStream) -> String {
    let mut req = Vec::new();
    let mut tmp = [0u8; 4096];
    loop {
        let n = sock.read(&mut tmp).await.unwrap();
        if n == 0 {
            break;
        }
        req.extend_from_slice(&tmp[..n]);
        if let Some(pos) = req.windows(4).position(|w| w == b"\r\n\r\n") {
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
            if req.len() >= pos + 4 + cl {
                break;
            }
        }
    }
    String::from_utf8_lossy(&req).into_owned()
}

async fn send_json_ok(sock: &mut tokio::net::TcpStream, body: serde_json::Value) {
    let text = body.to_string();
    let resp = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{text}",
        text.len()
    );
    sock.write_all(resp.as_bytes()).await.unwrap();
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
        let _ = sock.read(&mut buf).await.unwrap(); // M601 S1
        sock.write_all(b"CMD M601 Received.\r\nControl Success V2.1.\r\nok\r\n")
            .await
            .unwrap();
        let _ = sock.read(&mut buf).await.unwrap(); // M115
        sock.write_all(
            b"CMD M115 Received.\r\nMachine Type: Flashforge Adventurer 5M Pro\r\nMachine Name: Studio-5MP\r\nFirmware: v3.1.2\r\nSN: SN5MPRO999\r\nok\r\n",
        )
        .await
        .unwrap();
        let _ = sock.read(&mut buf).await.unwrap(); // M602
        sock.write_all(b"CMD M602 Received.\r\nControl Release.\r\nok\r\n")
            .await
            .unwrap();
    });

    let http_server = tokio::spawn(async move {
        // /product
        let (mut s1, _) = http_listener.accept().await.unwrap();
        let req1 = read_http_req(&mut s1).await;
        assert!(req1.starts_with("POST /product HTTP/1.1"));
        assert!(req1.contains("SN5MPRO999"));
        assert!(req1.contains("CHK8888"));
        send_json_ok(&mut s1, json!({ "code": 0, "product": { "nozzleCnt": 1 } })).await;

        // /detail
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
async fn cloud_bind_unbind_and_timelapse_and_extended_controls() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. bind_device
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("POST /api/v2/external/truck/device/create HTTP/1.1"));
        assert!(r.contains("SN-CLOUD-1"));
        assert!(r.contains("CODE-123"));
        send_json_ok(&mut s, json!({ "code": 0, "data": { "id": "dev-1" } })).await;

        // 2. list_timelapse_videos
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

        // 3. unbind_device
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("DELETE /api/v2/external/truck/device/delete?id=dev-1"));
        send_json_ok(&mut s, json!({ "code": 0 })).await;

        // 4. control extended commands (zoffset, autoShutdown, msConfig, clear error)
        for expected_cmd in [
            "printerCtl_cmd",
            "printerCtl_cmd",
            "msConfig_cmd",
            "errorCodeCtrl_cmd",
        ] {
            let (mut s, _) = listener.accept().await.unwrap();
            let r = read_http_req(&mut s).await;
            assert!(r.starts_with("POST /control HTTP/1.1"));
            assert!(r.contains(expected_cmd));
            send_json_ok(&mut s, json!({ "code": 0 })).await;
        }
    });

    let cloud = flashforge::FlashForgeCloudClient::new(format!("http://127.0.0.1:{port}"))
        .with_token("tok");
    let bind = cloud.bind_device("SN-CLOUD-1", "CODE-123", "My AD5X").await.unwrap();
    assert_eq!(bind["code"], 0);
    let vids = cloud.list_timelapse_videos("dev-1", 20).await.unwrap();
    assert_eq!(vids.len(), 1);
    assert_eq!(vids[0].name, "benchy.mp4");
    cloud.unbind_device("dev-1").await.unwrap();

    let http = HttpApiClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "SN1", "CC1").unwrap();
    http.set_z_offset(-0.05).await.unwrap();
    http.set_auto_shutdown(true, 10).await.unwrap();
    http.ifs_configure_slot(1, "PLA", "#FFFFFF").await.unwrap();
    http.clear_error_code().await.unwrap();
    server.await.unwrap();
}
