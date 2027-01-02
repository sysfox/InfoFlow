use std::net::{IpAddr, Ipv4Addr};
use std::sync::Arc;

use bambulab::cloud::{BambuCloudClient, BambuRegion};
use bambulab::tls::install_ring_provider;
use bambulab::{add_printer_by_access_code_with_ftps_port, BambuModel};
use rcgen::generate_simple_self_signed;
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer};
use serde_json::json;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::TcpListener;
use tokio_rustls::TlsAcceptor;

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
async fn cloud_pin_bind_unbind_tasks_and_ttcode() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    let server = tokio::spawn(async move {
        // 1. bind with PIN
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("POST /v1/iot-service/api/user/bind HTTP/1.1"));
        assert!(r.contains("01S00A123456789"));
        assert!(r.contains("654321"));
        send_json_ok(&mut s, json!({ "code": 0, "message": "Success" })).await;

        // 2. get_ttcode
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("POST /v1/iot-service/api/user/ttcode HTTP/1.1"));
        send_json_ok(&mut s, json!({ "ttcode": "TT-DEMO-123" })).await;

        // 3. list_tasks
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("GET /v1/user-service/my/tasks?limit=10 HTTP/1.1"));
        send_json_ok(
            &mut s,
            json!({
                "hits": [{
                    "id": 99,
                    "title": "Benchy.3mf",
                    "deviceId": "01S00A123456789",
                    "status": 2,
                    "costTime": 3600,
                    "weight": 15.2
                }]
            }),
        )
        .await;

        // 4. unbind
        let (mut s, _) = listener.accept().await.unwrap();
        let r = read_http_req(&mut s).await;
        assert!(r.starts_with("DELETE /v1/iot-service/api/user/bind?dev_id=01S00A123456789 HTTP/1.1"));
        send_json_ok(&mut s, json!({ "code": 0 })).await;
    });

    let cloud = BambuCloudClient::new(BambuRegion::Global)
        .with_base_url(format!("http://127.0.0.1:{port}"))
        .with_token("jwt-demo");

    cloud
        .bind_device_with_pin("01S00A123456789", "Lab P1S", "654321")
        .await
        .unwrap();
    let tt = cloud.get_ttcode("01S00A123456789").await.unwrap();
    assert_eq!(tt["ttcode"], "TT-DEMO-123");
    let tasks = cloud.list_tasks(10).await.unwrap();
    assert_eq!(tasks.len(), 1);
    assert_eq!(tasks[0].title.as_deref(), Some("Benchy.3mf"));
    assert_eq!(tasks[0].cost_time_secs, Some(3600));
    cloud.unbind_device("01S00A123456789").await.unwrap();

    server.await.unwrap();
}

#[tokio::test]
async fn ftps_verify_auth_and_add_printer_by_access_code() {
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
        let tls = acceptor.accept(tcp).await.unwrap();
        let mut reader = BufReader::new(tls);
        reader.get_mut().write_all(b"220 Bambu FTPS ready\r\n").await.unwrap();
        let mut line = String::new();
        loop {
            line.clear();
            let n = reader.read_line(&mut line).await.unwrap();
            if n == 0 {
                break;
            }
            let cmd = line.trim();
            if cmd == "USER bblp" {
                reader.get_mut().write_all(b"331 Password required\r\n").await.unwrap();
            } else if cmd == "PASS 87654321" {
                reader.get_mut().write_all(b"230 Login OK\r\n").await.unwrap();
            } else if cmd.starts_with("PBSZ") || cmd.starts_with("PROT") || cmd.starts_with("TYPE") {
                reader.get_mut().write_all(b"200 OK\r\n").await.unwrap();
            } else if cmd == "QUIT" {
                reader.get_mut().write_all(b"221 Bye\r\n").await.unwrap();
                break;
            }
        }
    });

    let paired = add_printer_by_access_code_with_ftps_port(
        IpAddr::V4(Ipv4Addr::LOCALHOST),
        port,
        Some("01S00A987654321".into()),
        "87654321",
        Some(BambuModel::P1S),
        std::time::Duration::ZERO,
    )
    .await
    .unwrap();

    assert!(paired.verified);
    assert_eq!(paired.serial, "01S00A987654321");
    assert_eq!(paired.access_code.as_deref(), Some("87654321"));
    server.await.unwrap();
}

