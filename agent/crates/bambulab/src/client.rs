use std::net::IpAddr;

use async_trait::async_trait;
use printer_core::{
    Axis, FanTarget, FileEntry, MaterialSystemStatus, PrintOptions, PrinterClient, PrinterError,
    PrinterStatus, Result,
};

use crate::camera::{Port6000CameraClient, RtspsCameraInfo};
use crate::ftps::BambuFtpsClient;
use crate::models::{BambuModel, CameraProtocol};
use crate::mqtt::{BambuMqttClient, BambuMqttConfig};

/// Default XYZ jog feedrate (mm/min) passed by `BambuStudio.dll` (`0xbb8`).
pub const DEFAULT_JOG_FEEDRATE_XYZ: f32 = 3000.0;
/// Default E-axis jog feedrate (mm/min) passed by `BambuStudio.dll` (`0x384`).
pub const DEFAULT_JOG_FEEDRATE_E: f32 = 900.0;

/// Format nozzle temperature G-code matching `BambuStudio.dll` (`"M104 S%1%\n"`).
///
/// Note: `M104 T{i}` is absent from `BambuStudio.dll` (`0x28644e0` uses `M104 S%1%\n`);
/// dual-extruder targeting in official clients uses structured `print.set_nozzle_temp`
/// via [`BambuMqttClient::set_nozzle_temp_cmd`].
pub fn format_nozzle_gcode(dual_extruder: bool, extruder_index: usize, temp_c: f32) -> String {
    let temp = temp_c.round() as i32;
    if dual_extruder {
        format!("M104 T{extruder_index} S{temp}\n")
    } else {
        format!("M104 S{temp}\n")
    }
}

/// Format bed temperature G-code matching `BambuStudio.dll` (`"M140 S%1%\n"`).
pub fn format_bed_gcode(temp_c: f32) -> String {
    format!("M140 S{}\n", temp_c.round() as i32)
}

/// Format active chamber temperature G-code (`M141 S{t}\n`).
///
/// Note: `M141` is legacy G-code and was not found as a literal in `BambuStudio.dll` 02.09.02.62;
/// trailing `\n` matches `M140`/`M104` termination. Newer models may use `set_ctt`/`set_airduct`.
pub fn format_chamber_gcode(temp_c: f32) -> String {
    format!("M141 S{}\n", temp_c.round() as i32)
}

/// Format fan speed G-code matching `BambuStudio.dll` (`"M106 P%1% S%2% \n"`).
pub fn format_fan_gcode(p_idx: u8, percent: u8) -> String {
    let pwm = ((percent.min(100) as u16) * 255 / 100) as u8;
    format!("M106 P{p_idx} S{pwm} \n")
}

/// Format homing G-code matching `BambuStudio.dll` (`"G28 \n"` / `"G28 X\n"`).
pub fn format_home_gcode(axes: &[Axis]) -> String {
    let mut s = String::from("G28");
    let mut pushed = false;
    for a in axes {
        match a {
            Axis::X => {
                s.push_str(" X");
                pushed = true;
            }
            Axis::Y => {
                s.push_str(" Y");
                pushed = true;
            }
            Axis::Z => {
                s.push_str(" Z");
                pushed = true;
            }
            Axis::E => {}
        }
    }
    if !pushed {
        s.push(' ');
    }
    s.push('\n');
    s
}

/// Format jog G-code matching `BambuStudio.dll` templates:
/// - XYZ: `"M211 S \nM211 X1 Y1 Z1\nM1002 push_ref_mode\nG91 \nG1 %s%0.1f F%d\nM1002 pop_ref_mode\nM211 R\n"`
/// - E: `"M83 \nG0 %s%0.1f F%d\n"`
pub fn format_jog_gcode(axis: Axis, distance_mm: f32, feedrate_mm_per_min: f32) -> String {
    let f = feedrate_mm_per_min.round() as i32;
    match axis {
        Axis::E => format!("M83 \nG0 E{distance_mm:.1} F{f}\n"),
        Axis::X | Axis::Y | Axis::Z => {
            let ch = match axis {
                Axis::X => 'X',
                Axis::Y => 'Y',
                Axis::Z => 'Z',
                Axis::E => unreachable!(),
            };
            format!(
                "M211 S \nM211 X1 Y1 Z1\nM1002 push_ref_mode\nG91 \nG1 {ch}{distance_mm:.1} F{f}\nM1002 pop_ref_mode\nM211 R\n"
            )
        }
    }
}

