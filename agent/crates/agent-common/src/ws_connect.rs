use socket2::{SockRef, TcpKeepalive};
use std::collections::HashSet;
use std::future::Future;
use std::net::{IpAddr, SocketAddr};
use std::time::Duration;
use tokio::net::TcpStream;
use tokio::task::JoinSet;
use tokio::time::Instant;
use tokio_tungstenite::tungstenite::handshake::client::{Request, Response};
use tokio_tungstenite::tungstenite::http::Uri;
use tokio_tungstenite::tungstenite::Error as WsError;
use tokio_tungstenite::{MaybeTlsStream, WebSocketStream};

pub const HAPPY_EYEBALLS_DELAY: Duration = Duration::from_millis(250);
const TCP_KEEPALIVE_TIME: Duration = Duration::from_secs(30);
const TCP_KEEPALIVE_INTERVAL: Duration = Duration::from_secs(10);

/// Extracts `(host, port)` from a `ws://`, `wss://`, `http://`, or `https://` URI.
/// Bracketed IPv6 literals such as `[::1]` are returned unbracketed.
pub fn parse_ws_host_port(uri: &Uri) -> Result<(String, u16), String> {
    let scheme = uri
        .scheme_str()
        .map(|s| s.to_ascii_lowercase())
        .ok_or_else(|| format!("missing URI scheme: {}", uri))?;
    let default_port = match scheme.as_str() {
        "wss" | "https" => 443,
        "ws" | "http" => 80,
        other => return Err(format!("unsupported WebSocket URI scheme: {}", other)),
    };
    let raw_host = uri
        .host()
        .ok_or_else(|| format!("missing host in WebSocket URI: {}", uri))?;
    let host = raw_host
        .strip_prefix('[')
        .and_then(|h| h.strip_suffix(']'))
        .unwrap_or(raw_host)
        .to_string();
    if host.is_empty() {
        return Err(format!("empty host in WebSocket URI: {}", uri));
    }
    let port = uri.port_u16().unwrap_or(default_port);
    Ok((host, port))
}

/// Deduplicates socket addresses and interleaves IPv4/IPv6 families starting with
/// the family of the first address (RFC 8305 style), so a stalled IPv6 address is
/// immediately followed by an IPv4 candidate.
pub fn interleave_addrs(addrs: Vec<SocketAddr>) -> Vec<SocketAddr> {
    let mut seen = HashSet::with_capacity(addrs.len());
    let mut first_is_v6 = None;
    let mut v6 = Vec::new();
    let mut v4 = Vec::new();

    for addr in addrs {
        if !seen.insert(addr) {
            continue;
        }
        if first_is_v6.is_none() {
            first_is_v6 = Some(addr.is_ipv6());
        }
        if addr.is_ipv6() {
            v6.push(addr);
        } else {
            v4.push(addr);
        }
    }

    let (primary, secondary) = if first_is_v6.unwrap_or(false) {
        (v6, v4)
    } else {
        (v4, v6)
    };

    let mut out = Vec::with_capacity(primary.len() + secondary.len());
    let mut p_iter = primary.into_iter();
    let mut s_iter = secondary.into_iter();
    loop {
        match (p_iter.next(), s_iter.next()) {
            (Some(p), Some(s)) => {
                out.push(p);
                out.push(s);
            }
            (Some(p), None) => out.push(p),
            (None, Some(s)) => out.push(s),
            (None, None) => break,
        }
    }
    out
}

fn format_addr_list(addrs: &[SocketAddr]) -> String {
    addrs
        .iter()
        .map(ToString::to_string)
        .collect::<Vec<_>>()
        .join(", ")
}

fn configure_tcp_stream(stream: &TcpStream) {
    let _ = stream.set_nodelay(true);
    let keepalive = TcpKeepalive::new()
        .with_time(TCP_KEEPALIVE_TIME)
        .with_interval(TCP_KEEPALIVE_INTERVAL);
    let _ = SockRef::from(stream).set_tcp_keepalive(&keepalive);
}

