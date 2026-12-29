use async_trait::async_trait;

use crate::error::Result;
use crate::model::{
    Axis, CameraFrame, FanTarget, FileEntry, MaterialSystemStatus, PrintOptions, PrinterStatus,
};

/// Unified asynchronous control and telemetry interface implemented by every brand client.
#[async_trait]
pub trait PrinterClient: Send + Sync {
    /// Establish session/connection to the printer.
    async fn connect(&self) -> Result<()>;

    /// Gracefully close session/connection to the printer.
    async fn disconnect(&self) -> Result<()>;

    /// Fetch the current normalized printer status.
    async fn status(&self) -> Result<PrinterStatus>;

    /// Pause the active print job.
    async fn pause(&self) -> Result<()>;

    /// Resume a paused print job.
    async fn resume(&self) -> Result<()>;

    /// Cancel/stop the active print job.
    async fn cancel(&self) -> Result<()>;

    /// Set nozzle target temperature in Celsius (`extruder_index` is 0-based).
    async fn set_nozzle_temp(&self, extruder_index: usize, temp_c: f32) -> Result<()>;

    /// Set heated bed target temperature in Celsius.
    async fn set_bed_temp(&self, temp_c: f32) -> Result<()>;

    /// Set chamber target temperature in Celsius (if supported).
    async fn set_chamber_temp(&self, temp_c: f32) -> Result<()>;

    /// Set a fan speed in percent (`0..=100`).
    async fn set_fan_speed(&self, target: FanTarget, percent: u8) -> Result<()>;

    /// Toggle chamber/work illumination light.
    async fn set_light(&self, on: bool) -> Result<()>;

    /// Home specified axes (empty slice homes all axes).
    async fn home(&self, axes: &[Axis]) -> Result<()>;

    /// Relative jog along a single axis in millimeters at `feedrate_mm_per_min`.
    async fn jog(&self, axis: Axis, distance_mm: f32, feedrate_mm_per_min: f32) -> Result<()>;

    /// Send one or more raw G-code lines.
    async fn send_gcode(&self, gcode: &str) -> Result<String>;

    /// List printable files stored on the printer.
    async fn list_files(&self) -> Result<Vec<FileEntry>>;

    /// Upload a file (`.gcode` / `.gx` / `.3mf`) to printer storage.
    async fn upload_file(
        &self,
        filename: &str,
        data: &[u8],
        options: &PrintOptions,
    ) -> Result<()>;

    /// Start printing an already uploaded file.
    async fn start_print(&self, filename: &str, options: &PrintOptions) -> Result<()>;

    /// Fetch the preview thumbnail image bytes for a stored file.
    async fn fetch_thumbnail(&self, filename: &str) -> Result<Vec<u8>>;

    /// Query multi-material system status (AMS / AMS Lite / AMS 2 Pro / AD5X IFS).
    async fn material_status(&self) -> Result<Option<MaterialSystemStatus>>;
}

/// Unified asynchronous camera stream interface.
#[async_trait]
pub trait CameraClient: Send + Sync {
    /// Read the next JPEG frame from the live stream.
    async fn next_frame(&mut self) -> Result<CameraFrame>;

    /// Fetch a single JPEG snapshot.
    async fn snapshot(&mut self) -> Result<CameraFrame> {
        self.next_frame().await
    }
}
