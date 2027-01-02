use crate::config::AGENT_VERSION;
use crate::enroll::{run_enroll, EnrollOptions};
use crate::env_probe;
use crate::executor;
use crate::telemetry;
use crate::updater;
use crate::ws_client::ComputeRuntime;
use agent_common::ota::constant_time_eq;
use agent_common::protocol::SharedDataDir;
use serde::Deserialize;
use serde_json::json;
use std::collections::HashMap;
use std::net::{Ipv4Addr, SocketAddr};
use std::sync::Arc;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tracing::{info, warn};

const INDEX_HTML: &str = include_str!("../assets/index.html");
const STYLE_CSS: &str = include_str!("../assets/style.css");
const APP_JS: &str = include_str!("../assets/app.js");

const TOKEN_HEADER: &str = "x-infoflow-local-token";
const TOKEN_COOKIE: &str = "infoflow_local_token";
const MAX_HTTP_HEADER_BYTES: usize = 32 * 1024;
const MAX_HTTP_BODY_BYTES: usize = 256 * 1024;
const MAX_UPLOAD_BODY_BYTES: usize = 128 * 1024 * 1024;
const PORT_SCAN_LIMIT: u16 = 32;

const CSP_HEADER: &str = "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; frame-ancestors 'none'";

pub struct LocalHttpRequest {
    pub method: String,
    pub path: String,
    pub query: HashMap<String, String>,
    pub headers: HashMap<String, String>,
    pub body: Vec<u8>,
}

pub struct LocalHttpResponse {
    pub status: u16,
    pub content_type: &'static str,
    pub set_cookie: Option<String>,
    pub body: Vec<u8>,
}

impl LocalHttpResponse {
    pub fn json(status: u16, val: serde_json::Value) -> Self {
        Self {
            status,
            content_type: "application/json; charset=utf-8",
            set_cookie: None,
            body: serde_json::to_vec(&val).unwrap_or_else(|_| b"{}".to_vec()),
        }
    }

    pub fn text(status: u16, content_type: &'static str, text: impl Into<String>) -> Self {
        Self {
            status,
            content_type,
            set_cookie: None,
            body: text.into().into_bytes(),
        }
    }
}

pub fn is_loopback_host(host: &str) -> bool {
    let h = host.trim().to_ascii_lowercase();
    if h.is_empty() {
        return false;
    }
    let bare = if let Some(rest) = h.strip_prefix('[') {
        rest.split(']').next().unwrap_or("")
    } else if h.matches(':').count() == 1 {
        h.split(':').next().unwrap_or("")
    } else {
        h.as_str()
    };
    bare == "127.0.0.1" || bare == "localhost" || bare == "::1"
}

pub fn is_allowed_origin(origin: &str) -> bool {
    let trimmed = origin.trim();
    if trimmed.is_empty() || trimmed.eq_ignore_ascii_case("null") {
        return trimmed.is_empty();
    }
    let Ok(url) = reqwest::Url::parse(trimmed) else {
        return false;
    };
    if !matches!(url.scheme(), "http" | "https") {
        return false;
    }
    match url.host_str() {
        Some(host) => is_loopback_host(host),
        None => false,
    }
}

fn extract_cookie(headers: &HashMap<String, String>, name: &str) -> Option<String> {
    let raw = headers.get("cookie")?;
    for part in raw.split(';') {
        if let Some((k, v)) = part.trim().split_once('=') {
            if k.trim() == name {
                return Some(v.trim().to_string());
            }
        }
    }
    None
}

fn token_matches(provided: &str, expected: &str) -> bool {
    !expected.is_empty()
        && !provided.is_empty()
        && constant_time_eq(provided.as_bytes(), expected.as_bytes())
}

