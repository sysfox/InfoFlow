use std::net::IpAddr;
use std::time::Duration;

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use printer_core::{PrintOptions, PrinterError, Result};
use reqwest::header::{HeaderMap, HeaderValue, EXPECT};
use reqwest::multipart::{Form, Part};
use reqwest::Client;
use serde_json::{json, Value};

use crate::models::{GcodeListResponse, HttpEnvelope, MaterialMapping, PrinterDetail, ProductInfo};

/// Async client for FlashForge's HTTP REST API on port 8898.
#[derive(Clone)]
pub struct HttpApiClient {
    base_url: String,
    serial_number: String,
    check_code: String,
    client: Client,
}

impl HttpApiClient {
    pub fn new(
        ip: IpAddr,
        port: u16,
        serial_number: impl Into<String>,
        check_code: impl Into<String>,
    ) -> Result<Self> {
        let client = Client::builder()
            .connect_timeout(Duration::from_secs(3))
            .timeout(Duration::from_secs(30))
            .http1_only()
            .build()
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        Ok(Self {
            base_url: format!("http://{ip}:{port}"),
            serial_number: serial_number.into(),
            check_code: check_code.into(),
            client,
        })
    }

    fn auth_body(&self) -> Value {
        json!({
            "serialNumber": self.serial_number,
            "checkCode": self.check_code,
        })
    }

    async fn post_json(&self, path: &str, body: Value) -> Result<Value> {
        let url = format!("{}{path}", self.base_url);
        let resp = self
            .client
            .post(&url)
            .json(&body)
            .send()
            .await
            .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
        let status = resp.status();
        let text = resp
            .text()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !status.is_success() {
            return Err(PrinterError::Http(format!(
                "POST {url} returned HTTP {status}: {text}"
            )));
        }
        serde_json::from_str(&text).map_err(PrinterError::Serialization)
    }

    /// `POST /product` — hardware info and supported control flags.
    pub async fn product(&self) -> Result<ProductInfo> {
        let val = self.post_json("/product", self.auth_body()).await?;
        let env: HttpEnvelope<ProductInfo> = serde_json::from_value(val)?;
        if env.code != 0 {
            return Err(PrinterError::Rejected(format!(
                "/product code {}: {:?}",
                env.code, env.message
            )));
        }
        Ok(env.product.unwrap_or_default())
    }

    /// `POST /detail` — full real-time telemetry.
    pub async fn detail(&self) -> Result<PrinterDetail> {
        let val = self.post_json("/detail", self.auth_body()).await?;
        let env: HttpEnvelope<PrinterDetail> = serde_json::from_value(val)?;
        if env.code != 0 {
            return Err(PrinterError::Rejected(format!(
                "/detail code {}: {:?}",
                env.code, env.message
            )));
        }
        Ok(env.detail.unwrap_or_default())
    }

    /// `POST /gcodeList` — list stored files.
    pub async fn gcode_list(&self) -> Result<GcodeListResponse> {
        let val = self.post_json("/gcodeList", self.auth_body()).await?;
        let parsed: GcodeListResponse = serde_json::from_value(val)?;
        if parsed.code != 0 {
            return Err(PrinterError::Rejected(format!(
                "/gcodeList code {}: {:?}",
                parsed.code, parsed.message
            )));
        }
        Ok(parsed)
    }

