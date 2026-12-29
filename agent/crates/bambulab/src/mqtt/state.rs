use std::time::{Duration, Instant};

use serde_json::{json, Value};

use crate::mqtt::types::BambuPrinterState;

/// Recommended minimum interval between `pushall` commands on P1/A1 printers.
pub const DEFAULT_PUSHALL_COOLDOWN: Duration = Duration::from_secs(300);

/// Shadow-state merger for Bambu Lab MQTT reports.
///
/// P1/A1 printers emit incremental **delta** JSON payloads containing only changed fields.
/// Recursively merging each incoming payload into `shadow` prevents missing fields from
/// overwriting previously known state with `None`.
#[derive(Debug)]
pub struct BambuStateMerger {
    shadow: Value,
    last_pushall: Option<Instant>,
    pushall_cooldown: Duration,
}

impl Default for BambuStateMerger {
    fn default() -> Self {
        Self::new(DEFAULT_PUSHALL_COOLDOWN)
    }
}

impl BambuStateMerger {
    pub fn new(pushall_cooldown: Duration) -> Self {
        Self {
            shadow: json!({ "print": {} }),
            last_pushall: None,
            pushall_cooldown,
        }
    }

    /// Recursively merge an incoming MQTT `report` JSON payload into the shadow state
    /// and return the updated typed snapshot.
    pub fn apply_delta(&mut self, incoming: &Value) -> BambuPrinterState {
        merge_json(&mut self.shadow, incoming);
        serde_json::from_value(self.shadow.clone()).unwrap_or_default()
    }

    pub fn snapshot(&self) -> BambuPrinterState {
        serde_json::from_value(self.shadow.clone()).unwrap_or_default()
    }

    pub fn raw_shadow(&self) -> &Value {
        &self.shadow
    }

    /// Returns `true` if enough time has elapsed since the previous `pushall`.
    pub fn can_send_pushall(&self) -> bool {
        match self.last_pushall {
            None => true,
            Some(prev) => prev.elapsed() >= self.pushall_cooldown,
        }
    }

    pub fn mark_pushall_sent(&mut self) {
        self.last_pushall = Some(Instant::now());
    }
}

fn merge_json(target: &mut Value, patch: &Value) {
    match (target, patch) {
        (Value::Object(tmap), Value::Object(pmap)) => {
            for (k, v) in pmap {
                match tmap.get_mut(k) {
                    Some(existing) if existing.is_object() && v.is_object() => {
                        merge_json(existing, v);
                    }
                    _ => {
                        tmap.insert(k.clone(), v.clone());
                    }
                }
            }
        }
        (target, patch) => {
            *target = patch.clone();
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn merges_p1s_delta_updates_without_dropping_fields() {
        let mut merger = BambuStateMerger::default();
        let initial = json!({
            "print": {
                "gcode_state": "RUNNING",
                "nozzle_temper": 220.0,
                "nozzle_target_temper": 220.0,
                "bed_temper": 60.0,
                "bed_target_temper": 60.0,
                "mc_percent": 10.0,
                "cooling_fan_speed": "12"
            }
        });
        let s1 = merger.apply_delta(&initial);
        assert_eq!(s1.print.gcode_state.as_deref(), Some("RUNNING"));
        assert_eq!(s1.print.mc_percent, Some(10.0));

        // Partial delta only updates nozzle temp and progress.
        let delta = json!({
            "print": {
                "nozzle_temper": 219.8,
                "mc_percent": 15.0
            }
        });
        let s2 = merger.apply_delta(&delta);
        assert_eq!(s2.print.gcode_state.as_deref(), Some("RUNNING"));
        assert_eq!(s2.print.bed_temper, Some(60.0));
        assert_eq!(s2.print.nozzle_temper, Some(219.8));
        assert_eq!(s2.print.mc_percent, Some(15.0));
        let u = s2.to_unified();
        assert_eq!(u.fans.part_cooling_percent, Some(80));
    }
}
