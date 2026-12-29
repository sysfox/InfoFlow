import type { InfillPattern } from "./types";

export type Point2D = [number, number];
export type Polygon2D = Point2D[];
export type Segment2D = [Point2D, Point2D];

const EPS = 1e-6;

export function polygonSignedArea(poly: Polygon2D): number {
  const n = poly.length;
  if (n < 3) return 0;
  let sum = 0;
  for (let i = 0; i < n; i++) {
    const a = poly[i];
    const b = poly[(i + 1) % n];
    sum += a[0] * b[1] - b[0] * a[1];
  }
  return sum * 0.5;
}

export function polygonArea(poly: Polygon2D): number {
  return Math.abs(polygonSignedArea(poly));
}

export function polygonBBox(poly: Polygon2D): [number, number, number, number] {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const [x, y] of poly) {
    if (x < minX) minX = x;
    if (y < minY) minY = y;
    if (x > maxX) maxX = x;
    if (y > maxY) maxY = y;
  }
  return [minX, minY, maxX, maxY];
}

export function pointInPolygon(pt: Point2D, poly: Polygon2D): boolean {
  const [px, py] = pt;
  let inside = false;
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const [xi, yi] = poly[i];
    const [xj, yj] = poly[j];
    const intersect =
      yi > py !== yj > py && px < ((xj - xi) * (py - yi)) / (yj - yi + EPS) + xi;
    if (intersect) inside = !inside;
  }
  return inside;
}

/** Even-odd rule handles nested outer shells and holes cleanly. */
export function pointInPolygons(pt: Point2D, polys: Polygon2D[]): boolean {
  let inside = false;
  for (const poly of polys) {
    if (pointInPolygon(pt, poly)) inside = !inside;
  }
  return inside;
}

/** Normalize winding: even nesting depth -> CCW (+area), odd (hole) -> CW (-area). */
export function normalizeWinding(polygons: Polygon2D[]): Polygon2D[] {
  return polygons.map((poly, idx) => {
    if (poly.length < 3) return poly;
    let depth = 0;
    const probe = poly[0];
    for (let j = 0; j < polygons.length; j++) {
      if (j === idx || polygons[j].length < 3) continue;
      if (pointInPolygon(probe, polygons[j])) depth++;
    }
    const wantCCW = depth % 2 === 0;
    const area = polygonSignedArea(poly);
    if ((wantCCW && area < 0) || (!wantCCW && area > 0)) {
      return [...poly].reverse();
    }
    return poly;
  });
}

function perpDist(p: Point2D, a: Point2D, b: Point2D): number {
  const dx = b[0] - a[0];
  const dy = b[1] - a[1];
  const len = Math.hypot(dx, dy);
  if (len < EPS) return Math.hypot(p[0] - a[0], p[1] - a[1]);
  return Math.abs(dy * p[0] - dx * p[1] + b[0] * a[1] - b[1] * a[0]) / len;
}

function rdp(points: Point2D[], tol: number): Point2D[] {
  if (points.length <= 2) return points;
  let maxDist = 0;
  let index = 0;
  const first = points[0];
  const last = points[points.length - 1];
  for (let i = 1; i < points.length - 1; i++) {
    const d = perpDist(points[i], first, last);
    if (d > maxDist) {
      maxDist = d;
      index = i;
    }
  }
  if (maxDist > tol) {
    const left = rdp(points.slice(0, index + 1), tol);
    const right = rdp(points.slice(index), tol);
    return left.slice(0, -1).concat(right);
  }
  return [first, last];
}

export function simplifyPolygon(poly: Polygon2D, tolerance = 0.03): Polygon2D {
  if (poly.length <= 4) return poly;
  const closed = [...poly, poly[0]];
  const simplified = rdp(closed, tolerance);
  if (simplified.length > 1) simplified.pop();
  return simplified.length >= 3 ? simplified : poly;
}

function quantizeKey(x: number, y: number): string {
  return `${Math.round(x * 1000)},${Math.round(y * 1000)}`;
}

/**
 * Intersects world-space triangles with horizontal plane Z and stitches segments into closed loops.
 */
