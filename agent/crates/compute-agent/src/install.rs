use crate::config::AGENT_VERSION;
use serde::{Deserialize, Serialize};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use tracing::{info, warn};

#[cfg(windows)]
const CREATE_NO_WINDOW: u32 = 0x0800_0000;
#[cfg(windows)]
const CREATE_NEW_PROCESS_GROUP: u32 = 0x0000_0200;
#[cfg(windows)]
const RUN_REG_KEY: &str = r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run";
#[cfg(windows)]
const RUN_REG_NAME: &str = "InfoFlowComputeAgent";
#[cfg(windows)]
const UNINSTALL_REG_KEY: &str =
    r"HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\InfoFlowComputeAgent";
#[cfg(windows)]
const SINGLE_INSTANCE_MUTEX_NAME: &str = r"Local\InfoFlowComputeAgentSingleInstance";

pub fn standard_install_binary_path() -> Result<PathBuf, String> {
    #[cfg(windows)]
    {
        let base = std::env::var_os("LOCALAPPDATA")
            .map(PathBuf::from)
            .ok_or_else(|| "LOCALAPPDATA not set".to_string())?;
        Ok(base.join("InfoFlowCompute").join("infoflow-compute-agent.exe"))
    }
    #[cfg(not(windows))]
    {
        let home = std::env::var_os("HOME")
            .map(PathBuf::from)
            .ok_or_else(|| "HOME not set".to_string())?;
        Ok(home.join(".local").join("bin").join("infoflow-compute-agent"))
    }
}

pub fn is_running_from_standard_dir() -> bool {
    let Ok(current) = std::env::current_exe() else {
        return false;
    };
    let Ok(target) = standard_install_binary_path() else {
        return false;
    };
    current
        .canonicalize()
        .ok()
        .zip(target.canonicalize().ok())
        .is_some_and(|(a, b)| a == b)
}

pub fn install_binary_to_path(src: &Path, target: &Path) -> Result<PathBuf, String> {
    if let Some((a, b)) = src.canonicalize().ok().zip(target.canonicalize().ok()) {
        if a == b {
            return Ok(target.to_path_buf());
        }
    }
    let parent = target
        .parent()
        .filter(|p| !p.as_os_str().is_empty())
        .ok_or_else(|| format!("target path has no parent directory: {}", target.display()))?;
    fs::create_dir_all(parent)
        .map_err(|e| format!("cannot create {}: {}", parent.display(), e))?;

    let tmp_name = format!(
        "infoflow-compute-agent.installing.{}",
        uuid::Uuid::new_v4()
    );
    let tmp = parent.join(tmp_name);
    fs::copy(src, &tmp).map_err(|e| format!("cannot copy to {}: {}", tmp.display(), e))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(&tmp, fs::Permissions::from_mode(0o755));
    }

    #[cfg(windows)]
    {
        if target.exists() {
            if fs::remove_file(target).is_err() {
                let old_path = target.with_extension("old");
                let _ = fs::remove_file(&old_path);
                if let Err(e) = fs::rename(target, &old_path) {
                    let _ = fs::remove_file(&tmp);
                    return Err(format!("cannot move existing {}: {}", target.display(), e));
                }
                if let Err(e) = fs::rename(&tmp, target) {
                    let _ = fs::rename(&old_path, target);
                    let _ = fs::remove_file(&tmp);
                    return Err(format!("cannot replace {}: {}", target.display(), e));
                }
                return Ok(target.to_path_buf());
            }
        }
        fs::rename(&tmp, target).map_err(|e| {
            let _ = fs::remove_file(&tmp);
            format!("cannot replace {}: {}", target.display(), e)
        })?;
    }

    #[cfg(not(windows))]
    {
        fs::rename(&tmp, target).map_err(|e| {
            let _ = fs::remove_file(&tmp);
            format!("cannot replace {}: {}", target.display(), e)
        })?;
    }

    Ok(target.to_path_buf())
}

