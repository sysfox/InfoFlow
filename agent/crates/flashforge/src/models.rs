use printer_core::{FilamentSlot, MaterialSystemStatus, PrinterAlert, PrinterState};
use serde::de::{Error as DeError, Visitor};
use serde::{Deserialize, Deserializer, Serialize};
use std::fmt;

/// Deserialize an optional `u8` tolerating floats (e.g. `0.0` emitted by FW `5.2.1`) and null.
fn deserialize_opt_u8<'de, D>(deserializer: D) -> std::result::Result<Option<u8>, D::Error>
where
    D: Deserializer<'de>,
{
    Ok(deserialize_opt_u32(deserializer)?.map(|v| v.min(u8::MAX as u32) as u8))
}

/// Deserialize an optional `u64` tolerating floats (e.g. `0.0` emitted by FW `5.2.1`) and null.
fn deserialize_opt_u64<'de, D>(deserializer: D) -> std::result::Result<Option<u64>, D::Error>
where
    D: Deserializer<'de>,
{
    struct OptU64Visitor;

    impl<'de> Visitor<'de> for OptU64Visitor {
        type Value = Option<u64>;

        fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str("a non-negative integer, float, or null")
        }

        fn visit_none<E>(self) -> std::result::Result<Self::Value, E> {
            Ok(None)
        }

        fn visit_unit<E>(self) -> std::result::Result<Self::Value, E> {
            Ok(None)
        }

        fn visit_some<D>(self, deserializer: D) -> std::result::Result<Self::Value, D::Error>
        where
            D: Deserializer<'de>,
        {
            deserializer.deserialize_any(self)
        }

        fn visit_u64<E: DeError>(self, v: u64) -> std::result::Result<Self::Value, E> {
            Ok(Some(v))
        }

        fn visit_i64<E: DeError>(self, v: i64) -> std::result::Result<Self::Value, E> {
            u64::try_from(v)
                .map(Some)
                .map_err(|_| E::custom(format!("invalid negative u64: {v}")))
        }

        fn visit_f64<E: DeError>(self, v: f64) -> std::result::Result<Self::Value, E> {
            if !v.is_finite() || v < 0.0 {
                return Err(E::custom(format!("invalid u64 float: {v}")));
            }
            let rounded = v.round();
            if rounded >= u64::MAX as f64 {
                return Err(E::custom(format!("u64 float out of range: {v}")));
            }
            Ok(Some(rounded as u64))
        }
    }

    deserializer.deserialize_any(OptU64Visitor)
}

/// Deserialize an optional `u32` tolerating integer-valued or fractional floats
/// (e.g. FlashForge firmware 5.2.1 emits `"printSpeedAdjust": 0.0`).
fn deserialize_opt_u32<'de, D>(deserializer: D) -> std::result::Result<Option<u32>, D::Error>
where
    D: Deserializer<'de>,
{
    struct OptU32Visitor;

    impl<'de> Visitor<'de> for OptU32Visitor {
        type Value = Option<u32>;

        fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str("a non-negative integer, float, or null")
        }

        fn visit_none<E>(self) -> std::result::Result<Self::Value, E> {
            Ok(None)
        }

        fn visit_unit<E>(self) -> std::result::Result<Self::Value, E> {
            Ok(None)
        }

        fn visit_some<D>(self, deserializer: D) -> std::result::Result<Self::Value, D::Error>
        where
            D: Deserializer<'de>,
        {
            deserializer.deserialize_any(self)
        }

        fn visit_u64<E: DeError>(self, v: u64) -> std::result::Result<Self::Value, E> {
            u32::try_from(v)
                .map(Some)
                .map_err(|_| E::custom(format!("u32 out of range: {v}")))
        }

        fn visit_i64<E: DeError>(self, v: i64) -> std::result::Result<Self::Value, E> {
            u32::try_from(v)
                .map(Some)
                .map_err(|_| E::custom(format!("invalid negative or out-of-range u32: {v}")))
        }

        fn visit_f64<E: DeError>(self, v: f64) -> std::result::Result<Self::Value, E> {
            if !v.is_finite() || v < 0.0 {
                return Err(E::custom(format!("invalid u32 float: {v}")));
            }
            let rounded = v.round();
            if rounded > u32::MAX as f64 {
                return Err(E::custom(format!("u32 float out of range: {v}")));
            }
            Ok(Some(rounded as u32))
        }
    }

    deserializer.deserialize_any(OptU32Visitor)
}

