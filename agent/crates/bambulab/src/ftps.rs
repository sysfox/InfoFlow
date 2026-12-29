use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::sync::Arc;
use std::time::Duration;

use printer_core::{FileEntry, PrinterError, Result};
use rustls::pki_types::ServerName;
use rustls::ClientConfig;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::TcpStream;
use tokio_rustls::client::TlsStream;
use tokio_rustls::TlsConnector;

use crate::tls::insecure_lan_tls_config;

/// Parse an FTP `227 Entering Passive Mode (h1,h2,h3,h4,p1,p2)` response line.
pub fn parse_pasv_addr(resp: &str) -> Result<SocketAddr> {
    let start = resp
        .find('(')
        .ok_or_else(|| PrinterError::Ftp(format!("missing '(' in PASV response: {resp}")))?;
    let end = resp[start + 1..]
        .find(')')
        .map(|i| start + 1 + i)
        .ok_or_else(|| PrinterError::Ftp(format!("missing ')' in PASV response: {resp}")))?;
    let parts: Vec<u8> = resp[start + 1..end]
        .split(',')
        .map(|p| p.trim().parse::<u8>())
        .collect::<std::result::Result<Vec<_>, _>>()
        .map_err(|_| PrinterError::Ftp(format!("invalid PASV tuple: {resp}")))?;
    if parts.len() != 6 {
        return Err(PrinterError::Ftp(format!("expected 6 PASV numbers: {resp}")));
    }
    let ip = IpAddr::V4(Ipv4Addr::new(parts[0], parts[1], parts[2], parts[3]));
    let port = (parts[4] as u16) * 256 + (parts[5] as u16);
    Ok(SocketAddr::new(ip, port))
}

/// Async Implicit FTPS client for Bambu Lab printers (port `990` + passive ports `50000-50100`).
///
/// Shares a single `Arc<rustls::ClientConfig>` (with session memory cache enabled) between
/// control and passive data connections to satisfy Bambu's TLS session-resumption requirement.
pub struct BambuFtpsClient {
    ip: IpAddr,
    port: u16,
    access_code: String,
    tls_config: Arc<ClientConfig>,
    timeout: Duration,
}

impl BambuFtpsClient {
    pub fn new(ip: IpAddr, port: u16, access_code: impl Into<String>) -> Self {
        Self {
            ip,
            port,
            access_code: access_code.into(),
            tls_config: insecure_lan_tls_config(),
            timeout: Duration::from_secs(30),
        }
    }

    async fn connect_tls(&self, addr: SocketAddr) -> Result<TlsStream<TcpStream>> {
        let tcp = tokio::time::timeout(self.timeout, TcpStream::connect(addr))
            .await
            .map_err(|_| PrinterError::Timeout(format!("FTPS connect {addr}")))?
            .map_err(|e| PrinterError::Ftp(format!("FTPS connect {addr}: {e}")))?;
        let connector = TlsConnector::from(self.tls_config.clone());
        let server_name = ServerName::from(self.ip);
        tokio::time::timeout(self.timeout, connector.connect(server_name, tcp))
            .await
            .map_err(|_| PrinterError::Timeout(format!("FTPS TLS handshake {addr}")))?
            .map_err(|e| PrinterError::Tls(format!("FTPS TLS handshake {addr}: {e}")))
    }

    async fn read_reply(reader: &mut BufReader<TlsStream<TcpStream>>) -> Result<(u16, String)> {
        let mut full = String::new();
        let mut line = String::new();
        let mut code_str: Option<String> = None;
        loop {
            line.clear();
            let n = reader
                .read_line(&mut line)
                .await
                .map_err(|e| PrinterError::Ftp(format!("FTPS read: {e}")))?;
            if n == 0 {
                return Err(PrinterError::Ftp("FTPS connection closed unexpectedly".into()));
            }
            full.push_str(&line);
            if line.len() >= 4 {
                let bytes = line.as_bytes();
                if bytes[0..3].iter().all(|b| b.is_ascii_digit()) {
                    if bytes[3] == b' ' && code_str.is_none() {
                        let code = line[0..3].parse::<u16>().unwrap_or(0);
                        return Ok((code, full));
                    } else if bytes[3] == b'-' && code_str.is_none() {
                        code_str = Some(line[0..3].to_string());
                    } else if bytes[3] == b' ' && code_str.as_deref() == Some(&line[0..3]) {
                        let code = line[0..3].parse::<u16>().unwrap_or(0);
                        return Ok((code, full));
                    }
                }
            }
        }
    }

    async fn send_cmd(
        reader: &mut BufReader<TlsStream<TcpStream>>,
        cmd: &str,
    ) -> Result<(u16, String)> {
        reader
            .get_mut()
            .write_all(format!("{cmd}\r\n").as_bytes())
            .await
            .map_err(|e| PrinterError::Ftp(format!("FTPS write {cmd}: {e}")))?;
        reader
            .get_mut()
            .flush()
            .await
            .map_err(|e| PrinterError::Ftp(format!("FTPS flush {cmd}: {e}")))?;
        Self::read_reply(reader).await
    }

