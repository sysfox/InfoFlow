import { describe, expect, it } from "vitest";
import { strFromU8, strToU8, unzipSync, zipSync } from "fflate";
import { autoArrangePlate, computeLayOnFaceRotation } from "../../../src/features/slicer/engine/arrange";
import {
  computeAutoOrientFlatRotation,
  computeWorldBounds,
  eulerXYZToMatrix3,
} from "../../../src/features/slicer/engine/transformMath";
import { parse3mfToPreview, parseGcodeToPreview } from "../../../src/features/slicer/engine/gcodeParser";
import { md5String } from "../../../src/features/slicer/engine/md5";
import { parseMeshFile } from "../../../src/features/slicer/engine/meshLoader";
import {
  BUILTIN_FILAMENT_PROFILES,
  BUILTIN_PRINTER_PROFILES,
  BUILTIN_PROCESS_PROFILES,
  FILAMENT_CATEGORY_ORDER,
  matchFilamentProfile,
  matchPrinterProfile,
} from "../../../src/features/slicer/engine/profiles";
import { slicePlate, preparePlateContext, sliceLayerRange, mergeLayerChunks } from "../../../src/features/slicer/engine/slicerCore";
import { writeGcodeFromBuffers } from "../../../src/features/slicer/engine/gcodeWriter";
import { packageBambu3mf, packageFlashForgeOutput } from "../../../src/features/slicer/engine/threemfPackager";
import { TOOLPATH_LINE_TYPES, type InfillPattern, type SerializedSceneObject } from "../../../src/features/slicer/engine/types";

function makeBoxTriangles(w: number, d: number, h: number, zBase = 0, xOff = 0, yOff = 0): Float32Array {
  const x0 = xOff - w / 2;
  const x1 = xOff + w / 2;
  const y0 = yOff - d / 2;
  const y1 = yOff + d / 2;
  const z0 = zBase;
  const z1 = zBase + h;
  // 12 triangles (outward CCW winding)
  return new Float32Array([
    // Bottom (-Z)
    x0, y0, z0, x0, y1, z0, x1, y1, z0,
    x0, y0, z0, x1, y1, z0, x1, y0, z0,
    // Top (+Z)
    x0, y0, z1, x1, y0, z1, x1, y1, z1,
    x0, y0, z1, x1, y1, z1, x0, y1, z1,
    // Front (-Y)
    x0, y0, z0, x1, y0, z0, x1, y0, z1,
    x0, y0, z0, x1, y0, z1, x0, y0, z1,
    // Back (+Y)
    x1, y1, z0, x0, y1, z0, x0, y1, z1,
    x1, y1, z0, x0, y1, z1, x1, y1, z1,
    // Left (-X)
    x0, y1, z0, x0, y0, z0, x0, y0, z1,
    x0, y1, z0, x0, y0, z1, x0, y1, z1,
    // Right (+X)
    x1, y0, z0, x1, y1, z0, x1, y1, z1,
    x1, y0, z0, x1, y1, z1, x1, y0, z1,
  ]);
}

function makeBinaryStl(tris: Float32Array, headerText = "solid fake_binary_header"): ArrayBuffer {
  const count = tris.length / 9;
  const buf = new ArrayBuffer(84 + count * 50);
  const bytes = new Uint8Array(buf);
  const hdr = new TextEncoder().encode(headerText);
  bytes.set(hdr.slice(0, 80), 0);
  const dv = new DataView(buf);
  dv.setUint32(80, count, true);
  let off = 84;
  for (let i = 0; i < count; i++) {
    off += 12; // zero normal
    for (let v = 0; v < 9; v++) {
      dv.setFloat32(off, tris[i * 9 + v], true);
      off += 4;
    }
    off += 2;
  }
  return buf;
}

function makeSceneObj(id: string, numId: number, tris: Float32Array, slot = 0, x = 0, y = 0): SerializedSceneObject {
  return {
    id,
    objectNumericId: numId,
    name: `Cube_${numId}`,
    plateIndex: 0,
    filamentSlot: slot,
    visible: true,
    position: [x, y, 0],
    rotation: [0, 0, 0],
    scale: [1, 1, 1],
    mirror: [false, false, false],
    triangles: tris,
    normals: new Float32Array(tris.length),
  };
}