/// Known FlashForge 3D printer models mapped to protocol capabilities.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum FlashForgeModel {
    Adventurer3,
    Adventurer4,
    Guider2s,
    Guider3Ultra,
    Adventurer5M,
    Adventurer5MPro,
    AdventurerA5,
    Ad5x,
    Creator5,
    Creator5Pro,
    Guider4,
    Guider4Pro,
}

impl FlashForgeModel {
    /// Whether this model exposes the modern HTTP REST API on port 8898.
    pub fn supports_http_8898(self) -> bool {
        !matches!(
            self,
            Self::Adventurer3 | Self::Adventurer4 | Self::Guider2s | Self::Guider3Ultra
        )
    }

    /// Whether this model exposes the legacy TCP G/M-code interface on port 8899.
    pub fn supports_tcp_8899(self) -> bool {
        !matches!(
            self,
            Self::Creator5 | Self::Creator5Pro | Self::Guider4 | Self::Guider4Pro
        )
    }

    /// Whether this model supports the 4-color Intelligent Filament System (IFS).
    pub fn supports_ifs(self) -> bool {
        matches!(self, Self::Ad5x)
    }

    /// Whether this model includes internal/external HEPA filtration control.
    pub fn supports_filtration(self) -> bool {
        matches!(
            self,
            Self::Adventurer5MPro | Self::Creator5Pro | Self::Guider4Pro
        )
    }

    /// Whether this model is dual-extruder / supports independent material stations.
    pub fn supports_dual_extruder(self) -> bool {
        matches!(
            self,
            Self::Creator5 | Self::Creator5Pro | Self::Guider3Ultra
        )
    }

    /// Default HTTP port for models supporting REST API.
    pub const fn default_http_port() -> u16 {
        8898
    }

    /// Default legacy TCP port.
    pub const fn default_tcp_port() -> u16 {
        8899
    }

    /// Default MJPEG camera port.
    pub const fn default_camera_port() -> u16 {
        8080
    }
}

/// Generic envelope returned by FlashForge HTTP 8898 endpoints.
#[derive(Debug, Clone, Deserialize)]
pub struct HttpEnvelope<T> {
    #[serde(default)]
    pub code: i64,
    #[serde(default)]
    pub message: Option<String>,
    #[serde(default)]
    pub detail: Option<T>,
    #[serde(default)]
    pub product: Option<T>,
}

/// Subset of fields returned by `POST /product`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct ProductInfo {
    #[serde(default, alias = "lightCtrlState")]
    pub light_ctrl_state: Option<i64>,
    #[serde(default, alias = "nozzleTempCtrlState")]
    pub nozzle_temp_ctrl_state: Option<i64>,
    #[serde(default, alias = "platformTempCtrlState")]
    pub platform_temp_ctrl_state: Option<i64>,
    #[serde(default, alias = "chamberTempCtrlState")]
    pub chamber_temp_ctrl_state: Option<i64>,
    #[serde(default, alias = "internalFanCtrlState")]
    pub internal_fan_ctrl_state: Option<i64>,
    #[serde(default, alias = "externalFanCtrlState")]
    pub external_fan_ctrl_state: Option<i64>,
    #[serde(default, alias = "nozzleCnt", deserialize_with = "deserialize_opt_u32")]
    pub nozzle_cnt: Option<u32>,
}

/// Slot info entry inside AD5X `matlStationInfo.slotInfos`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct SlotInfo {
    #[serde(alias = "slotId", alias = "slotID")]
    pub slot_id: u8,
    #[serde(default, alias = "hasFilament")]
    pub has_filament: bool,
    #[serde(default, alias = "materialName")]
    pub material_name: Option<String>,
    #[serde(default, alias = "materialColor")]
    pub material_color: Option<String>,
}

