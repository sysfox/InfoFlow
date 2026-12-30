use std::collections::BTreeMap;
use std::io::ErrorKind;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4};
use std::time::Duration;

use printer_core::net::{local_ipv4_interfaces, Ipv4Interface};
use printer_core::{Brand, DiscoveredPrinter, PrinterError, Result};
use socket2::{Domain, Protocol, Socket, Type};
use tokio::net::UdpSocket;
use tokio::task::JoinSet;
use tokio::time::Instant;

/// FlashForge multicast discovery address (`225.0.0.9:19000`).
pub const MULTICAST_ADDR: Ipv4Addr = Ipv4Addr::new(225, 0, 0, 9);
/// FlashForge multicast discovery UDP port.
pub const DISCOVERY_PORT: u16 = 19000;
/// FlashForge subnet/broadcast discovery UDP port (`FlashNetwork.dll` `0xbf03`).
pub const BROADCAST_DISCOVERY_PORT: u16 = 48899;
/// Preferred starting local bind port (`FlashNetwork.dll` `0x4650`).
pub const DISCOVERY_LOCAL_PORT_START: u16 = 18000;
/// Multicast TTL (`FlashNetwork.dll`: `IP_MULTICAST_TTL = 2`).
pub const DISCOVERY_MULTICAST_TTL: u32 = 2;

/// Build the 8-byte FlashForge UDP discovery request packet matching `FlashNetwork.dll`
/// (`0x1299b0..0x12a5de`, `sendto` length `8`).
///
/// Layout:
/// - Bytes `0..4`: sender IPv4 address (network byte order)
/// - Bytes `4..6`: sender reply UDP port (big-endian)
/// - Bytes `6..8`: trailing zero bytes
pub fn build_discovery_packet(local_ip: Ipv4Addr, reply_port: u16) -> [u8; 8] {
    let mut pkt = [0u8; 8];
    pkt[0..4].copy_from_slice(&local_ip.octets());
    pkt[4..6].copy_from_slice(&reply_port.to_be_bytes());
    pkt
}

/// Parse a binary UDP discovery response packet from a FlashForge printer.
///
/// Handles legacy (~140 byte, port `8899`) and extended/modern (>=200 byte, HTTP port `8898`)
/// response layouts, as well as minimal 8/16-byte probe replies.
pub fn parse_discovery_response(data: &[u8], source_ip: IpAddr) -> Option<DiscoveredPrinter> {
    if data.is_empty() {
        return None;
    }
    let name = extract_cstring(data, 0);
    let mut extra = BTreeMap::new();
    extra.insert("raw_len".to_string(), data.len().to_string());

    let is_modern = data.len() >= 200;
    // Extended firmware responses may embed ASCII serial number after the name header.
    let serial = if is_modern {
        extract_ascii_token(&data[128..data.len().min(276)])
    } else {
        None
    };

    Some(DiscoveredPrinter {
        brand: Brand::FlashForge,
        model: None,
        name,
        serial,
        ip: source_ip,
        port: if is_modern { 8898 } else { 8899 },
        protocol_version: Some(if is_modern { "modern" } else { "legacy" }.into()),
        extra,
    })
}

fn extract_cstring(buf: &[u8], start: usize) -> Option<String> {
    if start >= buf.len() {
        return None;
    }
    let slice = &buf[start..];
    let end = slice.iter().position(|&b| b == 0).unwrap_or(slice.len());
    let text = std::str::from_utf8(&slice[..end]).ok()?.trim();
    if text.is_empty() || text.chars().any(char::is_control) {
        None
    } else {
        Some(text.to_string())
    }
}

fn extract_ascii_token(buf: &[u8]) -> Option<String> {
    let mut cur = Vec::new();
    for &b in buf {
        if b.is_ascii_alphanumeric() || b == b'-' || b == b'_' {
            cur.push(b);
        } else if cur.len() >= 8 {
            break;
        } else {
            cur.clear();
        }
    }
    if cur.len() >= 8 {
        String::from_utf8(cur).ok()
    } else {
        None
    }
}

fn bind_interface_socket(bind_ip: Ipv4Addr) -> std::io::Result<UdpSocket> {
    let sock = Socket::new(Domain::IPV4, Type::DGRAM, Some(Protocol::UDP))?;
    sock.set_nonblocking(true)?;
    sock.set_broadcast(true)?;
    sock.set_multicast_ttl_v4(DISCOVERY_MULTICAST_TTL)?;
    let mut bound = false;
    for offset in 0..32u16 {
        let port = DISCOVERY_LOCAL_PORT_START + offset;
        if sock.bind(&SocketAddrV4::new(bind_ip, port).into()).is_ok() {
            bound = true;
            break;
        }
    }
    if !bound {
        sock.bind(&SocketAddrV4::new(bind_ip, 0).into())?;
    }
    if !bind_ip.is_unspecified() {
        let _ = sock.set_multicast_if_v4(&bind_ip);
    }
    let _ = sock.set_multicast_loop_v4(false);
    let std_sock: std::net::UdpSocket = sock.into();
    UdpSocket::from_std(std_sock)
}

