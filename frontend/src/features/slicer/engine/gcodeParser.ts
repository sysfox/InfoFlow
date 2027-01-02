import { strFromU8 } from "fflate";
import { safeUnzip3mf } from "./safeUnzip";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type FilamentUsageStat,
  type PlateSliceOutput,
  type ToolpathLineType,
} from "./types";

const RE_X = /(?:^|\s)X([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_Y = /(?:^|\s)Y([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_Z = /(?:^|\s)Z([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_E = /(?:^|\s)E([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_F = /(?:^|\s)F([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_I = /(?:^|\s)I([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_J = /(?:^|\s)J([+-]?(?:\d+\.?\d*|\.\d+))/i;
const RE_LAYER_MARKERS = /(?:^|\r?\n)\s*;\s*(?:LAYER_CHANGE|CHANGE_LAYER)(?:\s|$)/i;
const RE_TOOL = /^T(\d+)/;
const RE_MOTION = /^(G[0123])(?:\s|$)/;
const RE_DURATION_PART = /(\d+(?:\.\d+)?)\s*([dhms])/gi;

function mapTypeComment(raw: string): ToolpathLineType {
  const s = raw.trim().toLowerCase();
  if (
    s.includes("outer wall") ||
    s.includes("wall-outer") ||
    s.includes("external perimeter") ||
    s.includes("overhang wall") ||
    s.includes("overhang") ||
    s.includes("floating vertical shell")
  ) return "outer_wall";
  if (s.includes("inner wall") || s.includes("wall-inner") || s.includes("perimeter")) return "inner_wall";
  if (s.includes("top surface") || s.includes("top solid") || s.includes("ironing")) return "top_solid";
  if (s.includes("bottom surface") || s.includes("bottom solid")) return "bottom_solid";
  if (s.includes("support interface")) return "support_interface";
  if (s.includes("support transition") || s.includes("support")) return "support";
  if (s.includes("brim")) return "brim";
  if (s.includes("skirt")) return "skirt";
  if (s.includes("raft")) return "raft";
  if (s.includes("prime tower") || s.includes("wipe tower") || s.includes("flush")) return "wipe_tower";
  if (s.includes("internal bridge")) return "infill";
  if (s.includes("travel")) return "travel";
  return "infill";
}

function parseParam(line: string, re: RegExp): number | undefined {
  const m = re.exec(line);
  return m ? Number(m[1]) : undefined;
}

function parseDurationComment(comment: string): number | undefined {
  const sepIdx = Math.max(comment.indexOf("="), comment.indexOf(":"));
  const valuePart = sepIdx >= 0 ? comment.slice(sepIdx + 1) : comment;
  RE_DURATION_PART.lastIndex = 0;
  let total = 0;
  let matched = false;
  let m: RegExpExecArray | null;
  while ((m = RE_DURATION_PART.exec(valuePart)) !== null) {
    const n = Number(m[1]);
    if (!Number.isFinite(n)) continue;
    matched = true;
    const unit = m[2].toLowerCase();
    if (unit === "d") total += n * 86400;
    else if (unit === "h") total += n * 3600;
    else if (unit === "m") total += n * 60;
    else if (unit === "s") total += n;
  }
  return matched && total > 0 ? total : undefined;
}

/**
 * Parses Bambu Studio / OrcaSlicer / PrusaSlicer / FlashForge / InfoFlow G-code into compact preview buffers.
 */
export function parseGcodeToPreview(
  gcodeText: string,
  filaments: FilamentProfile[] = [],
  bedWidth = 256,
  bedDepth = 256,
  plateIndex = 0
): PlateSliceOutput {
  const hasLayerMarkers = RE_LAYER_MARKERS.test(gcodeText);

  let absXYZ = true;
  let absE = true;
  let x = 0;
  let y = 0;
  let z = 0;
  let e = 0;
  let feedMmS = 60;
  let slot = 0;
  let lineType: ToolpathLineType = "outer_wall";
  let currentLayer = -1;
  let commentEstimatedSec: number | undefined;

  let segCap = 4096;
  let segCount = 0;
  let segPos = new Float32Array(segCap * 6);
  let segType = new Uint8Array(segCap);
  let segSlot = new Uint8Array(segCap);
  let segSpeed = new Float32Array(segCap);
  const ensureSegCap = () => {
    if (segCount < segCap) return;
    segCap *= 2;
    const np = new Float32Array(segCap * 6);
    np.set(segPos);
    segPos = np;
    const nt = new Uint8Array(segCap);
    nt.set(segType);
    segType = nt;
    const ns = new Uint8Array(segCap);
    ns.set(segSlot);
    segSlot = ns;
    const nsp = new Float32Array(segCap);
    nsp.set(segSpeed);
    segSpeed = nsp;
  };
  const layerOffsets: number[] = [];
  const layerZ: number[] = [];
  const filLenBySlot = new Map<number, number>();
  let totalTimeSec = 0;

  const startNewLayer = (newZ: number) => {
    layerOffsets.push(segCount);
    layerZ.push(newZ);
    currentLayer++;
  };

  const emitSegment = (x0: number, y0: number, x1: number, y1: number, segZ: number, segDE: number): void => {
    const dist = Math.hypot(x1 - x0, y1 - y0);
    if (dist <= 0.005) return;
    if (currentLayer < 0) {
      if (hasLayerMarkers) {
        // Skip start-sequence priming/homing moves before the first layer change marker
        return;
      }
      startNewLayer(segZ);
    }
    const isExtruding = segDE > 1e-6;
    const effectiveType: ToolpathLineType = isExtruding ? (lineType === "travel" ? "outer_wall" : lineType) : "travel";
    ensureSegCap();
    const p6 = segCount * 6;
    segPos[p6] = x0;
    segPos[p6 + 1] = y0;
    segPos[p6 + 2] = segZ;
    segPos[p6 + 3] = x1;
    segPos[p6 + 4] = y1;
    segPos[p6 + 5] = segZ;
    segType[segCount] = LINE_TYPE_TO_ID[effectiveType];
    segSlot[segCount] = slot;
    segSpeed[segCount] = feedMmS;
    segCount++;
    totalTimeSec += (dist / Math.max(5, feedMmS)) * 1.2;

    if (isExtruding) {
      filLenBySlot.set(slot, (filLenBySlot.get(slot) ?? 0) + segDE);
    }
  };

  let cursor = 0;
  const textLen = gcodeText.length;
  while (cursor <= textLen) {
    const nl = gcodeText.indexOf("\n", cursor);
    const endIdx = nl === -1 ? textLen : nl;
    const rawLine = gcodeText.slice(cursor, endIdx);
    cursor = nl === -1 ? textLen + 1 : nl + 1;
    const trimmed = rawLine.trim();
    if (!trimmed) continue;

    if (trimmed.startsWith(";")) {
      const comment = trimmed.slice(1).trim();
      const upperComment = comment.toUpperCase();
      if (upperComment.startsWith("TYPE:")) {
        lineType = mapTypeComment(comment.slice(5));
      } else if (upperComment.startsWith("FEATURE:")) {
        lineType = mapTypeComment(comment.slice(8));
      } else if (
        upperComment === "LAYER_CHANGE" ||
        upperComment.startsWith("LAYER_CHANGE ") ||
        upperComment === "CHANGE_LAYER" ||
        upperComment.startsWith("CHANGE_LAYER ")
      ) {
        startNewLayer(z);
      } else if (upperComment.startsWith("Z:") || upperComment.startsWith("Z_HEIGHT:")) {
        const parsedZ = Number(comment.slice(comment.indexOf(":") + 1).trim());
        if (Number.isFinite(parsedZ)) {
          z = parsedZ;
          if (currentLayer >= 0) {
            layerZ[currentLayer] = parsedZ;
          }
        }
      } else if (
        upperComment.startsWith("ESTIMATED PRINTING TIME") ||
        upperComment.includes("TOTAL ESTIMATED TIME:")
      ) {
        const parsedSec = parseDurationComment(comment);
        if (parsedSec !== undefined) {
          commentEstimatedSec = parsedSec;
        }
      }
      continue;
    }

    const code = trimmed.split(";", 1)[0].trim();
    if (!code) continue;
    const codeUpper = code.toUpperCase();

    if (codeUpper === "G90") {
      absXYZ = true;
      continue;
    }
    if (codeUpper === "G91") {
      absXYZ = false;
      continue;
    }
    if (codeUpper === "M82") {
      absE = true;
      continue;
    }
    if (codeUpper === "M83") {
      absE = false;
      continue;
    }
    if (codeUpper.startsWith("G92")) {
      const ne = parseParam(code, RE_E);
      if (ne !== undefined) e = ne;
      continue;
    }
    const toolMatch = RE_TOOL.exec(codeUpper);
    if (toolMatch) {
      slot = Math.min(255, parseInt(toolMatch[1], 10));
      continue;
    }
    const motionMatch = RE_MOTION.exec(codeUpper);
    if (!motionMatch) continue;
    const motionCmd = motionMatch[1];

    const px = parseParam(code, RE_X);
    const py = parseParam(code, RE_Y);
    const pz = parseParam(code, RE_Z);
    const pe = parseParam(code, RE_E);
    const pf = parseParam(code, RE_F);

    if (pf !== undefined && pf > 0) {
      feedMmS = pf / 60;
    }

    const nx = px === undefined ? x : absXYZ ? px : x + px;
    const ny = py === undefined ? y : absXYZ ? py : y + py;
    const nz = pz === undefined ? z : absXYZ ? pz : z + pz;
    const dE = pe === undefined ? 0 : absE ? pe - e : pe;
    if (pe !== undefined) e = absE ? pe : e + pe;

    if (motionCmd === "G0" || motionCmd === "G1") {
      emitSegment(x, y, nx, ny, nz, dE);
    } else {
      const iVal = parseParam(code, RE_I) ?? 0;
      const jVal = parseParam(code, RE_J) ?? 0;
      const cx = x + iVal;
      const cy = y + jVal;
      const r = Math.hypot(x - cx, y - cy);
      if (r < 1e-5) {
        emitSegment(x, y, nx, ny, nz, dE);
      } else {
        const isCW = motionCmd === "G2";
        const a0 = Math.atan2(y - cy, x - cx);
        const a1 = Math.atan2(ny - cy, nx - cx);
        let sweep = a1 - a0;
        if (Math.hypot(nx - x, ny - y) < 1e-4) {
          sweep = isCW ? -2 * Math.PI : 2 * Math.PI;
        } else if (isCW) {
          while (sweep >= 0) sweep -= 2 * Math.PI;
        } else {
          while (sweep <= 0) sweep += 2 * Math.PI;
        }
        const steps = Math.max(2, Math.min(24, Math.ceil((Math.abs(sweep) * r) / 0.5)));
        const stepE = dE / steps;
        let prevX = x;
        let prevY = y;
        for (let s = 1; s <= steps; s++) {
          const t = s / steps;
          const angle = a0 + sweep * t;
          const curX = s === steps ? nx : cx + r * Math.cos(angle);
          const curY = s === steps ? ny : cy + r * Math.sin(angle);
          const curZ = z + (nz - z) * t;
          emitSegment(prevX, prevY, curX, curY, curZ, stepE);
          prevX = curX;
          prevY = curY;
        }
      }
    }

    x = nx;
    y = ny;
    z = nz;
  }

  if (layerOffsets.length === 0) {
    layerOffsets.push(0);
    layerZ.push(0.2);
  }
  layerOffsets.push(segCount);

  let totalLen = 0;
  let totalWeight = 0;
  let totalCost = 0;
  const perFilament: FilamentUsageStat[] = [];
  for (const [s, len] of filLenBySlot) {
    const fil = filaments[s] ?? filaments[0];
    const area = Math.PI * Math.pow((fil?.diameterMm ?? 1.75) * 0.5, 2);
    const weightG = ((len * area) / 1000) * (fil?.densityGcm3 ?? 1.24);
    totalLen += len;
    totalWeight += weightG;
    totalCost += (weightG / 1000) * (fil?.costPerKg ?? 20);
    perFilament.push({
      slot: s,
      name: fil?.name ?? `Slot ${s + 1}`,
      material: fil?.material ?? "PLA",
      color: fil?.color ?? "#3b82f6",
      lengthMm: Number(len.toFixed(1)),
      weightG: Number(weightG.toFixed(2)),
    });
  }

  return {
    plateIndex,
    gcode: gcodeText,
    stats: {
      layerCount: layerZ.length,
      estimatedSeconds: Math.round(commentEstimatedSec ?? totalTimeSec),
      filamentLengthMm: Number(totalLen.toFixed(1)),
      filamentWeightG: Number(totalWeight.toFixed(2)),
      filamentCost: Number(totalCost.toFixed(2)),
      perFilament,
      segmentCount: segCount,
      warnings: [],
    },
    preview: {
      positions: segPos.slice(0, segCount * 6),
      lineTypes: segType.slice(0, segCount),
      filamentSlots: segSlot.slice(0, segCount),
      speeds: segSpeed.slice(0, segCount),
      layerOffsets: new Uint32Array(layerOffsets),
      layerZ: new Float32Array(layerZ),
    },
    objectsMeta: [],
    bedWidth,
    bedDepth,
  };
}

export function parse3mfToPreview(
  bytes: Uint8Array,
  plateIndex = 0,
  filaments: FilamentProfile[] = [],
  bedWidth = 256,
  bedDepth = 256
): PlateSliceOutput {
  const archive = safeUnzip3mf(bytes);
  const targetName = `Metadata/plate_${plateIndex + 1}.gcode`;
  const key =
    Object.keys(archive).find((k) => k === targetName) ??
    Object.keys(archive)
      .filter((k) => k.startsWith("Metadata/plate_") && k.endsWith(".gcode"))
      .sort()[0];
  if (!key) {
    throw new Error("No sliced plate G-code found inside .3mf archive");
  }
  const parsed = parseGcodeToPreview(strFromU8(archive[key]), filaments, bedWidth, bedDepth, plateIndex);
  parsed.gcode = "";
  parsed.rawArchive = bytes;
  return parsed;
}
