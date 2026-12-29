use crate::executor;
use crate::files;
use crate::ws_client::{resolve_and_validate_transfer_url, ComputeRuntime};
use agent_common::protocol::{ComputeSlicerInfo, RpcResponse};
use futures_util::StreamExt;
use reqwest::Body;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
#[cfg(not(windows))]
use std::process::Command;
use std::sync::Arc;
use std::time::Duration;
use tokio::io::AsyncReadExt;
use tokio::sync::Semaphore;
use tracing::{info, warn};

const MAX_SLICE_BYTES: u64 = 100 * 1024 * 1024; // 100 MiB
const MAX_INSTALL_DOWNLOAD_BYTES: u64 = 512 * 1024 * 1024; // 512 MiB
const MAX_INSTALL_UNPACKED_BYTES: u64 = 1024 * 1024 * 1024; // 1 GiB
const DEFAULT_SLICE_TIMEOUT_SEC: u64 = 180;
const MIN_SLICE_TIMEOUT_SEC: u64 = 15;
const MAX_SLICE_TIMEOUT_SEC: u64 = 600;
#[cfg(not(windows))]
const PROBE_TIMEOUT: Duration = Duration::from_secs(5);
const MAX_CONCURRENT_SLICES: usize = 2;
const ORCA_LATEST_RELEASE_API: &str =
    "https://api.github.com/repos/OrcaSlicer/OrcaSlicer/releases/latest";

static SLICE_SEMAPHORE: std::sync::OnceLock<Semaphore> = std::sync::OnceLock::new();

fn slice_semaphore() -> &'static Semaphore {
    SLICE_SEMAPHORE.get_or_init(|| Semaphore::new(MAX_CONCURRENT_SLICES))
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct SlicerInstallState {
    pub stage: String,
    pub progress_pct: u8,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub version: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub message: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error: String,
}

impl Default for SlicerInstallState {
    fn default() -> Self {
        Self {
            stage: "idle".to_string(),
            progress_pct: 0,
            version: String::new(),
            message: String::new(),
            error: String::new(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct ManagedManifest {
    version: String,
    executable: String,
    installed_at: String,
}

struct TempDirGuard(PathBuf);

impl Drop for TempDirGuard {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

#[derive(Debug, Deserialize)]
struct SliceRpcPayload {
    slice_id: String,
    #[serde(default)]
    filename: String,
    #[serde(default)]
    settings: Value,
    input_transfer_url: String,
    output_transfer_url: String,
    #[serde(default)]
    max_input_bytes: u64,
    #[serde(default)]
    max_output_bytes: u64,
    #[serde(default)]
    timeout_sec: u64,
}

pub fn managed_orcaslicer_dir(data_root: &Path) -> PathBuf {
    data_root.join("tools").join("orcaslicer")
}

fn is_path_within(child: &Path, parent: &Path) -> bool {
    let Ok(cc) = child.canonicalize() else {
        return false;
    };
    let Ok(pc) = parent.canonicalize() else {
        return false;
    };
    cc.starts_with(&pc)
}

fn scan_dir_for_orca(dir: &Path, depth: usize, max_depth: usize) -> Option<PathBuf> {
    if depth > max_depth || !dir.is_dir() {
        return None;
    }
    let entries = fs::read_dir(dir).ok()?;
    let mut subdirs = Vec::new();
    #[cfg_attr(windows, allow(unused_mut))]
    let mut fallback_appimage = None;

    for entry in entries.flatten() {
        let path = entry.path();
        let name = path.file_name().and_then(|n| n.to_str()).unwrap_or("");
        if path.is_file() {
            #[cfg(windows)]
            {
                let lower = name.to_ascii_lowercase();
                if matches!(
                    lower.as_str(),
                    "orca-slicer.exe" | "orca-slicer-cli.exe" | "orcaslicer.exe"
                ) {
                    return Some(path);
                }
            }
            #[cfg(not(windows))]
            {
                if name == "AppRun" && dir.file_name().and_then(|n| n.to_str()) == Some("squashfs-root")
                {
                    return Some(path);
                }
                let lower = name.to_ascii_lowercase();
                if matches!(lower.as_str(), "orca-slicer" | "orca-slicer-cli" | "orcaslicer") {
                    return Some(path);
                }
                if lower.ends_with(".appimage") && fallback_appimage.is_none() {
                    fallback_appimage = Some(path);
                }
            }
        } else if path.is_dir() {
            subdirs.push(path);
        }
    }

    for sub in subdirs {
        if let Some(found) = scan_dir_for_orca(&sub, depth + 1, max_depth) {
            return Some(found);
        }
    }
    fallback_appimage
}

/// Reads `<data_root>/tools/orcaslicer/managed-manifest.json` without spawning the binary.
fn read_managed_manifest(data_root: &Path) -> Option<(PathBuf, String)> {
    let root = managed_orcaslicer_dir(data_root);
    if !root.is_dir() {
        return None;
    }
    let manifest_path = root.join("managed-manifest.json");
    let text = fs::read_to_string(&manifest_path).ok()?;
    let m = serde_json::from_str::<ManagedManifest>(&text).ok()?;
    let p = PathBuf::from(&m.executable);
    let resolved = if p.is_absolute() { p } else { root.join(p) };
    if resolved.is_file() && is_path_within(&resolved, &root) {
        let ver = m.version.trim();
        let version = if ver.is_empty() {
            "installed".to_string()
        } else {
            ver.to_string()
        };
        return Some((resolved, version));
    }
    None
}

fn read_adjacent_manifest_version(bin: &Path) -> Option<String> {
    let parent = bin.parent()?;
    let manifest_path = parent.join("managed-manifest.json");
    let text = fs::read_to_string(&manifest_path).ok()?;
    let m = serde_json::from_str::<ManagedManifest>(&text).ok()?;
    let ver = m.version.trim();
    (!ver.is_empty()).then(|| ver.to_string())
}

/// Finds an OrcaSlicer binary installed under `<data_root>/tools/orcaslicer/`.
pub fn find_managed_binary(data_root: &Path) -> Option<PathBuf> {
    if let Some((resolved, _)) = read_managed_manifest(data_root) {
        return Some(resolved);
    }
    let root = managed_orcaslicer_dir(data_root);
    if !root.is_dir() {
        return None;
    }
    scan_dir_for_orca(&root, 0, 3)
}

fn find_in_path(name: &str) -> Option<PathBuf> {
    let candidate = PathBuf::from(name);
    if candidate.components().count() > 1 {
        return candidate.is_file().then_some(candidate);
    }
    let path_var = std::env::var_os("PATH")?;
    for dir in std::env::split_paths(&path_var) {
        let p = dir.join(name);
        if p.is_file() {
            return Some(p);
        }
    }
    None
}

fn candidate_binaries(data_root: &Path, override_bin: &str) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let trimmed = override_bin.trim();
    if !trimmed.is_empty() {
        let p = PathBuf::from(trimmed);
        if p.is_file() {
            out.push(p);
        } else if let Some(found) = find_in_path(trimmed) {
            out.push(found);
        }
        return out;
    }

    if let Some(managed) = find_managed_binary(data_root) {
        out.push(managed);
    }

    if let Ok(env_bin) = std::env::var("ORCA_SLICER_BIN") {
        let t = env_bin.trim();
        if !t.is_empty() {
            let p = PathBuf::from(t);
            if p.is_file() {
                out.push(p);
            } else if let Some(found) = find_in_path(t) {
                out.push(found);
            }
        }
    }

    #[cfg(windows)]
    {
        for name in ["orca-slicer.exe", "OrcaSlicer.exe", "orca-slicer-cli.exe"] {
            if let Some(p) = find_in_path(name) {
                out.push(p);
            }
        }
        for env_key in ["ProgramFiles", "ProgramFiles(x86)"] {
            if let Ok(base) = std::env::var(env_key) {
                for exe in ["orca-slicer.exe", "orca-slicer-cli.exe", "OrcaSlicer.exe"] {
                    let p = PathBuf::from(&base).join("OrcaSlicer").join(exe);
                    if p.is_file() {
                        out.push(p);
                    }
                }
            }
        }
        if let Ok(local_app) = std::env::var("LOCALAPPDATA") {
            for exe in ["orca-slicer.exe", "orca-slicer-cli.exe", "OrcaSlicer.exe"] {
                let p = PathBuf::from(&local_app)
                    .join("Programs")
                    .join("OrcaSlicer")
                    .join(exe);
                if p.is_file() {
                    out.push(p);
                }
            }
        }
        if let Ok(profile) = std::env::var("USERPROFILE") {
            for exe in ["orca-slicer.exe", "orca-slicer-cli.exe"] {
                let p = PathBuf::from(&profile)
                    .join("scoop")
                    .join("apps")
                    .join("orcaslicer")
                    .join("current")
                    .join(exe);
                if p.is_file() {
                    out.push(p);
                }
            }
        }
    }

    #[cfg(not(windows))]
    {
        for name in ["orca-slicer", "OrcaSlicer", "orca-slicer-cli"] {
            if let Some(p) = find_in_path(name) {
                out.push(p);
            }
        }
        for abs in [
            "/usr/bin/orca-slicer",
            "/usr/local/bin/orca-slicer",
            "/opt/orcaslicer/orca-slicer",
            "/snap/bin/orca-slicer",
        ] {
            let p = PathBuf::from(abs);
            if p.is_file() {
                out.push(p);
            }
        }
        if let Ok(home) = std::env::var("HOME") {
            let p = PathBuf::from(home)
                .join(".local")
                .join("bin")
                .join("orca-slicer");
            if p.is_file() {
                out.push(p);
            }
        }
    }

    out
}

#[cfg(not(windows))]
fn probe_version(bin: &Path) -> Option<String> {
    let mut cmd = Command::new(bin);
    cmd.arg("--version")
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());

    let mut child = cmd.spawn().ok()?;
    let start = std::time::Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) => {
                if start.elapsed() >= PROBE_TIMEOUT {
                    let _ = child.kill();
                    let _ = child.wait();
                    return Some("installed".to_string());
                }
                std::thread::sleep(Duration::from_millis(50));
            }
            Err(_) => return Some("installed".to_string()),
        }
    }
    let out = child.wait_with_output().ok()?;
    let stdout = String::from_utf8_lossy(&out.stdout);
    let stderr = String::from_utf8_lossy(&out.stderr);
    let first = stdout
        .lines()
        .chain(stderr.lines())
        .map(str::trim)
        .find(|l| !l.is_empty());
    match first {
        Some(line) if line.to_ascii_lowercase().starts_with("invalid option") => {
            Some("installed".to_string())
        }
        Some(line) => Some(line.chars().take(120).collect()),
        None => Some("installed".to_string()),
    }
}

