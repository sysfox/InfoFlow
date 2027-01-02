use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use futures_util::{SinkExt, StreamExt};
use infoflow_agent::config::{AgentConfig, AGENT_VERSION};
use infoflow_agent::protocol::{
    ConfigSyncPayload, Envelope, HostInfo, MonitorResultPayload, MonitorSpec, RpcResponse,
    TelemetrySnapshot, WelcomePayload,
};
use infoflow_agent::ws_client::connect_and_serve;
use serde_json::json;
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;
use tokio::sync::{oneshot, RwLock};
use tokio::time::timeout;
use tokio_tungstenite::tungstenite::handshake::server::{ErrorResponse, Request, Response};
use tokio_tungstenite::tungstenite::http::{Response as HttpResponse, StatusCode};
use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;
use tokio_tungstenite::tungstenite::protocol::CloseFrame;
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::{accept_hdr_async, WebSocketStream};

struct TempDirGuard(PathBuf);

impl TempDirGuard {
    fn new(prefix: &str) -> Self {
        let dir = std::env::temp_dir().join(format!("{}-{}", prefix, uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).expect("create temp dir");
        Self(dir)
    }

    fn path(&self) -> &PathBuf {
        &self.0
    }
}

impl Drop for TempDirGuard {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn make_config(
    master_url: String,
    node_id: &str,
    node_token: &str,
    allow_remote_exec: bool,
    allow_terminal: bool,
    allow_file_manage: bool,
    auto_update: bool,
) -> AgentConfig {
    AgentConfig {
        master_url,
        node_id: node_id.to_string(),
        node_token: node_token.to_string(),
        telemetry_interval_sec: 1,
        auto_update,
        auto_update_check_sec: 3600,
        allow_remote_exec,
        allow_terminal,
        allow_file_manage,
        allow_printer_control: false,
    }
}

async fn send_env(ws: &mut WebSocketStream<tokio::net::TcpStream>, env: &Envelope) {
    let text = serde_json::to_string(env).expect("serialize envelope");
    ws.send(Message::Text(text.into()))
        .await
        .expect("send WS frame");
}

async fn recv_env(ws: &mut WebSocketStream<tokio::net::TcpStream>, wait: Duration) -> Envelope {
    let deadline = tokio::time::Instant::now() + wait;
    loop {
        let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
        assert!(!remaining.is_zero(), "timed out waiting for WS envelope");
        let item = timeout(remaining, ws.next())
            .await
            .expect("timed out waiting for WS frame")
            .expect("WS stream ended unexpectedly")
            .expect("WS read error");
        match item {
            Message::Text(txt) => {
                return serde_json::from_str::<Envelope>(&txt).expect("parse WS JSON envelope");
            }
            Message::Ping(payload) => {
                let _ = ws.send(Message::Pong(payload)).await;
            }
            Message::Pong(_) => {}
            other => panic!("unexpected WS message: {:?}", other),
        }
    }
}

async fn wait_for_msg_type(
    ws: &mut WebSocketStream<tokio::net::TcpStream>,
    expected_type: &str,
    wait: Duration,
) -> Envelope {
    let deadline = tokio::time::Instant::now() + wait;
    loop {
        let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
        assert!(
            !remaining.is_zero(),
            "timed out waiting for WS message type '{}'",
            expected_type
        );
        let env = recv_env(ws, remaining).await;
        if env.msg_type == expected_type {
            return env;
        }
    }
}

async fn send_rpc_and_await_response(
    ws: &mut WebSocketStream<tokio::net::TcpStream>,
    req_id: &str,
    op: &str,
    payload: Option<serde_json::Value>,
) -> RpcResponse {
    let env = Envelope {
        msg_type: "request".to_string(),
        id: Some(req_id.to_string()),
        payload: Some(json!({
            "op": op,
            "payload": payload,
        })),
    };
    send_env(ws, &env).await;

    let deadline = tokio::time::Instant::now() + Duration::from_secs(10);
    loop {
        let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
        assert!(
            !remaining.is_zero(),
            "timed out waiting for RPC response id={}",
            req_id
        );
        let msg = recv_env(ws, remaining).await;
        if msg.msg_type == "response" && msg.id.as_deref() == Some(req_id) {
            return serde_json::from_value::<RpcResponse>(
                msg.payload.expect("RPC response missing payload"),
            )
            .expect("parse RpcResponse");
        }
    }
}

#[tokio::test]
async fn ws_handshake_headers_hello_telemetry_and_clean_close() {
    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind WS mock master");
    let addr = listener.local_addr().unwrap();

    let (hdr_tx, hdr_rx) = oneshot::channel::<(String, Option<String>, Option<String>)>();

    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.expect("accept WS TCP");
        let mut captured: Option<(String, Option<String>, Option<String>)> = None;
        let mut ws = accept_hdr_async(stream, |req: &Request, resp: Response| {
            let path = req.uri().path().to_string();
            let auth = req
                .headers()
                .get("authorization")
                .and_then(|v| v.to_str().ok())
                .map(ToOwned::to_owned);
            let node_id = req
                .headers()
                .get("x-node-id")
                .and_then(|v| v.to_str().ok())
                .map(ToOwned::to_owned);
            captured = Some((path, auth, node_id));
            Ok(resp)
        })
        .await
        .expect("WS handshake failed");

        let _ = hdr_tx.send(captured.unwrap());

        // First frame from agent must be `hello`
        let hello_env = recv_env(&mut ws, Duration::from_secs(5)).await;
        assert_eq!(hello_env.msg_type, "hello");
        let host: HostInfo =
            serde_json::from_value(hello_env.payload.expect("hello payload")).expect("HostInfo");
        assert_eq!(host.agent_version, AGENT_VERSION);
        assert_eq!(host.platform, "linux");
        assert!(!host.hostname.is_empty());

        // Send welcome configuring 1s telemetry interval
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "welcome".to_string(),
                id: None,
                payload: serde_json::to_value(WelcomePayload {
                    node_id: "node-ws-hello".to_string(),
                    telemetry_interval_sec: 1,
                    telemetry_interval_ms: None,
                    auto_update: true,
                    allow_remote_exec: true,
                    allow_terminal: true,
                    allow_file_manage: true,
                    monitors: vec![],
                })
                .ok(),
            },
        )
        .await;

