use std::net::SocketAddr;
use std::time::Duration;

use printer_core::{FileEntry, PrinterError, PrinterState, Result, Temperature};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::Mutex;

/// Fixed magic bytes starting every binary file-transfer packet on TCP 8899.
pub const PACKET_MAGIC: [u8; 4] = [0x5A, 0x5A, 0xA5, 0xA5];
/// Binary header magic starting `~M661` file list payload on modern firmware (e.g. v5.2.1).
pub const M661_LIST_MAGIC: [u8; 4] = [0x44, 0xAA, 0xAA, 0x44]; // "D\xaa\xaaD"
/// Binary magic preceding each `u32 BE` length-prefixed UTF-8 path in `~M661`.
pub const M661_ENTRY_MAGIC: [u8; 4] = [0x3A, 0x3A, 0xA3, 0xA3]; // "::\xa3\xa3"
/// Binary header magic starting `~M662` thumbnail payload on modern firmware (e.g. v5.2.1).
pub const M662_THUMB_MAGIC: [u8; 4] = [0x2A, 0x2A, 0xA2, 0xA2]; // "**\xa2\xa2"
/// Maximum accepted size for a `~M661` file list response (4 MiB).
pub const MAX_M661_BYTES: usize = 4 * 1024 * 1024;
/// Maximum accepted size for a `~M662` thumbnail response (16 MiB).
pub const MAX_M662_BYTES: usize = 16 * 1024 * 1024;
const BINARY_FOLLOWUP_WAIT: Duration = Duration::from_millis(500);
/// Fixed payload chunk size for binary uploads (last packet is zero-padded).
pub const CHUNK_SIZE: usize = 4096;
/// Header size (`magic[4] + counter[4] + data_len[4] + crc32[4]`).
pub const HEADER_SIZE: usize = 16;

/// Machine metadata parsed from `~M115`.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct MachineInfo {
    pub machine_type: Option<String>,
    pub machine_name: Option<String>,
    pub firmware: Option<String>,
    pub serial_number: Option<String>,
    pub mac_address: Option<String>,
    pub tool_count: Option<u32>,
    pub build_volume: Option<(u32, u32, u32)>,
}

/// Machine status parsed from `~M119`.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct LegacyStatus {
    pub machine_status: Option<String>,
    pub move_mode: Option<String>,
    pub led_on: Option<bool>,
    pub current_file: Option<String>,
}

impl LegacyStatus {
    pub fn parsed_state(&self) -> PrinterState {
        match self
            .machine_status
            .as_deref()
            .unwrap_or("")
            .to_ascii_uppercase()
            .as_str()
        {
            "READY" => PrinterState::Idle,
            "BUILDING_FROM_SD" | "BUILDING_COMPLETED_WAIT" => PrinterState::Printing,
            "PAUSED" => PrinterState::Paused,
            "BUILDING_COMPLETED" => PrinterState::Finished,
            "HOMING" | "WAIT_ON_TOOL" => PrinterState::Preparing,
            "" => PrinterState::Unknown(String::new()),
            other => PrinterState::Unknown(other.to_string()),
        }
    }
}

/// Print progress parsed from `~M27`.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct LegacyProgress {
    pub bytes_printed: Option<u64>,
    pub bytes_total: Option<u64>,
    pub current_layer: Option<u32>,
    pub total_layers: Option<u32>,
}

/// Temperatures parsed from `~M105`.
#[derive(Debug, Clone, Default, PartialEq)]
pub struct LegacyTemperatures {
    pub nozzles: Vec<Temperature>,
    pub bed: Temperature,
}

/// Coordinates parsed from `~M114`.
#[derive(Debug, Clone, Default, PartialEq)]
pub struct Position {
    pub x: f32,
    pub y: f32,
    pub z: f32,
    pub a: Option<f32>,
    pub b: Option<f32>,
}

/// Build a single 4112-byte framed upload packet for `~M28`.
///
/// Header (16 bytes, big-endian):
/// - `0..4`: `[0x5A, 0x5A, 0xA5, 0xA5]`
/// - `4..8`: `packet_index` (`u32` BE)
/// - `8..12`: `data_len` (`u32` BE, `<= 4096`)
/// - `12..16`: IEEE CRC32 (`u32` BE) calculated over `data[..data_len]` **excluding** zero padding
///
/// Payload (4096 bytes): `data` padded with trailing `0x00`.
pub fn build_upload_packet(packet_index: u32, data: &[u8]) -> Result<Vec<u8>> {
    if data.len() > CHUNK_SIZE {
        return Err(PrinterError::Protocol(format!(
            "chunk exceeds {CHUNK_SIZE} bytes: {}",
            data.len()
        )));
    }
    let crc = crc32fast::hash(data);
    let mut pkt = Vec::with_capacity(HEADER_SIZE + CHUNK_SIZE);
    pkt.extend_from_slice(&PACKET_MAGIC);
    pkt.extend_from_slice(&packet_index.to_be_bytes());
    pkt.extend_from_slice(&(data.len() as u32).to_be_bytes());
    pkt.extend_from_slice(&crc.to_be_bytes());
    pkt.extend_from_slice(data);
    pkt.resize(HEADER_SIZE + CHUNK_SIZE, 0u8);
    Ok(pkt)
}

