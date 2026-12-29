use crate::telemetry;
use serde::{Deserialize, Serialize};
use std::collections::HashSet;
use std::fs;
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

#[derive(Debug, Clone)]
pub struct GcPolicy {
    pub retention_days: u64,
    pub high_watermark_pct: f64,
    /// Optional override for testing disk usage percentage deterministically.
    pub override_disk_usage_pct: Option<f64>,
    /// Optional target maximum total bytes across finished job dirs (for deterministic quota tests).
    pub max_total_finished_bytes: Option<u64>,
}

impl GcPolicy {
    pub fn from_config(retention_days: i32, high_watermark_pct: i32) -> Self {
        Self {
            retention_days: retention_days.max(1) as u64,
            high_watermark_pct: high_watermark_pct.clamp(10, 99) as f64,
            override_disk_usage_pct: None,
            max_total_finished_bytes: None,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct GcReport {
    pub purged_job_ids: Vec<String>,
    pub purged_bundle_ids: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub disk_free_bytes: Option<i64>,
}

struct FinishedJobDir {
    job_id: String,
    path: PathBuf,
    finished_at: SystemTime,
    size_bytes: u64,
}

fn dir_size_bytes(path: &Path) -> u64 {
    let mut total: u64 = 0;
    let Ok(rd) = fs::read_dir(path) else {
        return 0;
    };
    for entry in rd.flatten() {
        let p = entry.path();
        let Ok(meta) = fs::symlink_metadata(&p) else {
            continue;
        };
        if meta.file_type().is_symlink() {
            continue;
        }
        if meta.is_dir() {
            total = total.saturating_add(dir_size_bytes(&p));
        } else {
            total = total.saturating_add(meta.len());
        }
    }
    total
}

fn job_dir_mtime(path: &Path) -> SystemTime {
    let log_path = path.join("logs").join("output.log");
    fs::metadata(&log_path)
        .and_then(|m| m.modified())
        .or_else(|_| fs::metadata(path).and_then(|m| m.modified()))
        .unwrap_or(SystemTime::UNIX_EPOCH)
}

pub fn run_gc_pass(
    data_root: &Path,
    policy: &GcPolicy,
    active_job_ids: &HashSet<String>,
) -> GcReport {
    let mut report = GcReport::default();
    let ws_base = data_root.join("workspaces");
    let Ok(ws_entries) = fs::read_dir(&ws_base) else {
        let (free, _) = telemetry::disk_space(data_root);
        report.disk_free_bytes = Some(free as i64);
        return report;
    };

    let now = SystemTime::now();
    let cutoff = Duration::from_secs(policy.retention_days.saturating_mul(86_400));
    let mut candidates: Vec<FinishedJobDir> = Vec::new();
    let mut total_finished_bytes: u64 = 0;

    for ws_entry in ws_entries.flatten() {
        let jobs_dir = ws_entry.path().join("jobs");
        let Ok(job_entries) = fs::read_dir(&jobs_dir) else {
            continue;
        };
        for job_entry in job_entries.flatten() {
            let path = job_entry.path();
            if !path.is_dir() {
                continue;
            }
            let job_id = job_entry.file_name().to_string_lossy().into_owned();
            // Never delete active job dirs (queued/preparing/running/cancelling).
            if active_job_ids.contains(&job_id) {
                continue;
            }
            let finished_at = job_dir_mtime(&path);
            let age = now.duration_since(finished_at).unwrap_or(Duration::ZERO);
            if age >= cutoff {
                if fs::remove_dir_all(&path).is_ok() {
                    report.purged_job_ids.push(job_id);
                }
                continue;
            }
            let size_bytes = dir_size_bytes(&path);
            total_finished_bytes = total_finished_bytes.saturating_add(size_bytes);
            candidates.push(FinishedJobDir {
                job_id,
                path,
                finished_at,
                size_bytes,
            });
        }
    }

    // Oldest finished first.
    candidates.sort_by_key(|c| c.finished_at);

    // Quota / high-watermark eviction down to watermark - 5%.
    let mut usage_pct = policy
        .override_disk_usage_pct
        .unwrap_or_else(|| telemetry::disk_usage_percent(data_root));
    let low_watermark = (policy.high_watermark_pct - 5.0).max(0.0);

    for cand in candidates {
        let over_quota = policy
            .max_total_finished_bytes
            .map(|cap| total_finished_bytes > cap)
            .unwrap_or(false);
        let over_watermark = usage_pct >= policy.high_watermark_pct
            || (!report.purged_job_ids.is_empty() && usage_pct > low_watermark && policy.override_disk_usage_pct.is_none());

        if !over_quota && !over_watermark {
            break;
        }
        if fs::remove_dir_all(&cand.path).is_ok() {
            total_finished_bytes = total_finished_bytes.saturating_sub(cand.size_bytes);
            report.purged_job_ids.push(cand.job_id);
        }
        if policy.override_disk_usage_pct.is_none() {
            usage_pct = telemetry::disk_usage_percent(data_root);
        }
    }

    let (free, _) = telemetry::disk_space(data_root);
    report.disk_free_bytes = Some(free as i64);
    report
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;

    #[test]
    fn never_deletes_active_jobs_and_evicts_oldest_finished() {
        let root = std::env::temp_dir().join(format!("infoflow-gc-{}", uuid::Uuid::new_v4()));
        let jobs = root.join("workspaces").join("ws-1").join("jobs");
        let active_dir = jobs.join("job-active");
        let old_dir = jobs.join("job-old");
        let mid_dir = jobs.join("job-mid");
        let new_dir = jobs.join("job-new");

        for d in [&active_dir, &old_dir, &mid_dir, &new_dir] {
            fs::create_dir_all(d.join("outputs")).unwrap();
            let mut f = fs::File::create(d.join("outputs").join("data.bin")).unwrap();
            f.write_all(&vec![b'x'; 2048]).unwrap();
        }

        // Force deterministic ordering by sleeping briefly between touching log files.
        for (d, payload) in [(&old_dir, b"1"), (&mid_dir, b"2"), (&new_dir, b"3")] {
            fs::create_dir_all(d.join("logs")).unwrap();
            fs::write(d.join("logs").join("output.log"), payload).unwrap();
            std::thread::sleep(Duration::from_millis(30));
        }

        let mut active = HashSet::new();
        active.insert("job-active".to_string());

        let policy = GcPolicy {
            retention_days: 30,
            high_watermark_pct: 99.0,
            override_disk_usage_pct: Some(50.0),
            max_total_finished_bytes: Some(2500),
        };
        let report = run_gc_pass(&root, &policy, &active);

        assert!(active_dir.exists(), "active job dir must never be deleted");
        assert!(!old_dir.exists(), "oldest finished job should be evicted");
        assert!(report.purged_job_ids.contains(&"job-old".to_string()));
        assert!(!report.purged_job_ids.contains(&"job-active".to_string()));
        assert!(new_dir.exists(), "newest finished job should survive under quota");

        let _ = fs::remove_dir_all(&root);
    }
}