pub fn install_self_to_standard_dir() -> Result<PathBuf, String> {
    let current =
        std::env::current_exe().map_err(|e| format!("cannot locate current executable: {}", e))?;
    let target = standard_install_binary_path()?;
    install_binary_to_path(&current, &target)
}

pub fn format_windows_uninstall_command(exe: &Path, cfg_path: &Path) -> String {
    format!(
        "\"{}\" uninstall --config \"{}\" --purge",
        exe.display(),
        cfg_path.display()
    )
}

pub fn is_safe_windows_purge_dir(dir: &Path, local_app_data: &Path) -> bool {
    let Ok(canon_dir) = dir.canonicalize() else {
        return false;
    };
    let Ok(canon_base) = local_app_data.canonicalize() else {
        return false;
    };
    canon_dir == canon_base.join("InfoFlowCompute")
}

#[cfg(windows)]
fn run_reg_hidden(args: &[&str]) -> Result<(), String> {
    use std::os::windows::process::CommandExt;
    let out = std::process::Command::new("reg")
        .args(args)
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .map_err(|e| format!("reg command failed: {}", e))?;
    if !out.status.success() {
        return Err(String::from_utf8_lossy(&out.stderr).trim().to_string());
    }
    Ok(())
}

#[cfg(windows)]
fn windows_start_menu_shortcut_path() -> Option<PathBuf> {
    let appdata = std::env::var_os("APPDATA")?;
    Some(
        PathBuf::from(appdata)
            .join("Microsoft")
            .join("Windows")
            .join("Start Menu")
            .join("Programs")
            .join("InfoFlow Compute.lnk"),
    )
}

pub fn register_login_autostart(exe: &Path, cfg_path: &Path) -> Result<(), String> {
    #[cfg(windows)]
    {
        let val = format!("\"{}\" run --config \"{}\"", exe.display(), cfg_path.display());
        run_reg_hidden(&[
            "add",
            RUN_REG_KEY,
            "/v",
            RUN_REG_NAME,
            "/t",
            "REG_SZ",
            "/d",
            &val,
            "/f",
        ])?;
        Ok(())
    }
    #[cfg(not(windows))]
    {
        let has_systemd_user = std::process::Command::new("systemctl")
            .args(["--user", "show-environment"])
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null())
            .status()
            .is_ok_and(|s| s.success());

        let home = std::env::var_os("HOME")
            .map(PathBuf::from)
            .ok_or_else(|| "HOME not set".to_string())?;
        if has_systemd_user {
            let cfg_base = std::env::var_os("XDG_CONFIG_HOME")
                .filter(|v| !v.is_empty())
                .map(PathBuf::from)
                .unwrap_or_else(|| home.join(".config"));
            let unit_dir = cfg_base.join("systemd").join("user");
            fs::create_dir_all(&unit_dir)
                .map_err(|e| format!("cannot create {}: {}", unit_dir.display(), e))?;
            let unit_content = format!(
                "[Unit]\nDescription=InfoFlow Compute Node Agent\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=\"{}\" run --config \"{}\"\nRestart=always\nRestartSec=5\nLimitNOFILE=65536\n\n[Install]\nWantedBy=default.target\n",
                exe.display(),
                cfg_path.display()
            );
            fs::write(unit_dir.join("infoflow-compute-agent.service"), unit_content)
                .map_err(|e| format!("cannot write systemd user unit: {}", e))?;
            let _ = std::process::Command::new("systemctl")
                .args(["--user", "daemon-reload"])
                .status();
            let _ = std::process::Command::new("systemctl")
                .args(["--user", "enable", "infoflow-compute-agent.service"])
                .status();
            return Ok(());
        }

        let dir = home.join(".config").join("autostart");
        fs::create_dir_all(&dir).map_err(|e| format!("cannot create {}: {}", dir.display(), e))?;
        let desktop = format!(
            "[Desktop Entry]\nType=Application\nName=InfoFlow Compute Node\nExec=\"{}\" run --config \"{}\"\nTerminal=false\nX-GNOME-Autostart-enabled=true\n",
            exe.display(),
            cfg_path.display()
        );
        fs::write(dir.join("infoflow-compute-agent.desktop"), desktop)
            .map_err(|e| format!("cannot write autostart file: {}", e))
    }
}

