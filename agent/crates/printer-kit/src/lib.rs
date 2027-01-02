pub use bambulab;
pub use flashforge;
#[cfg(feature = "hub")]
pub mod hub;
pub use printer_core::{
    self, Axis, Brand, CalibrationRequest, CameraClient, CameraFrame, ConnectionMode,
    DiscoveredPrinter, ExtrusionCalibrationProfile, FanStatus, FanTarget, FilamentSlot, FileEntry,
    FirmwareStatus, HmsDecodedAlert, MaterialSystemStatus, PairedPrinter, PrintOptions,
    PrintTaskRecord, PrinterAlert, PrinterClient, PrinterError, PrinterOptions, PrinterState,
    PrinterStatus, PrinterStore, Result, Temperature, TimelapseEntry,
};

use std::net::IpAddr;
use std::path::Path;
use std::time::Duration;

use async_trait::async_trait;
use bambulab::{BambuClient, BambuCloudClient, BambuModel};
use flashforge::{FlashForgeClient, FlashForgeCloudClient, FlashForgeModel};

/// Unified printer handle wrapping either a FlashForge or Bambu Lab client.
pub enum UnifiedPrinter {
    FlashForge(FlashForgeClient),
    BambuLab(BambuClient),
}

impl UnifiedPrinter {
    /// Construct a FlashForge printer client routed automatically by model capability.
    pub fn flashforge(
        model: FlashForgeModel,
        ip: IpAddr,
        serial_number: Option<String>,
        check_code: Option<String>,
    ) -> Result<Self> {
        Ok(Self::FlashForge(FlashForgeClient::new(
            model,
            ip,
            serial_number,
            check_code,
        )?))
    }

    /// Construct a Bambu Lab LAN-Mode client (MQTT `8883` + Implicit FTPS `990` + camera helper).
    pub fn bambulab(
        model: BambuModel,
        ip: IpAddr,
        serial: impl Into<String>,
        access_code: impl Into<String>,
    ) -> Self {
        Self::BambuLab(BambuClient::lan(model, ip, serial, access_code))
    }

    /// Instantiate a live client directly from a saved [`PairedPrinter`] record.
    pub fn from_paired(paired: &PairedPrinter) -> Result<Self> {
        let ip = paired.ip.ok_or_else(|| {
            PrinterError::Connection(format!(
                "paired printer '{}' ({}) has no LAN IP configured",
                paired.name, paired.serial
            ))
        })?;
        match paired.brand {
            Brand::FlashForge => {
                let model = paired
                    .model
                    .as_deref()
                    .and_then(parse_flashforge_model)
                    .unwrap_or(FlashForgeModel::Adventurer5MPro);
                Self::flashforge(
                    model,
                    ip,
                    Some(paired.serial.clone()),
                    paired.access_code.clone(),
                )
            }
            Brand::BambuLab => {
                let model = paired
                    .model
                    .as_deref()
                    .and_then(BambuModel::from_dev_model)
                    .or_else(|| paired.model.as_deref().and_then(parse_bambu_model_variant))
                    .unwrap_or(BambuModel::P1S);
                let access_code = paired.access_code.clone().ok_or_else(|| {
                    PrinterError::Auth(format!(
                        "paired Bambu Lab printer '{}' has no access_code",
                        paired.serial
                    ))
                })?;
                Ok(Self::bambulab(model, ip, paired.serial.clone(), access_code))
            }
        }
    }

    /// Return the brand of the wrapped printer.
    pub fn brand(&self) -> Brand {
        match self {
            Self::FlashForge(_) => Brand::FlashForge,
            Self::BambuLab(_) => Brand::BambuLab,
        }
    }
}

fn parse_flashforge_model(s: &str) -> Option<FlashForgeModel> {
    match s {
        "Adventurer3" => Some(FlashForgeModel::Adventurer3),
        "Adventurer4" => Some(FlashForgeModel::Adventurer4),
        "Guider2s" => Some(FlashForgeModel::Guider2s),
        "Guider3Ultra" => Some(FlashForgeModel::Guider3Ultra),
        "Adventurer5M" => Some(FlashForgeModel::Adventurer5M),
        "Adventurer5MPro" => Some(FlashForgeModel::Adventurer5MPro),
        "AdventurerA5" => Some(FlashForgeModel::AdventurerA5),
        "Ad5x" => Some(FlashForgeModel::Ad5x),
        "Creator5" => Some(FlashForgeModel::Creator5),
        "Creator5Pro" => Some(FlashForgeModel::Creator5Pro),
        "Guider4" => Some(FlashForgeModel::Guider4),
        "Guider4Pro" => Some(FlashForgeModel::Guider4Pro),
        _ => None,
    }
}

