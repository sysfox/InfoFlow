use std::net::{IpAddr, SocketAddr};

use async_trait::async_trait;
use printer_core::{
    Axis, FanStatus, FanTarget, FileEntry, MaterialSystemStatus, PrintOptions, PrinterClient,
    PrinterError, PrinterStatus, Result, Temperature,
};

use crate::http_api::HttpApiClient;
use crate::legacy_tcp::LegacyTcpClient;
use crate::models::{FlashForgeModel, MaterialMapping, PrinterDetail};

/// Unified FlashForge client automatically routing across HTTP 8898 and legacy TCP 8899
/// based on model capabilities.
pub struct FlashForgeClient {
    model: FlashForgeModel,
    http: Option<HttpApiClient>,
    tcp: Option<LegacyTcpClient>,
}

impl FlashForgeClient {
    /// Create a client for HTTP 8898-capable models (AD5M, 5M Pro, A5, AD5X, Creator 5, Guider 4),
    /// optionally also enabling legacy TCP 8899 if supported by `model`.
    pub fn new(
        model: FlashForgeModel,
        ip: IpAddr,
        serial_number: Option<String>,
        check_code: Option<String>,
    ) -> Result<Self> {
        let http = if model.supports_http_8898() {
            let sn = serial_number.ok_or_else(|| {
                PrinterError::Auth("HTTP 8898 models require serial_number".into())
            })?;
            let cc = check_code.ok_or_else(|| {
                PrinterError::Auth("HTTP 8898 models require check_code".into())
            })?;
            Some(HttpApiClient::new(
                ip,
                FlashForgeModel::default_http_port(),
                sn,
                cc,
            )?)
        } else {
            None
        };

        let tcp = if model.supports_tcp_8899() {
            Some(LegacyTcpClient::new(SocketAddr::new(
                ip,
                FlashForgeModel::default_tcp_port(),
            )))
        } else {
            None
        };

        Ok(Self { model, http, tcp })
    }

    /// Access the underlying HTTP 8898 client if available.
    pub fn http(&self) -> Option<&HttpApiClient> {
        self.http.as_ref()
    }

    /// Access the underlying TCP 8899 client if available.
    pub fn tcp(&self) -> Option<&LegacyTcpClient> {
        self.tcp.as_ref()
    }

    /// Override HTTP/TCP ports (useful for testing against local mock servers).
    pub fn with_ports(
        model: FlashForgeModel,
        ip: IpAddr,
        http_port: Option<u16>,
        tcp_port: Option<u16>,
        serial_number: Option<String>,
        check_code: Option<String>,
    ) -> Result<Self> {
        let http = match (http_port, serial_number, check_code) {
            (Some(p), Some(sn), Some(cc)) => Some(HttpApiClient::new(ip, p, sn, cc)?),
            _ => None,
        };
        let tcp = tcp_port.map(|p| LegacyTcpClient::new(SocketAddr::new(ip, p)));
        Ok(Self { model, http, tcp })
    }

    pub fn model(&self) -> FlashForgeModel {
        self.model
    }

    /// Build [`MaterialMapping`] entries enriched with live filament metadata from `/detail`
    /// when `options.use_material_system && !options.material_mapping.is_empty()`.
    ///
    /// Prefer passing explicit [`MaterialMapping`] entries to
    /// [`Self::upload_file_with_mappings`] or [`Self::start_print_with_mappings`] when the
    /// caller already has slicer tool colors and material names.
    pub fn resolve_mappings_from_detail(
        options: &PrintOptions,
        detail: Option<&PrinterDetail>,
    ) -> Option<Vec<MaterialMapping>> {
        if !options.use_material_system || options.material_mapping.is_empty() {
            return None;
        }
        let slot_infos = detail
            .and_then(|d| d.matl_station_info.as_ref())
            .map(|m| m.slot_infos.as_slice())
            .unwrap_or(&[]);

        Some(
            options
                .material_mapping
                .iter()
                .enumerate()
                .filter_map(|(tool_id, &slot_id)| {
                    if slot_id < 0 {
                        return None;
                    }
                    let slot = slot_id.min(u8::MAX as i32) as u8;
                    let info = slot_infos.iter().find(|s| s.slot_id == slot);
                    let material_name = info
                        .and_then(|s| s.material_name.clone())
                        .unwrap_or_default();
                    let slot_color = info
                        .and_then(|s| s.material_color.clone())
                        .unwrap_or_default();
                    Some(MaterialMapping {
                        tool_id: tool_id as u8,
                        slot_id: slot,
                        material_name,
                        tool_material_color: slot_color.clone(),
                        slot_material_color: slot_color,
                    })
                })
                .collect(),
        )
    }

