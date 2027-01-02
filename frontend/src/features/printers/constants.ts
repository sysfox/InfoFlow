import type { ManagedPrinter, PrinterBrand, PrinterStateValue, PrintOptions } from "./types";

export interface FlashForgeModelSpec {
  id: string;
  label: string;
  supportsHttp8898: boolean;
  supportsTcp8899: boolean;
  supportsIfs: boolean;
  supportsFiltration: boolean;
  supportsDualExtruder: boolean;
}

export interface BambuModelSpec {
  id: string;
  code: string;
  label: string;
  cameraProtocol: "port_6000_jpeg" | "rtsps_322";
  isDeltaMqtt: boolean;
  supportsDualExtruder: boolean;
  supportsChamberHeater: boolean;
}

export const FLASHFORGE_MODELS: FlashForgeModelSpec[] = [
  { id: "Adventurer3", label: "Adventurer 3", supportsHttp8898: false, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Adventurer4", label: "Adventurer 4", supportsHttp8898: false, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Guider2s", label: "Guider 2s", supportsHttp8898: false, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Guider3Ultra", label: "Guider 3 Ultra", supportsHttp8898: false, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: true },
  { id: "Adventurer5M", label: "Adventurer 5M", supportsHttp8898: true, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Adventurer5MPro", label: "Adventurer 5M Pro", supportsHttp8898: true, supportsTcp8899: true, supportsIfs: false, supportsFiltration: true, supportsDualExtruder: false },
  { id: "AdventurerA5", label: "Adventurer A5", supportsHttp8898: true, supportsTcp8899: true, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Ad5x", label: "AD5X (IFS 4-Color)", supportsHttp8898: true, supportsTcp8899: true, supportsIfs: true, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Creator5", label: "Creator 5", supportsHttp8898: true, supportsTcp8899: false, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: true },
  { id: "Creator5Pro", label: "Creator 5 Pro", supportsHttp8898: true, supportsTcp8899: false, supportsIfs: false, supportsFiltration: true, supportsDualExtruder: true },
  { id: "Guider4", label: "Guider 4", supportsHttp8898: true, supportsTcp8899: false, supportsIfs: false, supportsFiltration: false, supportsDualExtruder: false },
  { id: "Guider4Pro", label: "Guider 4 Pro", supportsHttp8898: true, supportsTcp8899: false, supportsIfs: false, supportsFiltration: true, supportsDualExtruder: false },
];

export const BAMBU_MODELS: BambuModelSpec[] = [
  { id: "X1", code: "BL-P002", label: "X1", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "X1C", code: "BL-P001", label: "X1 Carbon", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "X1E", code: "C13", label: "X1E", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: true },
  { id: "P1P", code: "C11", label: "P1P", cameraProtocol: "port_6000_jpeg", isDeltaMqtt: true, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "P1S", code: "C12", label: "P1S", cameraProtocol: "port_6000_jpeg", isDeltaMqtt: true, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "A1Mini", code: "N1", label: "A1 mini", cameraProtocol: "port_6000_jpeg", isDeltaMqtt: true, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "A1", code: "N2S", label: "A1", cameraProtocol: "port_6000_jpeg", isDeltaMqtt: true, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "H2D", code: "O1D", label: "H2D", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: true, supportsChamberHeater: true },
  { id: "H2DPro", code: "O1E", label: "H2D Pro", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: true, supportsChamberHeater: true },
  { id: "H2S", code: "O1S", label: "H2S", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: true },
  { id: "H2C", code: "O1C", label: "H2C", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: true },
  { id: "P2S", code: "N7", label: "P2S", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: false, supportsChamberHeater: false },
  { id: "X2D", code: "X2D", label: "X2D", cameraProtocol: "rtsps_322", isDeltaMqtt: false, supportsDualExtruder: true, supportsChamberHeater: false },
];

export const TEMP_PRESETS = [
  { id: "pla", label: "PLA", nozzle: 220, bed: 60, chamber: 0 },
  { id: "petg", label: "PETG", nozzle: 245, bed: 75, chamber: 0 },
  { id: "abs", label: "ABS", nozzle: 265, bed: 100, chamber: 45 },
  { id: "cooldown", label: "OFF", nozzle: 0, bed: 0, chamber: 0 },
] as const;

export const BAMBU_SPEED_LEVELS = [
  { level: 1, key: "silent", pct: 50 },
  { level: 2, key: "standard", pct: 100 },
  { level: 3, key: "sport", pct: 124 },
  { level: 4, key: "ludicrous", pct: 166 },
] as const;

export const XCAM_MODULES = [
  { id: "printing_monitor", key: "spaghetti" },
  { id: "buildplate_marker_detector", key: "buildplateMarker" },
  { id: "first_layer_inspector", key: "firstLayer" },
  { id: "pileup_detector", key: "pileup" },
  { id: "purgechutepileup_detector", key: "purgeChute" },
  { id: "airprint_detector", key: "airprint" },
  { id: "nozzleclumping_detector", key: "nozzleClumping" },
] as const;

export const CALIBRATION_FLAGS = [
  { bit: 1 << 0, key: "motorNoise" },
  { bit: 1 << 1, key: "vibration" },
  { bit: 1 << 2, key: "bedLeveling" },
  { bit: 1 << 3, key: "lidar" },
  { bit: 1 << 4, key: "flowDynamics" },
] as const;

// Matches backend `allowedFFCloudBaseURLs` and Rust agent `ALLOWED_CLOUD_BASE_URLS`
// (verified from FlashNetwork.dll). Other FlashForge domains (flash3dcloud/voxelshare)
// are not verified for the /oauth/token + /api/v2/external/truck/device API surface.
export const FLASHFORGE_CLOUD_ENDPOINTS = [
  { label: "FDM Cloud (Global)", url: "https://api.fdmcloud.flashforge.com" },
] as const;

export const DEFAULT_PRINT_OPTIONS: PrintOptions = {
  bed_leveling: true,
  flow_calibration: false,
  vibration_calibration: false,
  first_layer_inspection: false,
  timelapse: false,
  use_material_system: false,
  material_mapping: [],
  start_immediately: false,
};

export function findFlashForgeModel(id?: string | null): FlashForgeModelSpec | undefined {
  if (!id) return undefined;
  const norm = id.toLowerCase().replace(/[\s_-]/g, "");
  return FLASHFORGE_MODELS.find((m) => m.id.toLowerCase() === norm || m.label.toLowerCase().replace(/[\s_-]/g, "") === norm);
}

export function findBambuModel(id?: string | null): BambuModelSpec | undefined {
  if (!id) return undefined;
  const norm = id.toLowerCase().replace(/[\s_-]/g, "");
  return BAMBU_MODELS.find(
    (m) => m.id.toLowerCase() === norm || m.code.toLowerCase().replace(/[\s_-]/g, "") === norm
  );
}

export function normalizePrinterState(state: PrinterStateValue | string | undefined | null): string {
  if (!state) return "offline";
  if (typeof state === "string") return state.toLowerCase();
  if (typeof state === "object" && "unknown" in state) {
    return String(state.unknown || "unknown").toLowerCase();
  }
  return "unknown";
}

export function stateBadgeVariant(state: string): "success" | "warning" | "danger" | "neutral" | "accent" {
  switch (state.toLowerCase()) {
    case "printing":
      return "accent";
    case "preparing":
    case "paused":
      return "warning";
    case "finished":
      return "success";
    case "cancelled":
      return "neutral";
    case "error":
      return "danger";
    default:
      return "neutral";
  }
}

export function formatPrinterDuration(secs?: number | null): string {
  if (secs === undefined || secs === null || secs <= 0) return "-";
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m`;
  return `${Math.round(secs)}s`;
}

export function normalizeHexColor(raw?: string | null): string {
  if (!raw) return "#888888";
  const clean = raw.replace(/^#/, "");
  if (clean.length === 8) return `#${clean.slice(0, 6)}`;
  if (clean.length === 6 || clean.length === 3) return `#${clean}`;
  return "#888888";
}

export function isPrinterOnline(
  printer: Pick<ManagedPrinter, "node_connected" | "online" | "last_state">
): boolean {
  if (!printer.node_connected) return false;
  if (typeof printer.online === "boolean") return printer.online;
  const state = normalizePrinterState(printer.last_state);
  return state !== "offline" && state !== "";
}

export function brandLabel(brand: PrinterBrand | string): string {
  return brand === "bambulab" ? "Bambu Lab" : "FlashForge";
}
