use crate::protocol::{Envelope, MonitorResultPayload, MonitorSpec};
use chrono::Utc;
use std::collections::{HashMap, HashSet};
use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::net::{lookup_host, TcpStream};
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
                    let res = probe_once(&sp).await;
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

pub fn is_blocked_probe_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            if v4.is_loopback()
                || v4.is_private()
                || v4.is_link_local()
                || v4.is_unspecified()
                || v4.is_broadcast()
                || v4.is_multicast()
            {
                return true;
            }
            let o = v4.octets();
            // CGNAT 100.64.0.0/10 (includes Alibaba IMDS 100.100.100.200)
            let is_cgnat = o[0] == 100 && (o[1] & 0xC0) == 64;
            // Benchmarking 198.18.0.0/15
            let is_bench = o[0] == 198 && (o[1] == 18 || o[1] == 19);
            // TEST-NET-1/2/3 & Reserved 240.0.0.0/4
            let is_doc = (o[0] == 192 && o[1] == 0 && o[2] == 2)
                || (o[0] == 198 && o[1] == 51 && o[2] == 100)
                || (o[0] == 203 && o[1] == 0 && o[2] == 113);
            let is_reserved = o[0] >= 240;
            is_cgnat || is_bench || is_doc || is_reserved
        }
        IpAddr::V6(v6) => {
            if let Some(v4) = v6.to_ipv4_mapped() {
                return is_blocked_probe_ip(IpAddr::V4(v4));
            }
            let s = v6.segments();
            let is_ula = (s[0] & 0xfe00) == 0xfc00;
            let is_link_local = (s[0] & 0xffc0) == 0xfe80;
            let is_doc = s[0] == 0x2001 && s[1] == 0x0db8;
            let is_nat64 = s[0] == 0x0064
                && s[1] == 0xff9b
                && ((s[2] == 0 && s[3] == 0 && s[4] == 0 && s[5] == 0) || s[2] == 1);
            v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || is_ula
                || is_link_local
                || is_doc
                || is_nat64
        }
    }
}

fn is_blocked_probe_hostname(host: &str) -> bool {
    let h = host.trim().trim_end_matches('.').to_ascii_lowercase();
    h == "localhost"
        || h.ends_with(".localhost")
        || h == "metadata.google.internal"
        || h == "metadata.goog"
}

fn parse_tcp_target(target: &str) -> Result<(String, u16), String> {
    let trimmed = target.trim();
    if let Some(rest) = trimmed.strip_prefix('[') {
        let (host, after) = rest
            .split_once(']')
            .ok_or_else(|| "invalid IPv6 TCP target".to_string())?;
        let port_str = after
            .strip_prefix(':')
            .ok_or_else(|| "TCP target must include :port".to_string())?;
        let port: u16 = port_str
            .parse()
            .map_err(|_| "invalid TCP port".to_string())?;
        if host.is_empty() || port == 0 {
            return Err("invalid TCP host or port".into());
        }
        return Ok((host.to_string(), port));
    }
    let (host, port_str) = trimmed
        .rsplit_once(':')
        .ok_or_else(|| "TCP target must include :port".to_string())?;
    let port: u16 = port_str
        .parse()
        .map_err(|_| "invalid TCP port".to_string())?;
    if host.is_empty() || port == 0 {
        return Err("invalid TCP host or port".into());
    }
    Ok((host.to_string(), port))
}

async fn resolve_and_validate_target(host: &str, port: u16) -> Result<SocketAddr, String> {
    if is_blocked_probe_hostname(host) {
        return Err("probe target host is blocked".into());
    }
    if let Ok(ip) = host.parse::<IpAddr>() {
        if is_blocked_probe_ip(ip) {
            return Err("probe target IP is blocked".into());
        }
        return Ok(SocketAddr::new(ip, port));
    }
    let addrs: Vec<SocketAddr> = lookup_host((host, port))
        .await
        .map_err(|e| format!("DNS resolution failed: {e}"))?
        .collect();
    if addrs.is_empty() {
        return Err("DNS resolution returned no addresses".into());
    }
    for addr in &addrs {
        if is_blocked_probe_ip(addr.ip()) {
            return Err("probe target resolves to blocked IP".into());
        }
    }
    Ok(addrs[0])
}

