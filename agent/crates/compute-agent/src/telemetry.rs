use crate::config::AGENT_VERSION;
use crate::env_probe;
use crate::gpu;
use agent_common::protocol::{ComputeCapabilities, DiskMount, HostInfo, TelemetrySnapshot};
use chrono::Utc;
use std::collections::HashMap;
use std::path::Path;
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};

const DISK_CACHE_TTL: Duration = Duration::from_secs(3);

fn process_started_at() -> Instant {
    static START: OnceLock<Instant> = OnceLock::new();
    *START.get_or_init(Instant::now)
}

pub fn uptime_sec() -> u64 {
    process_started_at().elapsed().as_secs()
}

struct CpuSample {
    idle: u64,
    total: u64,
    last_pct: f64,
}

fn read_cpu_times() -> Option<(u64, u64)> {
    #[cfg(windows)]
    {
        use windows_sys::Win32::Foundation::FILETIME;
        use windows_sys::Win32::System::Threading::GetSystemTimes;
        let to_u64 = |ft: FILETIME| ((ft.dwHighDateTime as u64) << 32) | (ft.dwLowDateTime as u64);
        unsafe {
            let mut idle = std::mem::zeroed::<FILETIME>();
            let mut kernel = std::mem::zeroed::<FILETIME>();
            let mut user = std::mem::zeroed::<FILETIME>();
            if GetSystemTimes(&mut idle, &mut kernel, &mut user) == 0 {
                return None;
            }
            let idle_v = to_u64(idle);
            let total_v = to_u64(kernel).saturating_add(to_u64(user));
            Some((idle_v, total_v))
        }
    }
    #[cfg(not(windows))]
    {
        let text = std::fs::read_to_string("/proc/stat").ok()?;
        let line = text.lines().next()?;
        let vals: Vec<u64> = line
            .strip_prefix("cpu ")?
            .split_whitespace()
            .filter_map(|s| s.parse::<u64>().ok())
            .collect();
        if vals.len() < 4 {
            return None;
        }
        let idle = vals[3].saturating_add(vals.get(4).copied().unwrap_or(0));
        let total: u64 = vals.iter().copied().sum();
        Some((idle, total))
    }
}

pub fn sample_cpu_percent() -> f64 {
    static STATE: OnceLock<Mutex<Option<CpuSample>>> = OnceLock::new();
    let lock = STATE.get_or_init(|| Mutex::new(None));
    let Ok(mut guard) = lock.lock() else {
        return 0.0;
    };
    let Some((idle, total)) = read_cpu_times() else {
        return 0.0;
    };
    if let Some(ref mut prev) = *guard {
        let dt = total.saturating_sub(prev.total);
        let di = idle.saturating_sub(prev.idle);
        if dt > 0 {
            let busy = dt.saturating_sub(di);
            let pct_val = ((busy as f64 / dt as f64) * 1000.0).round() / 10.0;
            prev.idle = idle;
            prev.total = total;
            prev.last_pct = pct_val.clamp(0.0, 100.0);
        }
        return prev.last_pct;
    }
    *guard = Some(CpuSample {
        idle,
        total,
        last_pct: 0.0,
    });
    0.0
}

fn normalize_cpu_brand_name(raw: &str) -> String {
    raw.split_whitespace().collect::<Vec<_>>().join(" ")
}

#[cfg(any(windows, test))]
fn parse_reg_cpu_name(output: &str) -> Option<String> {
    for line in output.lines() {
        let trimmed = line.trim();
        if let Some(idx) = trimmed.find("REG_SZ") {
            let val = trimmed[idx + "REG_SZ".len()..].trim();
            let normalized = normalize_cpu_brand_name(val);
            if !normalized.is_empty() {
                return Some(normalized);
            }
        }
    }
    None
}

