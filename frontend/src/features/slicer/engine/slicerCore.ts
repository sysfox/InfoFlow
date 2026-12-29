import {
  emitInfillSegments,
  emitSolidRectilinear,
  makeRectPolygon,
  offsetPolygons,
  polygonsBBox,
  sliceTrianglesAtZ,
  type Polygon2D,
} from "./geometry2d";
import { writeGcodeFromBuffers } from "./gcodeWriter";
import { computeSupportColumns, type SupportLayerData } from "./supports";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type FilamentUsageStat,
  type PlateObjectMeta,
  type PlateSliceOutput,
  type PrinterProfile,
  type ProcessProfile,
  type SerializedSceneObject,
  type SlicePlateInput,
  type SliceProgress,
} from "./types";

const ID_OUTER_WALL = LINE_TYPE_TO_ID.outer_wall;
const ID_INNER_WALL = LINE_TYPE_TO_ID.inner_wall;
const ID_INFILL = LINE_TYPE_TO_ID.infill;
const ID_TOP_SOLID = LINE_TYPE_TO_ID.top_solid;
const ID_BOTTOM_SOLID = LINE_TYPE_TO_ID.bottom_solid;
const ID_SUPPORT = LINE_TYPE_TO_ID.support;
const ID_SUPPORT_INTERFACE = LINE_TYPE_TO_ID.support_interface;
const ID_BRIM = LINE_TYPE_TO_ID.brim;
const ID_SKIRT = LINE_TYPE_TO_ID.skirt;
const ID_RAFT = LINE_TYPE_TO_ID.raft;
const ID_WIPE_TOWER = LINE_TYPE_TO_ID.wipe_tower;
const ID_TRAVEL = LINE_TYPE_TO_ID.travel;

function eulerXYZToMatrix(rx: number, ry: number, rz: number): number[] {
  const cx = Math.cos(rx);
  const sx = Math.sin(rx);
  const cy = Math.cos(ry);
  const sy = Math.sin(ry);
  const cz = Math.cos(rz);
  const sz = Math.sin(rz);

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

  let localMinZ = Infinity;
  let localMaxZ = -Infinity;
  for (let i = 2; i < src.length; i += 3) {
    const z = src[i];
    if (z < localMinZ) localMinZ = z;
    if (z > localMaxZ) localMaxZ = z;
  }
  const centerZ = Number.isFinite(localMinZ) && Number.isFinite(localMaxZ) ? (localMinZ + localMaxZ) * 0.5 : 0;

  let minX = Infinity;
  let minY = Infinity;
  let minZ = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  let maxZ = -Infinity;

  for (let i = 0; i < src.length; i += 3) {
    const x = src[i] * sx;
    const y = src[i + 1] * sy;
    const z = (src[i + 2] - centerZ) * sz;
    const wx = m[0] * x + m[1] * y + m[2] * z;
    const wy = m[3] * x + m[4] * y + m[5] * z;
    const wz = m[6] * x + m[7] * y + m[8] * z;
    out[i] = wx;
    out[i + 1] = wy;
    out[i + 2] = wz;
    if (wz < minZ) minZ = wz;
  }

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
  const n = layerZ.length;
  for (let t = 0; t < triCount; t++) {
    const b = t * 9;
    const z1 = worldTris[b + 2];
    const z2 = worldTris[b + 5];
    const z3 = worldTris[b + 8];
    const lo = z1 < z2 ? (z1 < z3 ? z1 : z3) : (z2 < z3 ? z2 : z3);
    const hi = z1 > z2 ? (z1 > z3 ? z1 : z3) : (z2 > z3 ? z2 : z3);
    let l = 0;
    let r = n;
    while (l < r) {
      const mid = (l + r) >>> 1;
      if (layerZ[mid] < lo - 1e-4) l = mid + 1;
      else r = mid;
    }
    for (let li = l; li < n && layerZ[li] <= hi + 1e-4; li++) {
      buckets[li].push(t);
    }
  }
  return buckets;
}

/**
 * Growable Structure-of-Arrays move buffer. Eliminates hundreds of thousands of GcodeMove JS objects.
 */
