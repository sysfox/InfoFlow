import type { SceneObject } from "./types";

/**
 * 3×3 row-major rotation matrix matching Three.js intrinsic 'XYZ' Euler order
 * and slicerCore's transformObjectToBedWorld.
 */
export function eulerXYZToMatrix3(rx: number, ry: number, rz: number): Float64Array {
  const cx = Math.cos(rx);
  const sx = Math.sin(rx);
  const cy = Math.cos(ry);
  const sy = Math.sin(ry);
  const cz = Math.cos(rz);
  const sz = Math.sin(rz);

  const m = new Float64Array(9);
  m[0] = cy * cz;
  m[1] = -cy * sz;
  m[2] = sy;
  m[3] = cx * sz + sx * sy * cz;
  m[4] = cx * cz - sx * sy * sz;
  m[5] = -sx * cy;
  m[6] = sx * sz - cx * sy * cz;
  m[7] = sx * cz + cx * sy * sz;
  m[8] = cx * cy;
  return m;
}

/**
 * Converts intrinsic 'XYZ' Euler angles (radians) to quaternion [qx, qy, qz, qw].
 */
export function eulerXYZToQuat(rx: number, ry: number, rz: number): [number, number, number, number] {
  const c1 = Math.cos(rx * 0.5);
  const c2 = Math.cos(ry * 0.5);
  const c3 = Math.cos(rz * 0.5);
  const s1 = Math.sin(rx * 0.5);
  const s2 = Math.sin(ry * 0.5);
  const s3 = Math.sin(rz * 0.5);

  return [
    s1 * c2 * c3 + c1 * s2 * s3,
    c1 * s2 * c3 - s1 * c2 * s3,
    c1 * c2 * s3 + s1 * s2 * c3,
    c1 * c2 * c3 - s1 * s2 * s3,
  ];
}

/**
 * Multiplies two quaternions [x, y, z, w]: returns a * b.
 */
export function mulQuat(
  a: [number, number, number, number],
  b: [number, number, number, number]
): [number, number, number, number] {
  const [ax, ay, az, aw] = a;
  const [bx, by, bz, bw] = b;
  const qx = aw * bx + ax * bw + ay * bz - az * by;
  const qy = aw * by - ax * bz + ay * bw + az * bx;
  const qz = aw * bz + ax * by - ay * bx + az * bw;
  const qw = aw * bw - ax * bx - ay * by - az * bz;
  const len = Math.hypot(qx, qy, qz, qw);
  if (len < 1e-12) return [0, 0, 0, 1];
  return [qx / len, qy / len, qz / len, qw / len];
}

/**
 * Converts unit quaternion [qx, qy, qz, qw] to intrinsic 'XYZ' Euler angles (radians).
 */
export function quatToEulerXYZ(
  qx: number,
  qy: number,
  qz: number,
  qw: number
): [number, number, number] {
  const len = Math.hypot(qx, qy, qz, qw);
  const x = len > 1e-12 ? qx / len : 0;
  const y = len > 1e-12 ? qy / len : 0;
  const z = len > 1e-12 ? qz / len : 0;
  const w = len > 1e-12 ? qw / len : 1;

  const m11 = 1 - 2 * (y * y + z * z);
  const m12 = 2 * (x * y - z * w);
  const m13 = 2 * (x * z + y * w);
  const m22 = 1 - 2 * (x * x + z * z);
  const m23 = 2 * (y * z - x * w);
  const m32 = 2 * (y * z + x * w);
  const m33 = 1 - 2 * (x * x + y * y);

  const ry = Math.asin(Math.max(-1, Math.min(1, m13)));
  let rx = 0;
  let rz = 0;
  if (Math.abs(m13) < 0.9999999) {
    rx = Math.atan2(-m23, m33);
    rz = Math.atan2(-m12, m11);
  } else {
    rx = Math.atan2(m32, m22);
    rz = 0;
  }
  return [rx === 0 ? 0 : rx, ry === 0 ? 0 : ry, rz === 0 ? 0 : rz];
}

/**
 * Computes the shortest-arc quaternion rotating unit vector `normal` to (0, 0, -1).
 */
