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
///
/// On A1 `01.09.00.00` (`220 BBL-P003 FTP Server`, `FEAT` returns `502 no-features`),
/// `LIST /` holds `.gcode.3mf` print archives (66 entries observed) while `LIST /cache`
/// holds mixed `.gcode.bbl`, `.gcode`, `.3mf`/`.stl.3mf`, and `.bbl` entries (72 entries observed).
pub struct BambuFtpsClient {
    ip: IpAddr,
    port: u16,
    access_code: String,
    tls_config: Arc<ClientConfig>,
    timeout: Duration,
    transfer_timeout: Duration,
}

impl BambuFtpsClient {
    pub fn new(ip: IpAddr, port: u16, access_code: impl Into<String>) -> Self {
        Self {
            ip,
            port,
            access_code: access_code.into(),
            tls_config: insecure_lan_tls_config(),
            timeout: Duration::from_secs(30),
            transfer_timeout: Duration::from_secs(120),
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

    async fn read_reply(
        reader: &mut BufReader<TlsStream<TcpStream>>,
        timeout: Duration,
    ) -> Result<(u16, String)> {
        let mut full = String::new();
        let mut line = String::new();
        let mut code_str: Option<String> = None;
        loop {
            line.clear();
            let n = tokio::time::timeout(timeout, reader.read_line(&mut line))
                .await
                .map_err(|_| PrinterError::Timeout("FTPS control reply".into()))?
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
        timeout: Duration,
    ) -> Result<(u16, String)> {
        tokio::time::timeout(timeout, async {
            reader
                .get_mut()
                .write_all(format!("{cmd}\r\n").as_bytes())
                .await
                .map_err(|e| PrinterError::Ftp(format!("FTPS write {cmd}: {e}")))?;
            reader
                .get_mut()
                .flush()
                .await
                .map_err(|e| PrinterError::Ftp(format!("FTPS flush {cmd}: {e}")))
        })
        .await
        .map_err(|_| PrinterError::Timeout(format!("FTPS write {cmd}")))??;
        Self::read_reply(reader, timeout).await
    }

    async fn open_control(&self) -> Result<BufReader<TlsStream<TcpStream>>> {
        let stream = self.connect_tls(SocketAddr::new(self.ip, self.port)).await?;
        let mut reader = BufReader::new(stream);
        let (code, msg) = Self::read_reply(&mut reader, self.timeout).await?;
        if code != 220 {
            return Err(PrinterError::Ftp(format!("unexpected greeting {code}: {msg}")));
        }
        let (code, msg) = Self::send_cmd(&mut reader, "USER bblp", self.timeout).await?;
        if code != 331 && code != 230 {
            return Err(PrinterError::Auth(format!("FTPS USER failed {code}: {msg}")));
        }
        if code == 331 {
            let (code, msg) = Self::send_cmd(
                &mut reader,
                &format!("PASS {}", self.access_code),
                self.timeout,
            )
            .await?;
            if code != 230 {
                return Err(PrinterError::Auth(format!("FTPS PASS failed {code}: {msg}")));
            }
        }
        let _ = Self::send_cmd(&mut reader, "PBSZ 0", self.timeout).await?;
        let _ = Self::send_cmd(&mut reader, "PROT P", self.timeout).await?;
        let _ = Self::send_cmd(&mut reader, "TYPE I", self.timeout).await?;
        Ok(reader)
    }

    async fn open_pasv_tcp(
        &self,
        ctrl: &mut BufReader<TlsStream<TcpStream>>,
    ) -> Result<TcpStream> {
        let (code, msg) = Self::send_cmd(ctrl, "PASV", self.timeout).await?;
        if code != 227 {
            return Err(PrinterError::Ftp(format!("PASV failed {code}: {msg}")));
        }
        let addr = parse_pasv_addr(&msg)?;
        // Always connect data channel to the printer's known IP (avoids NAT/bad PASV IP quirks).
        let target = SocketAddr::new(self.ip, addr.port());
        tokio::time::timeout(self.timeout, TcpStream::connect(target))
            .await
            .map_err(|_| PrinterError::Timeout(format!("FTPS data connect {target}")))?
            .map_err(|e| PrinterError::Ftp(format!("FTPS data connect {target}: {e}")))
    }

    async fn upgrade_data_tls(&self, tcp: TcpStream) -> Result<TlsStream<TcpStream>> {
        let connector = TlsConnector::from(self.tls_config.clone());
        let server_name = ServerName::from(self.ip);
        tokio::time::timeout(self.timeout, connector.connect(server_name, tcp))
            .await
            .map_err(|_| PrinterError::Timeout("FTPS data TLS handshake".into()))?
            .map_err(|e| PrinterError::Tls(format!("FTPS data TLS handshake: {e}")))
    }

    pub async fn list_dir(&self, path: &str) -> Result<Vec<FileEntry>> {
        let mut ctrl = self.open_control().await?;
        let tcp = self.open_pasv_tcp(&mut ctrl).await?;
        let (code, msg) = Self::send_cmd(&mut ctrl, &format!("LIST {path}"), self.timeout).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("LIST failed {code}: {msg}")));
        }
        let mut data = self.upgrade_data_tls(tcp).await?;
        let mut listing = String::new();
        tokio::time::timeout(self.transfer_timeout, data.read_to_string(&mut listing))
            .await
            .map_err(|_| PrinterError::Timeout(format!("FTPS LIST {path}")))?
            .map_err(|e| PrinterError::Ftp(format!("LIST data read: {e}")))?;
        let _ = data.shutdown().await;
        drop(data);
        let _ = Self::read_reply(&mut ctrl, self.timeout).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;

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
        let tcp = self.open_pasv_tcp(&mut ctrl).await?;
        let (code, msg) =
            Self::send_cmd(&mut ctrl, &format!("STOR {remote_path}"), self.timeout).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("STOR failed {code}: {msg}")));
        }
        let mut data = self.upgrade_data_tls(tcp).await?;
        tokio::time::timeout(self.transfer_timeout, async {
            data.write_all(bytes)
                .await
                .map_err(|e| PrinterError::Ftp(format!("STOR write: {e}")))?;
            data.flush()
                .await
                .map_err(|e| PrinterError::Ftp(format!("STOR flush: {e}")))
        })
        .await
        .map_err(|_| PrinterError::Timeout(format!("FTPS STOR {remote_path}")))??;
        let _ = data.shutdown().await;
        drop(data);
        let (code, msg) = Self::read_reply(&mut ctrl, self.timeout).await?;
        if code != 226 && code != 250 {
            return Err(PrinterError::Ftp(format!("STOR finish failed {code}: {msg}")));
        }
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;
        Ok(())
    }

    pub async fn download_file(&self, remote_path: &str) -> Result<Vec<u8>> {
        let mut ctrl = self.open_control().await?;
        let tcp = self.open_pasv_tcp(&mut ctrl).await?;
        let (code, msg) =
            Self::send_cmd(&mut ctrl, &format!("RETR {remote_path}"), self.timeout).await?;
        if code != 125 && code != 150 {
            return Err(PrinterError::Ftp(format!("RETR failed {code}: {msg}")));
        }
        let mut data = self.upgrade_data_tls(tcp).await?;
        let mut out = Vec::new();
        tokio::time::timeout(self.transfer_timeout, data.read_to_end(&mut out))
            .await
            .map_err(|_| PrinterError::Timeout(format!("FTPS RETR {remote_path}")))?
            .map_err(|e| PrinterError::Ftp(format!("RETR read: {e}")))?;
        let _ = data.shutdown().await;
        drop(data);
        let _ = Self::read_reply(&mut ctrl, self.timeout).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;
        Ok(out)
    }

    pub async fn delete_file(&self, remote_path: &str) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let (code, msg) =
            Self::send_cmd(&mut ctrl, &format!("DELE {remote_path}"), self.timeout).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;
        if code != 250 {
            return Err(PrinterError::Ftp(format!("DELE failed {code}: {msg}")));
        }
        Ok(())
    }

    /// Verify `bblp` + `access_code` credentials via Implicit FTPS login without transferring files.
    pub async fn verify_auth(&self) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;
        Ok(())
    }

    pub async fn mkdir(&self, remote_path: &str) -> Result<()> {
        let mut ctrl = self.open_control().await?;
        let (code, msg) =
            Self::send_cmd(&mut ctrl, &format!("MKD {remote_path}"), self.timeout).await?;
        let _ = Self::send_cmd(&mut ctrl, "QUIT", self.timeout).await;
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