/// Multi-material station status (`matlStationInfo` / `MatlStationInfo`).
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct MatlStationInfo {
    #[serde(default, alias = "slotCnt", alias = "SlotCnt")]
    pub slot_cnt: Option<u8>,
    #[serde(default, alias = "currentSlot")]
    pub current_slot: Option<u8>,
    #[serde(default, alias = "currentLoadSlot")]
    pub current_load_slot: Option<u8>,
    #[serde(default, alias = "stateAction")]
    pub state_action: Option<i32>,
    #[serde(default, alias = "stateStep")]
    pub state_step: Option<i32>,
    #[serde(default, alias = "slotInfos", alias = "SlotInfos")]
    pub slot_infos: Vec<SlotInfo>,
}

impl MatlStationInfo {
    pub fn to_unified(&self) -> MaterialSystemStatus {
        let slot_exists = |s: u8| {
            self.slot_infos.is_empty() || self.slot_infos.iter().any(|i| i.slot_id == s)
        };
        let active = self
            .current_load_slot
            .filter(|&s| slot_exists(s))
            .or_else(|| self.current_slot.filter(|&s| slot_exists(s)));
        let slots = self
            .slot_infos
            .iter()
            .map(|s| FilamentSlot {
                unit_id: 0,
                slot_id: s.slot_id,
                material: s.material_name.clone().filter(|m| !m.is_empty()),
                color_rgba: s.material_color.clone().filter(|c| !c.is_empty()),
                remaining_percent: None,
                nozzle_temp_min: None,
                nozzle_temp_max: None,
                active: active == Some(s.slot_id),
                has_filament: s.has_filament,
            })
            .collect();
        MaterialSystemStatus {
            active_unit_id: Some(0),
            active_slot_id: active,
            slots,
        }
    }
}

/// Material mapping entry sent in `/uploadGcode` headers and `/printGcode` JSON body.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct MaterialMapping {
    #[serde(rename = "toolId")]
    pub tool_id: u8,
    #[serde(rename = "slotId")]
    pub slot_id: u8,
    #[serde(rename = "materialName")]
    pub material_name: String,
    #[serde(rename = "toolMaterialColor")]
    pub tool_material_color: String,
    #[serde(rename = "slotMaterialColor")]
    pub slot_material_color: String,
}