#[tokio::test]
async fn ftps_rejects_failed_type_i_and_prot_p() {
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
        let tls = acceptor.accept(tcp).await.unwrap();
        let mut reader = BufReader::new(tls);
        reader.get_mut().write_all(b"220 Bambu FTPS ready\r\n").await.unwrap();
        let mut line = String::new();
        loop {
            line.clear();
            let n = reader.read_line(&mut line).await.unwrap();
            if n == 0 {
                break;
            }
            let cmd = line.trim();
            if cmd == "USER bblp" {
                reader.get_mut().write_all(b"331 Password required\r\n").await.unwrap();
            } else if cmd == "PASS 87654321" {
                reader.get_mut().write_all(b"230 Login OK\r\n").await.unwrap();
            } else if cmd.starts_with("PBSZ") || cmd.starts_with("PROT") {
                reader.get_mut().write_all(b"200 OK\r\n").await.unwrap();
            } else if cmd.starts_with("TYPE") {
                reader.get_mut().write_all(b"500 TYPE failed\r\n").await.unwrap();
                break;
            }
        }
    });

    let ftps = bambulab::BambuFtpsClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), port, "87654321");
    let err = ftps.verify_auth().await.unwrap_err();
    assert!(err.to_string().contains("TYPE I failed 500"), "got: {err}");
    server.await.unwrap();
}

#[tokio::test]
async fn ftps_list_dir_filters_directories_and_checks_trailing_reply() {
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

    let ctrl_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let ctrl_port = ctrl_listener.local_addr().unwrap().port();
    let data_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let data_port = data_listener.local_addr().unwrap().port();
    let acceptor_data = acceptor.clone();

    let server = tokio::spawn(async move {
        let (tcp, _) = ctrl_listener.accept().await.unwrap();
        let tls = acceptor.accept(tcp).await.unwrap();
        let mut reader = BufReader::new(tls);
        reader.get_mut().write_all(b"220 Bambu FTPS ready\r\n").await.unwrap();
        let mut line = String::new();
        loop {
            line.clear();
            let n = reader.read_line(&mut line).await.unwrap();
            if n == 0 {
                break;
            }
            let cmd = line.trim();
            if cmd == "USER bblp" {
                reader.get_mut().write_all(b"331 Password required\r\n").await.unwrap();
            } else if cmd == "PASS 87654321" {
                reader.get_mut().write_all(b"230 Login OK\r\n").await.unwrap();
            } else if cmd.starts_with("PBSZ") || cmd.starts_with("PROT") || cmd.starts_with("TYPE") {
                reader.get_mut().write_all(b"200 OK\r\n").await.unwrap();
            } else if cmd == "PASV" {
                let p1 = data_port / 256;
                let p2 = data_port % 256;
                let resp = format!("227 Entering Passive Mode (127,0,0,1,{p1},{p2})\r\n");
                reader.get_mut().write_all(resp.as_bytes()).await.unwrap();
            } else if cmd.starts_with("LIST") {
                let (dtcp, _) = data_listener.accept().await.unwrap();
                reader.get_mut().write_all(b"150 Opening data connection\r\n").await.unwrap();
                let mut dtls = acceptor_data.accept(dtcp).await.unwrap();
                let listing = concat!(
                    "drwxr-xr-x 2 root root 4096 Jan 1 00:00 .\r\n",
                    "drwxr-xr-x 2 root root 4096 Jan 1 00:00 ..\r\n",
                    "drwxr-xr-x 2 root root 4096 Jan 1 00:00 cache\r\n",
                    "-rw-r--r-- 1 root root 12345 Jan 1 00:00 benchy.gcode.3mf\r\n"
                );
                dtls.write_all(listing.as_bytes()).await.unwrap();
                let _ = dtls.shutdown().await;
                reader.get_mut().write_all(b"226 Transfer complete\r\n").await.unwrap();
            } else if cmd == "QUIT" {
                reader.get_mut().write_all(b"221 Bye\r\n").await.unwrap();
                break;
            }
        }
    });

    let ftps = bambulab::BambuFtpsClient::new(IpAddr::V4(Ipv4Addr::LOCALHOST), ctrl_port, "87654321");
    let entries = ftps.list_dir("/").await.unwrap();
    assert_eq!(entries.len(), 1);
    assert_eq!(entries[0].name, "benchy.gcode.3mf");
    assert_eq!(entries[0].path, "/benchy.gcode.3mf");
    server.await.unwrap();
}
