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

/// Primary Bambu Lab SSDP UDP discovery port.
pub const SSDP_PORT_PRIMARY: u16 = 2021;
/// Secondary Bambu Lab SSDP UDP multicast port.
pub const SSDP_PORT_SECONDARY: u16 = 1990;
/// Standard SSDP multicast IPv4 address.
pub const SSDP_MULTICAST_ADDR: Ipv4Addr = Ipv4Addr::new(239, 255, 255, 250);
/// SSDP NT/ST target identifying Bambu Lab 3D printers.
pub const BAMBU_SSDP_NT: &str = "urn:bambulab-com:device:3dprinter:1";

/// Build an SSDP `M-SEARCH` datagram targeting Bambu Lab printers on the secondary port (`1990`).
pub fn build_msearch_packet() -> Vec<u8> {
    build_msearch_packet_for_port(SSDP_PORT_SECONDARY)
}

/// Build an SSDP `M-SEARCH` datagram with `HOST:` matching the target UDP port (`1990` or `2021`).
pub fn build_msearch_packet_for_port(port: u16) -> Vec<u8> {
    format!(
        "M-SEARCH * HTTP/1.1\r\nHOST: {SSDP_MULTICAST_ADDR}:{port}\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: {BAMBU_SSDP_NT}\r\n\r\n"
    )
    .into_bytes()
}

fn parse_location_ip(raw: &str) -> Option<IpAddr> {
    let trimmed = raw.trim();
    if let Ok(ip) = trimmed.parse::<IpAddr>() {
        return Some(ip);
    }
    let without_scheme = trimmed
        .strip_prefix("http://")
        .or_else(|| trimmed.strip_prefix("https://"))
        .unwrap_or(trimmed);
    let host_port = without_scheme.split('/').next()?;
    let host = if let Some(rest) = host_port.strip_prefix('[') {
        rest.split(']').next()?
    } else {
        host_port.split(':').next()?
    };
    host.parse::<IpAddr>().ok()
}

/// Parse an SSDP `NOTIFY` or `200 OK` response from a Bambu Lab printer.
pub fn parse_ssdp_packet(raw: &str, source_ip: IpAddr) -> Option<DiscoveredPrinter> {
    let first_line = raw.lines().next()?.trim();
    let first_upper = first_line.to_ascii_uppercase();
    // Ignore outbound `M-SEARCH` probes (including multicast loopback echoes).
    if !(first_upper.starts_with("NOTIFY") || first_upper.starts_with("HTTP/")) {
        return None;
    }

    let mut headers = BTreeMap::<String, String>::new();
    let mut is_bambu = false;

    for line in raw.lines().skip(1) {
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        if let Some((k, v)) = line.split_once(':') {
            let key = k.trim().to_ascii_lowercase();
            let val = v.trim().to_string();
            if (key == "nt" || key == "st") && val.eq_ignore_ascii_case(BAMBU_SSDP_NT) {
                is_bambu = true;
            }
            if key.ends_with(".bambu.com") {
                is_bambu = true;
            }
            headers.insert(key, val);
        }
    }

    if !is_bambu {
        return None;
    }

    let ip = headers
        .get("location")
        .and_then(|s| parse_location_ip(s))
        .unwrap_or(source_ip);
    let serial = headers.get("usn").cloned();
    let model = headers.get("devmodel.bambu.com").cloned();
    let name = headers.get("devname.bambu.com").cloned();
    let protocol_version = headers.get("devversion.bambu.com").cloned();

    let mut extra = BTreeMap::new();
    for k in [
        "devconnect.bambu.com",
        "devbind.bambu.com",
        "devcap.bambu.com",
        "devsignal.bambu.com",
        "devseclink.bambu.com",
    ] {
        if let Some(v) = headers.get(k) {
            extra.insert(k.to_string(), v.clone());
        }
    }

    Some(DiscoveredPrinter {
        brand: Brand::BambuLab,
        model,
        name,
        serial,
        ip,
        port: 8883,
        protocol_version,
        extra,
    })
}