fn read_cpu_model() -> String {
    static MODEL: OnceLock<String> = OnceLock::new();
    MODEL
        .get_or_init(|| {
            #[cfg(windows)]
            {
                use std::os::windows::process::CommandExt;
                if let Ok(out) = std::process::Command::new("reg")
                    .args([
                        "query",
                        r"HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0",
                        "/v",
                        "ProcessorNameString",
                    ])
                    .stdin(std::process::Stdio::null())
                    .creation_flags(0x0800_0000)
                    .output()
                {
                    if out.status.success() {
                        let text = String::from_utf8_lossy(&out.stdout);
                        if let Some(name) = parse_reg_cpu_name(&text) {
                            return name;
                        }
                    }
                }
                if let Ok(s) = std::env::var("PROCESSOR_IDENTIFIER") {
                    let normalized = normalize_cpu_brand_name(&s);
                    if !normalized.is_empty() {
                        return normalized;
                    }
                }
                String::new()
            }
            #[cfg(not(windows))]
            {
                if let Ok(s) = std::fs::read_to_string("/proc/cpuinfo") {
                    for line in s.lines() {
                        if let Some(rest) = line.strip_prefix("model name") {
                            if let Some((_, val)) = rest.split_once(':') {
                                let normalized = normalize_cpu_brand_name(val);
                                if !normalized.is_empty() {
                                    return normalized;
                                }
                            }
                        }
                    }
                }
                String::new()
            }
        })
        .clone()
}

pub fn has_desktop_session() -> bool {
    #[cfg(windows)]
    {
        true
    }
    #[cfg(not(windows))]
    {
        let display = std::env::var("DISPLAY").unwrap_or_default();
        let wayland = std::env::var("WAYLAND_DISPLAY").unwrap_or_default();
        !display.trim().is_empty() || !wayland.trim().is_empty()
    }
}

pub fn agent_platform() -> &'static str {
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    if cfg!(windows) {
        if arch == "amd64" {
            "windows-amd64"
        } else {
            "windows-arm64"
        }
    } else if arch == "arm64" {
        "linux-arm64"
    } else {
        "linux-amd64"
    }
}

pub fn normalized_arch() -> &'static str {
    match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    }
}

pub fn normalized_os() -> &'static str {
    if cfg!(windows) {
        "windows"
    } else {
        "linux"
    }
}

pub fn collect_capabilities(
    data_root: &Path,
    orca_slicer_bin: &str,
    env_overrides: &HashMap<String, bool>,
    env_name_overrides: &HashMap<String, String>,
) -> ComputeCapabilities {
    let (disk_free, _) = disk_space(data_root);
    let conda_exe = env_probe::find_conda_executable();
    ComputeCapabilities {
        gpus: gpu::probe_nvidia_gpus(),
        envs: env_probe::detect_environments_with_config(
            Some(data_root),
            env_overrides,
            env_name_overrides,
        ),
        os_family: normalized_os().to_string(),
        has_desktop: has_desktop_session(),
        disk_free_bytes: disk_free as i64,
        agent_platform: agent_platform().to_string(),
        slicer: Some(crate::slicer::detect_orcaslicer(data_root, orca_slicer_bin)),
        conda_available: conda_exe.is_some(),
        conda_bin: conda_exe
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or_default(),
        cuda_version: gpu::probe_nvidia_cuda_version().unwrap_or_default(),
        s3_transfer: true,
    }
}

pub fn collect_host_info(data_root: &Path) -> HostInfo {
    let hostname = read_hostname();
    let (mem_total, _) = read_memory();
    let (_, disk_total) = disk_space(data_root);
    let cpu_cores = std::thread::available_parallelism()
        .map(|n| n.get() as i32)
        .unwrap_or(1);

    HostInfo {
        hostname,
        os_name: std::env::consts::OS.to_string(),
        os_version: read_os_version(),
        kernel_version: String::new(),
        arch: normalized_arch().to_string(),
        platform: normalized_os().to_string(),
        virtualization: String::new(),
        cpu_model: read_cpu_model(),
        cpu_cores,
        mem_total_bytes: mem_total as i64,
        swap_total_bytes: 0,
        disk_total_bytes: disk_total as i64,
        ip_addresses: Vec::new(),
        agent_version: AGENT_VERSION.to_string(),
    }
}

pub struct ComputeTelemetryCollector {
    data_root: std::path::PathBuf,
    gpu_sampler: gpu::GpuSampler,
    cached_disk: (u64, u64),
    last_disk_at: Option<Instant>,
}

impl ComputeTelemetryCollector {
    pub fn new(data_root: std::path::PathBuf) -> Self {
        let _ = process_started_at();
        Self {
            data_root,
            gpu_sampler: gpu::GpuSampler::new(),
            cached_disk: (0, 0),
            last_disk_at: None,
        }
    }

    pub fn with_gpu_sampler(data_root: std::path::PathBuf, gpu_sampler: gpu::GpuSampler) -> Self {
        let _ = process_started_at();
        Self {
            data_root,
            gpu_sampler,
            cached_disk: (0, 0),
            last_disk_at: None,
        }
    }

