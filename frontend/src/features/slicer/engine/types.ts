export type SlicerBrand = "bambulab" | "flashforge" | "generic";
export type BedPlateType = "textured_pei" | "smooth_pei" | "cool_plate" | "engineering";
export type InfillPattern = "grid" | "rectilinear" | "gyroid" | "honeycomb" | "lightning";
export type SupportType = "normal" | "tree";
export type AdhesionType = "none" | "skirt" | "brim" | "raft";
export type SeamPosition = "aligned" | "back" | "nearest" | "random";
export type WallOrder = "inner_first" | "outer_first";
export type PreviewColorMode = "line_type" | "filament" | "speed";
export type TransformMode = "translate" | "rotate" | "scale" | "lay_on_face";

export const TOOLPATH_LINE_TYPES = [
  "outer_wall",
  "inner_wall",
  "infill",
  "top_solid",
  "bottom_solid",
  "support",
  "support_interface",
  "brim",
  "skirt",
  "raft",
  "wipe_tower",
  "travel",
] as const;

export type ToolpathLineType = (typeof TOOLPATH_LINE_TYPES)[number];

export const LINE_TYPE_TO_ID: Record<ToolpathLineType, number> = {
  outer_wall: 0,
  inner_wall: 1,
  infill: 2,
  top_solid: 3,
  bottom_solid: 4,
  support: 5,
  support_interface: 6,
  brim: 7,
  skirt: 8,
  raft: 9,
  wipe_tower: 10,
  travel: 11,
};

export const LINE_TYPE_COLORS: Record<ToolpathLineType, string> = {
  outer_wall: "#ff6b35",
  inner_wall: "#f59e0b",
  infill: "#dc2626",
  top_solid: "#ef4444",
  bottom_solid: "#eab308",
  support: "#10b981",
  support_interface: "#06b6d4",
  brim: "#84cc16",
  skirt: "#22c55e",
  raft: "#a855f7",
  wipe_tower: "#ec4899",
  travel: "#60a5fa",
};

export const LINE_TYPE_GCODE_LABELS: Record<ToolpathLineType, string> = {
  outer_wall: "Outer wall",
  inner_wall: "Inner wall",
  infill: "Sparse infill",
  top_solid: "Top surface",
  bottom_solid: "Bottom surface",
  support: "Support",
  support_interface: "Support interface",
  brim: "Brim",
  skirt: "Skirt",
  raft: "Raft",
  wipe_tower: "Prime tower",
  travel: "Travel",
};

export interface PrinterProfile {
  id: string;
  brand: SlicerBrand;
  modelId: string;
  modelCode: string;
  name: string;
  bedWidth: number;
  bedDepth: number;
  bedHeight: number;
  nozzleDiameter: number;
  maxNozzleTemp: number;
  maxBedTemp: number;
  supportsAms: boolean;
  supportsIfs: boolean;
  supportsDualExtruder: boolean;
  outputFormat: "gcode.3mf" | "gcode";
  startGcode: string;
  endGcode: string;
  layerChangeGcode: string;
  toolChangeGcode: string;
  gcodeFlavor?: "marlin" | "marlin2" | "klipper";
  origin?: "center" | "bottom-left";
  hasChamberHeater?: boolean;
  hasAuxFan?: boolean;
  bedExcludeArea?: { x0: number; y0: number; x1: number; y1: number };
  defaultAccelLimitMmS2?: number;
  maxTravelAccelMmS2?: number;
  maxSpeedXYMmS?: number;
  maxVolumetricSpeedMm3S?: number;
  thumbnailSpec?: { width: number; height: number; format: "PNG" }[];
  supportsExcludeObject?: boolean;
  arcFittingDefault?: boolean;
  nozzleVolumeMm3?: number;
  texturedPeiZOffsetMm?: number;
  supportsPressureAdvance?: boolean;
  extruderCount?: number;
}

export type FilamentCategory =
  | "pla"
  | "petg"
  | "abs_asa"
  | "flexible"
  | "engineering"
  | "support";

