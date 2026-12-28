use serde::{Deserialize, Serialize};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

pub const DEFAULT_CONFIG_PATH: &str = "/etc/infoflow-agent/config.toml";
pub const AGENT_VERSION: &str = match option_env!("INFOFLOW_AGENT_VERSION") {
    Some(v) => v,
    None => env!("CARGO_PKG_VERSION"),
};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AgentConfig {
    pub master_url: String,
    pub node_id: String,
    pub node_token: String,
    #[serde(default = "default_telemetry_interval")]
    pub telemetry_interval_sec: u64,
    #[serde(default = "default_true")]
    pub auto_update: bool,
    #[serde(default = "default_update_check_interval")]
    pub auto_update_check_sec: u64,
    #[serde(default = "default_true")]
    pub allow_remote_exec: bool,
    #[serde(default = "default_true")]
    pub allow_terminal: bool,
    #[serde(default = "default_true")]
    pub allow_file_manage: bool,
}

fn default_telemetry_interval() -> u64 {
    2
}
fn default_update_check_interval() -> u64 {
    3600
}
fn default_true() -> bool {
    true
}

impl AgentConfig {
    pub fn load(path: &Path) -> Result<Self, String> {
        let content = fs::read_to_string(path)
            .map_err(|e| format!("failed to read config {}: {}", path.display(), e))?;
        let mut cfg: Self = toml::from_str(&content)
            .map_err(|e| format!("failed to parse config {}: {}", path.display(), e))?;
        cfg.master_url = cfg.master_url.trim_end_matches('/').to_string();
        if cfg.master_url.is_empty() || cfg.node_id.is_empty() || cfg.node_token.is_empty() {
            return Err("config is missing master_url, node_id, or node_token".to_string());
        }
        if cfg.telemetry_interval_sec < 1 {
            cfg.telemetry_interval_sec = 2;
        }
        Ok(cfg)
    }

    pub fn save_atomic(&self, path: &Path) -> Result<(), String> {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent)
                .map_err(|e| format!("failed to create config dir {}: {}", parent.display(), e))?;
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                let _ = fs::set_permissions(parent, fs::Permissions::from_mode(0o700));
            }
        }
        let encoded = toml::to_string_pretty(self)
            .map_err(|e| format!("failed to encode config TOML: {}", e))?;

        let tmp = PathBuf::from(format!("{}.tmp.{}", path.display(), std::process::id()));
        {
            let mut file = fs::File::create(&tmp)
                .map_err(|e| format!("failed to create temp config {}: {}", tmp.display(), e))?;
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                let _ = file.set_permissions(fs::Permissions::from_mode(0o600));
            }
            file.write_all(encoded.as_bytes())
                .map_err(|e| format!("failed to write temp config: {}", e))?;
            file.sync_all()
                .map_err(|e| format!("failed to sync temp config: {}", e))?;
        }
        fs::rename(&tmp, path)
            .map_err(|e| format!("failed to replace config {}: {}", path.display(), e))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
        }
        Ok(())
    }

    pub fn ws_url(&self) -> Result<String, String> {
        if let Some(rest) = self.master_url.strip_prefix("https://") {
            Ok(format!("wss://{}/api/v1/agent/ws", rest))
        } else if let Some(rest) = self.master_url.strip_prefix("http://") {
            Ok(format!("ws://{}/api/v1/agent/ws", rest))
        } else {
            Err(format!("unsupported master_url scheme: {}", self.master_url))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_ws_url_conversion() {
        let mut cfg = AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "n1".into(),
            node_token: "ifnd_abc".into(),
            telemetry_interval_sec: 2,
            auto_update: true,
            auto_update_check_sec: 3600,
            allow_remote_exec: true,
            allow_terminal: true,
            allow_file_manage: true,
        };
        assert_eq!(cfg.ws_url().unwrap(), "wss://panel.example.com/api/v1/agent/ws");
        cfg.master_url = "http://127.0.0.1:8080".into();
        assert_eq!(cfg.ws_url().unwrap(), "ws://127.0.0.1:8080/api/v1/agent/ws");
    }

    #[test]
    fn test_config_roundtrip_no_auth_code() {
        let dir = std::env::temp_dir().join(format!("infoflow-cfg-test-{}", std::process::id()));
        let path = dir.join("config.toml");
        let cfg = AgentConfig {
            master_url: "http://master:8080".into(),
            node_id: "node-123".into(),
            node_token: "ifnd_secret".into(),
            telemetry_interval_sec: 2,
            auto_update: true,
            auto_update_check_sec: 1800,
            allow_remote_exec: true,
            allow_terminal: false,
            allow_file_manage: true,
        };
        cfg.save_atomic(&path).unwrap();
        let raw = fs::read_to_string(&path).unwrap();
        assert!(!raw.contains("ifac_"));
        let loaded = AgentConfig::load(&path).unwrap();
        assert_eq!(loaded.node_id, "node-123");
        assert!(!loaded.allow_terminal);
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = fs::metadata(&path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }
        let _ = fs::remove_dir_all(&dir);
    }
}