    pub fn set_data_root(&mut self, data_root: std::path::PathBuf) {
        if self.data_root != data_root {
            self.data_root = data_root;
            self.last_disk_at = None;
        }
    }

    pub fn gpu_sampler(&self) -> gpu::GpuSampler {
        self.gpu_sampler.clone()
    }

    pub fn collect(&self) -> TelemetrySnapshot {
        let (mem_total, mem_used) = read_memory();
        let mem_percent = pct(mem_used, mem_total);
        let (disk_avail, disk_total) = disk_space(&self.data_root);
        let disk_used = disk_total.saturating_sub(disk_avail);
        let disk_percent = pct(disk_used, disk_total);
        let gpus = self.gpu_sampler.sample(2000);
        self.build_snapshot(mem_total, mem_used, mem_percent, disk_avail, disk_total, disk_used, disk_percent, gpus)
    }

    pub fn collect_with_interval(&mut self, interval_ms: u64) -> TelemetrySnapshot {
        let (mem_total, mem_used) = read_memory();
        let mem_percent = pct(mem_used, mem_total);
        let now = Instant::now();
        let refresh_disk = self
            .last_disk_at
            .map(|t| now.saturating_duration_since(t) >= DISK_CACHE_TTL)
            .unwrap_or(true);
        if refresh_disk {
            self.cached_disk = disk_space(&self.data_root);
            self.last_disk_at = Some(now);
        }
        let (disk_avail, disk_total) = self.cached_disk;
        let disk_used = disk_total.saturating_sub(disk_avail);
        let disk_percent = pct(disk_used, disk_total);
        let gpus = self.gpu_sampler.sample(interval_ms);
        self.build_snapshot(mem_total, mem_used, mem_percent, disk_avail, disk_total, disk_used, disk_percent, gpus)
    }

    #[allow(clippy::too_many_arguments)]
    fn build_snapshot(
        &self,
        mem_total: u64,
        mem_used: u64,
        mem_percent: f64,
        disk_avail: u64,
        disk_total: u64,
        disk_used: u64,
        disk_percent: f64,
        gpus: Vec<agent_common::protocol::GpuMetric>,
    ) -> TelemetrySnapshot {
        let disks = if disk_total > 0 {
            vec![DiskMount {
                mount_point: self.data_root.to_string_lossy().into_owned(),
                device: String::new(),
                fs_type: String::new(),
                total_bytes: disk_total as i64,
                used_bytes: disk_used as i64,
                avail_bytes: disk_avail as i64,
                used_percent: disk_percent,
            }]
        } else {
            Vec::new()
        };

        TelemetrySnapshot {
            ts: Utc::now(),
            cpu_percent: sample_cpu_percent(),
            mem_used_bytes: mem_used as i64,
            mem_total_bytes: mem_total as i64,
            mem_percent,
            swap_used_bytes: 0,
            swap_total_bytes: 0,
            swap_percent: 0.0,
            disk_used_bytes: disk_used as i64,
            disk_total_bytes: disk_total as i64,
            disk_percent,
            disks,
            load1: 0.0,
            load5: 0.0,
            load15: 0.0,
            net_in_speed: 0,
            net_out_speed: 0,
            net_total_in: 0,
            net_total_out: 0,
            disk_read_speed: 0,
            disk_write_speed: 0,
            tcp_conns: 0,
            udp_conns: 0,
            process_count: 0,
            uptime_sec: uptime_sec() as i64,
            temps: Vec::new(),
            gpus,
        }
    }
}

pub fn disk_usage_percent(path: &Path) -> f64 {
    let (avail, total) = disk_space(path);
    if total == 0 {
        return 0.0;
    }
    pct(total.saturating_sub(avail), total)
}

