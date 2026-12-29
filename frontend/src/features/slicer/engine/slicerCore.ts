import {
  generateInfillSegments,
  generateSolidRectilinear,
  makeRectPolygon,
  offsetPolygons,
  polygonsBBox,
  sliceTrianglesAtZ,
  type Polygon2D,
  type Segment2D,
} from "./geometry2d";
import { writeGcode, type GcodeLayer, type GcodeMove } from "./gcodeWriter";
import { computeSupportColumns } from "./supports";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type FilamentUsageStat,
  type PlateObjectMeta,
  type PlateSliceOutput,
  type SerializedSceneObject,
  type SlicePlateInput,
  type SliceProgress,
  type ToolpathLineType,
} from "./types";

function eulerXYZToMatrix(rx: number, ry: number, rz: number): number[] {
  const cx = Math.cos(rx);
  const sx = Math.sin(rx);
  const cy = Math.cos(ry);
  const sy = Math.sin(ry);
  const cz = Math.cos(rz);
  const sz = Math.sin(rz);

  // Intrinsic XYZ (matches Three.js default Euler order 'XYZ')
  return [
    cy * cz, -cy * sz, sy,
    cx * sz + sx * sy * cz, cx * cz - sx * sy * sz, -sx * cy,
    sx * sz - cx * sy * cz, sx * cz + cx * sy * sz, cx * cy,
  ];
}

function transformObjectToBedWorld(
  obj: SerializedSceneObject,
  bedWidth: number,
  bedDepth: number
): { worldTris: Float32Array; minX: number; minY: number; maxX: number; maxY: number; minZ: number; maxZ: number } {
  const src = obj.triangles;
  const out = new Float32Array(src.length);
  const [px, py, pz] = obj.position;
  const [sx0, sy0, sz0] = obj.scale;
  const sx = sx0 * (obj.mirror[0] ? -1 : 1);
  const sy = sy0 * (obj.mirror[1] ? -1 : 1);
  const sz = sz0 * (obj.mirror[2] ? -1 : 1);
  const m = eulerXYZToMatrix(obj.rotation[0], obj.rotation[1], obj.rotation[2]);

  let minX = Infinity;
  let minY = Infinity;
  let minZ = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  let maxZ = -Infinity;

  // First pass: rotate & scale
  for (let i = 0; i < src.length; i += 3) {
    const x = src[i] * sx;
    const y = src[i + 1] * sy;
    const z = src[i + 2] * sz;
    const wx = m[0] * x + m[1] * y + m[2] * z;
    const wy = m[3] * x + m[4] * y + m[5] * z;
    const wz = m[6] * x + m[7] * y + m[8] * z;
    out[i] = wx;
    out[i + 1] = wy;
    out[i + 2] = wz;
    if (wz < minZ) minZ = wz;
  }

  // Seat object bottom cleanly on bed (Z=0 + user pz offset >= 0), shifted to [0..bedW] x [0..bedD]
  const zOffset = -minZ + Math.max(0, pz);
  const halfW = bedWidth * 0.5;
  const halfD = bedDepth * 0.5;
  minZ = Infinity;

  for (let i = 0; i < out.length; i += 3) {
    const wx = out[i] + px + halfW;
    const wy = out[i + 1] + py + halfD;
    const wz = out[i + 2] + zOffset;
    out[i] = wx;
    out[i + 1] = wy;
    out[i + 2] = wz;
    if (wx < minX) minX = wx;
    if (wy < minY) minY = wy;
    if (wz < minZ) minZ = wz;
    if (wx > maxX) maxX = wx;
    if (wy > maxY) maxY = wy;
    if (wz > maxZ) maxZ = wz;
  }

  return { worldTris: out, minX, minY, maxX, maxY, minZ, maxZ };
}

