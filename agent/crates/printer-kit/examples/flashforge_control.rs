use std::net::IpAddr;

use printer_kit::flashforge::FlashForgeModel;
use printer_kit::{PrintOptions, PrinterClient, UnifiedPrinter};

#[tokio::main]
async fn main() -> printer_kit::Result<()> {
    let ip: IpAddr = std::env::var("FF_IP")
        .unwrap_or_else(|_| "192.168.1.20".into())
        .parse()
        .expect("valid FF_IP");
    let sn = std::env::var("FF_SN").ok();
    let check_code = std::env::var("FF_CHECK_CODE").ok();

    let printer = UnifiedPrinter::flashforge(FlashForgeModel::Adventurer5MPro, ip, sn, check_code)?;
    printer.connect().await?;

    let status = printer.status().await?;
    println!("Status: {status:#?}");

    printer.set_light(true).await?;
    let files = printer.list_files().await?;
    println!("Stored files ({}):", files.len());
    for f in files {
        println!("  - {} ({})", f.name, f.path);
    }

    // Example: upload and start printing if GCODE_PATH is set.
    if let Ok(path) = std::env::var("GCODE_PATH") {
        let data = std::fs::read(&path)?;
        let fname = std::path::Path::new(&path)
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or("job.gcode");
        let opts = PrintOptions {
            bed_leveling: true,
            start_immediately: true,
            ..Default::default()
        };
        printer.upload_file(fname, &data, &opts).await?;
        println!("Uploaded and started {fname}");
    }

    printer.disconnect().await?;
    Ok(())
}
