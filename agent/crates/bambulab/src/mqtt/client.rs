use std::collections::HashMap;
use std::net::IpAddr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use printer_core::{ExtrusionCalibrationProfile, PrintOptions, PrinterError, PrinterOptions, Result};
use rumqttc::tokio_rustls::rustls::ClientConfig;
use rumqttc::{
    AsyncClient, ConnectReturnCode, Event, MqttOptions, Packet, QoS, TlsConfiguration, Transport,
};
use serde_json::Value;
use tokio::sync::{broadcast, oneshot, watch, Mutex};
use tokio::task::JoinHandle;
use tokio::time::Instant;

use crate::mqtt::commands::{
    self, AmsChangeFilamentParams, AmsDryingParams, AmsFilamentSettingParams, AmsUserSettingParams,
    ExtrusionCaliGetParams, ExtrusionCaliSelParams, ExtrusionCaliSetFilament,
    ExtrusionCaliSetLegacyParams,
};
use crate::mqtt::state::{BambuStateMerger, RECONNECT_PUSHALL_COOLDOWN};
use crate::mqtt::types::{is_user_cancel_error, BambuPrinterState};
use crate::tls::{cloud_tls_config, insecure_lan_tls_config};

/// Initial MQTT `sequence_id` value matching `BambuStudio.dll` RVA `0x6a3d298`.
pub const INITIAL_SEQUENCE_ID: u64 = 20000;

/// Maximum concurrent in-flight checked MQTT command waiters.
const MAX_PENDING_REPLIES: usize = 256;

const COMMAND_SECTIONS: &[&str] = &[
    "print", "info", "system", "pushing", "xcam", "upgrade", "camera",
];

fn command_section(payload: &Value) -> Option<&Value> {
    COMMAND_SECTIONS.iter().find_map(|k| payload.get(*k))
}

fn extract_seq_str(v: Option<&Value>) -> Option<String> {
    match v? {
        Value::String(s) => {
            let trimmed = s.trim();
            (!trimmed.is_empty()).then(|| trimmed.to_string())
        }
        Value::Number(n) => Some(n.to_string()),
        _ => None,
    }
}

fn check_command_result(section: &Value, context: &str) -> Result<()> {
    let result = section
        .get("result")
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim();
    if !result.is_empty() && !result.eq_ignore_ascii_case("success") {
        let reason = section
            .get("reason")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim();
        let err_code = section
            .get("err_code")
            .map(|v| match v {
                Value::String(s) => s.clone(),
                other => other.to_string(),
            })
            .unwrap_or_default();
        let mut details = Vec::new();
        if !reason.is_empty() {
            details.push(reason.to_string());
        }
        if !err_code.is_empty() && err_code != "0" {
            details.push(format!("err_code={err_code}"));
        }
        let suffix = if details.is_empty() {
            String::new()
        } else {
            format!(" ({})", details.join(", "))
        };
        return Err(PrinterError::Protocol(format!(
            "{context} rejected: {result}{suffix}"
        )));
    }
    Ok(())
}

/// Return the MQTT publish QoS matching `BambuStudio.dll` (`publish_json` `0x2880850` `r8d`).
///
/// The 14 `qos=1` commands use `QoS::AtLeastOnce`; all others use `QoS::AtMostOnce`.
pub fn command_qos(payload: &Value) -> QoS {
    let cmd = command_section(payload)
        .and_then(|obj| obj.get("command"))
        .and_then(Value::as_str);
    match cmd {
        Some(
            "get_version"
            | "pause"
            | "resume"
            | "stop"
            | "skip_objects"
            | "set_nozzle_temp"
            | "set_ctt"
            | "select_extruder"
            | "buzzer_ctrl"
            | "refresh_nozzle"
            | "close_air_filt"
            | "ignore"
            | "idle_ignore"
            | "command_dont_remind_next_time",
        ) => QoS::AtLeastOnce,
        _ => QoS::AtMostOnce,
    }
}

/// Connection configuration for Bambu Lab MQTT over TLS (`TCP 8883`).
#[derive(Debug, Clone)]
pub struct BambuMqttConfig {
    pub host: String,
    pub port: u16,
    pub serial: String,
    pub username: String,
    pub password: String,
    pub client_id: String,
    pub use_lan_tls: bool,
    pub pushall_cooldown: Duration,
}

