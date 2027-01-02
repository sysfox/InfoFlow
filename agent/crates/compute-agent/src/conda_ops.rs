use crate::env_probe;
use crate::executor;
use crate::process_tree::{self, ProcessTreeHandle};
use crate::ws_client::ComputeRuntime;
use agent_common::protocol::Envelope;
use chrono::Utc;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::fs;
use std::path::Path;
use std::sync::Arc;
use tokio::io::AsyncReadExt;
use tokio::sync::{mpsc, RwLock};
use tracing::{info, warn};

const MAX_CONCURRENT_CONDA_OPS: usize = 4;
const MAX_PACKAGE_SPECS: usize = 64;
const MAX_PACKAGE_LEN: usize = 128;

#[derive(Debug, Clone, Deserialize)]
pub struct CondaCreateRequest {
    #[serde(default)]
    pub operation_id: String,
    #[serde(default)]
    pub mode: String, // "shared" | "task"
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub task_dir: String,
    #[serde(default)]
    pub python_version: String,
    #[serde(default)]
    pub conda_packages: Vec<String>,
    #[serde(default)]
    pub pip_packages: Vec<String>,
    #[serde(default)]
    pub torch_gpu: String,
    #[serde(default)]
    pub read_only: bool,
}

#[derive(Debug, Clone, Serialize)]
struct ManagedEnvMeta {
    name: String,
    python_version: String,
    conda_packages: Vec<String>,
    pip_packages: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    torch_gpu: String,
    created_at: String,
}

struct ActiveCondaOp {
    cancelled: bool,
    tree: Option<Arc<ProcessTreeHandle>>,
}

#[derive(Clone, Default)]
pub struct CondaOpManager {
    active: Arc<RwLock<HashMap<String, ActiveCondaOp>>>,
}

pub fn validate_conda_env_name(raw: &str) -> Result<String, String> {
    let name = raw.trim();
    if name.is_empty() || name.len() > 64 {
        return Err("environment name must be between 1 and 64 characters".to_string());
    }
    if name.contains("..") || matches!(name.to_ascii_lowercase().as_str(), "base" | "root" | "venv")
    {
        return Err("invalid or reserved environment name".to_string());
    }
    let bytes = name.as_bytes();
    if !bytes[0].is_ascii_alphanumeric() {
        return Err("environment name must start with an ASCII letter or digit".to_string());
    }
    if !name
        .chars()
        .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-'))
    {
        return Err(
            "environment name may only contain ASCII letters, digits, '.', '_', and '-'"
                .to_string(),
        );
    }
    Ok(name.to_string())
}

pub fn validate_python_version(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok("3.11".to_string());
    }
    let parts: Vec<&str> = trimmed.split('.').collect();
    if !(parts.len() == 2 || parts.len() == 3) || parts[0] != "3" {
        return Err("python_version must match 3.X or 3.X.Y".to_string());
    }
    for part in &parts[1..] {
        if part.is_empty() || part.len() > 2 || !part.chars().all(|c| c.is_ascii_digit()) {
            return Err("python_version must match 3.X or 3.X.Y".to_string());
        }
    }
    Ok(trimmed.to_string())
}

pub fn validate_package_specs(pkgs: &[String]) -> Result<Vec<String>, String> {
    if pkgs.len() > MAX_PACKAGE_SPECS {
        return Err(format!("at most {} packages are allowed", MAX_PACKAGE_SPECS));
    }
    let mut out = Vec::with_capacity(pkgs.len());
    for raw in pkgs {
        let s = raw.trim();
        if s.is_empty() {
            continue;
        }
        if s.len() > MAX_PACKAGE_LEN {
            return Err(format!("package spec is too long: {}", s));
        }
        let first = s.as_bytes()[0];
        if !first.is_ascii_alphanumeric() {
            return Err(format!(
                "package spec must start with an alphanumeric character: {}",
                s
            ));
        }
        if !s.chars().all(|c| {
            c.is_ascii_alphanumeric()
                || matches!(
                    c,
                    '.' | '_' | '-' | '=' | '<' | '>' | '!' | '~' | ',' | '[' | ']' | ':' | '/' | '+' | '@'
                )
        }) {
            return Err(format!("invalid characters in package spec: {}", s));
        }
        out.push(s.to_string());
    }
    Ok(out)
}

pub fn parse_conda_progress(line: &str) -> Option<(&'static str, u8, String)> {
    let trimmed = line.trim();
    if trimmed.is_empty() {
        return None;
    }
    let lower = trimmed.to_ascii_lowercase();
    if lower.contains("solving environment") || lower.contains("collecting package metadata") {
        return Some(("solving", 30, truncate_msg(trimmed)));
    }
    if lower.contains("downloading") || lower.contains("fetching") {
        return Some(("downloading", 50, truncate_msg(trimmed)));
    }
    if lower.contains("extracting") || lower.contains("unpacking") {
        return Some(("extracting", 62, truncate_msg(trimmed)));
    }
    if lower.contains("preparing transaction") || lower.contains("verifying transaction") {
        return Some(("linking", 70, truncate_msg(trimmed)));
    }
    if lower.contains("executing transaction") || lower.contains("linking ") {
        return Some(("linking", 76, truncate_msg(trimmed)));
    }
    if lower.contains("collecting ") && !lower.contains("package metadata") {
        return Some(("pip_install", 86, truncate_msg(trimmed)));
    }
    if lower.contains("successfully installed") {
        return Some(("pip_install", 94, truncate_msg(trimmed)));
    }
    None
}

fn truncate_msg(s: &str) -> String {
    let mut out = String::new();
    for (i, ch) in s.chars().enumerate() {
        if i >= 160 {
            out.push('…');
            break;
        }
        out.push(ch);
    }
    out
}

pub fn is_safe_shared_env_id(env_id: &str) -> Option<String> {
    let rest = env_id.trim().strip_prefix("conda:shared:")?;
    validate_conda_env_name(rest).ok()
}

pub fn validate_torch_gpu_tag(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim().to_ascii_lowercase();
    match trimmed.as_str() {
        "" | "auto" | "cu118" | "cu121" | "cu124" | "cu126" | "cu128" => Ok(trimmed),
        _ => Err(format!(
            "invalid torch_gpu value '{}': expected '', 'auto', 'cu118', 'cu121', 'cu124', 'cu126', or 'cu128'",
            raw.trim()
        )),
    }
}

pub fn torch_cuda_tag_expected_version(tag: &str) -> Option<&'static str> {
    match tag {
        "cu128" => Some("12.8"),
        "cu126" => Some("12.6"),
        "cu124" => Some("12.4"),
        "cu121" => Some("12.1"),
        "cu118" => Some("11.8"),
        _ => None,
    }
}

