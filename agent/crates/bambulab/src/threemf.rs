use std::collections::BTreeMap;
use std::io::{Cursor, Read};

use md5::{Digest, Md5};
use printer_core::{PrinterError, Result};
use zip::ZipArchive;

/// Maximum decompressed bytes read from any single metadata entry (thumbnail/JSON/MD5).
const MAX_ENTRY_BYTES: u64 = 16 * 1024 * 1024;

/// Read at most `limit` decompressed bytes from `entry`; error when the entry is larger.
fn read_entry_limited<R: Read>(entry: R, limit: u64, what: &str) -> Result<Vec<u8>> {
    let mut buf = Vec::new();
    entry.take(limit.saturating_add(1)).read_to_end(&mut buf)?;
    if buf.len() as u64 > limit {
        return Err(PrinterError::Protocol(format!(
            "3mf entry '{what}' exceeds {limit} byte decompression limit"
        )));
    }
    Ok(buf)
}

fn read_entry_text_limited<R: Read>(entry: R, limit: u64, what: &str) -> Result<String> {
    let buf = read_entry_limited(entry, limit, what)?;
    String::from_utf8(buf)
        .map_err(|e| PrinterError::Protocol(format!("3mf entry '{what}' is not UTF-8: {e}")))
}

/// Metadata extracted from a sliced Bambu Lab `.gcode.3mf` archive.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ThreeMfMetadata {
    /// Sorted plate G-code paths (e.g. `Metadata/plate_1.gcode`).
    pub plates: Vec<String>,
    /// Embedded PNG thumbnail for plate 1 if present (`Metadata/plate_1.png`).
    pub thumbnail_png: Option<Vec<u8>>,
    /// Object `(id, name)` entries extracted from `Metadata/plate_1.json` if present.
    pub object_ids: Vec<(u32, String)>,
    /// Object `(id, name)` entries keyed by 1-based plate index (`Metadata/plate_<N>.json`).
    pub plate_objects: BTreeMap<u32, Vec<(u32, String)>>,
    /// Uppercase hex MD5 digests extracted from `Metadata/plate_<N>.gcode.md5`, keyed by 1-based plate index.
    pub plate_md5s: BTreeMap<u32, String>,
    /// Lowercase hex MD5 digest of the archive bytes (fallback only; prefer `plate_md5(idx)`).
    pub md5_hex: String,
}

impl ThreeMfMetadata {
    /// Return the uppercase hex MD5 for `Metadata/plate_<plate_idx>.gcode.md5` if present.
    pub fn plate_md5(&self, plate_idx: u32) -> Option<&str> {
        self.plate_md5s.get(&plate_idx).map(String::as_str)
    }

    /// Return the effective MD5 for `project_file.md5`: prefers the plate G-code MD5,
    /// falling back to the archive digest only when absent.
    pub fn effective_md5(&self, plate_idx: u32) -> &str {
        self.plate_md5(plate_idx).unwrap_or(&self.md5_hex)
    }