export function sliceTrianglesAtZ(
  triangles: Float32Array,
  z: number,
  bucketIndices?: number[]
): Polygon2D[] {
  const count = bucketIndices ? bucketIndices.length : Math.floor(triangles.length / 9);
  const segs: Segment2D[] = [];

  for (let bi = 0; bi < count; bi++) {
    const t = bucketIndices ? bucketIndices[bi] : bi;
    const b = t * 9;
    const ax = triangles[b];
    const ay = triangles[b + 1];
    let az = triangles[b + 2];
    const bx = triangles[b + 3];
    const by = triangles[b + 4];
    let bz = triangles[b + 5];
    const cx = triangles[b + 6];
    const cy = triangles[b + 7];
    let cz = triangles[b + 8];

    // Perturb exact vertex Z hits slightly to avoid degenerate coplanar edges.
    if (Math.abs(az - z) < 1e-6) az += 1e-5;
    if (Math.abs(bz - z) < 1e-6) bz += 1e-5;
    if (Math.abs(cz - z) < 1e-6) cz += 1e-5;

    const da = az - z;
    const db = bz - z;
    const dc = cz - z;

    const above = (da > 0 ? 1 : 0) + (db > 0 ? 1 : 0) + (dc > 0 ? 1 : 0);
    if (above === 0 || above === 3) continue;

    const hits: Point2D[] = [];
    const testEdge = (
      x1: number, y1: number, d1: number,
      x2: number, y2: number, d2: number
    ) => {
      if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) {
        const u = d1 / (d1 - d2);
        hits.push([x1 + u * (x2 - x1), y1 + u * (y2 - y1)]);
      }
    };
    testEdge(ax, ay, da, bx, by, db);
    testEdge(bx, by, db, cx, cy, dc);
    testEdge(cx, cy, dc, ax, ay, da);

    if (hits.length === 2) {
      const dx = hits[1][0] - hits[0][0];
      const dy = hits[1][1] - hits[0][1];
      if (dx * dx + dy * dy > 1e-6) {
        segs.push([hits[0], hits[1]]);
      }
    }
  }

  if (segs.length === 0) return [];

  // Build spatial adjacency map using quantized vertex keys (1e-3 mm tolerance).
  const adj = new Map<string, number[]>();
  const addAdj = (key: string, segIdx: number) => {
    let list = adj.get(key);
    if (!list) {
      list = [];
      adj.set(key, list);
    }
    list.push(segIdx);
  };

  const segKeys: Array<[string, string]> = segs.map((s, idx) => {
    const k0 = quantizeKey(s[0][0], s[0][1]);
    const k1 = quantizeKey(s[1][0], s[1][1]);
    addAdj(k0, idx);
    addAdj(k1, idx);
    return [k0, k1];
  });

  const used = new Uint8Array(segs.length);
  const loops: Polygon2D[] = [];

  for (let startIdx = 0; startIdx < segs.length; startIdx++) {
    if (used[startIdx]) continue;
    used[startIdx] = 1;
    const loop: Polygon2D = [segs[startIdx][0], segs[startIdx][1]];
    let currKey = segKeys[startIdx][1];
    const startKey = segKeys[startIdx][0];

    for (let guard = 0; guard < segs.length + 2; guard++) {
      if (currKey === startKey && loop.length >= 3) break;
      const neighbors = adj.get(currKey);
      let nextIdx = -1;
      if (neighbors) {
        for (const cand of neighbors) {
          if (!used[cand]) {
            nextIdx = cand;
            break;
          }
        }
      }
      if (nextIdx === -1) break;
      used[nextIdx] = 1;
      const [ka, kb] = segKeys[nextIdx];
      if (ka === currKey) {
        loop.push(segs[nextIdx][1]);
        currKey = kb;
      } else {
        loop.push(segs[nextIdx][0]);
        currKey = ka;
      }
    }

    if (loop.length >= 3) {
      const last = loop[loop.length - 1];
      const first = loop[0];
      if (Math.hypot(last[0] - first[0], last[1] - first[1]) < 0.01) {
        loop.pop();
      }
      if (loop.length >= 3 && polygonArea(loop) > 0.04) {
        loops.push(simplifyPolygon(loop, 0.02));
      }
    }
  }

  return normalizeWinding(loops);
}

/**
 * Miter-clamped inward (delta < 0) or outward (delta > 0) polygon offset.
 * Assumes CCW = outer shell, CW = hole (positive delta expands outer and shrinks hole).
 */
