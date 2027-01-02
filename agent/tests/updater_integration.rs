use infoflow_agent::config::{AgentConfig, AGENT_VERSION};
use infoflow_agent::protocol::{Envelope, UpdateCommandPayload};
use infoflow_agent::updater::{
    self, check_and_apply_latest, perform_update, validate_expected_size, verify_digest_hex,
    verify_smoke_version_output, MAX_UPDATE_BYTES,
};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::fs;
use std::path::PathBuf;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{mpsc, oneshot, Mutex, Notify};

// Serialize updater tests within this binary because updater::perform_update uses a
// process-global update lock; concurrency contention is explicitly tested inside
// `updater_concurrent_update_serialization`.
static TEST_SERIAL: Mutex<()> = Mutex::const_new(());

fn sha256_hex(bytes: &[u8]) -> String {
    let mut h = Sha256::new();
    h.update(bytes);
    hex::encode(h.finalize())
}

fn make_agent_config(master_url: String) -> AgentConfig {
    AgentConfig {
        master_url,
        node_id: "node-upd-it".to_string(),
        node_token: "ifnd_upd_secret_tok".to_string(),
        telemetry_interval_sec: 2,
        auto_update: true,
        auto_update_check_sec: 3600,
        allow_remote_exec: true,
        allow_terminal: true,
        allow_file_manage: true,
        allow_printer_control: false,
    }
}

fn count_leaked_update_tmp_files() -> usize {
    let exe_dir = std::env::current_exe()
        .expect("current_exe")
        .parent()
        .expect("exe parent")
        .to_path_buf();
    fs::read_dir(exe_dir)
        .expect("read exe dir")
        .flatten()
        .filter(|e| {
            e.file_name()
                .to_string_lossy()
                .starts_with(".infoflow-agent.update.")
        })
        .count()
}

fn drain_stages(rx: &mut mpsc::Receiver<Envelope>) -> Vec<(String, Option<String>)> {
    let mut out = Vec::new();
    while let Ok(env) = rx.try_recv() {
        assert_eq!(env.msg_type, "update_status");
        let payload = env.payload.expect("update_status payload");
        let stage = payload["stage"].as_str().unwrap_or("").to_string();
        let msg = payload["message"].as_str().map(ToOwned::to_owned);
        out.push((stage, msg));
    }
    out
}

struct ParsedHttpRequest {
    path: String,
    headers: HashMap<String, String>,
}

async fn read_http_headers(stream: &mut TcpStream) -> ParsedHttpRequest {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 2048];
    let header_end = loop {
        let n = stream.read(&mut chunk).await.expect("read HTTP request");
        assert!(n > 0, "unexpected EOF reading HTTP headers");
        buf.extend_from_slice(&chunk[..n]);
        if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos + 4;
        }
    };
    let text = String::from_utf8_lossy(&buf[..header_end]);
    let mut lines = text.lines();
    let first = lines.next().unwrap_or("");
    let path = first.split_whitespace().nth(1).unwrap_or("").to_string();
    let mut headers = HashMap::new();
    for line in lines {
        if let Some((k, v)) = line.split_once(':') {
            headers.insert(k.trim().to_ascii_lowercase(), v.trim().to_string());
        }
    }
    ParsedHttpRequest { path, headers }
}

