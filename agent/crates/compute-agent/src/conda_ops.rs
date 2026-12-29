use crate::env_probe;
use crate::executor;
use crate::process_tree::{self, ProcessTreeHandle};
use crate::ws_client::ComputeRuntime;
use agent_common::protocol::Envelope;
use chrono::Utc;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::fs;
use std::path::Path;
use std::sync::Arc;
use tokio::io::AsyncReadExt;
use tokio::sync::{mpsc, RwLock};
use tracing::{info, warn};

const MAX_CONCURRENT_CONDA_OPS: usize = 4;
const MAX_PACKAGE_SPECS: usize = 64;
const MAX_PACKAGE_LEN: usize = 128;

#[derive(Debug, Clone, Deserialize)]
pub struct CondaCreateRequest {
    #[serde(default)]
    pub operation_id: String,
    #[serde(default)]
    pub mode: String, // "shared" | "task"
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub task_dir: String,
    #[serde(default)]
    pub python_version: String,
    #[serde(default)]
    pub conda_packages: Vec<String>,
    #[serde(default)]
    pub pip_packages: Vec<String>,
    #[serde(default)]
    pub read_only: bool,
}

#[derive(Debug, Clone, Serialize)]
struct ManagedEnvMeta {
    name: String,
    python_version: String,
    conda_packages: Vec<String>,
    pip_packages: Vec<String>,
    created_at: String,
}

struct ActiveCondaOp {
    cancelled: bool,
    tree: Option<Arc<ProcessTreeHandle>>,
}

#[derive(Clone, Default)]
pub struct CondaOpManager {
    active: Arc<RwLock<HashMap<String, ActiveCondaOp>>>,
}

pub fn validate_conda_env_name(raw: &str) -> Result<String, String> {
    let name = raw.trim();
    if name.is_empty() || name.len() > 64 {
        return Err("environment name must be between 1 and 64 characters".to_string());
    }
    if name.contains("..") || matches!(name.to_ascii_lowercase().as_str(), "base" | "root" | "venv")
    {
        return Err("invalid or reserved environment name".to_string());
    }
    let bytes = name.as_bytes();
    if !bytes[0].is_ascii_alphanumeric() {
        return Err("environment name must start with an ASCII letter or digit".to_string());
    }
    if !name
        .chars()
        .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-'))
    {
        return Err(
            "environment name may only contain ASCII letters, digits, '.', '_', and '-'"
                .to_string(),
        );
    }
    Ok(name.to_string())
}

pub fn validate_python_version(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok("3.11".to_string());
    }
    let parts: Vec<&str> = trimmed.split('.').collect();
    if !(parts.len() == 2 || parts.len() == 3) || parts[0] != "3" {
        return Err("python_version must match 3.X or 3.X.Y".to_string());
    }
    for part in &parts[1..] {
        if part.is_empty() || part.len() > 2 || !part.chars().all(|c| c.is_ascii_digit()) {
            return Err("python_version must match 3.X or 3.X.Y".to_string());
        }
    }
    Ok(trimmed.to_string())
}

pub fn validate_package_specs(pkgs: &[String]) -> Result<Vec<String>, String> {
    if pkgs.len() > MAX_PACKAGE_SPECS {
        return Err(format!("at most {} packages are allowed", MAX_PACKAGE_SPECS));
    }
    let mut out = Vec::with_capacity(pkgs.len());
    for raw in pkgs {
        let s = raw.trim();
        if s.is_empty() {
            continue;
        }
        if s.len() > MAX_PACKAGE_LEN {
            return Err(format!("package spec is too long: {}", s));
        }
        let first = s.as_bytes()[0];
        if !first.is_ascii_alphanumeric() {
            return Err(format!(
                "package spec must start with an alphanumeric character: {}",
                s
            ));
        }
        if !s.chars().all(|c| {
            c.is_ascii_alphanumeric()
                || matches!(
                    c,
                    '.' | '_' | '-' | '=' | '<' | '>' | '!' | '~' | ',' | '[' | ']' | ':' | '/' | '+' | '@'
                )
        }) {
            return Err(format!("invalid characters in package spec: {}", s));
        }
        out.push(s.to_string());
    }
    Ok(out)
}