/// Send the 8-byte discovery probe to the given multicast target (`225.0.0.9:19000`)
/// and broadcast targets (`<subnet>:48899` and `255.255.255.255:48899`).
pub async fn send_probes_to(
    socket: &UdpSocket,
    pkt: &[u8; 8],
    multicast_target: SocketAddr,
    subnet_broadcast: Option<SocketAddr>,
    limited_broadcast: SocketAddr,
) {
    let _ = socket.send_to(pkt, multicast_target).await;
    if let Some(bcast) = subnet_broadcast {
        if bcast != limited_broadcast {
            let _ = socket.send_to(pkt, bcast).await;
        }
    }
    let _ = socket.send_to(pkt, limited_broadcast).await;
}

async fn send_probes(socket: &UdpSocket, pkt: &[u8; 8], subnet_broadcast: Option<Ipv4Addr>) {
    let multicast = SocketAddr::V4(SocketAddrV4::new(MULTICAST_ADDR, DISCOVERY_PORT));
    let subnet =
        subnet_broadcast.map(|ip| SocketAddr::V4(SocketAddrV4::new(ip, BROADCAST_DISCOVERY_PORT)));
    let broadcast = SocketAddr::V4(SocketAddrV4::new(
        Ipv4Addr::BROADCAST,
        BROADCAST_DISCOVERY_PORT,
    ));
    send_probes_to(socket, pkt, multicast, subnet, broadcast).await;
}

async fn probe_interface(
    socket: UdpSocket,
    payload_ip: Ipv4Addr,
    subnet_broadcast: Option<Ipv4Addr>,
    deadline: Instant,
) -> Vec<DiscoveredPrinter> {
    let local_port = match socket.local_addr() {
        Ok(addr) => addr.port(),
        Err(_) => return Vec::new(),
    };
    let pkt = build_discovery_packet(payload_ip, local_port);
    send_probes(&socket, &pkt, subnet_broadcast).await;

    let mut found = Vec::new();
    let mut buf = [0u8; 1472];
    let mut retried = false;
    let retry_at = Instant::now() + Duration::from_secs(1);

    loop {
        let now = Instant::now();
        let remaining = deadline.saturating_duration_since(now);
        if remaining.is_zero() {
            break;
        }

        let wait = if !retried && retry_at < deadline {
            retry_at.saturating_duration_since(now)
        } else {
            remaining
        };

        match tokio::time::timeout(wait, socket.recv_from(&mut buf)).await {
            Ok(Ok((n, addr))) => {
                if let Some(printer) = parse_discovery_response(&buf[..n], addr.ip()) {
                    found.push(printer);
                }
            }
            Ok(Err(e)) => {
                if matches!(
                    e.kind(),
                    ErrorKind::ConnectionReset | ErrorKind::Interrupted | ErrorKind::WouldBlock
                ) {
                    continue;
                }
                tracing::debug!("FlashForge discovery recv error on {payload_ip}: {e}");
                break;
            }
            Err(_) => {
                if !retried && Instant::now() < deadline {
                    retried = true;
                    send_probes(&socket, &pkt, subnet_broadcast).await;
                } else {
                    break;
                }
            }
        }
    }

    found
}

/// Discover FlashForge printers on all active local IPv4 interfaces using UDP multicast
/// (`225.0.0.9:19000`, TTL=2), subnet directed broadcast (`<subnet>:48899`), and limited
/// broadcast (`255.255.255.255:48899`).
pub async fn discover_printers(timeout: Duration) -> Result<Vec<DiscoveredPrinter>> {
    let ifaces: Vec<Ipv4Interface> = local_ipv4_interfaces();
    let deadline = Instant::now() + timeout;
    let mut tasks = JoinSet::new();

    for iface in &ifaces {
        match bind_interface_socket(iface.ip) {
            Ok(sock) => {
                tasks.spawn(probe_interface(sock, iface.ip, iface.broadcast, deadline));
            }
            Err(e) => {
                tracing::debug!("FlashForge UDP bind on {} failed: {e}", iface.ip);
            }
        }
    }

    if tasks.is_empty() {
        let sock = bind_interface_socket(Ipv4Addr::UNSPECIFIED)
            .map_err(|e| PrinterError::Connection(format!("UDP bind failed: {e}")))?;
        let local_ip = detect_local_ipv4().unwrap_or(Ipv4Addr::UNSPECIFIED);
        tasks.spawn(probe_interface(sock, local_ip, None, deadline));
    }

    let mut found = BTreeMap::<IpAddr, DiscoveredPrinter>::new();
    while let Some(res) = tasks.join_next().await {
        if let Ok(list) = res {
            for printer in list {
                found.entry(printer.ip).or_insert(printer);
            }
        }
    }

    Ok(found.into_values().collect())
}

