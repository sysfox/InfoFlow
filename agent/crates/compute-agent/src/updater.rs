use crate::config::{ComputeAgentConfig, AGENT_VERSION};
use crate::telemetry;
use agent_common::ota::{
    is_semver_newer, parse_semver_triplet, validate_download_origin, validate_expected_size,
    verify_digest_hex, verify_smoke_version_output_for, DEFAULT_MAX_UPDATE_BYTES,
};
use agent_common::protocol::{Envelope, UpdateCommandPayload, UpdateStatusPayload};
use chrono::Utc;
use futures_util::StreamExt;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{Arc, OnceLock};
use std::time::Duration;
use tokio::sync::{mpsc, RwLock};
use tracing::{error, info, warn};

const SMOKE_TEST_TIMEOUT: Duration = Duration::from_secs(15);
pub const MAX_LOCAL_UPDATE_BYTES: u64 = 128 * 1024 * 1024;
#[cfg(windows)]
const CREATE_NO_WINDOW: u32 = 0x0800_0000;

fn update_lock() -> &'static Arc<tokio::sync::Mutex<()>> {
    static LOCK: OnceLock<Arc<tokio::sync::Mutex<()>>> = OnceLock::new();
    LOCK.get_or_init(|| Arc::new(tokio::sync::Mutex::new(())))
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct AvailableReleaseInfo {
    pub release_id: String,
    pub version: String,
    pub os: String,
    pub arch: String,
    pub size_bytes: i64,
    pub sha256: String,
    #[serde(default)]
    pub release_notes: String,
    pub download_url: String,
    #[serde(default)]
    pub signature: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LocalUpdateState {
    pub stage: String,
    pub current_version: String,
    pub target_version: Option<String>,
    pub progress_pct: u8,
    pub message: Option<String>,
    pub checked_at: Option<String>,
    pub source: Option<String>,
    pub available_release: Option<AvailableReleaseInfo>,
}

impl Default for LocalUpdateState {
    fn default() -> Self {
        Self {
            stage: "idle".to_string(),
            current_version: AGENT_VERSION.to_string(),
            target_version: None,
            progress_pct: 0,
            message: None,
            checked_at: None,
            source: None,
            available_release: None,
        }
    }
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
    #[serde(default)]
    os: String,
    #[serde(default)]
    arch: String,
    sha256: String,
    #[serde(default)]
    signature: String,
    #[serde(default)]
    size_bytes: i64,
    #[serde(default)]
    release_notes: String,
}

#[cfg_attr(windows, allow(dead_code))]
fn staged_windows_update_path_from_str(raw: &str) -> PathBuf {
    let (dir, file_name) = match raw.rfind(|c| c == '/' || c == '\\') {
        Some(idx) => {
            let dir = &raw[..idx];
            let sep = &raw[idx..idx + 1];
            let parent = if dir.is_empty() || dir.ends_with(':') {
                format!("{}{}", dir, sep)
            } else {
                dir.to_string()
            };
            (parent, &raw[idx + 1..])
        }
        None => (".".to_string(), raw),
    };
    let stem = Path::new(file_name)
        .file_stem()
        .and_then(|s| s.to_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("infoflow-compute-agent");
    Path::new(&dir).join(format!("{}.update.exe", stem))
}

/// Computes the staged binary path next to `current_exe`.
/// On Windows, preserves the `.exe` suffix (`{stem}.update.exe`) so the OS can execute it.
pub fn staged_update_path_for(current_exe: &Path, is_windows: bool) -> PathBuf {
    if is_windows {
        if cfg!(windows) {
            let parent = current_exe.parent().unwrap_or_else(|| Path::new("."));
            let stem = current_exe
                .file_stem()
                .and_then(|s| s.to_str())
                .filter(|s| !s.is_empty())
                .unwrap_or("infoflow-compute-agent");
            parent.join(format!("{}.update.exe", stem))
        } else {
            staged_windows_update_path_from_str(&current_exe.to_string_lossy())
        }
    } else {
        let parent = current_exe.parent().unwrap_or_else(|| Path::new("."));
        parent.join(format!(
            ".infoflow-compute-agent.update.{}",
            uuid::Uuid::new_v4()
        ))
    }
}

fn staged_update_path(current_exe: &Path) -> PathBuf {
    staged_update_path_for(current_exe, cfg!(windows))
}

/// Best-effort cleanup of stale update artifacts (`*.update.exe`, `*.new`, `*.old`) next to `current_exe`.
pub fn cleanup_stale_update_files() {
    let Ok(current_exe) = std::env::current_exe() else {
        return;
    };
    cleanup_stale_update_files_in(&current_exe);
}

fn cleanup_stale_update_files_in(current_exe: &Path) {
    let Some(parent) = current_exe.parent() else {
        return;
    };
    let current_name = current_exe
        .file_name()
        .map(|n| n.to_string_lossy().to_ascii_lowercase());
    let Ok(entries) = fs::read_dir(parent) else {
        return;
    };
    for entry in entries.flatten() {
        let Ok(ft) = entry.file_type() else {
            continue;
        };
        if !ft.is_file() {
            continue;
        }
        let name = entry.file_name().to_string_lossy().into_owned();
        let lower = name.to_ascii_lowercase();
        if current_name.as_deref() == Some(lower.as_str()) {
            continue;
        }
        if lower.ends_with(".update.exe")
            || lower.ends_with(".new")
            || lower.ends_with(".old")
            || lower.starts_with(".infoflow-compute-agent.update.")
        {
            let _ = fs::remove_file(entry.path());
        }
    }
}

async fn set_local_state(
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
    stage: &str,
    target_version: Option<String>,
    progress_pct: u8,
    message: Option<String>,
    source: Option<&str>,
) {
    let Some(state) = state_opt else { return };
    let mut g = state.write().await;
    g.stage = stage.to_string();
    g.current_version = AGENT_VERSION.to_string();
    if target_version.is_some() {
        g.target_version = target_version;
    }
    g.progress_pct = progress_pct.min(100);
    g.message = message;
    if let Some(src) = source {
        g.source = Some(src.to_string());
    }
}

async fn send_status(
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    cmd: &UpdateCommandPayload,
    stage: &str,
    msg: Option<String>,
) {
    let Some(out_tx) = out_tx_opt else { return };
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
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
    cmd: &UpdateCommandPayload,
    tmp_path: Option<&Path>,
    source: &str,
    err: String,
) -> Result<(), String> {
    if let Some(p) = tmp_path {
        let _ = fs::remove_file(p);
    }
    set_local_state(
        state_opt,
        "failed",
        if cmd.version.trim().is_empty() {
            None
        } else {
            Some(cmd.version.clone())
        },
        0,
        Some(err.clone()),
        Some(source),
    )
    .await;
    send_status(out_tx_opt, cmd, "failed", Some(err.clone())).await;
    Err(err)
}

fn resolve_release_download_url(master_url: &str, raw_url: &str) -> String {
    let trimmed = raw_url.trim();
    if trimmed.starts_with("http://") || trimmed.starts_with("https://") {
        return trimmed.to_string();
    }
    let base = master_url.trim_end_matches('/');
    if trimmed.starts_with('/') {
        format!("{}{}", base, trimmed)
    } else {
        format!("{}/{}", base, trimmed)
    }
}

/// Queries the Master for the latest compatible compute-agent release without downloading it.
pub async fn check_latest_release(
    cfg: &ComputeAgentConfig,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
) -> Result<Option<AvailableReleaseInfo>, String> {
    if !cfg.is_enrolled() {
        let msg = "node is not enrolled to a Master server".to_string();
        if let Some(state) = state_opt {
            let mut g = state.write().await;
            g.stage = "failed".to_string();
            g.message = Some(msg.clone());
            g.checked_at = Some(Utc::now().to_rfc3339());
            g.available_release = None;
            g.progress_pct = 0;
        }
        return Err(msg);
    }

    set_local_state(
        state_opt,
        "checking",
        None,
        0,
        Some("checking Master for updates".to_string()),
        None,
    )
    .await;

    let os = telemetry::normalized_os();
    let arch = telemetry::normalized_arch();
    let url = format!(
        "{}/api/v1/agent/releases/latest?agent_kind=compute&os={}&arch={}",
        cfg.master_url.trim_end_matches('/'),
        os,
        arch
    );

    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(20))
        .redirect(reqwest::redirect::Policy::none())
        .build()
    {
        Ok(c) => c,
        Err(e) => {
            let msg = e.to_string();
            set_local_state(state_opt, "failed", None, 0, Some(msg.clone()), None).await;
            return Err(msg);
        }
    };

    let resp = match client.get(&url).send().await {
        Ok(r) => r,
        Err(e) => {
            let msg = format!("update check failed: {}", e);
            if let Some(state) = state_opt {
                let mut g = state.write().await;
                g.stage = "failed".to_string();
                g.message = Some(msg.clone());
                g.checked_at = Some(Utc::now().to_rfc3339());
                g.progress_pct = 0;
            }
            return Err(msg);
        }
    };

    let checked_at = Utc::now().to_rfc3339();
    if resp.status() == reqwest::StatusCode::NOT_FOUND
        || resp.status() == reqwest::StatusCode::NO_CONTENT
    {
        if let Some(state) = state_opt {
            let mut g = state.write().await;
            g.stage = "up_to_date".to_string();
            g.current_version = AGENT_VERSION.to_string();
            g.target_version = None;
            g.progress_pct = 0;
            g.message = Some("no newer release published".to_string());
            g.checked_at = Some(checked_at);
            g.available_release = None;
        }
        return Ok(None);
    }

    if !resp.status().is_success() {
        let msg = format!("update check returned HTTP {}", resp.status());
        if let Some(state) = state_opt {
            let mut g = state.write().await;
            g.stage = "failed".to_string();
            g.message = Some(msg.clone());
            g.checked_at = Some(checked_at);
            g.progress_pct = 0;
        }
        return Err(msg);
    }

    let body: LatestReleaseEnvelope = match resp.json().await {
        Ok(b) => b,
        Err(e) => {
            let msg = format!("invalid release metadata: {}", e);
            if let Some(state) = state_opt {
                let mut g = state.write().await;
                g.stage = "failed".to_string();
                g.message = Some(msg.clone());
                g.checked_at = Some(checked_at);
                g.progress_pct = 0;
            }
            return Err(msg);
        }
    };

    let rel = body.data.release;
    let dl_url = resolve_release_download_url(&cfg.master_url, &body.data.download_url);
    if !is_semver_newer(&rel.version, AGENT_VERSION) {
        if let Some(state) = state_opt {
            let mut g = state.write().await;
            g.stage = "up_to_date".to_string();
            g.current_version = AGENT_VERSION.to_string();
            g.target_version = None;
            g.progress_pct = 0;
            g.message = Some(format!("v{} is up to date", AGENT_VERSION));
            g.checked_at = Some(checked_at);
            g.available_release = None;
        }
        return Ok(None);
    }

    let info = AvailableReleaseInfo {
        release_id: rel.id,
        version: rel.version,
        os: if rel.os.is_empty() {
            os.to_string()
        } else {
            rel.os
        },
        arch: if rel.arch.is_empty() {
            arch.to_string()
        } else {
            rel.arch
        },
        size_bytes: rel.size_bytes,
        sha256: rel.sha256,
        release_notes: rel.release_notes,
        download_url: dl_url,
        signature: rel.signature,
    };

    if let Some(state) = state_opt {
        let mut g = state.write().await;
        g.stage = "available".to_string();
        g.current_version = AGENT_VERSION.to_string();
        g.target_version = Some(info.version.clone());
        g.progress_pct = 0;
        g.message = Some(format!("v{} available", info.version));
        g.checked_at = Some(checked_at);
        g.available_release = Some(info.clone());
    }

    Ok(Some(info))
}

pub async fn check_and_apply_latest(
    cfg: &ComputeAgentConfig,
    config_path: &Path,
    out_tx: &mpsc::Sender<Envelope>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
) -> Result<(), String> {
    if !cfg.auto_update || !cfg.is_enrolled() {
        return Ok(());
    }
    let Some(info) = check_latest_release(cfg, state_opt).await? else {
        return Ok(());
    };
    info!(
        current = AGENT_VERSION,
        latest = %info.version,
        "new compute-agent release available"
    );
    let cmd = UpdateCommandPayload {
        release_id: info.release_id,
        version: info.version,
        download_url: info.download_url,
        sha256: info.sha256,
        signature: info.signature,
        size_bytes: info.size_bytes,
    };
    perform_update_with_options(
        cfg,
        config_path,
        cmd,
        Some(out_tx),
        state_opt,
        false,
        "auto",
    )
    .await
}

pub async fn perform_update(
    cfg: &ComputeAgentConfig,
    config_path: &Path,
    cmd: UpdateCommandPayload,
    out_tx: &mpsc::Sender<Envelope>,
) -> Result<(), String> {
    perform_update_with_options(cfg, config_path, cmd, Some(out_tx), None, false, "remote").await
}

pub async fn perform_update_with_options(
    cfg: &ComputeAgentConfig,
    config_path: &Path,
    cmd: UpdateCommandPayload,
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
    allow_when_auto_disabled: bool,
    source: &str,
) -> Result<(), String> {
    if !allow_when_auto_disabled && !cfg.auto_update {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            "auto-update disabled".into(),
        )
        .await;
    }
    let target_version = cmd.version.trim().to_string();
    if target_version.is_empty() {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            "missing target version".into(),
        )
        .await;
    }
    if target_version == AGENT_VERSION {
        set_local_state(
            state_opt,
            "up_to_date",
            Some(target_version.clone()),
            0,
            Some("already up to date".into()),
            Some(source),
        )
        .await;
        send_status(out_tx_opt, &cmd, "up_to_date", Some("already up to date".into())).await;
        return Ok(());
    }
    if !is_semver_newer(&target_version, AGENT_VERSION) {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            format!(
                "refusing downgrade or invalid target version '{}' (current '{}')",
                target_version, AGENT_VERSION
            ),
        )
        .await;
    }
    if cmd.sha256.trim().len() != 64 {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            "invalid SHA-256 digest".into(),
        )
        .await;
    }
    let sig_trimmed = cmd.signature.trim();
    if !sig_trimmed.is_empty()
        && !(sig_trimmed.len() >= 64
            && sig_trimmed
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || matches!(c, '+' | '/' | '=' | '-' | '_')))
    {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            "malformed update signature format".into(),
        )
        .await;
    }
    let dl_url = resolve_release_download_url(&cfg.master_url, &cmd.download_url);
    if let Err(e) = validate_download_origin(&dl_url, &cfg.master_url) {
        return fail_update(out_tx_opt, state_opt, &cmd, None, source, e).await;
    }
    if let Err(e) = validate_expected_size(cmd.size_bytes, None, DEFAULT_MAX_UPDATE_BYTES) {
        return fail_update(out_tx_opt, state_opt, &cmd, None, source, e).await;
    }

    let Ok(_guard) = update_lock().clone().try_lock_owned() else {
        // Do not overwrite the active update's local progress state on contention.
        let err = "another update is already in progress".to_string();
        send_status(out_tx_opt, &cmd, "failed", Some(err.clone())).await;
        return Err(err);
    };

    let current_exe = match std::env::current_exe() {
        Ok(p) => p,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                None,
                source,
                format!("current_exe failed: {}", e),
            )
            .await
        }
    };

    let staged_path = staged_update_path(&current_exe);
    let _ = fs::remove_file(&staged_path);

    let dl_msg = format!("downloading {}", target_version);
    set_local_state(
        state_opt,
        "downloading",
        Some(target_version.clone()),
        0,
        Some(dl_msg.clone()),
        Some(source),
    )
    .await;
    send_status(out_tx_opt, &cmd, "downloading", Some(dl_msg)).await;

    let client = match reqwest::Client::builder()
        .timeout(Duration::from_secs(300))
        .redirect(reqwest::redirect::Policy::none())
        .build()
    {
        Ok(c) => c,
        Err(e) => {
            return fail_update(out_tx_opt, state_opt, &cmd, None, source, e.to_string()).await
        }
    };

    let dl_resp = match client
        .get(&dl_url)
        .header("Authorization", format!("Bearer {}", cfg.node_token))
        .header("X-Node-ID", &cfg.node_id)
        .send()
        .await
    {
        Ok(r) => r,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                None,
                source,
                format!("download failed: {}", e),
            )
            .await
        }
    };
    if !dl_resp.status().is_success() {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            None,
            source,
            format!("download returned HTTP {}", dl_resp.status()),
        )
        .await;
    }

    let content_len = dl_resp.content_length();
    let expected_size =
        match validate_expected_size(cmd.size_bytes, content_len, DEFAULT_MAX_UPDATE_BYTES) {
            Ok(exp) => exp,
            Err(e) => return fail_update(out_tx_opt, state_opt, &cmd, None, source, e).await,
        };
    let progress_total = expected_size.or(content_len);

    let mut staged_opts = fs::OpenOptions::new();
    staged_opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        staged_opts.mode(0o700).custom_flags(libc::O_NOFOLLOW);
    }
    let mut out_file = match staged_opts.open(&staged_path) {
        Ok(f) => f,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                None,
                source,
                format!("failed to create staged binary: {}", e),
            )
            .await
        }
    };

    let mut hasher = Sha256::new();
    let mut downloaded: u64 = 0;
    let mut last_pct: u8 = 0;
    let mut stream = dl_resp.bytes_stream();
    while let Some(chunk_res) = stream.next().await {
        let chunk = match chunk_res {
            Ok(c) => c,
            Err(e) => {
                drop(out_file);
                return fail_update(
                    out_tx_opt,
                    state_opt,
                    &cmd,
                    Some(&staged_path),
                    source,
                    e.to_string(),
                )
                .await;
            }
        };
        downloaded = downloaded.saturating_add(chunk.len() as u64);
        if downloaded > DEFAULT_MAX_UPDATE_BYTES {
            drop(out_file);
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                Some(&staged_path),
                source,
                "update exceeds max size".into(),
            )
            .await;
        }
        if let Some(exp) = expected_size {
            if downloaded > exp {
                drop(out_file);
                return fail_update(
                    out_tx_opt,
                    state_opt,
                    &cmd,
                    Some(&staged_path),
                    source,
                    "update exceeded declared size_bytes".into(),
                )
                .await;
            }
        }
        hasher.update(&chunk);
        if let Err(e) = out_file.write_all(&chunk) {
            drop(out_file);
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                Some(&staged_path),
                source,
                e.to_string(),
            )
            .await;
        }
        if let Some(total) = progress_total {
            if total > 0 {
                let pct = ((downloaded.saturating_mul(100)) / total).min(100) as u8;
                if pct != last_pct {
                    last_pct = pct;
                    set_local_state(
                        state_opt,
                        "downloading",
                        Some(target_version.clone()),
                        pct,
                        Some(format!("downloading {} ({}%)", target_version, pct)),
                        Some(source),
                    )
                    .await;
                }
            }
        }
    }
    if let Some(exp) = expected_size {
        if downloaded != exp {
            drop(out_file);
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                Some(&staged_path),
                source,
                "update size mismatch".into(),
            )
            .await;
        }
    }
    if let Err(e) = out_file.sync_all() {
        drop(out_file);
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            Some(&staged_path),
            source,
            e.to_string(),
        )
        .await;
    }
    drop(out_file);

    set_local_state(
        state_opt,
        "verifying",
        Some(target_version.clone()),
        100,
        Some("verifying SHA-256".into()),
        Some(source),
    )
    .await;
    send_status(out_tx_opt, &cmd, "verifying", Some("verifying SHA-256".into())).await;
    let actual_sha = hex::encode(hasher.finalize());
    if let Err(e) = verify_digest_hex(&actual_sha, &cmd.sha256) {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            Some(&staged_path),
            source,
            e,
        )
        .await;
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        if let Err(e) = fs::set_permissions(&staged_path, fs::Permissions::from_mode(0o755)) {
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                Some(&staged_path),
                source,
                e.to_string(),
            )
            .await;
        }
    }

    set_local_state(
        state_opt,
        "smoke_test",
        Some(target_version.clone()),
        100,
        Some("running --version smoke test".into()),
        Some(source),
    )
    .await;
    send_status(
        out_tx_opt,
        &cmd,
        "smoke_test",
        Some("running --version smoke test".into()),
    )
    .await;
    let out_str = match run_smoke_test(&staged_path).await {
        Ok(s) => s,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &cmd,
                Some(&staged_path),
                source,
                e,
            )
            .await
        }
    };
    if let Err(e) =
        verify_smoke_version_output_for("infoflow-compute-agent", &out_str, &target_version)
    {
        return fail_update(
            out_tx_opt,
            state_opt,
            &cmd,
            Some(&staged_path),
            source,
            e,
        )
        .await;
    }

    perform_swap_and_restart(
        &current_exe,
        &staged_path,
        config_path,
        &cmd,
        &target_version,
        out_tx_opt,
        state_opt,
        source,
        _guard,
    )
    .await
}