pub fn parse_conda_progress(line: &str) -> Option<(&'static str, u8, String)> {
    let trimmed = line.trim();
    if trimmed.is_empty() {
        return None;
    }
    let lower = trimmed.to_ascii_lowercase();
    if lower.contains("solving environment") || lower.contains("collecting package metadata") {
        return Some(("solving", 30, truncate_msg(trimmed)));
    }
    if lower.contains("downloading") || lower.contains("fetching") {
        return Some(("downloading", 50, truncate_msg(trimmed)));
    }
    if lower.contains("extracting") || lower.contains("unpacking") {
        return Some(("extracting", 62, truncate_msg(trimmed)));
    }
    if lower.contains("preparing transaction") || lower.contains("verifying transaction") {
        return Some(("linking", 70, truncate_msg(trimmed)));
    }
    if lower.contains("executing transaction") || lower.contains("linking ") {
        return Some(("linking", 76, truncate_msg(trimmed)));
    }
    if lower.contains("collecting ") && !lower.contains("package metadata") {
        return Some(("pip_install", 86, truncate_msg(trimmed)));
    }
    if lower.contains("successfully installed") {
        return Some(("pip_install", 94, truncate_msg(trimmed)));
    }
    None
}

fn truncate_msg(s: &str) -> String {
    let mut out = String::new();
    for (i, ch) in s.chars().enumerate() {
        if i >= 160 {
            out.push('…');
            break;
        }
        out.push(ch);
    }
    out
}

pub fn is_safe_shared_env_id(env_id: &str) -> Option<String> {
    let rest = env_id.trim().strip_prefix("conda:shared:")?;
    validate_conda_env_name(rest).ok()
}

/// Runs `conda/mamba create -y -p <prefix> python=<ver> <pkgs...>`, optionally installs
/// pip packages or `requirements.txt`, and verifies the resulting Python interpreter.
#[allow(clippy::too_many_arguments)]
pub async fn run_conda_create<F, T>(
    conda_bin: &Path,
    prefix: &Path,
    python_version: &str,
    conda_packages: &[String],
    pip_packages: &[String],
    requirements_file: Option<&Path>,
    mut on_progress: F,
    mut on_spawn: T,
    mut is_cancelled: impl FnMut() -> bool,
) -> Result<(), String>
where
    F: FnMut(&str, u8, &str, &str) + Send,
    T: FnMut(Arc<ProcessTreeHandle>) + Send,
{
    if let Some(parent) = prefix.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create parent directory: {}", e))?;
    }

    let mut args = vec![
        "create".to_string(),
        "-y".to_string(),
        "-p".to_string(),
        prefix.to_string_lossy().into_owned(),
        format!("python={}", python_version),
    ];
    for pkg in conda_packages {
        args.push(pkg.clone());
    }

    on_progress(
        "solving",
        25,
        &format!("Creating Conda environment (Python {})...", python_version),
        &format!(
            "[conda] {} {}\n",
            conda_bin.display(),
            args.join(" ")
        ),
    );

    let mut cmd = tokio::process::Command::new(conda_bin);
    cmd.args(&args).stdin(std::process::Stdio::null());
    let res = run_tracked_streaming(
        &mut cmd,
        &mut on_progress,
        &mut on_spawn,
        &mut is_cancelled,
        ("solving", 30),
    )
    .await;
    if let Err(e) = res {
        let _ = fs::remove_dir_all(prefix);
        return Err(e);
    }

    let py = env_probe::conda_env_python_path(prefix);
    if !py.is_file() {
        let _ = fs::remove_dir_all(prefix);
        return Err("conda finished but python executable was not found in target env".to_string());
    }

    if !pip_packages.is_empty() {
        on_progress(
            "pip_install",
            84,
            "Installing pip packages...",
            &format!("[pip] installing {} package(s)...\n", pip_packages.len()),
        );
        let mut pip_cmd = tokio::process::Command::new(&py);
        pip_cmd
            .args(["-m", "pip", "install", "--no-input"])
            .args(pip_packages)
            .stdin(std::process::Stdio::null());
        if let Err(e) = run_tracked_streaming(
            &mut pip_cmd,
            &mut on_progress,
            &mut on_spawn,
            &mut is_cancelled,
            ("pip_install", 86),
        )
        .await
        {
            let _ = fs::remove_dir_all(prefix);
            return Err(e);
        }
    }

    if let Some(req_file) = requirements_file {
        if req_file.is_file() {
            on_progress(
                "pip_install",
                88,
                "Installing requirements.txt...",
                "[pip] installing requirements.txt...\n",
            );
            let mut pip_cmd = tokio::process::Command::new(&py);
            pip_cmd
                .args([
                    "-m",
                    "pip",
                    "install",
                    "--no-input",
                    "-r",
                    &req_file.to_string_lossy(),
                ])
                .stdin(std::process::Stdio::null());
            if let Err(e) = run_tracked_streaming(
                &mut pip_cmd,
                &mut on_progress,
                &mut on_spawn,
                &mut is_cancelled,
                ("pip_install", 90),
            )
            .await
            {
                return Err(e);
            }
        }
    }

    if is_cancelled() {
        let _ = fs::remove_dir_all(prefix);
        return Err("cancelled".to_string());
    }

    on_progress("verifying", 96, "Verifying Python interpreter...", "");
    let ver_out = tokio::process::Command::new(&py)
        .args(["--version"])
        .output()
        .await
        .map_err(|e| format!("failed to verify python: {}", e))?;
    if !ver_out.status.success() {
        let _ = fs::remove_dir_all(prefix);
        return Err(format!("python verification exited with {}", ver_out.status));
    }
    let ver_text = String::from_utf8_lossy(&ver_out.stdout)
        .trim()
        .to_string();
    on_progress(
        "verifying",
        98,
        &format!("Verified {}", ver_text),
        &format!("[conda] verified {}\n", ver_text),
    );
    Ok(())
}

