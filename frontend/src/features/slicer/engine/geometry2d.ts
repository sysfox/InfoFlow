import type { InfillPattern } from "./types";

export type Point2D = [number, number];
export type Polygon2D = Point2D[];
export type Segment2D = [Point2D, Point2D];

const EPS = 1e-6;
const QUANT_BIAS = 1048576; // 2^20 -> supports +/-1048mm at 0.001mm precision
const QUANT_STRIDE = 2097152; // 2^21 -> 2^42 < 2^53 safe integer range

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
  for (let i = 0; i < poly.length; i++) {
    const x = poly[i][0];
    const y = poly[i][1];
    if (x < minX) minX = x;
    if (y < minY) minY = y;
    if (x > maxX) maxX = x;
    if (y > maxY) maxY = y;
  }
  return [minX, minY, maxX, maxY];
}

export function pointInPolygon(pt: Point2D, poly: Polygon2D): boolean {
  const px = pt[0];
  const py = pt[1];
  let inside = false;
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const xi = poly[i][0];
    const yi = poly[i][1];
    const xj = poly[j][0];
    const yj = poly[j][1];
    if (yi > py !== yj > py && px < ((xj - xi) * (py - yi)) / (yj - yi + EPS) + xi) {
      inside = !inside;
    }
  }
  return inside;
}

/** Even-odd rule handles nested outer shells and holes cleanly. */
export function pointInPolygons(pt: Point2D, polys: Polygon2D[]): boolean {
  let inside = false;
  for (let i = 0; i < polys.length; i++) {
    if (pointInPolygon(pt, polys[i])) inside = !inside;
  }
  return inside;
}

