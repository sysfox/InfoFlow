use agent_common::protocol::GpuMetric;
use std::io::{BufRead, BufReader};
use std::process::{Child, Command, Stdio};
use std::sync::{Arc, Mutex};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

const GPU_STREAM_THRESHOLD_MS: u64 = 1000;
const GPU_STREAM_BACKOFF: Duration = Duration::from_secs(5);
const GPU_QUERY_ARGS: &[&str] = &[
    "--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
    "--format=csv,noheader,nounits",
];

#[derive(Default)]
struct GpuSamplerState {
    latest: Vec<GpuMetric>,
    running: bool,
    active_interval_ms: u64,
    last_sample_at: Option<Instant>,
    backoff_until: Option<Instant>,
    child: Option<Arc<Mutex<Child>>>,
    reader: Option<JoinHandle<()>>,
}

/// Manages GPU telemetry sampling:
/// - In fast mode (`<= 1000ms`), keeps a single persistent `nvidia-smi --loop-ms=<ms>` child
///   alive so 5Hz sampling avoids spawning a new process on every tick.
/// - In slow mode (`> 1000ms`), stops the stream process and falls back to one-shot probes.
#[derive(Clone, Default)]
pub struct GpuSampler {
    inner: Arc<Mutex<GpuSamplerState>>,
}

impl GpuSampler {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn set_interval_ms(&self, interval_ms: u64) {
        let clamped = interval_ms.clamp(200, 3_600_000);
        if clamped > GPU_STREAM_THRESHOLD_MS {
            self.stop();
            return;
        }
        let now = Instant::now();
        let needs_restart = {
            let g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(until) = g.backoff_until {
                if now < until {
                    return;
                }
            }
            if !g.running {
                true
            } else {
                let prev = g.active_interval_ms;
                prev == 0 || prev.abs_diff(clamped) > (prev.max(clamped) / 5)
            }
        };
        if needs_restart {
            self.stop();
            self.start_stream(clamped);
        }
    }

