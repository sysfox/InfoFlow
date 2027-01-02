use std::net::IpAddr;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use futures_util::StreamExt;
use printer_core::{CameraClient, CameraFrame, PrinterError, Result};
use reqwest::Client;

use tokio::sync::Mutex;

const SNAPSHOT_TIMEOUT: Duration = Duration::from_secs(2);
const SNAPSHOT_FALLBACK_TIMEOUT: Duration = Duration::from_secs(5);
const MAX_SNAPSHOT_BUFFER_BYTES: usize = 4 * 1024 * 1024;

type ByteStream = futures_util::stream::BoxStream<'static, reqwest::Result<bytes::Bytes>>;

/// MJPEG HTTP camera client for FlashForge printers (default port `8080`).
pub struct MjpegCameraClient {
    stream_url: String,
    snapshot_url: String,
    explicit_snapshot: bool,
    client: Client,
    buffer: Vec<u8>,
    stream: Mutex<Option<ByteStream>>,
}

impl MjpegCameraClient {
    pub fn from_ip(ip: IpAddr, port: u16) -> Self {
        Self::new(
            format!("http://{ip}:{port}/?action=stream"),
            format!("http://{ip}:{port}/?action=snapshot"),
        )
    }

    pub fn from_stream_url(stream_url: impl Into<String>) -> Self {
        let stream = stream_url.into();
        let derived = stream.replace("action=stream", "action=snapshot");
        Self::new(stream, derived)
    }

    /// Create an MJPEG camera client.
    ///
    /// By default `snapshot_url` is treated as derived/unverified (`explicit_snapshot = false`),
    /// so [`CameraClient::snapshot`] reads 1 JPEG frame directly from `stream_url` first without
    /// hitting `/?action=snapshot` (which stalls and can wedge FlashForge `v5.2.1` `mjpg-streamer`).
    /// Call [`Self::with_snapshot_url`] when a printer explicitly reports a dedicated snapshot URL.
    pub fn new(stream_url: impl Into<String>, snapshot_url: impl Into<String>) -> Self {
        let client = Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .build()
            .expect("failed to build MjpegCameraClient HTTP client");
        Self {
            stream_url: stream_url.into(),
            snapshot_url: snapshot_url.into(),
            explicit_snapshot: false,
            client,
            buffer: Vec::new(),
            stream: Mutex::new(None),
        }
    }

    /// Explicitly configure a verified dedicated snapshot URL so [`CameraClient::snapshot`]
    /// tries `snapshot_url` first (with a `2s` timeout) before falling back to `stream_url`.
    pub fn with_snapshot_url(mut self, snapshot_url: impl Into<String>) -> Self {
        self.snapshot_url = snapshot_url.into();
        self.explicit_snapshot = true;
        self
    }

    fn now_ms() -> u64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0)
    }

    /// Append `chunk` unless it would push `buffer` past [`MAX_SNAPSHOT_BUFFER_BYTES`];
    /// on overflow the buffer is cleared so memory is released.
    fn append_bounded(buffer: &mut Vec<u8>, chunk: &[u8]) -> std::result::Result<(), ()> {
        if buffer.len().saturating_add(chunk.len()) > MAX_SNAPSHOT_BUFFER_BYTES {
            *buffer = Vec::new();
            return Err(());
        }
        buffer.extend_from_slice(chunk);
        Ok(())
    }

    fn try_extract_jpeg(buffer: &mut Vec<u8>) -> Option<Vec<u8>> {
        let start = buffer.windows(2).position(|w| w == [0xFF, 0xD8])?;
        let end_rel = buffer[start + 2..]
            .windows(2)
            .position(|w| w == [0xFF, 0xD9])?;
        let end = start + 2 + end_rel + 2;
        let frame = buffer[start..end].to_vec();
        buffer.drain(..end);
        Some(frame)
    }
}

#[async_trait]
impl CameraClient for MjpegCameraClient {
    async fn next_frame(&mut self) -> Result<CameraFrame> {
        let stream_guard = self.stream.get_mut();
        if stream_guard.is_none() {
            let resp = self
                .client
                .get(&self.stream_url)
                .send()
                .await
                .map_err(|e| PrinterError::Http(format!("MJPEG stream: {e}")))?;
            if !resp.status().is_success() {
                return Err(PrinterError::Http(format!(
                    "MJPEG stream HTTP {}",
                    resp.status()
                )));
            }
            *stream_guard = Some(Box::pin(resp.bytes_stream()));
        }

        loop {
            if let Some(jpeg_bytes) = Self::try_extract_jpeg(&mut self.buffer) {
                return Ok(CameraFrame {
                    jpeg_bytes,
                    timestamp_ms: Self::now_ms(),
                });
            }
            let chunk = match stream_guard
                .as_mut()
                .expect("stream initialized")
                .next()
                .await
            {
                Some(Ok(bytes)) => bytes,
                Some(Err(e)) => {
                    *stream_guard = None;
                    return Err(PrinterError::Http(format!("MJPEG read: {e}")));
                }
                None => {
                    *stream_guard = None;
                    return Err(PrinterError::Connection("MJPEG stream closed".into()));
                }
            };
            if Self::append_bounded(&mut self.buffer, &chunk).is_err() {
                *stream_guard = None;
                return Err(PrinterError::Protocol(
                    "MJPEG frame buffer exceeded 4 MiB without a complete JPEG".into(),
                ));
            }
        }
    }

