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
    brand: String,
    #[serde(default)]
    model: String,
    #[serde(default)]
    arrange: Option<bool>,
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
        .env_remove("INFOFLOW_AUTH_CODE")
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

fn normalize_slicer_brand(raw: &str) -> &'static str {
    match raw.trim().to_ascii_lowercase().replace(['-', ' '], "_").as_str() {
        "bambulab" | "bambu" | "bambu_lab" | "bbl" => "bambulab",
        "flashforge" | "ff" => "flashforge",
        _ => "",
    }
}

/// Returns locally installed headless CLI candidate paths for proprietary vendor slicers
/// (`orca-flashforge` / Flash Studio Desktop and `bambu-studio`). Never downloads or launches GUIs.
fn vendor_cli_candidates(brand: &str) -> Vec<PathBuf> {
    let mut out = Vec::new();
    match brand {
        "flashforge" => {
            #[cfg(windows)]
            {
                for name in ["orca-flashforge.exe", "Orca-Flashforge.exe"] {
                    if let Some(p) = find_in_path(name) {
                        out.push(p);
                    }
                }
                for env_key in ["ProgramFiles", "ProgramFiles(x86)"] {
                    if let Ok(base) = std::env::var(env_key) {
                        for dir in [
                            PathBuf::from(&base)
                                .join("Flashforge")
                                .join("Flash Studio Desktop"),
                            PathBuf::from(&base).join("Orca-Flashforge"),
                        ] {
                            for exe in ["orca-flashforge.exe", "Orca-Flashforge.exe"] {
                                let p = dir.join(exe);
                                if p.is_file() {
                                    out.push(p);
                                }
                            }
                        }
                    }
                }
                if let Ok(local_app) = std::env::var("LOCALAPPDATA") {
                    for dir in [
                        PathBuf::from(&local_app)
                            .join("Programs")
                            .join("Orca-Flashforge"),
                        PathBuf::from(&local_app)
                            .join("Programs")
                            .join("Flash Studio Desktop"),
                    ] {
                        for exe in ["orca-flashforge.exe", "Orca-Flashforge.exe"] {
                            let p = dir.join(exe);
                            if p.is_file() {
                                out.push(p);
                            }
                        }
                    }
                }
            }
            #[cfg(not(windows))]
            {
                for name in ["orca-flashforge", "Orca-Flashforge"] {
                    if let Some(p) = find_in_path(name) {
                        out.push(p);
                    }
                }
                for abs in [
                    "/usr/bin/orca-flashforge",
                    "/usr/local/bin/orca-flashforge",
                    "/opt/orca-flashforge/orca-flashforge",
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
                        .join("orca-flashforge");
                    if p.is_file() {
                        out.push(p);
                    }
                }
            }
        }
        "bambulab" => {
            #[cfg(windows)]
            {
                for name in ["bambu-studio.exe", "BambuStudio.exe"] {
                    if let Some(p) = find_in_path(name) {
                        out.push(p);
                    }
                }
                for env_key in ["ProgramFiles", "ProgramFiles(x86)"] {
                    if let Ok(base) = std::env::var(env_key) {
                        for exe in ["bambu-studio.exe", "BambuStudio.exe"] {
                            let p = PathBuf::from(&base).join("Bambu Studio").join(exe);
                            if p.is_file() {
                                out.push(p);
                            }
                        }
                    }
                }
                if let Ok(local_app) = std::env::var("LOCALAPPDATA") {
                    for exe in ["bambu-studio.exe", "BambuStudio.exe"] {
                        let p = PathBuf::from(&local_app)
                            .join("Programs")
                            .join("Bambu Studio")
                            .join(exe);
                        if p.is_file() {
                            out.push(p);
                        }
                    }
                }
            }
            #[cfg(not(windows))]
            {
                for name in ["bambu-studio", "BambuStudio"] {
                    if let Some(p) = find_in_path(name) {
                        out.push(p);
                    }
                }
                for abs in [
                    "/usr/bin/bambu-studio",
                    "/usr/local/bin/bambu-studio",
                    "/opt/bambu-studio/bambu-studio",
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
                        .join("bambu-studio");
                    if p.is_file() {
                        out.push(p);
                    }
                }
            }
        }
        _ => {}
    }
    out
}

fn detect_vendor_slicer_in_candidates(
    engine: &str,
    candidates: Vec<PathBuf>,
) -> Option<ComputeSlicerInfo> {
    for bin in candidates {
        if !bin.is_file() {
            continue;
        }
        if let Some(version) = read_adjacent_manifest_version(&bin) {
            return Some(ComputeSlicerInfo {
                available: true,
                engine: engine.to_string(),
                version,
                path: bin.to_string_lossy().into_owned(),
            });
        }
        #[cfg(windows)]
        {
            return Some(ComputeSlicerInfo {
                available: true,
                engine: engine.to_string(),
                version: "installed".to_string(),
                path: bin.to_string_lossy().into_owned(),
            });
        }
        #[cfg(not(windows))]
        {
            if let Some(version) = probe_version(&bin) {
                return Some(ComputeSlicerInfo {
                    available: true,
                    engine: engine.to_string(),
                    version,
                    path: bin.to_string_lossy().into_owned(),
                });
            }
        }
    }
    None
}

/// Detects the best slicer CLI for a job: explicit override > OrcaSlicer (primary managed CLI)
/// > matching-brand local CLI (`orca-flashforge` / `bambu-studio`) > other local vendor CLI.
pub fn detect_slicer_for_brand(
    data_root: &Path,
    override_bin: &str,
    brand: &str,
) -> ComputeSlicerInfo {
    if !override_bin.trim().is_empty() {
        return detect_orcaslicer(data_root, override_bin);
    }
    let orca = detect_orcaslicer(data_root, "");
    if orca.available {
        return orca;
    }

    let norm = normalize_slicer_brand(brand);
    let ordered: &[(&str, &str)] = match norm {
        "flashforge" => &[
            ("flashforge", "orca-flashforge"),
            ("bambulab", "bambu-studio"),
        ],
        "bambulab" => &[
            ("bambulab", "bambu-studio"),
            ("flashforge", "orca-flashforge"),
        ],
        _ => &[
            ("flashforge", "orca-flashforge"),
            ("bambulab", "bambu-studio"),
        ],
    };
    for (b, engine) in ordered {
        if let Some(info) = detect_vendor_slicer_in_candidates(engine, vendor_cli_candidates(b)) {
            return info;
        }
    }
    orca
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

fn format_error_chain(err: &dyn std::error::Error) -> String {
    let mut parts = vec![err.to_string()];
    let mut cur = err.source();
    while let Some(src) = cur {
        let msg = src.to_string();
        if !msg.is_empty() && !parts.last().map(|p| p.contains(&msg)).unwrap_or(false) {
            parts.push(msg);
        }
        cur = src.source();
    }
    parts.join(": ")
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
            .connect_timeout(Duration::from_secs(30))
            .timeout(Duration::from_secs(600))
            .user_agent("InfoFlow-Compute-Agent")
            .build()
            .map_err(|e| format!("failed to build HTTP client: {}", format_error_chain(&e)))?;

        let rel_resp = client
            .get(ORCA_LATEST_RELEASE_API)
            .timeout(Duration::from_secs(30))
            .send()
            .await
            .map_err(|e| format!("failed to query OrcaSlicer releases: {}", format_error_chain(&e)))?;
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

        // Resolve expected SHA-256 from env override or GitHub release asset `digest` field
        // ("sha256:<hex>"). Fail closed if no valid 64-hex digest is available.
        let expected_sha256: String = std::env::var("ORCA_SLICER_SHA256")
            .ok()
            .map(|s| s.trim().to_ascii_lowercase())
            .filter(|s| !s.is_empty())
            .or_else(|| {
                rel_json
                    .get("assets")
                    .and_then(Value::as_array)
                    .and_then(|arr| {
                        arr.iter().find(|a| {
                            a.get("name").and_then(Value::as_str) == Some(asset_name.as_str())
                        })
                    })
                    .and_then(|a| a.get("digest").and_then(Value::as_str))
                    .map(|d| {
                        d.trim()
                            .strip_prefix("sha256:")
                            .or_else(|| d.trim().strip_prefix("SHA256:"))
                            .unwrap_or(d.trim())
                            .to_ascii_lowercase()
                    })
            })
            .unwrap_or_default();
        if expected_sha256.len() != 64
            || !expected_sha256.chars().all(|c| c.is_ascii_hexdigit())
        {
            return Err(format!(
                "refusing OrcaSlicer download for {}: missing or invalid SHA-256 digest (set ORCA_SLICER_SHA256 or ensure release asset provides sha256 digest)",
                asset_name
            ));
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

        let mut last_send_err = String::new();
        let mut resp_opt = None;
        for attempt in 1..=3u32 {
            match client.get(&download_url).send().await {
                Ok(r) => {
                    resp_opt = Some(r);
                    break;
                }
                Err(e) => {
                    last_send_err = format_error_chain(&e);
                    if attempt < 3 {
                        warn!(
                            attempt = attempt,
                            error = %last_send_err,
                            "OrcaSlicer download request failed, retrying"
                        );
                        tokio::time::sleep(Duration::from_secs(attempt as u64 * 2)).await;
                    }
                }
            }
        }
        let Some(resp) = resp_opt else {
            return Err(format!("failed to download OrcaSlicer: {}", last_send_err));
        };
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
        let mut hasher = <sha2::Sha256 as sha2::Digest>::new();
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
            sha2::Digest::update(&mut hasher, &chunk);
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
        let actual_sha256 = hex::encode(sha2::Digest::finalize(hasher));
        if !actual_sha256.eq_ignore_ascii_case(&expected_sha256) {
            let _ = fs::remove_file(&tmp_archive);
            return Err(format!(
                "OrcaSlicer SHA-256 mismatch for {}: expected {}, got {}",
                asset_name, expected_sha256, actual_sha256
            ));
        }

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
                    .env_remove("INFOFLOW_AUTH_CODE")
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

/// Returns true when `gcode` contains a `G92 E0` command (ignoring comments).
fn contains_g92_e0(gcode: &str) -> bool {
    gcode.lines().any(|line| {
        let code = line.split(';').next().unwrap_or("").trim().to_ascii_uppercase();
        if !code.starts_with("G92") {
            return false;
        }
        let tokens: Vec<&str> = code.split_whitespace().collect();
        tokens.first() == Some(&"G92") && tokens[1..].iter().any(|t| *t == "E0" || *t == "E0.0")
    })
}

/// Removes standalone `G92 E0` lines from `gcode` so absolute-E OrcaSlicer profiles stay valid.
fn strip_g92_e0_lines(gcode: &str) -> String {
    gcode
        .lines()
        .filter(|line| !contains_g92_e0(line))
        .collect::<Vec<_>>()
        .join("\n")
        .trim()
        .to_string()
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
    pei_z: &str,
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
        ("{pei_z}", pei_z),
        ("{layer_count}", "[total_layer_count]"),
        ("{layer_z}", "[layer_z]"),
        ("{layer}", "{layer_num+1}"),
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

#[derive(Debug, Clone)]
struct MachineSpec {
    brand: &'static str,
    gcode_flavor: &'static str,
    relative_e: bool,
    origin_center: bool,
    prefer_gcode: bool,
    thumbnails: Option<&'static str>,
    thumbnails_format: Option<&'static str>,
    exclude_object: bool,
    safe_accel_cap: Option<f64>,
    max_accel_xy: Option<f64>,
    max_accel_travel: Option<f64>,
    bed_exclude_area: Option<Vec<&'static str>>,
    single_extruder_multi_material: bool,
    fix_dims: Option<(f64, f64, f64, f64, f64, f64)>, // (old_w, old_d, old_h, new_w, new_d, new_h)
}

fn compact_key(raw: &str) -> String {
    raw.chars()
        .filter(|c| c.is_ascii_alphanumeric())
        .flat_map(|c| c.to_lowercase())
        .collect()
}

fn resolve_machine_spec(
    printer: Option<&Value>,
    brand_hint: &str,
    model_hint: &str,
) -> MachineSpec {
    let raw_brand = printer
        .and_then(|p| p.get("brand"))
        .and_then(Value::as_str)
        .filter(|s| !s.trim().is_empty())
        .unwrap_or(brand_hint);

    let model_candidates = [
        model_hint,
        printer
            .and_then(|p| p.get("modelId"))
            .and_then(Value::as_str)
            .unwrap_or(""),
        printer
            .and_then(|p| p.get("modelCode"))
            .and_then(Value::as_str)
            .unwrap_or(""),
        printer
            .and_then(|p| p.get("id"))
            .and_then(Value::as_str)
            .unwrap_or(""),
        printer
            .and_then(|p| p.get("name"))
            .and_then(Value::as_str)
            .unwrap_or(""),
    ];
    let combined = compact_key(&model_candidates.join(" "));
    let primary_model = model_candidates
        .iter()
        .map(|s| compact_key(s))
        .find(|s| !s.is_empty())
        .unwrap_or_default();

    let mut brand = normalize_slicer_brand(raw_brand);
    if brand.is_empty() {
        if combined.contains("flashforge")
            || combined.contains("adventurer")
            || combined.contains("ad5m")
            || combined.contains("ad5x")
            || combined.contains("ad3")
            || combined.contains("ad4")
            || combined.contains("guider")
            || combined.contains("creator5")
        {
            brand = "flashforge";
        } else if combined.contains("bambu")
            || combined.contains("x1c")
            || combined.contains("x1e")
            || combined.contains("p1p")
            || combined.contains("p1s")
            || combined.contains("p2s")
            || combined.contains("a1mini")
            || combined.contains("h2d")
            || combined.contains("h2s")
            || combined.contains("h2c")
            || combined.contains("x2d")
            || matches!(
                primary_model.as_str(),
                "x1" | "blp001" | "blp002" | "c11" | "c12" | "c13" | "n1" | "n2s" | "n7" | "a1"
                    | "o1d" | "o1e" | "o1s" | "o1c"
            )
        {
            brand = "bambulab";
        }
    }

    let has = |needle: &str| primary_model == needle || combined.contains(needle);

    if brand == "flashforge" {
        // Legacy Marlin Flashforge models
        if has("adventurer3") || primary_model == "ad3" || combined.contains("ffad3") {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "marlin",
                relative_e: false,
                origin_center: true,
                prefer_gcode: true,
                thumbnails: Some("80x60/PNG"),
                thumbnails_format: Some("PNG"),
                exclude_object: false,
                safe_accel_cap: None,
                max_accel_xy: Some(500.0),
                max_accel_travel: Some(500.0),
                bed_exclude_area: None,
                single_extruder_multi_material: false,
                fix_dims: None,
            };
        }
        if has("adventurer4") || primary_model == "ad4" || combined.contains("ffad4") {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "marlin",
                relative_e: false,
                origin_center: true,
                prefer_gcode: true,
                thumbnails: None,
                thumbnails_format: None,
                exclude_object: false,
                safe_accel_cap: None,
                max_accel_xy: None,
                max_accel_travel: None,
                bed_exclude_area: None,
                single_extruder_multi_material: false,
                fix_dims: None,
            };
        }
        if has("guider2s") || primary_model == "g2s" || has("guider2") {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "marlin",
                relative_e: false,
                origin_center: true,
                prefer_gcode: true,
                thumbnails: None,
                thumbnails_format: None,
                exclude_object: false,
                safe_accel_cap: None,
                max_accel_xy: Some(200.0),
                max_accel_travel: Some(200.0),
                bed_exclude_area: None,
                single_extruder_multi_material: false,
                fix_dims: None,
            };
        }
        // Modern Klipper Flashforge models
        if has("guider3ultra") || primary_model == "g3u" {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "klipper",
                relative_e: true,
                origin_center: true,
                prefer_gcode: true,
                thumbnails: Some("140x110/PNG"),
                thumbnails_format: Some("PNG"),
                exclude_object: false,
                safe_accel_cap: None,
                max_accel_xy: Some(20000.0),
                max_accel_travel: Some(20000.0),
                bed_exclude_area: None,
                single_extruder_multi_material: false,
                fix_dims: Some((330.0, 330.0, 600.0, 300.0, 330.0, 600.0)),
            };
        }
        if has("guider4") || primary_model == "g4" || primary_model == "g4p" {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "klipper",
                relative_e: true,
                origin_center: false,
                prefer_gcode: false,
                thumbnails: Some("140x110/PNG"),
                thumbnails_format: Some("PNG"),
                exclude_object: true,
                safe_accel_cap: None,
                max_accel_xy: Some(30000.0),
                max_accel_travel: Some(30000.0),
                bed_exclude_area: None,
                single_extruder_multi_material: true,
                fix_dims: Some((300.0, 300.0, 350.0, 300.0, 300.0, 300.0)),
            };
        }
        if has("creator5") || primary_model == "c5" || primary_model == "c5p" {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "klipper",
                relative_e: true,
                origin_center: false,
                prefer_gcode: false,
                thumbnails: Some("140x110/PNG"),
                thumbnails_format: Some("PNG"),
                exclude_object: false,
                safe_accel_cap: None,
                max_accel_xy: Some(30000.0),
                max_accel_travel: Some(30000.0),
                bed_exclude_area: None,
                single_extruder_multi_material: false,
                fix_dims: Some((250.0, 250.0, 250.0, 256.0, 256.0, 256.0)),
            };
        }
        if has("ad5x") {
            return MachineSpec {
                brand: "flashforge",
                gcode_flavor: "klipper",
                relative_e: true,
                origin_center: false,
                prefer_gcode: false,
                thumbnails: Some("140x110/PNG"),
                thumbnails_format: Some("PNG"),
                exclude_object: true,
                safe_accel_cap: None,
                max_accel_xy: Some(20000.0),
                max_accel_travel: Some(20000.0),
                bed_exclude_area: None,
                single_extruder_multi_material: true,
                fix_dims: None,
            };
        }
        // AD5M, 5M Pro, A5, and other modern Flashforge default to Klipper
        return MachineSpec {
            brand: "flashforge",
            gcode_flavor: "klipper",
            relative_e: true,
            origin_center: true,
            prefer_gcode: false,
            thumbnails: Some("140x110/PNG"),
            thumbnails_format: Some("PNG"),
            exclude_object: false,
            safe_accel_cap: None,
            max_accel_xy: Some(20000.0),
            max_accel_travel: Some(20000.0),
            bed_exclude_area: None,
            single_extruder_multi_material: false,
            fix_dims: None,
        };
    }

    if brand == "bambulab" {
        let is_a1_family = has("a1mini")
            || primary_model == "n1"
            || primary_model == "a1"
            || primary_model == "n2s"
            || combined.contains("bambua1")
            || combined.contains("bambulaba1");
        let is_x1_p1 = has("x1c")
            || has("x1e")
            || has("p1s")
            || has("p1p")
            || matches!(
                primary_model.as_str(),
                "x1" | "blp001" | "blp002" | "c11" | "c12" | "c13"
            )
            || combined.contains("bambux1")
            || combined.contains("bambulabx1");
        let max_travel = if has("p2s") || primary_model == "n7" {
            10000.0
        } else {
            9000.0
        };
        return MachineSpec {
            brand: "bambulab",
            gcode_flavor: "marlin",
            relative_e: true,
            origin_center: false,
            prefer_gcode: false,
            thumbnails: None,
            thumbnails_format: None,
            exclude_object: false,
            safe_accel_cap: is_a1_family.then_some(6000.0),
            max_accel_xy: Some(if is_a1_family { 6000.0 } else { 20000.0 }),
            max_accel_travel: Some(if is_a1_family { 6000.0 } else { max_travel }),
            bed_exclude_area: is_x1_p1.then(|| vec!["0x0", "18x0", "18x28", "0x28"]),
            single_extruder_multi_material: true,
            fix_dims: None,
        };
    }

    // Generic / explicit override
    let explicit_flavor = printer
        .and_then(|p| p.get("gcodeFlavor").or_else(|| p.get("gcode_flavor")))
        .and_then(Value::as_str)
        .map(|s| s.trim().to_ascii_lowercase());
    let flavor = match explicit_flavor.as_deref() {
        Some("klipper") => "klipper",
        Some("marlin") => "marlin",
        Some("marlin2") => "marlin2",
        Some("reprapfirmware") => "reprapfirmware",
        Some("reprap") => "reprap",
        _ => "marlin2",
    };
    let relative_e = printer
        .and_then(|p| p.get("useRelativeE").or_else(|| p.get("use_relative_e_distances")))
        .and_then(|v| v.as_bool().or_else(|| v.as_str().map(|s| s == "1" || s.eq_ignore_ascii_case("true"))))
        .unwrap_or(true);
    let origin_center = printer
        .and_then(|p| p.get("origin"))
        .and_then(Value::as_str)
        .is_some_and(|s| s.trim().eq_ignore_ascii_case("center"));
    let prefer_gcode = printer
        .and_then(|p| p.get("outputFormat").or_else(|| p.get("output_format")))
        .and_then(Value::as_str)
        .is_some_and(|s| s.trim().eq_ignore_ascii_case("gcode"));
    MachineSpec {
        brand: "",
        gcode_flavor: flavor,
        relative_e,
        origin_center,
        prefer_gcode,
        thumbnails: None,
        thumbnails_format: None,
        exclude_object: false,
        safe_accel_cap: None,
        max_accel_xy: None,
        max_accel_travel: None,
        bed_exclude_area: None,
        single_extruder_multi_material: false,
        fix_dims: None,
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum BedPlateKind {
    CoolPlate,
    EngineeringPlate,
    HotPlate,
    TexturedPlate,
}

impl BedPlateKind {
    fn from_raw(raw: &str) -> Self {
        match raw.trim().to_ascii_lowercase().replace('-', "_").as_str() {
            "cool_plate" | "cool" | "cool plate" => Self::CoolPlate,
            "engineering_plate" | "engineering" | "eng_plate" | "engineering plate" => {
                Self::EngineeringPlate
            }
            "hot_plate" | "high_temp_plate" | "smooth_pei" | "smooth_pei_plate"
            | "high temp plate" | "hot plate" => Self::HotPlate,
            _ => Self::TexturedPlate,
        }
    }

    fn orca_curr_bed_type(self) -> &'static str {
        match self {
            Self::CoolPlate => "Cool Plate",
            Self::EngineeringPlate => "Engineering Plate",
            Self::HotPlate => "High Temp Plate",
            Self::TexturedPlate => "Textured PEI Plate",
        }
    }
}

