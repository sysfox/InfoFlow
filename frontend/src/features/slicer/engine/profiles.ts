import type { FilamentCategory, FilamentProfile, PrinterProfile, ProcessProfile } from "./types";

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
  opts?: { dual?: boolean; maxNozzleTemp?: number; maxBedTemp?: number }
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
    maxNozzleTemp: opts?.maxNozzleTemp ?? 300,
    maxBedTemp: opts?.maxBedTemp ?? 120,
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
  opts?: { ifs?: boolean; dual?: boolean; legacy?: boolean; maxNozzleTemp?: number; maxBedTemp?: number }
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
    maxNozzleTemp: opts?.maxNozzleTemp ?? 280,
    maxBedTemp: opts?.maxBedTemp ?? 110,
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
  bambu("X1E", "C13", "X1E", 256, 256, 256, { maxNozzleTemp: 320 }),
  bambu("P1P", "C11", "P1P", 256, 256, 256),
  bambu("P1S", "C12", "P1S", 256, 256, 256),
  bambu("A1Mini", "N1", "A1 mini", 180, 180, 180, { maxBedTemp: 80 }),
  bambu("A1", "N2S", "A1", 256, 256, 256, { maxBedTemp: 100 }),
  bambu("H2D", "O1D", "H2D", 350, 320, 325, { dual: true, maxNozzleTemp: 350 }),
  bambu("H2DPro", "O1E", "H2D Pro", 350, 320, 325, { dual: true, maxNozzleTemp: 350 }),
  bambu("H2S", "O1S", "H2S", 340, 320, 340, { maxNozzleTemp: 350 }),
  bambu("H2C", "O1C", "H2C", 340, 320, 340, { maxNozzleTemp: 350 }),
  bambu("P2S", "N7", "P2S", 256, 256, 256),
  bambu("X2D", "X2D", "X2D", 256, 256, 256, { dual: true }),
  // All 12 FlashForge models (matching printers/constants.ts)
  flashforge("Adventurer3", "Adventurer 3", 150, 150, 150, { legacy: true }),
  flashforge("Adventurer4", "Adventurer 4", 220, 200, 250, { legacy: true }),
  flashforge("Guider2s", "Guider 2s", 280, 250, 300, { legacy: true }),
  flashforge("Guider3Ultra", "Guider 3 Ultra", 330, 330, 600, { dual: true, legacy: true, maxNozzleTemp: 350, maxBedTemp: 120 }),
  flashforge("Adventurer5M", "Adventurer 5M", 220, 220, 220),
  flashforge("Adventurer5MPro", "Adventurer 5M Pro", 220, 220, 220),
  flashforge("AdventurerA5", "Adventurer A5", 220, 220, 220),
  flashforge("Ad5x", "AD5X (IFS 4-Color)", 220, 220, 220, { ifs: true }),
  flashforge("Creator5", "Creator 5", 250, 250, 250, { dual: true, maxNozzleTemp: 320, maxBedTemp: 120 }),
  flashforge("Creator5Pro", "Creator 5 Pro", 250, 250, 250, { dual: true, maxNozzleTemp: 320, maxBedTemp: 120 }),
  flashforge("Guider4", "Guider 4", 300, 300, 350, { maxNozzleTemp: 320, maxBedTemp: 120 }),
  flashforge("Guider4Pro", "Guider 4 Pro", 300, 300, 350, { maxNozzleTemp: 320, maxBedTemp: 120 }),
];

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
    flowRatio: 0.96,
    costPerKg: 26,
    fanMinPct: 30,
    fanMaxPct: 70,
    retractionMm: 0.8,
    retractionSpeedMmS: 30,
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
    flowRatio: 1.0,
    costPerKg: 28,
    fanMinPct: 10,
    fanMaxPct: 30,
    retractionMm: 1.0,
    retractionSpeedMmS: 30,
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
    flowRatio: 1.02,
    costPerKg: 42,
    fanMinPct: 50,
    fanMaxPct: 100,
    retractionMm: 0.2,
    retractionSpeedMmS: 15,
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
