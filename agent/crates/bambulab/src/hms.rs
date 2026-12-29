use std::collections::HashMap;
use std::path::Path;

use printer_core::{HmsDecodedAlert, PrinterError, Result};
use serde_json::Value;

/// Format `(attr, code)` as a 16-character uppercase hex ecode matching Bambu Studio HMS JSON files.
pub fn format_hms_ecode(attr: u64, code: u64) -> String {
    format!("{:08X}{:08X}", attr & 0xFFFF_FFFF, code & 0xFFFF_FFFF)
}

/// Format `(attr, code)` as human-readable `HMS_XXXX_XXXX_XXXX_XXXX`.
pub fn format_hms_display(attr: u64, code: u64) -> String {
    let ecode = format_hms_ecode(attr, code);
    format!(
        "HMS_{}_{}_{}_{}",
        &ecode[0..4],
        &ecode[4..8],
        &ecode[8..12],
        &ecode[12..16]
    )
}

/// Decode the high-byte HMS module identifier from `attr`.
pub fn decode_module(attr: u64) -> &'static str {
    match ((attr >> 24) & 0xFF) as u8 {
        0x03 => "motion_control",
        0x05 => "mainboard_or_ap",
        0x07 => "ams",
        0x0C => "toolhead_or_xcam",
        0x12 => "ams_unit",
        _ => "unknown",
    }
}

/// Decode severity level from `code` upper 16 bits.
pub fn decode_severity(code: u64) -> &'static str {
    match ((code >> 16) & 0xFFFF) as u16 {
        0x0001 => "fatal",
        0x0002 => "serious",
        0x0003 => "common",
        0x0004 => "info",
        _ => "unknown",
    }
}

/// In-memory HMS error dictionary loaded from Bambu Studio's `resources/hms/hms_<lang>_*.json`.
#[derive(Debug, Clone, Default)]
pub struct HmsCatalog {
    entries: HashMap<String, String>,
}

impl HmsCatalog {
    pub fn new() -> Self {
        Self::default()
    }

    /// Load an HMS JSON string (e.g. `hms_zh-cn_093.json` or `hms_en_093.json`).
    pub fn load_json_str(&mut self, json_str: &str, lang: &str) -> Result<usize> {
        let val: Value = serde_json::from_str(json_str)?;
        let list = val
            .get("data")
            .and_then(|d| d.get("device_hms"))
            .and_then(|h| h.get(lang))
            .and_then(Value::as_array)
            .ok_or_else(|| {
                PrinterError::Protocol(format!("missing data.device_hms.{lang} array in HMS JSON"))
            })?;
        let mut count = 0;
        for item in list {
            if let (Some(ecode), Some(intro)) = (
                item.get("ecode").and_then(Value::as_str),
                item.get("intro").and_then(Value::as_str),
            ) {
                self.entries
                    .insert(ecode.to_ascii_uppercase(), intro.to_string());
                count += 1;
            }
        }
        Ok(count)
    }

    /// Load an HMS JSON file from disk.
    pub fn load_file(&mut self, path: impl AsRef<Path>, lang: &str) -> Result<usize> {
        let raw = std::fs::read_to_string(path)?;
        self.load_json_str(&raw, lang)
    }

    /// Decode `(attr, code)` into a structured [`HmsDecodedAlert`].
    pub fn decode(&self, attr: u64, code: u64) -> HmsDecodedAlert {
        let ecode = format_hms_ecode(attr, code);
        let description = self.entries.get(&ecode).cloned();
        HmsDecodedAlert {
            ecode: format_hms_display(attr, code),
            module: decode_module(attr).to_string(),
            severity: decode_severity(code).to_string(),
            description,
        }
    }

    pub fn len(&self) -> usize {
        self.entries.len()
    }

    pub fn is_empty(&self) -> bool {
        self.entries.is_empty()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_hms_codes_and_json_catalog() {
        let sample = r#"{
            "result": 0,
            "data": {
                "device_hms": {
                    "zh-cn": [
                        { "ecode": "0C00020000010001", "intro": "测高激光器不亮" }
                    ]
                }
            }
        }"#;
        let mut cat = HmsCatalog::new();
        assert_eq!(cat.load_json_str(sample, "zh-cn").unwrap(), 1);
        let alert = cat.decode(0x0C00_0200, 0x0001_0001);
        assert_eq!(alert.ecode, "HMS_0C00_0200_0001_0001");
        assert_eq!(alert.module, "toolhead_or_xcam");
        assert_eq!(alert.severity, "fatal");
        assert_eq!(alert.description.as_deref(), Some("测高激光器不亮"));
    }
}
