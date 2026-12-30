use crate::conda_ops;
use crate::config::{normalize_alias_env_key, ComputeAgentConfig};
use crate::env_probe;
use crate::files;
use crate::process_tree::{self, ProcessTreeHandle};
use agent_common::protocol::{ComputeEnvPreset, Envelope, SharedDataDir};
use chrono::Utc;
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::collections::{HashMap, HashSet};
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::io::AsyncReadExt;
use tokio::sync::{mpsc, RwLock};
use tracing::{info, warn};

const LOG_FLUSH_INTERVAL: Duration = Duration::from_millis(200);
const LOG_FLUSH_BYTES: usize = 8 * 1024;
const MAX_LOG_TAIL_BYTES: usize = 64 * 1024;

const FORBIDDEN_ENV_KEYS: &[&str] = &[
    "PATH",
    "LD_PRELOAD",
    "LD_LIBRARY_PATH",
    "LD_AUDIT",
    "DYLD_INSERT_LIBRARIES",
    "BASH_ENV",
    "ENV",
    "PROMPT_COMMAND",
    "IFS",
    "COMSPEC",
    "PATHEXT",
];

#[derive(Debug, Clone, Deserialize)]
pub struct JobDispatchPayload {
    pub job_id: String,
    pub workspace_id: String,
    #[serde(default)]
    pub name: String,
    pub command: String,
    #[serde(default)]
    pub env_preset: String,
    #[serde(default)]
    pub auto_install_requirements: bool,
    #[serde(default)]
    pub extra_env: HashMap<String, String>,
    #[serde(default)]
    pub bundle_id: Option<String>,
    #[serde(default)]
    pub bundle_sha256: String,
    #[serde(default)]
    pub bundle_filename: String,
    #[serde(default)]
    pub working_subdir: String,
    #[serde(default = "default_output_subdir")]
    pub output_subdir: String,
    #[serde(default = "default_timeout_sec")]
    pub timeout_sec: u64,
    #[serde(default = "default_true")]
    pub isolate_storage: bool,
    #[serde(default = "default_true")]
    pub isolate_python: bool,
    #[serde(default)]
    pub shell: Option<String>,
    #[serde(default)]
    pub task_dir: String,
    #[serde(default)]
    pub conda_env_mode: String,
    #[serde(default)]
    pub conda_python_version: String,
    #[serde(default)]
    pub conda_packages: Vec<String>,
    #[serde(default)]
    pub conda_pip_packages: Vec<String>,
    #[serde(default)]
    pub conda_torch_gpu: String,
    #[serde(default = "default_true")]
    pub allow_task_conda_env: bool,
}

fn default_output_subdir() -> String {
    "outputs".to_string()
}
fn default_timeout_sec() -> u64 {
    86_400
}
fn default_true() -> bool {
    true
}

#[derive(Debug, Clone, Serialize)]
pub struct SyncActiveJob {
    pub job_id: String,
    pub status: String,
    pub log_offset: u64,
}

#[derive(Clone)]
pub struct ActiveJobInfo {
    pub job_id: String,
    pub workspace_id: String,
    pub name: String,
    pub status: String,
    pub log_offset: u64,
    pub cancelled: bool,
    pub tree: Option<Arc<ProcessTreeHandle>>,
}

#[derive(Clone)]
pub struct JobExecutor {
    cfg: Arc<RwLock<ComputeAgentConfig>>,
    active: Arc<RwLock<HashMap<String, ActiveJobInfo>>>,
    envs: Arc<RwLock<Vec<ComputeEnvPreset>>>,
    recent_logs: Arc<RwLock<Vec<String>>>,
}

impl JobExecutor {
    pub fn new(
        cfg: Arc<RwLock<ComputeAgentConfig>>,
        envs: Arc<RwLock<Vec<ComputeEnvPreset>>>,
    ) -> Self {
        Self {
            cfg,
            active: Arc::new(RwLock::new(HashMap::new())),
            envs,
            recent_logs: Arc::new(RwLock::new(Vec::new())),
        }
    }

    pub async fn push_agent_log(&self, line: impl Into<String>) {
        let mut logs = self.recent_logs.write().await;
        if logs.len() >= 200 {
            logs.remove(0);
        }
        logs.push(format!("{} {}", Utc::now().to_rfc3339(), line.into()));
    }

    pub async fn recent_agent_logs(&self) -> Vec<String> {
        self.recent_logs.read().await.clone()
    }

    pub async fn active_job_ids(&self) -> HashSet<String> {
        self.active.read().await.keys().cloned().collect()
    }

    pub async fn active_jobs_snapshot(&self) -> Vec<ActiveJobInfo> {
        self.active.read().await.values().cloned().collect()
    }

    pub async fn sync_state_payload(&self) -> serde_json::Value {
        let items: Vec<SyncActiveJob> = self
            .active
            .read()
            .await
            .values()
            .map(|j| SyncActiveJob {
                job_id: j.job_id.clone(),
                status: j.status.clone(),
                log_offset: j.log_offset,
            })
            .collect();
        json!({ "active_jobs": items })
    }

    pub fn job_dir(data_root: &Path, ws_id: &str, job_id: &str) -> PathBuf {
        data_root
            .join("workspaces")
            .join(ws_id)
            .join("jobs")
            .join(job_id)
    }

    pub fn resolve_job_dir(
        data_root: &Path,
        ws_id: &str,
        job_id: &str,
        task_dir: &str,
    ) -> Result<PathBuf, String> {
        let trimmed = task_dir.trim();
        if !trimmed.is_empty() {
            return validate_and_resolve_task_dir(data_root, trimmed, job_id);
        }
        Ok(Self::job_dir(data_root, ws_id, job_id))
    }

    pub async fn cancel_job(&self, job_id: &str) -> bool {
        let tree = {
            let mut map = self.active.write().await;
            let Some(entry) = map.get_mut(job_id) else {
                return false;
            };
            entry.cancelled = true;
            entry.status = "cancelling".to_string();
            entry.tree.clone()
        };
        if let Some(handle) = tree {
            process_tree::kill_tree_async(handle).await;
        }
        true
    }

    pub async fn kill_all_active(&self) {
        let handles: Vec<Arc<ProcessTreeHandle>> = {
            let mut map = self.active.write().await;
            let mut out = Vec::new();
            for entry in map.values_mut() {
                entry.cancelled = true;
                entry.status = "cancelling".to_string();
                if let Some(h) = entry.tree.clone() {
                    out.push(h);
                }
            }
            out
        };
        for h in handles {
            process_tree::kill_tree_async(h).await;
        }
    }

