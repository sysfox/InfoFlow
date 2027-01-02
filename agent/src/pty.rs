use crate::protocol::{Envelope, PtyOpenPayload, PtyResizePayload};
#[cfg(unix)]
use crate::protocol::{PtyExitPayload, PtyOutputPayload};
#[cfg(unix)]
use base64::engine::general_purpose::STANDARD as B64;
#[cfg(unix)]
use base64::Engine;
#[cfg(unix)]
use serde_json::json;
use std::collections::HashMap;
#[cfg(unix)]
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
#[cfg(unix)]
use std::os::unix::process::{CommandExt, ExitStatusExt};
#[cfg(unix)]
use std::process::{Child, Command, Stdio};
#[cfg(unix)]
use std::sync::atomic::AtomicBool;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
#[cfg(unix)]
use std::time::{Duration, Instant};
use tokio::sync::{mpsc, Mutex};
#[cfg(unix)]
use tracing::{debug, warn};

const MAX_PTY_SESSIONS: usize = 8;
#[cfg(unix)]
const PTY_WRITE_QUEUE_CAPACITY: usize = 128;
#[cfg(unix)]
const PTY_KILL_GRACE: Duration = Duration::from_secs(2);

struct PtySession {
    token: u64,
    #[cfg(unix)]
    master_fd: Arc<OwnedFd>,
    #[cfg(unix)]
    child_pid: libc::pid_t,
    #[cfg(unix)]
    write_tx: mpsc::Sender<Vec<u8>>,
    #[cfg(unix)]
    closed: Arc<AtomicBool>,
    #[cfg(unix)]
    reap_guard: Arc<std::sync::Mutex<bool>>,
}

pub struct PtyManager {
    sessions: Arc<Mutex<HashMap<String, PtySession>>>,
    #[cfg_attr(not(unix), allow(dead_code))]
    out_tx: mpsc::Sender<Envelope>,
    #[cfg_attr(not(unix), allow(dead_code))]
    next_token: AtomicU64,
}