fn resolve_bed_plate_type(settings: &Value) -> BedPlateKind {
    let raw = settings
        .get("bedPlateType")
        .or_else(|| settings.get("bed_plate_type"))
        .or_else(|| {
            settings.get("process").and_then(|p| {
                p.get("bedPlateType")
                    .or_else(|| p.get("bed_plate_type"))
                    .or_else(|| p.get("curr_bed_type"))
            })
        })
        .or_else(|| {
            settings
                .get("printer")
                .and_then(|p| p.get("bedPlateType").or_else(|| p.get("bed_plate_type")))
        })
        .and_then(Value::as_str)
        .unwrap_or("textured_plate");
    BedPlateKind::from_raw(raw)
}

fn opt_f64(obj: Option<&Value>, keys: &[&str], min: f64, max: f64) -> Option<f64> {
    let o = obj?;
    for k in keys {
        if let Some(v) = o.get(*k) {
            let num = v
                .as_f64()
                .or_else(|| v.as_str().and_then(|s| s.trim().trim_end_matches('%').parse::<f64>().ok()));
            if let Some(n) = num {
                if n.is_finite() && (min..=max).contains(&n) {
                    return Some(n);
                }
            }
        }
    }
    None
}

fn opt_bool(obj: Option<&Value>, keys: &[&str]) -> Option<bool> {
    let o = obj?;
    for k in keys {
        if let Some(v) = o.get(*k) {
            if let Some(b) = v.as_bool() {
                return Some(b);
            }
            if let Some(s) = v.as_str() {
                match s.trim().to_ascii_lowercase().as_str() {
                    "1" | "true" | "yes" => return Some(true),
                    "0" | "false" | "no" => return Some(false),
                    _ => {}
                }
            }
            if let Some(i) = v.as_i64() {
                return Some(i != 0);
            }
        }
    }
    None
}

fn opt_str<'a>(obj: Option<&'a Value>, keys: &[&str]) -> Option<&'a str> {
    let o = obj?;
    for k in keys {
        if let Some(s) = o.get(*k).and_then(Value::as_str) {
            let t = s.trim();
            if !t.is_empty() {
                return Some(t);
            }
        }
    }
    None
}

fn sanitize_hex_color(raw: Option<&str>) -> String {
    let Some(s) = raw else {
        return "#FFFFFF".to_string();
    };
    let trimmed = s.trim().trim_start_matches('#');
    if (trimmed.len() == 6 || trimmed.len() == 8)
        && trimmed.chars().all(|c| c.is_ascii_hexdigit())
    {
        format!("#{}", trimmed[..6].to_ascii_uppercase())
    } else {
        "#FFFFFF".to_string()
    }
}

fn clamp_accel_value(val: f64, cap: Option<f64>) -> f64 {
    match cap {
        Some(limit) => val.min(limit),
        None => val,
    }
}

/// Generates OrcaSlicer/Orca-Flashforge/Bambu-compatible `machine.json`, `process.json`,
/// and `filament.json` profile files with vendor-accurate `gcode_flavor`, machine limits,
/// plate-specific bed temperatures, parallel multi-filament arrays, and full process fidelity.
pub fn write_orca_profile_files(
    tmp_dir: &Path,
    settings: &Value,
) -> Result<(PathBuf, PathBuf, PathBuf), String> {
    write_orca_profile_files_with_hints(tmp_dir, settings, "", "")
}

