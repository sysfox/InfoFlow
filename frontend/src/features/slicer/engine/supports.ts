import { makeRectPolygon, type Polygon2D } from "./geometry2d";
import type { SupportType } from "./types";

export interface SupportLayerData {
  regularPolys: Polygon2D[];
  interfacePolys: Polygon2D[];
}

interface SupportCell {
  gx: number;
  gy: number;
  cx: number;
  cy: number;
  maxZ: number;
}

export interface SupportOptions {
  buildplateOnly?: boolean;
}

/**
 * Evaluates triangle Z height at (px, py) using 2D barycentric projection.
 * Returns null if (px, py) lies outside the triangle's XY projection.
 */
function triangleZAtXY(
  tris: Float32Array,
  base: number,
  px: number,
  py: number
): number | null {
  const ax = tris[base];
  const ay = tris[base + 1];
  const az = tris[base + 2];
  const bx = tris[base + 3];
  const by = tris[base + 4];
  const bz = tris[base + 5];
  const cx = tris[base + 6];
  const cy = tris[base + 7];
  const cz = tris[base + 8];

  const v0x = cx - ax;
  const v0y = cy - ay;
  const v1x = bx - ax;
  const v1y = by - ay;
  const denom = v0x * v1y - v1x * v0y;
  if (Math.abs(denom) < 1e-9) return null;

  const v2x = px - ax;
  const v2y = py - ay;
  const u = (v2x * v1y - v1x * v2y) / denom;
  const v = (v0x * v2y - v2x * v0y) / denom;
  if (u >= -1e-4 && v >= -1e-4 && u + v <= 1 + 1e-4) {
    return az + u * (cz - az) + v * (bz - az);
  }
  return null;
}

/**
 * Builds a coarse cell-indexed triangle list for fast vertical collision queries.
 */
function buildTriXYGrid(
  tris: Float32Array,
  cellSize: number
): Map<string, number[]> {
  const grid = new Map<string, number[]>();
  const triCount = Math.floor(tris.length / 9);
  for (let t = 0; t < triCount; t++) {
    const b = t * 9;
    const minX = Math.min(tris[b], tris[b + 3], tris[b + 6]);
    const maxX = Math.max(tris[b], tris[b + 3], tris[b + 6]);
    const minY = Math.min(tris[b + 1], tris[b + 4], tris[b + 7]);
    const maxY = Math.max(tris[b + 1], tris[b + 4], tris[b + 7]);
    const gx0 = Math.floor(minX / cellSize);
    const gx1 = Math.floor(maxX / cellSize);
    const gy0 = Math.floor(minY / cellSize);
    const gy1 = Math.floor(maxY / cellSize);
    // Avoid exploding grid memory on huge triangles
    if ((gx1 - gx0 + 1) * (gy1 - gy0 + 1) > 400) continue;
    for (let gx = gx0; gx <= gx1; gx++) {
      for (let gy = gy0; gy <= gy1; gy++) {
        const key = `${gx},${gy}`;
        let list = grid.get(key);
        if (!list) {
          list = [];
          grid.set(key, list);
        }
        list.push(t);
      }
    }
  }
  return grid;
}

/**
 * Returns the highest model surface Z strictly below `belowZ` within a footprint around (cx, cy).
 * Returns -Infinity if there is a clear vertical drop all the way to the buildplate.
 */
function findHighestModelBelow(
  tris: Float32Array,
  grid: Map<string, number[]>,
  cellSize: number,
  cx: number,
  cy: number,
  radius: number,
  belowZ: number
): number {
  let highest = -Infinity;
  const sampleOffsets: [number, number][] =
    radius > 0.2
      ? [
          [0, 0],
          [-radius, -radius],
          [radius, -radius],
          [-radius, radius],
          [radius, radius],
        ]
      : [[0, 0]];

  for (const [ox, oy] of sampleOffsets) {
    const px = cx + ox;
    const py = cy + oy;
    const key = `${Math.floor(px / cellSize)},${Math.floor(py / cellSize)}`;
    const list = grid.get(key);
    if (!list) continue;
    for (let i = 0; i < list.length; i++) {
      const t = list[i];
      const base = t * 9;
      const hitZ = triangleZAtXY(tris, base, px, py);
      if (hitZ !== null && hitZ < belowZ && hitZ > highest) {
        highest = hitZ;
      }
    }
  }
  return highest;
}

/**
 * Detects downward-facing overhang triangles and generates either normal column supports
 * or tapered branching tree supports per layer, clamped against lower model geometry.
 */