fn parse_bambu_model_variant(s: &str) -> Option<BambuModel> {
    match s {
        "X1" => Some(BambuModel::X1),
        "X1C" => Some(BambuModel::X1C),
        "X1E" => Some(BambuModel::X1E),
        "P1P" => Some(BambuModel::P1P),
        "P1S" => Some(BambuModel::P1S),
        "A1Mini" => Some(BambuModel::A1Mini),
        "A1" => Some(BambuModel::A1),
        "H2D" => Some(BambuModel::H2D),
        "H2DPro" => Some(BambuModel::H2DPro),
        "H2S" => Some(BambuModel::H2S),
        "H2C" => Some(BambuModel::H2C),
        "P2S" => Some(BambuModel::P2S),
        "X2D" => Some(BambuModel::X2D),
        _ => None,
    }
}

/// High-level device manager wrapping a persistent [`PrinterStore`] and auth-code pairing flows.
pub struct PrinterManager {
    store: PrinterStore,
}

impl PrinterManager {
    /// Open (or create) a JSON-backed device manager at `path`.
    pub fn open(path: impl AsRef<Path>) -> Result<Self> {
        Ok(Self {
            store: PrinterStore::load(path)?,
        })
    }

    /// Create an in-memory manager (does not write to disk).
    pub fn in_memory() -> Self {
        Self {
            store: PrinterStore::in_memory(),
        }
    }

    /// Pair and verify a FlashForge printer on the LAN using its `checkCode`.
    pub async fn pair_flashforge_lan(
        &mut self,
        ip: IpAddr,
        serial_number: Option<String>,
        check_code: impl Into<String>,
        model_hint: Option<FlashForgeModel>,
    ) -> Result<PairedPrinter> {
        let paired =
            flashforge::add_printer_by_check_code(ip, serial_number, check_code, model_hint).await?;
        self.store.upsert(paired.clone());
        self.store.flush()?;
        Ok(paired)
    }

    /// Pair and verify a Bambu Lab printer on the LAN using its 8-character `Access Code`.
    pub async fn pair_bambu_lan(
        &mut self,
        ip: IpAddr,
        serial: Option<String>,
        access_code: impl Into<String>,
        model_hint: Option<BambuModel>,
        discovery_timeout: Duration,
    ) -> Result<PairedPrinter> {
        let paired = bambulab::add_printer_by_access_code(
            ip,
            serial,
            access_code,
            model_hint,
            discovery_timeout,
        )
        .await?;
        self.store.upsert(paired.clone());
        self.store.flush()?;
        Ok(paired)
    }

    /// Bind a FlashForge printer to a cloud account using `serialNumber` + `checkCode` and save it.
    pub async fn pair_flashforge_cloud(
        &mut self,
        cloud: &FlashForgeCloudClient,
        serial_number: impl Into<String>,
        check_code: impl Into<String>,
        device_name: impl Into<String>,
    ) -> Result<PairedPrinter> {
        let sn = serial_number.into();
        let cc = check_code.into();
        let name = device_name.into();
        let _resp = cloud.bind_device(&sn, &cc, &name).await?;
        let paired = PairedPrinter {
            id: format!("flashforge-cloud:{sn}"),
            brand: Brand::FlashForge,
            model: None,
            name,
            serial: sn,
            ip: None,
            port: None,
            access_code: Some(cc),
            connection_mode: ConnectionMode::Cloud,
            firmware_version: None,
            verified: true,
            extra: Default::default(),
        };
        self.store.upsert(paired.clone());
        self.store.flush()?;
        Ok(paired)
    }