pub fn torch_wheel_index_url(tag: &str) -> Option<String> {
    match tag {
        "cu118" | "cu121" | "cu124" | "cu126" | "cu128" => {
            Some(format!("https://download.pytorch.org/whl/{}", tag))
        }
        _ => None,
    }
}

pub fn resolve_torch_gpu_tag(requested: &str) -> Result<Option<String>, String> {
    let validated = validate_torch_gpu_tag(requested)?;
    if validated.is_empty() {
        return Ok(None);
    }
    if validated == "auto" {
        let detected = crate::gpu::probe_nvidia_cuda_version()
            .and_then(|v| crate::gpu::resolve_auto_torch_cuda_tag(&v));
        return match detected {
            Some(tag) => Ok(Some(tag.to_string())),
            None => Err(
                "no compatible NVIDIA CUDA driver (>= 11.8) detected on this compute node; select a CUDA tag explicitly or disable GPU torch"
                    .to_string(),
            ),
        };
    }
    Ok(Some(validated))
}

fn extract_spec_pkg_name(spec: &str) -> String {
    let end = spec
        .find(|c: char| matches!(c, '=' | '<' | '>' | '!' | '~' | '[' | '@' | ','))
        .unwrap_or(spec.len());
    spec[..end].trim().to_ascii_lowercase()
}

fn strip_torch_local_suffix(s: &str) -> String {
    let Some((prefix, rest)) = s.split_once('+') else {
        return s.to_string();
    };
    let lower_rest = rest.to_ascii_lowercase();
    if lower_rest == "cpu"
        || lower_rest
            .strip_prefix("cu")
            .is_some_and(|digits| !digits.is_empty() && digits.chars().all(|c| c.is_ascii_digit()))
    {
        prefix.to_string()
    } else {
        s.to_string()
    }
}

fn normalize_conda_torch_spec(canonical: &str, raw_spec: &str) -> String {
    let s = raw_spec.trim();
    if s.contains('@') {
        return canonical.to_string();
    }
    let name_end = s
        .find(|c: char| matches!(c, '=' | '<' | '>' | '!' | '~' | '[' | ','))
        .unwrap_or(s.len());
    let constraint = s[name_end..].trim();
    if constraint.is_empty() {
        return canonical.to_string();
    }
    // Conda single-equals syntax: =2.4.1, =2.4, or =2.4.1=py3.11_cpu_0
    if let Some(after_eq) = constraint.strip_prefix('=') {
        if !after_eq.starts_with('=') {
            let ver = after_eq.split('=').next().unwrap_or("").trim();
            let ver = strip_torch_local_suffix(ver);
            if ver.is_empty() || ver == "*" {
                return canonical.to_string();
            }
            if ver.split('.').count() == 2 && !ver.contains('*') {
                return format!("{}=={}.*", canonical, ver);
            }
            return format!("{}=={}", canonical, ver);
        }
    }
    format!("{}{}", canonical, strip_torch_local_suffix(constraint))
}

fn normalize_pip_torch_spec(canonical: &str, raw_spec: &str) -> String {
    let s = raw_spec.trim();
    if s.contains('@') {
        return canonical.to_string();
    }
    let name_end = s
        .find(|c: char| matches!(c, '=' | '<' | '>' | '!' | '~' | '[' | ','))
        .unwrap_or(s.len());
    let constraint = s[name_end..].trim();
    if constraint.is_empty() {
        return canonical.to_string();
    }
    format!("{}{}", canonical, strip_torch_local_suffix(constraint))
}

pub fn split_torch_packages(
    conda_packages: &[String],
    pip_packages: &[String],
) -> (Vec<String>, Vec<String>, Vec<(String, String)>) {
    let mut remaining_conda = Vec::new();
    let mut remaining_pip = Vec::new();
    let mut extracted: HashMap<&'static str, String> = HashMap::new();

    for raw in conda_packages {
        let s = raw.trim();
        if s.is_empty() {
            continue;
        }
        let name = extract_spec_pkg_name(s);
        match name.as_str() {
            "pytorch-cuda" | "pytorch_cuda" | "cpuonly" => {
                continue;
            }
            "pytorch" | "torch" => {
                let spec = normalize_conda_torch_spec("torch", s);
                extracted.insert("torch", spec);
            }
            "torchvision" => {
                let spec = normalize_conda_torch_spec("torchvision", s);
                extracted.insert("torchvision", spec);
            }
            "torchaudio" => {
                let spec = normalize_conda_torch_spec("torchaudio", s);
                extracted.insert("torchaudio", spec);
            }
            _ => {
                remaining_conda.push(s.to_string());
            }
        }
    }

    for raw in pip_packages {
        let s = raw.trim();
        if s.is_empty() {
            continue;
        }
        let name = extract_spec_pkg_name(s);
        match name.as_str() {
            "torch" => {
                let spec = normalize_pip_torch_spec("torch", s);
                extracted.insert("torch", spec);
            }
            "torchvision" => {
                let spec = normalize_pip_torch_spec("torchvision", s);
                extracted.insert("torchvision", spec);
            }
            "torchaudio" => {
                let spec = normalize_pip_torch_spec("torchaudio", s);
                extracted.insert("torchaudio", spec);
            }
            _ => {
                remaining_pip.push(s.to_string());
            }
        }
    }

    let mut ordered = Vec::new();
    for pkg in ["torch", "torchvision", "torchaudio"] {
        if let Some(spec) = extracted.remove(pkg) {
            ordered.push((pkg.to_string(), spec));
        }
    }
    (remaining_conda, remaining_pip, ordered)
}

const TORCH_PROBE_SCRIPT: &str = r#"import json, importlib.metadata as m
pkgs = {}
for name in ("torch", "torchvision", "torchaudio"):
    try:
        pkgs[name] = m.version(name)
    except m.PackageNotFoundError:
        pass
cuda = None
if "torch" in pkgs:
    try:
        import torch
        cuda = torch.version.cuda
    except Exception:
        cuda = None
print(json.dumps({"packages": pkgs, "cuda": cuda}))
"#;

const TORCH_VERIFY_SCRIPT: &str = r#"import json, torch
cuda_ver = getattr(torch.version, "cuda", None)
avail = bool(torch.cuda.is_available())
count = int(torch.cuda.device_count()) if avail else 0
print(json.dumps({"version": str(torch.__version__), "cuda": cuda_ver, "cuda_available": avail, "device_count": count}))
"#;

#[derive(Debug, Deserialize)]
pub(crate) struct TorchProbeResult {
    pub(crate) packages: HashMap<String, String>,
    pub(crate) cuda: Option<String>,
}

#[derive(Debug, Deserialize)]
struct TorchVerifyResult {
    version: String,
    cuda: Option<String>,
    cuda_available: bool,
    device_count: i64,
}

