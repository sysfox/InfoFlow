#![cfg_attr(all(windows, not(test)), windows_subsystem = "windows")]

use clap::{Parser, Subcommand};
use compute_agent::config::{default_config_path, ComputeAgentConfig, AGENT_VERSION};
use compute_agent::enroll::{run_enroll, EnrollOptions};
use compute_agent::install;
use compute_agent::local_gui;
use compute_agent::tray;
use compute_agent::updater;
use compute_agent::ws_client::{self, ComputeRuntime};
use std::path::PathBuf;
use std::sync::Arc;
use tracing_subscriber::EnvFilter;

#[derive(Parser)]
#[command(
    name = "infoflow-compute-agent",
    version = AGENT_VERSION,
    about = "Cross-platform compute sub-node daemon for InfoFlow"
)]
struct Cli {
    #[command(subcommand)]
    command: Option<Commands>,
}

#[derive(Subcommand)]
enum Commands {
    /// Print agent version
    Version,
    /// Enroll this compute node to an InfoFlow master
    Enroll {
        #[arg(long)]
        master: String,
        #[arg(long, env = "INFOFLOW_AUTH_CODE")]
        auth_code: String,
        #[arg(long)]
        name: Option<String>,
        #[arg(long)]
        config: Option<PathBuf>,
        #[arg(long)]
        data_root: Option<PathBuf>,
        #[arg(long)]
        allow_printer_control: bool,
    },
    /// Run the compute agent daemon with loopback local Web GUI and optional tray
    Run {
        #[arg(long)]
        config: Option<PathBuf>,
        #[arg(long)]
        no_tray: bool,
        #[arg(long)]
        no_gui: bool,
        #[arg(long, hide = true, default_value_t = 0)]
        wait_pid: u32,
    },
    /// Show configured compute node status
    Status {
        #[arg(long)]
        config: Option<PathBuf>,
    },
    /// Run only the loopback local Web GUI server
    Gui {
        #[arg(long)]
        config: Option<PathBuf>,
        #[arg(long)]
        port: Option<u16>,
    },
    /// Remove saved node credentials
    Uninstall {
        #[arg(long)]
        config: Option<PathBuf>,
        #[arg(long)]
        purge: bool,
    },
    /// Check for or apply updates
    Update {
        #[arg(long)]
        config: Option<PathBuf>,
        #[arg(long)]
        check: bool,
        #[arg(long)]
        file: Option<PathBuf>,
    },
    /// Internal OTA helper used on Windows to replace a running executable
    ApplyUpdate {
        #[arg(long)]
        target: PathBuf,
        #[arg(long)]
        staged: PathBuf,
        #[arg(long, default_value_t = 0)]
        pid: u32,
        #[arg(long)]
        config: Option<PathBuf>,
    },
}

#[cfg(windows)]
fn maybe_attach_parent_console(raw_args: &[String]) {
    if raw_args.len() < 2 {
        return;
    }
    let first = raw_args[1].as_str();
    if first == "run" || first == "apply-update" {
        return;
    }
    use windows_sys::Win32::Foundation::INVALID_HANDLE_VALUE;
    use windows_sys::Win32::Storage::FileSystem::{GetFileType, FILE_TYPE_UNKNOWN};
    use windows_sys::Win32::System::Console::{
        AttachConsole, GetStdHandle, ATTACH_PARENT_PROCESS, STD_OUTPUT_HANDLE,
    };
    unsafe {
        let handle = GetStdHandle(STD_OUTPUT_HANDLE);
        if handle == 0 || handle == INVALID_HANDLE_VALUE || GetFileType(handle) == FILE_TYPE_UNKNOWN
        {
            let _ = AttachConsole(ATTACH_PARENT_PROCESS);
        }
    }
}

#[cfg(not(windows))]
fn maybe_attach_parent_console(_raw_args: &[String]) {}