fn bind_ssdp_multicast_listener(port: u16, ifaces: &[Ipv4Interface]) -> std::io::Result<UdpSocket> {
    let sock = Socket::new(Domain::IPV4, Type::DGRAM, Some(Protocol::UDP))?;
    sock.set_reuse_address(true)?;
    #[cfg(all(unix, not(any(target_os = "solaris", target_os = "illumos"))))]
    let _ = sock.set_reuse_port(true);
    sock.set_nonblocking(true)?;
    sock.bind(&SocketAddrV4::new(Ipv4Addr::UNSPECIFIED, port).into())?;

    let mut joined = 0usize;
    for iface in ifaces {
        if sock
            .join_multicast_v4(&SSDP_MULTICAST_ADDR, &iface.ip)
            .is_ok()
        {
            joined += 1;
        }
    }
    if joined == 0 {
        let _ = sock.join_multicast_v4(&SSDP_MULTICAST_ADDR, &Ipv4Addr::UNSPECIFIED);
    }

    let std_sock: std::net::UdpSocket = sock.into();
    UdpSocket::from_std(std_sock)
}

fn bind_msearch_socket(iface_ip: Ipv4Addr) -> std::io::Result<UdpSocket> {
    let sock = Socket::new(Domain::IPV4, Type::DGRAM, Some(Protocol::UDP))?;
    sock.set_nonblocking(true)?;
    sock.bind(&SocketAddrV4::new(iface_ip, 0).into())?;
    let _ = sock.set_multicast_if_v4(&iface_ip);
    let _ = sock.set_multicast_loop_v4(false);
    let std_sock: std::net::UdpSocket = sock.into();
    UdpSocket::from_std(std_sock)
}

async fn recv_loop(socket: UdpSocket, deadline: Instant) -> Vec<DiscoveredPrinter> {
    let mut found = Vec::new();
    let mut buf = [0u8; 4096];

    loop {
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            break;
        }
        match tokio::time::timeout(remaining, socket.recv_from(&mut buf)).await {
            Ok(Ok((n, addr))) => {
                let text = String::from_utf8_lossy(&buf[..n]);
                if let Some(printer) = parse_ssdp_packet(&text, addr.ip()) {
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
                tracing::debug!("Bambu SSDP recv error: {e}");
                break;
            }
            Err(_) => break,
        }
    }

    found
}