    async fn snapshot(&mut self) -> Result<CameraFrame> {
        // Match Flash Studio Desktop (Orca-Flashforge.dll 0x6c3d000): unless a dedicated
        // snapshot URL was explicitly configured, grab 1 JPEG frame directly from the MJPEG
        // stream first so unsupported `/?action=snapshot` never stalls/wedges v5.2.1 mjpg-streamer.
        if !self.explicit_snapshot {
            match self.snapshot_from_mjpeg_stream().await {
                Ok(frame) => return Ok(frame),
                Err(stream_err) => {
                    if self.snapshot_url != self.stream_url {
                        if let Some(jpeg_bytes) = self.try_primary_snapshot().await {
                            return Ok(CameraFrame {
                                jpeg_bytes,
                                timestamp_ms: Self::now_ms(),
                            });
                        }
                    }
                    return Err(stream_err);
                }
            }
        }

        if let Some(jpeg_bytes) = self.try_primary_snapshot().await {
            return Ok(CameraFrame {
                jpeg_bytes,
                timestamp_ms: Self::now_ms(),
            });
        }
        self.snapshot_from_mjpeg_stream().await
    }
}

impl MjpegCameraClient {
    async fn try_primary_snapshot(&self) -> Option<Vec<u8>> {
        tokio::time::timeout(SNAPSHOT_TIMEOUT, async {
            let resp = self.client.get(&self.snapshot_url).send().await.ok()?;
            if !resp.status().is_success() {
                return None;
            }
            let bytes = resp.bytes().await.ok()?;
            (!bytes.is_empty()).then(|| bytes.to_vec())
        })
        .await
        .ok()
        .flatten()
    }

    async fn snapshot_from_mjpeg_stream(&self) -> Result<CameraFrame> {
        tokio::time::timeout(SNAPSHOT_FALLBACK_TIMEOUT, async {
            let resp = self
                .client
                .get(&self.stream_url)
                .send()
                .await
                .map_err(|e| PrinterError::Http(format!("MJPEG snapshot fallback: {e}")))?;
            if !resp.status().is_success() {
                return Err(PrinterError::Http(format!(
                    "MJPEG snapshot fallback HTTP {}",
                    resp.status()
                )));
            }
            let mut body = resp.bytes_stream();
            let mut buf = Vec::new();
            while let Some(item) = body.next().await {
                let chunk = item.map_err(|e| {
                    PrinterError::Http(format!("MJPEG snapshot fallback read: {e}"))
                })?;
                if buf.len() + chunk.len() > MAX_SNAPSHOT_BUFFER_BYTES {
                    return Err(PrinterError::Protocol(
                        "MJPEG snapshot fallback buffer exceeded 4 MiB".into(),
                    ));
                }
                buf.extend_from_slice(&chunk);
                if let Some(jpeg_bytes) = Self::try_extract_jpeg(&mut buf) {
                    return Ok(CameraFrame {
                        jpeg_bytes,
                        timestamp_ms: Self::now_ms(),
                    });
                }
            }
            Err(PrinterError::Connection(
                "MJPEG snapshot fallback stream closed without JPEG frame".into(),
            ))
        })
        .await
        .map_err(|_| PrinterError::Timeout("MJPEG snapshot fallback timeout".into()))?
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn append_bounded_caps_buffer_at_4_mib() {
        let mut buf = vec![0u8; MAX_SNAPSHOT_BUFFER_BYTES - 1];
        assert!(MjpegCameraClient::append_bounded(&mut buf, &[1]).is_ok());
        assert_eq!(buf.len(), MAX_SNAPSHOT_BUFFER_BYTES);
        assert!(MjpegCameraClient::append_bounded(&mut buf, &[1]).is_err());
        assert!(buf.is_empty());
    }

    #[test]
    fn extracts_jpeg_frames_from_multipart_buffer() {
        let mut buf = b"--boundary\r\nContent-Type: image/jpeg\r\n\r\n\xFF\xD8ABC\xFF\xD9\r\n--boundary\r\n\xFF\xD8XY\xFF\xD9".to_vec();
        let f1 = MjpegCameraClient::try_extract_jpeg(&mut buf).unwrap();
        assert_eq!(f1, b"\xFF\xD8ABC\xFF\xD9");
        let f2 = MjpegCameraClient::try_extract_jpeg(&mut buf).unwrap();
        assert_eq!(f2, b"\xFF\xD8XY\xFF\xD9");
        assert!(MjpegCameraClient::try_extract_jpeg(&mut buf).is_none());
    }
}