fn looks_like_native_binary(data: &[u8]) -> bool {
    #[cfg(windows)]
    {
        data.len() >= 2 && data[0] == b'M' && data[1] == b'Z'
    }
    #[cfg(target_os = "linux")]
    {
        data.len() >= 4 && &data[..4] == b"\x7fELF"
    }
    #[cfg(not(any(windows, target_os = "linux")))]
    {
        data.len() >= 4
    }
}

pub fn parse_smoke_version_token(stdout: &str) -> Result<String, String> {
    let trimmed = stdout.trim();
    let Some(rest) = trimmed.strip_prefix("infoflow-compute-agent ") else {
        return Err(format!(
            "smoke test banner mismatch: expected 'infoflow-compute-agent <version>', got '{}'",
            trimmed
        ));
    };
    let token = rest.trim();
    if token.is_empty() || token.contains(char::is_whitespace) {
        return Err(format!(
            "invalid version token in smoke test output: '{}'",
            trimmed
        ));
    }
    let core = token.split(['-', '+']).next().unwrap_or(token);
    if parse_semver_triplet(core).is_none() {
        return Err(format!("invalid semver version token: '{}'", token));
    }
    Ok(token.to_string())
}

async fn run_smoke_test(staged_path: &Path) -> Result<String, String> {
    let mut smoke_cmd = tokio::process::Command::new(staged_path);
    smoke_cmd
        .arg("--version")
        .stdin(Stdio::null())
        .kill_on_drop(true);
    #[cfg(windows)]
    smoke_cmd.creation_flags(CREATE_NO_WINDOW);

    let smoke = match tokio::time::timeout(SMOKE_TEST_TIMEOUT, smoke_cmd.output()).await {
        Ok(Ok(out)) => out,
        Ok(Err(e)) => return Err(format!("smoke test failed: {}", e)),
        Err(_) => return Err("smoke test timed out".into()),
    };
    if !smoke.status.success() {
        return Err(format!("smoke test exited with {}", smoke.status));
    }
    Ok(String::from_utf8_lossy(&smoke.stdout).into_owned())
}