    pub async fn dispatch_job(
        &self,
        job: JobDispatchPayload,
        out_tx: mpsc::Sender<Envelope>,
    ) {
        // Guard against duplicate dispatch for an already active job.
        {
            let mut map = self.active.write().await;
            if map.contains_key(&job.job_id) {
                return;
            }
            map.insert(
                job.job_id.clone(),
                ActiveJobInfo {
                    job_id: job.job_id.clone(),
                    workspace_id: job.workspace_id.clone(),
                    name: job.name.clone(),
                    status: "preparing".to_string(),
                    log_offset: 0,
                    cancelled: false,
                    tree: None,
                },
            );
        }

        let exec = self.clone();
        tokio::spawn(async move {
            let result = exec.run_job_inner(job.clone(), &out_tx).await;
            exec.active.write().await.remove(&job.job_id);
            if let Err(err) = result {
                warn!(job_id = %job.job_id, error = %err, "job execution failed");
            }
        });
    }

    async fn run_job_inner(
        &self,
        job: JobDispatchPayload,
        out_tx: &mpsc::Sender<Envelope>,
    ) -> Result<(), String> {
        // Validate IDs strictly so they cannot traverse data_root.
        if !is_safe_id(&job.workspace_id) || !is_safe_id(&job.job_id) {
            return self
                .emit_failed_ack(out_tx, &job.job_id, "invalid workspace_id or job_id")
                .await;
        }

        let cfg = self.cfg.read().await.clone();
        let data_root = cfg.data_root_path();
        let ws_root = data_root.join("workspaces").join(&job.workspace_id);
        let job_root = match Self::resolve_job_dir(
            &data_root,
            &job.workspace_id,
            &job.job_id,
            &job.task_dir,
        ) {
            Ok(p) => p,
            Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
        };
        let work_dir = job_root.join("work");
        let output_subdir_rel = match files::validate_safe_rel_path(&job.output_subdir, true) {
            Ok(p) if !p.as_os_str().is_empty() => p,
            Ok(_) => PathBuf::from("outputs"),
            Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
        };
        let outputs_dir = job_root.join(&output_subdir_rel);
        let logs_dir = job_root.join("logs");
        let log_path = logs_dir.join("output.log");

        for d in [&work_dir, &logs_dir] {
            if let Err(e) = fs::create_dir_all(d) {
                return self
                    .emit_failed_ack(out_tx, &job.job_id, &format!("mkdir failed: {}", e))
                    .await;
            }
        }
        let job_root_canon = match fs::canonicalize(&job_root) {
            Ok(p) => p,
            Err(e) => {
                return self
                    .emit_failed_ack(out_tx, &job.job_id, &format!("job_root inaccessible: {}", e))
                    .await;
            }
        };
        if let Err(e) = files::check_no_symlink_components(&job_root_canon, &output_subdir_rel) {
            return self.emit_failed_ack(out_tx, &job.job_id, &e).await;
        }
        if let Err(e) = fs::create_dir_all(&outputs_dir) {
            return self
                .emit_failed_ack(out_tx, &job.job_id, &format!("mkdir outputs failed: {}", e))
                .await;
        }
        if let Err(e) = files::ensure_within_canonical_root(&job_root_canon, &outputs_dir) {
            return self.emit_failed_ack(out_tx, &job.job_id, &e).await;
        }

        let mut log_file = match OpenOptions::new().create(true).append(true).open(&log_path) {
            Ok(f) => f,
            Err(e) => {
                return self
                    .emit_failed_ack(out_tx, &job.job_id, &format!("open log failed: {}", e))
                    .await;
            }
        };

        append_system_log_stage(
            out_tx,
            &job.job_id,
            &mut log_file,
            &format!("[task] working directory: {}\n", job_root_canon.display()),
            Some("creating_dir"),
            Some(10),
        )
        .await;

        // 1. Safe bundle extraction if bundle attached.
        if !job.bundle_sha256.trim().is_empty() {
            append_system_log_stage(
                out_tx,
                &job.job_id,
                &mut log_file,
                "[task] extracting input bundle...\n",
                Some("extracting_bundle"),
                Some(20),
            )
            .await;
            let ext = archive_ext(&job.bundle_filename);
            let bundle_path = ws_root
                .join("cache")
                .join("bundles")
                .join(format!("{}{}", job.bundle_sha256.trim().to_ascii_lowercase(), ext));
            if !bundle_path.is_file() {
                return self
                    .emit_failed_ack(
                        out_tx,
                        &job.job_id,
                        "cached bundle file not found on compute node",
                    )
                    .await;
            }
            let max_extract = (cfg.max_bundle_mb.max(1) as u64)
                .saturating_mul(1024 * 1024)
                .saturating_mul(10)
                .max(files::DEFAULT_MAX_EXTRACT_BYTES);
            let bpath = bundle_path.clone();
            let wdir = work_dir.clone();
            let extract_res = tokio::task::spawn_blocking(move || {
                let res = files::safe_extract_archive(&bpath, &wdir, max_extract);
                if res.is_err() {
                    let _ = files::clear_dir_contents(&wdir);
                }
                res
            })
            .await
            .map_err(|e| e.to_string())?;
            if let Err(e) = extract_res {
                return self
                    .emit_failed_ack(out_tx, &job.job_id, &format!("bundle extraction failed: {}", e))
                    .await;
            }
        }

        // Resolve working_subdir safely inside work_dir (blocking symlink escape).
        let work_canon = match fs::canonicalize(&work_dir) {
            Ok(p) => p,
            Err(e) => {
                return self
                    .emit_failed_ack(out_tx, &job.job_id, &format!("work_dir inaccessible: {}", e))
                    .await;
            }
        };
        let working_rel = match files::validate_safe_rel_path(&job.working_subdir, true) {
            Ok(rel) => rel,
            Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
        };
        if !working_rel.as_os_str().is_empty() {
            if let Err(e) = files::check_no_symlink_components(&work_canon, &working_rel) {
                return self.emit_failed_ack(out_tx, &job.job_id, &e).await;
            }
        }
        let run_cwd = if working_rel.as_os_str().is_empty() {
            work_canon.clone()
        } else {
            match files::ensure_within_canonical_root(&work_canon, &work_canon.join(&working_rel)) {
                Ok(p) => p,
                Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
            }
        };
        if !run_cwd.is_dir() {
            return self
                .emit_failed_ack(out_tx, &job.job_id, "working_subdir does not exist")
                .await;
        }

        // 2. Resolve environment preset, optional per-task Conda env, or isolated venv.
        let detected = self.envs.read().await.clone();
        let selected_preset = resolve_preset(&detected, &job.env_preset);
        let mut venv_dir: Option<PathBuf> = None;
        let mut task_conda_dir: Option<PathBuf> = None;
        let mut effective_cmd = job.command.clone();
        let per_task_conda = job.conda_env_mode.trim().eq_ignore_ascii_case("per_task");

        if per_task_conda {
            if !cfg.allow_remote_env_manage || !job.allow_task_conda_env {
                return self
                    .emit_failed_ack(
                        out_tx,
                        &job.job_id,
                        "per-task Conda environment creation is disabled on this compute node or workspace binding",
                    )
                    .await;
            }
            let Some(conda_bin) = env_probe::find_conda_executable() else {
                return self
                    .emit_failed_ack(
                        out_tx,
                        &job.job_id,
                        "conda/mamba executable not found on this compute node",
                    )
                    .await;
            };
            let py_ver = match conda_ops::validate_python_version(&job.conda_python_version) {
                Ok(v) => v,
                Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
            };
            let conda_pkgs = match conda_ops::validate_package_specs(&job.conda_packages) {
                Ok(v) => v,
                Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
            };
            let pip_pkgs = match conda_ops::validate_package_specs(&job.conda_pip_packages) {
                Ok(v) => v,
                Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
            };
            let torch_gpu = match conda_ops::validate_torch_gpu_tag(&job.conda_torch_gpu) {
                Ok(v) => v,
                Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
            };

            let prefix = job_root_canon.join("conda-env");
            let req_path = run_cwd.join("requirements.txt");
            let req_opt = if job.auto_install_requirements && req_path.is_file() {
                Some(req_path.as_path())
            } else {
                None
            };

            let (prog_tx, mut prog_rx) =
                mpsc::channel::<(String, u8, String, String)>(128);
            let tx_log = out_tx.clone();
            let job_id_log = job.job_id.clone();
            let log_path_clone = log_path.clone();
            let fwd_task = tokio::spawn(async move {
                let mut f = OpenOptions::new().create(true).append(true).open(&log_path_clone).ok();
                while let Some((stage, pct, _msg, chunk)) = prog_rx.recv().await {
                    if !chunk.is_empty() {
                        if let Some(ref mut lf) = f {
                            let _ = lf.write_all(chunk.as_bytes());
                        }
                    }
                    let _ = tx_log
                        .send(Envelope {
                            msg_type: "compute.job_log".to_string(),
                            id: None,
                            payload: Some(json!({
                                "job_id": job_id_log,
                                "stream": "system",
                                "data": chunk,
                                "stage": stage,
                                "progress_pct": pct,
                                "ts": Utc::now().to_rfc3339(),
                            })),
                        })
                        .await;
                }
            });

            let exec_spawn = self.clone();
            let jid_spawn = job.job_id.clone();
            let cancel_flag = Arc::new(std::sync::atomic::AtomicBool::new(false));
            let cancel_flag_chk = cancel_flag.clone();
            let (cw_tx, cw_rx) = tokio::sync::oneshot::channel::<()>();
            let cancel_poll = {
                let exec_c = self.clone();
                let jid_c = job.job_id.clone();
                let fl = cancel_flag.clone();
                tokio::spawn(async move {
                    let mut rx = cw_rx;
                    loop {
                        tokio::select! {
                            _ = &mut rx => break,
                            _ = tokio::time::sleep(Duration::from_millis(150)) => {
                                if exec_c.is_cancelled(&jid_c).await {
                                    fl.store(true, std::sync::atomic::Ordering::SeqCst);
                                    break;
                                }
                            }
                        }
                    }
                })
            };

            let create_res = conda_ops::run_conda_create(
                &conda_bin,
                &prefix,
                &py_ver,
                &conda_pkgs,
                &pip_pkgs,
                req_opt,
                &torch_gpu,
                |stage, pct, msg, chunk| {
                    let _ = prog_tx.try_send((
                        stage.to_string(),
                        pct,
                        msg.to_string(),
                        chunk.to_string(),
                    ));
                },
                |handle| {
                    let ec = exec_spawn.clone();
                    let jid = jid_spawn.clone();
                    if let Ok(rt_h) = tokio::runtime::Handle::try_current() {
                        rt_h.spawn(async move {
                            let mut map = ec.active.write().await;
                            if let Some(entry) = map.get_mut(&jid) {
                                let already = entry.cancelled;
                                entry.tree = Some(handle.clone());
                                if already {
                                    drop(map);
                                    process_tree::kill_tree_async(handle).await;
                                }
                            }
                        });
                    }
                },
                || cancel_flag_chk.load(std::sync::atomic::Ordering::SeqCst),
            )
            .await;

            let _ = cw_tx.send(());
            let _ = cancel_poll.await;
            drop(prog_tx);
            let _ = fwd_task.await;

            // Clear Conda handle before spawning the actual job command.
            if let Some(entry) = self.active.write().await.get_mut(&job.job_id) {
                entry.tree = None;
            }

            if self.is_cancelled(&job.job_id).await {
                self.emit_finished(out_tx, &job.job_id, "cancelled", None, "", &log_path, &outputs_dir)
                    .await;
                return Ok(());
            }
            if let Err(e) = create_res {
                return self
                    .emit_failed_ack(
                        out_tx,
                        &job.job_id,
                        &format!("per-task conda env creation failed: {}", e),
                    )
                    .await;
            }
            task_conda_dir = Some(prefix);
        } else if let Some(ref preset) = selected_preset {
            if preset.kind.eq_ignore_ascii_case("matlab") {
                effective_cmd = wrap_matlab_command(&effective_cmd, &preset.path);
            } else if preset.kind.eq_ignore_ascii_case("venv") && job.isolate_python {
                let ws_r = ws_root.clone();
                match tokio::task::spawn_blocking(move || env_probe::ensure_workspace_venv(&ws_r))
                    .await
                    .map_err(|e| e.to_string())?
                {
                    Ok(dir) => venv_dir = Some(dir),
                    Err(e) => {
                        append_system_log(
                            out_tx,
                            &job.job_id,
                            &mut log_file,
                            &format!("[env] warning: workspace venv unavailable: {}\n", e),
                        )
                        .await;
                    }
                }
            }

            let (should_install, skip_reason) =
                env_probe::should_auto_install_requirements(preset, job.auto_install_requirements);
            if let Some(reason) = skip_reason {
                append_system_log(
                    out_tx,
                    &job.job_id,
                    &mut log_file,
                    &format!("[env] {}\n", reason),
                )
                .await;
            } else if should_install && run_cwd.join("requirements.txt").is_file() {
                let install_py: Option<PathBuf> = if let Some(ref vd) = venv_dir {
                    Some(env_probe::venv_python_path(vd))
                } else if !preset.path.trim().is_empty() {
                    let p = PathBuf::from(preset.path.trim());
                    p.is_file().then_some(p)
                } else {
                    None
                };
                if let Some(py) = install_py {
                    append_system_log_stage(
                        out_tx,
                        &job.job_id,
                        &mut log_file,
                        &format!(
                            "[env] installing requirements.txt into {}...\n",
                            preset.name
                        ),
                        Some("pip_install"),
                        Some(85),
                    )
                    .await;
                    let req_path = run_cwd.join("requirements.txt");
                    let install_res = tokio::task::spawn_blocking(move || {
                        let uv_bin = if cfg!(windows) { "uv.exe" } else { "uv" };
                        if let Some(uv) = env_probe::which_in_path(uv_bin) {
                            let mut cmd = std::process::Command::new(uv);
                            cmd.args([
                                "pip",
                                "install",
                                "--python",
                                &py.to_string_lossy(),
                                "-r",
                                &req_path.to_string_lossy(),
                            ])
                            .stdin(std::process::Stdio::null());
                            #[cfg(windows)]
                            {
                                use std::os::windows::process::CommandExt;
                                cmd.creation_flags(0x0800_0000);
                            }
                            if let Ok(s) = cmd.status() {
                                if s.success() {
                                    return Ok(());
                                }
                            }
                        }
                        let mut cmd = std::process::Command::new(&py);
                        cmd.args(["-m", "pip", "install", "-r", &req_path.to_string_lossy()])
                            .stdin(std::process::Stdio::null());
                        #[cfg(windows)]
                        {
                            use std::os::windows::process::CommandExt;
                            cmd.creation_flags(0x0800_0000);
                        }
                        let st = cmd.status().map_err(|e| e.to_string())?;
                        if st.success() {
                            Ok(())
                        } else {
                            Err(format!("pip install exited with {}", st))
                        }
                    })
                    .await
                    .map_err(|e| e.to_string())?;
                    if let Err(e) = install_res {
                        return self
                            .emit_failed_ack(
                                out_tx,
                                &job.job_id,
                                &format!("requirements install failed: {}", e),
                            )
                            .await;
                    }
                }
            }
        }

        // Check if cancelled during preparation.
        if self.is_cancelled(&job.job_id).await {
            self.emit_finished(out_tx, &job.job_id, "cancelled", None, "", &log_path, &outputs_dir)
                .await;
            return Ok(());
        }

        append_system_log_stage(
            out_tx,
            &job.job_id,
            &mut log_file,
            "[task] starting command...\n",
            Some("starting"),
            Some(100),
        )
        .await;

        // 3. Build shell command and inject INFOFLOW_* + local-only shared data dirs.
        let mut cmd = build_shell_command(&effective_cmd, job.shell.as_deref());
        cmd.current_dir(&run_cwd);

        let local_shared = cfg.local_shared_dirs_for(&job.workspace_id);
        for (k, v) in build_job_env_vars(
            &job.job_id,
            &job.workspace_id,
            &work_dir,
            &outputs_dir,
            &local_shared,
            &job.extra_env,
        ) {
            cmd.env(k, v);
        }
        cmd.env("INFOFLOW_TASK_DIR", &job_root_canon);

        if let Some(ref tc) = task_conda_dir {
            cmd.env("CONDA_PREFIX", tc);
            cmd.env("CONDA_DEFAULT_ENV", "task-conda-env");
            cmd.env("INFOFLOW_CONDA_ENV", tc);
            prepend_path_dirs(&mut cmd, &env_probe::conda_env_path_dirs(tc));
        } else if let Some(ref vd) = venv_dir {
            cmd.env("VIRTUAL_ENV", vd);
            prepend_path_dir(&mut cmd, &venv_bin_dir(vd));
        } else if let Some(ref preset) = selected_preset {
            let kind = preset.kind.to_ascii_lowercase();
            if matches!(kind.as_str(), "conda" | "mamba" | "micromamba") && !preset.path.is_empty() {
                if let Some(prefix) = env_probe::conda_prefix_from_python(Path::new(&preset.path)) {
                    cmd.env("CONDA_PREFIX", &prefix);
                    cmd.env("CONDA_DEFAULT_ENV", &preset.name);
                    cmd.env("INFOFLOW_CONDA_ENV", &prefix);
                    prepend_path_dirs(&mut cmd, &env_probe::conda_env_path_dirs(&prefix));
                }
            } else if kind == "python" && !preset.path.is_empty() {
                if let Some(parent) = Path::new(&preset.path).parent() {
                    prepend_path_dir(&mut cmd, parent);
                }
            }
        }

        // 4. Spawn in process tree (Job Object on Windows / PGID on Unix).
        let (mut child, tree) = match process_tree::spawn_and_track(&mut cmd) {
            Ok(pair) => pair,
            Err(e) => return self.emit_failed_ack(out_tx, &job.job_id, &e).await,
        };
        let tree_arc = Arc::new(tree);

        let already_cancelled = {
            let mut map = self.active.write().await;
            if let Some(entry) = map.get_mut(&job.job_id) {
                entry.tree = Some(tree_arc.clone());
                if entry.cancelled {
                    true
                } else {
                    entry.status = "running".to_string();
                    false
                }
            } else {
                false
            }
        };

        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.job_ack".to_string(),
                id: None,
                payload: Some(json!({
                    "job_id": job.job_id,
                    "status": "running",
                    "started_at": Utc::now().to_rfc3339(),
                })),
            })
            .await;

        if already_cancelled {
            process_tree::kill_tree_async(tree_arc.clone()).await;
        }

        // 5. Stream stdout/stderr to log file and WS (200ms or 8 KiB batches).
        let (chunk_tx, mut chunk_rx) = mpsc::channel::<(&'static str, Vec<u8>)>(64);
        let stdout_task = child.stdout.take().map(|mut reader| {
            let tx = chunk_tx.clone();
            tokio::spawn(async move {
                let mut buf = [0u8; 4096];
                while let Ok(n) = reader.read(&mut buf).await {
                    if n == 0 {
                        break;
                    }
                    if tx.send(("stdout", buf[..n].to_vec())).await.is_err() {
                        break;
                    }
                }
            })
        });
        let stderr_task = child.stderr.take().map(|mut reader| {
            let tx = chunk_tx.clone();
            tokio::spawn(async move {
                let mut buf = [0u8; 4096];
                while let Ok(n) = reader.read(&mut buf).await {
                    if n == 0 {
                        break;
                    }
                    if tx.send(("stderr", buf[..n].to_vec())).await.is_err() {
                        break;
                    }
                }
            })
        });
        drop(chunk_tx);

        let timeout_dur = Duration::from_secs(job.timeout_sec.clamp(60, 604_800));
        let deadline = tokio::time::Instant::now() + timeout_dur;
        let mut timed_out = false;
        let mut exit_code: Option<i32> = None;
        let mut pending_stdout = String::new();
        let mut pending_stderr = String::new();
        let mut log_offset: u64 = 0;
        let mut last_flush = Instant::now();
        let mut flush_tick = tokio::time::interval(LOG_FLUSH_INTERVAL);
        flush_tick.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);

        let mut wait_done = false;
        let mut chunks_done = false;

        while !wait_done || !chunks_done {
            tokio::select! {
                maybe_chunk = chunk_rx.recv(), if !chunks_done => {
                    match maybe_chunk {
                        Some((stream, data)) => {
                            let s = decode_process_output(&data);
                            let _ = log_file.write_all(s.as_bytes());
                            log_offset = log_offset.saturating_add(s.len() as u64);
                            if stream == "stderr" {
                                pending_stderr.push_str(&s);
                            } else {
                                pending_stdout.push_str(&s);
                            }
                            if pending_stdout.len() + pending_stderr.len() >= LOG_FLUSH_BYTES
                                || last_flush.elapsed() >= LOG_FLUSH_INTERVAL
                            {
                                flush_logs(out_tx, &job.job_id, &mut pending_stdout, &mut pending_stderr, log_offset).await;
                                last_flush = Instant::now();
                                if let Some(e) = self.active.write().await.get_mut(&job.job_id) {
                                    e.log_offset = log_offset;
                                }
                            }
                        }
                        None => chunks_done = true,
                    }
                }
                _ = flush_tick.tick() => {
                    if !pending_stdout.is_empty() || !pending_stderr.is_empty() {
                        flush_logs(out_tx, &job.job_id, &mut pending_stdout, &mut pending_stderr, log_offset).await;
                        last_flush = Instant::now();
                        if let Some(e) = self.active.write().await.get_mut(&job.job_id) {
                            e.log_offset = log_offset;
                        }
                    }
                }
                status_res = child.wait(), if !wait_done => {
                    wait_done = true;
                    match status_res {
                        Ok(st) => exit_code = st.code(),
                        Err(e) => warn!(job_id = %job.job_id, error = %e, "child.wait error"),
                    }
                }
                _ = tokio::time::sleep_until(deadline), if !wait_done && !timed_out => {
                    timed_out = true;
                    process_tree::kill_tree_async(tree_arc.clone()).await;
                }
            }
        }

        if let Some(t) = stdout_task {
            let _ = t.await;
        }
        if let Some(t) = stderr_task {
            let _ = t.await;
        }
        flush_logs(
            out_tx,
            &job.job_id,
            &mut pending_stdout,
            &mut pending_stderr,
            log_offset,
        )
        .await;
        let _ = log_file.flush();
        drop(log_file);

        let cancelled = self.is_cancelled(&job.job_id).await;
        let final_status = if cancelled {
            "cancelled"
        } else if timed_out {
            "timeout"
        } else if exit_code == Some(0) {
            "succeeded"
        } else {
            "failed"
        };
        let err_msg = if timed_out {
            format!("job timed out after {} seconds", timeout_dur.as_secs())
        } else {
            String::new()
        };

        self.emit_finished(
            out_tx,
            &job.job_id,
            final_status,
            exit_code,
            &err_msg,
            &log_path,
            &outputs_dir,
        )
        .await;
        info!(job_id = %job.job_id, status = final_status, ?exit_code, "compute job finished");
        Ok(())
    }

    async fn is_cancelled(&self, job_id: &str) -> bool {
        self.active
            .read()
            .await
            .get(job_id)
            .map(|j| j.cancelled)
            .unwrap_or(false)
    }

    async fn emit_failed_ack(
        &self,
        out_tx: &mpsc::Sender<Envelope>,
        job_id: &str,
        error: &str,
    ) -> Result<(), String> {
        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.job_ack".to_string(),
                id: None,
                payload: Some(json!({
                    "job_id": job_id,
                    "status": "failed",
                    "error": error,
                })),
            })
            .await;
        Err(error.to_string())
    }

    #[allow(clippy::too_many_arguments)]
    async fn emit_finished(
        &self,
        out_tx: &mpsc::Sender<Envelope>,
        job_id: &str,
        status: &str,
        exit_code: Option<i32>,
        error_message: &str,
        log_path: &Path,
        outputs_dir: &Path,
    ) {
        let (log_tail, _) = files::read_log_tail(log_path, 0, MAX_LOG_TAIL_BYTES);
        let summary = files::summarize_outputs_dir(outputs_dir);
        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.job_finished".to_string(),
                id: None,
                payload: Some(json!({
                    "job_id": job_id,
                    "status": status,
                    "exit_code": exit_code,
                    "error_message": error_message,
                    "log_tail": log_tail,
                    "artifacts_summary": summary,
                    "finished_at": Utc::now().to_rfc3339(),
                })),
            })
            .await;
    }
}

