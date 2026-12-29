use crate::config::{ComputeAgentConfig, AGENT_VERSION};
use crate::telemetry;
use agent_common::ota::{
    is_semver_newer, validate_download_origin, validate_expected_size, verify_digest_hex,
    verify_smoke_version_output_for, DEFAULT_MAX_UPDATE_BYTES,
};
use agent_common::protocol::{Envelope, UpdateCommandPayload, UpdateStatusPayload};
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

const SMOKE_TEST_TIMEOUT: Duration = Duration::from_secs(15);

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

pub async fn check_and_apply_latest(
    cfg: &ComputeAgentConfig,
    config_path: &Path,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    if !cfg.auto_update || !cfg.is_enrolled() {
        return Ok(());
    }
    let url = format!(
        "{}/api/v1/agent/releases/latest?agent_kind=compute&os={}&arch={}",
        cfg.master_url.trim_end_matches('/'),
        telemetry::normalized_os(),
        telemetry::normalized_arch()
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
        "new compute-agent release available"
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

pub async fn perform_update(
    cfg: &ComputeAgentConfig,
    config_path: &Path,
    cmd: UpdateCommandPayload,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    if !cfg.auto_update {
        return fail_update(out_tx, &cmd, None, "auto-update disabled".into()).await;
    }
    let target_version = cmd.version.trim();
    if target_version.is_empty() {
        return fail_update(out_tx, &cmd, None, "missing target version".into()).await;
    }
    if target_version == AGENT_VERSION {
        send_status(out_tx, &cmd, "up_to_date", Some("already up to date".into())).await;
        return Ok(());
    }
    if cmd.sha256.trim().len() != 64 {
        return fail_update(out_tx, &cmd, None, "invalid SHA-256 digest".into()).await;
    }
    if let Err(e) = validate_download_origin(&cmd.download_url, &cfg.master_url) {
        return fail_update(out_tx, &cmd, None, e).await;
    }
    if let Err(e) = validate_expected_size(cmd.size_bytes, None, DEFAULT_MAX_UPDATE_BYTES) {
        return fail_update(out_tx, &cmd, None, e).await;
    }

    let Ok(_guard) = update_lock().try_lock() else {
        return fail_update(out_tx, &cmd, None, "another update is already in progress".into())
            .await;
    };

    let current_exe = match std::env::current_exe() {
        Ok(p) => p,
        Err(e) => return fail_update(out_tx, &cmd, None, format!("current_exe failed: {}", e)).await,
    };

    #[cfg(windows)]
    let staged_path = PathBuf::from(format!("{}.new", current_exe.display()));
    #[cfg(not(windows))]
    let staged_path = current_exe
        .parent()
        .unwrap_or_else(|| Path::new("."))
        .join(format!(".infoflow-compute-agent.update.{}", uuid::Uuid::new_v4()));

    let _ = fs::remove_file(&staged_path);
    send_status(
        out_tx,
        &cmd,
        "downloading",
        Some(format!("downloading {}", cmd.version)),
    )
    .await;

    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(300))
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

    let expected_size = match validate_expected_size(
        cmd.size_bytes,
        dl_resp.content_length(),
        DEFAULT_MAX_UPDATE_BYTES,
    ) {
        Ok(exp) => exp,
        Err(e) => return fail_update(out_tx, &cmd, None, e).await,
    };

    let mut out_file = match fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(&staged_path)
    {
        Ok(f) => f,
        Err(e) => {
            return fail_update(
                out_tx,
                &cmd,
                None,
                format!("failed to create staged binary: {}", e),
            )
            .await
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
                return fail_update(out_tx, &cmd, Some(&staged_path), e.to_string()).await;
            }
        };
        downloaded = downloaded.saturating_add(chunk.len() as u64);
        if downloaded > DEFAULT_MAX_UPDATE_BYTES {
            drop(out_file);
            return fail_update(
                out_tx,
                &cmd,
                Some(&staged_path),
                "update exceeds max size".into(),
            )
            .await;
        }
        if let Some(exp) = expected_size {
            if downloaded > exp {
                drop(out_file);
                return fail_update(
                    out_tx,
                    &cmd,
                    Some(&staged_path),
                    "update exceeded declared size_bytes".into(),
                )
                .await;
            }
        }
        hasher.update(&chunk);
        if let Err(e) = out_file.write_all(&chunk) {
            drop(out_file);
            return fail_update(out_tx, &cmd, Some(&staged_path), e.to_string()).await;
        }
    }
    if let Some(exp) = expected_size {
        if downloaded != exp {
            drop(out_file);
            return fail_update(
                out_tx,
                &cmd,
                Some(&staged_path),
                "update size mismatch".into(),
            )
            .await;
        }
    }
    if let Err(e) = out_file.sync_all() {
        drop(out_file);
        return fail_update(out_tx, &cmd, Some(&staged_path), e.to_string()).await;
    }
    drop(out_file);

    send_status(out_tx, &cmd, "verifying", Some("verifying SHA-256".into())).await;
    let actual_sha = hex::encode(hasher.finalize());
    if let Err(e) = verify_digest_hex(&actual_sha, &cmd.sha256) {
        return fail_update(out_tx, &cmd, Some(&staged_path), e).await;
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        if let Err(e) = fs::set_permissions(&staged_path, fs::Permissions::from_mode(0o755)) {
            return fail_update(out_tx, &cmd, Some(&staged_path), e.to_string()).await;
        }
    }

    send_status(
        out_tx,
        &cmd,
        "smoke_test",
        Some("running --version smoke test".into()),
    )
    .await;
    let mut smoke_cmd = tokio::process::Command::new(&staged_path);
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
                Some(&staged_path),
                format!("smoke test failed: {}", e),
            )
            .await
        }
        Err(_) => {
            return fail_update(out_tx, &cmd, Some(&staged_path), "smoke test timed out".into())
                .await
        }
    };
    if !smoke.status.success() {
        return fail_update(
            out_tx,
            &cmd,
            Some(&staged_path),
            format!("smoke test exited with {}", smoke.status),
        )
        .await;
    }
    let out_str = String::from_utf8_lossy(&smoke.stdout);
    if let Err(e) =
        verify_smoke_version_output_for("infoflow-compute-agent", &out_str, target_version)
    {
        return fail_update(out_tx, &cmd, Some(&staged_path), e).await;
    }

    #[cfg(windows)]
    {
        send_status(
            out_tx,
            &cmd,
            "replacing",
            Some("spawning Windows apply-update helper".into()),
        )
        .await;
        let my_pid = std::process::id();
        let spawn_res = Command::new(&staged_path)
            .args([
                "apply-update",
                "--target",
                &current_exe.to_string_lossy(),
                "--staged",
                &staged_path.to_string_lossy(),
                "--pid",
                &my_pid.to_string(),
                "--config",
                &config_path.to_string_lossy(),
            ])
            .spawn();
        if let Err(e) = spawn_res {
            return fail_update(
                out_tx,
                &cmd,
                Some(&staged_path),
                format!("failed to launch apply-update helper: {}", e),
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
        tokio::time::sleep(Duration::from_millis(400)).await;
        std::process::exit(0);
    }

    #[cfg(not(windows))]
    {
        send_status(out_tx, &cmd, "replacing", Some("swapping binary atomically".into())).await;
        let backup = PathBuf::from(format!("{}.old", current_exe.display()));
        let _ = fs::copy(&current_exe, &backup);
        if let Err(e) = fs::rename(&staged_path, &current_exe) {
            return fail_update(
                out_tx,
                &cmd,
                Some(&staged_path),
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
        tokio::time::sleep(Duration::from_millis(400)).await;
        restart_compute_agent(&current_exe, config_path);
        Ok(())
    }
}

pub fn apply_update_helper(
    target_exe: &Path,
    staged_exe: &Path,
    wait_pid: u32,
    config_path: Option<&Path>,
) -> Result<(), String> {
    if wait_pid > 0 {
        wait_for_pid_exit(wait_pid, Duration::from_secs(30));
    }
    let old_backup = PathBuf::from(format!("{}.old", target_exe.display()));
    let _ = fs::remove_file(&old_backup);
    let had_old = if target_exe.exists() {
        fs::rename(target_exe, &old_backup).is_ok()
    } else {
        false
    };

    if let Err(e) = fs::copy(staged_exe, target_exe) {
        if had_old {
            let _ = fs::rename(&old_backup, target_exe);
        }
        return Err(format!("failed to replace target binary: {}", e));
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(target_exe, fs::Permissions::from_mode(0o755));
    }
    let _ = fs::remove_file(staged_exe);

    let mut relaunch = Command::new(target_exe);
    relaunch.arg("run");
    if let Some(cfg) = config_path {
        relaunch.arg("--config").arg(cfg);
    }
    if let Err(e) = relaunch.spawn() {
        error!(error = %e, "relaunch after update failed; rolling back from .old backup");
        if had_old {
            let _ = fs::remove_file(target_exe);
            let _ = fs::rename(&old_backup, target_exe);
            let mut rollback_cmd = Command::new(target_exe);
            rollback_cmd.arg("run");
            if let Some(cfg) = config_path {
                rollback_cmd.arg("--config").arg(cfg);
            }
            let _ = rollback_cmd.spawn();
        }
        return Err(format!("relaunch failed (rolled back): {}", e));
    }
    Ok(())
}

fn wait_for_pid_exit(pid: u32, max_wait: Duration) {
    let deadline = std::time::Instant::now() + max_wait;
    while std::time::Instant::now() < deadline {
        if !pid_is_running(pid) {
            return;
        }
        std::thread::sleep(Duration::from_millis(150));
    }
}

fn pid_is_running(pid: u32) -> bool {
    #[cfg(windows)]
    {
        use windows_sys::Win32::Foundation::CloseHandle;
        use windows_sys::Win32::System::Threading::{
            GetExitCodeProcess, OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION,
        };
        const STILL_ACTIVE: u32 = 259;
        unsafe {
            let h = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid);
            if h == 0 {
                return false;
            }
            let mut code = 0u32;
            let ok = GetExitCodeProcess(h, &mut code);
            CloseHandle(h);
            ok != 0 && code == STILL_ACTIVE
        }
    }
    #[cfg(unix)]
    unsafe {
        libc::kill(pid as i32, 0) == 0
    }
}

#[cfg(not(windows))]
fn restart_compute_agent(exe_path: &Path, config_path: &Path) {
    if Path::new("/run/systemd/system").exists() {
        if let Ok(st) = Command::new("systemctl")
            .args(["is-active", "--quiet", "infoflow-compute-agent"])
            .status()
        {
            if st.success() {
                if Command::new("systemctl")
                    .args(["restart", "--no-block", "infoflow-compute-agent"])
                    .spawn()
                    .is_ok()
                {
                    return;
                }
            }
        }
    }
    use std::os::unix::process::CommandExt;
    let err = Command::new(exe_path)
        .args(["run", "--config", &config_path.to_string_lossy()])
        .exec();
    error!("exec failed: {}", err);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn rejects_update_when_disabled() {
        let mut cfg = ComputeAgentConfig::default();
        cfg.auto_update = false;
        let cmd = UpdateCommandPayload {
            release_id: "rel-1".into(),
            version: "9.9.9".into(),
            download_url: "https://panel.example.com/api/v1/agent/releases/rel-1/download".into(),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 100,
        };
        let (tx, mut rx) = mpsc::channel(4);
        let res = perform_update(&cfg, Path::new("config.toml"), cmd, &tx).await;
        assert!(res.is_err());
        let env = rx.recv().await.unwrap();
        assert_eq!(env.msg_type, "update_status");
        assert_eq!(env.payload.unwrap()["stage"], "failed");
    }
}