async fn probe_once(sp: &MonitorSpec) -> MonitorResultPayload {
    let dur = Duration::from_secs(sp.timeout_sec.clamp(1, 60));
    let started = Instant::now();

    let (success, status_code, error_msg) = match sp.monitor_type.as_str() {
        "tcp" => match parse_tcp_target(&sp.target) {
            Err(e) => (false, 0, e),
            Ok((host, port)) => match timeout(dur, async {
                let addr = resolve_and_validate_target(&host, port).await?;
                TcpStream::connect(addr)
                    .await
                    .map_err(|e| e.to_string())
            })
            .await
            {
                Ok(Ok(_stream)) => (true, 0, String::new()),
                Ok(Err(e)) => (false, 0, e),
                Err(_) => (false, 0, "TCP connect timeout".to_string()),
            },
        },
        "http" => match reqwest::Url::parse(sp.target.trim()) {
            Err(e) => (false, 0, format!("invalid HTTP target URL: {e}")),
            Ok(parsed) => {
                if !matches!(parsed.scheme(), "http" | "https") {
                    (false, 0, format!("unsupported URL scheme: {}", parsed.scheme()))
                } else if !parsed.username().is_empty() || parsed.password().is_some() {
                    (false, 0, "HTTP probe URL must not contain userinfo".into())
                } else if let (Some(host_str), Some(port)) =
                    (parsed.host_str(), parsed.port_or_known_default())
                {
                    let host = host_str.trim_matches(['[', ']']).to_string();
                    match timeout(dur, async {
                        let addr = resolve_and_validate_target(&host, port).await?;
                        // Pin resolved IP and disable redirects to prevent DNS rebinding and 302 SSRF.
                        let mut builder = reqwest::Client::builder()
                            .redirect(reqwest::redirect::Policy::none())
                            .timeout(dur);
                        if host.parse::<IpAddr>().is_err() {
                            builder = builder.resolve(&host, addr);
                        }
                        let client = builder
                            .build()
                            .map_err(|e| format!("failed to build HTTP client: {e}"))?;
                        client
                            .get(parsed.clone())
                            .send()
                            .await
                            .map_err(|e| e.to_string())
                    })
                    .await
                    {
                        Ok(Ok(resp)) => {
                            let code = resp.status().as_u16() as i32;
                            let ok = (200..400).contains(&code);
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
                        Ok(Err(e)) => (false, 0, e),
                        Err(_) => (false, 0, "HTTP request timeout".to_string()),
                    }
                } else {
                    (false, 0, "HTTP probe URL missing host or port".into())
                }
            }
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

    #[test]
    fn test_is_blocked_probe_ip_and_parse_tcp_target() {
        for blocked in [
            "127.0.0.1",
            "10.0.0.1",
            "172.16.0.1",
            "192.168.1.1",
            "169.254.169.254",
            "100.64.0.1",
            "100.100.100.200",
            "0.0.0.0",
            "::1",
            "::ffff:169.254.169.254",
            "fe80::1",
            "fc00::1",
            "64:ff9b::169.254.169.254",
        ] {
            let ip: IpAddr = blocked.parse().unwrap();
            assert!(is_blocked_probe_ip(ip), "expected {blocked} to be blocked");
        }
        for allowed in ["93.184.216.34", "1.1.1.1", "2606:2800:220:1:248:1893:25c8:1946"] {
            let ip: IpAddr = allowed.parse().unwrap();
            assert!(!is_blocked_probe_ip(ip), "expected {allowed} to be allowed");
        }
        assert_eq!(parse_tcp_target("example.com:443").unwrap(), ("example.com".into(), 443));
        assert_eq!(parse_tcp_target("[2606:2800:220:1:248:1893:25c8:1946]:80").unwrap().1, 80);
        assert!(parse_tcp_target("example.com").is_err());
        assert!(parse_tcp_target("example.com:0").is_err());
    }

    #[tokio::test]
    async fn test_probe_once_blocks_loopback_and_imds() {
        let mut s = spec("ssrf-tcp");
        s.target = "127.0.0.1:80".into();
        let res = probe_once(&s).await;
        assert!(!res.success);
        assert!(res.error_msg.contains("blocked"));

        s.monitor_type = "http".into();
        s.target = "http://169.254.169.254/latest/meta-data".into();
        let res = probe_once(&s).await;
        assert!(!res.success);
        assert!(res.error_msg.contains("blocked"));
    }
}
