import type { FilamentCategory, FilamentProfile, PrinterProfile, ProcessProfile } from "./types";

function buildBambuStartGcode(opts: {
  bedWidth: number;
  bedDepth: number;
  hasAuxFan: boolean;
  hasChamberHeater: boolean;
  hasExcludeCorner: boolean;
  texturedPeiZOffsetMm: number;
}): string {
  const purgeStartX = opts.hasExcludeCorner ? 22 : 10;
  const purgeEndX = Math.min(opts.bedWidth - 15, purgeStartX + 110);
  const purgeY = 3;
  const lines = [
    "; InfoFlow Web Slicer - Bambu Lab Start Sequence",
    "M412 S1 ; filament runout detection",
    "M975 S1 ; vibration suppression",
    "M140 S{first_layer_bed_temp}",
    "M104 S{first_layer_nozzle_temp}",
    ...(opts.hasAuxFan ? ["M106 P2 S0 ; aux fan off for first layer"] : []),
    ...(opts.hasChamberHeater ? ["M106 P3 S0 ; chamber exhaust fan off for first layer"] : []),
    "G90",
    "G28",
    "M190 S{first_layer_bed_temp}",
    "M109 S{first_layer_nozzle_temp}",
    `G29.1 Z${opts.texturedPeiZOffsetMm.toFixed(2)} ; textured PEI Z trim`,
    "G92 E0",
    "G1 Z0.28 F3000",
    `G1 X${purgeStartX} Y${purgeY} F6000`,
    `G1 X${purgeEndX} Y${purgeY} E10 F1200`,
    "G92 E0",
  ];
  return lines.join("\n");
}

function buildBambuEndGcode(opts: {
  bedWidth: number;
  bedDepth: number;
  hasAuxFan: boolean;
  hasChamberHeater: boolean;
}): string {
  const parkX = Math.round(opts.bedWidth * 0.5);
  const parkY = Math.max(10, opts.bedDepth - 12);
  const lines = [
    "; InfoFlow Web Slicer - Bambu Lab End Sequence",
    "M400",
    "M104 S0",
    "M140 S0",
    "M106 S0",
    ...(opts.hasAuxFan ? ["M106 P2 S0"] : []),
    ...(opts.hasChamberHeater ? ["M106 P3 S0"] : []),
    "G91",
    "G1 E-1.5 F1800",
    "G1 Z5 F1200",
    "G90",
    `G1 X${parkX} Y${parkY} F6000`,
    "M17 X0.4 Y0.4 Z0.4 ; reduce motor holding current",
    "M84",
  ];
  return lines.join("\n");
}

const BAMBU_LAYER_CHANGE_GCODE = "M73 L{layer}\nM991 S0 P{layer_num}";

const BAMBU_TOOL_CHANGE_GCODE = `; Bambu Lab filament change (safe cut/retract sequence)
; M620 S{next_extruder}A
G91
G1 E-2 F2100
G1 Z0.6 F1800
G90
T{next_extruder}
; M621 S{next_extruder}A
G92 E0
G1 E2 F1800`;

function buildFlashforgeKlipperStartGcode(opts: {
  bedWidth: number;
  bedDepth: number;
  origin: "center" | "bottom-left";
  defaultAccelMmS2: number;
}): string {
  const purgeX0 = opts.origin === "center" ? Math.round(-opts.bedWidth / 2 + 15) : 15;
  const purgeX1 =
    opts.origin === "center"
      ? Math.min(Math.round(opts.bedWidth / 2 - 15), purgeX0 + 100)
      : Math.min(opts.bedWidth - 15, purgeX0 + 100);
  const purgeY = opts.origin === "center" ? Math.round(-opts.bedDepth / 2 + 5) : 5;
  return [
    "; InfoFlow Web Slicer - FlashForge Klipper Start Sequence",
    "M140 S{first_layer_bed_temp}",
    "M104 S{first_layer_nozzle_temp}",
    `SET_VELOCITY_LIMIT ACCEL=${opts.defaultAccelMmS2}`,
    "G90",
    "G28",
    "M190 S{first_layer_bed_temp}",
    "M109 S{first_layer_nozzle_temp}",
    "G92 E0",
    "G1 Z0.3 F1800",
    `G1 X${purgeX0} Y${purgeY} F6000`,
    `G1 X${purgeX1} Y${purgeY} E10 F1200`,
    "G92 E0",
  ].join("\n");
}

function buildFlashforgeKlipperEndGcode(opts: {
  bedWidth: number;
  bedDepth: number;
  origin: "center" | "bottom-left";
}): string {
  const parkX = opts.origin === "center" ? 0 : Math.round(opts.bedWidth * 0.5);
  const parkY =
    opts.origin === "center"
      ? Math.max(0, Math.round(opts.bedDepth / 2 - 15))
      : Math.max(10, opts.bedDepth - 15);
  return [
    "; InfoFlow Web Slicer - FlashForge Klipper End Sequence",
    "M104 S0",
    "M140 S0",
    "M106 S0",
    "G91",
    "G1 E-2 F1800",
    "G1 Z5 F1200",
    "G90",
    `G1 X${parkX} Y${parkY} F6000`,
    "; PAUSE/M25 compatible finish",
    "M84",
  ].join("\n");
}

const FLASHFORGE_KLIPPER_LAYER_CHANGE_GCODE =
  ";BEFORE_LAYER_CHANGE\n;{layer_z}\n;AFTER_LAYER_CHANGE\n;{layer_z}";

function buildFlashforgeLegacyStartGcode(bedWidth: number, bedDepth: number): string {
  const x0 = Math.round(-bedWidth / 2 + 10);
  const x1 = Math.min(Math.round(bedWidth / 2 - 10), x0 + 80);
  const y0 = Math.round(-bedDepth / 2 + 5);
  return [
    "; InfoFlow Web Slicer - FlashForge Legacy Marlin Start Sequence",
    "M140 S{first_layer_bed_temp}",
    "M104 S{first_layer_nozzle_temp}",
    "G90",
    "M82",
    "G28",
    "M190 S{first_layer_bed_temp}",
    "M109 S{first_layer_nozzle_temp}",
    "G92 E0",
    "G1 Z0.3 F1200",
    `G1 X${x0} Y${y0} F3000`,
    `G1 X${x1} Y${y0} E8 F1200`,
    "G92 E0",
  ].join("\n");
}

