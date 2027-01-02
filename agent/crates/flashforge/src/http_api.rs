use std::collections::hash_map::RandomState;
use std::hash::{BuildHasher, Hasher};
use std::net::{IpAddr, SocketAddr};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, RwLock};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use printer_core::{PrintOptions, PrinterError, Result};
use reqwest::header::{HeaderMap, HeaderName, HeaderValue};
use serde::Serialize;
use serde_json::Value;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;

use crate::models::{GcodeListResponse, HttpEnvelope, MaterialMapping, PrinterDetail, ProductInfo};

const CONNECT_TIMEOUT: Duration = Duration::from_secs(3);
const REQUEST_TIMEOUT: Duration = Duration::from_secs(30);
const DETAIL_CACHE_TTL: Duration = Duration::from_secs(5);
const EXPECT_CONTINUE_TIMEOUT: Duration = Duration::from_secs(1);
// Matches libcurl default threshold verified on Flash Studio Desktop 1.7.24:
// absent on 36,900 B upload (16 lines), present on 1,303,702 B upload (17 lines).
const EXPECT_CONTINUE_THRESHOLD: usize = 1024 * 1024;
const BOUNDARY_SCAN_LIMIT: usize = 256 * 1024;
const MAX_UPLOAD_RESP_BYTES: usize = 4 * 1024 * 1024;
static BOUNDARY_SEQ: AtomicU64 = AtomicU64::new(1);

/// Compute a size-scaled timeout for `POST /uploadGcode` (min 60s, +1s per 128 KiB, max 20 min).
pub fn upload_timeout_for_size(bytes: usize) -> Duration {
    let secs = 30u64.saturating_add((bytes as u64) / (128 * 1024));
    Duration::from_secs(secs.clamp(60, 1200))
}

/// Async client for FlashForge's HTTP REST API on port 8898.
///
/// Uses raw HTTP/1.1 (`tokio::net::TcpStream`) so every request emits exact Title-Case
/// `Content-Type:application/json` (no OWS after `:`), exact Boost.JSON insertion key order,
/// and exact camelCase `Name:value` headers on `POST /uploadGcode` matching `FlashNetwork.dll`.
#[derive(Clone)]
pub struct HttpApiClient {
    addr: SocketAddr,
    base_url: String,
    serial_number: String,
    check_code: String,
    state_lock: Arc<tokio::sync::Mutex<()>>,
    last_detail: Arc<RwLock<Option<(Instant, PrinterDetail)>>>,
    last_job_id: Arc<RwLock<Option<(Instant, String)>>>,
    last_circulation: Arc<RwLock<Option<(Instant, (bool, bool))>>>,
}

impl HttpApiClient {
    pub fn new(
        ip: IpAddr,
        port: u16,
        serial_number: impl Into<String>,
        check_code: impl Into<String>,
    ) -> Result<Self> {
        let addr = SocketAddr::new(ip, port);
        Ok(Self {
            addr,
            base_url: format!("http://{addr}"),
            serial_number: serial_number.into(),
            check_code: check_code.into(),
            state_lock: Arc::new(tokio::sync::Mutex::new(())),
            last_detail: Arc::new(RwLock::new(None)),
            last_job_id: Arc::new(RwLock::new(None)),
            last_circulation: Arc::new(RwLock::new(None)),
        })
    }

    fn auth_json(&self) -> Result<String> {
        Ok(fmt_json_obj(&[
            ("serialNumber", json_str(&self.serial_number)?),
            ("checkCode", json_str(&self.check_code)?),
        ]))
    }

    fn cache_detail(&self, detail: &PrinterDetail) {
        let now = Instant::now();
        if let Ok(mut slot) = self.last_detail.write() {
            *slot = Some((now, detail.clone()));
        }
        if let Ok(mut slot) = self.last_job_id.write() {
            *slot = detail.job_id.clone().filter(|s| !s.is_empty()).map(|id| (now, id));
        }
        if detail.internal_fan_status.is_some() || detail.external_fan_status.is_some() {
            if let Ok(mut circ) = self.last_circulation.write() {
                let prev = circ
                    .as_ref()
                    .filter(|(ts, _)| ts.elapsed() < DETAIL_CACHE_TTL)
                    .map(|(_, s)| *s)
                    .unwrap_or((false, false));
                let internal = detail
                    .internal_fan_status
                    .as_deref()
                    .map(|s| s.eq_ignore_ascii_case("open"))
                    .unwrap_or(prev.0);
                let external = detail
                    .external_fan_status
                    .as_deref()
                    .map(|s| s.eq_ignore_ascii_case("open"))
                    .unwrap_or(prev.1);
                *circ = Some((now, (internal, external)));
            }
        }
    }

    fn invalidate_job_id(&self) {
        if let Ok(mut slot) = self.last_job_id.write() {
            *slot = None;
        }
    }

    fn invalidate_detail(&self) {
        if let Ok(mut slot) = self.last_detail.write() {
            *slot = None;
        }
    }

    fn cached_detail(&self) -> Option<PrinterDetail> {
        self.last_detail
            .read()
            .ok()
            .and_then(|g| g.as_ref().filter(|(ts, _)| ts.elapsed() < DETAIL_CACHE_TTL).map(|(_, d)| d.clone()))
    }

    fn update_cached_detail(&self, f: impl FnOnce(&mut PrinterDetail)) {
        let now = Instant::now();
        if let Ok(mut slot) = self.last_detail.write() {
            let entry = slot.get_or_insert_with(|| (now, PrinterDetail::default()));
            entry.0 = now;
            f(&mut entry.1);
        }
    }

    fn cached_job_id(&self) -> Option<String> {
        self.last_job_id
            .read()
            .ok()
            .and_then(|g| g.as_ref().filter(|(ts, _)| ts.elapsed() < DETAIL_CACHE_TTL).map(|(_, id)| id.clone()))
    }

    fn cached_circulation(&self) -> Option<(bool, bool)> {
        self.last_circulation
            .read()
            .ok()
            .and_then(|g| g.as_ref().filter(|(ts, _)| ts.elapsed() < DETAIL_CACHE_TTL).map(|(_, s)| *s))
    }

    fn set_cached_circulation(&self, internal: bool, external: bool) {
        let now = Instant::now();
        if let Ok(mut circ) = self.last_circulation.write() {
            *circ = Some((now, (internal, external)));
        }
        self.update_cached_detail(|d| {
            d.internal_fan_status = Some(open_close(internal).to_string());
            d.external_fan_status = Some(open_close(external).to_string());
        });
    }

    async fn resolve_detail(&self) -> Result<PrinterDetail> {
        if let Some(d) = self.cached_detail() {
            return Ok(d);
        }
        self.detail().await
    }

    async fn post_json_raw(&self, path: &str, json_body: &str) -> Result<Value> {
        let url = format!("{}{path}", self.base_url);
        let mut head = String::with_capacity(256);
        head.push_str(&format!("POST {path} HTTP/1.1\r\n"));
        head.push_str(&format!("Host: {}\r\n", self.addr));
        head.push_str("Accept: */*\r\n");
        // FlashNetwork.dll emits literal `Content-Type:application/json` (Title-Case, no OWS).
        head.push_str("Content-Type:application/json\r\n");
        head.push_str(&format!("Content-Length: {}\r\n\r\n", json_body.len()));

        let (status, text) = tokio::time::timeout(REQUEST_TIMEOUT, async {
            let mut stream = tokio::time::timeout(CONNECT_TIMEOUT, TcpStream::connect(self.addr))
                .await
                .map_err(|_| PrinterError::Timeout(format!("POST {url} connect timeout")))?
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;

            let write_res = async {
                stream.write_all(head.as_bytes()).await?;
                stream.write_all(json_body.as_bytes()).await?;
                stream.flush().await
            }
            .await;
            if let Err(e) = write_res {
                if !matches!(
                    e.kind(),
                    std::io::ErrorKind::ConnectionReset | std::io::ErrorKind::BrokenPipe
                ) {
                    return Err(PrinterError::Http(format!("POST {url}: {e}")));
                }
            }

            read_http_response(&mut stream, &url).await
        })
        .await
        .map_err(|_| PrinterError::Timeout(format!("POST {url} timeout")))??;

        if !(200..300).contains(&status) {
            return Err(PrinterError::Http(format!(
                "POST {url} returned HTTP {status}: {text}"
            )));
        }
        serde_json::from_str(&text).map_err(PrinterError::Serialization)
    }

