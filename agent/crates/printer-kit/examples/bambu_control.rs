use std::net::IpAddr;
use std::time::Duration;

use printer_kit::bambulab::{BambuClient, BambuModel};
use printer_kit::{CameraClient, PrintOptions, PrinterClient};

#[tokio::main]
async fn main() -> printer_kit::Result<()> {
    let ip: IpAddr = std::env::var("BAMBU_IP")
        .unwrap_or_else(|_| "192.168.1.50".into())
        .parse()
        .expect("valid BAMBU_IP");
    let serial = std::env::var("BAMBU_SERIAL").unwrap_or_else(|_| "01S00A123456789".into());
    let access_code = std::env::var("BAMBU_ACCESS_CODE").unwrap_or_else(|_| "12345678".into());

    let printer = BambuClient::lan(BambuModel::P1S, ip, serial, access_code);
    printer.connect().await?;

    // Wait briefly for initial MQTT report frames.
    tokio::time::sleep(Duration::from_secs(2)).await;
    let status = printer.status().await?;
    println!("Status: {status:#?}");
    if let Some(ams) = printer.material_status().await? {
        println!("AMS Slots: {ams:#?}");
    }

    // Grab a single JPEG snapshot on P1/A1 models (port 6000) or print RTSPS URL on X1/H2/P2.
    if let Some(mut cam) = printer.port6000_camera() {
        let frame = cam.snapshot().await?;
        println!("Captured JPEG snapshot: {} bytes", frame.jpeg_bytes.len());
    } else if let Some(url) = printer.rtsps_camera_url() {
        println!("RTSPS stream URL: {url}");
    }

    // Optional FTPS upload + MQTT project_file launch.
    if let Ok(path) = std::env::var("GCODE_3MF_PATH") {
        let data = std::fs::read(&path)?;
        let fname = std::path::Path::new(&path)
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or("job.gcode.3mf");
        let opts = PrintOptions {
            bed_leveling: true,
            use_material_system: true,
            material_mapping: vec![0],
            start_immediately: true,
            ..Default::default()
        };
        printer.upload_file(fname, &data, &opts).await?;
        println!("Uploaded via FTPS and launched {fname}");
    }

    printer.disconnect().await?;
    Ok(())
}