async fn race_connect_with_dialer<T, F, Fut>(
    addrs: &[SocketAddr],
    total_timeout: Duration,
    stagger: Duration,
    dial: F,
) -> Result<(SocketAddr, T), String>
where
    T: Send + 'static,
    F: Fn(SocketAddr) -> Fut,
    Fut: Future<Output = Result<T, String>> + Send + 'static,
{
    if addrs.is_empty() {
        return Err("no resolved addresses to connect".to_string());
    }

    let deadline = Instant::now() + total_timeout;
    let mut join_set: JoinSet<Result<(SocketAddr, T), (SocketAddr, String)>> = JoinSet::new();
    let mut next_idx = 0usize;
    let mut last_err: Option<String> = None;

    let first_addr = addrs[next_idx];
    next_idx += 1;
    let fut = dial(first_addr);
    join_set.spawn(async move {
        match fut.await {
            Ok(val) => Ok((first_addr, val)),
            Err(e) => Err((first_addr, e)),
        }
    });

    while next_idx < addrs.len() {
        let now = Instant::now();
        if now >= deadline {
            join_set.abort_all();
            return Err(format!(
                "TCP connect timed out (tried: {})",
                format_addr_list(&addrs[..next_idx])
            ));
        }
        let wait = stagger.min(deadline.saturating_duration_since(now));
        match tokio::time::timeout(wait, join_set.join_next()).await {
            Ok(Some(Ok(Ok((addr, val))))) => {
                join_set.abort_all();
                return Ok((addr, val));
            }
            Ok(Some(Ok(Err((addr, e))))) => {
                last_err = Some(format!("{}: {}", addr, e));
                // Immediate failover to the next address without waiting out the stagger delay.
                let next_addr = addrs[next_idx];
                next_idx += 1;
                let fut = dial(next_addr);
                join_set.spawn(async move {
                    match fut.await {
                        Ok(val) => Ok((next_addr, val)),
                        Err(e) => Err((next_addr, e)),
                    }
                });
            }
            Ok(Some(Err(join_err))) => {
                last_err = Some(format!("connect task failed: {}", join_err));
                let next_addr = addrs[next_idx];
                next_idx += 1;
                let fut = dial(next_addr);
                join_set.spawn(async move {
                    match fut.await {
                        Ok(val) => Ok((next_addr, val)),
                        Err(e) => Err((next_addr, e)),
                    }
                });
            }
            Ok(None) | Err(_) => {
                let next_addr = addrs[next_idx];
                next_idx += 1;
                let fut = dial(next_addr);
                join_set.spawn(async move {
                    match fut.await {
                        Ok(val) => Ok((next_addr, val)),
                        Err(e) => Err((next_addr, e)),
                    }
                });
            }
        }
    }

    loop {
        let now = Instant::now();
        if now >= deadline {
            join_set.abort_all();
            return Err(format!(
                "TCP connect timed out (tried: {})",
                format_addr_list(addrs)
            ));
        }
        let remaining = deadline.saturating_duration_since(now);
        match tokio::time::timeout(remaining, join_set.join_next()).await {
            Ok(Some(Ok(Ok((addr, val))))) => {
                join_set.abort_all();
                return Ok((addr, val));
            }
            Ok(Some(Ok(Err((addr, e))))) => {
                last_err = Some(format!("{}: {}", addr, e));
            }
            Ok(Some(Err(join_err))) => {
                last_err = Some(format!("connect task failed: {}", join_err));
            }
            Ok(None) => {
                return Err(last_err.unwrap_or_else(|| {
                    format!("failed to connect to any address ({})", format_addr_list(addrs))
                }));
            }
            Err(_) => {
                join_set.abort_all();
                return Err(format!(
                    "TCP connect timed out (tried: {})",
                    format_addr_list(addrs)
                ));
            }
        }
    }
}