function buildZBuckets(worldTris: Float32Array, layerZ: number[]): number[][] {
  const buckets: number[][] = Array.from({ length: layerZ.length }, () => []);
  const triCount = Math.floor(worldTris.length / 9);
  for (let t = 0; t < triCount; t++) {
    const b = t * 9;
    const z1 = worldTris[b + 2];
    const z2 = worldTris[b + 5];
    const z3 = worldTris[b + 8];
    const lo = Math.min(z1, z2, z3);
    const hi = Math.max(z1, z2, z3);
    // Binary search first layer >= lo
    let l = 0;
    let r = layerZ.length;
    while (l < r) {
      const mid = (l + r) >>> 1;
      if (layerZ[mid] < lo - 1e-4) l = mid + 1;
      else r = mid;
    }
    for (let li = l; li < layerZ.length && layerZ[li] <= hi + 1e-4; li++) {
      buckets[li].push(t);
    }
  }
  return buckets;
}

function emitPolygonMoves(
  dst: GcodeMove[],
  poly: Polygon2D,
  lineType: ToolpathLineType,
  z: number,
  speedMmS: number,
  filamentSlot: number,
  seamPosition: string,
  objectName?: string,
  objectNumericId?: number
): void {
  const n = poly.length;
  if (n < 2) return;

  // Choose seam start index
  let start = 0;
  if (seamPosition === "back") {
    let bestY = -Infinity;
    for (let i = 0; i < n; i++) {
      if (poly[i][1] > bestY) {
        bestY = poly[i][1];
        start = i;
      }
    }
  } else if (seamPosition === "random") {
    start = Math.floor(Math.abs(z * 13.37)) % n;
  }

  for (let i = 0; i < n; i++) {
    const a = poly[(start + i) % n];
    const b = poly[(start + i + 1) % n];
    if (Math.hypot(b[0] - a[0], b[1] - a[1]) < 0.01) continue;
    dst.push({
      lineType,
      x1: a[0],
      y1: a[1],
      x2: b[0],
      y2: b[1],
      z,
      speedMmS,
      filamentSlot,
      objectName,
      objectNumericId,
    });
  }
}

function emitSegmentsMoves(
  dst: GcodeMove[],
  segs: Segment2D[],
  lineType: ToolpathLineType,
  z: number,
  speedMmS: number,
  filamentSlot: number,
  objectName?: string,
  objectNumericId?: number
): void {
  for (const [a, b] of segs) {
    if (Math.hypot(b[0] - a[0], b[1] - a[1]) < 0.02) continue;
    dst.push({
      lineType,
      x1: a[0],
      y1: a[1],
      x2: b[0],
      y2: b[1],
      z,
      speedMmS,
      filamentSlot,
      objectName,
      objectNumericId,
    });
  }
}