#[allow(clippy::too_many_arguments)]
async fn perform_swap_and_restart(
    current_exe: &Path,
    staged_path: &Path,
    config_path: &Path,
    cmd: &UpdateCommandPayload,
    target_version: &str,
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
    source: &str,
    guard: tokio::sync::OwnedMutexGuard<()>,
) -> Result<(), String> {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        set_local_state(
            state_opt,
            "replacing",
            Some(target_version.to_string()),
            100,
            Some("spawning Windows apply-update helper".into()),
            Some(source),
        )
        .await;
        send_status(
            out_tx_opt,
            cmd,
            "replacing",
            Some("spawning Windows apply-update helper".into()),
        )
        .await;

        let my_pid = std::process::id();
        let spawn_res = Command::new(staged_path)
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
            .creation_flags(CREATE_NO_WINDOW)
            .spawn();
        if let Err(e) = spawn_res {
            return fail_update(
                out_tx_opt,
                state_opt,
                cmd,
                Some(staged_path),
                source,
                format!("failed to launch apply-update helper: {}", e),
            )
            .await;
        }
        let msg = format!("updated to {}, restarting", target_version);
        set_local_state(
            state_opt,
            "restarting",
            Some(target_version.to_string()),
            100,
            Some(msg.clone()),
            Some(source),
        )
        .await;
        send_status(out_tx_opt, cmd, "restarting", Some(msg)).await;
        tokio::spawn(async move {
            let _hold = guard;
            tokio::time::sleep(Duration::from_millis(450)).await;
            std::process::exit(0);
        });
        Ok(())
    }

    #[cfg(not(windows))]
    {
        set_local_state(
            state_opt,
            "replacing",
            Some(target_version.to_string()),
            100,
            Some("swapping binary atomically".into()),
            Some(source),
        )
        .await;
        send_status(
            out_tx_opt,
            cmd,
            "replacing",
            Some("swapping binary atomically".into()),
        )
        .await;
        let backup = PathBuf::from(format!("{}.old", current_exe.display()));
        let _ = fs::copy(current_exe, &backup);
        if let Err(e) = fs::rename(staged_path, current_exe) {
            return fail_update(
                out_tx_opt,
                state_opt,
                cmd,
                Some(staged_path),
                source,
                format!("atomic rename failed: {}", e),
            )
            .await;
        }
        let msg = format!("updated to {}, restarting", target_version);
        set_local_state(
            state_opt,
            "restarting",
            Some(target_version.to_string()),
            100,
            Some(msg.clone()),
            Some(source),
        )
        .await;
        send_status(out_tx_opt, cmd, "restarting", Some(msg)).await;
        let exe_owned = current_exe.to_path_buf();
        let cfg_owned = config_path.to_path_buf();
        tokio::spawn(async move {
            let _hold = guard;
            tokio::time::sleep(Duration::from_millis(450)).await;
            let _ = tokio::task::spawn_blocking(move || {
                restart_compute_agent(&exe_owned, &cfg_owned);
            })
            .await;
        });
        Ok(())
    }
}

