import { describe, expect, it } from "vitest";
import {
  buildPartsFromOcctResult,
  parseStlBuffer,
  serializeSceneObjectsToBinaryStl,
} from "../../../src/features/slicer/engine/meshLoader";
import type { SceneObject } from "../../../src/features/slicer/engine/types";

describe("STEP mesh conversion and binary STL export", () => {
  it("converts indexed OCCT meshes to normalized ParsedMeshParts", () => {
    const parts = buildPartsFromOcctResult(
      {
        success: true,
        meshes: [
          {
            name: "LidBody",
            color: [0.2, 0.5, 1.0],
            attributes: {
              position: {
                array: new Float32Array([
                  10, 20, 5,
                  20, 20, 5,
                  10, 30, 5,
                  10, 20, 15,
                ]),
              },
            },
            index: {
              array: new Uint32Array([
                0, 2, 1,
                0, 1, 3,
              ]),
            },
          },
          {
            name: "EmptyMesh",
            attributes: { position: { array: new Float32Array([]) } },
          },
        ],
      },
      "pdb_enclosure_lid.step"
    );

    expect(parts).toHaveLength(1);
    expect(parts[0].name).toBe("LidBody");
    expect(parts[0].color).toBe("#3380ff");
    expect(parts[0].triangleCount).toBe(2);
    expect(parts[0].bbox.min[2]).toBeCloseTo(0, 5);
    expect(parts[0].bbox.size[0]).toBeCloseTo(10, 5);
    expect(parts[0].bbox.size[1]).toBeCloseTo(10, 5);
    expect(parts[0].bbox.size[2]).toBeCloseTo(10, 5);
  });

  it("throws when OCCT reports failure or empty geometry", () => {
    expect(() => buildPartsFromOcctResult({ success: false, meshes: [] }, "bad.step")).toThrow(/parse STEP/i);
    expect(() => buildPartsFromOcctResult({ success: true, meshes: [] }, "empty.step")).toThrow(/no solid mesh/i);
  });

  it("serializes transformed and mirrored SceneObjects into a valid binary STL file", async () => {
    const parts = buildPartsFromOcctResult(
      {
        success: true,
        meshes: [
          {
            attributes: {
              position: {
                array: new Float32Array([
                  0, 0, 0,
                  10, 0, 0,
                  0, 10, 0,
                ]),
              },
            },
          },
        ],
      },
      "bracket.step"
    );

    const obj: SceneObject = {
      ...parts[0],
      id: "obj_1",
      objectNumericId: 1,
      plateIndex: 0,
      filamentSlot: 0,
      visible: true,
      position: [10, -5, 0],
      rotation: [0, 0, 0],
      scale: [2, 2, 1],
      mirror: [true, false, false],
      sourceFilename: "bracket.step",
    };

    const stlFile = serializeSceneObjectsToBinaryStl([obj], "bracket.step", {
      width: 256,
      depth: 256,
    });
    expect(stlFile.name).toBe("bracket.stl");
    expect(stlFile.type).toBe("model/stl");

    const buf = await stlFile.arrayBuffer();
    expect(buf.byteLength).toBe(84 + 50);

    // Odd mirror flips vertex winding so the outward normal stays +Z rather than inverted -Z.
    const dv = new DataView(buf);
    const nz = dv.getFloat32(84 + 8, true);
    expect(nz).toBeCloseTo(1, 5);

    const reparsed = parseStlBuffer(buf, stlFile.name);
    expect(reparsed[0].triangleCount).toBe(1);
    expect(reparsed[0].bbox.size[0]).toBeCloseTo(20, 5);
    expect(reparsed[0].bbox.size[1]).toBeCloseTo(20, 5);
  });
});