#[tokio::test]
async fn updater_matching_sha256_passes_download_and_verification_with_auth_headers() {
    let _serial = TEST_SERIAL.lock().await;
    let baseline_tmps = count_leaked_update_tmp_files();

    let payload = b"mock-infoflow-agent-binary-payload-v9.9.9".to_vec();
    let expected_sha = sha256_hex(&payload);
    assert!(verify_digest_hex(&expected_sha, &expected_sha.to_uppercase()).is_ok());
    assert!(verify_smoke_version_output("infoflow-agent 9.9.9\n", "9.9.9").is_ok());

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock update server");
    let addr = listener.local_addr().unwrap();
    let (hdr_tx, hdr_rx) = oneshot::channel::<ParsedHttpRequest>();
    let payload_srv = payload.clone();

    let server = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.expect("accept download");
        let parsed = read_http_headers(&mut stream).await;
        let head = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            payload_srv.len()
        );
        stream.write_all(head.as_bytes()).await.unwrap();
        stream.write_all(&payload_srv).await.unwrap();
        let _ = stream.shutdown().await;
        let _ = hdr_tx.send(parsed);
    });

    let master_url = format!("http://{}", addr);
    let cfg = make_agent_config(master_url.clone());
    let cmd = UpdateCommandPayload {
        release_id: "rel-match-1".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!("{}/api/v1/agent/releases/rel-match-1/download", master_url),
        sha256: expected_sha,
        signature: String::new(),
        size_bytes: payload.len() as i64,
    };

    let (tx, mut rx) = mpsc::channel(16);
    let res = perform_update(&cfg, &PathBuf::from("/tmp/unused-config.toml"), cmd, &tx).await;
    server.await.expect("mock server panicked");

    // Verify auth headers sent to master download endpoint
    let req = hdr_rx.await.expect("captured download request");
    assert_eq!(req.path, "/api/v1/agent/releases/rel-match-1/download");
    assert_eq!(
        req.headers.get("authorization").map(String::as_str),
        Some("Bearer ifnd_upd_secret_tok")
    );
    assert_eq!(
        req.headers.get("x-node-id").map(String::as_str),
        Some("node-upd-it")
    );

    // Matching SHA-256 must pass `verifying` and advance all the way to `smoke_test`
    // (where non-executable mock bytes safely fail smoke test without touching current_exe).
    assert!(res.is_err());
    let err = res.unwrap_err();
    assert!(
        !err.contains("SHA-256 mismatch"),
        "matching SHA-256 must not fail checksum verification: {}",
        err
    );
    assert!(
        err.contains("smoke test"),
        "expected safe stop at smoke_test stage, got: {}",
        err
    );

    let stages = drain_stages(&mut rx);
    let stage_names: Vec<&str> = stages.iter().map(|(s, _)| s.as_str()).collect();
    assert_eq!(
        stage_names,
        vec!["downloading", "verifying", "smoke_test", "failed"]
    );
    assert_eq!(
        count_leaked_update_tmp_files(),
        baseline_tmps,
        "temp update file must be removed after failure"
    );
}

#[tokio::test]
async fn updater_tampered_sha256_rejected_before_smoke_test() {
    let _serial = TEST_SERIAL.lock().await;
    let baseline_tmps = count_leaked_update_tmp_files();

    let legitimate = b"expected-authentic-binary-bytes-0001";
    let tampered = b"TAMPERED-authentic-binary-bytes-0001";
    assert_eq!(legitimate.len(), tampered.len());
    let expected_sha = sha256_hex(legitimate);

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock update server");
    let addr = listener.local_addr().unwrap();

    let server = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.expect("accept download");
        let _ = read_http_headers(&mut stream).await;
        let head = format!(
            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            tampered.len()
        );
        stream.write_all(head.as_bytes()).await.unwrap();
        stream.write_all(tampered).await.unwrap();
        let _ = stream.shutdown().await;
    });

    let master_url = format!("http://{}", addr);
    let cfg = make_agent_config(master_url.clone());
    let cmd = UpdateCommandPayload {
        release_id: "rel-tampered-1".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!(
            "{}/api/v1/agent/releases/rel-tampered-1/download",
            master_url
        ),
        sha256: expected_sha,
        signature: String::new(),
        size_bytes: legitimate.len() as i64,
    };

    let (tx, mut rx) = mpsc::channel(16);
    let err = perform_update(&cfg, &PathBuf::from("/tmp/unused-config.toml"), cmd, &tx)
        .await
        .expect_err("tampered payload must be rejected");
    server.await.expect("mock server panicked");

    assert!(
        err.contains("SHA-256 mismatch"),
        "expected SHA-256 mismatch error, got: {}",
        err
    );
    let stages = drain_stages(&mut rx);
    let stage_names: Vec<&str> = stages.iter().map(|(s, _)| s.as_str()).collect();
    assert_eq!(
        stage_names,
        vec!["downloading", "verifying", "failed"],
        "smoke_test must never execute for tampered binary"
    );
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);
}

