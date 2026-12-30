use agent_common::protocol::ComputeEnvPreset;
use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

pub const READONLY_CONDA_SKIP_REASON: &str =
    "auto_install_requirements skipped: target environment is a read-only Conda/Mamba environment; enable write access or select a writable environment to install requirements.txt";

pub const READONLY_OTHER_SKIP_REASON: &str =
    "auto_install_requirements skipped: target environment is read-only";

/// Determines whether `requirements.txt` auto-installation is permitted for `preset`.
/// Read-only environments are never modified to avoid polluting host Python installs.
pub fn should_auto_install_requirements(
    preset: &ComputeEnvPreset,
    flag: bool,
) -> (bool, Option<&'static str>) {
    if !flag {
        return (false, None);
    }
    let kind = preset.kind.trim().to_ascii_lowercase();
    if preset.read_only {
        if matches!(kind.as_str(), "conda" | "mamba" | "micromamba") {
            return (false, Some(READONLY_CONDA_SKIP_REASON));
        }
        return (false, Some(READONLY_OTHER_SKIP_REASON));
    }
    if matches!(kind.as_str(), "venv" | "conda" | "mamba" | "micromamba" | "python") {
        return (true, None);
    }
    (false, Some(READONLY_OTHER_SKIP_REASON))
}

pub fn conda_env_python_path(env_dir: &Path) -> PathBuf {
    #[cfg(windows)]
    {
        env_dir.join("python.exe")
    }
    #[cfg(not(windows))]
    {
        env_dir.join("bin").join("python")
    }
}

pub fn conda_env_path_dirs(env_dir: &Path) -> Vec<PathBuf> {
    #[cfg(windows)]
    {
        let candidates = [
            env_dir.to_path_buf(),
            env_dir.join("Library").join("mingw-w64").join("bin"),
            env_dir.join("Library").join("usr").join("bin"),
            env_dir.join("Library").join("bin"),
            env_dir.join("Scripts"),
            env_dir.join("bin"),
        ];
        candidates.into_iter().filter(|p| p.is_dir()).collect()
    }
    #[cfg(not(windows))]
    {
        let bin = env_dir.join("bin");
        if bin.is_dir() {
            vec![bin]
        } else {
            vec![env_dir.to_path_buf()]
        }
    }
}

pub fn conda_prefix_from_python(py_path: &Path) -> Option<PathBuf> {
    let parent = py_path.parent()?;
    if parent.file_name().is_some_and(|n| n.eq_ignore_ascii_case("bin")) {
        parent.parent().map(Path::to_path_buf)
    } else {
        Some(parent.to_path_buf())
    }
}

pub fn find_conda_executable() -> Option<PathBuf> {
    // 1. Check fresh PATH (includes registry updates on Windows) preferring faster mamba/micromamba then conda.
    let path_bins: &[&str] = if cfg!(windows) {
        &[
            "mamba.exe",
            "mamba.bat",
            "micromamba.exe",
            "conda.exe",
            "conda.bat",
        ]
    } else {
        &["mamba", "micromamba", "conda"]
    };
    for bin in path_bins {
        if let Some(p) = which_in_fresh_path(bin) {
            return Some(p);
        }
    }

    // 2. Check CONDA_EXE environment variable.
    if let Ok(conda_exe) = std::env::var("CONDA_EXE") {
        let p = PathBuf::from(conda_exe.trim());
        if p.is_file() {
            return Some(p);
        }
    }

    // 3. Probe discovered Conda/Mamba installation roots.
    let mut roots: Vec<(String, PathBuf)> = Vec::new();
    let mut seen_roots: HashSet<String> = HashSet::new();
    let mut extra_envs_parents: Vec<PathBuf> = Vec::new();
    let mut extra_env_dirs: Vec<PathBuf> = Vec::new();
    collect_conda_roots_and_extra_envs(
        None,
        &mut roots,
        &mut seen_roots,
        &mut extra_envs_parents,
        &mut extra_env_dirs,
    );
    find_conda_in_roots(&roots)
}

fn find_conda_in_roots(roots: &[(String, PathBuf)]) -> Option<PathBuf> {
    for (_, root) in roots {
        let candidates: Vec<PathBuf> = if cfg!(windows) {
            vec![
                root.join("Scripts").join("mamba.exe"),
                root.join("Library").join("bin").join("micromamba.exe"),
                root.join("micromamba.exe"),
                root.join("Scripts").join("conda.exe"),
                root.join("condabin").join("conda.bat"),
                root.join("Library").join("bin").join("conda.bat"),
            ]
        } else {
            vec![
                root.join("bin").join("mamba"),
                root.join("bin").join("micromamba"),
                root.join("bin").join("conda"),
                root.join("condabin").join("conda"),
            ]
        };
        for c in candidates {
            if c.is_file() {
                return Some(c);
            }
        }
    }
    None
}

pub fn venv_python_path(venv_dir: &Path) -> PathBuf {
    #[cfg(windows)]
    {
        venv_dir.join("Scripts").join("python.exe")
    }
    #[cfg(not(windows))]
    {
        venv_dir.join("bin").join("python")
    }
}

pub fn workspace_default_venv_dir(ws_root: &Path) -> PathBuf {
    ws_root.join("envs").join("default-venv")
}

pub fn is_workspace_venv_preset_id(env_preset: &str) -> bool {
    let p = env_preset.trim().to_ascii_lowercase();
    p.is_empty() || p == "venv" || p == "default-venv" || p.starts_with("venv:")
}

pub const MAX_ENV_NAME_CHARS: usize = 64;

pub fn sanitize_env_name(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok(String::new());
    }
    if trimmed.chars().any(char::is_control) {
        return Err("environment name must not contain control characters".to_string());
    }
    if trimmed.chars().count() > MAX_ENV_NAME_CHARS {
        return Err(format!(
            "environment name exceeds maximum length ({} characters)",
            MAX_ENV_NAME_CHARS
        ));
    }
    Ok(trimmed.to_string())
}

pub fn detect_environments() -> Vec<ComputeEnvPreset> {
    detect_environments_with_config(None, &HashMap::new(), &HashMap::new())
}

pub fn detect_environments_with_config(
    data_root: Option<&Path>,
    overrides: &HashMap<String, bool>,
    name_overrides: &HashMap<String, String>,
) -> Vec<ComputeEnvPreset> {
    let mut envs = Vec::new();
    let mut seen_paths = HashSet::new();
    let mut seen_ids = HashSet::new();

    detect_matlab(&mut envs, &mut seen_paths, &mut seen_ids);
    detect_uv(&mut envs, &mut seen_paths, &mut seen_ids);
    if let Some(root) = data_root {
        detect_managed_shared_conda(root, &mut envs, &mut seen_paths, &mut seen_ids);
    }
    detect_conda_mamba(data_root, &mut envs, &mut seen_paths, &mut seen_ids);
    detect_python(&mut envs, &mut seen_paths, &mut seen_ids);

    // Always expose virtual preset marker for workspace-isolated venv.
    envs.push(ComputeEnvPreset {
        id: "venv".to_string(),
        kind: "venv".to_string(),
        name: "Workspace Isolated Python venv".to_string(),
        version: String::new(),
        path: String::new(),
        read_only: false,
        is_default: true,
        managed: false,
    });

    apply_read_only_overrides(&mut envs, overrides);
    apply_name_overrides(&mut envs, name_overrides);
    envs
}

pub fn apply_name_overrides(
    envs: &mut [ComputeEnvPreset],
    name_overrides: &HashMap<String, String>,
) {
    if name_overrides.is_empty() {
        return;
    }
    let lowered: HashMap<String, String> = name_overrides
        .iter()
        .filter_map(|(k, v)| {
            let key = k.trim().to_ascii_lowercase();
            let val = sanitize_env_name(v).ok()?;
            if key.is_empty() || val.is_empty() {
                None
            } else {
                Some((key, val))
            }
        })
        .collect();
    if lowered.is_empty() {
        return;
    }
    for env in envs.iter_mut() {
        if let Some(name) = lowered.get(&env.id.to_ascii_lowercase()) {
            env.name = name.clone();
        }
    }
}

