use std::time::Duration;

#[tokio::main]
async fn main() {
    println!("Scanning LAN for FlashForge (UDP 19000) and Bambu Lab (SSDP 2021/1990) printers...");
    let printers = printer_kit::discover_all(Duration::from_secs(6)).await;
    if printers.is_empty() {
        println!("No printers discovered.");
        return;
    }
    for p in printers {
        println!(
            "[{:?}] {} ({}) @ {}:{}  model={:?}  fw={:?}",
            p.brand,
            p.name.as_deref().unwrap_or("<unnamed>"),
            p.serial.as_deref().unwrap_or("<no-serial>"),
            p.ip,
            p.port,
            p.model,
            p.protocol_version,
        );
    }
}