#[tokio::test]
async fn updater_http_302_redirect_strictly_rejected_and_never_followed() {
    let _serial = TEST_SERIAL.lock().await;
    let baseline_tmps = count_leaked_update_tmp_files();

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock redirect server");
    let addr = listener.local_addr().unwrap();
    let redirect_target_hits = Arc::new(AtomicUsize::new(0));
    let hits_srv = redirect_target_hits.clone();

    let server = tokio::spawn(async move {
        // Serve 2 requests: one from perform_update and one from check_and_apply_latest
        for _ in 0..2 {
            let Ok(Ok((mut stream, _))) =
                tokio::time::timeout(Duration::from_secs(5), listener.accept()).await
            else {
                break;
            };
            let parsed = read_http_headers(&mut stream).await;
            if parsed.path.starts_with("/redirect-target") {
                hits_srv.fetch_add(1, Ordering::SeqCst);
            }
            let resp = format!(
                "HTTP/1.1 302 Found\r\nLocation: http://{}/redirect-target\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
                addr
            );
            stream.write_all(resp.as_bytes()).await.unwrap();
            let _ = stream.shutdown().await;
        }
    });

    let master_url = format!("http://{}", addr);
    let cfg = make_agent_config(master_url.clone());
    let cmd = UpdateCommandPayload {
        release_id: "rel-302".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!("{}/api/v1/agent/releases/rel-302/download", master_url),
        sha256: "a".repeat(64),
        signature: String::new(),
        size_bytes: 64,
    };

    let (tx, mut rx) = mpsc::channel(16);
    let err = perform_update(&cfg, &PathBuf::from("/tmp/unused-config.toml"), cmd, &tx)
        .await
        .expect_err("HTTP 302 redirect must be rejected");
    assert!(err.contains("302"), "expected HTTP 302 error, got: {}", err);

    let stages = drain_stages(&mut rx);
    let stage_names: Vec<&str> = stages.iter().map(|(s, _)| s.as_str()).collect();
    assert_eq!(stage_names, vec!["downloading", "failed"]);

    // Also confirm check_and_apply_latest does not follow HTTP 302
    let latest_res =
        check_and_apply_latest(&cfg, &PathBuf::from("/tmp/unused-config.toml"), &tx).await;
    assert!(latest_res.is_ok());

    server.await.expect("redirect server panicked");
    assert_eq!(
        redirect_target_hits.load(Ordering::SeqCst),
        0,
        "updater must never follow HTTP redirects"
    );
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);
}

#[tokio::test]
async fn updater_oversized_and_size_mismatch_payloads_aborted_cleanly() {
    let _serial = TEST_SERIAL.lock().await;
    let baseline_tmps = count_leaked_update_tmp_files();

    assert!(validate_expected_size((MAX_UPDATE_BYTES + 1) as i64, None).is_err());
    assert!(validate_expected_size(0, Some(MAX_UPDATE_BYTES + 1)).is_err());

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock oversized server");
    let addr = listener.local_addr().unwrap();
    let request_hits = Arc::new(AtomicUsize::new(0));
    let hits_srv = request_hits.clone();

    let server = tokio::spawn(async move {
        // Handle 3 network requests: oversized Content-Length, oversized chunked stream, truncated chunked stream
        for _ in 0..3 {
            let (mut stream, _) = listener.accept().await.expect("accept");
            hits_srv.fetch_add(1, Ordering::SeqCst);
            let parsed = read_http_headers(&mut stream).await;
            if parsed.path.ends_with("/oversized-header") {
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                    MAX_UPDATE_BYTES + 1
                );
                let _ = stream.write_all(resp.as_bytes()).await;
            } else if parsed.path.ends_with("/oversized-chunked") {
                let _ = stream
                    .write_all(
                        b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n",
                    )
                    .await;
                // Stream 4096 bytes when declared size_bytes is 64
                let big_chunk = vec![b'X'; 1024];
                for _ in 0..4 {
                    let frame = format!("{:x}\r\n", big_chunk.len());
                    if stream.write_all(frame.as_bytes()).await.is_err() {
                        break;
                    }
                    if stream.write_all(&big_chunk).await.is_err() {
                        break;
                    }
                    if stream.write_all(b"\r\n").await.is_err() {
                        break;
                    }
                }
                let _ = stream.write_all(b"0\r\n\r\n").await;
            } else if parsed.path.ends_with("/truncated-chunked") {
                let body = b"short-payload-only-32-bytes-here";
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n{:x}\r\n{}\r\n0\r\n\r\n",
                    body.len(),
                    std::str::from_utf8(body).unwrap()
                );
                let _ = stream.write_all(resp.as_bytes()).await;
            }
            let _ = stream.shutdown().await;
        }
    });

    let master_url = format!("http://{}", addr);
    let cfg = make_agent_config(master_url.clone());
    let cfg_path = PathBuf::from("/tmp/unused-config.toml");

    // 1. Declared size_bytes > MAX_UPDATE_BYTES rejected before making any HTTP call
    let (tx, mut rx) = mpsc::channel(16);
    let err_declared = perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-over-decl".to_string(),
            version: "9.9.9".to_string(),
            download_url: format!("{}/api/v1/agent/releases/oversized-decl", master_url),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: (MAX_UPDATE_BYTES + 1) as i64,
        },
        &tx,
    )
    .await
    .expect_err("oversized declared size_bytes must fail");
    assert!(err_declared.contains("exceeds maximum limit"));
    assert_eq!(request_hits.load(Ordering::SeqCst), 0);
    let _ = drain_stages(&mut rx);

    // 2. HTTP Content-Length > MAX_UPDATE_BYTES aborted cleanly before reading body
    let err_cl = perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-over-cl".to_string(),
            version: "9.9.9".to_string(),
            download_url: format!("{}/api/v1/agent/releases/oversized-header", master_url),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 0,
        },
        &tx,
    )
    .await
    .expect_err("oversized Content-Length must abort");
    assert!(
        err_cl.contains("exceeds maximum limit"),
        "unexpected Content-Length err: {}",
        err_cl
    );
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);
    let _ = drain_stages(&mut rx);

    // 3. Chunked stream exceeding declared size_bytes aborted mid-stream & temp file deleted
    let err_stream = perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-over-stream".to_string(),
            version: "9.9.9".to_string(),
            download_url: format!("{}/api/v1/agent/releases/oversized-chunked", master_url),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 64,
        },
        &tx,
    )
    .await
    .expect_err("oversized chunked stream must abort");
    assert!(
        err_stream.contains("exceeded declared size_bytes"),
        "unexpected chunked overflow err: {}",
        err_stream
    );
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);
    let _ = drain_stages(&mut rx);

    // 4. Truncated chunked stream shorter than declared size_bytes rejected & temp file deleted
    let err_trunc = perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-trunc".to_string(),
            version: "9.9.9".to_string(),
            download_url: format!("{}/api/v1/agent/releases/truncated-chunked", master_url),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 512,
        },
        &tx,
    )
    .await
    .expect_err("truncated stream must fail");
    assert!(
        err_trunc.contains("size mismatch"),
        "unexpected truncated err: {}",
        err_trunc
    );
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);

    server.await.expect("oversized server panicked");
    assert_eq!(request_hits.load(Ordering::SeqCst), 3);
}