pub fn register_desktop_integration(exe: &Path, cfg_path: &Path) {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        let install_loc = exe
            .parent()
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or_default();
        let uninstall_cmd = format_windows_uninstall_command(exe, cfg_path);
        let reg_entries: &[(&[&str], &str)] = &[
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "DisplayName",
                    "/t",
                    "REG_SZ",
                    "/d",
                    "InfoFlow Compute Agent",
                    "/f",
                ],
                "DisplayName",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "DisplayVersion",
                    "/t",
                    "REG_SZ",
                    "/d",
                    AGENT_VERSION,
                    "/f",
                ],
                "DisplayVersion",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "Publisher",
                    "/t",
                    "REG_SZ",
                    "/d",
                    "InfoFlow",
                    "/f",
                ],
                "Publisher",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "InstallLocation",
                    "/t",
                    "REG_SZ",
                    "/d",
                    &install_loc,
                    "/f",
                ],
                "InstallLocation",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "NoModify",
                    "/t",
                    "REG_DWORD",
                    "/d",
                    "1",
                    "/f",
                ],
                "NoModify",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "NoRepair",
                    "/t",
                    "REG_DWORD",
                    "/d",
                    "1",
                    "/f",
                ],
                "NoRepair",
            ),
            (
                &[
                    "add",
                    UNINSTALL_REG_KEY,
                    "/v",
                    "UninstallString",
                    "/t",
                    "REG_SZ",
                    "/d",
                    &uninstall_cmd,
                    "/f",
                ],
                "UninstallString",
            ),
        ];
        for (args, field) in reg_entries {
            if let Err(e) = run_reg_hidden(args) {
                warn!(field, error = %e, "failed to write Windows Uninstall registry field");
            }
        }

        if let Some(lnk_path) = windows_start_menu_shortcut_path() {
            if let Some(lnk_dir) = lnk_path.parent() {
                let _ = fs::create_dir_all(lnk_dir);
            }
            let ps_script = "$ws = New-Object -ComObject WScript.Shell; $s = $ws.CreateShortcut($env:INFOFLOW_LNK_PATH); $s.TargetPath = $env:INFOFLOW_LNK_TARGET; $s.WorkingDirectory = $env:INFOFLOW_LNK_WORKDIR; $s.Save()";
            match std::process::Command::new("powershell.exe")
                .args([
                    "-NoProfile",
                    "-NonInteractive",
                    "-WindowStyle",
                    "Hidden",
                    "-Command",
                    ps_script,
                ])
                .env("INFOFLOW_LNK_PATH", &lnk_path)
                .env("INFOFLOW_LNK_TARGET", exe)
                .env("INFOFLOW_LNK_WORKDIR", &install_loc)
                .creation_flags(CREATE_NO_WINDOW)
                .output()
            {
                Ok(out) if !out.status.success() => {
                    warn!(
                        error = %String::from_utf8_lossy(&out.stderr).trim(),
                        "failed to create Start Menu shortcut"
                    );
                }
                Err(e) => {
                    warn!(error = %e, "failed to launch powershell for Start Menu shortcut");
                }
                _ => {
                    info!(path = %lnk_path.display(), "created Start Menu shortcut");
                }
            }
        }
    }
    #[cfg(not(windows))]
    {
        let _ = (exe, cfg_path);
    }
}

pub struct SingleInstanceGuard {
    #[cfg(windows)]
    handle: windows_sys::Win32::Foundation::HANDLE,
    #[cfg(not(windows))]
    _file: fs::File,
}

#[cfg(windows)]
unsafe impl Send for SingleInstanceGuard {}
#[cfg(windows)]
unsafe impl Sync for SingleInstanceGuard {}

