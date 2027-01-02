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
    #[serde(default)]
    pub allow_printer_control: bool,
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
            if !parent.as_os_str().is_empty() {
                let existed = parent.exists();
                fs::create_dir_all(parent).map_err(|e| {
                    format!("failed to create config dir {}: {}", parent.display(), e)
                })?;
                #[cfg(unix)]
                if !existed {
                    use std::os::unix::fs::PermissionsExt;
                    fs::set_permissions(parent, fs::Permissions::from_mode(0o700)).map_err(
                        |e| format!("failed to chmod config dir {}: {}", parent.display(), e),
                    )?;
                }
                #[cfg(not(unix))]
                let _ = existed;
            }
        }
        let encoded = toml::to_string_pretty(self)
            .map_err(|e| format!("failed to encode config TOML: {}", e))?;

        let fname = path
            .file_name()
            .and_then(|n| n.to_str())
            .unwrap_or("config.toml");
        let tmp_name = format!(".{}.tmp.{}", fname, uuid::Uuid::new_v4());
        let tmp = match path.parent() {
            Some(parent) if !parent.as_os_str().is_empty() => parent.join(tmp_name),
            _ => PathBuf::from(tmp_name),
        };

        let mut opts = fs::OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600).custom_flags(libc::O_NOFOLLOW);
        }
        let mut file = opts
            .open(&tmp)
            .map_err(|e| format!("failed to create temp config {}: {}", tmp.display(), e))?;

        let write_res: Result<(), String> = (|| {
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                file.set_permissions(fs::Permissions::from_mode(0o600))
                    .map_err(|e| format!("failed to chmod temp config: {}", e))?;
            }
            file.write_all(encoded.as_bytes())
                .map_err(|e| format!("failed to write temp config: {}", e))?;
            file.sync_all()
                .map_err(|e| format!("failed to sync temp config: {}", e))?;
            Ok(())
        })();
        drop(file);

        if let Err(e) = write_res {
            let _ = fs::remove_file(&tmp);
            return Err(e);
        }

        fs::rename(&tmp, path).map_err(|e| {
            let _ = fs::remove_file(&tmp);
            format!("failed to replace config {}: {}", path.display(), e)
        })?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            fs::set_permissions(path, fs::Permissions::from_mode(0o600))
                .map_err(|e| format!("failed to chmod config {}: {}", path.display(), e))?;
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

    struct RemoveOnDrop(PathBuf);
    impl Drop for RemoveOnDrop {
        fn drop(&mut self) {
            let _ = fs::remove_file(&self.0);
        }
    }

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
            allow_printer_control: false,
        };
        assert_eq!(cfg.ws_url().unwrap(), "wss://panel.example.com/api/v1/agent/ws");
        cfg.master_url = "http://127.0.0.1:8080".into();
        assert_eq!(cfg.ws_url().unwrap(), "ws://127.0.0.1:8080/api/v1/agent/ws");
    }

    #[test]
    fn test_config_roundtrip_no_auth_code() {
        let dir = std::env::temp_dir().join(format!("infoflow-cfg-test-{}", uuid::Uuid::new_v4()));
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
            allow_printer_control: false,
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

    #[test]
    fn test_save_atomic_bare_filename() {
        let bare = PathBuf::from(format!(".infoflow-bare-test-{}.toml", uuid::Uuid::new_v4()));
        assert_eq!(bare.parent(), Some(Path::new("")));
        let _cleanup = RemoveOnDrop(bare.clone());

        let cfg = AgentConfig {
            master_url: "https://panel.example.com".into(),
            node_id: "node-bare".into(),
            node_token: "ifnd_bare_tok".into(),
            telemetry_interval_sec: 5,
            auto_update: false,
            auto_update_check_sec: 3600,
            allow_remote_exec: false,
            allow_terminal: false,
            allow_file_manage: false,
            allow_printer_control: false,
        };
        cfg.save_atomic(&bare).unwrap();
        let loaded = AgentConfig::load(&bare).unwrap();
        assert_eq!(loaded.node_id, "node-bare");
        assert_eq!(loaded.telemetry_interval_sec, 5);
        assert!(!loaded.allow_printer_control);
    }

    #[test]
    fn test_allow_printer_control_defaults_false_for_legacy_config() {
        let legacy = r#"
master_url = "https://panel.example.com"
node_id = "node-legacy"
node_token = "ifnd_tok"
"#;
        let cfg: AgentConfig = toml::from_str(legacy).unwrap();
        assert!(!cfg.allow_printer_control);
        assert!(cfg.allow_remote_exec);
    }
}