impl BambuMqttConfig {
    /// Local LAN Mode configuration (`username = "bblp"`, `password = LAN Access Code`).
    pub fn lan(ip: IpAddr, serial: impl Into<String>, access_code: impl Into<String>) -> Self {
        let serial = serial.into();
        Self {
            host: ip.to_string(),
            port: 8883,
            client_id: format!("printer-kit-{serial}"),
            serial,
            username: "bblp".to_string(),
            password: access_code.into(),
            use_lan_tls: true,
            pushall_cooldown: Duration::from_secs(300),
        }
    }

    /// Cloud MQTT configuration (`username = "u_{uid}"`, `password = Bearer access token`).
    pub fn cloud(
        broker_host: impl Into<String>,
        serial: impl Into<String>,
        user_id: impl Into<String>,
        access_token: impl Into<String>,
    ) -> Self {
        let serial = serial.into();
        Self {
            host: broker_host.into(),
            port: 8883,
            client_id: format!("printer-kit-cloud-{serial}"),
            serial,
            username: format!("u_{}", user_id.into()),
            password: access_token.into(),
            use_lan_tls: false,
            pushall_cooldown: Duration::from_secs(300),
        }
    }

    pub fn report_topic(&self) -> String {
        format!("device/{}/report", self.serial)
    }

    pub fn request_topic(&self) -> String {
        format!("device/{}/request", self.serial)
    }
}

/// Async Bambu Lab MQTT client with delta shadow-state merging and typed command helpers.
pub struct BambuMqttClient {
    config: BambuMqttConfig,
    seq: Arc<AtomicU64>,
    client: Mutex<Option<AsyncClient>>,
    task: Mutex<Option<JoinHandle<()>>>,
    merger: Arc<Mutex<BambuStateMerger>>,
    state_tx: watch::Sender<BambuPrinterState>,
    state_rx: watch::Receiver<BambuPrinterState>,
    conn_state: watch::Sender<Option<std::result::Result<(), String>>>,
    raw_tx: broadcast::Sender<Value>,
    pending_replies: Arc<Mutex<HashMap<String, oneshot::Sender<Value>>>>,
}

impl BambuMqttClient {
    pub fn new(config: BambuMqttConfig) -> Self {
        let (state_tx, state_rx) = watch::channel(BambuPrinterState::default());
        let (conn_state, _) = watch::channel(None);
        let (raw_tx, _) = broadcast::channel(64);
        let cooldown = config.pushall_cooldown;
        Self {
            config,
            seq: Arc::new(AtomicU64::new(INITIAL_SEQUENCE_ID)),
            client: Mutex::new(None),
            task: Mutex::new(None),
            merger: Arc::new(Mutex::new(BambuStateMerger::new(cooldown))),
            state_tx,
            state_rx,
            conn_state,
            raw_tx,
            pending_replies: Arc::new(Mutex::new(HashMap::new())),
        }
    }

    /// Return the next sequence ID without sending a command.
    pub fn next_seq(&self) -> u64 {
        self.seq.fetch_add(1, Ordering::Relaxed)
    }