    fn start_stream(&self, interval_ms: u64) {
        let mut cmd = Command::new("nvidia-smi");
        cmd.args(GPU_QUERY_ARGS)
            .arg(format!("--loop-ms={}", interval_ms))
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::null());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            const CREATE_NO_WINDOW: u32 = 0x0800_0000;
            cmd.creation_flags(CREATE_NO_WINDOW);
        }
        let mut child = match cmd.spawn() {
            Ok(c) => c,
            Err(_) => {
                let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
                g.running = false;
                g.active_interval_ms = 0;
                g.backoff_until = Some(Instant::now() + GPU_STREAM_BACKOFF);
                return;
            }
        };
        let Some(stdout) = child.stdout.take() else {
            let _ = child.kill();
            let _ = child.wait();
            let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            g.running = false;
            g.backoff_until = Some(Instant::now() + GPU_STREAM_BACKOFF);
            return;
        };

        let child_arc = Arc::new(Mutex::new(child));
        let inner_weak = Arc::downgrade(&self.inner);
        let reader = std::thread::Builder::new()
            .name("nvidia-smi-stream".to_string())
            .spawn(move || {
                let mut buf_reader = BufReader::new(stdout);
                let mut line = String::new();
                let mut batch: Vec<GpuMetric> = Vec::new();
                loop {
                    line.clear();
                    match buf_reader.read_line(&mut line) {
                        Ok(0) | Err(_) => break,
                        Ok(_) => {
                            let parsed = parse_nvidia_smi_csv(&line);
                            if parsed.is_empty() {
                                continue;
                            }
                            let Some(inner) = inner_weak.upgrade() else {
                                break;
                            };
                            for metric in parsed {
                                // Flush previous frame whenever index wraps or repeats.
                                let should_flush = !batch.is_empty()
                                    && (metric.index <= batch.last().map(|m| m.index).unwrap_or(-1)
                                        || batch.iter().any(|m| m.index == metric.index));
                                if should_flush {
                                    let mut g = inner.lock().unwrap_or_else(|e| e.into_inner());
                                    g.latest = std::mem::take(&mut batch);
                                    g.last_sample_at = Some(Instant::now());
                                }
                                batch.push(metric);
                            }
                            // For single-GPU hosts (index 0 only), publish immediately without waiting
                            // for the next tick's wrap-around.
                            if batch.len() == 1 && batch[0].index == 0 {
                                let mut g = inner.lock().unwrap_or_else(|e| e.into_inner());
                                let known_multi = g.latest.len() > 1;
                                if !known_multi {
                                    g.latest = batch.clone();
                                    g.last_sample_at = Some(Instant::now());
                                }
                            }
                        }
                    }
                }
                if let Some(inner) = inner_weak.upgrade() {
                    let mut g = inner.lock().unwrap_or_else(|e| e.into_inner());
                    if !batch.is_empty() {
                        g.latest = batch;
                        g.last_sample_at = Some(Instant::now());
                    }
                    g.running = false;
                    g.active_interval_ms = 0;
                    g.child = None;
                    g.backoff_until = Some(Instant::now() + GPU_STREAM_BACKOFF);
                }
            })
            .ok();

        if reader.is_none() {
            if let Ok(mut c) = child_arc.lock() {
                let _ = c.kill();
                let _ = c.wait();
            }
            let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            g.running = false;
            g.backoff_until = Some(Instant::now() + GPU_STREAM_BACKOFF);
            return;
        }

        let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
        g.running = true;
        g.active_interval_ms = interval_ms;
        g.backoff_until = None;
        g.child = Some(child_arc);
        g.reader = reader;
    }

    /// Returns the latest GPU metrics without spawning a process when streaming is active.
    pub fn sample(&self, interval_ms: u64) -> Vec<GpuMetric> {
        self.set_interval_ms(interval_ms);
        let (is_streaming, cached, last_at, in_backoff) = {
            let g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            (
                g.running,
                g.latest.clone(),
                g.last_sample_at,
                g.backoff_until.map(|u| Instant::now() < u).unwrap_or(false),
            )
        };
        if is_streaming {
            return cached;
        }
        // In slow mode (or stream fallback), avoid probing more often than every 2s.
        let stale = last_at
            .map(|t| t.elapsed() >= Duration::from_secs(2))
            .unwrap_or(true);
        if !stale || (interval_ms <= GPU_STREAM_THRESHOLD_MS && in_backoff && !cached.is_empty()) {
            return cached;
        }
        let fresh = probe_nvidia_gpus();
        let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
        if !fresh.is_empty() || g.latest.is_empty() {
            g.latest = fresh.clone();
        }
        g.last_sample_at = Some(Instant::now());
        g.latest.clone()
    }

    pub fn stop(&self) {
        let (child, reader) = {
            let mut g = self.inner.lock().unwrap_or_else(|e| e.into_inner());
            g.running = false;
            g.active_interval_ms = 0;
            (g.child.take(), g.reader.take())
        };
        if let Some(c_arc) = child {
            if let Ok(mut c) = c_arc.lock() {
                let _ = c.kill();
                let _ = c.wait();
            }
        }
        if let Some(jh) = reader {
            let _ = jh.join();
        }
    }
}

