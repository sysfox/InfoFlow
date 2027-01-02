use std::time::{Duration, Instant};

use serde_json::{json, Value};

use crate::mqtt::types::{
    is_pause_stage, parse_value_f32, parse_value_i32, parse_value_u32, BambuPrinterState,
};

/// Recommended minimum interval between `pushall` commands on P1/A1 printers.
pub const DEFAULT_PUSHALL_COOLDOWN: Duration = Duration::from_secs(300);

/// Shorter cooldown used after an MQTT reconnect so missed state transitions recover promptly.
pub const RECONNECT_PUSHALL_COOLDOWN: Duration = Duration::from_secs(15);

/// Per-job progress fields that can remain stale in the merged shadow when a new job enters
/// `PREPARE` via an incremental delta packet.
const STALE_JOB_FIELDS_ON_PREPARE: &[&str] = &[
    "layer_num",
    "mc_percent",
    "mc_remaining_time",
    "stg_cur",
    "mc_print_stage",
    "mc_print_sub_stage",
    "gcode_file_prepare_percent",
];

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
    ///
    /// Applies the delta to a candidate copy and deserializes **before** committing so a
    /// single malformed field cannot permanently poison `shadow`.
    pub fn apply_delta(&mut self, incoming: &Value) -> BambuPrinterState {
        let mut candidate = self.shadow.clone();
        reconcile_prepare_transition(&mut candidate, incoming);
        merge_json(&mut candidate, incoming);
        match serde_json::from_value::<BambuPrinterState>(candidate.clone()) {
            Ok(state) => {
                self.shadow = candidate;
                state
            }
            Err(e) => {
                tracing::warn!("ignoring malformed Bambu MQTT delta: {e}");
                self.snapshot()
            }
        }
    }

    pub fn snapshot(&self) -> BambuPrinterState {
        serde_json::from_value(self.shadow.clone()).unwrap_or_default()
    }

    pub fn raw_shadow(&self) -> &Value {
        &self.shadow
    }

    /// Returns `true` if enough time has elapsed since the previous `pushall`.
    pub fn can_send_pushall(&self) -> bool {
        self.can_send_pushall_after(self.pushall_cooldown)
    }

    /// Returns `true` if at least `cooldown` has elapsed since the previous `pushall`.
    pub fn can_send_pushall_after(&self, cooldown: Duration) -> bool {
        match self.last_pushall {
            None => true,
            Some(prev) => prev.elapsed() >= cooldown,
        }
    }

    pub fn mark_pushall_sent(&mut self) {
        self.last_pushall = Some(Instant::now());
    }
}