/// Resolve the MD5 hex digest for `project_file.md5`: prefers `Metadata/plate_<plate_idx>.gcode.md5`
/// inside `.3mf` archives, falling back to hashing `data` only when unavailable.
pub fn resolve_upload_md5(filename: &str, data: &[u8], plate_idx: u32) -> String {
    let is_zip = filename.to_ascii_lowercase().ends_with(".3mf") || data.starts_with(b"PK\x03\x04");
    if is_zip {
        if let Ok(Some(plate_md5)) = crate::threemf::extract_plate_md5(data, plate_idx.max(1)) {
            return plate_md5;
        }
    }
    crate::threemf::md5_hex(data).to_ascii_uppercase()
}

/// Unified Bambu Lab client combining MQTT over TLS (`8883`), Implicit FTPS (`990`),
/// and model-appropriate camera helpers (`6000` TLS-JPEG or `322` RTSPS).
pub struct BambuClient {
    model: BambuModel,
    ip: IpAddr,
    access_code: String,
    mqtt: BambuMqttClient,
    ftps: BambuFtpsClient,
}

impl BambuClient {
    pub fn lan(
        model: BambuModel,
        ip: IpAddr,
        serial: impl Into<String>,
        access_code: impl Into<String>,
    ) -> Self {
        let access_code = access_code.into();
        let mqtt_cfg = BambuMqttConfig::lan(ip, serial, access_code.clone());
        Self {
            model,
            ip,
            ftps: BambuFtpsClient::new(ip, BambuModel::default_ftps_port(), access_code.clone()),
            mqtt: BambuMqttClient::new(mqtt_cfg),
            access_code,
        }
    }

    pub fn model(&self) -> BambuModel {
        self.model
    }

    pub fn mqtt(&self) -> &BambuMqttClient {
        &self.mqtt
    }

    pub fn ftps(&self) -> &BambuFtpsClient {
        &self.ftps
    }

    /// Resolve the model-appropriate MQTT `project_file.url` URI for an uploaded filename.
    pub fn project_file_url(&self, filename: &str) -> String {
        self.model.project_file_url(filename)
    }

    /// Return RTSPS camera URL for X1/H2/P2/X2 models.
    pub fn rtsps_camera_url(&self) -> Option<String> {
        match self.model.camera_protocol() {
            CameraProtocol::Rtsps322 => {
                Some(RtspsCameraInfo::new(self.ip, self.access_code.clone()).url())
            }
            CameraProtocol::Port6000Jpeg => None,
        }
    }

    /// Return Port 6000 TLS-JPEG camera client for P1/A1 models.
    pub fn port6000_camera(&self) -> Option<Port6000CameraClient> {
        match self.model.camera_protocol() {
            CameraProtocol::Port6000Jpeg => {
                Some(Port6000CameraClient::new(self.ip, self.access_code.clone()))
            }
            CameraProtocol::Rtsps322 => None,
        }
    }

    /// List timelapse videos stored on the SD card (`/timelapse`).
    pub async fn list_timelapses(&self) -> Result<Vec<FileEntry>> {
        self.ftps.list_dir("/timelapse").await
    }

    /// Download a timelapse video from `/timelapse/<name>`.
    pub async fn download_timelapse(&self, filename: &str) -> Result<Vec<u8>> {
        let path = if filename.starts_with('/') {
            filename.to_string()
        } else {
            format!("/timelapse/{filename}")
        };
        self.ftps.download_file(&path).await
    }

    /// Stream a timelapse video from `/timelapse/<name>` into `writer`, bounded by `max_bytes`.
    pub async fn download_timelapse_to_writer<W: tokio::io::AsyncWrite + Unpin>(
        &self,
        filename: &str,
        writer: &mut W,
        max_bytes: u64,
    ) -> Result<u64> {
        let path = if filename.starts_with('/') {
            filename.to_string()
        } else {
            format!("/timelapse/{filename}")
        };
        self.ftps
            .download_file_to_writer(&path, writer, max_bytes)
            .await
    }

    /// List cached print archives (`/cache`).
    pub async fn list_cache(&self) -> Result<Vec<FileEntry>> {
        self.ftps.list_dir("/cache").await
    }

    /// Delete a file from the printer's SD card via FTPS.
    pub async fn delete_sd_file(&self, remote_path: &str) -> Result<()> {
        self.ftps.delete_file(remote_path).await
    }
}

#[async_trait]
impl PrinterClient for BambuClient {
    async fn connect(&self) -> Result<()> {
        self.mqtt.connect().await
    }

    async fn disconnect(&self) -> Result<()> {
        self.mqtt.disconnect().await
    }

    async fn status(&self) -> Result<PrinterStatus> {
        Ok(self.mqtt.current_state().await.to_unified())
    }

    async fn pause(&self) -> Result<()> {
        self.mqtt.pause().await
    }

    async fn resume(&self) -> Result<()> {
        self.mqtt.resume().await
    }

    async fn cancel(&self) -> Result<()> {
        self.mqtt.stop().await
    }