export function offsetPolygon(poly: Polygon2D, delta: number): Polygon2D | null {
  const n = poly.length;
  if (n < 3) return null;
  if (Math.abs(delta) < 1e-5) return [...poly];

  const origArea = polygonSignedArea(poly);
  if (Math.abs(origArea) < 0.04) return null;

  // Outward unit normal for CCW winding is (dy, -dx) / len.
  const normals: Point2D[] = [];
  for (let i = 0; i < n; i++) {
    const a = poly[i];
    const b = poly[(i + 1) % n];
    const dx = b[0] - a[0];
    const dy = b[1] - a[1];
    const len = Math.hypot(dx, dy);
    if (len < EPS) {
      normals.push([0, 0]);
    } else {
      normals.push([dy / len, -dx / len]);
    }
  }

  const out: Polygon2D = [];
  const miterLimit = 3.0;
  for (let i = 0; i < n; i++) {
    const prev = (i - 1 + n) % n;
    const n1 = normals[prev];
    const n2 = normals[i];
    let bx = n1[0] + n2[0];
    let by = n1[1] + n2[1];
    const blen = Math.hypot(bx, by);
    if (blen < 1e-4) {
      out.push([poly[i][0] + n2[0] * delta, poly[i][1] + n2[1] * delta]);
      continue;
    }
    bx /= blen;
    by /= blen;
    const dot = Math.max(0.25, bx * n2[0] + by * n2[1]);
    const scale = Math.min(miterLimit, 1 / dot) * delta;
    out.push([poly[i][0] + bx * scale, poly[i][1] + by * scale]);
  }

  const newArea = polygonSignedArea(out);
  // Reject collapsed/inverted shells
  if (origArea > 0 && newArea <= 0.04) return null;
  if (origArea < 0 && newArea >= -0.04) return null;

  // Reject runaway shrinking that flipped bbox
  const [minX, minY, maxX, maxY] = polygonBBox(out);
  if (maxX - minX < 0.1 || maxY - minY < 0.1) return null;

  return out;
}

export function offsetPolygons(polygons: Polygon2D[], delta: number): Polygon2D[] {
  const result: Polygon2D[] = [];
  for (const poly of polygons) {
    const off = offsetPolygon(poly, delta);
    if (off && off.length >= 3) {
      result.push(off);
    }
  }
  return result;
}

/**
 * Exact ray-polygon segment clipper using even-odd parity.
 * Returns interior subsegments [p0, p1].
 */
export function clipSegmentToPolygons(
  a: Point2D,
  b: Point2D,
  polys: Polygon2D[]
): Segment2D[] {
  if (polys.length === 0) return [];
  const dx = b[0] - a[0];
  const dy = b[1] - a[1];
  const segLen = Math.hypot(dx, dy);
  if (segLen < EPS) return [];

  const ts: number[] = [];
  for (const poly of polys) {
    const n = poly.length;
    for (let i = 0; i < n; i++) {
      const p1 = poly[i];
      const p2 = poly[(i + 1) % n];
      const ex = p2[0] - p1[0];
      const ey = p2[1] - p1[1];
      const denom = dx * ey - dy * ex;
      if (Math.abs(denom) < 1e-10) continue;
      const qpx = p1[0] - a[0];
      const qpy = p1[1] - a[1];
      const t = (qpx * ey - qpy * ex) / denom;
      const u = (qpx * dy - qpy * dx) / denom;
      if (t >= 0 && t <= 1 && u >= 0 && u < 1) {
        ts.push(t);
      }
    }
  }

  ts.sort((x, y) => x - y);
  // Deduplicate very close intersections
  const unique: number[] = [0];
  for (const t of ts) {
    if (t - unique[unique.length - 1] > 1e-6) {
      unique.push(t);
    }
  }
  if (1 - unique[unique.length - 1] > 1e-6) {
    unique.push(1);
  }

  const out: Segment2D[] = [];
  for (let i = 0; i < unique.length - 1; i++) {
    const t0 = unique[i];
    const t1 = unique[i + 1];
    if ((t1 - t0) * segLen < 0.08) continue;
    const tm = (t0 + t1) * 0.5;
    const mid: Point2D = [a[0] + dx * tm, a[1] + dy * tm];
    if (pointInPolygons(mid, polys)) {
      out.push([
        [a[0] + dx * t0, a[1] + dy * t0],
        [a[0] + dx * t1, a[1] + dy * t1],
      ]);
    }
  }
  return out;
}

export function polygonsBBox(polys: Polygon2D[]): [number, number, number, number] | null {
  if (polys.length === 0) return null;
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const poly of polys) {
    for (const [x, y] of poly) {
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
    }
  }
  if (!Number.isFinite(minX)) return null;
  return [minX, minY, maxX, maxY];
}

function generateRotatedLines(
  polys: Polygon2D[],
  spacing: number,
  angleRad: number
): Segment2D[] {
  const bbox = polygonsBBox(polys);
  if (!bbox) return [];
  const [minX, minY, maxX, maxY] = bbox;
  const cx = (minX + maxX) * 0.5;
  const cy = (minY + maxY) * 0.5;
  const radius = Math.hypot(maxX - minX, maxY - minY) * 0.5 + spacing;
  const cos = Math.cos(angleRad);
  const sin = Math.sin(angleRad);

  const out: Segment2D[] = [];
  const safeSpacing = Math.max(0.25, spacing);
  let idx = 0;
  for (let off = -radius; off <= radius; off += safeSpacing) {
    const ox = cx - sin * off;
    const oy = cy + cos * off;
    const a: Point2D = [ox - cos * radius, oy - sin * radius];
    const b: Point2D = [ox + cos * radius, oy + sin * radius];
    const clipped = clipSegmentToPolygons(a, b, polys);
    if (idx % 2 === 1) clipped.reverse();
    for (const seg of clipped) {
      out.push(idx % 2 === 1 ? [seg[1], seg[0]] : seg);
    }
    idx++;
  }
  return out;
}