async fn flush_logs(
    out_tx: &mpsc::Sender<Envelope>,
    job_id: &str,
    stdout: &mut String,
    stderr: &mut String,
    offset: u64,
) {
    if !stdout.is_empty() {
        let data = std::mem::take(stdout);
        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.job_log".to_string(),
                id: None,
                payload: Some(json!({
                    "job_id": job_id,
                    "stream": "stdout",
                    "data": data,
                    "offset": offset,
                    "ts": Utc::now().to_rfc3339(),
                })),
            })
            .await;
    }
    if !stderr.is_empty() {
        let data = std::mem::take(stderr);
        let _ = out_tx
            .send(Envelope {
                msg_type: "compute.job_log".to_string(),
                id: None,
                payload: Some(json!({
                    "job_id": job_id,
                    "stream": "stderr",
                    "data": data,
                    "offset": offset,
                    "ts": Utc::now().to_rfc3339(),
                })),
            })
            .await;
    }
}

async fn append_system_log(
    out_tx: &mpsc::Sender<Envelope>,
    job_id: &str,
    log_file: &mut fs::File,
    msg: &str,
) {
    append_system_log_stage(out_tx, job_id, log_file, msg, None, None).await;
}

async fn append_system_log_stage(
    out_tx: &mpsc::Sender<Envelope>,
    job_id: &str,
    log_file: &mut fs::File,
    msg: &str,
    stage: Option<&str>,
    progress_pct: Option<u8>,
) {
    let _ = log_file.write_all(msg.as_bytes());
    let mut payload = json!({
        "job_id": job_id,
        "stream": "system",
        "data": msg,
        "ts": Utc::now().to_rfc3339(),
    });
    if let Some(obj) = payload.as_object_mut() {
        if let Some(st) = stage {
            obj.insert("stage".to_string(), json!(st));
        }
        if let Some(pct) = progress_pct {
            obj.insert("progress_pct".to_string(), json!(pct));
        }
    }
    let _ = out_tx
        .send(Envelope {
            msg_type: "compute.job_log".to_string(),
            id: None,
            payload: Some(payload),
        })
        .await;
}