    /// Set nozzle temperature: dual-extruder models use structured `print.set_nozzle_temp`
    /// (since `M104 T{i}` is absent from `BambuStudio.dll`); single-extruder models stay on
    /// `gcode_line` (`M104 S{t}\n`) per live A1 `01.09.00.00` verification.
    async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        if self.model.supports_dual_extruder() {
            return self
                .mqtt
                .set_nozzle_temp_cmd(extruder_index as i32, temp_c.round() as i32)
                .await;
        }
        let cmd = format_nozzle_gcode(false, extruder_index, temp_c);
        self.mqtt.gcode_line(&cmd).await
    }

    /// Set bed temperature via `gcode_line` (`M140 S{t}\n`).
    ///
    /// Kept on `gcode_line` per live A1 `01.09.00.00` verification: structured
    /// `print.set_bed_temp` echoed `result="success"` without updating target temp within 4s.
    async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        self.mqtt.gcode_line(&format_bed_gcode(temp_c)).await
    }

    /// Set active chamber target temperature via structured `print.set_ctt`
    /// (avoiding legacy `M141`, which is absent from `BambuStudio.dll` 02.09.02.62).
    async fn set_chamber_temp(&self, temp_c: f32) -> Result<()> {
        if !self.model.supports_chamber_heater() {
            return Err(PrinterError::Unsupported(format!(
                "{:?} does not support active chamber heating",
                self.model
            )));
        }
        self.mqtt.set_ctt_cmd(temp_c.round() as i32).await
    }

    /// Set fan speed via `gcode_line` (`M106 P{p} S{pwm} \n`).
    ///
    /// Kept on `gcode_line` per live A1 `01.09.00.00` verification: structured
    /// `print.set_fan` echoed `result="success"` without updating `fan_gear` within 4s.
    async fn set_fan_speed(&self, target: FanTarget, percent: u8) -> Result<()> {
        let p_idx = match target {
            FanTarget::PartCooling => 1,
            FanTarget::Auxiliary => 2,
            FanTarget::Chamber => 3,
            other => {
                return Err(PrinterError::Unsupported(format!(
                    "fan target {other:?} not supported on Bambu Lab"
                )))
            }
        };
        self.mqtt.gcode_line(&format_fan_gcode(p_idx, percent)).await
    }

    /// Toggle the chamber lights (`"chamber_light"` and `"chamber_light2"` back-to-back),
    /// matching `BambuStudio.dll` caller `0x352e8e0` and live A1 `01.09.00.00` verification.
    async fn set_light(&self, on: bool) -> Result<()> {
        self.mqtt
            .set_chamber_lights_pair(if on { "on" } else { "off" })
            .await
    }

    async fn home(&self, axes: &[Axis]) -> Result<()> {
        self.mqtt.gcode_line(&format_home_gcode(axes)).await
    }

    async fn jog(&self, axis: Axis, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()> {
        let effective_feed = if axis == Axis::E {
            feedrate_mm_per_min.clamp(1.0, DEFAULT_JOG_FEEDRATE_E)
        } else {
            feedrate_mm_per_min
        };
        let mut gcode = format_jog_gcode(axis, distance_mm, effective_feed);
        if axis == Axis::E {
            // Restore absolute extruder positioning so subsequent commands are not left in M83.
            gcode.push_str("M82 \n");
        }
        self.mqtt.gcode_line(&gcode).await
    }

    async fn send_gcode(&self, gcode: &str) -> Result<String> {
        self.mqtt.gcode_line(gcode).await?;
        Ok(String::new())
    }

    async fn list_files(&self) -> Result<Vec<FileEntry>> {
        self.ftps.list_dir("/").await
    }

    async fn upload_file(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
    ) -> Result<()> {
        let remote = if filename.starts_with('/') {
            filename.to_string()
        } else {
            format!("/{filename}")
        };
        self.ftps.upload_file(&remote, data).await?;
        if options.start_immediately {
            let md5 = resolve_upload_md5(filename, data, 1);
            let url = self.project_file_url(&remote);
            self.mqtt.start_project_file(&url, options, &md5).await?;
        }
        Ok(())
    }

    async fn start_print(&self, filename: &str, options: &PrintOptions) -> Result<()> {
        let url = self.project_file_url(filename);
        self.mqtt.start_project_file(&url, options, "").await
    }

    async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>> {
        let data = self.ftps.download_file(filename).await?;
        if filename.to_ascii_lowercase().ends_with(".3mf") {
            if let Some(png) = crate::threemf::extract_plate_thumbnail(&data, 1)? {
                return Ok(png);
            }
            return Err(PrinterError::Protocol(format!(
                "no Metadata/plate_1.png thumbnail found in {filename}"
            )));
        }
        Ok(data)
    }

    async fn material_status(&self) -> Result<Option<MaterialSystemStatus>> {
        Ok(self.mqtt.current_state().await.to_unified().material_system)
    }
}