/// Same as [`write_orca_profile_files`], additionally accepting FormData/RPC `brand` and `model`
/// hints when older payloads omit them inside `settings.printer`.
pub fn write_orca_profile_files_with_hints(
    tmp_dir: &Path,
    settings: &Value,
    brand_hint: &str,
    model_hint: &str,
) -> Result<(PathBuf, PathBuf, PathBuf), String> {
    let printer = settings.get("printer");
    let spec = resolve_machine_spec(printer, brand_hint, model_hint);
    let plate_kind = resolve_bed_plate_type(settings);

    let has_bed_w = opt_f64(printer, &["bedWidth", "bed_width"], 50.0, 1000.0);
    let has_bed_d = opt_f64(printer, &["bedDepth", "bed_depth"], 50.0, 1000.0);
    let has_bed_h = opt_f64(printer, &["bedHeight", "bed_height"], 50.0, 1000.0);
    let mut bed_w = has_bed_w.unwrap_or(256.0);
    let mut bed_d = has_bed_d.unwrap_or(256.0);
    let mut bed_h = has_bed_h.unwrap_or(256.0);
    if let Some((old_w, old_d, old_h, new_w, new_d, new_h)) = spec.fix_dims {
        let dims_missing = has_bed_w.is_none() && has_bed_d.is_none() && has_bed_h.is_none();
        let dims_stale = (bed_w - old_w).abs() < 1e-6
            && (bed_d - old_d).abs() < 1e-6
            && (bed_h - old_h).abs() < 1e-6;
        if dims_missing || dims_stale {
            bed_w = new_w;
            bed_d = new_d;
            bed_h = new_h;
        }
    }
    let nozzle_d = opt_f64(printer, &["nozzleDiameter", "nozzle_diameter"], 0.1, 2.0).unwrap_or(0.4);

    // Collect ALL filaments (fallback to 1 default PLA if missing/empty).
    let raw_filaments: Vec<Value> = settings
        .get("filaments")
        .and_then(Value::as_array)
        .filter(|arr| !arr.is_empty())
        .cloned()
        .unwrap_or_else(|| vec![json!({})]);
    let fil_count = raw_filaments.len();

    let mut fil_type_arr = Vec::with_capacity(fil_count);
    let mut fil_color_arr = Vec::with_capacity(fil_count);
    let mut fil_density_arr = Vec::with_capacity(fil_count);
    let mut fil_diameter_arr = Vec::with_capacity(fil_count);
    let mut fil_cost_arr = Vec::with_capacity(fil_count);
    let mut fil_flow_arr = Vec::with_capacity(fil_count);
    let mut fil_nt_arr = Vec::with_capacity(fil_count);
    let mut fil_ntf_arr = Vec::with_capacity(fil_count);
    let mut fil_cool_arr = Vec::with_capacity(fil_count);
    let mut fil_cool_f_arr = Vec::with_capacity(fil_count);
    let mut fil_eng_arr = Vec::with_capacity(fil_count);
    let mut fil_eng_f_arr = Vec::with_capacity(fil_count);
    let mut fil_hot_arr = Vec::with_capacity(fil_count);
    let mut fil_hot_f_arr = Vec::with_capacity(fil_count);
    let mut fil_tex_arr = Vec::with_capacity(fil_count);
    let mut fil_tex_f_arr = Vec::with_capacity(fil_count);
    let mut fil_chamber_arr = Vec::with_capacity(fil_count);
    let mut fil_fan_min_arr = Vec::with_capacity(fil_count);
    let mut fil_fan_max_arr = Vec::with_capacity(fil_count);
    let mut fil_close_fan_arr = Vec::with_capacity(fil_count);
    let mut fil_overhang_fan_arr = Vec::with_capacity(fil_count);
    let mut fil_overhang_thr_arr = Vec::with_capacity(fil_count);
    let mut fil_slow_time_arr = Vec::with_capacity(fil_count);
    let mut fil_slow_min_arr = Vec::with_capacity(fil_count);
    let mut fil_mvs_arr = Vec::with_capacity(fil_count);
    let mut fil_pa_arr = Vec::with_capacity(fil_count);
    let mut fil_pa_en_arr = Vec::with_capacity(fil_count);
    let mut fil_retract_len_arr = Vec::with_capacity(fil_count);
    let mut fil_retract_spd_arr = Vec::with_capacity(fil_count);
    let mut fil_zhop_arr = Vec::with_capacity(fil_count);

    let mut has_close_fan = false;
    let mut has_overhang_fan = false;
    let mut has_overhang_thr = false;
    let mut has_slow_time = false;
    let mut has_slow_min = false;
    let mut has_mvs = false;
    let mut has_pa = false;
    let mut has_retract_len = false;
    let mut has_retract_spd = false;
    let mut has_zhop = false;
    let mut has_fan_min = false;
    let mut has_fan_max = false;

    let mut first_nt = "220".to_string();
    let mut first_ntf = "220".to_string();
    let mut first_bt = "60".to_string();
    let mut first_btf = "60".to_string();
    let mut first_ct = "0".to_string();
    let mut first_type = "PLA".to_string();

    for (idx, fil_val) in raw_filaments.iter().enumerate() {
        let f = Some(fil_val);
        let f_type = opt_str(f, &["material", "filament_type"])
            .filter(|s| s.len() <= 32 && !s.contains(['\r', '\n', '{', '}', '[', ']']))
            .unwrap_or("PLA");
        let f_color = sanitize_hex_color(opt_str(f, &["color", "filament_colour"]));
        let f_density = opt_f64(f, &["densityGcm3", "filament_density"], 0.1, 20.0).unwrap_or(1.24);
        let f_diam = opt_f64(f, &["diameterMm", "filament_diameter"], 0.5, 5.0).unwrap_or(1.75);
        let f_cost = opt_f64(f, &["costPerKg", "filament_cost"], 0.0, 10000.0).unwrap_or(20.0);
        let f_flow = opt_f64(f, &["flowRatio", "filament_flow_ratio"], 0.5, 2.0).unwrap_or(0.98);
        let f_nt = opt_f64(f, &["nozzleTemp", "nozzle_temperature"], 150.0, 400.0).unwrap_or(220.0);
        let f_ntf = opt_f64(
            f,
            &["nozzleTempFirstLayer", "nozzle_temperature_initial_layer"],
            150.0,
            400.0,
        )
        .unwrap_or(f_nt);
        let f_bt = opt_f64(f, &["bedTemp", "bed_temp"], 0.0, 150.0).unwrap_or(60.0);
        let f_btf = opt_f64(f, &["bedTempFirstLayer", "bed_temp_initial_layer"], 0.0, 150.0)
            .unwrap_or(f_bt);
        let f_ct = opt_f64(f, &["chamberTemp", "chamber_temperature"], 0.0, 150.0).unwrap_or(0.0);

        let cool_explicit = opt_f64(f, &["coolPlateTemp", "cool_plate_temp"], 0.0, 150.0);
        let cool_f_explicit = opt_f64(
            f,
            &["coolPlateTempFirstLayer", "cool_plate_temp_initial_layer"],
            0.0,
            150.0,
        )
        .or(cool_explicit);
        let eng_explicit = opt_f64(f, &["engPlateTemp", "eng_plate_temp"], 0.0, 150.0);
        let eng_f_explicit = opt_f64(
            f,
            &["engPlateTempFirstLayer", "eng_plate_temp_initial_layer"],
            0.0,
            150.0,
        )
        .or(eng_explicit);
        let hot_explicit = opt_f64(f, &["hotPlateTemp", "hot_plate_temp"], 0.0, 150.0);
        let hot_f_explicit = opt_f64(
            f,
            &["hotPlateTempFirstLayer", "hot_plate_temp_initial_layer"],
            0.0,
            150.0,
        )
        .or(hot_explicit);
        let tex_explicit = opt_f64(f, &["texturedPlateTemp", "textured_plate_temp"], 0.0, 150.0);
        let tex_f_explicit = opt_f64(
            f,
            &[
                "texturedPlateTempFirstLayer",
                "textured_plate_temp_initial_layer",
            ],
            0.0,
            150.0,
        )
        .or(tex_explicit);

        let (cool_t, cool_ft) = match plate_kind {
            BedPlateKind::CoolPlate => (cool_explicit.unwrap_or(f_bt), cool_f_explicit.unwrap_or(f_btf)),
            _ => (cool_explicit.unwrap_or(0.0), cool_f_explicit.unwrap_or(0.0)),
        };
        let (eng_t, eng_ft) = match plate_kind {
            BedPlateKind::EngineeringPlate => {
                (eng_explicit.unwrap_or(f_bt), eng_f_explicit.unwrap_or(f_btf))
            }
            _ => (eng_explicit.unwrap_or(0.0), eng_f_explicit.unwrap_or(0.0)),
        };
        let (hot_t, hot_ft) = match plate_kind {
            BedPlateKind::HotPlate => (hot_explicit.unwrap_or(f_bt), hot_f_explicit.unwrap_or(f_btf)),
            _ => (hot_explicit.unwrap_or(0.0), hot_f_explicit.unwrap_or(0.0)),
        };
        let (tex_t, tex_ft) = match plate_kind {
            BedPlateKind::TexturedPlate => {
                (tex_explicit.unwrap_or(f_bt), tex_f_explicit.unwrap_or(f_btf))
            }
            _ => (tex_explicit.unwrap_or(0.0), tex_f_explicit.unwrap_or(0.0)),
        };

        let fan_min = opt_f64(f, &["fanMinPct", "fan_min_speed"], 0.0, 100.0);
        if fan_min.is_some() {
            has_fan_min = true;
        }
        let fan_max = opt_f64(f, &["fanMaxPct", "fan_max_speed"], 0.0, 100.0);
        if fan_max.is_some() {
            has_fan_max = true;
        }
        let close_fan = opt_f64(
            f,
            &["closeFanFirstLayers", "close_fan_the_first_x_layers"],
            0.0,
            20.0,
        );
        if close_fan.is_some() {
            has_close_fan = true;
        }
        let ov_fan = opt_f64(f, &["overhangFanSpeed", "overhang_fan_speed"], 0.0, 100.0);
        if ov_fan.is_some() {
            has_overhang_fan = true;
        }
        let ov_thr = opt_f64(
            f,
            &["overhangFanThreshold", "overhang_fan_threshold"],
            0.0,
            100.0,
        );
        if ov_thr.is_some() {
            has_overhang_thr = true;
        }
        let slow_time = opt_f64(
            f,
            &["slowDownLayerTime", "slow_down_layer_time"],
            0.0,
            60.0,
        );
        if slow_time.is_some() {
            has_slow_time = true;
        }
        let slow_min = opt_f64(f, &["slowDownMinSpeed", "slow_down_min_speed"], 0.0, 300.0);
        if slow_min.is_some() {
            has_slow_min = true;
        }
        let mvs = opt_f64(
            f,
            &[
                "maxVolumetricSpeed",
                "maxVolumetricSpeedMm3S",
                "filament_max_volumetric_speed",
            ],
            0.5,
            100.0,
        );
        if mvs.is_some() {
            has_mvs = true;
        }
        let pa = opt_f64(f, &["pressureAdvance", "pressure_advance"], 0.0, 2.0);
        let pa_en_explicit = opt_bool(f, &["enablePressureAdvance", "enable_pressure_advance"]);
        if pa.is_some() || pa_en_explicit.is_some() {
            has_pa = true;
        }
        let pa_val = pa.unwrap_or(0.0);
        let pa_enabled = pa_en_explicit.unwrap_or(pa_val > 0.0);

        let ret_len = opt_f64(f, &["retractionMm", "filament_retraction_length"], 0.0, 15.0);
        if ret_len.is_some() {
            has_retract_len = true;
        }
        let ret_spd = opt_f64(
            f,
            &["retractionSpeedMmS", "filament_retraction_speed"],
            1.0,
            200.0,
        );
        if ret_spd.is_some() {
            has_retract_spd = true;
        }
        let zhop = opt_f64(f, &["zHopMm", "filament_z_hop"], 0.0, 5.0);
        if zhop.is_some() {
            has_zhop = true;
        }

        if idx == 0 {
            first_nt = format_num(f_nt);
            first_ntf = format_num(f_ntf);
            first_bt = format_num(f_bt);
            first_btf = format_num(f_btf);
            first_ct = format_num(f_ct);
            first_type = f_type.to_string();
        }

        fil_type_arr.push(f_type.to_string());
        fil_color_arr.push(f_color);
        fil_density_arr.push(format_num(f_density));
        fil_diameter_arr.push(format_num(f_diam));
        fil_cost_arr.push(format_num(f_cost));
        fil_flow_arr.push(format_num(f_flow));
        fil_nt_arr.push(format_num(f_nt));
        fil_ntf_arr.push(format_num(f_ntf));
        fil_cool_arr.push(format_num(cool_t));
        fil_cool_f_arr.push(format_num(cool_ft));
        fil_eng_arr.push(format_num(eng_t));
        fil_eng_f_arr.push(format_num(eng_ft));
        fil_hot_arr.push(format_num(hot_t));
        fil_hot_f_arr.push(format_num(hot_ft));
        fil_tex_arr.push(format_num(tex_t));
        fil_tex_f_arr.push(format_num(tex_ft));
        fil_chamber_arr.push(format_num(f_ct));
        fil_fan_min_arr.push(format_num(fan_min.unwrap_or(80.0)));
        fil_fan_max_arr.push(format_num(fan_max.unwrap_or(100.0)));
        fil_close_fan_arr.push(format_num(close_fan.unwrap_or(1.0).round()));
        fil_overhang_fan_arr.push(format_num(ov_fan.unwrap_or(100.0)));
        fil_overhang_thr_arr.push(format!("{}%", format_num(ov_thr.unwrap_or(50.0))));
        fil_slow_time_arr.push(format_num(slow_time.unwrap_or(6.0)));
        fil_slow_min_arr.push(format_num(slow_min.unwrap_or(20.0)));
        fil_mvs_arr.push(format_num(mvs.unwrap_or(12.0)));
        fil_pa_arr.push(format_num(pa_val));
        fil_pa_en_arr.push(if pa_enabled { "1" } else { "0" }.to_string());
        fil_retract_len_arr.push(format_num(ret_len.unwrap_or(0.8)));
        fil_retract_spd_arr.push(format_num(ret_spd.unwrap_or(30.0)));
        fil_zhop_arr.push(format_num(zhop.unwrap_or(0.4)));
    }

    let bw = format_num(bed_w);
    let bd = format_num(bed_d);
    let bh = format_num(bed_h);

    let layer_change_raw_opt = printer
        .and_then(|p| p.get("layerChangeGcode").or_else(|| p.get("layer_change_gcode")))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 4096);

    // OrcaSlicer enforces opposite `G92 E0` rules depending on extruder addressing:
    // - Relative E on non-Klipper flavors (e.g. Bambu `marlin`, generic `marlin`/`marlin2`)
    //   REQUIRES `G92 E0` in `layer_change_gcode` (otherwise CLI exits -51).
    // - Absolute E (`use_relative_e_distances = "0"`, e.g. Flashforge AD3/AD4/G2S)
    //   FORBIDS `G92 E0` in `layer_change_gcode` (otherwise CLI exits -51).
    // - Klipper accepts either form.
    let requires_g92_e0 = spec.relative_e && spec.gcode_flavor != "klipper";
    let (layer_change_gcode, needs_layer_translate) = match layer_change_raw_opt {
        Some(custom) => {
            if !spec.relative_e {
                let stripped = strip_g92_e0_lines(custom);
                if stripped.is_empty() {
                    (";BEFORE_LAYER_CHANGE\n;[layer_z]".to_string(), false)
                } else {
                    (stripped, true)
                }
            } else if requires_g92_e0 && !contains_g92_e0(custom) {
                (format!("G92 E0\n{}", custom), true)
            } else {
                (custom.to_string(), true)
            }
        }
        None => {
            if spec.brand == "bambulab" {
                if requires_g92_e0 {
                    ("G92 E0\nM73 L{layer_num+1}\nM991 S0 P{layer_num}".to_string(), false)
                } else {
                    ("M73 L{layer_num+1}\nM991 S0 P{layer_num}".to_string(), false)
                }
            } else if spec.gcode_flavor == "klipper" {
                (";AFTER_LAYER_CHANGE\n;[layer_z]".to_string(), false)
            } else if requires_g92_e0 {
                ("G92 E0\n;BEFORE_LAYER_CHANGE\n;[layer_z]".to_string(), false)
            } else {
                (";BEFORE_LAYER_CHANGE\n;[layer_z]".to_string(), false)
            }
        }
    };
    let origin_center = printer
        .and_then(|p| p.get("origin"))
        .and_then(Value::as_str)
        .map(|s| s.trim().eq_ignore_ascii_case("center"))
        .unwrap_or(spec.origin_center);
    let printable_area = if origin_center {
        let hw = format_num(bed_w * 0.5);
        let hd = format_num(bed_d * 0.5);
        json!([
            format!("-{}x-{}", hw, hd),
            format!("{}x-{}", hw, hd),
            format!("{}x{}", hw, hd),
            format!("-{}x{}", hw, hd)
        ])
    } else {
        json!([
            "0x0",
            format!("{}x0", bw),
            format!("{}x{}", bw, bd),
            format!("0x{}", bd)
        ])
    };
    let before_layer_change_raw = if (spec.gcode_flavor == "klipper" || spec.brand == "bambulab")
        && !layer_change_gcode.contains(";BEFORE_LAYER_CHANGE")
    {
        Some(";BEFORE_LAYER_CHANGE\n;[layer_z]")
    } else {
        None
    };

    let machine_start_gcode_raw = printer
        .and_then(|p| p.get("startGcode").or_else(|| p.get("machine_start_gcode")))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 16384)
        .unwrap_or("G28\nG92 E0");
    let machine_end_gcode_raw = printer
        .and_then(|p| p.get("endGcode").or_else(|| p.get("machine_end_gcode")))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 16384)
        .unwrap_or("M104 S0\nM140 S0");

    let pei_z = if plate_kind == BedPlateKind::TexturedPlate {
        format_num(
            opt_f64(
                printer,
                &["texturedPeiZOffsetMm", "textured_pei_z_offset_mm"],
                -0.5,
                0.5,
            )
            .unwrap_or(0.0),
        )
    } else {
        "0".to_string()
    };

    let layer_change_gcode = if needs_layer_translate {
        translate_gcode_for_orca(
            &layer_change_gcode,
            &first_nt,
            &first_ntf,
            &first_bt,
            &first_btf,
            &first_ct,
            &bw,
            &bd,
            &bh,
            &first_type,
            &pei_z,
        )
    } else {
        layer_change_gcode
    };
    let machine_start_gcode = translate_gcode_for_orca(
        machine_start_gcode_raw,
        &first_nt,
        &first_ntf,
        &first_bt,
        &first_btf,
        &first_ct,
        &bw,
        &bd,
        &bh,
        &first_type,
        &pei_z,
    );
    let machine_end_gcode = translate_gcode_for_orca(
        machine_end_gcode_raw,
        &first_nt,
        &first_ntf,
        &first_bt,
        &first_btf,
        &first_ct,
        &bw,
        &bd,
        &bh,
        &first_type,
        &pei_z,
    );

    let mut machine_map = serde_json::Map::new();
    machine_map.insert("type".into(), json!("machine"));
    machine_map.insert("name".into(), json!("InfoFlow Machine"));
    machine_map.insert("from".into(), json!("User"));
    machine_map.insert("printable_area".into(), printable_area);
    machine_map.insert("printable_height".into(), json!(bh));
    machine_map.insert("nozzle_diameter".into(), json!([format_num(nozzle_d)]));
    machine_map.insert("gcode_flavor".into(), json!(spec.gcode_flavor));
    machine_map.insert(
        "use_relative_e_distances".into(),
        json!(if spec.relative_e { "1" } else { "0" }),
    );
    if let Some(before) = before_layer_change_raw {
        machine_map.insert("before_layer_change_gcode".into(), json!(before));
    }
    machine_map.insert("layer_change_gcode".into(), json!(layer_change_gcode));
    machine_map.insert("machine_start_gcode".into(), json!(machine_start_gcode));
    machine_map.insert("machine_end_gcode".into(), json!(machine_end_gcode));
    if let Some(thumbs) = spec.thumbnails {
        machine_map.insert("thumbnails".into(), json!(thumbs));
    }
    if let Some(fmt) = spec.thumbnails_format {
        machine_map.insert("thumbnails_format".into(), json!(fmt));
    }
    if spec.exclude_object {
        machine_map.insert("exclude_object".into(), json!("1"));
    }
    if spec.single_extruder_multi_material {
        machine_map.insert("single_extruder_multi_material".into(), json!("1"));
    }
    if let Some(excl) = spec.bed_exclude_area {
        machine_map.insert("bed_exclude_area".into(), json!(excl));
    }
    if let Some(max_xy) = spec.max_accel_xy {
        let s = format_num(max_xy);
        machine_map.insert("machine_max_acceleration_x".into(), json!([s, s]));
        machine_map.insert("machine_max_acceleration_y".into(), json!([s, s]));
    }
    if let Some(max_trv) = spec.max_accel_travel {
        let s = format_num(max_trv);
        machine_map.insert("machine_max_acceleration_travel".into(), json!([s, s]));
    }
    if let Some(cap) = spec.safe_accel_cap {
        let s = format_num(cap);
        machine_map.insert("machine_max_acceleration_x".into(), json!([s, s]));
        machine_map.insert("machine_max_acceleration_y".into(), json!([s, s]));
        machine_map.insert("machine_max_acceleration_travel".into(), json!([s, s]));
    }
    let machine_profile = Value::Object(machine_map);

    // --- Process profile ---
    let proc_cfg = settings.get("process");
    let quality = proc_cfg.and_then(|p| p.get("quality"));
    let strength = proc_cfg.and_then(|p| p.get("strength"));
    let speed = proc_cfg.and_then(|p| p.get("speed"));
    let accel = proc_cfg.and_then(|p| p.get("accel"));
    let support = proc_cfg.and_then(|p| p.get("support"));
    let others = proc_cfg.and_then(|p| p.get("others"));

    let layer_height = opt_f64(quality, &["layerHeight", "layer_height"], 0.04, 1.2)
        .or_else(|| opt_f64(proc_cfg, &["layer_height"], 0.04, 1.2))
        .unwrap_or(0.2);
    let first_layer_height = opt_f64(
        quality,
        &["firstLayerHeight", "initial_layer_print_height"],
        0.04,
        1.2,
    )
    .or_else(|| opt_f64(proc_cfg, &["initial_layer_print_height"], 0.04, 1.2))
    .unwrap_or(layer_height);
    let infill_pct = opt_f64(
        strength,
        &["infillDensityPct", "sparse_infill_density"],
        0.0,
        100.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["sparse_infill_density"], 0.0, 100.0))
    .unwrap_or(15.0);
    let wall_loops = opt_f64(strength, &["wallLoops", "wall_loops"], 1.0, 20.0)
        .or_else(|| opt_f64(proc_cfg, &["wall_loops"], 1.0, 20.0))
        .map(|v| v.round() as u32)
        .unwrap_or(2);
    let top_shell_layers = opt_f64(strength, &["topShellLayers", "top_shell_layers"], 0.0, 30.0)
        .or_else(|| opt_f64(proc_cfg, &["top_shell_layers"], 0.0, 30.0))
        .map(|v| v.round() as u32);
    let bottom_shell_layers = opt_f64(
        strength,
        &["bottomShellLayers", "bottom_shell_layers"],
        0.0,
        30.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["bottom_shell_layers"], 0.0, 30.0))
    .map(|v| v.round() as u32);

    let mut process_map = serde_json::Map::new();
    process_map.insert("type".into(), json!("process"));
    process_map.insert("name".into(), json!("InfoFlow Process"));
    process_map.insert("from".into(), json!("User"));
    process_map.insert(
        "curr_bed_type".into(),
        json!(plate_kind.orca_curr_bed_type()),
    );
    process_map.insert("layer_height".into(), json!(format_num(layer_height)));
    process_map.insert(
        "initial_layer_print_height".into(),
        json!(format_num(first_layer_height)),
    );

    // Line widths
    for (out_key, keys) in [
        ("line_width", &["lineWidth", "line_width"][..]),
        (
            "outer_wall_line_width",
            &["outerWallLineWidth", "outer_wall_line_width"][..],
        ),
        (
            "inner_wall_line_width",
            &["innerWallLineWidth", "inner_wall_line_width"][..],
        ),
        (
            "initial_layer_line_width",
            &["initialLayerLineWidth", "initial_layer_line_width"][..],
        ),
        (
            "sparse_infill_line_width",
            &["sparseInfillLineWidth", "infillLineWidth", "sparse_infill_line_width"][..],
        ),
        (
            "top_surface_line_width",
            &["topSurfaceLineWidth", "top_surface_line_width"][..],
        ),
    ] {
        if let Some(v) = opt_f64(quality, keys, 0.1, 3.0)
            .or_else(|| opt_f64(proc_cfg, &[out_key], 0.1, 3.0))
        {
            process_map.insert(out_key.into(), json!(format_num(v)));
        }
    }

    // Quality misc
    if let Some(seam) = opt_str(quality, &["seamPosition", "seam_position"])
        .or_else(|| opt_str(proc_cfg, &["seam_position"]))
    {
        let mapped = match seam.to_ascii_lowercase().as_str() {
            "aligned" | "back" | "nearest" | "random" => seam.to_ascii_lowercase(),
            _ => "aligned".to_string(),
        };
        process_map.insert("seam_position".into(), json!(mapped));
    }
    if let Some(ef) = opt_f64(
        quality,
        &["elephantFootCompensation", "elefant_foot_compensation"],
        0.0,
        2.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["elefant_foot_compensation"], 0.0, 2.0))
    {
        process_map.insert("elefant_foot_compensation".into(), json!(format_num(ef)));
    }
    if let Some(arc) = opt_bool(quality, &["enableArcFitting", "enable_arc_fitting"])
        .or_else(|| opt_bool(proc_cfg, &["enable_arc_fitting"]))
    {
        process_map.insert(
            "enable_arc_fitting".into(),
            json!(if arc { "1" } else { "0" }),
        );
    }

    // Strength
    process_map.insert(
        "sparse_infill_density".into(),
        json!(format!("{}%", format_num(infill_pct))),
    );
    process_map.insert("wall_loops".into(), json!(wall_loops.to_string()));
    if let Some(order) = opt_str(strength, &["wallOrder", "wallSequence", "wall_sequence"])
        .or_else(|| opt_str(proc_cfg, &["wall_sequence"]))
    {
        let mapped = match order.to_ascii_lowercase().replace('-', "_").as_str() {
            "inner_first" | "inner wall/outer wall" => Some("inner wall/outer wall"),
            "outer_first" | "outer wall/inner wall" => Some("outer wall/inner wall"),
            "inner_outer_inner" | "inner_outer_inner_wall" | "inner-outer-inner wall" => {
                Some("inner-outer-inner wall")
            }
            _ => None,
        };
        if let Some(ws) = mapped {
            process_map.insert("wall_sequence".into(), json!(ws));
        }
    }
    if let Some(pattern) = opt_str(strength, &["infillPattern", "sparse_infill_pattern"])
        .or_else(|| opt_str(proc_cfg, &["sparse_infill_pattern"]))
    {
        let p_low = pattern.to_ascii_lowercase();
        let valid = matches!(
            p_low.as_str(),
            "grid"
                | "rectilinear"
                | "alignedrectilinear"
                | "gyroid"
                | "honeycomb"
                | "3dhoneycomb"
                | "lightning"
                | "cubic"
                | "crosshatch"
                | "monotonic"
                | "monotonicline"
                | "concentric"
                | "hilbertcurve"
                | "archimedeanchords"
        );
        if valid {
            process_map.insert("sparse_infill_pattern".into(), json!(p_low));
        }
    }
    if let Some(top) = top_shell_layers {
        process_map.insert("top_shell_layers".into(), json!(top.to_string()));
    }
    if let Some(bot) = bottom_shell_layers {
        process_map.insert("bottom_shell_layers".into(), json!(bot.to_string()));
    }

    // Speeds
    for (out_key, keys) in [
        ("outer_wall_speed", &["outerWallMmS", "outerWall", "outer_wall_speed"][..]),
        ("inner_wall_speed", &["innerWallMmS", "innerWall", "inner_wall_speed"][..]),
        ("sparse_infill_speed", &["infillMmS", "infill", "sparse_infill_speed"][..]),
        (
            "internal_solid_infill_speed",
            &["solidInfillMmS", "solidInfill", "topBottomMmS", "internal_solid_infill_speed"][..],
        ),
        (
            "top_surface_speed",
            &["topSurfaceMmS", "topSurface", "topBottomMmS", "top_surface_speed"][..],
        ),
        (
            "initial_layer_speed",
            &["firstLayerMmS", "initialLayerMmS", "initialLayer", "initial_layer_speed"][..],
        ),
        ("travel_speed", &["travelMmS", "travel", "travel_speed"][..]),
        ("bridge_speed", &["bridgeMmS", "bridge", "bridge_speed"][..]),
        ("support_speed", &["supportMmS", "support", "support_speed"][..]),
        (
            "overhang_1_4_speed",
            &["overhang1_4MmS", "overhang_1_4", "overhang_1_4_speed"][..],
        ),
        (
            "overhang_2_4_speed",
            &["overhang2_4MmS", "overhang_2_4", "overhang_2_4_speed"][..],
        ),
        (
            "overhang_3_4_speed",
            &["overhang3_4MmS", "overhang_3_4", "overhang_3_4_speed"][..],
        ),
        (
            "overhang_4_4_speed",
            &["overhang4_4MmS", "overhang_4_4", "overhang_4_4_speed"][..],
        ),
    ] {
        let min_spd = if out_key.starts_with("overhang_") { 0.0 } else { 1.0 };
        if let Some(v) = opt_f64(speed, keys, min_spd, 2000.0)
            .or_else(|| opt_f64(proc_cfg, &[out_key], min_spd, 2000.0))
        {
            process_map.insert(out_key.into(), json!(format_num(v)));
        }
    }

    // Accelerations (clamped to cli_safe_acceleration_* for Bambu A1 / A1 mini)
    let default_accel = opt_f64(accel, &["defaultMmS2", "default", "default_acceleration"], 100.0, 50000.0)
        .or_else(|| opt_f64(speed, &["defaultAccelMmS2", "default_acceleration"], 100.0, 50000.0))
        .or_else(|| opt_f64(proc_cfg, &["default_acceleration"], 100.0, 50000.0))
        .or(spec.safe_accel_cap);
    if let Some(v) = default_accel {
        process_map.insert(
            "default_acceleration".into(),
            json!(format_num(clamp_accel_value(v, spec.safe_accel_cap))),
        );
    }
    for (out_key, keys) in [
        (
            "outer_wall_acceleration",
            &["outerWallMmS2", "outerWall", "outer_wall", "outer_wall_acceleration"][..],
        ),
        (
            "top_surface_acceleration",
            &["topSurfaceMmS2", "topSurface", "top_surface", "top_surface_acceleration"][..],
        ),
        (
            "initial_layer_acceleration",
            &["initialLayerMmS2", "initialLayer", "initial_layer", "initial_layer_acceleration"][..],
        ),
        (
            "travel_acceleration",
            &["travelMmS2", "travel", "travel_acceleration"][..],
        ),
    ] {
        let raw = opt_f64(accel, keys, 100.0, 50000.0)
            .or_else(|| opt_f64(proc_cfg, &[out_key], 100.0, 50000.0));
        let final_val = match (raw, out_key, spec.safe_accel_cap) {
            (Some(v), _, cap) => Some(clamp_accel_value(v, cap)),
            (None, "travel_acceleration", Some(cap)) => Some(cap),
            _ => None,
        };
        if let Some(v) = final_val {
            process_map.insert(out_key.into(), json!(format_num(v)));
        }
    }

    // Support
    let support_enabled = opt_bool(support, &["enabled", "enable_support"])
        .or_else(|| opt_bool(proc_cfg, &["enable_support"]))
        .unwrap_or(false);
    let support_type_raw = opt_str(support, &["type", "support_type"])
        .or_else(|| opt_str(proc_cfg, &["support_type"]))
        .unwrap_or("normal");
    let support_type = match support_type_raw.to_ascii_lowercase().as_str() {
        "tree" | "tree(auto)" => "tree(auto)",
        "tree(manual)" => "tree(manual)",
        "normal(manual)" => "normal(manual)",
        _ => "normal(auto)",
    };
    process_map.insert(
        "enable_support".into(),
        json!(if support_enabled { "1" } else { "0" }),
    );
    process_map.insert("support_type".into(), json!(support_type));
    if let Some(style) = opt_str(support, &["style", "support_style"])
        .or_else(|| opt_str(proc_cfg, &["support_style"]))
    {
        let s_low = style.to_ascii_lowercase();
        if matches!(
            s_low.as_str(),
            "default" | "grid" | "snug" | "organic" | "tree_slim" | "tree_strong" | "tree_hybrid"
        ) {
            process_map.insert("support_style".into(), json!(s_low));
        }
    }
    if let Some(v) = opt_f64(
        support,
        &["overhangAngleDeg", "thresholdAngle", "support_threshold_angle"],
        1.0,
        89.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["support_threshold_angle"], 1.0, 89.0))
    {
        process_map.insert("support_threshold_angle".into(), json!(format_num(v.round())));
    }
    if let Some(v) = opt_f64(
        support,
        &["zGapMm", "topZDistance", "support_top_z_distance"],
        0.0,
        2.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["support_top_z_distance"], 0.0, 2.0))
    {
        process_map.insert("support_top_z_distance".into(), json!(format_num(v)));
    }
    if let Some(v) = opt_f64(
        support,
        &[
            "interfaceLayers",
            "interfaceTopLayers",
            "support_interface_top_layers",
        ],
        0.0,
        10.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["support_interface_top_layers"], 0.0, 10.0))
    {
        process_map.insert(
            "support_interface_top_layers".into(),
            json!(format_num(v.round())),
        );
    }
    if let Some(v) = opt_f64(
        support,
        &["xyGapMm", "xyDistance", "support_object_xy_distance"],
        0.0,
        5.0,
    )
    .or_else(|| opt_f64(proc_cfg, &["support_object_xy_distance"], 0.0, 5.0))
    {
        process_map.insert("support_object_xy_distance".into(), json!(format_num(v)));
    }

    // Others: adhesion (strictly gated by mode so stale inactive UI fields never leak),
    // z-hop, wipe, prime tower, flush matrix.
    let valid_brim_type = |raw: &str| -> Option<String> {
        let b_low = raw.to_ascii_lowercase();
        matches!(
            b_low.as_str(),
            "no_brim" | "outer_only" | "inner_only" | "outer_and_inner" | "auto_brim" | "brim_ears"
        )
        .then_some(b_low)
    };
    let adh_mode = opt_str(others, &["adhesion"]).map(|s| s.to_ascii_lowercase());
    let others_brim_type = opt_str(others, &["brimType", "brim_type"]).and_then(valid_brim_type);
    let proc_brim_type = opt_str(proc_cfg, &["brim_type"]).and_then(valid_brim_type);
    let others_brim_w = opt_f64(others, &["brimWidthMm", "brim_width"], 0.0, 50.0);
    let proc_brim_w = opt_f64(proc_cfg, &["brim_width"], 0.0, 50.0);
    let others_skirt_loops = opt_f64(others, &["skirtLoops", "skirt_loops"], 0.0, 20.0);
    let proc_skirt_loops = opt_f64(proc_cfg, &["skirt_loops"], 0.0, 20.0);
    let others_skirt_dist = opt_f64(others, &["skirtDistanceMm", "skirt_distance"], 0.0, 50.0);
    let proc_skirt_dist = opt_f64(proc_cfg, &["skirt_distance"], 0.0, 50.0);
    let others_raft_layers = opt_f64(others, &["raftLayers", "raft_layers"], 0.0, 20.0);
    let proc_raft_layers = opt_f64(proc_cfg, &["raft_layers"], 0.0, 20.0);

    match adh_mode.as_deref() {
        Some("none") => {
            process_map.insert("brim_type".into(), json!("no_brim"));
            process_map.insert("brim_width".into(), json!("0"));
            process_map.insert("skirt_loops".into(), json!("0"));
            process_map.insert("raft_layers".into(), json!("0"));
        }
        Some("skirt") => {
            let loops = others_skirt_loops
                .or(proc_skirt_loops)
                .map(|v| v.round().max(0.0))
                .unwrap_or(0.0);
            process_map.insert("brim_type".into(), json!("no_brim"));
            process_map.insert("brim_width".into(), json!("0"));
            process_map.insert("raft_layers".into(), json!("0"));
            process_map.insert("skirt_loops".into(), json!(format_num(loops)));
            if loops > 0.0 {
                if let Some(d) = others_skirt_dist.or(proc_skirt_dist) {
                    process_map.insert("skirt_distance".into(), json!(format_num(d)));
                }
            }
        }
        Some("brim") => {
            let bt = others_brim_type
                .or(proc_brim_type)
                .unwrap_or_else(|| "outer_only".to_string());
            let bw = others_brim_w.or(proc_brim_w).unwrap_or(5.0);
            process_map.insert("brim_type".into(), json!(bt));
            process_map.insert("brim_width".into(), json!(format_num(bw)));
            process_map.insert("skirt_loops".into(), json!("0"));
            process_map.insert("raft_layers".into(), json!("0"));
        }
        Some("raft") => {
            let layers = others_raft_layers
                .or(proc_raft_layers)
                .map(|v| v.round().max(0.0))
                .unwrap_or(0.0);
            process_map.insert("brim_type".into(), json!("no_brim"));
            process_map.insert("brim_width".into(), json!("0"));
            process_map.insert("skirt_loops".into(), json!("0"));
            process_map.insert("raft_layers".into(), json!(format_num(layers)));
            if layers > 0.0 {
                process_map.insert("raft_expansion".into(), json!("1.5"));
                process_map.insert("raft_first_layer_expansion".into(), json!("2"));
            }
        }
        _ => {
            // Omitted/unknown adhesion: default explicitly to no_brim/0/0/0 (matching
            // Bambu Studio / Flash Studio) unless caller supplied raw proc_cfg keys directly.
            let bt = proc_brim_type.unwrap_or_else(|| "no_brim".to_string());
            let bw = proc_brim_w.unwrap_or(0.0);
            let loops = proc_skirt_loops.map(|v| v.round().max(0.0)).unwrap_or(0.0);
            let layers = proc_raft_layers.map(|v| v.round().max(0.0)).unwrap_or(0.0);
            process_map.insert("brim_type".into(), json!(bt));
            process_map.insert("brim_width".into(), json!(format_num(bw)));
            process_map.insert("skirt_loops".into(), json!(format_num(loops)));
            if loops > 0.0 {
                if let Some(d) = proc_skirt_dist {
                    process_map.insert("skirt_distance".into(), json!(format_num(d)));
                }
            }
            process_map.insert("raft_layers".into(), json!(format_num(layers)));
            if layers > 0.0 {
                process_map.insert("raft_expansion".into(), json!("1.5"));
                process_map.insert("raft_first_layer_expansion".into(), json!("2"));
            }
        }
    }

    // Vendor-aligned adhesion/support-brim guard defaults (matching Flash Studio / Bambu Studio).
    process_map.insert("brim_object_gap".into(), json!("0.1"));
    process_map.insert("skirt_height".into(), json!("1"));
    process_map.insert("skirt_per_object".into(), json!("1"));
    process_map.insert("tree_support_auto_brim".into(), json!("1"));
    process_map.insert("tree_support_brim_width".into(), json!("3"));
    if let Some(v) = opt_f64(others, &["zHopMm", "z_hop"], 0.0, 5.0)
        .or_else(|| opt_f64(proc_cfg, &["z_hop"], 0.0, 5.0))
    {
        process_map.insert("z_hop".into(), json!(format_num(v)));
    }
    if let Some(zt) = opt_str(others, &["zHopTypes", "zHopType", "z_hop_types"])
        .or_else(|| opt_str(proc_cfg, &["z_hop_types"]))
    {
        let valid = matches!(
            zt,
            "Auto Lift" | "Normal Lift" | "Slope Lift" | "Spiral Lift"
        );
        if valid {
            process_map.insert("z_hop_types".into(), json!([zt]));
        }
    }
    if let Some(w) = opt_bool(others, &["wipe"]).or_else(|| opt_bool(proc_cfg, &["wipe"])) {
        process_map.insert("wipe".into(), json!(if w { "1" } else { "0" }));
    }
    if let Some(wd) = opt_f64(others, &["wipeDistanceMm", "wipe_distance"], 0.0, 20.0)
        .or_else(|| opt_f64(proc_cfg, &["wipe_distance"], 0.0, 20.0))
    {
        process_map.insert("wipe_distance".into(), json!(format_num(wd)));
    }
    if let Some(pt) = opt_bool(others, &["wipeTowerEnabled", "enable_prime_tower"])
        .or_else(|| opt_bool(proc_cfg, &["enable_prime_tower"]))
    {
        process_map.insert(
            "enable_prime_tower".into(),
            json!(if pt { "1" } else { "0" }),
        );
    }
    if let Some(pw) = opt_f64(others, &["wipeTowerWidthMm", "prime_tower_width"], 5.0, 150.0)
        .or_else(|| opt_f64(proc_cfg, &["prime_tower_width"], 5.0, 150.0))
    {
        process_map.insert("prime_tower_width".into(), json!(format_num(pw)));
    }

    // Flush volumes matrix (explicit matrix or N×N diagonal-zero matrix from flushVolumeMm3)
    if let Some(mat) = others
        .and_then(|o| o.get("flushVolumesMatrix").or_else(|| o.get("flush_volumes_matrix")))
        .or_else(|| proc_cfg.and_then(|p| p.get("flush_volumes_matrix")))
        .and_then(Value::as_array)
    {
        let vals: Vec<String> = mat
            .iter()
            .filter_map(|v| {
                v.as_f64()
                    .or_else(|| v.as_str().and_then(|s| s.parse::<f64>().ok()))
            })
            .filter(|v| v.is_finite() && (0.0..=1200.0).contains(v))
            .map(format_num)
            .collect();
        let expected_len = fil_count.max(1) * fil_count.max(1);
        if vals.len() == expected_len {
            process_map.insert("flush_volumes_matrix".into(), json!(vals));
        }
    } else if let Some(flush_v) = opt_f64(others, &["flushVolumeMm3", "flush_volume_mm3"], 0.0, 1200.0)
    {
        let n = fil_count.max(1);
        let mut mat = Vec::with_capacity(n * n);
        let fv_s = format_num(flush_v);
        for i in 0..n {
            for j in 0..n {
                mat.push(if i == j { "0".to_string() } else { fv_s.clone() });
            }
        }
        process_map.insert("flush_volumes_matrix".into(), json!(mat));
    }

    let process_profile = Value::Object(process_map);

    // --- Filament profile (parallel JSON arrays for ALL filaments) ---
    let mut fil_map = serde_json::Map::new();
    fil_map.insert("type".into(), json!("filament"));
    fil_map.insert("name".into(), json!("InfoFlow Filament"));
    fil_map.insert("from".into(), json!("User"));
    fil_map.insert("filament_type".into(), json!(fil_type_arr));
    fil_map.insert("filament_colour".into(), json!(fil_color_arr));
    fil_map.insert("filament_density".into(), json!(fil_density_arr));
    fil_map.insert("filament_diameter".into(), json!(fil_diameter_arr));
    fil_map.insert("filament_cost".into(), json!(fil_cost_arr));
    fil_map.insert("filament_flow_ratio".into(), json!(fil_flow_arr));
    fil_map.insert("nozzle_temperature".into(), json!(fil_nt_arr));
    fil_map.insert("nozzle_temperature_initial_layer".into(), json!(fil_ntf_arr));
    fil_map.insert("cool_plate_temp".into(), json!(fil_cool_arr));
    fil_map.insert("cool_plate_temp_initial_layer".into(), json!(fil_cool_f_arr));
    fil_map.insert("eng_plate_temp".into(), json!(fil_eng_arr));
    fil_map.insert("eng_plate_temp_initial_layer".into(), json!(fil_eng_f_arr));
    fil_map.insert("hot_plate_temp".into(), json!(fil_hot_arr));
    fil_map.insert("hot_plate_temp_initial_layer".into(), json!(fil_hot_f_arr));
    fil_map.insert("textured_plate_temp".into(), json!(fil_tex_arr));
    fil_map.insert(
        "textured_plate_temp_initial_layer".into(),
        json!(fil_tex_f_arr),
    );
    fil_map.insert("chamber_temperature".into(), json!(fil_chamber_arr));
    if has_fan_min {
        fil_map.insert("fan_min_speed".into(), json!(fil_fan_min_arr));
    }
    if has_fan_max {
        fil_map.insert("fan_max_speed".into(), json!(fil_fan_max_arr));
    }
    if has_close_fan {
        fil_map.insert(
            "close_fan_the_first_x_layers".into(),
            json!(fil_close_fan_arr),
        );
    }
    if has_overhang_fan {
        fil_map.insert("overhang_fan_speed".into(), json!(fil_overhang_fan_arr));
    }
    if has_overhang_thr {
        fil_map.insert("overhang_fan_threshold".into(), json!(fil_overhang_thr_arr));
    }
    if has_slow_time {
        fil_map.insert("slow_down_layer_time".into(), json!(fil_slow_time_arr));
    }
    if has_slow_min {
        fil_map.insert("slow_down_min_speed".into(), json!(fil_slow_min_arr));
    }
    if has_mvs {
        fil_map.insert("filament_max_volumetric_speed".into(), json!(fil_mvs_arr));
    }
    if has_pa {
        fil_map.insert("pressure_advance".into(), json!(fil_pa_arr));
        fil_map.insert("enable_pressure_advance".into(), json!(fil_pa_en_arr));
    }
    if has_retract_len {
        fil_map.insert(
            "filament_retraction_length".into(),
            json!(fil_retract_len_arr),
        );
    }
    if has_retract_spd {
        fil_map.insert(
            "filament_retraction_speed".into(),
            json!(fil_retract_spd_arr),
        );
    }
    if has_zhop {
        fil_map.insert("filament_z_hop".into(), json!(fil_zhop_arr));
    }
    let filament_profile = Value::Object(fil_map);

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
        cmd.env_remove("INFOFLOW_AUTH_CODE")
            .stdin(std::process::Stdio::null())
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