/// Comprehensive real-time telemetry returned by `POST /detail`.
/// Field names and aliases match Flash Studio Desktop 1.7.24 (`FlashNetwork.dll`).
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct PrinterDetail {
    #[serde(default)]
    pub name: Option<String>,
    #[serde(default, alias = "ipAddr")]
    pub ip_addr: Option<String>,
    #[serde(default, alias = "macAddr")]
    pub mac_addr: Option<String>,
    #[serde(default, alias = "firmwareVersion")]
    pub firmware_version: Option<String>,
    #[serde(default)]
    pub status: Option<String>,
    #[serde(default, alias = "errorCode")]
    pub error_code: Option<String>,
    #[serde(default, alias = "errorCodeUrl")]
    pub error_code_url: Option<String>,
    #[serde(default, alias = "rightTemp")]
    pub right_temp: Option<f32>,
    #[serde(default, alias = "rightTargetTemp")]
    pub right_target_temp: Option<f32>,
    #[serde(default, alias = "leftTemp")]
    pub left_temp: Option<f32>,
    #[serde(default, alias = "leftTargetTemp")]
    pub left_target_temp: Option<f32>,
    #[serde(default, alias = "platTemp")]
    pub plat_temp: Option<f32>,
    #[serde(default, alias = "platTargetTemp")]
    pub plat_target_temp: Option<f32>,
    #[serde(default, alias = "chamberTemp", alias = "chamberTemperature")]
    pub chamber_temp: Option<f32>,
    #[serde(default, alias = "chamberTargetTemp", alias = "chamberTargetTemperature")]
    pub chamber_target_temp: Option<f32>,
    #[serde(default, alias = "nozzleCnt", deserialize_with = "deserialize_opt_u32")]
    pub nozzle_cnt: Option<u32>,
    #[serde(default, alias = "nozzleModel")]
    pub nozzle_model: Option<String>,
    #[serde(default, alias = "nozzleStyle")]
    pub nozzle_style: Option<i32>,
    #[serde(default, alias = "printFileName")]
    pub print_file_name: Option<String>,
    #[serde(default, alias = "printFileThumbUrl")]
    pub print_file_thumb_url: Option<String>,
    #[serde(default, alias = "printProgress")]
    pub print_progress: Option<f32>,
    #[serde(default, alias = "printLayer", alias = "currentPrintLayer", deserialize_with = "deserialize_opt_u32")]
    pub print_layer: Option<u32>,
    #[serde(default, alias = "targetPrintLayer", deserialize_with = "deserialize_opt_u32")]
    pub target_print_layer: Option<u32>,
    #[serde(default, alias = "printDuration", deserialize_with = "deserialize_opt_u64")]
    pub print_duration: Option<u64>,
    #[serde(default, alias = "estimatedTime")]
    pub estimated_time: Option<f32>,
    #[serde(default, alias = "printSpeedAdjust", deserialize_with = "deserialize_opt_u32")]
    pub print_speed_adjust: Option<u32>,
    #[serde(default, alias = "currentPrintSpeed")]
    pub current_print_speed: Option<f32>,
    #[serde(default, alias = "coolingFanSpeed", deserialize_with = "deserialize_opt_u8")]
    pub cooling_fan_speed: Option<u8>,
    #[serde(default, alias = "coolingFanLeftSpeed", deserialize_with = "deserialize_opt_u8")]
    pub cooling_fan_left_speed: Option<u8>,
    #[serde(default, alias = "chamberFanSpeed", deserialize_with = "deserialize_opt_u8")]
    pub chamber_fan_speed: Option<u8>,
    #[serde(default, alias = "internalFanStatus")]
    pub internal_fan_status: Option<String>,
    #[serde(default, alias = "externalFanStatus")]
    pub external_fan_status: Option<String>,
    #[serde(default, alias = "clearFanStatus")]
    pub clear_fan_status: Option<String>,
    #[serde(default)]
    pub tvoc: Option<f32>,
    #[serde(default, alias = "doorStatus")]
    pub door_status: Option<String>,
    #[serde(default, alias = "lightStatus")]
    pub light_status: Option<String>,
    #[serde(default, alias = "autoShutdown")]
    pub auto_shutdown: Option<String>,
    #[serde(default, alias = "autoShutdownTime", deserialize_with = "deserialize_opt_u64")]
    pub auto_shutdown_time: Option<u64>,
    #[serde(default, alias = "remainingDiskSpace")]
    pub remaining_disk_space: Option<f64>,
    #[serde(default, alias = "cameraStreamUrl")]
    pub camera_stream_url: Option<String>,
    #[serde(default, alias = "fillAmount")]
    pub fill_amount: Option<f32>,
    #[serde(default, alias = "zAxisCompensation")]
    pub z_axis_compensation: Option<f64>,
    #[serde(default, alias = "jobID")]
    pub job_id: Option<String>,
    #[serde(default, alias = "hasMatlStation", alias = "HasMatlStation")]
    pub has_matl_station: Option<bool>,
    #[serde(default, alias = "matlStationInfo", alias = "MatlStationInfo")]
    pub matl_station_info: Option<MatlStationInfo>,
}

impl PrinterDetail {
    pub fn parsed_state(&self) -> PrinterState {
        match self.status.as_deref().unwrap_or("").to_ascii_lowercase().as_str() {
            "ready" | "idle" => PrinterState::Idle,
            "printing" | "building" => PrinterState::Printing,
            "paused" | "pausing" => PrinterState::Paused,
            "completed" | "finished" => PrinterState::Finished,
            "cancel" | "cancelled" | "canceled" | "stopped" => PrinterState::Cancelled,
            "error" | "failed" => PrinterState::Error,
            "busy" | "heating" | "calibrating" | "homing" | "leveling" => PrinterState::Preparing,
            "" => PrinterState::Unknown(String::new()),
            other => PrinterState::Unknown(other.to_string()),
        }
    }

