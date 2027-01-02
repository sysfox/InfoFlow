use crate::config::{AgentConfig, AGENT_VERSION};
use crate::protocol::{Envelope, UpdateCommandPayload, UpdateStatusPayload};
use futures_util::StreamExt;
use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::OnceLock;
use std::time::Duration;
use tokio::sync::mpsc;
use tracing::{error, info};

pub const MAX_UPDATE_BYTES: u64 = 100 * 1024 * 1024;
const SMOKE_TEST_TIMEOUT: Duration = Duration::from_secs(10);

fn update_lock() -> &'static tokio::sync::Mutex<()> {
    static LOCK: OnceLock<tokio::sync::Mutex<()>> = OnceLock::new();
    LOCK.get_or_init(|| tokio::sync::Mutex::new(()))
}

#[derive(Debug, Deserialize)]
struct LatestReleaseEnvelope {
    data: LatestReleaseData,
}

#[derive(Debug, Deserialize)]
struct LatestReleaseData {
    release: ReleaseMeta,
    download_url: String,
}

#[derive(Debug, Deserialize)]
struct ReleaseMeta {
    id: String,
    version: String,
    sha256: String,
    #[serde(default)]
    signature: String,
    #[serde(default)]
    size_bytes: i64,
}

pub fn verify_digest_hex(actual_hex: &str, expected_hex: &str) -> Result<(), String> {
    if !actual_hex.eq_ignore_ascii_case(expected_hex.trim()) {
        return Err(format!(
            "SHA-256 mismatch: expected {}, got {}",
            expected_hex, actual_hex
        ));
    }
    Ok(())
}

pub fn validate_download_origin(download_url: &str, master_url: &str) -> Result<(), String> {
    let master = reqwest::Url::parse(master_url.trim())
        .map_err(|e| format!("invalid configured master_url: {}", e))?;
    let dl = reqwest::Url::parse(download_url.trim())
        .map_err(|e| format!("invalid download_url: {}", e))?;

    if !matches!(master.scheme(), "http" | "https") {
        return Err(format!(
            "unsupported master_url scheme: {}",
            master.scheme()
        ));
    }
    if !matches!(dl.scheme(), "http" | "https") {
        return Err(format!("unsupported download_url scheme: {}", dl.scheme()));
    }
    if !dl.username().is_empty() || dl.password().is_some() {
        return Err("refusing download_url with embedded credentials".to_string());
    }
    if master.host().is_none() || dl.host().is_none() {
        return Err("missing host in update URL".to_string());
    }

    let same_origin = dl.scheme() == master.scheme()
        && dl.host() == master.host()
        && dl.port_or_known_default() == master.port_or_known_default();
    if !same_origin {
        return Err(format!(
            "refusing update download from untrusted origin (expected '{}')",
            master_url.trim_end_matches('/')
        ));
    }

    let master_path = master.path().trim_end_matches('/');
    if !master_path.is_empty() {
        let dl_path = dl.path();
        if dl_path != master_path && !dl_path.starts_with(&format!("{}/", master_path)) {
            return Err(format!(
                "refusing update download outside configured master path '{}'",
                master_path
            ));
        }
    }

    Ok(())
}

pub fn validate_expected_size(
    size_bytes: i64,
    content_length: Option<u64>,
) -> Result<Option<u64>, String> {
    if size_bytes < 0 {
        return Err(format!("invalid negative update size_bytes: {}", size_bytes));
    }
    if let Some(cl) = content_length {
        if cl > MAX_UPDATE_BYTES {
            return Err(format!(
                "update Content-Length ({} bytes) exceeds maximum limit ({} bytes)",
                cl, MAX_UPDATE_BYTES
            ));
        }
    }
    if size_bytes > 0 {
        let expected = size_bytes as u64;
        if expected > MAX_UPDATE_BYTES {
            return Err(format!(
                "declared update size ({} bytes) exceeds maximum limit ({} bytes)",
                expected, MAX_UPDATE_BYTES
            ));
        }
        if let Some(cl) = content_length {
            if cl != expected {
                return Err(format!(
                    "update Content-Length ({}) does not match declared size_bytes ({})",
                    cl, expected
                ));
            }
        }
        Ok(Some(expected))
    } else {
        Ok(None)
    }
}