    async fn control_raw(&self, cmd: &str, args_json: &str) -> Result<Value> {
        // Boost.JSON insertion order: serialNumber, checkCode, payload { cmd, args }.
        let payload = fmt_json_obj(&[
            ("cmd", json_str(cmd)?),
            ("args", args_json.to_string()),
        ]);
        let body = fmt_json_obj(&[
            ("serialNumber", json_str(&self.serial_number)?),
            ("checkCode", json_str(&self.check_code)?),
            ("payload", payload),
        ]);
        let val = self.post_json_raw("/control", &body).await?;
        check_json_code(&format!("/control {cmd}"), &val)?;
        Ok(val)
    }

    /// `POST /product` — hardware info and supported control flags.
    pub async fn product(&self) -> Result<ProductInfo> {
        let val = self.post_json_raw("/product", &self.auth_json()?).await?;
        check_json_code("/product", &val)?;
        let env: HttpEnvelope<ProductInfo> = serde_json::from_value(val)?;
        Ok(env.product.unwrap_or_default())
    }

    /// `POST /detail` — full real-time telemetry (updates cached detail, `jobID`, and circulation).
    pub async fn detail(&self) -> Result<PrinterDetail> {
        let (detail, _) = self.detail_with_progress_hint().await?;
        Ok(detail)
    }

    /// Like [`Self::detail`], also returning whether `detail.printProgress` was encoded as a JSON
    /// integer token (so callers can distinguish integer `1` = 1% from float `1.0` = 100%).
    pub async fn detail_with_progress_hint(&self) -> Result<(PrinterDetail, bool)> {
        let val = self.post_json_raw("/detail", &self.auth_json()?).await?;
        check_json_code("/detail", &val)?;
        let progress_is_int = val
            .get("detail")
            .and_then(|d| d.get("printProgress"))
            .is_some_and(|p| p.is_u64() || p.is_i64());
        let env: HttpEnvelope<PrinterDetail> = serde_json::from_value(val)?;
        let detail = env.detail.unwrap_or_default();
        self.cache_detail(&detail);
        Ok((detail, progress_is_int))
    }

    /// `POST /gcodeList` — list stored files.
    pub async fn gcode_list(&self) -> Result<GcodeListResponse> {
        let val = self.post_json_raw("/gcodeList", &self.auth_json()?).await?;
        check_json_code("/gcodeList", &val)?;
        let parsed: GcodeListResponse = serde_json::from_value(val)?;
        Ok(parsed)
    }

    /// `POST /gcodeThumb` — fetch preview PNG thumbnail (decoded from base64).
    pub async fn gcode_thumb(&self, filename: &str) -> Result<Vec<u8>> {
        // Order: serialNumber, checkCode, fileName.
        let body = fmt_json_obj(&[
            ("serialNumber", json_str(&self.serial_number)?),
            ("checkCode", json_str(&self.check_code)?),
            ("fileName", json_str(filename)?),
        ]);
        let val = self.post_json_raw("/gcodeThumb", &body).await?;
        check_json_code("/gcodeThumb", &val)?;
        let b64 = val
            .get("imageData")
            .or_else(|| val.get("data"))
            .and_then(Value::as_str)
            .ok_or_else(|| PrinterError::Protocol("missing thumbnail imageData".into()))?;
        let raw = b64.split_once(',').map(|(_, d)| d).unwrap_or(b64);
        BASE64
            .decode(raw)
            .map_err(|e| PrinterError::Protocol(format!("invalid thumbnail base64: {e}")))
    }

    /// `GET /getThum` — fetch the current job's raw BMP thumbnail bytes matching
    /// official Flash Studio Desktop (`Accept: */*`, `Accept-Encoding: identity`).
    pub async fn get_current_thumbnail(&self) -> Result<Vec<u8>> {
        let url = format!("{}/getThum", self.base_url);
        let head = format!(
            "GET /getThum HTTP/1.1\r\nHost: {}\r\nAccept: */*\r\nAccept-Encoding: identity\r\n\r\n",
            self.addr
        );
        let (status, bytes) = tokio::time::timeout(REQUEST_TIMEOUT, async {
            let mut stream = tokio::time::timeout(CONNECT_TIMEOUT, TcpStream::connect(self.addr))
                .await
                .map_err(|_| PrinterError::Timeout(format!("GET {url} connect timeout")))?
                .map_err(|e| PrinterError::Http(format!("GET {url}: {e}")))?;
            stream
                .write_all(head.as_bytes())
                .await
                .map_err(|e| PrinterError::Http(format!("GET {url}: {e}")))?;
            stream
                .flush()
                .await
                .map_err(|e| PrinterError::Http(format!("GET {url}: {e}")))?;
            read_http_response_bytes(&mut stream, &url, &[]).await
        })
        .await
        .map_err(|_| PrinterError::Timeout(format!("GET {url} timeout")))??;

        if !(200..300).contains(&status) {
            return Err(PrinterError::Http(format!(
                "GET {url} returned HTTP {status}: {}",
                String::from_utf8_lossy(&bytes)
            )));
        }
        Ok(bytes)
    }

    /// Generic `POST /control` command dispatcher.
    pub async fn control(&self, cmd: &str, args: Value) -> Result<Value> {
        let args_json = serde_json::to_string(&args).map_err(PrinterError::Serialization)?;
        self.control_raw(cmd, &args_json).await
    }

    pub async fn set_light(&self, on: bool) -> Result<()> {
        let args = fmt_json_obj(&[("status", json_str(open_close(on))?)]);
        self.control_raw("lightControl_cmd", &args).await?;
        Ok(())
    }

    /// Send `jobCtl_cmd` with an explicit `jobID` (capital `ID`, matching `FlashNetwork.dll` `0xff2f0`).
    pub async fn job_control_with_id(&self, job_id: &str, action: &str) -> Result<()> {
        let args = fmt_json_obj(&[
            ("jobID", json_str(job_id)?),
            ("action", json_str(action)?),
        ]);
        self.control_raw("jobCtl_cmd", &args).await?;
        Ok(())
    }

    /// Send `jobCtl_cmd` using the fresh cached `jobID` from `/detail` (fetching `/detail` if stale/uncached).
    pub async fn job_control(&self, action: &str) -> Result<()> {
        let job_id = match self.cached_job_id() {
            Some(id) => id,
            None => self.detail().await?.job_id.unwrap_or_default(),
        };
        self.job_control_with_id(&job_id, action).await
    }

    pub async fn pause_job(&self) -> Result<()> {
        self.job_control("pause").await
    }

    pub async fn resume_job(&self) -> Result<()> {
        self.job_control("continue").await
    }

    pub async fn cancel_job(&self) -> Result<()> {
        self.job_control("cancel").await
    }

    /// Set both internal and external circulation filters via `circulateCtl_cmd` (`0xf9bf0`).
    pub async fn set_circulation(&self, internal_open: bool, external_open: bool) -> Result<()> {
        let _guard = self.state_lock.lock().await;
        self.set_circulation_locked(internal_open, external_open)
            .await
    }