/// Validates a raw local binary payload synchronously (size, native header, `--version` smoke test),
/// launches the replacement helper (or atomic swap), and schedules a delayed restart so callers
/// (such as HTTP 202) can flush their response cleanly. Returns the detected target version.
pub async fn apply_local_binary_bytes(
    config_path: &Path,
    data: &[u8],
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
) -> Result<String, String> {
    let source = "manual_file";
    let empty_cmd = UpdateCommandPayload {
        release_id: String::new(),
        version: String::new(),
        download_url: String::new(),
        sha256: String::new(),
        signature: String::new(),
        size_bytes: data.len() as i64,
    };

    if data.is_empty() {
        return fail_update(
            out_tx_opt,
            state_opt,
            &empty_cmd,
            None,
            source,
            "binary payload is empty".into(),
        )
        .await
        .map(|_| String::new());
    }
    if (data.len() as u64) > MAX_LOCAL_UPDATE_BYTES {
        return fail_update(
            out_tx_opt,
            state_opt,
            &empty_cmd,
            None,
            source,
            format!(
                "binary exceeds maximum allowed size ({} MiB)",
                MAX_LOCAL_UPDATE_BYTES / (1024 * 1024)
            ),
        )
        .await
        .map(|_| String::new());
    }
    if !looks_like_native_binary(data) {
        return fail_update(
            out_tx_opt,
            state_opt,
            &empty_cmd,
            None,
            source,
            "file is not a valid executable for this platform".into(),
        )
        .await
        .map(|_| String::new());
    }

    let Ok(guard) = update_lock().clone().try_lock_owned() else {
        // Do not overwrite the active update's local progress state on contention.
        let err = "another update is already in progress".to_string();
        send_status(out_tx_opt, &empty_cmd, "failed", Some(err.clone())).await;
        return Err(err);
    };

    let current_exe = match std::env::current_exe() {
        Ok(p) => p,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &empty_cmd,
                None,
                source,
                format!("current_exe failed: {}", e),
            )
            .await
            .map(|_| String::new())
        }
    };

    let staged_path = staged_update_path(&current_exe);
    let _ = fs::remove_file(&staged_path);

    set_local_state(
        state_opt,
        "verifying",
        None,
        50,
        Some("staging local update binary".into()),
        Some(source),
    )
    .await;

    let mut hasher = Sha256::new();
    hasher.update(data);
    let sha_hex = hex::encode(hasher.finalize());

    let write_res = (|| -> Result<(), String> {
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o700).custom_flags(libc::O_NOFOLLOW);
        }
        let mut f = opts
            .open(&staged_path)
            .map_err(|e| format!("failed to create staged binary: {}", e))?;
        f.write_all(data)
            .map_err(|e| format!("failed to write staged binary: {}", e))?;
        f.sync_all()
            .map_err(|e| format!("failed to sync staged binary: {}", e))?;
        Ok(())
    })();
    if let Err(e) = write_res {
        return fail_update(
            out_tx_opt,
            state_opt,
            &empty_cmd,
            Some(&staged_path),
            source,
            e,
        )
        .await
        .map(|_| String::new());
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        if let Err(e) = fs::set_permissions(&staged_path, fs::Permissions::from_mode(0o755)) {
            return fail_update(
                out_tx_opt,
                state_opt,
                &empty_cmd,
                Some(&staged_path),
                source,
                e.to_string(),
            )
            .await
            .map(|_| String::new());
        }
    }

    set_local_state(
        state_opt,
        "smoke_test",
        None,
        80,
        Some("running --version smoke test".into()),
        Some(source),
    )
    .await;

    let smoke_out = match run_smoke_test(&staged_path).await {
        Ok(s) => s,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &empty_cmd,
                Some(&staged_path),
                source,
                e,
            )
            .await
            .map(|_| String::new())
        }
    };

    let target_version = match parse_smoke_version_token(&smoke_out) {
        Ok(v) => v,
        Err(e) => {
            return fail_update(
                out_tx_opt,
                state_opt,
                &empty_cmd,
                Some(&staged_path),
                source,
                e,
            )
            .await
            .map(|_| String::new())
        }
    };

    let cmd = UpdateCommandPayload {
        release_id: String::new(),
        version: target_version.clone(),
        download_url: String::new(),
        sha256: sha_hex,
        signature: String::new(),
        size_bytes: data.len() as i64,
    };

    perform_swap_and_restart(
        &current_exe,
        &staged_path,
        config_path,
        &cmd,
        &target_version,
        out_tx_opt,
        state_opt,
        source,
        guard,
    )
    .await?;

    Ok(target_version)
}

