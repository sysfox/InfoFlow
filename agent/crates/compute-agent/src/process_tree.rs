use std::path::Path;
use std::process::Stdio;
use std::time::Duration;
use tokio::process::Child;

pub struct ProcessTreeHandle {
    #[cfg(windows)]
    job: usize, // HANDLE cast to usize for Send + Sync
    #[cfg(windows)]
    root_pid: u32,
    #[cfg(windows)]
    root_handle: usize, // HANDLE cast to usize for Send + Sync; pins PID identity until Drop
    #[cfg(windows)]
    assigned_to_job: bool,
    #[cfg(unix)]
    pgid: i32,
}

impl ProcessTreeHandle {
    pub fn kill_tree(&self) {
        kill_tree_impl(self);
    }
}

impl Drop for ProcessTreeHandle {
    fn drop(&mut self) {
        #[cfg(windows)]
        {
            if self.root_handle != 0 {
                unsafe {
                    windows_sys::Win32::Foundation::CloseHandle(self.root_handle as _);
                }
                self.root_handle = 0;
            }
            if self.job != 0 {
                unsafe {
                    windows_sys::Win32::Foundation::CloseHandle(self.job as _);
                }
                self.job = 0;
            }
        }
    }
}

pub fn prepare_command_for_tree(cmd: &mut tokio::process::Command) {
    cmd.stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());

    #[cfg(unix)]
    unsafe {
        cmd.pre_exec(|| {
            if libc::setpgid(0, 0) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            Ok(())
        });
    }

    #[cfg(windows)]
    {
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        const CREATE_NEW_PROCESS_GROUP: u32 = 0x0000_0200;
        cmd.creation_flags(CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP);
    }
}

/// Spawns `cmd` and attaches it to a tracked process tree:
/// - Windows: Win32 Job Object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`
/// - Unix: isolated process group (`setpgid(0, 0)`)
pub fn spawn_and_track(
    cmd: &mut tokio::process::Command,
) -> Result<(Child, ProcessTreeHandle), String> {
    prepare_command_for_tree(cmd);
    let child = cmd
        .spawn()
        .map_err(|e| format!("failed to spawn process: {}", e))?;

    #[cfg(windows)]
    {
        use windows_sys::Win32::Foundation::{CloseHandle, GetLastError, HANDLE};
        use windows_sys::Win32::System::JobObjects::{
            AssignProcessToJobObject, CreateJobObjectW, JobObjectExtendedLimitInformation,
            SetInformationJobObject, JOBOBJECT_EXTENDED_LIMIT_INFORMATION,
            JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
        };
        use windows_sys::Win32::System::Threading::{
            OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION, PROCESS_SET_QUOTA, PROCESS_TERMINATE,
        };

        let pid = child
            .id()
            .ok_or_else(|| "spawned child exited before PID capture".to_string())?;
        unsafe {
            let job: HANDLE = CreateJobObjectW(std::ptr::null(), std::ptr::null());
            if job == 0 {
                return Err("CreateJobObjectW failed".into());
            }
            let mut info: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = std::mem::zeroed();
            info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
            let ok = SetInformationJobObject(
                job,
                JobObjectExtendedLimitInformation,
                &info as *const _ as *const _,
                std::mem::size_of::<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>() as u32,
            );
            if ok == 0 {
                CloseHandle(job);
                return Err("SetInformationJobObject failed".into());
            }
            let mut assigned_to_job = false;
            let mut root_handle: usize = 0;
            let proc_handle = OpenProcess(
                PROCESS_QUERY_LIMITED_INFORMATION | PROCESS_SET_QUOTA | PROCESS_TERMINATE,
                0,
                pid,
            );
            if proc_handle != 0 {
                let assigned = AssignProcessToJobObject(job, proc_handle);
                let assign_err = if assigned == 0 { GetLastError() } else { 0 };
                root_handle = proc_handle as usize;
                if assigned != 0 {
                    assigned_to_job = true;
                } else {
                    // May fail if running inside a nested job that forbids breakaway; fallback kills by PID tree.
                    tracing::warn!(pid, err = assign_err, "AssignProcessToJobObject failed; will fall back to PID tree kill");
                }
            } else {
                let open_err = GetLastError();
                tracing::warn!(pid, err = open_err, "OpenProcess failed for Job Object assignment; will fall back to PID tree kill");
            }
            Ok((
                child,
                ProcessTreeHandle {
                    job: job as usize,
                    root_pid: pid,
                    root_handle,
                    assigned_to_job,
                },
            ))
        }
    }

    #[cfg(unix)]
    {
        let pid = child
            .id()
            .ok_or_else(|| "spawned child exited before PID capture".to_string())?;
        Ok((child, ProcessTreeHandle { pgid: pid as i32 }))
    }
}