/// Resolves whether the CLI should auto-arrange objects on the plate.
/// Defaults to `false` so pre-placed coordinates from InfoFlow are preserved.
pub fn resolve_arrange_flag(req_arrange: Option<bool>, settings: &Value) -> bool {
    req_arrange
        .or_else(|| settings.get("arrange").and_then(Value::as_bool))
        .unwrap_or(false)
}

/// Builds headless slicer CLI arguments, honoring `arrange` without blindly forcing `--arrange 1`.
pub fn build_slice_cli_args(
    machine_json: &Path,
    process_json: &Path,
    filament_json: &Path,
    export_name: &str,
    output_dir: &Path,
    input_path: &Path,
    arrange: bool,
) -> Vec<String> {
    vec![
        "--slice".to_string(),
        "0".to_string(),
        "--arrange".to_string(),
        if arrange { "1" } else { "0" }.to_string(),
        "--load-settings".to_string(),
        format!("{};{}", machine_json.display(), process_json.display()),
        "--load-filaments".to_string(),
        filament_json.display().to_string(),
        "--export-3mf".to_string(),
        export_name.to_string(),
        "--outputdir".to_string(),
        output_dir.display().to_string(),
        input_path.display().to_string(),
    ]
}

fn parse_duration_seconds(raw: &str) -> Option<u64> {
    let mut total: u64 = 0;
    let mut matched = false;
    for tok in raw.split_whitespace() {
        if let Some(num) = tok.strip_suffix('d') {
            total = total.saturating_add(num.parse::<u64>().ok()?.saturating_mul(86400));
            matched = true;
        } else if let Some(num) = tok.strip_suffix('h') {
            total = total.saturating_add(num.parse::<u64>().ok()?.saturating_mul(3600));
            matched = true;
        } else if let Some(num) = tok.strip_suffix('m') {
            total = total.saturating_add(num.parse::<u64>().ok()?.saturating_mul(60));
            matched = true;
        } else if let Some(num) = tok.strip_suffix('s') {
            total = total.saturating_add(num.parse::<u64>().ok()?);
            matched = true;
        }
    }
    matched.then_some(total)
}

