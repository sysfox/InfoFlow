use crate::config::AGENT_VERSION;
use crate::protocol::{DiskMount, HostInfo, TelemetrySnapshot, TempReading};
use chrono::Utc;
use std::collections::HashSet;
#[cfg(unix)]
use std::ffi::{CStr, CString};
use std::fs;
use std::path::Path;
use std::time::{Duration, Instant};

const SLOW_SAMPLE_INTERVAL: Duration = Duration::from_secs(3);

fn should_refresh_slow(last_slow_at: Option<Instant>, now: Instant) -> bool {
    match last_slow_at {
        Some(prev) => now.saturating_duration_since(prev) >= SLOW_SAMPLE_INTERVAL,
        None => true,
    }
}

#[derive(Default, Clone, Copy)]
struct CpuTimes {
    total: u64,
    idle: u64,
}

#[derive(Default, Clone, Copy)]
struct NetTotals {
    rx_bytes: u64,
    tx_bytes: u64,
}

#[derive(Default, Clone, Copy)]
struct DiskIOTotals {
    read_bytes: u64,
    write_bytes: u64,
}

pub struct TelemetryCollector {
    prev_cpu: Option<CpuTimes>,
    prev_net: Option<NetTotals>,
    prev_disk_io: Option<DiskIOTotals>,
    prev_at: Option<Instant>,
    last_slow_at: Option<Instant>,
    cached_disks: Vec<DiskMount>,
    cached_disk_total: i64,
    cached_disk_used: i64,
    cached_disk_percent: f64,
    cached_tcp_conns: i32,
    cached_udp_conns: i32,
    cached_process_count: i32,
    cached_temps: Vec<TempReading>,
}

impl TelemetryCollector {
    pub fn new() -> Self {
        let mut c = Self {
            prev_cpu: None,
            prev_net: None,
            prev_disk_io: None,
            prev_at: None,
            last_slow_at: None,
            cached_disks: Vec::new(),
            cached_disk_total: 0,
            cached_disk_used: 0,
            cached_disk_percent: 0.0,
            cached_tcp_conns: 0,
            cached_udp_conns: 0,
            cached_process_count: 0,
            cached_temps: Vec::new(),
        };
        c.prev_cpu = read_cpu_times();
        c.prev_net = Some(read_net_totals());
        c.prev_disk_io = Some(read_disk_io_totals());
        c.prev_at = Some(Instant::now());
        c
    }