/// Parse `~M115` response text.
pub fn parse_m115(resp: &str) -> MachineInfo {
    let mut info = MachineInfo::default();
    for line in resp.lines().map(str::trim) {
        if let Some(v) = line.strip_prefix("Machine Type:") {
            info.machine_type = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("Machine Name:") {
            info.machine_name = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("Firmware:") {
            info.firmware = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("SN:") {
            info.serial_number = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("Mac Address:") {
            info.mac_address = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("Tool Count:") {
            info.tool_count = v.trim().parse().ok();
        } else if line.starts_with("X:") && line.contains("Y:") && line.contains("Z:") {
            let mut dims = [None, None, None];
            let tokens: Vec<&str> = line.split_whitespace().collect();
            let mut i = 0;
            while i < tokens.len() {
                let tok = tokens[i];
                let parse_axis = |prefix: &str, idx: usize, dims: &mut [Option<u32>; 3], i: &mut usize| -> bool {
                    if let Some(rest) = tok.strip_prefix(prefix) {
                        if !rest.is_empty() {
                            dims[idx] = rest.parse::<u32>().ok();
                        } else if *i + 1 < tokens.len() {
                            dims[idx] = tokens[*i + 1].parse::<u32>().ok();
                            *i += 1;
                        }
                        return true;
                    }
                    false
                };
                if !parse_axis("X:", 0, &mut dims, &mut i)
                    && !parse_axis("Y:", 1, &mut dims, &mut i)
                {
                    let _ = parse_axis("Z:", 2, &mut dims, &mut i);
                }
                i += 1;
            }
            if let (Some(x), Some(y), Some(z)) = (dims[0], dims[1], dims[2]) {
                info.build_volume = Some((x, y, z));
            }
        }
    }
    info
}

/// Parse `~M119` response text.
pub fn parse_m119(resp: &str) -> LegacyStatus {
    let mut status = LegacyStatus::default();
    for line in resp.lines().map(str::trim) {
        if let Some(v) = line.strip_prefix("MachineStatus:") {
            status.machine_status = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("MoveMode:") {
            status.move_mode = Some(v.trim().to_string());
        } else if let Some(v) = line.strip_prefix("LED:") {
            status.led_on = match v.trim() {
                "1" | "on" | "ON" => Some(true),
                "0" | "off" | "OFF" => Some(false),
                _ => None,
            };
        } else if let Some(v) = line.strip_prefix("CurrentFile:") {
            let trimmed = v.trim();
            if !trimmed.is_empty() {
                status.current_file = Some(trimmed.to_string());
            }
        }
    }
    status
}

/// Parse `~M105` response text (e.g. `T0:200.0/210.0 T1:0.0/0.0 B:60.0/60.0`
/// or firmware variants with spaces around `/`, such as `T0:200.0 /210.0 B:60.0 /60.0`).
pub fn parse_m105(resp: &str) -> LegacyTemperatures {
    let mut temps = LegacyTemperatures::default();
    let parse_pair = |raw: &str| -> Option<Temperature> {
        let (cur, tgt) = raw.split_once('/')?;
        let cur = cur.trim().parse().ok()?;
        let tgt_tok = tgt.trim().split('@').next().unwrap_or("");
        Some(Temperature::new(cur, tgt_tok.trim().parse().ok()?))
    };

    let tokens: Vec<&str> = resp.split_whitespace().collect();
    let mut i = 0;
    while i < tokens.len() {
        let token = tokens[i];
        let (kind, rest) = if let Some(r) = token.strip_prefix("T0:") {
            ("T0", r)
        } else if let Some(r) = token.strip_prefix("T1:") {
            ("T1", r)
        } else if let Some(r) = token.strip_prefix("T:") {
            ("T", r)
        } else if let Some(r) = token.strip_prefix("B:") {
            ("B", r)
        } else {
            i += 1;
            continue;
        };

        let parsed = if rest.contains('/') {
            parse_pair(rest)
        } else if !rest.is_empty() && i + 1 < tokens.len() {
            let next = tokens[i + 1];
            if let Some(tgt_raw) = next.strip_prefix('/') {
                if !tgt_raw.is_empty() {
                    let p = parse_pair(&format!("{rest}/{tgt_raw}"));
                    if p.is_some() {
                        i += 1;
                    }
                    p
                } else if i + 2 < tokens.len() {
                    let p = parse_pair(&format!("{rest}/{}", tokens[i + 2]));
                    if p.is_some() {
                        i += 2;
                    }
                    p
                } else {
                    None
                }
            } else {
                None
            }
        } else {
            None
        };

        if let Some(t) = parsed {
            match kind {
                "T0" | "T1" => temps.nozzles.push(t),
                "T" => {
                    if temps.nozzles.is_empty() {
                        temps.nozzles.push(t);
                    }
                }
                "B" => temps.bed = t,
                _ => {}
            }
        }
        i += 1;
    }
    temps
}

/// Parse `~M27` response text (e.g. `SD printing byte 1234/5678\r\nLayer: 12/150`).
pub fn parse_m27(resp: &str) -> LegacyProgress {
    let mut prog = LegacyProgress::default();
    for line in resp.lines().map(str::trim) {
        if let Some(idx) = line.find("byte ") {
            let tail = &line[idx + 5..];
            let pair = tail.split_whitespace().next().unwrap_or("");
            if let Some((a, b)) = pair.split_once('/') {
                prog.bytes_printed = a.parse().ok();
                prog.bytes_total = b.parse().ok();
            }
        } else if let Some(rest) = line.strip_prefix("Layer:") {
            if let Some((a, b)) = rest.trim().split_once('/') {
                prog.current_layer = a.trim().parse().ok();
                prog.total_layers = b.trim().parse().ok();
            }
        }
    }
    prog
}

/// Parse `~M114` response text (e.g. `X:100.0 Y:110.0 Z:5.2 A:0.0 B:0.0`).
pub fn parse_m114(resp: &str) -> Option<Position> {
    let mut pos = Position::default();
    let mut found = false;
    for token in resp.split_whitespace() {
        if let Some(v) = token.strip_prefix("X:") {
            if let Ok(n) = v.parse() {
                pos.x = n;
                found = true;
            }
        } else if let Some(v) = token.strip_prefix("Y:") {
            if let Ok(n) = v.parse() {
                pos.y = n;
                found = true;
            }
        } else if let Some(v) = token.strip_prefix("Z:") {
            if let Ok(n) = v.parse() {
                pos.z = n;
                found = true;
            }
        } else if let Some(v) = token.strip_prefix("A:") {
            pos.a = v.parse().ok();
        } else if let Some(v) = token.strip_prefix("B:") {
            pos.b = v.parse().ok();
        }
    }
    found.then_some(pos)
}

/// Parse `~M661` response bytes into [`FileEntry`] records.
///
/// Supports:
/// - Modern binary framing (observed on Adventurer 5M Pro `v5.2.1`):
///   `D\xaa\xaaD` + `u32 BE count` + `count × (::\xa3\xa3 + u32 BE utf8_len + UTF-8 path)`
///   preserving exact paths such as `/data/垫.3mf` or `/user/foo.gx`.
/// - Legacy ASCII/null-separated fallback scanning `/user/` and `/data/` entries.
pub fn parse_m661(raw: &[u8]) -> Vec<FileEntry> {
    if let Some(files) = parse_m661_binary(raw) {
        return files;
    }

    let mut files = Vec::new();
    for (marker, prefix_override) in [
        (b"/user/".as_slice(), Some("0:/user/")),
        (b"/data/".as_slice(), None),
    ] {
        let mut i = 0;
        while i + marker.len() < raw.len() {
            if &raw[i..i + marker.len()] == marker {
                let start = i + marker.len();
                let mut end = start;
                while end < raw.len()
                    && raw[end] != 0
                    && raw[end] != b'\r'
                    && raw[end] != b'\n'
                    && raw[end] >= 0x20
                {
                    end += 1;
                }
                if end > start {
                    let name = String::from_utf8_lossy(&raw[start..end]).trim().to_string();
                    if !name.is_empty() {
                        let path = match prefix_override {
                            Some(p) => format!("{p}{name}"),
                            None => format!("/data/{name}"),
                        };
                        files.push(FileEntry {
                            path,
                            name,
                            size_bytes: None,
                            modified: None,
                        });
                    }
                }
                i = end;
            } else {
                i += 1;
            }
        }
    }
    files
}

fn parse_m661_binary(raw: &[u8]) -> Option<Vec<FileEntry>> {
    let magic_pos = raw
        .windows(M661_LIST_MAGIC.len())
        .position(|w| w == M661_LIST_MAGIC)?;
    let mut cursor = magic_pos + M661_LIST_MAGIC.len();
    if raw.len() < cursor + 4 {
        return None;
    }
    let count = u32::from_be_bytes(raw[cursor..cursor + 4].try_into().ok()?) as usize;
    cursor += 4;
    if count > MAX_M661_BYTES / 8 {
        return None;
    }

    let mut files = Vec::with_capacity(count.min(1024));
    for _ in 0..count {
        if raw.len() < cursor + 8 {
            break;
        }
        if &raw[cursor..cursor + 4] != M661_ENTRY_MAGIC {
            break;
        }
        let path_len = u32::from_be_bytes(raw[cursor + 4..cursor + 8].try_into().ok()?) as usize;
        cursor += 8;
        if path_len > MAX_M661_BYTES || raw.len() < cursor + path_len {
            break;
        }
        let path = String::from_utf8_lossy(&raw[cursor..cursor + path_len])
            .trim()
            .to_string();
        cursor += path_len;
        if !path.is_empty() {
            let name = path.rsplit('/').next().unwrap_or(&path).to_string();
            files.push(FileEntry {
                path,
                name,
                size_bytes: None,
                modified: None,
            });
        }
    }
    Some(files)
}

/// Async client for FlashForge's legacy TCP 8899 G/M-code protocol.
pub struct LegacyTcpClient {
    addr: SocketAddr,
    timeout: Duration,
    stream: Mutex<Option<TcpStream>>,
}

impl LegacyTcpClient {
    pub fn new(addr: SocketAddr) -> Self {
        Self {
            addr,
            timeout: Duration::from_secs(10),
            stream: Mutex::new(None),
        }
    }

    pub fn with_timeout(mut self, timeout: Duration) -> Self {
        self.timeout = timeout;
        self
    }

    /// Connect to TCP 8899 and request control session via `~M601 S1\r\n`.
    pub async fn connect(&self) -> Result<()> {
        let mut guard = self.stream.lock().await;
        if guard.is_some() {
            return Ok(());
        }
        let connect_timeout = self.timeout.min(Duration::from_secs(4));
        let mut stream = tokio::time::timeout(connect_timeout, TcpStream::connect(self.addr))
            .await
            .map_err(|_| PrinterError::Timeout(format!("TCP connect {}", self.addr)))?
            .map_err(|e| PrinterError::Connection(format!("TCP connect {}: {e}", self.addr)))?;
        let resp = Self::send_on_stream(&mut stream, "~M601 S1\r\n", self.timeout).await?;
        let text = String::from_utf8_lossy(&resp);
        let lower = text.to_ascii_lowercase();
        let explicit_reject = lower.contains("control failed")
            || lower.contains("denied")
            || lower.contains("busy")
            || (lower.contains("error") && !lower.contains("success"));
        let has_ok_or_success = lower.contains("control success")
            || lower.contains("success")
            || lower.lines().any(|l| l.trim().eq_ignore_ascii_case("ok"));
        if explicit_reject || !has_ok_or_success {
            return Err(PrinterError::Rejected(format!("M601 failed: {}", text.trim())));
        }
        *guard = Some(stream);
        Ok(())
    }

    /// Release control session (`~M602\r\n`) and close socket.
    pub async fn disconnect(&self) -> Result<()> {
        let mut guard = self.stream.lock().await;
        if let Some(mut stream) = guard.take() {
            let _ = Self::send_on_stream(&mut stream, "~M602\r\n", self.timeout).await;
            let _ = stream.shutdown().await;
        }
        Ok(())
    }

    /// Send a raw command (automatically wraps `~` prefix and `\r\n` terminator if absent).
    pub async fn send_command(&self, cmd: &str) -> Result<String> {
        let raw = self.send_command_bytes(cmd).await?;
        Ok(String::from_utf8_lossy(&raw).into_owned())
    }

    pub async fn send_command_bytes(&self, cmd: &str) -> Result<Vec<u8>> {
        let trimmed = cmd.trim();
        ensure_safe_tcp_arg(trimmed)?;
        let formatted = if trimmed.starts_with('~') {
            format!("{trimmed}\r\n")
        } else {
            format!("~{trimmed}\r\n")
        };
        let mut guard = self.stream.lock().await;
        // Take ownership before any await so future cancellation (e.g. tokio::time::timeout)
        // drops the in-flight TCP socket instead of leaving stale unread replies in self.stream.
        let mut stream = guard
            .take()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;
        let res = Self::send_on_stream(&mut stream, &formatted, self.timeout).await;
        if res.is_ok() {
            *guard = Some(stream);
        }
        res
    }

    async fn send_on_stream(
        stream: &mut TcpStream,
        payload: &str,
        timeout: Duration,
    ) -> Result<Vec<u8>> {
        stream.write_all(payload.as_bytes()).await?;
        stream.flush().await?;
        Self::read_until_ok(stream, timeout).await
    }

    async fn read_until_ok(stream: &mut TcpStream, timeout: Duration) -> Result<Vec<u8>> {
        let mut out = Vec::new();
        let mut buf = [0u8; 4096];
        let deadline = tokio::time::Instant::now() + timeout;
        loop {
            let remain = deadline.saturating_duration_since(tokio::time::Instant::now());
            if remain.is_zero() {
                let partial = String::from_utf8_lossy(&out);
                return Err(PrinterError::Timeout(format!(
                    "waiting for TCP 8899 ok (partial={})",
                    partial.trim()
                )));
            }
            match tokio::time::timeout(remain, stream.read(&mut buf)).await {
                Ok(Ok(0)) => {
                    let partial = String::from_utf8_lossy(&out);
                    return Err(PrinterError::Connection(format!(
                        "TCP 8899 peer closed connection before ok (partial={})",
                        partial.trim()
                    )));
                }
                Ok(Ok(n)) => {
                    out.extend_from_slice(&buf[..n]);
                    if out.ends_with(b"ok\r\n")
                        || out.ends_with(b"ok\n")
                        || out.ends_with(b"OK\r\n")
                        || out.ends_with(b"OK\n")
                        || out.windows(4).any(|w| w == b"\nok\r")
                        || out.windows(5).any(|w| w == b"\r\nok\r")
                        || out.windows(4).any(|w| w == b"\nOK\r")
                        || out.windows(5).any(|w| w == b"\r\nOK\r")
                    {
                        break;
                    }
                }
                Ok(Err(e)) => return Err(PrinterError::Io(e)),
                Err(_) => {
                    let partial = String::from_utf8_lossy(&out);
                    return Err(PrinterError::Timeout(format!(
                        "TCP 8899 read timeout before ok (partial={})",
                        partial.trim()
                    )));
                }
            }
        }
        Ok(out)
    }

    pub async fn machine_info(&self) -> Result<MachineInfo> {
        Ok(parse_m115(&self.send_command("~M115").await?))
    }

    pub async fn status(&self) -> Result<LegacyStatus> {
        Ok(parse_m119(&self.send_command("~M119").await?))
    }

    pub async fn temperatures(&self) -> Result<LegacyTemperatures> {
        Ok(parse_m105(&self.send_command("~M105").await?))
    }

    pub async fn progress(&self) -> Result<LegacyProgress> {
        Ok(parse_m27(&self.send_command("~M27").await?))
    }

    pub async fn position(&self) -> Result<Position> {
        let resp = self.send_command("~M114").await?;
        parse_m114(&resp).ok_or_else(|| PrinterError::Protocol(format!("bad M114: {resp}")))
    }

    pub async fn list_files(&self) -> Result<Vec<FileEntry>> {
        let mut guard = self.stream.lock().await;
        let mut stream = guard
            .take()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;
        let res = Self::send_binary_m661(&mut stream, "~M661\r\n", self.timeout).await;
        if res.is_ok() {
            *guard = Some(stream);
        }
        Ok(parse_m661(&res?))
    }

    /// Read `~M661` response supporting both modern `v5.2.1` binary framing
    /// (`CMD M661 Received.\r\nok\r\n` followed by `D\xaa\xaaD` + `u32 BE count` + entries with
    /// NO trailing `ok\r\n`) and legacy ASCII responses.
    async fn send_binary_m661(
        stream: &mut TcpStream,
        payload: &str,
        timeout: Duration,
    ) -> Result<Vec<u8>> {
        stream.write_all(payload.as_bytes()).await?;
        stream.flush().await?;

        let mut out = Vec::new();
        let mut buf = [0u8; 4096];
        let deadline = tokio::time::Instant::now() + timeout;
        let mut saw_ok_at: Option<tokio::time::Instant> = None;

        loop {
            let now = tokio::time::Instant::now();
            let remain = match saw_ok_at {
                Some(ok_time) => {
                    let followup = (ok_time + BINARY_FOLLOWUP_WAIT).saturating_duration_since(now);
                    followup.min(deadline.saturating_duration_since(now))
                }
                None => deadline.saturating_duration_since(now),
            };
            if remain.is_zero() {
                if !out.is_empty() {
                    break;
                }
                return Err(PrinterError::Timeout("waiting for TCP 8899 M661".into()));
            }
            match tokio::time::timeout(remain, stream.read(&mut buf)).await {
                Ok(Ok(0)) => {
                    if out.is_empty() {
                        return Err(PrinterError::Connection(
                            "TCP 8899 peer closed connection".into(),
                        ));
                    }
                    break;
                }
                Ok(Ok(n)) => {
                    if out.len() + n > MAX_M661_BYTES {
                        return Err(PrinterError::Protocol(format!(
                            "M661 response exceeded {MAX_M661_BYTES} bytes"
                        )));
                    }
                    out.extend_from_slice(&buf[..n]);

                    if let Some(done) = m661_binary_frame_complete(&out)? {
                        if done {
                            break;
                        }
                        // Binary header seen; wait for full deadline rather than followup window.
                        saw_ok_at = None;
                        continue;
                    }

                    if saw_ok_at.is_none()
                        && (out.ends_with(b"ok\r\n") || out.ends_with(b"ok\n"))
                    {
                        // Legacy ASCII responses already contain file paths before `ok\r\n`.
                        if out.windows(6).any(|w| w == b"/user/" || w == b"/data/") {
                            break;
                        }
                        saw_ok_at = Some(tokio::time::Instant::now());
                    }
                }
                Ok(Err(e)) => return Err(PrinterError::Io(e)),
                Err(_) => {
                    if !out.is_empty() {
                        break;
                    }
                    return Err(PrinterError::Timeout("TCP 8899 M661 read timeout".into()));
                }
            }
        }
        Ok(out)
    }

    /// Fetch a file thumbnail over TCP 8899 (`~M662`).
    ///
    /// Preserves explicit `/data/...`, `/user/...`, or `0:/...` paths verbatim (required on
    /// firmware `v5.2.1` where files reside under `/data/<name>` and `/user/<name>` returns
    /// `File not exists`). Bare filenames without a path prefix default to `0:/user/<name>`.
    pub async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>> {
        ensure_safe_tcp_path(filename)?;
        let path = normalize_m662_path(filename);
        let payload = format!("~M662 {path}\r\n");
        let mut guard = self.stream.lock().await;
        let mut stream = guard
            .take()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;
        let res = Self::send_binary_m662(&mut stream, &payload, self.timeout).await;
        if res.is_ok() {
            *guard = Some(stream);
        }
        parse_m662(&res?)
    }

    /// Read `~M662` response supporting:
    /// - Modern `v5.2.1` binary framing: `CMD M662 Received.\r\nok\r\n` + `**\xa2\xa2` +
    ///   `u32 BE payload_len` + exact `payload_len` bytes (NO trailing `ok\r\n`).
    /// - Immediate error replies (`File not exists`, `Control failed`, etc.).
    /// - Legacy unframed PNG responses terminated by `IEND` + `ok\r\n`.
    async fn send_binary_m662(
        stream: &mut TcpStream,
        payload: &str,
        timeout: Duration,
    ) -> Result<Vec<u8>> {
        const PNG_MAGIC: &[u8] = b"\x89PNG\r\n\x1a\n";
        const PNG_IEND: &[u8] = b"IEND\xaeB`\x82";

        stream.write_all(payload.as_bytes()).await?;
        stream.flush().await?;

        let mut out = Vec::new();
        let mut buf = [0u8; 4096];
        let deadline = tokio::time::Instant::now() + timeout;
        let mut saw_ok_at: Option<tokio::time::Instant> = None;

        loop {
            let now = tokio::time::Instant::now();
            let remain = match saw_ok_at {
                Some(ok_time) => {
                    let followup = (ok_time + BINARY_FOLLOWUP_WAIT).saturating_duration_since(now);
                    followup.min(deadline.saturating_duration_since(now))
                }
                None => deadline.saturating_duration_since(now),
            };
            if remain.is_zero() {
                if !out.is_empty() {
                    break;
                }
                return Err(PrinterError::Timeout("waiting for TCP 8899 M662".into()));
            }
            match tokio::time::timeout(remain, stream.read(&mut buf)).await {
                Ok(Ok(0)) => {
                    if out.is_empty() {
                        return Err(PrinterError::Connection(
                            "TCP 8899 peer closed connection".into(),
                        ));
                    }
                    break;
                }
                Ok(Ok(n)) => {
                    if out.len() + n > MAX_M662_BYTES {
                        return Err(PrinterError::Protocol(format!(
                            "M662 response exceeded {MAX_M662_BYTES} bytes"
                        )));
                    }
                    out.extend_from_slice(&buf[..n]);

                    // 1. Real v5.2.1 binary framing: `**\xa2\xa2` + u32 BE len + exact bytes.
                    if let Some(pos) = out
                        .windows(M662_THUMB_MAGIC.len())
                        .position(|w| w == M662_THUMB_MAGIC)
                    {
                        saw_ok_at = None;
                        if out.len() >= pos + 8 {
                            let len = u32::from_be_bytes(
                                out[pos + 4..pos + 8].try_into().expect("4 bytes"),
                            ) as usize;
                            let total_needed = pos + 8 + len;
                            if len > MAX_M662_BYTES || total_needed > MAX_M662_BYTES {
                                return Err(PrinterError::Protocol(format!(
                                    "M662 declared payload {len} bytes exceeds {MAX_M662_BYTES} byte limit"
                                )));
                            }
                            if out.len() >= total_needed {
                                break;
                            }
                        }
                        continue;
                    }

                    // 2. Legacy unframed PNG (may contain embedded `\nok\r` bytes).
                    if let Some(png_start) =
                        out.windows(PNG_MAGIC.len()).position(|w| w == PNG_MAGIC)
                    {
                        saw_ok_at = None;
                        if let Some(iend_rel) = out[png_start..]
                            .windows(PNG_IEND.len())
                            .position(|w| w == PNG_IEND)
                        {
                            let after_iend = &out[png_start + iend_rel + PNG_IEND.len()..];
                            if after_iend.ends_with(b"ok\r\n") || after_iend.ends_with(b"ok\n") {
                                break;
                            }
                        }
                        continue;
                    }

                    // 3. Immediate text error replies (e.g. `File not exists`).
                    let text_lower = String::from_utf8_lossy(&out).to_ascii_lowercase();
                    let is_err = text_lower.contains("file not exists")
                        || text_lower.contains("no such file")
                        || text_lower.contains("control failed")
                        || text_lower.contains("error");
                    if is_err && out.ends_with(b"\n") {
                        break;
                    }

                    // 4. `CMD M662 Received.\r\nok\r\n` arrives before binary magic in next packet.
                    if saw_ok_at.is_none()
                        && (out.ends_with(b"ok\r\n") || out.ends_with(b"ok\n"))
                    {
                        saw_ok_at = Some(tokio::time::Instant::now());
                    }
                }
                Ok(Err(e)) => return Err(PrinterError::Io(e)),
                Err(_) => {
                    if !out.is_empty() {
                        break;
                    }
                    return Err(PrinterError::Timeout("TCP 8899 M662 read timeout".into()));
                }
            }
        }
        Ok(out)
    }

    pub async fn start_print(&self, filename: &str) -> Result<()> {
        ensure_safe_tcp_path(filename)?;
        let path = normalize_user_path(filename);
        let resp = self.send_command(&format!("~M23 {path}")).await?;
        ensure_tcp_cmd_ok("M23", &resp)
    }

    pub async fn resume(&self) -> Result<()> {
        let resp = self.send_command("~M24").await?;
        ensure_tcp_cmd_ok("M24", &resp)
    }

    pub async fn pause(&self) -> Result<()> {
        let resp = self.send_command("~M25").await?;
        ensure_tcp_cmd_ok("M25", &resp)
    }

    pub async fn cancel(&self) -> Result<()> {
        let resp = self.send_command("~M26").await?;
        ensure_tcp_cmd_ok("M26", &resp)
    }

    pub async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        if !temp_c.is_finite() || temp_c < 0.0 {
            return Err(PrinterError::Protocol(format!(
                "invalid nozzle temperature: {temp_c}"
            )));
        }
        let resp = self
            .send_command(&format!("~M104 S{} T{extruder_index}", temp_c.round() as i32))
            .await?;
        ensure_tcp_cmd_ok("M104", &resp)
    }

    pub async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        if !temp_c.is_finite() || temp_c < 0.0 {
            return Err(PrinterError::Protocol(format!(
                "invalid bed temperature: {temp_c}"
            )));
        }
        let resp = self
            .send_command(&format!("~M140 S{}", temp_c.round() as i32))
            .await?;
        ensure_tcp_cmd_ok("M140", &resp)
    }

    pub async fn set_fan_percent(&self, percent: u8) -> Result<()> {
        let (cmd, resp) = if percent == 0 {
            ("M107", self.send_command("~M107").await?)
        } else {
            let pwm = ((percent.min(100) as u16) * 255 / 100) as u8;
            ("M106", self.send_command(&format!("~M106 S{pwm}")).await?)
        };
        ensure_tcp_cmd_ok(cmd, &resp)
    }

    pub async fn set_led(&self, r: u8, g: u8, b: u8) -> Result<()> {
        let resp = self
            .send_command(&format!("~M146 r{r} g{g} b{b} F0"))
            .await?;
        ensure_tcp_cmd_ok("M146", &resp)
    }

    pub async fn home(&self) -> Result<()> {
        let resp = self.send_command("~G28").await?;
        ensure_tcp_cmd_ok("G28", &resp)
    }

    /// Execute an atomic relative jog (`~G91` -> `~G1` -> `~G90`) while holding the
    /// session lock so concurrent commands cannot interleave and `~G90` is always sent
    /// if `~G1` fails with a protocol/rejection error.
    pub async fn jog(&self, axis_char: char, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()> {
        let axis_upper = axis_char.to_ascii_uppercase();
        if !matches!(axis_upper, 'X' | 'Y' | 'Z' | 'E' | 'A' | 'B') {
            return Err(PrinterError::Protocol(format!(
                "invalid jog axis: {axis_char}"
            )));
        }
        if !distance_mm.is_finite() || !feedrate_mm_per_min.is_finite() || feedrate_mm_per_min <= 0.0
        {
            return Err(PrinterError::Protocol(format!(
                "invalid jog parameters: distance={distance_mm}, feedrate={feedrate_mm_per_min}"
            )));
        }
        let mut guard = self.stream.lock().await;
        let mut stream = guard
            .take()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;

        // 1. Enter relative mode.
        let g91_resp = Self::send_on_stream(&mut stream, "~G91\r\n", self.timeout).await?;
        let g91_text = String::from_utf8_lossy(&g91_resp);
        if let Err(e) = ensure_tcp_cmd_ok("G91", &g91_text) {
            *guard = Some(stream);
            return Err(e);
        }

        // 2. Move relative distance. On transport error drop the stream immediately;
        //    otherwise ALWAYS issue ~G90 to restore absolute positioning.
        let g1_cmd = format!("~G1 {axis_upper}{distance_mm:.3} F{feedrate_mm_per_min:.0}\r\n");
        let g1_res = match Self::send_on_stream(&mut stream, &g1_cmd, self.timeout).await {
            Ok(bytes) => {
                let text = String::from_utf8_lossy(&bytes);
                ensure_tcp_cmd_ok("G1", &text)
            }
            Err(e) => {
                // Stream may be out of sync or dead; do not restore into guard.
                return Err(e);
            }
        };

        // 3. Always restore absolute positioning when the wire is still synchronized.
        let g90_res = match Self::send_on_stream(&mut stream, "~G90\r\n", self.timeout).await {
            Ok(bytes) => {
                let text = String::from_utf8_lossy(&bytes);
                *guard = Some(stream);
                ensure_tcp_cmd_ok("G90", &text)
            }
            Err(e) => return Err(e),
        };

        g1_res.and(g90_res)
    }

    /// Upload a file using `~M28`, 4096-byte `0x5a5aa5a5`-framed CRC32 chunks, and `~M29`.
    pub async fn upload_file(&self, filename: &str, data: &[u8]) -> Result<()> {
        ensure_safe_tcp_path(filename)?;
        let path = normalize_user_path(filename);
        let mut guard = self.stream.lock().await;
        // Take ownership before awaiting so cancellation drops the out-of-sync stream.
        let mut stream = guard
            .take()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;

        let result: Result<()> = async {
            let start_cmd = format!("~M28 {} {path}\r\n", data.len());
            let start_resp = Self::send_on_stream(&mut stream, &start_cmd, self.timeout).await?;
            let start_text = String::from_utf8_lossy(&start_resp);
            ensure_tcp_cmd_ok("M28", &start_text)?;

            for (idx, chunk) in data.chunks(CHUNK_SIZE).enumerate() {
                let pkt = build_upload_packet(idx as u32, chunk)?;
                stream.write_all(&pkt).await?;
                stream.flush().await?;
                let ack = Self::read_until_ok(&mut stream, self.timeout).await?;
                let ack_text = String::from_utf8_lossy(&ack);
                ensure_tcp_cmd_ok(&format!("M28 chunk {idx}"), &ack_text)
                    .map_err(|e| PrinterError::Protocol(e.to_string()))?;
            }

            let end_resp = Self::send_on_stream(&mut stream, "~M29\r\n", self.timeout).await?;
            let end_text = String::from_utf8_lossy(&end_resp);
            ensure_tcp_cmd_ok("M29", &end_text)?;
            Ok(())
        }
        .await;
        if result.is_ok() {
            *guard = Some(stream);
        }
        result
    }
}

/// Inspect a TCP 8899 command reply for firmware rejections or missing `ok`.
fn ensure_tcp_cmd_ok(cmd_name: &str, resp: &str) -> Result<()> {
    let lower = resp.to_ascii_lowercase();
    let has_ok = lower.lines().any(|line| {
        let t = line.trim();
        t == "ok" || t.ends_with(" ok")
    });
    let reject_line = lower.lines().map(str::trim).find(|line| {
        if line.is_empty() || line.starts_with("cmd ") {
            return false;
        }
        if line.contains("no error") || line.contains("error: 0") || line.contains("error:0") {
            return false;
        }
        line.contains("control failed")
            || line.contains("access denied")
            || line.contains("denied")
            || line.contains("printer busy")
            || line.contains("is busy")
            || *line == "busy"
            || line.contains("file not exists")
            || line.contains("no such file")
            || line.contains("file not found")
            || line.contains("open failed")
            || line.contains("no space")
            || line.contains("not enough space")
            || line.contains("sd card full")
            || line.contains("crc error")
            || line.contains("resend")
            || line.contains("failed")
            || line.contains("error")
    });
    if let Some(reason) = reject_line {
        return Err(PrinterError::Rejected(format!(
            "{cmd_name} rejected: {reason}"
        )));
    }
    if !has_ok {
        return Err(PrinterError::Protocol(format!(
            "{cmd_name} missing ok terminator: {}",
            resp.trim()
        )));
    }
    Ok(())
}

fn m661_binary_frame_complete(out: &[u8]) -> Result<Option<bool>> {
    let Some(magic_pos) = out
        .windows(M661_LIST_MAGIC.len())
        .position(|w| w == M661_LIST_MAGIC)
    else {
        return Ok(None);
    };
    let mut cursor = magic_pos + M661_LIST_MAGIC.len();
    if out.len() < cursor + 4 {
        return Ok(Some(false));
    }
    let count = u32::from_be_bytes(out[cursor..cursor + 4].try_into().expect("4 bytes")) as usize;
    cursor += 4;
    if count > MAX_M661_BYTES / 8 {
        return Err(PrinterError::Protocol(format!(
            "M661 declared entry count {count} exceeds limit"
        )));
    }
    for _ in 0..count {
        if out.len() < cursor + 8 {
            return Ok(Some(false));
        }
        if &out[cursor..cursor + 4] != M661_ENTRY_MAGIC {
            return Err(PrinterError::Protocol(
                "invalid M661 binary entry marker".into(),
            ));
        }
        let path_len =
            u32::from_be_bytes(out[cursor + 4..cursor + 8].try_into().expect("4 bytes")) as usize;
        cursor += 8;
        if path_len > MAX_M661_BYTES {
            return Err(PrinterError::Protocol(format!(
                "M661 entry length {path_len} exceeds limit"
            )));
        }
        if out.len() < cursor + path_len {
            return Ok(Some(false));
        }
        cursor += path_len;
    }
    Ok(Some(true))
}

/// Reject CR/LF/NUL and other control characters that could inject extra G/M-code lines
/// into the TCP 8899 control session.
pub fn ensure_safe_tcp_arg(s: &str) -> Result<()> {
    if s.chars().any(|c| c.is_control()) {
        return Err(PrinterError::Protocol(
            "TCP 8899 command contains forbidden control characters".into(),
        ));
    }
    Ok(())
}

/// Validate a file path embedded in `~M23`/`~M28`/`~M662`: no control chars, no `..` segments,
/// no backslashes, and not empty.
pub fn ensure_safe_tcp_path(path: &str) -> Result<()> {
    ensure_safe_tcp_arg(path)?;
    if path.trim().is_empty() || path.contains('\\') || path.split('/').any(|seg| seg == "..") {
        return Err(PrinterError::Protocol(
            "TCP 8899 file path rejected (empty, backslash, or traversal)".into(),
        ));
    }
    Ok(())
}

fn normalize_user_path(filename: &str) -> String {
    if filename.starts_with("0:/") {
        filename.to_string()
    } else if let Some(stripped) = filename.strip_prefix('/') {
        format!("0:/{stripped}")
    } else {
        format!("0:/user/{filename}")
    }
}

fn normalize_m662_path(filename: &str) -> String {
    if filename.starts_with("/data/")
        || filename.starts_with("/user/")
        || filename.starts_with("0:/")
        || filename.starts_with('/')
    {
        filename.to_string()
    } else {
        format!("0:/user/{filename}")
    }
}

/// Extract image bytes (PNG or JPEG) from a raw `~M662` response.
///
/// Supports:
/// - Modern `v5.2.1` binary framing (`**\xa2\xa2` + `u32 BE payload_len` + raw image bytes).
/// - Legacy unframed PNG/JPEG responses with trailing `ok\r\n`.
pub fn parse_m662(raw: &[u8]) -> Result<Vec<u8>> {
    const PNG_MAGIC: &[u8] = b"\x89PNG\r\n\x1a\n";
    const PNG_IEND: &[u8] = b"IEND\xaeB`\x82";

    if let Some(pos) = raw
        .windows(M662_THUMB_MAGIC.len())
        .position(|w| w == M662_THUMB_MAGIC)
    {
        if raw.len() < pos + 8 {
            return Err(PrinterError::Protocol(
                "truncated M662 binary header".into(),
            ));
        }
        let len = u32::from_be_bytes(raw[pos + 4..pos + 8].try_into().expect("4 bytes")) as usize;
        let end = pos + 8 + len;
        if len > MAX_M662_BYTES || end > raw.len() {
            return Err(PrinterError::Protocol(format!(
                "truncated or oversized M662 binary payload (len={len}, available={})",
                raw.len().saturating_sub(pos + 8)
            )));
        }
        return Ok(raw[pos + 8..end].to_vec());
    }

    if let Some(png_start) = raw.windows(PNG_MAGIC.len()).position(|w| w == PNG_MAGIC) {
        let slice = &raw[png_start..];
        if let Some(iend_rel) = slice.windows(PNG_IEND.len()).position(|w| w == PNG_IEND) {
            return Ok(slice[..iend_rel + PNG_IEND.len()].to_vec());
        }
        return Ok(strip_trailing_ok(slice).to_vec());
    }

    if let Some(jpg_start) = raw.windows(2).position(|w| w == [0xFF, 0xD8]) {
        let slice = &raw[jpg_start..];
        if let Some(eoi_rel) = slice[2..].windows(2).position(|w| w == [0xFF, 0xD9]) {
            return Ok(slice[..2 + eoi_rel + 2].to_vec());
        }
        return Ok(strip_trailing_ok(slice).to_vec());
    }

    let text = String::from_utf8_lossy(raw);
    let lower = text.to_ascii_lowercase();
    if lower.contains("file not exists")
        || lower.contains("no such file")
        || lower.contains("error")
        || lower.contains("failed")
    {
        return Err(PrinterError::Rejected(format!("M662 failed: {}", text.trim())));
    }
    Err(PrinterError::Protocol("missing image payload in M662 response".into()))
}

fn strip_trailing_ok(data: &[u8]) -> &[u8] {
    for suffix in [b"\r\nok\r\n".as_slice(), b"\nok\r\n", b"\r\nok\n", b"\nok\n", b"ok\r\n", b"ok\n"] {
        if let Some(stripped) = data.strip_suffix(suffix) {
            return stripped;
        }
    }
    data
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_m115_m119_m105_m27_m114_m661() {
        let m115 = "CMD M115 Received.\r\nMachine Type: FlashForge Adventurer 4\r\nMachine Name: Adv4-Lab\r\nFirmware: v2.2.4\r\nSN: SNFF123456\r\nX: 220 Y: 200 Z: 250\r\nTool Count: 1\r\nMac Address: 00:11:22:33:44:55\r\nok\r\n";
        let info = parse_m115(m115);
        assert_eq!(info.machine_name.as_deref(), Some("Adv4-Lab"));
        assert_eq!(info.serial_number.as_deref(), Some("SNFF123456"));
        assert_eq!(info.build_volume, Some((220, 200, 250)));

        let m119 = "CMD M119 Received.\r\nMachineStatus: BUILDING_FROM_SD\r\nMoveMode: MOVING\r\nLED: 1\r\nCurrentFile: cube.gx\r\nok\r\n";
        let st = parse_m119(m119);
        assert_eq!(st.parsed_state(), PrinterState::Printing);
        assert_eq!(st.led_on, Some(true));
        assert_eq!(st.current_file.as_deref(), Some("cube.gx"));

        let m105 = "CMD M105 Received.\r\nT0:205.5/210.0 T1:25.0/0.0 B:60.2/60.0\r\nok\r\n";
        let temps = parse_m105(m105);
        assert_eq!(temps.nozzles.len(), 2);
        assert!((temps.nozzles[0].current - 205.5).abs() < 0.01);
        assert!((temps.bed.target - 60.0).abs() < 0.01);

        let m27 = "CMD M27 Received.\r\nSD printing byte 500/1000\r\nLayer: 10/50\r\nok\r\n";
        let p = parse_m27(m27);
        assert_eq!(p.bytes_printed, Some(500));
        assert_eq!(p.bytes_total, Some(1000));
        assert_eq!(p.current_layer, Some(10));
        assert_eq!(p.total_layers, Some(50));

        let m114 = "CMD M114 Received.\r\nX:10.5 Y:20.0 Z:5.25 A:1.0 B:0.0\r\nok\r\n";
        let pos = parse_m114(m114).unwrap();
        assert!((pos.z - 5.25).abs() < 0.001);

        let m661 = b"\x00\x00/user/benchy.gx\x00/user/vase.gcode\r\nok\r\n";
        let files = parse_m661(m661);
        assert_eq!(files.len(), 2);
        assert_eq!(files[0].name, "benchy.gx");
        assert_eq!(files[1].path, "0:/user/vase.gcode");
    }

    #[test]
    fn parses_m105_with_spaces_around_slash_and_pwm_suffix() {
        let temps = parse_m105("CMD M105 Received.\r\nT0:200.5 /210.0 T1:25.0 / 0.0@0 B:59.8 /60.0\r\nok\r\n");
        assert_eq!(temps.nozzles.len(), 2);
        assert!((temps.nozzles[0].current - 200.5).abs() < 0.01);
        assert!((temps.nozzles[0].target - 210.0).abs() < 0.01);
        assert!((temps.nozzles[1].current - 25.0).abs() < 0.01);
        assert!((temps.nozzles[1].target - 0.0).abs() < 0.01);
        assert!((temps.bed.current - 59.8).abs() < 0.01);
        assert!((temps.bed.target - 60.0).abs() < 0.01);
    }

    #[test]
    fn ensure_tcp_cmd_ok_detects_rejections_and_missing_ok() {
        assert!(ensure_tcp_cmd_ok("M23", "CMD M23 Received.\r\nok\r\n").is_ok());
        assert!(ensure_tcp_cmd_ok("M28 chunk 0", "N0 ok\r\n").is_ok());
        assert!(ensure_tcp_cmd_ok("M25", "CMD M25 Received.\r\nNo error\r\nok\r\n").is_ok());

        for bad in [
            "CMD M23 Received.\r\nControl failed.\r\nok\r\n",
            "CMD M23 Received.\r\nError: File not found\r\nok\r\n",
            "CMD M25 Received.\r\nPrinter busy\r\nok\r\n",
            "CMD M28 Received.\r\nSD card full\r\nok\r\n",
            "CMD M29 Received.\r\nFailed to save file\r\nok\r\n",
        ] {
            assert!(
                matches!(ensure_tcp_cmd_ok("CMD", bad), Err(PrinterError::Rejected(_))),
                "expected Rejected for {bad:?}"
            );
        }
        assert!(matches!(
            ensure_tcp_cmd_ok("M23", "CMD M23 Received.\r\n"),
            Err(PrinterError::Protocol(_))
        ));
    }

    #[test]
    fn rejects_gcode_injection_via_control_chars_and_traversal() {
        assert!(ensure_safe_tcp_arg("~M23 0:/user/a.gx").is_ok());
        assert!(ensure_safe_tcp_arg("~M23 a.gx\r\n~M104 S300").is_err());
        assert!(ensure_safe_tcp_arg("~M23 a.gx\n~G28").is_err());
        assert!(ensure_safe_tcp_arg("~M23 a\0").is_err());
        assert!(ensure_safe_tcp_path("/data/benchy.gx").is_ok());
        assert!(ensure_safe_tcp_path("benchy.gx").is_ok());
        assert!(ensure_safe_tcp_path("../../etc/passwd").is_err());
        assert!(ensure_safe_tcp_path("a.gx\r\n~M104 S300").is_err());
        assert!(ensure_safe_tcp_path("").is_err());
    }

    #[test]
    fn binary_upload_packet_big_endian_and_crc_excludes_padding() {
        let payload = b"G28\nG1 X10 Y10\n";
        let pkt = build_upload_packet(3, payload).unwrap();
        assert_eq!(pkt.len(), HEADER_SIZE + CHUNK_SIZE);
        assert_eq!(&pkt[0..4], &PACKET_MAGIC);
        assert_eq!(u32::from_be_bytes(pkt[4..8].try_into().unwrap()), 3);
        assert_eq!(
            u32::from_be_bytes(pkt[8..12].try_into().unwrap()),
            payload.len() as u32
        );
        let expected_crc = crc32fast::hash(payload);
        assert_eq!(
            u32::from_be_bytes(pkt[12..16].try_into().unwrap()),
            expected_crc
        );
        assert_eq!(&pkt[16..16 + payload.len()], payload);
        assert!(pkt[16 + payload.len()..].iter().all(|&b| b == 0));
    }
}