    /// Connect to the MQTT broker, wait for `CONNACK`, subscribe to `device/{serial}/report`,
    /// and spawn the event loop.
    pub async fn connect(&self) -> Result<()> {
        let mut cguard = self.client.lock().await;
        if cguard.is_some() && matches!(*self.conn_state.borrow(), Some(Ok(()))) {
            return Ok(());
        }
        // Clean up any stale half-open session before reconnecting.
        let had_session = cguard.is_some();
        if let Some(old_client) = cguard.take() {
            let _ = old_client.disconnect().await;
        }
        if let Some(old_task) = self.task.lock().await.take() {
            old_task.abort();
        }

        let _ = self.conn_state.send(None);
        let mut conn_rx = self.conn_state.subscribe();

        let mut opts = MqttOptions::new(
            &self.config.client_id,
            &self.config.host,
            self.config.port,
        );
        opts.set_credentials(&self.config.username, &self.config.password);
        opts.set_keep_alive(Duration::from_secs(10));

        let tls_cfg: Arc<ClientConfig> = if self.config.use_lan_tls {
            insecure_lan_tls_config()
        } else {
            cloud_tls_config()
        };
        opts.set_transport(Transport::Tls(TlsConfiguration::Rustls(tls_cfg)));

        let (client, mut eventloop) = AsyncClient::new(opts, 64);
        client
            .subscribe(self.config.report_topic(), QoS::AtMostOnce)
            .await
            .map_err(|e| PrinterError::Mqtt(format!("subscribe failed: {e}")))?;

        let merger = self.merger.clone();
        let state_tx = self.state_tx.clone();
        let conn_tx = self.conn_state.clone();
        let raw_tx = self.raw_tx.clone();
        let pending_replies = self.pending_replies.clone();
        let client_for_loop = client.clone();
        let report_topic = self.config.report_topic();
        let request_topic = self.config.request_topic();
        let reconnect_cooldown = RECONNECT_PUSHALL_COOLDOWN.min(self.config.pushall_cooldown);
        let seq_for_loop = self.seq.clone();
        let mut needs_resubscribe = false;
        let mut awaiting_suback_pushall = false;
        let handle = tokio::spawn(async move {
            loop {
                match eventloop.poll().await {
                    Ok(Event::Incoming(Packet::ConnAck(ack))) => {
                        if ack.code == ConnectReturnCode::Success {
                            if needs_resubscribe {
                                match client_for_loop.try_subscribe(&report_topic, QoS::AtMostOnce) {
                                    Ok(()) => {
                                        needs_resubscribe = false;
                                        awaiting_suback_pushall = true;
                                        let _ = conn_tx.send(Some(Ok(())));
                                    }
                                    Err(e) => {
                                        tracing::warn!("Bambu MQTT resubscribe enqueue failed: {e}");
                                        let _ = conn_tx.send(Some(Err(format!(
                                            "MQTT resubscribe failed: {e}"
                                        ))));
                                    }
                                }
                            } else {
                                let _ = conn_tx.send(Some(Ok(())));
                            }
                        } else {
                            let _ = conn_tx.send(Some(Err(format!(
                                "MQTT CONNACK rejected: {:?}",
                                ack.code
                            ))));
                        }
                    }
                    Ok(Event::Incoming(Packet::SubAck(_))) => {
                        if awaiting_suback_pushall {
                            awaiting_suback_pushall = false;
                            let mut m = merger.lock().await;
                            if m.can_send_pushall_after(reconnect_cooldown) {
                                let seq = seq_for_loop.fetch_add(1, Ordering::Relaxed);
                                if let Ok(bytes) = serde_json::to_vec(&commands::pushall(seq)) {
                                    if client_for_loop
                                        .try_publish(&request_topic, QoS::AtMostOnce, false, bytes)
                                        .is_ok()
                                    {
                                        m.mark_pushall_sent();
                                    }
                                }
                            }
                        }
                    }
                    Ok(Event::Incoming(Packet::Publish(pub_pkt))) => {
                        if let Ok(val) = serde_json::from_slice::<Value>(&pub_pkt.payload) {
                            let _ = raw_tx.send(val.clone());
                            let merged = merger.lock().await.apply_delta(&val);
                            let _ = state_tx.send(merged);
                            if let Some(section) = command_section(&val) {
                                let is_status_only = section
                                    .get("command")
                                    .and_then(Value::as_str)
                                    == Some("push_status")
                                    && section.get("result").is_none();
                                if !is_status_only && section.get("result").is_some() {
                                    if let Some(seq_str) =
                                        extract_seq_str(section.get("sequence_id"))
                                    {
                                        if let Some(tx) =
                                            pending_replies.lock().await.remove(&seq_str)
                                        {
                                            let _ = tx.send(val);
                                        }
                                    }
                                }
                            }
                        }
                    }
                    Ok(_) => {}
                    Err(e) => {
                        tracing::debug!("Bambu MQTT eventloop error: {e}");
                        pending_replies.lock().await.clear();
                        awaiting_suback_pushall = false;
                        let _ = conn_tx.send(Some(Err(format!("MQTT connect error: {e}"))));
                        needs_resubscribe = true;
                        tokio::time::sleep(Duration::from_secs(2)).await;
                    }
                }
            }
        });

        *cguard = Some(client);
        *self.task.lock().await = Some(handle);
        drop(cguard);

        let wait_res =
            tokio::time::timeout(Duration::from_secs(8), conn_rx.wait_for(|v| v.is_some()))
                .await
                .map(|r| r.map(|guard| guard.clone()));
        drop(conn_rx);

        match wait_res {
            Ok(Ok(Some(Ok(())))) => {
                // Request full state snapshot; use shorter cooldown when recovering a dropped session.
                let _ = if had_session {
                    self.pushall_after(RECONNECT_PUSHALL_COOLDOWN.min(self.config.pushall_cooldown))
                        .await
                } else {
                    self.pushall(false).await
                };
                Ok(())
            }
            Ok(Ok(Some(Err(msg)))) => {
                let _ = self.disconnect().await;
                Err(PrinterError::Mqtt(msg))
            }
            Ok(Ok(None)) => {
                let _ = self.disconnect().await;
                Err(PrinterError::Mqtt("MQTT connect state unexpectedly empty".into()))
            }
            Ok(Err(_)) => {
                let _ = self.disconnect().await;
                Err(PrinterError::Mqtt("MQTT event loop terminated before CONNACK".into()))
            }
            Err(_) => {
                let _ = self.disconnect().await;
                Err(PrinterError::Timeout("MQTT CONNACK".into()))
            }
        }
    }