export function slicePlate(
  input: SlicePlateInput,
  onProgress?: (p: SliceProgress) => void
): PlateSliceOutput {
  const { plateIndex, printer, filaments, process, thumbnailPng } = input;
  const visibleObjects = input.objects.filter((o) => o.visible && o.plateIndex === plateIndex);
  const warnings: string[] = [];

  if (visibleObjects.length === 0) {
    throw new Error("No visible objects on the selected plate");
  }

  onProgress?.({ plateIndex, stage: "prepare", current: 0, total: visibleObjects.length });

  const layerH = Math.max(0.04, process.quality.layerHeight);
  const firstLayerH = Math.max(0.08, process.quality.firstLayerHeight);
  const lineWidth = Math.max(0.2, process.quality.lineWidth);
  const outerLineWidth = Math.max(0.2, process.quality.outerWallLineWidth);
  const raftLayers = process.others.adhesion === "raft" ? Math.max(1, process.others.raftLayers) : 0;
  const raftHeight = raftLayers * firstLayerH;

  const prepared = visibleObjects.map((obj, idx) => {
    onProgress?.({ plateIndex, stage: "prepare", current: idx + 1, total: visibleObjects.length });
    const world = transformObjectToBedWorld(obj, printer.bedWidth, printer.bedDepth);
    // Shift up if raft enabled
    if (raftHeight > 0) {
      for (let i = 2; i < world.worldTris.length; i += 3) {
        world.worldTris[i] += raftHeight;
      }
      world.minZ += raftHeight;
      world.maxZ += raftHeight;
    }
    if (world.minX < 0 || world.minY < 0 || world.maxX > printer.bedWidth || world.maxY > printer.bedDepth) {
      warnings.push(`Object "${obj.name}" extends outside the build plate`);
    }
    if (world.maxZ > printer.bedHeight) {
      warnings.push(`Object "${obj.name}" exceeds printer max height (${printer.bedHeight} mm)`);
    }
    return { obj, world };
  });

  const maxZ = prepared.reduce((acc, p) => Math.max(acc, p.world.maxZ), firstLayerH);
  const modelZ: number[] = [];
  const layerHeights: number[] = [];

  // Build raft layer heights first if requested
  let zCursor = 0;
  for (let r = 0; r < raftLayers; r++) {
    zCursor += firstLayerH;
    modelZ.push(zCursor);
    layerHeights.push(firstLayerH);
  }

  // Model layers
  let firstModel = true;
  while (zCursor + 0.01 < maxZ) {
    const h = firstModel ? firstLayerH : layerH;
    zCursor += h;
    if (zCursor > maxZ + h * 0.5) break;
    modelZ.push(zCursor);
    layerHeights.push(h);
    firstModel = false;
  }

  if (modelZ.length === 0) {
    modelZ.push(firstLayerH);
    layerHeights.push(firstLayerH);
  }

  const objectsMeta: PlateObjectMeta[] = prepared.map(({ obj, world }) => ({
    id: obj.objectNumericId,
    name: obj.name,
    bbox: [
      Number(world.minX.toFixed(2)),
      Number(world.minY.toFixed(2)),
      Number(world.maxX.toFixed(2)),
      Number(world.maxY.toFixed(2)),
    ],
  }));

  // Distinct filament slots used on this plate
  const usedSlots = Array.from(new Set(prepared.map((p) => Math.min(Math.max(0, p.obj.filamentSlot), Math.max(0, filaments.length - 1))))).sort((a, b) => a - b);
  const multiColor = usedSlots.length > 1;
  const wipeTowerActive = multiColor && process.others.wipeTowerEnabled;

  // Place wipe tower cleanly behind objects inside bed
  const plateBBox: [number, number, number, number] = [
    Math.min(...prepared.map((p) => p.world.minX)),
    Math.min(...prepared.map((p) => p.world.minY)),
    Math.max(...prepared.map((p) => p.world.maxX)),
    Math.max(...prepared.map((p) => p.world.maxY)),
  ];
  const towerW = Math.max(15, process.others.wipeTowerWidthMm);
  const towerD = 16;
  const towerX = Math.max(towerW * 0.5 + 4, Math.min(printer.bedWidth - towerW * 0.5 - 4, printer.bedWidth * 0.5));
  const towerY = Math.min(printer.bedDepth - towerD * 0.5 - 4, Math.max(plateBBox[3] + towerD * 0.5 + 10, printer.bedDepth * 0.8));

  // Build spatial Z buckets and slice all object contours across layers
  const objSlices: Polygon2D[][][] = prepared.map(({ world }) => {
    const buckets = buildZBuckets(world.worldTris, modelZ);
    return modelZ.map((z, li) => (li < raftLayers ? [] : sliceTrianglesAtZ(world.worldTris, z - layerHeights[li] * 0.5, buckets[li])));
  });

  // Compute support columns across plate if enabled
  const supportLayers = process.support.enabled
    ? prepared.map(({ world }, idx) => {
        onProgress?.({ plateIndex, stage: "support", current: idx + 1, total: prepared.length });
        return computeSupportColumns(
          world.worldTris,
          process.support.overhangAngleDeg,
          process.support.xyGapMm,
          process.support.zGapMm,
          modelZ,
          process.support.type,
          process.support.interfaceLayers,
          firstLayerH
        );
      })
    : [];

  const gcodeLayers: GcodeLayer[] = [];
  const totalLayers = modelZ.length;
  const firstLayerSpeed = process.speed.firstLayerMmS;

  for (let li = 0; li < totalLayers; li++) {
    onProgress?.({ plateIndex, stage: "layers", current: li + 1, total: totalLayers });
    const z = modelZ[li];
    const h = layerHeights[li];
    const isFirstPrintLayer = li === raftLayers;
    const moves: GcodeMove[] = [];

    // 1. Raft base layers
    if (li < raftLayers) {
      const raftPad = 4;
      const rect = makeRectPolygon(
        (plateBBox[0] + plateBBox[2]) * 0.5,
        (plateBBox[1] + plateBBox[3]) * 0.5,
        plateBBox[2] - plateBBox[0] + raftPad * 2,
        plateBBox[3] - plateBBox[1] + raftPad * 2
      );
      const segs = generateSolidRectilinear([rect], lineWidth * 1.4, li);
      emitSegmentsMoves(moves, segs, "raft", z, firstLayerSpeed, usedSlots[0]);
      gcodeLayers.push({ z, height: h, moves });
      continue;
    }

    // 2. Skirt or Brim on first model layer
    if (isFirstPrintLayer) {
      const allFirstPolys: Polygon2D[] = [];
      for (let oi = 0; oi < prepared.length; oi++) {
        allFirstPolys.push(...objSlices[oi][li]);
      }
      if (process.others.adhesion === "skirt" && process.others.skirtLoops > 0) {
        const bb = polygonsBBox(allFirstPolys);
        if (bb) {
          for (let loop = 0; loop < process.others.skirtLoops; loop++) {
            const dist = process.others.skirtDistanceMm + loop * lineWidth * 1.2;
            const skirtPoly = makeRectPolygon(
              (bb[0] + bb[2]) * 0.5,
              (bb[1] + bb[3]) * 0.5,
              bb[2] - bb[0] + dist * 2,
              bb[3] - bb[1] + dist * 2
            );
            emitPolygonMoves(moves, skirtPoly, "skirt", z, firstLayerSpeed, usedSlots[0], "aligned");
          }
        }
      } else if (process.others.adhesion === "brim" && process.others.brimWidthMm > 0) {
        const rings = Math.max(1, Math.min(20, Math.round(process.others.brimWidthMm / lineWidth)));
        for (let ri = rings; ri >= 1; ri--) {
          const brimPolys = offsetPolygons(allFirstPolys, ri * lineWidth);
          for (const bp of brimPolys) {
            emitPolygonMoves(moves, bp, "brim", z, firstLayerSpeed, usedSlots[0], "aligned");
          }
        }
      }
    }

    // 3. Supports (normal or tree)
    if (process.support.enabled) {
      const supportSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.supportMmS;
      for (let oi = 0; oi < supportLayers.length; oi++) {
        const sLayer = supportLayers[oi][li];
        if (!sLayer) continue;
        if (sLayer.regularPolys.length > 0) {
          const fill = generateInfillSegments(
            sLayer.regularPolys,
            "rectilinear",
            Math.max(10, process.support.densityPct),
            lineWidth,
            li,
            z
          );
          emitSegmentsMoves(moves, fill, "support", z, supportSpeed, usedSlots[0]);
          for (const sp of sLayer.regularPolys) {
            emitPolygonMoves(moves, sp, "support", z, supportSpeed, usedSlots[0], "aligned");
          }
        }
        if (sLayer.interfacePolys.length > 0) {
          const iface = generateSolidRectilinear(sLayer.interfacePolys, lineWidth * 1.15, li);
          emitSegmentsMoves(moves, iface, "support_interface", z, supportSpeed, usedSlots[0]);
        }
      }
    }

    // 4. Per-object walls, solid skins, sparse infill
    let lastSlot = usedSlots[0];
    for (let oi = 0; oi < prepared.length; oi++) {
      const { obj } = prepared[oi];
      const slot = Math.min(Math.max(0, obj.filamentSlot), Math.max(0, filaments.length - 1));
      const contours = objSlices[oi][li];
      if (contours.length === 0) continue;

      // Multi-color wipe tower purge when switching filaments
      if (wipeTowerActive && slot !== lastSlot) {
        const towerRect = makeRectPolygon(towerX, towerY, towerW, towerD);
        const towerSegs = generateSolidRectilinear([towerRect], lineWidth * 1.2, li);
        emitSegmentsMoves(moves, towerSegs, "wipe_tower", z, process.speed.infillMmS, slot);
        lastSlot = slot;
      }

      const wallLoops = Math.max(1, Math.min(12, process.strength.wallLoops));
      const outerPolys = offsetPolygons(contours, -outerLineWidth * 0.5);
      const effectiveOuter = outerPolys.length > 0 ? outerPolys : contours;

      const innerRings: Polygon2D[][] = [];
      let prevRing = effectiveOuter;
      for (let w = 1; w < wallLoops; w++) {
        const nextRing = offsetPolygons(prevRing, -lineWidth);
        if (nextRing.length === 0) break;
        innerRings.push(nextRing);
        prevRing = nextRing;
      }

      const outerSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.outerWallMmS;
      const innerSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.innerWallMmS;

      const emitWallsOuter = () => {
        for (const p of effectiveOuter) {
          emitPolygonMoves(moves, p, "outer_wall", z, outerSpeed, slot, process.quality.seamPosition, obj.name, obj.objectNumericId);
        }
      };
      const emitWallsInner = () => {
        for (let r = innerRings.length - 1; r >= 0; r--) {
          for (const p of innerRings[r]) {
            emitPolygonMoves(moves, p, "inner_wall", z, innerSpeed, slot, process.quality.seamPosition, obj.name, obj.objectNumericId);
          }
        }
      };

      if (process.strength.wallOrder === "outer_first") {
        emitWallsOuter();
        emitWallsInner();
      } else {
        emitWallsInner();
        emitWallsOuter();
      }

      // Compute interior region for solid skin or sparse infill
      const interior = offsetPolygons(prevRing, -lineWidth * 0.75);
      if (interior.length > 0) {
        const modelLayerIdx = li - raftLayers;
        const modelLayerCount = totalLayers - raftLayers;
        const isBottom = modelLayerIdx < process.strength.bottomShellLayers;
        const isTop = modelLayerIdx >= modelLayerCount - process.strength.topShellLayers;
        const solidSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.topBottomMmS;

        if (isBottom || isTop) {
          const segs = generateSolidRectilinear(interior, lineWidth, li);
          emitSegmentsMoves(moves, segs, isTop ? "top_solid" : "bottom_solid", z, solidSpeed, slot, obj.name, obj.objectNumericId);
        } else if (process.strength.infillDensityPct > 0) {
          const topAbove =
            process.strength.infillPattern === "lightning" && li + 3 < totalLayers
              ? objSlices[oi][Math.min(totalLayers - 1, li + 5)]
              : undefined;
          const segs = generateInfillSegments(
            interior,
            process.strength.infillPattern,
            process.strength.infillDensityPct,
            lineWidth,
            li,
            z,
            topAbove
          );
          emitSegmentsMoves(moves, segs, "infill", z, process.speed.infillMmS, slot, obj.name, obj.objectNumericId);
        }
      }
    }

    // Keep wipe tower solid on every layer when multi-color is active
    if (wipeTowerActive) {
      const towerRect = makeRectPolygon(towerX, towerY, towerW, towerD);
      emitPolygonMoves(moves, towerRect, "wipe_tower", z, process.speed.innerWallMmS, usedSlots[0], "aligned");
    }

    // Inject lightweight travel segments between discontinuous moves for accurate preview & time
    const withTravels: GcodeMove[] = [];
    for (let i = 0; i < moves.length; i++) {
      const m = moves[i];
      if (i > 0) {
        const prev = moves[i - 1];
        const gap = Math.hypot(m.x1 - prev.x2, m.y1 - prev.y2);
        if (gap > 0.6) {
          withTravels.push({
            lineType: "travel",
            x1: prev.x2,
            y1: prev.y2,
            x2: m.x1,
            y2: m.y1,
            z,
            speedMmS: process.speed.travelMmS,
            filamentSlot: m.filamentSlot,
          });
        }
      }
      withTravels.push(m);
    }

    gcodeLayers.push({ z, height: h, moves: withTravels });
  }

  // Pack compact typed preview buffers & calculate stats
  let totalSegments = 0;
  for (const l of gcodeLayers) totalSegments += l.moves.length;

  const positions = new Float32Array(totalSegments * 6);
  const lineTypes = new Uint8Array(totalSegments);
  const filamentSlots = new Uint8Array(totalSegments);
  const speeds = new Float32Array(totalSegments);
  const layerOffsets = new Uint32Array(gcodeLayers.length + 1);
  const layerZ = new Float32Array(gcodeLayers.length);

  let estimatedSeconds = 45; // Homing + heat-up baseline
  const filLenBySlot = new Map<number, number>();
  let totalFilLenMm = 0;
  let totalFilWeightG = 0;
  let totalCost = 0;
  let segCursor = 0;

  for (let li = 0; li < gcodeLayers.length; li++) {
    const layer = gcodeLayers[li];
    layerOffsets[li] = segCursor;
    layerZ[li] = layer.z;
    for (const m of layer.moves) {
      const p6 = segCursor * 6;
      positions[p6] = m.x1;
      positions[p6 + 1] = m.y1;
      positions[p6 + 2] = m.z;
      positions[p6 + 3] = m.x2;
      positions[p6 + 4] = m.y2;
      positions[p6 + 5] = m.z;
      lineTypes[segCursor] = LINE_TYPE_TO_ID[m.lineType];
      filamentSlots[segCursor] = m.filamentSlot;
      speeds[segCursor] = m.speedMmS;
      segCursor++;

      const len = Math.hypot(m.x2 - m.x1, m.y2 - m.y1);
      // Add acceleration/cornering factor (1.28x) for realistic time estimate
      estimatedSeconds += (len / Math.max(10, m.speedMmS)) * 1.28;

      if (m.lineType !== "travel") {
        const fil: FilamentProfile | undefined = filaments[m.filamentSlot] ?? filaments[0];
        const filArea = Math.PI * Math.pow((fil?.diameterMm ?? 1.75) * 0.5, 2);
        const w = m.lineType === "outer_wall" ? outerLineWidth : lineWidth;
        const flow = fil?.flowRatio ?? 0.98;
        const dE = ((len * layer.height * w) / Math.max(0.1, filArea)) * flow;
        filLenBySlot.set(m.filamentSlot, (filLenBySlot.get(m.filamentSlot) ?? 0) + dE);
        totalFilLenMm += dE;
      }
    }
  }
  layerOffsets[gcodeLayers.length] = segCursor;

  const perFilament: FilamentUsageStat[] = [];
  for (const [slot, lengthMm] of filLenBySlot) {
    const fil = filaments[slot] ?? filaments[0];
    const filArea = Math.PI * Math.pow((fil?.diameterMm ?? 1.75) * 0.5, 2);
    const volumeCm3 = (lengthMm * filArea) / 1000;
    const weightG = volumeCm3 * (fil?.densityGcm3 ?? 1.24);
    totalFilWeightG += weightG;
    totalCost += (weightG / 1000) * (fil?.costPerKg ?? 20);
    perFilament.push({
      slot,
      name: fil?.name ?? `Slot ${slot + 1}`,
      material: fil?.material ?? "PLA",
      color: fil?.color ?? "#3b82f6",
      lengthMm: Number(lengthMm.toFixed(1)),
      weightG: Number(weightG.toFixed(2)),
    });
  }
  perFilament.sort((a, b) => a.slot - b.slot);

  onProgress?.({ plateIndex, stage: "gcode", current: 1, total: 1 });
  const gcode = writeGcode({
    layers: gcodeLayers,
    printer,
    filaments,
    process,
    estimatedSeconds,
    totalFilamentLengthMm: totalFilLenMm,
    totalFilamentWeightG: totalFilWeightG,
    thumbnailPng,
  });

  return {
    plateIndex,
    gcode,
    stats: {
      layerCount: gcodeLayers.length,
      estimatedSeconds: Math.round(estimatedSeconds),
      filamentLengthMm: Number(totalFilLenMm.toFixed(1)),
      filamentWeightG: Number(totalFilWeightG.toFixed(2)),
      filamentCost: Number(totalCost.toFixed(2)),
      perFilament,
      segmentCount: totalSegments,
      warnings,
    },
    preview: {
      positions,
      lineTypes,
      filamentSlots,
      speeds,
      layerOffsets,
      layerZ,
    },
    objectsMeta,
    bedWidth: printer.bedWidth,
    bedDepth: printer.bedDepth,
  };
}