export interface FilamentProfile {
  id: string;
  profileId?: string;
  category?: FilamentCategory;
  name: string;
  material: string;
  color: string;
  nozzleTemp: number;
  nozzleTempFirstLayer: number;
  bedTemp: number;
  bedTempFirstLayer: number;
  chamberTemp: number;
  densityGcm3: number;
  diameterMm: number;
  flowRatio: number;
  costPerKg: number;
  fanMinPct: number;
  fanMaxPct: number;
  retractionMm: number;
  retractionSpeedMmS: number;
  maxVolumetricSpeedMm3S?: number;
  pressureAdvance?: number;
  overhangFanSpeedPct?: number;
  overhangFanThresholdPct?: number;
  closeFanFirstLayers?: number;
  minLayerTimeS?: number;
  slowDownMinSpeedMmS?: number;
  auxFanSpeedPct?: number;
}

export interface ProcessQualitySettings {
  layerHeight: number;
  firstLayerHeight: number;
  lineWidth: number;
  outerWallLineWidth: number;
  seamPosition: SeamPosition;
}

export interface ProcessStrengthSettings {
  wallLoops: number;
  topShellLayers: number;
  bottomShellLayers: number;
  infillDensityPct: number;
  infillPattern: InfillPattern;
  wallOrder: WallOrder;
}

export interface ProcessSpeedSettings {
  outerWallMmS: number;
  innerWallMmS: number;
  infillMmS: number;
  topBottomMmS: number;
  supportMmS: number;
  firstLayerMmS: number;
  travelMmS: number;
  defaultAccelMmS2: number;
}

export interface ProcessSupportSettings {
  enabled: boolean;
  type: SupportType;
  overhangAngleDeg: number;
  zGapMm: number;
  xyGapMm: number;
  densityPct: number;
  interfaceLayers: number;
}

export interface ProcessOtherSettings {
  adhesion: AdhesionType;
  brimWidthMm: number;
  skirtLoops: number;
  skirtDistanceMm: number;
  raftLayers: number;
  zHopMm: number;
  wipeTowerEnabled: boolean;
  wipeTowerWidthMm: number;
  flushVolumeMm3: number;
}

export interface ProcessProfile {
  id: string;
  name: string;
  quality: ProcessQualitySettings;
  strength: ProcessStrengthSettings;
  speed: ProcessSpeedSettings;
  support: ProcessSupportSettings;
  others: ProcessOtherSettings;
  // Role-based line widths (mm)
  initialLayerLineWidth?: number;
  innerWallLineWidth?: number;
  sparseInfillLineWidth?: number;
  topSurfaceLineWidth?: number;
  internalSolidInfillLineWidth?: number;
  supportLineWidth?: number;
  // Extended speeds, bridging & overhangs
  initialLayerInfillSpeedMmS?: number;
  bridgeSpeedMmS?: number;
  bridgeFlowRatio?: number;
  overhangSpeedsMmS?: [number, number, number, number];
  enableOverhangSpeed?: boolean;
  // Compensation & retraction/wipe
  elephantFootCompMm?: number;
  wipeOnRetract?: boolean;
  wipeDistanceMm?: number;
  // Per-role accelerations (mm/s²)
  outerWallAccelMmS2?: number;
  topSurfaceAccelMmS2?: number;
  initialLayerAccelMmS2?: number;
  travelAccelMmS2?: number;
  // Motion / firmware output flags
  enableArcFitting?: boolean;
  arcResolutionMm?: number;
  useRelativeE?: boolean;
  scarfSeam?: boolean;
  excludeObject?: boolean;
}

export interface BBox3D {
  min: [number, number, number];
  max: [number, number, number];
  size: [number, number, number];
}

export interface ParsedMeshPart {
  name: string;
  color?: string;
  /** Interleaved triangle vertices [x1,y1,z1, x2,y2,z2, x3,y3,z3, ...] in Z-up mm, XY centered at 0, minZ = 0. */
  triangles: Float32Array;
  /** Flat face normals aligned with triangles (same length). */
  normals: Float32Array;
  bbox: BBox3D;
  triangleCount: number;
}

export interface SceneObject extends ParsedMeshPart {
  id: string;
  objectNumericId: number;
  plateIndex: number;
  filamentSlot: number;
  visible: boolean;
  /** Position in bed coordinates (mm), where bed center is (0, 0) and bed surface is Z = 0. */
  position: [number, number, number];
  /** Euler rotation in radians [rx, ry, rz] (XYZ order). */
  rotation: [number, number, number];
  scale: [number, number, number];
  mirror: [boolean, boolean, boolean];
  sourceFilename?: string;
}