    pub async fn disconnect(&self) -> Result<()> {
        if let Some(client) = self.client.lock().await.take() {
            let _ = client.disconnect().await;
        }
        if let Some(handle) = self.task.lock().await.take() {
            handle.abort();
        }
        self.pending_replies.lock().await.clear();
        let _ = self.conn_state.send(None);
        Ok(())
    }

    pub fn subscribe_state(&self) -> watch::Receiver<BambuPrinterState> {
        self.state_rx.clone()
    }

    pub fn subscribe_conn_state(&self) -> watch::Receiver<Option<std::result::Result<(), String>>> {
        self.conn_state.subscribe()
    }

    pub fn is_connected(&self) -> bool {
        matches!(*self.conn_state.borrow(), Some(Ok(())))
    }

    pub async fn current_state(&self) -> BambuPrinterState {
        self.merger.lock().await.snapshot()
    }

    /// Publish a command using the QoS derived from [`command_qos`] (`retain = false`).
    pub async fn publish_command(&self, payload: Value) -> Result<()> {
        let qos = command_qos(&payload);
        self.publish_with_qos(payload, qos).await
    }

    /// Publish a command payload and wait for a matching `sequence_id` JSON reply with `result`.
    ///
    /// Rejects timeouts, closed event loops, and non-`"success"` `result` values (including
    /// 2025+ Authorization Control / Developer Mode rejections).
    pub async fn publish_command_checked(&self, payload: Value, timeout: Duration) -> Result<Value> {
        let Some(seq_str) = command_section(&payload)
            .and_then(|s| extract_seq_str(s.get("sequence_id")))
        else {
            return Err(PrinterError::Protocol(
                "checked MQTT command is missing sequence_id".into(),
            ));
        };
        let cmd_name = command_section(&payload)
            .and_then(|s| s.get("command"))
            .and_then(Value::as_str)
            .unwrap_or("command")
            .to_string();

        let (tx, rx) = oneshot::channel();
        {
            let mut waiters = self.pending_replies.lock().await;
            if waiters.len() >= MAX_PENDING_REPLIES {
                return Err(PrinterError::Mqtt(
                    "too many concurrent pending MQTT command replies".into(),
                ));
            }
            waiters.insert(seq_str.clone(), tx);
        }

        if let Err(e) = self.publish_command(payload).await {
            self.pending_replies.lock().await.remove(&seq_str);
            return Err(e);
        }

        match tokio::time::timeout(timeout, rx).await {
            Ok(Ok(reply)) => {
                if let Some(section) = command_section(&reply) {
                    check_command_result(section, &cmd_name)?;
                }
                Ok(reply)
            }
            Ok(Err(_)) => {
                self.pending_replies.lock().await.remove(&seq_str);
                Err(PrinterError::Mqtt(format!(
                    "MQTT event loop closed before {cmd_name} reply"
                )))
            }
            Err(_) => {
                self.pending_replies.lock().await.remove(&seq_str);
                Err(PrinterError::Timeout(format!(
                    "{cmd_name} reply (sequence_id={seq_str})"
                )))
            }
        }
    }

    /// Publish a command payload with an explicit MQTT QoS (`retain = false`).
    pub async fn publish_with_qos(&self, payload: Value, qos: QoS) -> Result<()> {
        if !self.is_connected() {
            return Err(PrinterError::Mqtt("MQTT client not connected".into()));
        }
        let guard = self.client.lock().await;
        let client = guard
            .as_ref()
            .ok_or_else(|| PrinterError::Mqtt("MQTT client not connected".into()))?;
        let bytes = serde_json::to_vec(&payload)?;
        client
            .publish(self.config.request_topic(), qos, false, bytes)
            .await
            .map_err(|e| PrinterError::Mqtt(format!("publish failed: {e}")))
    }