describe("meshLoader", () => {
  it("parses binary STL even when header begins with 'solid'", () => {
    const tris = makeBoxTriangles(20, 20, 10, 5);
    const buf = makeBinaryStl(tris, "solid misleading header");
    const parts = parseMeshFile("cube.stl", buf);
    expect(parts).toHaveLength(1);
    expect(parts[0].triangleCount).toBe(12);
    expect(parts[0].bbox.size[0]).toBeCloseTo(20, 2);
    expect(parts[0].bbox.size[2]).toBeCloseTo(10, 2);
    expect(parts[0].bbox.min[2]).toBeCloseTo(0, 3);
  });

  it("parses ASCII STL", () => {
    const ascii = `solid tri
      facet normal 0 0 1
        outer loop
          vertex 0 0 0
          vertex 10 0 0
          vertex 0 10 0
        endloop
      endfacet
    endsolid tri`;
    const buf = strToU8(ascii).buffer;
    const parts = parseMeshFile("tri.stl", buf);
    expect(parts[0].triangleCount).toBe(1);
    expect(parts[0].bbox.size[0]).toBeCloseTo(10, 2);
  });

  it("parses OBJ with quad faces", () => {
    const obj = `
      o Plate
      v 0 0 0
      v 10 0 0
      v 10 10 0
      v 0 10 0
      f 1 2 3 4
    `;
    const buf = strToU8(obj).buffer;
    const parts = parseMeshFile("quad.obj", buf);
    expect(parts[0].name).toBe("Plate");
    expect(parts[0].triangleCount).toBe(2);
  });

  it("parses 3MF archive without DOMParser", () => {
    const modelXml = `<?xml version="1.0" encoding="UTF-8"?>
      <model unit="millimeter" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02">
        <resources>
          <object id="1" name="Bracket" type="model">
            <mesh>
              <vertices>
                <vertex x="0" y="0" z="0"/>
                <vertex x="20" y="0" z="0"/>
                <vertex x="0" y="20" z="0"/>
                <vertex x="0" y="0" z="10"/>
              </vertices>
              <triangles>
                <triangle v1="0" v2="2" v3="1"/>
                <triangle v1="0" v2="1" v3="3"/>
                <triangle v1="1" v2="2" v3="3"/>
                <triangle v1="2" v2="0" v3="3"/>
              </triangles>
            </mesh>
          </object>
        </resources>
        <build><item objectid="1"/></build>
      </model>`;
    const zipped = zipSync({ "3D/3dmodel.model": strToU8(modelXml) });
    const parts = parseMeshFile("bracket.3mf", zipped.buffer.slice(zipped.byteOffset, zipped.byteOffset + zipped.byteLength) as ArrayBuffer);
    expect(parts).toHaveLength(1);
    expect(parts[0].name).toBe("Bracket");
    expect(parts[0].triangleCount).toBe(4);
  });
});

