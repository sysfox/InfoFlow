import type { FilamentProfile, PrinterProfile, ProcessProfile } from "./types";

const BAMBU_START_GCODE = `; InfoFlow Web Slicer - Bambu Lab Start Sequence
M140 S{first_layer_bed_temp}
M104 S{first_layer_nozzle_temp}
G90
G28
M190 S{first_layer_bed_temp}
M109 S{first_layer_nozzle_temp}
G92 E0
G1 Z0.28 F3000
G1 X10 Y10 F6000
G1 X120 Y10 E12 F1200
G92 E0`;

const BAMBU_END_GCODE = `; InfoFlow Web Slicer - Bambu Lab End Sequence
M400
M104 S0
M140 S0
M106 S0
G91
G1 E-1.5 F1800
G1 Z5 F1200
G90
G1 X{bed_width} Y{bed_depth} F6000
M84`;

const FLASHFORGE_START_GCODE = `; InfoFlow Web Slicer - FlashForge Start Sequence
M140 S{first_layer_bed_temp}
M104 S{first_layer_nozzle_temp}
G90
M82
G28
M190 S{first_layer_bed_temp}
M109 S{first_layer_nozzle_temp}
G92 E0
G1 Z0.3 F1800
G1 X10 Y10 E10 F1200
G92 E0`;

const FLASHFORGE_END_GCODE = `; InfoFlow Web Slicer - FlashForge End Sequence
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

function bambu(
  id: string,
  modelCode: string,
  name: string,
  bedWidth: number,
  bedDepth: number,
  bedHeight: number,
  opts?: { dual?: boolean }
): PrinterProfile {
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
    maxNozzleTemp: 300,
    maxBedTemp: 120,
    supportsAms: true,
    supportsIfs: false,
    supportsDualExtruder: Boolean(opts?.dual),
    outputFormat: "gcode.3mf",
    startGcode: BAMBU_START_GCODE,
    endGcode: BAMBU_END_GCODE,
    layerChangeGcode: "",
    toolChangeGcode: GENERIC_TOOL_CHANGE,
  };
}

function flashforge(
  id: string,
  name: string,
  bedWidth: number,
  bedDepth: number,
  bedHeight: number,
  opts?: { ifs?: boolean; dual?: boolean; legacy?: boolean }
): PrinterProfile {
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
    maxNozzleTemp: 280,
    maxBedTemp: 110,
    supportsAms: false,
    supportsIfs: Boolean(opts?.ifs),
    supportsDualExtruder: Boolean(opts?.dual),
    outputFormat: opts?.legacy ? "gcode" : "gcode.3mf",
    startGcode: FLASHFORGE_START_GCODE,
    endGcode: FLASHFORGE_END_GCODE,
    layerChangeGcode: "",
    toolChangeGcode: GENERIC_TOOL_CHANGE,
  };
}

export const BUILTIN_PRINTER_PROFILES: PrinterProfile[] = [
  // All 13 Bambu Lab models (matching printers/constants.ts)
  bambu("X1", "BL-P002", "X1", 256, 256, 256),
  bambu("X1C", "BL-P001", "X1 Carbon", 256, 256, 256),
  bambu("X1E", "C13", "X1E", 256, 256, 256),
  bambu("P1P", "C11", "P1P", 256, 256, 256),
  bambu("P1S", "C12", "P1S", 256, 256, 256),
  bambu("A1Mini", "N1", "A1 mini", 180, 180, 180),
  bambu("A1", "N2S", "A1", 256, 256, 256),
  bambu("H2D", "O1D", "H2D", 350, 320, 325, { dual: true }),
  bambu("H2DPro", "O1E", "H2D Pro", 350, 320, 325, { dual: true }),
  bambu("H2S", "O1S", "H2S", 340, 320, 340),
  bambu("H2C", "O1C", "H2C", 340, 320, 340),
  bambu("P2S", "N7", "P2S", 256, 256, 256),
  bambu("X2D", "X2D", "X2D", 256, 256, 256, { dual: true }),
  // All 12 FlashForge models (matching printers/constants.ts)
  flashforge("Adventurer3", "Adventurer 3", 150, 150, 150, { legacy: true }),
  flashforge("Adventurer4", "Adventurer 4", 220, 200, 250, { legacy: true }),
  flashforge("Guider2s", "Guider 2s", 280, 250, 300, { legacy: true }),
  flashforge("Guider3Ultra", "Guider 3 Ultra", 330, 330, 600, { dual: true, legacy: true }),
  flashforge("Adventurer5M", "Adventurer 5M", 220, 220, 220),
  flashforge("Adventurer5MPro", "Adventurer 5M Pro", 220, 220, 220),
  flashforge("AdventurerA5", "Adventurer A5", 220, 220, 220),
  flashforge("Ad5x", "AD5X (IFS 4-Color)", 220, 220, 220, { ifs: true }),
  flashforge("Creator5", "Creator 5", 250, 250, 250, { dual: true }),
  flashforge("Creator5Pro", "Creator 5 Pro", 250, 250, 250, { dual: true }),
  flashforge("Guider4", "Guider 4", 300, 300, 350),
  flashforge("Guider4Pro", "Guider 4 Pro", 300, 300, 350),
];

export const BUILTIN_FILAMENT_PROFILES: FilamentProfile[] = [
  {
    id: "pla_basic",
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
  },
  {
    id: "pla_matte",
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
  },
  {
    id: "petg_basic",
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
  },
  {
    id: "abs_basic",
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
  },
  {
    id: "asa_basic",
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
  },
  {
    id: "tpu_95a",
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
  },
  {
    id: "pa_cf",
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
  },
];

function makeProcess(
  id: string,
  name: string,
  layerHeight: number,
  speedScale: number,
  topLayers: number,
  bottomLayers: number
): ProcessProfile {
  return {
    id,
    name,
    quality: {
      layerHeight,
      firstLayerHeight: Math.max(0.2, layerHeight),
      lineWidth: 0.42,
      outerWallLineWidth: 0.42,
      seamPosition: "aligned",
    },
    strength: {
      wallLoops: 2,
      topShellLayers: topLayers,
      bottomShellLayers: bottomLayers,
      infillDensityPct: 15,
      infillPattern: "grid",
      wallOrder: "inner_first",
    },
    speed: {
      outerWallMmS: Math.round(140 * speedScale),
      innerWallMmS: Math.round(220 * speedScale),
      infillMmS: Math.round(250 * speedScale),
      topBottomMmS: Math.round(150 * speedScale),
      supportMmS: Math.round(150 * speedScale),
      firstLayerMmS: 50,
      travelMmS: 450,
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

export function matchPrinterProfile(brand: string, model?: string | null): PrinterProfile {
  const normBrand = brand.toLowerCase().replace(/[\s_-]/g, "");
  const normModel = (model ?? "").toLowerCase().replace(/[\s_-]/g, "");
  if (normModel) {
    const exact = BUILTIN_PRINTER_PROFILES.find(
      (p) =>
        p.modelId.toLowerCase().replace(/[\s_-]/g, "") === normModel ||
        p.modelCode.toLowerCase().replace(/[\s_-]/g, "") === normModel ||
        p.name.toLowerCase().replace(/[\s_-]/g, "").includes(normModel)
    );
    if (exact) return exact;
  }
  if (normBrand.includes("flash") || normBrand === "ff") {
    return BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "Adventurer5M") ?? BUILTIN_PRINTER_PROFILES[0];
  }
  return BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "P1S") ?? BUILTIN_PRINTER_PROFILES[0];
}