pub fn verify_smoke_version_output(
    stdout: &str,
    expected_version: &str,
) -> Result<(), String> {
    let expected_ver = expected_version.trim();
    if expected_ver.is_empty() {
        return Err("target update version cannot be empty".to_string());
    }
    let expected_line = format!("infoflow-agent {}", expected_ver);
    let actual = stdout.trim();
    if actual != expected_line {
        return Err(format!(
            "smoke test version mismatch: expected '{}', got '{}'",
            expected_line, actual
        ));
    }
    Ok(())
}

#[cfg(test)]
pub fn verify_sha256(bytes: &[u8], expected_hex: &str) -> Result<String, String> {
    let mut hasher = Sha256::new();
    hasher.update(bytes);
    let actual = hex::encode(hasher.finalize());
    verify_digest_hex(&actual, expected_hex)?;
    Ok(actual)
}

pub fn parse_semver_triplet(raw: &str) -> Option<(u64, u64, u64)> {
    let s = raw.trim().strip_prefix('v').or_else(|| raw.trim().strip_prefix('V')).unwrap_or(raw.trim());
    let mut parts = s.split('.');
    let major = parts.next()?.parse::<u64>().ok()?;
    let minor = parts.next()?.parse::<u64>().ok()?;
    let patch = parts.next()?.parse::<u64>().ok()?;
    if parts.next().is_some() {
        return None;
    }
    Some((major, minor, patch))
}

pub fn is_semver_newer(candidate: &str, current: &str) -> bool {
    match (parse_semver_triplet(candidate), parse_semver_triplet(current)) {
        (Some(cand), Some(cur)) => cand > cur,
        _ => false,
    }
}

pub async fn check_and_apply_latest(
    cfg: &AgentConfig,
    config_path: &Path,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    if !cfg.auto_update {
        return Ok(());
    }
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    let url = format!(
        "{}/api/v1/agent/releases/latest?os=linux&arch={}",
        cfg.master_url, arch
    );
    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(20))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| e.to_string())?;
    let resp = client.get(&url).send().await.map_err(|e| e.to_string())?;
    if !resp.status().is_success() {
        return Ok(());
    }
    let body: LatestReleaseEnvelope = resp.json().await.map_err(|e| e.to_string())?;
    if !is_semver_newer(&body.data.release.version, AGENT_VERSION) {
        return Ok(());
    }
    info!(
        current = AGENT_VERSION,
        latest = %body.data.release.version,
        "new agent release available; starting auto-update"
    );
    let cmd = UpdateCommandPayload {
        release_id: body.data.release.id,
        version: body.data.release.version,
        download_url: body.data.download_url,
        sha256: body.data.release.sha256,
        signature: body.data.release.signature,
        size_bytes: body.data.release.size_bytes,
    };
    perform_update(cfg, config_path, cmd, out_tx).await
}

async fn send_status(
    out_tx: &mpsc::Sender<Envelope>,
    cmd: &UpdateCommandPayload,
    stage: &str,
    msg: Option<String>,
) {
    let env = Envelope {
        msg_type: "update_status".to_string(),
        id: None,
        payload: serde_json::to_value(UpdateStatusPayload {
            release_id: if cmd.release_id.is_empty() {
                None
            } else {
                Some(cmd.release_id.clone())
            },
            version: cmd.version.clone(),
            stage: stage.to_string(),
            message: msg,
        })
        .ok(),
    };
    let _ = out_tx.send(env).await;
}

async fn fail_update(
    out_tx: &mpsc::Sender<Envelope>,
    cmd: &UpdateCommandPayload,
    tmp_path: Option<&Path>,
    err: String,
) -> Result<(), String> {
    if let Some(p) = tmp_path {
        let _ = fs::remove_file(p);
    }
    send_status(out_tx, cmd, "failed", Some(err.clone())).await;
    Err(err)
}