class MoveBuffer {
  positions: Float32Array;
  lineTypes: Uint8Array;
  filamentSlots: Uint8Array;
  speeds: Float32Array;
  objectIndices: Int16Array;
  count = 0;
  private cap: number;

  // Per-layer travel tracking
  private layerHasMove = false;
  private lastX = 0;
  private lastY = 0;

  constructor(initialCap = 4096) {
    this.cap = initialCap;
    this.positions = new Float32Array(initialCap * 6);
    this.lineTypes = new Uint8Array(initialCap);
    this.filamentSlots = new Uint8Array(initialCap);
    this.speeds = new Float32Array(initialCap);
    this.objectIndices = new Int16Array(initialCap);
  }

  beginLayer(): void {
    this.layerHasMove = false;
  }

  private ensure(extra: number): void {
    if (this.count + extra <= this.cap) return;
    let nextCap = this.cap * 2;
    while (nextCap < this.count + extra) nextCap *= 2;

    const p = new Float32Array(nextCap * 6);
    p.set(this.positions.subarray(0, this.count * 6));
    this.positions = p;

    const lt = new Uint8Array(nextCap);
    lt.set(this.lineTypes.subarray(0, this.count));
    this.lineTypes = lt;

    const fs = new Uint8Array(nextCap);
    fs.set(this.filamentSlots.subarray(0, this.count));
    this.filamentSlots = fs;

    const sp = new Float32Array(nextCap);
    sp.set(this.speeds.subarray(0, this.count));
    this.speeds = sp;

    const oi = new Int16Array(nextCap);
    oi.set(this.objectIndices.subarray(0, this.count));
    this.objectIndices = oi;

    this.cap = nextCap;
  }

  push(
    x1: number,
    y1: number,
    x2: number,
    y2: number,
    z: number,
    typeId: number,
    speedMmS: number,
    slot: number,
    objIdx: number,
    travelSpeedMmS: number
  ): void {
    const gap = this.layerHasMove ? Math.hypot(x1 - this.lastX, y1 - this.lastY) : 0;
    const needTravel = gap > 0.6;
    this.ensure(needTravel ? 2 : 1);

    if (needTravel) {
      const i = this.count++;
      const p6 = i * 6;
      this.positions[p6] = this.lastX;
      this.positions[p6 + 1] = this.lastY;
      this.positions[p6 + 2] = z;
      this.positions[p6 + 3] = x1;
      this.positions[p6 + 4] = y1;
      this.positions[p6 + 5] = z;
      this.lineTypes[i] = ID_TRAVEL;
      this.filamentSlots[i] = slot;
      this.speeds[i] = travelSpeedMmS;
      this.objectIndices[i] = -1;
    }

    const i = this.count++;
    const p6 = i * 6;
    this.positions[p6] = x1;
    this.positions[p6 + 1] = y1;
    this.positions[p6 + 2] = z;
    this.positions[p6 + 3] = x2;
    this.positions[p6 + 4] = y2;
    this.positions[p6 + 5] = z;
    this.lineTypes[i] = typeId;
    this.filamentSlots[i] = slot;
    this.speeds[i] = speedMmS;
    this.objectIndices[i] = objIdx;

    this.lastX = x2;
    this.lastY = y2;
    this.layerHasMove = true;
  }

  trim(): {
    positions: Float32Array;
    lineTypes: Uint8Array;
    filamentSlots: Uint8Array;
    speeds: Float32Array;
    objectIndices: Int16Array;
  } {
    const n = this.count;
    return {
      positions: this.positions.slice(0, n * 6),
      lineTypes: this.lineTypes.slice(0, n),
      filamentSlots: this.filamentSlots.slice(0, n),
      speeds: this.speeds.slice(0, n),
      objectIndices: this.objectIndices.slice(0, n),
    };
  }
}

function emitPolygonToBuf(
  buf: MoveBuffer,
  poly: Polygon2D,
  typeId: number,
  z: number,
  speedMmS: number,
  slot: number,
  seamPosition: string,
  objIdx: number,
  travelSpeedMmS: number
): void {
  const n = poly.length;
  if (n < 2) return;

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
    buf.push(a[0], a[1], b[0], b[1], z, typeId, speedMmS, slot, objIdx, travelSpeedMmS);
  }
}