pub fn is_valid_date_segment(raw: &str) -> bool {
    let b = raw.as_bytes();
    b.len() == 10
        && b[4] == b'-'
        && b[7] == b'-'
        && b[0..4].iter().all(u8::is_ascii_digit)
        && b[5..7].iter().all(u8::is_ascii_digit)
        && b[8..10].iter().all(u8::is_ascii_digit)
}

pub fn validate_and_resolve_task_dir(
    data_root: &Path,
    task_dir: &str,
    expected_job_id: &str,
) -> Result<PathBuf, String> {
    let raw = task_dir.trim();
    if raw.is_empty() {
        return Err("task_dir is empty".to_string());
    }
    if raw.contains('\0') || raw.contains('\\') || raw.chars().any(char::is_control) {
        return Err("invalid characters in task_dir".to_string());
    }
    let parts: Vec<&str> = raw.split('/').collect();
    if parts.len() != 3 || parts[0] != "task" {
        return Err("task_dir must match task/YYYY-MM-DD/<name>-<uuid>".to_string());
    }
    let date_seg = parts[1];
    let folder_seg = parts[2];
    if !is_valid_date_segment(date_seg) {
        return Err("task_dir date segment must be YYYY-MM-DD".to_string());
    }
    if folder_seg.is_empty()
        || folder_seg == "."
        || folder_seg == ".."
        || folder_seg.contains("..")
        || folder_seg.contains(':')
        || folder_seg.len() > 160
    {
        return Err("invalid task_dir folder segment".to_string());
    }
    if !expected_job_id.trim().is_empty()
        && !folder_seg
            .to_ascii_lowercase()
            .ends_with(&expected_job_id.trim().to_ascii_lowercase())
    {
        return Err("task_dir folder does not match job_id".to_string());
    }

    fs::create_dir_all(data_root)
        .map_err(|e| format!("failed to ensure data_root {}: {}", data_root.display(), e))?;
    let root_canon = fs::canonicalize(data_root)
        .map_err(|e| format!("data_root inaccessible: {}", e))?;
    let rel = PathBuf::from("task").join(date_seg).join(folder_seg);
    files::check_no_symlink_components(&root_canon, &rel)?;
    Ok(root_canon.join(rel))
}