    pub async fn pushall(&self, force: bool) -> Result<()> {
        {
            let merger = self.merger.lock().await;
            if !force && !merger.can_send_pushall() {
                tracing::debug!("skipping pushall due to P1/A1 cooldown");
                return Ok(());
            }
        }
        self.publish_command(commands::pushall(self.next_seq())).await?;
        self.merger.lock().await.mark_pushall_sent();
        Ok(())
    }

    async fn pushall_after(&self, cooldown: Duration) -> Result<()> {
        {
            let merger = self.merger.lock().await;
            if !merger.can_send_pushall_after(cooldown) {
                tracing::debug!("skipping reconnect pushall due to cooldown");
                return Ok(());
            }
        }
        self.publish_command(commands::pushall(self.next_seq())).await?;
        self.merger.lock().await.mark_pushall_sent();
        Ok(())
    }

    pub async fn get_version(&self) -> Result<()> {
        self.publish_with_qos(commands::get_version(self.next_seq()), QoS::AtLeastOnce)
            .await
    }

    async fn publish_project_file_checked(&self, seq: u64, payload: Value) -> Result<()> {
        let initial_print_error = self
            .merger
            .lock()
            .await
            .snapshot()
            .print
            .print_error
            .unwrap_or(0);
        let mut rx = self.raw_tx.subscribe();
        self.publish_command(payload).await?;

        let seq_str = seq.to_string();
        let mut deadline = Instant::now() + Duration::from_secs(10);
        let mut acked = false;

        loop {
            let remaining = deadline.saturating_duration_since(Instant::now());
            if remaining.is_zero() {
                if acked {
                    return Ok(());
                }
                return Err(PrinterError::Timeout(format!(
                    "project_file ACK timed out (sequence_id={seq_str})"
                )));
            }
            match tokio::time::timeout(remaining, rx.recv()).await {
                Ok(Ok(val)) => {
                    let Some(p) = val.get("print") else {
                        continue;
                    };
                    if p.get("command").and_then(Value::as_str) == Some("project_file")
                        && extract_seq_str(p.get("sequence_id")).as_deref()
                            == Some(seq_str.as_str())
                    {
                        check_command_result(p, "project_file")?;
                        acked = true;
                        let extended = Instant::now() + Duration::from_secs(15);
                        if extended > deadline {
                            deadline = extended;
                        }
                    }

                    if p.get("command").and_then(Value::as_str) == Some("push_status") {
                        let state = p.get("gcode_state").and_then(Value::as_str).unwrap_or("");
                        if let Some(code) = p
                            .get("print_error")
                            .and_then(crate::mqtt::types::parse_value_u64)
                        {
                            if code > 0
                                && !is_user_cancel_error(code)
                                && (code != initial_print_error || state == "FAILED")
                            {
                                return Err(PrinterError::Protocol(format!(
                                    "printer rejected print job (print_error={code} / 0x{code:08X})"
                                )));
                            }
                        }
                        if state == "PREPARE" || state == "RUNNING" {
                            return Ok(());
                        }
                        let prep_pct = p
                            .get("gcode_file_prepare_percent")
                            .and_then(|v| {
                                v.as_i64()
                                    .or_else(|| v.as_str().and_then(|s| s.parse::<i64>().ok()))
                            })
                            .unwrap_or(0);
                        if prep_pct > 0 {
                            return Ok(());
                        }
                    }
                }
                Ok(Err(broadcast::error::RecvError::Lagged(_))) => continue,
                Ok(Err(broadcast::error::RecvError::Closed)) => {
                    return Err(PrinterError::Mqtt(
                        "MQTT event loop closed before project_file confirmation".into(),
                    ));
                }
                Err(_) => {
                    if acked {
                        return Ok(());
                    }
                    return Err(PrinterError::Timeout(format!(
                        "project_file ACK timed out (sequence_id={seq_str})"
                    )));
                }
            }
        }
    }

    pub async fn start_project_file(
        &self,
        filename: &str,
        options: &PrintOptions,
        md5: &str,
    ) -> Result<()> {
        self.start_project_file_with_params(filename, options, md5, 1, "auto")
            .await
    }

    pub async fn start_project_file_with_params(
        &self,
        filename: &str,
        options: &PrintOptions,
        md5: &str,
        plate_idx: u32,
        bed_type: &str,
    ) -> Result<()> {
        let seq = self.next_seq();
        let payload =
            commands::project_file_with_params(seq, filename, options, md5, plate_idx, bed_type);
        self.publish_project_file_checked(seq, payload).await
    }

    pub async fn pause(&self) -> Result<()> {
        self.publish_with_qos(commands::pause(self.next_seq()), QoS::AtLeastOnce)
            .await
    }