/// Returns `(available_bytes, total_bytes)` for the filesystem containing `path`.
pub fn disk_space(path: &Path) -> (u64, u64) {
    let probe = find_existing_ancestor(path);
    #[cfg(windows)]
    {
        use std::os::windows::ffi::OsStrExt;
        use windows_sys::Win32::Storage::FileSystem::GetDiskFreeSpaceExW;
        let wide: Vec<u16> = probe
            .as_os_str()
            .encode_wide()
            .chain(std::iter::once(0))
            .collect();
        let mut free_avail = 0u64;
        let mut total = 0u64;
        let mut total_free = 0u64;
        let ok = unsafe {
            GetDiskFreeSpaceExW(
                wide.as_ptr(),
                &mut free_avail,
                &mut total,
                &mut total_free,
            )
        };
        if ok != 0 {
            return (free_avail, total);
        }
        (0, 0)
    }
    #[cfg(unix)]
    {
        use std::ffi::CString;
        use std::os::unix::ffi::OsStrExt;
        let Ok(cpath) = CString::new(probe.as_os_str().as_bytes()) else {
            return (0, 0);
        };
        unsafe {
            let mut st: libc::statvfs = std::mem::zeroed();
            if libc::statvfs(cpath.as_ptr(), &mut st) == 0 {
                let frsize = st.f_frsize as u64;
                let total = (st.f_blocks as u64).saturating_mul(frsize);
                let avail = (st.f_bavail as u64).saturating_mul(frsize);
                return (avail, total);
            }
        }
        (0, 0)
    }
}

fn find_existing_ancestor(path: &Path) -> &Path {
    let mut cur = path;
    while !cur.exists() {
        if let Some(parent) = cur.parent() {
            if parent.as_os_str().is_empty() {
                return Path::new(".");
            }
            cur = parent;
        } else {
            return Path::new(".");
        }
    }
    cur
}

fn read_memory() -> (u64, u64) {
    #[cfg(windows)]
    {
        use windows_sys::Win32::System::SystemInformation::{GlobalMemoryStatusEx, MEMORYSTATUSEX};
        unsafe {
            let mut mem: MEMORYSTATUSEX = std::mem::zeroed();
            mem.dwLength = std::mem::size_of::<MEMORYSTATUSEX>() as u32;
            if GlobalMemoryStatusEx(&mut mem) != 0 {
                let total = mem.ullTotalPhys;
                let used = total.saturating_sub(mem.ullAvailPhys);
                return (total, used);
            }
        }
        (0, 0)
    }
    #[cfg(not(windows))]
    {
        let Ok(text) = std::fs::read_to_string("/proc/meminfo") else {
            return (0, 0);
        };
        let mut total_kb = 0u64;
        let mut avail_kb = 0u64;
        for line in text.lines() {
            if let Some(rest) = line.strip_prefix("MemTotal:") {
                total_kb = rest
                    .split_whitespace()
                    .next()
                    .and_then(|v| v.parse().ok())
                    .unwrap_or(0);
            } else if let Some(rest) = line.strip_prefix("MemAvailable:") {
                avail_kb = rest
                    .split_whitespace()
                    .next()
                    .and_then(|v| v.parse().ok())
                    .unwrap_or(0);
            }
        }
        let total = total_kb.saturating_mul(1024);
        let used = total.saturating_sub(avail_kb.saturating_mul(1024));
        (total, used)
    }
}

fn read_hostname() -> String {
    if let Ok(h) = std::env::var("COMPUTERNAME").or_else(|_| std::env::var("HOSTNAME")) {
        if !h.trim().is_empty() {
            return h.trim().to_string();
        }
    }
    #[cfg(not(windows))]
    {
        if let Ok(s) = std::fs::read_to_string("/etc/hostname") {
            let t = s.trim();
            if !t.is_empty() {
                return t.to_string();
            }
        }
    }
    "compute-node".to_string()
}

fn read_os_version() -> String {
    #[cfg(not(windows))]
    {
        if let Ok(s) = std::fs::read_to_string("/etc/os-release") {
            for line in s.lines() {
                if let Some(rest) = line.strip_prefix("PRETTY_NAME=") {
                    return rest.trim_matches('"').to_string();
                }
            }
        }
    }
    std::env::consts::OS.to_string()
}

fn pct(used: u64, total: u64) -> f64 {
    if total == 0 {
        return 0.0;
    }
    ((used as f64 / total as f64) * 10000.0).round() / 100.0
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_windows_registry_cpu_brand_name() {
        let sample = "\r\nHKEY_LOCAL_MACHINE\\HARDWARE\\DESCRIPTION\\System\\CentralProcessor\\0\r\n    ProcessorNameString    REG_SZ    Intel(R) Core(TM) Ultra 9 275HX   \r\n";
        assert_eq!(
            parse_reg_cpu_name(sample).as_deref(),
            Some("Intel(R) Core(TM) Ultra 9 275HX")
        );
        assert_eq!(parse_reg_cpu_name("ProcessorNameString REG_SZ    "), None);
        assert_eq!(
            normalize_cpu_brand_name("  AMD   Ryzen 9  7950X  "),
            "AMD Ryzen 9 7950X"
        );
    }
}