    pub fn collect(&mut self) -> TelemetrySnapshot {
        let now = Instant::now();
        let dt = self
            .prev_at
            .map(|t| now.duration_since(t).as_secs_f64())
            .unwrap_or(0.0);
        self.prev_at = Some(now);

        let cur_cpu = read_cpu_times();
        let cpu_percent = match (self.prev_cpu, cur_cpu) {
            (Some(p), Some(c)) => {
                let d_total = c.total.saturating_sub(p.total);
                let d_idle = c.idle.saturating_sub(p.idle);
                if d_total > 0 {
                    ((d_total.saturating_sub(d_idle)) as f64 / d_total as f64 * 100.0)
                        .clamp(0.0, 100.0)
                } else {
                    0.0
                }
            }
            _ => 0.0,
        };
        self.prev_cpu = cur_cpu;

        let (mem_total, mem_used, swap_total, swap_used) = read_meminfo();
        let mem_percent = pct(mem_used, mem_total);
        let swap_percent = pct(swap_used, swap_total);

        let (load1, load5, load15) = read_loadavg();
        let uptime_sec = read_uptime_sec();

        let cur_net = read_net_totals();
        let (net_in_speed, net_out_speed) = match self.prev_net {
            Some(p) if dt > 0.1 => (
                (cur_net.rx_bytes.saturating_sub(p.rx_bytes) as f64 / dt) as i64,
                (cur_net.tx_bytes.saturating_sub(p.tx_bytes) as f64 / dt) as i64,
            ),
            _ => (0, 0),
        };
        self.prev_net = Some(cur_net);

        let cur_dio = read_disk_io_totals();
        let (disk_read_speed, disk_write_speed) = match self.prev_disk_io {
            Some(p) if dt > 0.1 => (
                (cur_dio.read_bytes.saturating_sub(p.read_bytes) as f64 / dt) as i64,
                (cur_dio.write_bytes.saturating_sub(p.write_bytes) as f64 / dt) as i64,
            ),
            _ => (0, 0),
        };
        self.prev_disk_io = Some(cur_dio);

        // Slow path: refresh mounts, socket tables, process count, and thermal zones every 3s
        // so 5Hz telemetry reads only lightweight procfs counters.
        if should_refresh_slow(self.last_slow_at, now) {
            let disks = read_disk_mounts();
            let (disk_total_bytes, disk_used_bytes) = aggregate_disks(&disks);
            self.cached_disk_percent = round2(pct(disk_used_bytes as u64, disk_total_bytes as u64));
            self.cached_disk_total = disk_total_bytes;
            self.cached_disk_used = disk_used_bytes;
            self.cached_disks = disks;
            self.cached_tcp_conns =
                count_proc_net_lines("/proc/net/tcp") + count_proc_net_lines("/proc/net/tcp6");
            self.cached_udp_conns =
                count_proc_net_lines("/proc/net/udp") + count_proc_net_lines("/proc/net/udp6");
            self.cached_process_count = count_processes();
            self.cached_temps = read_temperatures();
            self.last_slow_at = Some(now);
        }

        TelemetrySnapshot {
            ts: Utc::now(),
            cpu_percent: round2(cpu_percent),
            mem_used_bytes: mem_used as i64,
            mem_total_bytes: mem_total as i64,
            mem_percent: round2(mem_percent),
            swap_used_bytes: swap_used as i64,
            swap_total_bytes: swap_total as i64,
            swap_percent: round2(swap_percent),
            disk_used_bytes: self.cached_disk_used,
            disk_total_bytes: self.cached_disk_total,
            disk_percent: self.cached_disk_percent,
            disks: self.cached_disks.clone(),
            load1,
            load5,
            load15,
            net_in_speed,
            net_out_speed,
            net_total_in: cur_net.rx_bytes as i64,
            net_total_out: cur_net.tx_bytes as i64,
            disk_read_speed,
            disk_write_speed,
            tcp_conns: self.cached_tcp_conns,
            udp_conns: self.cached_udp_conns,
            process_count: self.cached_process_count,
            uptime_sec,
            temps: self.cached_temps.clone(),
        }
    }
}

pub fn collect_host_info() -> HostInfo {
    let hostname = fs::read_to_string("/etc/hostname")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(uname_nodename);

    let (os_name, os_version) = read_os_release();
    let (kernel_version, raw_arch) = uname_release_and_machine();
    let arch = match raw_arch.as_str() {
        "x86_64" => "amd64".to_string(),
        "aarch64" => "arm64".to_string(),
        other => other.to_string(),
    };
    let (cpu_model, cpu_cores) = read_cpuinfo();
    let (mem_total, _, swap_total, _) = read_meminfo();
    let disks = read_disk_mounts();
    let (disk_total_bytes, _) = aggregate_disks(&disks);
    let virtualization = detect_virtualization();
    let ip_addresses = list_local_ips();

    HostInfo {
        hostname,
        os_name,
        os_version,
        kernel_version,
        arch,
        platform: "linux".to_string(),
        virtualization,
        cpu_model,
        cpu_cores,
        mem_total_bytes: mem_total as i64,
        swap_total_bytes: swap_total as i64,
        disk_total_bytes,
        ip_addresses,
        agent_version: AGENT_VERSION.to_string(),
    }
}

fn pct(used: u64, total: u64) -> f64 {
    if total == 0 {
        return 0.0;
    }
    ((used as f64 / total as f64) * 100.0).clamp(0.0, 100.0)
}

fn round2(v: f64) -> f64 {
    (v * 100.0).round() / 100.0
}

fn parse_cpu_stat_line(line: &str) -> Option<CpuTimes> {
    let mut parts = line.split_whitespace();
    if parts.next()? != "cpu" {
        return None;
    }
    let vals: Vec<u64> = parts.filter_map(|p| p.parse::<u64>().ok()).collect();
    if vals.len() < 4 {
        return None;
    }
    let total: u64 = vals.iter().take(8).sum();
    let idle = vals[3].saturating_add(*vals.get(4).unwrap_or(&0));
    Some(CpuTimes { total, idle })
}

fn read_cpu_times() -> Option<CpuTimes> {
    let s = fs::read_to_string("/proc/stat").ok()?;
    parse_cpu_stat_line(s.lines().next()?)
}