/// Detects an installed OrcaSlicer CLI binary (explicit override > managed tool dir > host PATH/standard dirs).
/// Never spawns `orca-slicer.exe --version` on Windows because OrcaSlicer 2.x is a GUI-subsystem
/// binary that rejects `--version` and can flash a console/window.
pub fn detect_orcaslicer(data_root: &Path, override_bin: &str) -> ComputeSlicerInfo {
    if override_bin.trim().is_empty() {
        if let Some((path, version)) = read_managed_manifest(data_root) {
            return ComputeSlicerInfo {
                available: true,
                engine: "orcaslicer".to_string(),
                version,
                path: path.to_string_lossy().into_owned(),
            };
        }
    }

    for bin in candidate_binaries(data_root, override_bin) {
        if !bin.is_file() {
            continue;
        }
        if let Some(version) = read_adjacent_manifest_version(&bin) {
            return ComputeSlicerInfo {
                available: true,
                engine: "orcaslicer".to_string(),
                version,
                path: bin.to_string_lossy().into_owned(),
            };
        }
        #[cfg(windows)]
        {
            return ComputeSlicerInfo {
                available: true,
                engine: "orcaslicer".to_string(),
                version: "installed".to_string(),
                path: bin.to_string_lossy().into_owned(),
            };
        }
        #[cfg(not(windows))]
        {
            if let Some(version) = probe_version(&bin) {
                return ComputeSlicerInfo {
                    available: true,
                    engine: "orcaslicer".to_string(),
                    version,
                    path: bin.to_string_lossy().into_owned(),
                };
            }
        }
    }
    ComputeSlicerInfo {
        available: false,
        engine: "orcaslicer".to_string(),
        version: String::new(),
        path: String::new(),
    }
}

/// Selects the best official OrcaSlicer release asset URL for the given `(os, arch)`.
pub fn select_orcaslicer_asset(
    assets: &[(String, String)],
    os: &str,
    arch: &str,
) -> Option<(String, String)> {
    let os_l = os.trim().to_ascii_lowercase();
    let arch_l = arch.trim().to_ascii_lowercase();
    let is_arm64 = arch_l == "arm64" || arch_l == "aarch64";

    if os_l == "windows" && !is_arm64 {
        let mut best: Option<(i32, &(String, String))> = None;
        for asset in assets {
            let n = asset.0.to_ascii_lowercase();
            if !n.contains("windows") || !n.ends_with(".zip") {
                continue;
            }
            if n.contains("arm64") || n.contains("aarch64") {
                continue;
            }
            let mut score = 10;
            if n.contains("portable") {
                score += 20;
            }
            if n.contains("x64") || n.contains("win64") {
                score += 10;
            }
            if best.map(|(s, _)| score > s).unwrap_or(true) {
                best = Some((score, asset));
            }
        }
        return best.map(|(_, a)| a.clone());
    }

    if os_l == "linux" {
        let mut best: Option<(i32, &(String, String))> = None;
        for asset in assets {
            let n = asset.0.to_ascii_lowercase();
            if !n.contains("linux") || !n.ends_with(".appimage") {
                continue;
            }
            let asset_is_arm = n.contains("aarch64") || n.contains("arm64");
            if is_arm64 != asset_is_arm {
                continue;
            }
            let mut score = 10;
            if n.contains("ubuntu2404") || n.contains("ubuntu_24") {
                score += 30;
            } else if n.contains("ubuntu2204") || n.contains("ubuntu_22") {
                score += 20;
            }
            if best.map(|(s, _)| score > s).unwrap_or(true) {
                best = Some((score, asset));
            }
        }
        return best.map(|(_, a)| a.clone());
    }

    None
}

async fn update_install_state(
    rt: &ComputeRuntime,
    stage: &str,
    progress_pct: u8,
    version: &str,
    message: &str,
    error: &str,
) -> SlicerInstallState {
    let next = SlicerInstallState {
        stage: stage.to_string(),
        progress_pct,
        version: version.to_string(),
        message: message.to_string(),
        error: error.to_string(),
    };
    *rt.slicer_install.write().await = next.clone();
    next
}

fn extract_zip_safely(zip_path: &Path, dest_dir: &Path) -> Result<(), String> {
    let file = fs::File::open(zip_path).map_err(|e| format!("failed to open archive: {}", e))?;
    let mut archive =
        zip::ZipArchive::new(file).map_err(|e| format!("invalid zip archive: {}", e))?;
    fs::create_dir_all(dest_dir).map_err(|e| format!("failed to create extract dir: {}", e))?;

    let mut total_unpacked: u64 = 0;
    for i in 0..archive.len() {
        let mut entry = archive
            .by_index(i)
            .map_err(|e| format!("zip entry error: {}", e))?;
        let Some(rel_path) = entry.enclosed_name() else {
            return Err("zip archive contains unsafe path".to_string());
        };
        if entry.is_symlink() {
            continue;
        }
        let out_path = dest_dir.join(rel_path);
        if entry.is_dir() {
            fs::create_dir_all(&out_path)
                .map_err(|e| format!("failed to create dir {}: {}", out_path.display(), e))?;
            continue;
        }
        if let Some(parent) = out_path.parent() {
            fs::create_dir_all(parent)
                .map_err(|e| format!("failed to create parent {}: {}", parent.display(), e))?;
        }
        let mut out_file = fs::File::create(&out_path)
            .map_err(|e| format!("failed to create file {}: {}", out_path.display(), e))?;
        let mut buf = [0u8; 64 * 1024];
        loop {
            let n = std::io::Read::read(&mut entry, &mut buf)
                .map_err(|e| format!("zip read error: {}", e))?;
            if n == 0 {
                break;
            }
            total_unpacked = total_unpacked.saturating_add(n as u64);
            if total_unpacked > MAX_INSTALL_UNPACKED_BYTES {
                return Err("zip archive exceeds maximum unpacked size (1 GiB)".to_string());
            }
            out_file
                .write_all(&buf[..n])
                .map_err(|e| format!("zip write error: {}", e))?;
        }
    }
    Ok(())
}

fn swap_directory(staging: &Path, target: &Path) -> Result<(), String> {
    if let Some(parent) = target.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create tools directory: {}", e))?;
    }
    let backup = target.with_extension(format!("old-{}", uuid::Uuid::new_v4()));
    let had_old = target.exists();
    if had_old {
        fs::rename(target, &backup)
            .map_err(|e| format!("failed to move existing OrcaSlicer install: {}", e))?;
    }
    if let Err(e) = fs::rename(staging, target) {
        if had_old {
            let _ = fs::rename(&backup, target);
        }
        return Err(format!("failed to activate new OrcaSlicer install: {}", e));
    }
    if had_old {
        let _ = fs::remove_dir_all(&backup);
    }
    Ok(())
}