pub fn apply_read_only_overrides(
    envs: &mut [ComputeEnvPreset],
    overrides: &HashMap<String, bool>,
) {
    if overrides.is_empty() {
        return;
    }
    let lowered: HashMap<String, bool> = overrides
        .iter()
        .map(|(k, v)| (k.trim().to_ascii_lowercase(), *v))
        .collect();
    for env in envs.iter_mut() {
        let kind = env.kind.trim().to_ascii_lowercase();
        if !matches!(
            kind.as_str(),
            "conda" | "mamba" | "micromamba" | "python" | "venv"
        ) {
            continue;
        }
        if let Some(&val) = lowered.get(&env.id.to_ascii_lowercase()) {
            env.read_only = val;
        }
    }
}

fn detect_managed_shared_conda(
    data_root: &Path,
    envs: &mut Vec<ComputeEnvPreset>,
    seen_paths: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let shared_root = data_root.join("envs").join("conda");
    let Ok(entries) = fs::read_dir(&shared_root) else {
        return;
    };
    let mut dirs: Vec<(String, PathBuf)> = entries
        .flatten()
        .filter_map(|entry| {
            let p = entry.path();
            if !p.is_dir() {
                return None;
            }
            let name = entry.file_name().to_string_lossy().into_owned();
            if name.starts_with('.') {
                return None;
            }
            Some((name, p))
        })
        .collect();
    dirs.sort_by(|a, b| a.0.cmp(&b.0));

    for (env_name, env_dir) in dirs {
        let py = conda_env_python_path(&env_dir);
        if !py.is_file() {
            continue;
        }
        let ver = probe_version(&py, &["--version"]).unwrap_or_default();
        push_unique_env(
            envs,
            seen_paths,
            seen_ids,
            ComputeEnvPreset {
                id: format!("conda:shared:{}", env_name),
                kind: "conda".to_string(),
                name: format!("Conda ({})", env_name),
                version: ver,
                path: py.to_string_lossy().into_owned(),
                read_only: false,
                is_default: false,
                managed: true,
            },
        );
    }
}

fn normalize_path_key(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    #[cfg(windows)]
    {
        trimmed
            .replace('\\', "/")
            .trim_end_matches('/')
            .to_ascii_lowercase()
    }
    #[cfg(not(windows))]
    {
        let t = trimmed.trim_end_matches('/');
        if t.is_empty() {
            "/".to_string()
        } else {
            t.to_string()
        }
    }
}

fn push_unique_env(
    envs: &mut Vec<ComputeEnvPreset>,
    seen_paths: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
    preset: ComputeEnvPreset,
) {
    let path_key = normalize_path_key(&preset.path);
    let id_key = preset.id.to_ascii_lowercase();
    if !path_key.is_empty() && seen_paths.contains(&path_key) {
        return;
    }
    if !id_key.is_empty() && seen_ids.contains(&id_key) {
        return;
    }
    if !path_key.is_empty() {
        seen_paths.insert(path_key);
    }
    if !id_key.is_empty() {
        seen_ids.insert(id_key);
    }
    envs.push(preset);
}

