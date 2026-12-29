use std::collections::BTreeMap;
use std::net::{IpAddr, SocketAddr};

use printer_core::{Brand, ConnectionMode, PairedPrinter, PrinterError, Result};

use crate::http_api::HttpApiClient;
use crate::legacy_tcp::LegacyTcpClient;
use crate::models::FlashForgeModel;

/// Infer a [`FlashForgeModel`] from a machine type string reported by `~M115` or `/detail`.
pub fn infer_model(machine_type: Option<&str>, has_matl_station: bool, nozzle_cnt: Option<u32>) -> FlashForgeModel {
    let text = machine_type.unwrap_or("").to_ascii_lowercase();
    if text.contains("ad5x") {
        FlashForgeModel::Ad5x
    } else if text.contains("creator 5 pro") || text.contains("creator5 pro") {
        FlashForgeModel::Creator5Pro
    } else if text.contains("creator 5") || text.contains("creator5") {
        FlashForgeModel::Creator5
    } else if text.contains("guider 4 pro") || text.contains("guider4 pro") {
        FlashForgeModel::Guider4Pro
    } else if text.contains("guider 4") || text.contains("guider4") {
        FlashForgeModel::Guider4
    } else if text.contains("guider 3 ultra") {
        FlashForgeModel::Guider3Ultra
    } else if text.contains("guider 2") {
        FlashForgeModel::Guider2s
    } else if text.contains("5m pro") {
        FlashForgeModel::Adventurer5MPro
    } else if text.contains("5m") {
        FlashForgeModel::Adventurer5M
    } else if text.contains("a5") {
        FlashForgeModel::AdventurerA5
    } else if text.contains("adventurer 4") {
        FlashForgeModel::Adventurer4
    } else if text.contains("adventurer 3") {
        FlashForgeModel::Adventurer3
    } else if has_matl_station {
        FlashForgeModel::Ad5x
    } else if nozzle_cnt.unwrap_or(1) >= 2 {
        FlashForgeModel::Creator5Pro
    } else {
        FlashForgeModel::Adventurer5MPro
    }
}

/// Add and verify a FlashForge printer on the LAN using its `checkCode` (and optional `serialNumber`).
///
/// If `serial_number` is `None`, the client automatically queries legacy TCP `8899` (`~M115`)
/// to read the serial number, machine name, machine type, and firmware version before verifying
/// `(serial_number, check_code)` against HTTP `8898` (`/product` and `/detail`).
pub async fn add_printer_by_check_code(
    ip: IpAddr,
    serial_number: Option<String>,
    check_code: impl Into<String>,
    model_hint: Option<FlashForgeModel>,
) -> Result<PairedPrinter> {
    add_printer_by_check_code_with_ports(
        ip,
        FlashForgeModel::default_http_port(),
        FlashForgeModel::default_tcp_port(),
        serial_number,
        check_code,
        model_hint,
    )
    .await
}

/// Same as [`add_printer_by_check_code`] with configurable HTTP/TCP ports (useful for testing/proxies).
pub async fn add_printer_by_check_code_with_ports(
    ip: IpAddr,
    http_port: u16,
    tcp_port: u16,
    serial_number: Option<String>,
    check_code: impl Into<String>,
    model_hint: Option<FlashForgeModel>,
) -> Result<PairedPrinter> {
    let check_code = check_code.into();
    let mut machine_type = None;
    let mut machine_name = None;
    let mut firmware = None;
    let mut sn = serial_number.filter(|s| !s.trim().is_empty());

    // Query ~M115 when serial number or metadata is missing and TCP 8899 is reachable.
    if sn.is_none() || model_hint.is_none() {
        let tcp = LegacyTcpClient::new(SocketAddr::new(ip, tcp_port));
        if tcp.connect().await.is_ok() {
            if let Ok(info) = tcp.machine_info().await {
                if sn.is_none() {
                    sn = info.serial_number;
                }
                machine_type = info.machine_type;
                machine_name = info.machine_name;
                firmware = info.firmware;
            }
            let _ = tcp.disconnect().await;
        }
    }

    let serial = sn.ok_or_else(|| {
        PrinterError::Auth(
            "could not determine FlashForge serialNumber; please pass it explicitly (e.g. Creator 5 / Guider 4 have no TCP 8899)"
                .into(),
        )
    })?;

    let http = HttpApiClient::new(ip, http_port, &serial, &check_code)?;
    let _product = http.product().await?;
    let detail = http.detail().await?;

    let model = model_hint.unwrap_or_else(|| {
        infer_model(
            machine_type.as_deref(),
            detail.has_matl_station.unwrap_or(false),
            detail.nozzle_cnt,
        )
    });

    let name = detail
        .name
        .or(machine_name)
        .unwrap_or_else(|| format!("{model:?}"));
    let firmware_version = detail.firmware_version.or(firmware);

    let mut extra = BTreeMap::new();
    if let Some(mac) = detail.mac_addr {
        extra.insert("mac_addr".into(), mac);
    }
    if let Some(cam) = detail.camera_stream_url {
        extra.insert("camera_stream_url".into(), cam);
    }
    if let Some(mt) = machine_type {
        extra.insert("machine_type".into(), mt);
    }

    Ok(PairedPrinter {
        id: format!("flashforge:{serial}"),
        brand: Brand::FlashForge,
        model: Some(format!("{model:?}")),
        name,
        serial,
        ip: Some(ip),
        port: Some(http_port),
        access_code: Some(check_code),
        connection_mode: ConnectionMode::Lan,
        firmware_version,
        verified: true,
        extra,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn infers_flashforge_models() {
        assert_eq!(
            infer_model(Some("Flashforge Adventurer 5M Pro"), false, Some(1)),
            FlashForgeModel::Adventurer5MPro
        );
        assert_eq!(
            infer_model(Some("Flashforge AD5X"), true, Some(1)),
            FlashForgeModel::Ad5x
        );
        assert_eq!(
            infer_model(Some("Creator 5 Pro"), false, Some(2)),
            FlashForgeModel::Creator5Pro
        );
        assert_eq!(infer_model(None, true, Some(1)), FlashForgeModel::Ad5x);
    }
}
