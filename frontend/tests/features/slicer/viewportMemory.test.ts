import { describe, expect, it } from "vitest";
import { strToU8, zipSync } from "fflate";
import { createCoalescedRenderLoop } from "../../../src/features/slicer/SlicerViewport3D";
import { parseStlBuffer } from "../../../src/features/slicer/engine/meshLoader";
import { parse3mfToPreview, parseGcodeToPreview } from "../../../src/features/slicer/engine/gcodeParser";

function createFakeRafQueue() {
  let nextId = 1;
  let scheduledCount = 0;
  let canceledCount = 0;
  let maxActive = 0;
  const pending = new Map<number, () => void>();
  const canceledIds: number[] = [];

  const schedule = (cb: () => void): number => {
    const id = nextId++;
    scheduledCount++;
    pending.set(id, cb);
    if (pending.size > maxActive) maxActive = pending.size;
    return id;
  };

  const cancel = (id: number): void => {
    if (pending.delete(id)) {
      canceledCount++;
      canceledIds.push(id);
    }
  };

  const flushOne = (): boolean => {
    const entry = pending.entries().next();
    if (entry.done) return false;
    const [id, cb] = entry.value;
    pending.delete(id);
    cb();
    return true;
  };

  return {
    schedule,
    cancel,
    flushOne,
    get activeCount() {
      return pending.size;
    },
    get scheduledCount() {
      return scheduledCount;
    },
    get canceledCount() {
      return canceledCount;
    },
    get maxActive() {
      return maxActive;
    },
    get canceledIds() {
      return canceledIds;
    },
    get pendingIds() {
      return Array.from(pending.keys());
    },
  };
}

function makeBinaryStl(triangles: Float32Array, header = "binary test stl"): ArrayBuffer {
  const triCount = triangles.length / 9;
  const buffer = new ArrayBuffer(84 + triCount * 50);
  const bytes = new Uint8Array(buffer);
  bytes.set(new TextEncoder().encode(header).slice(0, 80), 0);
  const dv = new DataView(buffer);
  dv.setUint32(80, triCount, true);

  let offset = 84;
  for (let i = 0; i < triCount; i++) {
    // Intentionally write zero stored normal so parseStlBuffer must recompute it
    offset += 12;
    for (let j = 0; j < 9; j++) {
      dv.setFloat32(offset, triangles[i * 9 + j], true);
      offset += 4;
    }
    dv.setUint16(offset, 0, true);
    offset += 2;
  }
  return buffer;
}

describe("createCoalescedRenderLoop", () => {
  it("coalesces re-entrant requestRender calls across 30 damping frames without exploding", () => {
    const raf = createFakeRafQueue();
    let executedFrames = 0;
    const dampingFrames = 30;

    const loop = createCoalescedRenderLoop(
      () => {
        executedFrames++;
        // Simulate OrbitControls.update() synchronously firing "change" -> requestRender()
        loop.requestRender();
        return executedFrames < dampingFrames;
      },
      raf.schedule,
      raf.cancel
    );

    // Multiple burst requests before the first frame collapse into one pending rAF
    loop.requestRender();
    loop.requestRender();
    loop.requestRender();
    expect(raf.activeCount).toBe(1);
    expect(raf.scheduledCount).toBe(1);

    while (raf.flushOne()) {
      expect(raf.activeCount).toBeLessThanOrEqual(1);
    }

    expect(executedFrames).toBe(dampingFrames);
    expect(raf.scheduledCount).toBe(dampingFrames);
    expect(raf.maxActive).toBe(1);
    expect(raf.activeCount).toBe(0);
    expect(raf.canceledCount).toBe(0);
  });

  it("cancels any pending frame cleanly on dispose and ignores future requests", () => {
    const raf = createFakeRafQueue();
    let calls = 0;

    const loop = createCoalescedRenderLoop(
      () => {
        calls++;
        return true;
      },
      raf.schedule,
      raf.cancel
    );

    loop.requestRender();
    expect(raf.activeCount).toBe(1);
    const pendingId = raf.pendingIds[0];

    loop.dispose();
    expect(raf.activeCount).toBe(0);
    expect(raf.canceledCount).toBe(1);
    expect(raf.canceledIds).toEqual([pendingId]);

    // Subsequent calls after dispose must be no-ops
    loop.requestRender();
    loop.resume();
    expect(raf.activeCount).toBe(0);
    expect(raf.scheduledCount).toBe(1);
    expect(calls).toBe(0);
  });
});