async fn run_tracked_streaming<F, T>(
    cmd: &mut tokio::process::Command,
    on_progress: &mut F,
    on_spawn: &mut T,
    is_cancelled: &mut impl FnMut() -> bool,
    default_stage: (&str, u8),
) -> Result<(), String>
where
    F: FnMut(&str, u8, &str, &str) + Send,
    T: FnMut(Arc<ProcessTreeHandle>) + Send,
{
    let (mut child, tree) = process_tree::spawn_and_track(cmd)?;
    let tree_arc = Arc::new(tree);
    on_spawn(tree_arc.clone());

    if is_cancelled() {
        process_tree::kill_tree_async(tree_arc).await;
        return Err("cancelled".to_string());
    }

    let (tx, mut rx) = mpsc::channel::<Vec<u8>>(64);
    let stdout_task = child.stdout.take().map(|mut reader| {
        let t = tx.clone();
        tokio::spawn(async move {
            let mut buf = [0u8; 4096];
            while let Ok(n) = reader.read(&mut buf).await {
                if n == 0 || t.send(buf[..n].to_vec()).await.is_err() {
                    break;
                }
            }
        })
    });
    let stderr_task = child.stderr.take().map(|mut reader| {
        let t = tx.clone();
        tokio::spawn(async move {
            let mut buf = [0u8; 4096];
            while let Ok(n) = reader.read(&mut buf).await {
                if n == 0 || t.send(buf[..n].to_vec()).await.is_err() {
                    break;
                }
            }
        })
    });
    drop(tx);

    let mut cur_stage = default_stage.0;
    let mut cur_pct = default_stage.1;
    let mut cur_msg = String::new();
    let mut wait_done = false;
    let mut chunks_done = false;
    let mut exit_code: Option<i32> = None;

    while !wait_done || !chunks_done {
        tokio::select! {
            maybe = rx.recv(), if !chunks_done => {
                match maybe {
                    Some(bytes) => {
                        let text = executor::decode_process_output(&bytes);
                        for line in text.lines() {
                            if let Some((st, pct, msg)) = parse_conda_progress(line) {
                                cur_stage = st;
                                if pct >= cur_pct {
                                    cur_pct = pct;
                                }
                                cur_msg = msg;
                            }
                        }
                        on_progress(cur_stage, cur_pct, &cur_msg, &text);
                    }
                    None => chunks_done = true,
                }
            }
            st = child.wait(), if !wait_done => {
                wait_done = true;
                exit_code = st.ok().and_then(|s| s.code());
            }
        }
    }

    if let Some(t) = stdout_task {
        let _ = t.await;
    }
    if let Some(t) = stderr_task {
        let _ = t.await;
    }
    if is_cancelled() {
        return Err("cancelled".to_string());
    }
    if exit_code == Some(0) {
        Ok(())
    } else {
        Err(format!(
            "command exited with code {:?}",
            exit_code
        ))
    }
}

impl CondaOpManager {
    pub fn new() -> Self {
        Self::default()
    }

