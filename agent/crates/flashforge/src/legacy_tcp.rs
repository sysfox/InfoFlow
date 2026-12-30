use std::net::SocketAddr;
use std::time::Duration;

use printer_core::{FileEntry, PrinterError, PrinterState, Result, Temperature};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::Mutex;

/// Fixed magic bytes starting every binary file-transfer packet on TCP 8899.
pub const PACKET_MAGIC: [u8; 4] = [0x5A, 0x5A, 0xA5, 0xA5];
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

/// Parse `~M105` response text (e.g. `T0:200.0/210.0 T1:0.0/0.0 B:60.0/60.0`).
pub fn parse_m105(resp: &str) -> LegacyTemperatures {
    let mut temps = LegacyTemperatures::default();
    let parse_pair = |raw: &str| -> Option<Temperature> {
        let (cur, tgt) = raw.split_once('/')?;
        Some(Temperature::new(
            cur.trim().parse().ok()?,
            tgt.trim().parse().ok()?,
        ))
    };

    for token in resp.split_whitespace() {
        if let Some(rest) = token.strip_prefix("T0:") {
            if let Some(t) = parse_pair(rest) {
                temps.nozzles.push(t);
            }
        } else if let Some(rest) = token.strip_prefix("T1:") {
            if let Some(t) = parse_pair(rest) {
                temps.nozzles.push(t);
            }
        } else if let Some(rest) = token.strip_prefix("T:") {
            if temps.nozzles.is_empty() {
                if let Some(t) = parse_pair(rest) {
                    temps.nozzles.push(t);
                }
            }
        } else if let Some(rest) = token.strip_prefix("B:") {
            if let Some(t) = parse_pair(rest) {
                temps.bed = t;
            }
        }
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

/// Parse `~M661` raw binary/text response containing `/user/<filename>` entries.
pub fn parse_m661(raw: &[u8]) -> Vec<FileEntry> {
    let marker = b"/user/";
    let mut files = Vec::new();
    let mut i = 0;
    while i + marker.len() < raw.len() {
        if &raw[i..i + marker.len()] == marker {
            let start = i + marker.len();
            let mut end = start;
            while end < raw.len()
                && raw[end] >= 0x20
                && raw[end] < 0x7F
                && raw[end] != b'\r'
                && raw[end] != b'\n'
            {
                end += 1;
            }
            if end > start {
                let name = String::from_utf8_lossy(&raw[start..end]).trim().to_string();
                if !name.is_empty() {
                    files.push(FileEntry {
                        path: format!("0:/user/{name}"),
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
    files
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
        if text.to_ascii_lowercase().contains("error") && !text.contains("Success") {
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
        let formatted = if trimmed.starts_with('~') {
            format!("{trimmed}\r\n")
        } else {
            format!("~{trimmed}\r\n")
        };
        let mut guard = self.stream.lock().await;
        let stream = guard
            .as_mut()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;
        let res = Self::send_on_stream(stream, &formatted, self.timeout).await;
        if res.is_err() {
            *guard = None;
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
                if !out.is_empty() {
                    break;
                }
                return Err(PrinterError::Timeout("waiting for TCP 8899 ok".into()));
            }
            match tokio::time::timeout(remain, stream.read(&mut buf)).await {
                Ok(Ok(0)) => {
                    if out.is_empty() {
                        return Err(PrinterError::Connection("TCP 8899 peer closed connection".into()));
                    }
                    break;
                }
                Ok(Ok(n)) => {
                    out.extend_from_slice(&buf[..n]);
                    if out.ends_with(b"ok\r\n")
                        || out.ends_with(b"ok\n")
                        || out.windows(4).any(|w| w == b"\nok\r")
                        || out.windows(5).any(|w| w == b"\r\nok\r")
                    {
                        break;
                    }
                }
                Ok(Err(e)) => return Err(PrinterError::Io(e)),
                Err(_) => {
                    if !out.is_empty() {
                        break;
                    }
                    return Err(PrinterError::Timeout("TCP 8899 read timeout".into()));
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
        let raw = self.send_command_bytes("~M661").await?;
        Ok(parse_m661(&raw))
    }

    pub async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>> {
        let path = normalize_user_path(filename);
        self.send_command_bytes(&format!("~M662 {path}")).await
    }

    pub async fn start_print(&self, filename: &str) -> Result<()> {
        let path = normalize_user_path(filename);
        self.send_command(&format!("~M23 {path}")).await?;
        Ok(())
    }

    pub async fn resume(&self) -> Result<()> {
        self.send_command("~M24").await?;
        Ok(())
    }

    pub async fn pause(&self) -> Result<()> {
        self.send_command("~M25").await?;
        Ok(())
    }

    pub async fn cancel(&self) -> Result<()> {
        self.send_command("~M26").await?;
        Ok(())
    }

    pub async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        self.send_command(&format!("~M104 S{} T{extruder_index}", temp_c.round() as i32))
            .await?;
        Ok(())
    }

    pub async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        self.send_command(&format!("~M140 S{}", temp_c.round() as i32))
            .await?;
        Ok(())
    }

    pub async fn set_fan_percent(&self, percent: u8) -> Result<()> {
        if percent == 0 {
            self.send_command("~M107").await?;
        } else {
            let pwm = ((percent.min(100) as u16) * 255 / 100) as u8;
            self.send_command(&format!("~M106 S{pwm}")).await?;
        }
        Ok(())
    }

    pub async fn set_led(&self, r: u8, g: u8, b: u8) -> Result<()> {
        self.send_command(&format!("~M146 r{r} g{g} b{b} F0"))
            .await?;
        Ok(())
    }

    pub async fn home(&self) -> Result<()> {
        self.send_command("~G28").await?;
        Ok(())
    }

    pub async fn jog(&self, axis_char: char, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()> {
        self.send_command("~G91").await?;
        self.send_command(&format!(
            "~G1 {axis_char}{distance_mm:.3} F{feedrate_mm_per_min:.0}"
        ))
        .await?;
        self.send_command("~G90").await?;
        Ok(())
    }

    /// Upload a file using `~M28`, 4096-byte `0x5a5aa5a5`-framed CRC32 chunks, and `~M29`.
    pub async fn upload_file(&self, filename: &str, data: &[u8]) -> Result<()> {
        let path = normalize_user_path(filename);
        let mut guard = self.stream.lock().await;
        let stream = guard
            .as_mut()
            .ok_or_else(|| PrinterError::Connection("TCP 8899 session not connected".into()))?;

        let start_cmd = format!("~M28 {} {path}\r\n", data.len());
        let start_resp = Self::send_on_stream(stream, &start_cmd, self.timeout).await?;
        let start_text = String::from_utf8_lossy(&start_resp);
        if start_text.to_ascii_lowercase().contains("error") {
            return Err(PrinterError::Rejected(format!("M28 rejected: {start_text}")));
        }

        for (idx, chunk) in data.chunks(CHUNK_SIZE).enumerate() {
            let pkt = build_upload_packet(idx as u32, chunk)?;
            stream.write_all(&pkt).await?;
            stream.flush().await?;
            let ack = Self::read_until_ok(stream, self.timeout).await?;
            let ack_text = String::from_utf8_lossy(&ack);
            if ack_text.to_ascii_lowercase().contains("error") {
                return Err(PrinterError::Protocol(format!(
                    "chunk {idx} rejected: {ack_text}"
                )));
            }
        }

        let end_resp = Self::send_on_stream(stream, "~M29\r\n", self.timeout).await?;
        let end_text = String::from_utf8_lossy(&end_resp);
        if end_text.to_ascii_lowercase().contains("error") {
            return Err(PrinterError::Rejected(format!("M29 rejected: {end_text}")));
        }
        Ok(())
    }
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
