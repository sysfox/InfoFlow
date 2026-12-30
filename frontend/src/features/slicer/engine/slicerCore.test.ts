import { describe, expect, it } from "vitest";
import { makeRectPolygon, type Polygon2D } from "./geometry2d";
import {
  preparePlateContext,
  selectSeamStartIndex,
  slicePlate,
  transformObjectToBedWorld,
} from "./slicerCore";
import { computeSupportColumns } from "./supports";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type PrinterProfile,
  type ProcessProfile,
  type SerializedSceneObject,
} from "./types";

function makeBoxTriangles(x0: number, y0: number, z0: number, x1: number, y1: number, z1: number): Float32Array {
  const tris: number[] = [];
  const push = (
    a: [number, number, number],
    b: [number, number, number],
    c: [number, number, number]
  ) => {
    tris.push(a[0], a[1], a[2], b[0], b[1], b[2], c[0], c[1], c[2]);
  };
  const p000: [number, number, number] = [x0, y0, z0];
  const p100: [number, number, number] = [x1, y0, z0];
  const p110: [number, number, number] = [x1, y1, z0];
  const p010: [number, number, number] = [x0, y1, z0];
  const p001: [number, number, number] = [x0, y0, z1];
  const p101: [number, number, number] = [x1, y0, z1];
  const p111: [number, number, number] = [x1, y1, z1];
  const p011: [number, number, number] = [x0, y1, z1];

  // Bottom (-Z)
  push(p000, p010, p110);
  push(p000, p110, p100);
  // Top (+Z)
  push(p001, p101, p111);
  push(p001, p111, p011);
  // Front (-Y)
  push(p000, p100, p101);
  push(p000, p101, p001);
  // Back (+Y)
  push(p010, p011, p111);
  push(p010, p111, p110);
  // Left (-X)
  push(p000, p001, p011);
  push(p000, p011, p010);
  // Right (+X)
  push(p100, p110, p111);
  push(p100, p111, p101);
  return Float32Array.from(tris);
}

