use crate::protocol::{Envelope, PtyExitPayload, PtyOpenPayload, PtyOutputPayload, PtyResizePayload};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use serde_json::json;
use std::collections::HashMap;
use std::sync::Arc;
use tokio::sync::{mpsc, Mutex};
use tracing::{debug, warn};

const MAX_PTY_SESSIONS: usize = 8;

struct PtySession {
    master_fd: i32,
    child_pid: i32,
}

pub struct PtyManager {
    sessions: Arc<Mutex<HashMap<String, PtySession>>>,
    out_tx: mpsc::Sender<Envelope>,
}

impl PtyManager {
    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        Self {
            sessions: Arc::new(Mutex::new(HashMap::new())),
            out_tx,
        }
    }

    #[cfg(unix)]
    pub async fn open(&self, req: PtyOpenPayload) -> Result<(), String> {
        let mut guard = self.sessions.lock().await;
        if guard.len() >= MAX_PTY_SESSIONS {
            return Err("maximum concurrent PTY sessions reached".to_string());
        }

        let mut master_fd: libc::c_int = -1;
        let mut slave_fd: libc::c_int = -1;
        let mut ws = libc::winsize {
            ws_row: req.rows.max(4),
            ws_col: req.cols.max(10),
            ws_xpixel: 0,
            ws_ypixel: 0,
        };

        let rc = unsafe {
            libc::openpty(
                &mut master_fd,
                &mut slave_fd,
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                &mut ws,
            )
        };
        if rc != 0 {
            return Err(format!("openpty failed: {}", std::io::Error::last_os_error()));
        }

        let shell = req
            .shell
            .filter(|s| !s.is_empty())
            .unwrap_or_else(detect_shell);

        let pid = unsafe { libc::fork() };
        if pid < 0 {
            unsafe {
                libc::close(master_fd);
                libc::close(slave_fd);
            }
            return Err(format!("fork failed: {}", std::io::Error::last_os_error()));
        }

        if pid == 0 {
            // Child process
            unsafe {
                libc::close(master_fd);
                libc::setsid();
                libc::ioctl(slave_fd, libc::TIOCSCTTY as _, 0);
                libc::dup2(slave_fd, libc::STDIN_FILENO);
                libc::dup2(slave_fd, libc::STDOUT_FILENO);
                libc::dup2(slave_fd, libc::STDERR_FILENO);
                if slave_fd > libc::STDERR_FILENO {
                    libc::close(slave_fd);
                }

                let c_term = std::ffi::CString::new("TERM=xterm-256color").unwrap();
                libc::putenv(c_term.into_raw());

                let c_shell = std::ffi::CString::new(shell.as_str()).unwrap();
                let c_arg0 = std::ffi::CString::new(shell.as_str()).unwrap();
                let args = [c_arg0.as_ptr(), std::ptr::null()];
                libc::execvp(c_shell.as_ptr(), args.as_ptr());
                libc::_exit(127);
            }
        }

        // Parent closes slave fd
        unsafe {
            libc::close(slave_fd);
        }

        let session_id = req.session_id.clone();
        guard.insert(
            session_id.clone(),
            PtySession {
                master_fd,
                child_pid: pid,
            },
        );
        drop(guard);

        let sessions = self.sessions.clone();
        let out_tx = self.out_tx.clone();
        // Blocking reader thread to avoid blocking Tokio worker threads
        std::thread::spawn(move || {
            let mut buf = [0u8; 4096];
            loop {
                let n = unsafe {
                    libc::read(
                        master_fd,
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
                        break;
                    }
                } else {
                    break;
                }
            }

            // Reap child process
            let mut status: libc::c_int = 0;
            let mut exit_code = 0;
            unsafe {
                let _ = libc::waitpid(pid, &mut status, 0);
                if libc::WIFEXITED(status) {
                    exit_code = libc::WEXITSTATUS(status);
                } else if libc::WIFSIGNALED(status) {
                    exit_code = 128 + libc::WTERMSIG(status);
                }
            }

            // Remove session & close master fd if still present
            let removed = {
                let rt = tokio::runtime::Handle::try_current();
                if let Ok(h) = rt {
                    h.block_on(async {
                        let mut g = sessions.lock().await;
                        g.remove(&session_id)
                    })
                } else {
                    unsafe { libc::close(master_fd) };
                    None
                }
            };
            if removed.is_some() {
                unsafe { libc::close(master_fd) };
            }

            let exit_env = Envelope {
                msg_type: "pty_exit".to_string(),
                id: None,
                payload: Some(
                    serde_json::to_value(PtyExitPayload {
                        session_id,
                        exit_code,
                        reason: "shell exited".to_string(),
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
    pub async fn open(&self, _req: PtyOpenPayload) -> Result<(), String> {
        Err("PTY is only supported on Unix/Linux".to_string())
    }

    #[cfg(unix)]
    pub async fn write(&self, session_id: &str, data_b64: &str) {
        let Ok(bytes) = B64.decode(data_b64) else {
            return;
        };
        let guard = self.sessions.lock().await;
        if let Some(sess) = guard.get(session_id) {
            let mut written = 0usize;
            while written < bytes.len() {
                let n = unsafe {
                    libc::write(
                        sess.master_fd,
                        bytes[written..].as_ptr() as *const libc::c_void,
                        bytes.len() - written,
                    )
                };
                if n <= 0 {
                    warn!(session_id, "PTY write failed");
                    break;
                }
                written += n as usize;
            }
        }
    }

    #[cfg(not(unix))]
    pub async fn write(&self, _session_id: &str, _data_b64: &str) {}

    #[cfg(unix)]
    pub async fn resize(&self, req: PtyResizePayload) {
        let guard = self.sessions.lock().await;
        if let Some(sess) = guard.get(&req.session_id) {
            let ws = libc::winsize {
                ws_row: req.rows.clamp(4, 200),
                ws_col: req.cols.clamp(10, 500),
                ws_xpixel: 0,
                ws_ypixel: 0,
            };
            unsafe {
                libc::ioctl(sess.master_fd, libc::TIOCSWINSZ as _, &ws);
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
            unsafe {
                libc::kill(sess.child_pid, libc::SIGHUP);
                libc::kill(-sess.child_pid, libc::SIGTERM);
                libc::close(sess.master_fd);
            }
        }
    }

    #[cfg(not(unix))]
    pub async fn close(&self, _session_id: &str) {}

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

#[cfg(unix)]
fn detect_shell() -> String {
    for candidate in ["/bin/bash", "/usr/bin/bash", "/bin/sh"] {
        if std::path::Path::new(candidate).exists() {
            return candidate.to_string();
        }
    }
    "/bin/sh".to_string()
}
