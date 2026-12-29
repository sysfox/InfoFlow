use std::net::IpAddr;
use std::time::Duration;

use printer_kit::bambulab::{inspect_3mf, BambuCloudClient, BambuRegion, HmsCatalog};
use printer_kit::flashforge::{FlashForgeCloudClient, FDM_CLOUD_BASE};
use printer_kit::{PrinterClient, PrinterManager};

#[tokio::main]
async fn main() -> printer_kit::Result<()> {
    let mut manager = PrinterManager::open("printers.json")?;

    // 1. Add FlashForge printer by LAN checkCode (auto-reads serialNumber over TCP 8899 if omitted).
    if let (Ok(ip), Ok(check_code)) = (std::env::var("FF_IP"), std::env::var("FF_CHECK_CODE")) {
        let ip: IpAddr = ip.parse().expect("valid FF_IP");
        let sn = std::env::var("FF_SN").ok();
        let paired = manager
            .pair_flashforge_lan(ip, sn, check_code, None)
            .await?;
        println!("Paired FlashForge (LAN): {} ({})", paired.name, paired.serial);
    }

    // 2. Add Bambu Lab printer by LAN Access Code (auto-discovers SN/model via SSDP if omitted).
    if let (Ok(ip), Ok(code)) = (std::env::var("BAMBU_IP"), std::env::var("BAMBU_ACCESS_CODE")) {
        let ip: IpAddr = ip.parse().expect("valid BAMBU_IP");
        let sn = std::env::var("BAMBU_SERIAL").ok();
        let paired = manager
            .pair_bambu_lan(ip, sn, code, None, Duration::from_secs(3))
            .await?;
        println!("Paired Bambu Lab (LAN): {} ({})", paired.name, paired.serial);
    }

    // 3. Optional Cloud PIN bind for Bambu Lab.
    if let (Ok(tok), Ok(sn), Ok(pin)) = (
        std::env::var("BAMBU_CLOUD_TOKEN"),
        std::env::var("BAMBU_SERIAL"),
        std::env::var("BAMBU_PIN"),
    ) {
        let cloud = BambuCloudClient::new(BambuRegion::China).with_token(tok);
        let paired = manager
            .pair_bambu_cloud_pin(&cloud, sn, "My Bambu Printer", pin)
            .await?;
        println!("Bound Bambu Lab (Cloud PIN): {}", paired.serial);
    }

    // 4. Optional Cloud bind for FlashForge.
    if let (Ok(tok), Ok(sn), Ok(cc)) = (
        std::env::var("FF_CLOUD_TOKEN"),
        std::env::var("FF_SN"),
        std::env::var("FF_CHECK_CODE"),
    ) {
        let cloud = FlashForgeCloudClient::new(FDM_CLOUD_BASE).with_token(tok);
        let paired = manager
            .pair_flashforge_cloud(&cloud, sn, cc, "My FlashForge")
            .await?;
        println!("Bound FlashForge (Cloud): {}", paired.serial);
    }

    println!("Saved printers ({}):", manager.list().len());
    for p in manager.list() {
        println!("  - [{:?} / {:?}] {} ({})", p.brand, p.connection_mode, p.name, p.serial);
    }

    // Example: inspect a .3mf archive and print MD5/plates/objects.
    if let Ok(path) = std::env::var("THREEMF_PATH") {
        let bytes = std::fs::read(path)?;
        let meta = inspect_3mf(&bytes)?;
        println!(
            "3MF plates={:?} objects={} md5={} thumb={}",
            meta.plates,
            meta.object_ids.len(),
            meta.md5_hex,
            meta.thumbnail_png.is_some()
        );
    }

    // Example: decode a Bambu HMS code using local Bambu Studio HMS JSON if available.
    if let Ok(hms_path) = std::env::var("HMS_JSON_PATH") {
        let mut cat = HmsCatalog::new();
        let n = cat.load_file(hms_path, "zh-cn")?;
        println!("Loaded {n} HMS entries; sample={:?}", cat.decode(0x0C00_0200, 0x0001_0001));
    }

    // Example: connect to the first saved LAN printer and print status.
    if let Some(first) = manager.list().iter().find(|p| p.ip.is_some()) {
        let client = manager.connect_by_serial(&first.serial)?;
        client.connect().await?;
        println!("Status: {:#?}", client.status().await?);
        client.disconnect().await?;
    }

    Ok(())
}
