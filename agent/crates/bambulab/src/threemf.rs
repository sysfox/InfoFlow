use std::io::{Cursor, Read};

use md5::{Digest, Md5};
use printer_core::{PrinterError, Result};
use zip::ZipArchive;

/// Metadata extracted from a sliced Bambu Lab `.gcode.3mf` archive.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ThreeMfMetadata {
    /// Sorted plate G-code paths (e.g. `Metadata/plate_1.gcode`).
    pub plates: Vec<String>,
    /// Embedded PNG thumbnail for plate 1 if present (`Metadata/plate_1.png`).
    pub thumbnail_png: Option<Vec<u8>>,
    /// Object `(id, name)` entries extracted from `Metadata/plate_1.json` if present.
    pub object_ids: Vec<(u32, String)>,
    /// Lowercase hex MD5 digest of the archive bytes (used in MQTT `project_file.md5`).
    pub md5_hex: String,
}

/// Compute lowercase hex MD5 digest of arbitrary bytes.
pub fn md5_hex(bytes: &[u8]) -> String {
    let digest = Md5::digest(bytes);
    let mut out = String::with_capacity(32);
    for b in digest {
        out.push_str(&format!("{b:02x}"));
    }
    out
}

/// Inspect a `.gcode.3mf` zip archive in memory to extract plate paths, thumbnail PNG,
/// object IDs (for `skip_objects`), and MD5 checksum.
pub fn inspect_3mf(bytes: &[u8]) -> Result<ThreeMfMetadata> {
    let mut archive = ZipArchive::new(Cursor::new(bytes))
        .map_err(|e| PrinterError::Protocol(format!("invalid .3mf archive: {e}")))?;

    let mut plates = Vec::new();
    let mut thumbnail_png = None;
    let mut object_ids = Vec::new();

    for i in 0..archive.len() {
        let mut entry = archive
            .by_index(i)
            .map_err(|e| PrinterError::Protocol(format!("3mf entry read error: {e}")))?;
        let name = entry.name().to_string();
        if name.starts_with("Metadata/plate_") && name.ends_with(".gcode") {
            plates.push(name);
        } else if name == "Metadata/plate_1.png" && thumbnail_png.is_none() {
            let mut buf = Vec::new();
            entry.read_to_end(&mut buf)?;
            thumbnail_png = Some(buf);
        } else if name == "Metadata/plate_1.json" {
            let mut text = String::new();
            entry.read_to_string(&mut text)?;
            if let Ok(val) = serde_json::from_str::<serde_json::Value>(&text) {
                if let Some(objs) = val.get("bbox_objects").and_then(|v| v.as_array()) {
                    for o in objs {
                        if let (Some(id), Some(n)) = (
                            o.get("id").and_then(|v| v.as_u64()),
                            o.get("name").and_then(|v| v.as_str()),
                        ) {
                            object_ids.push((id as u32, n.to_string()));
                        }
                    }
                }
            }
        }
    }
    plates.sort();

    Ok(ThreeMfMetadata {
        plates,
        thumbnail_png,
        object_ids,
        md5_hex: md5_hex(bytes),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;
    use zip::write::SimpleFileOptions;
    use zip::ZipWriter;

    #[test]
    fn inspects_in_memory_3mf_archive() {
        let mut cursor = Cursor::new(Vec::new());
        {
            let mut zw = ZipWriter::new(&mut cursor);
            let opts = SimpleFileOptions::default();
            zw.start_file("Metadata/plate_1.gcode", opts).unwrap();
            zw.write_all(b"; gcode").unwrap();
            zw.start_file("Metadata/plate_1.png", opts).unwrap();
            zw.write_all(b"\x89PNGdemo").unwrap();
            zw.start_file("Metadata/plate_1.json", opts).unwrap();
            zw.write_all(br#"{"bbox_objects":[{"id":7,"name":"Benchy"}]}"#)
                .unwrap();
            zw.finish().unwrap();
        }
        let data = cursor.into_inner();
        let meta = inspect_3mf(&data).unwrap();
        assert_eq!(meta.plates, vec!["Metadata/plate_1.gcode"]);
        assert_eq!(meta.thumbnail_png.as_deref(), Some(b"\x89PNGdemo".as_slice()));
        assert_eq!(meta.object_ids, vec![(7, "Benchy".to_string())]);
        assert_eq!(meta.md5_hex.len(), 32);
    }
}