pub async fn apply_local_binary_file(
    config_path: &Path,
    file_path: &Path,
    out_tx_opt: Option<&mpsc::Sender<Envelope>>,
    state_opt: Option<&Arc<RwLock<LocalUpdateState>>>,
) -> Result<String, String> {
    let meta = fs::metadata(file_path)
        .map_err(|e| format!("failed to read {}: {}", file_path.display(), e))?;
    if !meta.is_file() {
        return Err(format!("{} is not a regular file", file_path.display()));
    }
    if meta.len() == 0 {
        return Err("update file is empty".into());
    }
    if meta.len() > MAX_LOCAL_UPDATE_BYTES {
        return Err(format!(
            "update file exceeds maximum allowed size ({} MiB)",
            MAX_LOCAL_UPDATE_BYTES / (1024 * 1024)
        ));
    }
    let path_owned = file_path.to_path_buf();
    let data = tokio::task::spawn_blocking(move || fs::read(&path_owned))
        .await
        .map_err(|e| e.to_string())?
        .map_err(|e| format!("failed to read update file: {}", e))?;
    apply_local_binary_bytes(config_path, &data, out_tx_opt, state_opt).await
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
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        relaunch.creation_flags(CREATE_NO_WINDOW);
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
            #[cfg(windows)]
            {
                use std::os::windows::process::CommandExt;
                rollback_cmd.creation_flags(CREATE_NO_WINDOW);
            }
            let _ = rollback_cmd.spawn();
        }
        return Err(format!("relaunch failed (rolled back): {}", e));
    }
    Ok(())
}