/// Listen for Bambu Lab SSDP broadcasts on UDP `2021` and `1990` across all active IPv4
/// interfaces, and send `M-SEARCH` probes per interface.
pub async fn discover_printers(timeout: Duration) -> Result<Vec<DiscoveredPrinter>> {
    let ifaces = local_ipv4_interfaces();
    let mut sockets = Vec::new();

    for port in [SSDP_PORT_PRIMARY, SSDP_PORT_SECONDARY] {
        match bind_ssdp_multicast_listener(port, &ifaces) {
            Ok(sock) => sockets.push(sock),
            Err(e) => tracing::debug!("Bambu SSDP bind on UDP :{port} failed: {e}"),
        }
    }

    let targets = [
        (
            SocketAddr::V4(SocketAddrV4::new(SSDP_MULTICAST_ADDR, SSDP_PORT_SECONDARY)),
            build_msearch_packet_for_port(SSDP_PORT_SECONDARY),
        ),
        (
            SocketAddr::V4(SocketAddrV4::new(SSDP_MULTICAST_ADDR, SSDP_PORT_PRIMARY)),
            build_msearch_packet_for_port(SSDP_PORT_PRIMARY),
        ),
    ];

    let probe_ips: Vec<Ipv4Addr> = if ifaces.is_empty() {
        vec![Ipv4Addr::UNSPECIFIED]
    } else {
        ifaces.iter().map(|i| i.ip).collect()
    };

    for iface_ip in probe_ips {
        if let Ok(probe_sock) = bind_msearch_socket(iface_ip) {
            for (target, msearch) in &targets {
                let _ = probe_sock.send_to(msearch, *target).await;
            }
            sockets.push(probe_sock);
        }
    }

    if sockets.is_empty() {
        return Err(PrinterError::Connection(
            "SSDP bind failed on all ports and interfaces".into(),
        ));
    }

    let deadline = Instant::now() + timeout;
    let mut tasks = JoinSet::new();
    for sock in sockets {
        tasks.spawn(recv_loop(sock, deadline));
    }

    let mut found = BTreeMap::<String, DiscoveredPrinter>::new();
    while let Some(res) = tasks.join_next().await {
        if let Ok(list) = res {
            for printer in list {
                let key = printer
                    .serial
                    .clone()
                    .unwrap_or_else(|| printer.ip.to_string());
                found.entry(key).or_insert(printer);
            }
        }
    }

    Ok(found.into_values().collect())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_bambu_ssdp_notify_packet() {
        let raw = "\
NOTIFY * HTTP/1.1\r\n\
HOST: 239.255.255.250:1990\r\n\
Location: 192.168.1.50\r\n\
NT: urn:bambulab-com:device:3dprinter:1\r\n\
USN: 01S00A123456789\r\n\
DevModel.bambu.com: C12\r\n\
DevName.bambu.com: P1S-Workshop\r\n\
DevConnect.bambu.com: lan\r\n\
DevBind.bambu.com: free\r\n\
Devseclink.bambu.com: secure\r\n\
DevVersion.bambu.com: 01.07.00.00\r\n\
DevCap.bambu.com: 1\r\n\
\r\n";

        let p = parse_ssdp_packet(raw, IpAddr::V4(Ipv4Addr::new(192, 168, 1, 99))).unwrap();
        assert_eq!(p.brand, Brand::BambuLab);
        assert_eq!(p.ip, IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)));
        assert_eq!(p.serial.as_deref(), Some("01S00A123456789"));
        assert_eq!(p.model.as_deref(), Some("C12"));
        assert_eq!(p.name.as_deref(), Some("P1S-Workshop"));
        assert_eq!(p.protocol_version.as_deref(), Some("01.07.00.00"));
        assert_eq!(
            p.extra.get("devconnect.bambu.com").map(String::as_str),
            Some("lan")
        );
        assert_eq!(
            p.extra.get("devseclink.bambu.com").map(String::as_str),
            Some("secure")
        );
    }

    #[test]
    fn parses_http_200_response_with_url_location() {
        let raw = "\
HTTP/1.1 200 OK\r\n\
Location: http://192.168.31.178:80/desc.xml\r\n\
ST: urn:bambulab-com:device:3dprinter:1\r\n\
USN: 03900D6A1521136\r\n\
DevModel.bambu.com: N2S\r\n\
DevName.bambu.com: 3DP-039-1367\r\n\
\r\n";

        let p = parse_ssdp_packet(raw, IpAddr::V4(Ipv4Addr::new(192, 168, 31, 1))).unwrap();
        assert_eq!(p.ip, IpAddr::V4(Ipv4Addr::new(192, 168, 31, 178)));
        assert_eq!(p.serial.as_deref(), Some("03900D6A1521136"));
        assert_eq!(p.model.as_deref(), Some("N2S"));
    }

    #[test]
    fn builds_msearch_packet_matching_target_port() {
        let p1990 = String::from_utf8(build_msearch_packet_for_port(SSDP_PORT_SECONDARY)).unwrap();
        assert!(p1990.contains("HOST: 239.255.255.250:1990\r\n"));
        let p2021 = String::from_utf8(build_msearch_packet_for_port(SSDP_PORT_PRIMARY)).unwrap();
        assert!(p2021.contains("HOST: 239.255.255.250:2021\r\n"));
    }

    #[test]
    fn ignores_msearch_self_echo_packets() {
        let msearch = String::from_utf8(build_msearch_packet()).unwrap();
        assert!(parse_ssdp_packet(&msearch, IpAddr::V4(Ipv4Addr::new(198, 18, 0, 1))).is_none());
    }

    #[test]
    fn ignores_non_bambu_ssdp_packets() {
        let other = "NOTIFY * HTTP/1.1\r\nNT: upnp:rootdevice\r\nLocation: http://10.0.0.1/\r\n\r\n";
        assert!(parse_ssdp_packet(other, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 1))).is_none());
    }
}
