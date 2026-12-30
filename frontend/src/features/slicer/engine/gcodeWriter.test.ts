import { describe, expect, it } from "vitest";
import {
  fitCircleArc,
  SEGMENT_FLAG_BRIDGE,
  SEGMENT_FLAG_OVERHANG,
  writeGcodeFromBuffers,
  type ExtendedPreviewBuffers,
} from "./gcodeWriter";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type PrinterProfile,
  type ProcessProfile,
} from "./types";

function makePrinter(overrides: Partial<PrinterProfile> = {}): PrinterProfile {
  return {
    id: "test-printer",
    brand: "bambulab",
    modelId: "X1C",
    modelCode: "BL-P001",
    name: "Test X1C",
    bedWidth: 256,
    bedDepth: 256,
    bedHeight: 256,
    nozzleDiameter: 0.4,
    maxNozzleTemp: 300,
    maxBedTemp: 120,
    supportsAms: true,
    supportsIfs: false,
    supportsDualExtruder: false,
    outputFormat: "gcode.3mf",
    startGcode: "M104 S{first_layer_nozzle_temp}\nM140 S{first_layer_bed_temp}\nG28",
    endGcode: "M104 S0\nM140 S0",
    layerChangeGcode: "",
    toolChangeGcode: "T{next_extruder}",
    gcodeFlavor: "marlin",
    origin: "bottom-left",
    hasChamberHeater: false,
    ...overrides,
  };
}

function makeFilament(overrides: Partial<FilamentProfile> = {}): FilamentProfile {
  return {
    id: "pla",
    name: "PLA Basic",
    material: "PLA",
    color: "#ffffff",
    nozzleTemp: 215,
    nozzleTempFirstLayer: 220,
    bedTemp: 55,
    bedTempFirstLayer: 60,
    chamberTemp: 0,
    densityGcm3: 1.24,
    diameterMm: 1.75,
    flowRatio: 0.98,
    costPerKg: 20,
    fanMinPct: 50,
    fanMaxPct: 100,
    retractionMm: 0.8,
    retractionSpeedMmS: 35,
    closeFanFirstLayers: 1,
    ...overrides,
  };
}

function makeProcess(overrides: Partial<ProcessProfile> = {}): ProcessProfile {
  return {
    id: "proc",
    name: "0.20mm Standard",
    quality: {
      layerHeight: 0.2,
      firstLayerHeight: 0.2,
      lineWidth: 0.42,
      outerWallLineWidth: 0.42,
      seamPosition: "aligned",
    },
    strength: {
      wallLoops: 2,
      topShellLayers: 3,
      bottomShellLayers: 3,
      infillDensityPct: 15,
      infillPattern: "gyroid",
      wallOrder: "inner_first",
    },
    speed: {
      outerWallMmS: 200,
      innerWallMmS: 300,
      infillMmS: 270,
      topBottomMmS: 200,
      supportMmS: 150,
      firstLayerMmS: 50,
      travelMmS: 500,
      defaultAccelMmS2: 10000,
    },
    support: {
      enabled: false,
      type: "normal",
      overhangAngleDeg: 45,
      zGapMm: 0.2,
      xyGapMm: 0.3,
      densityPct: 15,
      interfaceLayers: 2,
    },
    others: {
      adhesion: "none",
      brimWidthMm: 5,
      skirtLoops: 1,
      skirtDistanceMm: 2,
      raftLayers: 0,
      zHopMm: 0.4,
      wipeTowerEnabled: false,
      wipeTowerWidthMm: 30,
      flushVolumeMm3: 240,
    },
    ...overrides,
  };
}

