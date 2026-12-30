import {
  LINE_TYPE_GCODE_LABELS,
  TOOLPATH_LINE_TYPES,
  type FilamentProfile,
  type PlateObjectMeta,
  type PlatePreviewBuffers,
  type PrinterProfile,
  type ProcessProfile,
} from "./types";

export const SEGMENT_FLAG_OVERHANG = 1;
export const SEGMENT_FLAG_BRIDGE = 2;

export interface ExtendedPreviewBuffers extends PlatePreviewBuffers {
  /** Optional bitmask per segment: 1 = overhang, 2 = bridge. */
  segmentFlags?: Uint8Array;
}

function uint8ToBase64(bytes: Uint8Array): string {
  const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  let out = "";
  for (let i = 0; i < bytes.length; i += 3) {
    const a = bytes[i];
    const b = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const c = i + 2 < bytes.length ? bytes[i + 2] : 0;
    const trip = (a << 16) | (b << 8) | c;
    out += chars[(trip >> 18) & 63];
    out += chars[(trip >> 12) & 63];
    out += i + 1 < bytes.length ? chars[(trip >> 6) & 63] : "=";
    out += i + 2 < bytes.length ? chars[trip & 63] : "=";
  }
  return out;
}

function formatDurationGcode(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) return `${h}h ${m}m ${rem}s`;
  if (m > 0) return `${m}m ${rem}s`;
  return `${rem}s`;
}

function substituteTemplate(template: string, vars: Record<string, string | number>): string {
  let out = template;
  for (const [key, val] of Object.entries(vars)) {
    out = out.replaceAll(`{${key}}`, String(val));
  }
  return out;
}

function sanitizeExcludeObjectName(name: string, id: number): string {
  const cleaned = name.replace(/[^a-zA-Z0-9_-]+/g, "_").replace(/^_+|_+$/g, "");
  return cleaned ? `${cleaned}_id_${id}` : `object_${id}`;
}

export interface ArcFitResult {
  cx: number;
  cy: number;
  radius: number;
  cw: boolean;
}

/**
 * Fits a circle through 3 points and checks whether all intermediate polyline points
 * (and segment midpoints) lie within `tol` mm of the circle with consistent winding.
 */
export function fitCircleArc(
  pts: Array<[number, number]>,
  tol: number
): ArcFitResult | null {
  const n = pts.length;
  if (n < 4) return null;
  const p0 = pts[0];
  const pm = pts[n >> 1];
  const p1 = pts[n - 1];

  const ax = p0[0];
  const ay = p0[1];
  const bx = pm[0];
  const by = pm[1];
  const cxPt = p1[0];
  const cyPt = p1[1];

  const d = 2 * (ax * (by - cyPt) + bx * (cyPt - ay) + cxPt * (ay - by));
  if (Math.abs(d) < 1e-6) return null;

  const a2 = ax * ax + ay * ay;
  const b2 = bx * bx + by * by;
  const c2 = cxPt * cxPt + cyPt * cyPt;
  const ux = (a2 * (by - cyPt) + b2 * (cyPt - ay) + c2 * (ay - by)) / d;
  const uy = (a2 * (cxPt - bx) + b2 * (ax - cxPt) + c2 * (bx - ax)) / d;
  const radius = Math.hypot(ax - ux, ay - uy);
  if (!Number.isFinite(radius) || radius < 0.5 || radius > 1000) return null;

  // Reject near-full circles where start ≈ end
  if (Math.hypot(cxPt - ax, cyPt - ay) < 0.05) return null;

  // Check consistent winding and radial error at every vertex & midpoint
  let crossSum = 0;
  for (let i = 0; i < n; i++) {
    const err = Math.abs(Math.hypot(pts[i][0] - ux, pts[i][1] - uy) - radius);
    if (err > tol) return null;
    if (i > 0) {
      const mx = (pts[i - 1][0] + pts[i][0]) * 0.5;
      const my = (pts[i - 1][1] + pts[i][1]) * 0.5;
      const merr = Math.abs(Math.hypot(mx - ux, my - uy) - radius);
      if (merr > tol) return null;

      const v1x = pts[i - 1][0] - ux;
      const v1y = pts[i - 1][1] - uy;
      const v2x = pts[i][0] - ux;
      const v2y = pts[i][1] - uy;
      const cr = v1x * v2y - v1y * v2x;
      if (i > 1 && cr * crossSum < -1e-6) return null;
      crossSum += cr;
    }
  }
  if (Math.abs(crossSum) < 1e-6) return null;
  // In standard XY plane: positive cross product = CCW (G3), negative = CW (G2).
  return { cx: ux, cy: uy, radius, cw: crossSum < 0 };
}

