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
/// FlashForge discovery UDP port.
pub const DISCOVERY_PORT: u16 = 19000;

/// Build the 16-byte FlashForge UDP discovery request packet.
///
/// Layout:
/// - Bytes `0..4`: sender IPv4 address (network byte order)
/// - Bytes `4..6`: sender reply UDP port (big-endian)
/// - Bytes `6..16`: zero padding
pub fn build_discovery_packet(local_ip: Ipv4Addr, reply_port: u16) -> [u8; 16] {
    let mut pkt = [0u8; 16];
    pkt[0..4].copy_from_slice(&local_ip.octets());
    pkt[4..6].copy_from_slice(&reply_port.to_be_bytes());
    pkt
}

/// Parse a binary UDP discovery response packet from a FlashForge printer.
///
/// Handles both legacy (~140 byte) and extended (~276/320 byte) response layouts.
pub fn parse_discovery_response(data: &[u8], source_ip: IpAddr) -> Option<DiscoveredPrinter> {
    if data.is_empty() {
        return None;
    }
    let name = extract_cstring(data, 0);
    let mut extra = BTreeMap::new();
    extra.insert("raw_len".to_string(), data.len().to_string());

    // Extended firmware responses may embed ASCII serial number after the name header.
    let serial = if data.len() >= 200 {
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
        port: 8899,
        protocol_version: if data.len() >= 200 {
            Some("modern".into())
        } else {
            Some("legacy".into())
        },
        extra,
    })
}

fn extract_cstring(buf: &[u8], start: usize) -> Option<String> {
    if start >= buf.len() {
        return None;
    }
    let slice = &buf[start..];
    let end = slice.iter().position(|&b| b == 0).unwrap_or(slice.len());
    let s = String::from_utf8_lossy(&slice[..end]).trim().to_string();
    if s.is_empty() {
        None
    } else {
        Some(s)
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
    sock.bind(&SocketAddrV4::new(bind_ip, 0).into())?;
    if !bind_ip.is_unspecified() {
        let _ = sock.set_multicast_if_v4(&bind_ip);
    }
    let _ = sock.set_multicast_loop_v4(false);
    let std_sock: std::net::UdpSocket = sock.into();
    UdpSocket::from_std(std_sock)
}

async fn send_probes(socket: &UdpSocket, pkt: &[u8; 16], subnet_broadcast: Option<Ipv4Addr>) {
    let multicast = SocketAddr::V4(SocketAddrV4::new(MULTICAST_ADDR, DISCOVERY_PORT));
    let _ = socket.send_to(pkt, multicast).await;
    if let Some(bcast) = subnet_broadcast {
        if bcast != Ipv4Addr::BROADCAST {
            let _ = socket
                .send_to(pkt, SocketAddr::V4(SocketAddrV4::new(bcast, DISCOVERY_PORT)))
                .await;
        }
    }
    let broadcast = SocketAddr::V4(SocketAddrV4::new(Ipv4Addr::BROADCAST, DISCOVERY_PORT));
    let _ = socket.send_to(pkt, broadcast).await;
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
    let mut buf = [0u8; 2048];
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
/// (`225.0.0.9:19000`), subnet directed broadcast, and limited broadcast (`255.255.255.255:19000`).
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
    fn builds_exact_16_byte_discovery_packet() {
        let pkt = build_discovery_packet(Ipv4Addr::new(192, 168, 1, 43), 0x4651);
        assert_eq!(
            pkt,
            [
                0xC0, 0xA8, 0x01, 0x2B, 0x46, 0x51, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0
            ]
        );
    }

    #[test]
    fn parses_legacy_and_extended_responses() {
        let mut legacy = vec![0u8; 140];
        let name = b"Adventurer 4";
        legacy[..name.len()].copy_from_slice(name);
        let parsed = parse_discovery_response(&legacy, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 5)))
            .unwrap();
        assert_eq!(parsed.brand, Brand::FlashForge);
        assert_eq!(parsed.name.as_deref(), Some("Adventurer 4"));
        assert_eq!(parsed.protocol_version.as_deref(), Some("legacy"));

        let mut modern = vec![0u8; 276];
        modern[..4].copy_from_slice(b"AD5X");
        let sn = b"SNMQQE9401234";
        modern[132..132 + sn.len()].copy_from_slice(sn);
        let parsed2 = parse_discovery_response(&modern, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 6)))
            .unwrap();
        assert_eq!(parsed2.name.as_deref(), Some("AD5X"));
        assert_eq!(parsed2.serial.as_deref(), Some("SNMQQE9401234"));
        assert_eq!(parsed2.protocol_version.as_deref(), Some("modern"));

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
    }
}