/// Connects to the first reachable address using RFC 8305 staggered racing (250ms delay).
pub async fn connect_tcp_happy_eyeballs(
    addrs: &[SocketAddr],
    total_timeout: Duration,
) -> Result<(SocketAddr, TcpStream), String> {
    let (peer, stream) = race_connect_with_dialer(
        addrs,
        total_timeout,
        HAPPY_EYEBALLS_DELAY,
        |addr| async move {
            TcpStream::connect(addr)
                .await
                .map_err(|e| e.to_string())
        },
    )
    .await?;
    configure_tcp_stream(&stream);
    Ok((peer, stream))
}

async fn resolve_ws_addrs(
    host: &str,
    port: u16,
    timeout: Duration,
) -> Result<Vec<SocketAddr>, String> {
    if let Ok(ip) = host.parse::<IpAddr>() {
        return Ok(vec![SocketAddr::new(ip, port)]);
    }
    let resolved = tokio::time::timeout(timeout, tokio::net::lookup_host((host, port)))
        .await
        .map_err(|_| format!("WebSocket connect timed out during DNS lookup for {}", host))?
        .map_err(|e| format!("WebSocket connect error: DNS lookup failed for {}: {}", host, e))?;
    let ordered = interleave_addrs(resolved.collect());
    if ordered.is_empty() {
        return Err(format!(
            "WebSocket connect error: DNS lookup returned no addresses for {}:{}",
            host, port
        ));
    }
    Ok(ordered)
}

async fn dial_and_handshake(
    req: Request,
    addrs: &[SocketAddr],
    timeout: Duration,
) -> Result<(SocketAddr, WebSocketStream<MaybeTlsStream<TcpStream>>, Response), (bool, bool, String)> {
    // Error tuple: (is_http_error, peer_was_ipv6, formatted_message)
    let deadline = Instant::now() + timeout;
    let remaining = deadline.saturating_duration_since(Instant::now());
    let (peer, stream) = connect_tcp_happy_eyeballs(addrs, remaining)
        .await
        .map_err(|e| {
            let msg = if e.contains("timed out") {
                format!("WebSocket connect timed out: {}", e)
            } else {
                format!("WebSocket connect error: {}", e)
            };
            (false, false, msg)
        })?;

    let remaining = deadline.saturating_duration_since(Instant::now());
    if remaining.is_zero() {
        return Err((
            false,
            peer.is_ipv6(),
            format!(
                "WebSocket connect timed out during TLS/WS handshake with {}",
                peer
            ),
        ));
    }

    match tokio::time::timeout(remaining, tokio_tungstenite::client_async_tls(req, stream)).await {
        Ok(Ok((ws_stream, resp))) => Ok((peer, ws_stream, resp)),
        Ok(Err(WsError::Http(resp))) => Err((
            true,
            peer.is_ipv6(),
            format!("WebSocket connect error: {}", WsError::Http(resp)),
        )),
        Ok(Err(e)) => Err((
            false,
            peer.is_ipv6(),
            format!("WebSocket connect error ({}): {}", peer, e),
        )),
        Err(_) => Err((
            false,
            peer.is_ipv6(),
            format!(
                "WebSocket connect timed out during TLS/WS handshake with {}",
                peer
            ),
        )),
    }
}