function makePreview(
  segs: Array<{
    x1: number;
    y1: number;
    x2: number;
    y2: number;
    z: number;
    type: keyof typeof LINE_TYPE_TO_ID;
    speed: number;
    slot?: number;
    objIdx?: number;
    flag?: number;
  }>,
  layerStarts: number[],
  layerZs: number[]
): ExtendedPreviewBuffers {
  const n = segs.length;
  const positions = new Float32Array(n * 6);
  const lineTypes = new Uint8Array(n);
  const filamentSlots = new Uint8Array(n);
  const speeds = new Float32Array(n);
  const objectIndices = new Int16Array(n);
  const segmentFlags = new Uint8Array(n);
  for (let i = 0; i < n; i++) {
    const s = segs[i];
    positions[i * 6] = s.x1;
    positions[i * 6 + 1] = s.y1;
    positions[i * 6 + 2] = s.z;
    positions[i * 6 + 3] = s.x2;
    positions[i * 6 + 4] = s.y2;
    positions[i * 6 + 5] = s.z;
    lineTypes[i] = LINE_TYPE_TO_ID[s.type];
    filamentSlots[i] = s.slot ?? 0;
    speeds[i] = s.speed;
    objectIndices[i] = s.objIdx ?? 0;
    segmentFlags[i] = s.flag ?? 0;
  }
  return {
    positions,
    lineTypes,
    filamentSlots,
    speeds,
    layerOffsets: Uint32Array.from([...layerStarts, n]),
    layerZ: Float32Array.from(layerZs),
    layerHeights: Float32Array.from(layerZs.map(() => 0.2)),
    objectIndices,
    segmentFlags,
  };
}