        // Agent emits periodic telemetry frames
        let tel_env = wait_for_msg_type(&mut ws, "telemetry", Duration::from_secs(5)).await;
        let snap: TelemetrySnapshot =
            serde_json::from_value(tel_env.payload.expect("telemetry payload"))
                .expect("TelemetrySnapshot");
        assert!((0.0..=100.0).contains(&snap.cpu_percent));
        assert!((0.0..=100.0).contains(&snap.mem_percent));
        assert!((0.0..=100.0).contains(&snap.disk_percent));

        // Server initiates graceful Close frame
        ws.close(Some(CloseFrame {
            code: CloseCode::Normal,
            reason: "graceful test shutdown".into(),
        }))
        .await
        .expect("send close frame");
    });

    let tmp = TempDirGuard::new("infoflow-ws-hello");
    let cfg_path = tmp.path().join("config.toml");
    let cfg = make_config(
        format!("http://{}", addr),
        "node-ws-hello",
        "ifnd_ws_bearer_token_42",
        true,
        true,
        true,
        true,
    );
    let cfg_lock = Arc::new(RwLock::new(cfg.clone()));

    let agent_task = tokio::spawn(async move {
        connect_and_serve(cfg_lock, &cfg, &cfg_path, &cfg).await
    });

    timeout(Duration::from_secs(10), server)
        .await
        .expect("WS server timed out")
        .expect("WS server task panicked");

    let report = timeout(Duration::from_secs(5), agent_task)
        .await
        .expect("connect_and_serve did not stop promptly after close frame")
        .expect("agent task panicked");

    let (path, auth, node_id) = hdr_rx.await.expect("handshake metadata");
    assert_eq!(path, "/api/v1/agent/ws");
    assert_eq!(auth.as_deref(), Some("Bearer ifnd_ws_bearer_token_42"));
    assert_eq!(node_id.as_deref(), Some("node-ws-hello"));

    let err = report
        .result
        .expect_err("expected closed-by-master session error");
    assert!(
        err.contains("closed by master"),
        "unexpected close error: {}",
        err
    );
    assert!(!report.was_healthy);
}

