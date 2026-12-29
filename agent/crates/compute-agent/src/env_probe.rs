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

    detect_matlab(&mut envs, &mut seen_paths);
    detect_uv(&mut envs, &mut seen_paths);
    detect_conda_mamba(&mut envs, &mut seen_paths);
    detect_python(&mut envs, &mut seen_paths);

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
    preset: ComputeEnvPreset,
) {
    let key = preset.path.to_ascii_lowercase();
    if !key.is_empty() && !seen_paths.insert(key) {
        return;
    }
    envs.push(preset);
}

fn detect_matlab(envs: &mut Vec<ComputeEnvPreset>, seen: &mut HashSet<String>) {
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
        reg_cmd.args(["query", r"HKLM\SOFTWARE\MathWorks\MATLAB"]);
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
                            q.args(["query", sub, "/v", "MATLABROOT"]);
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
    for comp in path.components() {
        let s = comp.as_os_str().to_string_lossy();
        if s.len() >= 6 && s.starts_with('R') && s[1..5].chars().all(|c| c.is_ascii_digit()) {
            return s.into_owned();
        }
    }
    String::new()
}

fn detect_uv(envs: &mut Vec<ComputeEnvPreset>, seen: &mut HashSet<String>) {
    let bin = if cfg!(windows) { "uv.exe" } else { "uv" };
    if let Some(p) = which_in_path(bin) {
        let version = probe_version(&p, &["--version"]).unwrap_or_default();
        push_unique_env(
            envs,
            seen,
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

fn detect_conda_mamba(envs: &mut Vec<ComputeEnvPreset>, seen: &mut HashSet<String>) {
    let mut roots: Vec<(String, PathBuf)> = Vec::new();
    #[cfg(windows)]
    {
        if let Ok(prof) = std::env::var("USERPROFILE") {
            let hp = PathBuf::from(prof);
            roots.push(("conda".into(), hp.join("miniconda3")));
            roots.push(("conda".into(), hp.join("anaconda3")));
            roots.push(("mamba".into(), hp.join("miniforge3")));
            roots.push(("mamba".into(), hp.join("mambaforge")));
        }
        roots.push(("conda".into(), PathBuf::from(r"C:\ProgramData\miniconda3")));
        roots.push(("conda".into(), PathBuf::from(r"C:\ProgramData\anaconda3")));
    }
    #[cfg(not(windows))]
    {
        if let Ok(home) = std::env::var("HOME") {
            let hp = PathBuf::from(home);
            roots.push(("conda".into(), hp.join("miniconda3")));
            roots.push(("conda".into(), hp.join("anaconda3")));
            roots.push(("mamba".into(), hp.join("miniforge3")));
            roots.push(("mamba".into(), hp.join("mambaforge")));
        }
        roots.push(("conda".into(), PathBuf::from("/opt/conda")));
        roots.push(("mamba".into(), PathBuf::from("/opt/miniforge3")));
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

fn detect_python(envs: &mut Vec<ComputeEnvPreset>, seen: &mut HashSet<String>) {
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
    cmd.args(args);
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
        cmd.args(["venv", &venv_dir.to_string_lossy()]);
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
        cmd.args(*args).arg(&venv_dir);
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
    }
}