#[cfg(windows)]
fn kill_pid_tree_windows(pid: u32) {
    use std::os::windows::process::CommandExt;
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::System::Threading::{OpenProcess, TerminateProcess, PROCESS_TERMINATE};

    if pid == 0 {
        return;
    }
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    let taskkill = std::env::var_os("SystemRoot")
        .map(|r| std::path::PathBuf::from(r).join("System32").join("taskkill.exe"))
        .unwrap_or_else(|| std::path::PathBuf::from("taskkill.exe"));
    let _ = std::process::Command::new(taskkill)
        .args(["/T", "/F", "/PID", &pid.to_string()])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW)
        .status();
    unsafe {
        let h = OpenProcess(PROCESS_TERMINATE, 0, pid);
        if h != 0 {
            let _ = TerminateProcess(h, 1);
            CloseHandle(h);
        }
    }
}

#[cfg(any(target_os = "linux", test))]
fn parse_proc_stat_state_and_pgrp(stat: &str) -> Option<(char, i32)> {
    let close_paren = stat.rfind(')')?;
    let rest = stat.get(close_paren + 1..)?.trim_start();
    let mut fields = rest.split_whitespace();
    let state = fields.next()?.chars().next()?;
    let _ppid = fields.next()?;
    let pgrp: i32 = fields.next()?.parse().ok()?;
    Some((state, pgrp))
}

#[cfg(unix)]
fn pgid_has_live_process(pgid: i32) -> bool {
    #[cfg(target_os = "linux")]
    {
        if let Ok(rd) = std::fs::read_dir("/proc") {
            let mut saw_proc = false;
            for entry in rd.flatten() {
                let name = entry.file_name();
                let Some(s) = name.to_str() else { continue };
                if !s.bytes().all(|b| b.is_ascii_digit()) {
                    continue;
                }
                saw_proc = true;
                if let Ok(stat) = std::fs::read_to_string(entry.path().join("stat")) {
                    if let Some((state, proc_pgrp)) = parse_proc_stat_state_and_pgrp(&stat) {
                        if proc_pgrp == pgid && state != 'Z' {
                            return true;
                        }
                    }
                }
            }
            if saw_proc {
                return false;
            }
        }
    }
    unsafe { libc::kill(-pgid, 0) == 0 }
}

fn kill_tree_impl(handle: &ProcessTreeHandle) {
    #[cfg(windows)]
    {
        use windows_sys::Win32::Foundation::GetLastError;
        use windows_sys::Win32::System::JobObjects::TerminateJobObject;
        if handle.assigned_to_job && handle.job != 0 {
            let ok = unsafe { TerminateJobObject(handle.job as _, 1) };
            if ok != 0 {
                return;
            }
            let err = unsafe { GetLastError() };
            tracing::warn!(pid = handle.root_pid, err, "TerminateJobObject failed; falling back to PID tree kill");
        }
        if handle.root_handle != 0 {
            use windows_sys::Win32::System::Threading::GetExitCodeProcess;
            const STILL_ACTIVE: u32 = 259;
            let mut exit_code: u32 = 0;
            let ok = unsafe { GetExitCodeProcess(handle.root_handle as _, &mut exit_code) };
            if ok == 0 || exit_code != STILL_ACTIVE {
                tracing::debug!(
                    pid = handle.root_pid,
                    ok,
                    exit_code,
                    "root process already exited; skipping PID tree fallback to avoid killing a reused PID"
                );
                return;
            }
        }
        kill_pid_tree_windows(handle.root_pid);
    }

    #[cfg(unix)]
    {
        let pgid = handle.pgid;
        if pgid <= 0 {
            return;
        }
        unsafe {
            let _ = libc::kill(-pgid, libc::SIGTERM);
        }
        // Grace period up to 10 seconds before escalating to SIGKILL on -pgid.
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        while std::time::Instant::now() < deadline {
            if !pgid_has_live_process(pgid) {
                return;
            }
            std::thread::sleep(Duration::from_millis(100));
        }
        unsafe {
            let _ = libc::kill(-pgid, libc::SIGKILL);
        }
    }
}

pub async fn kill_tree_async(handle: std::sync::Arc<ProcessTreeHandle>) {
    let _ = tokio::task::spawn_blocking(move || {
        handle.kill_tree();
    })
    .await;
}