impl SingleInstanceGuard {
    pub fn try_acquire(cfg_path: &Path) -> Result<Option<Self>, String> {
        #[cfg(windows)]
        {
            let _ = cfg_path;
            use std::ffi::OsStr;
            use std::os::windows::ffi::OsStrExt;
            use windows_sys::Win32::Foundation::{
                CloseHandle, GetLastError, ERROR_ALREADY_EXISTS,
            };
            use windows_sys::Win32::System::Threading::CreateMutexW;

            let wide_name: Vec<u16> = OsStr::new(SINGLE_INSTANCE_MUTEX_NAME)
                .encode_wide()
                .chain(std::iter::once(0))
                .collect();
            unsafe {
                let handle = CreateMutexW(std::ptr::null(), 0, wide_name.as_ptr());
                if handle == 0 {
                    return Err(format!("CreateMutexW failed: {}", GetLastError()));
                }
                if GetLastError() == ERROR_ALREADY_EXISTS {
                    CloseHandle(handle);
                    return Ok(None);
                }
                Ok(Some(Self { handle }))
            }
        }
        #[cfg(not(windows))]
        {
            use std::os::unix::io::AsRawFd;
            let parent = cfg_path
                .parent()
                .filter(|p| !p.as_os_str().is_empty())
                .unwrap_or_else(|| Path::new("."));
            fs::create_dir_all(parent)
                .map_err(|e| format!("cannot create {}: {}", parent.display(), e))?;
            let lock_path = parent.join("agent.lock");
            let file = fs::OpenOptions::new()
                .create(true)
                .read(true)
                .write(true)
                .open(&lock_path)
                .map_err(|e| format!("cannot open lock file {}: {}", lock_path.display(), e))?;
            let rc = unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) };
            if rc != 0 {
                let err = std::io::Error::last_os_error();
                if err.raw_os_error() == Some(libc::EWOULDBLOCK)
                    || err.raw_os_error() == Some(libc::EAGAIN)
                {
                    return Ok(None);
                }
                return Err(format!("flock failed on {}: {}", lock_path.display(), err));
            }
            Ok(Some(Self { _file: file }))
        }
    }
}

impl Drop for SingleInstanceGuard {
    fn drop(&mut self) {
        #[cfg(windows)]
        unsafe {
            windows_sys::Win32::Foundation::CloseHandle(self.handle);
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct RuntimeState {
    pub port: u16,
    pub pid: u32,
}

pub fn runtime_state_path(cfg_path: &Path) -> PathBuf {
    let parent = cfg_path
        .parent()
        .filter(|p| !p.as_os_str().is_empty())
        .unwrap_or_else(|| Path::new("."));
    parent.join("runtime.json")
}

pub fn write_runtime_state(cfg_path: &Path, port: u16) -> Result<(), String> {
    let path = runtime_state_path(cfg_path);
    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            fs::create_dir_all(parent)
                .map_err(|e| format!("cannot create {}: {}", parent.display(), e))?;
        }
    }
    let state = RuntimeState {
        port,
        pid: std::process::id(),
    };
    let encoded = serde_json::to_vec(&state)
        .map_err(|e| format!("failed to serialize runtime state: {}", e))?;

    let tmp = path.with_extension(format!("tmp.{}", uuid::Uuid::new_v4()));
    let mut opts = fs::OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600);
    }
    let mut f = opts
        .open(&tmp)
        .map_err(|e| format!("cannot create temp runtime state: {}", e))?;
    let res = f
        .write_all(&encoded)
        .and_then(|_| f.sync_all())
        .map_err(|e| format!("cannot write runtime state: {}", e));
    drop(f);
    if let Err(e) = res {
        let _ = fs::remove_file(&tmp);
        return Err(e);
    }
    fs::rename(&tmp, &path).map_err(|e| {
        let _ = fs::remove_file(&tmp);
        format!("cannot replace runtime state: {}", e)
    })?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(&path, fs::Permissions::from_mode(0o600));
    }
    Ok(())
}