    async fn set_circulation_locked(&self, internal_open: bool, external_open: bool) -> Result<()> {
        let args = fmt_json_obj(&[
            ("internal", json_str(open_close(internal_open))?),
            ("external", json_str(open_close(external_open))?),
        ]);
        self.control_raw("circulateCtl_cmd", &args).await?;
        self.set_cached_circulation(internal_open, external_open);
        Ok(())
    }

    async fn resolve_circulation_state(&self) -> Result<(bool, bool)> {
        if let Some(state) = self.cached_circulation() {
            return Ok(state);
        }
        let detail = self.detail().await?;
        let internal = detail
            .internal_fan_status
            .as_deref()
            .map(|s| s.eq_ignore_ascii_case("open"))
            .unwrap_or(false);
        let external = detail
            .external_fan_status
            .as_deref()
            .map(|s| s.eq_ignore_ascii_case("open"))
            .unwrap_or(false);
        Ok((internal, external))
    }

    /// Toggle the internal filtration loop while preserving the cached/current external filter state.
    pub async fn set_internal_filter(&self, open: bool) -> Result<()> {
        let _guard = self.state_lock.lock().await;
        let (_, external) = self.resolve_circulation_state().await?;
        self.set_circulation_locked(open, external).await
    }

    /// Toggle the external filtration loop while preserving the cached/current internal filter state.
    pub async fn set_external_filter(&self, open: bool) -> Result<()> {
        let _guard = self.state_lock.lock().await;
        let (internal, _) = self.resolve_circulation_state().await?;
        self.set_circulation_locked(internal, open).await
    }

    pub async fn set_clear_fan(&self, open: bool) -> Result<()> {
        let args = fmt_json_obj(&[("status", json_str(open_close(open))?)]);
        self.control_raw("clearFan_cmd", &args).await?;
        Ok(())
    }

    /// Toggle camera stream via `streamCtrl_cmd` (`{"action": "open"|"close"}`).
    /// Verified live returning `code: 0` on Adventurer 5M Pro `v5.2.1`.
    pub async fn set_camera_stream(&self, open: bool) -> Result<()> {
        let args = fmt_json_obj(&[("action", json_str(open_close(open))?)]);
        self.control_raw("streamCtrl_cmd", &args).await?;
        Ok(())
    }

    /// Raw passthrough for `temperatureCtl_cmd`.
    pub async fn set_temperatures(&self, args: Value) -> Result<()> {
        self.control("temperatureCtl_cmd", args).await?;
        Ok(())
    }

    /// Send `temperatureCtl_cmd` (`0x102fd0..0x103245`) always emitting all 5 keys in exact
    /// Boost.JSON order: `platform, rightNozzle, leftNozzle, chamber, nozzles`.
    ///
    /// Untouched heater targets are preserved from cached/current `/detail` state (falling back
    /// to `0` / `[]` only when unavailable in `/detail`).
    pub async fn set_temperature_targets(
        &self,
        platform: Option<f32>,
        right_nozzle: Option<f32>,
        left_nozzle: Option<f32>,
        chamber: Option<f32>,
        nozzles: Option<Value>,
    ) -> Result<()> {
        for (name, opt) in [
            ("platform", platform),
            ("rightNozzle", right_nozzle),
            ("leftNozzle", left_nozzle),
            ("chamber", chamber),
        ] {
            if let Some(v) = opt {
                if !v.is_finite() || v < 0.0 {
                    return Err(PrinterError::Protocol(format!(
                        "invalid {name} temperature: {v}"
                    )));
                }
            }
        }
        let _guard = self.state_lock.lock().await;
        let cur = if platform.is_none()
            || right_nozzle.is_none()
            || left_nozzle.is_none()
            || chamber.is_none()
        {
            Some(self.resolve_detail().await?)
        } else {
            None
        };
        let plat_val = platform
            .or_else(|| cur.as_ref().and_then(|d| d.plat_target_temp))
            .unwrap_or(0.0)
            .round() as i32;
        let right_val = right_nozzle
            .or_else(|| cur.as_ref().and_then(|d| d.right_target_temp))
            .unwrap_or(0.0)
            .round() as i32;
        let left_val = left_nozzle
            .or_else(|| cur.as_ref().and_then(|d| d.left_target_temp))
            .unwrap_or(0.0)
            .round() as i32;
        let chamber_val = chamber
            .or_else(|| cur.as_ref().and_then(|d| d.chamber_target_temp))
            .unwrap_or(0.0)
            .round() as i32;
        let nozzles_json = match nozzles {
            Some(v) => serde_json::to_string(&v).map_err(PrinterError::Serialization)?,
            None => "[]".to_string(),
        };

        let args = fmt_json_obj(&[
            ("platform", plat_val.to_string()),
            ("rightNozzle", right_val.to_string()),
            ("leftNozzle", left_val.to_string()),
            ("chamber", chamber_val.to_string()),
            ("nozzles", nozzles_json),
        ]);
        self.control_raw("temperatureCtl_cmd", &args).await?;
        self.update_cached_detail(|d| {
            d.plat_target_temp = Some(plat_val as f32);
            d.right_target_temp = Some(right_val as f32);
            d.left_target_temp = Some(left_val as f32);
            d.chamber_target_temp = Some(chamber_val as f32);
        });
        Ok(())
    }