describe("slicerCore & packager", () => {
  const printer = matchPrinterProfile("bambulab", "P1S");
  const processBase = JSON.parse(JSON.stringify(BUILTIN_PROCESS_PROFILES[3])); // 0.20mm Standard
  const fil0 = { ...BUILTIN_FILAMENT_PROFILES[0], id: "s0" };
  const fil1 = { ...BUILTIN_FILAMENT_PROFILES[1], id: "s1" };

  it("slices a 20x20x10 calibration cube across all 5 infill patterns", () => {
    const cube = makeSceneObj("c1", 1, makeBoxTriangles(20, 20, 10));
    const patterns: InfillPattern[] = ["grid", "rectilinear", "gyroid", "honeycomb", "lightning"];
    for (const pattern of patterns) {
      const proc = JSON.parse(JSON.stringify(processBase));
      proc.strength.infillPattern = pattern;
      proc.strength.topShellLayers = 2;
      proc.strength.bottomShellLayers = 2;
      const out = slicePlate({
        plateIndex: 0,
        objects: [cube],
        printer,
        filaments: [fil0],
        process: proc,
      });
      expect(out.stats.layerCount).toBeGreaterThanOrEqual(48);
      expect(out.stats.filamentWeightG).toBeGreaterThan(0);
      expect(out.stats.estimatedSeconds).toBeGreaterThan(45);

      const seenTypes = new Set(Array.from(out.preview.lineTypes).map((i) => TOOLPATH_LINE_TYPES[i]));
      expect(seenTypes.has("outer_wall")).toBe(true);
      expect(seenTypes.has("inner_wall")).toBe(true);
      expect(seenTypes.has("top_solid")).toBe(true);
      expect(seenTypes.has("bottom_solid")).toBe(true);
      expect(seenTypes.has("infill")).toBe(true);
    }
  });

  it("generates normal and tree supports on overhang geometry", () => {
    const pillar = makeBoxTriangles(8, 8, 12, 0, -10, 0);
    const arm = makeBoxTriangles(24, 8, 4, 8, 0, 0);
    const merged = new Float32Array(pillar.length + arm.length);
    merged.set(pillar, 0);
    merged.set(arm, pillar.length);
    const obj = makeSceneObj("t1", 1, merged);

    for (const sType of ["normal", "tree"] as const) {
      const proc = JSON.parse(JSON.stringify(processBase));
      proc.support.enabled = true;
      proc.support.type = sType;
      const out = slicePlate({
        plateIndex: 0,
        objects: [obj],
        printer,
        filaments: [fil0],
        process: proc,
      });
      const seenTypes = new Set(Array.from(out.preview.lineTypes).map((i) => TOOLPATH_LINE_TYPES[i]));
      expect(seenTypes.has("support")).toBe(true);
    }
  });

  it("handles multi-color toolchanges with wipe tower and packages valid Bambu .gcode.3mf", () => {
    const a = makeSceneObj("a", 7, makeBoxTriangles(12, 12, 4), 0, -15, 0);
    const b = makeSceneObj("b", 8, makeBoxTriangles(12, 12, 4), 1, 15, 0);
    const proc = JSON.parse(JSON.stringify(processBase));
    proc.others.wipeTowerEnabled = true;
    const out = slicePlate({
      plateIndex: 0,
      objects: [a, b],
      printer,
      filaments: [fil0, fil1],
      process: proc,
      thumbnailPng: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    });
    expect(out.gcode.startsWith("; HEADER_BLOCK_START")).toBe(true);
    expect(out.gcode).not.toContain("; thumbnail begin");
    expect(out.gcode).toContain("T1");
    expect(out.stats.perFilament.length).toBe(2);

    const archive = packageBambu3mf([out], printer, [fil0, fil1], proc);
    const files = unzipSync(archive);
    expect(files["Metadata/plate_1.gcode"]).toBeDefined();
    const gcodeText = strFromU8(files["Metadata/plate_1.gcode"]);
    expect(gcodeText.startsWith("; HEADER_BLOCK_START")).toBe(true);
    expect(gcodeText).not.toContain("; thumbnail begin");
    expect(files["Metadata/plate_1.gcode.md5"]).toBeDefined();
    expect(strFromU8(files["Metadata/plate_1.gcode.md5"])).toBe(md5String(out.gcode).toUpperCase());
    expect(files["Metadata/plate_1.png"][0]).toBe(0x89);
    expect(files["Metadata/plate_1.png"][1]).toBe(0x50); // PNG magic
    expect(files["Metadata/plate_1_small.png"]).toBeDefined();

    const rels = strFromU8(files["_rels/.rels"]);
    expect(rels).toContain("/Metadata/plate_1.png");

    const meta = JSON.parse(strFromU8(files["Metadata/plate_1.json"]));
    expect(meta.bbox_objects.map((o: { id: number }) => o.id)).toEqual([7, 8]);
    expect(meta.bbox_all).toHaveLength(4);
    expect(meta.bed_type).toBe("textured_plate");
    expect(meta.filament_colors).toEqual([fil0.color, fil1.color]);
    expect(meta.nozzle_diameter).toBe(printer.nozzleDiameter);

    expect(files["Metadata/slice_info.config"]).toBeDefined();
    const sliceInfo = strFromU8(files["Metadata/slice_info.config"]);
    expect(sliceInfo).toContain("<header>");
    expect(sliceInfo).toContain("<object identify_id=");
    expect(sliceInfo).toContain("<nozzle ");
    expect(sliceInfo).toContain("<layer_filament_lists>");

    const modelSettings = strFromU8(files["Metadata/model_settings.config"]);
    expect(modelSettings).toContain("<plate>");
    expect(modelSettings).toContain('key="gcode_file"');

    expect(files["Metadata/filament_sequence.json"]).toBeDefined();

    // Round-trip parse3mfToPreview
    const roundTrip = parse3mfToPreview(archive, 0, [fil0, fil1]);
    expect(roundTrip.stats.layerCount).toBe(out.stats.layerCount);
    expect(roundTrip.stats.segmentCount).toBeGreaterThan(0);
  });

  it("packages FlashForge legacy .gcode with embedded thumbnail header", () => {
    const ffPrinter = BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "Adventurer3")!;
    const out = slicePlate({
      plateIndex: 0,
      objects: [makeSceneObj("c", 1, makeBoxTriangles(12, 12, 2))],
      printer: ffPrinter,
      filaments: [fil0],
      process: processBase,
      thumbnailPng: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    });
    const packed = packageFlashForgeOutput(out, ffPrinter, [fil0], processBase);
    expect(packed.filenameExt).toBe(".gcode");
    const txt = strFromU8(packed.data);
    expect(txt).toContain("; thumbnail begin");
    expect(txt).toContain("; thumbnail end");
    const parsed = parseGcodeToPreview(txt, [fil0]);
    expect(parsed.stats.layerCount).toBeGreaterThan(0);
  });

  it("matches single-pass slicePlate when split into parallel layer chunks with deferred G-code", () => {
    const cube = makeSceneObj("c1", 1, makeBoxTriangles(20, 20, 10));
    const input = {
      plateIndex: 0,
      objects: [cube],
      printer,
      filaments: [fil0],
      process: processBase,
    };
    const single = slicePlate(input);

    const ctx = preparePlateContext(input);
    const mid = Math.floor(ctx.modelZ.length / 2);
    const c1 = sliceLayerRange(ctx, 0, mid);
    const c2 = sliceLayerRange(ctx, mid, ctx.modelZ.length);
    const merged = mergeLayerChunks(ctx, [c2, c1], true); // intentionally out of order

    expect(merged.gcode).toBe("");
    expect(merged.stats.layerCount).toBe(single.stats.layerCount);
    expect(merged.stats.segmentCount).toBe(single.stats.segmentCount);
    expect(merged.stats.filamentWeightG).toBeCloseTo(single.stats.filamentWeightG, 2);

    const deferredGcode = writeGcodeFromBuffers({
      preview: merged.preview,
      objectsMeta: merged.objectsMeta,
      printer,
      filaments: [fil0],
      process: processBase,
      estimatedSeconds: merged.stats.estimatedSeconds,
      totalFilamentLengthMm: merged.stats.filamentLengthMm,
      totalFilamentWeightG: merged.stats.filamentWeightG,
    });
    expect(deferredGcode).toContain("; HEADER_BLOCK_START");
    const archive = packageBambu3mf([{ ...merged, gcode: deferredGcode }], printer, [fil0], processBase);
    const files = unzipSync(archive);
    expect(strFromU8(files["Metadata/plate_1.gcode.md5"])).toBe(md5String(deferredGcode).toUpperCase());
  });
});