pub async fn route_request(rt: Arc<ComputeRuntime>, req: LocalHttpRequest) -> LocalHttpResponse {
    // 1. Strict loopback Host & Origin validation (CSRF / DNS rebinding defense).
    if let Some(host) = req.headers.get("host") {
        if !is_loopback_host(host) {
            return LocalHttpResponse::json(403, json!({ "error": "non-loopback Host rejected" }));
        }
    }
    if let Some(origin) = req.headers.get("origin") {
        if !is_allowed_origin(origin) {
            return LocalHttpResponse::json(403, json!({ "error": "cross-origin request rejected" }));
        }
    }

    let expected_token = rt.cfg.read().await.gui_token.clone();

    // Public static CSS/JS assets (still guarded by Host/Origin above, no secret data).
    match (req.method.as_str(), req.path.as_str()) {
        ("GET", "/style.css") => {
            return LocalHttpResponse::text(200, "text/css; charset=utf-8", STYLE_CSS);
        }
        ("GET", "/app.js") => {
            return LocalHttpResponse::text(200, "application/javascript; charset=utf-8", APP_JS);
        }
        _ => {}
    }

    let hdr_tok = req.headers.get(TOKEN_HEADER).map(String::as_str).unwrap_or("");
    let cookie_tok = extract_cookie(&req.headers, TOKEN_COOKIE).unwrap_or_default();
    let query_tok = req.query.get("token").map(String::as_str).unwrap_or("");

    let authed_hdr = token_matches(hdr_tok, &expected_token);
    let authed_cookie = token_matches(&cookie_tok, &expected_token);
    let authed_query = token_matches(query_tok, &expected_token);

    if req.method == "GET" && req.path == "/" {
        if !authed_hdr && !authed_cookie && !authed_query {
            return LocalHttpResponse::json(
                401,
                json!({ "error": "missing or invalid local GUI token" }),
            );
        }
        let mut resp = LocalHttpResponse::text(200, "text/html; charset=utf-8", INDEX_HTML);
        if authed_query {
            resp.set_cookie = Some(format!(
                "{}={}; Path=/; HttpOnly; SameSite=Strict",
                TOKEN_COOKIE, expected_token
            ));
        }
        return resp;
    }

    // All API endpoints strictly require header or cookie token (never query string on API writes).
    if !authed_hdr && !authed_cookie {
        return LocalHttpResponse::json(
            401,
            json!({ "error": "missing or invalid local GUI token" }),
        );
    }

    match (req.method.as_str(), req.path.as_str()) {
        ("GET", "/api/status") => {
            let cfg = rt.cfg.read().await.clone();
            let connected = *rt.connected.read().await;
            let data_root = cfg.data_root_path();
            let snap = tokio::task::spawn_blocking(move || {
                telemetry::ComputeTelemetryCollector::new(data_root).collect()
            })
            .await
            .ok();
            let active_jobs: Vec<_> = rt
                .executor
                .active_jobs_snapshot()
                .await
                .into_iter()
                .map(|j| json!({ "job_id": j.job_id, "name": j.name, "status": j.status }))
                .collect();
            let host = telemetry::collect_host_info(&cfg.data_root_path());
            let (disk_free, disk_total) = telemetry::disk_space(&cfg.data_root_path());
            let update_status = rt.update_state.read().await.clone();
            let envs_count = rt.envs.read().await.len();
            LocalHttpResponse::json(
                200,
                json!({
                    "version": AGENT_VERSION,
                    "enrolled": cfg.is_enrolled(),
                    "connected": connected,
                    "master_url": cfg.master_url,
                    "node_id": cfg.node_id,
                    "data_root": cfg.data_root,
                    "paused": cfg.paused,
                    "hostname": host.hostname,
                    "os_name": host.os_name,
                    "os_version": host.os_version,
                    "arch": host.arch,
                    "cpu_model": host.cpu_model,
                    "cpu_cores": host.cpu_cores,
                    "cpu_percent": snap.as_ref().map(|s| s.cpu_percent).unwrap_or(0.0),
                    "mem_used_bytes": snap.as_ref().map(|s| s.mem_used_bytes).unwrap_or(0),
                    "mem_total_bytes": snap.as_ref().map(|s| s.mem_total_bytes).unwrap_or(0),
                    "disk_free_bytes": disk_free,
                    "disk_total_bytes": disk_total,
                    "uptime_sec": telemetry::uptime_sec(),
                    "auto_update": cfg.auto_update,
                    "global_max_concurrency": cfg.global_max_concurrency,
                    "default_timeout_sec": cfg.default_timeout_sec,
                    "envs_count": envs_count,
                    "update_status": update_status,
                    "gpus": snap.as_ref().map(|s| &s.gpus).cloned().unwrap_or_default(),
                    "active_jobs": active_jobs,
                    "installed_in_standard_dir": crate::install::is_running_from_standard_dir(),
                    "executable_path": std::env::current_exe().map(|p| p.to_string_lossy().into_owned()).unwrap_or_default(),
                }),
            )
        }
        ("POST", "/api/pause") => {
            #[derive(Deserialize)]
            struct Body {
                paused: bool,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            match rt.set_paused(b.paused).await {
                Ok(()) => LocalHttpResponse::json(200, json!({ "paused": b.paused })),
                Err(e) => LocalHttpResponse::json(500, json!({ "error": e })),
            }
        }
        ("POST", "/api/kill") => {
            rt.executor.kill_all_active().await;
            LocalHttpResponse::json(200, json!({ "ok": true }))
        }
        ("POST", "/api/jobs/cancel") => {
            #[derive(Deserialize)]
            struct Body {
                job_id: String,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            let job_id = b.job_id.trim();
            if job_id.is_empty() || !executor::is_safe_id(job_id) {
                return LocalHttpResponse::json(400, json!({ "error": "invalid job_id" }));
            }
            let cancelled = rt.executor.cancel_job(job_id).await;
            if cancelled {
                LocalHttpResponse::json(200, json!({ "ok": true, "cancelled": true }))
            } else {
                LocalHttpResponse::json(404, json!({ "error": "job not active" }))
            }
        }
        ("GET", "/api/update/status") => {
            let cfg = rt.cfg.read().await.clone();
            let state = rt.update_state.read().await.clone();
            LocalHttpResponse::json(
                200,
                json!({
                    "current_version": AGENT_VERSION,
                    "os": telemetry::normalized_os(),
                    "arch": telemetry::normalized_arch(),
                    "auto_update": cfg.auto_update,
                    "master_url": cfg.master_url,
                    "state": state,
                }),
            )
        }
        ("POST", "/api/update/check") => {
            let cfg = rt.cfg.read().await.clone();
            match updater::check_latest_release(&cfg, Some(&rt.update_state)).await {
                Ok(available) => {
                    let state = rt.update_state.read().await.clone();
                    LocalHttpResponse::json(
                        200,
                        json!({
                            "ok": true,
                            "available_release": available,
                            "state": state,
                        }),
                    )
                }
                Err(e) => {
                    let state = rt.update_state.read().await.clone();
                    LocalHttpResponse::json(502, json!({ "error": e, "state": state }))
                }
            }
        }
        ("POST", "/api/update/apply") => {
            let cfg = rt.cfg.read().await.clone();
            if !cfg.is_enrolled() {
                return LocalHttpResponse::json(
                    400,
                    json!({ "error": "node is not enrolled to a Master server" }),
                );
            }
            let (cached_release, resp_state) = {
                let mut g = rt.update_state.write().await;
                if matches!(
                    g.stage.as_str(),
                    "checking"
                        | "downloading"
                        | "verifying"
                        | "smoke_test"
                        | "replacing"
                        | "restarting"
                ) {
                    return LocalHttpResponse::json(
                        409,
                        json!({ "error": "an update is already in progress", "state": g.clone() }),
                    );
                }
                let rel = g.available_release.clone();
                g.stage = if rel.is_some() {
                    "downloading".to_string()
                } else {
                    "checking".to_string()
                };
                g.progress_pct = 0;
                g.source = Some("manual_master".to_string());
                g.message = Some(if rel.is_some() {
                    "starting download from Master".to_string()
                } else {
                    "checking Master for updates".to_string()
                });
                (rel, g.clone())
            };
            let rt_c = rt.clone();
            tokio::spawn(async move {
                let rel_opt = match cached_release {
                    Some(r) => Some(r),
                    None => updater::check_latest_release(&cfg, Some(&rt_c.update_state))
                        .await
                        .ok()
                        .flatten(),
                };
                let Some(info) = rel_opt else {
                    return;
                };
                let cmd = agent_common::protocol::UpdateCommandPayload {
                    release_id: info.release_id,
                    version: info.version,
                    download_url: info.download_url,
                    sha256: info.sha256,
                    signature: info.signature,
                    size_bytes: info.size_bytes,
                };
                let out_tx = rt_c.out_tx.read().await.clone();
                if let Err(e) = updater::perform_update_with_options(
                    &cfg,
                    &rt_c.config_path,
                    cmd,
                    out_tx.as_ref(),
                    Some(&rt_c.update_state),
                    true,
                    "manual_master",
                )
                .await
                {
                    warn!(error = %e, "manual update from Master failed");
                }
            });
            LocalHttpResponse::json(202, json!({ "ok": true, "state": resp_state }))
        }
        // Accepts raw application/octet-stream binary bytes of infoflow-compute-agent (up to 128 MiB).
        ("POST", "/api/update/upload") => {
            if req.body.is_empty() {
                return LocalHttpResponse::json(400, json!({ "error": "uploaded binary is empty" }));
            }
            if req.body.len() > MAX_UPLOAD_BODY_BYTES {
                return LocalHttpResponse::json(
                    413,
                    json!({ "error": "uploaded binary exceeds 128 MiB limit" }),
                );
            }
            let out_tx = rt.out_tx.read().await.clone();
            match updater::apply_local_binary_bytes(
                &rt.config_path,
                &req.body,
                out_tx.as_ref(),
                Some(&rt.update_state),
            )
            .await
            {
                Ok(target_version) => {
                    let state = rt.update_state.read().await.clone();
                    LocalHttpResponse::json(
                        202,
                        json!({
                            "ok": true,
                            "target_version": target_version,
                            "state": state,
                        }),
                    )
                }
                Err(e) => {
                    let state = rt.update_state.read().await.clone();
                    let status = if e.contains("already in progress") {
                        409
                    } else {
                        400
                    };
                    LocalHttpResponse::json(status, json!({ "error": e, "state": state }))
                }
            }
        }
        ("GET", "/api/envs") => {
            let envs = rt.envs.read().await.clone();
            let env_name_overrides = rt.cfg.read().await.env_name_overrides.clone();
            LocalHttpResponse::json(
                200,
                json!({ "envs": envs, "env_name_overrides": env_name_overrides }),
            )
        }
        ("POST", "/api/envs/rescan") => {
            let envs = rt.rescan_envs().await;
            let env_name_overrides = rt.cfg.read().await.env_name_overrides.clone();
            LocalHttpResponse::json(
                200,
                json!({ "envs": envs, "env_name_overrides": env_name_overrides }),
            )
        }
        ("POST", "/api/envs/name") => {
            #[derive(Deserialize)]
            struct Body {
                env_id: String,
                name: String,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            let env_id = b.env_id.trim();
            if env_id.is_empty() || env_id.len() > 160 || env_id.chars().any(char::is_control) {
                return LocalHttpResponse::json(400, json!({ "error": "invalid env_id" }));
            }
            let clean_name = match env_probe::sanitize_env_name(&b.name) {
                Ok(n) => n,
                Err(e) => return LocalHttpResponse::json(400, json!({ "error": e })),
            };
            let matched_id = {
                let envs = rt.envs.read().await;
                envs.iter()
                    .find(|e| e.id.eq_ignore_ascii_case(env_id))
                    .map(|e| e.id.clone())
            };
            if !clean_name.is_empty() && matched_id.is_none() {
                return LocalHttpResponse::json(404, json!({ "error": "environment not found" }));
            }
            let save_res = {
                let mut g = rt.cfg.write().await;
                g.env_name_overrides
                    .retain(|k, _| !k.eq_ignore_ascii_case(env_id));
                if !clean_name.is_empty() {
                    if g.env_name_overrides.len() >= 256 {
                        return LocalHttpResponse::json(
                            400,
                            json!({ "error": "environment name override map exceeded limit (256)" }),
                        );
                    }
                    let key = matched_id.unwrap_or_else(|| env_id.to_string());
                    g.env_name_overrides.insert(key, clean_name);
                }
                g.save_atomic(&rt.config_path)
            };
            match save_res {
                Ok(()) => {
                    let envs = rt.rescan_envs().await;
                    let env_name_overrides = rt.cfg.read().await.env_name_overrides.clone();
                    LocalHttpResponse::json(
                        200,
                        json!({ "envs": envs, "env_name_overrides": env_name_overrides }),
                    )
                }
                Err(e) => LocalHttpResponse::json(500, json!({ "error": e })),
            }
        }
        ("POST", "/api/envs/venv") => {
            #[derive(Deserialize)]
            struct Body {
                workspace_id: String,
                #[serde(default)]
                reset: bool,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            if !executor::is_safe_id(&b.workspace_id) {
                return LocalHttpResponse::json(400, json!({ "error": "invalid workspace_id" }));
            }
            let ws_root = rt.cfg.read().await.workspace_root(&b.workspace_id);
            let res = tokio::task::spawn_blocking(move || {
                if b.reset {
                    let vd = env_probe::workspace_default_venv_dir(&ws_root);
                    if vd.exists() {
                        let _ = std::fs::remove_dir_all(&vd);
                    }
                }
                env_probe::ensure_workspace_venv(&ws_root)
            })
            .await
            .map_err(|e| e.to_string())
            .and_then(|r| r);
            match res {
                Ok(path) => {
                    LocalHttpResponse::json(200, json!({ "path": path.to_string_lossy() }))
                }
                Err(e) => LocalHttpResponse::json(500, json!({ "error": e })),
            }
        }
        ("POST", "/api/envs/read-only") => {
            #[derive(Deserialize)]
            struct Body {
                #[serde(default)]
                overrides: HashMap<String, bool>,
                #[serde(default)]
                set_all_readonly: Option<bool>,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            let current_envs = rt.envs.read().await.clone();
            let save_res = {
                let mut g = rt.cfg.write().await;
                if let Some(all_ro) = b.set_all_readonly {
                    for env in &current_envs {
                        let k = env.kind.to_ascii_lowercase();
                        if matches!(k.as_str(), "conda" | "mamba" | "micromamba" | "python" | "venv") {
                            g.env_read_only_overrides.insert(env.id.clone(), all_ro);
                        }
                    }
                }
                for (k, v) in b.overrides {
                    let trimmed = k.trim();
                    if !trimmed.is_empty() && trimmed.len() <= 160 {
                        g.env_read_only_overrides.insert(trimmed.to_string(), v);
                    }
                }
                g.save_atomic(&rt.config_path)
            };
            match save_res {
                Ok(()) => {
                    let envs = rt.rescan_envs().await;
                    rt.push_config_report().await;
                    let overrides = rt.cfg.read().await.env_read_only_overrides.clone();
                    LocalHttpResponse::json(
                        200,
                        json!({ "envs": envs, "env_read_only_overrides": overrides }),
                    )
                }
                Err(e) => LocalHttpResponse::json(500, json!({ "error": e })),
            }
        }
        ("GET", "/api/config") => {
            let cfg = rt.cfg.read().await.clone();
            LocalHttpResponse::json(
                200,
                json!({
                    "master_url": cfg.master_url,
                    "data_root": cfg.data_root,
                    "global_max_concurrency": cfg.global_max_concurrency,
                    "default_timeout_sec": cfg.default_timeout_sec,
                    "gc_retention_days": cfg.gc_retention_days,
                    "gc_disk_high_watermark_pct": cfg.gc_disk_high_watermark_pct,
                    "max_bundle_mb": cfg.max_bundle_mb,
                    "auto_update": cfg.auto_update,
                    "allow_slicer": cfg.allow_slicer,
                    "allow_printer_control": cfg.allow_printer_control,
                    "orca_slicer_bin": cfg.orca_slicer_bin,
                    "allow_remote_env_manage": cfg.allow_remote_env_manage,
                    "env_read_only_overrides": cfg.env_read_only_overrides,
                    "env_name_overrides": cfg.env_name_overrides,
                    "paused": cfg.paused,
                    "shared_data_dirs": cfg.shared_data_dirs,
                }),
            )
        }
        ("POST", "/api/config") => {
            #[derive(Deserialize)]
            struct Body {
                data_root: Option<String>,
                global_max_concurrency: Option<i32>,
                default_timeout_sec: Option<i32>,
                gc_retention_days: Option<i32>,
                gc_disk_high_watermark_pct: Option<i32>,
                max_bundle_mb: Option<i64>,
                auto_update: Option<bool>,
                allow_slicer: Option<bool>,
                allow_printer_control: Option<bool>,
                orca_slicer_bin: Option<String>,
                allow_remote_env_manage: Option<bool>,
                shared_data_dirs: Option<HashMap<String, Vec<SharedDataDir>>>,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            let mut orca_changed = false;
            let mut printer_ctl_disabled = false;
            let save_res = {
                let mut g = rt.cfg.write().await;
                if let Some(dr) = b.data_root {
                    if !dr.trim().is_empty() {
                        g.data_root = dr.trim().to_string();
                    }
                }
                if let Some(c) = b.global_max_concurrency {
                    g.global_max_concurrency = c;
                }
                if let Some(t) = b.default_timeout_sec {
                    g.default_timeout_sec = t;
                }
                if let Some(d) = b.gc_retention_days {
                    g.gc_retention_days = d;
                }
                if let Some(w) = b.gc_disk_high_watermark_pct {
                    g.gc_disk_high_watermark_pct = w;
                }
                if let Some(mb) = b.max_bundle_mb {
                    g.max_bundle_mb = mb;
                }
                if let Some(au) = b.auto_update {
                    g.auto_update = au;
                }
                if let Some(al) = b.allow_slicer {
                    g.allow_slicer = al;
                }
                if let Some(ap) = b.allow_printer_control {
                    if g.allow_printer_control && !ap {
                        printer_ctl_disabled = true;
                    }
                    g.allow_printer_control = ap;
                    *rt.local_allow_printer_control.write().await = ap;
                }
                if let Some(ob) = b.orca_slicer_bin {
                    let next = ob.trim().to_string();
                    if next != g.orca_slicer_bin {
                        g.orca_slicer_bin = next;
                        orca_changed = true;
                    }
                }
                if let Some(arm) = b.allow_remote_env_manage {
                    g.allow_remote_env_manage = arm;
                }
                if let Some(sd) = b.shared_data_dirs {
                    g.shared_data_dirs = sd;
                }
                g.normalize();
                g.save_atomic(&rt.config_path)
            };
            match save_res {
                Ok(()) => {
                    rt.push_config_report().await;
                    if orca_changed {
                        rt.push_capabilities().await;
                    }
                    if printer_ctl_disabled {
                        rt.notify_config_changed();
                    }
                    LocalHttpResponse::json(200, json!({ "ok": true }))
                }
                Err(e) => LocalHttpResponse::json(500, json!({ "error": e })),
            }
        }
        ("POST", "/api/gc") => {
            let report = rt.trigger_gc().await;
            LocalHttpResponse::json(200, serde_json::to_value(report).unwrap_or(json!({})))
        }
        ("GET", "/api/slicer/status") => {
            let (allow_slicer, orca_bin, data_root) = {
                let g = rt.cfg.read().await;
                (g.allow_slicer, g.orca_slicer_bin.clone(), g.data_root_path())
            };
            let install_state = rt.slicer_install.read().await.clone();
            let info = tokio::task::spawn_blocking(move || {
                crate::slicer::detect_orcaslicer(&data_root, &orca_bin)
            })
            .await
            .unwrap_or_default();
            LocalHttpResponse::json(
                200,
                json!({
                    "allow_slicer": allow_slicer,
                    "orca_slicer_bin": rt.cfg.read().await.orca_slicer_bin,
                    "slicer": info,
                    "install_state": install_state,
                }),
            )
        }
        ("POST", "/api/slicer/install") => {
            #[derive(Deserialize)]
            struct Body {
                #[serde(default)]
                force: bool,
            }
            let force = serde_json::from_slice::<Body>(&req.body)
                .map(|b| b.force)
                .unwrap_or(false);
            match crate::slicer::trigger_managed_install(rt, force).await {
                Ok(state) => LocalHttpResponse::json(202, json!({ "ok": true, "state": state })),
                Err(e) => LocalHttpResponse::json(400, json!({ "error": e })),
            }
        }
        ("POST", "/api/enroll") => {
            #[derive(Deserialize)]
            struct Body {
                master_url: String,
                auth_code: String,
                name: Option<String>,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            match run_enroll(EnrollOptions {
                master_url: b.master_url,
                auth_code: b.auth_code,
                name: b.name,
                config_path: rt.config_path.clone(),
                data_root: None,
                allow_printer_control: false,
            })
            .await
            {
                Ok(new_cfg) => {
                    *rt.local_allow_printer_control.write().await = new_cfg.allow_printer_control;
                    *rt.cfg.write().await = new_cfg.clone();
                    rt.notify_config_changed();
                    LocalHttpResponse::json(
                        200,
                        json!({ "node_id": new_cfg.node_id, "master_url": new_cfg.master_url }),
                    )
                }
                Err(e) => LocalHttpResponse::json(400, json!({ "error": e })),
            }
        }
        ("POST", "/api/setup/install") => {
            #[derive(Deserialize)]
            struct Body {
                master_url: String,
                auth_code: String,
                name: Option<String>,
                data_root: Option<String>,
                #[serde(default)]
                install_to_standard_dir: bool,
                #[serde(default)]
                register_autostart: bool,
            }
            let Ok(b) = serde_json::from_slice::<Body>(&req.body) else {
                return LocalHttpResponse::json(400, json!({ "error": "invalid JSON" }));
            };
            let master_url = b.master_url.trim().to_string();
            let auth_code = b.auth_code.trim().to_string();
            if master_url.is_empty() {
                return LocalHttpResponse::json(400, json!({ "error": "master_url is required" }));
            }
            if auth_code.is_empty() {
                return LocalHttpResponse::json(400, json!({ "error": "auth_code is required" }));
            }
            let data_root = b
                .data_root
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .map(std::path::PathBuf::from);
            let new_cfg = match run_enroll(EnrollOptions {
                master_url,
                auth_code,
                name: b.name.map(|s| s.trim().to_string()).filter(|s| !s.is_empty()),
                config_path: rt.config_path.clone(),
                data_root,
                allow_printer_control: false,
            })
            .await
            {
                Ok(c) => c,
                Err(e) => return LocalHttpResponse::json(400, json!({ "error": e })),
            };

            let mut installed_path_buf = std::env::current_exe()
                .unwrap_or_else(|_| std::path::PathBuf::new());
            if b.install_to_standard_dir {
                match crate::install::install_self_to_standard_dir() {
                    Ok(p) => {
                        installed_path_buf = p;
                        crate::install::register_desktop_integration(
                            &installed_path_buf,
                            &rt.config_path,
                        );
                    }
                    Err(e) => {
                        return LocalHttpResponse::json(
                            500,
                            json!({ "error": format!("failed to install binary: {}", e) }),
                        );
                    }
                }
            }

            let mut autostart_registered = false;
            if b.register_autostart {
                if let Err(e) =
                    crate::install::register_login_autostart(&installed_path_buf, &rt.config_path)
                {
                    return LocalHttpResponse::json(
                        500,
                        json!({ "error": format!("failed to register autostart: {}", e) }),
                    );
                }
                autostart_registered = true;
            }

            *rt.local_allow_printer_control.write().await = new_cfg.allow_printer_control;
            *rt.cfg.write().await = new_cfg.clone();
            rt.notify_config_changed();

            let handed_off = b.install_to_standard_dir
                && !installed_path_buf.as_os_str().is_empty()
                && !crate::install::is_running_from_standard_dir();
            if handed_off {
                let exe_owned = installed_path_buf.clone();
                let cfg_owned = rt.config_path.clone();
                let my_pid = std::process::id();
                tokio::spawn(async move {
                    tokio::time::sleep(std::time::Duration::from_millis(350)).await;
                    match crate::install::spawn_handoff_daemon(&exe_owned, &cfg_owned, my_pid) {
                        Ok(()) => std::process::exit(0),
                        Err(e) => warn!(error = %e, "failed to hand off to solidified daemon"),
                    }
                });
            }

            LocalHttpResponse::json(
                200,
                json!({
                    "ok": true,
                    "node_id": new_cfg.node_id,
                    "master_url": new_cfg.master_url,
                    "installed_path": installed_path_buf.to_string_lossy(),
                    "autostart_registered": autostart_registered,
                    "handed_off": handed_off,
                }),
            )
        }
        ("GET", "/api/logs") => {
            let lines = rt.executor.recent_agent_logs().await;
            LocalHttpResponse::json(200, json!({ "lines": lines }))
        }
        _ => LocalHttpResponse::json(404, json!({ "error": "not found" })),
    }
}

/// Binds strictly to `127.0.0.1`, starting at `preferred_port` and auto-incrementing on conflict.
pub async fn bind_loopback_listener(preferred_port: u16) -> Result<(TcpListener, u16), String> {
    let base = if preferred_port == 0 { 19820 } else { preferred_port };
    for offset in 0..PORT_SCAN_LIMIT {
        let port = base.saturating_add(offset);
        let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
        if let Ok(listener) = TcpListener::bind(addr).await {
            return Ok((listener, port));
        }
    }
    Err(format!(
        "failed to bind local GUI on 127.0.0.1:{}..{}",
        base,
        base.saturating_add(PORT_SCAN_LIMIT)
    ))
}

pub async fn serve_local_gui(rt: Arc<ComputeRuntime>, preferred_port: u16) -> Result<u16, String> {
    let (listener, port) = bind_loopback_listener(preferred_port).await?;
    info!(
        url = %format!("http://127.0.0.1:{}", port),
        config = %rt.config_path.display(),
        port,
        "local compute Web GUI listening strictly on 127.0.0.1 (token stored in config file)"
    );

    tokio::spawn(async move {
        loop {
            let Ok((stream, _peer)) = listener.accept().await else {
                break;
            };
            let rt_c = rt.clone();
            tokio::spawn(async move {
                if let Err(e) = handle_connection(rt_c, stream).await {
                    warn!(error = %e, "local GUI connection error");
                }
            });
        }
    });

    Ok(port)
}

const HEADER_READ_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(10);

async fn handle_connection(rt: Arc<ComputeRuntime>, mut stream: TcpStream) -> Result<(), String> {
    let mut buf = Vec::with_capacity(4096);
    let mut tmp = [0u8; 4096];
    let header_deadline = tokio::time::Instant::now() + HEADER_READ_TIMEOUT;
    let header_end = loop {
        let n = tokio::time::timeout_at(header_deadline, stream.read(&mut tmp))
            .await
            .map_err(|_| "header read timeout".to_string())?
            .map_err(|e| format!("read error: {}", e))?;
        if n == 0 {
            return Ok(());
        }
        buf.extend_from_slice(&tmp[..n]);
        if let Some(pos) = find_header_end(&buf) {
            break pos;
        }
        if buf.len() > MAX_HTTP_HEADER_BYTES {
            write_response(
                &mut stream,
                &LocalHttpResponse::json(431, json!({ "error": "headers too large" })),
            )
            .await?;
            return Ok(());
        }
    };

    let head = String::from_utf8_lossy(&buf[..header_end]);
    let mut lines = head.split("\r\n");
    let Some(req_line) = lines.next() else {
        return Ok(());
    };
    let mut parts = req_line.split_whitespace();
    let method = parts.next().unwrap_or("").to_ascii_uppercase();
    let target = parts.next().unwrap_or("/");
    let (path, query) = split_path_query(target);

    let mut headers = HashMap::new();
    for line in lines {
        if let Some((k, v)) = line.split_once(':') {
            headers.insert(k.trim().to_ascii_lowercase(), v.trim().to_string());
        }
    }

    let is_upload = method == "POST" && path == "/api/update/upload";
    if is_upload {
        // Reject unauthorized or cross-origin upload requests BEFORE buffering up to 128 MiB.
        if let Some(host) = headers.get("host") {
            if !is_loopback_host(host) {
                write_response(
                    &mut stream,
                    &LocalHttpResponse::json(403, json!({ "error": "non-loopback Host rejected" })),
                )
                .await?;
                return Ok(());
            }
        }
        if let Some(origin) = headers.get("origin") {
            if !is_allowed_origin(origin) {
                write_response(
                    &mut stream,
                    &LocalHttpResponse::json(403, json!({ "error": "cross-origin request rejected" })),
                )
                .await?;
                return Ok(());
            }
        }
        let expected_token = rt.cfg.read().await.gui_token.clone();
        let hdr_tok = headers.get(TOKEN_HEADER).map(String::as_str).unwrap_or("");
        let cookie_tok = extract_cookie(&headers, TOKEN_COOKIE).unwrap_or_default();
        if !token_matches(hdr_tok, &expected_token) && !token_matches(&cookie_tok, &expected_token) {
            write_response(
                &mut stream,
                &LocalHttpResponse::json(
                    401,
                    json!({ "error": "missing or invalid local GUI token" }),
                ),
            )
            .await?;
            return Ok(());
        }
    }

    let max_body_bytes = if is_upload {
        MAX_UPLOAD_BODY_BYTES
    } else {
        MAX_HTTP_BODY_BYTES
    };
    let content_length: usize = headers
        .get("content-length")
        .and_then(|v| v.parse().ok())
        .unwrap_or(0);
    if content_length > max_body_bytes {
        write_response(
            &mut stream,
            &LocalHttpResponse::json(413, json!({ "error": "request body too large" })),
        )
        .await?;
        return Ok(());
    }

    let body_start = header_end + 4;
    let mut body = Vec::with_capacity(content_length.min(1024 * 1024));
    body.extend_from_slice(&buf[body_start..]);
    let mut read_buf = if is_upload {
        vec![0u8; 64 * 1024]
    } else {
        vec![0u8; 4096]
    };
    while body.len() < content_length {
        let n = stream
            .read(&mut read_buf)
            .await
            .map_err(|e| format!("body read error: {}", e))?;
        if n == 0 {
            break;
        }
        body.extend_from_slice(&read_buf[..n]);
        if body.len() > max_body_bytes {
            break;
        }
    }
    body.truncate(content_length);

    let req = LocalHttpRequest {
        method,
        path,
        query,
        headers,
        body,
    };
    let resp = route_request(rt, req).await;
    write_response(&mut stream, &resp).await
}

async fn write_response(stream: &mut TcpStream, resp: &LocalHttpResponse) -> Result<(), String> {
    let reason = match resp.status {
        200 => "OK",
        202 => "Accepted",
        400 => "Bad Request",
        401 => "Unauthorized",
        403 => "Forbidden",
        404 => "Not Found",
        409 => "Conflict",
        413 => "Payload Too Large",
        431 => "Request Header Fields Too Large",
        502 => "Bad Gateway",
        _ => "Internal Server Error",
    };
    let mut head = format!(
        "HTTP/1.1 {} {}\r\nContent-Type: {}\r\nContent-Length: {}\r\nX-Content-Type-Options: nosniff\r\nContent-Security-Policy: {}\r\nCache-Control: no-store\r\nConnection: close\r\n",
        resp.status,
        reason,
        resp.content_type,
        resp.body.len(),
        CSP_HEADER
    );
    if let Some(ref c) = resp.set_cookie {
        head.push_str(&format!("Set-Cookie: {}\r\n", c));
    }
    head.push_str("\r\n");

    stream
        .write_all(head.as_bytes())
        .await
        .map_err(|e| e.to_string())?;
    stream
        .write_all(&resp.body)
        .await
        .map_err(|e| e.to_string())?;
    let _ = stream.flush().await;
    Ok(())
}

fn find_header_end(buf: &[u8]) -> Option<usize> {
    buf.windows(4).position(|w| w == b"\r\n\r\n")
}

fn split_path_query(target: &str) -> (String, HashMap<String, String>) {
    let (p, q) = match target.split_once('?') {
        Some((p, q)) => (p, q),
        None => (target, ""),
    };
    let mut map = HashMap::new();
    for pair in q.split('&') {
        if let Some((k, v)) = pair.split_once('=') {
            if !k.is_empty() {
                map.insert(k.to_string(), v.to_string());
            }
        }
    }
    (p.to_string(), map)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::ComputeAgentConfig;
    use std::path::PathBuf;

    fn test_runtime() -> Arc<ComputeRuntime> {
        let mut cfg = ComputeAgentConfig::default();
        cfg.gui_token = "a".repeat(64);
        Arc::new(ComputeRuntime::new(cfg, PathBuf::from("test-config.toml")))
    }

    #[tokio::test]
    async fn rejects_missing_token_and_non_loopback_origin() {
        let rt = test_runtime();

        // 1. Missing token -> 401
        let mut h = HashMap::new();
        h.insert("host".into(), "127.0.0.1:19820".into());
        let r1 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/status".into(),
                query: HashMap::new(),
                headers: h,
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r1.status, 401);

        // 2. Foreign Origin -> 403
        let mut h2 = HashMap::new();
        h2.insert("host".into(), "127.0.0.1:19820".into());
        h2.insert("origin".into(), "https://evil.example".into());
        h2.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r2 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/pause".into(),
                query: HashMap::new(),
                headers: h2,
                body: br#"{"paused":true}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r2.status, 403);

        // 3. Valid token + loopback Host -> 200
        let mut h3 = HashMap::new();
        h3.insert("host".into(), "127.0.0.1:19820".into());
        h3.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r3 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/status".into(),
                query: HashMap::new(),
                headers: h3,
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r3.status, 200);

        // 4. Non-loopback Host -> 403
        let mut h4 = HashMap::new();
        h4.insert("host".into(), "evil.example".into());
        h4.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r4 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/status".into(),
                query: HashMap::new(),
                headers: h4,
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r4.status, 403);

        // 5. Query token exchange on `/` sets HttpOnly SameSite=Strict cookie
        let mut q = HashMap::new();
        q.insert("token".into(), "a".repeat(64));
        let mut h5 = HashMap::new();
        h5.insert("host".into(), "127.0.0.1:19820".into());
        let r5 = route_request(
            rt,
            LocalHttpRequest {
                method: "GET".into(),
                path: "/".into(),
                query: q,
                headers: h5,
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r5.status, 200);
        assert!(r5.set_cookie.unwrap_or_default().contains("SameSite=Strict"));
    }

    #[tokio::test]
    async fn setup_install_validates_token_origin_and_required_fields() {
        let rt = test_runtime();

        // Missing token -> 401
        let mut h = HashMap::new();
        h.insert("host".into(), "127.0.0.1:19820".into());
        let r1 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/setup/install".into(),
                query: HashMap::new(),
                headers: h,
                body: br#"{"master_url":"http://127.0.0.1:8080","auth_code":"ifac_test"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r1.status, 401);

        // Foreign Origin -> 403
        let mut h2 = HashMap::new();
        h2.insert("host".into(), "127.0.0.1:19820".into());
        h2.insert("origin".into(), "https://evil.example".into());
        h2.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r2 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/setup/install".into(),
                query: HashMap::new(),
                headers: h2,
                body: br#"{"master_url":"http://127.0.0.1:8080","auth_code":"ifac_test"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r2.status, 403);

        // Empty master_url -> 400
        let mut h3 = HashMap::new();
        h3.insert("host".into(), "127.0.0.1:19820".into());
        h3.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r3 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/setup/install".into(),
                query: HashMap::new(),
                headers: h3.clone(),
                body: br#"{"master_url":"","auth_code":"ifac_test"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r3.status, 400);

        // Empty auth_code -> 400
        let r4 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/setup/install".into(),
                query: HashMap::new(),
                headers: h3.clone(),
                body: br#"{"master_url":"http://127.0.0.1:8080","auth_code":"  "}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r4.status, 400);

        // /api/status reports enrolled=false before setup
        let r5 = route_request(
            rt,
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/status".into(),
                query: HashMap::new(),
                headers: h3,
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r5.status, 200);
        let v: serde_json::Value = serde_json::from_slice(&r5.body).unwrap();
        assert_eq!(v.get("enrolled").and_then(|x| x.as_bool()), Some(false));
    }

    #[tokio::test]
    async fn update_endpoints_enforce_auth_origin_and_payload_validation() {
        let rt = test_runtime();

        // /api/update/status without token -> 401
        let mut h = HashMap::new();
        h.insert("host".into(), "127.0.0.1:19820".into());
        let r1 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/update/status".into(),
                query: HashMap::new(),
                headers: h.clone(),
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r1.status, 401);

        // /api/update/status with token -> 200
        let mut h_auth = h.clone();
        h_auth.insert(TOKEN_HEADER.into(), "a".repeat(64));
        let r2 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "GET".into(),
                path: "/api/update/status".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r2.status, 200);
        let v: serde_json::Value = serde_json::from_slice(&r2.body).unwrap();
        assert_eq!(v.get("current_version").and_then(|x| x.as_str()), Some(AGENT_VERSION));
        assert_eq!(v.get("state").and_then(|s| s.get("stage")).and_then(|x| x.as_str()), Some("idle"));

        // /api/update/upload without token -> 401
        let r3 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/update/upload".into(),
                query: HashMap::new(),
                headers: h,
                body: b"MZgarbage".to_vec(),
            },
        )
        .await;
        assert_eq!(r3.status, 401);

        // /api/update/upload foreign origin -> 403
        let mut h_evil = h_auth.clone();
        h_evil.insert("origin".into(), "https://evil.example".into());
        let r4 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/update/upload".into(),
                query: HashMap::new(),
                headers: h_evil,
                body: b"MZgarbage".to_vec(),
            },
        )
        .await;
        assert_eq!(r4.status, 403);

        // /api/update/upload empty body -> 400
        let r5 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/update/upload".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: Vec::new(),
            },
        )
        .await;
        assert_eq!(r5.status, 400);

        // /api/update/upload invalid non-binary payload -> 400
        let r6 = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/update/upload".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: b"not an executable".to_vec(),
            },
        )
        .await;
        assert_eq!(r6.status, 400);

        // /api/update/apply returns 409 when an update is already checking/downloading
        {
            let mut g = rt.cfg.write().await;
            g.master_url = "https://panel.example.com".into();
            g.node_id = "node-1".into();
            g.node_token = "tok-1".into();
        }
        for busy_stage in ["checking", "downloading"] {
            rt.update_state.write().await.stage = busy_stage.into();
            let r_busy = route_request(
                rt.clone(),
                LocalHttpRequest {
                    method: "POST".into(),
                    path: "/api/update/apply".into(),
                    query: HashMap::new(),
                    headers: h_auth.clone(),
                    body: Vec::new(),
                },
            )
            .await;
            assert_eq!(r_busy.status, 409);
            assert_eq!(rt.update_state.read().await.stage, busy_stage);
        }
    }

    #[tokio::test]
    async fn env_name_endpoint_validates_persists_and_resets() {
        let dir = std::env::temp_dir().join(format!("infoflow-gui-envname-{}", uuid::Uuid::new_v4()));
        let cfg_path = dir.join("config.toml");
        let mut cfg = ComputeAgentConfig::default();
        cfg.gui_token = "a".repeat(64);
        cfg.data_root = dir.to_string_lossy().into_owned();
        let rt = Arc::new(ComputeRuntime::new(cfg, cfg_path.clone()));

        let mut h = HashMap::new();
        h.insert("host".into(), "127.0.0.1:19820".into());

        // Missing token -> 401
        let r_unauth = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/envs/name".into(),
                query: HashMap::new(),
                headers: h.clone(),
                body: br#"{"env_id":"venv","name":"My venv"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r_unauth.status, 401);

        let mut h_auth = h;
        h_auth.insert(TOKEN_HEADER.into(), "a".repeat(64));

        // Control characters rejected -> 400
        let r_ctrl = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/envs/name".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: br#"{"env_id":"venv","name":"bad\nname"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r_ctrl.status, 400);

        // Unknown env -> 404
        let r_missing = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/envs/name".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: br#"{"env_id":"conda:does-not-exist","name":"Test"}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r_missing.status, 404);

        // Set custom name on venv -> 200 and persisted
        let r_set = route_request(
            rt.clone(),
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/envs/name".into(),
                query: HashMap::new(),
                headers: h_auth.clone(),
                body: br#"{"env_id":"venv","name":"  Default Venv 5090  "}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r_set.status, 200);
        let v: serde_json::Value = serde_json::from_slice(&r_set.body).unwrap();
        let envs = v.get("envs").and_then(|x| x.as_array()).unwrap();
        let venv = envs
            .iter()
            .find(|e| e.get("id").and_then(|x| x.as_str()) == Some("venv"))
            .unwrap();
        assert_eq!(
            venv.get("name").and_then(|x| x.as_str()),
            Some("Default Venv 5090")
        );
        let loaded = ComputeAgentConfig::load(&cfg_path).unwrap();
        assert_eq!(
            loaded.env_name_overrides.get("venv").map(String::as_str),
            Some("Default Venv 5090")
        );

        // Empty name resets override -> 200 and removed from config
        let r_reset = route_request(
            rt,
            LocalHttpRequest {
                method: "POST".into(),
                path: "/api/envs/name".into(),
                query: HashMap::new(),
                headers: h_auth,
                body: br#"{"env_id":"venv","name":"   "}"#.to_vec(),
            },
        )
        .await;
        assert_eq!(r_reset.status, 200);
        let vr: serde_json::Value = serde_json::from_slice(&r_reset.body).unwrap();
        let envsr = vr.get("envs").and_then(|x| x.as_array()).unwrap();
        let venvr = envsr
            .iter()
            .find(|e| e.get("id").and_then(|x| x.as_str()) == Some("venv"))
            .unwrap();
        assert_eq!(
            venvr.get("name").and_then(|x| x.as_str()),
            Some("Workspace Isolated Python venv")
        );
        let loaded_after = ComputeAgentConfig::load(&cfg_path).unwrap();
        assert!(!loaded_after.env_name_overrides.contains_key("venv"));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn embedded_assets_contain_zero_external_cdns() {
        for asset in [INDEX_HTML, STYLE_CSS, APP_JS] {
            assert!(!asset.contains("https://cdn."));
            assert!(!asset.contains("http://cdn."));
            assert!(!asset.contains("fonts.googleapis.com"));
            assert!(!asset.contains("unpkg.com"));
            assert!(!asset.contains("jsdelivr.net"));
        }
    }

    #[test]
    fn embedded_assets_satisfy_strict_csp_and_dom_safety() {
        assert!(!INDEX_HTML.contains("style="), "index.html must contain zero inline style= attributes");
        assert!(!APP_JS.contains("innerHTML"), "app.js must contain zero innerHTML usage");
        assert!(!APP_JS.contains(".style."), "app.js must not mutate inline .style.* properties");
    }
}