    /// Set nozzle target temperature via `temperatureCtl_cmd`.
    /// Index `0` maps to `rightNozzle` (primary), index `1` maps to `leftNozzle`.
    pub async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        match extruder_index {
            0 => {
                self.set_temperature_targets(None, Some(temp_c), None, None, None)
                    .await
            }
            1 => {
                self.set_temperature_targets(None, None, Some(temp_c), None, None)
                    .await
            }
            _ => Err(PrinterError::Unsupported(format!(
                "unsupported nozzle index {extruder_index} for temperatureCtl_cmd"
            ))),
        }
    }

    /// Set heated bed target temperature via `temperatureCtl_cmd` (`platform`).
    pub async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        self.set_temperature_targets(Some(temp_c), None, None, None, None)
            .await
    }

    /// Set chamber target temperature via `temperatureCtl_cmd` (`chamber`).
    pub async fn set_chamber_temp(&self, temp_c: f32) -> Result<()> {
        self.set_temperature_targets(None, None, None, Some(temp_c), None)
            .await
    }

    pub async fn home(&self, args: Value) -> Result<()> {
        self.control("homingCtrl_cmd", args).await?;
        Ok(())
    }

    /// Home all axes via `homingCtrl_cmd` (`{}` per `FlashNetwork.dll` `0xfe950`).
    pub async fn home_all(&self) -> Result<()> {
        self.control_raw("homingCtrl_cmd", "{}").await?;
        Ok(())
    }

    pub async fn move_control(&self, args: Value) -> Result<()> {
        self.control("moveCtrl_cmd", args).await?;
        Ok(())
    }

    /// Relative axis move via `moveCtrl_cmd` (`0x1003c0`: `{"axis": str, "delta": double}`).
    pub async fn move_delta(&self, axis: &str, delta: f64) -> Result<()> {
        if !delta.is_finite() {
            return Err(PrinterError::Protocol(format!(
                "invalid non-finite move delta: {delta}"
            )));
        }
        let args = fmt_json_obj(&[
            ("axis", json_str(axis)?),
            ("delta", json_num(&delta)?),
        ]);
        self.control_raw("moveCtrl_cmd", &args).await?;
        Ok(())
    }

    pub async fn extrude_control(&self, args: Value) -> Result<()> {
        self.control("extrudeCtrl_cmd", args).await?;
        Ok(())
    }

    /// Relative extruder move via `extrudeCtrl_cmd` (`0xfb360`: `{"axis": str, "delta": double}`).
    pub async fn extrude_delta(&self, axis: &str, delta: f64) -> Result<()> {
        if !delta.is_finite() {
            return Err(PrinterError::Protocol(format!(
                "invalid non-finite extrude delta: {delta}"
            )));
        }
        let args = fmt_json_obj(&[
            ("axis", json_str(axis)?),
            ("delta", json_num(&delta)?),
        ]);
        self.control_raw("extrudeCtrl_cmd", &args).await?;
        Ok(())
    }

    /// Raw passthrough for `printerCtl_cmd`.
    pub async fn printer_control(&self, args: Value) -> Result<()> {
        self.control("printerCtl_cmd", args).await?;
        Ok(())
    }

    /// Send `printerCtl_cmd` (`0x101090..0x101340`) always emitting all 5 keys in exact
    /// Boost.JSON order: `zAxisCompensation, speed, chamberFan, coolingFan, coolingLeftFan`.
    ///
    /// Untouched fields are preserved from cached/current `/detail` state. Safe fallbacks when
    /// unavailable in `/detail`: `zAxisCompensation=0.0`, `speed=100`, fans=`0`.
    pub async fn set_printer_control(
        &self,
        z_axis_compensation: Option<f64>,
        speed: Option<f64>,
        chamber_fan: Option<f64>,
        cooling_fan: Option<f64>,
        cooling_left_fan: Option<f64>,
    ) -> Result<()> {
        let _guard = self.state_lock.lock().await;
        let cur = if z_axis_compensation.is_none()
            || speed.is_none()
            || chamber_fan.is_none()
            || cooling_fan.is_none()
            || cooling_left_fan.is_none()
        {
            Some(self.resolve_detail().await?)
        } else {
            None
        };
        let z_val = z_axis_compensation
            .or_else(|| cur.as_ref().and_then(|d| d.z_axis_compensation))
            .unwrap_or(0.0);
        if !z_val.is_finite() {
            return Err(PrinterError::Protocol(format!(
                "invalid non-finite zAxisCompensation: {z_val}"
            )));
        }
        let speed_val = speed
            .or_else(|| cur.as_ref().and_then(|d| d.print_speed_adjust.map(|v| v as f64)))
            .unwrap_or(100.0)
            .round() as i64;
        let chamber_val = chamber_fan
            .or_else(|| cur.as_ref().and_then(|d| d.chamber_fan_speed.map(|v| v as f64)))
            .unwrap_or(0.0)
            .round() as i64;
        let cooling_val = cooling_fan
            .or_else(|| cur.as_ref().and_then(|d| d.cooling_fan_speed.map(|v| v as f64)))
            .unwrap_or(0.0)
            .round() as i64;
        let cooling_left_val = cooling_left_fan
            .or_else(|| {
                cur.as_ref()
                    .and_then(|d| d.cooling_fan_left_speed.map(|v| v as f64))
            })
            .unwrap_or(0.0)
            .round() as i64;

        let args = fmt_json_obj(&[
            ("zAxisCompensation", json_num(&z_val)?),
            ("speed", speed_val.to_string()),
            ("chamberFan", chamber_val.to_string()),
            ("coolingFan", cooling_val.to_string()),
            ("coolingLeftFan", cooling_left_val.to_string()),
        ]);
        self.control_raw("printerCtl_cmd", &args).await?;
        self.update_cached_detail(|d| {
            d.z_axis_compensation = Some(z_val);
            if speed_val >= 0 {
                d.print_speed_adjust = Some(speed_val.min(u32::MAX as i64) as u32);
            }
            d.chamber_fan_speed = Some(chamber_val.clamp(0, 100) as u8);
            d.cooling_fan_speed = Some(cooling_val.clamp(0, 100) as u8);
            d.cooling_fan_left_speed = Some(cooling_left_val.clamp(0, 100) as u8);
        });
        Ok(())
    }

    /// Set chamber fan speed percentage (`0..=100`) via `printerCtl_cmd` (`chamberFan`).
    pub async fn set_chamber_fan(&self, percent: u8) -> Result<()> {
        self.set_printer_control(None, None, Some(percent.min(100) as f64), None, None)
            .await
    }

    /// Set part-cooling fan speed percentage (`0..=100`) via `printerCtl_cmd` (`coolingFan`).
    pub async fn set_cooling_fan(&self, percent: u8) -> Result<()> {
        self.set_printer_control(None, None, None, Some(percent.min(100) as f64), None)
            .await
    }

    /// Set left/auxiliary cooling fan speed percentage (`0..=100`) via `printerCtl_cmd` (`coolingLeftFan`).
    pub async fn set_cooling_left_fan(&self, percent: u8) -> Result<()> {
        self.set_printer_control(None, None, None, None, Some(percent.min(100) as f64))
            .await
    }

    /// Toggle first-layer detection via `firstLayerDetectControl_cmd` (`0xfb7e0`: `{"action": "open"|"close"}`).
    pub async fn set_first_layer_detect(&self, open: bool) -> Result<()> {
        let args = fmt_json_obj(&[("action", json_str(open_close(open))?)]);
        self.control_raw("firstLayerDetectControl_cmd", &args).await?;
        Ok(())
    }

    /// Toggle build-plate detection via `plateDetectControl_cmd` (`0x100e00`: `{"action": "open"|"close"}`).
    pub async fn set_plate_detect(&self, open: bool) -> Result<()> {
        let args = fmt_json_obj(&[("action", json_str(open_close(open))?)]);
        self.control_raw("plateDetectControl_cmd", &args).await?;
        Ok(())
    }

    pub async fn ifs_command(&self, args: Value) -> Result<()> {
        self.control("ms_cmd", args).await?;
        Ok(())
    }

    pub async fn ifs_config(&self, args: Value) -> Result<()> {
        self.control("msConfig_cmd", args).await?;
        Ok(())
    }

    pub async fn ipd_ms_command(&self, args: Value) -> Result<()> {
        self.control("ipdMs_cmd", args).await?;
        Ok(())
    }

    /// Send an action via `ipdMs_cmd` (`0xfebf0`: `{"action": str}`).
    pub async fn ipd_ms_action(&self, action: &str) -> Result<()> {
        let args = fmt_json_obj(&[("action", json_str(action)?)]);
        self.control_raw("ipdMs_cmd", &args).await?;
        Ok(())
    }

    pub async fn ipd_ms_config(&self, args: Value) -> Result<()> {
        self.control("ipdMsConfig_cmd", args).await?;
        Ok(())
    }

    /// Configure independent material station via `ipdMsConfig_cmd` (`0xfea60`: `{"mt": str, "rgb": str}`).
    pub async fn ipd_ms_configure(&self, material_type: &str, rgb: &str) -> Result<()> {
        let args = fmt_json_obj(&[
            ("mt", json_str(material_type)?),
            ("rgb", json_str(rgb)?),
        ]);
        self.control_raw("ipdMsConfig_cmd", &args).await?;
        Ok(())
    }

    /// `POST /notifyWanBind` — notify the printer that its cloud binding state changed.
    /// Per `FlashNetwork.dll` (`0xe1790`), sends `{"serialNumber"}` (no `checkCode`).
    /// Caller `payload` may not overwrite `serialNumber` or re-inject `checkCode`.
    pub async fn notify_wan_bind(&self, payload: Value) -> Result<Value> {
        let mut fields = vec![("serialNumber".to_string(), json_str(&self.serial_number)?)];
        if let Value::Object(map) = payload {
            for (k, v) in map {
                if k.eq_ignore_ascii_case("serialnumber") || k.eq_ignore_ascii_case("checkcode") {
                    continue;
                }
                fields.push((k, serde_json::to_string(&v).map_err(PrinterError::Serialization)?));
            }
        }
        let borrowed: Vec<(&str, String)> = fields
            .iter()
            .map(|(k, v)| (k.as_str(), v.clone()))
            .collect();
        self.post_json_raw("/notifyWanBind", &fmt_json_obj(&borrowed))
            .await
    }

    /// Adjust live print speed multiplier via `printerCtl_cmd` (preserves other 4 fields).
    pub async fn set_speed_adjust(&self, percent: u32) -> Result<()> {
        self.set_printer_control(None, Some(percent as f64), None, None, None)
            .await
    }

    /// Adjust live Z-axis baby-stepping offset in millimeters via `printerCtl_cmd`
    /// (preserves other 4 fields).
    pub async fn set_z_offset(&self, delta_mm: f32) -> Result<()> {
        self.set_printer_control(Some(delta_mm as f64), None, None, None, None)
            .await
    }

    /// Configure post-print automatic shutdown via `printerCtl_cmd`.
    /// Note: not present in `FlashNetwork.dll` `0x101060` (`zAxisCompensation`, `speed`,
    /// `chamberFan`, `coolingFan`, `coolingLeftFan`) or `Orca-Flashforge.dll`; retained
    /// for backward compatibility pending live firmware capture.
    pub async fn set_auto_shutdown(&self, enabled: bool, delay_minutes: u32) -> Result<()> {
        let args = fmt_json_obj(&[
            ("action", json_str("autoShutdown")?),
            ("status", json_str(open_close(enabled))?),
            ("time", delay_minutes.to_string()),
        ]);
        self.control_raw("printerCtl_cmd", &args).await?;
        Ok(())
    }

    /// Clear completed/finished printer status banner via `stateCtrl_cmd` (`0x102770`).
    /// Official `Orca-Flashforge.dll` (`0x6c08028`) emits `{"action": "setClearPlatform"}`.
    pub async fn clear_status(&self) -> Result<()> {
        let args = fmt_json_obj(&[("action", json_str("setClearPlatform")?)]);
        self.control_raw("stateCtrl_cmd", &args).await?;
        Ok(())
    }

    /// Acknowledge/clear active firmware error code via `errorCodeCtrl_cmd` (`0xfb1d0`).
    pub async fn clear_error_code(&self) -> Result<()> {
        self.clear_error_code_by_id("").await
    }

    /// Acknowledge/clear a specific firmware error code via `errorCodeCtrl_cmd`
    /// (`0xfb1d0` + `Orca-Flashforge.dll` `0x6c407d8`: `{"action": "clearErrorCode", "errorCode": str}`).
    pub async fn clear_error_code_by_id(&self, error_code: &str) -> Result<()> {
        let args = fmt_json_obj(&[
            ("action", json_str("clearErrorCode")?),
            ("errorCode", json_str(error_code)?),
        ]);
        self.control_raw("errorCodeCtrl_cmd", &args).await?;
        Ok(())
    }

    /// Load filament via `extrudeCtrl_cmd` (`0xfb360`: `{"axis": "E", "delta": +length_mm}`).
    /// Note: `_temp_c` is not accepted by `extrudeCtrl_cmd`; callers should set nozzle temp
    /// explicitly via [`Self::set_nozzle_temp`] beforehand when heating is required.
    pub async fn load_filament(&self, _temp_c: u16, length_mm: f32) -> Result<()> {
        self.extrude_delta("E", length_mm.abs() as f64).await
    }

    /// Unload filament via `extrudeCtrl_cmd` (`0xfb360`: `{"axis": "E", "delta": -length_mm}`).
    /// Note: `_temp_c` is not accepted by `extrudeCtrl_cmd`; callers should set nozzle temp
    /// explicitly via [`Self::set_nozzle_temp`] beforehand when heating is required.
    pub async fn unload_filament(&self, _temp_c: u16, length_mm: f32) -> Result<()> {
        self.extrude_delta("E", -(length_mm.abs() as f64)).await
    }

    /// Load a specific AD5X IFS material station slot via `ms_cmd` (`0xfff80`: `{"slot": int, "action": "load"}`).
    pub async fn ifs_load_slot(&self, slot_id: u8) -> Result<()> {
        let args = fmt_json_obj(&[
            ("slot", slot_id.to_string()),
            ("action", json_str("load")?),
        ]);
        self.control_raw("ms_cmd", &args).await?;
        Ok(())
    }

    /// Unload the active AD5X IFS material station slot via `ms_cmd` (`0xfff80`: `{"slot": int, "action": "unload"}`).
    pub async fn ifs_unload_slot(&self, slot_id: u8) -> Result<()> {
        let args = fmt_json_obj(&[
            ("slot", slot_id.to_string()),
            ("action", json_str("unload")?),
        ]);
        self.control_raw("ms_cmd", &args).await?;
        Ok(())
    }

    /// Configure an AD5X IFS slot's material type and hex color via `msConfig_cmd`
    /// (`0xffd60`: `{"slot": int, "mt": str, "rgb": str}`).
    pub async fn ifs_configure_slot(
        &self,
        slot_id: u8,
        material_name: &str,
        color_hex: &str,
    ) -> Result<()> {
        let args = fmt_json_obj(&[
            ("slot", slot_id.to_string()),
            ("mt", json_str(material_name)?),
            ("rgb", json_str(color_hex)?),
        ]);
        self.control_raw("msConfig_cmd", &args).await?;
        Ok(())
    }

    /// Query firmware update details via `deviceUpdateDetail_cmd`.
    pub async fn query_firmware_update(&self) -> Result<Value> {
        self.control_raw("deviceUpdateDetail_cmd", "{}").await
    }

    /// Trigger device log upload for diagnostics via `upload_log_cmd`.
    pub async fn trigger_log_upload(&self, feedback_id: &str, client_type: &str) -> Result<Value> {
        let args = fmt_json_obj(&[
            ("feedbackId", json_str(feedback_id)?),
            ("clientType", json_str(client_type)?),
            ("action", json_str("upload")?),
        ]);
        self.control_raw("upload_log_cmd", &args).await
    }

    /// Build the 11 exact camelCase custom header `(name, value)` pairs for `POST /uploadGcode`
    /// in the exact order captured from official Flash Studio Desktop (`printer_capture.pcapng`).
    pub fn build_upload_header_pairs(
        &self,
        file_size: usize,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
        gcode_tool_cnt: Option<u32>,
        _boundary: &str,
    ) -> Result<Vec<(String, String)>> {
        let sn = validate_header_value("serialNumber", &self.serial_number)?;
        let cc = validate_header_value("checkCode", &self.check_code)?;
        let tool_cnt = resolve_tool_count(material_mappings, gcode_tool_cnt);
        let mappings = material_mappings.unwrap_or(&[]);
        let encoded_mappings = BASE64.encode(serde_json::to_vec(mappings)?);

        Ok(vec![
            ("serialNumber".to_string(), sn.to_string()),
            ("checkCode".to_string(), cc.to_string()),
            ("fileSize".to_string(), file_size.to_string()),
            (
                "printNow".to_string(),
                bool_str(options.start_immediately).to_string(),
            ),
            (
                "levelingBeforePrint".to_string(),
                bool_str(options.bed_leveling).to_string(),
            ),
            (
                "flowCalibration".to_string(),
                bool_str(options.flow_calibration).to_string(),
            ),
            (
                "firstLayerInspection".to_string(),
                bool_str(options.first_layer_inspection).to_string(),
            ),
            (
                "timeLapseVideo".to_string(),
                bool_str(options.timelapse).to_string(),
            ),
            (
                "useMatlStation".to_string(),
                bool_str(options.use_material_system).to_string(),
            ),
            ("gcodeToolCnt".to_string(), tool_cnt.to_string()),
            ("materialMappings".to_string(), encoded_mappings),
        ])
    }

    /// Build HTTP headers for `POST /uploadGcode` as a `reqwest::HeaderMap` (without `Expect:`).
    pub fn build_upload_headers(
        &self,
        file_size: usize,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
    ) -> Result<HeaderMap> {
        let mut headers = HeaderMap::new();
        for (name, val) in
            self.build_upload_header_pairs(file_size, options, material_mappings, None, "unused")?
        {
            if name == "Content-Type" {
                continue;
            }
            let lower = name.to_ascii_lowercase();
            let hn = HeaderName::from_bytes(lower.as_bytes())
                .map_err(|e| PrinterError::Protocol(format!("invalid header {name}: {e}")))?;
            let hv = HeaderValue::from_str(&val)
                .map_err(|e| PrinterError::Protocol(format!("invalid header {name}: {e}")))?;
            headers.insert(hn, hv);
        }
        Ok(headers)
    }

    /// `POST /uploadGcode` multipart upload preserving exact camelCase `Name:value` headers and
    /// order over raw HTTP/1.1 (`tokio::net::TcpStream`), matching `FlashNetwork.dll` `postLanGcode`.
    pub async fn upload_gcode(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
    ) -> Result<Value> {
        self.upload_gcode_with_tool_count(filename, data, options, material_mappings, None)
            .await
    }

    /// Same as [`Self::upload_gcode`], allowing callers to pass an explicit `gcodeToolCnt`
    /// instead of defaulting to `material_mappings.len()` (or `0` when empty).
    pub async fn upload_gcode_with_tool_count(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
        gcode_tool_cnt: Option<u32>,
    ) -> Result<Value> {
        let boundary = generate_boundary(data);
        let safe_name = sanitize_upload_filename(filename);
        let headers = self.build_upload_header_pairs(
            data.len(),
            options,
            material_mappings,
            gcode_tool_cnt,
            &boundary,
        )?;

        // Match libcurl default multipart formatting for `.gcode`/`.3mf`/`.gx`
        // (`FlashNetwork.dll` `0xc6174..0xc61a9` / `0x303550`, verified live on `v5.2.1`).
        let mut body_prefix = Vec::with_capacity(256);
        body_prefix.extend_from_slice(b"--");
        body_prefix.extend_from_slice(boundary.as_bytes());
        body_prefix.extend_from_slice(
            format!(
                "\r\nContent-Disposition: form-data; name=\"gcodeFile\"; filename=\"{safe_name}\"\r\nContent-Type: application/octet-stream\r\n\r\n"
            )
            .as_bytes(),
        );
        let body_suffix = format!("\r\n--{boundary}--\r\n");
        let content_length = body_prefix.len() + data.len() + body_suffix.len();

        let mut head = String::with_capacity(512);
        head.push_str("POST /uploadGcode HTTP/1.1\r\n");
        head.push_str(&format!("Host: {}\r\n", self.addr));
        head.push_str("Accept: */*\r\n");
        for (name, val) in &headers {
            head.push_str(name);
            head.push(':');
            head.push_str(val);
            head.push_str("\r\n");
        }
        let use_expect_continue = content_length >= EXPECT_CONTINUE_THRESHOLD;
        head.push_str(&format!("Content-Length: {content_length}\r\n"));
        head.push_str(&format!(
            "Content-Type: multipart/form-data; boundary={boundary}\r\n"
        ));
        if use_expect_continue {
            head.push_str("Expect: 100-continue\r\n");
        }
        head.push_str("\r\n");

        let url = format!("{}/uploadGcode", self.base_url);
        let upload_timeout = upload_timeout_for_size(data.len());
        let (status, text) = tokio::time::timeout(upload_timeout, async {
            let mut stream = tokio::time::timeout(CONNECT_TIMEOUT, TcpStream::connect(self.addr))
                .await
                .map_err(|_| PrinterError::Timeout(format!("POST {url} connect timeout")))?
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;

            stream
                .write_all(head.as_bytes())
                .await
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
            stream
                .flush()
                .await
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;

            // For large uploads (>= 1 MiB, matching libcurl), wait up to 1s for
            // `HTTP/1.1 100 Continue` or an early final response (e.g. `code: 2 Printer is busy`).
            let mut prefetched = Vec::new();
            if use_expect_continue {
                let mut early_buf = Vec::new();
                let mut early_tmp = [0u8; 1024];
                let deadline = tokio::time::Instant::now() + EXPECT_CONTINUE_TIMEOUT;
                loop {
                    let remain = deadline.saturating_duration_since(tokio::time::Instant::now());
                    if remain.is_zero() {
                        break;
                    }
                    match tokio::time::timeout(remain, stream.read(&mut early_tmp)).await {
                        Ok(Ok(0)) => {
                            return Err(PrinterError::Http(format!(
                                "POST {url}: connection closed before response headers"
                            )));
                        }
                        Ok(Ok(n)) => {
                            early_buf.extend_from_slice(&early_tmp[..n]);
                            if let Some(hdr_end) = early_buf.windows(4).position(|w| w == b"\r\n\r\n")
                            {
                                let status_line = String::from_utf8_lossy(&early_buf[..hdr_end])
                                    .lines()
                                    .next()
                                    .unwrap_or("")
                                    .to_string();
                                let code = status_line
                                    .split_whitespace()
                                    .nth(1)
                                    .and_then(|s| s.parse::<u16>().ok());
                                if code == Some(100) {
                                    prefetched = early_buf.split_off(hdr_end + 4);
                                    break;
                                }
                                let (st, raw_body) =
                                    read_http_response_bytes(&mut stream, &url, &early_buf).await?;
                                return Ok((st, String::from_utf8_lossy(&raw_body).into_owned()));
                            }
                            if early_buf.len() > 8192 {
                                prefetched = early_buf;
                                break;
                            }
                        }
                        Ok(Err(e)) => {
                            return Err(PrinterError::Http(format!("POST {url}: {e}")));
                        }
                        Err(_) => break,
                    }
                }
            }

            let write_res = async {
                stream.write_all(&body_prefix).await?;
                stream.write_all(data).await?;
                stream.write_all(body_suffix.as_bytes()).await?;
                stream.flush().await
            }
            .await;
            if let Err(e) = write_res {
                if !matches!(
                    e.kind(),
                    std::io::ErrorKind::ConnectionReset | std::io::ErrorKind::BrokenPipe
                ) {
                    return Err(PrinterError::Http(format!("POST {url}: {e}")));
                }
            }

            let (st, raw_body) = read_http_response_bytes(&mut stream, &url, &prefetched).await?;
            Ok((st, String::from_utf8_lossy(&raw_body).into_owned()))
        })
        .await
        .map_err(|_| PrinterError::Timeout(format!("POST {url} timeout")))??;

        if !(200..300).contains(&status) {
            return Err(PrinterError::Http(format!(
                "POST {url} returned HTTP {status}: {text}"
            )));
        }
        let val: Value = serde_json::from_str(&text).map_err(PrinterError::Serialization)?;
        check_json_code("/uploadGcode", &val)?;
        if options.start_immediately {
            self.invalidate_job_id();
            self.invalidate_detail();
        }
        Ok(val)
    }

    /// `POST /printGcode` — start printing an existing file on the printer.
    pub async fn print_gcode(
        &self,
        filename: &str,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
    ) -> Result<Value> {
        self.print_gcode_with_tool_count(filename, options, material_mappings, None)
            .await
    }

    /// Same as [`Self::print_gcode`], allowing callers to pass an explicit `gcodeToolCnt`.
    /// Emits exact Boost.JSON key order matching `FlashNetwork.dll` (`0xe10d0`).
    pub async fn print_gcode_with_tool_count(
        &self,
        filename: &str,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
        gcode_tool_cnt: Option<u32>,
    ) -> Result<Value> {
        let mappings = material_mappings.unwrap_or(&[]);
        let tool_cnt = resolve_tool_count(material_mappings, gcode_tool_cnt);
        let mappings_json =
            serde_json::to_string(mappings).map_err(PrinterError::Serialization)?;

        let body = fmt_json_obj(&[
            ("serialNumber", json_str(&self.serial_number)?),
            ("checkCode", json_str(&self.check_code)?),
            ("fileName", json_str(filename)?),
            ("levelingBeforePrint", bool_str(options.bed_leveling).to_string()),
            ("flowCalibration", bool_str(options.flow_calibration).to_string()),
            (
                "firstLayerInspection",
                bool_str(options.first_layer_inspection).to_string(),
            ),
            ("timeLapseVideo", bool_str(options.timelapse).to_string()),
            (
                "useMatlStation",
                bool_str(options.use_material_system).to_string(),
            ),
            ("gcodeToolCnt", tool_cnt.to_string()),
            ("materialMappings", mappings_json),
        ]);
        let val = self.post_json_raw("/printGcode", &body).await?;
        check_json_code("/printGcode", &val)?;
        self.invalidate_job_id();
        self.invalidate_detail();
        Ok(val)
    }
}

