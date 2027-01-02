use agent_common::protocol::{ComputeConfigReport, SharedDataDir};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

pub const DEFAULT_GUI_PORT: u16 = 19820;
pub const DEFAULT_GLOBAL_MAX_CONCURRENCY: i32 = 1;
pub const DEFAULT_GC_RETENTION_DAYS: i32 = 30;
pub const DEFAULT_GC_DISK_HIGH_WATERMARK_PCT: i32 = 85;
pub const DEFAULT_TIMEOUT_SEC: i32 = 86_400;
pub const DEFAULT_MAX_BUNDLE_MB: i64 = 1024;
pub const DEFAULT_TELEMETRY_INTERVAL_SEC: u64 = 2;
pub const DEFAULT_UPDATE_CHECK_SEC: u64 = 3600;

pub const AGENT_VERSION: &str = match option_env!("INFOFLOW_AGENT_VERSION") {
    Some(v) => v,
    None => env!("CARGO_PKG_VERSION"),
};

pub fn default_config_path() -> PathBuf {
    #[cfg(windows)]
    {
        if let Ok(local_app_data) = std::env::var("LOCALAPPDATA") {
            let p = PathBuf::from(local_app_data);
            if !p.as_os_str().is_empty() {
                return p.join("InfoFlowCompute").join("config.toml");
            }
        }
        PathBuf::from(r"C:\ProgramData\InfoFlowCompute\config.toml")
    }
    #[cfg(not(windows))]
    {
        if let Ok(xdg) = std::env::var("XDG_CONFIG_HOME") {
            if !xdg.trim().is_empty() {
                return PathBuf::from(xdg).join("infoflow-compute").join("config.toml");
            }
        }
        if let Ok(home) = std::env::var("HOME") {
            if !home.trim().is_empty() {
                return PathBuf::from(home)
                    .join(".config")
                    .join("infoflow-compute")
                    .join("config.toml");
            }
        }
        PathBuf::from("/etc/infoflow-compute/config.toml")
    }
}

pub fn default_data_root() -> PathBuf {
    #[cfg(windows)]
    {
        if let Ok(local_app_data) = std::env::var("LOCALAPPDATA") {
            let p = PathBuf::from(local_app_data);
            if !p.as_os_str().is_empty() {
                return p.join("InfoFlowCompute").join("data");
            }
        }
        PathBuf::from(r"D:\InfoFlowCompute")
    }
    #[cfg(not(windows))]
    {
        PathBuf::from("/var/lib/infoflow-compute")
    }
}

