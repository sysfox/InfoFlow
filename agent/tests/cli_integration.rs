use infoflow_agent::config::{AgentConfig, AGENT_VERSION};
use serde_json::Value;
use std::fs;
use std::path::PathBuf;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::process::Command;
use tokio::sync::oneshot;

const BIN_PATH: &str = env!("CARGO_BIN_EXE_infoflow-agent");

struct TempDirGuard(PathBuf);

impl TempDirGuard {
    fn new(prefix: &str) -> Self {
        let dir = std::env::temp_dir().join(format!("{}-{}", prefix, uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).expect("failed to create temp test dir");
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

struct CapturedHttpRequest {
    method: String,
    path: String,
    body: Vec<u8>,
}

async fn read_http_request(stream: &mut TcpStream) -> CapturedHttpRequest {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 4096];
    let header_end = loop {
        let n = stream.read(&mut chunk).await.expect("read request headers");
        assert!(n > 0, "unexpected EOF while reading HTTP headers");
        buf.extend_from_slice(&chunk[..n]);
        if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos + 4;
        }
    };

    let header_text = String::from_utf8_lossy(&buf[..header_end]).into_owned();
    let mut lines = header_text.lines();
    let request_line = lines.next().expect("missing HTTP request line");
    let mut parts = request_line.split_whitespace();
    let method = parts.next().unwrap_or("").to_string();
    let path = parts.next().unwrap_or("").to_string();

    let mut content_length: usize = 0;
    for line in lines {
        if let Some((k, v)) = line.split_once(':') {
            if k.trim().eq_ignore_ascii_case("content-length") {
                content_length = v.trim().parse().unwrap_or(0);
            }
        }
    }

    while buf.len() < header_end + content_length {
        let n = stream.read(&mut chunk).await.expect("read request body");
        if n == 0 {
            break;
        }
        buf.extend_from_slice(&chunk[..n]);
    }

    let body = buf[header_end..header_end + content_length.min(buf.len() - header_end)].to_vec();
    CapturedHttpRequest { method, path, body }
}

async fn write_http_response(
    stream: &mut TcpStream,
    status_line: &str,
    extra_headers: &[(&str, &str)],
    body: &str,
) {
    let mut resp = format!(
        "HTTP/1.1 {}\r\nContent-Length: {}\r\nConnection: close\r\n",
        status_line,
        body.len()
    );
    for (k, v) in extra_headers {
        resp.push_str(&format!("{}: {}\r\n", k, v));
    }
    resp.push_str("\r\n");
    resp.push_str(body);
    stream
        .write_all(resp.as_bytes())
        .await
        .expect("write HTTP response");
    let _ = stream.shutdown().await;
}

#[tokio::test]
async fn cli_version_subcommand_and_flag() {
    let out = Command::new(BIN_PATH)
        .arg("version")
        .output()
        .await
        .expect("failed to execute version subcommand");
    assert!(out.status.success(), "version subcommand failed");
    let stdout = String::from_utf8_lossy(&out.stdout);
    assert_eq!(stdout.trim(), format!("infoflow-agent {}", AGENT_VERSION));

    let flag_out = Command::new(BIN_PATH)
        .arg("--version")
        .output()
        .await
        .expect("failed to execute --version flag");
    assert!(flag_out.status.success(), "--version flag failed");
    let flag_stdout = String::from_utf8_lossy(&flag_out.stdout);
    assert_eq!(
        flag_stdout.trim(),
        format!("infoflow-agent {}", AGENT_VERSION)
    );
}

#[tokio::test]
async fn cli_status_missing_and_existing_config() {
    let tmp = TempDirGuard::new("infoflow-cli-status");
    let cfg_path = tmp.path().join("config.toml");

    // Missing config exits non-zero and prints version + error
    let missing = Command::new(BIN_PATH)
        .args(["status", "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("failed to execute status with missing config");
    assert!(
        !missing.status.success(),
        "expected non-zero exit when config is missing"
    );
    let missing_stdout = String::from_utf8_lossy(&missing.stdout);
    let missing_stderr = String::from_utf8_lossy(&missing.stderr);
    assert!(missing_stdout.contains(&format!("version: {}", AGENT_VERSION)));
    assert!(
        missing_stderr.contains("not enrolled"),
        "expected 'not enrolled' on stderr, got: {}",
        missing_stderr
    );

    // Existing config exits 0 and prints all expected fields without leaking node_token
    let cfg = AgentConfig {
        master_url: "https://panel.example.test".to_string(),
        node_id: "node-status-42".to_string(),
        node_token: "ifnd_super_secret_must_not_print".to_string(),
        telemetry_interval_sec: 3,
        auto_update: false,
        auto_update_check_sec: 3600,
        allow_remote_exec: true,
        allow_terminal: false,
        allow_file_manage: true,
        allow_printer_control: false,
    };
    cfg.save_atomic(&cfg_path).expect("save test config");

    let ok = Command::new(BIN_PATH)
        .args(["status", "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("failed to execute status with existing config");
    assert!(
        ok.status.success(),
        "status failed unexpectedly: {}",
        String::from_utf8_lossy(&ok.stderr)
    );
    let stdout = String::from_utf8_lossy(&ok.stdout);
    let stderr = String::from_utf8_lossy(&ok.stderr);
    assert!(stdout.contains(&format!("version: {}", AGENT_VERSION)));
    assert!(stdout.contains("master_url: https://panel.example.test"));
    assert!(stdout.contains("node_id: node-status-42"));
    assert!(stdout.contains("auto_update: false"));
    assert!(stdout.contains("allow_remote_exec: true"));
    assert!(stdout.contains("allow_terminal: false"));
    assert!(stdout.contains("allow_file_manage: true"));
    assert!(
        !stdout.contains(&cfg.node_token) && !stderr.contains(&cfg.node_token),
        "status output must never expose node_token"
    );
}

#[tokio::test]
async fn cli_uninstall_removes_config_and_is_idempotent() {
    let tmp = TempDirGuard::new("infoflow-cli-uninstall");
    let cfg_path = tmp.path().join("config.toml");

    let cfg = AgentConfig {
        master_url: "http://127.0.0.1:8080".to_string(),
        node_id: "node-uninstall-1".to_string(),
        node_token: "ifnd_uninstall_tok".to_string(),
        telemetry_interval_sec: 2,
        auto_update: true,
        auto_update_check_sec: 3600,
        allow_remote_exec: true,
        allow_terminal: true,
        allow_file_manage: true,
        allow_printer_control: false,
    };
    cfg.save_atomic(&cfg_path).expect("save config");
    assert!(cfg_path.exists());

    // First uninstall removes existing config file
    let first = Command::new(BIN_PATH)
        .args(["uninstall", "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("failed to run uninstall");
    assert!(
        first.status.success(),
        "first uninstall failed: {}",
        String::from_utf8_lossy(&first.stderr)
    );
    assert!(!cfg_path.exists(), "config file should be removed");

    // Second uninstall when already absent succeeds idempotently
    let second = Command::new(BIN_PATH)
        .args(["uninstall", "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("failed to run second uninstall");
    assert!(
        second.status.success(),
        "idempotent uninstall failed: {}",
        String::from_utf8_lossy(&second.stderr)
    );
    assert!(!cfg_path.exists());
}

#[tokio::test]
async fn cli_enroll_env_var_and_disabled_capability_flags() {
    let tmp = TempDirGuard::new("infoflow-cli-enroll-ok");
    let cfg_path = tmp.path().join("nested").join("config.toml");

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock master");
    let addr = listener.local_addr().unwrap();
    let (req_tx, req_rx) = oneshot::channel::<CapturedHttpRequest>();

    let server = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.expect("accept enroll connection");
        let captured = read_http_request(&mut stream).await;
        let response_body = serde_json::json!({
            "data": {
                "node_id": "node-enrolled-9001",
                "node_token": "ifnd_issued_token_abc123",
                "telemetry_interval_sec": 7
            }
        })
        .to_string();
        write_http_response(
            &mut stream,
            "200 OK",
            &[("Content-Type", "application/json")],
            &response_body,
        )
        .await;
        let _ = req_tx.send(captured);
    });

    let auth_code = "ifac_env_secret_code_777";
    let master_url = format!("http://{}", addr);

    // Invoke real binary using INFOFLOW_AUTH_CODE env var (no --auth-code in argv)
    let out = Command::new(BIN_PATH)
        .env("INFOFLOW_AUTH_CODE", auth_code)
        .args([
            "enroll",
            "--master",
            &master_url,
            "--name",
            "edge-node-01",
            "--no-exec",
            "--no-terminal",
            "--no-files",
            "--no-auto-update",
            "--config",
        ])
        .arg(&cfg_path)
        .output()
        .await
        .expect("failed to execute enroll");

    server.await.expect("mock server task panicked");
    assert!(
        out.status.success(),
        "enroll failed: stdout={} stderr={}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );

    let stdout = String::from_utf8_lossy(&out.stdout);
    assert!(stdout.contains("node_id=node-enrolled-9001"));

    // Verify captured HTTP enrollment request payload
    let captured = req_rx.await.expect("expected captured HTTP request");
    assert_eq!(captured.method, "POST");
    assert_eq!(captured.path, "/api/v1/agent/enroll");
    let body_json: Value =
        serde_json::from_slice(&captured.body).expect("enroll body must be valid JSON");
    assert_eq!(body_json["auth_code"], auth_code);
    assert_eq!(body_json["name"], "edge-node-01");
    assert_eq!(body_json["agent_version"], AGENT_VERSION);
    assert_eq!(body_json["auto_update"], false);
    assert_eq!(body_json["allow_remote_exec"], false);
    assert_eq!(body_json["allow_terminal"], false);
    assert_eq!(body_json["allow_file_manage"], false);
    assert!(!body_json["machine_id"].as_str().unwrap_or("").is_empty());

    // Verify saved TOML file contents and security invariants
    let raw_toml = fs::read_to_string(&cfg_path).expect("read saved config.toml");
    assert!(raw_toml.contains("node-enrolled-9001"));
    assert!(raw_toml.contains("ifnd_issued_token_abc123"));
    assert!(
        !raw_toml.contains("auth_code") && !raw_toml.contains(auth_code),
        "saved config.toml must never persist auth_code: {}",
        raw_toml
    );

    // Ensure no leftover atomic temp files in config directory
    for entry in fs::read_dir(cfg_path.parent().unwrap()).unwrap().flatten() {
        let name = entry.file_name().to_string_lossy().into_owned();
        assert!(!name.contains(".tmp."), "leaked temp config file: {}", name);
    }

    // Verify parsed AgentConfig enforces all disabled capabilities
    let loaded = AgentConfig::load(&cfg_path).expect("load saved AgentConfig");
    assert_eq!(loaded.master_url, master_url);
    assert_eq!(loaded.node_id, "node-enrolled-9001");
    assert_eq!(loaded.node_token, "ifnd_issued_token_abc123");
    assert_eq!(loaded.telemetry_interval_sec, 7);
    assert!(!loaded.auto_update);
    assert!(!loaded.allow_remote_exec);
    assert!(!loaded.allow_terminal);
    assert!(!loaded.allow_file_manage);

    // Follow-up `status` against saved config succeeds and displays disabled flags
    let status_out = Command::new(BIN_PATH)
        .args(["status", "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("run status after enroll");
    assert!(status_out.status.success());
    let status_stdout = String::from_utf8_lossy(&status_out.stdout);
    assert!(status_stdout.contains("node_id: node-enrolled-9001"));
    assert!(status_stdout.contains("auto_update: false"));
    assert!(status_stdout.contains("allow_remote_exec: false"));
    assert!(status_stdout.contains("allow_terminal: false"));
    assert!(status_stdout.contains("allow_file_manage: false"));
}

#[tokio::test]
async fn cli_enroll_default_capabilities_enabled() {
    let tmp = TempDirGuard::new("infoflow-cli-enroll-defaults");
    let cfg_path = tmp.path().join("config.toml");

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock master");
    let addr = listener.local_addr().unwrap();
    let (req_tx, req_rx) = oneshot::channel::<CapturedHttpRequest>();

    let server = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.expect("accept enroll");
        let captured = read_http_request(&mut stream).await;
        let body = serde_json::json!({
            "data": {
                "node_id": "node-default-caps",
                "node_token": "ifnd_default_caps_tok"
            }
        })
        .to_string();
        write_http_response(
            &mut stream,
            "200 OK",
            &[("Content-Type", "application/json")],
            &body,
        )
        .await;
        let _ = req_tx.send(captured);
    });

    let out = Command::new(BIN_PATH)
        .env("INFOFLOW_AUTH_CODE", "ifac_default_caps_123")
        .args(["enroll", "--master", &format!("http://{}", addr), "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("execute enroll");

    server.await.expect("server panicked");
    assert!(
        out.status.success(),
        "enroll failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );

    let captured = req_rx.await.unwrap();
    let body_json: Value = serde_json::from_slice(&captured.body).unwrap();
    assert_eq!(body_json["auto_update"], true);
    assert_eq!(body_json["allow_remote_exec"], true);
    assert_eq!(body_json["allow_terminal"], true);
    assert_eq!(body_json["allow_file_manage"], true);

    let loaded = AgentConfig::load(&cfg_path).unwrap();
    assert!(loaded.auto_update);
    assert!(loaded.allow_remote_exec);
    assert!(loaded.allow_terminal);
    assert!(loaded.allow_file_manage);
    assert_eq!(loaded.telemetry_interval_sec, 2);
}

#[tokio::test]
async fn cli_enroll_master_403_exits_nonzero_without_writing_config() {
    let tmp = TempDirGuard::new("infoflow-cli-enroll-403");
    let cfg_path = tmp.path().join("config.toml");

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock master");
    let addr = listener.local_addr().unwrap();

    let server = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.expect("accept enroll");
        let _ = read_http_request(&mut stream).await;
        write_http_response(
            &mut stream,
            "403 Forbidden",
            &[("Content-Type", "application/json")],
            r#"{"error":"invalid or expired auth code"}"#,
        )
        .await;
    });

    let out = Command::new(BIN_PATH)
        .env("INFOFLOW_AUTH_CODE", "ifac_revoked_code")
        .args(["enroll", "--master", &format!("http://{}", addr), "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("execute enroll");

    server.await.expect("server panicked");
    assert!(
        !out.status.success(),
        "expected non-zero exit when master rejects enroll with 403"
    );
    let stderr = String::from_utf8_lossy(&out.stderr);
    assert!(
        stderr.contains("403"),
        "expected HTTP 403 in stderr, got: {}",
        stderr
    );
    assert!(
        !cfg_path.exists(),
        "config file must not be written when enrollment fails"
    );
}

#[tokio::test]
async fn cli_enroll_rejects_http_redirect() {
    let tmp = TempDirGuard::new("infoflow-cli-enroll-302");
    let cfg_path = tmp.path().join("config.toml");

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock master");
    let addr = listener.local_addr().unwrap();
    let redirect_hits = Arc::new(AtomicUsize::new(0));
    let redirect_hits_srv = redirect_hits.clone();

    let server = tokio::spawn(async move {
        if let Ok((mut stream, _)) = listener.accept().await {
            let req = read_http_request(&mut stream).await;
            if req.path == "/redirected" {
                redirect_hits_srv.fetch_add(1, Ordering::SeqCst);
            }
            let location = format!("http://{}/redirected", addr);
            write_http_response(
                &mut stream,
                "302 Found",
                &[("Location", location.as_str())],
                "",
            )
            .await;
        }
    });

    let out = Command::new(BIN_PATH)
        .env("INFOFLOW_AUTH_CODE", "ifac_redirect_test")
        .args(["enroll", "--master", &format!("http://{}", addr), "--config"])
        .arg(&cfg_path)
        .output()
        .await
        .expect("execute enroll");

    server.await.expect("server panicked");
    assert!(
        !out.status.success(),
        "enroll must fail on HTTP 302 redirect"
    );
    let stderr = String::from_utf8_lossy(&out.stderr);
    assert!(stderr.contains("302"), "stderr was: {}", stderr);
    assert!(!cfg_path.exists());
    assert_eq!(
        redirect_hits.load(Ordering::SeqCst),
        0,
        "enroll client must never follow HTTP redirects"
    );
}
