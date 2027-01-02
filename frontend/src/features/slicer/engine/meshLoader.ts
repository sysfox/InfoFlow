import { safeUnzip3mf } from "./safeUnzip";
import { computeWorldBounds, eulerXYZToMatrix3 } from "./transformMath";
import type { BBox3D, ParsedMeshPart, SceneObject } from "./types";

export function computeNormalsAndNormalize(rawPositions: ArrayLike<number>): {
  triangles: Float32Array;
  normals: Float32Array;
  bbox: BBox3D;
  triangleCount: number;
} {
  const triCount = Math.floor(rawPositions.length / 9);
  if (triCount === 0) {
    throw new Error("Mesh contains no triangles");
  }

  let minX = Infinity;
  let minY = Infinity;
  let minZ = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  let maxZ = -Infinity;

  for (let i = 0; i < triCount * 9; i += 3) {
    const x = rawPositions[i];
    const y = rawPositions[i + 1];
    const z = rawPositions[i + 2];
    if (x < minX) minX = x;
    if (y < minY) minY = y;
    if (z < minZ) minZ = z;
    if (x > maxX) maxX = x;
    if (y > maxY) maxY = y;
    if (z > maxZ) maxZ = z;
  }

  const cx = (minX + maxX) / 2;
  const cy = (minY + maxY) / 2;
  const zShift = minZ;

  const triangles = new Float32Array(triCount * 9);
  const normals = new Float32Array(triCount * 9);

  for (let t = 0; t < triCount; t++) {
    const b = t * 9;
    const x1 = rawPositions[b] - cx;
    const y1 = rawPositions[b + 1] - cy;
    const z1 = rawPositions[b + 2] - zShift;
    const x2 = rawPositions[b + 3] - cx;
    const y2 = rawPositions[b + 4] - cy;
    const z2 = rawPositions[b + 5] - zShift;
    const x3 = rawPositions[b + 6] - cx;
    const y3 = rawPositions[b + 7] - cy;
    const z3 = rawPositions[b + 8] - zShift;

    triangles[b] = x1;
    triangles[b + 1] = y1;
    triangles[b + 2] = z1;
    triangles[b + 3] = x2;
    triangles[b + 4] = y2;
    triangles[b + 5] = z2;
    triangles[b + 6] = x3;
    triangles[b + 7] = y3;
    triangles[b + 8] = z3;

    const ux = x2 - x1;
    const uy = y2 - y1;
    const uz = z2 - z1;
    const vx = x3 - x1;
    const vy = y3 - y1;
    const vz = z3 - z1;
    let nx = uy * vz - uz * vy;
    let ny = uz * vx - ux * vz;
    let nz = ux * vy - uy * vx;
    const len = Math.hypot(nx, ny, nz);
    if (len > 1e-12) {
      nx /= len;
      ny /= len;
      nz /= len;
    } else {
      nx = 0;
      ny = 0;
      nz = 1;
    }
    normals[b] = nx;
    normals[b + 1] = ny;
    normals[b + 2] = nz;
    normals[b + 3] = nx;
    normals[b + 4] = ny;
    normals[b + 5] = nz;
    normals[b + 6] = nx;
    normals[b + 7] = ny;
    normals[b + 8] = nz;
  }

  const sizeX = maxX - minX;
  const sizeY = maxY - minY;
  const sizeZ = maxZ - minZ;

  return {
    triangles,
    normals,
    bbox: {
      min: [-sizeX / 2, -sizeY / 2, 0],
      max: [sizeX / 2, sizeY / 2, sizeZ],
      size: [sizeX, sizeY, sizeZ],
    },
    triangleCount: triCount,
  };
}

function baseName(filename: string): string {
  const clean = filename.replace(/\\/g, "/").split("/").pop() ?? filename;
  return clean.replace(/\.(stl|obj|3mf|step|stp)$/i, "") || "Model";
}

function isBinaryStl(buffer: ArrayBuffer): boolean {
  if (buffer.byteLength < 84) return false;
  const dv = new DataView(buffer);
  const triCount = dv.getUint32(80, true);
  // Check exact binary size FIRST: many binary STLs begin with "solid" in the 80-byte header.
  return 84 + triCount * 50 === buffer.byteLength;
}