const FLASHFORGE_LEGACY_END_GCODE = `; InfoFlow Web Slicer - FlashForge Legacy Marlin End Sequence
M104 S0
M140 S0
M106 S0
G91
G1 E-2 F1800
G1 Z5 F1200
G90
G28 X Y
M84`;

const GENERIC_TOOL_CHANGE = `G91
G1 E-2 F2100
G1 Z0.6 F1800
G90
T{next_extruder}
G92 E0
G1 E2 F1800`;

const BAMBU_THUMBNAIL_SPEC: { width: number; height: number; format: "PNG" }[] = [
  { width: 256, height: 256, format: "PNG" },
  { width: 128, height: 128, format: "PNG" },
];

const FF_KLIPPER_THUMBNAIL_SPEC: { width: number; height: number; format: "PNG" }[] = [
  { width: 140, height: 110, format: "PNG" },
];

const FF_AD3_THUMBNAIL_SPEC: { width: number; height: number; format: "PNG" }[] = [
  { width: 80, height: 60, format: "PNG" },
];

function bambu(
  id: string,
  modelCode: string,
  name: string,
  bedWidth: number,
  bedDepth: number,
  bedHeight: number,
  opts?: {
    dual?: boolean;
    maxNozzleTemp?: number;
    maxBedTemp?: number;
    hasChamberHeater?: boolean;
    hasAuxFan?: boolean;
    bedExcludeArea?: { x0: number; y0: number; x1: number; y1: number };
    texturedPeiZOffsetMm?: number;
    defaultAccelLimitMmS2?: number;
    maxTravelAccelMmS2?: number;
    maxSpeedXYMmS?: number;
    maxVolumetricSpeedMm3S?: number;
    nozzleVolumeMm3?: number;
    arcFittingDefault?: boolean;
  }
): PrinterProfile {
  const hasAuxFan = opts?.hasAuxFan ?? true;
  const hasChamberHeater = opts?.hasChamberHeater ?? false;
  const texturedPeiZOffsetMm = opts?.texturedPeiZOffsetMm ?? -0.02;
  return {
    id: `bambu_${id.toLowerCase()}`,
    brand: "bambulab",
    modelId: id,
    modelCode,
    name: `Bambu Lab ${name}`,
    bedWidth,
    bedDepth,
    bedHeight,
    nozzleDiameter: 0.4,
    maxNozzleTemp: opts?.maxNozzleTemp ?? 300,
    maxBedTemp: opts?.maxBedTemp ?? 120,
    supportsAms: true,
    supportsIfs: false,
    supportsDualExtruder: Boolean(opts?.dual),
    outputFormat: "gcode.3mf",
    startGcode: buildBambuStartGcode({
      bedWidth,
      bedDepth,
      hasAuxFan,
      hasChamberHeater,
      hasExcludeCorner: Boolean(opts?.bedExcludeArea),
      texturedPeiZOffsetMm,
    }),
    endGcode: buildBambuEndGcode({
      bedWidth,
      bedDepth,
      hasAuxFan,
      hasChamberHeater,
    }),
    layerChangeGcode: BAMBU_LAYER_CHANGE_GCODE,
    toolChangeGcode: BAMBU_TOOL_CHANGE_GCODE,
    gcodeFlavor: "marlin",
    origin: "bottom-left",
    hasChamberHeater,
    hasAuxFan,
    bedExcludeArea: opts?.bedExcludeArea,
    defaultAccelLimitMmS2: opts?.defaultAccelLimitMmS2 ?? 10000,
    maxTravelAccelMmS2: opts?.maxTravelAccelMmS2 ?? 9000,
    maxSpeedXYMmS: opts?.maxSpeedXYMmS ?? 500,
    maxVolumetricSpeedMm3S: opts?.maxVolumetricSpeedMm3S ?? 29,
    thumbnailSpec: BAMBU_THUMBNAIL_SPEC,
    supportsExcludeObject: true,
    arcFittingDefault: opts?.arcFittingDefault ?? true,
    nozzleVolumeMm3: opts?.nozzleVolumeMm3 ?? 107,
    texturedPeiZOffsetMm,
    supportsPressureAdvance: true,
    extruderCount: opts?.dual ? 2 : 1,
  };
}