export function computeSupportColumns(
  worldTriangles: Float32Array,
  overhangAngleDeg: number,
  xyGapMm: number,
  zGapMm: number,
  layerZ: number[],
  supportType: SupportType,
  interfaceLayers: number,
  firstLayerHeight: number,
  options?: SupportOptions
): SupportLayerData[] {
  const layerCount = layerZ.length;
  const layers: SupportLayerData[] = Array.from({ length: layerCount }, () => ({
    regularPolys: [],
    interfacePolys: [],
  }));
  if (layerCount === 0 || worldTriangles.length < 9) return layers;

  const buildplateOnly = options?.buildplateOnly === true;
  // An overhang faces downward when normal.z < -cos(angle from vertical)
  const rad = (Math.max(10, Math.min(85, overhangAngleDeg)) * Math.PI) / 180;
  const thresholdNz = -Math.cos(rad);
  const cellSize = 3.0;
  const cells = new Map<string, SupportCell>();

  for (let i = 0; i < worldTriangles.length; i += 9) {
    const x1 = worldTriangles[i];
    const y1 = worldTriangles[i + 1];
    const z1 = worldTriangles[i + 2];
    const x2 = worldTriangles[i + 3];
    const y2 = worldTriangles[i + 4];
    const z2 = worldTriangles[i + 5];
    const x3 = worldTriangles[i + 6];
    const y3 = worldTriangles[i + 7];
    const z3 = worldTriangles[i + 8];

    const cz = (z1 + z2 + z3) / 3;
    if (cz <= firstLayerHeight + 0.15) continue;

    const ux = x2 - x1;
    const uy = y2 - y1;
    const uz = z2 - z1;
    const vx = x3 - x1;
    const vy = y3 - y1;
    const vz = z3 - z1;
    const nx = uy * vz - uz * vy;
    const ny = uz * vx - ux * vz;
    const nz = ux * vy - uy * vx;
    const len = Math.hypot(nx, ny, nz);
    if (len < 1e-8) continue;

    if (nz / len < thresholdNz) {
      const cx = (x1 + x2 + x3) / 3;
      const cy = (y1 + y2 + y3) / 3;
      const gx = Math.floor(cx / cellSize);
      const gy = Math.floor(cy / cellSize);
      const key = `${gx},${gy}`;
      const prev = cells.get(key);
      if (!prev || cz > prev.maxZ) {
        cells.set(key, {
          gx,
          gy,
          cx: (gx + 0.5) * cellSize,
          cy: (gy + 0.5) * cellSize,
          maxZ: cz,
        });
      }
    }
  }

  if (cells.size === 0) return layers;

  const triGrid = buildTriXYGrid(worldTriangles, cellSize);
  const pad = Math.max(0.4, cellSize - Math.min(xyGapMm, cellSize * 0.4));
  const clearance = Math.max(0.15, zGapMm);

  const findLayerBounds = (bottomZ: number, topZ: number): [number, number] | null => {
    let bottomLayer = -1;
    let topLayer = -1;
    for (let l = 0; l < layerCount; l++) {
      if (bottomLayer < 0 && layerZ[l] >= bottomZ - 0.01) bottomLayer = l;
      if (layerZ[l] <= topZ + 0.01) topLayer = l;
    }
    if (bottomLayer < 0 || topLayer < bottomLayer) return null;
    return [bottomLayer, topLayer];
  };

  if (supportType === "normal") {
    for (const cell of cells.values()) {
      const topZ = cell.maxZ - zGapMm;
      if (topZ <= 0.1) continue;
      const hitZ = findHighestModelBelow(
        worldTriangles,
        triGrid,
        cellSize,
        cell.cx,
        cell.cy,
        pad * 0.35,
        cell.maxZ - clearance
      );
      if (Number.isFinite(hitZ) && buildplateOnly) continue;
      const bottomZ = Number.isFinite(hitZ) ? hitZ + zGapMm : 0;
      const bounds = findLayerBounds(bottomZ, topZ);
      if (!bounds) continue;
      const [bottomLayer, topLayer] = bounds;
      const ifaceStart = Math.max(bottomLayer, topLayer - Math.max(1, interfaceLayers) + 1);
      const rect = makeRectPolygon(cell.cx, cell.cy, pad, pad);
      for (let l = bottomLayer; l <= topLayer; l++) {
        if (l >= ifaceStart) {
          layers[l].interfacePolys.push(rect);
        } else {
          layers[l].regularPolys.push(rect);
        }
      }
    }
    return layers;
  }

  // Tree support: cluster adjacent cells into tapered trunks that split into angled branch limbs.
  const remaining = new Map(cells);
  const clusters: SupportCell[][] = [];
  while (remaining.size > 0) {
    const firstKey = remaining.keys().next().value as string;
    const seed = remaining.get(firstKey)!;
    remaining.delete(firstKey);
    const cluster: SupportCell[] = [seed];
    const queue: SupportCell[] = [seed];

    while (queue.length > 0 && cluster.length < 16) {
      const curr = queue.shift()!;
      for (let dx = -1; dx <= 1; dx++) {
        for (let dy = -1; dy <= 1; dy++) {
          if (dx === 0 && dy === 0) continue;
          const nk = `${curr.gx + dx},${curr.gy + dy}`;
          const nb = remaining.get(nk);
          if (nb && Math.abs(nb.maxZ - curr.maxZ) < 6) {
            remaining.delete(nk);
            cluster.push(nb);
            queue.push(nb);
          }
        }
      }
    }
    clusters.push(cluster);
  }

  const makeRing = (cx: number, cy: number, radius: number, sides = 10): Polygon2D => {
    const poly: Polygon2D = [];
    for (let i = 0; i < sides; i++) {
      const a = (i / sides) * Math.PI * 2;
      poly.push([cx + Math.cos(a) * radius, cy + Math.sin(a) * radius]);
    }
    return poly;
  };

  for (const cluster of clusters) {
    let avgX = 0;
    let avgY = 0;
    let maxZ = 0;
    for (const c of cluster) {
      avgX += c.cx;
      avgY += c.cy;
      if (c.maxZ > maxZ) maxZ = c.maxZ;
    }
    avgX /= cluster.length;
    avgY /= cluster.length;
    const topZ = maxZ - zGapMm;
    if (topZ <= 0.1) continue;

    const baseRadius = Math.min(7.5, Math.max(2.6, Math.sqrt(cluster.length) * 1.8));
    const trunkTipRadius = Math.max(1.4, baseRadius * 0.52);
    const tipRadius = Math.max(1.2, cellSize * 0.46);

    // Clamp trunk bottom against lower model surfaces beneath the trunk footprint.
    const trunkHitZ = findHighestModelBelow(
      worldTriangles,
      triGrid,
      cellSize,
      avgX,
      avgY,
      baseRadius * 0.55,
      maxZ - clearance
    );
    if (Number.isFinite(trunkHitZ) && buildplateOnly) continue;
    const trunkBottomZ = Number.isFinite(trunkHitZ) ? trunkHitZ + zGapMm : 0;

    const bounds = findLayerBounds(trunkBottomZ, topZ);
    if (!bounds) continue;
    const [bottomLayer, topLayer] = bounds;
    const ifaceCount = Math.max(1, interfaceLayers);
    const ifaceStart = Math.max(bottomLayer, topLayer - ifaceCount + 1);
    const span = topLayer - bottomLayer;
    // Upper ~30% (capped to reasonable layer band) transitions smoothly from trunk to individual branch limbs
    const branchStart = span >= 6 ? Math.max(bottomLayer + 1, ifaceStart - Math.min(18, Math.round(span * 0.3))) : ifaceStart;

    for (let l = bottomLayer; l < branchStart; l++) {
      const t = span > 0 ? (l - bottomLayer) / span : 1;
      const r = baseRadius * (1 - t * 0.48) + trunkTipRadius * (t * 0.48);
      // Skip layer ring if it would clip into a side/lower model surface at this height
      const localHit = findHighestModelBelow(
        worldTriangles,
        triGrid,
        cellSize,
        avgX,
        avgY,
        r * 0.45,
        layerZ[l] + 0.05
      );
      if (localHit > layerZ[l] - zGapMm * 0.5 && localHit < layerZ[l] + 0.05) {
        continue;
      }
      layers[l].regularPolys.push(makeRing(avgX, avgY, r, 10));
    }

    // Tapered branching limbs from trunk crown out to each overhang cell
    const branchSpan = Math.max(1, ifaceStart - branchStart);
    for (const c of cluster) {
      const cellTopZ = c.maxZ - zGapMm;
      const cellHitZ = findHighestModelBelow(
        worldTriangles,
        triGrid,
        cellSize,
        c.cx,
        c.cy,
        tipRadius * 0.5,
        c.maxZ - clearance
      );
      if (Number.isFinite(cellHitZ) && buildplateOnly) continue;
      const cellMinZ = Number.isFinite(cellHitZ) ? cellHitZ + zGapMm : 0;

      for (let l = branchStart; l <= topLayer; l++) {
        if (layerZ[l] > cellTopZ + 0.05 || layerZ[l] < cellMinZ - 0.05) continue;
        if (l >= ifaceStart) {
          layers[l].interfacePolys.push(makeRing(c.cx, c.cy, tipRadius, 8));
        } else {
          const bt = Math.min(1, Math.max(0, (l - branchStart) / branchSpan));
          const bx = avgX + (c.cx - avgX) * bt;
          const by = avgY + (c.cy - avgY) * bt;
          const br = trunkTipRadius * (1 - bt) + tipRadius * bt;
          layers[l].regularPolys.push(makeRing(bx, by, br, 8));
        }
      }
    }
  }

  return layers;
}
