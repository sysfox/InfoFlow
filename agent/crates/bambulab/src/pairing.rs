use std::collections::BTreeMap;
use std::net::IpAddr;
use std::time::Duration;

use printer_core::{Brand, ConnectionMode, PairedPrinter, PrinterError, Result};

use crate::discovery::discover_printers;
use crate::ftps::BambuFtpsClient;
use crate::models::BambuModel;

/// Add and verify a Bambu Lab printer on the LAN using its 8-character `Access Code`.
///
/// If `serial` or `model` is omitted, SSDP discovery (`timeout`) is attempted to auto-fill
/// `USN` (serial), `DevModel.bambu.com`, `DevName.bambu.com`, and `DevVersion.bambu.com`.
/// Credentials are verified against the printer's Implicit FTPS (`990`) server.
pub async fn add_printer_by_access_code(
    ip: IpAddr,
    serial: Option<String>,
    access_code: impl Into<String>,
    model_hint: Option<BambuModel>,
    discovery_timeout: Duration,
) -> Result<PairedPrinter> {
    add_printer_by_access_code_with_ftps_port(
        ip,
        BambuModel::default_ftps_port(),
        serial,
        access_code,
        model_hint,
        discovery_timeout,
    )
    .await
}

/// Same as [`add_printer_by_access_code`] with a configurable FTPS port (useful for testing/proxies).
pub async fn add_printer_by_access_code_with_ftps_port(
    ip: IpAddr,
    ftps_port: u16,
    serial: Option<String>,
    access_code: impl Into<String>,
    model_hint: Option<BambuModel>,
    discovery_timeout: Duration,
) -> Result<PairedPrinter> {
    let access_code = access_code.into();
    let mut sn = serial.filter(|s| !s.trim().is_empty());
    let mut model = model_hint;
    let mut name = None;
    let mut fw = None;
    let mut extra = BTreeMap::new();

    if (sn.is_none() || model.is_none()) && !discovery_timeout.is_zero() {
        if let Ok(found) = discover_printers(discovery_timeout).await {
            if let Some(p) = found.into_iter().find(|p| p.ip == ip) {
                if sn.is_none() {
                    sn = p.serial;
                }
                if model.is_none() {
                    model = p.model.as_deref().and_then(BambuModel::from_dev_model);
                }
                name = p.name;
                fw = p.protocol_version;
                extra = p.extra;
            }
        }
    }

    let serial = sn.ok_or_else(|| {
        PrinterError::Auth(
            "could not determine Bambu Lab serial number via SSDP; please pass it explicitly"
                .into(),
        )
    })?;

    // Verify LAN access code via Implicit FTPS login (USER bblp / PASS <access_code>).
    let ftps = BambuFtpsClient::new(ip, ftps_port, access_code.clone());
    ftps.verify_auth().await?;

    let resolved_model = model.unwrap_or(BambuModel::P1S);
    extra.insert("dev_model".into(), resolved_model.dev_model_code().into());

    Ok(PairedPrinter {
        id: format!("bambulab:{serial}"),
        brand: Brand::BambuLab,
        model: Some(format!("{resolved_model:?}")),
        name: name.unwrap_or_else(|| format!("{resolved_model:?}")),
        serial,
        ip: Some(ip),
        port: Some(BambuModel::default_mqtt_port()),
        access_code: Some(access_code),
        connection_mode: ConnectionMode::Lan,
        firmware_version: fw,
        verified: true,
        extra,
    })
}
