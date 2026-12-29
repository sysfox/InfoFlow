export interface ArrangeableItem {
  id: string;
  width: number;
  depth: number;
}

export interface ArrangeResult {
  positions: Record<string, [number, number]>;
  overflowIds: string[];
}

/**
 * Shelf/skyline 2D bin-packing centered on the build plate (origin at bed center).
 */
export function autoArrangePlate(
  items: ArrangeableItem[],
  bedWidth: number,
  bedDepth: number,
  spacingMm = 6
): ArrangeResult {
  const positions: Record<string, [number, number]> = {};
  const overflowIds: string[] = [];
  if (items.length === 0) return { positions, overflowIds };

  const margin = 4;
  const usableW = Math.max(10, bedWidth - margin * 2);
  const usableD = Math.max(10, bedDepth - margin * 2);

  // Sort tallest first for tight shelf packing.
  const sorted = [...items].sort((a, b) => b.depth - a.depth || b.width - a.width);

  interface Placed {
    id: string;
    x: number;
    y: number;
    w: number;
    d: number;
  }

  const placed: Placed[] = [];
  let cursorX = 0;
  let cursorY = 0;
  let shelfH = 0;
  let maxRowW = 0;

  for (const item of sorted) {
    const w = Math.max(1, item.width);
    const d = Math.max(1, item.depth);

    if (cursorX > 0 && cursorX + spacingMm + w > usableW) {
      cursorX = 0;
      cursorY += shelfH + spacingMm;
      shelfH = 0;
    }

    const px = cursorX === 0 ? 0 : cursorX + spacingMm;
    const py = cursorY;
    placed.push({ id: item.id, x: px, y: py, w, d });

    cursorX = px + w;
    shelfH = Math.max(shelfH, d);
    maxRowW = Math.max(maxRowW, cursorX);

    if (w > usableW || py + d > usableD) {
      overflowIds.push(item.id);
    }
  }

  const totalH = cursorY + shelfH;
  const offsetX = -maxRowW / 2;
  const offsetY = -totalH / 2;

  for (const p of placed) {
    positions[p.id] = [
      Number((offsetX + p.x + p.w / 2).toFixed(3)),
      Number((offsetY + p.y + p.d / 2).toFixed(3)),
    ];
  }

  return { positions, overflowIds };
}

/**
 * Returns Euler XYZ rotation [rx, ry, rz] (radians) rotating a face normal to point straight down (0, 0, -1).
 */
export function computeLayOnFaceRotation(faceNormal: [number, number, number]): [number, number, number] {
  const len = Math.hypot(faceNormal[0], faceNormal[1], faceNormal[2]);
  if (len < 1e-8) return [0, 0, 0];
  const nx = faceNormal[0] / len;
  const ny = faceNormal[1] / len;
  const nz = faceNormal[2] / len;

  // Target vector t = (0, 0, -1)
  const dot = -nz; // n · t
  if (dot > 0.999999) return [0, 0, 0];
  if (dot < -0.999999) return [Math.PI, 0, 0];

  // Rotation axis = n x t = (-ny, nx, 0)
  const ax = -ny;
  const ay = nx;
  const az = 0;
  const alen = Math.hypot(ax, ay);
  const ux = ax / alen;
  const uy = ay / alen;
  const half = Math.acos(Math.max(-1, Math.min(1, dot))) / 2;
  const s = Math.sin(half);
  const qx = ux * s;
  const qy = uy * s;
  const qz = az * s;
  const qw = Math.cos(half);

  // Convert quaternion to intrinsic XYZ Euler angles (Three.js default 'XYZ')
  const m11 = 1 - 2 * (qy * qy + qz * qz);
  const m12 = 2 * (qx * qy - qz * qw);
  const m13 = 2 * (qx * qz + qy * qw);
  const m22 = 1 - 2 * (qx * qx + qz * qz);
  const m23 = 2 * (qy * qz - qx * qw);
  const m32 = 2 * (qy * qz + qx * qw);
  const m33 = 1 - 2 * (qx * qx + qy * qy);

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
  return [rx, ry, rz];
}