#[tokio::test]
async fn ws_rpc_roundtrip_files_process_services_and_monitors() {
    let tmp = TempDirGuard::new("infoflow-ws-rpc");
    let work_dir = tmp.path().join("rpc-files");
    let cfg_path = tmp.path().join("config.toml");

    // Local TCP probe target for MonitorRunner
    let tcp_probe_listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind TCP probe target");
    let tcp_probe_addr = tcp_probe_listener.local_addr().unwrap();
    let tcp_probe_task = tokio::spawn(async move {
        while let Ok((_sock, _)) = tcp_probe_listener.accept().await {}
    });

    // Local HTTP probe target for MonitorRunner
    let http_probe_listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind HTTP probe target");
    let http_probe_addr = http_probe_listener.local_addr().unwrap();
    let http_probe_task = tokio::spawn(async move {
        while let Ok((mut sock, _)) = http_probe_listener.accept().await {
            let mut buf = [0u8; 1024];
            let _ = sock.read(&mut buf).await;
            let _ = sock
                .write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
                .await;
            let _ = sock.shutdown().await;
        }
    });

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind WS mock master");
    let addr = listener.local_addr().unwrap();

    let work_dir_srv = work_dir.clone();
    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.expect("accept WS TCP");
        let mut ws = accept_hdr_async(stream, |_req: &Request, resp: Response| Ok(resp))
            .await
            .expect("WS handshake");

        // Send welcome enabling all capabilities (monitors pushed via monitors_sync below)
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "welcome".to_string(),
                id: None,
                payload: serde_json::to_value(WelcomePayload {
                    node_id: "node-ws-rpc".to_string(),
                    telemetry_interval_sec: 1,
                    telemetry_interval_ms: None,
                    auto_update: true,
                    allow_remote_exec: true,
                    allow_terminal: true,
                    allow_file_manage: true,
                    monitors: vec![],
                })
                .ok(),
            },
        )
        .await;

        // 1. file_mkdir -> file_write -> file_list -> file_read -> file_rename -> file_delete
        let dir_str = work_dir_srv.to_string_lossy().into_owned();
        let file_a = work_dir_srv.join("alpha.txt").to_string_lossy().into_owned();
        let file_b = work_dir_srv.join("beta.txt").to_string_lossy().into_owned();

        let mk = send_rpc_and_await_response(
            &mut ws,
            "rpc-mkdir",
            "file_mkdir",
            Some(json!({ "path": dir_str })),
        )
        .await;
        assert!(mk.ok, "file_mkdir failed: {:?}", mk.error);

        let content = b"ws rpc roundtrip payload";
        let wr = send_rpc_and_await_response(
            &mut ws,
            "rpc-write",
            "file_write",
            Some(json!({
                "path": file_a,
                "content_b64": B64.encode(content)
            })),
        )
        .await;
        assert!(wr.ok, "file_write failed: {:?}", wr.error);
        assert_eq!(wr.payload.unwrap()["size"], content.len());

        let ls = send_rpc_and_await_response(
            &mut ws,
            "rpc-list",
            "file_list",
            Some(json!({ "path": dir_str })),
        )
        .await;
        assert!(ls.ok, "file_list failed: {:?}", ls.error);
        let entries = ls.payload.unwrap()["entries"].as_array().unwrap().clone();
        assert_eq!(entries.len(), 1);
        assert_eq!(entries[0]["name"], "alpha.txt");

        let rd = send_rpc_and_await_response(
            &mut ws,
            "rpc-read",
            "file_read",
            Some(json!({ "path": file_a })),
        )
        .await;
        assert!(rd.ok, "file_read failed: {:?}", rd.error);
        assert_eq!(rd.payload.unwrap()["content_text"], "ws rpc roundtrip payload");

        let rn = send_rpc_and_await_response(
            &mut ws,
            "rpc-rename",
            "file_rename",
            Some(json!({ "from": file_a, "to": file_b })),
        )
        .await;
        assert!(rn.ok, "file_rename failed: {:?}", rn.error);

        let del = send_rpc_and_await_response(
            &mut ws,
            "rpc-delete",
            "file_delete",
            Some(json!({ "path": file_b })),
        )
        .await;
        assert!(del.ok, "file_delete failed: {:?}", del.error);

        // 2. service_list RPC (cross-platform: empty array without systemd, array with systemd)
        let svcs = send_rpc_and_await_response(&mut ws, "rpc-services", "service_list", None).await;
        assert!(svcs.ok, "service_list failed: {:?}", svcs.error);
        assert!(svcs.payload.unwrap().is_array());

        // 3. process_list RPC (Linux reads /proc -> ok array; non-Linux returns clean /proc error)
        let procs = send_rpc_and_await_response(&mut ws, "rpc-procs", "process_list", None).await;
        #[cfg(target_os = "linux")]
        {
            assert!(procs.ok, "process_list failed on Linux: {:?}", procs.error);
            assert!(procs.payload.unwrap().is_array());
        }
        #[cfg(not(target_os = "linux"))]
        {
            if procs.ok {
                assert!(procs.payload.unwrap().is_array());
            } else {
                assert!(
                    procs.error.as_deref().unwrap_or("").contains("/proc"),
                    "unexpected process_list error: {:?}",
                    procs.error
                );
            }
        }

        // 4. Unknown op & malformed RPC request payloads return structured error responses
        let unknown =
            send_rpc_and_await_response(&mut ws, "rpc-unknown", "unsupported_op_xyz", None).await;
        assert!(!unknown.ok);
        assert!(unknown
            .error
            .as_deref()
            .unwrap_or("")
            .contains("unknown RPC operation"));

        send_env(
            &mut ws,
            &Envelope {
                msg_type: "request".to_string(),
                id: Some("rpc-malformed".to_string()),
                payload: Some(json!({ "not_op": 123 })),
            },
        )
        .await;
        let deadline = tokio::time::Instant::now() + Duration::from_secs(5);
        loop {
            let rem = deadline.saturating_duration_since(tokio::time::Instant::now());
            let env = recv_env(&mut ws, rem).await;
            if env.msg_type == "response" && env.id.as_deref() == Some("rpc-malformed") {
                let r: RpcResponse = serde_json::from_value(env.payload.unwrap()).unwrap();
                assert!(!r.ok);
                assert!(r.error.unwrap_or_default().contains("invalid RPC request"));
                break;
            }
        }

        // 5. Push TCP and HTTP monitors via monitors_sync and verify monitor_result frames
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "monitors_sync".to_string(),
                id: None,
                payload: Some(json!({
                    "monitors": [
                        MonitorSpec {
                            id: "mon-tcp-1".to_string(),
                            name: "Local TCP".to_string(),
                            monitor_type: "tcp".to_string(),
                            target: tcp_probe_addr.to_string(),
                            interval_sec: 5,
                            timeout_sec: 2,
                        },
                        MonitorSpec {
                            id: "mon-http-1".to_string(),
                            name: "Local HTTP".to_string(),
                            monitor_type: "http".to_string(),
                            target: format!("http://{}/health", http_probe_addr),
                            interval_sec: 5,
                            timeout_sec: 2,
                        },
                    ]
                })),
            },
        )
        .await;

        let mut got_tcp = false;
        let mut got_http = false;
        let mon_deadline = tokio::time::Instant::now() + Duration::from_secs(12);
        while !(got_tcp && got_http) {
            let rem = mon_deadline.saturating_duration_since(tokio::time::Instant::now());
            assert!(
                !rem.is_zero(),
                "timed out waiting for monitor_result frames (tcp={}, http={})",
                got_tcp,
                got_http
            );
            let env = recv_env(&mut ws, rem).await;
            if env.msg_type == "monitor_result" {
                let res: MonitorResultPayload =
                    serde_json::from_value(env.payload.unwrap()).expect("MonitorResultPayload");
                if res.monitor_id == "mon-tcp-1" {
                    // H-4 SSRF hardening blocks loopback monitor probes end-to-end.
                    assert!(!res.success, "loopback TCP monitor should be blocked by SSRF guard");
                    assert!(
                        res.error_msg.contains("blocked"),
                        "unexpected TCP monitor error: {}",
                        res.error_msg
                    );
                    got_tcp = true;
                } else if res.monitor_id == "mon-http-1" {
                    assert!(!res.success, "loopback HTTP monitor should be blocked by SSRF guard");
                    assert!(
                        res.error_msg.contains("blocked"),
                        "unexpected HTTP monitor error: {}",
                        res.error_msg
                    );
                    got_http = true;
                }
            }
        }

        // Drop WS stream to verify clean EOF termination
        drop(ws);
    });

    let cfg = make_config(
        format!("http://{}", addr),
        "node-ws-rpc",
        "ifnd_rpc_token",
        true,
        true,
        true,
        true,
    );
    let cfg_lock = Arc::new(RwLock::new(cfg.clone()));

    let agent_task = tokio::spawn(async move {
        connect_and_serve(cfg_lock, &cfg, &cfg_path, &cfg).await
    });

    timeout(Duration::from_secs(15), server)
        .await
        .expect("WS server timed out")
        .expect("WS server task panicked");
    tcp_probe_task.abort();
    http_probe_task.abort();

    let report = timeout(Duration::from_secs(5), agent_task)
        .await
        .expect("connect_and_serve did not stop promptly after server drop")
        .expect("agent task panicked");

    // Dropping the TCP socket without a CloseFrame yields either clean Ok(()) or a reset error
    // depending on OS TCP teardown timing; either way the session must terminate promptly.
    assert!(!report.was_healthy);
}

