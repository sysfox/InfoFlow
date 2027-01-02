use crate::config::{AgentConfig, AGENT_VERSION};
use crate::telemetry::collect_host_info;
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::Path;
use std::time::Duration;

#[derive(Debug, Serialize)]
struct EnrollRequest {
    auth_code: String,
    name: String,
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
    for p in ["/etc/machine-id", "/var/lib/dbus/machine-id"] {
        if let Ok(s) = fs::read_to_string(p) {
            let trimmed = s.trim();
            if !trimmed.is_empty() {
                return trimmed.to_string();
            }
        }
    }
    uuid::Uuid::new_v4().to_string()
}

pub struct EnrollOptions {
    pub master_url: String,
    pub auth_code: String,
    pub name: Option<String>,
    pub config_path: std::path::PathBuf,
    pub auto_update: bool,
    pub allow_remote_exec: bool,
    pub allow_terminal: bool,
    pub allow_file_manage: bool,
    pub allow_printer_control: bool,
}

pub async fn run_enroll(opts: EnrollOptions) -> Result<AgentConfig, String> {
    let master = opts.master_url.trim().trim_end_matches('/').to_string();
    let parsed_master = reqwest::Url::parse(&master)
        .map_err(|e| format!("invalid master URL '{}': {}", master, e))?;
    if !matches!(parsed_master.scheme(), "http" | "https") || parsed_master.host().is_none() {
        return Err("master URL must be a valid http:// or https:// URL".to_string());
    }
    let code = opts.auth_code.trim().to_string();
    if code.is_empty() {
        return Err("authorization code is required".to_string());
    }

    let info = collect_host_info();
    let display_name = opts
        .name
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| info.hostname.clone());

    let req_body = EnrollRequest {
        auth_code: code,
        name: display_name,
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
        auto_update: opts.auto_update,
        allow_remote_exec: opts.allow_remote_exec,
        allow_terminal: opts.allow_terminal,
        allow_file_manage: opts.allow_file_manage,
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
        .map_err(|e| format!("invalid enrollment response JSON: {} ({})", e, text))?;

    let cfg = AgentConfig {
        master_url: master,
        node_id: parsed.data.node_id,
        node_token: parsed.data.node_token,
        telemetry_interval_sec: parsed.data.telemetry_interval_sec.max(1),
        auto_update: opts.auto_update,
        auto_update_check_sec: 3600,
        allow_remote_exec: opts.allow_remote_exec,
        allow_terminal: opts.allow_terminal,
        allow_file_manage: opts.allow_file_manage,
        allow_printer_control: opts.allow_printer_control,
    };
    cfg.save_atomic(Path::new(&opts.config_path))?;
    Ok(cfg)
}