async fn run_managed_install(rt: Arc<ComputeRuntime>, data_root: PathBuf, override_bin: String) {
    let result: Result<(String, String), String> = async {
        update_install_state(
            &rt,
            "checking",
            5,
            "",
            "Fetching latest OrcaSlicer release",
            "",
        )
        .await;

        let client = reqwest::Client::builder()
            .timeout(Duration::from_secs(600))
            .user_agent("InfoFlow-Compute-Agent")
            .build()
            .map_err(|e| format!("failed to build HTTP client: {}", e))?;

        let rel_resp = client
            .get(ORCA_LATEST_RELEASE_API)
            .timeout(Duration::from_secs(30))
            .send()
            .await
            .map_err(|e| format!("failed to query OrcaSlicer releases: {}", e))?;
        if !rel_resp.status().is_success() {
            return Err(format!(
                "OrcaSlicer release API returned HTTP {}",
                rel_resp.status()
            ));
        }
        let rel_json: Value = rel_resp
            .json()
            .await
            .map_err(|e| format!("invalid OrcaSlicer release JSON: {}", e))?;
        let tag = rel_json
            .get("tag_name")
            .and_then(Value::as_str)
            .unwrap_or("latest")
            .to_string();
        let assets: Vec<(String, String)> = rel_json
            .get("assets")
            .and_then(Value::as_array)
            .map(|arr| {
                arr.iter()
                    .filter_map(|a| {
                        let name = a.get("name")?.as_str()?.to_string();
                        let url = a.get("browser_download_url")?.as_str()?.to_string();
                        Some((name, url))
                    })
                    .collect()
            })
            .unwrap_or_default();

        let os = crate::telemetry::normalized_os();
        let arch = crate::telemetry::normalized_arch();
        let Some((asset_name, download_url)) = select_orcaslicer_asset(&assets, os, arch) else {
            return Err(format!(
                "no official OrcaSlicer release asset found for {}/{}",
                os, arch
            ));
        };
        if !download_url.starts_with("https://") {
            return Err("refusing non-HTTPS OrcaSlicer download URL".to_string());
        }

        info!(tag = %tag, asset = %asset_name, "downloading managed OrcaSlicer");
        update_install_state(
            &rt,
            "downloading",
            10,
            &tag,
            &format!("Downloading {}", asset_name),
            "",
        )
        .await;

        let tools_dir = data_root.join("tools");
        fs::create_dir_all(&tools_dir)
            .map_err(|e| format!("failed to create tools dir: {}", e))?;
        let tmp_archive = tools_dir.join(format!(".tmp-orcaslicer-{}", uuid::Uuid::new_v4()));
        let staging_dir = tools_dir.join(format!(".staging-orcaslicer-{}", uuid::Uuid::new_v4()));
        let _staging_guard = TempDirGuard(staging_dir.clone());

        let resp = client
            .get(&download_url)
            .send()
            .await
            .map_err(|e| format!("failed to download OrcaSlicer: {}", e))?;
        if !resp.status().is_success() {
            let _ = fs::remove_file(&tmp_archive);
            return Err(format!(
                "OrcaSlicer download returned HTTP {}",
                resp.status()
            ));
        }

        let total_size = resp.content_length().unwrap_or(0);
        if total_size > MAX_INSTALL_DOWNLOAD_BYTES {
            return Err("OrcaSlicer asset exceeds 512 MiB limit".to_string());
        }

        let mut file = fs::File::create(&tmp_archive)
            .map_err(|e| format!("failed to create temp archive: {}", e))?;
        let mut downloaded: u64 = 0;
        let mut last_pct: u8 = 10;
        let mut stream = resp.bytes_stream();
        while let Some(chunk_res) = stream.next().await {
            let chunk = match chunk_res {
                Ok(c) => c,
                Err(e) => {
                    let _ = fs::remove_file(&tmp_archive);
                    return Err(format!("download stream error: {}", e));
                }
            };
            downloaded = downloaded.saturating_add(chunk.len() as u64);
            if downloaded > MAX_INSTALL_DOWNLOAD_BYTES {
                let _ = fs::remove_file(&tmp_archive);
                return Err("OrcaSlicer download exceeded 512 MiB limit".to_string());
            }
            if let Err(e) = file.write_all(&chunk) {
                let _ = fs::remove_file(&tmp_archive);
                return Err(format!("failed to write downloaded archive: {}", e));
            }
            if total_size > 0 {
                let pct = 10u8.saturating_add(((downloaded * 70) / total_size).min(70) as u8);
                if pct >= last_pct + 5 {
                    last_pct = pct;
                    update_install_state(
                        &rt,
                        "downloading",
                        pct,
                        &tag,
                        &format!("Downloading {}", asset_name),
                        "",
                    )
                    .await;
                }
            }
        }
        drop(file);

        update_install_state(
            &rt,
            "extracting",
            85,
            &tag,
            "Extracting OrcaSlicer",
            "",
        )
        .await;

        fs::create_dir_all(&staging_dir)
            .map_err(|e| format!("failed to create staging dir: {}", e))?;

        let executable_rel: PathBuf;
        if asset_name.to_ascii_lowercase().ends_with(".zip") {
            let arch_copy = tmp_archive.clone();
            let stage_copy = staging_dir.clone();
            let extract_res =
                tokio::task::spawn_blocking(move || extract_zip_safely(&arch_copy, &stage_copy))
                    .await
                    .map_err(|e| e.to_string())?;
            let _ = fs::remove_file(&tmp_archive);
            extract_res?;

            let Some(found) = scan_dir_for_orca(&staging_dir, 0, 3) else {
                return Err("extracted zip does not contain OrcaSlicer executable".to_string());
            };
            executable_rel = found
                .strip_prefix(&staging_dir)
                .map(Path::to_path_buf)
                .unwrap_or(found);
        } else {
            // Linux AppImage: place inside staging_dir and attempt --appimage-extract for headless hosts.
            let dest_appimage = staging_dir.join(&asset_name);
            if let Err(e) = fs::rename(&tmp_archive, &dest_appimage) {
                let _ = fs::copy(&tmp_archive, &dest_appimage);
                let _ = fs::remove_file(&tmp_archive);
                if !dest_appimage.is_file() {
                    return Err(format!("failed to place AppImage: {}", e));
                }
            }
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                let _ = fs::set_permissions(&dest_appimage, fs::Permissions::from_mode(0o755));
            }
            let extract_ok = tokio::time::timeout(
                Duration::from_secs(120),
                tokio::process::Command::new(&dest_appimage)
                    .arg("--appimage-extract")
                    .current_dir(&staging_dir)
                    .stdin(std::process::Stdio::null())
                    .stdout(std::process::Stdio::null())
                    .stderr(std::process::Stdio::null())
                    .status(),
            )
            .await
            .ok()
            .and_then(Result::ok)
            .map(|s| s.success())
            .unwrap_or(false);

            let apprun = staging_dir.join("squashfs-root").join("AppRun");
            if extract_ok && apprun.is_file() {
                let _ = fs::remove_file(&dest_appimage);
                executable_rel = PathBuf::from("squashfs-root").join("AppRun");
            } else {
                executable_rel = PathBuf::from(&asset_name);
            }
        }

        let manifest = ManagedManifest {
            version: tag.clone(),
            executable: executable_rel.to_string_lossy().into_owned(),
            installed_at: chrono::Utc::now().to_rfc3339(),
        };
        let manifest_bytes =
            serde_json::to_vec_pretty(&manifest).map_err(|e| e.to_string())?;
        fs::write(staging_dir.join("managed-manifest.json"), manifest_bytes)
            .map_err(|e| format!("failed to write managed manifest: {}", e))?;

        let target_dir = managed_orcaslicer_dir(&data_root);
        swap_directory(&staging_dir, &target_dir)?;

        let dr = data_root.clone();
        let ob = override_bin.clone();
        let detected =
            tokio::task::spawn_blocking(move || detect_orcaslicer(&dr, &ob))
                .await
                .unwrap_or_default();
        let final_ver = if detected.version.is_empty() || detected.version == "detected" {
            tag
        } else {
            detected.version
        };
        Ok((final_ver, detected.path))
    }
    .await;

    match result {
        Ok((version, path)) => {
            info!(version = %version, path = %path, "managed OrcaSlicer ready");
            update_install_state(
                &rt,
                "ready",
                100,
                &version,
                "OrcaSlicer installed and ready",
                "",
            )
            .await;
            rt.push_capabilities().await;
        }
        Err(err) => {
            warn!(error = %err, "managed OrcaSlicer install failed");
            update_install_state(&rt, "failed", 0, "", "", &err).await;
        }
    }
}

/// Starts a single-flight background download/installation of managed OrcaSlicer.
pub async fn trigger_managed_install(
    rt: Arc<ComputeRuntime>,
    force: bool,
) -> Result<SlicerInstallState, String> {
    let cfg = rt.cfg.read().await.clone();
    if !cfg.allow_slicer {
        return Err("OrcaSlicer engine is disabled on this compute node".to_string());
    }

    {
        let g = rt.slicer_install.read().await;
        if matches!(g.stage.as_str(), "checking" | "downloading" | "extracting") {
            return Ok(g.clone());
        }
    }

    let data_root = cfg.data_root_path();
    let override_bin = cfg.orca_slicer_bin.clone();
    if !force {
        let dr = data_root.clone();
        let ob = override_bin.clone();
        let existing = tokio::task::spawn_blocking(move || detect_orcaslicer(&dr, &ob))
            .await
            .unwrap_or_default();
        if existing.available {
            return Ok(update_install_state(
                &rt,
                "ready",
                100,
                &existing.version,
                "OrcaSlicer already available",
                "",
            )
            .await);
        }
    }

    let state = update_install_state(
        &rt,
        "checking",
        5,
        "",
        "Preparing OrcaSlicer installation",
        "",
    )
    .await;

    let rt_bg = rt.clone();
    tokio::spawn(async move {
        run_managed_install(rt_bg, data_root, override_bin).await;
    });

    Ok(state)
}

/// Sanitizes an uploaded 3D mesh filename for safe temp-directory storage.
pub fn sanitize_mesh_filename(raw: &str) -> String {
    let normalized = raw.replace('\\', "/");
    let base = normalized.rsplit('/').next().unwrap_or("model.stl");
    let cleaned: String = base
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || c == '.' || c == '_' || c == '-' {
                c
            } else {
                '_'
            }
        })
        .collect();
    let trimmed = cleaned.trim_matches(|c| c == '.' || c == '_');
    let name = if trimmed.is_empty() {
        "model.stl".to_string()
    } else {
        trimmed.to_string()
    };
    let lower = name.to_ascii_lowercase();
    if lower.ends_with(".stl")
        || lower.ends_with(".obj")
        || lower.ends_with(".3mf")
        || lower.ends_with(".step")
        || lower.ends_with(".stp")
    {
        name
    } else {
        format!("{}.stl", name)
    }
}