fn fmt_json_obj(fields: &[(&str, String)]) -> String {
    let mut out = String::from("{");
    for (i, (k, v)) in fields.iter().enumerate() {
        if i > 0 {
            out.push(',');
        }
        out.push_str(&serde_json::to_string(k).expect("str key serializes"));
        out.push(':');
        out.push_str(v);
    }
    out.push('}');
    out
}

fn json_str(s: &str) -> Result<String> {
    serde_json::to_string(s).map_err(PrinterError::Serialization)
}

fn json_num<T: Serialize>(n: &T) -> Result<String> {
    serde_json::to_string(n).map_err(PrinterError::Serialization)
}

fn bool_str(v: bool) -> &'static str {
    if v {
        "true"
    } else {
        "false"
    }
}

fn open_close(v: bool) -> &'static str {
    if v {
        "open"
    } else {
        "close"
    }
}

fn resolve_tool_count(material_mappings: Option<&[MaterialMapping]>, explicit: Option<u32>) -> u32 {
    explicit.unwrap_or_else(|| {
        material_mappings
            .filter(|m| !m.is_empty())
            .map(|m| m.len() as u32)
            .unwrap_or(0)
    })
}

fn validate_header_value<'a>(name: &str, value: &'a str) -> Result<&'a str> {
    if value.bytes().any(|b| b == b'\r' || b == b'\n' || b == 0) {
        return Err(PrinterError::Protocol(format!(
            "invalid control character in header {name}"
        )));
    }
    Ok(value)
}