describe("gcodeWriter", () => {
  it("tracks Z-hop and retraction strictly so extrusion never happens retracted or mid-air", () => {
    const preview = makePreview(
      [
        { x1: 10, y1: 10, x2: 30, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
        { x1: 30, y1: 10, x2: 60, y2: 10, z: 0.2, type: "travel", speed: 500 },
        // Starts at exact endpoint of travel on same Z=0.2 (the old bug case!)
        { x1: 60, y1: 10, x2: 80, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
      ],
      [0],
      [0.2]
    );
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [{ id: 1, name: "Box", bbox: [10, 10, 80, 20] }],
      printer: makePrinter(),
      filaments: [makeFilament()],
      process: makeProcess({ others: { ...makeProcess().others, zHopMm: 0.4 } }),
      estimatedSeconds: 10,
      totalFilamentLengthMm: 10,
      totalFilamentWeightG: 0.1,
    });

    // Simulate Z & E state machine
    let z = 0;
    let e = 0;
    let maxE = 0;
    for (const raw of gcode.split("\n")) {
      const line = raw.trim();
      if (!line || line.startsWith(";")) continue;
      if (line.startsWith("G0 ") || line.startsWith("G1 ")) {
        const zm = line.match(/Z(-?\d+(?:\.\d+)?)/);
        if (zm) z = parseFloat(zm[1]);
        const em = line.match(/E(-?\d+(?:\.\d+)?)/);
        const hasXY = /X-?\d/.test(line) || /Y-?\d/.test(line);
        if (em) {
          const nextE = parseFloat(em[1]);
          if (hasXY && nextE > e) {
            // Every extrusion move must be at layer Z=0.2 (not Z=0.6!) and un-retracted (nextE > maxE)
            expect(z).toBeCloseTo(0.2, 3);
            expect(nextE).toBeGreaterThan(maxE);
          }
          e = nextE;
          if (e > maxE) maxE = e;
        }
      }
    }
    expect(maxE).toBeGreaterThan(0);
  });

  it("uses actual first-used filament slot for start G-code and gates M141 by hasChamberHeater", () => {
    const preview = makePreview(
      [{ x1: 10, y1: 10, x2: 20, y2: 10, z: 0.2, type: "outer_wall", speed: 50, slot: 1 }],
      [0],
      [0.2]
    );
    const fil0 = makeFilament({ id: "pla", material: "PLA", nozzleTempFirstLayer: 220, chamberTemp: 0 });
    const fil1 = makeFilament({ id: "abs", material: "ABS", nozzleTempFirstLayer: 260, chamberTemp: 55 });

    const gcodeNoChamber = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter({ hasChamberHeater: false }),
      filaments: [fil0, fil1],
      process: makeProcess(),
      estimatedSeconds: 10,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    expect(gcodeNoChamber).toContain("M104 S260");
    expect(gcodeNoChamber).not.toContain("M141");

    const gcodeWithChamber = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter({ hasChamberHeater: true }),
      filaments: [fil0, fil1],
      process: makeProcess(),
      estimatedSeconds: 10,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    expect(gcodeWithChamber).toContain("M141 S55");
    expect(gcodeWithChamber).toContain("M141 S0");
  });

  it("drops first-layer temps only after raft layers AND first model layer end", () => {
    const preview = makePreview(
      [
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.2, type: "raft", speed: 50 },
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.4, type: "raft", speed: 50 },
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.6, type: "outer_wall", speed: 50 },
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.8, type: "outer_wall", speed: 100 },
      ],
      [0, 1, 2, 3],
      [0.2, 0.4, 0.6, 0.8]
    );
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter(),
      filaments: [makeFilament({ nozzleTempFirstLayer: 225, nozzleTemp: 205 })],
      process: makeProcess({ others: { ...makeProcess().others, adhesion: "raft", raftLayers: 2 } }),
      estimatedSeconds: 20,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    const layers = gcode.split("; LAYER_CHANGE").slice(1);
    expect(layers[0]).not.toContain("M104 S205");
    expect(layers[1]).not.toContain("M104 S205");
    expect(layers[2]).not.toContain("M104 S205");
    expect(layers[3]).toContain("M104 S205");
  });

  it("emits Bambu vs Klipper headers, M73 L/M991, PA, per-role accel, relative E, and origin center transform", () => {
    const preview = makePreview(
      [
        { x1: 110, y1: 110, x2: 130, y2: 110, z: 0.2, type: "outer_wall", speed: 100 },
        { x1: 130, y1: 110, x2: 150, y2: 110, z: 0.4, type: "top_solid", speed: 100 },
      ],
      [0, 1],
      [0.2, 0.4]
    );
    const proc = makeProcess({
      outerWallAccelMmS2: 5000,
      topSurfaceAccelMmS2: 2000,
      initialLayerAccelMmS2: 500,
    });
    const fil = makeFilament({ pressureAdvance: 0.032 });

    const bambuGcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter({ brand: "bambulab", gcodeFlavor: "marlin", origin: "bottom-left" }),
      filaments: [fil],
      process: proc,
      estimatedSeconds: 15,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    expect(bambuGcode).toContain("; HEADER_BLOCK_START");
    expect(bambuGcode).toContain("; CONFIG_BLOCK_START");
    expect(bambuGcode).toContain("; EXECUTABLE_BLOCK_START");
    expect(bambuGcode).toContain("M73 L1");
    expect(bambuGcode).toContain("M991 S0 P0");
    expect(bambuGcode).toContain("M900 K0.0320");
    expect(bambuGcode).toContain("M204 S500");
    expect(bambuGcode).toContain("M204 S2000");
    expect(bambuGcode).toContain("M82");
    expect(bambuGcode).toContain("X130.000 Y110.000");

    const klipperGcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [{ id: 1, name: "Part A", bbox: [110, 110, 150, 120] }],
      printer: makePrinter({
        brand: "flashforge",
        modelId: "Adventurer5M",
        modelCode: "AD5M",
        gcodeFlavor: "klipper",
        origin: "center",
        bedWidth: 220,
        bedDepth: 220,
        supportsExcludeObject: true,
        thumbnailSpec: [{ width: 140, height: 110, format: "PNG" }],
      }),
      filaments: [fil],
      process: { ...proc, excludeObject: true },
      estimatedSeconds: 15,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
      thumbnailPng: new Uint8Array([137, 80, 78, 71]),
    });
    expect(klipperGcode).toContain("; thumbnail begin 140x110");
    expect(klipperGcode).toContain("M83");
    expect(klipperGcode).toContain("G92 E0");
    expect(klipperGcode).toContain("SET_PRESSURE_ADVANCE ADVANCE=0.0320");
    expect(klipperGcode).toContain("SET_VELOCITY_LIMIT ACCEL=500");
    expect(klipperGcode).toContain("SET_VELOCITY_LIMIT ACCEL=2000");
    expect(klipperGcode).toContain("EXCLUDE_OBJECT_DEFINE NAME=Part_A_id_1");
    expect(klipperGcode).toContain("EXCLUDE_OBJECT_START NAME=Part_A_id_1");
    expect(klipperGcode).toContain("EXCLUDE_OBJECT_END NAME=Part_A_id_1");
    // X=130 shifted by -110 => X=20.000, Y=110 shifted by -110 => Y=0.000
    expect(klipperGcode).toContain("X20.000 Y0.000");
  });

  it("clamps extrusion speed by max volumetric speed and applies minLayerTimeS cooling slowdown", () => {
    const preview = makePreview(
      [
        { x1: 0, y1: 0, x2: 10, y2: 0, z: 0.2, type: "outer_wall", speed: 500 },
        // Layer 1: very short (10mm) at high speed => triggers MVS clamp then minLayerTimeS slowdown
        { x1: 10, y1: 0, x2: 20, y2: 0, z: 0.4, type: "outer_wall", speed: 500 },
      ],
      [0, 1],
      [0.2, 0.4]
    );
    const fil = makeFilament({
      maxVolumetricSpeedMm3S: 8.4, // 8.4 / (0.42 * 0.2) = 100 mm/s max
      minLayerTimeS: 2.0, // 10mm @ 100 mm/s = 0.1s < 2.0s => slows down to floor 15 mm/s
      slowDownMinSpeedMmS: 15,
    });
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter(),
      filaments: [fil],
      process: makeProcess(),
      estimatedSeconds: 5,
      totalFilamentLengthMm: 2,
      totalFilamentWeightG: 0.01,
    });
    const layers = gcode.split("; LAYER_CHANGE").slice(1);
    // Layer 0: MVS clamped to 100 mm/s => F6000
    expect(layers[0]).toContain("F6000");
    // Layer 1: slowed down to floor 15 mm/s => F900
    expect(layers[1]).toContain("F900");
  });

  it("boosts cooling fan on overhang/bridge segments and emits wipe-on-retract", () => {
    const preview = makePreview(
      [
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.4, type: "outer_wall", speed: 50 },
        {
          x1: 20,
          y1: 10,
          x2: 30,
          y2: 10,
          z: 0.4,
          type: "outer_wall",
          speed: 30,
          flag: SEGMENT_FLAG_OVERHANG,
        },
        { x1: 30, y1: 10, x2: 50, y2: 10, z: 0.4, type: "travel", speed: 500 },
        {
          x1: 50,
          y1: 10,
          x2: 60,
          y2: 10,
          z: 0.4,
          type: "bottom_solid",
          speed: 25,
          flag: SEGMENT_FLAG_BRIDGE,
        },
      ],
      [0, 1],
      [0.2, 0.4]
    );
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter(),
      filaments: [makeFilament({ fanMinPct: 40, fanMaxPct: 60, overhangFanSpeedPct: 100, closeFanFirstLayers: 1 })],
      process: makeProcess({ wipeOnRetract: true, wipeDistanceMm: 2 }),
      estimatedSeconds: 10,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    // Layer 0 fan off (S0), Layer 1 starts at S102 (40%), overhang boosts to S255 (100%)
    expect(gcode).toContain("M106 S0");
    expect(gcode).toContain("M106 S102");
    expect(gcode).toContain("M106 S255");
    // Wipe moves backwards along (30,10)->(20,10) by 2mm => X28.000
    expect(gcode).toContain("G1 X28.000 Y10.000 E");
  });

  it("fits G2/G3 arcs when enableArcFitting is true", () => {
    const pts: Array<[number, number]> = [];
    const r = 10;
    for (let i = 0; i <= 16; i++) {
      const a = (i / 16) * (Math.PI / 2);
      pts.push([r * Math.cos(a), r * Math.sin(a)]);
    }
    const fit = fitCircleArc(pts, 0.05);
    expect(fit).not.toBeNull();
    expect(fit!.radius).toBeCloseTo(10, 2);
    expect(fit!.cw).toBe(false);

    const segs = pts.slice(0, -1).map((p, i) => ({
      x1: p[0],
      y1: p[1],
      x2: pts[i + 1][0],
      y2: pts[i + 1][1],
      z: 0.2,
      type: "outer_wall" as const,
      speed: 60,
    }));
    const preview = makePreview(segs, [0], [0.2]);
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter(),
      filaments: [makeFilament()],
      process: makeProcess({ enableArcFitting: true, arcResolutionMm: 0.05 }),
      estimatedSeconds: 5,
      totalFilamentLengthMm: 3,
      totalFilamentWeightG: 0.05,
    });
    expect(gcode).toMatch(/G3 X0\.000 Y10\.000 I-10\.000 J0\.000 E/);
  });

  it("resets eTotal on M82 when layerChangeGcode emits G92 E0 and clears wipe source after non-extrusion moves", () => {
    const preview = makePreview(
      [
        { x1: 10, y1: 10, x2: 30, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
        { x1: 30, y1: 10, x2: 50, y2: 10, z: 0.4, type: "outer_wall", speed: 50 },
        // Short non-extrusion shift (0.8mm <= 1.2mm retract threshold), then a long travel retract
        { x1: 50.8, y1: 10, x2: 55.8, y2: 10, z: 0.4, type: "outer_wall", speed: 50 },
        // Test wipe clear separately on layer 1: move 0.8mm then immediately do a travel
      ],
      [0, 1],
      [0.2, 0.4]
    );
    const gcode = writeGcodeFromBuffers({
      preview,
      objectsMeta: [],
      printer: makePrinter({ layerChangeGcode: "g92 e0" }),
      filaments: [makeFilament()],
      process: makeProcess({ useRelativeE: false, wipeOnRetract: true, wipeDistanceMm: 2 }),
      estimatedSeconds: 10,
      totalFilamentLengthMm: 5,
      totalFilamentWeightG: 0.1,
    });
    const layers = gcode.split("; LAYER_CHANGE").slice(1);
    const layer2Ext = layers[1].match(/G1 X50\.000 Y10\.000 E(-?\d+(?:\.\d+)?)/);
    expect(layer2Ext).not.toBeNull();
    // Layer 2 starts from E=0 after G92 E0 (a 20mm extrusion at 0.2*0.42 is ~0.68mm, NOT ~1.36mm!)
    expect(parseFloat(layer2Ext![1])).toBeLessThan(1.0);

    // Non-extrusion short shift followed by travel must NOT wipe back to the old extrusion end
    const wipePreview = makePreview(
      [
        { x1: 10, y1: 10, x2: 20, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
        { x1: 20.8, y1: 10, x2: 20.8, y2: 10, z: 0.2, type: "outer_wall", speed: 50 },
        { x1: 20.8, y1: 10, x2: 50, y2: 10, z: 0.2, type: "travel", speed: 500 },
      ],
      [0],
      [0.2]
    );
    const wipeGcode = writeGcodeFromBuffers({
      preview: wipePreview,
      objectsMeta: [],
      printer: makePrinter(),
      filaments: [makeFilament()],
      process: makeProcess({ useRelativeE: false, wipeOnRetract: true, wipeDistanceMm: 2 }),
      estimatedSeconds: 5,
      totalFilamentLengthMm: 2,
      totalFilamentWeightG: 0.05,
    });
    // Must retract in place (no G1 X18.000 wipe jump back past the 0.8mm shift)
    expect(wipeGcode).not.toContain("G1 X18.000");
  });
});