fn parse_meminfo_str(s: &str) -> (u64, u64, u64, u64) {
    let mut mem_total = 0u64;
    let mut mem_avail = 0u64;
    let mut mem_free = 0u64;
    let mut swap_total = 0u64;
    let mut swap_free = 0u64;
    let mut has_avail = false;

    for line in s.lines() {
        let mut it = line.split_whitespace();
        let key = match it.next() {
            Some(k) => k,
            None => continue,
        };
        let val = it
            .next()
            .and_then(|v| v.parse::<u64>().ok())
            .unwrap_or(0)
            .saturating_mul(1024);
        match key {
            "MemTotal:" => mem_total = val,
            "MemAvailable:" => {
                mem_avail = val;
                has_avail = true;
            }
            "MemFree:" => mem_free = val,
            "SwapTotal:" => swap_total = val,
            "SwapFree:" => swap_free = val,
            _ => {}
        }
    }
    let avail = if has_avail { mem_avail } else { mem_free };
    let mem_used = mem_total.saturating_sub(avail);
    let swap_used = swap_total.saturating_sub(swap_free);
    (mem_total, mem_used, swap_total, swap_used)
}

fn read_meminfo() -> (u64, u64, u64, u64) {
    fs::read_to_string("/proc/meminfo")
        .map(|s| parse_meminfo_str(&s))
        .unwrap_or((0, 0, 0, 0))
}

fn read_loadavg() -> (f64, f64, f64) {
    let s = match fs::read_to_string("/proc/loadavg") {
        Ok(s) => s,
        Err(_) => return (0.0, 0.0, 0.0),
    };
    let mut it = s.split_whitespace();
    let l1 = it.next().and_then(|v| v.parse().ok()).unwrap_or(0.0);
    let l5 = it.next().and_then(|v| v.parse().ok()).unwrap_or(0.0);
    let l15 = it.next().and_then(|v| v.parse().ok()).unwrap_or(0.0);
    (l1, l5, l15)
}

fn read_uptime_sec() -> i64 {
    fs::read_to_string("/proc/uptime")
        .ok()
        .and_then(|s| s.split_whitespace().next().and_then(|v| v.parse::<f64>().ok()))
        .map(|v| v as i64)
        .unwrap_or(0)
}

fn parse_net_dev_str(s: &str) -> NetTotals {
    let mut rx = 0u64;
    let mut tx = 0u64;
    for line in s.lines().skip(2) {
        let Some((iface, rest)) = line.split_once(':') else {
            continue;
        };
        let iface = iface.trim();
        if iface == "lo" || iface.starts_with("docker") || iface.starts_with("veth") || iface.starts_with("br-") {
            continue;
        }
        let cols: Vec<u64> = rest
            .split_whitespace()
            .filter_map(|v| v.parse::<u64>().ok())
            .collect();
        if cols.len() >= 9 {
            rx = rx.saturating_add(cols[0]);
            tx = tx.saturating_add(cols[8]);
        }
    }
    NetTotals {
        rx_bytes: rx,
        tx_bytes: tx,
    }
}

fn read_net_totals() -> NetTotals {
    fs::read_to_string("/proc/net/dev")
        .map(|s| parse_net_dev_str(&s))
        .unwrap_or_default()
}

fn read_disk_io_totals() -> DiskIOTotals {
    let Ok(s) = fs::read_to_string("/proc/diskstats") else {
        return DiskIOTotals::default();
    };
    let mut read_sectors = 0u64;
    let mut write_sectors = 0u64;
    for line in s.lines() {
        let cols: Vec<&str> = line.split_whitespace().collect();
        if cols.len() < 10 {
            continue;
        }
        let name = cols[2];
        // Count whole devices only (skip loop, ram, and numeric partition suffixes).
        if name.starts_with("loop") || name.starts_with("ram") {
            continue;
        }
        let is_partition = (name.starts_with("sd") || name.starts_with("vd") || name.starts_with("xvd"))
            && name.chars().last().map(|c| c.is_ascii_digit()).unwrap_or(false)
            || (name.starts_with("nvme") && name.contains('p') && name.split('p').last().map(|s| s.chars().all(|c| c.is_ascii_digit())).unwrap_or(false));
        if is_partition {
            continue;
        }
        if let Ok(rs) = cols[5].parse::<u64>() {
            read_sectors = read_sectors.saturating_add(rs);
        }
        if let Ok(ws) = cols[9].parse::<u64>() {
            write_sectors = write_sectors.saturating_add(ws);
        }
    }
    DiskIOTotals {
        read_bytes: read_sectors.saturating_mul(512),
        write_bytes: write_sectors.saturating_mul(512),
    }
}