#[tokio::test]
async fn ws_local_capability_ceiling_enforced_against_permissive_master() {
    let tmp = TempDirGuard::new("infoflow-ws-ceiling");
    let cfg_path = tmp.path().join("config.toml");
    let target_dir = tmp.path().to_string_lossy().into_owned();
    let target_file = tmp.path().join("blocked.txt").to_string_lossy().into_owned();

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind WS mock master");
    let addr = listener.local_addr().unwrap();
    let master_url = format!("http://{}", addr);
    let master_url_srv = master_url.clone();

    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.expect("accept WS TCP");
        let mut ws = accept_hdr_async(stream, |_req: &Request, resp: Response| Ok(resp))
            .await
            .expect("WS handshake");

        let _ = wait_for_msg_type(&mut ws, "hello", Duration::from_secs(5)).await;

        // Master tries to enable EVERY capability via welcome AND config_sync
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "welcome".to_string(),
                id: None,
                payload: serde_json::to_value(WelcomePayload {
                    node_id: "node-ceiling".to_string(),
                    telemetry_interval_sec: 1,
                    telemetry_interval_ms: None,
                    auto_update: true,
                    allow_remote_exec: true,
                    allow_terminal: true,
                    allow_file_manage: true,
                    monitors: vec![],
                })
                .ok(),
            },
        )
        .await;
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "config_sync".to_string(),
                id: None,
                payload: serde_json::to_value(ConfigSyncPayload {
                    auto_update: Some(true),
                    allow_remote_exec: Some(true),
                    allow_terminal: Some(true),
                    allow_file_manage: Some(true),
                })
                .ok(),
            },
        )
        .await;

        // 1. allow_remote_exec ceiling: exec, process_signal, service_action, power all rejected
        let exec_resp = send_rpc_and_await_response(
            &mut ws,
            "ceil-exec",
            "exec",
            Some(json!({ "command": "echo should-never-run" })),
        )
        .await;
        assert!(!exec_resp.ok);
        assert!(exec_resp
            .error
            .as_deref()
            .unwrap_or("")
            .contains("remote execution disabled"));

        let sig_resp = send_rpc_and_await_response(
            &mut ws,
            "ceil-sig",
            "process_signal",
            Some(json!({ "pid": 99999, "signal": "SIGTERM" })),
        )
        .await;
        assert!(!sig_resp.ok);
        assert!(sig_resp
            .error
            .as_deref()
            .unwrap_or("")
            .contains("remote exec"));

        let svc_resp = send_rpc_and_await_response(
            &mut ws,
            "ceil-svc",
            "service_action",
            Some(json!({ "name": "nginx.service", "action": "restart" })),
        )
        .await;
        assert!(!svc_resp.ok);
        assert!(svc_resp
            .error
            .as_deref()
            .unwrap_or("")
            .contains("remote exec"));

        for action in ["restart_agent", "reboot", "shutdown", "uninstall"] {
            let pwr_resp = send_rpc_and_await_response(
                &mut ws,
                &format!("ceil-power-{}", action),
                "power",
                Some(json!({ "action": action })),
            )
            .await;
            assert!(!pwr_resp.ok, "power {} must be rejected", action);
            assert!(pwr_resp
                .error
                .as_deref()
                .unwrap_or("")
                .contains("remote exec"));
        }

        // 2. allow_file_manage ceiling: all 6 file RPC ops strictly rejected
        let file_ops = [
            ("file_list", json!({ "path": target_dir })),
            ("file_read", json!({ "path": target_file })),
            (
                "file_write",
                json!({ "path": target_file, "content_b64": B64.encode(b"blocked") }),
            ),
            ("file_mkdir", json!({ "path": format!("{}/sub", target_dir) })),
            (
                "file_rename",
                json!({ "from": target_file, "to": format!("{}/moved", target_dir) }),
            ),
            ("file_delete", json!({ "path": target_file })),
        ];
        for (op, payload) in file_ops {
            let resp = send_rpc_and_await_response(
                &mut ws,
                &format!("ceil-{}", op),
                op,
                Some(payload),
            )
            .await;
            assert!(!resp.ok, "{} must be rejected", op);
            assert!(
                resp.error
                    .as_deref()
                    .unwrap_or("")
                    .contains("file management disabled"),
                "unexpected error for {}: {:?}",
                op,
                resp.error
            );
        }

        // 3. allow_terminal ceiling: pty_open strictly rejected with pty_exit
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "pty_open".to_string(),
                id: None,
                payload: Some(json!({
                    "session_id": "sess-denied-1",
                    "cols": 80,
                    "rows": 24
                })),
            },
        )
        .await;
        let pty_exit = wait_for_msg_type(&mut ws, "pty_exit", Duration::from_secs(5)).await;
        let pty_payload = pty_exit.payload.expect("pty_exit payload");
        assert_eq!(pty_payload["session_id"], "sess-denied-1");
        assert_eq!(pty_payload["exit_code"], -1);
        assert!(pty_payload["reason"]
            .as_str()
            .unwrap_or("")
            .contains("terminal disabled"));

        // 4. auto_update ceiling: server-pushed update strictly rejected with update_status failed
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "update".to_string(),
                id: None,
                payload: Some(json!({
                    "release_id": "rel-denied-1",
                    "version": "9.9.9",
                    "download_url": format!("{}/api/v1/agent/releases/rel-denied-1/download", master_url_srv),
                    "sha256": "a".repeat(64),
                    "size_bytes": 128
                })),
            },
        )
        .await;
        let upd_status = wait_for_msg_type(&mut ws, "update_status", Duration::from_secs(5)).await;
        let upd_payload = upd_status.payload.expect("update_status payload");
        assert_eq!(upd_payload["release_id"], "rel-denied-1");
        assert_eq!(upd_payload["version"], "9.9.9");
        assert_eq!(upd_payload["stage"], "failed");
        assert!(upd_payload["message"]
            .as_str()
            .unwrap_or("")
            .contains("auto-update disabled"));

        ws.close(Some(CloseFrame {
            code: CloseCode::Normal,
            reason: "ceiling verified".into(),
        }))
        .await
        .expect("send close");
    });

    // Local AgentConfig disables ALL 4 capabilities
    let local_policy = make_config(
        master_url,
        "node-ceiling",
        "ifnd_ceiling_tok",
        false,
        false,
        false,
        false,
    );
    let cfg_lock = Arc::new(RwLock::new(local_policy.clone()));

    let cfg_lock_agent = cfg_lock.clone();
    let agent_task = tokio::spawn(async move {
        connect_and_serve(cfg_lock_agent, &local_policy, &cfg_path, &local_policy).await
    });

    timeout(Duration::from_secs(10), server)
        .await
        .expect("WS server timed out")
        .expect("WS server task panicked");

    let _report = timeout(Duration::from_secs(5), agent_task)
        .await
        .expect("connect_and_serve did not stop promptly after close")
        .expect("agent task panicked");

    // Verify effective runtime config remained locked at false
    let effective = cfg_lock.read().await;
    assert!(!effective.allow_remote_exec);
    assert!(!effective.allow_terminal);
    assert!(!effective.allow_file_manage);
    assert!(!effective.auto_update);
}

