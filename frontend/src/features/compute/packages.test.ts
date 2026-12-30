import { describe, expect, it } from "vitest";
import { compareVersions, diffPackages, normalizePkgName, parseRequirementsText } from "./packages";

describe("compute package diff helpers", () => {
  it("normalizes PEP 503 names and compares versions", () => {
    expect(normalizePkgName("RSL_RL.lib")).toBe("rsl-rl-lib");
    expect(compareVersions("2.11.0+cu128", "2.11.0")).toBe(0);
    expect(compareVersions("6.1.0", "2.2.4")).toBe(1);
    expect(compareVersions("2.2.3", "2.2.4")).toBe(-1);
  });

  it("parses requirements.txt and skips comments/options", () => {
    const reqs = parseRequirementsText(`
      # comment line
      -r base.txt
      --extra-index-url https://example.com/simple
      genesis-world
      rsl_rl_lib>=2.2.4
      opencv-python[headless]==5.1.0.95; python_version >= "3.10"
      torch
    `);
    expect(reqs.map((r) => r.normalized)).toEqual([
      "genesis-world",
      "rsl-rl-lib",
      "opencv-python",
      "torch",
    ]);
    expect(reqs[1].constraints).toEqual([{ op: ">=", version: "2.2.4" }]);
    expect(reqs[2].constraints).toEqual([{ op: "==", version: "5.1.0.95" }]);
  });

  it("classifies installed, missing, version mismatch, and CPU torch on CUDA host", () => {
    const reqs = parseRequirementsText("genesis-world\nrsl-rl-lib>=2.2.4\nmujoco\ntorch\n");
    const installed = [
      { name: "genesis-world", version: "1.4.5" },
      { name: "rsl-rl-lib", version: "2.1.0" },
      { name: "torch", version: "2.11.0+cpu" },
    ];
    const diff = diffPackages(reqs, installed, {
      torchCuda: null,
      hostCudaVersion: "13.4",
    });
    expect(diff.installed.map((i) => i.name)).toEqual(["genesis-world"]);
    expect(diff.pending.map((i) => [i.name, i.status, i.note])).toEqual([
      ["rsl-rl-lib", "upgrade", "version_mismatch"],
      ["mujoco", "missing", undefined],
      ["torch", "upgrade", "cpu_torch"],
    ]);

    const cudaDiff = diffPackages(reqs, [
      { name: "genesis-world", version: "1.4.5" },
      { name: "rsl-rl-lib", version: "6.1.0" },
      { name: "mujoco", version: "4.2.0" },
      { name: "torch", version: "2.11.0+cu128" },
    ], {
      torchCuda: "12.8",
      hostCudaVersion: "13.4",
    });
    expect(cudaDiff.pending).toHaveLength(0);
    expect(cudaDiff.installed).toHaveLength(4);
  });
});
