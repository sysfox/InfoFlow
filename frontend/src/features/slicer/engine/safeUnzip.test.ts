import { describe, expect, it } from "vitest";
import { strToU8, zipSync } from "fflate";
import { safeUnzip3mf } from "./safeUnzip";

describe("safeUnzip3mf", () => {
  it("extracts archives within size limits", () => {
    const zipped = zipSync({ "3D/3dmodel.model": strToU8("<model/>") });
    const out = safeUnzip3mf(zipped);
    expect(out["3D/3dmodel.model"]).toBeDefined();
  });

  it("rejects single entry exceeding maxEntryBytes", () => {
    const zipped = zipSync({ "big.txt": new Uint8Array(1024) });
    expect(() => safeUnzip3mf(zipped, { maxEntryBytes: 512, maxTotalBytes: 4096 })).toThrow(
      /entry.*exceeds/i
    );
  });

  it("rejects archive exceeding maxTotalBytes across entries", () => {
    const zipped = zipSync({
      "a.txt": new Uint8Array(600),
      "b.txt": new Uint8Array(600),
    });
    expect(() => safeUnzip3mf(zipped, { maxEntryBytes: 1000, maxTotalBytes: 1000 })).toThrow(
      /total uncompressed/i
    );
  });
});