    /// Upload a file with explicit AD5X/IFS [`MaterialMapping`] metadata and optional explicit
    /// `gcodeToolCnt`.
    pub async fn upload_file_with_mappings(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
        gcode_tool_cnt: Option<u32>,
    ) -> Result<()> {
        if let Some(http) = &self.http {
            http.upload_gcode_with_tool_count(
                filename,
                data,
                options,
                material_mappings,
                gcode_tool_cnt,
            )
            .await?;
            return Ok(());
        }
        if let Some(tcp) = &self.tcp {
            tcp.upload_file(filename, data).await?;
            if options.start_immediately {
                tcp.start_print(filename).await?;
            }
            return Ok(());
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    /// Start printing an existing file with explicit AD5X/IFS [`MaterialMapping`] metadata and
    /// optional explicit `gcodeToolCnt`.
    pub async fn start_print_with_mappings(
        &self,
        filename: &str,
        options: &PrintOptions,
        material_mappings: Option<&[MaterialMapping]>,
        gcode_tool_cnt: Option<u32>,
    ) -> Result<()> {
        if let Some(http) = &self.http {
            http.print_gcode_with_tool_count(filename, options, material_mappings, gcode_tool_cnt)
                .await?;
            return Ok(());
        }
        if let Some(tcp) = &self.tcp {
            tcp.start_print(filename).await?;
            return Ok(());
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn resolve_mappings(&self, http: &HttpApiClient, options: &PrintOptions) -> Option<Vec<MaterialMapping>> {
        if !options.use_material_system || options.material_mapping.is_empty() {
            return None;
        }
        let detail = http.detail().await.ok();
        Self::resolve_mappings_from_detail(options, detail.as_ref())
    }
}

#[async_trait]
impl PrinterClient for FlashForgeClient {
    async fn connect(&self) -> Result<()> {
        // Match FlashNetwork.dll: on HTTP 8898-capable models, do NOT open/hold TCP 8899 `~M601 S1`.
        if let Some(http) = &self.http {
            let _ = http.detail().await?;
            return Ok(());
        }
        if let Some(tcp) = &self.tcp {
            tcp.connect().await?;
        }
        Ok(())
    }

    async fn disconnect(&self) -> Result<()> {
        if let Some(tcp) = &self.tcp {
            tcp.disconnect().await?;
        }
        Ok(())
    }

    async fn status(&self) -> Result<PrinterStatus> {
        if let Some(http) = &self.http {
            let (d, progress_is_int) = http.detail_with_progress_hint().await?;
            let mut nozzles = Vec::new();
            if let (Some(c), Some(t)) = (d.right_temp, d.right_target_temp) {
                nozzles.push(Temperature::new(c, t));
            } else if let Some(c) = d.right_temp {
                nozzles.push(Temperature::new(c, 0.0));
            }
            if let (Some(c), Some(t)) = (d.left_temp, d.left_target_temp) {
                nozzles.push(Temperature::new(c, t));
            } else if let Some(c) = d.left_temp {
                nozzles.push(Temperature::new(c, 0.0));
            }
            let chamber_temp = d
                .chamber_temp
                .map(|c| Temperature::new(c, d.chamber_target_temp.unwrap_or(0.0)));
            let progress_percent = d.print_progress.map(|p| {
                if !progress_is_int && p <= 1.0 {
                    p * 100.0
                } else {
                    p
                }
            });
            let remaining_time_secs = d
                .estimated_time
                .map(|est| est.max(0.0) as u64)
                .map(|total| total.saturating_sub(d.print_duration.unwrap_or(0)));
            return Ok(PrinterStatus {
                state: d.parsed_state(),
                nozzle_temps: nozzles,
                bed_temp: Temperature::new(
                    d.plat_temp.unwrap_or(0.0),
                    d.plat_target_temp.unwrap_or(0.0),
                ),
                chamber_temp,
                progress_percent,
                current_layer: d.print_layer,
                total_layers: d.target_print_layer,
                remaining_time_secs,
                current_file: d.print_file_name.clone().filter(|s| !s.is_empty()),
                fans: FanStatus {
                    part_cooling_percent: d.cooling_fan_speed,
                    aux_percent: d.cooling_fan_left_speed,
                    chamber_percent: d.chamber_fan_speed,
                    heatbreak_percent: None,
                },
                light_on: d.light_status.as_deref().map(|s| s == "open"),
                speed_percent: d.print_speed_adjust,
                material_system: d.matl_station_info.as_ref().map(|m| m.to_unified()),
                errors: d.alerts(),
            });
        }

        if let Some(tcp) = &self.tcp {
            tcp.connect().await?;
            let st = tcp.status().await?;
            let temps = tcp.temperatures().await?;
            let prog = tcp.progress().await.unwrap_or_default();
            let progress_percent = match (prog.bytes_printed, prog.bytes_total) {
                (Some(done), Some(total)) if total > 0 => {
                    Some((done as f32 / total as f32) * 100.0)
                }
                _ => None,
            };
            return Ok(PrinterStatus {
                state: st.parsed_state(),
                nozzle_temps: temps.nozzles,
                bed_temp: temps.bed,
                chamber_temp: None,
                progress_percent,
                current_layer: prog.current_layer,
                total_layers: prog.total_layers,
                remaining_time_secs: None,
                current_file: st.current_file,
                fans: FanStatus::default(),
                light_on: st.led_on,
                speed_percent: None,
                material_system: None,
                errors: Vec::new(),
            });
        }

        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn pause(&self) -> Result<()> {
        if let Some(http) = &self.http {
            http.pause_job().await
        } else if let Some(tcp) = &self.tcp {
            tcp.pause().await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn resume(&self) -> Result<()> {
        if let Some(http) = &self.http {
            http.resume_job().await
        } else if let Some(tcp) = &self.tcp {
            tcp.resume().await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn cancel(&self) -> Result<()> {
        if let Some(http) = &self.http {
            http.cancel_job().await
        } else if let Some(tcp) = &self.tcp {
            tcp.cancel().await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()> {
        if let Some(http) = &self.http {
            http.set_nozzle_temp(extruder_index, temp_c).await
        } else if let Some(tcp) = &self.tcp {
            tcp.set_nozzle_temp(extruder_index, temp_c).await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn set_bed_temp(&self, temp_c: f32) -> Result<()> {
        if let Some(http) = &self.http {
            http.set_bed_temp(temp_c).await
        } else if let Some(tcp) = &self.tcp {
            tcp.set_bed_temp(temp_c).await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn set_chamber_temp(&self, temp_c: f32) -> Result<()> {
        if let Some(http) = &self.http {
            http.set_chamber_temp(temp_c).await
        } else {
            Err(PrinterError::Unsupported(
                "chamber temperature not supported on legacy TCP 8899".into(),
            ))
        }
    }

    async fn set_fan_speed(&self, target: FanTarget, percent: u8) -> Result<()> {
        match (target, &self.http, &self.tcp) {
            (FanTarget::InternalFilter, Some(http), _) => {
                http.set_internal_filter(percent > 0).await
            }
            (FanTarget::ExternalFilter, Some(http), _) => {
                http.set_external_filter(percent > 0).await
            }
            (FanTarget::Chamber, Some(http), _) => http.set_chamber_fan(percent).await,
            (FanTarget::PartCooling, Some(http), _) => http.set_cooling_fan(percent).await,
            (FanTarget::PartCooling, None, Some(tcp)) => tcp.set_fan_percent(percent).await,
            (FanTarget::Auxiliary, Some(http), _) => http.set_cooling_left_fan(percent).await,
            _ => Err(PrinterError::Unsupported(format!(
                "fan target {target:?} not supported on {:?}",
                self.model
            ))),
        }
    }

    async fn set_light(&self, on: bool) -> Result<()> {
        if let Some(http) = &self.http {
            http.set_light(on).await
        } else if let Some(tcp) = &self.tcp {
            let v = if on { 255 } else { 0 };
            tcp.set_led(v, v, v).await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn home(&self, _axes: &[Axis]) -> Result<()> {
        if let Some(http) = &self.http {
            http.home_all().await
        } else if let Some(tcp) = &self.tcp {
            tcp.home().await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn jog(&self, axis: Axis, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()> {
        if let Some(http) = &self.http {
            match axis {
                Axis::E => http.extrude_delta("E", distance_mm as f64).await,
                Axis::X => http.move_delta("X", distance_mm as f64).await,
                Axis::Y => http.move_delta("Y", distance_mm as f64).await,
                Axis::Z => http.move_delta("Z", distance_mm as f64).await,
            }
        } else if let Some(tcp) = &self.tcp {
            let ch = match axis {
                Axis::X => 'X',
                Axis::Y => 'Y',
                Axis::Z => 'Z',
                Axis::E => 'E',
            };
            tcp.jog(ch, distance_mm, feedrate_mm_per_min).await
        } else {
            Err(PrinterError::Unsupported("no transport configured".into()))
        }
    }

    async fn send_gcode(&self, gcode: &str) -> Result<String> {
        if let Some(tcp) = &self.tcp {
            tcp.connect().await?;
            tcp.send_command(gcode).await
        } else {
            Err(PrinterError::Unsupported(
                "raw G-code is only supported over TCP 8899".into(),
            ))
        }
    }

    async fn list_files(&self) -> Result<Vec<FileEntry>> {
        if let Some(http) = &self.http {
            let list = http.gcode_list().await?;
            if !list.gcode_list_detail.is_empty() {
                return Ok(list
                    .gcode_list_detail
                    .into_iter()
                    .map(|d| FileEntry {
                        path: d.gcode_file_name.clone(),
                        name: d.gcode_file_name,
                        size_bytes: None,
                        modified: None,
                    })
                    .collect());
            }
            return Ok(list
                .gcode_list
                .into_iter()
                .map(|name| FileEntry {
                    path: name.clone(),
                    name,
                    size_bytes: None,
                    modified: None,
                })
                .collect());
        }
        if let Some(tcp) = &self.tcp {
            return tcp.list_files().await;
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn upload_file(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
    ) -> Result<()> {
        if let Some(http) = &self.http {
            let mappings = self.resolve_mappings(http, options).await;
            http.upload_gcode(filename, data, options, mappings.as_deref())
                .await?;
            return Ok(());
        }
        if let Some(tcp) = &self.tcp {
            tcp.upload_file(filename, data).await?;
            if options.start_immediately {
                tcp.start_print(filename).await?;
            }
            return Ok(());
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn start_print(&self, filename: &str, options: &PrintOptions) -> Result<()> {
        if let Some(http) = &self.http {
            let mappings = self.resolve_mappings(http, options).await;
            http.print_gcode(filename, options, mappings.as_deref())
                .await?;
            return Ok(());
        }
        if let Some(tcp) = &self.tcp {
            tcp.start_print(filename).await?;
            return Ok(());
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>> {
        if let Some(http) = &self.http {
            return http.gcode_thumb(filename).await;
        }
        if let Some(tcp) = &self.tcp {
            return tcp.fetch_thumbnail(filename).await;
        }
        Err(PrinterError::Unsupported("no transport configured".into()))
    }

    async fn material_status(&self) -> Result<Option<MaterialSystemStatus>> {
        if let Some(http) = &self.http {
            let d = http.detail().await?;
            return Ok(d.matl_station_info.as_ref().map(|m| m.to_unified()));
        }
        Ok(None)
    }
}