fn extract_gcode_comment_stats(text: &str, stats: &mut serde_json::Map<String, Value>) {
    for line in text.lines() {
        let trimmed = line.trim();
        if !trimmed.starts_with(';') {
            continue;
        }
        let body = trimmed.trim_start_matches(';').trim();
        if !stats.contains_key("layerCount") {
            if let Some(rest) = body.strip_prefix("total layer number:") {
                if let Ok(n) = rest.trim().parse::<u64>() {
                    stats.insert("layerCount".into(), json!(n));
                }
            }
        }
        if !stats.contains_key("estimatedSeconds") {
            if let Some(idx) = body.find("estimated printing time") {
                if let Some(eq) = body[idx..].find('=') {
                    if let Some(sec) = parse_duration_seconds(&body[idx + eq + 1..]) {
                        stats.insert("estimatedSeconds".into(), json!(sec));
                    }
                }
            }
        }
        if !stats.contains_key("filamentWeightG") {
            if let Some(rest) = body
                .strip_prefix("total filament used [g] =")
                .or_else(|| body.strip_prefix("filament used [g] ="))
            {
                let sum: f64 = rest
                    .split(',')
                    .filter_map(|p| p.trim().parse::<f64>().ok())
                    .filter(|v| v.is_finite() && *v >= 0.0)
                    .sum();
                if sum > 0.0 {
                    stats.insert("filamentWeightG".into(), json!((sum * 100.0).round() / 100.0));
                }
            }
        }
        if !stats.contains_key("filamentLengthMm") {
            if let Some(rest) = body.strip_prefix("filament used [mm] =") {
                let sum: f64 = rest
                    .split(',')
                    .filter_map(|p| p.trim().parse::<f64>().ok())
                    .filter(|v| v.is_finite() && *v >= 0.0)
                    .sum();
                if sum > 0.0 {
                    stats.insert(
                        "filamentLengthMm".into(),
                        json!((sum * 100.0).round() / 100.0),
                    );
                }
            }
        }
    }
}

