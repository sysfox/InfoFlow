use serde::{Deserialize, Serialize};

/// Camera streaming protocol used by a Bambu Lab model family.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum CameraProtocol {
    /// Custom TLS + 80B auth + 16B header + raw JPEG stream on TCP port 6000 (P1 / A1).
    Port6000Jpeg,
    /// Standard RTSP over TLS on TCP port 322 (`rtsps://bblp:<code>@<ip>:322/streaming/live/1`).
    Rtsps322,
}

/// Known Bambu Lab 3D printer models mapped from official device codes (`resources/printers/*.json`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum BambuModel {
    X1,
    X1C,
    X1E,
    P1P,
    P1S,
    A1Mini,
    A1,
    H2D,
    H2DPro,
    H2S,
    H2C,
    P2S,
    X2D,
}

impl BambuModel {
    /// Parse Bambu internal device model code (e.g. `"C12"`, `"N2S"`, `"BL-P001"`, `"O1D"`).
    pub fn from_dev_model(code: &str) -> Option<Self> {
        match code.trim().to_ascii_uppercase().as_str() {
            "BL-P001" | "3DPRINTER-X1-CARBON" | "X1C" => Some(Self::X1C),
            "BL-P002" | "3DPRINTER-X1" | "X1" => Some(Self::X1),
            "C13" | "X1E" => Some(Self::X1E),
            "C11" | "P1P" => Some(Self::P1P),
            "C12" | "P1S" => Some(Self::P1S),
            "N1" | "A1MINI" | "A1 MINI" => Some(Self::A1Mini),
            "N2S" | "A1" => Some(Self::A1),
            "O1D" | "H2D" => Some(Self::H2D),
            "O1E" | "H2D PRO" | "H2DPRO" => Some(Self::H2DPro),
            "O1S" | "H2S" => Some(Self::H2S),
            "O1C" | "O1C2" | "H2C" => Some(Self::H2C),
            "N7" | "P2S" => Some(Self::P2S),
            "X2D" => Some(Self::X2D),
            _ => None,
        }
    }

    pub fn dev_model_code(self) -> &'static str {
        match self {
            Self::X1C => "BL-P001",
            Self::X1 => "BL-P002",
            Self::X1E => "C13",
            Self::P1P => "C11",
            Self::P1S => "C12",
            Self::A1Mini => "N1",
            Self::A1 => "N2S",
            Self::H2D => "O1D",
            Self::H2DPro => "O1E",
            Self::H2S => "O1S",
            Self::H2C => "O1C",
            Self::P2S => "N7",
            Self::X2D => "X2D",
        }
    }

    /// Camera protocol used by this model.
    pub fn camera_protocol(self) -> CameraProtocol {
        match self {
            Self::P1P | Self::P1S | Self::A1 | Self::A1Mini => CameraProtocol::Port6000Jpeg,
            Self::X1
            | Self::X1C
            | Self::X1E
            | Self::H2D
            | Self::H2DPro
            | Self::H2S
            | Self::H2C
            | Self::P2S
            | Self::X2D => CameraProtocol::Rtsps322,
        }
    }

    /// Whether MQTT `report` messages are incremental deltas requiring recursive JSON merging.
    pub fn is_delta_mqtt(self) -> bool {
        matches!(self, Self::P1P | Self::P1S | Self::A1 | Self::A1Mini)
    }

    /// Whether this model has dual extruders / nozzles.
    pub fn supports_dual_extruder(self) -> bool {
        matches!(self, Self::H2D | Self::H2DPro | Self::X2D)
    }

    /// Whether this model has an actively heated chamber.
    pub fn supports_chamber_heater(self) -> bool {
        matches!(self, Self::X1E | Self::H2D | Self::H2DPro | Self::H2S | Self::H2C)
    }

    /// Default MQTTS port.
    pub const fn default_mqtt_port() -> u16 {
        8883
    }

    /// Default Implicit FTPS port.
    pub const fn default_ftps_port() -> u16 {
        990
    }

    /// Resolve the MQTT `project_file.url` URI expected by this model family.
    ///
    /// A1 / A1 Mini / X1 / H2 / P2 / X2 expect `file:///sdcard/<path>` whereas P1P / P1S
    /// use `ftp:///<path>`. Pre-qualified `ftp://` or `file://` URLs pass through unchanged.
    pub fn project_file_url(self, filename: &str) -> String {
        if filename.starts_with("ftp://") || filename.starts_with("file://") {
            return filename.to_string();
        }
        let trimmed = filename.trim_start_matches('/');
        match self {
            Self::P1P | Self::P1S => format!("ftp:///{trimmed}"),
            _ => format!("file:///sdcard/{trimmed}"),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_device_codes_and_capabilities() {
        assert_eq!(BambuModel::from_dev_model("BL-P001"), Some(BambuModel::X1C));
        assert_eq!(BambuModel::from_dev_model("C12"), Some(BambuModel::P1S));
        assert_eq!(BambuModel::from_dev_model("N1"), Some(BambuModel::A1Mini));
        assert_eq!(BambuModel::from_dev_model("O1D"), Some(BambuModel::H2D));

        assert_eq!(BambuModel::P1S.camera_protocol(), CameraProtocol::Port6000Jpeg);
        assert!(BambuModel::P1S.is_delta_mqtt());

        assert_eq!(BambuModel::X1C.camera_protocol(), CameraProtocol::Rtsps322);
        assert!(!BambuModel::X1C.is_delta_mqtt());

        assert!(BambuModel::H2D.supports_dual_extruder());
        assert!(BambuModel::H2D.supports_chamber_heater());

        assert_eq!(
            BambuModel::A1.project_file_url("job.gcode.3mf"),
            "file:///sdcard/job.gcode.3mf"
        );
        assert_eq!(
            BambuModel::A1Mini.project_file_url("/job.gcode.3mf"),
            "file:///sdcard/job.gcode.3mf"
        );
        assert_eq!(
            BambuModel::X1C.project_file_url("job.gcode.3mf"),
            "file:///sdcard/job.gcode.3mf"
        );
        assert_eq!(
            BambuModel::P1S.project_file_url("/job.gcode.3mf"),
            "ftp:///job.gcode.3mf"
        );
        assert_eq!(
            BambuModel::A1.project_file_url("ftp:///custom.gcode.3mf"),
            "ftp:///custom.gcode.3mf"
        );
        assert_eq!(
            BambuModel::P1S.project_file_url("file:///sdcard/custom.gcode.3mf"),
            "file:///sdcard/custom.gcode.3mf"
        );
    }
}