#[tokio::test]
async fn updater_untrusted_origin_rejected_without_contacting_host() {
    let _serial = TEST_SERIAL.lock().await;

    let master_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let master_addr = master_listener.local_addr().unwrap();

    let evil_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let evil_addr = evil_listener.local_addr().unwrap();
    let evil_hits = Arc::new(AtomicUsize::new(0));
    let evil_hits_srv = evil_hits.clone();

    let evil_task = tokio::spawn(async move {
        if let Ok(Ok(_)) = tokio::time::timeout(Duration::from_millis(500), evil_listener.accept())
            .await
        {
            evil_hits_srv.fetch_add(1, Ordering::SeqCst);
        }
    });

    let cfg = make_agent_config(format!("http://{}", master_addr));
    let cmd = UpdateCommandPayload {
        release_id: "rel-evil".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!("http://{}/api/v1/agent/releases/rel-evil/download", evil_addr),
        sha256: "d".repeat(64),
        signature: String::new(),
        size_bytes: 32,
    };

    let (tx, mut rx) = mpsc::channel(8);
    let err = perform_update(&cfg, &PathBuf::from("/tmp/unused-config.toml"), cmd, &tx)
        .await
        .expect_err("cross-origin download must be rejected");
    assert!(err.contains("untrusted origin"), "err: {}", err);
    let stages = drain_stages(&mut rx);
    assert_eq!(stages.len(), 1);
    assert_eq!(stages[0].0, "failed");

    evil_task.await.expect("evil listener task panicked");
    assert_eq!(evil_hits.load(Ordering::SeqCst), 0);
}