function flashforge(
  id: string,
  name: string,
  bedWidth: number,
  bedDepth: number,
  bedHeight: number,
  opts?: {
    ifs?: boolean;
    dual?: boolean;
    extruderCount?: number;
    legacy?: boolean;
    outputFormat?: "gcode.3mf" | "gcode";
    gcodeFlavor?: "marlin" | "klipper";
    origin?: "center" | "bottom-left";
    hasChamberHeater?: boolean;
    hasAuxFan?: boolean;
    defaultAccelLimitMmS2?: number;
    maxTravelAccelMmS2?: number;
    maxSpeedXYMmS?: number;
    maxVolumetricSpeedMm3S?: number;
    thumbnailSpec?: { width: number; height: number; format: "PNG" }[];
    supportsExcludeObject?: boolean;
    supportsPressureAdvance?: boolean;
    maxNozzleTemp?: number;
    maxBedTemp?: number;
  }
): PrinterProfile {
  const gcodeFlavor = opts?.gcodeFlavor ?? (opts?.legacy ? "marlin" : "klipper");
  const origin = opts?.origin ?? "center";
  const outputFormat = opts?.outputFormat ?? (opts?.legacy ? "gcode" : "gcode.3mf");
  const defaultAccelLimitMmS2 =
    opts?.defaultAccelLimitMmS2 ?? (gcodeFlavor === "klipper" ? 10000 : 500);
  const startGcode =
    gcodeFlavor === "klipper"
      ? buildFlashforgeKlipperStartGcode({
          bedWidth,
          bedDepth,
          origin,
          defaultAccelMmS2: defaultAccelLimitMmS2,
        })
      : buildFlashforgeLegacyStartGcode(bedWidth, bedDepth);
  const endGcode =
    gcodeFlavor === "klipper"
      ? buildFlashforgeKlipperEndGcode({ bedWidth, bedDepth, origin })
      : FLASHFORGE_LEGACY_END_GCODE;
  const extruderCount = opts?.extruderCount ?? (opts?.dual ? 2 : 1);
  return {
    id: `ff_${id.toLowerCase()}`,
    brand: "flashforge",
    modelId: id,
    modelCode: id,
    name: `FlashForge ${name}`,
    bedWidth,
    bedDepth,
    bedHeight,
    nozzleDiameter: 0.4,
    maxNozzleTemp: opts?.maxNozzleTemp ?? 280,
    maxBedTemp: opts?.maxBedTemp ?? 110,
    supportsAms: false,
    supportsIfs: Boolean(opts?.ifs),
    supportsDualExtruder: Boolean(opts?.dual) || extruderCount > 1,
    outputFormat,
    startGcode,
    endGcode,
    layerChangeGcode: gcodeFlavor === "klipper" ? FLASHFORGE_KLIPPER_LAYER_CHANGE_GCODE : "",
    toolChangeGcode: GENERIC_TOOL_CHANGE,
    gcodeFlavor,
    origin,
    hasChamberHeater: opts?.hasChamberHeater ?? false,
    hasAuxFan: opts?.hasAuxFan ?? false,
    defaultAccelLimitMmS2,
    maxTravelAccelMmS2: opts?.maxTravelAccelMmS2 ?? (gcodeFlavor === "klipper" ? 20000 : 500),
    maxSpeedXYMmS: opts?.maxSpeedXYMmS ?? (gcodeFlavor === "klipper" ? 600 : 150),
    maxVolumetricSpeedMm3S: opts?.maxVolumetricSpeedMm3S ?? (gcodeFlavor === "klipper" ? 25 : 12),
    thumbnailSpec: opts?.thumbnailSpec ?? (gcodeFlavor === "klipper" ? FF_KLIPPER_THUMBNAIL_SPEC : undefined),
    supportsExcludeObject: opts?.supportsExcludeObject ?? false,
    arcFittingDefault: false,
    supportsPressureAdvance: opts?.supportsPressureAdvance ?? gcodeFlavor === "klipper",
    extruderCount,
  };
}

const X1_P1_EXCLUDE_AREA = { x0: 0, y0: 0, x1: 18, y1: 28 };