    pub async fn resume(&self) -> Result<()> {
        self.publish_with_qos(commands::resume(self.next_seq()), QoS::AtLeastOnce)
            .await
    }

    pub async fn stop(&self) -> Result<()> {
        self.publish_with_qos(commands::stop(self.next_seq()), QoS::AtLeastOnce)
            .await
    }

    pub async fn set_nozzle_temp_cmd(&self, extruder_index: i32, target_temp: i32) -> Result<()> {
        self.publish_with_qos(
            commands::set_nozzle_temp_cmd(self.next_seq(), extruder_index, target_temp),
            QoS::AtLeastOnce,
        )
        .await
    }

    pub async fn set_bed_temp_cmd(&self, temp: i32) -> Result<()> {
        self.publish_with_qos(
            commands::set_bed_temp_cmd(self.next_seq(), temp),
            QoS::AtMostOnce,
        )
        .await
    }

    pub async fn set_ctt_cmd(&self, ctt_val: i32) -> Result<()> {
        self.publish_with_qos(
            commands::set_ctt_cmd(self.next_seq(), ctt_val),
            QoS::AtLeastOnce,
        )
        .await
    }

    pub async fn set_fan_cmd(&self, fan_index: i32, speed: i32) -> Result<()> {
        self.publish_with_qos(
            commands::set_fan_cmd(self.next_seq(), fan_index, speed),
            QoS::AtMostOnce,
        )
        .await
    }

    pub async fn gcode_line(&self, gcode: &str) -> Result<()> {
        self.gcode_line_with_user(gcode, "").await
    }

    pub async fn gcode_line_with_user(&self, gcode: &str, user_id: &str) -> Result<()> {
        self.publish_command(commands::gcode_line_with_user(
            self.next_seq(),
            gcode,
            user_id,
        ))
        .await
    }

    pub async fn set_speed_level(&self, level: u8) -> Result<()> {
        self.publish_command(commands::print_speed(self.next_seq(), level))
            .await
    }

    pub async fn set_light(&self, node: &str, mode: &str) -> Result<()> {
        self.publish_command(commands::ledctrl(self.next_seq(), node, mode))
            .await
    }

    /// Emit `ledctrl` for both `"chamber_light"` and `"chamber_light2"` back-to-back,
    /// matching `BambuStudio.dll` caller `0x352e8e0`.
    pub async fn set_chamber_lights_pair(&self, mode: &str) -> Result<()> {
        self.set_light("chamber_light", mode).await?;
        self.set_light("chamber_light2", mode).await
    }

    #[allow(clippy::too_many_arguments)]
    pub async fn set_ams_filament(
        &self,
        ams_id: u8,
        tray_id: u8,
        tray_info_idx: &str,
        tray_type: &str,
        tray_color_rrggbbaa: &str,
        nozzle_temp_min: u16,
        nozzle_temp_max: u16,
    ) -> Result<()> {
        self.publish_command(commands::ams_filament_setting(
            self.next_seq(),
            ams_id,
            tray_id,
            tray_info_idx,
            tray_type,
            tray_color_rrggbbaa,
            nozzle_temp_min,
            nozzle_temp_max,
        ))
        .await
    }