pub fn wait_for_pid_exit(pid: u32, max_wait: Duration) {
    let deadline = std::time::Instant::now() + max_wait;
    while std::time::Instant::now() < deadline {
        if !pid_is_running(pid) {
            return;
        }
        std::thread::sleep(Duration::from_millis(150));
    }
    warn!(pid, "timed out waiting for parent process exit; attempting replace");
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
    {
        let Ok(raw_pid) = i32::try_from(pid) else {
            return false;
        };
        if raw_pid <= 0 {
            return false;
        }
        unsafe { libc::kill(raw_pid, 0) == 0 }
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
    for suffix in ["bak", "old"] {
        let backup = PathBuf::from(format!("{}.{}", exe_path.display(), suffix));
        if backup.exists() {
            if let Ok(()) = fs::rename(&backup, exe_path) {
                error!(backup = %backup.display(), "restored backup binary after exec failure");
                break;
            }
        }
    }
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
        let state = Arc::new(RwLock::new(LocalUpdateState::default()));
        let res = perform_update_with_options(
            &cfg,
            Path::new("config.toml"),
            cmd,
            Some(&tx),
            Some(&state),
            false,
            "remote",
        )
        .await;
        assert!(res.is_err());
        assert!(res.unwrap_err().contains("auto-update disabled"));
        let env = rx.recv().await.unwrap();
        assert_eq!(env.msg_type, "update_status");
        assert_eq!(env.payload.unwrap()["stage"], "failed");
        assert_eq!(state.read().await.stage, "failed");
    }

    #[tokio::test]
    async fn manual_override_bypasses_auto_update_disabled_guard() {
        let mut cfg = ComputeAgentConfig::default();
        cfg.auto_update = false;
        cfg.master_url = "https://panel.example.com".into();
        let cmd = UpdateCommandPayload {
            release_id: "rel-1".into(),
            version: "9.9.9".into(),
            download_url: "https://evil.example.com/api/v1/agent/releases/rel-1/download".into(),
            sha256: "a".repeat(64),
            signature: String::new(),
            size_bytes: 100,
        };
        let state = Arc::new(RwLock::new(LocalUpdateState::default()));
        let res = perform_update_with_options(
            &cfg,
            Path::new("config.toml"),
            cmd,
            None,
            Some(&state),
            true,
            "manual_master",
        )
        .await;
        assert!(res.is_err());
        let err = res.unwrap_err();
        // Passed the auto_update guard and reached origin validation.
        assert!(!err.contains("auto-update disabled"));
        assert!(err.contains("origin"));
    }

    #[test]
    fn windows_staged_path_preserves_exe_suffix() {
        let win_exe = Path::new(r"C:\Users\demo\AppData\Local\InfoFlowCompute\infoflow-compute-agent.exe");
        let staged = staged_update_path_for(win_exe, true);
        let name = staged.file_name().unwrap().to_string_lossy();
        assert_eq!(name, "infoflow-compute-agent.update.exe");
        assert!(name.ends_with(".exe"));

        let cross_nested = staged_windows_update_path_from_str(
            r"C:\Users\demo\AppData\Local\InfoFlowCompute\infoflow-compute-agent.exe",
        );
        assert_eq!(
            cross_nested.file_name().unwrap().to_string_lossy(),
            "infoflow-compute-agent.update.exe"
        );
        assert!(cross_nested
            .to_string_lossy()
            .starts_with(r"C:\Users\demo\AppData\Local\InfoFlowCompute"));

        let cross_root = staged_windows_update_path_from_str(r"C:\infoflow-compute-agent.exe");
        assert_eq!(
            cross_root.file_name().unwrap().to_string_lossy(),
            "infoflow-compute-agent.update.exe"
        );
        assert!(cross_root.to_string_lossy().starts_with(r"C:\"));

        let unix_exe = Path::new("/usr/local/bin/infoflow-compute-agent");
        let staged_unix = staged_update_path_for(unix_exe, false);
        assert!(staged_unix
            .file_name()
            .unwrap()
            .to_string_lossy()
            .starts_with(".infoflow-compute-agent.update."));
    }

    #[test]
    fn parses_valid_smoke_version_and_rejects_foreign() {
        assert_eq!(
            parse_smoke_version_token("infoflow-compute-agent 0.3.2\n").unwrap(),
            "0.3.2"
        );
        assert_eq!(
            parse_smoke_version_token("infoflow-compute-agent 0.4.0-rc.1").unwrap(),
            "0.4.0-rc.1"
        );
        assert!(parse_smoke_version_token("infoflow-agent 0.3.2").is_err());
        assert!(parse_smoke_version_token("infoflow-compute-agent notaversion").is_err());
        assert!(parse_smoke_version_token("random output").is_err());
    }

    #[tokio::test]
    async fn local_binary_bytes_rejects_empty_and_non_binary() {
        let res_empty = apply_local_binary_bytes(Path::new("cfg.toml"), &[], None, None).await;
        assert!(res_empty.is_err());
        let res_bad =
            apply_local_binary_bytes(Path::new("cfg.toml"), b"hello world", None, None).await;
        assert!(res_bad.is_err());
    }

    #[test]
    fn cleanup_removes_stale_files_only() {
        let dir = std::env::temp_dir().join(format!("if-clean-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let cur = dir.join("infoflow-compute-agent.exe");
        let upd = dir.join("infoflow-compute-agent.update.exe");
        let old = dir.join("infoflow-compute-agent.exe.old");
        let newf = dir.join("infoflow-compute-agent.exe.new");
        let keep = dir.join("config.toml");
        for p in [&cur, &upd, &old, &newf, &keep] {
            fs::write(p, b"x").unwrap();
        }
        cleanup_stale_update_files_in(&cur);
        assert!(cur.exists());
        assert!(keep.exists());
        assert!(!upd.exists());
        assert!(!old.exists());
        assert!(!newf.exists());
        let _ = fs::remove_dir_all(&dir);
    }
}