/// Quotes a single argument following Windows `CommandLineToArgvW` rules.
#[cfg(any(windows, test))]
pub fn quote_win32_arg(arg: &str) -> String {
    if !arg.is_empty()
        && !arg
            .chars()
            .any(|c| matches!(c, ' ' | '\t' | '\n' | '\x0b' | '"'))
    {
        return arg.to_string();
    }
    let mut out = String::with_capacity(arg.len() + 2);
    out.push('"');
    let mut backslashes = 0usize;
    for ch in arg.chars() {
        if ch == '\\' {
            backslashes += 1;
        } else if ch == '"' {
            for _ in 0..(backslashes * 2 + 1) {
                out.push('\\');
            }
            out.push('"');
            backslashes = 0;
        } else {
            for _ in 0..backslashes {
                out.push('\\');
            }
            backslashes = 0;
            out.push(ch);
        }
    }
    for _ in 0..(backslashes * 2) {
        out.push('\\');
    }
    out.push('"');
    out
}

fn format_num(v: f64) -> String {
    if (v - v.round()).abs() < 1e-9 {
        format!("{}", v.round() as i64)
    } else {
        let s = format!("{:.4}", v);
        s.trim_end_matches('0').trim_end_matches('.').to_string()
    }
}

/// Translates InfoFlow `{var}` G-code template placeholders into literal values
/// or OrcaSlicer `[var]` placeholders while preserving native OrcaSlicer `[...]`
/// and `{if ...}` syntax untouched.
fn translate_gcode_for_orca(
    template: &str,
    nt: &str,
    ntf: &str,
    bt: &str,
    btf: &str,
    ct: &str,
    bw: &str,
    bd: &str,
    bh: &str,
    fil_type: &str,
) -> String {
    let mut out = template.to_string();
    for (needle, replacement) in [
        ("{first_layer_bed_temp}", btf),
        ("{bed_temp}", bt),
        ("{first_layer_nozzle_temp}", ntf),
        ("{nozzle_temp}", nt),
        ("{chamber_temp}", ct),
        ("{bed_width}", bw),
        ("{bed_depth}", bd),
        ("{bed_height}", bh),
        ("{filament_type}", fil_type),
        ("{layer_count}", "[total_layer_count]"),
        ("{layer_num}", "[layer_num]"),
        ("{previous_extruder}", "[previous_extruder]"),
        ("{next_extruder}", "[next_extruder]"),
    ] {
        if out.contains(needle) {
            out = out.replace(needle, replacement);
        }
    }
    out
}