pub fn generate_csprng_token() -> Result<String, String> {
    let mut buf = [0u8; 32];
    getrandom::getrandom(&mut buf)
        .map_err(|e| format!("failed to generate CSPRNG local GUI token: {}", e))?;
    Ok(hex::encode(buf))
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ComputeAgentConfig {
    #[serde(default)]
    pub master_url: String,
    #[serde(default)]
    pub node_id: String,
    #[serde(default)]
    pub node_token: String,
    #[serde(default = "default_telemetry_interval")]
    pub telemetry_interval_sec: u64,
    #[serde(default = "default_true")]
    pub auto_update: bool,
    #[serde(default = "default_update_check_interval")]
    pub auto_update_check_sec: u64,
    #[serde(default = "default_data_root_string")]
    pub data_root: String,
    #[serde(default = "default_gui_port")]
    pub gui_port: u16,
    #[serde(default)]
    pub gui_token: String,
    #[serde(default = "default_max_concurrency")]
    pub global_max_concurrency: i32,
    #[serde(default = "default_gc_retention_days")]
    pub gc_retention_days: i32,
    #[serde(default = "default_gc_watermark")]
    pub gc_disk_high_watermark_pct: i32,
    #[serde(default = "default_timeout_sec")]
    pub default_timeout_sec: i32,
    #[serde(default = "default_max_bundle_mb")]
    pub max_bundle_mb: i64,
    #[serde(default)]
    pub paused: bool,
    #[serde(default = "default_true")]
    pub allow_slicer: bool,
    #[serde(default)]
    pub allow_printer_control: bool,
    #[serde(default)]
    pub orca_slicer_bin: String,
    #[serde(default = "default_true")]
    pub allow_remote_env_manage: bool,
    #[serde(default)]
    pub env_read_only_overrides: HashMap<String, bool>,
    #[serde(default)]
    pub env_name_overrides: HashMap<String, String>,
    #[serde(default)]
    pub shared_data_dirs: HashMap<String, Vec<SharedDataDir>>,
}

fn default_telemetry_interval() -> u64 {
    DEFAULT_TELEMETRY_INTERVAL_SEC
}
fn default_update_check_interval() -> u64 {
    DEFAULT_UPDATE_CHECK_SEC
}
fn default_true() -> bool {
    true
}
fn default_data_root_string() -> String {
    default_data_root().to_string_lossy().into_owned()
}
fn default_gui_port() -> u16 {
    DEFAULT_GUI_PORT
}
fn default_max_concurrency() -> i32 {
    DEFAULT_GLOBAL_MAX_CONCURRENCY
}
fn default_gc_retention_days() -> i32 {
    DEFAULT_GC_RETENTION_DAYS
}
fn default_gc_watermark() -> i32 {
    DEFAULT_GC_DISK_HIGH_WATERMARK_PCT
}
fn default_timeout_sec() -> i32 {
    DEFAULT_TIMEOUT_SEC
}
fn default_max_bundle_mb() -> i64 {
    DEFAULT_MAX_BUNDLE_MB
}

impl Default for ComputeAgentConfig {
    fn default() -> Self {
        Self {
            master_url: String::new(),
            node_id: String::new(),
            node_token: String::new(),
            telemetry_interval_sec: DEFAULT_TELEMETRY_INTERVAL_SEC,
            auto_update: true,
            auto_update_check_sec: DEFAULT_UPDATE_CHECK_SEC,
            data_root: default_data_root_string(),
            gui_port: DEFAULT_GUI_PORT,
            gui_token: String::new(),
            global_max_concurrency: DEFAULT_GLOBAL_MAX_CONCURRENCY,
            gc_retention_days: DEFAULT_GC_RETENTION_DAYS,
            gc_disk_high_watermark_pct: DEFAULT_GC_DISK_HIGH_WATERMARK_PCT,
            default_timeout_sec: DEFAULT_TIMEOUT_SEC,
            max_bundle_mb: DEFAULT_MAX_BUNDLE_MB,
            paused: false,
            allow_slicer: true,
            allow_printer_control: false,
            orca_slicer_bin: String::new(),
            allow_remote_env_manage: true,
            env_read_only_overrides: HashMap::new(),
            env_name_overrides: HashMap::new(),
            shared_data_dirs: HashMap::new(),
        }
    }
}

impl ComputeAgentConfig {
    pub fn is_enrolled(&self) -> bool {
        !self.master_url.trim().is_empty()
            && !self.node_id.trim().is_empty()
            && !self.node_token.trim().is_empty()
    }

    pub fn ensure_gui_token(&mut self) -> Result<bool, String> {
        if self.gui_token.trim().len() < 32 {
            self.gui_token = generate_csprng_token()?;
            return Ok(true);
        }
        Ok(false)
    }

    pub fn normalize(&mut self) {
        self.master_url = self.master_url.trim().trim_end_matches('/').to_string();
        if self.telemetry_interval_sec < 1 {
            self.telemetry_interval_sec = DEFAULT_TELEMETRY_INTERVAL_SEC;
        }
        if self.global_max_concurrency < 1 {
            self.global_max_concurrency = 1;
        } else if self.global_max_concurrency > 64 {
            self.global_max_concurrency = 64;
        }
        if self.gc_retention_days < 1 {
            self.gc_retention_days = DEFAULT_GC_RETENTION_DAYS;
        }
        self.gc_disk_high_watermark_pct = self.gc_disk_high_watermark_pct.clamp(10, 99);
        self.default_timeout_sec = self.default_timeout_sec.clamp(60, 604_800);
        if self.max_bundle_mb < 1 {
            self.max_bundle_mb = DEFAULT_MAX_BUNDLE_MB;
        }
        if self.gui_port == 0 {
            self.gui_port = DEFAULT_GUI_PORT;
        }
        if self.data_root.trim().is_empty() {
            self.data_root = default_data_root_string();
        }
        self.orca_slicer_bin = self.orca_slicer_bin.trim().to_string();
    }

    pub fn load(path: &Path) -> Result<Self, String> {
        let content = fs::read_to_string(path)
            .map_err(|e| format!("failed to read config {}: {}", path.display(), e))?;
        let mut cfg: Self = toml::from_str(&content)
            .map_err(|e| format!("failed to parse config {}: {}", path.display(), e))?;
        cfg.normalize();
        Ok(cfg)
    }

    pub fn load_or_default(path: &Path) -> Result<Self, String> {
        if path.exists() {
            let mut cfg = Self::load(path)?;
            if cfg.ensure_gui_token()? {
                let _ = cfg.save_atomic(path);
            }
            Ok(cfg)
        } else {
            let mut cfg = Self::default();
            cfg.ensure_gui_token()?;
            Ok(cfg)
        }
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
                    let _ = fs::set_permissions(parent, fs::Permissions::from_mode(0o700));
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
        let res: Result<(), String> = (|| {
            file.write_all(encoded.as_bytes())
                .map_err(|e| format!("failed to write temp config: {}", e))?;
            file.sync_all()
                .map_err(|e| format!("failed to sync temp config: {}", e))?;
            Ok(())
        })();
        drop(file);
        if let Err(e) = res {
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
            let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
        }
        Ok(())
    }

    pub fn ws_url(&self) -> Result<String, String> {
        let m = self.master_url.trim().trim_end_matches('/');
        if let Some(rest) = m.strip_prefix("https://") {
            Ok(format!("wss://{}/api/v1/agent/ws", rest))
        } else if let Some(rest) = m.strip_prefix("http://") {
            Ok(format!("ws://{}/api/v1/agent/ws", rest))
        } else {
            Err(format!("unsupported master_url scheme: {}", m))
        }
    }

    pub fn data_root_path(&self) -> PathBuf {
        PathBuf::from(self.data_root.trim())
    }

    pub fn workspace_root(&self, workspace_id: &str) -> PathBuf {
        self.data_root_path().join("workspaces").join(workspace_id)
    }

    pub fn managed_conda_envs_dir(&self) -> PathBuf {
        self.data_root_path().join("envs").join("conda")
    }

    pub fn to_report(&self) -> ComputeConfigReport {
        ComputeConfigReport {
            global_max_concurrency: self.global_max_concurrency,
            gc_retention_days: self.gc_retention_days,
            gc_disk_high_watermark_pct: self.gc_disk_high_watermark_pct,
            data_root: self.data_root.clone(),
            paused: self.paused,
            default_timeout_sec: self.default_timeout_sec,
            max_bundle_mb: self.max_bundle_mb,
            allow_slicer: self.allow_slicer,
            allow_printer_control: self.allow_printer_control,
            orca_slicer_bin: self.orca_slicer_bin.clone(),
            allow_remote_env_manage: self.allow_remote_env_manage,
            env_read_only_overrides: self.env_read_only_overrides.clone(),
        }
    }

    pub fn local_shared_dirs_for(&self, workspace_id: &str) -> Vec<SharedDataDir> {
        self.shared_data_dirs
            .get(workspace_id)
            .cloned()
            .unwrap_or_default()
    }
}

pub fn normalize_alias_env_key(alias: &str) -> Option<String> {
    let mut out = String::from("INFOFLOW_SHARED_");
    let mut has_alnum = false;
    for ch in alias.trim().chars() {
        if ch.is_ascii_alphanumeric() {
            out.push(ch.to_ascii_uppercase());
            has_alnum = true;
        } else if ch == '_' || ch == '-' || ch == ' ' {
            if !out.ends_with('_') {
                out.push('_');
            }
        } else {
            return None;
        }
    }
    let trimmed = out.trim_end_matches('_').to_string();
    if !has_alnum || trimmed == "INFOFLOW_SHARED" {
        return None;
    }
    Some(trimmed)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn defaults_and_roundtrip_config() {
        let dir = std::env::temp_dir().join(format!("infoflow-comp-cfg-{}", uuid::Uuid::new_v4()));
        let path = dir.join("config.toml");
        let mut cfg = ComputeAgentConfig::default();
        assert_eq!(cfg.gui_port, 19820);
        assert_eq!(cfg.global_max_concurrency, 1);
        assert_eq!(cfg.gc_retention_days, 30);
        assert_eq!(cfg.gc_disk_high_watermark_pct, 85);
        assert!(!cfg.allow_printer_control);
        assert!(!cfg.to_report().allow_printer_control);
        assert!(cfg.ensure_gui_token().unwrap());
        assert_eq!(cfg.gui_token.len(), 64);

        cfg.master_url = "https://panel.example.com/".into();
        cfg.node_id = "n-1".into();
        cfg.node_token = "ifnd_tok".into();
        cfg.allow_printer_control = true;
        cfg.env_name_overrides
            .insert("conda:shared:mujoco-gpu".into(), "MuJoCo 5090".into());
        cfg.normalize();
        cfg.save_atomic(&path).unwrap();

        let loaded = ComputeAgentConfig::load(&path).unwrap();
        assert_eq!(loaded.master_url, "https://panel.example.com");
        assert_eq!(loaded.ws_url().unwrap(), "wss://panel.example.com/api/v1/agent/ws");
        assert_eq!(loaded.gui_token, cfg.gui_token);
        assert!(loaded.allow_printer_control);
        assert!(loaded.to_report().allow_printer_control);
        assert_eq!(
            loaded
                .env_name_overrides
                .get("conda:shared:mujoco-gpu")
                .map(String::as_str),
            Some("MuJoCo 5090")
        );
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn normalizes_shared_data_alias_env_key() {
        assert_eq!(
            normalize_alias_env_key("rl_datasets").as_deref(),
            Some("INFOFLOW_SHARED_RL_DATASETS")
        );
        assert_eq!(
            normalize_alias_env_key("sim-data 2").as_deref(),
            Some("INFOFLOW_SHARED_SIM_DATA_2")
        );
        assert_eq!(normalize_alias_env_key("../bad"), None);
        assert_eq!(normalize_alias_env_key("___"), None);
    }
}