pub fn read_runtime_port(cfg_path: &Path) -> Option<u16> {
    let data = fs::read_to_string(runtime_state_path(cfg_path)).ok()?;
    let state: RuntimeState = serde_json::from_str(&data).ok()?;
    (state.port > 0).then_some(state.port)
}

pub fn spawn_handoff_daemon(
    installed_exe: &Path,
    cfg_path: &Path,
    wait_pid: u32,
) -> Result<(), String> {
    let mut cmd = std::process::Command::new(installed_exe);
    cmd.args([
        "run",
        "--config",
        &cfg_path.to_string_lossy(),
        "--wait-pid",
        &wait_pid.to_string(),
    ])
    .stdin(std::process::Stdio::null())
    .stdout(std::process::Stdio::null())
    .stderr(std::process::Stdio::null());

    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP);
    }
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        unsafe {
            cmd.pre_exec(|| {
                let _ = libc::setsid();
                Ok(())
            });
        }
    }

    cmd.spawn()
        .map_err(|e| format!("failed to spawn background daemon {}: {}", installed_exe.display(), e))?;
    Ok(())
}

pub fn purge_installation(cfg_path: &Path) -> Result<(), String> {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        let _ = run_reg_hidden(&["delete", RUN_REG_KEY, "/v", RUN_REG_NAME, "/f"]);
        let _ = run_reg_hidden(&["delete", UNINSTALL_REG_KEY, "/f"]);
        if let Some(lnk) = windows_start_menu_shortcut_path() {
            let _ = fs::remove_file(lnk);
        }
        let _ = fs::remove_file(cfg_path);
        let _ = fs::remove_file(runtime_state_path(cfg_path));
        if let Some(parent) = cfg_path.parent() {
            let _ = fs::remove_file(parent.join("agent.lock"));
        }

        if let (Some(local_app_data), Ok(std_exe)) = (
            std::env::var_os("LOCALAPPDATA").map(PathBuf::from),
            standard_install_binary_path(),
        ) {
            if let Some(std_dir) = std_exe.parent() {
                if is_safe_windows_purge_dir(std_dir, &local_app_data) {
                    let old_exe = std_exe.with_extension("old");
                    if std_exe.exists() || old_exe.exists() {
                        // Delayed cleanup only removes the binary + stale backup and removes std_dir only if empty,
                        // preserving any user datasets/artifacts under data/.
                        let cmd_line = format!(
                            "ping 127.0.0.1 -n 3 > nul & del /f /q \"{}\" \"{}\" > nul 2>&1 & rmdir \"{}\" > nul 2>&1",
                            std_exe.display(),
                            old_exe.display(),
                            std_dir.display()
                        );
                        let _ = std::process::Command::new("cmd")
                            .args(["/C", &cmd_line])
                            .creation_flags(CREATE_NO_WINDOW)
                            .spawn();
                    }
                } else {
                    warn!(dir = %std_dir.display(), "refusing delayed purge outside safe directory");
                }
            }
        }
        Ok(())
    }
    #[cfg(not(windows))]
    {
        let home = std::env::var_os("HOME").map(PathBuf::from);
        if let Some(ref h) = home {
            let cfg_base = std::env::var_os("XDG_CONFIG_HOME")
                .filter(|v| !v.is_empty())
                .map(PathBuf::from)
                .unwrap_or_else(|| h.join(".config"));
            let unit_file = cfg_base
                .join("systemd")
                .join("user")
                .join("infoflow-compute-agent.service");
            if unit_file.exists() {
                let _ = std::process::Command::new("systemctl")
                    .args(["--user", "disable", "--now", "infoflow-compute-agent.service"])
                    .status();
                let _ = fs::remove_file(&unit_file);
                let _ = std::process::Command::new("systemctl")
                    .args(["--user", "daemon-reload"])
                    .status();
            }
            let _ = fs::remove_file(
                h.join(".config")
                    .join("autostart")
                    .join("infoflow-compute-agent.desktop"),
            );
        }
        let _ = fs::remove_file(cfg_path);
        let _ = fs::remove_file(runtime_state_path(cfg_path));
        if let Some(parent) = cfg_path.parent() {
            let _ = fs::remove_file(parent.join("agent.lock"));
        }
        if let Ok(std_exe) = standard_install_binary_path() {
            if std_exe.exists() {
                let _ = fs::remove_file(std_exe);
            }
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn install_binary_copies_and_replaces_existing() {
        let dir = std::env::temp_dir().join(format!("infoflow-inst-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).unwrap();
        let src1 = dir.join("src1.bin");
        let src2 = dir.join("src2.bin");
        let dst = dir.join("sub").join("infoflow-compute-agent.bin");
        fs::write(&src1, b"first-binary").unwrap();
        fs::write(&src2, b"second-binary").unwrap();

        let out1 = install_binary_to_path(&src1, &dst).unwrap();
        assert_eq!(out1, dst);
        assert_eq!(fs::read(&dst).unwrap(), b"first-binary");

        let out2 = install_binary_to_path(&src2, &dst).unwrap();
        assert_eq!(out2, dst);
        assert_eq!(fs::read(&dst).unwrap(), b"second-binary");

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn runtime_state_roundtrip() {
        let dir = std::env::temp_dir().join(format!("infoflow-rt-{}", uuid::Uuid::new_v4()));
        let cfg = dir.join("config.toml");
        assert_eq!(read_runtime_port(&cfg), None);
        write_runtime_state(&cfg, 19825).unwrap();
        assert_eq!(read_runtime_port(&cfg), Some(19825));
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn formats_windows_uninstall_command_with_quotes() {
        let cmd = format_windows_uninstall_command(
            Path::new(r"C:\Users\My User\AppData\Local\InfoFlowCompute\infoflow-compute-agent.exe"),
            Path::new(r"C:\Users\My User\AppData\Local\InfoFlowCompute\config.toml"),
        );
        assert_eq!(
            cmd,
            "\"C:\\Users\\My User\\AppData\\Local\\InfoFlowCompute\\infoflow-compute-agent.exe\" uninstall --config \"C:\\Users\\My User\\AppData\\Local\\InfoFlowCompute\\config.toml\" --purge"
        );
    }

    #[test]
    fn safe_windows_purge_dir_enforces_exact_boundary() {
        let base = std::env::temp_dir().join(format!("infoflow-purge-{}", uuid::Uuid::new_v4()));
        let local_app_data = base.join("LocalAppData");
        let good_dir = local_app_data.join("InfoFlowCompute");
        let other_dir = base.join("OtherDir");
        fs::create_dir_all(&good_dir).unwrap();
        fs::create_dir_all(&other_dir).unwrap();

        assert!(is_safe_windows_purge_dir(&good_dir, &local_app_data));
        assert!(!is_safe_windows_purge_dir(&local_app_data, &local_app_data));
        assert!(!is_safe_windows_purge_dir(&other_dir, &local_app_data));
        assert!(!is_safe_windows_purge_dir(
            &good_dir.join("..").join("..").join("OtherDir"),
            &local_app_data
        ));
        assert!(!is_safe_windows_purge_dir(
            &base.join("NonExistent"),
            &local_app_data
        ));

        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn single_instance_guard_blocks_duplicate_until_dropped() {
        let dir = std::env::temp_dir().join(format!("infoflow-lock-{}", uuid::Uuid::new_v4()));
        let cfg = dir.join("config.toml");

        let g1 = SingleInstanceGuard::try_acquire(&cfg).unwrap();
        assert!(g1.is_some());

        let g2 = SingleInstanceGuard::try_acquire(&cfg).unwrap();
        assert!(g2.is_none());

        drop(g1);

        let g3 = SingleInstanceGuard::try_acquire(&cfg).unwrap();
        assert!(g3.is_some());

        let _ = fs::remove_dir_all(&dir);
    }
}