fn detect_matlab(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    if let Some(p) = which_in_fresh_path(if cfg!(windows) { "matlab.exe" } else { "matlab" }) {
        let release = extract_matlab_release(&p);
        let id = if release.is_empty() {
            "matlab".to_string()
        } else {
            format!("matlab:{}", release.to_ascii_lowercase())
        };
        push_unique_env(
            envs,
            seen,
            seen_ids,
            ComputeEnvPreset {
                id,
                kind: "matlab".to_string(),
                name: if release.is_empty() {
                    "MATLAB".to_string()
                } else {
                    format!("MATLAB {}", release)
                },
                version: release,
                path: p.to_string_lossy().into_owned(),
                read_only: true,
                is_default: false,
                managed: false,
            },
        );
    }

    #[cfg(windows)]
    {
        // Probe HKLM\SOFTWARE\MathWorks\MATLAB via reg.exe (avoids extra winreg crate).
        let mut reg_cmd = Command::new("reg");
        reg_cmd
            .args(["query", r"HKLM\SOFTWARE\MathWorks\MATLAB"])
            .stdin(std::process::Stdio::null());
        {
            use std::os::windows::process::CommandExt;
            reg_cmd.creation_flags(0x0800_0000);
        }
        if let Ok(out) = reg_cmd.output() {
            if out.status.success() {
                let text = String::from_utf8_lossy(&out.stdout);
                for line in text.lines() {
                    let sub = line.trim();
                    if sub.starts_with(r"HKEY_LOCAL_MACHINE\SOFTWARE\MathWorks\MATLAB\") {
                        if let Ok(root_out) = {
                            let mut q = Command::new("reg");
                            q.args(["query", sub, "/v", "MATLABROOT"])
                                .stdin(std::process::Stdio::null());
                            use std::os::windows::process::CommandExt;
                            q.creation_flags(0x0800_0000);
                            q.output()
                        } {
                            let rt = String::from_utf8_lossy(&root_out.stdout);
                            for rl in rt.lines() {
                                if let Some(idx) = rl.find("REG_SZ") {
                                    let root = rl[idx + 6..].trim();
                                    let exe = PathBuf::from(root).join("bin").join("matlab.exe");
                                    if exe.is_file() {
                                        let release = extract_matlab_release(&exe);
                                        push_unique_env(
                                            envs,
                                            seen,
                                            seen_ids,
                                            ComputeEnvPreset {
                                                id: if release.is_empty() {
                                                    "matlab".to_string()
                                                } else {
                                                    format!("matlab:{}", release.to_ascii_lowercase())
                                                },
                                                kind: "matlab".to_string(),
                                                name: if release.is_empty() {
                                                    "MATLAB".to_string()
                                                } else {
                                                    format!("MATLAB {}", release)
                                                },
                                                version: release,
                                                path: exe.to_string_lossy().into_owned(),
                                                read_only: true,
                                                is_default: false,
                                                managed: false,
                                            },
                                        );
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        if let Ok(entries) = fs::read_dir(r"C:\Program Files\MATLAB") {
            for entry in entries.flatten() {
                let exe = entry.path().join("bin").join("matlab.exe");
                if exe.is_file() {
                    let release = extract_matlab_release(&exe);
                    push_unique_env(
                        envs,
                        seen,
                        seen_ids,
                        ComputeEnvPreset {
                            id: if release.is_empty() {
                                "matlab".to_string()
                            } else {
                                format!("matlab:{}", release.to_ascii_lowercase())
                            },
                            kind: "matlab".to_string(),
                            name: if release.is_empty() {
                                "MATLAB".to_string()
                            } else {
                                format!("MATLAB {}", release)
                            },
                            version: release,
                            path: exe.to_string_lossy().into_owned(),
                            read_only: true,
                            is_default: false,
                            managed: false,
                        },
                    );
                }
            }
        }
    }

    #[cfg(not(windows))]
    {
        if let Ok(entries) = fs::read_dir("/usr/local/MATLAB") {
            for entry in entries.flatten() {
                let exe = entry.path().join("bin").join("matlab");
                if exe.is_file() {
                    let release = extract_matlab_release(&exe);
                    push_unique_env(
                        envs,
                        seen,
                        seen_ids,
                        ComputeEnvPreset {
                            id: if release.is_empty() {
                                "matlab".to_string()
                            } else {
                                format!("matlab:{}", release.to_ascii_lowercase())
                            },
                            kind: "matlab".to_string(),
                            name: if release.is_empty() {
                                "MATLAB".to_string()
                            } else {
                                format!("MATLAB {}", release)
                            },
                            version: release,
                            path: exe.to_string_lossy().into_owned(),
                            read_only: true,
                            is_default: false,
                            managed: false,
                        },
                    );
                }
            }
        }
    }
}

fn extract_matlab_release(path: &Path) -> String {
    let raw = path.to_string_lossy();
    let mut saw_matlab = false;
    for s in raw
        .split(|c| c == '/' || c == '\\')
        .filter(|seg| !seg.is_empty())
    {
        let bytes = s.as_bytes();
        if bytes.len() == 6
            && matches!(bytes[0], b'R' | b'r')
            && bytes[1..5].iter().all(u8::is_ascii_digit)
            && matches!(bytes[5], b'a' | b'b' | b'A' | b'B')
        {
            return format!("R{}{}", &s[1..5], (bytes[5] as char).to_ascii_lowercase());
        }
        if saw_matlab
            && bytes.len() == 5
            && bytes[0..4].iter().all(u8::is_ascii_digit)
            && matches!(bytes[4], b'a' | b'b' | b'A' | b'B')
        {
            return format!("R{}{}", &s[0..4], (bytes[4] as char).to_ascii_lowercase());
        }
        saw_matlab = s.eq_ignore_ascii_case("matlab");
    }
    String::new()
}

fn detect_uv(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let bin = if cfg!(windows) { "uv.exe" } else { "uv" };
    let mut found = which_in_fresh_path(bin);
    if found.is_none() {
        let mut candidates: Vec<PathBuf> = Vec::new();
        #[cfg(windows)]
        {
            if let Ok(prof) = std::env::var("USERPROFILE") {
                let hp = PathBuf::from(prof);
                candidates.push(hp.join(".local").join("bin").join("uv.exe"));
                candidates.push(hp.join(".cargo").join("bin").join("uv.exe"));
            }
            if let Ok(local) = std::env::var("LOCALAPPDATA") {
                candidates.push(PathBuf::from(local).join("uv").join("uv.exe"));
            }
        }
        #[cfg(not(windows))]
        {
            if let Ok(home) = std::env::var("HOME") {
                let hp = PathBuf::from(home);
                candidates.push(hp.join(".local").join("bin").join("uv"));
                candidates.push(hp.join(".cargo").join("bin").join("uv"));
            }
        }
        found = candidates.into_iter().find(|p| p.is_file());
    }
    if let Some(p) = found {
        let version = probe_version(&p, &["--version"]).unwrap_or_default();
        push_unique_env(
            envs,
            seen,
            seen_ids,
            ComputeEnvPreset {
                id: "uv".to_string(),
                kind: "uv".to_string(),
                name: "uv".to_string(),
                version,
                path: p.to_string_lossy().into_owned(),
                read_only: true,
                is_default: false,
                managed: false,
            },
        );
    }
}

fn user_home_dir() -> Option<PathBuf> {
    #[cfg(windows)]
    {
        std::env::var("USERPROFILE")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .map(PathBuf::from)
    }
    #[cfg(not(windows))]
    {
        std::env::var("HOME")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .map(PathBuf::from)
    }
}

pub fn parse_conda_environments_txt(content: &str) -> Vec<PathBuf> {
    content
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty() && !l.starts_with('#'))
        .map(PathBuf::from)
        .collect()
}

pub fn parse_condarc_envs_dirs(content: &str, home: Option<&Path>) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let mut in_envs_dirs = false;
    let mut base_indent = 0usize;
    for raw_line in content.lines() {
        let without_comment = match raw_line.split_once('#') {
            Some((left, _)) => left,
            None => raw_line,
        };
        let trimmed = without_comment.trim();
        if trimmed.is_empty() {
            continue;
        }
        let indent = without_comment.len() - without_comment.trim_start().len();
        if !in_envs_dirs {
            if let Some(rest) = trimmed.strip_prefix("envs_dirs:") {
                let inline = rest.trim();
                if inline.starts_with('[') && inline.ends_with(']') {
                    for item in inline[1..inline.len() - 1].split(',') {
                        let cleaned = item.trim().trim_matches(|c| c == '"' || c == '\'');
                        if !cleaned.is_empty() {
                            out.push(expand_tilde_path(cleaned, home));
                        }
                    }
                } else {
                    in_envs_dirs = true;
                    base_indent = indent;
                }
            }
            continue;
        }
        if indent <= base_indent && !trimmed.starts_with('-') {
            in_envs_dirs = false;
            continue;
        }
        if let Some(item) = trimmed.strip_prefix('-') {
            let cleaned = item.trim().trim_matches(|c| c == '"' || c == '\'');
            if !cleaned.is_empty() {
                out.push(expand_tilde_path(cleaned, home));
            }
        }
    }
    out
}

fn expand_tilde_path(raw: &str, home: Option<&Path>) -> PathBuf {
    if let Some(h) = home {
        if raw == "~" {
            return h.to_path_buf();
        }
        if let Some(rest) = raw.strip_prefix("~/").or_else(|| raw.strip_prefix("~\\")) {
            return h.join(rest);
        }
    }
    PathBuf::from(raw)
}

pub fn parse_conda_info_envs_json(json_text: &str) -> Vec<PathBuf> {
    let Ok(val) = serde_json::from_str::<serde_json::Value>(json_text) else {
        return Vec::new();
    };
    let Some(arr) = val.get("envs").and_then(|v| v.as_array()) else {
        return Vec::new();
    };
    arr.iter()
        .filter_map(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
        .collect()
}

#[cfg(any(windows, test))]
pub fn parse_windows_uninstall_conda_roots(reg_output: &str) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    for raw_line in reg_output.lines() {
        let line = raw_line.trim();
        let lower = line.to_ascii_lowercase();
        let is_relevant = lower.starts_with("installlocation")
            || lower.starts_with("uninstallstring")
            || lower.starts_with("quietuninstallstring");
        if !is_relevant {
            continue;
        }
        let Some(idx) = line.find("REG_SZ").or_else(|| line.find("REG_EXPAND_SZ")) else {
            continue;
        };
        let marker_len = if line[idx..].starts_with("REG_EXPAND_SZ") {
            "REG_EXPAND_SZ".len()
        } else {
            "REG_SZ".len()
        };
        let mut val = line[idx + marker_len..].trim();
        if val.is_empty() {
            continue;
        }
        if let Some(after_q) = val.strip_prefix('"') {
            if let Some(end_q) = after_q.find('"') {
                val = &after_q[..end_q];
            } else {
                val = after_q;
            }
        } else if let Some(exe_idx) = val.to_ascii_lowercase().find(".exe") {
            val = &val[..exe_idx + 4];
        }
        let path_str = val.trim();
        if path_str.is_empty() {
            continue;
        }
        let candidate = if path_str.to_ascii_lowercase().ends_with(".exe") {
            path_str
                .rfind(|c| c == '\\' || c == '/')
                .filter(|&idx| idx > 0)
                .map(|idx| PathBuf::from(&path_str[..idx]))
        } else {
            Some(PathBuf::from(path_str))
        };
        if let Some(dir) = candidate {
            let key = dir
                .to_string_lossy()
                .replace('\\', "/")
                .trim_end_matches('/')
                .to_ascii_lowercase();
            if !key.is_empty() && seen.insert(key) {
                out.push(dir);
            }
        }
    }
    out
}

#[cfg(any(windows, test))]
pub fn parse_windows_python_reg_exes(reg_output: &str) -> Vec<(String, PathBuf)> {
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    let mut current_key = String::new();
    for raw_line in reg_output.lines() {
        let line = raw_line.trim();
        if line.is_empty() {
            continue;
        }
        if line.starts_with("HKEY_") {
            current_key = line.to_string();
            continue;
        }
        if !current_key.to_ascii_lowercase().ends_with(r"\installpath") {
            continue;
        }
        if !line.to_ascii_lowercase().starts_with("executablepath") {
            continue;
        }
        let Some(idx) = line.find("REG_SZ").or_else(|| line.find("REG_EXPAND_SZ")) else {
            continue;
        };
        let marker_len = if line[idx..].starts_with("REG_EXPAND_SZ") {
            "REG_EXPAND_SZ".len()
        } else {
            "REG_SZ".len()
        };
        let exe_str = line[idx + marker_len..].trim().trim_matches('"');
        if exe_str.is_empty() {
            continue;
        }
        let key = normalize_path_key(exe_str);
        if !key.is_empty() && seen.insert(key) {
            // Label from key path: e.g. ...\PythonCore\3.14\InstallPath -> 3.14
            let parts: Vec<&str> = current_key.split('\\').collect();
            let label = if parts.len() >= 2 {
                parts[parts.len() - 2].to_string()
            } else {
                String::new()
            };
            out.push((label, PathBuf::from(exe_str)));
        }
    }
    out
}

pub fn is_inside_managed_data_root(candidate: &Path, data_root: Option<&Path>) -> bool {
    let Some(root) = data_root else {
        return false;
    };
    let cand_norm = normalize_path_key(&candidate.to_string_lossy());
    if cand_norm.is_empty() {
        return false;
    }
    for sub in [
        root.join("envs").join("conda"),
        root.join("task"),
        root.join("workspaces"),
    ] {
        let prefix = normalize_path_key(&sub.to_string_lossy());
        if prefix.is_empty() {
            continue;
        }
        if cand_norm == prefix
            || cand_norm
                .strip_prefix(&prefix)
                .is_some_and(|rest| rest.starts_with('/'))
        {
            return true;
        }
    }
    false
}

fn looks_like_conda_install_root(dir: &Path) -> bool {
    if !dir.is_dir() || !dir.join("conda-meta").is_dir() {
        return false;
    }
    if cfg!(windows) {
        dir.join("Scripts").join("conda.exe").is_file()
            || dir.join("condabin").join("conda.bat").is_file()
            || dir.join("Scripts").join("mamba.exe").is_file()
            || dir.join("Library").join("bin").join("micromamba.exe").is_file()
            || dir.join("micromamba.exe").is_file()
    } else {
        dir.join("bin").join("conda").is_file()
            || dir.join("condabin").join("conda").is_file()
            || dir.join("bin").join("mamba").is_file()
            || dir.join("bin").join("micromamba").is_file()
    }
}

fn infer_conda_kind(dir: &Path) -> String {
    let key = dir.to_string_lossy().to_ascii_lowercase();
    if key.contains("miniforge") || key.contains("mambaforge") || key.contains("micromamba") {
        "mamba".to_string()
    } else {
        "conda".to_string()
    }
}

fn push_conda_root_if_valid(
    roots: &mut Vec<(String, PathBuf)>,
    seen_roots: &mut HashSet<String>,
    root: PathBuf,
) {
    if !root.is_dir() || !root.join("conda-meta").is_dir() {
        return;
    }
    let key = normalize_path_key(&root.to_string_lossy());
    if !seen_roots.insert(key) {
        return;
    }
    roots.push((infer_conda_kind(&root), root));
}

#[cfg(windows)]
fn expand_windows_env_vars(raw: &str) -> String {
    let mut s = raw.to_string();
    for var in [
        "USERPROFILE",
        "LOCALAPPDATA",
        "APPDATA",
        "ProgramFiles",
        "ProgramFiles(x86)",
        "ProgramData",
        "SystemRoot",
    ] {
        if let Ok(val) = std::env::var(var) {
            let needle = format!("%{}%", var);
            let lower_s = s.to_ascii_lowercase();
            let lower_n = needle.to_ascii_lowercase();
            if let Some(pos) = lower_s.find(&lower_n) {
                s.replace_range(pos..pos + needle.len(), &val);
            }
        }
    }
    s
}

#[cfg(windows)]
fn read_windows_reg_path_value(key: &str) -> Option<String> {
    use std::os::windows::process::CommandExt;
    let out = Command::new("reg")
        .args(["query", key, "/v", "Path"])
        .stdin(std::process::Stdio::null())
        .creation_flags(0x0800_0000)
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    let text = String::from_utf8_lossy(&out.stdout);
    for line in text.lines() {
        let trimmed = line.trim();
        let idx = trimmed
            .find("REG_EXPAND_SZ")
            .map(|i| (i, "REG_EXPAND_SZ".len()))
            .or_else(|| trimmed.find("REG_SZ").map(|i| (i, "REG_SZ".len())));
        if let Some((i, len)) = idx {
            return Some(expand_windows_env_vars(trimmed[i + len..].trim()));
        }
    }
    None
}

fn fresh_path_dirs() -> Vec<PathBuf> {
    let mut dirs = Vec::new();
    let mut seen = HashSet::new();
    let mut push = |p: PathBuf| {
        if p.as_os_str().is_empty() {
            return;
        }
        let key = normalize_path_key(&p.to_string_lossy());
        if !key.is_empty() && seen.insert(key) {
            dirs.push(p);
        }
    };

    if let Some(path_var) = std::env::var_os("PATH") {
        for dir in std::env::split_paths(&path_var) {
            push(dir);
        }
    }

    #[cfg(windows)]
    {
        for key in [
            r"HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Environment",
            r"HKCU\Environment",
        ] {
            if let Some(raw) = read_windows_reg_path_value(key) {
                for dir in std::env::split_paths(&raw) {
                    push(dir);
                }
            }
        }
    }
    #[cfg(not(windows))]
    {
        if let Some(home) = user_home_dir() {
            push(home.join(".local").join("bin"));
            push(home.join(".cargo").join("bin"));
        }
        push(PathBuf::from("/usr/local/bin"));
    }
    dirs
}

pub fn which_in_fresh_path(bin: &str) -> Option<PathBuf> {
    for dir in fresh_path_dirs() {
        let candidate = dir.join(bin);
        if candidate.is_file() {
            return Some(candidate);
        }
    }
    None
}

#[cfg(windows)]
fn run_silent_reg_query(args: &[&str]) -> Option<String> {
    use std::os::windows::process::CommandExt;
    let out = Command::new("reg")
        .args(args)
        .stdin(std::process::Stdio::null())
        .creation_flags(0x0800_0000)
        .output()
        .ok()?;
    if !out.status.success() {
        return None;
    }
    Some(String::from_utf8_lossy(&out.stdout).into_owned())
}

fn push_unique_dir(list: &mut Vec<PathBuf>, seen: &mut HashSet<String>, dir: PathBuf) {
    if dir.as_os_str().is_empty() {
        return;
    }
    let key = normalize_path_key(&dir.to_string_lossy());
    if !key.is_empty() && seen.insert(key) {
        list.push(dir);
    }
}

fn collect_conda_roots_and_extra_envs(
    data_root: Option<&Path>,
    roots: &mut Vec<(String, PathBuf)>,
    seen_roots: &mut HashSet<String>,
    extra_envs_parents: &mut Vec<PathBuf>,
    extra_env_dirs: &mut Vec<PathBuf>,
) {
    let mut seen_parents = HashSet::new();
    let mut seen_extras = HashSet::new();

    // 1. Discover custom-path Conda/Mamba installs from CONDA_EXE, CONDA_PREFIX, fresh PATH conda/python.
    if let Ok(conda_exe) = std::env::var("CONDA_EXE") {
        if let Some(root) = Path::new(&conda_exe).parent().and_then(|p| p.parent()) {
            push_conda_root_if_valid(roots, seen_roots, root.to_path_buf());
        }
    }
    if let Ok(conda_prefix) = std::env::var("CONDA_PREFIX") {
        let p = PathBuf::from(conda_prefix.trim());
        if p.is_dir() && !is_inside_managed_data_root(&p, data_root) {
            if looks_like_conda_install_root(&p) {
                push_conda_root_if_valid(roots, seen_roots, p.clone());
            } else if p.parent().is_some_and(|par| par.file_name().is_some_and(|n| n.eq_ignore_ascii_case("envs"))) {
                if let Some(grand) = p.parent().and_then(|par| par.parent()) {
                    push_conda_root_if_valid(roots, seen_roots, grand.to_path_buf());
                }
            }
            push_unique_dir(extra_env_dirs, &mut seen_extras, p);
        }
    }
    let conda_bins: &[&str] = if cfg!(windows) {
        &["conda.exe", "conda.bat", "mamba.exe", "micromamba.exe"]
    } else {
        &["conda", "mamba", "micromamba"]
    };
    for bin in conda_bins {
        if let Some(p) = which_in_fresh_path(bin) {
            if let Some(root) = p.parent().and_then(|d| d.parent()) {
                push_conda_root_if_valid(roots, seen_roots, root.to_path_buf());
            }
        }
    }
    let py_bins: &[&str] = if cfg!(windows) {
        &["python.exe", "python3.exe"]
    } else {
        &["python3", "python"]
    };
    for bin in py_bins {
        if let Some(p) = which_in_fresh_path(bin) {
            let lower = p.to_string_lossy().to_ascii_lowercase();
            if lower.contains("windowsapps") {
                continue;
            }
            if let Some(parent) = p.parent() {
                let candidate = if parent.file_name().is_some_and(|n| n.eq_ignore_ascii_case("bin")) {
                    parent.parent().unwrap_or(parent)
                } else {
                    parent
                };
                if !is_inside_managed_data_root(candidate, data_root) {
                    push_conda_root_if_valid(roots, seen_roots, candidate.to_path_buf());
                }
            }
        }
    }

    // 2. ~/.conda/environments.txt (authoritative registry of user Conda roots and prefix envs)
    if let Some(home) = user_home_dir() {
        let env_txt = home.join(".conda").join("environments.txt");
        if let Ok(content) = fs::read_to_string(&env_txt) {
            for p in parse_conda_environments_txt(&content) {
                if !p.is_dir() || is_inside_managed_data_root(&p, data_root) {
                    continue;
                }
                if looks_like_conda_install_root(&p) {
                    push_conda_root_if_valid(roots, seen_roots, p.clone());
                } else if p
                    .parent()
                    .and_then(|par| par.file_name())
                    .is_some_and(|n| n.eq_ignore_ascii_case("envs"))
                {
                    if let Some(grand) = p.parent().and_then(|par| par.parent()) {
                        push_conda_root_if_valid(roots, seen_roots, grand.to_path_buf());
                    }
                }
                if conda_env_python_path(&p).is_file() {
                    push_unique_dir(extra_env_dirs, &mut seen_extras, p);
                }
            }
        }
        push_unique_dir(
            extra_envs_parents,
            &mut seen_parents,
            home.join(".conda").join("envs"),
        );

        // 3. ~/.condarc envs_dirs
        let user_condarc = home.join(".condarc");
        if let Ok(content) = fs::read_to_string(&user_condarc) {
            for d in parse_condarc_envs_dirs(&content, Some(&home)) {
                push_unique_dir(extra_envs_parents, &mut seen_parents, d);
            }
        }
    }

    // System .condarc
    let sys_condarc = if cfg!(windows) {
        std::env::var("ProgramData")
            .ok()
            .map(|pd| PathBuf::from(pd).join("conda").join(".condarc"))
    } else {
        Some(PathBuf::from("/etc/conda/.condarc"))
    };
    if let Some(sc) = sys_condarc {
        if let Ok(content) = fs::read_to_string(&sc) {
            let home = user_home_dir();
            for d in parse_condarc_envs_dirs(&content, home.as_deref()) {
                push_unique_dir(extra_envs_parents, &mut seen_parents, d);
            }
        }
    }

    // 4. Windows Registry Uninstall + ContinuumAnalytics keys
    #[cfg(windows)]
    {
        let uninstall_keys = [
            r"HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall",
            r"HKLM\Software\Microsoft\Windows\CurrentVersion\Uninstall",
            r"HKLM\Software\WOW6432Node\Software\Microsoft\Windows\CurrentVersion\Uninstall",
        ];
        for key in uninstall_keys {
            for term in ["conda", "miniforge", "mamba"] {
                if let Some(out) = run_silent_reg_query(&["query", key, "/s", "/f", term, "/d"]) {
                    for root in parse_windows_uninstall_conda_roots(&out) {
                        push_conda_root_if_valid(roots, seen_roots, root);
                    }
                }
            }
        }
        for key in [
            r"HKCU\Software\Python\ContinuumAnalytics",
            r"HKLM\Software\Python\ContinuumAnalytics",
        ] {
            if let Some(out) = run_silent_reg_query(&["query", key, "/s"]) {
                for (_, exe) in parse_windows_python_reg_exes(&out) {
                    if let Some(root) = exe.parent() {
                        push_conda_root_if_valid(roots, seen_roots, root.to_path_buf());
                    }
                }
            }
        }
    }

    // 5. Expanded standard default installation directories.
    #[cfg(windows)]
    {
        if let Ok(prof) = std::env::var("USERPROFILE") {
            let hp = PathBuf::from(prof);
            for d in [
                "miniconda3",
                "miniconda",
                "anaconda3",
                "anaconda",
                "miniforge3",
                "miniforge",
                "mambaforge",
                "micromamba",
            ] {
                push_conda_root_if_valid(roots, seen_roots, hp.join(d));
            }
        }
        if let Ok(local) = std::env::var("LOCALAPPDATA") {
            let lp = PathBuf::from(local);
            for d in [
                "miniconda3",
                "miniconda",
                "anaconda3",
                "anaconda",
                "miniforge3",
                "miniforge",
                "mambaforge",
            ] {
                push_conda_root_if_valid(roots, seen_roots, lp.join(d));
            }
            push_conda_root_if_valid(roots, seen_roots, lp.join("Continuum").join("anaconda3"));
            push_conda_root_if_valid(roots, seen_roots, lp.join("Continuum").join("miniconda3"));
        }
        for base in [r"C:\ProgramData", r"C:\"] {
            let bp = PathBuf::from(base);
            for d in ["miniconda3", "anaconda3", "miniforge3", "mambaforge"] {
                push_conda_root_if_valid(roots, seen_roots, bp.join(d));
            }
        }
    }
    #[cfg(not(windows))]
    {
        if let Ok(home) = std::env::var("HOME") {
            let hp = PathBuf::from(home);
            for d in [
                "miniconda3",
                "miniconda",
                "anaconda3",
                "anaconda",
                "miniforge3",
                "miniforge",
                "mambaforge",
                "micromamba",
            ] {
                push_conda_root_if_valid(roots, seen_roots, hp.join(d));
            }
            push_conda_root_if_valid(
                roots,
                seen_roots,
                hp.join(".local").join("share").join("mamba"),
            );
        }
        for d in [
            "/opt/conda",
            "/opt/miniconda3",
            "/opt/anaconda3",
            "/opt/miniforge3",
            "/opt/mambaforge",
            "/opt/micromamba",
            "/usr/local/conda",
            "/usr/local/miniconda3",
            "/usr/local/anaconda3",
            "/usr/local/miniforge3",
        ] {
            push_conda_root_if_valid(roots, seen_roots, PathBuf::from(d));
        }
    }
}

fn query_conda_info_envs_with_timeout(conda_bin: &Path, timeout_ms: u64) -> Vec<PathBuf> {
    let mut cmd = Command::new(conda_bin);
    cmd.args(["info", "--envs", "--json"])
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x0800_0000);
    }
    let Ok(mut child) = cmd.spawn() else {
        return Vec::new();
    };
    let mut stdout_handle = child.stdout.take();
    let deadline = std::time::Instant::now() + std::time::Duration::from_millis(timeout_ms);
    loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                if !status.success() {
                    return Vec::new();
                }
                let mut buf = Vec::new();
                if let Some(mut r) = stdout_handle.take() {
                    use std::io::Read;
                    let _ = r.read_to_end(&mut buf);
                }
                let text = String::from_utf8_lossy(&buf);
                return parse_conda_info_envs_json(&text);
            }
            Ok(None) => {
                if std::time::Instant::now() >= deadline {
                    let _ = child.kill();
                    let _ = child.wait();
                    return Vec::new();
                }
                std::thread::sleep(std::time::Duration::from_millis(40));
            }
            Err(_) => {
                let _ = child.kill();
                return Vec::new();
            }
        }
    }
}

fn push_discovered_conda_env(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
    kind: &str,
    env_dir: &Path,
    env_name: &str,
    is_base: bool,
) {
    let py = conda_env_python_path(env_dir);
    if !py.is_file() {
        return;
    }
    let py_str = py.to_string_lossy().into_owned();
    let path_key = normalize_path_key(&py_str);
    if seen.contains(&path_key) {
        return;
    }
    let base_id = if is_base {
        format!("{}:base", kind)
    } else {
        format!("{}:{}", kind, env_name)
    };
    let final_id = if seen_ids.contains(&base_id.to_ascii_lowercase()) {
        // Disambiguate colliding env names from different roots/prefixes without dropping distinct paths.
        let parent_tag = env_dir
            .parent()
            .and_then(|p| p.file_name())
            .map(|n| n.to_string_lossy().to_ascii_lowercase())
            .unwrap_or_else(|| "ext".to_string());
        let candidate = format!("{}:{}@{}", kind, env_name, parent_tag);
        if seen_ids.contains(&candidate.to_ascii_lowercase()) {
            let short_hash = format!("{:08x}", fnv1a_32(path_key.as_bytes()));
            format!("{}:{}@{}", kind, env_name, short_hash)
        } else {
            candidate
        }
    } else {
        base_id
    };
    let ver = probe_version(&py, &["--version"]).unwrap_or_default();
    let display_name = if is_base {
        format!("{} base", capitalize(kind))
    } else {
        format!("{} ({})", capitalize(kind), env_name)
    };
    push_unique_env(
        envs,
        seen,
        seen_ids,
        ComputeEnvPreset {
            id: final_id,
            kind: kind.to_string(),
            name: display_name,
            version: ver,
            path: py_str,
            read_only: true,
            is_default: false,
            managed: false,
        },
    );
}

fn fnv1a_32(bytes: &[u8]) -> u32 {
    let mut h: u32 = 0x811c_9dc5;
    for b in bytes {
        h ^= *b as u32;
        h = h.wrapping_mul(0x0100_0193);
    }
    h
}

fn detect_conda_mamba(
    data_root: Option<&Path>,
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let mut roots: Vec<(String, PathBuf)> = Vec::new();
    let mut seen_roots: HashSet<String> = HashSet::new();
    let mut extra_envs_parents: Vec<PathBuf> = Vec::new();
    let mut extra_env_dirs: Vec<PathBuf> = Vec::new();
    collect_conda_roots_and_extra_envs(
        data_root,
        &mut roots,
        &mut seen_roots,
        &mut extra_envs_parents,
        &mut extra_env_dirs,
    );

    // Query `conda info --envs --json` if a conda/mamba binary is available (bounded timeout).
    let conda_exe = which_in_fresh_path(if cfg!(windows) { "conda.exe" } else { "conda" })
        .or_else(|| {
            std::env::var("CONDA_EXE")
                .ok()
                .map(|s| PathBuf::from(s.trim()))
                .filter(|p| p.is_file())
        })
        .or_else(|| find_conda_in_roots(&roots));
    if let Some(ref bin) = conda_exe {
        for p in query_conda_info_envs_with_timeout(bin, 5000) {
            if p.is_dir() && !is_inside_managed_data_root(&p, data_root) {
                extra_env_dirs.push(p);
            }
        }
    }

    for (kind, root) in &roots {
        if !root.is_dir() {
            continue;
        }
        push_discovered_conda_env(envs, seen, seen_ids, kind, root, "base", true);
        let sub_envs = root.join("envs");
        if let Ok(entries) = fs::read_dir(&sub_envs) {
            let mut dirs: Vec<(String, PathBuf)> = entries
                .flatten()
                .filter_map(|e| {
                    let p = e.path();
                    if !p.is_dir() || is_inside_managed_data_root(&p, data_root) {
                        return None;
                    }
                    let name = e.file_name().to_string_lossy().into_owned();
                    if name.starts_with('.') {
                        return None;
                    }
                    Some((name, p))
                })
                .collect();
            dirs.sort_by(|a, b| a.0.cmp(&b.0));
            for (env_name, env_dir) in dirs {
                push_discovered_conda_env(envs, seen, seen_ids, kind, &env_dir, &env_name, false);
            }
        }
    }

    for parent in &extra_envs_parents {
        if let Ok(entries) = fs::read_dir(parent) {
            let mut dirs: Vec<(String, PathBuf)> = entries
                .flatten()
                .filter_map(|e| {
                    let p = e.path();
                    if !p.is_dir() || is_inside_managed_data_root(&p, data_root) {
                        return None;
                    }
                    let name = e.file_name().to_string_lossy().into_owned();
                    if name.starts_with('.') {
                        return None;
                    }
                    Some((name, p))
                })
                .collect();
            dirs.sort_by(|a, b| a.0.cmp(&b.0));
            for (env_name, env_dir) in dirs {
                let kind = infer_conda_kind(&env_dir);
                push_discovered_conda_env(envs, seen, seen_ids, &kind, &env_dir, &env_name, false);
            }
        }
    }

    for env_dir in &extra_env_dirs {
        if !env_dir.is_dir() || is_inside_managed_data_root(env_dir, data_root) {
            continue;
        }
        let is_base = looks_like_conda_install_root(env_dir);
        let env_name = env_dir
            .file_name()
            .map(|n| n.to_string_lossy().into_owned())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "env".to_string());
        let kind = infer_conda_kind(env_dir);
        push_discovered_conda_env(envs, seen, seen_ids, &kind, env_dir, &env_name, is_base);
    }
}