fn sanitize_upload_filename(filename: &str) -> String {
    let base = filename.rsplit(['/', '\\']).next().unwrap_or(filename);
    let cleaned: String = base
        .chars()
        .filter(|c| !c.is_control() && !matches!(c, '"' | ';' | '/' | '\\'))
        .collect();
    if cleaned.is_empty() {
        "upload.gcode".to_string()
    } else {
        cleaned
    }
}

fn check_json_code(endpoint: &str, val: &Value) -> Result<()> {
    match val.get("code") {
        None => Err(PrinterError::Protocol(format!(
            "{endpoint} response missing 'code' field"
        ))),
        Some(Value::Number(n)) => match n.as_i64() {
            Some(0) => Ok(()),
            Some(code) => Err(PrinterError::Rejected(format!(
                "{endpoint} code {code}: {:?}",
                val.get("message")
            ))),
            None => Err(PrinterError::Protocol(format!(
                "{endpoint} returned non-integer code: {n}"
            ))),
        },
        Some(Value::String(s)) => {
            let trimmed = s.trim();
            if trimmed == "0" {
                Ok(())
            } else {
                Err(PrinterError::Rejected(format!(
                    "{endpoint} code '{trimmed}': {:?}",
                    val.get("message")
                )))
            }
        }
        Some(other) => Err(PrinterError::Protocol(format!(
            "{endpoint} returned invalid code field: {other}"
        ))),
    }
}

