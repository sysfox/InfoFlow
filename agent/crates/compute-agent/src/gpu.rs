use agent_common::protocol::GpuMetric;
use std::process::Command;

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
}
