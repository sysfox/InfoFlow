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
    // 1. Check PATH preferring faster mamba/micromamba then conda.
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
        if let Some(p) = which_in_path(bin) {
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
    collect_conda_roots(&mut roots, &mut seen_roots);
    for (_, root) in roots {
        let candidates: Vec<PathBuf> = if cfg!(windows) {
            vec![
                root.join("Scripts").join("mamba.exe"),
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

pub fn detect_environments() -> Vec<ComputeEnvPreset> {
    detect_environments_with_config(None, &HashMap::new())
}

pub fn detect_environments_with_config(
    data_root: Option<&Path>,
    overrides: &HashMap<String, bool>,
) -> Vec<ComputeEnvPreset> {
    let mut envs = Vec::new();
    let mut seen_paths = HashSet::new();
    let mut seen_ids = HashSet::new();

    detect_matlab(&mut envs, &mut seen_paths, &mut seen_ids);
    detect_uv(&mut envs, &mut seen_paths, &mut seen_ids);
    if let Some(root) = data_root {
        detect_managed_shared_conda(root, &mut envs, &mut seen_paths, &mut seen_ids);
    }
    detect_conda_mamba(&mut envs, &mut seen_paths, &mut seen_ids);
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
    envs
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

fn push_unique_env(
    envs: &mut Vec<ComputeEnvPreset>,
    seen_paths: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
    preset: ComputeEnvPreset,
) {
    let path_key = preset.path.to_ascii_lowercase();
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
    if let Some(p) = which_in_path(if cfg!(windows) { "matlab.exe" } else { "matlab" }) {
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
    if let Some(p) = which_in_path(bin) {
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

fn push_conda_root_if_valid(
    roots: &mut Vec<(String, PathBuf)>,
    seen_roots: &mut HashSet<String>,
    root: PathBuf,
) {
    if !root.is_dir() || !root.join("conda-meta").is_dir() {
        return;
    }
    let key = root.to_string_lossy().to_ascii_lowercase();
    if !seen_roots.insert(key.clone()) {
        return;
    }
    let kind = if key.contains("miniforge") || key.contains("mambaforge") || key.contains("micromamba") {
        "mamba"
    } else {
        "conda"
    };
    roots.push((kind.to_string(), root));
}

fn collect_conda_roots(roots: &mut Vec<(String, PathBuf)>, seen_roots: &mut HashSet<String>) {
    // 1. Discover custom-path Conda/Mamba installs from CONDA_EXE, PATH conda, and python conda-meta.
    if let Ok(conda_exe) = std::env::var("CONDA_EXE") {
        if let Some(root) = Path::new(&conda_exe).parent().and_then(|p| p.parent()) {
            push_conda_root_if_valid(roots, seen_roots, root.to_path_buf());
        }
    }
    let conda_bins: &[&str] = if cfg!(windows) {
        &["conda.exe", "conda.bat"]
    } else {
        &["conda", "mamba"]
    };
    for bin in conda_bins {
        if let Some(p) = which_in_path(bin) {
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
        if let Some(p) = which_in_path(bin) {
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
                push_conda_root_if_valid(roots, seen_roots, candidate.to_path_buf());
            }
        }
    }

    // 2. Standard default installation directories.
    #[cfg(windows)]
    {
        if let Ok(prof) = std::env::var("USERPROFILE") {
            let hp = PathBuf::from(prof);
            for d in [hp.join("miniconda3"), hp.join("anaconda3"), hp.join("miniforge3"), hp.join("mambaforge")] {
                push_conda_root_if_valid(roots, seen_roots, d);
            }
        }
        for d in [PathBuf::from(r"C:\ProgramData\miniconda3"), PathBuf::from(r"C:\ProgramData\anaconda3")] {
            push_conda_root_if_valid(roots, seen_roots, d);
        }
    }
    #[cfg(not(windows))]
    {
        if let Ok(home) = std::env::var("HOME") {
            let hp = PathBuf::from(home);
            for d in [hp.join("miniconda3"), hp.join("anaconda3"), hp.join("miniforge3"), hp.join("mambaforge")] {
                push_conda_root_if_valid(roots, seen_roots, d);
            }
        }
        for d in [PathBuf::from("/opt/conda"), PathBuf::from("/opt/miniforge3")] {
            push_conda_root_if_valid(roots, seen_roots, d);
        }
    }
}

fn detect_conda_mamba(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let mut roots: Vec<(String, PathBuf)> = Vec::new();
    let mut seen_roots: HashSet<String> = HashSet::new();
    collect_conda_roots(&mut roots, &mut seen_roots);

    for (kind, root) in roots {
        if !root.is_dir() {
            continue;
        }
        let base_py = if cfg!(windows) {
            root.join("python.exe")
        } else {
            root.join("bin").join("python")
        };
        if base_py.is_file() {
            let ver = probe_version(&base_py, &["--version"]).unwrap_or_default();
            push_unique_env(
                envs,
                seen,
                seen_ids,
                ComputeEnvPreset {
                    id: format!("{}:base", kind),
                    kind: kind.clone(),
                    name: format!("{} base", capitalize(&kind)),
                    version: ver,
                    path: base_py.to_string_lossy().into_owned(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
        }
        let sub_envs = root.join("envs");
        if let Ok(entries) = fs::read_dir(&sub_envs) {
            for entry in entries.flatten() {
                let env_dir = entry.path();
                if !env_dir.is_dir() {
                    continue;
                }
                let env_name = entry.file_name().to_string_lossy().into_owned();
                if env_name.starts_with('.') {
                    continue;
                }
                let py = if cfg!(windows) {
                    env_dir.join("python.exe")
                } else {
                    env_dir.join("bin").join("python")
                };
                if py.is_file() {
                    let ver = probe_version(&py, &["--version"]).unwrap_or_default();
                    push_unique_env(
                        envs,
                        seen,
                        seen_ids,
                        ComputeEnvPreset {
                            id: format!("{}:{}", kind, env_name),
                            kind: kind.clone(),
                            name: format!("{} ({})", capitalize(&kind), env_name),
                            version: ver,
                            path: py.to_string_lossy().into_owned(),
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
        if let Some(p) = which_in_path(name) {
            // Skip Windows Store alias stub when it's just AppExecutionAlias redirecting to store.
            let lower = p.to_string_lossy().to_ascii_lowercase();
            if lower.contains("windowsapps") {
                continue;
            }
            let ver = probe_version(&p, &["--version"]).unwrap_or_default();
            push_unique_env(
                envs,
                seen,
                seen_ids,
                ComputeEnvPreset {
                    id: "python".to_string(),
                    kind: "python".to_string(),
                    name: "System Python".to_string(),
                    version: ver,
                    path: p.to_string_lossy().into_owned(),
                    read_only: true,
                    is_default: false,
                    managed: false,
                },
            );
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
}