fn push_system_python_env(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
    path: PathBuf,
    label_hint: Option<&str>,
) {
    let lower = path.to_string_lossy().to_ascii_lowercase();
    if lower.contains("windowsapps") || !path.is_file() {
        return;
    }
    let path_str = path.to_string_lossy().into_owned();
    if seen.contains(&normalize_path_key(&path_str)) {
        return;
    }
    let ver = probe_version(&path, &["--version"]).unwrap_or_default();
    let short_ver = ver
        .strip_prefix("Python ")
        .or_else(|| ver.strip_prefix("python "))
        .map(|s| s.split('.').take(2).collect::<Vec<_>>().join("."))
        .filter(|s| !s.is_empty())
        .or_else(|| label_hint.map(str::to_string))
        .unwrap_or_default();
    let has_primary = seen_ids.contains("python");
    let (id, name) = if !has_primary {
        ("python".to_string(), "System Python".to_string())
    } else if !short_ver.is_empty() {
        let base_id = format!("python:{}", short_ver.to_ascii_lowercase());
        let final_id = if seen_ids.contains(&base_id) {
            format!("{}:{}", base_id, format!("{:08x}", fnv1a_32(normalize_path_key(&path_str).as_bytes())))
        } else {
            base_id
        };
        (final_id, format!("Python {}", short_ver))
    } else {
        let hash = format!("{:08x}", fnv1a_32(normalize_path_key(&path_str).as_bytes()));
        (format!("python:{}", hash), "Python".to_string())
    };
    push_unique_env(
        envs,
        seen,
        seen_ids,
        ComputeEnvPreset {
            id,
            kind: "python".to_string(),
            name,
            version: ver,
            path: path_str,
            read_only: true,
            is_default: false,
            managed: false,
        },
    );
}