export interface PreparedObjectContext {
  objectNumericId: number;
  name: string;
  filamentSlot: number;
  worldTris: Float32Array;
  buckets: number[][];
}

export interface PreparedPlateContext {
  plateIndex: number;
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  thumbnailPng?: Uint8Array;
  warnings: string[];
  modelZ: number[];
  layerHeights: number[];
  raftLayers: number;
  lineWidth: number;
  outerLineWidth: number;
  objectsMeta: PlateObjectMeta[];
  plateBBox: [number, number, number, number];
  usedSlots: number[];
  wipeTowerActive: boolean;
  towerX: number;
  towerY: number;
  towerW: number;
  towerD: number;
  preparedObjects: PreparedObjectContext[];
  supportLayers: SupportLayerData[][];
}

export interface LayerChunkResult {
  startLayer: number;
  endLayer: number;
  positions: Float32Array;
  lineTypes: Uint8Array;
  filamentSlots: Uint8Array;
  speeds: Float32Array;
  objectIndices: Int16Array;
  /** Relative offsets within this chunk, length = (endLayer - startLayer) + 1. */
  localOffsets: Uint32Array;
  estimatedSeconds: number;
  /** Flat [slot0, len0, slot1, len1, ...] for structured clone safety. */
  filamentLenPairs: number[];
}

