use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::net::IpAddr;
use std::path::{Path, PathBuf};

use crate::error::Result;
use crate::model::Brand;

/// Connection mode for a paired/saved printer.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ConnectionMode {
    Lan,
    Cloud,
}

/// A printer added/bound via authorization code (`checkCode`, `Access Code`, or Cloud `PIN Code`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PairedPrinter {
    pub id: String,
    pub brand: Brand,
    pub model: Option<String>,
    pub name: String,
    pub serial: String,
    pub ip: Option<IpAddr>,
    pub port: Option<u16>,
    /// Stored authorization/access code (`checkCode` for FlashForge, `Access Code` for Bambu LAN).
    pub access_code: Option<String>,
    pub connection_mode: ConnectionMode,
    pub firmware_version: Option<String>,
    pub verified: bool,
    #[serde(default)]
    pub extra: BTreeMap<String, String>,
}

/// JSON-backed local store of paired printers, mirroring the desktop/mobile App's saved device list.
#[derive(Debug, Clone, Default)]
pub struct PrinterStore {
    path: Option<PathBuf>,
    printers: Vec<PairedPrinter>,
}

impl PrinterStore {
    /// Create an empty in-memory store.
    pub fn in_memory() -> Self {
        Self::default()
    }

    /// Load a printer store from a JSON file (returns an empty store if the file does not exist).
    pub fn load(path: impl AsRef<Path>) -> Result<Self> {
        let path = path.as_ref().to_path_buf();
        if !path.exists() {
            return Ok(Self {
                path: Some(path),
                printers: Vec::new(),
            });
        }
        let raw = std::fs::read_to_string(&path)?;
        let printers: Vec<PairedPrinter> = serde_json::from_str(&raw)?;
        Ok(Self {
            path: Some(path),
            printers,
        })
    }

    /// Persist the store to `path` (or to the path originally passed to [`Self::load`]).
    pub fn save(&self, path: impl AsRef<Path>) -> Result<()> {
        let path = path.as_ref();
        if let Some(parent) = path.parent() {
            if !parent.as_os_str().is_empty() {
                std::fs::create_dir_all(parent)?;
            }
        }
        let json = serde_json::to_string_pretty(&self.printers)?;
        std::fs::write(path, json)?;
        Ok(())
    }

    /// Save back to the path passed to [`Self::load`] if present.
    pub fn flush(&self) -> Result<()> {
        if let Some(path) = &self.path {
            self.save(path)?;
        }
        Ok(())
    }

    /// Insert or update a printer matched by `serial`.
    pub fn upsert(&mut self, printer: PairedPrinter) {
        if let Some(existing) = self.printers.iter_mut().find(|p| p.serial == printer.serial) {
            *existing = printer;
        } else {
            self.printers.push(printer);
        }
    }

    /// Remove a printer by its serial number. Returns `true` if removed.
    pub fn remove_by_serial(&mut self, serial: &str) -> bool {
        let before = self.printers.len();
        self.printers.retain(|p| p.serial != serial);
        self.printers.len() != before
    }

    /// Rename a saved printer by serial number. Returns `true` if found and renamed.
    pub fn rename(&mut self, serial: &str, new_name: impl Into<String>) -> bool {
        if let Some(p) = self.printers.iter_mut().find(|p| p.serial == serial) {
            p.name = new_name.into();
            true
        } else {
            false
        }
    }

    /// Look up a saved printer by serial number.
    pub fn get(&self, serial: &str) -> Option<&PairedPrinter> {
        self.printers.iter().find(|p| p.serial == serial)
    }

    /// List all saved printers.
    pub fn list(&self) -> &[PairedPrinter] {
        &self.printers
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    #[test]
    fn printer_store_crud_and_persistence() {
        let dir = std::env::temp_dir().join(format!(
            "printer_kit_store_test_{}",
            std::process::id()
        ));
        let path = dir.join("printers.json");
        let _ = std::fs::remove_dir_all(&dir);

        let mut store = PrinterStore::load(&path).unwrap();
        assert!(store.list().is_empty());

        store.upsert(PairedPrinter {
            id: "ff-1".into(),
            brand: Brand::FlashForge,
            model: Some("Adventurer5MPro".into()),
            name: "Lab 5M Pro".into(),
            serial: "SN5M0001".into(),
            ip: Some(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 20))),
            port: Some(8898),
            access_code: Some("12345678".into()),
            connection_mode: ConnectionMode::Lan,
            firmware_version: Some("3.1.0".into()),
            verified: true,
            extra: BTreeMap::new(),
        });
        assert!(store.rename("SN5M0001", "Office 5M Pro"));
        store.flush().unwrap();

        let reloaded = PrinterStore::load(&path).unwrap();
        assert_eq!(reloaded.list().len(), 1);
        assert_eq!(reloaded.get("SN5M0001").unwrap().name, "Office 5M Pro");

        let mut reloaded = reloaded;
        assert!(reloaded.remove_by_serial("SN5M0001"));
        assert!(reloaded.list().is_empty());
        let _ = std::fs::remove_dir_all(&dir);
    }
}