export const BUILTIN_PRINTER_PROFILES: PrinterProfile[] = [
  // All 13 Bambu Lab models (matching printers/constants.ts)
  bambu("X1", "BL-P002", "X1", 256, 256, 256, {
    bedExcludeArea: X1_P1_EXCLUDE_AREA,
    texturedPeiZOffsetMm: -0.04,
    nozzleVolumeMm3: 107,
    arcFittingDefault: true,
    hasAuxFan: true,
  }),
  bambu("X1C", "BL-P001", "X1 Carbon", 256, 256, 256, {
    bedExcludeArea: X1_P1_EXCLUDE_AREA,
    texturedPeiZOffsetMm: -0.04,
    nozzleVolumeMm3: 107,
    arcFittingDefault: true,
    hasAuxFan: true,
  }),
  bambu("X1E", "C13", "X1E", 256, 256, 256, {
    maxNozzleTemp: 320,
    bedExcludeArea: X1_P1_EXCLUDE_AREA,
    texturedPeiZOffsetMm: -0.04,
    nozzleVolumeMm3: 107,
    arcFittingDefault: true,
    hasChamberHeater: true,
    hasAuxFan: true,
  }),
  bambu("P1P", "C11", "P1P", 256, 256, 256, {
    bedExcludeArea: X1_P1_EXCLUDE_AREA,
    texturedPeiZOffsetMm: -0.04,
    nozzleVolumeMm3: 107,
    arcFittingDefault: true,
    hasAuxFan: false,
  }),
  bambu("P1S", "C12", "P1S", 256, 256, 256, {
    bedExcludeArea: X1_P1_EXCLUDE_AREA,
    texturedPeiZOffsetMm: -0.04,
    nozzleVolumeMm3: 107,
    arcFittingDefault: true,
    hasAuxFan: true,
  }),
  bambu("A1Mini", "N1", "A1 mini", 180, 180, 180, {
    maxBedTemp: 80,
    texturedPeiZOffsetMm: -0.02,
    defaultAccelLimitMmS2: 6000,
    maxTravelAccelMmS2: 6000,
    maxVolumetricSpeedMm3S: 24,
    nozzleVolumeMm3: 92,
    arcFittingDefault: true,
    hasAuxFan: false,
  }),
  bambu("A1", "N2S", "A1", 256, 256, 256, {
    maxBedTemp: 100,
    texturedPeiZOffsetMm: -0.02,
    defaultAccelLimitMmS2: 6000,
    maxTravelAccelMmS2: 6000,
    maxVolumetricSpeedMm3S: 24,
    nozzleVolumeMm3: 92,
    arcFittingDefault: true,
    hasAuxFan: false,
  }),
  bambu("H2D", "O1D", "H2D", 350, 320, 325, {
    dual: true,
    maxNozzleTemp: 350,
    texturedPeiZOffsetMm: -0.02,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 40,
    nozzleVolumeMm3: 130,
    arcFittingDefault: false,
    hasChamberHeater: true,
    hasAuxFan: true,
  }),
  bambu("H2DPro", "O1E", "H2D Pro", 350, 320, 325, {
    dual: true,
    maxNozzleTemp: 350,
    texturedPeiZOffsetMm: -0.02,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 40,
    nozzleVolumeMm3: 130,
    arcFittingDefault: false,
    hasChamberHeater: true,
    hasAuxFan: true,
  }),
  bambu("H2S", "O1S", "H2S", 340, 320, 340, {
    maxNozzleTemp: 350,
    texturedPeiZOffsetMm: -0.02,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 40,
    nozzleVolumeMm3: 145,
    arcFittingDefault: false,
    hasChamberHeater: true,
    hasAuxFan: true,
  }),
  bambu("H2C", "O1C", "H2C", 340, 320, 340, {
    maxNozzleTemp: 350,
    texturedPeiZOffsetMm: -0.02,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 40,
    nozzleVolumeMm3: 145,
    arcFittingDefault: false,
    hasChamberHeater: true,
    hasAuxFan: true,
  }),
  bambu("P2S", "N7", "P2S", 256, 256, 256, {
    texturedPeiZOffsetMm: -0.02,
    maxTravelAccelMmS2: 10000,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 29,
    nozzleVolumeMm3: 110,
    arcFittingDefault: false,
    hasAuxFan: true,
  }),
  bambu("X2D", "X2D", "X2D", 256, 256, 256, {
    dual: true,
    texturedPeiZOffsetMm: -0.02,
    maxSpeedXYMmS: 1000,
    maxVolumetricSpeedMm3S: 30,
    nozzleVolumeMm3: 92,
    arcFittingDefault: false,
    hasAuxFan: true,
  }),
  // All 12 FlashForge models (matching printers/constants.ts)
  flashforge("Adventurer3", "Adventurer 3", 150, 150, 150, {
    legacy: true,
    gcodeFlavor: "marlin",
    origin: "center",
    defaultAccelLimitMmS2: 500,
    maxTravelAccelMmS2: 500,
    maxSpeedXYMmS: 150,
    thumbnailSpec: FF_AD3_THUMBNAIL_SPEC,
    supportsPressureAdvance: true,
  }),
  flashforge("Adventurer4", "Adventurer 4", 220, 200, 250, {
    legacy: true,
    gcodeFlavor: "marlin",
    origin: "center",
    defaultAccelLimitMmS2: 1000,
    maxTravelAccelMmS2: 1000,
    maxSpeedXYMmS: 150,
    supportsPressureAdvance: false,
  }),
  flashforge("Guider2s", "Guider 2s", 280, 250, 300, {
    legacy: true,
    gcodeFlavor: "marlin",
    origin: "center",
    defaultAccelLimitMmS2: 200,
    maxTravelAccelMmS2: 200,
    maxSpeedXYMmS: 200,
    supportsPressureAdvance: false,
  }),
  flashforge("Guider3Ultra", "Guider 3 Ultra", 300, 330, 600, {
    dual: true,
    outputFormat: "gcode",
    gcodeFlavor: "klipper",
    origin: "center",
    maxNozzleTemp: 350,
    maxBedTemp: 120,
    defaultAccelLimitMmS2: 10000,
    maxTravelAccelMmS2: 20000,
    maxSpeedXYMmS: 600,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Adventurer5M", "Adventurer 5M", 220, 220, 220, {
    gcodeFlavor: "klipper",
    origin: "center",
    hasAuxFan: false,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Adventurer5MPro", "Adventurer 5M Pro", 220, 220, 220, {
    gcodeFlavor: "klipper",
    origin: "center",
    hasAuxFan: true,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("AdventurerA5", "Adventurer A5", 220, 220, 220, {
    gcodeFlavor: "klipper",
    origin: "center",
    hasAuxFan: true,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Ad5x", "AD5X (IFS 4-Color)", 220, 220, 220, {
    ifs: true,
    gcodeFlavor: "klipper",
    origin: "bottom-left",
    hasAuxFan: false,
    supportsExcludeObject: true,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Creator5", "Creator 5", 256, 256, 256, {
    dual: true,
    extruderCount: 4,
    gcodeFlavor: "klipper",
    origin: "bottom-left",
    hasAuxFan: true,
    maxNozzleTemp: 320,
    maxBedTemp: 120,
    maxTravelAccelMmS2: 30000,
    maxVolumetricSpeedMm3S: 28,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Creator5Pro", "Creator 5 Pro", 256, 256, 256, {
    dual: true,
    extruderCount: 4,
    gcodeFlavor: "klipper",
    origin: "bottom-left",
    hasAuxFan: true,
    maxNozzleTemp: 320,
    maxBedTemp: 120,
    maxTravelAccelMmS2: 30000,
    maxVolumetricSpeedMm3S: 28,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Guider4", "Guider 4", 300, 300, 300, {
    gcodeFlavor: "klipper",
    origin: "bottom-left",
    hasAuxFan: true,
    maxNozzleTemp: 320,
    maxBedTemp: 120,
    maxTravelAccelMmS2: 30000,
    maxSpeedXYMmS: 700,
    maxVolumetricSpeedMm3S: 32,
    supportsExcludeObject: true,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
  flashforge("Guider4Pro", "Guider 4 Pro", 300, 300, 300, {
    gcodeFlavor: "klipper",
    origin: "bottom-left",
    hasAuxFan: true,
    maxNozzleTemp: 320,
    maxBedTemp: 120,
    maxTravelAccelMmS2: 30000,
    maxSpeedXYMmS: 700,
    maxVolumetricSpeedMm3S: 32,
    supportsExcludeObject: true,
    thumbnailSpec: FF_KLIPPER_THUMBNAIL_SPEC,
  }),
];

/**
 * Returns default pressure advance only for printers using static PA profiles
 * (e.g. FlashForge Klipper). Bambu Lab printers return undefined so dynamic
 * on-printer calibration (LiDAR / eddy-current) takes precedence.
 */
export function getDefaultPressureAdvance(
  printer: PrinterProfile,
  filament: FilamentProfile
): number | undefined {
  if (printer.brand === "bambulab" || printer.gcodeFlavor !== "klipper") {
    return undefined;
  }
  const mat = filament.material.toUpperCase();
  if (mat === "PLA-CF") return 0.025;
  if (mat.startsWith("PLA")) return 0.03;
  if (mat.startsWith("PETG")) return 0.04;
  if (mat.startsWith("ABS") || mat.startsWith("ASA") || mat === "HIPS") return 0.035;
  if (mat.startsWith("TPU")) return 0.06;
  return 0.035;
}

export const FILAMENT_CATEGORY_ORDER: FilamentCategory[] = [
  "pla",
  "petg",
  "abs_asa",
  "flexible",
  "engineering",
  "support",
];

export const BUILTIN_FILAMENT_PROFILES: FilamentProfile[] = [
  // --- PLA ---
  {
    id: "pla_basic",
    category: "pla",
    name: "PLA Basic",
    material: "PLA",
    color: "#3b82f6",
    nozzleTemp: 220,
    nozzleTempFirstLayer: 220,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.24,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 20,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 21,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_matte",
    category: "pla",
    name: "PLA Matte",
    material: "PLA",
    color: "#e2e8f0",
    nozzleTemp: 215,
    nozzleTempFirstLayer: 220,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.31,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 22,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 21,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_silk",
    category: "pla",
    name: "PLA Silk",
    material: "PLA",
    color: "#eab308",
    nozzleTemp: 225,
    nozzleTempFirstLayer: 225,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.25,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 26,
    fanMinPct: 70,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_plus",
    category: "pla",
    name: "PLA+ / Tough",
    material: "PLA",
    color: "#2563eb",
    nozzleTemp: 220,
    nozzleTempFirstLayer: 225,
    bedTemp: 60,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.24,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 24,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 21,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_hf",
    category: "pla",
    name: "PLA High Speed",
    material: "PLA",
    color: "#0ea5e9",
    nozzleTemp: 230,
    nozzleTempFirstLayer: 230,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.24,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 23,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 25,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_cf",
    category: "pla",
    name: "PLA-CF",
    material: "PLA-CF",
    color: "#1e293b",
    nozzleTemp: 225,
    nozzleTempFirstLayer: 230,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.22,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 35,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 16,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_wood",
    category: "pla",
    name: "PLA Wood",
    material: "PLA",
    color: "#a16207",
    nozzleTemp: 210,
    nozzleTempFirstLayer: 215,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.15,
    diameterMm: 1.75,
    flowRatio: 0.97,
    costPerKg: 30,
    fanMinPct: 70,
    fanMaxPct: 100,
    retractionMm: 1.0,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "pla_glow",
    category: "pla",
    name: "PLA Glow",
    material: "PLA",
    color: "#a3e635",
    nozzleTemp: 220,
    nozzleTempFirstLayer: 225,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.32,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 32,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 18,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  // --- PETG ---
  {
    id: "petg_basic",
    category: "petg",
    name: "PETG",
    material: "PETG",
    color: "#10b981",
    nozzleTemp: 245,
    nozzleTempFirstLayer: 250,
    bedTemp: 70,
    bedTempFirstLayer: 75,
    chamberTemp: 0,
    densityGcm3: 1.27,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 24,
    fanMinPct: 30,
    fanMaxPct: 60,
    retractionMm: 1.0,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 15,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 1,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  {
    id: "petg_hf",
    category: "petg",
    name: "PETG HF",
    material: "PETG",
    color: "#14b8a6",
    nozzleTemp: 240,
    nozzleTempFirstLayer: 245,
    bedTemp: 70,
    bedTempFirstLayer: 75,
    chamberTemp: 0,
    densityGcm3: 1.28,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 26,
    fanMinPct: 30,
    fanMaxPct: 70,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 21,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 10,
    closeFanFirstLayers: 1,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 0,
  },
  {
    id: "petg_translucent",
    category: "petg",
    name: "PETG Translucent",
    material: "PETG",
    color: "#67e8f9",
    nozzleTemp: 255,
    nozzleTempFirstLayer: 255,
    bedTemp: 70,
    bedTempFirstLayer: 75,
    chamberTemp: 0,
    densityGcm3: 1.27,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 28,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 1.0,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 1,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  {
    id: "petg_cf",
    category: "petg",
    name: "PETG-CF",
    material: "PETG-CF",
    color: "#3f3f46",
    nozzleTemp: 255,
    nozzleTempFirstLayer: 260,
    bedTemp: 75,
    bedTempFirstLayer: 80,
    chamberTemp: 0,
    densityGcm3: 1.25,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 38,
    fanMinPct: 20,
    fanMaxPct: 40,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 1,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  // --- ABS / ASA / HIPS ---
  {
    id: "abs_basic",
    category: "abs_asa",
    name: "ABS",
    material: "ABS",
    color: "#f97316",
    nozzleTemp: 260,
    nozzleTempFirstLayer: 265,
    bedTemp: 95,
    bedTempFirstLayer: 100,
    chamberTemp: 45,
    densityGcm3: 1.05,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 25,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 16,
    overhangFanSpeedPct: 80,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "abs_gf",
    category: "abs_asa",
    name: "ABS-GF",
    material: "ABS-GF",
    color: "#ea580c",
    nozzleTemp: 265,
    nozzleTempFirstLayer: 270,
    bedTemp: 100,
    bedTempFirstLayer: 105,
    chamberTemp: 50,
    densityGcm3: 1.16,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 36,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 14,
    overhangFanSpeedPct: 80,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "asa_basic",
    category: "abs_asa",
    name: "ASA",
    material: "ASA",
    color: "#f59e0b",
    nozzleTemp: 265,
    nozzleTempFirstLayer: 270,
    bedTemp: 100,
    bedTempFirstLayer: 105,
    chamberTemp: 50,
    densityGcm3: 1.07,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 28,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 18,
    overhangFanSpeedPct: 80,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "asa_cf",
    category: "abs_asa",
    name: "ASA-CF",
    material: "ASA-CF",
    color: "#78350f",
    nozzleTemp: 270,
    nozzleTempFirstLayer: 275,
    bedTemp: 100,
    bedTempFirstLayer: 105,
    chamberTemp: 50,
    densityGcm3: 1.12,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 45,
    fanMinPct: 10,
    fanMaxPct: 25,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 14,
    overhangFanSpeedPct: 80,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "hips",
    category: "abs_asa",
    name: "HIPS",
    material: "HIPS",
    color: "#d4d4d8",
    nozzleTemp: 240,
    nozzleTempFirstLayer: 245,
    bedTemp: 100,
    bedTempFirstLayer: 105,
    chamberTemp: 45,
    densityGcm3: 1.04,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 28,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 14,
    overhangFanSpeedPct: 80,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  // --- Flexible ---
  {
    id: "tpu_95a",
    category: "flexible",
    name: "TPU 95A",
    material: "TPU",
    color: "#a855f7",
    nozzleTemp: 225,
    nozzleTempFirstLayer: 230,
    bedTemp: 40,
    bedTempFirstLayer: 45,
    chamberTemp: 0,
    densityGcm3: 1.21,
    diameterMm: 1.75,
    flowRatio: 1.0,
    costPerKg: 35,
    fanMinPct: 50,
    fanMaxPct: 100,
    retractionMm: 0.4,
    retractionSpeedMmS: 20,
    maxVolumetricSpeedMm3S: 3.6,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 95,
    closeFanFirstLayers: 1,
    minLayerTimeS: 8,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  {
    id: "tpu_85a",
    category: "flexible",
    name: "TPU 85A",
    material: "TPU",
    color: "#c084fc",
    nozzleTemp: 220,
    nozzleTempFirstLayer: 225,
    bedTemp: 35,
    bedTempFirstLayer: 40,
    chamberTemp: 0,
    densityGcm3: 1.19,
    diameterMm: 1.75,
    flowRatio: 1.0,
    costPerKg: 42,
    fanMinPct: 50,
    fanMaxPct: 100,
    retractionMm: 0.2,
    retractionSpeedMmS: 15,
    maxVolumetricSpeedMm3S: 2.5,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 95,
    closeFanFirstLayers: 1,
    minLayerTimeS: 8,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  {
    id: "tpu_ams",
    category: "flexible",
    name: "TPU for AMS",
    material: "TPU",
    color: "#9333ea",
    nozzleTemp: 230,
    nozzleTempFirstLayer: 235,
    bedTemp: 45,
    bedTempFirstLayer: 50,
    chamberTemp: 0,
    densityGcm3: 1.23,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 40,
    fanMinPct: 50,
    fanMaxPct: 90,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 4.5,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 95,
    closeFanFirstLayers: 1,
    minLayerTimeS: 8,
    slowDownMinSpeedMmS: 10,
    auxFanSpeedPct: 0,
  },
  // --- Engineering ---
  {
    id: "pc_basic",
    category: "engineering",
    name: "PC",
    material: "PC",
    color: "#e4e4e7",
    nozzleTemp: 275,
    nozzleTempFirstLayer: 280,
    bedTemp: 105,
    bedTempFirstLayer: 110,
    chamberTemp: 55,
    densityGcm3: 1.2,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 40,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pa_basic",
    category: "engineering",
    name: "PA (Nylon)",
    material: "PA",
    color: "#cbd5e1",
    nozzleTemp: 275,
    nozzleTempFirstLayer: 280,
    bedTemp: 95,
    bedTempFirstLayer: 100,
    chamberTemp: 50,
    densityGcm3: 1.14,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 50,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 10,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pa_cf",
    category: "engineering",
    name: "PA-CF",
    material: "PA-CF",
    color: "#334155",
    nozzleTemp: 285,
    nozzleTempFirstLayer: 290,
    bedTemp: 100,
    bedTempFirstLayer: 100,
    chamberTemp: 50,
    densityGcm3: 1.15,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 65,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 8,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pa6_gf",
    category: "engineering",
    name: "PA6-GF",
    material: "PA6-GF",
    color: "#475569",
    nozzleTemp: 285,
    nozzleTempFirstLayer: 290,
    bedTemp: 100,
    bedTempFirstLayer: 100,
    chamberTemp: 50,
    densityGcm3: 1.27,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 60,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 8,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "paht_cf",
    category: "engineering",
    name: "PAHT-CF",
    material: "PAHT-CF",
    color: "#1e293b",
    nozzleTemp: 290,
    nozzleTempFirstLayer: 295,
    bedTemp: 100,
    bedTempFirstLayer: 105,
    chamberTemp: 55,
    densityGcm3: 1.18,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 95,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 8,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pet_cf",
    category: "engineering",
    name: "PET-CF",
    material: "PET-CF",
    color: "#0f172a",
    nozzleTemp: 285,
    nozzleTempFirstLayer: 290,
    bedTemp: 90,
    bedTempFirstLayer: 95,
    chamberTemp: 45,
    densityGcm3: 1.29,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 70,
    fanMinPct: 0,
    fanMaxPct: 20,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 10,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 2,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "ppa_cf",
    category: "engineering",
    name: "PPA-CF",
    material: "PPA-CF",
    color: "#18181b",
    nozzleTemp: 300,
    nozzleTempFirstLayer: 305,
    bedTemp: 105,
    bedTempFirstLayer: 110,
    chamberTemp: 60,
    densityGcm3: 1.2,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 130,
    fanMinPct: 0,
    fanMaxPct: 15,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 8,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pps_cf",
    category: "engineering",
    name: "PPS-CF",
    material: "PPS-CF",
    color: "#09090b",
    nozzleTemp: 320,
    nozzleTempFirstLayer: 320,
    bedTemp: 110,
    bedTempFirstLayer: 110,
    chamberTemp: 60,
    densityGcm3: 1.32,
    diameterMm: 1.75,
    flowRatio: 0.95,
    costPerKg: 160,
    fanMinPct: 0,
    fanMaxPct: 15,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 6,
    overhangFanSpeedPct: 50,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  // --- Support ---
  {
    id: "support_pla",
    category: "support",
    name: "Support for PLA",
    material: "PLA-S",
    color: "#f1f5f9",
    nozzleTemp: 220,
    nozzleTempFirstLayer: 220,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.24,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 45,
    fanMinPct: 80,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    maxVolumetricSpeedMm3S: 12,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 70,
  },
  {
    id: "support_pa_pet",
    category: "support",
    name: "Support for PA/PET",
    material: "PA-S",
    color: "#94a3b8",
    nozzleTemp: 280,
    nozzleTempFirstLayer: 285,
    bedTemp: 95,
    bedTempFirstLayer: 100,
    chamberTemp: 45,
    densityGcm3: 1.25,
    diameterMm: 1.75,
    flowRatio: 0.96,
    costPerKg: 75,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
    maxVolumetricSpeedMm3S: 10,
    overhangFanSpeedPct: 60,
    overhangFanThresholdPct: 25,
    closeFanFirstLayers: 3,
    minLayerTimeS: 10,
    slowDownMinSpeedMmS: 15,
    auxFanSpeedPct: 0,
  },
  {
    id: "pva",
    category: "support",
    name: "PVA",
    material: "PVA",
    color: "#fef3c7",
    nozzleTemp: 215,
    nozzleTempFirstLayer: 220,
    bedTemp: 50,
    bedTempFirstLayer: 55,
    chamberTemp: 0,
    densityGcm3: 1.23,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 70,
    fanMinPct: 50,
    fanMaxPct: 80,
    retractionMm: 1.0,
    retractionSpeedMmS: 25,
    maxVolumetricSpeedMm3S: 10,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 0,
  },
  {
    id: "bvoh",
    category: "support",
    name: "BVOH",
    material: "BVOH",
    color: "#fde68a",
    nozzleTemp: 210,
    nozzleTempFirstLayer: 215,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.14,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 90,
    fanMinPct: 50,
    fanMaxPct: 80,
    retractionMm: 1.0,
    retractionSpeedMmS: 25,
    maxVolumetricSpeedMm3S: 10,
    overhangFanSpeedPct: 100,
    overhangFanThresholdPct: 50,
    closeFanFirstLayers: 1,
    minLayerTimeS: 6,
    slowDownMinSpeedMmS: 20,
    auxFanSpeedPct: 0,
  },
];

function round2(n: number): number {
  return Math.round(n * 100) / 100;
}

/**
 * Computes role-based extrusion line widths scaled from the verified 0.4mm nozzle hierarchy.
 */
export function scaleLineWidthsForNozzle(nozzleDiameter: number): {
  lineWidth: number;
  outerWallLineWidth: number;
  initialLayerLineWidth: number;
  innerWallLineWidth: number;
  sparseInfillLineWidth: number;
  topSurfaceLineWidth: number;
  internalSolidInfillLineWidth: number;
  supportLineWidth: number;
} {
  const ratio = nozzleDiameter / 0.4;
  return {
    lineWidth: round2(0.42 * ratio),
    outerWallLineWidth: round2(0.42 * ratio),
    initialLayerLineWidth: round2(0.5 * ratio),
    innerWallLineWidth: round2(0.45 * ratio),
    sparseInfillLineWidth: round2(0.45 * ratio),
    topSurfaceLineWidth: round2(0.42 * ratio),
    internalSolidInfillLineWidth: round2(0.42 * ratio),
    supportLineWidth: round2(0.42 * ratio),
  };
}

function makeProcess(
  id: string,
  name: string,
  layerHeight: number,
  speedScale: number,
  topLayers: number,
  bottomLayers: number
): ProcessProfile {
  const widths = scaleLineWidthsForNozzle(0.4);
  const overhangSpeedsMmS: [number, number, number, number] =
    layerHeight <= 0.16 ? [60, 30, 10, 10] : [0, 50, 30, 10];
  return {
    id,
    name,
    quality: {
      layerHeight,
      firstLayerHeight: Math.max(0.2, layerHeight),
      lineWidth: widths.lineWidth,
      outerWallLineWidth: widths.outerWallLineWidth,
      seamPosition: "aligned",
    },
    strength: {
      wallLoops: 2,
      topShellLayers: topLayers,
      bottomShellLayers: bottomLayers,
      infillDensityPct: 15,
      infillPattern: "gyroid",
      wallOrder: "inner_first",
    },
    speed: {
      outerWallMmS: Math.round(200 * speedScale),
      innerWallMmS: Math.round(300 * speedScale),
      infillMmS: Math.round(270 * speedScale),
      topBottomMmS: Math.round(200 * speedScale),
      supportMmS: Math.round(150 * speedScale),
      firstLayerMmS: 50,
      travelMmS: 500,
      defaultAccelMmS2: 10000,
    },
    support: {
      enabled: false,
      type: "tree",
      overhangAngleDeg: 45,
      zGapMm: 0.2,
      xyGapMm: 0.4,
      densityPct: 15,
      interfaceLayers: 2,
    },
    others: {
      adhesion: "skirt",
      brimWidthMm: 5,
      skirtLoops: 1,
      skirtDistanceMm: 3,
      raftLayers: 2,
      zHopMm: 0.4,
      wipeTowerEnabled: true,
      wipeTowerWidthMm: 30,
      flushVolumeMm3: 180,
    },
    initialLayerLineWidth: widths.initialLayerLineWidth,
    innerWallLineWidth: widths.innerWallLineWidth,
    sparseInfillLineWidth: widths.sparseInfillLineWidth,
    topSurfaceLineWidth: widths.topSurfaceLineWidth,
    internalSolidInfillLineWidth: widths.internalSolidInfillLineWidth,
    supportLineWidth: widths.supportLineWidth,
    initialLayerInfillSpeedMmS: 105,
    bridgeSpeedMmS: layerHeight <= 0.12 ? 25 : 50,
    bridgeFlowRatio: 0.95,
    overhangSpeedsMmS,
    enableOverhangSpeed: true,
    elephantFootCompMm: 0.15,
    wipeOnRetract: true,
    wipeDistanceMm: 2,
    outerWallAccelMmS2: 5000,
    topSurfaceAccelMmS2: 2000,
    initialLayerAccelMmS2: 500,
    travelAccelMmS2: 10000,
    enableArcFitting: false,
    arcResolutionMm: 0.012,
    scarfSeam: false,
    excludeObject: true,
  };
}

export const BUILTIN_PROCESS_PROFILES: ProcessProfile[] = [
  makeProcess("008_extra_fine", "0.08mm Extra Fine", 0.08, 0.7, 9, 7),
  makeProcess("012_fine", "0.12mm Fine", 0.12, 0.85, 7, 5),
  makeProcess("016_optimal", "0.16mm Optimal", 0.16, 0.95, 6, 4),
  makeProcess("020_standard", "0.20mm Standard", 0.2, 1.0, 5, 3),
  makeProcess("024_draft", "0.24mm Draft", 0.24, 1.05, 4, 3),
  makeProcess("028_extra_draft", "0.28mm Extra Draft", 0.28, 1.1, 4, 3),
];

export const DEFAULT_SLOT_COLORS = [
  "#3b82f6",
  "#f8fafc",
  "#18181b",
  "#ef4444",
  "#10b981",
  "#f59e0b",
  "#a855f7",
  "#06b6d4",
];

const FILAMENT_ALIAS_RULES: Array<[string, string]> = [
  // Support materials
  ["supportforpa", "support_pa_pet"],
  ["supportforpet", "support_pa_pet"],
  ["supportpapet", "support_pa_pet"],
  ["pasupport", "support_pa_pet"],
  ["supportforpla", "support_pla"],
  ["plasupport", "support_pla"],
  ["bvoh", "bvoh"],
  ["pva", "pva"],
  // Engineering composites (most specific first)
  ["ppscf", "pps_cf"],
  ["ppacf", "ppa_cf"],
  ["pahtcf", "paht_cf"],
  ["pa6cf", "pa_cf"],
  ["pa12cf", "pa_cf"],
  ["pacf", "pa_cf"],
  ["pa6gf", "pa6_gf"],
  ["pa12gf", "pa6_gf"],
  ["pagf", "pa6_gf"],
  ["petcf", "pet_cf"],
  ["petgcf", "petg_cf"],
  ["asacf", "asa_cf"],
  ["absgf", "abs_gf"],
  ["placf", "pla_cf"],
  // PLA variants (before generic "pla")
  ["plasilk", "pla_silk"],
  ["plamatte", "pla_matte"],
  ["plaplus", "pla_plus"],
  ["platough", "pla_plus"],
  ["pla+", "pla_plus"],
  ["plahighspeed", "pla_hf"],
  ["plahf", "pla_hf"],
  ["plawood", "pla_wood"],
  ["plaglow", "pla_glow"],
  ["plas", "support_pla"],
  // PETG variants (before generic "petg")
  ["petgtranslucent", "petg_translucent"],
  ["petghf", "petg_hf"],
  ["petg", "petg_basic"],
  // ABS / ASA / HIPS
  ["hips", "hips"],
  ["asa", "asa_basic"],
  ["abs", "abs_basic"],
  // Flexible (before generic "tpu")
  ["tpuforams", "tpu_ams"],
  ["tpuams", "tpu_ams"],
  ["tpu85a", "tpu_85a"],
  ["tpu95a", "tpu_95a"],
  ["tpu", "tpu_95a"],
  // Engineering base polymers
  ["pas", "support_pa_pet"],
  ["nylon", "pa_basic"],
  ["polycarbonate", "pc_basic"],
  ["pc", "pc_basic"],
  ["pa", "pa_basic"],
  // Generic PLA
  ["pla", "pla_basic"],
];

function normalizeFilamentToken(raw: string): string {
  return raw.toLowerCase().replace(/[\s_-]/g, "");
}

export function matchFilamentProfile(material?: string | null): FilamentProfile {
  const norm = normalizeFilamentToken((material ?? "").trim());
  if (!norm) return BUILTIN_FILAMENT_PROFILES[0];

  const exact = BUILTIN_FILAMENT_PROFILES.find(
    (p) =>
      normalizeFilamentToken(p.id) === norm ||
      normalizeFilamentToken(p.name) === norm ||
      normalizeFilamentToken(p.material) === norm
  );
  if (exact) return exact;

  for (const [needle, profileId] of FILAMENT_ALIAS_RULES) {
    if (norm.includes(needle)) {
      const found = BUILTIN_FILAMENT_PROFILES.find((p) => p.id === profileId);
      if (found) return found;
    }
  }

  return BUILTIN_FILAMENT_PROFILES[0];
}

function normalizePrinterToken(raw: string): string {
  return raw.toLowerCase().replace(/[\s_-]/g, "");
}

function stripPrinterBrandPrefix(norm: string): string {
  if (norm.startsWith("bambulab")) return norm.slice("bambulab".length);
  if (norm.startsWith("bambu")) return norm.slice("bambu".length);
  if (norm.startsWith("flashforge")) return norm.slice("flashforge".length);
  return norm;
}

function matchInPool(pool: PrinterProfile[], normModel: string): PrinterProfile | undefined {
  const strippedModel = stripPrinterBrandPrefix(normModel);

  // Tier 1: Exact match against modelId, modelCode, id, full name, or brand-stripped name.
  const exact = pool.find((p) => {
    const keys = [
      normalizePrinterToken(p.modelId),
      normalizePrinterToken(p.modelCode),
      normalizePrinterToken(p.id),
      normalizePrinterToken(p.name),
      stripPrinterBrandPrefix(normalizePrinterToken(p.name)),
    ];
    return keys.includes(normModel) || (strippedModel !== "" && keys.includes(strippedModel));
  });
  if (exact) return exact;

  // Tier 2: Longest profile key contained inside normModel / strippedModel
  // (e.g. "bambulaba1mini" -> A1Mini over A1; "adventurer5mpro" -> Adventurer5MPro over Adventurer5M).
  let bestContains: { profile: PrinterProfile; len: number } | undefined;
  for (const p of pool) {
    const keys = [
      normalizePrinterToken(p.modelId),
      stripPrinterBrandPrefix(normalizePrinterToken(p.name)),
    ].filter((k) => k.length >= 2);
    for (const key of keys) {
      if (normModel.includes(key) || (strippedModel !== "" && strippedModel.includes(key))) {
        if (!bestContains || key.length > bestContains.len) {
          bestContains = { profile: p, len: key.length };
        }
      }
    }
  }
  if (bestContains) return bestContains.profile;

  // Tier 3: Shortest profile name containing normModel
  // (e.g. "a1" -> "Bambu Lab A1" over "Bambu Lab A1 mini").
  const candidates = pool
    .map((p) => ({ profile: p, nameNorm: normalizePrinterToken(p.name) }))
    .filter((c) => c.nameNorm.includes(normModel) || (strippedModel !== "" && c.nameNorm.includes(strippedModel)));
  if (candidates.length > 0) {
    candidates.sort((a, b) => a.nameNorm.length - b.nameNorm.length);
    return candidates[0].profile;
  }

  return undefined;
}

export function matchPrinterProfile(brand: string, model?: string | null): PrinterProfile {
  const normBrand = normalizePrinterToken(brand);
  const normModel = normalizePrinterToken(model ?? "");
  const brandKey =
    normBrand.includes("flash") || normBrand === "ff"
      ? "flashforge"
      : normBrand.includes("bambu") || normBrand === "bl"
        ? "bambulab"
        : "";

  if (normModel) {
    if (brandKey) {
      const scoped = BUILTIN_PRINTER_PROFILES.filter((p) => p.brand === brandKey);
      const hit = matchInPool(scoped, normModel);
      if (hit) return hit;
    }
    const fallbackHit = matchInPool(BUILTIN_PRINTER_PROFILES, normModel);
    if (fallbackHit) return fallbackHit;
  }

  if (brandKey === "flashforge") {
    return BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "Adventurer5M") ?? BUILTIN_PRINTER_PROFILES[0];
  }
  return BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "P1S") ?? BUILTIN_PRINTER_PROFILES[0];
}