pub fn is_safe_id(raw: &str) -> bool {
    !raw.is_empty()
        && raw.len() <= 128
        && raw
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
}

fn archive_ext(filename: &str) -> &'static str {
    let lower = filename.to_ascii_lowercase();
    if lower.ends_with(".tar.gz") {
        ".tar.gz"
    } else if lower.ends_with(".tgz") {
        ".tgz"
    } else if lower.ends_with(".tar") {
        ".tar"
    } else {
        ".zip"
    }
}

fn resolve_preset(envs: &[ComputeEnvPreset], preset_id: &str) -> Option<ComputeEnvPreset> {
    let trimmed = preset_id.trim();
    if trimmed.is_empty() {
        return envs.iter().find(|e| e.is_default).cloned();
    }
    if let Some(exact) = envs.iter().find(|e| e.id.eq_ignore_ascii_case(trimmed)) {
        return Some(exact.clone());
    }
    if trimmed.eq_ignore_ascii_case("matlab") {
        return envs
            .iter()
            .find(|e| e.kind.eq_ignore_ascii_case("matlab"))
            .cloned();
    }
    if env_probe::is_workspace_venv_preset_id(trimmed) {
        return envs
            .iter()
            .find(|e| e.kind.eq_ignore_ascii_case("venv"))
            .cloned();
    }
    None
}