describe("arrange & lay-on-face", () => {
  it("packs multiple objects without overlap inside build plate", () => {
    const res = autoArrangePlate(
      [
        { id: "a", width: 40, depth: 30 },
        { id: "b", width: 40, depth: 30 },
        { id: "c", width: 40, depth: 30 },
      ],
      180,
      180,
      6
    );
    expect(res.overflowIds).toEqual([]);
    const dist = Math.hypot(res.positions.a[0] - res.positions.b[0], res.positions.a[1] - res.positions.b[1]);
    expect(dist).toBeGreaterThanOrEqual(35);
  });

  it("computes lay-on-face rotation aligning face normal to -Z", () => {
    expect(computeLayOnFaceRotation([0, 0, -1])).toEqual([0, 0, 0]);
    const rot = computeLayOnFaceRotation([0, 0, 1]);
    expect(Math.abs(rot[0])).toBeCloseTo(Math.PI, 4);
  });

  it("accumulates lay-on-face rotation onto an existing rotation", () => {
    // Start with a 90-degree rotation around X: local +Y becomes world +Z, local +Z becomes world -Y.
    const existing: [number, number, number] = [Math.PI / 2, 0, 0];
    const m0 = eulerXYZToMatrix3(...existing);
    // Pick local face normal (1, 0, 0) transformed into world space.
    const worldNormal: [number, number, number] = [m0[0], m0[3], m0[6]];
    const combined = computeLayOnFaceRotation(worldNormal, existing);
    const m1 = eulerXYZToMatrix3(...combined);
    // The same local face normal (1, 0, 0) must now point straight down (0, 0, -1).
    expect(m1[0]).toBeCloseTo(0, 4);
    expect(m1[3]).toBeCloseTo(0, 4);
    expect(m1[6]).toBeCloseTo(-1, 4);
  });

  it("computes exact world bounds after 90° X/Y rotations with minZ grounded to 0", () => {
    const tris = makeBoxTriangles(40, 20, 10, 0);
    const baseBbox = {
      min: [-20, -10, 0] as [number, number, number],
      max: [20, 10, 10] as [number, number, number],
      size: [40, 20, 10] as [number, number, number],
    };

    const rotX = computeWorldBounds({
      triangles: tris,
      bbox: baseBbox,
      position: [15, -5, 0],
      rotation: [Math.PI / 2, 0, 0],
      scale: [1, 1, 1],
      mirror: [false, false, false],
    });
    expect(rotX.size[0]).toBeCloseTo(40, 3);
    expect(rotX.size[1]).toBeCloseTo(10, 3);
    expect(rotX.size[2]).toBeCloseTo(20, 3);
    expect(rotX.min[2]).toBeCloseTo(0, 4);

    const rotY = computeWorldBounds({
      triangles: tris,
      bbox: baseBbox,
      position: [0, 0, 0],
      rotation: [0, Math.PI / 2, 0],
      scale: [1, 1, 1],
      mirror: [false, false, false],
    });
    expect(rotY.size[0]).toBeCloseTo(10, 3);
    expect(rotY.size[1]).toBeCloseTo(20, 3);
    expect(rotY.size[2]).toBeCloseTo(40, 3);
    expect(rotY.min[2]).toBeCloseTo(0, 4);
  });

  it("auto-orients a tall upright plate flat onto the build bed", () => {
    // Upright plate: 40 (X) × 4 (Y) × 60 (Z)
    const tris = makeBoxTriangles(40, 4, 60, 0);
    const norms = new Float32Array(tris.length);
    const rot = computeAutoOrientFlatRotation(tris, norms);
    const bounds = computeWorldBounds({
      triangles: tris,
      bbox: { min: [-20, -2, 0], max: [20, 2, 60], size: [40, 4, 60] },
      position: [0, 0, 0],
      rotation: rot,
      scale: [1, 1, 1],
      mirror: [false, false, false],
    });
    expect(bounds.size[2]).toBeCloseTo(4, 3);
    expect(bounds.min[2]).toBeCloseTo(0, 4);
  });

  it("slices a 90°-rotated box with swapped bounding box and layer count matching new height", () => {
    const printer = matchPrinterProfile("bambulab", "P1S");
    const proc = JSON.parse(JSON.stringify(BUILTIN_PROCESS_PROFILES[3])); // 0.20mm layer height
    const fil0 = { ...BUILTIN_FILAMENT_PROFILES[0], id: "s0" };
    const tris = makeBoxTriangles(30, 10, 6, 0);
    const rotatedObj: SerializedSceneObject = {
      ...makeSceneObj("rot1", 1, tris, 0, 0, 0),
      rotation: [Math.PI / 2, 0, 0], // height becomes 10mm (depth becomes 6mm)
    };
    const out = slicePlate({
      plateIndex: 0,
      objects: [rotatedObj],
      printer,
      filaments: [fil0],
      process: proc,
    });
    const bbox = out.objectsMeta[0].bbox;
    expect(bbox[2] - bbox[0]).toBeCloseTo(30, 1);
    expect(bbox[3] - bbox[1]).toBeCloseTo(6, 1);
    // 10mm height at 0.20mm layer height = ~50 layers (previously would have been ~30)
    expect(out.stats.layerCount).toBeGreaterThanOrEqual(48);
    expect(out.stats.layerCount).toBeLessThanOrEqual(52);
  });
});