/// Generates minimal valid OrcaSlicer `machine.json`, `process.json`, and `filament.json`
/// profile files so headless CLI slicing always has `G92 E0` in `layer_change_gcode` and
/// honors workbench parameters.
pub fn write_orca_profile_files(
    tmp_dir: &Path,
    settings: &Value,
) -> Result<(PathBuf, PathBuf, PathBuf), String> {
    let printer = settings.get("printer");
    let bed_w = printer
        .and_then(|p| p.get("bedWidth"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (50.0..=1000.0).contains(v))
        .unwrap_or(256.0);
    let bed_d = printer
        .and_then(|p| p.get("bedDepth"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (50.0..=1000.0).contains(v))
        .unwrap_or(256.0);
    let bed_h = printer
        .and_then(|p| p.get("bedHeight"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (50.0..=1000.0).contains(v))
        .unwrap_or(256.0);
    let nozzle_d = printer
        .and_then(|p| p.get("nozzleDiameter"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.1..=2.0).contains(v))
        .unwrap_or(0.4);

    let fil0 = settings
        .get("filaments")
        .and_then(Value::as_array)
        .and_then(|arr| arr.first());
    let fil_type = fil0
        .and_then(|f| f.get("material"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| {
            !s.is_empty()
                && s.len() <= 32
                && !s.contains(['\r', '\n', '{', '}', '[', ']'])
        })
        .unwrap_or("PLA");
    let nozzle_temp = fil0
        .and_then(|f| f.get("nozzleTemp"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (150.0..=400.0).contains(v))
        .unwrap_or(220.0);
    let nozzle_temp_first = fil0
        .and_then(|f| f.get("nozzleTempFirstLayer"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (150.0..=400.0).contains(v))
        .unwrap_or(nozzle_temp);
    let bed_temp = fil0
        .and_then(|f| f.get("bedTemp"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=150.0).contains(v))
        .unwrap_or(60.0);
    let bed_temp_first = fil0
        .and_then(|f| f.get("bedTempFirstLayer"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=150.0).contains(v))
        .unwrap_or(bed_temp);
    let chamber_temp = fil0
        .and_then(|f| f.get("chamberTemp"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=150.0).contains(v))
        .unwrap_or(0.0);
    let fil_density = fil0
        .and_then(|f| f.get("densityGcm3"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.1..=20.0).contains(v))
        .unwrap_or(1.24);
    let fil_diameter = fil0
        .and_then(|f| f.get("diameterMm"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.5..=5.0).contains(v))
        .unwrap_or(1.75);
    let fil_cost = fil0
        .and_then(|f| f.get("costPerKg"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=10000.0).contains(v))
        .unwrap_or(20.0);
    let fil_flow_ratio = fil0
        .and_then(|f| f.get("flowRatio"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.5..=2.0).contains(v))
        .unwrap_or(0.98);

    let bw = format_num(bed_w);
    let bd = format_num(bed_d);
    let bh = format_num(bed_h);
    let nt = format_num(nozzle_temp);
    let ntf = format_num(nozzle_temp_first);
    let bt = format_num(bed_temp);
    let btf = format_num(bed_temp_first);
    let ct = format_num(chamber_temp);

    let layer_change_gcode_raw = printer
        .and_then(|p| p.get("layerChangeGcode"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 4096 && s.to_ascii_uppercase().contains("G92 E0"))
        .unwrap_or("G92 E0");
    let machine_start_gcode_raw = printer
        .and_then(|p| p.get("startGcode"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 16384)
        .unwrap_or("G28\nG92 E0");
    let machine_end_gcode_raw = printer
        .and_then(|p| p.get("endGcode"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 16384)
        .unwrap_or("M104 S0\nM140 S0");

    let layer_change_gcode =
        translate_gcode_for_orca(layer_change_gcode_raw, &nt, &ntf, &bt, &btf, &ct, &bw, &bd, &bh, fil_type);
    let machine_start_gcode =
        translate_gcode_for_orca(machine_start_gcode_raw, &nt, &ntf, &bt, &btf, &ct, &bw, &bd, &bh, fil_type);
    let machine_end_gcode =
        translate_gcode_for_orca(machine_end_gcode_raw, &nt, &ntf, &bt, &btf, &ct, &bw, &bd, &bh, fil_type);

    let machine_profile = json!({
        "type": "machine",
        "name": "InfoFlow Machine",
        "from": "User",
        "printable_area": ["0x0", format!("{}x0", bw), format!("{}x{}", bw, bd), format!("0x{}", bd)],
        "printable_height": bh,
        "nozzle_diameter": [format_num(nozzle_d)],
        "gcode_flavor": "marlin2",
        "use_relative_e_distances": "1",
        "layer_change_gcode": layer_change_gcode,
        "machine_start_gcode": machine_start_gcode,
        "machine_end_gcode": machine_end_gcode,
    });

    let proc_cfg = settings.get("process");
    let layer_height = proc_cfg
        .and_then(|p| p.get("quality"))
        .and_then(|q| q.get("layerHeight"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.04..=1.2).contains(v))
        .unwrap_or(0.2);
    let first_layer_height = proc_cfg
        .and_then(|p| p.get("quality"))
        .and_then(|q| q.get("firstLayerHeight"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.04..=1.2).contains(v))
        .unwrap_or(layer_height);
    let infill_pct = proc_cfg
        .and_then(|p| p.get("strength"))
        .and_then(|s| s.get("infillDensityPct"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=100.0).contains(v))
        .unwrap_or(15.0);
    let wall_loops = proc_cfg
        .and_then(|p| p.get("strength"))
        .and_then(|s| s.get("wallLoops"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (1.0..=20.0).contains(v))
        .map(|v| v.round() as u32)
        .unwrap_or(2);
    let top_shell_layers = proc_cfg
        .and_then(|p| p.get("strength"))
        .and_then(|s| s.get("topShellLayers"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=30.0).contains(v))
        .map(|v| v.round() as u32);
    let bottom_shell_layers = proc_cfg
        .and_then(|p| p.get("strength"))
        .and_then(|s| s.get("bottomShellLayers"))
        .and_then(Value::as_f64)
        .filter(|v| v.is_finite() && (0.0..=30.0).contains(v))
        .map(|v| v.round() as u32);
    let support_enabled = proc_cfg
        .and_then(|p| p.get("support"))
        .and_then(|s| s.get("enabled"))
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let support_type_raw = proc_cfg
        .and_then(|p| p.get("support"))
        .and_then(|s| s.get("type"))
        .and_then(Value::as_str)
        .unwrap_or("normal");
    let support_type = if support_type_raw.eq_ignore_ascii_case("tree") {
        "tree(auto)"
    } else {
        "normal(auto)"
    };

    let mut process_map = serde_json::Map::new();
    process_map.insert("type".into(), json!("process"));
    process_map.insert("name".into(), json!("InfoFlow Process"));
    process_map.insert("from".into(), json!("User"));
    process_map.insert("layer_height".into(), json!(format_num(layer_height)));
    process_map.insert(
        "initial_layer_print_height".into(),
        json!(format_num(first_layer_height)),
    );
    process_map.insert(
        "sparse_infill_density".into(),
        json!(format!("{}%", format_num(infill_pct))),
    );
    process_map.insert("wall_loops".into(), json!(wall_loops.to_string()));
    if let Some(top) = top_shell_layers {
        process_map.insert("top_shell_layers".into(), json!(top.to_string()));
    }
    if let Some(bot) = bottom_shell_layers {
        process_map.insert("bottom_shell_layers".into(), json!(bot.to_string()));
    }
    process_map.insert(
        "enable_support".into(),
        json!(if support_enabled { "1" } else { "0" }),
    );
    process_map.insert("support_type".into(), json!(support_type));
    let process_profile = Value::Object(process_map);

    let filament_profile = json!({
        "type": "filament",
        "name": "InfoFlow Filament",
        "from": "User",
        "filament_type": [fil_type],
        "filament_density": [format_num(fil_density)],
        "filament_diameter": [format_num(fil_diameter)],
        "filament_cost": [format_num(fil_cost)],
        "filament_flow_ratio": [format_num(fil_flow_ratio)],
        "nozzle_temperature": [nt],
        "nozzle_temperature_initial_layer": [ntf],
        "hot_plate_temp": [bt],
        "hot_plate_temp_initial_layer": [btf],
        "textured_plate_temp": [bt],
        "textured_plate_temp_initial_layer": [btf],
        "cool_plate_temp": [bt],
        "cool_plate_temp_initial_layer": [btf],
        "eng_plate_temp": [bt],
        "eng_plate_temp_initial_layer": [btf],
    });

    let machine_path = tmp_dir.join("machine.json");
    let process_path = tmp_dir.join("process.json");
    let filament_path = tmp_dir.join("filament.json");

    fs::write(
        &machine_path,
        serde_json::to_vec_pretty(&machine_profile).map_err(|e| e.to_string())?,
    )
    .map_err(|e| format!("failed to write machine profile: {}", e))?;
    fs::write(
        &process_path,
        serde_json::to_vec_pretty(&process_profile).map_err(|e| e.to_string())?,
    )
    .map_err(|e| format!("failed to write process profile: {}", e))?;
    fs::write(
        &filament_path,
        serde_json::to_vec_pretty(&filament_profile).map_err(|e| e.to_string())?,
    )
    .map_err(|e| format!("failed to write filament profile: {}", e))?;

    Ok((machine_path, process_path, filament_path))
}

const MAX_ORCA_LOG_BYTES: usize = 256 * 1024;

#[cfg(windows)]
fn run_hidden_windows_process(
    bin: &Path,
    args: &[String],
    timeout: Duration,
) -> Result<(Option<i32>, Vec<u8>, Vec<u8>), String> {
    use std::ffi::OsStr;
    use std::os::windows::ffi::OsStrExt;
    use windows_sys::Win32::Foundation::{
        CloseHandle, SetHandleInformation, GENERIC_READ, HANDLE, HANDLE_FLAG_INHERIT,
        INVALID_HANDLE_VALUE, WAIT_OBJECT_0, WAIT_TIMEOUT,
    };
    use windows_sys::Win32::Security::SECURITY_ATTRIBUTES;
    use windows_sys::Win32::Storage::FileSystem::{
        CreateFileW, FILE_SHARE_READ, FILE_SHARE_WRITE, OPEN_EXISTING,
    };
    use windows_sys::Win32::System::JobObjects::{
        AssignProcessToJobObject, CreateJobObjectW, JobObjectExtendedLimitInformation,
        SetInformationJobObject, TerminateJobObject, JOBOBJECT_EXTENDED_LIMIT_INFORMATION,
        JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
    };
    use windows_sys::Win32::System::Pipes::CreatePipe;
    use windows_sys::Win32::System::Threading::{
        CreateProcessW, GetExitCodeProcess, TerminateProcess, WaitForSingleObject,
        CREATE_NEW_PROCESS_GROUP, CREATE_NO_WINDOW, PROCESS_INFORMATION, STARTF_USESHOWWINDOW,
        STARTF_USESTDHANDLES, STARTUPINFOW,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::SW_HIDE;

    struct WinHandle(HANDLE);
    impl Drop for WinHandle {
        fn drop(&mut self) {
            if self.0 != 0 && self.0 != INVALID_HANDLE_VALUE {
                unsafe {
                    CloseHandle(self.0);
                }
                self.0 = 0;
            }
        }
    }

    fn drain_pipe_tail(pipe_usize: usize) -> Vec<u8> {
        use std::io::Read;
        use std::os::windows::io::FromRawHandle;
        if pipe_usize == 0 || pipe_usize == INVALID_HANDLE_VALUE as usize {
            return Vec::new();
        }
        let mut file = unsafe { fs::File::from_raw_handle(pipe_usize as *mut std::ffi::c_void) };
        let mut buf = Vec::new();
        let mut chunk = [0u8; 8192];
        loop {
            match file.read(&mut chunk) {
                Ok(0) | Err(_) => break,
                Ok(n) => {
                    buf.extend_from_slice(&chunk[..n]);
                    if buf.len() > MAX_ORCA_LOG_BYTES * 2 {
                        let keep_from = buf.len() - MAX_ORCA_LOG_BYTES;
                        buf.drain(..keep_from);
                    }
                }
            }
        }
        if buf.len() > MAX_ORCA_LOG_BYTES {
            let keep_from = buf.len() - MAX_ORCA_LOG_BYTES;
            buf.drain(..keep_from);
        }
        buf
    }

    let bin_str = bin.to_string_lossy();
    let mut cmd_parts = Vec::with_capacity(args.len() + 1);
    cmd_parts.push(quote_win32_arg(&bin_str));
    for a in args {
        cmd_parts.push(quote_win32_arg(a));
    }
    let mut cmd_wide: Vec<u16> = OsStr::new(&cmd_parts.join(" "))
        .encode_wide()
        .chain(std::iter::once(0))
        .collect();
    let app_wide: Vec<u16> = bin
        .as_os_str()
        .encode_wide()
        .chain(std::iter::once(0))
        .collect();

    unsafe {
        let sa = SECURITY_ATTRIBUTES {
            nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: std::ptr::null_mut(),
            bInheritHandle: 1,
        };

        let mut stdout_read: HANDLE = 0;
        let mut stdout_write: HANDLE = 0;
        if CreatePipe(&mut stdout_read, &mut stdout_write, &sa, 0) == 0 {
            return Err("failed to create stdout pipe".to_string());
        }
        let stdout_read_g = WinHandle(stdout_read);
        let stdout_write_g = WinHandle(stdout_write);
        SetHandleInformation(stdout_read_g.0, HANDLE_FLAG_INHERIT, 0);

        let mut stderr_read: HANDLE = 0;
        let mut stderr_write: HANDLE = 0;
        if CreatePipe(&mut stderr_read, &mut stderr_write, &sa, 0) == 0 {
            return Err("failed to create stderr pipe".to_string());
        }
        let stderr_read_g = WinHandle(stderr_read);
        let stderr_write_g = WinHandle(stderr_write);
        SetHandleInformation(stderr_read_g.0, HANDLE_FLAG_INHERIT, 0);

        let nul_wide: Vec<u16> = OsStr::new("NUL")
            .encode_wide()
            .chain(std::iter::once(0))
            .collect();
        let stdin_nul = CreateFileW(
            nul_wide.as_ptr(),
            GENERIC_READ,
            FILE_SHARE_READ | FILE_SHARE_WRITE,
            &sa,
            OPEN_EXISTING,
            0,
            0,
        );
        let stdin_g = WinHandle(stdin_nul);

        let mut si: STARTUPINFOW = std::mem::zeroed();
        si.cb = std::mem::size_of::<STARTUPINFOW>() as u32;
        si.dwFlags = STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW;
        si.wShowWindow = SW_HIDE as u16;
        si.hStdInput = if stdin_g.0 == INVALID_HANDLE_VALUE {
            0
        } else {
            stdin_g.0
        };
        si.hStdOutput = stdout_write_g.0;
        si.hStdError = stderr_write_g.0;

        let mut pi: PROCESS_INFORMATION = std::mem::zeroed();
        let ok = CreateProcessW(
            app_wide.as_ptr(),
            cmd_wide.as_mut_ptr(),
            std::ptr::null(),
            std::ptr::null(),
            1,
            CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP,
            std::ptr::null(),
            std::ptr::null(),
            &si,
            &mut pi,
        );
        if ok == 0 {
            return Err(format!(
                "failed to spawn OrcaSlicer: {}",
                std::io::Error::last_os_error()
            ));
        }

        // Close child-side handles immediately so parent reads observe EOF on exit.
        drop(stdout_write_g);
        drop(stderr_write_g);
        drop(stdin_g);

        let proc_g = WinHandle(pi.hProcess);
        let _thread_g = WinHandle(pi.hThread);

        let job = CreateJobObjectW(std::ptr::null(), std::ptr::null());
        let job_g = WinHandle(job);
        if job_g.0 != 0 {
            let mut info: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = std::mem::zeroed();
            info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
            SetInformationJobObject(
                job_g.0,
                JobObjectExtendedLimitInformation,
                &info as *const _ as *const _,
                std::mem::size_of::<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>() as u32,
            );
            let _ = AssignProcessToJobObject(job_g.0, proc_g.0);
        }

        let out_raw = stdout_read_g.0 as usize;
        let err_raw = stderr_read_g.0 as usize;
        std::mem::forget(stdout_read_g);
        std::mem::forget(stderr_read_g);

        let out_thread = std::thread::spawn(move || drain_pipe_tail(out_raw));
        let err_thread = std::thread::spawn(move || drain_pipe_tail(err_raw));

        let start = std::time::Instant::now();
        let timed_out = loop {
            let remaining = timeout.saturating_sub(start.elapsed());
            if remaining.is_zero() {
                break true;
            }
            let wait_ms = remaining.as_millis().min(200) as u32;
            match WaitForSingleObject(proc_g.0, wait_ms) {
                WAIT_OBJECT_0 => break false,
                WAIT_TIMEOUT => continue,
                _ => break false,
            }
        };

        if timed_out {
            if job_g.0 != 0 {
                TerminateJobObject(job_g.0, 1);
            }
            TerminateProcess(proc_g.0, 1);
            let _ = WaitForSingleObject(proc_g.0, 3000);
            let _ = out_thread.join();
            let _ = err_thread.join();
            return Err(format!(
                "OrcaSlicer timed out after {}s",
                timeout.as_secs()
            ));
        }

        let mut exit_code: u32 = 1;
        let code = if GetExitCodeProcess(proc_g.0, &mut exit_code) != 0 {
            Some(exit_code as i32)
        } else {
            None
        };
        drop(job_g);
        drop(proc_g);

        let stdout_bytes = out_thread.join().unwrap_or_default();
        let stderr_bytes = err_thread.join().unwrap_or_default();
        Ok((code, stdout_bytes, stderr_bytes))
    }
}

async fn run_orca_command_with_timeout(
    bin: &Path,
    args: &[String],
    timeout: Duration,
) -> Result<(Option<i32>, Vec<u8>, Vec<u8>), String> {
    #[cfg(windows)]
    {
        let bin_owned = bin.to_path_buf();
        let args_owned = args.to_vec();
        return tokio::task::spawn_blocking(move || {
            run_hidden_windows_process(&bin_owned, &args_owned, timeout)
        })
        .await
        .map_err(|e| format!("failed to join OrcaSlicer task: {}", e))?;
    }
    #[cfg(not(windows))]
    {
        let mut cmd = tokio::process::Command::new(bin);
        for arg in args {
            cmd.arg(arg);
        }
        cmd.stdin(std::process::Stdio::null())
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::piped())
            .kill_on_drop(true);
        let out = match tokio::time::timeout(timeout, cmd.output()).await {
            Ok(Ok(o)) => o,
            Ok(Err(e)) => return Err(format!("failed to spawn OrcaSlicer: {}", e)),
            Err(_) => {
                return Err(format!(
                    "OrcaSlicer timed out after {}s",
                    timeout.as_secs()
                ))
            }
        };
        Ok((out.status.code(), out.stdout, out.stderr))
    }
}

/// Converts JSON slicer process settings into safe, clamped OrcaSlicer CLI arguments.
pub fn build_cli_override_args(settings: &Value) -> Vec<String> {
    let mut args = Vec::new();
    let Some(proc) = settings.get("process") else {
        return args;
    };
    if let Some(lh) = proc
        .get("quality")
        .and_then(|q| q.get("layerHeight"))
        .and_then(Value::as_f64)
    {
        if lh.is_finite() && (0.04..=1.2).contains(&lh) {
            args.push(format!("--layer-height={}", lh));
        }
    }
    if let Some(density) = proc
        .get("strength")
        .and_then(|s| s.get("infillDensityPct"))
        .and_then(Value::as_f64)
    {
        if density.is_finite() && (0.0..=100.0).contains(&density) {
            args.push(format!("--sparse-infill-density={}%", density));
        }
    }
    if let Some(walls) = proc
        .get("strength")
        .and_then(|s| s.get("wallLoops"))
        .and_then(Value::as_f64)
    {
        if walls.is_finite() && (1.0..=20.0).contains(&walls) {
            args.push(format!("--wall-loops={}", walls.round() as u32));
        }
    }
    if let Some(sup) = proc
        .get("support")
        .and_then(|s| s.get("enabled"))
        .and_then(Value::as_bool)
    {
        args.push(format!("--enable-support={}", if sup { 1 } else { 0 }));
    }
    args
}

fn find_slice_output(output_dir: &Path, preferred: &Path) -> Option<PathBuf> {
    if preferred.is_file() {
        return Some(preferred.to_path_buf());
    }
    let entries = fs::read_dir(output_dir).ok()?;
    let mut fallback_3mf = None;
    let mut fallback_gcode = None;
    for entry in entries.flatten() {
        let p = entry.path();
        if !p.is_file() {
            continue;
        }
        let name = p
            .file_name()
            .and_then(|n| n.to_str())
            .unwrap_or("")
            .to_ascii_lowercase();
        if name.ends_with(".gcode.3mf") {
            return Some(p);
        }
        if name.ends_with(".3mf") && fallback_3mf.is_none() {
            fallback_3mf = Some(p);
        } else if name.ends_with(".gcode") && fallback_gcode.is_none() {
            fallback_gcode = Some(p);
        }
    }
    fallback_3mf.or(fallback_gcode)
}

async fn upload_slice_output_streaming(
    url: &str,
    node_id: &str,
    node_token: &str,
    file_path: &Path,
    size_bytes: u64,
    filename: &str,
) -> Result<(), String> {
    let file = tokio::fs::File::open(file_path)
        .await
        .map_err(|e| format!("failed to open slice output: {}", e))?;
    let stream = futures_util::stream::try_unfold(file, |mut f| async move {
        let mut buf = vec![0u8; 64 * 1024];
        match f.read(&mut buf).await {
            Ok(0) => Ok::<_, std::io::Error>(None),
            Ok(n) => {
                buf.truncate(n);
                Ok(Some((buf, f)))
            }
            Err(e) => Err(e),
        }
    });

    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(300))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| format!("failed to build HTTP client: {}", e))?;

    let mut req = client
        .put(url)
        .header("X-Node-ID", node_id)
        .header("X-Slice-Filename", filename)
        .header("Content-Type", "application/octet-stream")
        .header("Content-Length", size_bytes.to_string())
        .body(Body::wrap_stream(stream));
    if !node_token.is_empty() {
        req = req.header("Authorization", format!("Bearer {}", node_token));
    }

    let resp = req
        .send()
        .await
        .map_err(|e| format!("failed to upload slice output: {}", e))?;
    if !resp.status().is_success() {
        let status = resp.status();
        let body = resp.text().await.unwrap_or_default();
        return Err(format!(
            "slice output upload failed (HTTP {}): {}",
            status,
            body.chars().take(200).collect::<String>()
        ));
    }
    Ok(())
}

/// Executes an OrcaSlicer RPC using zero-memory-copy ticketed streaming transfer.
pub async fn execute_slice_rpc(rt: Arc<ComputeRuntime>, payload: Value) -> RpcResponse {
    let cfg = rt.cfg.read().await.clone();
    if !cfg.allow_slicer {
        return RpcResponse::err("OrcaSlicer engine is disabled on this compute node");
    }
    if cfg.paused {
        return RpcResponse::err("compute node is currently paused");
    }

    let req: SliceRpcPayload = match serde_json::from_value(payload) {
        Ok(r) => r,
        Err(e) => return RpcResponse::err(format!("invalid slicer payload: {}", e)),
    };
    if !executor::is_safe_id(&req.slice_id) {
        return RpcResponse::err("invalid slice_id");
    }

    let in_url = match resolve_and_validate_transfer_url(&cfg.master_url, &req.input_transfer_url) {
        Ok(u) => u,
        Err(e) => return RpcResponse::err(e),
    };
    let out_url = match resolve_and_validate_transfer_url(&cfg.master_url, &req.output_transfer_url)
    {
        Ok(u) => u,
        Err(e) => return RpcResponse::err(e),
    };

    let _permit = match slice_semaphore().try_acquire() {
        Ok(p) => p,
        Err(_) => return RpcResponse::err("compute node slicer is busy, try again shortly"),
    };

    let data_root = cfg.data_root_path();
    let orca_bin_cfg = cfg.orca_slicer_bin.clone();
    let info = tokio::task::spawn_blocking(move || detect_orcaslicer(&data_root, &orca_bin_cfg))
        .await
        .unwrap_or_default();
    if !info.available {
        return RpcResponse::err(
            "OrcaSlicer is not installed on this compute node yet; install it from Compute Node Settings",
        );
    }

    let safe_name = sanitize_mesh_filename(&req.filename);
    let safe_lower = safe_name.to_ascii_lowercase();
    if safe_lower.ends_with(".step") || safe_lower.ends_with(".stp") {
        return RpcResponse::err(
            "OrcaSlicer CLI does not accept raw STEP files directly; convert STEP to STL/3MF before slicing",
        );
    }

    let tmp_dir = cfg
        .data_root_path()
        .join("tmp")
        .join(format!("slice-{}", req.slice_id));
    let output_dir = tmp_dir.join("out");
    if let Err(e) = fs::create_dir_all(&output_dir) {
        return RpcResponse::err(format!("failed to create slicer temp dir: {}", e));
    }
    let _guard = TempDirGuard(tmp_dir.clone());

    let input_path = tmp_dir.join(&safe_name);
    let max_in = if req.max_input_bytes > 0 {
        req.max_input_bytes.min(MAX_SLICE_BYTES)
    } else {
        MAX_SLICE_BYTES
    };
    let max_out = if req.max_output_bytes > 0 {
        req.max_output_bytes.min(MAX_SLICE_BYTES)
    } else {
        MAX_SLICE_BYTES
    };

    if let Err(e) = files::download_bundle_streaming(
        &in_url,
        &cfg.node_id,
        Some(&cfg.node_token),
        "",
        &input_path,
        max_in,
    )
    .await
    {
        return RpcResponse::err(format!("failed to download mesh input: {}", e));
    }

    let (machine_json, process_json, filament_json) =
        match write_orca_profile_files(&tmp_dir, &req.settings) {
            Ok(p) => p,
            Err(e) => return RpcResponse::err(e),
        };

    // OrcaSlicer concatenates `--outputdir` with `--export-3mf`, so pass basename only.
    let export_name = "plate_1.gcode.3mf";
    let preferred_out = output_dir.join(export_name);
    let timeout_sec = if req.timeout_sec > 0 {
        req.timeout_sec
            .clamp(MIN_SLICE_TIMEOUT_SEC, MAX_SLICE_TIMEOUT_SEC)
    } else {
        DEFAULT_SLICE_TIMEOUT_SEC
    };

    let cli_args = vec![
        "--slice".to_string(),
        "0".to_string(),
        "--arrange".to_string(),
        "1".to_string(),
        "--load-settings".to_string(),
        format!("{};{}", machine_json.display(), process_json.display()),
        "--load-filaments".to_string(),
        filament_json.display().to_string(),
        "--export-3mf".to_string(),
        export_name.to_string(),
        "--outputdir".to_string(),
        output_dir.display().to_string(),
        input_path.display().to_string(),
    ];

    info!(slice_id = %req.slice_id, bin = %info.path, file = %safe_name, "starting OrcaSlicer job");
    let (exit_code, stdout_bytes, stderr_bytes) = match run_orca_command_with_timeout(
        Path::new(&info.path),
        &cli_args,
        Duration::from_secs(timeout_sec),
    )
    .await
    {
        Ok(res) => res,
        Err(err) => return RpcResponse::err(err),
    };
    if exit_code != Some(0) {
        let stderr = String::from_utf8_lossy(&stderr_bytes);
        let stdout = String::from_utf8_lossy(&stdout_bytes);
        let tail: String = if !stderr.trim().is_empty() {
            stderr
                .chars()
                .rev()
                .take(400)
                .collect::<Vec<_>>()
                .into_iter()
                .rev()
                .collect()
        } else {
            stdout
                .chars()
                .rev()
                .take(400)
                .collect::<Vec<_>>()
                .into_iter()
                .rev()
                .collect()
        };
        warn!(slice_id = %req.slice_id, code = ?exit_code, "OrcaSlicer failed");
        return RpcResponse::err(format!("OrcaSlicer exited with {:?}: {}", exit_code, tail));
    }

    let Some(result_path) = find_slice_output(&output_dir, &preferred_out) else {
        return RpcResponse::err("OrcaSlicer completed without producing an output file");
    };
    let meta = match fs::metadata(&result_path) {
        Ok(m) => m,
        Err(e) => return RpcResponse::err(format!("failed to stat slice output: {}", e)),
    };
    if meta.len() == 0 {
        return RpcResponse::err("OrcaSlicer produced an empty output file");
    }
    if meta.len() > max_out {
        return RpcResponse::err("slice output exceeds maximum allowed size");
    }

    let out_ext = if result_path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("")
        .to_ascii_lowercase()
        .ends_with(".gcode")
    {
        ".gcode"
    } else {
        ".gcode.3mf"
    };
    let stem = safe_name
        .rsplit_once('.')
        .map(|(s, _)| s)
        .unwrap_or(&safe_name);
    let out_filename = format!("{}{}", stem, out_ext);

    if let Err(e) = upload_slice_output_streaming(
        &out_url,
        &cfg.node_id,
        &cfg.node_token,
        &result_path,
        meta.len(),
        &out_filename,
    )
    .await
    {
        return RpcResponse::err(e);
    }

    RpcResponse::success(json!({
        "engine": "orcaslicer",
        "version": info.version,
        "filename": out_filename,
        "bytes": meta.len(),
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn selects_correct_orcaslicer_assets_by_platform() {
        let assets = vec![
            (
                "OrcaSlicer_Windows_Installer_V2.3.0.exe".into(),
                "https://example/win.exe".into(),
            ),
            (
                "OrcaSlicer_Windows_V2.3.0_arm64_portable.zip".into(),
                "https://example/win-arm64.zip".into(),
            ),
            (
                "OrcaSlicer_Windows_V2.3.0_x64_portable.zip".into(),
                "https://example/win-x64.zip".into(),
            ),
            (
                "OrcaSlicer_Linux_AppImage_Ubuntu2204_V2.3.0.AppImage".into(),
                "https://example/linux-2204.AppImage".into(),
            ),
            (
                "OrcaSlicer_Linux_AppImage_Ubuntu2404_V2.3.0.AppImage".into(),
                "https://example/linux-2404.AppImage".into(),
            ),
            (
                "OrcaSlicer_Linux_AppImage_Ubuntu2404_aarch64_V2.3.0.AppImage".into(),
                "https://example/linux-arm64.AppImage".into(),
            ),
        ];

        assert_eq!(
            select_orcaslicer_asset(&assets, "windows", "amd64").map(|a| a.0),
            Some("OrcaSlicer_Windows_V2.3.0_x64_portable.zip".into())
        );
        assert_eq!(
            select_orcaslicer_asset(&assets, "linux", "amd64").map(|a| a.0),
            Some("OrcaSlicer_Linux_AppImage_Ubuntu2404_V2.3.0.AppImage".into())
        );
        assert_eq!(
            select_orcaslicer_asset(&assets, "linux", "arm64").map(|a| a.0),
            Some("OrcaSlicer_Linux_AppImage_Ubuntu2404_aarch64_V2.3.0.AppImage".into())
        );
        assert_eq!(select_orcaslicer_asset(&assets, "windows", "arm64"), None);
    }

    #[test]
    fn finds_managed_binary_from_manifest_and_blocks_traversal() {
        let root =
            std::env::temp_dir().join(format!("infoflow-slicer-mgr-{}", uuid::Uuid::new_v4()));
        let dir = managed_orcaslicer_dir(&root);
        fs::create_dir_all(&dir).unwrap();
        let fake_exe = dir.join(if cfg!(windows) {
            "orca-slicer.exe"
        } else {
            "orca-slicer"
        });
        fs::write(&fake_exe, b"demo").unwrap();

        let manifest = ManagedManifest {
            version: "v2.3.0".into(),
            executable: fake_exe
                .file_name()
                .unwrap()
                .to_string_lossy()
                .into_owned(),
            installed_at: "2026-12-29T00:00:00Z".into(),
        };
        fs::write(
            dir.join("managed-manifest.json"),
            serde_json::to_vec(&manifest).unwrap(),
        )
        .unwrap();
        assert_eq!(find_managed_binary(&root), Some(fake_exe.clone()));

        // Path traversal outside managed dir must be rejected.
        let outside = root.join("outside.exe");
        fs::write(&outside, b"bad").unwrap();
        let bad_manifest = ManagedManifest {
            version: "v2.3.0".into(),
            executable: "../../outside.exe".into(),
            installed_at: "2026-12-29T00:00:00Z".into(),
        };
        fs::write(
            dir.join("managed-manifest.json"),
            serde_json::to_vec(&bad_manifest).unwrap(),
        )
        .unwrap();
        // Falls back to scan inside managed dir, never returns outside.exe.
        assert_ne!(find_managed_binary(&root), Some(outside));

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn sanitizes_mesh_filenames() {
        assert_eq!(
            sanitize_mesh_filename("../../evil/part 1.stl"),
            "part_1.stl"
        );
        assert_eq!(
            sanitize_mesh_filename("C:\\models\\benchy.3mf"),
            "benchy.3mf"
        );
        assert_eq!(sanitize_mesh_filename("bad.exe"), "bad.exe.stl");
        assert_eq!(sanitize_mesh_filename("..."), "model.stl");
    }

    #[test]
    fn builds_clamped_cli_override_args() {
        let settings = json!({
            "process": {
                "quality": { "layerHeight": 0.2 },
                "strength": { "infillDensityPct": 15, "wallLoops": 3 },
                "support": { "enabled": true }
            }
        });
        assert_eq!(
            build_cli_override_args(&settings),
            vec![
                "--layer-height=0.2",
                "--sparse-infill-density=15%",
                "--wall-loops=3",
                "--enable-support=1",
            ]
        );

        let bad = json!({
            "process": {
                "quality": { "layerHeight": 99.0 },
                "strength": { "infillDensityPct": -5, "wallLoops": 999 }
            }
        });
        assert!(build_cli_override_args(&bad).is_empty());
    }

    #[test]
    fn detects_missing_binary_as_unavailable() {
        let root =
            std::env::temp_dir().join(format!("infoflow-slicer-miss-{}", uuid::Uuid::new_v4()));
        let info = detect_orcaslicer(&root, "/nonexistent/path/to/orca-slicer-definitely-missing");
        assert!(!info.available);
        assert_eq!(info.engine, "orcaslicer");
    }

    #[tokio::test]
    async fn execute_slice_rpc_rejects_when_disabled() {
        let root =
            std::env::temp_dir().join(format!("infoflow-slicer-dis-{}", uuid::Uuid::new_v4()));
        let mut cfg = crate::config::ComputeAgentConfig::default();
        cfg.allow_slicer = false;
        cfg.master_url = "https://panel.example.com".to_string();
        cfg.data_root = root.to_string_lossy().into_owned();
        let rt = Arc::new(ComputeRuntime::new(cfg, root.join("config.toml")));

        let resp = execute_slice_rpc(
            rt,
            json!({
                "slice_id": "slice-123",
                "filename": "cube.stl",
                "input_transfer_url": "/api/v1/agent/compute/transfers/in",
                "output_transfer_url": "/api/v1/agent/compute/transfers/out",
            }),
        )
        .await;
        assert!(!resp.ok);
        assert!(resp.error.unwrap_or_default().contains("disabled"));
    }

    #[tokio::test]
    async fn execute_slice_rpc_rejects_raw_step_files() {
        let root =
            std::env::temp_dir().join(format!("infoflow-slicer-step-{}", uuid::Uuid::new_v4()));
        let dir = managed_orcaslicer_dir(&root);
        fs::create_dir_all(&dir).unwrap();
        let fake_exe = dir.join(if cfg!(windows) {
            "orca-slicer.exe"
        } else {
            "orca-slicer"
        });
        fs::write(&fake_exe, b"demo").unwrap();
        let manifest = ManagedManifest {
            version: "v2.5.5".into(),
            executable: fake_exe.file_name().unwrap().to_string_lossy().into_owned(),
            installed_at: "2026-12-29T00:00:00Z".into(),
        };
        fs::write(
            dir.join("managed-manifest.json"),
            serde_json::to_vec(&manifest).unwrap(),
        )
        .unwrap();

        let mut cfg = crate::config::ComputeAgentConfig::default();
        cfg.allow_slicer = true;
        cfg.master_url = "https://panel.example.com".to_string();
        cfg.data_root = root.to_string_lossy().into_owned();
        let rt = Arc::new(ComputeRuntime::new(cfg, root.join("config.toml")));

        for fname in ["enclosure.step", "bracket.STP"] {
            let resp = execute_slice_rpc(
                rt.clone(),
                json!({
                    "slice_id": "slice-step-1",
                    "filename": fname,
                    "input_transfer_url": "/api/v1/agent/compute/transfers/in",
                    "output_transfer_url": "/api/v1/agent/compute/transfers/out",
                }),
            )
            .await;
            assert!(!resp.ok);
            assert!(resp.error.unwrap_or_default().contains("STEP"));
        }

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn detects_managed_orcaslicer_from_manifest_without_spawning() {
        let root =
            std::env::temp_dir().join(format!("infoflow-slicer-det-{}", uuid::Uuid::new_v4()));
        let dir = managed_orcaslicer_dir(&root);
        fs::create_dir_all(&dir).unwrap();
        // Deliberately write non-executable junk so any spawn attempt would fail.
        let fake_exe = dir.join(if cfg!(windows) {
            "orca-slicer.exe"
        } else {
            "orca-slicer"
        });
        fs::write(&fake_exe, b"not-a-real-binary").unwrap();
        let manifest = ManagedManifest {
            version: "v2.5.5".into(),
            executable: fake_exe.file_name().unwrap().to_string_lossy().into_owned(),
            installed_at: "2026-12-29T00:00:00Z".into(),
        };
        fs::write(
            dir.join("managed-manifest.json"),
            serde_json::to_vec(&manifest).unwrap(),
        )
        .unwrap();

        let info = detect_orcaslicer(&root, "");
        assert!(info.available);
        assert_eq!(info.engine, "orcaslicer");
        assert_eq!(info.version, "v2.5.5");
        assert_eq!(PathBuf::from(info.path), fake_exe);

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn writes_valid_orca_profile_files_with_g92_e0_and_clamping() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-prof-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let settings = json!({
            "printer": {
                "bedWidth": 220,
                "bedDepth": 220,
                "bedHeight": 250,
                "nozzleDiameter": 0.6,
                "layerChangeGcode": "; no reset here"
            },
            "process": {
                "quality": { "layerHeight": 0.24, "firstLayerHeight": 0.28 },
                "strength": { "infillDensityPct": 25, "wallLoops": 4, "topShellLayers": 5, "bottomShellLayers": 4 },
                "support": { "enabled": true, "type": "tree" }
            },
            "filaments": [{
                "material": "PETG",
                "nozzleTemp": 245,
                "nozzleTempFirstLayer": 250,
                "bedTemp": 80,
                "bedTempFirstLayer": 85,
                "densityGcm3": 1.27,
                "diameterMm": 1.75,
                "costPerKg": 24,
                "flowRatio": 0.95
            }]
        });

        let (m_path, p_path, f_path) = write_orca_profile_files(&dir, &settings).unwrap();
        let m: Value = serde_json::from_slice(&fs::read(m_path).unwrap()).unwrap();
        let p: Value = serde_json::from_slice(&fs::read(p_path).unwrap()).unwrap();
        let f: Value = serde_json::from_slice(&fs::read(f_path).unwrap()).unwrap();

        assert_eq!(m["layer_change_gcode"], "G92 E0");
        assert_eq!(m["printable_area"], json!(["0x0", "220x0", "220x220", "0x220"]));
        assert_eq!(m["nozzle_diameter"], json!(["0.6"]));
        assert_eq!(p["layer_height"], "0.24");
        assert_eq!(p["sparse_infill_density"], "25%");
        assert_eq!(p["wall_loops"], "4");
        assert_eq!(p["enable_support"], "1");
        assert_eq!(p["support_type"], "tree(auto)");
        assert_eq!(f["filament_type"], json!(["PETG"]));
        assert_eq!(f["filament_density"], json!(["1.27"]));
        assert_eq!(f["filament_diameter"], json!(["1.75"]));
        assert_eq!(f["filament_cost"], json!(["24"]));
        assert_eq!(f["filament_flow_ratio"], json!(["0.95"]));
        assert_eq!(f["nozzle_temperature"], json!(["245"]));
        assert_eq!(f["hot_plate_temp_initial_layer"], json!(["85"]));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn translates_infoflow_gcode_placeholders_and_preserves_native_orca_syntax() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-gcode-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let settings = json!({
            "printer": {
                "bedWidth": 220,
                "bedDepth": 220,
                "bedHeight": 250,
                "startGcode": "; InfoFlow\nM140 S{first_layer_bed_temp}\nM104 S{first_layer_nozzle_temp}\nM190 S{first_layer_bed_temp}\nM109 S{first_layer_nozzle_temp}\nM140 S[bed_temperature_initial_layer_single]\n{if layer_num == 0}M106 S0{endif}",
                "endGcode": "M104 S0\nM140 S0\nG1 X{bed_width} Y{bed_depth} F6000",
                "layerChangeGcode": "G92 E0\n; layer {layer_num}/{layer_count} chamber={chamber_temp} mat={filament_type} prev={previous_extruder} next={next_extruder} h={bed_height} bt={bed_temp} nt={nozzle_temp}"
            },
            "filaments": [{
                "material": "PETG",
                "nozzleTemp": 245,
                "nozzleTempFirstLayer": 250,
                "bedTemp": 80,
                "bedTempFirstLayer": 85,
                "chamberTemp": 45
            }]
        });

        let (m_path, _p_path, _f_path) = write_orca_profile_files(&dir, &settings).unwrap();
        let m: Value = serde_json::from_slice(&fs::read(m_path).unwrap()).unwrap();
        let start = m["machine_start_gcode"].as_str().unwrap();
        let end = m["machine_end_gcode"].as_str().unwrap();
        let layer = m["layer_change_gcode"].as_str().unwrap();

        assert!(start.contains("M140 S85"));
        assert!(start.contains("M104 S250"));
        assert!(start.contains("M190 S85"));
        assert!(start.contains("M109 S250"));
        assert!(start.contains("M140 S[bed_temperature_initial_layer_single]"));
        assert!(start.contains("{if layer_num == 0}M106 S0{endif}"));
        assert!(!start.contains("{first_layer_bed_temp}"));
        assert!(!start.contains("{first_layer_nozzle_temp}"));

        assert_eq!(end, "M104 S0\nM140 S0\nG1 X220 Y220 F6000");
        assert!(!end.contains('{'));

        assert_eq!(
            layer,
            "G92 E0\n; layer [layer_num]/[total_layer_count] chamber=45 mat=PETG prev=[previous_extruder] next=[next_extruder] h=250 bt=80 nt=245"
        );

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn falls_back_to_pla_when_filament_material_contains_template_chars() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-mat-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let settings = json!({
            "printer": {
                "layerChangeGcode": "G92 E0 ; {filament_type}"
            },
            "filaments": [{
                "material": "PLA{bad}"
            }]
        });
        let (m_path, _p_path, f_path) = write_orca_profile_files(&dir, &settings).unwrap();
        let m: Value = serde_json::from_slice(&fs::read(m_path).unwrap()).unwrap();
        let f: Value = serde_json::from_slice(&fs::read(f_path).unwrap()).unwrap();
        assert_eq!(f["filament_type"], json!(["PLA"]));
        assert_eq!(m["layer_change_gcode"], "G92 E0 ; PLA");
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn quotes_win32_args_accurately() {
        assert_eq!(quote_win32_arg("--slice"), "--slice");
        assert_eq!(quote_win32_arg("a;b"), "a;b");
        assert_eq!(quote_win32_arg(r"C:\My Dir\file.stl"), r#""C:\My Dir\file.stl""#);
        assert_eq!(quote_win32_arg(r"C:\My Dir\"), r#""C:\My Dir\\""#);
        assert_eq!(quote_win32_arg(r#"say "hi""#), r#""say \"hi\"""#);
    }
}