fn detect_python(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let candidates: &[&str] = if cfg!(windows) {
        &["python.exe", "python3.exe"]
    } else {
        &["python3", "python"]
    };
    for name in candidates {
        if let Some(p) = which_in_fresh_path(name) {
            push_system_python_env(envs, seen, seen_ids, p, None);
        }
    }

    #[cfg(windows)]
    {
        for key in [r"HKCU\Software\Python", r"HKLM\Software\Python"] {
            if let Some(out) = run_silent_reg_query(&["query", key, "/s"]) {
                for (label, exe) in parse_windows_python_reg_exes(&out) {
                    push_system_python_env(envs, seen, seen_ids, exe, Some(&label));
                }
            }
        }
        if let Ok(local) = std::env::var("LOCALAPPDATA") {
            let py_root = PathBuf::from(local).join("Programs").join("Python");
            if let Ok(entries) = fs::read_dir(&py_root) {
                for entry in entries.flatten() {
                    let exe = entry.path().join("python.exe");
                    if exe.is_file() {
                        let hint = entry.file_name().to_string_lossy().into_owned();
                        push_system_python_env(envs, seen, seen_ids, exe, Some(&hint));
                    }
                }
            }
        }
    }
}

pub fn which_in_path(bin: &str) -> Option<PathBuf> {
    let path_var = std::env::var_os("PATH")?;
    for dir in std::env::split_paths(&path_var) {
        let candidate = dir.join(bin);
        if candidate.is_file() {
            return Some(candidate);
        }
    }
    None
}

