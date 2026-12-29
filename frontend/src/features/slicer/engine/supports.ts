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

/**
 * Detects downward-facing overhang triangles and generates either normal column supports
 * or tapered tree-like branch supports per layer.
 */
export function computeSupportColumns(
  worldTriangles: Float32Array,
  overhangAngleDeg: number,
  xyGapMm: number,
  zGapMm: number,
  layerZ: number[],
  supportType: SupportType,
  interfaceLayers: number,
  firstLayerHeight: number
): SupportLayerData[] {
  const layerCount = layerZ.length;
  const layers: SupportLayerData[] = Array.from({ length: layerCount }, () => ({
    regularPolys: [],
    interfacePolys: [],
  }));
  if (layerCount === 0 || worldTriangles.length < 9) return layers;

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

  const pad = Math.max(0.4, cellSize - Math.min(xyGapMm, cellSize * 0.4));

  if (supportType === "normal") {
    for (const cell of cells.values()) {
      const topZ = cell.maxZ - zGapMm;
      if (topZ <= 0.1) continue;
      let topLayer = -1;
      for (let l = 0; l < layerCount; l++) {
        if (layerZ[l] <= topZ + 0.01) topLayer = l;
      }
      if (topLayer < 0) continue;
      const ifaceStart = Math.max(0, topLayer - Math.max(1, interfaceLayers) + 1);
      const rect = makeRectPolygon(cell.cx, cell.cy, pad, pad);
      for (let l = 0; l <= topLayer; l++) {
        if (l >= ifaceStart) {
          layers[l].interfacePolys.push(rect);
        } else {
          layers[l].regularPolys.push(rect);
        }
      }
    }
    return layers;
  }

  // Tree support: cluster adjacent cells into branch trunks that taper toward the bed.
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
    let topLayer = -1;
    for (let l = 0; l < layerCount; l++) {
      if (layerZ[l] <= topZ + 0.01) topLayer = l;
    }
    if (topLayer < 0) continue;

    const baseRadius = Math.min(7.5, Math.max(2.6, Math.sqrt(cluster.length) * 1.8));
    const tipRadius = Math.max(1.4, baseRadius * 0.55);
    const ifaceStart = Math.max(0, topLayer - Math.max(1, interfaceLayers) + 1);

    for (let l = 0; l <= topLayer; l++) {
      const t = topLayer > 0 ? l / topLayer : 1;
      const r = baseRadius * (1 - t * 0.45) + tipRadius * (t * 0.45);
      if (l >= ifaceStart) {
        for (const c of cluster) {
          layers[l].interfacePolys.push(makeRing(c.cx, c.cy, Math.max(1.4, cellSize * 0.48), 8));
        }
      } else {
        layers[l].regularPolys.push(makeRing(avgX, avgY, r, 10));
      }
    }
  }

  return layers;
}
