use std::net::IpAddr;
use std::time::{SystemTime, UNIX_EPOCH};

use async_trait::async_trait;
use futures_util::StreamExt;
use printer_core::{CameraClient, CameraFrame, PrinterError, Result};
use reqwest::Client;

use tokio::sync::Mutex;

type ByteStream = futures_util::stream::BoxStream<'static, reqwest::Result<bytes::Bytes>>;

/// MJPEG HTTP camera client for FlashForge printers (default port `8080`).
pub struct MjpegCameraClient {
    stream_url: String,
    snapshot_url: String,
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

    pub fn new(stream_url: impl Into<String>, snapshot_url: impl Into<String>) -> Self {
        Self {
            stream_url: stream_url.into(),
            snapshot_url: snapshot_url.into(),
            client: Client::new(),
            buffer: Vec::new(),
            stream: Mutex::new(None),
        }
    }

    fn now_ms() -> u64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0)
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
            let chunk = stream_guard
                .as_mut()
                .expect("stream initialized")
                .next()
                .await
                .ok_or_else(|| PrinterError::Connection("MJPEG stream closed".into()))?
                .map_err(|e| PrinterError::Http(format!("MJPEG read: {e}")))?;
            self.buffer.extend_from_slice(&chunk);
        }
    }

    async fn snapshot(&mut self) -> Result<CameraFrame> {
        let resp = self
            .client
            .get(&self.snapshot_url)
            .send()
            .await
            .map_err(|e| PrinterError::Http(format!("MJPEG snapshot: {e}")))?;
        if !resp.status().is_success() {
            return Err(PrinterError::Http(format!(
                "MJPEG snapshot HTTP {}",
                resp.status()
            )));
        }
        let jpeg_bytes = resp
            .bytes()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?
            .to_vec();
        Ok(CameraFrame {
            jpeg_bytes,
            timestamp_ms: Self::now_ms(),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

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