pub async fn perform_update(
    cfg: &AgentConfig,
    config_path: &Path,
    cmd: UpdateCommandPayload,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    if !cfg.auto_update {
        return fail_update(out_tx, &cmd, None, "auto-update disabled on this node".into()).await;
    }
    let target_version = cmd.version.trim();
    if target_version.is_empty() {
        return fail_update(out_tx, &cmd, None, "missing target version in update command".into())
            .await;
    }
    if target_version == AGENT_VERSION {
        send_status(
            out_tx,
            &cmd,
            "up_to_date",
            Some("already running target version".into()),
        )
        .await;
        return Ok(());
    }
    if !is_semver_newer(target_version, AGENT_VERSION) {
        return fail_update(
            out_tx,
            &cmd,
            None,
            format!(
                "refusing non-upgrade update version '{}' (current '{}')",
                target_version, AGENT_VERSION
            ),
        )
        .await;
    }
    if cmd.sha256.trim().len() != 64 || !cmd.sha256.trim().chars().all(|c| c.is_ascii_hexdigit()) {
        return fail_update(
            out_tx,
            &cmd,
            None,
            "missing or invalid SHA-256 digest in update command".into(),
        )
        .await;
    }
    // Validate optional signature format (full cryptographic verification requires a pinned
    // asymmetric public key distributed with the agent; backend currently signs with server HMAC).
    let sig_trimmed = cmd.signature.trim();
    if !sig_trimmed.is_empty()
        && (sig_trimmed.len() != 64 || !sig_trimmed.chars().all(|c| c.is_ascii_hexdigit()))
    {
        return fail_update(
            out_tx,
            &cmd,
            None,
            "malformed release signature digest in update command".into(),
        )
        .await;
    }
    if let Err(err) = validate_download_origin(&cmd.download_url, &cfg.master_url) {
        return fail_update(out_tx, &cmd, None, err).await;
    }
    if let Err(err) = validate_expected_size(cmd.size_bytes, None) {
        return fail_update(out_tx, &cmd, None, err).await;
    }

    let Ok(_update_guard) = update_lock().try_lock() else {
        return fail_update(
            out_tx,
            &cmd,
            None,
            "another update is already in progress".into(),
        )
        .await;
    };

    let current_exe = match std::env::current_exe() {
        Ok(p) => p,
        Err(e) => {
            return fail_update(
                out_tx,
                &cmd,
                None,
                format!("failed to locate current executable: {}", e),
            )
            .await;
        }
    };
    let exe_dir = match current_exe.parent() {
        Some(d) => d,
        None => {
            return fail_update(
                out_tx,
                &cmd,
                None,
                "cannot determine executable directory".into(),
            )
            .await;
        }
    };
    let tmp_path = exe_dir.join(format!(".infoflow-agent.update.{}", uuid::Uuid::new_v4()));
    let backup_path = PathBuf::from(format!("{}.bak", current_exe.display()));

    send_status(
        out_tx,
        &cmd,
        "downloading",
        Some(format!("downloading {}", cmd.version)),
    )
    .await;

    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(180))
        .redirect(reqwest::redirect::Policy::none())
        .build()
    {
        Ok(c) => c,
        Err(e) => return fail_update(out_tx, &cmd, None, e.to_string()).await,
    };

    let dl_resp = match client
        .get(&cmd.download_url)
        .header("Authorization", format!("Bearer {}", cfg.node_token))
        .header("X-Node-ID", &cfg.node_id)
        .send()
        .await
    {
        Ok(r) => r,
        Err(e) => return fail_update(out_tx, &cmd, None, format!("download failed: {}", e)).await,
    };

    if !dl_resp.status().is_success() {
        return fail_update(
            out_tx,
            &cmd,
            None,
            format!("download returned HTTP {}", dl_resp.status()),
        )
        .await;
    }

    let expected_size = match validate_expected_size(cmd.size_bytes, dl_resp.content_length()) {
        Ok(exp) => exp,
        Err(err) => return fail_update(out_tx, &cmd, None, err).await,
    };

    let mut open_opts = fs::OpenOptions::new();
    open_opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        open_opts.mode(0o700).custom_flags(libc::O_NOFOLLOW);
    }
    let mut out_file = match open_opts.open(&tmp_path) {
        Ok(f) => f,
        Err(e) => {
            return fail_update(
                out_tx,
                &cmd,
                None,
                format!("failed to create temp binary {}: {}", tmp_path.display(), e),
            )
            .await;
        }
    };

    let mut hasher = Sha256::new();
    let mut downloaded: u64 = 0;
    let mut stream = dl_resp.bytes_stream();
    while let Some(chunk_res) = stream.next().await {
        let chunk = match chunk_res {
            Ok(c) => c,
            Err(e) => {
                drop(out_file);
                return fail_update(
                    out_tx,
                    &cmd,
                    Some(&tmp_path),
                    format!("download stream error: {}", e),
                )
                .await;
            }
        };
        downloaded = downloaded.saturating_add(chunk.len() as u64);
        if downloaded > MAX_UPDATE_BYTES {
            drop(out_file);
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!("update download exceeds maximum limit ({} bytes)", MAX_UPDATE_BYTES),
            )
            .await;
        }
        if let Some(exp) = expected_size {
            if downloaded > exp {
                drop(out_file);
                return fail_update(
                    out_tx,
                    &cmd,
                    Some(&tmp_path),
                    format!(
                        "update download exceeded declared size_bytes ({} > {})",
                        downloaded, exp
                    ),
                )
                .await;
            }
        }
        hasher.update(&chunk);
        if let Err(e) = out_file.write_all(&chunk) {
            drop(out_file);
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!("write temp binary failed: {}", e),
            )
            .await;
        }
    }
    if let Some(exp) = expected_size {
        if downloaded != exp {
            drop(out_file);
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!(
                    "update download size mismatch: expected {} bytes, got {}",
                    exp, downloaded
                ),
            )
            .await;
        }
    }
    if let Err(e) = out_file.sync_all() {
        drop(out_file);
        return fail_update(
            out_tx,
            &cmd,
            Some(&tmp_path),
            format!("fsync failed: {}", e),
        )
        .await;
    }
    drop(out_file);

    send_status(out_tx, &cmd, "verifying", Some("verifying SHA-256".into())).await;
    let actual_sha = hex::encode(hasher.finalize());
    if let Err(msg) = verify_digest_hex(&actual_sha, &cmd.sha256) {
        return fail_update(out_tx, &cmd, Some(&tmp_path), msg).await;
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        if let Err(e) = fs::set_permissions(&tmp_path, fs::Permissions::from_mode(0o755)) {
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!("chmod failed: {}", e),
            )
            .await;
        }
    }

    // Smoke test downloaded binary before replacing current exe (async + bounded timeout)
    send_status(
        out_tx,
        &cmd,
        "smoke_test",
        Some("running --version smoke test".into()),
    )
    .await;
    let mut smoke_cmd = tokio::process::Command::new(&tmp_path);
    smoke_cmd
        .arg("--version")
        .stdin(Stdio::null())
        .kill_on_drop(true);
    let smoke = match tokio::time::timeout(SMOKE_TEST_TIMEOUT, smoke_cmd.output()).await {
        Ok(Ok(out)) => out,
        Ok(Err(e)) => {
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!("smoke test failed to execute: {}", e),
            )
            .await;
        }
        Err(_) => {
            return fail_update(
                out_tx,
                &cmd,
                Some(&tmp_path),
                format!(
                    "smoke test timed out after {}s",
                    SMOKE_TEST_TIMEOUT.as_secs()
                ),
            )
            .await;
        }
    };
    if !smoke.status.success() {
        return fail_update(
            out_tx,
            &cmd,
            Some(&tmp_path),
            format!("smoke test exited with {}", smoke.status),
        )
        .await;
    }
    let out_str = String::from_utf8_lossy(&smoke.stdout);
    if let Err(msg) = verify_smoke_version_output(&out_str, target_version) {
        return fail_update(out_tx, &cmd, Some(&tmp_path), msg).await;
    }

    // Atomic backup & swap
    send_status(
        out_tx,
        &cmd,
        "replacing",
        Some("swapping binary atomically".into()),
    )
    .await;
    let _ = fs::copy(&current_exe, &backup_path);
    if let Err(e) = fs::rename(&tmp_path, &current_exe) {
        return fail_update(
            out_tx,
            &cmd,
            Some(&tmp_path),
            format!("atomic rename failed: {}", e),
        )
        .await;
    }

    send_status(
        out_tx,
        &cmd,
        "restarting",
        Some(format!("updated to {}, restarting", cmd.version)),
    )
    .await;
    // Allow WS frame to flush
    tokio::time::sleep(Duration::from_millis(400)).await;

    let exe_for_restart = current_exe.clone();
    let cfg_for_restart = config_path.to_path_buf();
    let _ = tokio::task::spawn_blocking(move || {
        restart_agent_process(&exe_for_restart, &cfg_for_restart);
    })
    .await;
    Ok(())
}