    async fn open_control(&self) -> Result<BufReader<TlsStream<TcpStream>>> {
        let stream = self.connect_tls(SocketAddr::new(self.ip, self.port)).await?;
        let mut reader = BufReader::new(stream);
        let (code, msg) = Self::read_reply(&mut reader).await?;
        if code != 220 {
            return Err(PrinterError::Ftp(format!("unexpected greeting {code}: {msg}")));
        }
        let (code, msg) = Self::send_cmd(&mut reader, "USER bblp").await?;
        if code != 331 && code != 230 {
            return Err(PrinterError::Auth(format!("FTPS USER failed {code}: {msg}")));
        }
        if code == 331 {
            let (code, msg) =
                Self::send_cmd(&mut reader, &format!("PASS {}", self.access_code)).await?;
            if code != 230 {
                return Err(PrinterError::Auth(format!("FTPS PASS failed {code}: {msg}")));
            }
        }
        let _ = Self::send_cmd(&mut reader, "PBSZ 0").await?;
        let _ = Self::send_cmd(&mut reader, "PROT P").await?;
        let _ = Self::send_cmd(&mut reader, "TYPE I").await?;
        Ok(reader)
    }

    async fn open_pasv_data(
        &self,
        ctrl: &mut BufReader<TlsStream<TcpStream>>,
    ) -> Result<TlsStream<TcpStream>> {
        let (code, msg) = Self::send_cmd(ctrl, "PASV").await?;
        if code != 227 {
            return Err(PrinterError::Ftp(format!("PASV failed {code}: {msg}")));
        }
        let addr = parse_pasv_addr(&msg)?;
        // Always connect data channel to the printer's known IP (avoids NAT/bad PASV IP quirks).
        let target = SocketAddr::new(self.ip, addr.port());
        self.connect_tls(target).await
    }

    pub async fn list_dir(&self, path: &str) -> Result<Vec<FileEntry>> {
        let mut ctrl = self.open_control().await?;
        let mut data = self.open_pasv_data(&mut ctrl).await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("LIST {path}")).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("LIST failed {code}: {msg}")));
        }
        let mut listing = String::new();
        data.read_to_string(&mut listing)
            .await
            .map_err(|e| PrinterError::Ftp(format!("LIST data read: {e}")))?;
        let _ = data.shutdown().await;
        let _ = Self::read_reply(&mut ctrl).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;

        let prefix = path.trim_end_matches('/');
        let entries = listing
            .lines()
            .filter_map(|line| {
                let parts: Vec<&str> = line.split_whitespace().collect();
                if parts.len() < 9 {
                    return None;
                }
                let size_bytes = parts[4].parse::<u64>().ok();
                let name = parts[8..].join(" ");
                let full_path = if prefix.is_empty() {
                    format!("/{name}")
                } else {
                    format!("{prefix}/{name}")
                };
                Some(FileEntry {
                    name,
                    path: full_path,
                    size_bytes,
                    modified: None,
                })
            })
            .collect();
        Ok(entries)
    }

    pub async fn upload_file(&self, remote_path: &str, bytes: &[u8]) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let mut data = self.open_pasv_data(&mut ctrl).await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("STOR {remote_path}")).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("STOR failed {code}: {msg}")));
        }
        data.write_all(bytes)
            .await
            .map_err(|e| PrinterError::Ftp(format!("STOR write: {e}")))?;
        data.flush()
            .await
            .map_err(|e| PrinterError::Ftp(format!("STOR flush: {e}")))?;
        let _ = data.shutdown().await;
        let (code, msg) = Self::read_reply(&mut ctrl).await?;
        if code != 226 && code != 250 {
            return Err(PrinterError::Ftp(format!("STOR finish failed {code}: {msg}")));
        }
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;
        Ok(())
    }

    pub async fn download_file(&self, remote_path: &str) -> Result<Vec<u8>> {
        let mut ctrl = self.open_control().await?;
        let mut data = self.open_pasv_data(&mut ctrl).await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("RETR {remote_path}")).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("RETR failed {code}: {msg}")));
        }
        let mut out = Vec::new();
        data.read_to_end(&mut out)
            .await
            .map_err(|e| PrinterError::Ftp(format!("RETR read: {e}")))?;
        let _ = data.shutdown().await;
        let _ = Self::read_reply(&mut ctrl).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;
        Ok(out)
    }

    pub async fn delete_file(&self, remote_path: &str) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("DELE {remote_path}")).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;
        if code != 250 {
            return Err(PrinterError::Ftp(format!("DELE failed {code}: {msg}")));
        }
        Ok(())
    }

    /// Verify `bblp` + `access_code` credentials via Implicit FTPS login without transferring files.
    pub async fn verify_auth(&self) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;
        Ok(())
    }

    pub async fn mkdir(&self, remote_path: &str) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("MKD {remote_path}")).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT").await;
        if code != 257 && code != 250 {
            return Err(PrinterError::Ftp(format!("MKD failed {code}: {msg}")));
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_pasv_tuple() {
        let addr = parse_pasv_addr("227 Entering Passive Mode (192,168,1,50,195,80).\r\n").unwrap();
        assert_eq!(addr.ip(), IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)));
        assert_eq!(addr.port(), 195 * 256 + 80);
    }
}