describe("filament library, matching, warnings, and G-code", () => {
  it("contains unique IDs, all 6 categories, all 7 legacy IDs, and valid numeric bounds", () => {
    expect(BUILTIN_FILAMENT_PROFILES.length).toBeGreaterThanOrEqual(30);
    expect(BUILTIN_FILAMENT_PROFILES[0].id).toBe("pla_basic");
    expect(BUILTIN_FILAMENT_PROFILES[1].id).toBe("pla_matte");

    const ids = BUILTIN_FILAMENT_PROFILES.map((f) => f.id);
    expect(new Set(ids).size).toBe(ids.length);

    for (const legacyId of ["pla_basic", "pla_matte", "petg_basic", "abs_basic", "asa_basic", "tpu_95a", "pa_cf"]) {
      expect(ids).toContain(legacyId);
    }

    const categories = new Set(BUILTIN_FILAMENT_PROFILES.map((f) => f.category));
    for (const cat of FILAMENT_CATEGORY_ORDER) {
      expect(categories.has(cat)).toBe(true);
    }

    for (const f of BUILTIN_FILAMENT_PROFILES) {
      expect(f.nozzleTemp).toBeGreaterThanOrEqual(150);
      expect(f.nozzleTemp).toBeLessThanOrEqual(400);
      expect(f.bedTemp).toBeGreaterThanOrEqual(0);
      expect(f.bedTemp).toBeLessThanOrEqual(150);
      expect(f.densityGcm3).toBeGreaterThan(0.5);
      expect(f.flowRatio).toBeGreaterThan(0.5);
      expect(f.fanMinPct).toBeLessThanOrEqual(f.fanMaxPct);
      expect(f.retractionMm).toBeGreaterThanOrEqual(0);
    }
  });

  it("matches exact and fuzzy material names with specificity priority", () => {
    expect(matchFilamentProfile("PETG-CF").id).toBe("petg_cf");
    expect(matchFilamentProfile("PLA Silk").id).toBe("pla_silk");
    expect(matchFilamentProfile("PAHT-CF").id).toBe("paht_cf");
    expect(matchFilamentProfile("PA6-CF").id).toBe("pa_cf");
    expect(matchFilamentProfile("TPU 85A").id).toBe("tpu_85a");
    expect(matchFilamentProfile("PC").id).toBe("pc_basic");
    expect(matchFilamentProfile("PVA").id).toBe("pva");
    expect(matchFilamentProfile("Support for PLA").id).toBe("support_pla");
    expect(matchFilamentProfile("Nylon").id).toBe("pa_basic");
    expect(matchFilamentProfile("UNKNOWN_MAT").id).toBe("pla_basic");
  });

  it("warns when filament temperature exceeds printer limits", () => {
    const ppsCf = BUILTIN_FILAMENT_PROFILES.find((f) => f.id === "pps_cf")!;
    const a5m = matchPrinterProfile("flashforge", "Adventurer5M");
    const h2d = matchPrinterProfile("bambulab", "H2D");
    const proc = JSON.parse(JSON.stringify(BUILTIN_PROCESS_PROFILES[3]));
    const cube = makeSceneObj("c_temp", 1, makeBoxTriangles(12, 12, 4));

    const warnRes = slicePlate({ plateIndex: 0, objects: [cube], printer: a5m, filaments: [ppsCf], process: proc });
    expect(warnRes.stats.warnings.some((w) => w.includes("nozzle temp"))).toBe(true);

    const okRes = slicePlate({ plateIndex: 0, objects: [cube], printer: h2d, filaments: [ppsCf], process: proc });
    expect(okRes.stats.warnings.some((w) => w.includes("nozzle temp"))).toBe(false);
  });

  it("emits filament_type header, chamber M141, and nozzle temp M104 on toolchange", () => {
    const printer = matchPrinterProfile("bambulab", "H2D");
    const proc = JSON.parse(JSON.stringify(BUILTIN_PROCESS_PROFILES[3]));
    const abs = BUILTIN_FILAMENT_PROFILES.find((f) => f.id === "abs_basic")!;
    const pla = BUILTIN_FILAMENT_PROFILES.find((f) => f.id === "pla_basic")!;
    const petg = BUILTIN_FILAMENT_PROFILES.find((f) => f.id === "petg_basic")!;

    const absOut = slicePlate({
      plateIndex: 0,
      objects: [makeSceneObj("abs1", 1, makeBoxTriangles(12, 12, 4))],
      printer,
      filaments: [abs],
      process: proc,
    });
    expect(absOut.gcode).toContain("; filament_type = ABS");
    expect(absOut.gcode).toContain("M141 S45");
    expect(absOut.gcode).toContain("M141 S0");

    const multiOut = slicePlate({
      plateIndex: 0,
      objects: [
        makeSceneObj("m1", 1, makeBoxTriangles(12, 12, 4), 0, -15, 0),
        makeSceneObj("m2", 2, makeBoxTriangles(12, 12, 4), 1, 15, 0),
      ],
      printer,
      filaments: [pla, petg],
      process: proc,
    });
    expect(multiOut.gcode).toContain("; filament_type = PLA;PETG");
    expect(multiOut.gcode).toContain("M104 S245");
  });
});
