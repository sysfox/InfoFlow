use clap::{Parser, Subcommand};
use infoflow_agent::config::{AgentConfig, AGENT_VERSION, DEFAULT_CONFIG_PATH};
use infoflow_agent::enroll::{run_enroll, EnrollOptions};
use infoflow_agent::ws_client;
use std::path::PathBuf;
use tracing_subscriber::EnvFilter;

#[derive(Parser)]
#[command(
    name = "infoflow-agent",
    version = AGENT_VERSION,
    about = "Lightweight Linux sub-node agent for InfoFlow"
)]
struct Cli {
    #[command(subcommand)]
    command: Commands,
}

#[derive(Subcommand)]
enum Commands {
    /// Print agent version
    Version,
    /// Bind this node to an InfoFlow master using an authorization code
    Enroll {
        #[arg(long)]
        master: String,
        #[arg(long, env = "INFOFLOW_AUTH_CODE")]
        auth_code: String,
        #[arg(long)]
        name: Option<String>,
        #[arg(long, default_value = DEFAULT_CONFIG_PATH)]
        config: PathBuf,
        #[arg(long)]
        no_exec: bool,
        #[arg(long)]
        no_terminal: bool,
        #[arg(long)]
        no_files: bool,
        #[arg(long)]
        allow_printer_control: bool,
        #[arg(long)]
        no_auto_update: bool,
    },
    /// Run the agent background daemon
    Run {
        #[arg(long, default_value = DEFAULT_CONFIG_PATH)]
        config: PathBuf,
    },
    /// Show configured node status
    Status {
        #[arg(long, default_value = DEFAULT_CONFIG_PATH)]
        config: PathBuf,
    },
    /// Remove saved node credentials
    Uninstall {
        #[arg(long, default_value = DEFAULT_CONFIG_PATH)]
        config: PathBuf,
    },
}

#[tokio::main]
async fn main() {
    printer_kit::bambulab::tls::install_ring_provider();
    let filter = EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new("info"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let cli = Cli::parse();
    match cli.command {
        Commands::Version => {
            println!("infoflow-agent {}", AGENT_VERSION);
        }
        Commands::Enroll {
            master,
            auth_code,
            name,
            config,
            no_exec,
            no_terminal,
            no_files,
            allow_printer_control,
            no_auto_update,
        } => {
            let res = run_enroll(EnrollOptions {
                master_url: master,
                auth_code,
                name,
                config_path: config.clone(),
                auto_update: !no_auto_update,
                allow_remote_exec: !no_exec,
                allow_terminal: !no_terminal,
                allow_file_manage: !no_files,
                allow_printer_control,
            })
            .await;
            match res {
                Ok(cfg) => {
                    println!(
                        "Enrolled successfully! node_id={} master={} config={}",
                        cfg.node_id,
                        cfg.master_url,
                        config.display()
                    );
                }
                Err(e) => {
                    eprintln!("Enrollment failed: {}", e);
                    std::process::exit(1);
                }
            }
        }
        Commands::Run { config } => {
            let cfg = match AgentConfig::load(&config) {
                Ok(c) => c,
                Err(e) => {
                    eprintln!("Configuration error: {}", e);
                    std::process::exit(1);
                }
            };
            ws_client::run_agent_loop(cfg, config).await;
        }
        Commands::Status { config } => {
            println!("version: {}", AGENT_VERSION);
            match AgentConfig::load(&config) {
                Ok(cfg) => {
                    println!("config: {}", config.display());
                    println!("master_url: {}", cfg.master_url);
                    println!("node_id: {}", cfg.node_id);
                    println!("auto_update: {}", cfg.auto_update);
                    println!("allow_remote_exec: {}", cfg.allow_remote_exec);
                    println!("allow_terminal: {}", cfg.allow_terminal);
                    println!("allow_file_manage: {}", cfg.allow_file_manage);
                    println!("allow_printer_control: {}", cfg.allow_printer_control);
                }
                Err(e) => {
                    eprintln!("not enrolled: {}", e);
                    std::process::exit(1);
                }
            }
        }
        Commands::Uninstall { config } => {
            if config.exists() {
                if let Err(e) = std::fs::remove_file(&config) {
                    eprintln!("Failed to remove {}: {}", config.display(), e);
                    std::process::exit(1);
                }
            }
            println!("Removed agent config at {}", config.display());
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Mutex;

    static ENV_LOCK: Mutex<()> = Mutex::new(());

    struct EnvVarGuard {
        key: &'static str,
        prev: Option<String>,
    }

    impl EnvVarGuard {
        fn set(key: &'static str, val: &str) -> Self {
            let prev = std::env::var(key).ok();
            std::env::set_var(key, val);
            Self { key, prev }
        }
    }

    impl Drop for EnvVarGuard {
        fn drop(&mut self) {
            match &self.prev {
                Some(v) => std::env::set_var(self.key, v),
                None => std::env::remove_var(self.key),
            }
        }
    }

    #[test]
    fn test_enroll_accepts_infoflow_auth_code_env_var_and_flag() {
        let _lock = ENV_LOCK.lock().unwrap();
        let _guard = EnvVarGuard::set("INFOFLOW_AUTH_CODE", "ifac_from_env_123");

        // Parsed purely from INFOFLOW_AUTH_CODE env var (no --auth-code in argv)
        let cli = Cli::try_parse_from([
            "infoflow-agent",
            "enroll",
            "--master",
            "https://panel.example.com",
        ])
        .expect("expected enroll to read INFOFLOW_AUTH_CODE from environment");

        match cli.command {
            Commands::Enroll {
                master, auth_code, ..
            } => {
                assert_eq!(master, "https://panel.example.com");
                assert_eq!(auth_code, "ifac_from_env_123");
            }
            _ => panic!("expected Enroll subcommand"),
        }

        // Backward-compatible --auth-code flag still works and takes precedence
        let cli_flag = Cli::try_parse_from([
            "infoflow-agent",
            "enroll",
            "--master",
            "https://panel.example.com",
            "--auth-code",
            "ifac_from_flag_456",
        ])
        .expect("expected --auth-code flag to remain supported");

        match cli_flag.command {
            Commands::Enroll { auth_code, .. } => {
                assert_eq!(auth_code, "ifac_from_flag_456");
            }
            _ => panic!("expected Enroll subcommand"),
        }
    }
}