export function quatFromNormalToNegZ(normal: [number, number, number]): [number, number, number, number] {
  const len = Math.hypot(normal[0], normal[1], normal[2]);
  if (len < 1e-8) return [0, 0, 0, 1];
  const nx = normal[0] / len;
  const ny = normal[1] / len;
  const nz = normal[2] / len;

  const dot = -nz; // n · (0, 0, -1)
  if (dot > 0.999999) return [0, 0, 0, 1];
  if (dot < -0.999999) return [1, 0, 0, 0]; // 180° around X

  const ax = -ny;
  const ay = nx;
  const alen = Math.hypot(ax, ay);
  const ux = ax / alen;
  const uy = ay / alen;
  const half = Math.acos(Math.max(-1, Math.min(1, dot))) * 0.5;
  const s = Math.sin(half);
  return [ux * s, uy * s, 0, Math.cos(half)];
}

/**
 * Returns (minZ + maxZ) * 0.5 for interleaved triangle vertices.
 */
export function computeLocalZCenter(triangles: Float32Array): number {
  if (triangles.length < 3) return 0;
  let minZ = Infinity;
  let maxZ = -Infinity;
  for (let i = 2; i < triangles.length; i += 3) {
    const z = triangles[i];
    if (z < minZ) minZ = z;
    if (z > maxZ) maxZ = z;
  }
  if (!Number.isFinite(minZ) || !Number.isFinite(maxZ)) return 0;
  return (minZ + maxZ) * 0.5;
}

/**
 * Computes exact minimum Z relative to the mesh's local Z center after scale, mirror, and Euler XYZ rotation.
 */
export function computeRotatedMinZ(
  triangles: Float32Array,
  centerZ: number,
  rotation: [number, number, number],
  scale: [number, number, number],
  mirror: [boolean, boolean, boolean]
): number {
  if (triangles.length < 3) return 0;
  const m = eulerXYZToMatrix3(rotation[0], rotation[1], rotation[2]);
  const sx = Math.abs(scale[0]) * (mirror[0] ? -1 : 1);
  const sy = Math.abs(scale[1]) * (mirror[1] ? -1 : 1);
  const sz = Math.abs(scale[2]) * (mirror[2] ? -1 : 1);
  const r0 = m[6] * sx;
  const r1 = m[7] * sy;
  const r2 = m[8] * sz;

  let minZ = Infinity;
  for (let i = 0; i < triangles.length; i += 3) {
    const wz = r0 * triangles[i] + r1 * triangles[i + 1] + r2 * (triangles[i + 2] - centerZ);
    if (wz < minZ) minZ = wz;
  }
  return Number.isFinite(minZ) ? minZ : 0;
}

export interface WorldBoundsResult {
  min: [number, number, number];
  max: [number, number, number];
  size: [number, number, number];
  center: [number, number, number];
  minZLocal: number;
  centerZ: number;
}

/**
 * Computes exact world AABB after centering Z around (bbox.min[2] + bbox.max[2]) * 0.5,
 * applying scale/mirror + Euler XYZ rotation, and grounding bottom Z to Math.max(0, position[2]).
 */
export function computeWorldBounds(
  obj: Pick<SceneObject, "triangles" | "bbox" | "position" | "rotation" | "scale" | "mirror">
): WorldBoundsResult {
  const centerZ = (obj.bbox.min[2] + obj.bbox.max[2]) * 0.5;
  const m = eulerXYZToMatrix3(obj.rotation[0], obj.rotation[1], obj.rotation[2]);
  const sx = Math.abs(obj.scale[0]) * (obj.mirror[0] ? -1 : 1);
  const sy = Math.abs(obj.scale[1]) * (obj.mirror[1] ? -1 : 1);
  const sz = Math.abs(obj.scale[2]) * (obj.mirror[2] ? -1 : 1);

  const m0 = m[0] * sx;
  const m1 = m[1] * sy;
  const m2 = m[2] * sz;
  const m3 = m[3] * sx;
  const m4 = m[4] * sy;
  const m5 = m[5] * sz;
  const m6 = m[6] * sx;
  const m7 = m[7] * sy;
  const m8 = m[8] * sz;

  const tris = obj.triangles;
  if (tris.length < 3) {
    const px = obj.position[0];
    const py = obj.position[1];
    const pz = Math.max(0, obj.position[2]);
    return {
      min: [px, py, pz],
      max: [px, py, pz],
      size: [0, 0, 0],
      center: [px, py, pz],
      minZLocal: 0,
      centerZ,
    };
  }

  let minX = Infinity;
  let minY = Infinity;
  let minZ = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  let maxZ = -Infinity;

  for (let i = 0; i < tris.length; i += 3) {
    const lx = tris[i];
    const ly = tris[i + 1];
    const lz = tris[i + 2] - centerZ;
    const wx = m0 * lx + m1 * ly + m2 * lz;
    const wy = m3 * lx + m4 * ly + m5 * lz;
    const wz = m6 * lx + m7 * ly + m8 * lz;
    if (wx < minX) minX = wx;
    if (wy < minY) minY = wy;
    if (wz < minZ) minZ = wz;
    if (wx > maxX) maxX = wx;
    if (wy > maxY) maxY = wy;
    if (wz > maxZ) maxZ = wz;
  }

  const px = obj.position[0];
  const py = obj.position[1];
  const baseZ = Math.max(0, obj.position[2]);
  const zShift = baseZ - minZ;

  const wMinX = minX + px;
  const wMaxX = maxX + px;
  const wMinY = minY + py;
  const wMaxY = maxY + py;
  const wMinZ = baseZ;
  const wMaxZ = maxZ + zShift;

  return {
    min: [wMinX, wMinY, wMinZ],
    max: [wMaxX, wMaxY, wMaxZ],
    size: [wMaxX - wMinX, wMaxY - wMinY, wMaxZ - wMinZ],
    center: [(wMinX + wMaxX) * 0.5, (wMinY + wMaxY) * 0.5, (wMinZ + wMaxZ) * 0.5],
    minZLocal: minZ,
    centerZ,
  };
}