fn generate_boundary(data: &[u8]) -> String {
    const ALNUM: &[u8] = b"0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
    let mut seq = BOUNDARY_SEQ.fetch_add(1, Ordering::Relaxed);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos() as u64)
        .unwrap_or(0);
    let rand_seed = RandomState::new().build_hasher().finish();
    loop {
        let mut s = String::from("------------------------");
        let mut x = seq
            .wrapping_mul(0x9E37_79B9_7F4A_7C15)
            .wrapping_add(0x517C_C1B7_2722_0A95)
            ^ nanos
            ^ rand_seed;
        for _ in 0..22 {
            s.push(ALNUM[(x as usize) % ALNUM.len()] as char);
            x = x.rotate_left(7) ^ 0xA5A5_5A5A_1234_5678;
            x = x.wrapping_mul(6364136223846793005).wrapping_add(1);
        }
        // Avoid synchronously scanning multi-megabyte buffers on the async runtime;
        // 22 base62 chars carry ~131 bits of entropy from OS-seeded RandomState.
        if data.len() > BOUNDARY_SCAN_LIMIT || !data.windows(s.len()).any(|w| w == s.as_bytes()) {
            return s;
        }
        seq = BOUNDARY_SEQ.fetch_add(1, Ordering::Relaxed);
    }
}

async fn read_http_response(stream: &mut TcpStream, url: &str) -> Result<(u16, String)> {
    let (status, bytes) = read_http_response_bytes(stream, url, &[]).await?;
    Ok((status, String::from_utf8_lossy(&bytes).into_owned()))
}

async fn read_http_response_bytes(
    stream: &mut TcpStream,
    url: &str,
    prefetched: &[u8],
) -> Result<(u16, Vec<u8>)> {
    let mut raw = prefetched.to_vec();
    let mut tmp = [0u8; 4096];
    let header_end = loop {
        if let Some(pos) = raw.windows(4).position(|w| w == b"\r\n\r\n") {
            break pos;
        }
        if raw.len() > MAX_UPLOAD_RESP_BYTES {
            return Err(PrinterError::Http(format!(
                "{url}: response exceeded {MAX_UPLOAD_RESP_BYTES} bytes"
            )));
        }
        let n = stream
            .read(&mut tmp)
            .await
            .map_err(|e| PrinterError::Http(format!("{url}: {e}")))?;
        if n == 0 {
            return Err(PrinterError::Http(format!(
                "{url}: connection closed before response headers"
            )));
        }
        raw.extend_from_slice(&tmp[..n]);
    };

    let head = String::from_utf8_lossy(&raw[..header_end]);
    let mut lines = head.lines();
    let status_line = lines.next().unwrap_or("");
    let status = status_line
        .split_whitespace()
        .nth(1)
        .and_then(|s| s.parse::<u16>().ok())
        .ok_or_else(|| {
            PrinterError::Http(format!(
                "POST {url}: invalid HTTP status line: {status_line}"
            ))
        })?;

    let mut content_length = None;
    let mut is_chunked = false;
    for line in lines {
        if let Some((k, v)) = line.split_once(':') {
            let key = k.trim();
            let val = v.trim();
            if key.eq_ignore_ascii_case("content-length") {
                content_length = val.parse::<usize>().ok();
            } else if key.eq_ignore_ascii_case("transfer-encoding")
                && val.to_ascii_lowercase().contains("chunked")
            {
                is_chunked = true;
            }
        }
    }

    let mut body_raw = raw.split_off(header_end + 4);
    let body_bytes = if let Some(cl) = content_length {
        if cl > MAX_UPLOAD_RESP_BYTES {
            return Err(PrinterError::Http(format!(
                "POST {url}: response content-length {cl} exceeds limit"
            )));
        }
        while body_raw.len() < cl {
            let n = stream
                .read(&mut tmp)
                .await
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
            if n == 0 {
                return Err(PrinterError::Http(format!(
                    "{url}: truncated HTTP response (got {} of {cl} bytes)",
                    body_raw.len()
                )));
            }
            body_raw.extend_from_slice(&tmp[..n]);
        }
        body_raw.truncate(cl);
        body_raw
    } else if is_chunked {
        loop {
            if let Some(decoded) = try_decode_chunked(&body_raw)? {
                break decoded;
            }
            if body_raw.len() > MAX_UPLOAD_RESP_BYTES {
                return Err(PrinterError::Http(format!(
                    "POST {url}: chunked response exceeded {MAX_UPLOAD_RESP_BYTES} bytes"
                )));
            }
            let n = stream
                .read(&mut tmp)
                .await
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
            if n == 0 {
                return Err(PrinterError::Http(format!(
                    "POST {url}: truncated chunked response"
                )));
            }
            body_raw.extend_from_slice(&tmp[..n]);
        }
    } else {
        loop {
            if body_raw.len() > MAX_UPLOAD_RESP_BYTES {
                return Err(PrinterError::Http(format!(
                    "{url}: response exceeded {MAX_UPLOAD_RESP_BYTES} bytes"
                )));
            }
            let n = stream
                .read(&mut tmp)
                .await
                .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
            if n == 0 {
                break;
            }
            body_raw.extend_from_slice(&tmp[..n]);
        }
        body_raw
    };

    Ok((status, body_bytes))
}

