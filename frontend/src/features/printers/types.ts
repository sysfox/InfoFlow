import type { ListMeta } from "../../types/api";

export type PrinterBrand = "flashforge" | "bambulab";
export type PrinterConnectionMode = "lan" | "cloud";

export type PrinterStateValue =
  | "idle"
  | "preparing"
  | "printing"
  | "paused"
  | "finished"
  | "cancelled"
  | "error"
  | "offline"
  | Record<string, string>;

export interface PrinterTemperature {
  current: number;
  target: number;
}

export interface PrinterFanStatus {
  part_cooling_percent?: number | null;
  aux_percent?: number | null;
  chamber_percent?: number | null;
  heatbreak_percent?: number | null;
}

export interface FilamentSlot {
  unit_id: number;
  slot_id: number;
  material?: string | null;
  color_rgba?: string | null;
  remaining_percent?: number | null;
  nozzle_temp_min?: number | null;
  nozzle_temp_max?: number | null;
  active: boolean;
  has_filament: boolean;
}

export interface MaterialSystemStatus {
  active_unit_id?: number | null;
  active_slot_id?: number | null;
  slots: FilamentSlot[];
}

export interface PrinterAlert {
  code: string;
  message?: string | null;
  url?: string | null;
}

export interface PrinterStatus {
  state: PrinterStateValue;
  nozzle_temps: PrinterTemperature[];
  bed_temp: PrinterTemperature;
  chamber_temp?: PrinterTemperature | null;
  progress_percent?: number | null;
  current_layer?: number | null;
  total_layers?: number | null;
  remaining_time_secs?: number | null;
  current_file?: string | null;
  fans: PrinterFanStatus;
  light_on?: boolean | null;
  speed_percent?: number | null;
  material_system?: MaterialSystemStatus | null;
  errors: PrinterAlert[];
}

export interface HmsDecodedAlert {
  ecode: string;
  module: string;
  severity: string;
  description?: string | null;
}

export interface PrinterCameraInfo {
  supported: boolean;
  protocol: "mjpeg_8080" | "port_6000_jpeg" | "rtsps_322" | string;
  stream_url?: string;
  rtsps_url?: string;
}

export interface ManagedPrinter {
  id: string;
  workspace_id: string;
  node_id: string;
  node_name?: string;
  node_connected: boolean;
  online?: boolean;
  brand: PrinterBrand;
  model: string;
  name: string;
  serial: string;
  ip: string;
  port: number;
  has_access_code: boolean;
  access_code_hint: string;
  connection_mode: PrinterConnectionMode;
  firmware_version: string;
  verified: boolean;
  note: string;
  tags: string[];
  extra: Record<string, unknown>;
  last_state: string;
  last_status?: PrinterStatus | null;
  last_seen_at?: string | null;
  created_by?: string | null;
  created_at: string;
  updated_at: string;
}

export interface PrinterFleetSummary {
  total_printers: number;
  flashforge_count: number;
  bambulab_count: number;
  printing_count: number;
  paused_count: number;
  error_count: number;
  online_node_count: number;
  online_printer_count?: number;
}

export interface PrintersListResponse {
  data: ManagedPrinter[];
  summary: PrinterFleetSummary;
  meta: ListMeta;
}

export interface DiscoveredPrinter {
  brand: string;
  model?: string | null;
  name?: string | null;
  serial?: string | null;
  ip: string;
  port: number;
  protocol_version?: string | null;
  extra?: Record<string, string>;
}

export interface PrinterStatusResponse {
  status: PrinterStatus;
  camera_info: PrinterCameraInfo;
  hms_decoded: HmsDecodedAlert[];
  raw?: Record<string, unknown>;
}

export interface PrinterFileEntry {
  name: string;
  path: string;
  size_bytes?: number | null;
  modified?: string | null;
}

export interface PrintOptions {
  bed_leveling: boolean;
  flow_calibration: boolean;
  vibration_calibration: boolean;
  first_layer_inspection: boolean;
  timelapse: boolean;
  use_material_system: boolean;
  material_mapping: number[];
  start_immediately: boolean;
}

export interface MaterialMapping {
  toolId: number;
  slotId: number;
  materialName: string;
  toolMaterialColor: string;
  slotMaterialColor: string;
}

export interface AmsMapping2Entry {
  ams_id: number;
  slot_id: number;
}

export interface ThreeMfMetadata {
  plates: string[];
  md5_hex: string;
  thumbnail_png_b64?: string | null;
  object_ids: Array<{ id: number; name: string }>;
}

export interface PrinterUploadResult {
  uploaded?: boolean;
  filename: string;
  size_bytes: number;
  started?: boolean;
  threemf?: ThreeMfMetadata | null;
}

export interface CreatePrinterInput {
  node_id: string;
  brand: PrinterBrand;
  model?: string;
  name?: string;
  serial?: string;
  ip: string;
  port?: number;
  tcp_port?: number;
  access_code?: string;
  connection_mode?: PrinterConnectionMode;
  verify?: boolean;
  note?: string;
  tags?: string[];
  extra?: Record<string, unknown>;
  timeout_sec?: number;
}

export interface UpdatePrinterInput {
  node_id?: string;
  model?: string;
  name?: string;
  serial?: string;
  ip?: string;
  port?: number;
  access_code?: string;
  note?: string;
  tags?: string[];
  extra?: Record<string, unknown>;
}

export interface BambuCloudDevice {
  dev_id: string;
  name?: string;
  online?: boolean;
  dev_model_name?: string;
  dev_access_code?: string;
}

export interface PrintTaskRecord {
  task_id: string;
  title?: string;
  device_id?: string;
  status?: string;
  cover_url?: string;
  cost_time_secs?: number;
  weight_grams?: number;
  start_time?: string;
}

export interface TimelapseEntry {
  name: string;
  path?: string;
  size_bytes?: number;
  url?: string;
  thumbnail_url?: string;
  created_at?: string;
}