pub fn parse_nvidia_smi_csv(csv: &str) -> Vec<GpuMetric> {
    let mut out = Vec::new();
    for line in csv.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        let parts: Vec<&str> = trimmed.split(',').map(|s| s.trim()).collect();
        if parts.len() < 7 {
            continue;
        }
        let Ok(index) = parts[0].parse::<i32>() else {
            continue;
        };
        let name = parts[1].to_string();
        let util_percent = parse_opt_f64(parts[2]).clamp(0.0, 100.0);
        let mem_used_mb = parse_opt_i64(parts[3]).max(0);
        let mem_total_mb = parse_opt_i64(parts[4]).max(0);
        let mem_percent = if mem_total_mb > 0 {
            ((mem_used_mb as f64 / mem_total_mb as f64) * 10000.0).round() / 100.0
        } else {
            0.0
        };
        let temp_c = parse_opt_f64(parts[5]).max(0.0);
        let power_w = parse_opt_f64(parts[6]).max(0.0);

        out.push(GpuMetric {
            index,
            name,
            util_percent,
            mem_used_mb,
            mem_total_mb,
            mem_percent,
            temp_c,
            power_w,
        });
    }
    out
}

fn parse_opt_f64(raw: &str) -> f64 {
    let s = raw.trim();
    if s.is_empty() || s.eq_ignore_ascii_case("[N/A]") || s.eq_ignore_ascii_case("N/A") {
        return 0.0;
    }
    s.parse::<f64>().ok().filter(|v| v.is_finite()).unwrap_or(0.0)
}

fn parse_opt_i64(raw: &str) -> i64 {
    let s = raw.trim();
    if s.is_empty() || s.eq_ignore_ascii_case("[N/A]") || s.eq_ignore_ascii_case("N/A") {
        return 0;
    }
    if let Ok(v) = s.parse::<i64>() {
        v
    } else {
        s.parse::<f64>()
            .ok()
            .filter(|v| v.is_finite())
            .map(|v| v.round() as i64)
            .unwrap_or(0)
    }
}

