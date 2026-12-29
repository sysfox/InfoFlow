use agent_common::protocol::ComputeEnvPreset;
use std::collections::HashSet;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

pub const READONLY_CONDA_SKIP_REASON: &str =
    "auto_install_requirements skipped: target environment is a read-only host Conda/Mamba/system environment; select workspace isolated venv to install requirements.txt";

pub const READONLY_OTHER_SKIP_REASON: &str =
    "auto_install_requirements skipped: target environment is read-only";

/// Determines whether `requirements.txt` auto-installation is permitted for `preset`.
/// Host Conda/Mamba and read-only presets are never modified to avoid polluting host Python installs.
pub fn should_auto_install_requirements(
    preset: &ComputeEnvPreset,
    flag: bool,
) -> (bool, Option<&'static str>) {
    if !flag {
        return (false, None);
    }
    let kind = preset.kind.trim().to_ascii_lowercase();
    if matches!(kind.as_str(), "conda" | "mamba" | "micromamba") {
        return (false, Some(READONLY_CONDA_SKIP_REASON));
    }
    if preset.read_only {
        return (false, Some(READONLY_OTHER_SKIP_REASON));
    }
    if kind == "venv" {
        return (true, None);
    }
    (false, Some(READONLY_OTHER_SKIP_REASON))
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
    let mut envs = Vec::new();
    let mut seen_paths = HashSet::new();
    let mut seen_ids = HashSet::new();

    detect_matlab(&mut envs, &mut seen_paths, &mut seen_ids);
    detect_uv(&mut envs, &mut seen_paths, &mut seen_ids);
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
    });

    envs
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

fn detect_conda_mamba(
    envs: &mut Vec<ComputeEnvPreset>,
    seen: &mut HashSet<String>,
    seen_ids: &mut HashSet<String>,
) {
    let mut roots: Vec<(String, PathBuf)> = Vec::new();
    let mut seen_roots: HashSet<String> = HashSet::new();

    // 1. Discover custom-path Conda/Mamba installs from CONDA_EXE, PATH conda, and python conda-meta.
    if let Ok(conda_exe) = std::env::var("CONDA_EXE") {
        if let Some(root) = Path::new(&conda_exe).parent().and_then(|p| p.parent()) {
            push_conda_root_if_valid(&mut roots, &mut seen_roots, root.to_path_buf());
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
                push_conda_root_if_valid(&mut roots, &mut seen_roots, root.to_path_buf());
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
                push_conda_root_if_valid(&mut roots, &mut seen_roots, candidate.to_path_buf());
            }
        }
    }

    // 2. Standard default installation directories.
    #[cfg(windows)]
    {
        if let Ok(prof) = std::env::var("USERPROFILE") {
            let hp = PathBuf::from(prof);
            for d in [hp.join("miniconda3"), hp.join("anaconda3"), hp.join("miniforge3"), hp.join("mambaforge")] {
                push_conda_root_if_valid(&mut roots, &mut seen_roots, d);
            }
        }
        for d in [PathBuf::from(r"C:\ProgramData\miniconda3"), PathBuf::from(r"C:\ProgramData\anaconda3")] {
            push_conda_root_if_valid(&mut roots, &mut seen_roots, d);
        }
    }
    #[cfg(not(windows))]
    {
        if let Ok(home) = std::env::var("HOME") {
            let hp = PathBuf::from(home);
            for d in [hp.join("miniconda3"), hp.join("anaconda3"), hp.join("miniforge3"), hp.join("mambaforge")] {
                push_conda_root_if_valid(&mut roots, &mut seen_roots, d);
            }
        }
        for d in [PathBuf::from("/opt/conda"), PathBuf::from("/opt/miniforge3")] {
            push_conda_root_if_valid(&mut roots, &mut seen_roots, d);
        }
    }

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
    fn skips_auto_install_on_readonly_host_conda() {
        let conda = ComputeEnvPreset {
            id: "conda:rl".to_string(),
            kind: "conda".to_string(),
            name: "Conda (rl)".to_string(),
            version: "Python 3.11".to_string(),
            path: "/opt/conda/envs/rl/bin/python".to_string(),
            read_only: true,
            is_default: false,
        };
        let mamba = ComputeEnvPreset {
            id: "mamba:sim".to_string(),
            kind: "mamba".to_string(),
            name: "Mamba (sim)".to_string(),
            version: "Python 3.11".to_string(),
            path: "/opt/miniforge3/envs/sim/bin/python".to_string(),
            read_only: false, // Even if mis-flagged, conda/mamba kinds are protected.
            is_default: false,
        };
        let venv = ComputeEnvPreset {
            id: "venv".to_string(),
            kind: "venv".to_string(),
            name: "Workspace Isolated Python venv".to_string(),
            version: String::new(),
            path: String::new(),
            read_only: false,
            is_default: true,
        };

        let (allow_conda, reason_conda) = should_auto_install_requirements(&conda, true);
        assert!(!allow_conda);
        assert!(reason_conda.unwrap_or("").contains("read-only host Conda/Mamba"));

        let (allow_mamba, reason_mamba) = should_auto_install_requirements(&mamba, true);
        assert!(!allow_mamba);
        assert!(reason_mamba.is_some());

        let (allow_venv, reason_venv) = should_auto_install_requirements(&venv, true);
        assert!(allow_venv);
        assert!(reason_venv.is_none());

        let (allow_flag_off, reason_off) = should_auto_install_requirements(&venv, false);
        assert!(!allow_flag_off);
        assert!(reason_off.is_none());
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
