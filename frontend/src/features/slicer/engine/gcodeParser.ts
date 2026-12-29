import { unzipSync, strFromU8 } from "fflate";
import {
  LINE_TYPE_TO_ID,
  type FilamentProfile,
  type FilamentUsageStat,
  type PlateSliceOutput,
  type ToolpathLineType,
} from "./types";

function mapTypeComment(raw: string): ToolpathLineType {
  const s = raw.trim().toLowerCase();
  if (s.includes("outer wall") || s.includes("wall-outer") || s.includes("external perimeter")) return "outer_wall";
  if (s.includes("inner wall") || s.includes("wall-inner") || s.includes("perimeter")) return "inner_wall";
  if (s.includes("top surface") || s.includes("top solid")) return "top_solid";
  if (s.includes("bottom surface") || s.includes("bottom solid")) return "bottom_solid";
  if (s.includes("support interface")) return "support_interface";
  if (s.includes("support")) return "support";
  if (s.includes("brim")) return "brim";
  if (s.includes("skirt")) return "skirt";
  if (s.includes("raft")) return "raft";
  if (s.includes("prime tower") || s.includes("wipe tower")) return "wipe_tower";
  if (s.includes("travel")) return "travel";
  return "infill";
}

function parseParam(line: string, key: string): number | undefined {
  const re = new RegExp(`(?:^|\\s)${key}([+-]?(?:\\d+\\.?\\d*|\\.\\d+))`);
  const m = re.exec(line);
  return m ? Number(m[1]) : undefined;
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
  const hasLayerMarkers =
    gcodeText.includes("; LAYER_CHANGE") || gcodeText.includes(";LAYER_CHANGE");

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
      const upper = trimmed.toUpperCase();
      if (upper.startsWith("; TYPE:") || upper.startsWith(";TYPE:")) {
        const val = trimmed.slice(trimmed.indexOf(":") + 1);
        lineType = mapTypeComment(val);
      } else if (upper.startsWith("; LAYER_CHANGE")) {
        startNewLayer(z);
      } else if (upper.startsWith("; Z:") || upper.startsWith(";Z:")) {
        const parsedZ = Number(trimmed.slice(trimmed.indexOf(":") + 1).trim());
        if (Number.isFinite(parsedZ)) {
          z = parsedZ;
          if (currentLayer >= 0) {
            layerZ[currentLayer] = parsedZ;
          }
        }
      }
      continue;
    }

    const code = trimmed.split(";", 1)[0].trim();
    if (!code) continue;

    if (code === "G90") {
      absXYZ = true;
      continue;
    }
    if (code === "G91") {
      absXYZ = false;
      continue;
    }
    if (code === "M82") {
      absE = true;
      continue;
    }
    if (code === "M83") {
      absE = false;
      continue;
    }
    if (code.startsWith("G92")) {
      const ne = parseParam(code, "E");
      if (ne !== undefined) e = ne;
      continue;
    }
    const toolMatch = /^T(\d+)/.exec(code);
    if (toolMatch) {
      slot = Math.min(255, parseInt(toolMatch[1], 10));
      continue;
    }
    if (!code.startsWith("G0 ") && !code.startsWith("G1 ")) continue;

    const px = parseParam(code, "X");
    const py = parseParam(code, "Y");
    const pz = parseParam(code, "Z");
    const pe = parseParam(code, "E");
    const pf = parseParam(code, "F");

    if (pf !== undefined && pf > 0) {
      feedMmS = pf / 60;
    }

    const nx = px === undefined ? x : absXYZ ? px : x + px;
    const ny = py === undefined ? y : absXYZ ? py : y + py;
    const nz = pz === undefined ? z : absXYZ ? pz : z + pz;
    const dE = pe === undefined ? 0 : absE ? pe - e : pe;
    if (pe !== undefined) e = absE ? pe : e + pe;

    const dist = Math.hypot(nx - x, ny - y);
    if (dist > 0.005) {
      if (currentLayer < 0) {
        if (hasLayerMarkers) {
          // Skip start-sequence priming/homing moves before the first ; LAYER_CHANGE marker
          x = nx;
          y = ny;
          z = nz;
          continue;
        }
        startNewLayer(nz);
      }
      const isExtruding = dE > 1e-6;
      const effectiveType: ToolpathLineType = isExtruding ? (lineType === "travel" ? "outer_wall" : lineType) : "travel";
      ensureSegCap();
      const p6 = segCount * 6;
      segPos[p6] = x;
      segPos[p6 + 1] = y;
      segPos[p6 + 2] = nz;
      segPos[p6 + 3] = nx;
      segPos[p6 + 4] = ny;
      segPos[p6 + 5] = nz;
      segType[segCount] = LINE_TYPE_TO_ID[effectiveType];
      segSlot[segCount] = slot;
      segSpeed[segCount] = feedMmS;
      segCount++;
      totalTimeSec += (dist / Math.max(5, feedMmS)) * 1.2;

      if (isExtruding) {
        filLenBySlot.set(slot, (filLenBySlot.get(slot) ?? 0) + dE);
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
      estimatedSeconds: Math.round(totalTimeSec),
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
  const archive = unzipSync(bytes);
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
