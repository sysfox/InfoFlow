use crate::protocol::{Envelope, MonitorResultPayload, MonitorSpec};
use chrono::Utc;
use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::net::TcpStream;
use tokio::sync::{mpsc, Mutex, RwLock, Semaphore};
use tokio::task::JoinSet;
use tokio::time::timeout;

const MAX_CONCURRENT_PROBES: usize = 16;

struct InFlightGuard {
    in_flight: Arc<Mutex<HashSet<String>>>,
    id: String,
}

impl Drop for InFlightGuard {
    fn drop(&mut self) {
        if let Ok(mut g) = self.in_flight.try_lock() {
            g.remove(&self.id);
        } else {
            // Fall back to async cleanup if lock is momentarily contended.
            let in_flight = self.in_flight.clone();
            let id = self.id.clone();
            if let Ok(h) = tokio::runtime::Handle::try_current() {
                h.spawn(async move {
                    in_flight.lock().await.remove(&id);
                });
            }
        }
    }
}

pub struct MonitorRunner {
    specs: Arc<RwLock<Vec<MonitorSpec>>>,
    last_checked: Arc<RwLock<HashMap<String, Instant>>>,
    in_flight: Arc<Mutex<HashSet<String>>>,
    sem: Arc<Semaphore>,
    out_tx: mpsc::Sender<Envelope>,
}

impl MonitorRunner {
    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        Self {
            specs: Arc::new(RwLock::new(Vec::new())),
            last_checked: Arc::new(RwLock::new(HashMap::new())),
            in_flight: Arc::new(Mutex::new(HashSet::new())),
            sem: Arc::new(Semaphore::new(MAX_CONCURRENT_PROBES)),
            out_tx,
        }
    }

    pub async fn sync(&self, new_specs: Vec<MonitorSpec>) {
        let active_ids: HashSet<String> = new_specs.iter().map(|s| s.id.clone()).collect();
        {
            let mut g = self.specs.write().await;
            *g = new_specs;
        }
        {
            let mut lc = self.last_checked.write().await;
            lc.retain(|id, _| active_ids.contains(id));
        }
    }

    pub async fn run_loop(&self) {
        let client = reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::limited(5))
            .build()
            .unwrap_or_default();

        let mut ticker = tokio::time::interval(Duration::from_secs(5));
        ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        let mut join_set: JoinSet<()> = JoinSet::new();

        loop {
            ticker.tick().await;
            while join_set.try_join_next().is_some() {}

            let specs = self.specs.read().await.clone();
            if specs.is_empty() {
                continue;
            }
            for sp in specs {
                let now = Instant::now();
                let due = {
                    let lc = self.last_checked.read().await;
                    lc.get(&sp.id)
                        .map(|t| {
                            now.duration_since(*t) >= Duration::from_secs(sp.interval_sec.max(5))
                        })
                        .unwrap_or(true)
                };
                if !due {
                    continue;
                }

                // Deduplicate in-flight probes per monitor ID so slow targets never pile up.
                {
                    let mut inflight = self.in_flight.lock().await;
                    if !inflight.insert(sp.id.clone()) {
                        continue;
                    }
                }
                {
                    let mut lc = self.last_checked.write().await;
                    lc.insert(sp.id.clone(), now);
                }

                let guard = InFlightGuard {
                    in_flight: self.in_flight.clone(),
                    id: sp.id.clone(),
                };
                let sem = self.sem.clone();
                let client = client.clone();
                let out_tx = self.out_tx.clone();
                let last_checked = self.last_checked.clone();

                join_set.spawn(async move {
                    let _guard = guard;
                    let Ok(_permit) = sem.acquire_owned().await else {
                        return;
                    };
                    // Refresh timestamp when the probe actually begins, unless removed by sync().
                    {
                        let mut lc = last_checked.write().await;
                        if let Some(ts) = lc.get_mut(&sp.id) {
                            *ts = Instant::now();
                        } else {
                            return;
                        }
                    }
                    let res = probe_once(&client, &sp).await;
                    let env = Envelope {
                        msg_type: "monitor_result".to_string(),
                        id: None,
                        payload: serde_json::to_value(res).ok(),
                    };
                    let _ = out_tx.send(env).await;
                });
            }
        }
    }
}

async fn probe_once(client: &reqwest::Client, sp: &MonitorSpec) -> MonitorResultPayload {
    let dur = Duration::from_secs(sp.timeout_sec.clamp(1, 60));
    let started = Instant::now();

    let (success, status_code, error_msg) = match sp.monitor_type.as_str() {
        "tcp" => match timeout(dur, TcpStream::connect(&sp.target)).await {
            Ok(Ok(_stream)) => (true, 0, String::new()),
            Ok(Err(e)) => (false, 0, e.to_string()),
            Err(_) => (false, 0, "TCP connect timeout".to_string()),
        },
        "http" => match timeout(dur, client.get(&sp.target).send()).await {
            Ok(Ok(resp)) => {
                let code = resp.status().as_u16() as i32;
                let ok = code >= 200 && code < 400;
                (
                    ok,
                    code,
                    if ok {
                        String::new()
                    } else {
                        format!("HTTP {}", code)
                    },
                )
            }
            Ok(Err(e)) => (false, 0, e.to_string()),
            Err(_) => (false, 0, "HTTP request timeout".to_string()),
        },
        other => (false, 0, format!("unsupported monitor type: {}", other)),
    };

    MonitorResultPayload {
        monitor_id: sp.id.clone(),
        success,
        latency_ms: started.elapsed().as_millis() as i32,
        status_code,
        error_msg,
        checked_at: Utc::now(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn spec(id: &str) -> MonitorSpec {
        MonitorSpec {
            id: id.to_string(),
            name: format!("mon-{}", id),
            monitor_type: "tcp".to_string(),
            target: "127.0.0.1:80".to_string(),
            interval_sec: 10,
            timeout_sec: 3,
        }
    }

    #[tokio::test]
    async fn test_sync_prunes_deleted_last_checked_entries() {
        let (tx, _rx) = mpsc::channel(8);
        let runner = MonitorRunner::new(tx);
        {
            let mut lc = runner.last_checked.write().await;
            lc.insert("m1".to_string(), Instant::now());
            lc.insert("m2".to_string(), Instant::now());
            lc.insert("m3".to_string(), Instant::now());
        }

        runner.sync(vec![spec("m2")]).await;
        {
            let lc = runner.last_checked.read().await;
            assert_eq!(lc.len(), 1);
            assert!(lc.contains_key("m2"));
            assert!(!lc.contains_key("m1"));
            assert!(!lc.contains_key("m3"));
        }

        runner.sync(vec![]).await;
        assert!(runner.last_checked.read().await.is_empty());
    }
}