impl PtyManager {
    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        Self {
            sessions: Arc::new(Mutex::new(HashMap::new())),
            out_tx,
            next_token: AtomicU64::new(1),
        }
    }

    #[cfg_attr(not(unix), allow(dead_code))]
    fn alloc_token(&self) -> u64 {
        self.next_token.fetch_add(1, Ordering::Relaxed)
    }

    #[cfg(unix)]
    pub async fn open(&self, req: PtyOpenPayload) -> Result<(), String> {
        validate_session_id(&req.session_id)?;
        let shell = validate_shell(req.shell.as_deref())?;

        let mut guard = self.sessions.lock().await;
        check_session_slot(&guard, &req.session_id)?;

        let mut master_raw: libc::c_int = -1;
        let mut slave_raw: libc::c_int = -1;
        let mut ws = libc::winsize {
            ws_row: req.rows.clamp(4, 200),
            ws_col: req.cols.clamp(10, 500),
            ws_xpixel: 0,
            ws_ypixel: 0,
        };

        let rc = unsafe {
            libc::openpty(
                &mut master_raw,
                &mut slave_raw,
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                &mut ws,
            )
        };
        if rc != 0 {
            return Err(format!("openpty failed: {}", std::io::Error::last_os_error()));
        }

        // Immediately take RAII ownership and mark both descriptors FD_CLOEXEC so they
        // cannot leak into other child processes or agent re-execs.
        let master_owned = unsafe { OwnedFd::from_raw_fd(master_raw) };
        let slave_owned = unsafe { OwnedFd::from_raw_fd(slave_raw) };
        set_cloexec(master_owned.as_raw_fd())?;
        set_cloexec(slave_owned.as_raw_fd())?;

        let slave_stdin = slave_owned
            .try_clone()
            .map_err(|e| format!("failed to dup slave stdin: {}", e))?;
        let slave_stdout = slave_owned
            .try_clone()
            .map_err(|e| format!("failed to dup slave stdout: {}", e))?;
        let slave_stderr = slave_owned
            .try_clone()
            .map_err(|e| format!("failed to dup slave stderr: {}", e))?;

        // Build argv/envp safely in the parent before fork via std::process::Command;
        // pre_exec performs only async-signal-safe syscalls (setsid + TIOCSCTTY).
        let mut cmd = Command::new(&shell);
        cmd.env("TERM", "xterm-256color")
            .env_remove("INFOFLOW_AUTH_CODE")
            .stdin(Stdio::from(slave_stdin))
            .stdout(Stdio::from(slave_stdout))
            .stderr(Stdio::from(slave_stderr));

        unsafe {
            cmd.pre_exec(|| {
                if libc::setsid() == -1 {
                    return Err(std::io::Error::last_os_error());
                }
                if libc::ioctl(libc::STDIN_FILENO, libc::TIOCSCTTY as _, 0 as libc::c_int) == -1 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }

        let child = cmd
            .spawn()
            .map_err(|e| format!("failed to spawn PTY shell '{}': {}", shell, e))?;
        // Parent no longer needs the slave side; dropping it allows EOF/EIO when the child exits.
        drop(slave_owned);

        let pid = child.id() as libc::pid_t;
        let master_fd = Arc::new(master_owned);
        let closed = Arc::new(AtomicBool::new(false));
        let reap_guard = Arc::new(std::sync::Mutex::new(false));
        let (write_tx, mut write_rx) = mpsc::channel::<Vec<u8>>(PTY_WRITE_QUEUE_CAPACITY);
        let token = self.alloc_token();
        let session_id = req.session_id.clone();

        guard.insert(
            session_id.clone(),
            PtySession {
                token,
                master_fd: master_fd.clone(),
                child_pid: pid,
                write_tx,
                closed: closed.clone(),
                reap_guard: reap_guard.clone(),
            },
        );
        drop(guard);

        // Dedicated writer thread so PTY writes never block Tokio workers or hold the sessions mutex.
        let writer_fd = master_fd.clone();
        let writer_sid = session_id.clone();
        let writer_closed = closed.clone();
        std::thread::spawn(move || {
            while let Some(bytes) = write_rx.blocking_recv() {
                if writer_closed.load(Ordering::Acquire) {
                    break;
                }
                if !write_all_pty(&writer_fd, &bytes, &writer_closed, &writer_sid) {
                    break;
                }
            }
        });

        // Dedicated reader/reaper thread owning a shared Arc<OwnedFd>.
        let sessions = self.sessions.clone();
        let out_tx = self.out_tx.clone();
        let reader_fd = master_fd;
        let reader_closed = closed;
        let reader_reap = reap_guard;
        std::thread::spawn(move || {
            let mut buf = [0u8; 4096];
            let mut channel_broken = false;
            loop {
                if reader_closed.load(Ordering::Acquire) {
                    break;
                }
                let mut pfd = libc::pollfd {
                    fd: reader_fd.as_raw_fd(),
                    events: libc::POLLIN,
                    revents: 0,
                };
                let prc = unsafe { libc::poll(&mut pfd, 1, 200) };
                if prc < 0 {
                    if std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
                        continue;
                    }
                    break;
                }
                if prc == 0 {
                    continue;
                }
                if (pfd.revents & libc::POLLIN) != 0 {
                    let n = unsafe {
                        libc::read(
                            reader_fd.as_raw_fd(),
                            buf.as_mut_ptr() as *mut libc::c_void,
                            buf.len(),
                        )
                    };
                    if n > 0 {
                        let encoded = B64.encode(&buf[..n as usize]);
                        let env = Envelope {
                            msg_type: "pty_output".to_string(),
                            id: None,
                            payload: Some(
                                serde_json::to_value(PtyOutputPayload {
                                    session_id: session_id.clone(),
                                    data_b64: encoded,
                                })
                                .unwrap_or(json!({})),
                            ),
                        };
                        if out_tx.blocking_send(env).is_err() {
                            channel_broken = true;
                            break;
                        }
                    } else if n < 0 {
                        if std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
                            continue;
                        }
                        break;
                    } else {
                        break;
                    }
                } else if (pfd.revents & (libc::POLLHUP | libc::POLLERR | libc::POLLNVAL)) != 0 {
                    break;
                }
            }

            if channel_broken {
                reader_closed.store(true, Ordering::Release);
            }

            // Reap child process safely (holding reap_guard around try_wait prevents PID-reuse kills),
            // escalating to SIGKILL if closed and the child ignores SIGHUP/SIGTERM.
            let exit_code = reap_child_with_escalation(child, pid, &reader_reap, &reader_closed);

            // Remove our map entry only if our token still owns this session_id.
            // Using blocking_lock() works reliably from an OS thread (unlike Handle::try_current()).
            remove_if_token_matches_blocking(&sessions, &session_id, token);

            // Dropping reader_fd (and session's master_fd + writer_fd once writer exits) closes master_fd once.
            drop(reader_fd);

            let reason = if reader_closed.load(Ordering::Acquire) {
                "session closed"
            } else {
                "shell exited"
            };
            let exit_env = Envelope {
                msg_type: "pty_exit".to_string(),
                id: None,
                payload: Some(
                    serde_json::to_value(PtyExitPayload {
                        session_id,
                        exit_code,
                        reason: reason.to_string(),
                    })
                    .unwrap_or(json!({})),
                ),
            };
            let _ = out_tx.blocking_send(exit_env);
        });

        debug!(session_id = %req.session_id, pid, "opened PTY session");
        Ok(())
    }

    #[cfg(not(unix))]
    pub async fn open(&self, req: PtyOpenPayload) -> Result<(), String> {
        validate_session_id(&req.session_id)?;
        let _ = validate_shell(req.shell.as_deref())?;
        Err("PTY is only supported on Unix/Linux".to_string())
    }

    #[cfg(unix)]
    pub async fn write(&self, session_id: &str, data_b64: &str) {
        let Ok(bytes) = B64.decode(data_b64) else {
            return;
        };
        if bytes.is_empty() {
            return;
        }
        let tx = {
            let guard = self.sessions.lock().await;
            guard.get(session_id).map(|s| s.write_tx.clone())
        };
        if let Some(tx) = tx {
            match tokio::time::timeout(Duration::from_millis(250), tx.send(bytes)).await {
                Ok(Ok(())) => {}
                Ok(Err(_)) => {
                    debug!(session_id, "PTY writer closed before input delivered");
                }
                Err(_) => {
                    warn!(session_id, "PTY input queue full; dropping input chunk");
                }
            }
        }
    }

    #[cfg(not(unix))]
    pub async fn write(&self, _session_id: &str, _data_b64: &str) {}

    #[cfg(unix)]
    pub async fn resize(&self, req: PtyResizePayload) {
        let fd = {
            let guard = self.sessions.lock().await;
            guard.get(&req.session_id).map(|s| s.master_fd.clone())
        };
        if let Some(fd) = fd {
            let ws = libc::winsize {
                ws_row: req.rows.clamp(4, 200),
                ws_col: req.cols.clamp(10, 500),
                ws_xpixel: 0,
                ws_ypixel: 0,
            };
            loop {
                let rc = unsafe { libc::ioctl(fd.as_raw_fd(), libc::TIOCSWINSZ as _, &ws) };
                if rc == 0 {
                    break;
                }
                if std::io::Error::last_os_error().raw_os_error() != Some(libc::EINTR) {
                    break;
                }
            }
        }
    }

    #[cfg(not(unix))]
    pub async fn resize(&self, _req: PtyResizePayload) {}

    #[cfg(unix)]
    pub async fn close(&self, session_id: &str) {
        let removed = {
            let mut guard = self.sessions.lock().await;
            guard.remove(session_id)
        };
        if let Some(sess) = removed {
            sess.closed.store(true, Ordering::Release);
            // Dropping sess.write_tx signals the writer thread to terminate cleanly.
            drop(sess.write_tx);
            // Guard signals against a concurrent reap to avoid signaling a reused PID.
            if let Ok(reaped) = sess.reap_guard.lock() {
                if !*reaped {
                    unsafe {
                        libc::kill(sess.child_pid, libc::SIGHUP);
                        libc::kill(-sess.child_pid, libc::SIGTERM);
                    }
                }
            }
            // master_fd is NOT closed manually here; Arc<OwnedFd> closes it once all holders drop.
        }
    }

    #[cfg(not(unix))]
    pub async fn close(&self, session_id: &str) {
        let mut guard = self.sessions.lock().await;
        guard.remove(session_id);
    }

    pub async fn close_all(&self) {
        let ids: Vec<String> = {
            let guard = self.sessions.lock().await;
            guard.keys().cloned().collect()
        };
        for id in ids {
            self.close(&id).await;
        }
    }
}

