use std::collections::BTreeMap;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4};
use std::time::Duration;

use printer_core::{Brand, DiscoveredPrinter, PrinterError, Result};
use tokio::net::UdpSocket;
use tokio::time::Instant;

/// Primary Bambu Lab SSDP UDP discovery port.
pub const SSDP_PORT_PRIMARY: u16 = 2021;
/// Secondary Bambu Lab SSDP UDP multicast port.
pub const SSDP_PORT_SECONDARY: u16 = 1990;
/// Standard SSDP multicast IPv4 address.
pub const SSDP_MULTICAST_ADDR: Ipv4Addr = Ipv4Addr::new(239, 255, 255, 250);
/// SSDP NT/ST target identifying Bambu Lab 3D printers.
pub const BAMBU_SSDP_NT: &str = "urn:bambulab-com:device:3dprinter:1";

/// Build an SSDP `M-SEARCH` datagram targeting Bambu Lab printers.
pub fn build_msearch_packet() -> Vec<u8> {
    format!(
        "M-SEARCH * HTTP/1.1\r\nHOST: {SSDP_MULTICAST_ADDR}:{SSDP_PORT_SECONDARY}\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: {BAMBU_SSDP_NT}\r\n\r\n"
    )
    .into_bytes()
}

/// Parse an SSDP `NOTIFY` or `200 OK` response from a Bambu Lab printer.
pub fn parse_ssdp_packet(raw: &str, source_ip: IpAddr) -> Option<DiscoveredPrinter> {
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
        .and_then(|s| s.parse::<IpAddr>().ok())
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

/// Listen for Bambu Lab SSDP broadcasts on UDP `2021` (and send an `M-SEARCH` probe).
pub async fn discover_printers(timeout: Duration) -> Result<Vec<DiscoveredPrinter>> {
    let socket = UdpSocket::bind(SocketAddrV4::new(Ipv4Addr::UNSPECIFIED, SSDP_PORT_PRIMARY))
        .await
        .or_else(|_| {
            // Fall back to ephemeral port if 2021 is already bound by Bambu Studio.
            let std_sock = std::net::UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0))?;
            std_sock.set_nonblocking(true)?;
            UdpSocket::from_std(std_sock)
        })
        .map_err(|e| PrinterError::Connection(format!("SSDP bind failed: {e}")))?;

    let _ = socket.join_multicast_v4(SSDP_MULTICAST_ADDR, Ipv4Addr::UNSPECIFIED);
    let msearch = build_msearch_packet();
    let _ = socket
        .send_to(
            &msearch,
            SocketAddr::V4(SocketAddrV4::new(SSDP_MULTICAST_ADDR, SSDP_PORT_SECONDARY)),
        )
        .await;
    let _ = socket
        .send_to(
            &msearch,
            SocketAddr::V4(SocketAddrV4::new(SSDP_MULTICAST_ADDR, SSDP_PORT_PRIMARY)),
        )
        .await;

    let mut found = BTreeMap::<String, DiscoveredPrinter>::new();
    let mut buf = [0u8; 4096];
    let deadline = Instant::now() + timeout;

    loop {
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            break;
        }
        match tokio::time::timeout(remaining, socket.recv_from(&mut buf)).await {
            Ok(Ok((n, addr))) => {
                let text = String::from_utf8_lossy(&buf[..n]);
                if let Some(printer) = parse_ssdp_packet(&text, addr.ip()) {
                    let key = printer
                        .serial
                        .clone()
                        .unwrap_or_else(|| printer.ip.to_string());
                    found.entry(key).or_insert(printer);
                }
            }
            Ok(Err(e)) => {
                tracing::debug!("Bambu SSDP recv error: {e}");
                break;
            }
            Err(_) => break,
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
    }

    #[test]
    fn ignores_non_bambu_ssdp_packets() {
        let other = "NOTIFY * HTTP/1.1\r\nNT: upnp:rootdevice\r\nLocation: http://10.0.0.1/\r\n\r\n";
        assert!(parse_ssdp_packet(other, IpAddr::V4(Ipv4Addr::new(10, 0, 0, 1))).is_none());
    }
}