pub fn probe_nvidia_gpus() -> Vec<GpuMetric> {
    let mut cmd = Command::new("nvidia-smi");
    cmd.args([
        "--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
        "--format=csv,noheader,nounits",
    ])
    .stdin(std::process::Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    let Ok(output) = cmd.output() else {
        return Vec::new();
    };
    if !output.status.success() {
        return Vec::new();
    }
    let stdout = String::from_utf8_lossy(&output.stdout);
    parse_nvidia_smi_csv(&stdout)
}

pub fn parse_nvidia_smi_cuda_version(output: &str) -> Option<String> {
    let lower = output.to_ascii_lowercase();
    let rest = ["cuda umd version:", "cuda version:"]
        .into_iter()
        .find_map(|marker| lower.find(marker).map(|idx| &output[idx + marker.len()..]))?;
    let token = rest
        .split(|c: char| c.is_whitespace() || c == '|')
        .find(|s| !s.is_empty())?;
    let (major, minor) = token.split_once('.')?;
    if major.is_empty()
        || minor.is_empty()
        || major.len() > 2
        || minor.len() > 2
        || !major.chars().all(|c| c.is_ascii_digit())
        || !minor.chars().all(|c| c.is_ascii_digit())
    {
        return None;
    }
    Some(format!("{}.{}", major, minor))
}

pub fn probe_nvidia_cuda_version() -> Option<String> {
    let mut cmd = Command::new("nvidia-smi");
    cmd.stdin(std::process::Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    let output = cmd.output().ok()?;
    if !output.status.success() {
        return None;
    }
    let stdout = String::from_utf8_lossy(&output.stdout);
    parse_nvidia_smi_cuda_version(&stdout)
}

pub fn resolve_auto_torch_cuda_tag(cuda_version: &str) -> Option<&'static str> {
    let (major_s, minor_s) = cuda_version.trim().split_once('.')?;
    let major: u32 = major_s.parse().ok()?;
    let minor: u32 = minor_s.parse().ok()?;
    let pair = (major, minor);
    if pair >= (12, 8) {
        Some("cu128")
    } else if pair >= (12, 6) {
        Some("cu126")
    } else if pair >= (12, 4) {
        Some("cu124")
    } else if pair >= (12, 1) {
        Some("cu121")
    } else if pair >= (11, 8) {
        Some("cu118")
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_nvidia_smi_cuda_version_and_maps_tag() {
        let win_header = "\
+-----------------------------------------------------------------------------------------+
| NVIDIA-SMI 566.36                 Driver Version: 566.36         CUDA Version: 12.7     |
|-----------------------------------------+------------------------+----------------------+
";
        assert_eq!(parse_nvidia_smi_cuda_version(win_header).as_deref(), Some("12.7"));

        let linux_header = "| NVIDIA-SMI 535.183.01  Driver Version: 535.183.01  CUDA Version: 12.2 |";
        assert_eq!(parse_nvidia_smi_cuda_version(linux_header).as_deref(), Some("12.2"));

        let win_621_header = "| NVIDIA-SMI 621.24                 KMD Version: 621.24        CUDA UMD Version: 13.5     |";
        assert_eq!(parse_nvidia_smi_cuda_version(win_621_header).as_deref(), Some("13.5"));
        assert_eq!(resolve_auto_torch_cuda_tag("13.5"), Some("cu128"));

        assert_eq!(parse_nvidia_smi_cuda_version("| CUDA Version: N/A |"), None);
        assert_eq!(parse_nvidia_smi_cuda_version("nvidia-smi: command not found"), None);
        assert_eq!(parse_nvidia_smi_cuda_version("CUDA Version: 12.6.1"), None);

        assert_eq!(resolve_auto_torch_cuda_tag("11.7"), None);
        assert_eq!(resolve_auto_torch_cuda_tag("11.8"), Some("cu118"));
        assert_eq!(resolve_auto_torch_cuda_tag("12.0"), Some("cu118"));
        assert_eq!(resolve_auto_torch_cuda_tag("12.1"), Some("cu121"));
        assert_eq!(resolve_auto_torch_cuda_tag("12.4"), Some("cu124"));
        assert_eq!(resolve_auto_torch_cuda_tag("12.6"), Some("cu126"));
        assert_eq!(resolve_auto_torch_cuda_tag("12.8"), Some("cu128"));
        assert_eq!(resolve_auto_torch_cuda_tag("13.0"), Some("cu128"));
    }

    #[test]
    fn parses_nvidia_smi_csv_and_handles_missing() {
        let sample = "\
0, NVIDIA GeForce RTX 4090, 87, 16384, 24576, 68, 342.50
1, NVIDIA RTX A6000, 12, 1024, 49152, 41, [N/A]
";
        let gpus = parse_nvidia_smi_csv(sample);
        assert_eq!(gpus.len(), 2);
        assert_eq!(gpus[0].index, 0);
        assert_eq!(gpus[0].name, "NVIDIA GeForce RTX 4090");
        assert!((gpus[0].util_percent - 87.0).abs() < f64::EPSILON);
        assert_eq!(gpus[0].mem_used_mb, 16384);
        assert_eq!(gpus[0].mem_total_mb, 24576);
        assert!((gpus[0].mem_percent - 66.67).abs() < 0.01);
        assert!((gpus[0].temp_c - 68.0).abs() < f64::EPSILON);
        assert!((gpus[0].power_w - 342.5).abs() < f64::EPSILON);

        assert_eq!(gpus[1].index, 1);
        assert_eq!(gpus[1].power_w, 0.0);
        assert!((gpus[1].mem_percent - 2.08).abs() < 0.01);

        // Missing/empty/garbage input gracefully yields empty vec
        assert!(parse_nvidia_smi_csv("").is_empty());
        assert!(parse_nvidia_smi_csv("nvidia-smi: command not found\n").is_empty());
        assert!(parse_nvidia_smi_csv("bad,row\n").is_empty());
    }

    #[test]
    fn gpu_sampler_stops_cleanly_in_slow_mode() {
        let sampler = GpuSampler::new();
        sampler.set_interval_ms(2000);
        let g = sampler.inner.lock().unwrap();
        assert!(!g.running);
        assert!(g.child.is_none());
    }
}