#[tokio::main]
async fn main() {
    let raw_args: Vec<String> = std::env::args().collect();
    maybe_attach_parent_console(&raw_args);

    printer_kit::bambulab::tls::install_ring_provider();
    let filter = EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new("info"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    // Ensure `--version` prints exact banner format expected by OTA smoke tests.
    if raw_args.len() == 2 && (raw_args[1] == "--version" || raw_args[1] == "-V") {
        println!("infoflow-compute-agent {}", AGENT_VERSION);
        return;
    }

    let cli = Cli::parse();
    let (command, auto_open_gui) = match cli.command {
        Some(cmd) => (cmd, false),
        None => (
            Commands::Run {
                config: None,
                no_tray: false,
                no_gui: false,
                wait_pid: 0,
            },
            true,
        ),
    };
    match command {
        Commands::Version => {
            println!("infoflow-compute-agent {}", AGENT_VERSION);
        }
        Commands::Enroll {
            master,
            auth_code,
            name,
            config,
            data_root,
            allow_printer_control,
        } => {
            let cfg_path = config.unwrap_or_else(default_config_path);
            match run_enroll(EnrollOptions {
                master_url: master,
                auth_code,
                name,
                config_path: cfg_path.clone(),
                data_root,
                allow_printer_control,
            })
            .await
            {
                Ok(cfg) => {
                    println!(
                        "Enrolled compute node! node_id={} master={} config={}",
                        cfg.node_id,
                        cfg.master_url,
                        cfg_path.display()
                    );
                }
                Err(e) => {
                    eprintln!("Enrollment failed: {}", e);
                    std::process::exit(1);
                }
            }
        }
        Commands::Run {
            config,
            no_tray,
            no_gui,
            wait_pid,
        } => {
            if wait_pid > 0 {
                updater::wait_for_pid_exit(wait_pid, std::time::Duration::from_secs(15));
            }
            let cfg_path = config.unwrap_or_else(default_config_path);
            let _instance_guard = match install::SingleInstanceGuard::try_acquire(&cfg_path) {
                Ok(Some(g)) => g,
                Ok(None) => {
                    if auto_open_gui && !no_gui && tray::should_start_tray() {
                        if let Ok(cfg) = ComputeAgentConfig::load_or_default(&cfg_path) {
                            let port = install::read_runtime_port(&cfg_path).unwrap_or(cfg.gui_port);
                            let url =
                                format!("http://127.0.0.1:{}/?token={}", port, cfg.gui_token);
                            open_browser_url(&url);
                        }
                    } else {
                        tracing::info!("another infoflow-compute-agent instance is already running");
                    }
                    return;
                }
                Err(e) => {
                    eprintln!("Single-instance guard error: {}", e);
                    std::process::exit(1);
                }
            };

            updater::cleanup_stale_update_files();
            let cfg = match ComputeAgentConfig::load_or_default(&cfg_path) {
                Ok(c) => c,
                Err(e) => {
                    eprintln!("Configuration error: {}", e);
                    std::process::exit(1);
                }
            };
            let _ = cfg.save_atomic(&cfg_path);
            let gui_port = cfg.gui_port;
            let rt = Arc::new(ComputeRuntime::new(cfg, cfg_path.clone()));

            let bound_port = if !no_gui {
                match local_gui::serve_local_gui(rt.clone(), gui_port).await {
                    Ok(p) => {
                        let _ = install::write_runtime_state(&cfg_path, p);
                        p
                    }
                    Err(e) => {
                        eprintln!("Local GUI warning: {}", e);
                        gui_port
                    }
                }
            } else {
                gui_port
            };

            if !no_tray {
                let _ = tray::maybe_start_tray(rt.clone(), bound_port);
            }

            if auto_open_gui && !no_gui && tray::should_start_tray() {
                let tok = rt.cfg.read().await.gui_token.clone();
                let url = format!("http://127.0.0.1:{}/?token={}", bound_port, tok);
                open_browser_url(&url);
            }

            ws_client::run_agent_loop(rt).await;
        }
        Commands::Status { config } => {
            let cfg_path = config.unwrap_or_else(default_config_path);
            println!("version: {}", AGENT_VERSION);
            match ComputeAgentConfig::load(&cfg_path) {
                Ok(cfg) => {
                    println!("config: {}", cfg_path.display());
                    println!("master_url: {}", cfg.master_url);
                    println!("node_id: {}", cfg.node_id);
                    println!("data_root: {}", cfg.data_root);
                    println!("gui_port: {}", cfg.gui_port);
                    println!("paused: {}", cfg.paused);
                    println!("global_max_concurrency: {}", cfg.global_max_concurrency);
                    println!("allow_printer_control: {}", cfg.allow_printer_control);
                }
                Err(e) => {
                    eprintln!("not enrolled: {}", e);
                    std::process::exit(1);
                }
            }
        }
        Commands::Gui { config, port } => {
            let cfg_path = config.unwrap_or_else(default_config_path);
            let cfg = match ComputeAgentConfig::load_or_default(&cfg_path) {
                Ok(c) => c,
                Err(e) => {
                    eprintln!("Configuration error: {}", e);
                    std::process::exit(1);
                }
            };
            let _ = cfg.save_atomic(&cfg_path);
            let preferred = port.unwrap_or(cfg.gui_port);
            let rt = Arc::new(ComputeRuntime::new(cfg, cfg_path));
            if let Err(e) = local_gui::serve_local_gui(rt, preferred).await {
                eprintln!("Failed to start local GUI: {}", e);
                std::process::exit(1);
            }
            let _ = tokio::signal::ctrl_c().await;
        }
        Commands::Uninstall { config, purge } => {
            let cfg_path = config.unwrap_or_else(default_config_path);
            if purge {
                if let Err(e) = install::purge_installation(&cfg_path) {
                    eprintln!("Failed to purge compute agent installation: {}", e);
                    std::process::exit(1);
                }
                println!("Purged compute agent installation (config: {})", cfg_path.display());
            } else {
                if cfg_path.exists() {
                    if let Err(e) = std::fs::remove_file(&cfg_path) {
                        eprintln!("Failed to remove {}: {}", cfg_path.display(), e);
                        std::process::exit(1);
                    }
                }
                println!("Removed compute agent config at {}", cfg_path.display());
            }
        }
        Commands::Update {
            config,
            check,
            file,
        } => {
            let cfg_path = config.unwrap_or_else(default_config_path);
            if let Some(file_path) = file {
                match updater::apply_local_binary_file(&cfg_path, &file_path, None, None).await {
                    Ok(ver) => {
                        println!(
                            "Validated infoflow-compute-agent {} from {}; restarting...",
                            ver,
                            file_path.display()
                        );
                        tokio::time::sleep(std::time::Duration::from_millis(600)).await;
                    }
                    Err(e) => {
                        eprintln!("Local update failed: {}", e);
                        std::process::exit(1);
                    }
                }
                return;
            }
            let cfg = match ComputeAgentConfig::load(&cfg_path) {
                Ok(c) => c,
                Err(e) => {
                    eprintln!("Configuration error: {}", e);
                    std::process::exit(1);
                }
            };
            let latest = match updater::check_latest_release(&cfg, None).await {
                Ok(v) => v,
                Err(e) => {
                    eprintln!("Update check failed: {}", e);
                    std::process::exit(1);
                }
            };
            let Some(info) = latest else {
                println!("Up to date (v{})", AGENT_VERSION);
                return;
            };
            println!("Current version: v{}", AGENT_VERSION);
            println!("Latest version:  v{} ({}/{})", info.version, info.os, info.arch);
            if !info.release_notes.trim().is_empty() {
                println!("Release notes:\n{}", info.release_notes.trim());
            }
            if check {
                return;
            }
            let cmd = agent_common::protocol::UpdateCommandPayload {
                release_id: info.release_id,
                version: info.version,
                download_url: info.download_url,
                sha256: info.sha256,
                signature: info.signature,
                size_bytes: info.size_bytes,
            };
            if let Err(e) = updater::perform_update_with_options(
                &cfg,
                &cfg_path,
                cmd,
                None,
                None,
                true,
                "manual_master",
            )
            .await
            {
                eprintln!("Update failed: {}", e);
                std::process::exit(1);
            }
            tokio::time::sleep(std::time::Duration::from_millis(600)).await;
        }
        Commands::ApplyUpdate {
            target,
            staged,
            pid,
            config,
        } => {
            if let Err(e) =
                updater::apply_update_helper(&target, &staged, pid, config.as_deref())
            {
                eprintln!("apply-update failed: {}", e);
                std::process::exit(1);
            }
        }
    }
}

fn open_browser_url(url: &str) {
    #[cfg(windows)]
    {
        use std::ffi::OsStr;
        use std::os::windows::ffi::OsStrExt;
        use windows_sys::Win32::UI::Shell::ShellExecuteW;
        use windows_sys::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;

        let op: Vec<u16> = OsStr::new("open")
            .encode_wide()
            .chain(std::iter::once(0))
            .collect();
        let target: Vec<u16> = OsStr::new(url)
            .encode_wide()
            .chain(std::iter::once(0))
            .collect();
        unsafe {
            ShellExecuteW(
                0,
                op.as_ptr(),
                target.as_ptr(),
                std::ptr::null(),
                std::ptr::null(),
                SW_SHOWNORMAL,
            );
        }
    }
    #[cfg(not(windows))]
    {
        let _ = std::process::Command::new("xdg-open").arg(url).spawn();
    }
}