    pub async fn set_ams_filament_with_params(
        &self,
        params: &AmsFilamentSettingParams,
    ) -> Result<()> {
        self.publish_command(commands::ams_filament_setting_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn skip_objects(&self, obj_ids: &[u32]) -> Result<()> {
        self.publish_with_qos(
            commands::skip_objects(self.next_seq(), obj_ids),
            QoS::AtLeastOnce,
        )
        .await
    }

    pub async fn start_ams_drying(
        &self,
        ams_id: u8,
        temp_c: u16,
        hours: u16,
        rotate_tray: bool,
    ) -> Result<()> {
        self.publish_command(commands::ams_filament_drying(
            self.next_seq(),
            ams_id,
            "start",
            temp_c,
            hours,
            rotate_tray,
        ))
        .await
    }

    pub async fn ams_filament_drying(&self, params: &AmsDryingParams) -> Result<()> {
        self.publish_command(commands::ams_filament_drying_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn xcam_control(&self, module_name: &str, enable: bool) -> Result<()> {
        self.publish_command(commands::xcam_control_set(
            self.next_seq(),
            module_name,
            enable,
        ))
        .await
    }

    pub async fn xcam_control_with_sensitivity(
        &self,
        module_name: &str,
        enable: bool,
        sensitivity: &str,
    ) -> Result<()> {
        self.publish_command(commands::xcam_control_with_sensitivity(
            self.next_seq(),
            module_name,
            enable,
            sensitivity,
        ))
        .await
    }

    pub async fn xcam_control_full(
        &self,
        module_name: &str,
        control: bool,
        enable: bool,
        print_halt: bool,
        halt_print_sensitivity: Option<&str>,
    ) -> Result<()> {
        self.publish_command(commands::xcam_control_full(
            self.next_seq(),
            module_name,
            control,
            enable,
            print_halt,
            halt_print_sensitivity,
        ))
        .await
    }

    pub async fn stop_ams_drying(&self, ams_id: u8) -> Result<()> {
        self.publish_command(commands::ams_filament_drying(
            self.next_seq(),
            ams_id,
            "stop",
            0,
            0,
            false,
        ))
        .await
    }

    pub async fn ams_control(&self, param: &str) -> Result<()> {
        self.ams_control_with_options(param, false).await
    }

    pub async fn ams_control_with_options(
        &self,
        param: &str,
        mc_remind_disable: bool,
    ) -> Result<()> {
        self.publish_command(commands::ams_control_with_options(
            self.next_seq(),
            param,
            mc_remind_disable,
        ))
        .await
    }

    pub async fn ams_user_setting(
        &self,
        ams_id: u8,
        startup_read_option: bool,
        tray_read_option: bool,
    ) -> Result<()> {
        self.publish_command(commands::ams_user_setting(
            self.next_seq(),
            ams_id,
            startup_read_option,
            tray_read_option,
        ))
        .await
    }

    pub async fn ams_user_setting_with_params(&self, params: &AmsUserSettingParams) -> Result<()> {
        self.publish_command(commands::ams_user_setting_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn ams_change_filament(
        &self,
        target_tray: u8,
        curr_temp: u16,
        tar_temp: u16,
    ) -> Result<()> {
        self.publish_command(commands::ams_change_filament(
            self.next_seq(),
            target_tray,
            curr_temp,
            tar_temp,
        ))
        .await
    }

    pub async fn ams_change_filament_with_params(
        &self,
        params: &AmsChangeFilamentParams,
    ) -> Result<()> {
        self.publish_command(commands::ams_change_filament_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    /// Unload filament using the official `ams_change_filament` (`target: 255, slot_id: 255`) command.
    pub async fn ams_unload_filament(
        &self,
        ams_id: u8,
        curr_temp: u16,
        tar_temp: u16,
        extruder_id: u8,
    ) -> Result<()> {
        self.publish_command(commands::ams_unload_filament(
            self.next_seq(),
            ams_id,
            curr_temp,
            tar_temp,
            extruder_id,
        ))
        .await
    }

    /// Unload filament via `ams_change_filament` (`target: 255, slot_id: 255`), reading current
    /// nozzle temperatures from the shadow state instead of emitting the legacy `"unload_filament"` cmd.
    pub async fn unload_filament(&self) -> Result<()> {
        let st = self.current_state().await;
        let curr_temp = st
            .print
            .nozzle_temper
            .map(|t| t.round().max(0.0) as u16)
            .unwrap_or(0);
        let tar_temp = st
            .print
            .nozzle_target_temper
            .map(|t| t.round().max(0.0) as u16)
            .filter(|&t| t > 0)
            .unwrap_or(curr_temp);
        self.ams_unload_filament(0, curr_temp, tar_temp, 0).await
    }

    pub async fn set_nozzle_accessory(&self, diameter_mm: f32, nozzle_type: &str) -> Result<()> {
        self.publish_command(commands::set_nozzle_accessory(
            self.next_seq(),
            diameter_mm,
            nozzle_type,
        ))
        .await
    }

    pub async fn run_calibration(&self, option_bitmask: u32) -> Result<()> {
        self.publish_command(commands::calibration(self.next_seq(), option_bitmask))
            .await
    }

    pub async fn set_print_options(&self, options: &PrinterOptions) -> Result<()> {
        self.publish_command(commands::print_option(self.next_seq(), options))
            .await
    }

    /// Emit one separate `print_option` MQTT message per populated flag, matching `BambuStudio.dll`.
    pub async fn set_print_options_split(&self, options: &PrinterOptions) -> Result<()> {
        let msgs = commands::print_option_messages(|| self.next_seq(), options);
        for msg in msgs {
            self.publish_with_qos(msg, QoS::AtMostOnce).await?;
        }
        Ok(())
    }

    pub async fn extrusion_cali_get(&self, nozzle_diameter: f32) -> Result<()> {
        self.publish_command(commands::extrusion_cali_get(
            self.next_seq(),
            nozzle_diameter,
        ))
        .await
    }

    pub async fn extrusion_cali_get_with_params(
        &self,
        params: &ExtrusionCaliGetParams,
    ) -> Result<()> {
        self.publish_command(commands::extrusion_cali_get_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn extrusion_cali_get_result(&self, nozzle_diameter: f32) -> Result<()> {
        self.publish_command(commands::extrusion_cali_get_result(
            self.next_seq(),
            nozzle_diameter,
        ))
        .await
    }

    pub async fn extrusion_cali_sel(&self, tray_id: u8, cali_idx: i32) -> Result<()> {
        self.publish_command(commands::extrusion_cali_sel(
            self.next_seq(),
            tray_id,
            cali_idx,
        ))
        .await
    }

    pub async fn extrusion_cali_sel_with_params(
        &self,
        params: &ExtrusionCaliSelParams,
    ) -> Result<()> {
        self.publish_command(commands::extrusion_cali_sel_with_params(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn extrusion_cali_set(&self, profile: &ExtrusionCalibrationProfile) -> Result<()> {
        self.publish_command(commands::extrusion_cali_set(self.next_seq(), profile))
            .await
    }

    pub async fn extrusion_cali_set_legacy(
        &self,
        params: &ExtrusionCaliSetLegacyParams,
    ) -> Result<()> {
        self.publish_command(commands::extrusion_cali_set_legacy(
            self.next_seq(),
            params,
        ))
        .await
    }

    pub async fn extrusion_cali_set_multi(
        &self,
        nozzle_diameter: f32,
        filaments: &[ExtrusionCaliSetFilament],
    ) -> Result<()> {
        self.publish_command(commands::extrusion_cali_set_multi(
            self.next_seq(),
            nozzle_diameter,
            filaments,
        ))
        .await
    }

    pub async fn confirm_upgrade(&self, module: &str, version: &str) -> Result<()> {
        self.publish_command(commands::upgrade_confirm(self.next_seq(), module, version))
            .await
    }

    pub async fn confirm_consistency(&self) -> Result<()> {
        self.publish_command(commands::consistency_confirm(self.next_seq()))
            .await
    }

    pub async fn start_upgrade(
        &self,
        url: &str,
        module: &str,
        version: &str,
        src_id: i32,
    ) -> Result<()> {
        self.publish_command(commands::upgrade_start(
            self.next_seq(),
            url,
            module,
            version,
            src_id,
        ))
        .await
    }

    pub async fn start_project_file_dual(
        &self,
        filename: &str,
        options: &PrintOptions,
        ams_mapping2: &[(u8, u8)],
        md5: &str,
    ) -> Result<()> {
        self.start_project_file_dual_with_params(filename, options, ams_mapping2, md5, 1, "auto")
            .await
    }

    pub async fn start_project_file_dual_with_params(
        &self,
        filename: &str,
        options: &PrintOptions,
        ams_mapping2: &[(u8, u8)],
        md5: &str,
        plate_idx: u32,
        bed_type: &str,
    ) -> Result<()> {
        let seq = self.next_seq();
        let payload = commands::project_file_dual_with_params(
            seq,
            filename,
            options,
            ams_mapping2,
            md5,
            plate_idx,
            bed_type,
        );
        self.publish_project_file_checked(seq, payload).await
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn subscribe_conn_state_tracks_connect_error_and_disconnect() {
        let cfg = BambuMqttConfig::lan(
            "192.168.1.50".parse().unwrap(),
            "01S000000000001",
            "12345678",
        );
        let client = BambuMqttClient::new(cfg);
        let mut conn_rx = client.subscribe_conn_state();
        assert!(!client.is_connected());
        assert!(conn_rx.borrow_and_update().is_none());

        let _ = client.conn_state.send(Some(Ok(())));
        conn_rx.changed().await.unwrap();
        assert!(client.is_connected());
        assert!(matches!(*conn_rx.borrow_and_update(), Some(Ok(()))));

        let _ = client.conn_state.send(Some(Err("drop".into())));
        conn_rx.changed().await.unwrap();
        assert!(!client.is_connected());
        assert!(matches!(*conn_rx.borrow_and_update(), Some(Err(_))));

        client.disconnect().await.unwrap();
        conn_rx.changed().await.unwrap();
        assert!(conn_rx.borrow_and_update().is_none());
    }
}