pub(crate) fn validate_session_id(session_id: &str) -> Result<(), String> {
    if session_id.trim().is_empty() {
        return Err("PTY session_id cannot be empty".to_string());
    }
    if session_id.len() > 128 || session_id.contains('\0') {
        return Err("invalid PTY session_id".to_string());
    }
    Ok(())
}

pub(crate) fn validate_shell(shell: Option<&str>) -> Result<String, String> {
    match shell {
        Some(s) if !s.is_empty() => {
            if s.contains('\0') {
                return Err("shell path contains NUL byte".to_string());
            }
            Ok(s.to_string())
        }
        _ => Ok(detect_shell()),
    }
}

#[cfg_attr(not(unix), allow(dead_code))]
fn check_session_slot(
    sessions: &HashMap<String, PtySession>,
    session_id: &str,
) -> Result<(), String> {
    if sessions.contains_key(session_id) {
        return Err(format!("PTY session '{}' already exists", session_id));
    }
    if sessions.len() >= MAX_PTY_SESSIONS {
        return Err("maximum concurrent PTY sessions reached".to_string());
    }
    Ok(())
}

#[cfg_attr(not(unix), allow(dead_code))]
fn remove_if_token_matches_blocking(
    sessions: &Mutex<HashMap<String, PtySession>>,
    session_id: &str,
    token: u64,
) -> bool {
    let mut guard = sessions.blocking_lock();
    if guard.get(session_id).map(|s| s.token) == Some(token) {
        guard.remove(session_id);
        true
    } else {
        false
    }
}