export function parseStlBuffer(buffer: ArrayBuffer, filename: string): ParsedMeshPart[] {
  let positions: ArrayLike<number>;
  if (isBinaryStl(buffer)) {
    const dv = new DataView(buffer);
    const triCount = dv.getUint32(80, true);
    const arr = new Float32Array(triCount * 9);
    let offset = 84;
    let wi = 0;
    for (let i = 0; i < triCount; i++) {
      // Skip stored normal (12 bytes), read 3 vertices (36 bytes), skip attribute (2 bytes)
      offset += 12;
      for (let v = 0; v < 3; v++) {
        arr[wi++] = dv.getFloat32(offset, true);
        arr[wi++] = dv.getFloat32(offset + 4, true);
        arr[wi++] = dv.getFloat32(offset + 8, true);
        offset += 12;
      }
      offset += 2;
    }
    positions = arr;
  } else {
    const arr: number[] = [];
    const text = new TextDecoder("utf-8").decode(buffer);
    const re = /vertex\s+([+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)\s+([+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)\s+([+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)/gi;
    let m: RegExpExecArray | null;
    while ((m = re.exec(text)) !== null) {
      arr.push(Number(m[1]), Number(m[2]), Number(m[3]));
    }
    positions = arr;
  }

  const built = computeNormalsAndNormalize(positions);
  return [{ name: baseName(filename), ...built }];
}

export function parseObjBuffer(buffer: ArrayBuffer, filename: string): ParsedMeshPart[] {
  const text = new TextDecoder("utf-8").decode(buffer);
  const vertices: number[] = [];
  const groups = new Map<string, number[]>();
  let currentGroup = baseName(filename);

  const ensureGroup = (name: string): number[] => {
    let arr = groups.get(name);
    if (!arr) {
      arr = [];
      groups.set(name, arr);
    }
    return arr;
  };

  const lines = text.split(/\r?\n/);
  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    const parts = line.split(/\s+/);
    const tag = parts[0];
    if (tag === "v" && parts.length >= 4) {
      vertices.push(Number(parts[1]), Number(parts[2]), Number(parts[3]));
    } else if ((tag === "o" || tag === "g") && parts.length >= 2) {
      const label = parts.slice(1).join(" ").trim();
      if (label) currentGroup = label;
    } else if (tag === "f" && parts.length >= 4) {
      const totalVerts = Math.floor(vertices.length / 3);
      const idxs: number[] = [];
      for (let i = 1; i < parts.length; i++) {
        const tok = parts[i].split("/")[0];
        let vi = parseInt(tok, 10);
        if (!Number.isFinite(vi) || vi === 0) continue;
        vi = vi < 0 ? totalVerts + vi : vi - 1;
        if (vi >= 0 && vi < totalVerts) {
          idxs.push(vi);
        }
      }
      if (idxs.length >= 3) {
        const dst = ensureGroup(currentGroup);
        // Fan triangulate convex/n-gon faces
        for (let i = 1; i < idxs.length - 1; i++) {
          const i0 = idxs[0] * 3;
          const i1 = idxs[i] * 3;
          const i2 = idxs[i + 1] * 3;
          dst.push(
            vertices[i0], vertices[i0 + 1], vertices[i0 + 2],
            vertices[i1], vertices[i1 + 1], vertices[i1 + 2],
            vertices[i2], vertices[i2 + 1], vertices[i2 + 2]
          );
        }
      }
    }
  }

  const parts: ParsedMeshPart[] = [];
  for (const [name, positions] of groups) {
    if (positions.length >= 9) {
      parts.push({ name, ...computeNormalsAndNormalize(positions) });
    }
  }
  if (parts.length === 0) {
    throw new Error("OBJ file contains no valid faces");
  }
  return parts;
}

// Pure-JS XML attribute extractor (safe in Web Workers without DOMParser).
function parseXmlAttrs(attrStr: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const re = /([\w:.-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(attrStr)) !== null) {
    attrs[m[1]] = m[2] ?? m[3] ?? "";
  }
  return attrs;
}

type Mat4 = [
  number, number, number, number,
  number, number, number, number,
  number, number, number, number,
  number, number, number, number,
];

const IDENTITY_MAT4: Mat4 = [
  1, 0, 0, 0,
  0, 1, 0, 0,
  0, 0, 1, 0,
  0, 0, 0, 1,
];

/** Parses 3MF 12-float affine matrix (m00 m01 m02 m10 m11 m12 m20 m21 m22 m30 m31 m32). */
function parse3mfTransform(raw?: string): Mat4 {
  if (!raw) return IDENTITY_MAT4;
  const nums = raw.trim().split(/\s+/).map(Number);
  if (nums.length !== 12 || nums.some((n) => !Number.isFinite(n))) {
    return IDENTITY_MAT4;
  }
  return [
    nums[0], nums[3], nums[6], nums[9],
    nums[1], nums[4], nums[7], nums[10],
    nums[2], nums[5], nums[8], nums[11],
    0, 0, 0, 1,
  ];
}

function mulMat4(a: Mat4, b: Mat4): Mat4 {
  const out = new Array<number>(16).fill(0) as Mat4;
  for (let r = 0; r < 4; r++) {
    for (let c = 0; c < 4; c++) {
      out[r * 4 + c] =
        a[r * 4 + 0] * b[0 * 4 + c] +
        a[r * 4 + 1] * b[1 * 4 + c] +
        a[r * 4 + 2] * b[2 * 4 + c] +
        a[r * 4 + 3] * b[3 * 4 + c];
    }
  }
  return out;
}

function applyMat4(m: Mat4, x: number, y: number, z: number): [number, number, number] {
  return [
    m[0] * x + m[1] * y + m[2] * z + m[3],
    m[4] * x + m[5] * y + m[6] * z + m[7],
    m[8] * x + m[9] * y + m[10] * z + m[11],
  ];
}

interface ThreeMfObjectDef {
  id: string;
  name: string;
  color?: string;
  meshPositions?: number[];
  components: Array<{ objectId: string; transform: Mat4 }>;
}

function parse3mfObjects(xml: string): Map<string, ThreeMfObjectDef> {
  const colors = new Map<string, string>();
  const bmRe = /<basematerials\b([^>]*)>([\s\S]*?)<\/basematerials>/gi;
  let bm: RegExpExecArray | null;
  while ((bm = bmRe.exec(xml)) !== null) {
    const gAttrs = parseXmlAttrs(bm[1]);
    const gid = gAttrs.id ?? "";
    const baseRe = /<base\b([^>]*)\/?>/gi;
    let idx = 0;
    let b: RegExpExecArray | null;
    while ((b = baseRe.exec(bm[2])) !== null) {
      const ba = parseXmlAttrs(b[1]);
      if (ba.displaycolor) {
        colors.set(`${gid}:${idx}`, ba.displaycolor.slice(0, 7));
      }
      idx++;
    }
  }

  const objects = new Map<string, ThreeMfObjectDef>();
  const objRe = /<object\b([^>]*)>([\s\S]*?)<\/object>/gi;
  let om: RegExpExecArray | null;
  while ((om = objRe.exec(xml)) !== null) {
    const attrs = parseXmlAttrs(om[1]);
    const id = attrs.id;
    if (!id) continue;
    const body = om[2];
    const colorKey = attrs.pid !== undefined && attrs.pindex !== undefined ? `${attrs.pid}:${attrs.pindex}` : "";
    const def: ThreeMfObjectDef = {
      id,
      name: attrs.name || `Object ${id}`,
      color: colorKey ? colors.get(colorKey) : undefined,
      components: [],
    };

    const meshMatch = /<mesh\b[^>]*>([\s\S]*?)<\/mesh>/i.exec(body);
    if (meshMatch) {
      const meshXml = meshMatch[1];
      const verts: number[] = [];
      const vRe = /<vertex\b([^>]*)\/?>/gi;
      let vm: RegExpExecArray | null;
      while ((vm = vRe.exec(meshXml)) !== null) {
        const va = parseXmlAttrs(vm[1]);
        verts.push(Number(va.x ?? 0), Number(va.y ?? 0), Number(va.z ?? 0));
      }
      const pos: number[] = [];
      const tRe = /<triangle\b([^>]*)\/?>/gi;
      let tm: RegExpExecArray | null;
      while ((tm = tRe.exec(meshXml)) !== null) {
        const ta = parseXmlAttrs(tm[1]);
        const v1 = parseInt(ta.v1 ?? "-1", 10) * 3;
        const v2 = parseInt(ta.v2 ?? "-1", 10) * 3;
        const v3 = parseInt(ta.v3 ?? "-1", 10) * 3;
        if (v1 >= 0 && v2 >= 0 && v3 >= 0 && v1 + 2 < verts.length && v2 + 2 < verts.length && v3 + 2 < verts.length) {
          pos.push(
            verts[v1], verts[v1 + 1], verts[v1 + 2],
            verts[v2], verts[v2 + 1], verts[v2 + 2],
            verts[v3], verts[v3 + 1], verts[v3 + 2]
          );
        }
      }
      if (pos.length >= 9) {
        def.meshPositions = pos;
      }
    }

    const cRe = /<component\b([^>]*)\/?>/gi;
    let cm: RegExpExecArray | null;
    while ((cm = cRe.exec(body)) !== null) {
      const ca = parseXmlAttrs(cm[1]);
      if (ca.objectid) {
        def.components.push({
          objectId: ca.objectid,
          transform: parse3mfTransform(ca.transform),
        });
      }
    }

    objects.set(id, def);
  }
  return objects;
}

export function parse3mfBuffer(buffer: ArrayBuffer, filename: string): ParsedMeshPart[] {
  const archive = safeUnzip3mf(new Uint8Array(buffer));
  const modelKey = Object.keys(archive).find((k) => k.toLowerCase() === "3d/3dmodel.model");
  if (!modelKey) {
    throw new Error("3MF archive does not contain 3D/3dmodel.model");
  }

  const decoder = new TextDecoder("utf-8");
  const rootXml = decoder.decode(archive[modelKey]);
  const objects = parse3mfObjects(rootXml);

  // Merge objects from referenced sub-model files (common in Bambu/Orca multi-part 3MFs)
  for (const [k, bytes] of Object.entries(archive)) {
    if (k !== modelKey && k.toLowerCase().endsWith(".model")) {
      const subObjs = parse3mfObjects(decoder.decode(bytes));
      for (const [oid, def] of subObjs) {
        if (!objects.has(oid)) objects.set(oid, def);
      }
    }
  }

  const collectPositions = (objId: string, mat: Mat4, out: number[], visited: Set<string>): void => {
    const def = objects.get(objId);
    if (!def || visited.has(objId)) return;
    visited.add(objId);
    if (def.meshPositions) {
      for (let i = 0; i < def.meshPositions.length; i += 3) {
        const [x, y, z] = applyMat4(mat, def.meshPositions[i], def.meshPositions[i + 1], def.meshPositions[i + 2]);
        out.push(x, y, z);
      }
    }
    for (const comp of def.components) {
      collectPositions(comp.objectId, mulMat4(mat, comp.transform), out, visited);
    }
    visited.delete(objId);
  };

  const parts: ParsedMeshPart[] = [];
  const itemRe = /<item\b([^>]*)\/?>/gi;
  let im: RegExpExecArray | null;
  let itemIdx = 0;
  while ((im = itemRe.exec(rootXml)) !== null) {
    const attrs = parseXmlAttrs(im[1]);
    if (!attrs.objectid) continue;
    const mat = parse3mfTransform(attrs.transform);
    const out: number[] = [];
    collectPositions(attrs.objectid, mat, out, new Set());
    if (out.length >= 9) {
      const def = objects.get(attrs.objectid);
      const label = def?.name || `${baseName(filename)} #${itemIdx + 1}`;
      parts.push({ name: label, color: def?.color, ...computeNormalsAndNormalize(out) });
      itemIdx++;
    }
  }

  if (parts.length === 0) {
    for (const def of objects.values()) {
      if (def.meshPositions && def.meshPositions.length >= 9) {
        parts.push({ name: def.name, color: def.color, ...computeNormalsAndNormalize(def.meshPositions) });
      }
    }
  }

  if (parts.length === 0) {
    throw new Error("3MF file contains no printable mesh geometry");
  }
  return parts;
}

export function parseMeshFile(filename: string, buffer: ArrayBuffer): ParsedMeshPart[] {
  const lower = filename.toLowerCase();
  if (lower.endsWith(".stl")) {
    return parseStlBuffer(buffer, filename);
  }
  if (lower.endsWith(".obj")) {
    return parseObjBuffer(buffer, filename);
  }
  if (lower.endsWith(".3mf")) {
    return parse3mfBuffer(buffer, filename);
  }
  throw new Error(`Unsupported mesh format: ${filename}`);
}

export interface OcctMeshEntry {
  name?: string;
  color?: [number, number, number];
  attributes?: {
    position?: {
      array?: ArrayLike<number>;
    };
  };
  index?: {
    array?: ArrayLike<number>;
  };
}

export interface OcctReadResult {
  success?: boolean;
  meshes?: OcctMeshEntry[];
}

function rgbArrayToHex(color?: [number, number, number]): string | undefined {
  if (!Array.isArray(color) || color.length < 3) return undefined;
  const maxVal = Math.max(color[0], color[1], color[2]);
  const scale = maxVal <= 1 ? 255 : 1;
  const toHex = (v: number) =>
    Math.max(0, Math.min(255, Math.round(v * scale)))
      .toString(16)
      .padStart(2, "0");
  return `#${toHex(color[0])}${toHex(color[1])}${toHex(color[2])}`;
}

export function buildPartsFromOcctResult(result: OcctReadResult, filename: string): ParsedMeshPart[] {
  if (!result || result.success === false || !Array.isArray(result.meshes)) {
    throw new Error(`Failed to parse STEP file: ${filename}`);
  }

  const stem = baseName(filename);
  const validMeshes: Array<{ name?: string; color?: string; positions: Float32Array }> = [];

  for (const mesh of result.meshes) {
    const posArr = mesh?.attributes?.position?.array;
    if (!posArr || posArr.length < 9) continue;

    const idxArr = mesh.index?.array;
    let positions: Float32Array;
    if (idxArr && idxArr.length >= 3) {
      const triCount = Math.floor(idxArr.length / 3);
      positions = new Float32Array(triCount * 9);
      let wi = 0;
      for (let t = 0; t < triCount; t++) {
        const i0 = idxArr[t * 3] * 3;
        const i1 = idxArr[t * 3 + 1] * 3;
        const i2 = idxArr[t * 3 + 2] * 3;
        if (i0 + 2 >= posArr.length || i1 + 2 >= posArr.length || i2 + 2 >= posArr.length) {
          continue;
        }
        positions[wi++] = posArr[i0];
        positions[wi++] = posArr[i0 + 1];
        positions[wi++] = posArr[i0 + 2];
        positions[wi++] = posArr[i1];
        positions[wi++] = posArr[i1 + 1];
        positions[wi++] = posArr[i1 + 2];
        positions[wi++] = posArr[i2];
        positions[wi++] = posArr[i2 + 1];
        positions[wi++] = posArr[i2 + 2];
      }
      if (wi < 9) continue;
      if (wi !== positions.length) {
        positions = positions.subarray(0, wi);
      }
    } else {
      const triCount = Math.floor(posArr.length / 9);
      if (triCount === 0) continue;
      positions = new Float32Array(triCount * 9);
      for (let i = 0; i < triCount * 9; i++) {
        positions[i] = posArr[i];
      }
    }

    validMeshes.push({
      name: mesh.name?.trim() || undefined,
      color: rgbArrayToHex(mesh.color),
      positions,
    });
  }

  if (validMeshes.length === 0) {
    throw new Error(`STEP file contains no solid mesh geometry: ${filename}`);
  }

  return validMeshes.map((entry, idx) => {
    const label = entry.name || (validMeshes.length > 1 ? `${stem} #${idx + 1}` : stem);
    return {
      name: label,
      color: entry.color,
      ...computeNormalsAndNormalize(entry.positions),
    };
  });
}

export function serializeSceneObjectsToBinaryStl(
  objects: SceneObject[],
  filename: string,
  bedCenter?: { width: number; depth: number }
): File {
  let totalTris = 0;
  for (const obj of objects) {
    totalTris += Math.floor(obj.triangles.length / 9);
  }
  if (totalTris === 0) {
    throw new Error("No triangles to export to STL");
  }

  const buffer = new ArrayBuffer(84 + totalTris * 50);
  const bytes = new Uint8Array(buffer);
  const header = "InfoFlow Binary STL Export";
  for (let i = 0; i < header.length; i++) {
    bytes[i] = header.charCodeAt(i);
  }
  const dv = new DataView(buffer);
  dv.setUint32(80, totalTris, true);

  const bedOffsetX = bedCenter ? bedCenter.width * 0.5 : 0;
  const bedOffsetY = bedCenter ? bedCenter.depth * 0.5 : 0;

  let offset = 84;
  for (const obj of objects) {
    const tris = obj.triangles;
    const triCount = Math.floor(tris.length / 9);
    if (triCount === 0) continue;

    const bounds = computeWorldBounds(obj);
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

    const tx = obj.position[0] + bedOffsetX;
    const ty = obj.position[1] + bedOffsetY;
    const tz = Math.max(0, obj.position[2]) - bounds.minZLocal;
    const flipWinding = ((obj.mirror[0] ? 1 : 0) ^ (obj.mirror[1] ? 1 : 0) ^ (obj.mirror[2] ? 1 : 0)) === 1;

    for (let t = 0; t < triCount; t++) {
      const b = t * 9;
      const lx1 = tris[b];
      const ly1 = tris[b + 1];
      const lz1 = tris[b + 2] - bounds.centerZ;
      const lx2 = tris[b + 3];
      const ly2 = tris[b + 4];
      const lz2 = tris[b + 5] - bounds.centerZ;
      const lx3 = tris[b + 6];
      const ly3 = tris[b + 7];
      const lz3 = tris[b + 8] - bounds.centerZ;

      const x1 = m0 * lx1 + m1 * ly1 + m2 * lz1 + tx;
      const y1 = m3 * lx1 + m4 * ly1 + m5 * lz1 + ty;
      const z1 = m6 * lx1 + m7 * ly1 + m8 * lz1 + tz;

      let x2 = m0 * lx2 + m1 * ly2 + m2 * lz2 + tx;
      let y2 = m3 * lx2 + m4 * ly2 + m5 * lz2 + ty;
      let z2 = m6 * lx2 + m7 * ly2 + m8 * lz2 + tz;

      let x3 = m0 * lx3 + m1 * ly3 + m2 * lz3 + tx;
      let y3 = m3 * lx3 + m4 * ly3 + m5 * lz3 + ty;
      let z3 = m6 * lx3 + m7 * ly3 + m8 * lz3 + tz;

      if (flipWinding) {
        const tmpX = x2;
        const tmpY = y2;
        const tmpZ = z2;
        x2 = x3;
        y2 = y3;
        z2 = z3;
        x3 = tmpX;
        y3 = tmpY;
        z3 = tmpZ;
      }

      const ux = x2 - x1;
      const uy = y2 - y1;
      const uz = z2 - z1;
      const vx = x3 - x1;
      const vy = y3 - y1;
      const vz = z3 - z1;
      let nx = uy * vz - uz * vy;
      let ny = uz * vx - ux * vz;
      let nz = ux * vy - uy * vx;
      const len = Math.hypot(nx, ny, nz);
      if (len > 1e-12) {
        nx /= len;
        ny /= len;
        nz /= len;
      } else {
        nx = 0;
        ny = 0;
        nz = 1;
      }

      dv.setFloat32(offset, nx, true);
      dv.setFloat32(offset + 4, ny, true);
      dv.setFloat32(offset + 8, nz, true);
      dv.setFloat32(offset + 12, x1, true);
      dv.setFloat32(offset + 16, y1, true);
      dv.setFloat32(offset + 20, z1, true);
      dv.setFloat32(offset + 24, x2, true);
      dv.setFloat32(offset + 28, y2, true);
      dv.setFloat32(offset + 32, z2, true);
      dv.setFloat32(offset + 36, x3, true);
      dv.setFloat32(offset + 40, y3, true);
      dv.setFloat32(offset + 44, z3, true);
      dv.setUint16(offset + 48, 0, true);
      offset += 50;
    }
  }

  const outName = `${baseName(filename)}.stl`;
  return new File([buffer], outName, { type: "model/stl" });
}