export interface SerializedSceneObject {
  id: string;
  objectNumericId: number;
  name: string;
  plateIndex: number;
  filamentSlot: number;
  visible: boolean;
  position: [number, number, number];
  rotation: [number, number, number];
  scale: [number, number, number];
  mirror: [boolean, boolean, boolean];
  triangles: Float32Array;
  normals: Float32Array;
}

export interface FilamentUsageStat {
  slot: number;
  name: string;
  material: string;
  color: string;
  lengthMm: number;
  weightG: number;
}

export interface PlateSliceStats {
  layerCount: number;
  estimatedSeconds: number;
  filamentLengthMm: number;
  filamentWeightG: number;
  filamentCost: number;
  perFilament: FilamentUsageStat[];
  segmentCount: number;
  warnings: string[];
}

export interface PlatePreviewBuffers {
  /** 6 floats per segment: [x1, y1, z1, x2, y2, z2]. Bed coordinates: X in [0..bedW], Y in [0..bedD], Z >= 0. */
  positions: Float32Array;
  /** 1 byte per segment indexing into TOOLPATH_LINE_TYPES. */
  lineTypes: Uint8Array;
  /** 1 byte per segment indicating filament slot index. */
  filamentSlots: Uint8Array;
  /** 1 float per segment (mm/s). */
  speeds: Float32Array;
  /** Length = layerCount + 1. layerOffsets[i]..layerOffsets[i+1] are segment indices for layer i. */
  layerOffsets: Uint32Array;
  /** Length = layerCount. Z height in mm for each layer. */
  layerZ: Float32Array;
  /** Optional per-layer heights (mm) for deferred G-code generation without intermediate JS objects. */
  layerHeights?: Float32Array;
  /** Optional index into PlateSliceOutput.objectsMeta (-1 = no object) for deferred G-code generation. */
  objectIndices?: Int16Array;
}

export interface PlateObjectMeta {
  id: number;
  name: string;
  bbox: [number, number, number, number];
}

export interface PlateSliceOutput {
  plateIndex: number;
  gcode: string;
  stats: PlateSliceStats;
  preview: PlatePreviewBuffers;
  objectsMeta: PlateObjectMeta[];
  bedWidth: number;
  bedDepth: number;
  bedPlateType?: BedPlateType;
  rawArchive?: Uint8Array;
}

export interface SlicePlateInput {
  plateIndex: number;
  objects: SerializedSceneObject[];
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  bedPlateType?: BedPlateType;
  thumbnailPng?: Uint8Array;
  /** When true, skips G-code string formatting during slicing (generated on demand during export/send). */
  skipGcode?: boolean;
}

export interface SliceProgress {
  plateIndex: number;
  stage: "prepare" | "layers" | "support" | "gcode" | "pack";
  current: number;
  total: number;
}

export type StepImportStage = "reading" | "loading_kernel" | "tessellating" | "building";

export interface StepImportProgress {
  filename: string;
  stage: StepImportStage;
  percent: number;
  fileIndex: number;
  fileCount: number;
}

export interface SlicerPresetDTO {
  id: string;
  workspace_id: string;
  kind: "printer" | "filament" | "process";
  brand: string;
  name: string;
  base_id: string;
  settings: Record<string, unknown>;
  is_default: boolean;
  created_by?: string;
  created_at: string;
  updated_at: string;
}

export interface SlicerWorkerDTO {
  id: string;
  workspace_id: string;
  name: string;
  mode: "remote_proxy" | "browser_direct";
  endpoint_url: string;
  has_auth_token: boolean;
  auth_token_hint: string;
  is_default: boolean;
  enabled: boolean;
  last_status: string;
  last_version: string;
  last_checked_at?: string;
  created_by?: string;
  created_at: string;
  updated_at: string;
}

export interface SlicerWorkerHealthResponse {
  ok: boolean;
  engine: string;
  version: string;
  status: string;
  checked_at: string;
  error?: string;
}

export interface ComputeSlicerNodeDTO {
  id: string;
  name: string;
  display_name: string;
  status: string;
  connected: boolean;
  os_name: string;
  arch: string;
  platform: string;
  paused: boolean;
  host_allow_slicer: boolean;
  slicer_available: boolean;
  slicer_engine: string;
  slicer_version: string;
}
