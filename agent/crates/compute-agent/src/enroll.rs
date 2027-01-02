use crate::config::{ComputeAgentConfig, AGENT_VERSION};
use crate::telemetry::collect_host_info;
use serde::{Deserialize, Serialize};
#[cfg(not(windows))]
use std::fs;
use std::path::PathBuf;
use std::time::Duration;

#[derive(Debug, Serialize)]
struct EnrollRequest {
    auth_code: String,
    name: String,
    node_kind: &'static str,
    machine_id: String,
    hostname: String,
    os_name: String,
    os_version: String,
    kernel_version: String,
    arch: String,
    platform: String,
    virtualization: String,
    cpu_model: String,
    cpu_cores: i32,
    mem_total_bytes: i64,
    swap_total_bytes: i64,
    disk_total_bytes: i64,
    ip_addresses: Vec<String>,
    agent_version: String,
    auto_update: bool,
    allow_remote_exec: bool,
    allow_terminal: bool,
    allow_file_manage: bool,
    allow_printer_control: bool,
}

#[derive(Debug, Deserialize)]
struct EnrollEnvelope {
    data: EnrollData,
}

#[derive(Debug, Deserialize)]
struct EnrollData {
    node_id: String,
    node_token: String,
    #[serde(default = "default_interval")]
    telemetry_interval_sec: u64,
}

fn default_interval() -> u64 {
    2
}

pub fn read_machine_id() -> String {
    #[cfg(not(windows))]
    {
        for p in ["/etc/machine-id", "/var/lib/dbus/machine-id"] {
            if let Ok(s) = fs::read_to_string(p) {
                let trimmed = s.trim();
                if !trimmed.is_empty() {
                    return trimmed.to_string();
                }
            }
        }
    }
    #[cfg(windows)]
    {
        if let Ok(name) = std::env::var("COMPUTERNAME") {
            let trimmed = name.trim();
            if !trimmed.is_empty() {
                return format!("win-{}", trimmed);
            }
        }
    }
    uuid::Uuid::new_v4().to_string()
}

pub struct EnrollOptions {
    pub master_url: String,
    pub auth_code: String,
    pub name: Option<String>,
    pub config_path: PathBuf,
    pub data_root: Option<PathBuf>,
    pub allow_printer_control: bool,
}

pub async fn run_enroll(opts: EnrollOptions) -> Result<ComputeAgentConfig, String> {
    let master = opts.master_url.trim().trim_end_matches('/').to_string();
    let parsed_master = reqwest::Url::parse(&master)
        .map_err(|e| format!("invalid master URL '{}': {}", master, e))?;
    if !matches!(parsed_master.scheme(), "http" | "https") || parsed_master.host().is_none() {
        return Err("master URL must be a valid http:// or https:// URL".to_string());
    }
    let code = opts.auth_code.trim().to_string();
    if code.is_empty() {
        return Err("authorization code is required (set INFOFLOW_AUTH_CODE)".to_string());
    }

    let mut cfg = ComputeAgentConfig::load_or_default(&opts.config_path)?;
    if let Some(root) = opts.data_root {
        cfg.data_root = root.to_string_lossy().into_owned();
    }
    if opts.allow_printer_control {
        cfg.allow_printer_control = true;
    }
    cfg.normalize();

    let info = collect_host_info(&cfg.data_root_path());
    let display_name = opts
        .name
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| info.hostname.clone());

    let req_body = EnrollRequest {
        auth_code: code,
        name: display_name,
        node_kind: "compute",
        machine_id: read_machine_id(),
        hostname: info.hostname,
        os_name: info.os_name,
        os_version: info.os_version,
        kernel_version: info.kernel_version,
        arch: info.arch,
        platform: info.platform,
        virtualization: info.virtualization,
        cpu_model: info.cpu_model,
        cpu_cores: info.cpu_cores,
        mem_total_bytes: info.mem_total_bytes,
        swap_total_bytes: info.swap_total_bytes,
        disk_total_bytes: info.disk_total_bytes,
        ip_addresses: info.ip_addresses,
        agent_version: AGENT_VERSION.to_string(),
        auto_update: cfg.auto_update,
        // Shared compute nodes never expose host exec, terminal, or arbitrary file manage.
        allow_remote_exec: false,
        allow_terminal: false,
        allow_file_manage: false,
        allow_printer_control: cfg.allow_printer_control,
    };

    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(20))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| format!("failed to build HTTP client: {}", e))?;

    let url = format!("{}/api/v1/agent/enroll", master);
    let resp = client
        .post(&url)
        .json(&req_body)
        .send()
        .await
        .map_err(|e| format!("failed to connect to master {}: {}", url, e))?;

    let status = resp.status();
    let text = resp.text().await.unwrap_or_default();
    if !status.is_success() {
        return Err(format!("enrollment rejected (HTTP {}): {}", status, text));
    }

    let parsed: EnrollEnvelope = serde_json::from_str(&text)
        .map_err(|e| format!("invalid enrollment response JSON: {}", e))?;

    cfg.master_url = master;
    cfg.node_id = parsed.data.node_id;
    cfg.node_token = parsed.data.node_token;
    cfg.telemetry_interval_sec = parsed.data.telemetry_interval_sec.max(1);
    cfg.ensure_gui_token()?;
    cfg.save_atomic(&opts.config_path)?;
    Ok(cfg)
}
