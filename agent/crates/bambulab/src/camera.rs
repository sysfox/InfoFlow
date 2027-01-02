use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;
use std::time::{SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use printer_core::{CameraClient, CameraFrame, PrinterError, Result};
use rustls::pki_types::ServerName;
use rustls::ClientConfig;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::Mutex;
use tokio_rustls::client::TlsStream;
use tokio_rustls::TlsConnector;

use crate::tls::insecure_lan_tls_config;

/// Default camera port for P1 and A1 series JPEG-over-TLS streaming.
pub const CAMERA_PORT_6000: u16 = 6000;
/// Default RTSPS port for X1, H2, P2, and X2 series live video.
pub const CAMERA_PORT_RTSPS: u16 = 322;
/// Fixed 80-byte authentication packet length.
pub const AUTH_PACKET_LEN: usize = 80;
/// Fixed 16-byte frame header length preceding each JPEG payload.
pub const FRAME_HEADER_LEN: usize = 16;

/// Build the exact 80-byte little-endian authentication packet for Bambu port 6000.
///
/// Layout:
/// - `0..4`:   `0x00000040` (`u32` LE)
/// - `4..8`:   `0x00003000` (`u32` LE)
/// - `8..12`:  `0x00000000` (`u32` LE)
/// - `12..16`: `0x00000000` (`u32` LE)
/// - `16..48`: `"bblp"` padded with `0x00` to 32 bytes
/// - `48..80`: `access_code` padded with `0x00` to 32 bytes
pub fn build_auth_packet(access_code: &str) -> [u8; AUTH_PACKET_LEN] {
    let mut pkt = [0u8; AUTH_PACKET_LEN];
    pkt[0..4].copy_from_slice(&0x40u32.to_le_bytes());
    pkt[4..8].copy_from_slice(&0x3000u32.to_le_bytes());
    let user = b"bblp";
    pkt[16..16 + user.len()].copy_from_slice(user);
    let pass = access_code.as_bytes();
    let copy_len = pass.len().min(32);
    pkt[48..48 + copy_len].copy_from_slice(&pass[..copy_len]);
    pkt
}

/// Parse the 16-byte frame header and return the JPEG payload length (`u32` LE at bytes `0..4`).
pub fn parse_frame_header(header: &[u8; FRAME_HEADER_LEN]) -> usize {
    u32::from_le_bytes([header[0], header[1], header[2], header[3]]) as usize
}

/// RTSPS URL helper for X1 / H2 / P2 / X2 models (`TCP 322`).
#[derive(Debug, Clone)]
pub struct RtspsCameraInfo {
    pub ip: IpAddr,
    pub port: u16,
    pub access_code: String,
}

fn percent_encode_userinfo(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    for b in raw.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'.' | b'_' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

impl RtspsCameraInfo {
    pub fn new(ip: IpAddr, access_code: impl Into<String>) -> Self {
        Self {
            ip,
            port: CAMERA_PORT_RTSPS,
            access_code: access_code.into(),
        }
    }

    pub fn url(&self) -> String {
        format!(
            "rtsps://bblp:{}@{}:{}/streaming/live/1",
            percent_encode_userinfo(&self.access_code),
            self.ip,
            self.port
        )
    }
}

/// Async camera client for P1 / A1 series custom TLS JPEG streaming on port `6000`.
pub struct Port6000CameraClient {
    ip: IpAddr,
    port: u16,
    access_code: String,
    tls_config: Arc<ClientConfig>,
    stream: Mutex<Option<TlsStream<TcpStream>>>,
}

impl Port6000CameraClient {
    pub fn new(ip: IpAddr, access_code: impl Into<String>) -> Self {
        Self::with_port(ip, CAMERA_PORT_6000, access_code)
    }

    pub fn with_port(ip: IpAddr, port: u16, access_code: impl Into<String>) -> Self {
        Self {
            ip,
            port,
            access_code: access_code.into(),
            tls_config: insecure_lan_tls_config(),
            stream: Mutex::new(None),
        }
    }

    async fn connect_stream(
        ip: IpAddr,
        port: u16,
        access_code: &str,
        tls_config: Arc<ClientConfig>,
    ) -> Result<TlsStream<TcpStream>> {
        let addr = SocketAddr::new(ip, port);
        let connect_timeout = std::time::Duration::from_secs(10);
        let tcp = tokio::time::timeout(connect_timeout, TcpStream::connect(addr))
            .await
            .map_err(|_| PrinterError::Timeout(format!("camera connect {addr}")))?
            .map_err(|e| PrinterError::Connection(format!("camera {addr}: {e}")))?;
        let connector = TlsConnector::from(tls_config);
        let mut tls = tokio::time::timeout(
            connect_timeout,
            connector.connect(ServerName::from(ip), tcp),
        )
        .await
        .map_err(|_| PrinterError::Timeout(format!("camera TLS handshake {addr}")))?
        .map_err(|e| PrinterError::Tls(format!("camera TLS {addr}: {e}")))?;
        let auth = build_auth_packet(access_code);
        tls.write_all(&auth).await?;
        tls.flush().await?;
        Ok(tls)
    }
}

#[async_trait]
impl CameraClient for Port6000CameraClient {
    async fn next_frame(&mut self) -> Result<CameraFrame> {
        let guard = self.stream.get_mut();
        if guard.is_none() {
            let tls = Self::connect_stream(
                self.ip,
                self.port,
                &self.access_code,
                self.tls_config.clone(),
            )
            .await?;
            *guard = Some(tls);
        }
        let stream = guard.as_mut().expect("connected");

        let mut header = [0u8; FRAME_HEADER_LEN];
        if let Err(e) = stream.read_exact(&mut header).await {
            *guard = None;
            return Err(e.into());
        }
        let payload_len = parse_frame_header(&header);
        if payload_len == 0 || payload_len > 16 * 1024 * 1024 {
            *guard = None;
            return Err(PrinterError::Protocol(format!(
                "invalid camera frame size: {payload_len}"
            )));
        }

        let mut jpeg_bytes = vec![0u8; payload_len];
        if let Err(e) = stream.read_exact(&mut jpeg_bytes).await {
            *guard = None;
            return Err(e.into());
        }
        if !jpeg_bytes.starts_with(&[0xFF, 0xD8]) {
            *guard = None;
            return Err(PrinterError::Protocol(
                "camera frame missing JPEG SOI marker".into(),
            ));
        }

        let timestamp_ms = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0);
        Ok(CameraFrame {
            jpeg_bytes,
            timestamp_ms,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    #[test]
    fn auth_packet_matches_80_byte_spec() {
        let pkt = build_auth_packet("12345678");
        assert_eq!(pkt.len(), 80);
        assert_eq!(u32::from_le_bytes(pkt[0..4].try_into().unwrap()), 0x40);
        assert_eq!(u32::from_le_bytes(pkt[4..8].try_into().unwrap()), 0x3000);
        assert_eq!(u32::from_le_bytes(pkt[8..12].try_into().unwrap()), 0);
        assert_eq!(u32::from_le_bytes(pkt[12..16].try_into().unwrap()), 0);
        assert_eq!(&pkt[16..20], b"bblp");
        assert!(pkt[20..48].iter().all(|&b| b == 0));
        assert_eq!(&pkt[48..56], b"12345678");
        assert!(pkt[56..80].iter().all(|&b| b == 0));
    }

    #[test]
    fn rtsps_url_format() {
        let info = RtspsCameraInfo::new(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)), "87654321");
        assert_eq!(
            info.url(),
            "rtsps://bblp:87654321@192.168.1.50:322/streaming/live/1"
        );
        let special = RtspsCameraInfo::new(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)), "a@b:c/d#e%");
        assert_eq!(
            special.url(),
            "rtsps://bblp:a%40b%3Ac%2Fd%23e%25@192.168.1.50:322/streaming/live/1"
        );
    }
}