fn try_decode_chunked(mut data: &[u8]) -> Result<Option<Vec<u8>>> {
    let mut out = Vec::new();
    loop {
        let Some(pos) = data.windows(2).position(|w| w == b"\r\n") else {
            return Ok(None);
        };
        let size_str = std::str::from_utf8(&data[..pos])
            .map_err(|e| PrinterError::Http(format!("invalid chunk size: {e}")))?
            .split(';')
            .next()
            .unwrap_or("")
            .trim();
        let size = usize::from_str_radix(size_str, 16)
            .map_err(|e| PrinterError::Http(format!("invalid chunk length '{size_str}': {e}")))?;
        data = &data[pos + 2..];
        if size == 0 {
            if data.starts_with(b"\r\n") || data.windows(4).any(|w| w == b"\r\n\r\n") {
                return Ok(Some(out));
            }
            return Ok(None);
        }
        if size > MAX_UPLOAD_RESP_BYTES || out.len().saturating_add(size) > MAX_UPLOAD_RESP_BYTES {
            return Err(PrinterError::Http(format!(
                "chunked response exceeds {MAX_UPLOAD_RESP_BYTES} bytes"
            )));
        }
        let end = size
            .checked_add(2)
            .ok_or_else(|| PrinterError::Http("chunk length overflow".into()))?;
        if data.len() < end {
            return Ok(None);
        }
        out.extend_from_slice(&data[..size]);
        if &data[size..end] != b"\r\n" {
            return Err(PrinterError::Http(
                "missing CRLF after chunk payload".into(),
            ));
        }
        data = &data[end..];
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    #[test]
    fn chunked_decode_rejects_overflowing_chunk_size() {
        let err = try_decode_chunked(b"ffffffffffffffff\r\nabc").unwrap_err();
        assert!(err.to_string().contains("exceeds"));
        assert!(try_decode_chunked(b"7fffffffffffffff\r\n").is_err());
    }

    #[test]
    fn chunked_decode_handles_valid_and_partial_bodies() {
        assert_eq!(
            try_decode_chunked(b"3\r\nabc\r\n0\r\n\r\n").unwrap().as_deref(),
            Some(b"abc".as_slice())
        );
        assert_eq!(try_decode_chunked(b"5\r\nab").unwrap(), None);
        assert!(try_decode_chunked(b"3\r\nabcXX").is_err());
    }

    #[test]
    fn upload_header_pairs_preserve_exact_camelcase_and_order() {
        let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20)), 8898, "SN1", "CC1")
            .unwrap();
        let mappings = vec![MaterialMapping {
            tool_id: 0,
            slot_id: 2,
            material_name: "PLA".into(),
            tool_material_color: "#FF0000".into(),
            slot_material_color: "#FF0000".into(),
        }];
        let opts = PrintOptions {
            start_immediately: true,
            use_material_system: true,
            ..Default::default()
        };
        let pairs = cli
            .build_upload_header_pairs(2048, &opts, Some(&mappings), Some(4), "BND")
            .unwrap();
        let names: Vec<&str> = pairs.iter().map(|(k, _)| k.as_str()).collect();
        assert_eq!(
            names,
            vec![
                "serialNumber",
                "checkCode",
                "fileSize",
                "printNow",
                "levelingBeforePrint",
                "flowCalibration",
                "firstLayerInspection",
                "timeLapseVideo",
                "useMatlStation",
                "gcodeToolCnt",
                "materialMappings",
            ]
        );
        assert_eq!(pairs[0].1, "SN1");
        assert_eq!(pairs[1].1, "CC1");
        assert_eq!(pairs[2].1, "2048");
        assert_eq!(pairs[3].1, "true");
        assert_eq!(pairs[4].1, "true");
        assert_eq!(pairs[5].1, "false");
        assert_eq!(pairs[6].1, "false");
        assert_eq!(pairs[7].1, "false");
        assert_eq!(pairs[8].1, "true");
        assert_eq!(pairs[9].1, "4");
        let decoded: Vec<MaterialMapping> =
            serde_json::from_slice(&BASE64.decode(&pairs[10].1).unwrap()).unwrap();
        assert_eq!(decoded, mappings);
    }

    #[test]
    fn upload_headers_map_omits_expect_and_encodes_empty_mappings() {
        let cli = HttpApiClient::new(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20)), 8898, "SN1", "CC1")
            .unwrap();
        let hdrs = cli
            .build_upload_headers(100, &PrintOptions::default(), None)
            .unwrap();
        assert!(hdrs.get(reqwest::header::EXPECT).is_none());
        assert_eq!(hdrs.get("materialmappings").unwrap().to_str().unwrap(), "W10=");
        assert_eq!(hdrs.get("gcodetoolcnt").unwrap().to_str().unwrap(), "0");
    }

    #[test]
    fn sanitize_upload_filename_extracts_basename() {
        assert_eq!(sanitize_upload_filename("dir/sub/benchy.gcode"), "benchy.gcode");
        assert_eq!(sanitize_upload_filename(r#"C:\tmp\a"b;c.3mf"#), "abc.3mf");
        assert_eq!(sanitize_upload_filename(""), "upload.gcode");
    }

    #[test]
    fn upload_timeout_scales_with_file_size() {
        assert_eq!(upload_timeout_for_size(0), Duration::from_secs(60));
        assert_eq!(upload_timeout_for_size(1024 * 1024), Duration::from_secs(60));
        assert_eq!(
            upload_timeout_for_size(10 * 1024 * 1024),
            Duration::from_secs(110)
        );
        assert_eq!(
            upload_timeout_for_size(100 * 1024 * 1024),
            Duration::from_secs(830)
        );
        assert_eq!(
            upload_timeout_for_size(1024 * 1024 * 1024),
            Duration::from_secs(1200)
        );
    }

    #[test]
    fn check_json_code_rejects_string_errors_and_missing_code() {
        assert!(check_json_code("/t", &serde_json::json!({"code": 0})).is_ok());
        assert!(check_json_code("/t", &serde_json::json!({"code": "0"})).is_ok());
        assert!(matches!(
            check_json_code("/t", &serde_json::json!({"code": 1, "message": "busy"})),
            Err(PrinterError::Rejected(_))
        ));
        assert!(matches!(
            check_json_code("/t", &serde_json::json!({"code": "1", "message": "fail"})),
            Err(PrinterError::Rejected(_))
        ));
        assert!(matches!(
            check_json_code("/t", &serde_json::json!({"message": "missing code"})),
            Err(PrinterError::Protocol(_))
        ));
        assert!(matches!(
            check_json_code("/t", &serde_json::json!({"code": null})),
            Err(PrinterError::Protocol(_))
        ));
    }
}
