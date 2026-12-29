import { eulerXYZToQuat, mulQuat, quatFromNormalToNegZ, quatToEulerXYZ } from "./transformMath";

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
 * Returns Euler XYZ rotation [rx, ry, rz] (radians) rotating a world-space face normal
 * to point straight down (0, 0, -1). When currentRotation is provided, composes the
 * shortest-arc delta onto it so consecutive Lay-on-Face clicks accumulate properly.
 */
export function computeLayOnFaceRotation(
  faceNormal: [number, number, number],
  currentRotation?: [number, number, number]
): [number, number, number] {
  const qDelta = quatFromNormalToNegZ(faceNormal);
  if (currentRotation) {
    const qCur = eulerXYZToQuat(currentRotation[0], currentRotation[1], currentRotation[2]);
    const qNew = mulQuat(qDelta, qCur);
    return quatToEulerXYZ(qNew[0], qNew[1], qNew[2], qNew[3]);
  }
  return quatToEulerXYZ(qDelta[0], qDelta[1], qDelta[2], qDelta[3]);
}