function concatFloat32(a: Float32Array, b: Float32Array): Float32Array {
  const out = new Float32Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

function makeHollowSquareTriangles(outerHalf: number, innerHalf: number, height: number): Float32Array {
  // Single manifold square tube: 1 CCW outer loop + 1 CW inner hole (no internal divider walls).
  const tris: number[] = [];
  const push = (
    a: [number, number, number],
    b: [number, number, number],
    c: [number, number, number]
  ) => {
    tris.push(a[0], a[1], a[2], b[0], b[1], b[2], c[0], c[1], c[2]);
  };
  const o: [number, number][] = [
    [-outerHalf, -outerHalf],
    [outerHalf, -outerHalf],
    [outerHalf, outerHalf],
    [-outerHalf, outerHalf],
  ];
  const h: [number, number][] = [
    [-innerHalf, -innerHalf],
    [innerHalf, -innerHalf],
    [innerHalf, innerHalf],
    [-innerHalf, innerHalf],
  ];
  for (let i = 0; i < 4; i++) {
    const j = (i + 1) % 4;
    // Outer vertical wall (outward normal)
    push([o[i][0], o[i][1], 0], [o[j][0], o[j][1], 0], [o[j][0], o[j][1], height]);
    push([o[i][0], o[i][1], 0], [o[j][0], o[j][1], height], [o[i][0], o[i][1], height]);
    // Inner hole vertical wall (inward-facing toward hole)
    push([h[j][0], h[j][1], 0], [h[i][0], h[i][1], 0], [h[i][0], h[i][1], height]);
    push([h[j][0], h[j][1], 0], [h[i][0], h[i][1], height], [h[j][0], h[j][1], height]);
    // Top cap (+Z)
    push([o[i][0], o[i][1], height], [o[j][0], o[j][1], height], [h[j][0], h[j][1], height]);
    push([o[i][0], o[i][1], height], [h[j][0], h[j][1], height], [h[i][0], h[i][1], height]);
    // Bottom cap (-Z)
    push([o[j][0], o[j][1], 0], [o[i][0], o[i][1], 0], [h[i][0], h[i][1], 0]);
    push([o[j][0], o[j][1], 0], [h[i][0], h[i][1], 0], [h[j][0], h[j][1], 0]);
  }
  return Float32Array.from(tris);
}

function basePrinter(): PrinterProfile {
  return {
    id: "p1",
    brand: "bambulab",
    modelId: "X1C",
    modelCode: "BL-P001",
    name: "X1C",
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
    startGcode: "G28",
    endGcode: "M104 S0",
    layerChangeGcode: "",
    toolChangeGcode: "T{next_extruder}",
  };
}

function baseFilament(slot = 0): FilamentProfile {
  return {
    id: `pla-${slot}`,
    name: `PLA ${slot}`,
    material: "PLA",
    color: slot === 0 ? "#ffffff" : "#ff0000",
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
  };
}

function baseProcess(overrides: Partial<ProcessProfile> = {}): ProcessProfile {
  return {
    id: "proc",
    name: "0.20mm",
    quality: {
      layerHeight: 0.2,
      firstLayerHeight: 0.2,
      lineWidth: 0.42,
      outerWallLineWidth: 0.42,
      seamPosition: "aligned",
    },
    strength: {
      wallLoops: 2,
      topShellLayers: 2,
      bottomShellLayers: 2,
      infillDensityPct: 15,
      infillPattern: "rectilinear",
      wallOrder: "inner_first",
    },
    speed: {
      outerWallMmS: 150,
      innerWallMmS: 200,
      infillMmS: 200,
      topBottomMmS: 150,
      supportMmS: 120,
      firstLayerMmS: 50,
      travelMmS: 400,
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
      brimWidthMm: 4,
      skirtLoops: 1,
      skirtDistanceMm: 2,
      raftLayers: 0,
      zHopMm: 0.4,
      wipeTowerEnabled: true,
      wipeTowerWidthMm: 25,
      flushVolumeMm3: 240,
    },
    ...overrides,
  };
}

function makeObj(tris: Float32Array, overrides: Partial<SerializedSceneObject> = {}): SerializedSceneObject {
  return {
    id: "obj-1",
    objectNumericId: 1,
    name: "Obj",
    plateIndex: 0,
    filamentSlot: 0,
    visible: true,
    position: [0, 0, 0],
    rotation: [0, 0, 0],
    scale: [1, 1, 1],
    mirror: [false, false, false],
    triangles: tris,
    normals: new Float32Array(tris.length),
    ...overrides,
  };
}

describe("slicerCore & supports", () => {
  it("flips triangle winding when mirrored/negatively scaled so normals remain outward", () => {
    const tris = makeBoxTriangles(-5, -5, 0, 5, 5, 10);
    const obj = makeObj(tris, { mirror: [true, false, false] });
    const world = transformObjectToBedWorld(obj, 256, 256);

    // Find top horizontal triangles (all Z ≈ 10) and verify their normal points +Z!
    let topCount = 0;
    for (let i = 0; i < world.worldTris.length; i += 9) {
      const z1 = world.worldTris[i + 2];
      const z2 = world.worldTris[i + 5];
      const z3 = world.worldTris[i + 8];
      if (z1 > 9.9 && z2 > 9.9 && z3 > 9.9) {
        const ux = world.worldTris[i + 3] - world.worldTris[i];
        const uy = world.worldTris[i + 4] - world.worldTris[i + 1];
        const vx = world.worldTris[i + 6] - world.worldTris[i];
        const vy = world.worldTris[i + 7] - world.worldTris[i + 1];
        const nz = ux * vy - uy * vx;
        expect(nz).toBeGreaterThan(0);
        topCount++;
      }
    }
    expect(topCount).toBe(2);
  });

  it("generates brim only around outer contours and never inside holes", () => {
    const tris = makeHollowSquareTriangles(20, 10, 2);
    const result = slicePlate({
      plateIndex: 0,
      objects: [makeObj(tris)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess({ others: { ...baseProcess().others, adhesion: "brim", brimWidthMm: 4 } }),
    });

    const brimId = LINE_TYPE_TO_ID.brim;
    let brimCount = 0;
    const cx = 128;
    const cy = 128;
    for (let i = 0; i < result.preview.lineTypes.length; i++) {
      if (result.preview.lineTypes[i] === brimId) {
        brimCount++;
        const x1 = result.preview.positions[i * 6];
        const y1 = result.preview.positions[i * 6 + 1];
        const distFromCenter = Math.max(Math.abs(x1 - cx), Math.abs(y1 - cy));
        // Must lie outside the outer wall (> 20mm from center), never inside the hole (< 10mm)!
        expect(distFromCenter).toBeGreaterThan(19.5);
      }
    }
    expect(brimCount).toBeGreaterThan(0);
  });

  it("selects real nearest and aligned seam indices instead of vertex 0", () => {
    const sq: Polygon2D = makeRectPolygon(50, 50, 20, 20); // corners: (40,40), (60,40), (60,60), (40,60)
    // Nearest to (61, 61) must pick index 2 -> (60, 60)
    expect(selectSeamStartIndex(sq, "nearest", 0.2, 61, 61, true)).toBe(2);
    // Aligned prefers sharpest corner + back (+Y) -> index 2 or 3 (both have Y=60)
    const alignedIdx = selectSeamStartIndex(sq, "aligned", 0.2, 0, 0, false);
    expect(sq[alignedIdx][1]).toBe(60);
  });

  it("detects mid-height stepped shelves and generates top solid skins there", () => {
    // Bottom wide base: 40x40 up to Z=2.0; top narrow tower: 14x14 from Z=2.0 to Z=4.0
    const base = makeBoxTriangles(-20, -20, 0, 20, 20, 2.0);
    const tower = makeBoxTriangles(-7, -7, 2.0, 7, 7, 4.0);
    const stepped = concatFloat32(base, tower);

    const result = slicePlate({
      plateIndex: 0,
      objects: [makeObj(stepped)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess(),
      skipGcode: true,
    });

    // Around layer Z=1.8 (layer index ~8, well below global top Z=4.0), shelf must have top_solid segments!
    const topSolidId = LINE_TYPE_TO_ID.top_solid;
    let midShelfTopSolid = 0;
    for (let li = 0; li < result.preview.layerZ.length; li++) {
      const z = result.preview.layerZ[li];
      if (z >= 1.5 && z <= 2.05) {
        const s = result.preview.layerOffsets[li];
        const e = result.preview.layerOffsets[li + 1];
        for (let i = s; i < e; i++) {
          if (result.preview.lineTypes[i] === topSolidId) midShelfTopSolid++;
        }
      }
    }
    expect(midShelfTopSolid).toBeGreaterThan(0);
  });

  it("applies elephant foot compensation inward on layer 0 outer contours without collapsing tiny parts", () => {
    const big = makeBoxTriangles(-10, -10, 0, 10, 10, 1.0);
    const resNormal = slicePlate({
      plateIndex: 0,
      objects: [makeObj(big)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess({ elephantFootCompMm: 0 }),
      skipGcode: true,
    });
    const resComp = slicePlate({
      plateIndex: 0,
      objects: [makeObj(big)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess({ elephantFootCompMm: 0.3 }),
      skipGcode: true,
    });

    const maxOuterX = (res: typeof resNormal) => {
      let mx = -Infinity;
      const s = res.preview.layerOffsets[0];
      const e = res.preview.layerOffsets[1];
      for (let i = s; i < e; i++) {
        if (res.preview.lineTypes[i] === LINE_TYPE_TO_ID.outer_wall) {
          mx = Math.max(mx, res.preview.positions[i * 6], res.preview.positions[i * 6 + 3]);
        }
      }
      return mx;
    };
    expect(maxOuterX(resComp)).toBeLessThan(maxOuterX(resNormal) - 0.2);

    // Tiny part (1x1mm) must still produce outer wall segments cleanly
    const tiny = makeBoxTriangles(-0.5, -0.5, 0, 0.5, 0.5, 0.6);
    const resTiny = slicePlate({
      plateIndex: 0,
      objects: [makeObj(tiny)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess({ elephantFootCompMm: 0.5 }),
      skipGcode: true,
    });
    expect(resTiny.preview.lineTypes.length).toBeGreaterThan(0);
  });

  it("slows down and tags overhanging outer wall segments", () => {
    // Lower narrow pedestal (8x8, Z=0..1.0) supporting wide top block (24x24, Z=1.0..2.0)
    const pedestal = makeBoxTriangles(-4, -4, 0, 4, 4, 1.0);
    const top = makeBoxTriangles(-12, -12, 1.0, 12, 12, 2.0);
    const tShape = concatFloat32(pedestal, top);

    const result = slicePlate({
      plateIndex: 0,
      objects: [makeObj(tShape)],
      printer: basePrinter(),
      filaments: [baseFilament()],
      process: baseProcess({
        enableOverhangSpeed: true,
        overhangSpeedsMmS: [80, 50, 30, 10],
      }),
      skipGcode: true,
    });

    const ext = result.preview as typeof result.preview & { segmentFlags?: Uint8Array };
    let overhangWalls = 0;
    let slowedWall = false;
    for (let i = 0; i < result.preview.lineTypes.length; i++) {
      if (result.preview.lineTypes[i] === LINE_TYPE_TO_ID.outer_wall) {
        if ((ext.segmentFlags?.[i] ?? 0) > 0) overhangWalls++;
        if (result.preview.speeds[i] <= 30) slowedWall = true;
      }
    }
    expect(overhangWalls).toBeGreaterThan(0);
    expect(slowedWall).toBe(true);
  });

  it("scales wipe tower depth from flushVolumeMm3", () => {
    const o1 = makeObj(makeBoxTriangles(-5, -5, 0, 5, 5, 1), { id: "a", objectNumericId: 1, filamentSlot: 0 });
    const o2 = makeObj(makeBoxTriangles(15, -5, 0, 25, 5, 1), { id: "b", objectNumericId: 2, filamentSlot: 1 });
    const ctxSmall = preparePlateContext({
      plateIndex: 0,
      objects: [o1, o2],
      printer: basePrinter(),
      filaments: [baseFilament(0), baseFilament(1)],
      process: baseProcess({ others: { ...baseProcess().others, wipeTowerEnabled: true, flushVolumeMm3: 100 } }),
    });
    const ctxLarge = preparePlateContext({
      plateIndex: 0,
      objects: [o1, o2],
      printer: basePrinter(),
      filaments: [baseFilament(0), baseFilament(1)],
      process: baseProcess({ others: { ...baseProcess().others, wipeTowerEnabled: true, flushVolumeMm3: 300 } }),
    });
    expect(ctxLarge.towerD).toBeGreaterThan(ctxSmall.towerD);
  });

  it("clamps supports so they rest on lower model surfaces instead of piercing through", () => {
    // Lower platform Z=0..4, gap Z=4..8, upper overhanging deck Z=8..10
    const lower = makeBoxTriangles(0, 0, 0, 20, 20, 4);
    const upper = makeBoxTriangles(0, 0, 8, 20, 20, 10);
    const combined = concatFloat32(lower, upper);
    const layerZ = Array.from({ length: 50 }, (_, i) => (i + 1) * 0.2); // 0.2..10.0

    const normal = computeSupportColumns(combined, 45, 0.3, 0.2, layerZ, "normal", 2, 0.2);
    // Support MUST NOT exist inside lower platform (layerZ < 4.0)
    for (let l = 0; l < layerZ.length; l++) {
      if (layerZ[l] < 3.9) {
        expect(normal[l].regularPolys.length).toBe(0);
        expect(normal[l].interfacePolys.length).toBe(0);
      }
    }
    // Support MUST exist in the gap between Z=4.2 and Z=7.8
    const midCount = normal.filter((_, l) => layerZ[l] >= 4.4 && layerZ[l] <= 7.6 && normal[l].regularPolys.length > 0).length;
    expect(midCount).toBeGreaterThan(0);

    // With buildplateOnly: true, overhangs blocked by lower platform are skipped
    const bpOnly = computeSupportColumns(combined, 45, 0.3, 0.2, layerZ, "normal", 2, 0.2, {
      buildplateOnly: true,
    });
    expect(bpOnly.every((layer) => layer.regularPolys.length === 0 && layer.interfacePolys.length === 0)).toBe(true);
  });
});