interface PendingExtrudeSeg {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  dE: number;
  feedF: number;
}

export interface WriteGcodeFromBuffersInput {
  preview: ExtendedPreviewBuffers;
  objectsMeta: PlateObjectMeta[];
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  estimatedSeconds: number;
  totalFilamentLengthMm: number;
  totalFilamentWeightG: number;
  thumbnailPng?: Uint8Array;
}

/**
 * Generates G-code directly from flat TypedArray preview buffers without intermediate JS move objects.
 */
export function writeGcodeFromBuffers(input: WriteGcodeFromBuffersInput): string {
  const {
    preview,
    objectsMeta,
    printer,
    filaments,
    process,
    estimatedSeconds,
    totalFilamentLengthMm,
    totalFilamentWeightG,
    thumbnailPng,
  } = input;

  const {
    positions,
    lineTypes,
    filamentSlots,
    speeds,
    layerOffsets,
    layerZ,
    layerHeights,
    objectIndices,
    segmentFlags,
  } = preview;

  const layerCount = layerZ.length;
  const travelTypeId = TOOLPATH_LINE_TYPES.indexOf("travel");
  const outerWallTypeId = TOOLPATH_LINE_TYPES.indexOf("outer_wall");
  const innerWallTypeId = TOOLPATH_LINE_TYPES.indexOf("inner_wall");
  const infillTypeId = TOOLPATH_LINE_TYPES.indexOf("infill");
  const topSolidTypeId = TOOLPATH_LINE_TYPES.indexOf("top_solid");
  const bottomSolidTypeId = TOOLPATH_LINE_TYPES.indexOf("bottom_solid");
  const supportTypeId = TOOLPATH_LINE_TYPES.indexOf("support");
  const supportInterfaceTypeId = TOOLPATH_LINE_TYPES.indexOf("support_interface");
  const raftTypeId = TOOLPATH_LINE_TYPES.indexOf("raft");
  const typeLabels = TOOLPATH_LINE_TYPES.map((lt) => `; TYPE:${LINE_TYPE_GCODE_LABELS[lt]}`);

  // Determine the actual first-used filament slot (not blindly filaments[0]).
  let firstUsedSlot = 0;
  for (let si = 0; si < lineTypes.length; si++) {
    if (lineTypes[si] !== travelTypeId) {
      firstUsedSlot = Math.min(Math.max(0, filamentSlots[si]), Math.max(0, filaments.length - 1));
      break;
    }
  }

  const primaryFil = filaments[firstUsedSlot] ?? filaments[0];
  const filAreas = filaments.map((f) => Math.PI * Math.pow((f.diameterMm ?? 1.75) * 0.5, 2));
  const defaultFilArea = Math.PI * Math.pow((primaryFil?.diameterMm ?? 1.75) * 0.5, 2);

  const lineWidth = process.quality.lineWidth;
  const outerLineWidth = process.quality.outerWallLineWidth;
  const initialLineWidth = process.initialLayerLineWidth ?? lineWidth;
  const innerLineWidth = process.innerWallLineWidth ?? lineWidth;
  const sparseInfillLineWidth = process.sparseInfillLineWidth ?? lineWidth;
  const topSurfaceLineWidth = process.topSurfaceLineWidth ?? lineWidth;
  const solidInfillLineWidth = process.internalSolidInfillLineWidth ?? lineWidth;
  const supportLineWidth = process.supportLineWidth ?? lineWidth;

  const isKlipper = printer.gcodeFlavor === "klipper";
  const isBambu = printer.brand === "bambulab";
  const useRelativeE = process.useRelativeE ?? isKlipper;
  const originShiftX = printer.origin === "center" ? -printer.bedWidth * 0.5 : 0;
  const originShiftY = printer.origin === "center" ? -printer.bedDepth * 0.5 : 0;
  const fmt3 = (v: number): string => (Math.abs(v) < 0.0005 ? "0.000" : v.toFixed(3));
  const tx = (x: number) => fmt3(x + originShiftX);
  const ty = (y: number) => fmt3(y + originShiftY);

  const travelF = Math.round(process.speed.travelMmS * 60);
  const zHopMm = Math.max(0, process.others.zHopMm);
  const defaultLayerH = process.quality.layerHeight;
  const raftLayers = process.others.adhesion === "raft" ? Math.max(1, process.others.raftLayers) : 0;
  const maxZ = layerCount > 0 ? layerZ[layerCount - 1] : 0;
  const arcFitting = process.enableArcFitting === true;
  const arcTol = process.arcResolutionMm ?? 0.012;
  const wipeEnabled = process.wipeOnRetract === true && (process.wipeDistanceMm ?? 0) > 0;
  const wipeDistance = Math.max(0, process.wipeDistanceMm ?? 0);
  const excludeObjActive =
    process.excludeObject === true && printer.supportsExcludeObject === true && objectsMeta.length > 0;

  const roleLineWidth = (typeId: number, isFirstLayer: boolean): number => {
    if (isFirstLayer) return initialLineWidth;
    if (typeId === outerWallTypeId) return outerLineWidth;
    if (typeId === innerWallTypeId) return innerLineWidth;
    if (typeId === infillTypeId) return sparseInfillLineWidth;
    if (typeId === topSolidTypeId) return topSurfaceLineWidth;
    if (typeId === bottomSolidTypeId) return solidInfillLineWidth;
    if (typeId === supportTypeId || typeId === supportInterfaceTypeId) return supportLineWidth;
    return lineWidth;
  };

  const roleAccel = (typeId: number, isFirstLayerOrRaft: boolean): number => {
    if (typeId === travelTypeId) {
      const a = process.travelAccelMmS2 ?? process.speed.defaultAccelMmS2;
      return printer.maxTravelAccelMmS2 ? Math.min(a, printer.maxTravelAccelMmS2) : a;
    }
    let a = process.speed.defaultAccelMmS2;
    if (isFirstLayerOrRaft) a = process.initialLayerAccelMmS2 ?? a;
    else if (typeId === outerWallTypeId) a = process.outerWallAccelMmS2 ?? a;
    else if (typeId === topSolidTypeId) a = process.topSurfaceAccelMmS2 ?? a;
    return printer.defaultAccelLimitMmS2 ? Math.min(a, printer.defaultAccelLimitMmS2) : a;
  };

  const vars: Record<string, string | number> = {
    nozzle_temp: primaryFil?.nozzleTemp ?? 220,
    first_layer_nozzle_temp: primaryFil?.nozzleTempFirstLayer ?? 220,
    bed_temp: primaryFil?.bedTemp ?? 55,
    first_layer_bed_temp: primaryFil?.bedTempFirstLayer ?? 60,
    chamber_temp: primaryFil?.chamberTemp ?? 0,
    bed_width: printer.bedWidth,
    bed_depth: printer.bedDepth,
    layer_count: layerCount,
    filament_type: primaryFil?.material ?? "PLA",
    pei_z: printer.texturedPeiZOffsetMm ?? 0,
  };

  const chunks: string[] = [];

  // Optional embedded PNG thumbnail block (FlashForge / Orca / Prusa convention).
  // Bambu Lab `.gcode.3mf` requires `Metadata/plate_1.gcode` to start directly at `; HEADER_BLOCK_START`.
  if (!isBambu && thumbnailPng && thumbnailPng.length > 0) {
    const spec = printer.thumbnailSpec?.[0] ?? { width: 140, height: 110, format: "PNG" as const };
    const b64 = uint8ToBase64(thumbnailPng);
    chunks.push(`; thumbnail begin ${spec.width}x${spec.height} ${b64.length}\n`);
    for (let i = 0; i < b64.length; i += 78) {
      chunks.push(`; ${b64.slice(i, i + 78)}\n`);
    }
    chunks.push("; thumbnail end\n\n");
  }

  const startRendered = substituteTemplate(printer.startGcode, vars);
  const emitChamberHeater =
    printer.hasChamberHeater === true && (primaryFil?.chamberTemp ?? 0) > 0;
  const startHasM141 = /\bM141\b/.test(startRendered);
  const layerTemplateHasBefore = (printer.layerChangeGcode || "").includes(";BEFORE_LAYER_CHANGE");
  const layerTemplateHasM73L = /\bM73\s+L/.test(printer.layerChangeGcode || "");
  const layerTemplateHasM991 = /\bM991\b/.test(printer.layerChangeGcode || "");
  const layerTemplateHasG92 = /\bG92\s+E0(?:\.0+)?\b/i.test(printer.layerChangeGcode || "");

  chunks.push(
    "; HEADER_BLOCK_START\n" +
      "; generated by InfoFlow Web Slicer\n" +
      `; printer_model = ${printer.modelCode}\n` +
      `; total layer number: ${layerCount}\n` +
      `; max_z_height: ${maxZ.toFixed(3)}\n` +
      `; filament_density: ${filaments.map((f) => f.densityGcm3).join(",")}\n` +
      `; filament_diameter: ${filaments.map((f) => f.diameterMm).join(",")}\n` +
      `; filament: ${filaments.map((f) => f.material).join(",")}\n` +
      `; filament_type = ${filaments.map((f) => f.material).join(";")}\n` +
      `; filament used [mm] = ${totalFilamentLengthMm.toFixed(2)}\n` +
      `; filament used [g] = ${totalFilamentWeightG.toFixed(2)}\n` +
      `; estimated printing time (normal mode) = ${formatDurationGcode(estimatedSeconds)}\n` +
      `; layer_height = ${process.quality.layerHeight}\n` +
      `; nozzle_diameter = ${printer.nozzleDiameter}\n` +
      `; infill = ${process.strength.infillDensityPct}%\n` +
      `; sparse_infill_density = ${process.strength.infillDensityPct}%\n` +
      `; sparse_infill_pattern = ${process.strength.infillPattern}\n` +
      "; HEADER_BLOCK_END\n\n" +
      "; CONFIG_BLOCK_START\n" +
      `; gcode_flavor = ${printer.gcodeFlavor ?? "marlin"}\n` +
      `; use_relative_e_distances = ${useRelativeE ? 1 : 0}\n` +
      `; nozzle_temperature = ${primaryFil?.nozzleTemp ?? 220}\n` +
      `; nozzle_temperature_initial_layer = ${primaryFil?.nozzleTempFirstLayer ?? 220}\n` +
      `; hot_plate_temp = ${primaryFil?.bedTemp ?? 55}\n` +
      `; hot_plate_temp_initial_layer = ${primaryFil?.bedTempFirstLayer ?? 60}\n` +
      `; outer_wall_speed = ${process.speed.outerWallMmS}\n` +
      `; inner_wall_speed = ${process.speed.innerWallMmS}\n` +
      `; sparse_infill_speed = ${process.speed.infillMmS}\n` +
      `; top_surface_speed = ${process.speed.topBottomMmS}\n` +
      `; travel_speed = ${process.speed.travelMmS}\n` +
      `; default_acceleration = ${process.speed.defaultAccelMmS2}\n` +
      `; outer_wall_acceleration = ${process.outerWallAccelMmS2 ?? process.speed.defaultAccelMmS2}\n` +
      `; top_surface_acceleration = ${process.topSurfaceAccelMmS2 ?? process.speed.defaultAccelMmS2}\n` +
      `; initial_layer_acceleration = ${process.initialLayerAccelMmS2 ?? process.speed.defaultAccelMmS2}\n` +
      `; travel_acceleration = ${process.travelAccelMmS2 ?? process.speed.defaultAccelMmS2}\n` +
      `; filament_max_volumetric_speed = ${primaryFil?.maxVolumetricSpeedMm3S ?? printer.maxVolumetricSpeedMm3S ?? 0}\n` +
      `; pressure_advance = ${primaryFil?.pressureAdvance ?? 0}\n` +
      `; enable_arc_fitting = ${arcFitting ? 1 : 0}\n` +
      "; CONFIG_BLOCK_END\n\n" +
      "; EXECUTABLE_BLOCK_START\n" +
      "M73 P0\nG90\n" +
      (useRelativeE ? "M83\n" : "M82\n") +
      startRendered +
      (emitChamberHeater && !startHasM141 ? `\nM141 S${primaryFil.chamberTemp}` : "") +
      "\n"
  );

  // Emit initial pressure advance if configured
  let lastPa = -1;
  const emitPaFor = (fil: FilamentProfile | undefined, target: string[]): void => {
    const pa = fil?.pressureAdvance;
    if (pa !== undefined && pa > 0 && Math.abs(pa - lastPa) > 1e-6) {
      lastPa = pa;
      target.push(
        isKlipper
          ? `SET_PRESSURE_ADVANCE ADVANCE=${pa.toFixed(4)}\n`
          : `M900 K${pa.toFixed(4)}\n`
      );
    }
  };
  const initPost: string[] = [];
  emitPaFor(primaryFil, initPost);

  if (excludeObjActive) {
    for (const meta of objectsMeta) {
      const [x0, y0, x1, y1] = meta.bbox;
      const cx = ((x0 + x1) * 0.5 + originShiftX).toFixed(2);
      const cy = ((y0 + y1) * 0.5 + originShiftY).toFixed(2);
      const ox0 = (x0 + originShiftX).toFixed(2);
      const oy0 = (y0 + originShiftY).toFixed(2);
      const ox1 = (x1 + originShiftX).toFixed(2);
      const oy1 = (y1 + originShiftY).toFixed(2);
      const name = sanitizeExcludeObjectName(meta.name, meta.id);
      initPost.push(
        `EXCLUDE_OBJECT_DEFINE NAME=${name} CENTER=${cx},${cy} POLYGON=[[${ox0},${oy0}],[${ox1},${oy0}],[${ox1},${oy1}],[${ox0},${oy1}]]\n`
      );
    }
  }
  initPost.push("\n");
  chunks.push(initPost.join(""));

  let currentSlot = firstUsedSlot;
  let currentX = -1000;
  let currentY = -1000;
  let currentZ = -1;
  let eTotal = 0;
  let currentTypeId = -1;
  let currentObjIdx = -1;
  let activeExcludeObjName = "";
  let retracted = false;
  let zHopped = false;
  let lastFanPct = -1;
  let lastAccel = -1;
  let tempsDropped = false;
  let hasLastExtrude = false;
  let lastExtX1 = 0;
  let lastExtY1 = 0;
  let lastExtX2 = 0;
  let lastExtY2 = 0;
  let pendingArc: PendingExtrudeSeg[] = [];

  const emitAccel = (accel: number, out: string[]): void => {
    const rounded = Math.round(accel);
    if (rounded > 0 && rounded !== lastAccel) {
      lastAccel = rounded;
      out.push(isKlipper ? `SET_VELOCITY_LIMIT ACCEL=${rounded}\n` : `M204 S${rounded}\n`);
    }
  };

  const emitE = (deltaE: number): string => {
    if (useRelativeE) {
      return deltaE.toFixed(5);
    }
    eTotal += deltaE;
    return eTotal.toFixed(5);
  };

  const flushPendingArc = (out: string[]): void => {
    if (pendingArc.length === 0) return;
    if (arcFitting && pendingArc.length >= 4) {
      // Check continuity of polyline
      let contiguous = true;
      for (let i = 1; i < pendingArc.length; i++) {
        const dx = pendingArc[i].x1 - pendingArc[i - 1].x2;
        const dy = pendingArc[i].y1 - pendingArc[i - 1].y2;
        if (dx * dx + dy * dy > 1e-4) {
          contiguous = false;
          break;
        }
      }
      if (contiguous) {
        const pts: Array<[number, number]> = [[pendingArc[0].x1, pendingArc[0].y1]];
        let sumE = 0;
        let lastF = pendingArc[0].feedF;
        let sameF = true;
        for (const s of pendingArc) {
          pts.push([s.x2, s.y2]);
          sumE += s.dE;
          if (s.feedF !== lastF) sameF = false;
        }
        const fit = sameF ? fitCircleArc(pts, arcTol) : null;
        if (fit) {
          const start = pts[0];
          const end = pts[pts.length - 1];
          const cmd = fit.cw ? "G2" : "G3";
          const iOff = fmt3(fit.cx - start[0]);
          const jOff = fmt3(fit.cy - start[1]);
          out.push(`${cmd} X${tx(end[0])} Y${ty(end[1])} I${iOff} J${jOff} E${emitE(sumE)} F${lastF}\n`);
          pendingArc = [];
          return;
        }
      }
    }
    for (const s of pendingArc) {
      out.push(`G1 X${tx(s.x2)} Y${ty(s.y2)} E${emitE(s.dE)} F${s.feedF}\n`);
    }
    pendingArc = [];
  };

  const doRetract = (activeFil: FilamentProfile | undefined, out: string[]): void => {
    const retractMm = activeFil?.retractionMm ?? 0.8;
    const retractF = Math.round((activeFil?.retractionSpeedMmS ?? 35) * 60);
    if (retracted || retractMm <= 0) return;

    if (wipeEnabled && hasLastExtrude) {
      const segDx = lastExtX1 - lastExtX2;
      const segDy = lastExtY1 - lastExtY2;
      const segLen = Math.hypot(segDx, segDy);
      if (segLen > 0.05) {
        const wDist = Math.min(segLen, wipeDistance);
        const ratio = wDist / segLen;
        const wx = lastExtX2 + segDx * ratio;
        const wy = lastExtY2 + segDy * ratio;
        const retractDuringWipe = retractMm * Math.min(1, wDist / Math.max(0.1, wipeDistance));
        const remaining = retractMm - retractDuringWipe;
        out.push(`G1 X${tx(wx)} Y${ty(wy)} E${emitE(-retractDuringWipe)} F${retractF}\n`);
        currentX = wx;
        currentY = wy;
        if (remaining > 1e-4) {
          out.push(`G1 E${emitE(-remaining)} F${retractF}\n`);
        }
        retracted = true;
        return;
      }
    }
    out.push(`G1 E${emitE(-retractMm)} F${retractF}\n`);
    retracted = true;
  };

  const doZHop = (targetZ: number, out: string[]): void => {
    if (zHopMm > 0 && !zHopped) {
      const hopZ = targetZ + zHopMm;
      out.push(`G1 Z${hopZ.toFixed(3)} F1800\n`);
      zHopped = true;
      currentZ = hopZ;
    }
  };

  const doUnretract = (activeFil: FilamentProfile | undefined, out: string[]): void => {
    const retractMm = activeFil?.retractionMm ?? 0.8;
    const retractF = Math.round((activeFil?.retractionSpeedMmS ?? 35) * 60);
    if (retracted && retractMm > 0) {
      out.push(`G1 E${emitE(retractMm)} F${retractF}\n`);
      retracted = false;
    }
  };

  const doSetFan = (targetPct: number, out: string[]): void => {
    const clamped = Math.max(0, Math.min(100, Math.round(targetPct)));
    if (clamped !== lastFanPct) {
      out.push(`M106 S${Math.round((clamped / 100) * 255)}\n`);
      lastFanPct = clamped;
    }
  };

  for (let li = 0; li < layerCount; li++) {
    const z = layerZ[li];
    const h = layerHeights ? layerHeights[li] : defaultLayerH;
    const isRaftLayer = li < raftLayers;
    const isFirstModelLayer = li === raftLayers;
    const isFirstLayerOrRaft = isRaftLayer || isFirstModelLayer;
    const modelLayerIdx = li - raftLayers;
    const progressPct = Math.round(((li + 1) / Math.max(1, layerCount)) * 100);
    const layerOut: string[] = [];

    if (!layerTemplateHasBefore) {
      layerOut.push(`;BEFORE_LAYER_CHANGE\n;${z.toFixed(3)}\n`);
    }
    layerOut.push(`; LAYER_CHANGE\n; Z:${z.toFixed(3)}\n; HEIGHT:${h.toFixed(3)}\nM73 P${progressPct}\n`);
    if (isBambu) {
      if (!layerTemplateHasM73L) layerOut.push(`M73 L${li + 1}\n`);
      if (!layerTemplateHasM991) layerOut.push(`M991 S0 P${li}\n`);
    }
    if (printer.layerChangeGcode) {
      layerOut.push(
        substituteTemplate(printer.layerChangeGcode, {
          ...vars,
          layer: li + 1,
          layer_num: li,
          layer_z: z.toFixed(3),
        }) + "\n"
      );
    }
    if (useRelativeE && !layerTemplateHasG92) {
      layerOut.push("G92 E0\n");
    }
    if (layerTemplateHasG92) {
      // Custom layerChangeGcode resets the extruder register, so keep our cumulative E tracker in sync.
      eTotal = 0;
    }
    if (!layerTemplateHasBefore) {
      layerOut.push(`;AFTER_LAYER_CHANGE\n;${z.toFixed(3)}\n`);
    }

    const fil = filaments[currentSlot] ?? primaryFil;
    if (fil) {
      // Drop first-layer temps only AFTER raft layers AND first model layer end.
      if (!tempsDropped && li > raftLayers) {
        layerOut.push(`M104 S${fil.nozzleTemp}\nM140 S${fil.bedTemp}\n`);
        tempsDropped = true;
      }
    }

    const closeFanLayers = fil?.closeFanFirstLayers ?? 1;
    let baseFanPct = 0;
    if (fil && !isRaftLayer && modelLayerIdx >= closeFanLayers) {
      baseFanPct =
        modelLayerIdx === closeFanLayers
          ? fil.fanMinPct
          : Math.min(fil.fanMaxPct, Math.max(fil.fanMinPct, fil.fanMaxPct));
    }

    // Precompute MVS-clamped speeds & minimum layer time cooling slowdown factor.
    const start = layerOffsets[li];
    const end = layerOffsets[li + 1];
    const segCount = end - start;
    const effectiveSpeeds = new Float32Array(segCount);
    let rawLayerTimeS = 0;

    for (let si = start; si < end; si++) {
      const idx = si - start;
      const typeId = lineTypes[si];
      let spd = Math.max(1, speeds[si]);
      if (typeId !== travelTypeId) {
        const slot = Math.min(Math.max(0, filamentSlots[si]), Math.max(0, filaments.length - 1));
        const segFil = filaments[slot] ?? primaryFil;
        const mvs = segFil?.maxVolumetricSpeedMm3S ?? printer.maxVolumetricSpeedMm3S;
        if (mvs && mvs > 0) {
          const w = roleLineWidth(typeId, isFirstModelLayer || typeId === raftTypeId);
          const maxSpeedForMvs = mvs / Math.max(0.01, w * h);
          if (spd > maxSpeedForMvs) spd = maxSpeedForMvs;
        }
        const p6 = si * 6;
        const len = Math.hypot(positions[p6 + 3] - positions[p6], positions[p6 + 4] - positions[p6 + 1]);
        rawLayerTimeS += len / Math.max(1, spd);
      }
      effectiveSpeeds[idx] = spd;
    }

    const minLayerTimeS = fil?.minLayerTimeS ?? 0;
    const slowDownFloor = Math.max(1, fil?.slowDownMinSpeedMmS ?? 10);
    const layerSlowScale =
      !isRaftLayer && !isFirstModelLayer && minLayerTimeS > 0 && rawLayerTimeS > 0 && rawLayerTimeS < minLayerTimeS
        ? rawLayerTimeS / minLayerTimeS
        : 1;

    for (let si = start; si < end; si++) {
      const p6 = si * 6;
      const x1 = positions[p6];
      const y1 = positions[p6 + 1];
      const mz = positions[p6 + 2];
      const x2 = positions[p6 + 3];
      const y2 = positions[p6 + 4];
      const typeId = lineTypes[si];
      const slot = Math.min(Math.max(0, filamentSlots[si]), Math.max(0, filaments.length - 1));
      const flag = segmentFlags ? segmentFlags[si] : 0;
      const isTravel = typeId === travelTypeId;

      if (!isTravel && slot !== currentSlot) {
        flushPendingArc(layerOut);
        const prevSlot = currentSlot;
        currentSlot = slot;
        const prevFil = filaments[prevSlot] ?? primaryFil;
        const nextFil = filaments[currentSlot] ?? primaryFil;
        layerOut.push(
          "; CP TOOLCHANGE START\n" +
            substituteTemplate(printer.toolChangeGcode || "T{next_extruder}", {
              ...vars,
              previous_extruder: prevSlot,
              next_extruder: currentSlot,
            }) +
            "\n; CP TOOLCHANGE END\nG92 E0\n" +
            (nextFil && prevFil && nextFil.nozzleTemp !== prevFil.nozzleTemp
              ? `M104 S${nextFil.nozzleTemp}\n`
              : "")
        );
        emitPaFor(nextFil, layerOut);
        eTotal = 0;
        retracted = false;
        hasLastExtrude = false;
      }

      if (objectIndices) {
        const objIdx = objectIndices[si];
        if (objIdx >= 0 && objIdx !== currentObjIdx) {
          const meta = objectsMeta[objIdx];
          if (meta) {
            flushPendingArc(layerOut);
            if (excludeObjActive) {
              if (activeExcludeObjName) {
                layerOut.push(`EXCLUDE_OBJECT_END NAME=${activeExcludeObjName}\n`);
              }
              activeExcludeObjName = sanitizeExcludeObjectName(meta.name, meta.id);
              layerOut.push(`EXCLUDE_OBJECT_START NAME=${activeExcludeObjName}\n`);
            }
            currentObjIdx = objIdx;
            layerOut.push(`; printing object ${meta.name} id:${meta.id}\n`);
          }
        }
      }

      if (typeId !== currentTypeId) {
        flushPendingArc(layerOut);
        currentTypeId = typeId;
        layerOut.push(`${typeLabels[typeId] ?? "; TYPE:Sparse infill"}\n`);
        emitAccel(roleAccel(typeId, isFirstLayerOrRaft), layerOut);
      }

      const activeFil = filaments[currentSlot] ?? primaryFil;

      if (isTravel) {
        flushPendingArc(layerOut);
        doRetract(activeFil, layerOut);
        doZHop(mz, layerOut);
        layerOut.push(`G0 X${tx(x2)} Y${ty(y2)} F${travelF}\n`);
        currentX = x2;
        currentY = y2;
        hasLastExtrude = false;
        continue;
      }

      // Overhang / bridge fan boost (only when layer cooling fan isn't forced off for first layers)
      const isOverhangOrBridge = (flag & (SEGMENT_FLAG_OVERHANG | SEGMENT_FLAG_BRIDGE)) !== 0;
      const targetFanPct =
        !isRaftLayer && modelLayerIdx >= closeFanLayers && isOverhangOrBridge
          ? Math.max(baseFanPct, activeFil?.overhangFanSpeedPct ?? 100)
          : baseFanPct;
      if (targetFanPct !== lastFanPct) {
        flushPendingArc(layerOut);
        doSetFan(targetFanPct, layerOut);
      }

      const moveDist = Math.hypot(x1 - currentX, y1 - currentY);
      if (moveDist > 0.05 || zHopped || Math.abs(mz - currentZ) > 0.001) {
        flushPendingArc(layerOut);
        if (moveDist > 1.2) {
          doRetract(activeFil, layerOut);
          doZHop(mz, layerOut);
        }
        if (moveDist > 0.05) {
          layerOut.push(`G0 X${tx(x1)} Y${ty(y1)} F${travelF}\n`);
          currentX = x1;
          currentY = y1;
          hasLastExtrude = false;
        }
        if (zHopped || Math.abs(mz - currentZ) > 0.001) {
          layerOut.push(`G0 Z${mz.toFixed(3)} F${travelF}\n`);
          zHopped = false;
          currentZ = mz;
        }
        doUnretract(activeFil, layerOut);
      } else if (retracted) {
        flushPendingArc(layerOut);
        doUnretract(activeFil, layerOut);
      }

      const len = Math.hypot(x2 - x1, y2 - y1);
      if (len > 0.005) {
        let segSpeed = effectiveSpeeds[si - start];
        if (layerSlowScale < 1 && segSpeed > slowDownFloor) {
          segSpeed = Math.max(slowDownFloor, segSpeed * layerSlowScale);
        }
        const feedF = Math.round(Math.max(1, segSpeed) * 60);
        const isBridge = (flag & SEGMENT_FLAG_BRIDGE) !== 0;
        const flow =
          (activeFil?.flowRatio ?? 0.98) *
          (isBridge ? (process.bridgeFlowRatio ?? 1.0) : 1.0);
        const extrusionWidth = roleLineWidth(typeId, isFirstModelLayer || typeId === raftTypeId);
        const filArea = filAreas[currentSlot] ?? defaultFilArea;
        const dE = ((len * h * extrusionWidth) / Math.max(0.1, filArea)) * flow;

        if (arcFitting) {
          pendingArc.push({ x1, y1, x2, y2, dE, feedF });
        } else {
          layerOut.push(`G1 X${tx(x2)} Y${ty(y2)} E${emitE(dE)} F${feedF}\n`);
        }
        currentX = x2;
        currentY = y2;
        lastExtX1 = x1;
        lastExtY1 = y1;
        lastExtX2 = x2;
        lastExtY2 = y2;
        hasLastExtrude = true;
      }
    }

    flushPendingArc(layerOut);
    chunks.push(layerOut.join(""));
  }

  let endBlock = "\n";
  if (excludeObjActive && activeExcludeObjName) {
    endBlock += `EXCLUDE_OBJECT_END NAME=${activeExcludeObjName}\n`;
  }
  if (emitChamberHeater) {
    endBlock += "M141 S0\n";
  }
  endBlock += `${substituteTemplate(printer.endGcode, vars)}\nM73 P100\n; EXECUTABLE_BLOCK_END\n`;
  chunks.push(endBlock);
  return chunks.join("");
}