#[cfg(unix)]
fn set_cloexec(fd: libc::c_int) -> Result<(), String> {
    let flags = unsafe { libc::fcntl(fd, libc::F_GETFD) };
    if flags < 0 {
        return Err(format!(
            "fcntl(F_GETFD) failed: {}",
            std::io::Error::last_os_error()
        ));
    }
    let rc = unsafe { libc::fcntl(fd, libc::F_SETFD, flags | libc::FD_CLOEXEC) };
    if rc < 0 {
        return Err(format!(
            "fcntl(F_SETFD, FD_CLOEXEC) failed: {}",
            std::io::Error::last_os_error()
        ));
    }
    Ok(())
}

#[cfg(unix)]
fn write_all_pty(
    master_fd: &OwnedFd,
    bytes: &[u8],
    closed: &AtomicBool,
    session_id: &str,
) -> bool {
    let mut written = 0usize;
    while written < bytes.len() {
        if closed.load(Ordering::Acquire) {
            return false;
        }
        let mut pfd = libc::pollfd {
            fd: master_fd.as_raw_fd(),
            events: libc::POLLOUT,
            revents: 0,
        };
        let prc = unsafe { libc::poll(&mut pfd, 1, 200) };
        if prc < 0 {
            if std::io::Error::last_os_error().raw_os_error() == Some(libc::EINTR) {
                continue;
            }
            return false;
        }
        if prc == 0 {
            continue;
        }
        if (pfd.revents & (libc::POLLERR | libc::POLLHUP | libc::POLLNVAL)) != 0
            && (pfd.revents & libc::POLLOUT) == 0
        {
            return false;
        }
        let n = unsafe {
            libc::write(
                master_fd.as_raw_fd(),
                bytes[written..].as_ptr() as *const libc::c_void,
                bytes.len() - written,
            )
        };
        if n > 0 {
            written += n as usize;
        } else if n < 0 {
            let err = std::io::Error::last_os_error();
            if err.raw_os_error() == Some(libc::EINTR) {
                continue;
            }
            warn!(session_id, error = %err, "PTY write failed");
            return false;
        } else {
            return false;
        }
    }
    true
}

#[cfg(unix)]
fn reap_child_with_escalation(
    mut child: Child,
    pid: libc::pid_t,
    reap_guard: &std::sync::Mutex<bool>,
    closed: &AtomicBool,
) -> i32 {
    let mut kill_deadline: Option<Instant> = None;
    let mut term_sent = false;
    let mut kill_sent = false;

    loop {
        {
            let mut reaped = match reap_guard.lock() {
                Ok(g) => g,
                Err(p) => p.into_inner(),
            };
            if *reaped {
                return 0;
            }
            match child.try_wait() {
                Ok(Some(status)) => {
                    *reaped = true;
                    // If the session was explicitly closed and the shell leader exited early,
                    // ensure any lingering background processes in its process group are killed.
                    if closed.load(Ordering::Acquire) {
                        unsafe {
                            libc::kill(-pid, libc::SIGKILL);
                        }
                    }
                    return status
                        .code()
                        .or_else(|| status.signal().map(|s| 128 + s))
                        .unwrap_or(0);
                }
                Err(_) => {
                    *reaped = true;
                    return 0;
                }
                Ok(None) => {
                    if closed.load(Ordering::Acquire) {
                        if !term_sent {
                            unsafe {
                                libc::kill(pid, libc::SIGHUP);
                                libc::kill(-pid, libc::SIGTERM);
                            }
                            term_sent = true;
                            kill_deadline = Some(Instant::now() + PTY_KILL_GRACE);
                        } else if !kill_sent
                            && kill_deadline.map(|d| Instant::now() >= d).unwrap_or(false)
                        {
                            unsafe {
                                libc::kill(-pid, libc::SIGKILL);
                                libc::kill(pid, libc::SIGKILL);
                            }
                            kill_sent = true;
                        }
                    }
                }
            }
        }
        std::thread::sleep(Duration::from_millis(25));
    }
}