/**
 * Finds the dominant flat surface normal (by total triangle area) and returns the
 * absolute Euler XYZ rotation aligning that normal straight down (0, 0, -1).
 */
export function computeAutoOrientFlatRotation(
  triangles: Float32Array,
  normals: Float32Array
): [number, number, number] {
  const triCount = Math.floor(triangles.length / 9);
  if (triCount === 0) return [0, 0, 0];

  const step = 0.05;
  const clusters = new Map<string, { area: number; sx: number; sy: number; sz: number }>();

  for (let t = 0; t < triCount; t++) {
    const b = t * 9;
    const x1 = triangles[b];
    const y1 = triangles[b + 1];
    const z1 = triangles[b + 2];
    const ux = triangles[b + 3] - x1;
    const uy = triangles[b + 4] - y1;
    const uz = triangles[b + 5] - z1;
    const vx = triangles[b + 6] - x1;
    const vy = triangles[b + 7] - y1;
    const vz = triangles[b + 8] - z1;

    const cx = uy * vz - uz * vy;
    const cy = uz * vx - ux * vz;
    const cz = ux * vy - uy * vx;
    const crossLen = Math.hypot(cx, cy, cz);
    if (crossLen < 1e-8) continue;
    const area = 0.5 * crossLen;

    let nx = cx / crossLen;
    let ny = cy / crossLen;
    let nz = cz / crossLen;
    if (normals.length >= b + 3) {
      const fnx = normals[b];
      const fny = normals[b + 1];
      const fnz = normals[b + 2];
      const nLen = Math.hypot(fnx, fny, fnz);
      if (nLen > 1e-6) {
        nx = fnx / nLen;
        ny = fny / nLen;
        nz = fnz / nLen;
      }
    }

    const qx = Math.round(nx / step);
    const qy = Math.round(ny / step);
    const qz = Math.round(nz / step);
    const key = `${qx},${qy},${qz}`;
    const existing = clusters.get(key);
    if (existing) {
      existing.area += area;
      existing.sx += nx * area;
      existing.sy += ny * area;
      existing.sz += nz * area;
    } else {
      clusters.set(key, { area, sx: nx * area, sy: ny * area, sz: nz * area });
    }
  }

  let bestArea = -1;
  let bestNegZDot = -2;
  let bestNormal: [number, number, number] = [0, 0, -1];

  for (const c of clusters.values()) {
    const len = Math.hypot(c.sx, c.sy, c.sz);
    if (len < 1e-12) continue;
    const nx = c.sx / len;
    const ny = c.sy / len;
    const nz = c.sz / len;
    const negZDot = -nz;
    const areaTie = Math.abs(c.area - bestArea) <= Math.max(1e-4, bestArea * 1e-3);
    if (c.area > bestArea && !areaTie) {
      bestArea = c.area;
      bestNegZDot = negZDot;
      bestNormal = [nx, ny, nz];
    } else if (areaTie && negZDot > bestNegZDot) {
      bestArea = Math.max(bestArea, c.area);
      bestNegZDot = negZDot;
      bestNormal = [nx, ny, nz];
    }
  }

  const q = quatFromNormalToNegZ(bestNormal);
  return quatToEulerXYZ(q[0], q[1], q[2], q[3]);
}