fn new_silent_python_cmd(py: &Path) -> tokio::process::Command {
    let mut cmd = tokio::process::Command::new(py);
    cmd.env_remove("INFOFLOW_AUTH_CODE");
    cmd.stdin(std::process::Stdio::null());
    #[cfg(windows)]
    {
        cmd.creation_flags(0x0800_0000);
    }
    cmd
}

pub(crate) async fn probe_installed_torch(py: &Path) -> TorchProbeResult {
    let out = new_silent_python_cmd(py)
        .args(["-c", TORCH_PROBE_SCRIPT])
        .output()
        .await;
    if let Ok(o) = out {
        if o.status.success() {
            let stdout = String::from_utf8_lossy(&o.stdout);
            if let Some(last) = stdout.lines().rev().find(|l| !l.trim().is_empty()) {
                if let Ok(parsed) = serde_json::from_str::<TorchProbeResult>(last.trim()) {
                    return parsed;
                }
            }
        }
    }
    TorchProbeResult {
        packages: HashMap::new(),
        cuda: None,
    }
}

/// Builds a pip/uv constraints file body pinning existing CUDA-enabled PyTorch packages
/// so `pip install -r requirements.txt` will not silently replace them with CPU wheels.
pub(crate) fn build_torch_cuda_constraints(probed: &TorchProbeResult) -> Option<String> {
    if probed.cuda.is_none() {
        return None;
    }
    let mut lines = Vec::new();
    for pkg in ["torch", "torchvision", "torchaudio"] {
        if let Some(ver) = probed.packages.get(pkg) {
            let base = strip_torch_local_suffix(ver.trim());
            if !base.is_empty() {
                lines.push(format!("{}=={}", pkg, base));
            }
        }
    }
    if lines.is_empty() {
        None
    } else {
        Some(format!("{}\n", lines.join("\n")))
    }
}

/// Returns installed PyTorch-family packages when `torch` is present without CUDA support.
pub(crate) fn cpu_torch_packages_to_upgrade(probed: &TorchProbeResult) -> Vec<String> {
    if !probed.packages.contains_key("torch") || probed.cuda.is_some() {
        return Vec::new();
    }
    ["torch", "torchvision", "torchaudio"]
        .into_iter()
        .filter(|pkg| probed.packages.contains_key(*pkg))
        .map(str::to_string)
        .collect()
}