    /// Return sorted 1-based plate indices discovered in the archive.
    pub fn plate_indices(&self) -> Vec<u32> {
        let mut indices: Vec<u32> = self
            .plates
            .iter()
            .filter_map(|p| parse_plate_index(p, ".gcode"))
            .collect();
        indices.sort_unstable();
        indices.dedup();
        indices
    }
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

fn parse_plate_index(name: &str, suffix: &str) -> Option<u32> {
    let rest = name.strip_prefix("Metadata/plate_")?.strip_suffix(suffix)?;
    if rest.is_empty() || !rest.chars().all(|c| c.is_ascii_digit()) {
        return None;
    }
    rest.parse::<u32>().ok().filter(|&n| n >= 1)
}

/// Extract `Metadata/plate_<plate_idx>.png` thumbnail bytes from a `.gcode.3mf` archive.
pub fn extract_plate_thumbnail(bytes: &[u8], plate_idx: u32) -> Result<Option<Vec<u8>>> {
    let mut archive = ZipArchive::new(Cursor::new(bytes))
        .map_err(|e| PrinterError::Protocol(format!("invalid .3mf archive: {e}")))?;
    let target = format!("Metadata/plate_{}.png", plate_idx.max(1));
    let result = match archive.by_name(&target) {
        Ok(mut entry) => {
            read_entry_limited(&mut entry, MAX_ENTRY_BYTES, &target).map(Some)
        }
        Err(zip::result::ZipError::FileNotFound) => Ok(None),
        Err(e) => Err(PrinterError::Protocol(format!("3mf thumbnail read error: {e}"))),
    };
    result
}

/// Extract `Metadata/plate_<plate_idx>.gcode.md5` (trimmed uppercase hex) from a `.gcode.3mf` archive.
pub fn extract_plate_md5(bytes: &[u8], plate_idx: u32) -> Result<Option<String>> {
    let mut archive = ZipArchive::new(Cursor::new(bytes))
        .map_err(|e| PrinterError::Protocol(format!("invalid .3mf archive: {e}")))?;
    let target = format!("Metadata/plate_{}.gcode.md5", plate_idx.max(1));
    let result = match archive.by_name(&target) {
        Ok(mut entry) => {
            let text = read_entry_text_limited(&mut entry, MAX_ENTRY_BYTES, &target)?;
            let trimmed = text.trim().to_ascii_uppercase();
            if trimmed.is_empty() {
                Ok(None)
            } else {
                Ok(Some(trimmed))
            }
        }
        Err(zip::result::ZipError::FileNotFound) => Ok(None),
        Err(e) => Err(PrinterError::Protocol(format!("3mf plate md5 read error: {e}"))),
    };
    result
}

/// Inspect a `.gcode.3mf` zip archive in memory to extract plate paths, per-plate MD5s,
/// plate-1 thumbnail PNG, per-plate object IDs (for `skip_objects`), and archive MD5 fallback.
pub fn inspect_3mf(bytes: &[u8]) -> Result<ThreeMfMetadata> {
    let mut archive = ZipArchive::new(Cursor::new(bytes))
        .map_err(|e| PrinterError::Protocol(format!("invalid .3mf archive: {e}")))?;

    let mut plates = Vec::new();
    let mut thumbnail_png = None;
    let mut object_ids = Vec::new();
    let mut plate_objects: BTreeMap<u32, Vec<(u32, String)>> = BTreeMap::new();
    let mut plate_md5s: BTreeMap<u32, String> = BTreeMap::new();

    for i in 0..archive.len() {
        let mut entry = archive
            .by_index(i)
            .map_err(|e| PrinterError::Protocol(format!("3mf entry read error: {e}")))?;
        let name = entry.name().to_string();
        if parse_plate_index(&name, ".gcode").is_some() {
            plates.push(name);
        } else if let Some(idx) = parse_plate_index(&name, ".gcode.md5") {
            let text = read_entry_text_limited(&mut entry, MAX_ENTRY_BYTES, &name)?;
            let trimmed = text.trim().to_ascii_uppercase();
            if !trimmed.is_empty() {
                plate_md5s.insert(idx, trimmed);
            }
        } else if name == "Metadata/plate_1.png" && thumbnail_png.is_none() {
            thumbnail_png = Some(read_entry_limited(&mut entry, MAX_ENTRY_BYTES, &name)?);
        } else if let Some(idx) = parse_plate_index(&name, ".json") {
            let text = read_entry_text_limited(&mut entry, MAX_ENTRY_BYTES, &name)?;
            if let Ok(val) = serde_json::from_str::<serde_json::Value>(&text) {
                if let Some(objs) = val.get("bbox_objects").and_then(|v| v.as_array()) {
                    let mut parsed = Vec::new();
                    for o in objs {
                        if let (Some(id), Some(n)) = (
                            o.get("id").and_then(|v| v.as_u64()),
                            o.get("name").and_then(|v| v.as_str()),
                        ) {
                            parsed.push((id as u32, n.to_string()));
                        }
                    }
                    if idx == 1 {
                        object_ids = parsed.clone();
                    }
                    plate_objects.insert(idx, parsed);
                }
            }
        }
    }
    plates.sort();

    Ok(ThreeMfMetadata {
        plates,
        thumbnail_png,
        object_ids,
        plate_objects,
        plate_md5s,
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
    fn rejects_oversized_decompressed_entries() {
        let big = vec![b'0'; 64];
        assert!(read_entry_limited(&big[..], 64, "x").is_ok());
        assert!(read_entry_limited(&big[..], 63, "x").is_err());
        assert!(read_entry_text_limited(&big[..], 10, "x").is_err());
        assert!(read_entry_text_limited(&[0xFF, 0xFE][..], 10, "x").is_err());
    }

    #[test]
    fn inspects_in_memory_3mf_archive() {
        let mut cursor = Cursor::new(Vec::new());
        {
            let mut zw = ZipWriter::new(&mut cursor);
            let opts = SimpleFileOptions::default();
            zw.start_file("Metadata/plate_1.gcode", opts).unwrap();
            zw.write_all(b"; gcode 1").unwrap();
            zw.start_file("Metadata/plate_1.gcode.md5", opts).unwrap();
            zw.write_all(b"0123456789abcdef0123456789abcdef\n").unwrap();
            zw.start_file("Metadata/plate_2.gcode", opts).unwrap();
            zw.write_all(b"; gcode 2").unwrap();
            zw.start_file("Metadata/plate_2.gcode.md5", opts).unwrap();
            zw.write_all(b"fedcba9876543210fedcba9876543210").unwrap();
            zw.start_file("Metadata/plate_1.png", opts).unwrap();
            zw.write_all(b"\x89PNGdemo1").unwrap();
            zw.start_file("Metadata/plate_2.png", opts).unwrap();
            zw.write_all(b"\x89PNGdemo2").unwrap();
            zw.start_file("Metadata/plate_1.json", opts).unwrap();
            zw.write_all(br#"{"bbox_objects":[{"id":7,"name":"Benchy"}]}"#)
                .unwrap();
            zw.start_file("Metadata/plate_2.json", opts).unwrap();
            zw.write_all(br#"{"bbox_objects":[{"id":9,"name":"Cube"}]}"#)
                .unwrap();
            zw.finish().unwrap();
        }
        let data = cursor.into_inner();
        let meta = inspect_3mf(&data).unwrap();
        assert_eq!(
            meta.plates,
            vec!["Metadata/plate_1.gcode", "Metadata/plate_2.gcode"]
        );
        assert_eq!(meta.plate_indices(), vec![1, 2]);
        assert_eq!(
            meta.plate_md5(1),
            Some("0123456789ABCDEF0123456789ABCDEF")
        );
        assert_eq!(
            meta.plate_md5(2),
            Some("FEDCBA9876543210FEDCBA9876543210")
        );
        assert_eq!(
            meta.effective_md5(1),
            "0123456789ABCDEF0123456789ABCDEF"
        );
        assert_ne!(meta.effective_md5(1), meta.md5_hex);
        assert_eq!(
            meta.thumbnail_png.as_deref(),
            Some(b"\x89PNGdemo1".as_slice())
        );
        assert_eq!(
            extract_plate_thumbnail(&data, 2).unwrap().as_deref(),
            Some(b"\x89PNGdemo2".as_slice())
        );
        assert_eq!(extract_plate_thumbnail(&data, 3).unwrap(), None);
        assert_eq!(
            extract_plate_md5(&data, 2).unwrap().as_deref(),
            Some("FEDCBA9876543210FEDCBA9876543210")
        );
        assert_eq!(extract_plate_md5(&data, 3).unwrap(), None);
        assert_eq!(meta.object_ids, vec![(7, "Benchy".to_string())]);
        assert_eq!(
            meta.plate_objects.get(&2).unwrap(),
            &vec![(9, "Cube".to_string())]
        );
        assert_eq!(meta.md5_hex.len(), 32);
    }
}