fn reconcile_prepare_transition(shadow: &mut Value, incoming: &Value) {
    let Some(inc_print) = incoming.get("print").and_then(Value::as_object) else {
        return;
    };
    let Some(shadow_print) = shadow.get_mut("print").and_then(Value::as_object_mut) else {
        return;
    };

    let prev_state = shadow_print
        .get("gcode_state")
        .and_then(Value::as_str)
        .map(|s| s.trim().to_ascii_uppercase())
        .unwrap_or_default();
    let inc_state = inc_print
        .get("gcode_state")
        .and_then(Value::as_str)
        .map(|s| s.trim().to_ascii_uppercase());

    // When entering PREPARE from another state, clear previous job progress fields
    // unless the incoming payload explicitly supplies them.
    if inc_state.as_deref() == Some("PREPARE") && prev_state != "PREPARE" {
        for field in STALE_JOB_FIELDS_ON_PREPARE {
            if !inc_print.contains_key(*field) {
                shadow_print.remove(*field);
            }
        }
        return;
    }

    // If already in PREPARE and a delta advances layer_num (>= 1) or mc_percent (0..100)
    // without reporting stg_cur, drop a stale non-pause preparation stage.
    let effective_state = inc_state.as_deref().unwrap_or(prev_state.as_str());
    if effective_state == "PREPARE" && !inc_print.contains_key("stg_cur") {
        let prev_layer = shadow_print.get("layer_num").and_then(parse_value_u32).unwrap_or(0);
        let inc_layer = inc_print.get("layer_num").and_then(parse_value_u32);
        let prev_pct = shadow_print.get("mc_percent").and_then(parse_value_f32).unwrap_or(0.0);
        let inc_pct = inc_print.get("mc_percent").and_then(parse_value_f32);

        let entered_first_layer = prev_layer == 0 && inc_layer.is_some_and(|l| l >= 1);
        let started_progress = prev_pct <= 0.0 && inc_pct.is_some_and(|p| p > 0.0 && p < 100.0);
        if entered_first_layer || started_progress {
            if let Some(prev_stage) = shadow_print.get("stg_cur").and_then(parse_value_i32) {
                if prev_stage > 0 && prev_stage != 255 && !is_pause_stage(prev_stage) {
                    shadow_print.remove("stg_cur");
                }
            }
        }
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

    #[test]
    fn clears_stale_progress_fields_on_transition_into_prepare() {
        use printer_core::PrinterState;

        let mut merger = BambuStateMerger::default();
        let prev = json!({
            "print": {
                "gcode_state": "FAILED",
                "layer_num": 35,
                "mc_percent": 42,
                "mc_remaining_time": 18,
                "stg_cur": 0,
                "mc_print_stage": "2",
                "gcode_file_prepare_percent": 100
            }
        });
        merger.apply_delta(&prev);

        // New job enters PREPARE without repeating layer_num / mc_percent / stg_cur.
        let s = merger.apply_delta(&json!({
            "print": {
                "gcode_state": "PREPARE",
                "gcode_file_prepare_percent": 20
            }
        }));
        assert_eq!(s.print.layer_num, None);
        assert_eq!(s.print.mc_percent, None);
        assert_eq!(s.print.mc_remaining_time, None);
        assert_eq!(s.print.stg_cur, None);
        assert_eq!(s.print.mc_print_stage, None);
        assert_eq!(s.print.gcode_file_prepare_percent, Some(20));
        assert_eq!(s.to_unified().state, PrinterState::Preparing);
    }

    #[test]
    fn preserves_incoming_fields_on_transition_into_prepare() {
        use printer_core::PrinterState;

        let mut merger = BambuStateMerger::default();
        merger.apply_delta(&json!({
            "print": { "gcode_state": "IDLE", "stg_cur": 255, "layer_num": 0, "mc_percent": 0 }
        }));

        let s = merger.apply_delta(&json!({
            "print": {
                "gcode_state": "PREPARE",
                "stg_cur": 0,
                "layer_num": 1,
                "mc_percent": 1
            }
        }));
        assert_eq!(s.print.stg_cur, Some(0));
        assert_eq!(s.print.layer_num, Some(1));
        assert_eq!(s.print.mc_percent, Some(1.0));
        assert_eq!(s.to_unified().state, PrinterState::Printing);
    }

    #[test]
    fn clears_stale_prep_stg_cur_when_delta_advances_to_first_layer() {
        use printer_core::PrinterState;

        let mut merger = BambuStateMerger::default();
        let s1 = merger.apply_delta(&json!({
            "print": {
                "gcode_state": "PREPARE",
                "stg_cur": 1,
                "layer_num": 0,
                "mc_percent": 0,
                "gcode_file_prepare_percent": 100
            }
        }));
        assert_eq!(s1.to_unified().state, PrinterState::Preparing);

        // Delta advances to layer 1 while omitting stg_cur and gcode_state.
        let s2 = merger.apply_delta(&json!({
            "print": {
                "layer_num": 1,
                "mc_percent": 1
            }
        }));
        assert_eq!(s2.print.stg_cur, None);
        assert_eq!(s2.to_unified().state, PrinterState::Printing);
    }

    #[test]
    fn keeps_explicit_prep_stg_cur_when_sent_in_same_delta() {
        use printer_core::PrinterState;

        let mut merger = BambuStateMerger::default();
        merger.apply_delta(&json!({
            "print": { "gcode_state": "PREPARE", "stg_cur": 2, "layer_num": 0, "mc_percent": 0 }
        }));

        // Firmware explicitly reports ABL stage in the same delta -> stay Preparing.
        let s2 = merger.apply_delta(&json!({
            "print": { "stg_cur": 1, "layer_num": 1 }
        }));
        assert_eq!(s2.print.stg_cur, Some(1));
        assert_eq!(s2.to_unified().state, PrinterState::Preparing);

        // Pause stage must never be cleared automatically by layer progression.
        let mut paused = BambuStateMerger::default();
        paused.apply_delta(&json!({
            "print": { "gcode_state": "PREPARE", "stg_cur": 6, "layer_num": 0, "mc_percent": 0 }
        }));
        let sp = paused.apply_delta(&json!({
            "print": { "layer_num": 1, "mc_percent": 1 }
        }));
        assert_eq!(sp.print.stg_cur, Some(6));
        assert_eq!(sp.to_unified().state, PrinterState::Preparing);
    }

    #[test]
    fn malformed_delta_does_not_poison_shadow_state() {
        let mut merger = BambuStateMerger::default();
        let good = merger.apply_delta(&json!({
            "print": {
                "gcode_state": "RUNNING",
                "nozzle_temper": 215.0,
                "bed_temper": 60.0,
                "mc_percent": 33
            }
        }));
        assert_eq!(good.print.gcode_state.as_deref(), Some("RUNNING"));
        assert_eq!(good.print.nozzle_temper, Some(215.0));

        // Inject an unrecoverable type mismatch inside `lights_report` element (missing `node` & `mode`).
        let after_bad = merger.apply_delta(&json!({
            "print": {
                "lights_report": [{"unexpected": 123}],
                "mc_percent": 40
            }
        }));
        assert_eq!(after_bad.print.gcode_state.as_deref(), Some("RUNNING"));
        assert_eq!(after_bad.print.nozzle_temper, Some(215.0));
        assert_eq!(after_bad.print.mc_percent, Some(33.0));

        // Subsequent valid deltas must continue merging cleanly against the intact shadow.
        let recovered = merger.apply_delta(&json!({
            "print": {
                "mc_percent": 50
            }
        }));
        assert_eq!(recovered.print.gcode_state.as_deref(), Some("RUNNING"));
        assert_eq!(recovered.print.mc_percent, Some(50.0));
    }

    #[test]
    fn can_send_pushall_after_respects_custom_cooldown() {
        let mut merger = BambuStateMerger::new(Duration::from_secs(300));
        assert!(merger.can_send_pushall());
        merger.mark_pushall_sent();
        assert!(!merger.can_send_pushall());
        assert!(!merger.can_send_pushall_after(RECONNECT_PUSHALL_COOLDOWN));
        assert!(merger.can_send_pushall_after(Duration::ZERO));
    }
}