pub fn wrap_matlab_command(command: &str, matlab_bin: &str) -> String {
    let trimmed = command.trim();
    let lower = trimmed.to_ascii_lowercase();
    if lower.starts_with("matlab ") || lower.starts_with("matlab.exe ") || lower == "matlab" {
        return trimmed.to_string();
    }
    let escaped = trimmed.replace('"', "\\\"");
    let exe = if matlab_bin.trim().is_empty() {
        "matlab"
    } else {
        matlab_bin.trim()
    };
    if exe.contains(' ') {
        format!("\"{}\" -batch \"{}\"", exe, escaped)
    } else {
        format!("{} -batch \"{}\"", exe, escaped)
    }
}

pub fn build_job_env_vars(
    job_id: &str,
    workspace_id: &str,
    work_dir: &Path,
    outputs_dir: &Path,
    local_shared_dirs: &[SharedDataDir],
    extra_env: &HashMap<String, String>,
) -> Vec<(String, String)> {
    let mut vars = Vec::new();
    let mut has_python_utf8 = false;
    let mut has_python_io_encoding = false;
    for (k, v) in extra_env {
        let upper = k.to_ascii_uppercase();
        if upper.starts_with("INFOFLOW_")
            || FORBIDDEN_ENV_KEYS.iter().any(|b| *b == upper)
            || v.contains('\0')
        {
            continue;
        }
        if upper == "PYTHONUTF8" {
            has_python_utf8 = true;
        } else if upper == "PYTHONIOENCODING" {
            has_python_io_encoding = true;
        }
        vars.push((k.clone(), v.clone()));
    }
    if !has_python_utf8 {
        vars.push(("PYTHONUTF8".into(), "1".into()));
    }
    if !has_python_io_encoding {
        vars.push(("PYTHONIOENCODING".into(), "utf-8".into()));
    }
    vars.push(("INFOFLOW_JOB_ID".into(), job_id.to_string()));
    vars.push(("INFOFLOW_WORKSPACE_ID".into(), workspace_id.to_string()));
    vars.push((
        "INFOFLOW_JOB_DIR".into(),
        work_dir.to_string_lossy().into_owned(),
    ));
    vars.push((
        "INFOFLOW_OUTPUT_DIR".into(),
        outputs_dir.to_string_lossy().into_owned(),
    ));
    for sd in local_shared_dirs {
        let p = Path::new(sd.path.trim());
        if p.exists() {
            if let Some(env_key) = normalize_alias_env_key(&sd.alias) {
                vars.push((env_key, p.to_string_lossy().into_owned()));
            }
        }
    }
    vars
}