fn detect_local_ipv4() -> Option<Ipv4Addr> {
    let sock = std::net::UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).ok()?;
    sock.connect((Ipv4Addr::new(8, 8, 8, 8), 80)).ok()?;
    match sock.local_addr().ok()?.ip() {
        IpAddr::V4(v4) => Some(v4),
        IpAddr::V6(_) => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn builds_exact_8_byte_discovery_packet() {
        let pkt = build_discovery_packet(Ipv4Addr::new(192, 168, 1, 43), 0x4651);
        assert_eq!(pkt, [0xC0, 0xA8, 0x01, 0x2B, 0x46, 0x51, 0x00, 0x00]);
    }

    #[test]
    fn parses_legacy_modern_and_minimal_responses() {
        let mut legacy = vec![0u8; 140];
        let name = b"Adventurer 4";
        legacy[..name.len()].copy_from_slice(name);
        let parsed = parse_discovery_response(&legacy, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 5)))
            .unwrap();
        assert_eq!(parsed.brand, Brand::FlashForge);
        assert_eq!(parsed.name.as_deref(), Some("Adventurer 4"));
        assert_eq!(parsed.protocol_version.as_deref(), Some("legacy"));
        assert_eq!(parsed.port, 8899);

        let mut modern = vec![0u8; 276];
        modern[..4].copy_from_slice(b"AD5X");
        let sn = b"SNMQQE9401234";
        modern[132..132 + sn.len()].copy_from_slice(sn);
        let parsed2 = parse_discovery_response(&modern, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 6)))
            .unwrap();
        assert_eq!(parsed2.name.as_deref(), Some("AD5X"));
        assert_eq!(parsed2.serial.as_deref(), Some("SNMQQE9401234"));
        assert_eq!(parsed2.protocol_version.as_deref(), Some("modern"));
        assert_eq!(parsed2.port, 8898);

        // 320-byte modern response (e.g. Adventurer 5M / AD5X firmware 5.2.1)
        let mut modern_320 = vec![0u8; 320];
        let sn2 = b"SNMOMF9903737";
        modern_320[..sn2.len()].copy_from_slice(sn2);
        modern_320[0x92..0x92 + sn2.len()].copy_from_slice(sn2);
        let parsed3 =
            parse_discovery_response(&modern_320, IpAddr::V4(Ipv4Addr::new(192, 168, 31, 73)))
                .unwrap();
        assert_eq!(parsed3.name.as_deref(), Some("SNMOMF9903737"));
        assert_eq!(parsed3.serial.as_deref(), Some("SNMOMF9903737"));
        assert_eq!(parsed3.protocol_version.as_deref(), Some("modern"));
        assert_eq!(parsed3.port, 8898);

        // Minimal 8-byte & 16-byte replies parse without lossy binary garbage in name.
        let p8 = parse_discovery_response(
            &[0xC0, 0xA8, 0x01, 0x05, 0x22, 0xC2, 0, 0],
            IpAddr::V4(Ipv4Addr::new(192, 168, 1, 5)),
        )
        .unwrap();
        assert_eq!(p8.name, None);
        assert_eq!(p8.extra.get("raw_len").map(String::as_str), Some("8"));

        let p16 = parse_discovery_response(&[0u8; 16], IpAddr::V4(Ipv4Addr::new(192, 168, 1, 6)))
            .unwrap();
        assert_eq!(p16.name, None);
        assert_eq!(p16.extra.get("raw_len").map(String::as_str), Some("16"));
    }

    #[tokio::test]
    async fn send_probes_to_emits_exact_8_byte_payload_to_both_targets() {
        let mcast_rx = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let bcast_rx = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let tx = UdpSocket::bind("127.0.0.1:0").await.unwrap();

        let pkt = build_discovery_packet(Ipv4Addr::new(192, 168, 1, 43), tx.local_addr().unwrap().port());
        assert_eq!(pkt.len(), 8);
        assert_eq!(DISCOVERY_PORT, 19000);
        assert_eq!(BROADCAST_DISCOVERY_PORT, 48899);
        assert_eq!(DISCOVERY_MULTICAST_TTL, 2);

        send_probes_to(
            &tx,
            &pkt,
            mcast_rx.local_addr().unwrap(),
            None,
            bcast_rx.local_addr().unwrap(),
        )
        .await;

        let mut buf1 = [0u8; 64];
        let (n1, _) = mcast_rx.recv_from(&mut buf1).await.unwrap();
        assert_eq!(n1, 8);
        assert_eq!(&buf1[..n1], &pkt);

        let mut buf2 = [0u8; 64];
        let (n2, _) = bcast_rx.recv_from(&mut buf2).await.unwrap();
        assert_eq!(n2, 8);
        assert_eq!(&buf2[..n2], &pkt);
    }
}