fn detect_shell() -> String {
    #[cfg(unix)]
    {
        for candidate in ["/bin/bash", "/usr/bin/bash", "/bin/sh"] {
            if std::path::Path::new(candidate).exists() {
                return candidate.to_string();
            }
        }
    }
    "/bin/sh".to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_validate_shell_rejects_nul() {
        assert!(validate_shell(Some("/bin/sh\0--evil")).is_err());
        assert!(validate_shell(Some("\0")).is_err());
        assert_eq!(validate_shell(Some("/bin/bash")).unwrap(), "/bin/bash");
        assert!(!validate_shell(None).unwrap().is_empty());
        assert!(!validate_shell(Some("")).unwrap().is_empty());
    }

    #[test]
    fn test_validate_session_id() {
        assert!(validate_session_id("").is_err());
        assert!(validate_session_id("   ").is_err());
        assert!(validate_session_id("bad\0id").is_err());
        assert!(validate_session_id(&"a".repeat(129)).is_err());
        assert!(validate_session_id("sess-1").is_ok());
    }

    #[test]
    fn test_session_tracking_slots_duplicates_and_token_removal() {
        let sessions = Arc::new(Mutex::new(HashMap::<String, PtySession>::new()));
        let make_dummy = |token: u64| {
            #[cfg(unix)]
            {
                let mut fds = [-1i32; 2];
                assert_eq!(unsafe { libc::pipe(fds.as_mut_ptr()) }, 0);
                let fd = unsafe { OwnedFd::from_raw_fd(fds[0]) };
                let _other = unsafe { OwnedFd::from_raw_fd(fds[1]) };
                let (write_tx, _write_rx) = mpsc::channel(1);
                PtySession {
                    token,
                    master_fd: Arc::new(fd),
                    child_pid: -1,
                    write_tx,
                    closed: Arc::new(AtomicBool::new(false)),
                    reap_guard: Arc::new(std::sync::Mutex::new(true)),
                }
            }
            #[cfg(not(unix))]
            {
                PtySession { token }
            }
        };

        // Fill up to MAX_PTY_SESSIONS
        {
            let mut g = sessions.blocking_lock();
            for i in 0..MAX_PTY_SESSIONS {
                let sid = format!("s-{}", i);
                assert!(check_session_slot(&g, &sid).is_ok());
                g.insert(sid, make_dummy((i + 1) as u64));
            }
            // Duplicate session_id rejected
            assert!(check_session_slot(&g, "s-0")
                .unwrap_err()
                .contains("already exists"));
            // Exceeding MAX_PTY_SESSIONS rejected
            assert!(check_session_slot(&g, "s-extra")
                .unwrap_err()
                .contains("maximum concurrent PTY sessions"));
        }

        // Wrong token must NOT remove an active session
        assert!(!remove_if_token_matches_blocking(&sessions, "s-0", 999));
        assert_eq!(sessions.blocking_lock().len(), MAX_PTY_SESSIONS);

        // Matching token frees the slot from an OS thread (no Tokio runtime required)
        let s_clone = sessions.clone();
        let removed = std::thread::spawn(move || {
            remove_if_token_matches_blocking(&s_clone, "s-0", 1)
        })
        .join()
        .unwrap();
        assert!(removed);
        assert_eq!(sessions.blocking_lock().len(), MAX_PTY_SESSIONS - 1);

        // Freed slot allows opening a new session with the same ID and a fresh token
        {
            let mut g = sessions.blocking_lock();
            assert!(check_session_slot(&g, "s-0").is_ok());
            g.insert("s-0".to_string(), make_dummy(100));
        }

        // Old reader token (1) cannot remove the new session (token 100)
        assert!(!remove_if_token_matches_blocking(&sessions, "s-0", 1));
        assert_eq!(sessions.blocking_lock().get("s-0").unwrap().token, 100);
    }
}