pub fn decode_process_output(bytes: &[u8]) -> String {
    let raw = if let Ok(utf8) = std::str::from_utf8(bytes) {
        utf8.to_string()
    } else {
        #[cfg(windows)]
        {
            decode_windows_acp(bytes).unwrap_or_else(|| String::from_utf8_lossy(bytes).into_owned())
        }
        #[cfg(not(windows))]
        {
            String::from_utf8_lossy(bytes).into_owned()
        }
    };
    raw.replace('\x08', "")
}

#[cfg(windows)]
fn decode_windows_acp(bytes: &[u8]) -> Option<String> {
    use windows_sys::Win32::Globalization::{MultiByteToWideChar, CP_ACP};
    if bytes.is_empty() {
        return Some(String::new());
    }
    let src_len = i32::try_from(bytes.len()).ok()?;
    // SAFETY: MultiByteToWideChar with null output buffer computes the required UTF-16 code unit count.
    let needed = unsafe { MultiByteToWideChar(CP_ACP, 0, bytes.as_ptr(), src_len, std::ptr::null_mut(), 0) };
    if needed <= 0 {
        return None;
    }
    let mut wide = vec![0u16; needed as usize];
    // SAFETY: `wide` has exactly `needed` writable u16 slots matching the first call.
    let written = unsafe {
        MultiByteToWideChar(CP_ACP, 0, bytes.as_ptr(), src_len, wide.as_mut_ptr(), needed)
    };
    if written <= 0 {
        return None;
    }
    wide.truncate(written as usize);
    Some(String::from_utf16_lossy(&wide))
}

pub fn build_shell_command_args(command: &str, shell_hint: Option<&str>) -> (String, Vec<String>) {
    let hint = shell_hint.unwrap_or("").trim().to_ascii_lowercase();
    #[cfg(windows)]
    {
        if hint == "cmd" || hint == "cmd.exe" {
            let cmd_str = if command.trim_start().to_ascii_lowercase().starts_with("chcp ") {
                command.to_string()
            } else {
                format!("chcp 65001 >nul & {}", command)
            };
            ("cmd.exe".into(), vec!["/C".into(), cmd_str])
        } else {
            let ps_cmd = format!(
                "[Console]::InputEncoding = [Console]::OutputEncoding = $OutputEncoding = [System.Text.UTF8Encoding]::new($false); {}",
                command
            );
            (
                "powershell.exe".into(),
                vec![
                    "-NoProfile".into(),
                    "-NonInteractive".into(),
                    "-Command".into(),
                    ps_cmd,
                ],
            )
        }
    }
    #[cfg(not(windows))]
    {
        let _ = hint;
        if Path::new("/bin/bash").exists() || env_probe::which_in_path("bash").is_some() {
            ("bash".into(), vec!["-lc".into(), command.to_string()])
        } else {
            ("sh".into(), vec!["-c".into(), command.to_string()])
        }
    }
}

fn build_shell_command(command: &str, shell_hint: Option<&str>) -> tokio::process::Command {
    let (prog, args) = build_shell_command_args(command, shell_hint);
    let mut cmd = tokio::process::Command::new(prog);
    cmd.args(args);
    cmd
}

fn venv_bin_dir(venv_dir: &Path) -> PathBuf {
    #[cfg(windows)]
    {
        venv_dir.join("Scripts")
    }
    #[cfg(not(windows))]
    {
        venv_dir.join("bin")
    }
}

fn prepend_path_dir(cmd: &mut tokio::process::Command, dir: &Path) {
    prepend_path_dirs(cmd, &[dir.to_path_buf()]);
}

