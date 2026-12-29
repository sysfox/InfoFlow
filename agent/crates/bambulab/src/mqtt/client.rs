use std::net::IpAddr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use printer_core::{ExtrusionCalibrationProfile, PrintOptions, PrinterError, PrinterOptions, Result};
use rumqttc::tokio_rustls::rustls::ClientConfig;
use rumqttc::{AsyncClient, Event, MqttOptions, Packet, QoS, TlsConfiguration, Transport};
use serde_json::Value;
use tokio::sync::{watch, Mutex};
use tokio::task::JoinHandle;

use crate::mqtt::commands;
use crate::mqtt::state::BambuStateMerger;
use crate::mqtt::types::BambuPrinterState;
use crate::tls::{cloud_tls_config, insecure_lan_tls_config};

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
    seq: AtomicU64,
    client: Mutex<Option<AsyncClient>>,
    task: Mutex<Option<JoinHandle<()>>>,
    merger: Arc<Mutex<BambuStateMerger>>,
    state_tx: watch::Sender<BambuPrinterState>,
    state_rx: watch::Receiver<BambuPrinterState>,
}

impl BambuMqttClient {
    pub fn new(config: BambuMqttConfig) -> Self {
        let (state_tx, state_rx) = watch::channel(BambuPrinterState::default());
        let cooldown = config.pushall_cooldown;
        Self {
            config,
            seq: AtomicU64::new(1),
            client: Mutex::new(None),
            task: Mutex::new(None),
            merger: Arc::new(Mutex::new(BambuStateMerger::new(cooldown))),
            state_tx,
            state_rx,
        }
    }

    fn next_seq(&self) -> u64 {
        self.seq.fetch_add(1, Ordering::Relaxed)
    }

    /// Connect to the MQTT broker, subscribe to `device/{serial}/report`, and spawn event loop.
    pub async fn connect(&self) -> Result<()> {
        let mut cguard = self.client.lock().await;
        if cguard.is_some() {
            return Ok(());
        }

        let mut opts = MqttOptions::new(
            &self.config.client_id,
            &self.config.host,
            self.config.port,
        );
        opts.set_credentials(&self.config.username, &self.config.password);
        opts.set_keep_alive(Duration::from_secs(30));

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
        let handle = tokio::spawn(async move {
            loop {
                match eventloop.poll().await {
                    Ok(Event::Incoming(Packet::Publish(pub_pkt))) => {
                        if let Ok(val) = serde_json::from_slice::<Value>(&pub_pkt.payload) {
                            let merged = merger.lock().await.apply_delta(&val);
                            let _ = state_tx.send(merged);
                        }
                    }
                    Ok(_) => {}
                    Err(e) => {
                        tracing::debug!("Bambu MQTT eventloop error: {e}");
                        tokio::time::sleep(Duration::from_secs(2)).await;
                    }
                }
            }
        });

        *cguard = Some(client);
        *self.task.lock().await = Some(handle);
        drop(cguard);

        // Request initial full state snapshot (respects cooldown).
        let _ = self.pushall(false).await;
        Ok(())
    }

    pub async fn disconnect(&self) -> Result<()> {
        if let Some(client) = self.client.lock().await.take() {
            let _ = client.disconnect().await;
        }
        if let Some(handle) = self.task.lock().await.take() {
            handle.abort();
        }
        Ok(())
    }

    pub fn subscribe_state(&self) -> watch::Receiver<BambuPrinterState> {
        self.state_rx.clone()
    }

    pub async fn current_state(&self) -> BambuPrinterState {
        self.merger.lock().await.snapshot()
    }

    pub async fn publish_command(&self, payload: Value) -> Result<()> {
        let guard = self.client.lock().await;
        let client = guard
            .as_ref()
            .ok_or_else(|| PrinterError::Mqtt("MQTT client not connected".into()))?;
        let bytes = serde_json::to_vec(&payload)?;
        client
            .publish(self.config.request_topic(), QoS::AtMostOnce, false, bytes)
            .await
            .map_err(|e| PrinterError::Mqtt(format!("publish failed: {e}")))
    }

    pub async fn pushall(&self, force: bool) -> Result<()> {
        let mut merger = self.merger.lock().await;
        if !force && !merger.can_send_pushall() {
            tracing::debug!("skipping pushall due to P1/A1 cooldown");
            return Ok(());
        }
        merger.mark_pushall_sent();
        drop(merger);
        self.publish_command(commands::pushall(self.next_seq())).await
    }

    pub async fn get_version(&self) -> Result<()> {
        self.publish_command(commands::get_version(self.next_seq()))
            .await
    }

    pub async fn start_project_file(
        &self,
        filename: &str,
        options: &PrintOptions,
        md5: &str,
    ) -> Result<()> {
        self.publish_command(commands::project_file(self.next_seq(), filename, options, md5))
            .await
    }

    pub async fn pause(&self) -> Result<()> {
        self.publish_command(commands::pause(self.next_seq())).await
    }

    pub async fn resume(&self) -> Result<()> {
        self.publish_command(commands::resume(self.next_seq())).await
    }

    pub async fn stop(&self) -> Result<()> {
        self.publish_command(commands::stop(self.next_seq())).await
    }

    pub async fn gcode_line(&self, gcode: &str) -> Result<()> {
        self.publish_command(commands::gcode_line(self.next_seq(), gcode))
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

    pub async fn skip_objects(&self, obj_ids: &[u32]) -> Result<()> {
        self.publish_command(commands::skip_objects(self.next_seq(), obj_ids))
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
        self.publish_command(commands::ams_control(self.next_seq(), param))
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

    pub async fn unload_filament(&self) -> Result<()> {
        self.publish_command(commands::unload_filament(self.next_seq()))
            .await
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

    pub async fn extrusion_cali_get(&self, nozzle_diameter: f32) -> Result<()> {
        self.publish_command(commands::extrusion_cali_get(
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

    pub async fn extrusion_cali_set(&self, profile: &ExtrusionCalibrationProfile) -> Result<()> {
        self.publish_command(commands::extrusion_cali_set(self.next_seq(), profile))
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

    pub async fn start_project_file_dual(
        &self,
        filename: &str,
        options: &PrintOptions,
        ams_mapping2: &[(u8, u8)],
        md5: &str,
    ) -> Result<()> {
        self.publish_command(commands::project_file_dual(
            self.next_seq(),
            filename,
            options,
            ams_mapping2,
            md5,
        ))
        .await
    }
}