/// Replaces CPU-only PyTorch packages in `py` with GPU wheels from the official CUDA index.
pub(crate) async fn reinstall_cuda_torch_packages(
    py: &Path,
    pkgs: &[String],
    cuda_tag: &str,
) -> Result<(), String> {
    let Some(index_url) = torch_wheel_index_url(cuda_tag) else {
        return Err(format!("unsupported CUDA wheel tag: {}", cuda_tag));
    };
    if pkgs.is_empty() {
        return Ok(());
    }
    let uninst_ok = new_silent_python_cmd(py)
        .args(["-m", "pip", "uninstall", "-y"])
        .args(pkgs)
        .status()
        .await
        .map(|s| s.success())
        .unwrap_or(false);

    let mut install_cmd = new_silent_python_cmd(py);
    install_cmd.args(["-m", "pip", "install", "--no-input"]);
    if !uninst_ok {
        install_cmd.arg("--force-reinstall");
    }
    install_cmd.args(["--index-url", &index_url]).args(pkgs);
    let st = install_cmd.status().await.map_err(|e| e.to_string())?;
    if st.success() {
        Ok(())
    } else {
        Err(format!("GPU torch install ({}) exited with {}", cuda_tag, st))
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct InstalledPackage {
    pub name: String,
    pub version: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EnvPackagesResult {
    pub env_id: String,
    pub env_name: String,
    pub python_version: Option<String>,
    pub torch_cuda: Option<String>,
    pub cuda_available: Option<bool>,
    pub host_cuda_version: Option<String>,
    pub packages: Vec<InstalledPackage>,
    #[serde(default)]
    pub truncated: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub requirements_text: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub requirements_source: Option<String>,
}

const MAX_REPORTED_PACKAGES: usize = 2000;

const ENV_PACKAGES_PROBE_SCRIPT: &str = r#"import json, sys, importlib.metadata as m
seen = {}
for dist in m.distributions():
    try:
        name = (dist.metadata["Name"] or "").strip()
        ver = (dist.version or "").strip()
    except Exception:
        continue
    if not name:
        continue
    key = name.lower().replace("_", "-").replace(".", "-")
    if key not in seen:
        seen[key] = {"name": name, "version": ver}
pkgs = sorted(seen.values(), key=lambda x: x["name"].lower())
truncated = len(pkgs) > 2000
pkgs = pkgs[:2000]
torch_cuda = None
cuda_avail = None
if "torch" in seen:
    try:
        import torch
        torch_cuda = getattr(torch.version, "cuda", None)
        cuda_avail = bool(torch.cuda.is_available())
    except Exception:
        pass
print(json.dumps({
    "python_version": f"{sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}",
    "torch_cuda": torch_cuda,
    "cuda_available": cuda_avail,
    "packages": pkgs,
    "truncated": truncated,
}))
"#;

#[derive(Debug, Deserialize)]
struct EnvPackagesProbeOutput {
    python_version: Option<String>,
    torch_cuda: Option<String>,
    cuda_available: Option<bool>,
    packages: Vec<InstalledPackage>,
    #[serde(default)]
    truncated: bool,
}

fn parse_env_packages_probe_output(stdout: &str) -> Result<EnvPackagesProbeOutput, String> {
    let last = stdout
        .lines()
        .rev()
        .find(|l| !l.trim().is_empty())
        .ok_or_else(|| "empty package probe output".to_string())?;
    let mut parsed: EnvPackagesProbeOutput =
        serde_json::from_str(last.trim()).map_err(|e| format!("invalid package probe JSON: {}", e))?;
    if parsed.packages.len() > MAX_REPORTED_PACKAGES {
        parsed.packages.truncate(MAX_REPORTED_PACKAGES);
        parsed.truncated = true;
    }
    Ok(parsed)
}

/// Read-only inspection of installed Python packages and Torch CUDA state in `py`.
pub async fn inspect_env_packages(
    env_id: &str,
    env_name: &str,
    py: &Path,
) -> Result<EnvPackagesResult, String> {
    let out = new_silent_python_cmd(py)
        .args(["-c", ENV_PACKAGES_PROBE_SCRIPT])
        .output()
        .await
        .map_err(|e| format!("failed to run python package probe: {}", e))?;
    if !out.status.success() {
        let stderr = String::from_utf8_lossy(&out.stderr);
        let msg = stderr.trim();
        return Err(if msg.is_empty() {
            format!("package probe exited with {}", out.status)
        } else {
            truncate_msg(msg)
        });
    }
    let stdout = String::from_utf8_lossy(&out.stdout);
    let parsed = parse_env_packages_probe_output(&stdout)?;
    let host_cuda_version = tokio::task::spawn_blocking(crate::gpu::probe_nvidia_cuda_version)
        .await
        .ok()
        .flatten();
    Ok(EnvPackagesResult {
        env_id: env_id.to_string(),
        env_name: env_name.to_string(),
        python_version: parsed.python_version,
        torch_cuda: parsed.torch_cuda,
        cuda_available: parsed.cuda_available,
        host_cuda_version,
        packages: parsed.packages,
        truncated: parsed.truncated,
        requirements_text: None,
        requirements_source: None,
    })
}

/// Runs `conda/mamba create -y -p <prefix> python=<ver> <pkgs...>`, optionally installs
/// pip packages or `requirements.txt`, optionally replaces/installs GPU PyTorch wheels
/// from the official PyTorch CUDA index, and verifies the resulting Python interpreter.
#[allow(clippy::too_many_arguments)]
pub async fn run_conda_create<F, T>(
    conda_bin: &Path,
    prefix: &Path,
    python_version: &str,
    conda_packages: &[String],
    pip_packages: &[String],
    requirements_file: Option<&Path>,
    torch_gpu: &str,
    mut on_progress: F,
    mut on_spawn: T,
    mut is_cancelled: impl FnMut() -> bool,
) -> Result<Option<String>, String>
where
    F: FnMut(&str, u8, &str, &str) + Send,
    T: FnMut(Arc<ProcessTreeHandle>) + Send,
{
    let resolved_cuda_tag = resolve_torch_gpu_tag(torch_gpu)?;
    let (effective_conda_pkgs, effective_pip_pkgs, extracted_torch_specs) =
        if resolved_cuda_tag.is_some() {
            split_torch_packages(conda_packages, pip_packages)
        } else {
            (conda_packages.to_vec(), pip_packages.to_vec(), Vec::new())
        };

    if let Some(parent) = prefix.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create parent directory: {}", e))?;
    }

    let mut args = vec![
        "create".to_string(),
        "-y".to_string(),
        "-p".to_string(),
        prefix.to_string_lossy().into_owned(),
        format!("python={}", python_version),
    ];
    for pkg in &effective_conda_pkgs {
        args.push(pkg.clone());
    }

    on_progress(
        "solving",
        25,
        &format!("Creating Conda environment (Python {})...", python_version),
        &format!(
            "[conda] {} {}\n",
            conda_bin.display(),
            args.join(" ")
        ),
    );

    let mut cmd = tokio::process::Command::new(conda_bin);
    cmd.args(&args).stdin(std::process::Stdio::null());
    let res = run_tracked_streaming(
        &mut cmd,
        &mut on_progress,
        &mut on_spawn,
        &mut is_cancelled,
        ("solving", 30),
    )
    .await;
    if let Err(e) = res {
        let _ = fs::remove_dir_all(prefix);
        return Err(e);
    }

    let py = env_probe::conda_env_python_path(prefix);
    if !py.is_file() {
        let _ = fs::remove_dir_all(prefix);
        return Err("conda finished but python executable was not found in target env".to_string());
    }

    if !effective_pip_pkgs.is_empty() {
        on_progress(
            "pip_install",
            84,
            "Installing pip packages...",
            &format!("[pip] installing {} package(s)...\n", effective_pip_pkgs.len()),
        );
        let mut pip_cmd = tokio::process::Command::new(&py);
        pip_cmd
            .args(["-m", "pip", "install", "--no-input"])
            .args(&effective_pip_pkgs)
            .stdin(std::process::Stdio::null());
        if let Err(e) = run_tracked_streaming(
            &mut pip_cmd,
            &mut on_progress,
            &mut on_spawn,
            &mut is_cancelled,
            ("pip_install", 86),
        )
        .await
        {
            let _ = fs::remove_dir_all(prefix);
            return Err(e);
        }
    }

    if let Some(req_file) = requirements_file {
        if req_file.is_file() {
            on_progress(
                "pip_install",
                88,
                "Installing requirements.txt...",
                "[pip] installing requirements.txt...\n",
            );
            let mut pip_cmd = tokio::process::Command::new(&py);
            pip_cmd
                .args([
                    "-m",
                    "pip",
                    "install",
                    "--no-input",
                    "-r",
                    &req_file.to_string_lossy(),
                ])
                .stdin(std::process::Stdio::null());
            if let Err(e) = run_tracked_streaming(
                &mut pip_cmd,
                &mut on_progress,
                &mut on_spawn,
                &mut is_cancelled,
                ("pip_install", 90),
            )
            .await
            {
                return Err(e);
            }
        }
    }

    if let Some(ref cuda_tag) = resolved_cuda_tag {
        if is_cancelled() {
            let _ = fs::remove_dir_all(prefix);
            return Err("cancelled".to_string());
        }
        let Some(index_url) = torch_wheel_index_url(cuda_tag) else {
            let _ = fs::remove_dir_all(prefix);
            return Err(format!("unsupported CUDA wheel tag: {}", cuda_tag));
        };

        on_progress(
            "torch_gpu",
            91,
            "Checking PyTorch GPU installation...",
            &format!("[torch-gpu] target CUDA tag: {} ({})\n", cuda_tag, index_url),
        );

        let probed = probe_installed_torch(&py).await;
        let expected_cuda = torch_cuda_tag_expected_version(cuda_tag);
        let already_matches = extracted_torch_specs.is_empty()
            && probed.packages.contains_key("torch")
            && probed.cuda.as_deref().is_some()
            && probed.cuda.as_deref() == expected_cuda;

        if already_matches {
            on_progress(
                "torch_gpu",
                94,
                &format!("PyTorch CUDA {} already installed", expected_cuda.unwrap_or("")),
                &format!(
                    "[torch-gpu] torch already built for CUDA {}; skipping reinstall\n",
                    expected_cuda.unwrap_or("")
                ),
            );
        } else {
            let extracted_map: HashMap<String, String> = extracted_torch_specs.into_iter().collect();
            let mut final_specs = Vec::new();
            for pkg in ["torch", "torchvision", "torchaudio"] {
                if let Some(spec) = extracted_map.get(pkg) {
                    final_specs.push(spec.clone());
                } else if probed.packages.contains_key(pkg) {
                    final_specs.push(pkg.to_string());
                }
            }
            if final_specs.is_empty() {
                final_specs.push("torch".to_string());
            }

            let installed_torch_pkgs: Vec<String> = ["torch", "torchvision", "torchaudio"]
                .into_iter()
                .filter(|p| probed.packages.contains_key(*p))
                .map(str::to_string)
                .collect();

            let mut force_reinstall = false;
            if !installed_torch_pkgs.is_empty() {
                on_progress(
                    "torch_gpu",
                    91,
                    "Removing existing torch packages...",
                    &format!(
                        "[torch-gpu] uninstalling existing {}\n",
                        installed_torch_pkgs.join(" ")
                    ),
                );
                let mut uninst_cmd = tokio::process::Command::new(&py);
                uninst_cmd
                    .args(["-m", "pip", "uninstall", "-y"])
                    .args(&installed_torch_pkgs)
                    .stdin(std::process::Stdio::null());
                if let Err(e) = run_tracked_streaming(
                    &mut uninst_cmd,
                    &mut on_progress,
                    &mut on_spawn,
                    &mut is_cancelled,
                    ("torch_gpu", 91),
                )
                .await
                {
                    if is_cancelled() {
                        let _ = fs::remove_dir_all(prefix);
                        return Err("cancelled".to_string());
                    }
                    on_progress(
                        "torch_gpu",
                        92,
                        "Forcing GPU torch reinstall...",
                        &format!(
                            "[torch-gpu] warning: pip uninstall returned error ({}); retrying with --force-reinstall\n",
                            e
                        ),
                    );
                    force_reinstall = true;
                }
            }

            on_progress(
                "torch_gpu",
                92,
                &format!("Installing GPU PyTorch ({})...", cuda_tag),
                &format!(
                    "[torch-gpu] pip install {}--index-url {} {}\n",
                    if force_reinstall { "--force-reinstall " } else { "" },
                    index_url,
                    final_specs.join(" ")
                ),
            );
            let mut gpu_cmd = tokio::process::Command::new(&py);
            gpu_cmd
                .args(["-m", "pip", "install", "--no-input"])
                .stdin(std::process::Stdio::null());
            if force_reinstall {
                gpu_cmd.arg("--force-reinstall");
            }
            gpu_cmd
                .args(["--index-url", &index_url])
                .args(&final_specs);

            if let Err(e) = run_tracked_streaming(
                &mut gpu_cmd,
                &mut on_progress,
                &mut on_spawn,
                &mut is_cancelled,
                ("torch_gpu", 92),
            )
            .await
            {
                let _ = fs::remove_dir_all(prefix);
                return Err(e);
            }
        }
    }

    if is_cancelled() {
        let _ = fs::remove_dir_all(prefix);
        return Err("cancelled".to_string());
    }

    on_progress("verifying", 96, "Verifying Python interpreter...", "");
    let ver_out = new_silent_python_cmd(&py)
        .args(["--version"])
        .output()
        .await
        .map_err(|e| format!("failed to verify python: {}", e))?;
    if !ver_out.status.success() {
        let _ = fs::remove_dir_all(prefix);
        return Err(format!("python verification exited with {}", ver_out.status));
    }
    let ver_text = String::from_utf8_lossy(&ver_out.stdout)
        .trim()
        .to_string();
    on_progress(
        "verifying",
        97,
        &format!("Verified {}", ver_text),
        &format!("[conda] verified {}\n", ver_text),
    );

    if resolved_cuda_tag.is_some() {
        let verify_out = new_silent_python_cmd(&py)
            .args(["-c", TORCH_VERIFY_SCRIPT])
            .output()
            .await
            .map_err(|e| {
                let _ = fs::remove_dir_all(prefix);
                format!("failed to verify GPU PyTorch: {}", e)
            })?;
        if !verify_out.status.success() {
            let stderr = String::from_utf8_lossy(&verify_out.stderr);
            let _ = fs::remove_dir_all(prefix);
            return Err(format!(
                "GPU PyTorch verification failed: {}",
                truncate_msg(stderr.trim())
            ));
        }
        let stdout = String::from_utf8_lossy(&verify_out.stdout);
        let parsed = stdout
            .lines()
            .rev()
            .find(|l| !l.trim().is_empty())
            .and_then(|l| serde_json::from_str::<TorchVerifyResult>(l.trim()).ok());
        let Some(info) = parsed else {
            let _ = fs::remove_dir_all(prefix);
            return Err("failed to parse GPU PyTorch verification output".to_string());
        };
        let Some(cuda_ver) = info.cuda.filter(|s| !s.trim().is_empty()) else {
            let _ = fs::remove_dir_all(prefix);
            return Err(format!(
                "installed torch {} does not include CUDA support (torch.version.cuda is None)",
                info.version
            ));
        };
        let mut msg = format!(
            "[torch-gpu] verified torch={} cuda={} cuda_available={} devices={}\n",
            info.version, cuda_ver, info.cuda_available, info.device_count
        );
        if !info.cuda_available {
            msg.push_str("[torch-gpu] warning: torch.cuda.is_available() returned False on this host\n");
        }
        on_progress(
            "verifying",
            98,
            &format!("Verified torch {} (CUDA {})", info.version, cuda_ver),
            &msg,
        );
    } else {
        on_progress("verifying", 98, &format!("Verified {}", ver_text), "");
    }

    Ok(resolved_cuda_tag)
}

async fn run_tracked_streaming<F, T>(
    cmd: &mut tokio::process::Command,
    on_progress: &mut F,
    on_spawn: &mut T,
    is_cancelled: &mut impl FnMut() -> bool,
    default_stage: (&str, u8),
) -> Result<(), String>
where
    F: FnMut(&str, u8, &str, &str) + Send,
    T: FnMut(Arc<ProcessTreeHandle>) + Send,
{
    cmd.env_remove("INFOFLOW_AUTH_CODE");
    let (mut child, tree) = process_tree::spawn_and_track(cmd)?;
    let tree_arc = Arc::new(tree);
    on_spawn(tree_arc.clone());

    if is_cancelled() {
        process_tree::kill_tree_async(tree_arc).await;
        return Err("cancelled".to_string());
    }

    let (tx, mut rx) = mpsc::channel::<Vec<u8>>(64);
    let stdout_task = child.stdout.take().map(|mut reader| {
        let t = tx.clone();
        tokio::spawn(async move {
            let mut buf = [0u8; 4096];
            while let Ok(n) = reader.read(&mut buf).await {
                if n == 0 || t.send(buf[..n].to_vec()).await.is_err() {
                    break;
                }
            }
        })
    });
    let stderr_task = child.stderr.take().map(|mut reader| {
        let t = tx.clone();
        tokio::spawn(async move {
            let mut buf = [0u8; 4096];
            while let Ok(n) = reader.read(&mut buf).await {
                if n == 0 || t.send(buf[..n].to_vec()).await.is_err() {
                    break;
                }
            }
        })
    });
    drop(tx);

    let mut cur_stage = default_stage.0;
    let mut cur_pct = default_stage.1;
    let mut cur_msg = String::new();
    let mut wait_done = false;
    let mut chunks_done = false;
    let mut exit_code: Option<i32> = None;
    let mut drain_deadline: Option<tokio::time::Instant> = None;
    let mut pipe_drain_timed_out = false;

    let mut handle_bytes = |bytes: Vec<u8>| {
        let text = executor::decode_process_output(&bytes);
        for line in text.lines() {
            if let Some((st, pct, msg)) = parse_conda_progress(line) {
                if default_stage.0 != "torch_gpu" {
                    cur_stage = st;
                }
                if pct >= cur_pct {
                    cur_pct = pct;
                }
                cur_msg = msg;
            }
        }
        on_progress(cur_stage, cur_pct, &cur_msg, &text);
    };

    while !wait_done || !chunks_done {
        tokio::select! {
            maybe = rx.recv(), if !chunks_done => {
                match maybe {
                    Some(bytes) => handle_bytes(bytes),
                    None => chunks_done = true,
                }
            }
            st = child.wait(), if !wait_done => {
                wait_done = true;
                exit_code = st.ok().and_then(|s| s.code());
                let dur = if is_cancelled() {
                    executor::CANCEL_PIPE_DRAIN_TIMEOUT
                } else {
                    executor::PIPE_DRAIN_TIMEOUT
                };
                drain_deadline = Some(tokio::time::Instant::now() + dur);
            }
            _ = async {
                if let Some(dl) = drain_deadline {
                    tokio::time::sleep_until(dl).await;
                }
            }, if wait_done && !chunks_done && drain_deadline.is_some() => {
                pipe_drain_timed_out = true;
                break;
            }
        }
    }

    if pipe_drain_timed_out {
        if let Some(t) = stdout_task {
            t.abort();
        }
        if let Some(t) = stderr_task {
            t.abort();
        }
        while let Ok(bytes) = rx.try_recv() {
            handle_bytes(bytes);
        }
    } else {
        if let Some(t) = stdout_task {
            executor::join_pipe_task(t, executor::CANCEL_PIPE_DRAIN_TIMEOUT).await;
        }
        if let Some(t) = stderr_task {
            executor::join_pipe_task(t, executor::CANCEL_PIPE_DRAIN_TIMEOUT).await;
        }
    }
    if is_cancelled() {
        return Err("cancelled".to_string());
    }
    if exit_code == Some(0) {
        Ok(())
    } else {
        Err(format!(
            "command exited with code {:?}",
            exit_code
        ))
    }
}

impl CondaOpManager {
    pub fn new() -> Self {
        Self::default()
    }

    pub async fn cancel_op(&self, op_id: &str) -> bool {
        let tree = {
            let mut g = self.active.write().await;
            let Some(op) = g.get_mut(op_id) else {
                return false;
            };
            op.cancelled = true;
            op.tree.clone()
        };
        if let Some(t) = tree {
            process_tree::kill_tree_async(t).await;
        }
        true
    }

    pub async fn start_create_op(
        &self,
        rt: Arc<ComputeRuntime>,
        req: CondaCreateRequest,
        out_tx: mpsc::Sender<Envelope>,
    ) -> Result<Value, String> {
        let cfg = rt.cfg.read().await.clone();
        if !cfg.allow_remote_env_manage {
            return Err("remote environment management is disabled on this compute node".to_string());
        }
        let Some(conda_bin) = env_probe::find_conda_executable() else {
            return Err("conda/mamba executable not found on this compute node".to_string());
        };
        let op_id = req.operation_id.trim().to_string();
        if !executor::is_safe_id(&op_id) {
            return Err("invalid operation_id".to_string());
        }
        let mode = req.mode.trim().to_ascii_lowercase();
        if mode != "shared" && mode != "task" {
            return Err("mode must be 'shared' or 'task'".to_string());
        }
        let py_ver = validate_python_version(&req.python_version)?;
        let conda_pkgs = validate_package_specs(&req.conda_packages)?;
        let pip_pkgs = validate_package_specs(&req.pip_packages)?;
        let torch_gpu = validate_torch_gpu_tag(&req.torch_gpu)?;

        let data_root = cfg.data_root_path();
        let (target_dir, prefix, env_name) = if mode == "shared" {
            let name = validate_conda_env_name(&req.name)?;
            let dir = cfg.managed_conda_envs_dir().join(&name);
            if dir.exists() {
                return Err(format!("shared conda environment '{}' already exists", name));
            }
            let rel = format!("envs/conda/{}", name);
            (rel, dir, name)
        } else {
            let task_dir = req.task_dir.trim();
            if task_dir.is_empty() {
                return Err("task_dir is required for mode='task'".to_string());
            }
            let task_root = executor::validate_and_resolve_task_dir(&data_root, task_dir, "")?;
            for sub in ["work", "outputs", "logs"] {
                fs::create_dir_all(task_root.join(sub))
                    .map_err(|e| format!("failed to create task subdir {}: {}", sub, e))?;
            }
            let prefix = task_root.join("conda-env");
            if prefix.exists() {
                return Err("task conda-env already exists".to_string());
            }
            let label = if req.name.trim().is_empty() {
                "task".to_string()
            } else {
                req.name.trim().to_string()
            };
            (task_dir.to_string(), prefix, label)
        };

        {
            let mut g = self.active.write().await;
            if g.contains_key(&op_id) {
                return Err("operation_id already active".to_string());
            }
            if g.len() >= MAX_CONCURRENT_CONDA_OPS {
                return Err("too many concurrent environment operations".to_string());
            }
            g.insert(
                op_id.clone(),
                ActiveCondaOp {
                    cancelled: false,
                    tree: None,
                },
            );
        }

        let mgr = self.clone();
        let op_id_bg = op_id.clone();
        let target_dir_bg = target_dir.clone();
        let env_name_bg = env_name.clone();
        let mode_bg = mode.clone();
        let py_ver_bg = py_ver.clone();
        let torch_gpu_bg = torch_gpu.clone();
        let read_only = req.read_only;

        tokio::spawn(async move {
            let (prog_tx, mut prog_rx) = mpsc::channel::<(String, u8, String, String)>(128);
            let tx_forward = out_tx.clone();
            let oid_f = op_id_bg.clone();
            let fwd_task = tokio::spawn(async move {
                while let Some((stage, pct, msg, chunk)) = prog_rx.recv().await {
                    let _ = tx_forward
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": oid_f,
                                "stage": stage,
                                "progress_pct": pct,
                                "message": msg,
                                "log_chunk": chunk,
                                "done": false,
                            })),
                        })
                        .await;
                }
            });

            let _ = prog_tx
                .send((
                    "creating_dir".to_string(),
                    10,
                    format!("Preparing {}", target_dir_bg),
                    format!("[env] target: {}\n", prefix.display()),
                ))
                .await;

            let mgr_spawn = mgr.clone();
            let oid_spawn = op_id_bg.clone();
            let active_flag = Arc::new(std::sync::atomic::AtomicBool::new(false));
            let active_flag_chk = active_flag.clone();
            let active_map = mgr.active.clone();

            let (cancel_watch_tx, cancel_watch_rx) = tokio::sync::oneshot::channel::<()>();
            let cancel_poll = {
                let am = active_map.clone();
                let oid = oid_spawn.clone();
                let fl = active_flag.clone();
                tokio::spawn(async move {
                    let mut rx = cancel_watch_rx;
                    loop {
                        tokio::select! {
                            _ = &mut rx => break,
                            _ = tokio::time::sleep(std::time::Duration::from_millis(150)) => {
                                let c = am.read().await.get(&oid).map(|o| o.cancelled).unwrap_or(false);
                                if c {
                                    fl.store(true, std::sync::atomic::Ordering::SeqCst);
                                    break;
                                }
                            }
                        }
                    }
                })
            };

            let res = run_conda_create(
                &conda_bin,
                &prefix,
                &py_ver_bg,
                &conda_pkgs,
                &pip_pkgs,
                None,
                &torch_gpu_bg,
                |stage, pct, msg, chunk| {
                    let _ = prog_tx.try_send((
                        stage.to_string(),
                        pct,
                        msg.to_string(),
                        chunk.to_string(),
                    ));
                },
                |handle| {
                    let m = mgr_spawn.clone();
                    let oid = oid_spawn.clone();
                    if let Ok(rt_handle) = tokio::runtime::Handle::try_current() {
                        rt_handle.spawn(async move {
                            let mut g = m.active.write().await;
                            if let Some(op) = g.get_mut(&oid) {
                                let already = op.cancelled;
                                op.tree = Some(handle.clone());
                                if already {
                                    drop(g);
                                    process_tree::kill_tree_async(handle).await;
                                }
                            }
                        });
                    }
                },
                || active_flag_chk.load(std::sync::atomic::Ordering::SeqCst),
            )
            .await;

            let _ = cancel_watch_tx.send(());
            let _ = cancel_poll.await;
            drop(prog_tx);
            let _ = fwd_task.await;

            let was_cancelled = mgr
                .active
                .write()
                .await
                .remove(&op_id_bg)
                .map(|o| o.cancelled)
                .unwrap_or(false);

            match res {
                Ok(resolved_tag) => {
                    let mut created_preset_json = Value::Null;
                    if mode_bg == "shared" {
                        let meta = ManagedEnvMeta {
                            name: env_name_bg.clone(),
                            python_version: py_ver_bg.clone(),
                            conda_packages: conda_pkgs,
                            pip_packages: pip_pkgs,
                            torch_gpu: resolved_tag.unwrap_or_default(),
                            created_at: Utc::now().to_rfc3339(),
                        };
                        if let Ok(raw) = serde_json::to_vec_pretty(&meta) {
                            let _ = fs::write(prefix.join(".infoflow-env.json"), raw);
                        }
                        let env_id = format!("conda:shared:{}", env_name_bg);
                        if read_only {
                            let mut g = rt.cfg.write().await;
                            g.env_read_only_overrides.insert(env_id.clone(), true);
                            let _ = g.save_atomic(&rt.config_path);
                        }
                        let envs = rt.rescan_envs().await;
                        rt.push_config_report().await;
                        if let Some(found) = envs.into_iter().find(|e| e.id == env_id) {
                            created_preset_json = serde_json::to_value(found).unwrap_or(Value::Null);
                        }
                    }
                    info!(op_id = %op_id_bg, mode = %mode_bg, target = %target_dir_bg, "conda env created");
                    let _ = out_tx
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": op_id_bg,
                                "stage": "succeeded",
                                "progress_pct": 100,
                                "message": format!("Environment ready: {}", env_name_bg),
                                "target_dir": target_dir_bg,
                                "env_preset": if created_preset_json.is_null() { Value::Null } else { created_preset_json },
                                "done": true,
                            })),
                        })
                        .await;
                }
                Err(err) => {
                    let stage = if was_cancelled || err == "cancelled" {
                        "cancelled"
                    } else {
                        "failed"
                    };
                    warn!(op_id = %op_id_bg, stage, error = %err, "conda env operation did not succeed");
                    let _ = out_tx
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": op_id_bg,
                                "stage": stage,
                                "progress_pct": 100,
                                "message": "",
                                "error": err,
                                "done": true,
                            })),
                        })
                        .await;
                }
            }
        });

        Ok(json!({
            "operation_id": op_id,
            "mode": mode,
            "name": env_name,
            "python_version": py_ver,
            "target_dir": target_dir,
            "stage": "creating_dir",
            "progress_pct": 5,
        }))
    }

    pub async fn delete_shared_env(
        &self,
        rt: Arc<ComputeRuntime>,
        env_id: &str,
    ) -> Result<(), String> {
        let env_name = is_safe_shared_env_id(env_id)
            .ok_or_else(|| "only managed shared conda environments (conda:shared:<name>) can be deleted".to_string())?;
        let (allow, shared_root) = {
            let g = rt.cfg.read().await;
            (g.allow_remote_env_manage, g.managed_conda_envs_dir())
        };
        if !allow {
            return Err("remote environment management is disabled on this compute node".to_string());
        }
        let target = shared_root.join(&env_name);
        if !target.exists() {
            return Err("shared conda environment not found".to_string());
        }
        let root_canon = fs::canonicalize(&shared_root)
            .map_err(|e| format!("shared envs dir inaccessible: {}", e))?;
        let target_canon = fs::canonicalize(&target)
            .map_err(|e| format!("target env dir inaccessible: {}", e))?;
        if !target_canon.starts_with(&root_canon) || target_canon == root_canon {
            return Err("refusing to delete directory outside managed conda envs root".to_string());
        }
        let meta = fs::symlink_metadata(&target)
            .map_err(|e| format!("stat failed: {}", e))?;
        if meta.file_type().is_symlink() {
            return Err("refusing to follow symlink for managed conda env deletion".to_string());
        }

        tokio::task::spawn_blocking(move || fs::remove_dir_all(&target_canon))
            .await
            .map_err(|e| e.to_string())?
            .map_err(|e| format!("failed to remove environment: {}", e))?;

        {
            let mut g = rt.cfg.write().await;
            g.env_read_only_overrides.remove(env_id);
            g.env_read_only_overrides
                .remove(&env_id.to_ascii_lowercase());
            g.env_name_overrides.retain(|k, _| !k.eq_ignore_ascii_case(env_id));
            let _ = g.save_atomic(&rt.config_path);
        }
        rt.rescan_envs().await;
        rt.push_config_report().await;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_names_python_versions_and_packages() {
        assert_eq!(validate_conda_env_name("rl-py311").unwrap(), "rl-py311");
        assert!(validate_conda_env_name("").is_err());
        assert!(validate_conda_env_name("../evil").is_err());
        assert!(validate_conda_env_name("base").is_err());
        assert!(validate_conda_env_name("-bad").is_err());

        assert_eq!(validate_python_version("").unwrap(), "3.11");
        assert_eq!(validate_python_version("3.12").unwrap(), "3.12");
        assert_eq!(validate_python_version("3.10.14").unwrap(), "3.10.14");
        assert!(validate_python_version("2.7").is_err());
        assert!(validate_python_version("3.11;rm").is_err());

        assert_eq!(
            validate_package_specs(&["numpy>=1.26".into(), "torch==2.3.0".into()]).unwrap(),
            vec!["numpy>=1.26", "torch==2.3.0"]
        );
        assert!(validate_package_specs(&["--index-url=http://evil".into()]).is_err());
        assert!(validate_package_specs(&["numpy;id".into()]).is_err());
    }

    #[test]
    fn parses_conda_and_pip_progress_lines() {
        assert_eq!(
            parse_conda_progress("Solving environment: ...working... done").map(|t| (t.0, t.1)),
            Some(("solving", 30))
        );
        assert_eq!(
            parse_conda_progress("Downloading and Extracting Packages").map(|t| (t.0, t.1)),
            Some(("downloading", 50))
        );
        assert_eq!(
            parse_conda_progress("Executing transaction: done").map(|t| (t.0, t.1)),
            Some(("linking", 76))
        );
        assert_eq!(
            parse_conda_progress("Successfully installed numpy-2.0.0").map(|t| (t.0, t.1)),
            Some(("pip_install", 94))
        );
        assert_eq!(parse_conda_progress("plain text line"), None);
    }

    #[test]
    fn accepts_only_managed_shared_env_ids() {
        assert_eq!(
            is_safe_shared_env_id("conda:shared:my-env").as_deref(),
            Some("my-env")
        );
        assert_eq!(is_safe_shared_env_id("conda:base"), None);
        assert_eq!(is_safe_shared_env_id("conda:shared:../escape"), None);
        assert_eq!(is_safe_shared_env_id("venv"), None);
    }

    #[test]
    fn validates_torch_gpu_tags_and_index_url() {
        assert_eq!(validate_torch_gpu_tag("").unwrap(), "");
        assert_eq!(validate_torch_gpu_tag("AUTO").unwrap(), "auto");
        assert_eq!(validate_torch_gpu_tag(" cu124 ").unwrap(), "cu124");
        assert!(validate_torch_gpu_tag("cu999").is_err());
        assert!(validate_torch_gpu_tag("https://evil.example").is_err());

        assert_eq!(
            torch_wheel_index_url("cu126").as_deref(),
            Some("https://download.pytorch.org/whl/cu126")
        );
        assert_eq!(torch_wheel_index_url("auto"), None);
        assert_eq!(torch_wheel_index_url("evil"), None);
    }

    #[test]
    fn splits_and_normalizes_torch_packages() {
        let conda = vec![
            "numpy>=1.26".to_string(),
            "pytorch=2.4.1=py3.11_cpu_0".to_string(),
            "pytorch-cuda=12.1".to_string(),
            "cpuonly".to_string(),
            "pytorch-lightning".to_string(),
            "torchmetrics".to_string(),
            "torchvision=0.19".to_string(),
        ];
        let pip = vec![
            "tqdm".to_string(),
            "torch==2.5.1+cpu".to_string(),
            "torchaudio>=2.4.0+cu121".to_string(),
        ];
        let (rem_conda, rem_pip, torch_specs) = split_torch_packages(&conda, &pip);
        assert_eq!(rem_conda, vec!["numpy>=1.26", "pytorch-lightning", "torchmetrics"]);
        assert_eq!(rem_pip, vec!["tqdm"]);
        assert_eq!(
            torch_specs,
            vec![
                ("torch".to_string(), "torch==2.5.1".to_string()),
                ("torchvision".to_string(), "torchvision==0.19.*".to_string()),
                ("torchaudio".to_string(), "torchaudio>=2.4.0".to_string()),
            ]
        );

        let (rem_conda2, rem_pip2, torch_specs2) = split_torch_packages(
            &["pytorch".to_string(), "pytorch=2.4.1".to_string()],
            &[],
        );
        assert!(rem_conda2.is_empty());
        assert!(rem_pip2.is_empty());
        assert_eq!(
            torch_specs2,
            vec![("torch".to_string(), "torch==2.4.1".to_string())]
        );
    }

    #[test]
    fn builds_cuda_constraints_and_detects_cpu_torch() {
        let mut cuda_pkgs = HashMap::new();
        cuda_pkgs.insert("torch".to_string(), "2.11.0+cu128".to_string());
        cuda_pkgs.insert("torchvision".to_string(), "0.26.0+cu128".to_string());
        let cuda_probed = TorchProbeResult {
            packages: cuda_pkgs,
            cuda: Some("12.8".to_string()),
        };
        assert_eq!(
            build_torch_cuda_constraints(&cuda_probed).as_deref(),
            Some("torch==2.11.0\ntorchvision==0.26.0\n")
        );
        assert!(cpu_torch_packages_to_upgrade(&cuda_probed).is_empty());

        let mut cpu_pkgs = HashMap::new();
        cpu_pkgs.insert("torch".to_string(), "2.11.0+cpu".to_string());
        cpu_pkgs.insert("torchaudio".to_string(), "2.11.0".to_string());
        let cpu_probed = TorchProbeResult {
            packages: cpu_pkgs,
            cuda: None,
        };
        assert_eq!(build_torch_cuda_constraints(&cpu_probed), None);
        assert_eq!(
            cpu_torch_packages_to_upgrade(&cpu_probed),
            vec!["torch".to_string(), "torchaudio".to_string()]
        );

        let empty_probed = TorchProbeResult {
            packages: HashMap::new(),
            cuda: None,
        };
        assert_eq!(build_torch_cuda_constraints(&empty_probed), None);
        assert!(cpu_torch_packages_to_upgrade(&empty_probed).is_empty());
    }

    #[test]
    fn parses_env_packages_probe_output_json() {
        let raw = "warning line\n{\"python_version\":\"3.11.18\",\"torch_cuda\":\"12.8\",\"cuda_available\":true,\"packages\":[{\"name\":\"torch\",\"version\":\"2.11.0+cu128\"},{\"name\":\"mujoco\",\"version\":\"4.2.0\"}],\"truncated\":false}\n";
        let parsed = parse_env_packages_probe_output(raw).unwrap();
        assert_eq!(parsed.python_version.as_deref(), Some("3.11.18"));
        assert_eq!(parsed.torch_cuda.as_deref(), Some("12.8"));
        assert_eq!(parsed.cuda_available, Some(true));
        assert_eq!(parsed.packages.len(), 2);
        assert_eq!(parsed.packages[1].name, "mujoco");
        assert!(!parsed.truncated);
    }
}