export function generateSolidRectilinear(
  polys: Polygon2D[],
  lineWidth: number,
  layerIndex: number
): Segment2D[] {
  const angle = layerIndex % 2 === 0 ? Math.PI / 4 : -Math.PI / 4;
  return generateRotatedLines(polys, lineWidth * 0.96, angle);
}

/**
 * Generates clipped infill segments for all 5 supported patterns.
 */
export function generateInfillSegments(
  regions: Polygon2D[],
  pattern: InfillPattern,
  densityPct: number,
  lineWidth: number,
  layerIndex: number,
  z: number,
  topRegionsAbove?: Polygon2D[]
): Segment2D[] {
  if (regions.length === 0 || densityPct <= 0) return [];
  const fraction = Math.max(0.01, Math.min(1, densityPct / 100));
  const spacing = Math.max(lineWidth, lineWidth / fraction);

  if (pattern === "rectilinear") {
    const angle = layerIndex % 2 === 0 ? Math.PI / 4 : -Math.PI / 4;
    return generateRotatedLines(regions, spacing, angle);
  }

  if (pattern === "grid") {
    const a = generateRotatedLines(regions, spacing * 1.4, Math.PI / 4);
    const b = generateRotatedLines(regions, spacing * 1.4, -Math.PI / 4);
    return a.concat(b);
  }

  const bbox = polygonsBBox(regions);
  if (!bbox) return [];
  const [minX, minY, maxX, maxY] = bbox;

  if (pattern === "gyroid") {
    const out: Segment2D[] = [];
    const k = (2 * Math.PI) / Math.max(3, spacing * 1.8);
    const phase = Math.cos(z * k);
    const stepX = Math.max(0.8, spacing * 0.35);
    const amp = Math.max(0.6, spacing * 0.32);
    for (let y = minY; y <= maxY; y += spacing) {
      let prev: Point2D | null = null;
      for (let x = minX; x <= maxX + stepX; x += stepX) {
        const wy = y + Math.sin(x * k) * phase * amp;
        const curr: Point2D = [x, wy];
        if (prev) {
          const clipped = clipSegmentToPolygons(prev, curr, regions);
          for (const seg of clipped) out.push(seg);
        }
        prev = curr;
      }
    }
    return out;
  }

  if (pattern === "honeycomb") {
    const out: Segment2D[] = [];
    const side = Math.max(1.2, spacing * 0.75);
    const dy = side * 0.866;
    const alt = layerIndex % 2 === 0 ? 1 : -1;
    let row = 0;
    for (let y = minY - side; y <= maxY + side; y += dy) {
      let prev: Point2D | null = null;
      let col = 0;
      for (let x = minX - side; x <= maxX + side; x += side) {
        const zig = ((row + col) % 2 === 0 ? 0.25 : -0.25) * side * alt;
        const curr: Point2D = [x, y + zig];
        if (prev) {
          const clipped = clipSegmentToPolygons(prev, curr, regions);
          for (const seg of clipped) out.push(seg);
        }
        prev = curr;
        col++;
      }
      row++;
    }
    return out;
  }

  // lightning: sparse support ribs concentrated beneath top regions when known
  const targetRegions = topRegionsAbove && topRegionsAbove.length > 0 ? topRegionsAbove : regions;
  const sparseSpacing = Math.max(lineWidth * 4, spacing * 1.8);
  const ribs = generateRotatedLines(targetRegions, sparseSpacing, layerIndex % 2 === 0 ? 0 : Math.PI / 2);
  if (targetRegions === regions) return ribs;
  const clippedToBody: Segment2D[] = [];
  for (const [a, b] of ribs) {
    for (const seg of clipSegmentToPolygons(a, b, regions)) {
      clippedToBody.push(seg);
    }
  }
  return clippedToBody;
}

/**
 * Generates rectangular outer perimeter ring centered at (cx, cy).
 */
export function makeRectPolygon(cx: number, cy: number, width: number, depth: number): Polygon2D {
  const hw = width * 0.5;
  const hd = depth * 0.5;
  return [
    [cx - hw, cy - hd],
    [cx + hw, cy - hd],
    [cx + hw, cy + hd],
    [cx - hw, cy + hd],
  ];
}