    /// Bind a Bambu Lab printer to a cloud account using its screen-generated `PIN Code` and save it.
    pub async fn pair_bambu_cloud_pin(
        &mut self,
        cloud: &BambuCloudClient,
        device_id: impl Into<String>,
        device_name: impl Into<String>,
        pin_code: impl Into<String>,
    ) -> Result<PairedPrinter> {
        let serial = device_id.into();
        let name = device_name.into();
        let pin = pin_code.into();
        let _resp = cloud.bind_device_with_pin(&serial, &name, &pin).await?;
        let paired = PairedPrinter {
            id: format!("bambulab-cloud:{serial}"),
            brand: Brand::BambuLab,
            model: None,
            name,
            serial,
            ip: None,
            port: Some(BambuModel::default_mqtt_port()),
            access_code: None,
            connection_mode: ConnectionMode::Cloud,
            firmware_version: None,
            verified: true,
            extra: Default::default(),
        };
        self.store.upsert(paired.clone());
        self.store.flush()?;
        Ok(paired)
    }

    /// Insert or update a paired printer record directly and persist.
    pub fn save_printer(&mut self, paired: PairedPrinter) -> Result<()> {
        self.store.upsert(paired);
        self.store.flush()
    }

    /// Build a [`UnifiedPrinter`] handle for a previously paired printer.
    pub fn connect_by_serial(&self, serial: &str) -> Result<UnifiedPrinter> {
        let paired = self.store.get(serial).ok_or_else(|| {
            PrinterError::Connection(format!("no paired printer found for serial '{serial}'"))
        })?;
        UnifiedPrinter::from_paired(paired)
    }

    pub fn rename(&mut self, serial: &str, new_name: impl Into<String>) -> Result<bool> {
        let changed = self.store.rename(serial, new_name);
        if changed {
            self.store.flush()?;
        }
        Ok(changed)
    }

    pub fn remove(&mut self, serial: &str) -> Result<bool> {
        let removed = self.store.remove_by_serial(serial);
        if removed {
            self.store.flush()?;
        }
        Ok(removed)
    }

    pub fn list(&self) -> &[PairedPrinter] {
        self.store.list()
    }
}

#[async_trait]
impl PrinterClient for UnifiedPrinter {
    async fn connect(&self) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.connect().await,
            Self::BambuLab(c) => c.connect().await,
        }
    }

    async fn disconnect(&self) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.disconnect().await,
            Self::BambuLab(c) => c.disconnect().await,
        }
    }

    async fn status(&self) -> Result<PrinterStatus> {
        match self {
            Self::FlashForge(c) => c.status().await,
            Self::BambuLab(c) => c.status().await,
        }
    }

    async fn pause(&self) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.pause().await,
            Self::BambuLab(c) => c.pause().await,
        }
    }

    async fn resume(&self) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.resume().await,
            Self::BambuLab(c) => c.resume().await,
        }
    }

    async fn cancel(&self) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.cancel().await,
            Self::BambuLab(c) => c.cancel().await,
        }
    }

    async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.set_nozzle_temp(extruder_index, temp_c).await,
            Self::BambuLab(c) => c.set_nozzle_temp(extruder_index, temp_c).await,
        }
    }

    async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.set_bed_temp(temp_c).await,
            Self::BambuLab(c) => c.set_bed_temp(temp_c).await,
        }
    }

    async fn set_chamber_temp(&self, temp_c: f32) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.set_chamber_temp(temp_c).await,
            Self::BambuLab(c) => c.set_chamber_temp(temp_c).await,
        }
    }

    async fn set_fan_speed(&self, target: FanTarget, percent: u8) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.set_fan_speed(target, percent).await,
            Self::BambuLab(c) => c.set_fan_speed(target, percent).await,
        }
    }

    async fn set_light(&self, on: bool) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.set_light(on).await,
            Self::BambuLab(c) => c.set_light(on).await,
        }
    }

    async fn home(&self, axes: &[Axis]) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.home(axes).await,
            Self::BambuLab(c) => c.home(axes).await,
        }
    }

    async fn jog(&self, axis: Axis, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.jog(axis, distance_mm, feedrate_mm_per_min).await,
            Self::BambuLab(c) => c.jog(axis, distance_mm, feedrate_mm_per_min).await,
        }
    }

    async fn send_gcode(&self, gcode: &str) -> Result<String> {
        match self {
            Self::FlashForge(c) => c.send_gcode(gcode).await,
            Self::BambuLab(c) => c.send_gcode(gcode).await,
        }
    }

    async fn list_files(&self) -> Result<Vec<FileEntry>> {
        match self {
            Self::FlashForge(c) => c.list_files().await,
            Self::BambuLab(c) => c.list_files().await,
        }
    }

    async fn upload_file(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
    ) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.upload_file(filename, data, options).await,
            Self::BambuLab(c) => c.upload_file(filename, data, options).await,
        }
    }

    async fn start_print(&self, filename: &str, options: &PrintOptions) -> Result<()> {
        match self {
            Self::FlashForge(c) => c.start_print(filename, options).await,
            Self::BambuLab(c) => c.start_print(filename, options).await,
        }
    }

    async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>> {
        match self {
            Self::FlashForge(c) => c.fetch_thumbnail(filename).await,
            Self::BambuLab(c) => c.fetch_thumbnail(filename).await,
        }
    }

    async fn material_status(&self) -> Result<Option<MaterialSystemStatus>> {
        match self {
            Self::FlashForge(c) => c.material_status().await,
            Self::BambuLab(c) => c.material_status().await,
        }
    }
}