fn parse_xml_attr<'a>(fragment: &'a str, attr: &str) -> Option<&'a str> {
    let needle = format!("{}=\"", attr);
    let start = fragment.find(&needle)? + needle.len();
    let end = fragment[start..].find('"')?;
    Some(&fragment[start..start + end])
}

fn extract_slice_info_stats(xml: &str, stats: &mut serde_json::Map<String, Value>) {
    for part in xml.split("<metadata").skip(1) {
        let Some(tag_end) = part.find('>') else {
            continue;
        };
        let attrs = &part[..tag_end];
        let Some(key) = parse_xml_attr(attrs, "key") else {
            continue;
        };
        let Some(val) = parse_xml_attr(attrs, "value") else {
            continue;
        };
        match key {
            "prediction" => {
                if let Ok(sec) = val.trim().parse::<u64>() {
                    stats.insert("estimatedSeconds".into(), json!(sec));
                }
            }
            "weight" => {
                if let Ok(w) = val.trim().parse::<f64>() {
                    if w.is_finite() && w >= 0.0 {
                        stats.insert("filamentWeightG".into(), json!((w * 100.0).round() / 100.0));
                    }
                }
            }
            "length" => {
                if let Ok(l) = val.trim().parse::<f64>() {
                    if l.is_finite() && l >= 0.0 {
                        stats.insert("filamentLengthMm".into(), json!((l * 100.0).round() / 100.0));
                    }
                }
            }
            "layer_count" => {
                if let Ok(n) = val.trim().parse::<u64>() {
                    stats.insert("layerCount".into(), json!(n));
                }
            }
            _ => {}
        }
    }
}

fn parse_slice_output_stats(path: &Path, is_zip: bool) -> serde_json::Map<String, Value> {
    let mut stats = serde_json::Map::new();
    if is_zip {
        let Ok(file) = fs::File::open(path) else {
            return stats;
        };
        let Ok(mut archive) = zip::ZipArchive::new(file) else {
            return stats;
        };
        if let Ok(entry) = archive.by_name("Metadata/slice_info.config") {
            let mut xml = String::new();
            let _ = std::io::Read::read_to_string(
                &mut std::io::Read::take(entry, 128 * 1024),
                &mut xml,
            );
            extract_slice_info_stats(&xml, &mut stats);
        }
        if !stats.contains_key("layerCount")
            || !stats.contains_key("estimatedSeconds")
            || !stats.contains_key("filamentWeightG")
        {
            if let Ok(entry) = archive.by_name("Metadata/plate_1.gcode") {
                let mut head = String::new();
                let _ = std::io::Read::read_to_string(
                    &mut std::io::Read::take(entry, 32 * 1024),
                    &mut head,
                );
                extract_gcode_comment_stats(&head, &mut stats);
            }
        }
    } else {
        use std::io::{Read, Seek, SeekFrom};
        let Ok(mut file) = fs::File::open(path) else {
            return stats;
        };
        let mut head = String::new();
        let _ = Read::by_ref(&mut file)
            .take(32 * 1024)
            .read_to_string(&mut head);
        extract_gcode_comment_stats(&head, &mut stats);
        if let Ok(len) = file.metadata().map(|m| m.len()) {
            if len > 32 * 1024 {
                let seek_pos = len.saturating_sub(16 * 1024);
                if file.seek(SeekFrom::Start(seek_pos)).is_ok() {
                    let mut tail = String::new();
                    let _ = file.take(16 * 1024).read_to_string(&mut tail);
                    extract_gcode_comment_stats(&tail, &mut stats);
                }
            }
        }
    }
    stats
}

fn extract_plate_gcode_from_3mf(archive_path: &Path, output_dir: &Path) -> Option<PathBuf> {
    let file = fs::File::open(archive_path).ok()?;
    let mut archive = zip::ZipArchive::new(file).ok()?;
    let entry_name = if archive.by_name("Metadata/plate_1.gcode").is_ok() {
        "Metadata/plate_1.gcode".to_string()
    } else {
        let mut candidates: Vec<String> = (0..archive.len())
            .filter_map(|i| {
                let name = archive.by_index(i).ok()?.name().to_string();
                (name.starts_with("Metadata/plate_") && name.ends_with(".gcode")).then_some(name)
            })
            .collect();
        candidates.sort();
        candidates.into_iter().next()?
    };
    let mut entry = archive.by_name(&entry_name).ok()?;
    let dest = output_dir.join("plate_1.gcode");
    let mut out = fs::File::create(&dest).ok()?;
    let mut total: u64 = 0;
    let mut buf = [0u8; 64 * 1024];
    loop {
        let n = std::io::Read::read(&mut entry, &mut buf).ok()?;
        if n == 0 {
            break;
        }
        total = total.saturating_add(n as u64);
        if total > MAX_SLICE_BYTES {
            let _ = fs::remove_file(&dest);
            return None;
        }
        if out.write_all(&buf[..n]).is_err() {
            let _ = fs::remove_file(&dest);
            return None;
        }
    }
    (total > 0).then_some(dest)
}

fn find_slice_output(output_dir: &Path, preferred: &Path, prefer_gcode: bool) -> Option<PathBuf> {
    let mut first_3mf: Option<PathBuf> = None;
    let mut fallback_3mf: Option<PathBuf> = None;
    let mut fallback_gcode: Option<PathBuf> = None;

    if preferred.is_file() {
        let pref_name = preferred
            .file_name()
            .and_then(|n| n.to_str())
            .unwrap_or("")
            .to_ascii_lowercase();
        if !prefer_gcode || pref_name.ends_with(".gcode") {
            return Some(preferred.to_path_buf());
        }
        first_3mf = Some(preferred.to_path_buf());
    }

    if let Ok(entries) = fs::read_dir(output_dir) {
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
            if name.ends_with(".gcode") && fallback_gcode.is_none() {
                fallback_gcode = Some(p);
            } else if name.ends_with(".gcode.3mf") && first_3mf.is_none() {
                first_3mf = Some(p);
            } else if name.ends_with(".3mf") && fallback_3mf.is_none() {
                fallback_3mf = Some(p);
            }
        }
    }

    if prefer_gcode {
        if let Some(g) = fallback_gcode {
            return Some(g);
        }
        if let Some(ref z) = first_3mf {
            if let Some(extracted) = extract_plate_gcode_from_3mf(z, output_dir) {
                return Some(extracted);
            }
        }
        return first_3mf.or(fallback_3mf);
    }

    first_3mf.or(fallback_3mf).or(fallback_gcode)
}