/// Connects a WebSocket client using RFC 8305 Happy Eyeballs (IPv4/IPv6 staggered racing)
/// and retries IPv4 once if TLS/WS handshake fails or stalls over an IPv6 peer (e.g. PMTUD
/// or IPv6 blackhole). HTTP handshake rejections (e.g. 401/403) are returned immediately.
pub async fn connect_ws_happy_eyeballs(
    req: Request,
    connect_timeout: Duration,
) -> Result<(WebSocketStream<MaybeTlsStream<TcpStream>>, Response), String> {
    let deadline = Instant::now() + connect_timeout;
    let (host, port) = parse_ws_host_port(req.uri())
        .map_err(|e| format!("WebSocket connect error: {}", e))?;

    let remaining = deadline.saturating_duration_since(Instant::now());
    let ordered = resolve_ws_addrs(&host, port, remaining).await?;

    let remaining = deadline.saturating_duration_since(Instant::now());
    if remaining.is_zero() {
        return Err(format!(
            "WebSocket connect timed out after DNS lookup for {}",
            host
        ));
    }

    match dial_and_handshake(req.clone(), &ordered, remaining).await {
        Ok((_peer, ws_stream, resp)) => Ok((ws_stream, resp)),
        Err((true, _, msg)) => Err(msg),
        Err((false, true, v6_err)) => {
            let v4_addrs: Vec<SocketAddr> =
                ordered.into_iter().filter(|a| a.is_ipv4()).collect();
            if v4_addrs.is_empty() {
                return Err(v6_err);
            }
            match dial_and_handshake(req, &v4_addrs, connect_timeout).await {
                Ok((_peer, ws_stream, resp)) => Ok((ws_stream, resp)),
                Err((_, _, v4_err)) => Err(format!("{} (IPv4 fallback failed: {})", v6_err, v4_err)),
            }
        }
        Err((false, false, msg)) => Err(msg),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::{Ipv4Addr, Ipv6Addr};
    use tokio::net::TcpListener;
    use tokio_tungstenite::tungstenite::client::IntoClientRequest;
    use tokio_tungstenite::tungstenite::handshake::server::{
        ErrorResponse, Request as ServerRequest, Response as ServerResponse,
    };
    use tokio_tungstenite::tungstenite::http::{Response as HttpResponse, StatusCode};

    #[test]
    fn interleave_addrs_alternates_families_and_deduplicates() {
        let v6_1 = SocketAddr::new(IpAddr::V6(Ipv6Addr::new(0x2001, 0xdb8, 0, 0, 0, 0, 0, 1)), 443);
        let v6_2 = SocketAddr::new(IpAddr::V6(Ipv6Addr::new(0x2001, 0xdb8, 0, 0, 0, 0, 0, 2)), 443);
        let v6_3 = SocketAddr::new(IpAddr::V6(Ipv6Addr::new(0x2001, 0xdb8, 0, 0, 0, 0, 0, 3)), 443);
        let v4_1 = SocketAddr::new(IpAddr::V4(Ipv4Addr::new(192, 0, 2, 1)), 443);
        let v4_2 = SocketAddr::new(IpAddr::V4(Ipv4Addr::new(192, 0, 2, 2)), 443);

        let result = interleave_addrs(vec![v6_1, v6_2, v6_1, v6_3, v4_1, v4_2, v4_1]);
        assert_eq!(result, vec![v6_1, v4_1, v6_2, v4_2, v6_3]);

        let v4_first = interleave_addrs(vec![v4_1, v4_2, v6_1]);
        assert_eq!(v4_first, vec![v4_1, v6_1, v4_2]);

        assert!(interleave_addrs(vec![]).is_empty());
    }

    #[test]
    fn parse_ws_host_port_handles_schemes_ports_and_ipv6_literals() {
        assert_eq!(
            parse_ws_host_port(&"wss://panel.example.com/api/v1/agent/ws".parse().unwrap()).unwrap(),
            ("panel.example.com".to_string(), 443)
        );
        assert_eq!(
            parse_ws_host_port(&"ws://panel.example.com/api/v1/agent/ws".parse().unwrap()).unwrap(),
            ("panel.example.com".to_string(), 80)
        );
        assert_eq!(
            parse_ws_host_port(&"wss://panel.example.com:8443/ws".parse().unwrap()).unwrap(),
            ("panel.example.com".to_string(), 8443)
        );
        assert_eq!(
            parse_ws_host_port(&"ws://[::1]:18080/api/v1/agent/ws".parse().unwrap()).unwrap(),
            ("::1".to_string(), 18080)
        );
        assert_eq!(
            parse_ws_host_port(&"wss://[2001:db8::1]/ws".parse().unwrap()).unwrap(),
            ("2001:db8::1".to_string(), 443)
        );
        assert!(parse_ws_host_port(&"ftp://example.com/ws".parse().unwrap()).is_err());
        assert!(parse_ws_host_port(&"/relative/ws".parse().unwrap()).is_err());
    }

    #[tokio::test]
    async fn happy_eyeballs_races_past_stalled_first_address() {
        let bad_v6 = SocketAddr::new(IpAddr::V6(Ipv6Addr::LOCALHOST), 9001);
        let good_v4 = SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 9002);

        let start = Instant::now();
        let (winner, val) = race_connect_with_dialer(
            &[bad_v6, good_v4],
            Duration::from_secs(5),
            Duration::from_millis(250),
            move |addr| async move {
                if addr == bad_v6 {
                    std::future::pending::<Result<&'static str, String>>().await
                } else {
                    Ok("connected")
                }
            },
        )
        .await
        .expect("should fall back to good_v4");
        let elapsed = start.elapsed();

        assert_eq!(winner, good_v4);
        assert_eq!(val, "connected");
        assert!(
            elapsed < Duration::from_secs(2),
            "expected fast fallback, took {:?}",
            elapsed
        );
    }

    #[tokio::test]
    async fn happy_eyeballs_fails_over_immediately_on_fast_error() {
        let bad = SocketAddr::new(IpAddr::V6(Ipv6Addr::LOCALHOST), 9003);
        let good = SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 9004);

        let start = Instant::now();
        let (winner, _) = race_connect_with_dialer(
            &[bad, good],
            Duration::from_secs(5),
            Duration::from_millis(250),
            move |addr| async move {
                if addr == bad {
                    Err("network unreachable".to_string())
                } else {
                    Ok(())
                }
            },
        )
        .await
        .expect("should fail over immediately");
        let elapsed = start.elapsed();

        assert_eq!(winner, good);
        assert!(
            elapsed < Duration::from_millis(200),
            "expected immediate failover without stagger wait, took {:?}",
            elapsed
        );
    }

    #[tokio::test]
    async fn connect_ws_happy_eyeballs_connects_and_preserves_http_403() {
        // 1. Successful WS handshake
        let listener = TcpListener::bind("127.0.0.1:0").await.expect("bind");
        let addr = listener.local_addr().unwrap();
        let (done_tx, done_rx) = tokio::sync::oneshot::channel::<()>();
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept");
            let _ws = tokio_tungstenite::accept_async(stream).await.expect("ws accept");
            let _ = done_rx.await;
        });

        let req = format!("ws://{}/api/v1/agent/ws", addr)
            .into_client_request()
            .expect("req");
        let (_ws, resp) = connect_ws_happy_eyeballs(req, Duration::from_secs(5))
            .await
            .expect("WS connect should succeed");
        assert_eq!(resp.status(), StatusCode::SWITCHING_PROTOCOLS);
        let _ = done_tx.send(());
        server.await.expect("server join");

        // 2. HTTP 403 rejection preserved without retry
        let listener = TcpListener::bind("127.0.0.1:0").await.expect("bind");
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept");
            let res = tokio_tungstenite::accept_hdr_async(
                stream,
                |_req: &ServerRequest, _resp: ServerResponse| {
                    let err_resp: ErrorResponse = HttpResponse::builder()
                        .status(StatusCode::FORBIDDEN)
                        .body(Some("NODE_REVOKED".to_string()))
                        .unwrap();
                    Err(err_resp)
                },
            )
            .await;
            assert!(res.is_err());
        });

        let req = format!("ws://{}/api/v1/agent/ws", addr)
            .into_client_request()
            .expect("req");
        let err = connect_ws_happy_eyeballs(req, Duration::from_secs(5))
            .await
            .expect_err("expected 403 error");
        assert!(err.contains("403"), "expected 403 in error, got: {}", err);
        server.await.expect("server join");
    }
}