/** Normalize winding: even nesting depth -> CCW (+area), odd (hole) -> CW (-area). */
export function normalizeWinding(polygons: Polygon2D[]): Polygon2D[] {
  const count = polygons.length;
  if (count === 0) return polygons;
  if (count === 1) {
    const poly = polygons[0];
    if (poly.length >= 3 && polygonSignedArea(poly) < 0) {
      poly.reverse();
    }
    return polygons;
  }
  return polygons.map((poly, idx) => {
    if (poly.length < 3) return poly;
    let depth = 0;
    const probe = poly[0];
    for (let j = 0; j < count; j++) {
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

function perpDistSq(px: number, py: number, ax: number, ay: number, bx: number, by: number): number {
  const dx = bx - ax;
  const dy = by - ay;
  const lenSq = dx * dx + dy * dy;
  if (lenSq < 1e-12) {
    const ex = px - ax;
    const ey = py - ay;
    return ex * ex + ey * ey;
  }
  const num = dy * px - dx * py + bx * ay - by * ax;
  return (num * num) / lenSq;
}

function rdpRange(
  points: Point2D[],
  start: number,
  end: number,
  tolSq: number,
  keep: Uint8Array
): void {
  if (end - start <= 1) return;
  const ax = points[start][0];
  const ay = points[start][1];
  const bx = points[end][0];
  const by = points[end][1];
  let maxDistSq = 0;
  let index = start;
  for (let i = start + 1; i < end; i++) {
    const dSq = perpDistSq(points[i][0], points[i][1], ax, ay, bx, by);
    if (dSq > maxDistSq) {
      maxDistSq = dSq;
      index = i;
    }
  }
  if (maxDistSq > tolSq) {
    keep[index] = 1;
    rdpRange(points, start, index, tolSq, keep);
    rdpRange(points, index, end, tolSq, keep);
  }
}

export function simplifyPolygon(poly: Polygon2D, tolerance = 0.03): Polygon2D {
  const n = poly.length;
  if (n <= 4) return poly;
  const tolSq = tolerance * tolerance;
  // Find vertex farthest from poly[0] to simplify closed loop without allocating a copy.
  const closed: Point2D[] = new Array(n + 1);
  for (let i = 0; i < n; i++) closed[i] = poly[i];
  closed[n] = poly[0];
  const keep = new Uint8Array(n + 1);
  keep[0] = 1;
  keep[n] = 1;
  rdpRange(closed, 0, n, tolSq, keep);
  const out: Polygon2D = [];
  for (let i = 0; i < n; i++) {
    if (keep[i]) out.push(poly[i]);
  }
  return out.length >= 3 ? out : poly;
}

function packKey(x: number, y: number): number {
  const qx = Math.round(x * 1000) + QUANT_BIAS;
  const qy = Math.round(y * 1000) + QUANT_BIAS;
  return qx * QUANT_STRIDE + qy;
}

/**
 * Intersects world-space triangles with horizontal plane Z and stitches segments into closed loops.
 * Uses flat Float64Array segment storage and 53-bit integer spatial keys (zero string allocations).
 */
export function sliceTrianglesAtZ(
  triangles: Float32Array,
  z: number,
  bucketIndices?: number[]
): Polygon2D[] {
  const count = bucketIndices ? bucketIndices.length : Math.floor(triangles.length / 9);
  if (count === 0) return [];

  let segCap = Math.min(count, 256);
  let segCoords = new Float64Array(segCap * 4);
  let segCount = 0;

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
    if (az - z < 1e-6 && az - z > -1e-6) az += 1e-5;
    if (bz - z < 1e-6 && bz - z > -1e-6) bz += 1e-5;
    if (cz - z < 1e-6 && cz - z > -1e-6) cz += 1e-5;

    const da = az - z;
    const db = bz - z;
    const dc = cz - z;

    const above = (da > 0 ? 1 : 0) + (db > 0 ? 1 : 0) + (dc > 0 ? 1 : 0);
    if (above === 0 || above === 3) continue;

    let hx0 = 0;
    let hy0 = 0;
    let hx1 = 0;
    let hy1 = 0;
    let hCount = 0;

    if ((da > 0 && db < 0) || (da < 0 && db > 0)) {
      const u = da / (da - db);
      hx0 = ax + u * (bx - ax);
      hy0 = ay + u * (by - ay);
      hCount = 1;
    }
    if ((db > 0 && dc < 0) || (db < 0 && dc > 0)) {
      const u = db / (db - dc);
      const px = bx + u * (cx - bx);
      const py = by + u * (cy - by);
      if (hCount === 0) {
        hx0 = px;
        hy0 = py;
      } else {
        hx1 = px;
        hy1 = py;
      }
      hCount++;
    }
    if (hCount < 2 && ((dc > 0 && da < 0) || (dc < 0 && da > 0))) {
      const u = dc / (dc - da);
      const px = cx + u * (ax - cx);
      const py = cy + u * (ay - cy);
      if (hCount === 0) {
        hx0 = px;
        hy0 = py;
      } else {
        hx1 = px;
        hy1 = py;
      }
      hCount++;
    }

    if (hCount === 2) {
      const dx = hx1 - hx0;
      const dy = hy1 - hy0;
      if (dx * dx + dy * dy > 1e-6) {
        if (segCount >= segCap) {
          segCap *= 2;
          const next = new Float64Array(segCap * 4);
          next.set(segCoords);
          segCoords = next;
        }
        const s4 = segCount * 4;
        segCoords[s4] = hx0;
        segCoords[s4 + 1] = hy0;
        segCoords[s4 + 2] = hx1;
        segCoords[s4 + 3] = hy1;
        segCount++;
      }
    }
  }

  if (segCount === 0) return [];

  // Compact linked-list adjacency map using 53-bit integer vertex keys (zero strings / small arrays).
  const adjEntries = segCount * 2;
  const head = new Map<number, number>();
  const next = new Int32Array(adjEntries);
  const edgeSeg = new Int32Array(adjEntries);
  const segKey0 = new Float64Array(segCount);
  const segKey1 = new Float64Array(segCount);

  for (let i = 0; i < segCount; i++) {
    const s4 = i * 4;
    const k0 = packKey(segCoords[s4], segCoords[s4 + 1]);
    const k1 = packKey(segCoords[s4 + 2], segCoords[s4 + 3]);
    segKey0[i] = k0;
    segKey1[i] = k1;

    const e0 = i * 2;
    edgeSeg[e0] = i;
    const prev0 = head.get(k0);
    next[e0] = prev0 === undefined ? -1 : prev0;
    head.set(k0, e0);

    const e1 = e0 + 1;
    edgeSeg[e1] = i;
    const prev1 = head.get(k1);
    next[e1] = prev1 === undefined ? -1 : prev1;
    head.set(k1, e1);
  }

  const used = new Uint8Array(segCount);
  const loops: Polygon2D[] = [];

  for (let startIdx = 0; startIdx < segCount; startIdx++) {
    if (used[startIdx]) continue;
    used[startIdx] = 1;
    const s4 = startIdx * 4;
    const loop: Polygon2D = [
      [segCoords[s4], segCoords[s4 + 1]],
      [segCoords[s4 + 2], segCoords[s4 + 3]],
    ];
    let currKey = segKey1[startIdx];
    const startKey = segKey0[startIdx];

    for (let guard = 0; guard < segCount + 2; guard++) {
      if (currKey === startKey && loop.length >= 3) break;
      let node = head.get(currKey);
      let nextIdx = -1;
      while (node !== undefined && node !== -1) {
        const cand = edgeSeg[node];
        if (!used[cand]) {
          nextIdx = cand;
          break;
        }
        node = next[node];
      }
      if (nextIdx === -1) break;
      used[nextIdx] = 1;
      const n4 = nextIdx * 4;
      if (segKey0[nextIdx] === currKey) {
        loop.push([segCoords[n4 + 2], segCoords[n4 + 3]]);
        currKey = segKey1[nextIdx];
      } else {
        loop.push([segCoords[n4], segCoords[n4 + 1]]);
        currKey = segKey0[nextIdx];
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

export function isOuterPolygon(poly: Polygon2D): boolean {
  return poly.length >= 3 && polygonSignedArea(poly) > 0;
}

/**
 * Removes duplicate/near-zero edges, collinear/backtracking spikes, and verifies non-degenerate area.
 */
export function cleanupPolygon(poly: Polygon2D, minEdgeLen = 0.02): Polygon2D | null {
  if (poly.length < 3) return null;
  const minSq = minEdgeLen * minEdgeLen;
  const pts: Polygon2D = [];

  for (let i = 0; i < poly.length; i++) {
    const p = poly[i];
    if (!Number.isFinite(p[0]) || !Number.isFinite(p[1])) continue;
    if (pts.length > 0) {
      const prev = pts[pts.length - 1];
      const dx = p[0] - prev[0];
      const dy = p[1] - prev[1];
      if (dx * dx + dy * dy < minSq) continue;
    }
    pts.push([p[0], p[1]]);
  }

  while (pts.length >= 2) {
    const first = pts[0];
    const last = pts[pts.length - 1];
    const dx = first[0] - last[0];
    const dy = first[1] - last[1];
    if (dx * dx + dy * dy < minSq) pts.pop();
    else break;
  }

  // Drop immediate backtracking spikes (where a->b->c folds straight back onto itself)
  let changed = true;
  let guard = 0;
  while (changed && pts.length >= 3 && guard < 4) {
    changed = false;
    guard++;
    const next: Polygon2D = [];
    const n = pts.length;
    for (let i = 0; i < n; i++) {
      const a = pts[(i - 1 + n) % n];
      const b = pts[i];
      const c = pts[(i + 1) % n];
      const v1x = b[0] - a[0];
      const v1y = b[1] - a[1];
      const v2x = c[0] - b[0];
      const v2y = c[1] - b[1];
      const l1 = Math.hypot(v1x, v1y);
      const l2 = Math.hypot(v2x, v2y);
      if (l1 < minEdgeLen || l2 < minEdgeLen) {
        changed = true;
        continue;
      }
      const dot = (v1x * v2x + v1y * v2y) / (l1 * l2);
      // Nearly exact reversal (180-deg spike)
      if (dot < -0.995) {
        changed = true;
        continue;
      }
      next.push(b);
    }
    if (next.length < 3) return null;
    pts.length = 0;
    for (let i = 0; i < next.length; i++) pts.push(next[i]);
  }

  if (pts.length < 3 || polygonArea(pts) <= 0.04) return null;
  return pts;
}

function properSegmentsIntersect(
  ax: number,
  ay: number,
  bx: number,
  by: number,
  cx: number,
  cy: number,
  dx: number,
  dy: number
): boolean {
  if (Math.max(ax, bx) < Math.min(cx, dx) || Math.max(cx, dx) < Math.min(ax, bx)) return false;
  if (Math.max(ay, by) < Math.min(cy, dy) || Math.max(cy, dy) < Math.min(ay, by)) return false;
  const rX = bx - ax;
  const rY = by - ay;
  const sX = dx - cx;
  const sY = dy - cy;
  const denom = rX * sY - rY * sX;
  if (Math.abs(denom) < 1e-10) return false;
  const qpx = cx - ax;
  const qpy = cy - ay;
  const t = (qpx * sY - qpy * sX) / denom;
  const u = (qpx * rY - qpy * rX) / denom;
  return t > 1e-5 && t < 1 - 1e-5 && u > 1e-5 && u < 1 - 1e-5;
}

export function polygonSelfIntersects(poly: Polygon2D): boolean {
  const n = poly.length;
  if (n < 4) return false;
  for (let i = 0; i < n; i++) {
    const a = poly[i];
    const b = poly[(i + 1) % n];
    for (let j = i + 2; j < n; j++) {
      if (i === 0 && j === n - 1) continue;
      const c = poly[j];
      const d = poly[(j + 1) % n];
      if (properSegmentsIntersect(a[0], a[1], b[0], b[1], c[0], c[1], d[0], d[1])) {
        return true;
      }
    }
  }
  return false;
}

/**
 * Splits a simple single-crossing self-intersecting polygon into candidate sub-loops
 * and returns the largest sub-loop matching targetSign (+1 CCW outer, -1 CW hole).
 */
function untangleLargestLoop(poly: Polygon2D, targetSign: number): Polygon2D | null {
  let current = [...poly];
  for (let iter = 0; iter < 12; iter++) {
    const n = current.length;
    if (n < 4) break;
    let found = false;
    for (let i = 0; i < n && !found; i++) {
      const a = current[i];
      const b = current[(i + 1) % n];
      for (let j = i + 2; j < n; j++) {
        if (i === 0 && j === n - 1) continue;
        const c = current[j];
        const d = current[(j + 1) % n];
        if (Math.max(a[0], b[0]) < Math.min(c[0], d[0]) || Math.max(c[0], d[0]) < Math.min(a[0], b[0])) continue;
        if (Math.max(a[1], b[1]) < Math.min(c[1], d[1]) || Math.max(c[1], d[1]) < Math.min(a[1], b[1])) continue;
        const rX = b[0] - a[0];
        const rY = b[1] - a[1];
        const sX = d[0] - c[0];
        const sY = d[1] - c[1];
        const denom = rX * sY - rY * sX;
        if (Math.abs(denom) < 1e-10) continue;
        const qpx = c[0] - a[0];
        const qpy = c[1] - a[1];
        const t = (qpx * sY - qpy * sX) / denom;
        const u = (qpx * rY - qpy * rX) / denom;
        if (t > 1e-5 && t < 1 - 1e-5 && u > 1e-5 && u < 1 - 1e-5) {
          const ix = a[0] + t * rX;
          const iy = a[1] + t * rY;
          const ipt: Point2D = [ix, iy];
          // Loop 1: ipt -> b..c
          const loop1: Polygon2D = [ipt];
          for (let k = i + 1; k <= j; k++) loop1.push(current[k]);
          // Loop 2: ipt -> d..a
          const loop2: Polygon2D = [ipt];
          for (let k = j + 1; k < n; k++) loop2.push(current[k]);
          for (let k = 0; k <= i; k++) loop2.push(current[k]);

          const a1 = polygonSignedArea(loop1);
          const a2 = polygonSignedArea(loop2);
          const ok1 = a1 * targetSign > 0.04;
          const ok2 = a2 * targetSign > 0.04;
          if (!ok1 && !ok2) return null;
          if (ok1 && (!ok2 || Math.abs(a1) >= Math.abs(a2))) current = loop1;
          else current = loop2;
          found = true;
          break;
        }
      }
    }
    if (!found) break;
  }
  const cleaned = cleanupPolygon(current);
  if (!cleaned) return null;
  if (polygonSignedArea(cleaned) * targetSign <= 0.04) return null;
  return cleaned;
}

/**
 * Miter-clamped inward (delta < 0) or outward (delta > 0) polygon offset.
 * Assumes CCW = outer shell, CW = hole (positive delta expands outer and shrinks hole).
 */
export function offsetPolygon(poly: Polygon2D, delta: number): Polygon2D | null {
  const n = poly.length;
  if (n < 3) return null;
  if (Math.abs(delta) < 1e-5) return cleanupPolygon(poly);

  const origArea = polygonSignedArea(poly);
  if (Math.abs(origArea) < 0.04) return null;
  const targetSign = origArea > 0 ? 1 : -1;

  // Flat edge normal scratch buffers
  const nxArr = new Float64Array(n);
  const nyArr = new Float64Array(n);
  for (let i = 0; i < n; i++) {
    const a = poly[i];
    const b = poly[(i + 1) % n];
    const dx = b[0] - a[0];
    const dy = b[1] - a[1];
    const len = Math.hypot(dx, dy);
    if (len >= EPS) {
      nxArr[i] = dy / len;
      nyArr[i] = -dx / len;
    }
  }

  const out: Polygon2D = new Array(n);
  const miterLimit = 3.0;
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;

  for (let i = 0; i < n; i++) {
    const prev = (i - 1 + n) % n;
    const n1x = nxArr[prev];
    const n1y = nyArr[prev];
    const n2x = nxArr[i];
    const n2y = nyArr[i];
    let bx = n1x + n2x;
    let by = n1y + n2y;
    const blen = Math.hypot(bx, by);
    let ox: number;
    let oy: number;
    if (blen < 1e-4) {
      ox = poly[i][0] + n2x * delta;
      oy = poly[i][1] + n2y * delta;
    } else {
      bx /= blen;
      by /= blen;
      const dot = Math.max(0.25, bx * n2x + by * n2y);
      const scale = Math.min(miterLimit, 1 / dot) * delta;
      ox = poly[i][0] + bx * scale;
      oy = poly[i][1] + by * scale;
    }
    out[i] = [ox, oy];
    if (ox < minX) minX = ox;
    if (oy < minY) minY = oy;
    if (ox > maxX) maxX = ox;
    if (oy > maxY) maxY = oy;
  }

  if (maxX - minX < 0.1 || maxY - minY < 0.1) return null;

  const cleaned = cleanupPolygon(out);
  if (!cleaned) return null;

  const newArea = polygonSignedArea(cleaned);
  if (origArea > 0 && newArea <= 0.04) return null;
  if (origArea < 0 && newArea >= -0.04) return null;

  // Reject or untangle self-intersecting loops on reasonably sized polygons
  if (cleaned.length <= 256 && polygonSelfIntersects(cleaned)) {
    const untangled = untangleLargestLoop(cleaned, targetSign);
    if (!untangled || polygonSelfIntersects(untangled)) return null;
    return untangled;
  }

  return cleaned;
}

export function offsetPolygons(polygons: Polygon2D[], delta: number): Polygon2D[] {
  const result: Polygon2D[] = [];
  for (let i = 0; i < polygons.length; i++) {
    const off = offsetPolygon(polygons[i], delta);
    if (off && off.length >= 3) {
      result.push(off);
    }
  }
  return result;
}

/**
 * Exact ray-polygon segment clipper using even-odd parity with per-polygon AABB quick-reject.
 * Retained for backwards compatibility with callers outside the scanline hot path.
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

  const sMinX = Math.min(a[0], b[0]);
  const sMaxX = Math.max(a[0], b[0]);
  const sMinY = Math.min(a[1], b[1]);
  const sMaxY = Math.max(a[1], b[1]);

  const ts: number[] = [];
  for (let pi = 0; pi < polys.length; pi++) {
    const poly = polys[pi];
    const [pMinX, pMinY, pMaxX, pMaxY] = polygonBBox(poly);
    if (sMaxX < pMinX || sMinX > pMaxX || sMaxY < pMinY || sMinY > pMaxY) continue;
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
  const unique: number[] = [0];
  for (let i = 0; i < ts.length; i++) {
    if (ts[i] - unique[unique.length - 1] > 1e-6) {
      unique.push(ts[i]);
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
    if (pointInPolygons([a[0] + dx * tm, a[1] + dy * tm], polys)) {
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
  for (let pi = 0; pi < polys.length; pi++) {
    const poly = polys[pi];
    for (let i = 0; i < poly.length; i++) {
      const x = poly[i][0];
      const y = poly[i][1];
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
    }
  }
  if (!Number.isFinite(minX)) return null;
  return [minX, minY, maxX, maxY];
}

// --- Fast Flat Y-Bucketed Edge Table ---

interface FlatEdgeTable {
  count: number;
  minX: number;
  minY: number;
  maxX: number;
  maxY: number;
  eY0: Float64Array;
  eY1: Float64Array;
  eX0: Float64Array;
  eInvSlope: Float64Array;
  bandHeight: number;
  bandCount: number;
  bands: Int32Array[];
}

function buildFlatEdgeTable(polys: Polygon2D[], cos = 1, sin = 0): FlatEdgeTable | null {
  let edgeCap = 0;
  for (let pi = 0; pi < polys.length; pi++) {
    edgeCap += polys[pi].length;
  }
  if (edgeCap === 0) return null;

  const eY0 = new Float64Array(edgeCap);
  const eY1 = new Float64Array(edgeCap);
  const eX0 = new Float64Array(edgeCap);
  const eInvSlope = new Float64Array(edgeCap);

  let count = 0;
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;

  const rotated = cos !== 1 || sin !== 0;

  for (let pi = 0; pi < polys.length; pi++) {
    const poly = polys[pi];
    const n = poly.length;
    if (n < 3) continue;
    for (let i = 0; i < n; i++) {
      const a = poly[i];
      const b = poly[(i + 1) % n];
      const x1 = rotated ? a[0] * cos + a[1] * sin : a[0];
      const y1 = rotated ? -a[0] * sin + a[1] * cos : a[1];
      const x2 = rotated ? b[0] * cos + b[1] * sin : b[0];
      const y2 = rotated ? -b[0] * sin + b[1] * cos : b[1];

      if (x1 < minX) minX = x1;
      if (x1 > maxX) maxX = x1;
      if (y1 < minY) minY = y1;
      if (y1 > maxY) maxY = y1;

      const dy = y2 - y1;
      if (dy > -1e-9 && dy < 1e-9) continue; // skip horizontal edges

      if (y1 < y2) {
        eY0[count] = y1;
        eY1[count] = y2;
        eX0[count] = x1;
        eInvSlope[count] = (x2 - x1) / dy;
      } else {
        eY0[count] = y2;
        eY1[count] = y1;
        eX0[count] = x2;
        eInvSlope[count] = (x1 - x2) / -dy;
      }
      count++;
    }
  }

  if (count === 0 || !Number.isFinite(minY)) return null;

  const spanY = Math.max(0.1, maxY - minY);
  const bandCount = Math.max(1, Math.min(256, Math.ceil(spanY / 2.0)));
  const bandHeight = spanY / bandCount;
  const bandLists: number[][] = Array.from({ length: bandCount }, () => []);

  for (let i = 0; i < count; i++) {
    let b0 = Math.floor((eY0[i] - minY) / bandHeight);
    let b1 = Math.floor((eY1[i] - minY) / bandHeight);
    if (b0 < 0) b0 = 0;
    if (b1 >= bandCount) b1 = bandCount - 1;
    for (let b = b0; b <= b1; b++) {
      bandLists[b].push(i);
    }
  }

  return {
    count,
    minX,
    minY,
    maxX,
    maxY,
    eY0,
    eY1,
    eX0,
    eInvSlope,
    bandHeight,
    bandCount,
    bands: bandLists.map((list) => Int32Array.from(list)),
  };
}

function scanlineXIntervals(table: FlatEdgeTable, y: number, outXs: number[]): number {
  outXs.length = 0;
  if (y < table.minY || y >= table.maxY) return 0;
  let bandIdx = Math.floor((y - table.minY) / table.bandHeight);
  if (bandIdx < 0) bandIdx = 0;
  if (bandIdx >= table.bandCount) bandIdx = table.bandCount - 1;
  const band = table.bands[bandIdx];
  const eY0 = table.eY0;
  const eY1 = table.eY1;
  const eX0 = table.eX0;
  const eInvSlope = table.eInvSlope;

  for (let i = 0; i < band.length; i++) {
    const e = band[i];
    const y0 = eY0[e];
    if (y0 <= y && y < eY1[e]) {
      outXs.push(eX0[e] + (y - y0) * eInvSlope[e]);
    }
  }

  const len = outXs.length;
  if (len <= 1) return 0;
  // Insertion sort is blazingly fast for typical 2–16 scanline intersections.
  if (len <= 24) {
    for (let i = 1; i < len; i++) {
      const key = outXs[i];
      let j = i - 1;
      while (j >= 0 && outXs[j] > key) {
        outXs[j + 1] = outXs[j];
        j--;
      }
      outXs[j + 1] = key;
    }
  } else {
    outXs.sort((a, b) => a - b);
  }
  return len;
}

function pointInEdgeTable(table: FlatEdgeTable, x: number, y: number): boolean {
  if (y < table.minY || y >= table.maxY || x < table.minX || x > table.maxX) return false;
  let bandIdx = Math.floor((y - table.minY) / table.bandHeight);
  if (bandIdx < 0) bandIdx = 0;
  if (bandIdx >= table.bandCount) bandIdx = table.bandCount - 1;
  const band = table.bands[bandIdx];
  const eY0 = table.eY0;
  const eY1 = table.eY1;
  const eX0 = table.eX0;
  const eInvSlope = table.eInvSlope;

  let inside = false;
  for (let i = 0; i < band.length; i++) {
    const e = band[i];
    const y0 = eY0[e];
    if (y0 <= y && y < eY1[e]) {
      if (x < eX0[e] + (y - y0) * eInvSlope[e]) {
        inside = !inside;
      }
    }
  }
  return inside;
}

/**
 * Emits flat rotated scanline segments directly as [x1, y1, x2, y2, ...] into a callback.
 * Zero Segment2D object allocations in the inner loop!
 */
export function emitRotatedScanlines(
  polys: Polygon2D[],
  spacing: number,
  angleRad: number,
  emit: (x1: number, y1: number, x2: number, y2: number) => void
): void {
  const cos = Math.cos(angleRad);
  const sin = Math.sin(angleRad);
  const table = buildFlatEdgeTable(polys, cos, sin);
  if (!table) return;

  const safeSpacing = Math.max(0.25, spacing);
  const xs: number[] = [];
  let rowIdx = 0;

  for (let y = table.minY + safeSpacing * 0.25; y < table.maxY; y += safeSpacing) {
    const n = scanlineXIntervals(table, y, xs);
    const rev = (rowIdx & 1) === 1;
    if (!rev) {
      for (let k = 0; k + 1 < n; k += 2) {
        const x0 = xs[k];
        const x1 = xs[k + 1];
        if (x1 - x0 < 0.08) continue;
        emit(x0 * cos - y * sin, x0 * sin + y * cos, x1 * cos - y * sin, x1 * sin + y * cos);
      }
    } else {
      const lastPair = (n & ~1) - 2;
      for (let k = lastPair; k >= 0; k -= 2) {
        const x0 = xs[k];
        const x1 = xs[k + 1];
        if (x1 - x0 < 0.08) continue;
        emit(x1 * cos - y * sin, x1 * sin + y * cos, x0 * cos - y * sin, x0 * sin + y * cos);
      }
    }
    rowIdx++;
  }
}

export function emitSolidRectilinear(
  polys: Polygon2D[],
  lineWidth: number,
  layerIndex: number,
  emit: (x1: number, y1: number, x2: number, y2: number) => void
): void {
  const angle = layerIndex % 2 === 0 ? Math.PI / 4 : -Math.PI / 4;
  emitRotatedScanlines(polys, lineWidth * 0.96, angle, emit);
}

/**
 * Zero-allocation callback-based infill generator across all 5 patterns.
 * Uses rotated scanline sweep (grid/rectilinear/lightning) and Y-bucketed flat edge tables (gyroid/honeycomb).
 */
export function emitInfillSegments(
  regions: Polygon2D[],
  pattern: InfillPattern,
  densityPct: number,
  lineWidth: number,
  layerIndex: number,
  z: number,
  emit: (x1: number, y1: number, x2: number, y2: number) => void,
  topRegionsAbove?: Polygon2D[]
): void {
  if (regions.length === 0 || densityPct <= 0) return;
  const fraction = Math.max(0.01, Math.min(1, densityPct / 100));
  const spacing = Math.max(lineWidth, lineWidth / fraction);

  if (pattern === "rectilinear") {
    const angle = layerIndex % 2 === 0 ? Math.PI / 4 : -Math.PI / 4;
    emitRotatedScanlines(regions, spacing, angle, emit);
    return;
  }

  if (pattern === "grid") {
    // Two orthogonal directions at 2x spacing give exact requested density (1/(2s) + 1/(2s) = 1/s).
    emitRotatedScanlines(regions, spacing * 2, Math.PI / 4, emit);
    emitRotatedScanlines(regions, spacing * 2, -Math.PI / 4, emit);
    return;
  }

  const table = buildFlatEdgeTable(regions);
  if (!table) return;

  if (pattern === "gyroid") {
    const k = (2 * Math.PI) / Math.max(3, spacing * 1.8);
    const phase = Math.cos(z * k);
    const stepX = Math.max(0.8, spacing * 0.35);
    const amp = Math.max(0.6, spacing * 0.32);
    const ampCos = phase * amp;
    const xs: number[] = [];

    for (let yBase = table.minY; yBase <= table.maxY; yBase += spacing) {
      // Query horizontal span covering the wave's vertical sweep [yBase-amp, yBase+amp]
      let rowMinX = Infinity;
      let rowMaxX = -Infinity;
      const ys = [yBase - Math.abs(ampCos), yBase, yBase + Math.abs(ampCos)];
      for (let yi = 0; yi < 3; yi++) {
        const n = scanlineXIntervals(table, ys[yi], xs);
        if (n >= 2) {
          if (xs[0] < rowMinX) rowMinX = xs[0];
          if (xs[n - 1] > rowMaxX) rowMaxX = xs[n - 1];
        }
      }
      if (rowMaxX <= rowMinX) continue;

      let prevX = rowMinX;
      let prevY = yBase + Math.sin(prevX * k) * ampCos;
      let prevInside = pointInEdgeTable(table, prevX, prevY);

      for (let x = rowMinX + stepX; x <= rowMaxX + stepX; x += stepX) {
        const cx = x > rowMaxX ? rowMaxX : x;
        const cy = yBase + Math.sin(cx * k) * ampCos;
        const inside = pointInEdgeTable(table, cx, cy);
        if (prevInside && inside) {
          emit(prevX, prevY, cx, cy);
        } else if (prevInside !== inside) {
          // Single-iteration midpoint refinement keeps wave edges tight to the wall.
          const mx = (prevX + cx) * 0.5;
          const my = (prevY + cy) * 0.5;
          if (prevInside) {
            emit(prevX, prevY, mx, my);
          } else {
            emit(mx, my, cx, cy);
          }
        }
        prevX = cx;
        prevY = cy;
        prevInside = inside;
        if (cx === rowMaxX) break;
      }
    }
    return;
  }

  const clipSegmentToRegions = (
    x1: number,
    y1: number,
    x2: number,
    y2: number,
    bboxes: [number, number, number, number][]
  ): void => {
    const dx = x2 - x1;
    const dy = y2 - y1;
    const segLen = Math.hypot(dx, dy);
    if (segLen < 0.08) return;
    const sMinX = x1 < x2 ? x1 : x2;
    const sMaxX = x1 > x2 ? x1 : x2;
    const sMinY = y1 < y2 ? y1 : y2;
    const sMaxY = y1 > y2 ? y1 : y2;
    const ts: number[] = [0, 1];

    for (let pi = 0; pi < regions.length; pi++) {
      const bb = bboxes[pi];
      if (sMaxX < bb[0] || sMinX > bb[2] || sMaxY < bb[1] || sMinY > bb[3]) continue;
      const poly = regions[pi];
      const n = poly.length;
      for (let i = 0; i < n; i++) {
        const p1 = poly[i];
        const p2 = poly[(i + 1) % n];
        const ex = p2[0] - p1[0];
        const ey = p2[1] - p1[1];
        const denom = dx * ey - dy * ex;
        if (Math.abs(denom) < 1e-10) continue;
        const qpx = p1[0] - x1;
        const qpy = p1[1] - y1;
        const t = (qpx * ey - qpy * ex) / denom;
        const u = (qpx * dy - qpy * dx) / denom;
        if (t > 1e-6 && t < 1 - 1e-6 && u >= 0 && u < 1) {
          ts.push(t);
        }
      }
    }

    if (ts.length > 2) ts.sort((a, b) => a - b);
    for (let i = 0; i < ts.length - 1; i++) {
      const t0 = ts[i];
      const t1 = ts[i + 1];
      if ((t1 - t0) * segLen < 0.08) continue;
      const tm = (t0 + t1) * 0.5;
      if (pointInEdgeTable(table, x1 + dx * tm, y1 + dy * tm)) {
        emit(x1 + dx * t0, y1 + dy * t0, x1 + dx * t1, y1 + dy * t1);
      }
    }
  };

  if (pattern === "honeycomb") {
    // True regular hexagonal tiling (0°, +60°, -60°) with zero duplicate shared edges.
    // Unique edge length per hex = 3a, area = (3*sqrt(3)/2)*a^2 => a = 1.1547 * spacing.
    const side = Math.max(1.2, spacing * 1.1547);
    const h2 = side * 0.8660254;
    const periodX = side * 3;
    const bboxes = regions.map(polygonBBox);
    const rowStart = Math.floor(table.minY / h2) - 1;
    const rowEnd = Math.ceil(table.maxY / h2) + 1;
    const bxStart = Math.floor(table.minX / periodX) * periodX - periodX;
    const bxEnd = table.maxX + periodX;

    for (let row = rowStart; row <= rowEnd; row++) {
      const y0 = row * h2;
      const y1 = y0 + h2;
      const even = (row & 1) === 0;
      for (let bx = bxStart; bx <= bxEnd; bx += periodX) {
        if (even) {
          clipSegmentToRegions(bx, y0, bx + side, y0, bboxes);
          clipSegmentToRegions(bx + side, y0, bx + side * 1.5, y1, bboxes);
          clipSegmentToRegions(bx + side * 2.5, y1, bx + periodX, y0, bboxes);
        } else {
          clipSegmentToRegions(bx + side * 1.5, y0, bx + side * 2.5, y0, bboxes);
          clipSegmentToRegions(bx + side * 1.5, y0, bx + side, y1, bboxes);
          clipSegmentToRegions(bx + side * 2.5, y0, bx + periodX, y1, bboxes);
        }
      }
    }
    return;
  }

  // lightning: sparse support ribs anchored to perimeter walls and clipped strictly inside current layer
  const targetRegions = topRegionsAbove && topRegionsAbove.length > 0 ? topRegionsAbove : regions;
  const sparseSpacing = Math.max(lineWidth * 4, spacing * 1.8);
  const angle = layerIndex % 2 === 0 ? 0 : Math.PI / 2;
  if (targetRegions === regions) {
    emitRotatedScanlines(regions, sparseSpacing, angle, emit);
    return;
  }

  const bboxes = regions.map(polygonBBox);
  // 1. Anchor each supported region centroid above to the nearest shell vertex on this layer
  const outerPolys = regions.filter(isOuterPolygon);
  const shellPolys = outerPolys.length > 0 ? outerPolys : regions;
  for (let ti = 0; ti < targetRegions.length; ti++) {
    const tp = targetRegions[ti];
    if (tp.length < 3 || !isOuterPolygon(tp)) continue;
    let cx = 0;
    let cy = 0;
    for (let i = 0; i < tp.length; i++) {
      cx += tp[i][0];
      cy += tp[i][1];
    }
    cx /= tp.length;
    cy /= tp.length;
    if (!pointInEdgeTable(table, cx, cy)) continue;

    let bestDistSq = Infinity;
    let bestPt: Point2D | null = null;
    for (let pi = 0; pi < shellPolys.length; pi++) {
      const sp = shellPolys[pi];
      for (let i = 0; i < sp.length; i++) {
        const dx = sp[i][0] - cx;
        const dy = sp[i][1] - cy;
        const dSq = dx * dx + dy * dy;
        if (dSq > 0.25 && dSq < bestDistSq) {
          bestDistSq = dSq;
          bestPt = sp[i];
        }
      }
    }
    if (bestPt) {
      clipSegmentToRegions(cx, cy, bestPt[0], bestPt[1], bboxes);
    }
  }

  // 2. Sparse support lines beneath top regions, strictly clipped to current layer interior
  emitRotatedScanlines(targetRegions, sparseSpacing, angle, (x1, y1, x2, y2) => {
    clipSegmentToRegions(x1, y1, x2, y2, bboxes);
  });
}

function generateRotatedLines(
  polys: Polygon2D[],
  spacing: number,
  angleRad: number
): Segment2D[] {
  const out: Segment2D[] = [];
  emitRotatedScanlines(polys, spacing, angleRad, (x1, y1, x2, y2) => {
    out.push([[x1, y1], [x2, y2]]);
  });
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

export function generateInfillSegments(
  regions: Polygon2D[],
  pattern: InfillPattern,
  densityPct: number,
  lineWidth: number,
  layerIndex: number,
  z: number,
  topRegionsAbove?: Polygon2D[]
): Segment2D[] {
  const out: Segment2D[] = [];
  emitInfillSegments(
    regions,
    pattern,
    densityPct,
    lineWidth,
    layerIndex,
    z,
    (x1, y1, x2, y2) => {
      out.push([[x1, y1], [x2, y2]]);
    },
    topRegionsAbove
  );
  return out;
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