fn probe_version(bin: &Path, args: &[&str]) -> Option<String> {
    let mut cmd = Command::new(bin);
    cmd.args(args).stdin(std::process::Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x0800_0000);
    }
    let out = cmd.output().ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout);
    let trimmed = s.lines().next().unwrap_or("").trim();
    if trimmed.is_empty() {
        let err_s = String::from_utf8_lossy(&out.stderr);
        let et = err_s.lines().next().unwrap_or("").trim();
        if et.is_empty() {
            None
        } else {
            Some(et.to_string())
        }
    } else {
        Some(trimmed.to_string())
    }
}

fn capitalize(s: &str) -> String {
    let mut ch = s.chars();
    match ch.next() {
        None => String::new(),
        Some(c) => c.to_ascii_uppercase().to_string() + ch.as_str(),
    }
}

/// Ensures `<ws_root>/envs/default-venv` exists, preferring `uv venv` and falling back
/// to `python3 -m venv` / `py -3 -m venv` / `python -m venv`.
pub fn ensure_workspace_venv(ws_root: &Path) -> Result<PathBuf, String> {
    let venv_dir = workspace_default_venv_dir(ws_root);
    let py = venv_python_path(&venv_dir);
    if py.is_file() {
        return Ok(venv_dir);
    }
    if let Some(parent) = venv_dir.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create envs dir {}: {}", parent.display(), e))?;
    }

    let uv_bin = if cfg!(windows) { "uv.exe" } else { "uv" };
    if let Some(uv) = which_in_path(uv_bin) {
        let mut cmd = Command::new(&uv);
        cmd.args(["venv", &venv_dir.to_string_lossy()])
            .stdin(std::process::Stdio::null());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            cmd.creation_flags(0x0800_0000);
        }
        if let Ok(status) = cmd.status() {
            if status.success() && venv_python_path(&venv_dir).is_file() {
                return Ok(venv_dir);
            }
        }
    }

    let fallbacks: &[(&str, &[&str])] = if cfg!(windows) {
        &[("py", &["-3", "-m", "venv"]), ("python", &["-m", "venv"])]
    } else {
        &[("python3", &["-m", "venv"]), ("python", &["-m", "venv"])]
    };

    let mut last_err = String::from("no suitable python/uv found to create workspace venv");
    for (bin, args) in fallbacks {
        let mut cmd = Command::new(bin);
        cmd.args(*args)
            .arg(&venv_dir)
            .stdin(std::process::Stdio::null());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            cmd.creation_flags(0x0800_0000);
        }
        match cmd.output() {
            Ok(out) if out.status.success() && venv_python_path(&venv_dir).is_file() => {
                return Ok(venv_dir);
            }
            Ok(out) => {
                last_err = format!(
                    "{} venv exited with {}: {}",
                    bin,
                    out.status,
                    String::from_utf8_lossy(&out.stderr).trim()
                );
            }
            Err(e) => {
                last_err = format!("failed to run {}: {}", bin, e);
            }
        }
    }
    Err(last_err)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn skips_auto_install_on_readonly_conda_and_allows_writable() {
        let conda_ro = ComputeEnvPreset {
            id: "conda:rl".to_string(),
            kind: "conda".to_string(),
            name: "Conda (rl)".to_string(),
            version: "Python 3.11".to_string(),
            path: "/opt/conda/envs/rl/bin/python".to_string(),
            read_only: true,
            is_default: false,
            managed: false,
        };
        let mamba_rw = ComputeEnvPreset {
            id: "mamba:sim".to_string(),
            kind: "mamba".to_string(),
            name: "Mamba (sim)".to_string(),
            version: "Python 3.11".to_string(),
            path: "/opt/miniforge3/envs/sim/bin/python".to_string(),
            read_only: false,
            is_default: false,
            managed: false,
        };
        let venv = ComputeEnvPreset {
            id: "venv".to_string(),
            kind: "venv".to_string(),
            name: "Workspace Isolated Python venv".to_string(),
            version: String::new(),
            path: String::new(),
            read_only: false,
            is_default: true,
            managed: false,
        };

        let (allow_conda, reason_conda) = should_auto_install_requirements(&conda_ro, true);
        assert!(!allow_conda);
        assert!(reason_conda.unwrap_or("").contains("read-only Conda/Mamba"));

        let (allow_mamba, reason_mamba) = should_auto_install_requirements(&mamba_rw, true);
        assert!(allow_mamba);
        assert!(reason_mamba.is_none());

        let (allow_venv, reason_venv) = should_auto_install_requirements(&venv, true);
        assert!(allow_venv);
        assert!(reason_venv.is_none());

        let (allow_flag_off, reason_off) = should_auto_install_requirements(&venv, false);
        assert!(!allow_flag_off);
        assert!(reason_off.is_none());
    }

    #[test]
    fn discovers_managed_shared_conda_and_applies_read_only_overrides() {
        let base = std::env::temp_dir().join(format!("if-shared-conda-{}", uuid::Uuid::new_v4()));
        let env_dir = base.join("envs").join("conda").join("team-py311");
        let py_path = conda_env_python_path(&env_dir);
        fs::create_dir_all(py_path.parent().unwrap()).unwrap();
        fs::write(&py_path, "").unwrap();

        let mut envs = Vec::new();
        let mut seen_paths = HashSet::new();
        let mut seen_ids = HashSet::new();
        detect_managed_shared_conda(&base, &mut envs, &mut seen_paths, &mut seen_ids);
        assert_eq!(envs.len(), 1);
        assert_eq!(envs[0].id, "conda:shared:team-py311");
        assert!(envs[0].managed);
        assert!(!envs[0].read_only);

        let mut overrides = HashMap::new();
        overrides.insert("conda:shared:team-py311".to_string(), true);
        apply_read_only_overrides(&mut envs, &overrides);
        assert!(envs[0].read_only);

        overrides.insert("conda:shared:team-py311".to_string(), false);
        apply_read_only_overrides(&mut envs, &overrides);
        assert!(!envs[0].read_only);

        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn extracts_matlab_release_from_path() {
        assert_eq!(
            extract_matlab_release(Path::new("/usr/local/MATLAB/R2024b/bin/matlab")),
            "R2024b"
        );
        assert_eq!(
            extract_matlab_release(Path::new(r"C:\Program Files\MATLAB\R2023a\bin\matlab.exe")),
            "R2023a"
        );
        assert_eq!(
            extract_matlab_release(Path::new(r"D:\software\Matlab\2026b\bin\matlab.exe")),
            "R2026b"
        );
    }

    #[test]
    fn push_unique_env_deduplicates_ids_and_paths() {
        let mut envs = Vec::new();
        let mut seen_paths = HashSet::new();
        let mut seen_ids = HashSet::new();
        push_unique_env(
            &mut envs,
            &mut seen_paths,
            &mut seen_ids,
            ComputeEnvPreset {
                id: "python".to_string(),
                kind: "python".to_string(),
                name: "System Python".to_string(),
                version: "3.14".to_string(),
                path: r"D:\software\miniconda\python.exe".to_string(),
                read_only: true,
                is_default: false,
                managed: false,
            },
        );
        push_unique_env(
            &mut envs,
            &mut seen_paths,
            &mut seen_ids,
            ComputeEnvPreset {
                id: "python".to_string(),
                kind: "python".to_string(),
                name: "System Python".to_string(),
                version: "3.14".to_string(),
                path: r"D:\software\miniconda\python3.exe".to_string(),
                read_only: true,
                is_default: false,
                managed: false,
            },
        );
        assert_eq!(envs.len(), 1);
    }

    #[test]
    fn push_conda_root_accepts_only_dirs_with_conda_meta() {
        let base = std::env::temp_dir().join(format!("if-conda-test-{}", uuid::Uuid::new_v4()));
        let fake_conda = base.join("custom-miniconda");
        fs::create_dir_all(fake_conda.join("conda-meta")).unwrap();
        let mut roots = Vec::new();
        let mut seen_roots = HashSet::new();
        push_conda_root_if_valid(&mut roots, &mut seen_roots, fake_conda.clone());
        push_conda_root_if_valid(&mut roots, &mut seen_roots, fake_conda.clone());
        push_conda_root_if_valid(&mut roots, &mut seen_roots, base.join("not-conda"));
        let _ = fs::remove_dir_all(&base);
        assert_eq!(roots.len(), 1);
        assert_eq!(roots[0].0, "conda");
    }

    #[test]
    fn parses_conda_environments_txt_and_condarc_and_json() {
        let env_txt = "\
# comment
D:\\software\\miniconda
D:\\software\\miniconda\\envs\\recon-gpu

/opt/miniforge3/envs/rl
";
        let paths = parse_conda_environments_txt(env_txt);
        assert_eq!(paths.len(), 3);
        assert_eq!(paths[0], PathBuf::from(r"D:\software\miniconda"));
        assert_eq!(paths[2], PathBuf::from("/opt/miniforge3/envs/rl"));

        let condarc = "\
channels:
  - conda-forge
envs_dirs:
  - ~/my-conda-envs
  - 'D:\\conda\\envs' # custom
ssl_verify: true
";
        let home = PathBuf::from("/home/tester");
        let dirs = parse_condarc_envs_dirs(condarc, Some(&home));
        assert_eq!(dirs.len(), 2);
        assert_eq!(dirs[0], home.join("my-conda-envs"));
        assert_eq!(dirs[1], PathBuf::from(r"D:\conda\envs"));

        let json_out = r#"{"envs": ["/opt/conda", "/opt/conda/envs/pytorch-gpu"]}"#;
        let json_envs = parse_conda_info_envs_json(json_out);
        assert_eq!(json_envs.len(), 2);
        assert_eq!(json_envs[1], PathBuf::from("/opt/conda/envs/pytorch-gpu"));
        assert!(parse_conda_info_envs_json("not json").is_empty());
    }

    #[test]
    fn parses_windows_registry_conda_and_python_outputs() {
        let reg_uninstall = r#"
HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Uninstall\Miniconda3 py314_26.5.3-2
    DisplayName    REG_SZ    Miniconda3 py314_26.5.3-2 (Python 3.14.6 64-bit)
    InstallLocation    REG_SZ    
    UninstallString    REG_SZ    "D:\software\miniconda\Uninstall-Miniconda3.exe"
    QuietUninstallString    REG_SZ    "D:\software\miniconda\Uninstall-Miniconda3.exe" /S
"#;
        let roots = parse_windows_uninstall_conda_roots(reg_uninstall);
        assert_eq!(roots, vec![PathBuf::from(r"D:\software\miniconda")]);

        let reg_py = r#"
HKEY_CURRENT_USER\Software\Python\PythonCore\3.14\InstallPath
    (Default)    REG_SZ    C:\Users\imagi\AppData\Local\Programs\Python\Python314\
    ExecutablePath    REG_SZ    C:\Users\imagi\AppData\Local\Programs\Python\Python314\python.exe

HKEY_CURRENT_USER\Software\Python\Astral\CPython3.11.15\InstallPath
    ExecutablePath    REG_SZ    C:\Users\imagi\AppData\Roaming\uv\python\cpython-3.11.15\python.exe
"#;
        let exes = parse_windows_python_reg_exes(reg_py);
        assert_eq!(exes.len(), 2);
        assert_eq!(exes[0].0, "3.14");
        assert_eq!(
            exes[1].1,
            PathBuf::from(r"C:\Users\imagi\AppData\Roaming\uv\python\cpython-3.11.15\python.exe")
        );
    }

    #[test]
    fn excludes_managed_data_root_and_normalizes_path_dedup() {
        #[cfg(windows)]
        {
            let root = Path::new(r"D:\ComputeData");
            assert!(is_inside_managed_data_root(
                Path::new(r"d:/computedata/envs/conda/team-env"),
                Some(root)
            ));
            assert!(is_inside_managed_data_root(
                Path::new(r"D:\ComputeData\task\2026-12-30\exp\conda-env"),
                Some(root)
            ));
            assert!(!is_inside_managed_data_root(
                Path::new(r"D:\software\miniconda\envs\recon-gpu"),
                Some(root)
            ));

            let mut envs = Vec::new();
            let mut seen_paths = HashSet::new();
            let mut seen_ids = HashSet::new();
            push_unique_env(
                &mut envs,
                &mut seen_paths,
                &mut seen_ids,
                ComputeEnvPreset {
                    id: "conda:rl".to_string(),
                    kind: "conda".to_string(),
                    name: "Conda (rl)".to_string(),
                    version: "3.11".to_string(),
                    path: r"D:\software\miniconda\envs\rl\python.exe".to_string(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
            push_unique_env(
                &mut envs,
                &mut seen_paths,
                &mut seen_ids,
                ComputeEnvPreset {
                    id: "conda:rl2".to_string(),
                    kind: "conda".to_string(),
                    name: "Conda (rl2)".to_string(),
                    version: "3.11".to_string(),
                    path: "d:/software/miniconda/envs/rl/python.exe".to_string(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
            assert_eq!(envs.len(), 1);
        }

        #[cfg(not(windows))]
        {
            let root = Path::new("/data/compute");
            assert!(is_inside_managed_data_root(
                Path::new("/data/compute/envs/conda/team-env"),
                Some(root)
            ));
            assert!(is_inside_managed_data_root(
                Path::new("/data/compute/task/2026-12-30/exp/conda-env"),
                Some(root)
            ));
            assert!(!is_inside_managed_data_root(
                Path::new("/opt/miniconda/envs/recon-gpu"),
                Some(root)
            ));

            let mut envs = Vec::new();
            let mut seen_paths = HashSet::new();
            let mut seen_ids = HashSet::new();
            push_unique_env(
                &mut envs,
                &mut seen_paths,
                &mut seen_ids,
                ComputeEnvPreset {
                    id: "conda:rl".to_string(),
                    kind: "conda".to_string(),
                    name: "Conda (rl)".to_string(),
                    version: "3.11".to_string(),
                    path: "/opt/miniconda/envs/rl/bin/python".to_string(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
            push_unique_env(
                &mut envs,
                &mut seen_paths,
                &mut seen_ids,
                ComputeEnvPreset {
                    id: "conda:rl2".to_string(),
                    kind: "conda".to_string(),
                    name: "Conda (rl2)".to_string(),
                    version: "3.11".to_string(),
                    path: "/opt/miniconda/envs/rl/bin/python/".to_string(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
            assert_eq!(envs.len(), 1);
        }
    }

    #[test]
    fn sanitizes_and_applies_env_name_overrides() {
        assert_eq!(sanitize_env_name("  MuJoCo 5090  ").unwrap(), "MuJoCo 5090");
        assert_eq!(sanitize_env_name("   ").unwrap(), "");
        assert!(sanitize_env_name("bad\nname").is_err());
        assert!(sanitize_env_name(&"a".repeat(MAX_ENV_NAME_CHARS + 1)).is_err());

        let mut envs = vec![
            ComputeEnvPreset {
                id: "conda:shared:mujoco-gpu".to_string(),
                kind: "conda".to_string(),
                name: "Conda (mujoco-gpu)".to_string(),
                version: "Python 3.11".to_string(),
                path: "/data/envs/conda/mujoco-gpu/bin/python".to_string(),
                read_only: false,
                is_default: false,
                managed: true,
            },
            ComputeEnvPreset {
                id: "matlab:r2024b".to_string(),
                kind: "matlab".to_string(),
                name: "MATLAB R2024b".to_string(),
                version: "R2024b".to_string(),
                path: "/usr/local/MATLAB/R2024b/bin/matlab".to_string(),
                read_only: true,
                is_default: false,
                managed: false,
            },
        ];
        let mut overrides = HashMap::new();
        overrides.insert("CONDA:SHARED:MUJOCO-GPU".to_string(), "MuJoCo GPU 5090".to_string());
        overrides.insert("matlab:r2024b".to_string(), "   ".to_string());

        apply_name_overrides(&mut envs, &overrides);
        assert_eq!(envs[0].name, "MuJoCo GPU 5090");
        assert_eq!(envs[1].name, "MATLAB R2024b");
    }
}