#[tokio::test]
async fn ws_master_config_sync_can_restrict_below_local_ceiling() {
    let tmp = TempDirGuard::new("infoflow-ws-restrict");
    let cfg_path = tmp.path().join("config.toml");
    let dir_str = tmp.path().to_string_lossy().into_owned();

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind WS mock master");
    let addr = listener.local_addr().unwrap();
    let master_url = format!("http://{}", addr);
    let master_url_srv = master_url.clone();

    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.expect("accept WS TCP");
        let mut ws = accept_hdr_async(stream, |_req: &Request, resp: Response| Ok(resp))
            .await
            .expect("WS handshake");

        let _ = wait_for_msg_type(&mut ws, "hello", Duration::from_secs(5)).await;

        send_env(
            &mut ws,
            &Envelope {
                msg_type: "welcome".to_string(),
                id: None,
                payload: serde_json::to_value(WelcomePayload {
                    node_id: "node-restrict".to_string(),
                    telemetry_interval_sec: 1,
                    telemetry_interval_ms: None,
                    auto_update: true,
                    allow_remote_exec: true,
                    allow_terminal: true,
                    allow_file_manage: true,
                    monitors: vec![],
                })
                .ok(),
            },
        )
        .await;

        // Initially file_list works
        let ok_before = send_rpc_and_await_response(
            &mut ws,
            "ls-before",
            "file_list",
            Some(json!({ "path": dir_str })),
        )
        .await;
        assert!(ok_before.ok, "file_list before restriction should succeed");

        // Master dynamically restricts all 4 capabilities via config_sync
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "config_sync".to_string(),
                id: None,
                payload: serde_json::to_value(ConfigSyncPayload {
                    auto_update: Some(false),
                    allow_remote_exec: Some(false),
                    allow_terminal: Some(false),
                    allow_file_manage: Some(false),
                })
                .ok(),
            },
        )
        .await;

        let ls_denied = send_rpc_and_await_response(
            &mut ws,
            "ls-denied",
            "file_list",
            Some(json!({ "path": dir_str })),
        )
        .await;
        assert!(!ls_denied.ok);
        assert!(ls_denied
            .error
            .as_deref()
            .unwrap_or("")
            .contains("file management disabled"));

        let exec_denied = send_rpc_and_await_response(
            &mut ws,
            "exec-denied",
            "exec",
            Some(json!({ "command": "echo no" })),
        )
        .await;
        assert!(!exec_denied.ok);
        assert!(exec_denied
            .error
            .as_deref()
            .unwrap_or("")
            .contains("remote execution disabled"));

        send_env(
            &mut ws,
            &Envelope {
                msg_type: "pty_open".to_string(),
                id: None,
                payload: Some(json!({ "session_id": "sess-restricted" })),
            },
        )
        .await;
        let pty_exit = wait_for_msg_type(&mut ws, "pty_exit", Duration::from_secs(5)).await;
        assert!(pty_exit.payload.unwrap()["reason"]
            .as_str()
            .unwrap_or("")
            .contains("terminal disabled"));

        send_env(
            &mut ws,
            &Envelope {
                msg_type: "update".to_string(),
                id: None,
                payload: Some(json!({
                    "release_id": "rel-restricted",
                    "version": "9.9.9",
                    "download_url": format!("{}/api/v1/agent/releases/rel-restricted/download", master_url_srv),
                    "sha256": "c".repeat(64),
                    "size_bytes": 64
                })),
            },
        )
        .await;
        let upd = wait_for_msg_type(&mut ws, "update_status", Duration::from_secs(5)).await;
        assert_eq!(upd.payload.unwrap()["stage"], "failed");

        // Master re-enables file_manage (permitted because local ceiling is true)
        send_env(
            &mut ws,
            &Envelope {
                msg_type: "config_sync".to_string(),
                id: None,
                payload: serde_json::to_value(ConfigSyncPayload {
                    auto_update: None,
                    allow_remote_exec: None,
                    allow_terminal: None,
                    allow_file_manage: Some(true),
                })
                .ok(),
            },
        )
        .await;
        let ok_after = send_rpc_and_await_response(
            &mut ws,
            "ls-after",
            "file_list",
            Some(json!({ "path": dir_str })),
        )
        .await;
        assert!(
            ok_after.ok,
            "file_list should succeed again after master restores within local ceiling"
        );

        ws.close(Some(CloseFrame {
            code: CloseCode::Normal,
            reason: "done".into(),
        }))
        .await
        .expect("close");
    });

    let local_policy = make_config(
        master_url,
        "node-restrict",
        "ifnd_restrict_tok",
        true,
        true,
        true,
        true,
    );
    let cfg_lock = Arc::new(RwLock::new(local_policy.clone()));

    let agent_task = tokio::spawn(async move {
        connect_and_serve(cfg_lock, &local_policy, &cfg_path, &local_policy).await
    });

    timeout(Duration::from_secs(10), server)
        .await
        .expect("WS server timed out")
        .expect("WS server task panicked");

    let _report = timeout(Duration::from_secs(5), agent_task)
        .await
        .expect("connect_and_serve did not stop promptly after close")
        .expect("agent task panicked");
}

