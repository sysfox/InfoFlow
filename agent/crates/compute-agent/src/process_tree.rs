use std::path::Path;
use std::process::Stdio;
use std::time::Duration;
use tokio::process::Child;

pub struct ProcessTreeHandle {
    #[cfg(windows)]
    job: usize, // HANDLE cast to usize for Send + Sync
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
        use windows_sys::Win32::Foundation::{CloseHandle, HANDLE};
        use windows_sys::Win32::System::JobObjects::{
            AssignProcessToJobObject, CreateJobObjectW, JobObjectExtendedLimitInformation,
            SetInformationJobObject, JOBOBJECT_EXTENDED_LIMIT_INFORMATION,
            JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
        };
        use windows_sys::Win32::System::Threading::{OpenProcess, PROCESS_ALL_ACCESS};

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
            let proc_handle = OpenProcess(PROCESS_ALL_ACCESS, 0, pid);
            if proc_handle != 0 {
                let assigned = AssignProcessToJobObject(job, proc_handle);
                CloseHandle(proc_handle);
                if assigned == 0 {
                    // May fail if running inside a nested job that forbids breakaway; still keep handle.
                    tracing::warn!(pid, "AssignProcessToJobObject returned 0");
                }
            }
            Ok((child, ProcessTreeHandle { job: job as usize }))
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

fn kill_tree_impl(handle: &ProcessTreeHandle) {
    #[cfg(windows)]
    {
        use windows_sys::Win32::System::JobObjects::TerminateJobObject;
        if handle.job != 0 {
            unsafe {
                TerminateJobObject(handle.job as _, 1);
            }
        }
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
            let alive = unsafe { libc::kill(-pgid, 0) == 0 };
            if !alive {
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
}