fn unescape_proc_mount_field(raw: &str) -> String {
    let bytes = raw.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'\\' && i + 3 < bytes.len() {
            let d1 = bytes[i + 1];
            let d2 = bytes[i + 2];
            let d3 = bytes[i + 3];
            if (b'0'..=b'7').contains(&d1)
                && (b'0'..=b'7').contains(&d2)
                && (b'0'..=b'7').contains(&d3)
            {
                let val = ((d1 - b'0') as u16) * 64
                    + ((d2 - b'0') as u16) * 8
                    + ((d3 - b'0') as u16);
                if val <= 255 {
                    out.push(val as u8);
                    i += 4;
                    continue;
                }
            }
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8(out).unwrap_or_else(|e| String::from_utf8_lossy(e.as_bytes()).into_owned())
}

fn read_disk_mounts() -> Vec<DiskMount> {
    let Ok(mounts) = fs::read_to_string("/proc/mounts") else {
        return Vec::new();
    };
    let ignored_fs: HashSet<&str> = [
        "proc", "sysfs", "devtmpfs", "devpts", "tmpfs", "cgroup", "cgroup2", "pstore",
        "securityfs", "debugfs", "tracefs", "configfs", "fusectl", "hugetlbfs", "mqueue",
        "bpf", "autofs", "nsfs", "squashfs", "rpc_pipefs", "binfmt_misc", "efivarfs",
    ]
    .into_iter()
    .collect();

    let mut seen_mounts = HashSet::new();
    let mut out = Vec::new();

    for line in mounts.lines() {
        let cols: Vec<&str> = line.split_whitespace().collect();
        if cols.len() < 3 {
            continue;
        }
        let dev = unescape_proc_mount_field(cols[0]);
        let mp = unescape_proc_mount_field(cols[1]);
        let fstype = cols[2];
        if ignored_fs.contains(fstype) {
            continue;
        }
        if !seen_mounts.insert(mp.clone()) {
            continue;
        }
        if mp.starts_with("/proc") || mp.starts_with("/sys") || mp.starts_with("/dev") {
            continue;
        }
        // Only include root or real block devices/overlay
        if mp != "/" && !dev.starts_with("/dev/") && fstype != "overlay" {
            continue;
        }
        if let Some((total, used, avail)) = statvfs_bytes(&mp) {
            if total == 0 {
                continue;
            }
            out.push(DiskMount {
                mount_point: mp,
                device: dev,
                fs_type: fstype.to_string(),
                total_bytes: total as i64,
                used_bytes: used as i64,
                avail_bytes: avail as i64,
                used_percent: round2(pct(used, total)),
            });
        }
    }
    out
}

fn aggregate_disks(disks: &[DiskMount]) -> (i64, i64) {
    if let Some(root) = disks.iter().find(|d| d.mount_point == "/") {
        return (root.total_bytes, root.used_bytes);
    }
    let mut total = 0i64;
    let mut used = 0i64;
    for d in disks {
        total = total.saturating_add(d.total_bytes);
        used = used.saturating_add(d.used_bytes);
    }
    (total, used)
}

#[cfg(unix)]
fn statvfs_bytes(path: &str) -> Option<(u64, u64, u64)> {
    let cpath = CString::new(path).ok()?;
    let mut st: libc::statvfs = unsafe { std::mem::zeroed() };
    let rc = unsafe { libc::statvfs(cpath.as_ptr(), &mut st) };
    if rc != 0 {
        return None;
    }
    let frsize = if st.f_frsize > 0 {
        st.f_frsize as u64
    } else {
        st.f_bsize as u64
    };
    if frsize == 0 {
        return None;
    }
    let total = (st.f_blocks as u64).saturating_mul(frsize);
    let free = (st.f_bfree as u64).saturating_mul(frsize);
    let avail = (st.f_bavail as u64).saturating_mul(frsize);
    let used = total.saturating_sub(free);
    Some((total, used, avail))
}

#[cfg(not(unix))]
fn statvfs_bytes(_path: &str) -> Option<(u64, u64, u64)> {
    None
}

fn count_proc_net_lines(path: &str) -> i32 {
    fs::read_to_string(path)
        .map(|s| s.lines().count().saturating_sub(1) as i32)
        .unwrap_or(0)
}

fn count_processes() -> i32 {
    let Ok(rd) = fs::read_dir("/proc") else {
        return 0;
    };
    rd.flatten()
        .filter(|e| {
            e.file_name()
                .to_str()
                .map(|n| !n.is_empty() && n.chars().all(|c| c.is_ascii_digit()))
                .unwrap_or(false)
        })
        .count() as i32
}

fn read_temperatures() -> Vec<TempReading> {
    let mut out = Vec::new();
    let Ok(rd) = fs::read_dir("/sys/class/thermal") else {
        return out;
    };
    for ent in rd.flatten() {
        let name = ent.file_name().to_string_lossy().to_string();
        if !name.starts_with("thermal_zone") {
            continue;
        }
        let temp_path = ent.path().join("temp");
        if let Ok(raw) = fs::read_to_string(&temp_path) {
            if let Ok(milli) = raw.trim().parse::<f64>() {
                let c = milli / 1000.0;
                if (-40.0..=150.0).contains(&c) {
                    let label = fs::read_to_string(ent.path().join("type"))
                        .map(|s| s.trim().to_string())
                        .unwrap_or(name);
                    out.push(TempReading {
                        label,
                        celsius: round2(c),
                    });
                }
            }
        }
    }
    out
}

fn read_os_release() -> (String, String) {
    let Ok(s) = fs::read_to_string("/etc/os-release") else {
        return ("Linux".to_string(), String::new());
    };
    let mut name = String::new();
    let mut pretty = String::new();
    let mut version = String::new();
    for line in s.lines() {
        if let Some(v) = line.strip_prefix("PRETTY_NAME=") {
            pretty = v.trim_matches('"').to_string();
        } else if let Some(v) = line.strip_prefix("NAME=") {
            name = v.trim_matches('"').to_string();
        } else if let Some(v) = line.strip_prefix("VERSION_ID=") {
            version = v.trim_matches('"').to_string();
        }
    }
    if !pretty.is_empty() {
        (pretty, version)
    } else if !name.is_empty() {
        (name, version)
    } else {
        ("Linux".to_string(), version)
    }
}

fn read_cpuinfo() -> (String, i32) {
    let Ok(s) = fs::read_to_string("/proc/cpuinfo") else {
        return (String::new(), 1);
    };
    let mut model = String::new();
    let mut cores = 0i32;
    for line in s.lines() {
        if line.starts_with("processor") {
            cores += 1;
        } else if model.is_empty()
            && (line.starts_with("model name") || line.starts_with("Hardware"))
        {
            if let Some((_, rhs)) = line.split_once(':') {
                model = rhs.trim().to_string();
            }
        }
    }
    if cores <= 0 {
        cores = std::thread::available_parallelism()
            .map(|n| n.get() as i32)
            .unwrap_or(1);
    }
    (model, cores)
}

fn detect_virtualization() -> String {
    if Path::new("/.dockerenv").exists() {
        return "docker".to_string();
    }
    if let Ok(cg) = fs::read_to_string("/proc/1/cgroup") {
        if cg.contains("docker") {
            return "docker".to_string();
        }
        if cg.contains("containerd") || cg.contains("kubepods") {
            return "container".to_string();
        }
        if cg.contains("lxc") {
            return "lxc".to_string();
        }
    }
    if let Ok(prod) = fs::read_to_string("/sys/class/dmi/id/product_name") {
        let p = prod.trim().to_lowercase();
        if p.contains("kvm") || p.contains("qemu") {
            return "kvm".to_string();
        }
        if p.contains("vmware") {
            return "vmware".to_string();
        }
        if p.contains("virtualbox") {
            return "virtualbox".to_string();
        }
    }
    "baremetal".to_string()
}

#[cfg(unix)]
fn uname_nodename() -> String {
    let mut uts: libc::utsname = unsafe { std::mem::zeroed() };
    if unsafe { libc::uname(&mut uts) } == 0 {
        unsafe { CStr::from_ptr(uts.nodename.as_ptr()) }
            .to_string_lossy()
            .into_owned()
    } else {
        "linux-node".to_string()
    }
}

#[cfg(not(unix))]
fn uname_nodename() -> String {
    "linux-node".to_string()
}

#[cfg(unix)]
fn uname_release_and_machine() -> (String, String) {
    let mut uts: libc::utsname = unsafe { std::mem::zeroed() };
    if unsafe { libc::uname(&mut uts) } == 0 {
        let rel = unsafe { CStr::from_ptr(uts.release.as_ptr()) }
            .to_string_lossy()
            .into_owned();
        let mach = unsafe { CStr::from_ptr(uts.machine.as_ptr()) }
            .to_string_lossy()
            .into_owned();
        (rel, mach)
    } else {
        (String::new(), std::env::consts::ARCH.to_string())
    }
}

#[cfg(not(unix))]
fn uname_release_and_machine() -> (String, String) {
    (String::new(), std::env::consts::ARCH.to_string())
}

#[cfg(unix)]
fn list_local_ips() -> Vec<String> {
    let mut ips = Vec::new();
    let mut ifa: *mut libc::ifaddrs = std::ptr::null_mut();
    if unsafe { libc::getifaddrs(&mut ifa) } != 0 {
        return ips;
    }
    let mut cur = ifa;
    while !cur.is_null() {
        let addr = unsafe { (*cur).ifa_addr };
        if !addr.is_null() {
            let family = unsafe { (*addr).sa_family } as i32;
            if family == libc::AF_INET {
                let sa_in = addr as *const libc::sockaddr_in;
                let octets = unsafe { (*sa_in).sin_addr.s_addr.to_ne_bytes() };
                let ip = std::net::Ipv4Addr::from(octets);
                if !ip.is_loopback() && !ip.is_unspecified() {
                    let s = ip.to_string();
                    if !ips.contains(&s) {
                        ips.push(s);
                    }
                }
            }
        }
        cur = unsafe { (*cur).ifa_next };
    }
    unsafe { libc::freeifaddrs(ifa) };
    ips
}

#[cfg(not(unix))]
fn list_local_ips() -> Vec<String> {
    Vec::new()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_parse_cpu_stat() {
        let ct = parse_cpu_stat_line("cpu  100 10 20 800 50 5 10 5 0 0").unwrap();
        assert_eq!(ct.total, 1000);
        assert_eq!(ct.idle, 850);
    }

    #[test]
    fn test_parse_meminfo() {
        let sample = "MemTotal:       1000 kB\nMemFree:        200 kB\nMemAvailable:   400 kB\nSwapTotal:      500 kB\nSwapFree:       300 kB\n";
        let (mt, mu, st, su) = parse_meminfo_str(sample);
        assert_eq!(mt, 1000 * 1024);
        assert_eq!(mu, 600 * 1024);
        assert_eq!(st, 500 * 1024);
        assert_eq!(su, 200 * 1024);
    }

    #[test]
    fn test_parse_net_dev() {
        let sample = "Inter-|   Receive\n face |bytes\n    lo: 99999 0 0 0 0 0 0 0 88888 0 0 0 0 0 0 0\n  eth0: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n";
        let nt = parse_net_dev_str(sample);
        assert_eq!(nt.rx_bytes, 1000);
        assert_eq!(nt.tx_bytes, 2000);
    }

    #[test]
    fn test_unescape_proc_mount_field() {
        assert_eq!(unescape_proc_mount_field("/mnt/my\\040disk"), "/mnt/my disk");
        assert_eq!(
            unescape_proc_mount_field("/mnt/a\\011b\\012c\\134d"),
            "/mnt/a\tb\nc\\d"
        );
        assert_eq!(unescape_proc_mount_field("/mnt/normal"), "/mnt/normal");
        assert_eq!(unescape_proc_mount_field("/mnt/bad\\999seq"), "/mnt/bad\\999seq");
        assert_eq!(unescape_proc_mount_field("/mnt/end\\"), "/mnt/end\\");
        assert_eq!(unescape_proc_mount_field("/mnt/数据\\040盘"), "/mnt/数据 盘");
    }

    #[test]
    fn test_should_refresh_slow_cache_interval() {
        let base = Instant::now();
        assert!(should_refresh_slow(None, base));
        assert!(!should_refresh_slow(Some(base), base + Duration::from_millis(200)));
        assert!(!should_refresh_slow(Some(base), base + Duration::from_millis(2999)));
        assert!(should_refresh_slow(Some(base), base + Duration::from_secs(3)));
    }
}