describe("parseStlBuffer (binary STL)", () => {
  it("parses triangle count, recomputes unit normals, and normalizes bounding box", () => {
    // 2 triangles forming a 20x10 rectangle lying in Z=5 plus 1 vertical wall triangle
    const raw = new Float32Array([
      // Triangle 0: flat at z=5, CCW looking from +Z -> normal (0, 0, 1)
      10, 20, 5,
      30, 20, 5,
      30, 30, 5,
      // Triangle 1: flat at z=5, CCW looking from +Z -> normal (0, 0, 1)
      10, 20, 5,
      30, 30, 5,
      10, 30, 5,
      // Triangle 2: vertical face on y=20 rising to z=17 -> normal (0, -1, 0)
      10, 20, 5,
      30, 20, 5,
      10, 20, 17,
    ]);

    const parts = parseStlBuffer(makeBinaryStl(raw, "solid misleading-binary"), "widget.stl");
    expect(parts).toHaveLength(1);

    const part = parts[0];
    expect(part.name).toBe("widget");
    expect(part.triangleCount).toBe(3);
    expect(part.triangles).toHaveLength(27);
    expect(part.normals).toHaveLength(27);

    // Bounding box should be centered on X/Y and shifted to min Z = 0
    expect(part.bbox.size[0]).toBeCloseTo(20, 4);
    expect(part.bbox.size[1]).toBeCloseTo(10, 4);
    expect(part.bbox.size[2]).toBeCloseTo(12, 4);
    expect(part.bbox.min[0]).toBeCloseTo(-10, 4);
    expect(part.bbox.max[0]).toBeCloseTo(10, 4);
    expect(part.bbox.min[1]).toBeCloseTo(-5, 4);
    expect(part.bbox.max[1]).toBeCloseTo(5, 4);
    expect(part.bbox.min[2]).toBeCloseTo(0, 4);
    expect(part.bbox.max[2]).toBeCloseTo(12, 4);

    // Verify unit normals for all 3 vertices of each triangle
    for (let v = 0; v < 3; v++) {
      expect(part.normals[v * 3 + 0]).toBeCloseTo(0, 5);
      expect(part.normals[v * 3 + 1]).toBeCloseTo(0, 5);
      expect(part.normals[v * 3 + 2]).toBeCloseTo(1, 5);

      expect(part.normals[9 + v * 3 + 0]).toBeCloseTo(0, 5);
      expect(part.normals[9 + v * 3 + 1]).toBeCloseTo(0, 5);
      expect(part.normals[9 + v * 3 + 2]).toBeCloseTo(1, 5);

      expect(part.normals[18 + v * 3 + 0]).toBeCloseTo(0, 5);
      expect(part.normals[18 + v * 3 + 1]).toBeCloseTo(-1, 5);
      expect(part.normals[18 + v * 3 + 2]).toBeCloseTo(0, 5);
    }
  });
});

describe("parseGcodeToPreview & parse3mfToPreview", () => {
  const sampleGcode = [
    "; start sequence homing move (should be skipped before first LAYER_CHANGE)",
    "G90",
    "M83",
    "G1 X5 Y5 Z1 F3000",
    "; LAYER_CHANGE",
    "; Z:0.2",
    "; TYPE:Outer wall",
    "G0 X10 Y10 Z0.2 F9000",
    "G1 X30 Y10 E0.8 F1800",
    "G1 X30 Y30 E0.8 F1800",
    "; LAYER_CHANGE",
    "; Z:0.4",
    "; TYPE:Inner wall",
    "G1 X10 Y30 E0.8 F1800",
    "G1 X10 Y10 E0.8 F1800",
  ].join("\n");

  it("parses G-code layers and segments directly and preserves exact gcode text", () => {
    const parsed = parseGcodeToPreview(sampleGcode, [], 256, 256, 0);

    expect(parsed.gcode).toBe(sampleGcode);
    expect(parsed.rawArchive).toBeUndefined();
    expect(parsed.stats.layerCount).toBe(2);
    expect(parsed.stats.segmentCount).toBe(5); // 1 travel + 2 extrusions on layer 0, 2 extrusions on layer 1
    expect(parsed.preview.layerOffsets).toEqual(new Uint32Array([0, 3, 5]));
    expect(parsed.preview.layerZ[0]).toBeCloseTo(0.2, 5);
    expect(parsed.preview.layerZ[1]).toBeCloseTo(0.4, 5);
    expect(parsed.stats.filamentLengthMm).toBeCloseTo(3.2, 1);
  });

  it("preserves rawArchive, clears gcode, and matches layer/segment counts for .3mf input", () => {
    const fromGcode = parseGcodeToPreview(sampleGcode, [], 256, 256, 0);
    const archiveBytes = zipSync({
      "Metadata/plate_1.gcode": strToU8(sampleGcode),
    });

    const from3mf = parse3mfToPreview(archiveBytes, 0, [], 256, 256);

    expect(from3mf.rawArchive).toBe(archiveBytes);
    expect(from3mf.gcode).toBe("");
    expect(from3mf.stats.layerCount).toBe(fromGcode.stats.layerCount);
    expect(from3mf.stats.segmentCount).toBe(fromGcode.stats.segmentCount);
    expect(from3mf.preview.layerOffsets).toEqual(fromGcode.preview.layerOffsets);
    expect(from3mf.preview.layerZ).toEqual(fromGcode.preview.layerZ);
    expect(from3mf.preview.positions).toEqual(fromGcode.preview.positions);
    expect(from3mf.preview.lineTypes).toEqual(fromGcode.preview.lineTypes);
  });
});
