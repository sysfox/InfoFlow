use crate::config::{AgentConfig, AGENT_VERSION};
use crate::protocol::{Envelope, UpdateCommandPayload, UpdateStatusPayload};
use futures_util::StreamExt;
use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;
use tokio::sync::mpsc;
use tracing::{error, info};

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
    let master = master_url.trim_end_matches('/');
    let dl = download_url.trim();
    if dl == master || dl.starts_with(&format!("{}/", master)) {
        Ok(())
    } else {
        Err(format!(
            "refusing update download from untrusted origin (expected prefix '{}/')",
            master
        ))
    }
}

#[cfg(test)]
pub fn verify_sha256(bytes: &[u8], expected_hex: &str) -> Result<String, String> {
    let mut hasher = Sha256::new();
    hasher.update(bytes);
    let actual = hex::encode(hasher.finalize());
    verify_digest_hex(&actual, expected_hex)?;
    Ok(actual)
}

pub async fn check_and_apply_latest(
    cfg: &AgentConfig,
    config_path: &Path,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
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
        .build()
        .map_err(|e| e.to_string())?;
    let resp = client.get(&url).send().await.map_err(|e| e.to_string())?;
    if !resp.status().is_success() {
        return Ok(());
    }
    let body: LatestReleaseEnvelope = resp.json().await.map_err(|e| e.to_string())?;
    if body.data.release.version == AGENT_VERSION {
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

pub async fn perform_update(
    cfg: &AgentConfig,
    config_path: &Path,
    cmd: UpdateCommandPayload,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    if !cfg.auto_update {
        let err = "auto-update disabled on this node".to_string();
        send_status(out_tx, &cmd, "failed", Some(err.clone())).await;
        return Err(err);
    }
    if cmd.version == AGENT_VERSION {
        send_status(out_tx, &cmd, "up_to_date", Some("already running target version".into())).await;
        return Ok(());
    }
    if cmd.sha256.trim().len() != 64 {
        let err = "missing or invalid SHA-256 digest in update command".to_string();
        send_status(out_tx, &cmd, "failed", Some(err.clone())).await;
        return Err(err);
    }
    if let Err(err) = validate_download_origin(&cmd.download_url, &cfg.master_url) {
        send_status(out_tx, &cmd, "failed", Some(err.clone())).await;
        return Err(err);
    }

    let current_exe = std::env::current_exe()
        .map_err(|e| format!("failed to locate current executable: {}", e))?;
    let exe_dir = current_exe
        .parent()
        .ok_or_else(|| "cannot determine executable directory".to_string())?;
    let tmp_path = exe_dir.join(format!(".infoflow-agent.update.{}", std::process::id()));
    let backup_path = PathBuf::from(format!("{}.bak", current_exe.display()));

    send_status(out_tx, &cmd, "downloading", Some(format!("downloading {}", cmd.version))).await;

    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(180))
        .build()
        .map_err(|e| e.to_string())?;

    let dl_resp = client
        .get(&cmd.download_url)
        .header("Authorization", format!("Bearer {}", cfg.node_token))
        .header("X-Node-ID", &cfg.node_id)
        .send()
        .await
        .map_err(|e| format!("download failed: {}", e))?;

    if !dl_resp.status().is_success() {
        let err = format!("download returned HTTP {}", dl_resp.status());
        send_status(out_tx, &cmd, "failed", Some(err.clone())).await;
        return Err(err);
    }

    let mut hasher = Sha256::new();
    let mut out_file = fs::File::create(&tmp_path)
        .map_err(|e| format!("failed to create temp binary {}: {}", tmp_path.display(), e))?;
    let mut stream = dl_resp.bytes_stream();
    while let Some(chunk_res) = stream.next().await {
        let chunk = match chunk_res {
            Ok(c) => c,
            Err(e) => {
                let _ = fs::remove_file(&tmp_path);
                let msg = format!("download stream error: {}", e);
                send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
                return Err(msg);
            }
        };
        hasher.update(&chunk);
        if let Err(e) = out_file.write_all(&chunk) {
            let _ = fs::remove_file(&tmp_path);
            let msg = format!("write temp binary failed: {}", e);
            send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
            return Err(msg);
        }
    }
    if let Err(e) = out_file.sync_all() {
        let _ = fs::remove_file(&tmp_path);
        return Err(format!("fsync failed: {}", e));
    }
    drop(out_file);

    send_status(out_tx, &cmd, "verifying", Some("verifying SHA-256".into())).await;
    let actual_sha = hex::encode(hasher.finalize());
    if let Err(msg) = verify_digest_hex(&actual_sha, &cmd.sha256) {
        let _ = fs::remove_file(&tmp_path);
        send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
        return Err(msg);
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(&tmp_path, fs::Permissions::from_mode(0o755))
            .map_err(|e| format!("chmod failed: {}", e))?;
    }

    // Smoke test downloaded binary before replacing current exe
    send_status(out_tx, &cmd, "smoke_test", Some("running --version smoke test".into())).await;
    let smoke = Command::new(&tmp_path)
        .arg("--version")
        .output()
        .map_err(|e| {
            let _ = fs::remove_file(&tmp_path);
            format!("smoke test failed to execute: {}", e)
        })?;
    if !smoke.status.success() {
        let _ = fs::remove_file(&tmp_path);
        let msg = format!("smoke test exited with {}", smoke.status);
        send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
        return Err(msg);
    }
    let out_str = String::from_utf8_lossy(&smoke.stdout);
    if !out_str.contains(&cmd.version) {
        let _ = fs::remove_file(&tmp_path);
        let msg = format!(
            "smoke test version mismatch: expected '{}', got '{}'",
            cmd.version,
            out_str.trim()
        );
        send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
        return Err(msg);
    }

    // Atomic backup & swap
    send_status(out_tx, &cmd, "replacing", Some("swapping binary atomically".into())).await;
    let _ = fs::copy(&current_exe, &backup_path);
    if let Err(e) = fs::rename(&tmp_path, &current_exe) {
        let _ = fs::remove_file(&tmp_path);
        let msg = format!("atomic rename failed: {}", e);
        send_status(out_tx, &cmd, "failed", Some(msg.clone())).await;
        return Err(msg);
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

    restart_agent_process(&current_exe, config_path);
    Ok(())
}

pub fn restart_agent_process(exe_path: &Path, config_path: &Path) {
    // If managed by systemd, let systemd perform clean restart.
    if std::path::Path::new("/run/systemd/system").exists() {
        if let Ok(st) = Command::new("systemctl")
            .args(["is-active", "--quiet", "infoflow-agent"])
            .status()
        {
            if st.success() {
                info!("triggering systemd restart for infoflow-agent");
                let _ = Command::new("systemctl")
                    .args(["restart", "--no-block", "infoflow-agent"])
                    .spawn();
                return;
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
}