/// Run FlashForge UDP discovery (`19000`) and Bambu Lab SSDP discovery (`2021`) concurrently.
pub async fn discover_all(timeout: Duration) -> Vec<DiscoveredPrinter> {
    let (ff_res, bl_res) = tokio::join!(
        flashforge::discover_printers(timeout),
        bambulab::discover_printers(timeout),
    );

    let mut all = Vec::new();
    match ff_res {
        Ok(list) => all.extend(list),
        Err(e) => tracing::warn!("FlashForge discovery error: {e}"),
    }
    match bl_res {
        Ok(list) => all.extend(list),
        Err(e) => tracing::warn!("Bambu Lab discovery error: {e}"),
    }
    all
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    #[test]
    fn unified_printer_routes_brand_correctly() {
        let ff = UnifiedPrinter::flashforge(
            FlashForgeModel::Adventurer5MPro,
            IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20)),
            Some("SN123".into()),
            Some("12345678".into()),
        )
        .unwrap();
        assert_eq!(ff.brand(), Brand::FlashForge);

        let bl = UnifiedPrinter::bambulab(
            BambuModel::P1S,
            IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50)),
            "01S00A123456789",
            "87654321",
        );
        assert_eq!(bl.brand(), Brand::BambuLab);
    }

    #[test]
    fn flashforge_http_model_requires_credentials() {
        let res = UnifiedPrinter::flashforge(
            FlashForgeModel::Ad5x,
            IpAddr::V4(Ipv4Addr::new(192, 168, 1, 21)),
            None,
            None,
        );
        assert!(res.is_err());
    }

    #[test]
    fn printer_manager_persists_and_connects_from_paired() {
        let mut mgr = PrinterManager::in_memory();
        mgr.save_printer(PairedPrinter {
            id: "ff:SN999".into(),
            brand: Brand::FlashForge,
            model: Some("Ad5x".into()),
            name: "Desk AD5X".into(),
            serial: "SN999".into(),
            ip: Some(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 30))),
            port: Some(8898),
            access_code: Some("CHECK123".into()),
            connection_mode: ConnectionMode::Lan,
            firmware_version: None,
            verified: true,
            extra: Default::default(),
        })
        .unwrap();
        mgr.save_printer(PairedPrinter {
            id: "bl:01S000".into(),
            brand: Brand::BambuLab,
            model: Some("C12".into()),
            name: "Desk P1S".into(),
            serial: "01S000".into(),
            ip: Some(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50))),
            port: Some(8883),
            access_code: Some("87654321".into()),
            connection_mode: ConnectionMode::Lan,
            firmware_version: None,
            verified: true,
            extra: Default::default(),
        })
        .unwrap();

        assert_eq!(mgr.list().len(), 2);
        let ff = mgr.connect_by_serial("SN999").unwrap();
        assert_eq!(ff.brand(), Brand::FlashForge);
        let bl = mgr.connect_by_serial("01S000").unwrap();
        assert_eq!(bl.brand(), Brand::BambuLab);

        assert!(mgr.rename("SN999", "Lab AD5X").unwrap());
        assert!(mgr.remove("01S000").unwrap());
        assert_eq!(mgr.list().len(), 1);
    }
}