pub fn restart_agent_process(
    #[cfg_attr(not(unix), allow(unused_variables))] exe_path: &Path,
    #[cfg_attr(not(unix), allow(unused_variables))] config_path: &Path,
) {
    // If managed by systemd, let systemd perform clean restart.
    if std::env::var_os("INVOCATION_ID").is_some()
        && std::path::Path::new("/run/systemd/system").exists()
    {
        if let Ok(st) = Command::new("systemctl")
            .args(["is-active", "--quiet", "infoflow-agent"])
            .status()
        {
            if st.success() {
                info!("triggering systemd restart for infoflow-agent");
                match Command::new("systemctl")
                    .args(["restart", "--no-block", "infoflow-agent"])
                    .spawn()
                {
                    Ok(_) => return,
                    Err(e) => {
                        error!(
                            error = %e,
                            "systemctl restart failed to spawn; falling back to in-place re-exec"
                        );
                    }
                }
            }
        }
    }

    // Otherwise, re-exec in place so standalone/Docker background daemons upgrade seamlessly.
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        info!(exe = %exe_path.display(), "re-executing agent binary in place");
        let err = Command::new(exe_path)
            .args(["run", "--config", &config_path.to_string_lossy()])
            .exec();
        error!("exec failed: {}", err);
        let backup_path = PathBuf::from(format!("{}.bak", exe_path.display()));
        if backup_path.exists() {
            if let Err(restore_err) = fs::rename(&backup_path, exe_path) {
                error!(error = %restore_err, "failed to restore backup binary after exec failure");
            } else {
                error!("restored backup binary after exec failure");
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_verify_sha256() {
        let data = b"infoflow-agent-test-binary";
        let mut h = Sha256::new();
        h.update(data);
        let expected = hex::encode(h.finalize());
        assert!(verify_sha256(data, &expected).is_ok());
        assert!(verify_sha256(data, &expected.to_uppercase()).is_ok());
        assert!(verify_sha256(b"tampered", &expected).is_err());
    }

    #[test]
    fn test_validate_download_origin() {
        assert!(validate_download_origin(
            "https://panel.example.com/api/v1/agent/releases/abc/download?exp=1&sig=2",
            "https://panel.example.com"
        )
        .is_ok());
        // Local/Docker E2E over http:// matching configured master_url remains allowed
        assert!(validate_download_origin(
            "http://master:8080/api/v1/agent/releases/abc/download",
            "http://master:8080"
        )
        .is_ok());
        // Explicit default port matches implicit default port
        assert!(validate_download_origin(
            "https://panel.example.com:443/api/v1/agent/releases/abc/download",
            "https://panel.example.com"
        )
        .is_ok());
        // Reject cross-host, subdomain confusion, scheme downgrade, port mismatch, credentials
        assert!(validate_download_origin(
            "https://evil.example.com/api/v1/agent/releases/abc/download",
            "https://panel.example.com"
        )
        .is_err());
        assert!(validate_download_origin(
            "https://panel.example.com.evil.com/binary",
            "https://panel.example.com"
        )
        .is_err());
        assert!(validate_download_origin(
            "http://panel.example.com/api/v1/agent/releases/abc/download",
            "https://panel.example.com"
        )
        .is_err());
        assert!(validate_download_origin(
            "https://panel.example.com:8443/api/v1/agent/releases/abc/download",
            "https://panel.example.com"
        )
        .is_err());
        assert!(validate_download_origin(
            "https://panel.example.com@evil.com/binary",
            "https://panel.example.com"
        )
        .is_err());
        assert!(validate_download_origin(
            "file:///etc/passwd",
            "https://panel.example.com"
        )
        .is_err());
    }

    #[test]
    fn test_validate_expected_size_caps() {
        assert!(validate_expected_size(-1, None).is_err());
        assert!(validate_expected_size((MAX_UPDATE_BYTES + 1) as i64, None).is_err());
        assert!(validate_expected_size(0, Some(MAX_UPDATE_BYTES + 1)).is_err());
        assert!(validate_expected_size(1024, Some(2048)).is_err());
        assert_eq!(validate_expected_size(1024, Some(1024)).unwrap(), Some(1024));
        assert_eq!(validate_expected_size(0, Some(4096)).unwrap(), None);
        assert_eq!(validate_expected_size(0, None).unwrap(), None);
    }

    #[test]
    fn test_is_semver_newer() {
        assert!(is_semver_newer("0.2.0", "0.1.9"));
        assert!(is_semver_newer("v1.0.0", "0.9.9"));
        assert!(!is_semver_newer("0.1.0", "0.2.0"));
        assert!(!is_semver_newer("0.2.0", "0.2.0"));
        assert!(!is_semver_newer("0.2.0-rc1", "0.1.0"));
        assert!(!is_semver_newer("invalid", "0.1.0"));
    }

    #[test]
    fn test_verify_smoke_version_output_exact() {
        assert!(verify_smoke_version_output("infoflow-agent 0.2.0\n", "0.2.0").is_ok());
        assert!(verify_smoke_version_output("infoflow-agent 0.2.0-rc1\n", "0.2.0").is_err());
        assert!(verify_smoke_version_output("infoflow-agent 0.2.0\n", "0.2").is_err());
        assert!(verify_smoke_version_output("infoflow-agent 0.2.0\n", "").is_err());
        assert!(verify_smoke_version_output("other-binary 0.2.0\n", "0.2.0").is_err());
    }

    #[tokio::test]
    async fn test_perform_update_rejected_when_auto_update_disabled() {
        let cfg = AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "node-1".into(),
            node_token: "ifnd_tok".into(),
            telemetry_interval_sec: 2,
            auto_update: false,
            auto_update_check_sec: 3600,
            allow_remote_exec: false,
            allow_terminal: false,
            allow_file_manage: false,
            allow_printer_control: false,
        };
        let cmd = UpdateCommandPayload {
            release_id: "rel-1".into(),
            version: "9.9.9".into(),
            download_url: "https://panel.example.com/api/v1/agent/releases/rel-1/download".into(),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 100,
        };
        let (tx, mut rx) = mpsc::channel(8);
        let res = perform_update(&cfg, Path::new("/tmp/config.toml"), cmd, &tx).await;
        assert!(res.is_err());
        assert!(res.unwrap_err().contains("auto-update disabled"));

        let env = rx.recv().await.expect("expected update_status envelope");
        assert_eq!(env.msg_type, "update_status");
        let payload = env.payload.expect("expected payload");
        assert_eq!(payload["stage"], "failed");
    }

    #[tokio::test]
    async fn test_perform_update_rejects_concurrent_update() {
        let _held = update_lock().lock().await;
        let cfg = AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "node-1".into(),
            node_token: "ifnd_tok".into(),
            telemetry_interval_sec: 2,
            auto_update: true,
            auto_update_check_sec: 3600,
            allow_remote_exec: true,
            allow_terminal: true,
            allow_file_manage: true,
            allow_printer_control: false,
        };
        let cmd = UpdateCommandPayload {
            release_id: "rel-2".into(),
            version: "9.9.9".into(),
            download_url: "https://panel.example.com/api/v1/agent/releases/rel-2/download".into(),
            sha256: "b".repeat(64),
            signature: String::new(),
            size_bytes: 100,
        };
        let (tx, mut rx) = mpsc::channel(8);
        let res = perform_update(&cfg, Path::new("/tmp/config.toml"), cmd, &tx).await;
        assert!(res.is_err());
        assert!(res.unwrap_err().contains("already in progress"));

        let env = rx.recv().await.expect("expected update_status envelope");
        assert_eq!(env.msg_type, "update_status");
        let payload = env.payload.expect("expected payload");
        assert_eq!(payload["stage"], "failed");
    }

    #[tokio::test]
    async fn test_perform_update_rejects_downgrade_and_malformed_signature() {
        let cfg = AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "node-1".into(),
            node_token: "ifnd_tok".into(),
            telemetry_interval_sec: 2,
            auto_update: true,
            auto_update_check_sec: 3600,
            allow_remote_exec: true,
            allow_terminal: true,
            allow_file_manage: true,
            allow_printer_control: false,
        };
        let (tx, _rx) = mpsc::channel(8);
        let downgrade = UpdateCommandPayload {
            release_id: "rel-old".into(),
            version: "0.0.1".into(),
            download_url: "https://panel.example.com/api/v1/agent/releases/rel-old/download".into(),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 100,
        };
        assert!(perform_update(&cfg, Path::new("/tmp/config.toml"), downgrade, &tx)
            .await
            .unwrap_err()
            .contains("non-upgrade"));

        let bad_sig = UpdateCommandPayload {
            release_id: "rel-sig".into(),
            version: "9.9.9".into(),
            download_url: "https://panel.example.com/api/v1/agent/releases/rel-sig/download".into(),
            sha256: "a".repeat(64),
            signature: "not-a-hex-digest".into(),
            size_bytes: 100,
        };
        assert!(perform_update(&cfg, Path::new("/tmp/config.toml"), bad_sig, &tx)
            .await
            .unwrap_err()
            .contains("signature"));
    }
}