    pub fn alerts(&self) -> Vec<PrinterAlert> {
        match self.error_code.as_deref() {
            Some(code) if !code.is_empty() && code != "0" => vec![PrinterAlert {
                code: code.to_string(),
                message: None,
                url: self.error_code_url.clone(),
            }],
            _ => Vec::new(),
        }
    }
}

/// Entry from `POST /gcodeList`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct GcodeListResponse {
    #[serde(default)]
    pub code: i64,
    #[serde(default)]
    pub message: Option<String>,
    #[serde(default, alias = "gcodeList")]
    pub gcode_list: Vec<String>,
    #[serde(default, alias = "gcodeListDetail")]
    pub gcode_list_detail: Vec<GcodeFileDetail>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct GcodeFileDetail {
    #[serde(alias = "gcodeFileName")]
    pub gcode_file_name: String,
    #[serde(default, alias = "printingTime")]
    pub printing_time: Option<u64>,
    #[serde(default, alias = "totalFilamentWeight")]
    pub total_filament_weight: Option<f32>,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn model_capabilities() {
        assert!(FlashForgeModel::Adventurer3.supports_tcp_8899());
        assert!(!FlashForgeModel::Adventurer3.supports_http_8898());

        assert!(FlashForgeModel::Adventurer5MPro.supports_http_8898());
        assert!(FlashForgeModel::Adventurer5MPro.supports_tcp_8899());
        assert!(FlashForgeModel::Adventurer5MPro.supports_filtration());

        assert!(FlashForgeModel::Ad5x.supports_ifs());

        assert!(FlashForgeModel::Creator5Pro.supports_http_8898());
        assert!(!FlashForgeModel::Creator5Pro.supports_tcp_8899());
        assert!(FlashForgeModel::Creator5Pro.supports_dual_extruder());
    }

    #[test]
    fn detail_handles_pascal_and_camel_case_ifs() {
        let json = r##"{
            "status": "printing",
            "rightTemp": 219.5,
            "rightTargetTemp": 220.0,
            "platTemp": 59.8,
            "platTargetTemp": 60.0,
            "printProgress": 0.55,
            "printLayer": 42,
            "targetPrintLayer": 100,
            "HasMatlStation": true,
            "MatlStationInfo": {
                "SlotCnt": 4,
                "currentSlot": 2,
                "SlotInfos": [
                    {"slotId": 1, "hasFilament": true, "materialName": "PLA", "materialColor": "#FFFFFF"},
                    {"slotId": 2, "hasFilament": true, "materialName": "PETG", "materialColor": "#000000"}
                ]
            }
        }"##;
        let detail: PrinterDetail = serde_json::from_str(json).unwrap();
        assert_eq!(detail.parsed_state(), PrinterState::Printing);
        let ms = detail.matl_station_info.unwrap().to_unified();
        assert_eq!(ms.active_slot_id, Some(2));
        assert_eq!(ms.slots.len(), 2);
        assert!(ms.slots[1].active);
    }

    #[test]
    fn detail_tolerates_float_print_speed_adjust_from_fw_521() {
        let json = r#"{
            "autoShutdown": "open",
            "autoShutdownTime": 30,
            "cameraStreamUrl": "http://192.0.2.73:8080/?action=stream",
            "chamberFanSpeed": 0,
            "chamberTargetTemp": 0,
            "chamberTemp": 0,
            "coolingFanSpeed": 0,
            "currentPrintSpeed": 0,
            "doorStatus": "close",
            "errorCode": "",
            "estimatedTime": 0.0,
            "externalFanStatus": "close",
            "fillAmount": 0,
            "firmwareVersion": "5.2.1",
            "internalFanStatus": "close",
            "ipAddr": "192.0.2.73",
            "leftTargetTemp": 0,
            "leftTemp": 0,
            "lightStatus": "open",
            "macAddr": "24:A1:0D:B8:9E:4F",
            "name": "SNM0000000001",
            "nozzleCnt": 1,
            "nozzleModel": "0.8mm",
            "nozzleStyle": 0,
            "platTargetTemp": 0.0,
            "platTemp": 15.81,
            "printDuration": 0,
            "printFileName": "",
            "printFileThumbUrl": "",
            "printLayer": 0,
            "printProgress": 0.0,
            "printSpeedAdjust": 0.0,
            "remainingDiskSpace": 4.436,
            "rightTargetTemp": 0.0,
            "rightTemp": 16.28,
            "status": "ready",
            "targetPrintLayer": 0,
            "tvoc": 22
        }"#;
        let detail: PrinterDetail = serde_json::from_str(json).unwrap();
        assert_eq!(detail.parsed_state(), PrinterState::Idle);
        assert_eq!(detail.name.as_deref(), Some("SNM0000000001"));
        assert_eq!(detail.firmware_version.as_deref(), Some("5.2.1"));
        assert_eq!(detail.print_speed_adjust, Some(0));
        assert_eq!(detail.nozzle_cnt, Some(1));

        // Also handles non-zero float and null / integer / missing.
        let d_float: PrinterDetail =
            serde_json::from_str(r#"{"printSpeedAdjust": 100.0}"#).unwrap();
        assert_eq!(d_float.print_speed_adjust, Some(100));
        let d_null: PrinterDetail = serde_json::from_str(r#"{"printSpeedAdjust": null}"#).unwrap();
        assert_eq!(d_null.print_speed_adjust, None);
        let d_int: PrinterDetail = serde_json::from_str(r#"{"printSpeedAdjust": 80}"#).unwrap();
        assert_eq!(d_int.print_speed_adjust, Some(80));
        let d_missing: PrinterDetail = serde_json::from_str(r#"{}"#).unwrap();
        assert_eq!(d_missing.print_speed_adjust, None);
        assert!(serde_json::from_str::<PrinterDetail>(r#"{"printSpeedAdjust": -1.0}"#).is_err());

        let d_z: PrinterDetail =
            serde_json::from_str(r#"{"zAxisCompensation": -0.05}"#).unwrap();
        assert_eq!(d_z.z_axis_compensation, Some(-0.05));
    }

    #[test]
    fn detail_parses_cancelled_states() {
        for raw in ["cancel", "cancelled", "canceled", "stopped", "CANCELLED"] {
            let d: PrinterDetail =
                serde_json::from_str(&format!(r#"{{"status":"{raw}"}}"#)).unwrap();
            assert_eq!(d.parsed_state(), PrinterState::Cancelled, "status={raw}");
        }
    }

    #[test]
    fn detail_tolerates_floats_across_numeric_fields_and_1based_ifs_active_slot() {
        let json = r#"{
            "nozzleCnt": 1.0,
            "printLayer": 12.0,
            "targetPrintLayer": 100.0,
            "printDuration": 240.0,
            "coolingFanSpeed": 75.0,
            "coolingFanLeftSpeed": 25.0,
            "chamberFanSpeed": 50.0,
            "autoShutdownTime": 30.0,
            "matlStationInfo": {
                "currentLoadSlot": 0,
                "currentSlot": 2,
                "slotInfos": [
                    {"slotId": 1, "hasFilament": true, "materialName": "PLA"},
                    {"slotId": 2, "hasFilament": true, "materialName": "PETG"}
                ]
            }
        }"#;
        let d: PrinterDetail = serde_json::from_str(json).unwrap();
        assert_eq!(d.nozzle_cnt, Some(1));
        assert_eq!(d.print_layer, Some(12));
        assert_eq!(d.target_print_layer, Some(100));
        assert_eq!(d.print_duration, Some(240));
        assert_eq!(d.cooling_fan_speed, Some(75));
        assert_eq!(d.cooling_fan_left_speed, Some(25));
        assert_eq!(d.chamber_fan_speed, Some(50));
        assert_eq!(d.auto_shutdown_time, Some(30));
        let ms = d.matl_station_info.unwrap().to_unified();
        assert_eq!(ms.active_slot_id, Some(2));
        assert!(ms.slots[1].active);
    }
}
