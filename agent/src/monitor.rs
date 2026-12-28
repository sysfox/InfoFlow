use crate::protocol::{Envelope, MonitorResultPayload, MonitorSpec};
use chrono::Utc;
use std::collections::HashMap;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::net::TcpStream;
use tokio::sync::{mpsc, RwLock};
use tokio::time::timeout;

pub struct MonitorRunner {
    specs: Arc<RwLock<Vec<MonitorSpec>>>,
    last_checked: Arc<RwLock<HashMap<String, Instant>>>,
    out_tx: mpsc::Sender<Envelope>,
}

impl MonitorRunner {
    pub fn new(out_tx: mpsc::Sender<Envelope>) -> Self {
        Self {
            specs: Arc::new(RwLock::new(Vec::new())),
            last_checked: Arc::new(RwLock::new(HashMap::new())),
            out_tx,
        }
    }

    pub async fn sync(&self, new_specs: Vec<MonitorSpec>) {
        let mut g = self.specs.write().await;
        *g = new_specs;
    }

    pub async fn run_loop(&self) {
        let client = reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::limited(5))
            .build()
            .unwrap_or_default();

        let mut ticker = tokio::time::interval(Duration::from_secs(5));
        loop {
            ticker.tick().await;
            let specs = self.specs.read().await.clone();
            if specs.is_empty() {
                continue;
            }
            let now = Instant::now();
            for sp in specs {
                let due = {
                    let lc = self.last_checked.read().await;
                    lc.get(&sp.id)
                        .map(|t| now.duration_since(*t) >= Duration::from_secs(sp.interval_sec.max(5)))
                        .unwrap_or(true)
                };
                if !due {
                    continue;
                }
                {
                    let mut lc = self.last_checked.write().await;
                    lc.insert(sp.id.clone(), now);
                }

                let res = probe_once(&client, &sp).await;
                let env = Envelope {
                    msg_type: "monitor_result".to_string(),
                    id: None,
                    payload: serde_json::to_value(res).ok(),
                };
                let _ = self.out_tx.send(env).await;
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
                (ok, code, if ok { String::new() } else { format!("HTTP {}", code) })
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