async fn upload_slice_output_streaming(
    url: &str,
    node_id: &str,
    node_token: &str,
    file_path: &Path,
    size_bytes: u64,
    filename: &str,
    stats_header: Option<&str>,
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
    if let Some(stats) = stats_header {
        if !stats.is_empty() && stats.len() <= 4096 {
            req = req.header("X-Slice-Stats", stats);
        }
    }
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
    let brand_hint = if !req.brand.trim().is_empty() {
        req.brand.clone()
    } else {
        req.settings
            .get("printer")
            .and_then(|p| p.get("brand"))
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string()
    };
    let model_hint = if !req.model.trim().is_empty() {
        req.model.clone()
    } else {
        req.settings
            .get("printer")
            .and_then(|p| p.get("modelId").or_else(|| p.get("modelCode")))
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string()
    };
    let brand_for_detect = brand_hint.clone();
    let info = tokio::task::spawn_blocking(move || {
        detect_slicer_for_brand(&data_root, &orca_bin_cfg, &brand_for_detect)
    })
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
        match write_orca_profile_files_with_hints(&tmp_dir, &req.settings, &brand_hint, &model_hint)
        {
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
    let arrange = resolve_arrange_flag(req.arrange, &req.settings);
    let cli_args = build_slice_cli_args(
        &machine_json,
        &process_json,
        &filament_json,
        export_name,
        &output_dir,
        &input_path,
        arrange,
    );

    info!(
        slice_id = %req.slice_id,
        engine = %info.engine,
        bin = %info.path,
        file = %safe_name,
        arrange = arrange,
        "starting slicer job"
    );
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

    let machine_spec = resolve_machine_spec(req.settings.get("printer"), &brand_hint, &model_hint);
    let prefer_gcode = req
        .settings
        .get("printer")
        .and_then(|p| p.get("outputFormat").or_else(|| p.get("output_format")))
        .and_then(Value::as_str)
        .map(|s| s.trim().eq_ignore_ascii_case("gcode"))
        .unwrap_or(machine_spec.prefer_gcode);

    let Some(result_path) = find_slice_output(&output_dir, &preferred_out, prefer_gcode) else {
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

    let is_zip = out_ext == ".gcode.3mf";
    let result_path_stats = result_path.clone();
    let mut stats_map = tokio::task::spawn_blocking(move || {
        parse_slice_output_stats(&result_path_stats, is_zip)
    })
    .await
    .unwrap_or_default();
    stats_map.insert("engine".into(), json!(info.engine));
    stats_map.insert("version".into(), json!(info.version));
    stats_map.insert("source".into(), json!("compute"));
    stats_map.insert("filename".into(), json!(out_filename));
    stats_map.insert("bytes".into(), json!(meta.len()));
    let stats_val = Value::Object(stats_map);
    let stats_header = serde_json::to_string(&stats_val).ok();

    if let Err(e) = upload_slice_output_streaming(
        &out_url,
        &cfg.node_id,
        &cfg.node_token,
        &result_path,
        meta.len(),
        &out_filename,
        stats_header.as_deref(),
    )
    .await
    {
        return RpcResponse::err(e);
    }

    RpcResponse::success(stats_val)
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
    fn builds_cli_args_respecting_arrange_flag() {
        let m = Path::new("m.json");
        let p = Path::new("p.json");
        let f = Path::new("f.json");
        let out = Path::new("out");
        let inp = Path::new("in.stl");

        assert!(!resolve_arrange_flag(None, &json!({})));
        assert!(resolve_arrange_flag(Some(true), &json!({ "arrange": false })));
        assert!(!resolve_arrange_flag(Some(false), &json!({ "arrange": true })));
        assert!(resolve_arrange_flag(None, &json!({ "arrange": true })));

        let default_args = build_slice_cli_args(m, p, f, "plate_1.gcode.3mf", out, inp, false);
        let idx = default_args.iter().position(|a| a == "--arrange").unwrap();
        assert_eq!(default_args[idx + 1], "0");

        let arranged_args = build_slice_cli_args(m, p, f, "plate_1.gcode.3mf", out, inp, true);
        let idx2 = arranged_args.iter().position(|a| a == "--arrange").unwrap();
        assert_eq!(arranged_args[idx2 + 1], "1");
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

        assert_eq!(m["layer_change_gcode"], "G92 E0\n; no reset here");
        assert_eq!(m["printable_area"], json!(["0x0", "220x0", "220x220", "0x220"]));
        assert_eq!(m["nozzle_diameter"], json!(["0.6"]));
        assert_eq!(p["layer_height"], "0.24");
        assert_eq!(p["curr_bed_type"], "Textured PEI Plate");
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
        assert_eq!(f["textured_plate_temp_initial_layer"], json!(["85"]));
        assert_eq!(f["hot_plate_temp_initial_layer"], json!(["0"]));
        assert_eq!(f["cool_plate_temp_initial_layer"], json!(["0"]));
        assert_eq!(f["eng_plate_temp_initial_layer"], json!(["0"]));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn maps_flashforge_modern_and_legacy_machine_specs_and_volumes() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-ff-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        // AD5X: klipper, relE 1, 140x110/PNG, exclude_object 1, BEFORE/AFTER_LAYER_CHANGE
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 220, "bedDepth": 220, "bedHeight": 220 } }),
            "flashforge",
            "Ad5x",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "klipper");
        assert_eq!(m["use_relative_e_distances"], "1");
        assert_eq!(m["thumbnails"], "140x110/PNG");
        assert_eq!(m["exclude_object"], "1");
        assert_eq!(m["before_layer_change_gcode"], ";BEFORE_LAYER_CHANGE\n;[layer_z]");
        assert_eq!(m["layer_change_gcode"], ";AFTER_LAYER_CHANGE\n;[layer_z]");

        // Guider 3 Ultra: stale 330x330x600 -> 300x330x600 (center origin)
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 330, "bedDepth": 330, "bedHeight": 600 } }),
            "flashforge",
            "Guider3Ultra",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "klipper");
        assert_eq!(m["printable_area"], json!(["-150x-165", "150x-165", "150x165", "-150x165"]));
        assert_eq!(m["printable_height"], "600");

        // Guider 4 Pro: stale 300x300x350 -> 300x300x300, exclude_object 1
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 300, "bedDepth": 300, "bedHeight": 350 } }),
            "flashforge",
            "Guider4Pro",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "klipper");
        assert_eq!(m["exclude_object"], "1");
        assert_eq!(m["printable_height"], "300");

        // Creator 5: stale 250x250x250 -> 256x256x256
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 250, "bedDepth": 250, "bedHeight": 250 } }),
            "flashforge",
            "Creator5",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "klipper");
        assert_eq!(m["printable_area"], json!(["0x0", "256x0", "256x256", "0x256"]));
        assert_eq!(m["printable_height"], "256");

        // Legacy Adventurer 3: marlin, relE 0, must NOT contain G92 E0
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 150, "bedDepth": 150, "bedHeight": 150, "layerChangeGcode": "G92 E0\n; no reset" } }),
            "flashforge",
            "Adventurer3",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "marlin");
        assert_eq!(m["use_relative_e_distances"], "0");
        assert_eq!(m["layer_change_gcode"], "; no reset");

        // Legacy Adventurer 3 with no layerChangeGcode: must omit G92 E0
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 150, "bedDepth": 150, "bedHeight": 150 } }),
            "flashforge",
            "Adventurer3",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["use_relative_e_distances"], "0");
        assert!(!contains_g92_e0(m["layer_change_gcode"].as_str().unwrap()));

        // Generic marlin2 with relative E: must prepend G92 E0
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "bedWidth": 220, "bedDepth": 220, "bedHeight": 250 } }),
            "",
            "",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "marlin2");
        assert_eq!(m["use_relative_e_distances"], "1");
        assert!(contains_g92_e0(m["layer_change_gcode"].as_str().unwrap()));

        // Generic marlin2 with absolute E: must NOT contain G92 E0
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "useRelativeE": false, "bedWidth": 220, "bedDepth": 220, "bedHeight": 250 } }),
            "",
            "",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "marlin2");
        assert_eq!(m["use_relative_e_distances"], "0");
        assert!(!contains_g92_e0(m["layer_change_gcode"].as_str().unwrap()));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn maps_bambu_machine_specs_and_enforces_a1_safe_accel_cap() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-bambu-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({ "printer": { "brand": "bambulab", "modelId": "X1C" } }),
            "",
            "",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert_eq!(m["gcode_flavor"], "marlin");
        assert_eq!(m["use_relative_e_distances"], "1");
        assert_eq!(m["bed_exclude_area"], json!(["0x0", "18x0", "18x28", "0x28"]));
        assert_eq!(
            m["layer_change_gcode"],
            "G92 E0\nM73 L{layer_num+1}\nM991 S0 P{layer_num}"
        );

        for model in ["A1", "A1Mini"] {
            let (mp, pp, _) = write_orca_profile_files_with_hints(
                &dir,
                &json!({
                    "printer": { "brand": "bambulab", "modelId": model },
                    "process": {
                        "accel": {
                            "defaultMmS2": 12000,
                            "outerWallMmS2": 8000,
                            "travelMmS2": 10000
                        }
                    }
                }),
                "",
                "",
            )
            .unwrap();
            let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
            let p: Value = serde_json::from_slice(&fs::read(pp).unwrap()).unwrap();
            assert_eq!(m["machine_max_acceleration_x"], json!(["6000", "6000"]));
            assert_eq!(m["machine_max_acceleration_y"], json!(["6000", "6000"]));
            assert_eq!(m["machine_max_acceleration_travel"], json!(["6000", "6000"]));
            assert_eq!(p["default_acceleration"], "6000");
            assert_eq!(p["outer_wall_acceleration"], "6000");
            assert_eq!(p["travel_acceleration"], "6000");
        }

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn maps_bed_plate_type_to_matching_temp_keys_only() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-plate-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        for (raw, active_key, label) in [
            ("cool_plate", "cool_plate_temp", "Cool Plate"),
            ("engineering_plate", "eng_plate_temp", "Engineering Plate"),
            ("engineering", "eng_plate_temp", "Engineering Plate"),
            ("hot_plate", "hot_plate_temp", "High Temp Plate"),
            ("smooth_pei", "hot_plate_temp", "High Temp Plate"),
            ("textured_plate", "textured_plate_temp", "Textured PEI Plate"),
        ] {
            let (_, pp, fp) = write_orca_profile_files(
                &dir,
                &json!({
                    "bedPlateType": raw,
                    "filaments": [{ "material": "PLA", "bedTemp": 60, "bedTempFirstLayer": 65 }]
                }),
            )
            .unwrap();
            let p: Value = serde_json::from_slice(&fs::read(pp).unwrap()).unwrap();
            let f: Value = serde_json::from_slice(&fs::read(fp).unwrap()).unwrap();
            assert_eq!(p["curr_bed_type"], label, "plate={raw}");
            for k in ["cool_plate_temp", "eng_plate_temp", "hot_plate_temp", "textured_plate_temp"] {
                let want = if k == active_key { "60" } else { "0" };
                let want_init = if k == active_key { "65" } else { "0" };
                assert_eq!(f[k], json!([want]), "plate={raw} key={k}");
                assert_eq!(f[format!("{k}_initial_layer")], json!([want_init]), "plate={raw} key={k}_initial_layer");
            }
        }

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn exports_full_multi_filament_arrays_and_process_fidelity() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-multi-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        let settings = json!({
            "brand": "flashforge",
            "bedPlateType": "textured_plate",
            "printer": { "brand": "flashforge", "modelId": "Ad5x" },
            "filaments": [
                {
                    "material": "PLA", "color": "#112233", "nozzleTemp": 220, "nozzleTempFirstLayer": 225,
                    "bedTemp": 55, "bedTempFirstLayer": 60, "chamberTemp": 0,
                    "densityGcm3": 1.24, "diameterMm": 1.75, "flowRatio": 0.98,
                    "fanMinPct": 80, "fanMaxPct": 100, "closeFanFirstLayers": 1,
                    "overhangFanSpeed": 100, "overhangFanThreshold": 50,
                    "slowDownLayerTime": 6, "slowDownMinSpeed": 20,
                    "maxVolumetricSpeed": 21, "pressureAdvance": 0.03,
                    "retractionMm": 0.8, "retractionSpeedMmS": 30, "zHopMm": 0.4
                },
                {
                    "material": "PETG", "color": "#445566", "nozzleTemp": 245, "nozzleTempFirstLayer": 250,
                    "bedTemp": 75, "bedTempFirstLayer": 80, "chamberTemp": 35,
                    "densityGcm3": 1.27, "diameterMm": 1.75, "flowRatio": 0.95,
                    "fanMinPct": 30, "fanMaxPct": 60, "closeFanFirstLayers": 2,
                    "overhangFanSpeed": 90, "overhangFanThreshold": 25,
                    "slowDownLayerTime": 10, "slowDownMinSpeed": 15,
                    "maxVolumetricSpeed": 15, "pressureAdvance": 0.0,
                    "retractionMm": 1.0, "retractionSpeedMmS": 35, "zHopMm": 0.6
                }
            ],
            "process": {
                "quality": {
                    "layerHeight": 0.2, "firstLayerHeight": 0.25,
                    "lineWidth": 0.42, "outerWallLineWidth": 0.42, "innerWallLineWidth": 0.45,
                    "initialLayerLineWidth": 0.5, "sparseInfillLineWidth": 0.45, "topSurfaceLineWidth": 0.42,
                    "seamPosition": "aligned", "elephantFootCompensation": 0.15, "enableArcFitting": true
                },
                "strength": {
                    "wallLoops": 3, "wallOrder": "inner_first", "infillDensityPct": 20,
                    "infillPattern": "gyroid", "topShellLayers": 5, "bottomShellLayers": 3
                },
                "speed": {
                    "outerWallMmS": 180, "innerWallMmS": 280, "infillMmS": 260,
                    "solidInfillMmS": 240, "topSurfaceMmS": 180, "firstLayerMmS": 50,
                    "travelMmS": 500, "bridgeMmS": 30, "supportMmS": 120,
                    "overhang1_4MmS": 0, "overhang2_4MmS": 50, "overhang3_4MmS": 30, "overhang4_4MmS": 10
                },
                "accel": {
                    "defaultMmS2": 10000, "outerWallMmS2": 5000, "topSurfaceMmS2": 2000,
                    "initialLayerMmS2": 500, "travelMmS2": 10000
                },
                "support": {
                    "enabled": true, "type": "tree", "style": "organic",
                    "overhangAngleDeg": 30, "zGapMm": 0.2, "interfaceLayers": 2, "xyGapMm": 0.35
                },
                "others": {
                    "adhesion": "brim", "brimWidthMm": 5, "skirtLoops": 0, "raftLayers": 0,
                    "wipe": true, "wipeDistanceMm": 2, "zHopMm": 0.4, "zHopTypes": "Auto Lift",
                    "wipeTowerEnabled": true, "wipeTowerWidthMm": 35, "flushVolumeMm3": 250
                }
            }
        });

        let (_, pp, fp) = write_orca_profile_files(&dir, &settings).unwrap();
        let p: Value = serde_json::from_slice(&fs::read(pp).unwrap()).unwrap();
        let f: Value = serde_json::from_slice(&fs::read(fp).unwrap()).unwrap();

        // Parallel arrays of length 2
        assert_eq!(f["filament_type"], json!(["PLA", "PETG"]));
        assert_eq!(f["filament_colour"], json!(["#112233", "#445566"]));
        assert_eq!(f["nozzle_temperature"], json!(["220", "245"]));
        assert_eq!(f["nozzle_temperature_initial_layer"], json!(["225", "250"]));
        assert_eq!(f["textured_plate_temp"], json!(["55", "75"]));
        assert_eq!(f["chamber_temperature"], json!(["0", "35"]));
        assert_eq!(f["fan_min_speed"], json!(["80", "30"]));
        assert_eq!(f["fan_max_speed"], json!(["100", "60"]));
        assert_eq!(f["close_fan_the_first_x_layers"], json!(["1", "2"]));
        assert_eq!(f["overhang_fan_speed"], json!(["100", "90"]));
        assert_eq!(f["overhang_fan_threshold"], json!(["50%", "25%"]));
        assert_eq!(f["slow_down_layer_time"], json!(["6", "10"]));
        assert_eq!(f["slow_down_min_speed"], json!(["20", "15"]));
        assert_eq!(f["filament_max_volumetric_speed"], json!(["21", "15"]));
        assert_eq!(f["pressure_advance"], json!(["0.03", "0"]));
        assert_eq!(f["enable_pressure_advance"], json!(["1", "0"]));
        assert_eq!(f["filament_retraction_length"], json!(["0.8", "1"]));
        assert_eq!(f["filament_retraction_speed"], json!(["30", "35"]));
        assert_eq!(f["filament_z_hop"], json!(["0.4", "0.6"]));

        // Process fields
        assert_eq!(p["inner_wall_line_width"], "0.45");
        assert_eq!(p["initial_layer_line_width"], "0.5");
        assert_eq!(p["wall_sequence"], "inner wall/outer wall");
        assert_eq!(p["sparse_infill_pattern"], "gyroid");
        assert_eq!(p["seam_position"], "aligned");
        assert_eq!(p["elefant_foot_compensation"], "0.15");
        assert_eq!(p["enable_arc_fitting"], "1");
        assert_eq!(p["outer_wall_speed"], "180");
        assert_eq!(p["overhang_2_4_speed"], "50");
        assert_eq!(p["overhang_4_4_speed"], "10");
        assert_eq!(p["bridge_speed"], "30");
        assert_eq!(p["default_acceleration"], "10000");
        assert_eq!(p["outer_wall_acceleration"], "5000");
        assert_eq!(p["top_surface_acceleration"], "2000");
        assert_eq!(p["initial_layer_acceleration"], "500");
        assert_eq!(p["travel_acceleration"], "10000");
        assert_eq!(p["support_style"], "organic");
        assert_eq!(p["support_threshold_angle"], "30");
        assert_eq!(p["support_top_z_distance"], "0.2");
        assert_eq!(p["support_interface_top_layers"], "2");
        assert_eq!(p["support_object_xy_distance"], "0.35");
        assert_eq!(p["brim_type"], "outer_only");
        assert_eq!(p["brim_width"], "5");
        assert_eq!(p["wipe"], "1");
        assert_eq!(p["wipe_distance"], "2");
        assert_eq!(p["z_hop"], "0.4");
        assert_eq!(p["z_hop_types"], json!(["Auto Lift"]));
        assert_eq!(p["enable_prime_tower"], "1");
        assert_eq!(p["prime_tower_width"], "35");
        assert_eq!(p["flush_volumes_matrix"], json!(["0", "250", "250", "0"]));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn parses_slice_output_stats_from_gcode_and_3mf() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-stats-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        let gcode_path = dir.join("out.gcode");
        fs::write(
            &gcode_path,
            "; total layer number: 120\n; filament used [mm] = 1000.5, 200.25\n; filament used [g] = 3.2, 0.8\n; estimated printing time (normal mode) = 1h 2m 3s\nG28\n",
        )
        .unwrap();
        let gstats = parse_slice_output_stats(&gcode_path, false);
        assert_eq!(gstats["layerCount"], json!(120));
        assert_eq!(gstats["estimatedSeconds"], json!(3723));
        assert_eq!(gstats["filamentWeightG"], json!(4.0));
        assert_eq!(gstats["filamentLengthMm"], json!(1200.75));

        let zip_path = dir.join("out.gcode.3mf");
        {
            let f = fs::File::create(&zip_path).unwrap();
            let mut zw = zip::ZipWriter::new(f);
            zw.start_file("Metadata/slice_info.config", zip::write::SimpleFileOptions::default())
                .unwrap();
            zw.write_all(
                br#"<config><plate><metadata key="prediction" value="5400"/><metadata key="weight" value="18.75"/><metadata key="layer_count" value="210"/></plate></config>"#,
            )
            .unwrap();
            zw.finish().unwrap();
        }
        let zstats = parse_slice_output_stats(&zip_path, true);
        assert_eq!(zstats["estimatedSeconds"], json!(5400));
        assert_eq!(zstats["filamentWeightG"], json!(18.75));
        assert_eq!(zstats["layerCount"], json!(210));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn detects_vendor_cli_candidates_without_spawning() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-vendor-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let exe_name = if cfg!(windows) {
            "orca-flashforge.exe"
        } else {
            "orca-flashforge"
        };
        let fake = dir.join(exe_name);
        // Deliberately write non-executable junk so any spawn attempt would fail.
        fs::write(&fake, b"not-a-real-binary").unwrap();

        // Without an adjacent manifest, Windows still detects the file without spawning
        // while non-Windows requires a working `--version` probe.
        #[cfg(windows)]
        {
            let found = detect_vendor_slicer_in_candidates("orca-flashforge", vec![fake.clone()])
                .expect("should detect candidate file on Windows without spawning");
            assert!(found.available);
            assert_eq!(found.engine, "orca-flashforge");
            assert_eq!(found.version, "installed");
            assert_eq!(PathBuf::from(found.path), fake);
        }
        #[cfg(not(windows))]
        assert!(
            detect_vendor_slicer_in_candidates("orca-flashforge", vec![fake.clone()]).is_none()
        );

        // With an adjacent manifest, all platforms detect it without spawning.
        let manifest = ManagedManifest {
            version: "v1.6.0".into(),
            executable: exe_name.into(),
            installed_at: "2026-12-30T00:00:00Z".into(),
        };
        fs::write(
            dir.join("managed-manifest.json"),
            serde_json::to_vec(&manifest).unwrap(),
        )
        .unwrap();
        let found = detect_vendor_slicer_in_candidates("orca-flashforge", vec![fake.clone()])
            .expect("should detect candidate file from adjacent manifest without spawning");
        assert!(found.available);
        assert_eq!(found.engine, "orca-flashforge");
        assert_eq!(found.version, "v1.6.0");
        assert_eq!(PathBuf::from(found.path), fake);

        assert!(detect_vendor_slicer_in_candidates("bambu-studio", vec![dir.join("missing")]).is_none());
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn gates_adhesion_fields_and_blocks_stale_raft_brim_skirt_leakage() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-adh-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        let write_proc = |settings: Value| -> Value {
            let (_, pp, _) = write_orca_profile_files(&dir, &settings).unwrap();
            serde_json::from_slice(&fs::read(pp).unwrap()).unwrap()
        };

        // Real frontend stale shape: all 4 numeric fields populated simultaneously
        let p_none = write_proc(json!({
            "process": { "others": { "adhesion": "none", "brimWidthMm": 5, "skirtLoops": 1, "skirtDistanceMm": 3, "raftLayers": 2 } }
        }));
        assert_eq!(p_none["brim_type"], "no_brim");
        assert_eq!(p_none["brim_width"], "0");
        assert_eq!(p_none["skirt_loops"], "0");
        assert_eq!(p_none["raft_layers"], "0");
        assert!(p_none.get("skirt_distance").is_none());
        assert!(p_none.get("raft_expansion").is_none());
        assert_eq!(p_none["brim_object_gap"], "0.1");
        assert_eq!(p_none["skirt_height"], "1");
        assert_eq!(p_none["skirt_per_object"], "1");
        assert_eq!(p_none["tree_support_auto_brim"], "1");
        assert_eq!(p_none["tree_support_brim_width"], "3");

        let p_skirt = write_proc(json!({
            "process": { "others": { "adhesion": "skirt", "brimWidthMm": 5, "skirtLoops": 1, "skirtDistanceMm": 3, "raftLayers": 2 } }
        }));
        assert_eq!(p_skirt["brim_type"], "no_brim");
        assert_eq!(p_skirt["brim_width"], "0");
        assert_eq!(p_skirt["skirt_loops"], "1");
        assert_eq!(p_skirt["skirt_distance"], "3");
        assert_eq!(p_skirt["raft_layers"], "0");

        let p_brim = write_proc(json!({
            "process": { "others": { "adhesion": "brim", "brimWidthMm": 5, "skirtLoops": 1, "skirtDistanceMm": 3, "raftLayers": 2 } }
        }));
        assert_eq!(p_brim["brim_type"], "outer_only");
        assert_eq!(p_brim["brim_width"], "5");
        assert_eq!(p_brim["skirt_loops"], "0");
        assert_eq!(p_brim["raft_layers"], "0");

        let p_brim_custom = write_proc(json!({
            "process": { "others": { "adhesion": "brim", "brimType": "outer_and_inner", "brimWidthMm": 4, "skirtLoops": 2, "raftLayers": 2 } }
        }));
        assert_eq!(p_brim_custom["brim_type"], "outer_and_inner");
        assert_eq!(p_brim_custom["brim_width"], "4");
        assert_eq!(p_brim_custom["skirt_loops"], "0");
        assert_eq!(p_brim_custom["raft_layers"], "0");

        let p_raft = write_proc(json!({
            "process": { "others": { "adhesion": "raft", "brimWidthMm": 5, "skirtLoops": 1, "skirtDistanceMm": 3, "raftLayers": 2 } }
        }));
        assert_eq!(p_raft["brim_type"], "no_brim");
        assert_eq!(p_raft["brim_width"], "0");
        assert_eq!(p_raft["skirt_loops"], "0");
        assert_eq!(p_raft["raft_layers"], "2");
        assert_eq!(p_raft["raft_expansion"], "1.5");
        assert_eq!(p_raft["raft_first_layer_expansion"], "2");

        // Omitted adhesion defaults explicitly to safe no_brim/0/0/0 (never leaks stale others)
        let p_omitted = write_proc(json!({
            "process": { "others": { "brimWidthMm": 5, "skirtLoops": 1, "raftLayers": 2 } }
        }));
        assert_eq!(p_omitted["brim_type"], "no_brim");
        assert_eq!(p_omitted["brim_width"], "0");
        assert_eq!(p_omitted["skirt_loops"], "0");
        assert_eq!(p_omitted["raft_layers"], "0");

        // Omitted adhesion still honors explicit raw proc_cfg keys
        let p_raw = write_proc(json!({
            "process": { "brim_type": "auto_brim", "brim_width": 4, "skirt_loops": 2, "skirt_distance": 2.5 }
        }));
        assert_eq!(p_raw["brim_type"], "auto_brim");
        assert_eq!(p_raw["brim_width"], "4");
        assert_eq!(p_raw["skirt_loops"], "2");
        assert_eq!(p_raw["skirt_distance"], "2.5");
        assert_eq!(p_raw["raft_layers"], "0");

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
    fn translates_extended_placeholders_and_guards_flush_matrix_length() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-ext-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let settings = json!({
            "bedPlateType": "textured_pei",
            "printer": {
                "brand": "bambulab",
                "modelId": "X1C",
                "texturedPeiZOffsetMm": -0.04,
                "startGcode": "G29.1 Z{pei_z}",
                "layerChangeGcode": "M73 L{layer}\nM991 S0 P{layer_num}\n;Z={layer_z}\nM73 L{layer_num+1}"
            },
            "filaments": [{ "material": "PLA" }, { "material": "PETG" }],
            "process": {
                "others": {
                    "flushVolumesMatrix": [0, 300, 99999] // 1 invalid -> len 2 != 2*2=4 -> omitted
                }
            }
        });
        let (m_path, p_path, _f_path) = write_orca_profile_files(&dir, &settings).unwrap();
        let m: Value = serde_json::from_slice(&fs::read(m_path).unwrap()).unwrap();
        let p: Value = serde_json::from_slice(&fs::read(p_path).unwrap()).unwrap();
        assert_eq!(m["machine_start_gcode"], "G29.1 Z-0.04");
        assert_eq!(
            m["layer_change_gcode"],
            "G92 E0\nM73 L{layer_num+1}\nM991 S0 P[layer_num]\n;Z=[layer_z]\nM73 L{layer_num+1}"
        );
        assert!(p.get("flush_volumes_matrix").is_none());

        // G4P and C5 travel accel aligned with frontend profiles.ts (30000)
        for model in ["Guider4Pro", "Creator5"] {
            let (mp, _, _) = write_orca_profile_files_with_hints(
                &dir,
                &json!({ "printer": { "brand": "flashforge", "modelId": model } }),
                "",
                "",
            )
            .unwrap();
            let mm: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
            assert_eq!(mm["machine_max_acceleration_travel"], json!(["30000", "30000"]));
        }

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn suppresses_duplicate_before_layer_change_and_extracts_gcode_for_legacy_ff() {
        let dir =
            std::env::temp_dir().join(format!("infoflow-slicer-leg-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();

        // FlashForge Klipper with custom layerChangeGcode already containing ;BEFORE_LAYER_CHANGE
        let (mp, _, _) = write_orca_profile_files_with_hints(
            &dir,
            &json!({
                "printer": {
                    "brand": "flashforge",
                    "modelId": "Adventurer5M",
                    "bedWidth": 220,
                    "bedDepth": 220,
                    "layerChangeGcode": ";BEFORE_LAYER_CHANGE\n;{layer_z}\n;AFTER_LAYER_CHANGE\n;{layer_z}"
                }
            }),
            "flashforge",
            "Adventurer5M",
        )
        .unwrap();
        let m: Value = serde_json::from_slice(&fs::read(mp).unwrap()).unwrap();
        assert!(m.get("before_layer_change_gcode").is_none());
        assert_eq!(m["printable_area"], json!(["-110x-110", "110x-110", "110x110", "-110x110"]));

        // When prefer_gcode is true and only plate_1.gcode.3mf exists, extract Metadata/plate_1.gcode
        let out_dir = dir.join("out");
        fs::create_dir_all(&out_dir).unwrap();
        let zip_path = out_dir.join("plate_1.gcode.3mf");
        {
            let f = fs::File::create(&zip_path).unwrap();
            let mut zw = zip::ZipWriter::new(f);
            zw.start_file("Metadata/plate_1.gcode", zip::write::SimpleFileOptions::default())
                .unwrap();
            zw.write_all(b"; extracted\nG28\n").unwrap();
            zw.finish().unwrap();
        }
        let chosen = find_slice_output(&out_dir, &zip_path, true).expect("should extract gcode");
        assert!(chosen.file_name().unwrap().to_string_lossy().ends_with(".gcode"));
        assert_eq!(fs::read_to_string(&chosen).unwrap(), "; extracted\nG28\n");

        let chosen_3mf = find_slice_output(&out_dir, &zip_path, false).expect("should keep 3mf");
        assert_eq!(chosen_3mf, zip_path);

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