export function preparePlateContext(
  input: SlicePlateInput,
  onProgress?: (p: SliceProgress) => void
): PreparedPlateContext {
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

  const transformed = visibleObjects.map((obj, idx) => {
    onProgress?.({ plateIndex, stage: "prepare", current: idx + 1, total: visibleObjects.length });
    const world = transformObjectToBedWorld(obj, printer.bedWidth, printer.bedDepth);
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

  const maxZ = transformed.reduce((acc, p) => Math.max(acc, p.world.maxZ), firstLayerH);
  const modelZ: number[] = [];
  const layerHeights: number[] = [];

  let zCursor = 0;
  for (let r = 0; r < raftLayers; r++) {
    zCursor += firstLayerH;
    modelZ.push(zCursor);
    layerHeights.push(firstLayerH);
  }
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

  const objectsMeta: PlateObjectMeta[] = transformed.map(({ obj, world }) => ({
    id: obj.objectNumericId,
    name: obj.name,
    bbox: [
      Number(world.minX.toFixed(2)),
      Number(world.minY.toFixed(2)),
      Number(world.maxX.toFixed(2)),
      Number(world.maxY.toFixed(2)),
    ],
  }));

  const usedSlots = Array.from(
    new Set(transformed.map((p) => Math.min(Math.max(0, p.obj.filamentSlot), Math.max(0, filaments.length - 1))))
  ).sort((a, b) => a - b);
  for (const slot of usedSlots) {
    const fil = filaments[slot] ?? filaments[0];
    if (!fil) continue;
    const maxNozzle = Math.max(fil.nozzleTemp, fil.nozzleTempFirstLayer);
    if (maxNozzle > printer.maxNozzleTemp) {
      warnings.push(
        `Filament "${fil.name}" nozzle temp (${maxNozzle}°C) exceeds printer max (${printer.maxNozzleTemp}°C)`
      );
    }
    const maxBed = Math.max(fil.bedTemp, fil.bedTempFirstLayer);
    if (maxBed > printer.maxBedTemp) {
      warnings.push(
        `Filament "${fil.name}" bed temp (${maxBed}°C) exceeds printer max (${printer.maxBedTemp}°C)`
      );
    }
  }
  const wipeTowerActive = usedSlots.length > 1 && process.others.wipeTowerEnabled;

  const plateBBox: [number, number, number, number] = [
    Math.min(...transformed.map((p) => p.world.minX)),
    Math.min(...transformed.map((p) => p.world.minY)),
    Math.max(...transformed.map((p) => p.world.maxX)),
    Math.max(...transformed.map((p) => p.world.maxY)),
  ];
  const towerW = Math.max(15, process.others.wipeTowerWidthMm);
  const towerD = 16;
  const towerX = Math.max(towerW * 0.5 + 4, Math.min(printer.bedWidth - towerW * 0.5 - 4, printer.bedWidth * 0.5));
  const towerY = Math.min(
    printer.bedDepth - towerD * 0.5 - 4,
    Math.max(plateBBox[3] + towerD * 0.5 + 10, printer.bedDepth * 0.8)
  );

  const preparedObjects: PreparedObjectContext[] = transformed.map(({ obj, world }) => ({
    objectNumericId: obj.objectNumericId,
    name: obj.name,
    filamentSlot: Math.min(Math.max(0, obj.filamentSlot), Math.max(0, filaments.length - 1)),
    worldTris: world.worldTris,
    buckets: buildZBuckets(world.worldTris, modelZ),
  }));

  const supportLayers = process.support.enabled
    ? preparedObjects.map((po, idx) => {
        onProgress?.({ plateIndex, stage: "support", current: idx + 1, total: preparedObjects.length });
        return computeSupportColumns(
          po.worldTris,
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

  return {
    plateIndex,
    printer,
    filaments,
    process,
    thumbnailPng,
    warnings,
    modelZ,
    layerHeights,
    raftLayers,
    lineWidth,
    outerLineWidth,
    objectsMeta,
    plateBBox,
    usedSlots,
    wipeTowerActive,
    towerX,
    towerY,
    towerW,
    towerD,
    preparedObjects,
    supportLayers,
  };
}

export function sliceLayerRange(
  ctx: PreparedPlateContext,
  startLayer: number,
  endLayer: number,
  onProgress?: (p: SliceProgress) => void
): LayerChunkResult {
  const {
    plateIndex,
    filaments,
    process,
    modelZ,
    layerHeights,
    raftLayers,
    lineWidth,
    outerLineWidth,
    plateBBox,
    usedSlots,
    wipeTowerActive,
    towerX,
    towerY,
    towerW,
    towerD,
    preparedObjects,
    supportLayers,
  } = ctx;

  const totalLayers = modelZ.length;
  const clampedStart = Math.max(0, startLayer);
  const clampedEnd = Math.min(totalLayers, endLayer);
  const rangeCount = Math.max(0, clampedEnd - clampedStart);

  const buf = new MoveBuffer(Math.max(1024, rangeCount * 160));
  const localOffsets = new Uint32Array(rangeCount + 1);
  const firstLayerSpeed = process.speed.firstLayerMmS;
  const travelSpeed = process.speed.travelMmS;
  const primaryFil = filaments[0];
  const filAreas = filaments.map((f) => Math.PI * Math.pow((f.diameterMm ?? 1.75) * 0.5, 2));
  const filFlows = filaments.map((f) => f.flowRatio ?? 0.98);
  const defaultArea = Math.PI * Math.pow((primaryFil?.diameterMm ?? 1.75) * 0.5, 2);

  // Cache contour slices for lightning lookahead inside this range
  const sliceCache = new Map<number, Polygon2D[][]>();
  const getObjContours = (oi: number, li: number): Polygon2D[] => {
    if (li < raftLayers || li >= totalLayers) return [];
    let perLayer = sliceCache.get(li);
    if (!perLayer) {
      const z = modelZ[li] - layerHeights[li] * 0.5;
      perLayer = preparedObjects.map((po) => sliceTrianglesAtZ(po.worldTris, z, po.buckets[li]));
      sliceCache.set(li, perLayer);
      // Evict old entries behind current window to keep memory flat
      if (sliceCache.size > 10) {
        for (const key of sliceCache.keys()) {
          if (key < li - 1) sliceCache.delete(key);
        }
      }
    }
    return perLayer[oi] ?? [];
  };

  for (let li = clampedStart; li < clampedEnd; li++) {
    const localIdx = li - clampedStart;
    localOffsets[localIdx] = buf.count;
    buf.beginLayer();

    if (onProgress && (localIdx % 4 === 0 || li === clampedEnd - 1)) {
      onProgress({ plateIndex, stage: "layers", current: localIdx + 1, total: rangeCount });
    }

    const z = modelZ[li];
    const h = layerHeights[li];
    const isFirstPrintLayer = li === raftLayers;

    // 1. Raft base layers
    if (li < raftLayers) {
      const raftPad = 4;
      const rect = makeRectPolygon(
        (plateBBox[0] + plateBBox[2]) * 0.5,
        (plateBBox[1] + plateBBox[3]) * 0.5,
        plateBBox[2] - plateBBox[0] + raftPad * 2,
        plateBBox[3] - plateBBox[1] + raftPad * 2
      );
      emitSolidRectilinear([rect], lineWidth * 1.4, li, (x1, y1, x2, y2) => {
        buf.push(x1, y1, x2, y2, z, ID_RAFT, firstLayerSpeed, usedSlots[0], -1, travelSpeed);
      });
      continue;
    }

    // 2. Skirt or Brim on first model layer
    if (isFirstPrintLayer) {
      const allFirstPolys: Polygon2D[] = [];
      for (let oi = 0; oi < preparedObjects.length; oi++) {
        allFirstPolys.push(...getObjContours(oi, li));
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
            emitPolygonToBuf(buf, skirtPoly, ID_SKIRT, z, firstLayerSpeed, usedSlots[0], "aligned", -1, travelSpeed);
          }
        }
      } else if (process.others.adhesion === "brim" && process.others.brimWidthMm > 0) {
        const rings = Math.max(1, Math.min(20, Math.round(process.others.brimWidthMm / lineWidth)));
        for (let ri = rings; ri >= 1; ri--) {
          const brimPolys = offsetPolygons(allFirstPolys, ri * lineWidth);
          for (const bp of brimPolys) {
            emitPolygonToBuf(buf, bp, ID_BRIM, z, firstLayerSpeed, usedSlots[0], "aligned", -1, travelSpeed);
          }
        }
      }
    }

    // 3. Supports (normal or tree)
    if (process.support.enabled) {
      const supportSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.supportMmS;
      const supDensity = Math.max(10, process.support.densityPct);
      for (let oi = 0; oi < supportLayers.length; oi++) {
        const sLayer = supportLayers[oi]?.[li];
        if (!sLayer) continue;
        if (sLayer.regularPolys.length > 0) {
          emitInfillSegments(sLayer.regularPolys, "rectilinear", supDensity, lineWidth, li, z, (x1, y1, x2, y2) => {
            buf.push(x1, y1, x2, y2, z, ID_SUPPORT, supportSpeed, usedSlots[0], -1, travelSpeed);
          });
          for (const sp of sLayer.regularPolys) {
            emitPolygonToBuf(buf, sp, ID_SUPPORT, z, supportSpeed, usedSlots[0], "aligned", -1, travelSpeed);
          }
        }
        if (sLayer.interfacePolys.length > 0) {
          emitSolidRectilinear(sLayer.interfacePolys, lineWidth * 1.15, li, (x1, y1, x2, y2) => {
            buf.push(x1, y1, x2, y2, z, ID_SUPPORT_INTERFACE, supportSpeed, usedSlots[0], -1, travelSpeed);
          });
        }
      }
    }

    // 4. Per-object walls, solid skins, sparse infill
    let lastSlot = usedSlots[0];
    const outerSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.outerWallMmS;
    const innerSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.innerWallMmS;
    const solidSpeed = isFirstPrintLayer ? firstLayerSpeed : process.speed.topBottomMmS;
    const wallLoops = Math.max(1, Math.min(12, process.strength.wallLoops));
    const modelLayerIdx = li - raftLayers;
    const modelLayerCount = totalLayers - raftLayers;
    const isBottom = modelLayerIdx < process.strength.bottomShellLayers;
    const isTop = modelLayerIdx >= modelLayerCount - process.strength.topShellLayers;

    for (let oi = 0; oi < preparedObjects.length; oi++) {
      const po = preparedObjects[oi];
      const slot = po.filamentSlot;
      const contours = getObjContours(oi, li);
      if (contours.length === 0) continue;

      if (wipeTowerActive && slot !== lastSlot) {
        const towerRect = makeRectPolygon(towerX, towerY, towerW, towerD);
        emitSolidRectilinear([towerRect], lineWidth * 1.2, li, (x1, y1, x2, y2) => {
          buf.push(x1, y1, x2, y2, z, ID_WIPE_TOWER, process.speed.infillMmS, slot, -1, travelSpeed);
        });
        lastSlot = slot;
      }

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

      const emitOuter = () => {
        for (const p of effectiveOuter) {
          emitPolygonToBuf(buf, p, ID_OUTER_WALL, z, outerSpeed, slot, process.quality.seamPosition, oi, travelSpeed);
        }
      };
      const emitInner = () => {
        for (let r = innerRings.length - 1; r >= 0; r--) {
          for (const p of innerRings[r]) {
            emitPolygonToBuf(buf, p, ID_INNER_WALL, z, innerSpeed, slot, process.quality.seamPosition, oi, travelSpeed);
          }
        }
      };

      if (process.strength.wallOrder === "outer_first") {
        emitOuter();
        emitInner();
      } else {
        emitInner();
        emitOuter();
      }

      const interior = offsetPolygons(prevRing, -lineWidth * 0.75);
      if (interior.length > 0) {
        if (isBottom || isTop) {
          const idType = isTop ? ID_TOP_SOLID : ID_BOTTOM_SOLID;
          emitSolidRectilinear(interior, lineWidth, li, (x1, y1, x2, y2) => {
            buf.push(x1, y1, x2, y2, z, idType, solidSpeed, slot, oi, travelSpeed);
          });
        } else if (process.strength.infillDensityPct > 0) {
          const topAbove =
            process.strength.infillPattern === "lightning" && li + 3 < totalLayers
              ? getObjContours(oi, Math.min(totalLayers - 1, li + 5))
              : undefined;
          emitInfillSegments(
            interior,
            process.strength.infillPattern,
            process.strength.infillDensityPct,
            lineWidth,
            li,
            z,
            (x1, y1, x2, y2) => {
              buf.push(x1, y1, x2, y2, z, ID_INFILL, process.speed.infillMmS, slot, oi, travelSpeed);
            },
            topAbove
          );
        }
      }
    }

    if (wipeTowerActive) {
      const towerRect = makeRectPolygon(towerX, towerY, towerW, towerD);
      emitPolygonToBuf(buf, towerRect, ID_WIPE_TOWER, z, process.speed.innerWallMmS, usedSlots[0], "aligned", -1, travelSpeed);
    }

    // Track partial stats inside loop? Better: single clean tight loop over flat arrays below.
    void h;
  }

  localOffsets[rangeCount] = buf.count;
  const trimmed = buf.trim();

  // Compute chunk time & filament stats over flat arrays (zero allocations)
  let estimatedSeconds = 0;
  const filLenBySlot = new Map<number, number>();
  const pos = trimmed.positions;
  const lt = trimmed.lineTypes;
  const fs = trimmed.filamentSlots;
  const sp = trimmed.speeds;

  for (let l = 0; l < rangeCount; l++) {
    const h = layerHeights[clampedStart + l];
    const s = localOffsets[l];
    const e = localOffsets[l + 1];
    for (let i = s; i < e; i++) {
      const p6 = i * 6;
      const len = Math.hypot(pos[p6 + 3] - pos[p6], pos[p6 + 4] - pos[p6 + 1]);
      estimatedSeconds += (len / Math.max(10, sp[i])) * 1.28;
      if (lt[i] !== ID_TRAVEL) {
        const slot = fs[i];
        const w = lt[i] === ID_OUTER_WALL ? outerLineWidth : lineWidth;
        const area = filAreas[slot] ?? defaultArea;
        const flow = filFlows[slot] ?? 0.98;
        const dE = ((len * h * w) / Math.max(0.1, area)) * flow;
        filLenBySlot.set(slot, (filLenBySlot.get(slot) ?? 0) + dE);
      }
    }
  }

  const filamentLenPairs: number[] = [];
  for (const [slot, len] of filLenBySlot) {
    filamentLenPairs.push(slot, len);
  }

  return {
    startLayer: clampedStart,
    endLayer: clampedEnd,
    ...trimmed,
    localOffsets,
    estimatedSeconds,
    filamentLenPairs,
  };
}

export function mergeLayerChunks(
  ctx: PreparedPlateContext,
  chunks: LayerChunkResult[],
  skipGcode = false
): PlateSliceOutput {
  const sorted = [...chunks].sort((a, b) => a.startLayer - b.startLayer);
  const totalLayers = ctx.modelZ.length;
  let totalSegments = 0;
  for (const c of sorted) totalSegments += c.lineTypes.length;

  const positions = new Float32Array(totalSegments * 6);
  const lineTypes = new Uint8Array(totalSegments);
  const filamentSlots = new Uint8Array(totalSegments);
  const speeds = new Float32Array(totalSegments);
  const objectIndices = new Int16Array(totalSegments);
  const layerOffsets = new Uint32Array(totalLayers + 1);
  const layerZ = Float32Array.from(ctx.modelZ);
  const layerHeights = Float32Array.from(ctx.layerHeights);

  let estimatedSeconds = 45;
  const filLenBySlot = new Map<number, number>();
  let segCursor = 0;

  for (const c of sorted) {
    positions.set(c.positions, segCursor * 6);
    lineTypes.set(c.lineTypes, segCursor);
    filamentSlots.set(c.filamentSlots, segCursor);
    speeds.set(c.speeds, segCursor);
    objectIndices.set(c.objectIndices, segCursor);

    const layerCount = c.endLayer - c.startLayer;
    for (let i = 0; i < layerCount; i++) {
      layerOffsets[c.startLayer + i] = segCursor + c.localOffsets[i];
    }
    segCursor += c.lineTypes.length;
    estimatedSeconds += c.estimatedSeconds;
    for (let i = 0; i < c.filamentLenPairs.length; i += 2) {
      const slot = c.filamentLenPairs[i];
      const len = c.filamentLenPairs[i + 1];
      filLenBySlot.set(slot, (filLenBySlot.get(slot) ?? 0) + len);
    }
  }
  layerOffsets[totalLayers] = segCursor;

  let totalFilLenMm = 0;
  let totalFilWeightG = 0;
  let totalCost = 0;
  const perFilament: FilamentUsageStat[] = [];
  for (const [slot, lengthMm] of filLenBySlot) {
    totalFilLenMm += lengthMm;
    const fil: FilamentProfile | undefined = ctx.filaments[slot] ?? ctx.filaments[0];
    const filArea = Math.PI * Math.pow((fil?.diameterMm ?? 1.75) * 0.5, 2);
    const weightG = ((lengthMm * filArea) / 1000) * (fil?.densityGcm3 ?? 1.24);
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

  const preview = {
    positions,
    lineTypes,
    filamentSlots,
    speeds,
    layerOffsets,
    layerZ,
    layerHeights,
    objectIndices,
  };

  const gcode = skipGcode
    ? ""
    : writeGcodeFromBuffers({
        preview,
        objectsMeta: ctx.objectsMeta,
        printer: ctx.printer,
        filaments: ctx.filaments,
        process: ctx.process,
        estimatedSeconds,
        totalFilamentLengthMm: totalFilLenMm,
        totalFilamentWeightG: totalFilWeightG,
        thumbnailPng: ctx.thumbnailPng,
      });

  return {
    plateIndex: ctx.plateIndex,
    gcode,
    stats: {
      layerCount: totalLayers,
      estimatedSeconds: Math.round(estimatedSeconds),
      filamentLengthMm: Number(totalFilLenMm.toFixed(1)),
      filamentWeightG: Number(totalFilWeightG.toFixed(2)),
      filamentCost: Number(totalCost.toFixed(2)),
      perFilament,
      segmentCount: totalSegments,
      warnings: ctx.warnings,
    },
    preview,
    objectsMeta: ctx.objectsMeta,
    bedWidth: ctx.printer.bedWidth,
    bedDepth: ctx.printer.bedDepth,
  };
}

export function slicePlate(
  input: SlicePlateInput,
  onProgress?: (p: SliceProgress) => void
): PlateSliceOutput {
  const ctx = preparePlateContext(input, onProgress);
  const chunk = sliceLayerRange(ctx, 0, ctx.modelZ.length, onProgress);
  return mergeLayerChunks(ctx, [chunk], input.skipGcode);
}
