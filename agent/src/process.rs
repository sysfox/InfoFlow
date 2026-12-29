use serde::Serialize;
use serde_json::Value;
use std::fs;
use std::process::Stdio;
use std::time::Duration;
use tokio::process::Command;

const SYSTEMCTL_TIMEOUT: Duration = Duration::from_secs(15);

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

pub(crate) fn parse_and_validate_pid(payload: Option<&Value>) -> Result<i32, String> {
    let raw = payload
        .and_then(|v| v.get("pid"))
        .and_then(|v| v.as_i64())
        .ok_or_else(|| "pid is required".to_string())?;
    let pid = i32::try_from(raw).map_err(|_| format!("pid out of range: {}", raw))?;
    if pid <= 1 {
        return Err("refusing to signal PID <= 1".to_string());
    }
    if pid as u32 == std::process::id() {
        return Err("refusing to signal agent process itself".to_string());
    }
    Ok(pid)
}

#[cfg(unix)]
pub fn signal_process(payload: Option<Value>) -> Result<Value, String> {
    let pid = parse_and_validate_pid(payload.as_ref())?;
    let sig_name = payload
        .as_ref()
        .and_then(|v| v.get("signal"))
        .and_then(|v| v.as_str())
        .unwrap_or("SIGTERM")
        .to_uppercase();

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
pub fn signal_process(payload: Option<Value>) -> Result<Value, String> {
    let _ = parse_and_validate_pid(payload.as_ref())?;
    Err("process signaling only supported on Unix/Linux".to_string())
}

pub fn is_valid_unit_name(name: &str) -> bool {
    if name.is_empty() || name.len() > 255 || name.contains("..") {
        return false;
    }
    let mut chars = name.chars();
    let Some(first) = chars.next() else {
        return false;
    };
    if !(first.is_ascii_alphanumeric() || first == '_') {
        return false;
    }
    chars.all(|c| c.is_ascii_alphanumeric() || matches!(c, '@' | '_' | '.' | '-'))
}

pub async fn list_services() -> Result<Value, String> {
    if !tokio::fs::try_exists("/run/systemd/system")
        .await
        .unwrap_or(false)
    {
        return Ok(serde_json::json!([]));
    }
    let mut cmd = Command::new("systemctl");
    cmd.args([
        "list-units",
        "--type=service",
        "--all",
        "--no-pager",
        "--no-legend",
        "--plain",
    ])
    .stdin(Stdio::null())
    .kill_on_drop(true);

    let output = tokio::time::timeout(SYSTEMCTL_TIMEOUT, cmd.output())
        .await
        .map_err(|_| "systemctl list-units timed out".to_string())?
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

pub async fn control_service(payload: Option<Value>) -> Result<Value, String> {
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

    let mut cmd = Command::new("systemctl");
    cmd.arg(&action)
        .arg("--")
        .arg(name)
        .stdin(Stdio::null())
        .kill_on_drop(true);

    let output = tokio::time::timeout(SYSTEMCTL_TIMEOUT, cmd.output())
        .await
        .map_err(|_| "systemctl command timed out".to_string())?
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
        assert!(is_valid_unit_name("_custom-unit.service"));
        assert!(!is_valid_unit_name("nginx; rm -rf /"));
        assert!(!is_valid_unit_name(""));
        // Reject option injection & traversal payloads
        assert!(!is_valid_unit_name("--now"));
        assert!(!is_valid_unit_name("--all"));
        assert!(!is_valid_unit_name("--force"));
        assert!(!is_valid_unit_name("-H"));
        assert!(!is_valid_unit_name("-f"));
        assert!(!is_valid_unit_name(".."));
        assert!(!is_valid_unit_name("."));
        assert!(!is_valid_unit_name(".hidden.service"));
        assert!(!is_valid_unit_name("foo..bar.service"));
        assert!(!is_valid_unit_name(&"a".repeat(256)));
    }

    #[test]
    fn test_pid_bounds_validation() {
        assert!(parse_and_validate_pid(None).is_err());
        assert!(parse_and_validate_pid(Some(&serde_json::json!({}))).is_err());
        assert!(parse_and_validate_pid(Some(&serde_json::json!({ "pid": 0 }))).is_err());
        assert!(parse_and_validate_pid(Some(&serde_json::json!({ "pid": 1 }))).is_err());
        assert!(parse_and_validate_pid(Some(&serde_json::json!({ "pid": -5 }))).is_err());
        assert!(
            parse_and_validate_pid(Some(&serde_json::json!({ "pid": std::process::id() })))
                .is_err()
        );

        // Out-of-range i64 values must NOT silently truncate to valid i32 PIDs
        let truncated_to_two = (1i64 << 32) + 2;
        assert!(
            parse_and_validate_pid(Some(&serde_json::json!({ "pid": truncated_to_two }))).is_err()
        );
        assert!(
            parse_and_validate_pid(Some(&serde_json::json!({ "pid": (i32::MAX as i64) + 1 })))
                .is_err()
        );
        assert!(parse_and_validate_pid(Some(&serde_json::json!({ "pid": i64::MIN }))).is_err());

        let valid_pid = if std::process::id() == 4242 { 4243 } else { 4242 };
        assert_eq!(
            parse_and_validate_pid(Some(&serde_json::json!({ "pid": valid_pid }))).unwrap(),
            valid_pid
        );
    }
}