#[tokio::test]
async fn ws_auth_rejection_terminates_cleanly() {
    for (status, body_text, expected_code) in [
        (StatusCode::FORBIDDEN, "NODE_REVOKED", "403"),
        (StatusCode::UNAUTHORIZED, "INVALID_TOKEN", "401"),
    ] {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .expect("bind WS mock master");
        let addr = listener.local_addr().unwrap();

        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept WS TCP");
            let res = accept_hdr_async(stream, |_req: &Request, _resp: Response| {
                let err_resp: ErrorResponse = HttpResponse::builder()
                    .status(status)
                    .body(Some(body_text.to_string()))
                    .unwrap();
                Err(err_resp)
            })
            .await;
            assert!(res.is_err(), "server should reject handshake");
        });

        let tmp = TempDirGuard::new("infoflow-ws-auth-reject");
        let cfg_path = tmp.path().join("config.toml");
        let cfg = make_config(
            format!("http://{}", addr),
            "node-revoked",
            "ifnd_bad_token",
            true,
            true,
            true,
            true,
        );
        let cfg_lock = Arc::new(RwLock::new(cfg.clone()));

        let report = timeout(
            Duration::from_secs(5),
            connect_and_serve(cfg_lock, &cfg, &cfg_path, &cfg),
        )
        .await
        .expect("connect_and_serve should return promptly on auth rejection");

        server.await.expect("server task panicked");

        assert!(!report.was_healthy);
        let err = report.result.expect_err("expected auth rejection error");
        assert!(
            err.contains(expected_code),
            "expected HTTP {} in error, got: {}",
            expected_code,
            err
        );
    }
}
