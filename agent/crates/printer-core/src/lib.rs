pub mod error;
pub mod model;
pub mod net;
pub mod pairing;
pub mod traits;

pub use error::{PrinterError, Result};
pub use model::{
    Axis, Brand, CalibrationRequest, CameraFrame, DiscoveredPrinter, ExtrusionCalibrationProfile,
    FanStatus, FanTarget, FilamentSlot, FileEntry, FirmwareStatus, HmsDecodedAlert,
    MaterialSystemStatus, PrintOptions, PrintTaskRecord, PrinterAlert, PrinterOptions,
    PrinterState, PrinterStatus, Temperature, TimelapseEntry,
};
pub use pairing::{ConnectionMode, PairedPrinter, PrinterStore};
pub use traits::{CameraClient, PrinterClient};

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::{IpAddr, Ipv4Addr};

    #[test]
    fn printer_status_roundtrip_serde() {
        let status = PrinterStatus {
            state: PrinterState::Printing,
            nozzle_temps: vec![Temperature::new(215.5, 220.0)],
            bed_temp: Temperature::new(60.0, 60.0),
            chamber_temp: Some(Temperature::new(38.2, 40.0)),
            progress_percent: Some(42.5),
            current_layer: Some(25),
            total_layers: Some(120),
            remaining_time_secs: Some(3600),
            current_file: Some("benchy.3mf".into()),
            fans: FanStatus {
                part_cooling_percent: Some(80),
                aux_percent: Some(30),
                chamber_percent: Some(50),
                heatbreak_percent: Some(100),
            },
            light_on: Some(true),
            speed_percent: Some(100),
            material_system: Some(MaterialSystemStatus {
                active_unit_id: Some(0),
                active_slot_id: Some(1),
                slots: vec![FilamentSlot {
                    unit_id: 0,
                    slot_id: 1,
                    material: Some("PLA".into()),
                    color_rgba: Some("#FFFFFFFF".into()),
                    remaining_percent: Some(75),
                    nozzle_temp_min: Some(190),
                    nozzle_temp_max: Some(230),
                    active: true,
                    has_filament: true,
                }],
            }),
            errors: vec![PrinterAlert {
                code: "HMS_0300_0100".into(),
                message: Some("Test alert".into()),
                url: None,
            }],
        };

        let json = serde_json::to_string(&status).expect("serialize");
        let back: PrinterStatus = serde_json::from_str(&json).expect("deserialize");
        assert_eq!(back, status);
    }

    #[test]
    fn print_options_defaults_are_safe() {
        let opts = PrintOptions::default();
        assert!(opts.bed_leveling);
        assert!(!opts.start_immediately);
        assert!(!opts.use_material_system);
        assert!(opts.material_mapping.is_empty());
    }

    #[test]
    fn discovered_printer_roundtrip() {
        let p = DiscoveredPrinter {
            brand: Brand::BambuLab,
            model: Some("C12".into()),
            name: Some("P1S".into()),
            serial: Some("01S00A000000001".into()),
            ip: IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)),
            port: 8883,
            protocol_version: Some("01.07.00.00".into()),
            extra: Default::default(),
        };
        let json = serde_json::to_string(&p).unwrap();
        let back: DiscoveredPrinter = serde_json::from_str(&json).unwrap();
        assert_eq!(back, p);
    }
}