#[tokio::test]
async fn updater_concurrent_update_serialization() {
    let _serial = TEST_SERIAL.lock().await;
    let baseline_tmps = count_leaked_update_tmp_files();

    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock concurrency server");
    let addr = listener.local_addr().unwrap();

    let (first_started_tx, first_started_rx) = oneshot::channel::<()>();
    let release_first = Arc::new(Notify::new());
    let release_first_srv = release_first.clone();
    let hits = Arc::new(AtomicUsize::new(0));
    let hits_srv = hits.clone();

    let server = tokio::spawn(async move {
        // Request 1: hold open until notified so update_lock() stays held
        {
            let (mut stream, _) = listener.accept().await.expect("accept update #1");
            hits_srv.fetch_add(1, Ordering::SeqCst);
            let _ = read_http_headers(&mut stream).await;
            let _ = first_started_tx.send(());
            release_first_srv.notified().await;
            let body = b"first-update-body";
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                body.len()
            );
            let _ = stream.write_all(resp.as_bytes()).await;
            let _ = stream.write_all(body).await;
            let _ = stream.shutdown().await;
        }
        // Request 2: subsequent update after first finishes (proving lock was released)
        {
            let (mut stream, _) = listener.accept().await.expect("accept update #3");
            hits_srv.fetch_add(1, Ordering::SeqCst);
            let _ = read_http_headers(&mut stream).await;
            let _ = stream
                .write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                .await;
            let _ = stream.shutdown().await;
        }
    });

    let master_url = format!("http://{}", addr);
    let cfg = make_agent_config(master_url.clone());
    let cfg_path = PathBuf::from("/tmp/unused-config.toml");

    // Launch Update #1 in background; it holds the global update lock while downloading
    let (tx1, mut rx1) = mpsc::channel(16);
    let cfg1 = cfg.clone();
    let cfg_path1 = cfg_path.clone();
    let cmd1 = UpdateCommandPayload {
        release_id: "rel-conc-1".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!("{}/api/v1/agent/releases/rel-conc-1/download", master_url),
        sha256: "e".repeat(64),
        signature: String::new(),
        size_bytes: 17,
    };
    let task1 = tokio::spawn(async move { perform_update(&cfg1, &cfg_path1, cmd1, &tx1).await });

    // Wait until Update #1 has definitely acquired the update lock and reached the HTTP server
    tokio::time::timeout(Duration::from_secs(5), first_started_rx)
        .await
        .expect("timed out waiting for update #1 to start")
        .expect("first_started channel closed");

    // Launch Update #2 concurrently -> MUST be immediately rejected without hitting network
    let (tx2, mut rx2) = mpsc::channel(16);
    let cmd2 = UpdateCommandPayload {
        release_id: "rel-conc-2".to_string(),
        version: "9.9.9".to_string(),
        download_url: format!("{}/api/v1/agent/releases/rel-conc-2/download", master_url),
        sha256: "f".repeat(64),
        signature: String::new(),
        size_bytes: 17,
    };
    let err2 = perform_update(&cfg, &cfg_path, cmd2, &tx2)
        .await
        .expect_err("second concurrent update must be rejected");
    assert!(
        err2.contains("already in progress"),
        "expected concurrent lock rejection, got: {}",
        err2
    );
    let stages2 = drain_stages(&mut rx2);
    assert_eq!(stages2.len(), 1);
    assert_eq!(stages2[0].0, "failed");
    assert_eq!(
        hits.load(Ordering::SeqCst),
        1,
        "rejected concurrent update must not initiate a second download"
    );

    // Release Update #1 and verify it finishes cleanly and releases the lock
    release_first.notify_one();
    let res1 = tokio::time::timeout(Duration::from_secs(5), task1)
        .await
        .expect("update #1 hung")
        .expect("update #1 panicked");
    assert!(res1.is_err());
    assert!(res1.unwrap_err().contains("SHA-256 mismatch"));
    let _ = drain_stages(&mut rx1);

    // Verify up-to-date check succeeds after lock release
    let (tx_cur, mut rx_cur) = mpsc::channel(8);
    updater::perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-same".to_string(),
            version: AGENT_VERSION.to_string(),
            download_url: format!("{}/api/v1/agent/releases/rel-same/download", master_url),
            sha256: "0".repeat(64),
            signature: String::new(),
            size_bytes: 0,
        },
        &tx_cur,
    )
    .await
    .expect("up-to-date update should succeed");
    let stages_cur = drain_stages(&mut rx_cur);
    assert_eq!(stages_cur[0].0, "up_to_date");

    // Verify another real download acquires the released lock and hits the server
    let (tx3, mut rx3) = mpsc::channel(16);
    let err3 = perform_update(
        &cfg,
        &cfg_path,
        UpdateCommandPayload {
            release_id: "rel-after-unlock".to_string(),
            version: "9.9.9".to_string(),
            download_url: format!(
                "{}/api/v1/agent/releases/rel-after-unlock/download",
                master_url
            ),
            sha256: "1".repeat(64),
            signature: String::new(),
            size_bytes: 16,
        },
        &tx3,
    )
    .await
    .expect_err("expected HTTP 404 after acquiring released lock");
    assert!(
        err3.contains("404"),
        "expected HTTP 404 (not lock error), got: {}",
        err3
    );
    let _ = drain_stages(&mut rx3);

    server.await.expect("concurrency server panicked");
    assert_eq!(hits.load(Ordering::SeqCst), 2);
    assert_eq!(count_leaked_update_tmp_files(), baseline_tmps);
}