    pub async fn cancel_op(&self, op_id: &str) -> bool {
        let tree = {
            let mut g = self.active.write().await;
            let Some(op) = g.get_mut(op_id) else {
                return false;
            };
            op.cancelled = true;
            op.tree.clone()
        };
        if let Some(t) = tree {
            process_tree::kill_tree_async(t).await;
        }
        true
    }

    pub async fn start_create_op(
        &self,
        rt: Arc<ComputeRuntime>,
        req: CondaCreateRequest,
        out_tx: mpsc::Sender<Envelope>,
    ) -> Result<Value, String> {
        let cfg = rt.cfg.read().await.clone();
        if !cfg.allow_remote_env_manage {
            return Err("remote environment management is disabled on this compute node".to_string());
        }
        let Some(conda_bin) = env_probe::find_conda_executable() else {
            return Err("conda/mamba executable not found on this compute node".to_string());
        };
        let op_id = req.operation_id.trim().to_string();
        if !executor::is_safe_id(&op_id) {
            return Err("invalid operation_id".to_string());
        }
        let mode = req.mode.trim().to_ascii_lowercase();
        if mode != "shared" && mode != "task" {
            return Err("mode must be 'shared' or 'task'".to_string());
        }
        let py_ver = validate_python_version(&req.python_version)?;
        let conda_pkgs = validate_package_specs(&req.conda_packages)?;
        let pip_pkgs = validate_package_specs(&req.pip_packages)?;

        let data_root = cfg.data_root_path();
        let (target_dir, prefix, env_name) = if mode == "shared" {
            let name = validate_conda_env_name(&req.name)?;
            let dir = cfg.managed_conda_envs_dir().join(&name);
            if dir.exists() {
                return Err(format!("shared conda environment '{}' already exists", name));
            }
            let rel = format!("envs/conda/{}", name);
            (rel, dir, name)
        } else {
            let task_dir = req.task_dir.trim();
            if task_dir.is_empty() {
                return Err("task_dir is required for mode='task'".to_string());
            }
            let task_root = executor::validate_and_resolve_task_dir(&data_root, task_dir, "")?;
            for sub in ["work", "outputs", "logs"] {
                fs::create_dir_all(task_root.join(sub))
                    .map_err(|e| format!("failed to create task subdir {}: {}", sub, e))?;
            }
            let prefix = task_root.join("conda-env");
            if prefix.exists() {
                return Err("task conda-env already exists".to_string());
            }
            let label = if req.name.trim().is_empty() {
                "task".to_string()
            } else {
                req.name.trim().to_string()
            };
            (task_dir.to_string(), prefix, label)
        };

        {
            let mut g = self.active.write().await;
            if g.contains_key(&op_id) {
                return Err("operation_id already active".to_string());
            }
            if g.len() >= MAX_CONCURRENT_CONDA_OPS {
                return Err("too many concurrent environment operations".to_string());
            }
            g.insert(
                op_id.clone(),
                ActiveCondaOp {
                    cancelled: false,
                    tree: None,
                },
            );
        }

        let mgr = self.clone();
        let op_id_bg = op_id.clone();
        let target_dir_bg = target_dir.clone();
        let env_name_bg = env_name.clone();
        let mode_bg = mode.clone();
        let py_ver_bg = py_ver.clone();
        let read_only = req.read_only;

        tokio::spawn(async move {
            let (prog_tx, mut prog_rx) = mpsc::channel::<(String, u8, String, String)>(128);
            let tx_forward = out_tx.clone();
            let oid_f = op_id_bg.clone();
            let fwd_task = tokio::spawn(async move {
                while let Some((stage, pct, msg, chunk)) = prog_rx.recv().await {
                    let _ = tx_forward
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": oid_f,
                                "stage": stage,
                                "progress_pct": pct,
                                "message": msg,
                                "log_chunk": chunk,
                                "done": false,
                            })),
                        })
                        .await;
                }
            });

            let _ = prog_tx
                .send((
                    "creating_dir".to_string(),
                    10,
                    format!("Preparing {}", target_dir_bg),
                    format!("[env] target: {}\n", prefix.display()),
                ))
                .await;

            let mgr_spawn = mgr.clone();
            let oid_spawn = op_id_bg.clone();
            let active_flag = Arc::new(std::sync::atomic::AtomicBool::new(false));
            let active_flag_chk = active_flag.clone();
            let active_map = mgr.active.clone();

            let (cancel_watch_tx, cancel_watch_rx) = tokio::sync::oneshot::channel::<()>();
            let cancel_poll = {
                let am = active_map.clone();
                let oid = oid_spawn.clone();
                let fl = active_flag.clone();
                tokio::spawn(async move {
                    let mut rx = cancel_watch_rx;
                    loop {
                        tokio::select! {
                            _ = &mut rx => break,
                            _ = tokio::time::sleep(std::time::Duration::from_millis(150)) => {
                                let c = am.read().await.get(&oid).map(|o| o.cancelled).unwrap_or(false);
                                if c {
                                    fl.store(true, std::sync::atomic::Ordering::SeqCst);
                                    break;
                                }
                            }
                        }
                    }
                })
            };

            let res = run_conda_create(
                &conda_bin,
                &prefix,
                &py_ver_bg,
                &conda_pkgs,
                &pip_pkgs,
                None,
                |stage, pct, msg, chunk| {
                    let _ = prog_tx.try_send((
                        stage.to_string(),
                        pct,
                        msg.to_string(),
                        chunk.to_string(),
                    ));
                },
                |handle| {
                    let m = mgr_spawn.clone();
                    let oid = oid_spawn.clone();
                    if let Ok(rt_handle) = tokio::runtime::Handle::try_current() {
                        rt_handle.spawn(async move {
                            let mut g = m.active.write().await;
                            if let Some(op) = g.get_mut(&oid) {
                                let already = op.cancelled;
                                op.tree = Some(handle.clone());
                                if already {
                                    drop(g);
                                    process_tree::kill_tree_async(handle).await;
                                }
                            }
                        });
                    }
                },
                || active_flag_chk.load(std::sync::atomic::Ordering::SeqCst),
            )
            .await;

            let _ = cancel_watch_tx.send(());
            let _ = cancel_poll.await;
            drop(prog_tx);
            let _ = fwd_task.await;

            let was_cancelled = mgr
                .active
                .write()
                .await
                .remove(&op_id_bg)
                .map(|o| o.cancelled)
                .unwrap_or(false);

            match res {
                Ok(()) => {
                    let mut created_preset_json = Value::Null;
                    if mode_bg == "shared" {
                        let meta = ManagedEnvMeta {
                            name: env_name_bg.clone(),
                            python_version: py_ver_bg.clone(),
                            conda_packages: conda_pkgs,
                            pip_packages: pip_pkgs,
                            created_at: Utc::now().to_rfc3339(),
                        };
                        if let Ok(raw) = serde_json::to_vec_pretty(&meta) {
                            let _ = fs::write(prefix.join(".infoflow-env.json"), raw);
                        }
                        let env_id = format!("conda:shared:{}", env_name_bg);
                        if read_only {
                            let mut g = rt.cfg.write().await;
                            g.env_read_only_overrides.insert(env_id.clone(), true);
                            let _ = g.save_atomic(&rt.config_path);
                        }
                        let envs = rt.rescan_envs().await;
                        rt.push_config_report().await;
                        if let Some(found) = envs.into_iter().find(|e| e.id == env_id) {
                            created_preset_json = serde_json::to_value(found).unwrap_or(Value::Null);
                        }
                    }
                    info!(op_id = %op_id_bg, mode = %mode_bg, target = %target_dir_bg, "conda env created");
                    let _ = out_tx
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": op_id_bg,
                                "stage": "succeeded",
                                "progress_pct": 100,
                                "message": format!("Environment ready: {}", env_name_bg),
                                "target_dir": target_dir_bg,
                                "env_preset": if created_preset_json.is_null() { Value::Null } else { created_preset_json },
                                "done": true,
                            })),
                        })
                        .await;
                }
                Err(err) => {
                    let stage = if was_cancelled || err == "cancelled" {
                        "cancelled"
                    } else {
                        "failed"
                    };
                    warn!(op_id = %op_id_bg, stage, error = %err, "conda env operation did not succeed");
                    let _ = out_tx
                        .send(Envelope {
                            msg_type: "compute.env_op_progress".to_string(),
                            id: None,
                            payload: Some(json!({
                                "operation_id": op_id_bg,
                                "stage": stage,
                                "progress_pct": 100,
                                "message": "",
                                "error": err,
                                "done": true,
                            })),
                        })
                        .await;
                }
            }
        });

        Ok(json!({
            "operation_id": op_id,
            "mode": mode,
            "name": env_name,
            "python_version": py_ver,
            "target_dir": target_dir,
            "stage": "creating_dir",
            "progress_pct": 5,
        }))
    }

    pub async fn delete_shared_env(
        &self,
        rt: Arc<ComputeRuntime>,
        env_id: &str,
    ) -> Result<(), String> {
        let env_name = is_safe_shared_env_id(env_id)
            .ok_or_else(|| "only managed shared conda environments (conda:shared:<name>) can be deleted".to_string())?;
        let (allow, shared_root) = {
            let g = rt.cfg.read().await;
            (g.allow_remote_env_manage, g.managed_conda_envs_dir())
        };
        if !allow {
            return Err("remote environment management is disabled on this compute node".to_string());
        }
        let target = shared_root.join(&env_name);
        if !target.exists() {
            return Err("shared conda environment not found".to_string());
        }
        let root_canon = fs::canonicalize(&shared_root)
            .map_err(|e| format!("shared envs dir inaccessible: {}", e))?;
        let target_canon = fs::canonicalize(&target)
            .map_err(|e| format!("target env dir inaccessible: {}", e))?;
        if !target_canon.starts_with(&root_canon) || target_canon == root_canon {
            return Err("refusing to delete directory outside managed conda envs root".to_string());
        }
        let meta = fs::symlink_metadata(&target)
            .map_err(|e| format!("stat failed: {}", e))?;
        if meta.file_type().is_symlink() {
            return Err("refusing to follow symlink for managed conda env deletion".to_string());
        }

        tokio::task::spawn_blocking(move || fs::remove_dir_all(&target_canon))
            .await
            .map_err(|e| e.to_string())?
            .map_err(|e| format!("failed to remove environment: {}", e))?;

        {
            let mut g = rt.cfg.write().await;
            g.env_read_only_overrides.remove(env_id);
            g.env_read_only_overrides
                .remove(&env_id.to_ascii_lowercase());
            let _ = g.save_atomic(&rt.config_path);
        }
        rt.rescan_envs().await;
        rt.push_config_report().await;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validates_names_python_versions_and_packages() {
        assert_eq!(validate_conda_env_name("rl-py311").unwrap(), "rl-py311");
        assert!(validate_conda_env_name("").is_err());
        assert!(validate_conda_env_name("../evil").is_err());
        assert!(validate_conda_env_name("base").is_err());
        assert!(validate_conda_env_name("-bad").is_err());

        assert_eq!(validate_python_version("").unwrap(), "3.11");
        assert_eq!(validate_python_version("3.12").unwrap(), "3.12");
        assert_eq!(validate_python_version("3.10.14").unwrap(), "3.10.14");
        assert!(validate_python_version("2.7").is_err());
        assert!(validate_python_version("3.11;rm").is_err());

        assert_eq!(
            validate_package_specs(&["numpy>=1.26".into(), "torch==2.3.0".into()]).unwrap(),
            vec!["numpy>=1.26", "torch==2.3.0"]
        );
        assert!(validate_package_specs(&["--index-url=http://evil".into()]).is_err());
        assert!(validate_package_specs(&["numpy;id".into()]).is_err());
    }

    #[test]
    fn parses_conda_and_pip_progress_lines() {
        assert_eq!(
            parse_conda_progress("Solving environment: ...working... done").map(|t| (t.0, t.1)),
            Some(("solving", 30))
        );
        assert_eq!(
            parse_conda_progress("Downloading and Extracting Packages").map(|t| (t.0, t.1)),
            Some(("downloading", 50))
        );
        assert_eq!(
            parse_conda_progress("Executing transaction: done").map(|t| (t.0, t.1)),
            Some(("linking", 76))
        );
        assert_eq!(
            parse_conda_progress("Successfully installed numpy-2.0.0").map(|t| (t.0, t.1)),
            Some(("pip_install", 94))
        );
        assert_eq!(parse_conda_progress("plain text line"), None);
    }

    #[test]
    fn accepts_only_managed_shared_env_ids() {
        assert_eq!(
            is_safe_shared_env_id("conda:shared:my-env").as_deref(),
            Some("my-env")
        );
        assert_eq!(is_safe_shared_env_id("conda:base"), None);
        assert_eq!(is_safe_shared_env_id("conda:shared:../escape"), None);
        assert_eq!(is_safe_shared_env_id("venv"), None);
    }
}
