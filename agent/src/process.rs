use serde::Serialize;
use serde_json::Value;
use std::fs;
use std::process::Command;

#[derive(Debug, Serialize)]
pub struct ProcessInfo {
    pub pid: i32,
    pub name: String,
    pub state: String,
    pub uid: u32,
    pub rss_bytes: u64,
    pub cmdline: String,
}

#[derive(Debug, Serialize)]
pub struct ServiceInfo {
    pub name: String,
    pub load_state: String,
    pub active_state: String,
    pub sub_state: String,
    pub description: String,
}

pub fn list_processes() -> Result<Value, String> {
    let rd = fs::read_dir("/proc").map_err(|e| format!("failed to read /proc: {}", e))?;
    let mut list = Vec::new();
    for ent in rd.flatten() {
        let fname = ent.file_name();
        let Some(name_str) = fname.to_str() else {
            continue;
        };
        if !name_str.chars().all(|c| c.is_ascii_digit()) {
            continue;
        }
        let Ok(pid) = name_str.parse::<i32>() else {
            continue;
        };
        let pdir = ent.path();
        let Ok(status) = fs::read_to_string(pdir.join("status")) else {
            continue;
        };
        let mut proc_name = String::new();
        let mut state = String::new();
        let mut uid = 0u32;
        let mut rss_kb = 0u64;
        for line in status.lines() {
            if let Some(v) = line.strip_prefix("Name:") {
                proc_name = v.trim().to_string();
            } else if let Some(v) = line.strip_prefix("State:") {
                state = v.split_whitespace().next().unwrap_or("").to_string();
            } else if let Some(v) = line.strip_prefix("Uid:") {
                uid = v.split_whitespace().next().and_then(|n| n.parse().ok()).unwrap_or(0);
            } else if let Some(v) = line.strip_prefix("VmRSS:") {
                rss_kb = v.split_whitespace().next().and_then(|n| n.parse().ok()).unwrap_or(0);
            }
        }
        let cmdline = fs::read(pdir.join("cmdline"))
            .map(|b| {
                String::from_utf8_lossy(&b)
                    .replace('\0', " ")
                    .trim()
                    .to_string()
            })
            .unwrap_or_default();
        list.push(ProcessInfo {
            pid,
            name: proc_name,
            state,
            uid,
            rss_bytes: rss_kb.saturating_mul(1024),
            cmdline,
        });
    }
    list.sort_by(|a, b| b.rss_bytes.cmp(&a.rss_bytes));
    list.truncate(300);
    serde_json::to_value(list).map_err(|e| e.to_string())
}

#[cfg(unix)]
pub fn signal_process(payload: Option<Value>) -> Result<Value, String> {
    let pid = payload
        .as_ref()
        .and_then(|v| v.get("pid"))
        .and_then(|v| v.as_i64())
        .ok_or_else(|| "pid is required".to_string())? as i32;
    let sig_name = payload
        .as_ref()
        .and_then(|v| v.get("signal"))
        .and_then(|v| v.as_str())
        .unwrap_or("SIGTERM")
        .to_uppercase();

    if pid <= 1 {
        return Err("refusing to signal PID <= 1".to_string());
    }
    if pid as u32 == std::process::id() {
        return Err("refusing to signal agent process itself".to_string());
    }

    let sig = match sig_name.as_str() {
        "SIGTERM" | "TERM" => libc::SIGTERM,
        "SIGKILL" | "KILL" => libc::SIGKILL,
        "SIGHUP" | "HUP" => libc::SIGHUP,
        "SIGINT" | "INT" => libc::SIGINT,
        _ => return Err(format!("unsupported signal: {}", sig_name)),
    };

    let rc = unsafe { libc::kill(pid, sig) };
    if rc != 0 {
        return Err(format!("kill({}) failed: {}", pid, std::io::Error::last_os_error()));
    }
    Ok(serde_json::json!({ "pid": pid, "signal": sig_name }))
}

#[cfg(not(unix))]
pub fn signal_process(_payload: Option<Value>) -> Result<Value, String> {
    Err("process signaling only supported on Unix/Linux".to_string())
}

pub fn is_valid_unit_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 128
        && name
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '@' | '_' | '.' | '-'))
}

pub fn list_services() -> Result<Value, String> {
    if !std::path::Path::new("/run/systemd/system").exists() {
        return Ok(serde_json::json!([]));
    }
    let output = Command::new("systemctl")
        .args(["list-units", "--type=service", "--all", "--no-pager", "--no-legend", "--plain"])
        .output()
        .map_err(|e| format!("failed to run systemctl: {}", e))?;
    if !output.status.success() {
        return Err(String::from_utf8_lossy(&output.stderr).trim().to_string());
    }
    let text = String::from_utf8_lossy(&output.stdout);
    let mut services = Vec::new();
    for line in text.lines() {
        let mut cols = line.split_whitespace();
        let Some(name) = cols.next() else { continue };
        let load = cols.next().unwrap_or("");
        let active = cols.next().unwrap_or("");
        let sub = cols.next().unwrap_or("");
        let desc = cols.collect::<Vec<_>>().join(" ");
        services.push(ServiceInfo {
            name: name.to_string(),
            load_state: load.to_string(),
            active_state: active.to_string(),
            sub_state: sub.to_string(),
            description: desc,
        });
    }
    services.truncate(300);
    serde_json::to_value(services).map_err(|e| e.to_string())
}

pub fn control_service(payload: Option<Value>) -> Result<Value, String> {
    let name = payload
        .as_ref()
        .and_then(|v| v.get("name"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "unit name is required".to_string())?;
    let action = payload
        .as_ref()
        .and_then(|v| v.get("action"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| "action is required".to_string())?
        .to_lowercase();

    if !is_valid_unit_name(name) {
        return Err("invalid systemd unit name".to_string());
    }
    if !matches!(
        action.as_str(),
        "start" | "stop" | "restart" | "reload" | "enable" | "disable"
    ) {
        return Err(format!("invalid service action: {}", action));
    }

    let output = Command::new("systemctl")
        .arg(&action)
        .arg(name)
        .output()
        .map_err(|e| format!("failed to run systemctl: {}", e))?;
    if !output.status.success() {
        return Err(String::from_utf8_lossy(&output.stderr).trim().to_string());
    }
    Ok(serde_json::json!({ "name": name, "action": action, "ok": true }))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_unit_name_validation() {
        assert!(is_valid_unit_name("nginx.service"));
        assert!(is_valid_unit_name("postgresql@16-main.service"));
        assert!(!is_valid_unit_name("nginx; rm -rf /"));
        assert!(!is_valid_unit_name(""));
    }
}