    /// `POST /gcodeThumb` — fetch preview PNG thumbnail (decoded from base64).
    pub async fn gcode_thumb(&self, filename: &str) -> Result<Vec<u8>> {
        let mut body = self.auth_body();
        body["fileName"] = json!(filename);
        let val = self.post_json("/gcodeThumb", body).await?;
        if let Some(code) = val.get("code").and_then(Value::as_i64) {
            if code != 0 {
                return Err(PrinterError::Rejected(format!(
                    "/gcodeThumb code {code}: {:?}",
                    val.get("message")
                )));
            }
        }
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

    /// Generic `POST /control` command dispatcher.
    pub async fn control(&self, cmd: &str, args: Value) -> Result<Value> {
        let body = json!({
            "serialNumber": self.serial_number,
            "checkCode": self.check_code,
            "payload": {
                "cmd": cmd,
                "args": args,
            }
        });
        let val = self.post_json("/control", body).await?;
        if let Some(code) = val.get("code").and_then(Value::as_i64) {
            if code != 0 {
                return Err(PrinterError::Rejected(format!(
                    "/control {cmd} code {code}: {:?}",
                    val.get("message")
                )));
            }
        }
        Ok(val)
    }

    pub async fn set_light(&self, on: bool) -> Result<()> {
        self.control(
            "lightControl_cmd",
            json!({ "status": if on { "open" } else { "close" } }),
        )
        .await?;
        Ok(())
    }

    pub async fn job_control(&self, action: &str) -> Result<()> {
        self.control("jobCtl_cmd", json!({ "jobID": "", "action": action }))
            .await?;
        Ok(())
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

    pub async fn set_circulation(&self, internal_open: bool, external_open: bool) -> Result<()> {
        self.control(
            "circulateCtl_cmd",
            json!({
                "internal": if internal_open { "open" } else { "close" },
                "external": if external_open { "open" } else { "close" },
            }),
        )
        .await?;
        Ok(())
    }

    pub async fn set_clear_fan(&self, open: bool) -> Result<()> {
        self.control(
            "clearFan_cmd",
            json!({ "status": if open { "open" } else { "close" } }),
        )
        .await?;
        Ok(())
    }

    pub async fn set_camera_stream(&self, open: bool) -> Result<()> {
        self.control(
            "streamCtrl_cmd",
            json!({ "action": if open { "open" } else { "close" } }),
        )
        .await?;
        Ok(())
    }

    pub async fn set_temperatures(&self, args: Value) -> Result<()> {
        self.control("temperatureCtl_cmd", args).await?;
        Ok(())
    }

    pub async fn home(&self, args: Value) -> Result<()> {
        self.control("homingCtrl_cmd", args).await?;
        Ok(())
    }

    pub async fn move_control(&self, args: Value) -> Result<()> {
        self.control("moveCtrl_cmd", args).await?;
        Ok(())
    }

    pub async fn extrude_control(&self, args: Value) -> Result<()> {
        self.control("extrudeCtrl_cmd", args).await?;
        Ok(())
    }

    pub async fn printer_control(&self, args: Value) -> Result<()> {
        self.control("printerCtl_cmd", args).await?;
        Ok(())
    }

    pub async fn set_first_layer_detect(&self, open: bool) -> Result<()> {
        self.control(
            "firstLayerDetectControl_cmd",
            json!({ "status": if open { "open" } else { "close" } }),
        )
        .await?;
        Ok(())
    }

    pub async fn set_plate_detect(&self, open: bool) -> Result<()> {
        self.control(
            "plateDetectControl_cmd",
            json!({ "status": if open { "open" } else { "close" } }),
        )
        .await?;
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

    pub async fn ipd_ms_config(&self, args: Value) -> Result<()> {
        self.control("ipdMsConfig_cmd", args).await?;
        Ok(())
    }

    /// `POST /notifyWanBind` — notify the printer that its cloud binding state changed.
    pub async fn notify_wan_bind(&self, payload: Value) -> Result<Value> {
        let mut body = self.auth_body();
        if let Value::Object(map) = payload {
            if let Value::Object(target) = &mut body {
                for (k, v) in map {
                    target.insert(k, v);
                }
            }
        }
        self.post_json("/notifyWanBind", body).await
    }

    /// Adjust live print speed multiplier via `printerCtl_cmd` (e.g. `100` for 100%).
    pub async fn set_speed_adjust(&self, percent: u32) -> Result<()> {
        self.printer_control(json!({ "action": "speed", "speed": percent }))
            .await
    }

    /// Adjust live Z-axis baby-stepping offset in millimeters via `printerCtl_cmd`.
    pub async fn set_z_offset(&self, delta_mm: f32) -> Result<()> {
        self.printer_control(json!({ "action": "zoffset", "offset": delta_mm }))
            .await
    }

    /// Configure post-print automatic shutdown via `printerCtl_cmd`.
    pub async fn set_auto_shutdown(&self, enabled: bool, delay_minutes: u32) -> Result<()> {
        self.printer_control(json!({
            "action": "autoShutdown",
            "status": if enabled { "open" } else { "close" },
            "time": delay_minutes
        }))
        .await
    }

    /// Clear completed/finished printer status banner via `stateCtrl_cmd`.
    pub async fn clear_status(&self) -> Result<()> {
        self.control("stateCtrl_cmd", json!({ "action": "clear" }))
            .await?;
        Ok(())
    }

    /// Acknowledge/clear active firmware error code via `errorCodeCtrl_cmd`.
    pub async fn clear_error_code(&self) -> Result<()> {
        self.control("errorCodeCtrl_cmd", json!({ "action": "clear" }))
            .await?;
        Ok(())
    }

    /// Load filament manually via `extrudeCtrl_cmd`.
    pub async fn load_filament(&self, temp_c: u16, length_mm: f32) -> Result<()> {
        self.extrude_control(json!({
            "action": "load",
            "temperature": temp_c,
            "length": length_mm
        }))
        .await
    }

    /// Unload filament manually via `extrudeCtrl_cmd`.
    pub async fn unload_filament(&self, temp_c: u16, length_mm: f32) -> Result<()> {
        self.extrude_control(json!({
            "action": "unload",
            "temperature": temp_c,
            "length": length_mm
        }))
        .await
    }

    /// Load a specific AD5X IFS material station slot via `ms_cmd`.
    pub async fn ifs_load_slot(&self, slot_id: u8) -> Result<()> {
        self.ifs_command(json!({ "action": "load", "slotId": slot_id }))
            .await
    }

    /// Unload the active AD5X IFS material station slot via `ms_cmd`.
    pub async fn ifs_unload_slot(&self, slot_id: u8) -> Result<()> {
        self.ifs_command(json!({ "action": "unload", "slotId": slot_id }))
            .await
    }

    /// Configure an AD5X IFS slot's material type and hex color via `msConfig_cmd`.
    pub async fn ifs_configure_slot(
        &self,
        slot_id: u8,
        material_name: &str,
        color_hex: &str,
    ) -> Result<()> {
        self.ifs_config(json!({
            "slotId": slot_id,
            "materialName": material_name,
            "materialColor": color_hex
        }))
        .await
    }

    /// Query firmware update details via `deviceUpdateDetail_cmd`.
    pub async fn query_firmware_update(&self) -> Result<Value> {
        self.control("deviceUpdateDetail_cmd", json!({})).await
    }

    /// Trigger device log upload for diagnostics via `upload_log_cmd`.
    pub async fn trigger_log_upload(&self, feedback_id: &str, client_type: &str) -> Result<Value> {
        self.control(
            "upload_log_cmd",
            json!({
                "feedbackId": feedback_id,
                "clientType": client_type,
                "action": "upload"
            }),
        )
        .await
    }

    /// Build exact HTTP headers for `POST /uploadGcode` (including empty `Expect:` header).
    pub fn build_upload_headers(
        &self,
        file_size: usize,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
    ) -> Result<HeaderMap> {
        let mut headers = HeaderMap::new();
        // Critical: FlashForge embedded HTTP servers stall on `Expect: 100-continue`.
        headers.insert(EXPECT, HeaderValue::from_static(""));
        insert_hdr(&mut headers, "serialnumber", &self.serial_number)?;
        insert_hdr(&mut headers, "checkcode", &self.check_code)?;
        insert_hdr(&mut headers, "filesize", &file_size.to_string())?;
        insert_hdr(&mut headers, "printnow", bool_str(options.start_immediately))?;
        insert_hdr(&mut headers, "levelingbeforeprint", bool_str(options.bed_leveling))?;
        insert_hdr(&mut headers, "flowcalibration", bool_str(options.flow_calibration))?;
        insert_hdr(
            &mut headers,
            "firstlayerinspection",
            bool_str(options.first_layer_inspection),
        )?;
        insert_hdr(&mut headers, "timelapsevideo", bool_str(options.timelapse))?;
        insert_hdr(
            &mut headers,
            "usematlstation",
            bool_str(options.use_material_system),
        )?;
        let tool_cnt = material_mappings.map(|m| m.len().max(1)).unwrap_or(1);
        insert_hdr(&mut headers, "gcodetoolcnt", &tool_cnt.to_string())?;
        if let Some(mappings) = material_mappings {
            if !mappings.is_empty() {
                let encoded = BASE64.encode(serde_json::to_vec(mappings)?);
                insert_hdr(&mut headers, "materialmappings", &encoded)?;
            }
        }
        Ok(headers)
    }

    /// `POST /uploadGcode` multipart upload with FlashForge-specific headers.
    pub async fn upload_gcode(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
    ) -> Result<Value> {
        let url = format!("{}/uploadGcode", self.base_url);
        let headers = self.build_upload_headers(data.len(), options, material_mappings)?;
        let part = Part::bytes(data.to_vec()).file_name(filename.to_string());
        let form = Form::new().part("gcodeFile", part);

        let resp = self
            .client
            .post(&url)
            .headers(headers)
            .multipart(form)
            .send()
            .await
            .map_err(|e| PrinterError::Http(format!("POST {url}: {e}")))?;
        let status = resp.status();
        let text = resp
            .text()
            .await
            .map_err(|e| PrinterError::Http(e.to_string()))?;
        if !status.is_success() {
            return Err(PrinterError::Http(format!(
                "POST {url} returned HTTP {status}: {text}"
            )));
        }
        let val: Value = serde_json::from_str(&text).map_err(PrinterError::Serialization)?;
        if let Some(code) = val.get("code").and_then(Value::as_i64) {
            if code != 0 {
                return Err(PrinterError::Rejected(format!(
                    "/uploadGcode code {code}: {:?}",
                    val.get("message")
                )));
            }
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
        let mut body = json!({
            "serialNumber": self.serial_number,
            "checkCode": self.check_code,
            "fileName": filename,
            "levelingBeforePrint": options.bed_leveling,
            "flowCalibration": options.flow_calibration,
            "firstLayerInspection": options.first_layer_inspection,
            "timeLapseVideo": options.timelapse,
            "useMatlStation": options.use_material_system,
        });
        if let Some(mappings) = material_mappings {
            if !mappings.is_empty() {
                body["materialMappings"] = serde_json::to_value(mappings)?;
            }
        }
        let val = self.post_json("/printGcode", body).await?;
        if let Some(code) = val.get("code").and_then(Value::as_i64) {
            if code != 0 {
                return Err(PrinterError::Rejected(format!(
                    "/printGcode code {code}: {:?}",
                    val.get("message")
                )));
            }
        }
        Ok(val)
    }
}

fn bool_str(v: bool) -> &'static str {
    if v {
        "true"
    } else {
        "false"
    }
}

fn insert_hdr(headers: &mut HeaderMap, name: &'static str, val: &str) -> Result<()> {
    let hv = HeaderValue::from_str(val)
        .map_err(|e| PrinterError::Protocol(format!("invalid header {name}: {e}")))?;
    headers.insert(reqwest::header::HeaderName::from_static(name), hv);
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    #[test]
    fn upload_headers_disable_expect_and_encode_mappings() {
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
        let hdrs = cli.build_upload_headers(2048, &opts, Some(&mappings)).unwrap();
        assert_eq!(hdrs.get(EXPECT).unwrap().to_str().unwrap(), "");
        assert_eq!(hdrs.get("serialNumber").unwrap().to_str().unwrap(), "SN1");
        assert_eq!(hdrs.get("checkCode").unwrap().to_str().unwrap(), "CC1");
        assert_eq!(hdrs.get("fileSize").unwrap().to_str().unwrap(), "2048");
        assert_eq!(hdrs.get("printNow").unwrap().to_str().unwrap(), "true");
        assert_eq!(hdrs.get("useMatlStation").unwrap().to_str().unwrap(), "true");
        assert!(hdrs.get("materialMappings").is_some());
    }
}