pub fn kill_tree_for_dir_unused(_dir: &Path) -> Duration {
    Duration::from_secs(10)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn is_pid_alive(pid: u32) -> bool {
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

    #[tokio::test]
    async fn kill_tree_terminates_nested_descendants() {
        let tmp = std::env::temp_dir().join(format!("infoflow-ptree-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir_all(&tmp).unwrap();
        let pid_file = tmp.join("child.pid");

        #[cfg(windows)]
        let mut cmd = {
            let script = format!(
                "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; Set-Content -Path '{}' -Value $p.Id; Start-Sleep -Seconds 60",
                pid_file.to_string_lossy().replace('\'', "''")
            );
            let mut c = tokio::process::Command::new("powershell.exe");
            c.args(["-NoProfile", "-NonInteractive", "-Command", &script]);
            c
        };

        #[cfg(unix)]
        let mut cmd = {
            let script = format!(
                "sleep 60 & echo $! > '{}'; wait",
                pid_file.to_string_lossy().replace('\'', "'\\''")
            );
            let mut c = tokio::process::Command::new("sh");
            c.args(["-c", &script]);
            c
        };

        let (mut child, handle) = spawn_and_track(&mut cmd).unwrap();

        let mut descendant_pid: Option<u32> = None;
        for _ in 0..80 {
            if let Ok(raw) = std::fs::read_to_string(&pid_file) {
                if let Ok(pid) = raw.trim().parse::<u32>() {
                    descendant_pid = Some(pid);
                    break;
                }
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        let dpid = descendant_pid.expect("descendant PID file should be written");
        assert!(is_pid_alive(dpid), "descendant should be alive before kill_tree");

        let handle_arc = std::sync::Arc::new(handle);
        kill_tree_async(handle_arc).await;
        let _ = tokio::time::timeout(Duration::from_secs(5), child.wait()).await;

        let mut dead = false;
        for _ in 0..50 {
            if !is_pid_alive(dpid) {
                dead = true;
                break;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        assert!(dead, "descendant PID {} should be terminated by kill_tree", dpid);

        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn parses_proc_stat_state_and_pgrp_with_spaces_and_parens() {
        let stat = "4242 (my (weird) proc) Z 100 4242 100 0 -1 4194304";
        assert_eq!(parse_proc_stat_state_and_pgrp(stat), Some(('Z', 4242)));
        let running = "99 (python3) S 1 99 99 0 -1 0";
        assert_eq!(parse_proc_stat_state_and_pgrp(running), Some(('S', 99)));
        assert_eq!(parse_proc_stat_state_and_pgrp("malformed"), None);
    }

    #[cfg(windows)]
    #[tokio::test]
    async fn windows_pid_tree_fallback_kills_unassigned_descendants() {
        let tmp = std::env::temp_dir().join(format!("infoflow-ptree-fb-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir_all(&tmp).unwrap();
        let pid_file = tmp.join("child.pid");
        let script = format!(
            "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; Set-Content -Path '{}' -Value $p.Id; Start-Sleep -Seconds 60",
            pid_file.to_string_lossy().replace('\'', "''")
        );
        let mut cmd = tokio::process::Command::new("powershell.exe");
        cmd.args(["-NoProfile", "-NonInteractive", "-Command", &script]);
        prepare_command_for_tree(&mut cmd);
        let mut child = cmd.spawn().unwrap();
        let root_pid = child.id().unwrap();

        let mut descendant_pid: Option<u32> = None;
        for _ in 0..80 {
            if let Ok(raw) = std::fs::read_to_string(&pid_file) {
                if let Ok(pid) = raw.trim().parse::<u32>() {
                    descendant_pid = Some(pid);
                    break;
                }
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        let dpid = descendant_pid.expect("descendant PID file should be written");
        assert!(is_pid_alive(dpid));

        let root_handle = unsafe {
            windows_sys::Win32::System::Threading::OpenProcess(
                windows_sys::Win32::System::Threading::PROCESS_QUERY_LIMITED_INFORMATION
                    | windows_sys::Win32::System::Threading::PROCESS_TERMINATE,
                0,
                root_pid,
            )
        } as usize;
        let handle = std::sync::Arc::new(ProcessTreeHandle {
            job: 0,
            root_pid,
            root_handle,
            assigned_to_job: false,
        });
        kill_tree_async(handle).await;
        let _ = tokio::time::timeout(Duration::from_secs(5), child.wait()).await;

        let mut dead = false;
        for _ in 0..50 {
            if !is_pid_alive(dpid) {
                dead = true;
                break;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        assert!(dead, "fallback PID tree kill should terminate descendant PID {}", dpid);
        let _ = std::fs::remove_dir_all(&tmp);
    }
}