fn prepend_path_dirs(cmd: &mut tokio::process::Command, dirs: &[PathBuf]) {
    if dirs.is_empty() {
        return;
    }
    let cur = std::env::var_os("PATH").unwrap_or_default();
    let mut paths: Vec<PathBuf> = dirs.to_vec();
    paths.extend(std::env::split_paths(&cur));
    if let Ok(joined) = std::env::join_paths(paths) {
        cmd.env("PATH", joined);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wraps_matlab_and_injects_shared_env() {
        assert_eq!(
            wrap_matlab_command("run('sim.m'); exit", "matlab"),
            "matlab -batch \"run('sim.m'); exit\""
        );
        assert_eq!(
            wrap_matlab_command("matlab -nodisplay -r test", "matlab"),
            "matlab -nodisplay -r test"
        );
        assert_eq!(
            wrap_matlab_command("train", r"C:\Program Files\MATLAB\R2024b\bin\matlab.exe"),
            r#""C:\Program Files\MATLAB\R2024b\bin\matlab.exe" -batch "train""#
        );

        let existing_dir = std::env::temp_dir();
        let shared = vec![SharedDataDir {
            alias: "rl_datasets".into(),
            path: existing_dir.to_string_lossy().into_owned(),
        }];
        let mut extra = HashMap::new();
        extra.insert("LR".into(), "3e-4".into());
        extra.insert("INFOFLOW_JOB_ID".into(), "spoof".into());
        extra.insert("PATH".into(), "/evil".into());

        let env_list = build_job_env_vars(
            "job-1",
            "ws-1",
            Path::new("/w/work"),
            Path::new("/w/outputs"),
            &shared,
            &extra,
        );
        let map: HashMap<_, _> = env_list.into_iter().collect();
        assert_eq!(map.get("LR").map(String::as_str), Some("3e-4"));
        assert_eq!(map.get("INFOFLOW_JOB_ID").map(String::as_str), Some("job-1"));
        assert_eq!(map.get("INFOFLOW_WORKSPACE_ID").map(String::as_str), Some("ws-1"));
        assert_eq!(map.get("PYTHONUTF8").map(String::as_str), Some("1"));
        assert_eq!(map.get("PYTHONIOENCODING").map(String::as_str), Some("utf-8"));
        assert!(!map.contains_key("PATH"));
        assert_eq!(
            map.get("INFOFLOW_SHARED_RL_DATASETS").map(String::as_str),
            Some(existing_dir.to_string_lossy().as_ref())
        );

        #[cfg(windows)]
        {
            let (p, args) = build_shell_command_args("echo hi", Some("cmd"));
            assert_eq!(p, "cmd.exe");
            assert_eq!(args, vec!["/C", "chcp 65001 >nul & echo hi"]);
            let (_, args_chcp) = build_shell_command_args("chcp 65001 >nul & echo hi", Some("cmd"));
            assert_eq!(args_chcp, vec!["/C", "chcp 65001 >nul & echo hi"]);
            let (p2, args2) = build_shell_command_args("Write-Host hi", None);
            assert_eq!(p2, "powershell.exe");
            assert_eq!(args2[0], "-NoProfile");
            assert!(args2[3].contains("UTF8Encoding"));
            assert!(args2[3].ends_with("Write-Host hi"));
        }
        #[cfg(not(windows))]
        {
            let (p, args) = build_shell_command_args("echo hi", None);
            assert!(p == "bash" || p == "sh");
            assert_eq!(args.last().map(String::as_str), Some("echo hi"));
        }
    }

    #[test]
    fn decodes_utf8_and_strips_matlab_backspace() {
        assert_eq!(
            decode_process_output("{\x08函数或变量 'run_matlab_demo' 无法识别。\n}\x08".as_bytes()),
            "{函数或变量 'run_matlab_demo' 无法识别。\n}"
        );
        assert_eq!(decode_process_output(b"plain ascii\r\n"), "plain ascii\r\n");
    }

    #[tokio::test]
    async fn extraction_failure_wipes_partial_work_dir_before_failed_ack() {
        let root = std::env::temp_dir().join(format!("infoflow-exec-wipe-{}", uuid::Uuid::new_v4()));
        let ws_id = "ws-test";
        let job_id = "job-test";
        let sha = "deadbeef";
        let cache_dir = root.join("workspaces").join(ws_id).join("cache").join("bundles");
        fs::create_dir_all(&cache_dir).unwrap();
        let zip_path = cache_dir.join(format!("{}.zip", sha));
        {
            let f = fs::File::create(&zip_path).unwrap();
            let mut z = zip::ZipWriter::new(f);
            let opts = zip::write::SimpleFileOptions::default();
            z.start_file("sub/partial.txt", opts).unwrap();
            z.write_all(b"partial content").unwrap();
            z.start_file("../escape.txt", opts).unwrap();
            z.write_all(b"evil").unwrap();
            z.finish().unwrap();
        }

        let mut cfg = ComputeAgentConfig::default();
        cfg.data_root = root.to_string_lossy().into_owned();
        let exec = JobExecutor::new(
            Arc::new(RwLock::new(cfg)),
            Arc::new(RwLock::new(Vec::new())),
        );
        let (tx, mut rx) = mpsc::channel::<Envelope>(8);
        let res = exec
            .run_job_inner(
                JobDispatchPayload {
                    job_id: job_id.into(),
                    workspace_id: ws_id.into(),
                    name: "wipe-test".into(),
                    command: "echo should-not-run".into(),
                    env_preset: String::new(),
                    auto_install_requirements: false,
                    extra_env: HashMap::new(),
                    bundle_id: None,
                    bundle_sha256: sha.into(),
                    bundle_filename: "bad.zip".into(),
                    working_subdir: String::new(),
                    output_subdir: "outputs".into(),
                    timeout_sec: 60,
                    isolate_storage: true,
                    isolate_python: true,
                    shell: None,
                    task_dir: String::new(),
                    conda_env_mode: String::new(),
                    conda_python_version: String::new(),
                    conda_packages: Vec::new(),
                    conda_pip_packages: Vec::new(),
                    conda_torch_gpu: String::new(),
                    allow_task_conda_env: true,
                },
                &tx,
            )
            .await;

        assert!(res.is_err());
        let mut ack = None;
        while let Ok(env) = rx.try_recv() {
            if env.msg_type == "compute.job_ack" {
                ack = Some(env);
                break;
            }
        }
        let ack = ack.expect("expected failed compute.job_ack");
        assert_eq!(ack.msg_type, "compute.job_ack");
        let payload = ack.payload.expect("expected ack payload");
        assert_eq!(payload.get("status").and_then(|v| v.as_str()), Some("failed"));
        assert!(payload
            .get("error")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .contains("bundle extraction failed"));

        let job_root = JobExecutor::job_dir(&root, ws_id, job_id);
        let work_dir = job_root.join("work");
        assert!(work_dir.is_dir(), "work_dir should still exist as an empty directory");
        assert_eq!(
            fs::read_dir(&work_dir).unwrap().count(),
            0,
            "expected zero partial files left in work_dir after extraction failure"
        );
        assert!(!job_root.join("escape.txt").exists());

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn validates_task_dir_layout_and_blocks_traversal() {
        let root = std::env::temp_dir().join(format!("infoflow-taskdir-{}", uuid::Uuid::new_v4()));
        fs::create_dir_all(&root).unwrap();
        let jid = "12345678-1234-1234-1234-1234567890ab";
        let valid = format!("task/2026-12-30/rl-train-{}", jid);
        let resolved = validate_and_resolve_task_dir(&root, &valid, jid).unwrap();
        assert!(resolved.ends_with(Path::new("task").join("2026-12-30").join(format!("rl-train-{}", jid))));

        assert!(validate_and_resolve_task_dir(&root, "jobs/2026-12-30/x", "").is_err());
        assert!(validate_and_resolve_task_dir(&root, "task/2026-12/x", "").is_err());
        assert!(validate_and_resolve_task_dir(&root, "task/2026-12-30/../evil", "").is_err());
        assert!(validate_and_resolve_task_dir(&root, "task\\2026-12-30\\x", "").is_err());
        assert!(validate_and_resolve_task_dir(&root, "task/2026-12-30/a-other-id", jid).is_err());
        let _ = fs::remove_dir_all(&root);
    }
}
