use crate::protocol::{ExecRequestPayload, ExecResultPayload};
use std::process::Stdio;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};
use tokio::io::AsyncReadExt;
use tokio::process::Command;

const MAX_OUTPUT_BYTES: usize = 256 * 1024;
const PIPE_DRAIN_TIMEOUT: Duration = Duration::from_millis(500);

#[cfg(unix)]
struct ProcessGroupGuard {
    pid: Option<i32>,
}

#[cfg(unix)]
impl ProcessGroupGuard {
    fn new(pid: Option<u32>) -> Self {
        Self {
            pid: pid.and_then(|p| i32::try_from(p).ok()).filter(|&p| p > 0),
        }
    }

    fn kill_group(&self) {
        if let Some(p) = self.pid {
            unsafe {
                libc::kill(-p, libc::SIGKILL);
            }
        }
    }

    fn disarm(&mut self) {
        self.pid = None;
    }
}

#[cfg(unix)]
impl Drop for ProcessGroupGuard {
    fn drop(&mut self) {
        self.kill_group();
    }
}

async fn collect_pipe_with_timeout(
    mut handle: tokio::task::JoinHandle<()>,
    buf: Arc<Mutex<Vec<u8>>>,
    drain_timeout: Duration,
) -> String {
    if tokio::time::timeout(drain_timeout, &mut handle)
        .await
        .is_err()
    {
        handle.abort();
    }
    let bytes = match buf.lock() {
        Ok(g) => g.clone(),
        Err(p) => p.into_inner().clone(),
    };
    String::from_utf8_lossy(&bytes).into_owned()
}

pub async fn run_command(req: ExecRequestPayload) -> Result<ExecResultPayload, String> {
    if req.command.trim().is_empty() {
        return Err("command cannot be empty".to_string());
    }
    let timeout_sec = req.timeout_sec.clamp(1, 3600);
    let started = Instant::now();

    let mut cmd = Command::new("/bin/sh");
    cmd.arg("-c")
        .arg(&req.command)
        .env_remove("INFOFLOW_AUTH_CODE")
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);

    if !req.working_dir.trim().is_empty() {
        cmd.current_dir(req.working_dir.trim());
    }

    #[cfg(unix)]
    unsafe {
        cmd.pre_exec(|| {
            // Put command in its own process group so timeout/cancel kills all child processes.
            libc::setpgid(0, 0);
            Ok(())
        });
    }

    let mut child = cmd
        .spawn()
        .map_err(|e| format!("failed to spawn command: {}", e))?;
    #[cfg(unix)]
    let mut pg_guard = ProcessGroupGuard::new(child.id());

    let mut stdout_pipe = child.stdout.take();
    let mut stderr_pipe = child.stderr.take();
    let stdout_buf = Arc::new(Mutex::new(Vec::<u8>::new()));
    let stderr_buf = Arc::new(Mutex::new(Vec::<u8>::new()));

    let stdout_buf_task = stdout_buf.clone();
    let stdout_task = tokio::spawn(async move {
        if let Some(mut r) = stdout_pipe.take() {
            let mut chunk = [0u8; 8192];
            while let Ok(n) = r.read(&mut chunk).await {
                if n == 0 {
                    break;
                }
                let mut g = match stdout_buf_task.lock() {
                    Ok(g) => g,
                    Err(p) => p.into_inner(),
                };
                if g.len() < MAX_OUTPUT_BYTES {
                    let take = (MAX_OUTPUT_BYTES - g.len()).min(n);
                    g.extend_from_slice(&chunk[..take]);
                }
            }
        }
    });

    let stderr_buf_task = stderr_buf.clone();
    let stderr_task = tokio::spawn(async move {
        if let Some(mut r) = stderr_pipe.take() {
            let mut chunk = [0u8; 8192];
            while let Ok(n) = r.read(&mut chunk).await {
                if n == 0 {
                    break;
                }
                let mut g = match stderr_buf_task.lock() {
                    Ok(g) => g,
                    Err(p) => p.into_inner(),
                };
                if g.len() < MAX_OUTPUT_BYTES {
                    let take = (MAX_OUTPUT_BYTES - g.len()).min(n);
                    g.extend_from_slice(&chunk[..take]);
                }
            }
        }
    });

    let wait_res = tokio::time::timeout(Duration::from_secs(timeout_sec), child.wait()).await;

    let (exit_code, timed_out) = match wait_res {
        Ok(Ok(status)) => {
            #[cfg(unix)]
            pg_guard.disarm();
            (status.code().unwrap_or(-1), false)
        }
        Ok(Err(e)) => {
            stdout_task.abort();
            stderr_task.abort();
            return Err(format!("wait failed: {}", e));
        }
        Err(_) => {
            #[cfg(unix)]
            pg_guard.kill_group();
            let _ = child.kill().await;
            let _ = child.wait().await;
            #[cfg(unix)]
            pg_guard.disarm();
            (-1, true)
        }
    };

    let stdout = collect_pipe_with_timeout(stdout_task, stdout_buf, PIPE_DRAIN_TIMEOUT).await;
    let stderr = collect_pipe_with_timeout(stderr_task, stderr_buf, PIPE_DRAIN_TIMEOUT).await;
    let duration_ms = started.elapsed().as_millis() as i64;

    Ok(ExecResultPayload {
        exit_code,
        stdout,
        stderr,
        duration_ms,
        timed_out,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn test_collect_pipe_with_timeout_aborts_hung_reader_and_keeps_output() {
        let buf = Arc::new(Mutex::new(Vec::new()));
        let buf_writer = buf.clone();
        let handle = tokio::spawn(async move {
            buf_writer.lock().unwrap().extend_from_slice(b"partial-output");
            // Simulate a backgrounded/setsid child keeping stdout open indefinitely.
            futures_util::future::pending::<()>().await;
        });
        tokio::task::yield_now().await;
        let started = Instant::now();
        let out = collect_pipe_with_timeout(handle, buf, Duration::from_millis(60)).await;
        assert!(
            started.elapsed() < Duration::from_secs(2),
            "pipe drain hung past timeout"
        );
        assert_eq!(out, "partial-output");
    }

    #[cfg(unix)]
    #[tokio::test]
    async fn test_backgrounded_child_does_not_hang_run_command() {
        let started = Instant::now();
        let res = run_command(ExecRequestPayload {
            command: "echo exec_bg_ok; sleep 30 &".to_string(),
            working_dir: String::new(),
            timeout_sec: 5,
        })
        .await
        .unwrap();
        assert!(started.elapsed() < Duration::from_secs(4));
        assert!(!res.timed_out);
        assert!(res.stdout.contains("exec_bg_ok"));
    }
}
