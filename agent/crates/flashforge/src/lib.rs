pub mod camera;
pub mod client;
pub mod cloud;
pub mod discovery;
pub mod http_api;
pub mod legacy_tcp;
pub mod models;
pub mod pairing;

pub use camera::MjpegCameraClient;
pub use client::FlashForgeClient;
pub use cloud::{
    CloudMqttConfig, FlashForgeCloudClient, OAuthToken, FDM_CLOUD_BASE, FLASH3D_CLOUD_BASE,
    VOXELSHARE_CN_BASE, VOXELSHARE_GLOBAL_BASE,
};
pub use discovery::{build_discovery_packet, discover_printers, parse_discovery_response};
pub use http_api::HttpApiClient;
pub use legacy_tcp::{build_upload_packet, LegacyTcpClient};
pub use models::{
    FlashForgeModel, GcodeListResponse, MaterialMapping, MatlStationInfo, PrinterDetail,
    ProductInfo, SlotInfo,
};
pub use pairing::{add_printer_by_check_code, add_printer_by_check_code_with_ports, infer_model};
