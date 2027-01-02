import { describe, expect, it } from "vitest";
import {
  BUILTIN_FILAMENT_PROFILES,
  BUILTIN_PRINTER_PROFILES,
  BUILTIN_PROCESS_PROFILES,
  getDefaultPressureAdvance,
  matchFilamentProfile,
  matchPrinterProfile,
  scaleLineWidthsForNozzle,
} from "./profiles";

describe("matchPrinterProfile", () => {
  it("matches every Bambu Lab model accurately without confusing A1 and A1 mini", () => {
    const cases: Array<[string, string, number, number]> = [
      ["A1", "A1", 256, 256],
      ["N2S", "A1", 256, 256],
      ["Bambu Lab A1", "A1", 256, 256],
      ["A1Mini", "A1Mini", 180, 180],
      ["A1 mini", "A1Mini", 180, 180],
      ["N1", "A1Mini", 180, 180],
      ["Bambu Lab A1 mini", "A1Mini", 180, 180],
      ["X1", "X1", 256, 256],
      ["BL-P002", "X1", 256, 256],
      ["X1C", "X1C", 256, 256],
      ["X1 Carbon", "X1C", 256, 256],
      ["BL-P001", "X1C", 256, 256],
      ["X1E", "X1E", 256, 256],
      ["C13", "X1E", 256, 256],
      ["P1P", "P1P", 256, 256],
      ["C11", "P1P", 256, 256],
      ["P1S", "P1S", 256, 256],
      ["C12", "P1S", 256, 256],
      ["H2D", "H2D", 350, 320],
      ["H2DPro", "H2DPro", 350, 320],
      ["H2D Pro", "H2DPro", 350, 320],
      ["H2S", "H2S", 340, 320],
      ["H2C", "H2C", 340, 320],
      ["P2S", "P2S", 256, 256],
      ["X2D", "X2D", 256, 256],
    ];
    for (const [model, expectedModelId, w, d] of cases) {
      const p = matchPrinterProfile("bambulab", model);
      expect(p.modelId, `bambulab/${model}`).toBe(expectedModelId);
      expect(p.bedWidth, `bambulab/${model} width`).toBe(w);
      expect(p.bedDepth, `bambulab/${model} depth`).toBe(d);
    }
  });

  it("matches every FlashForge model accurately without confusing base and Pro variants", () => {
    const cases: Array<[string, string]> = [
      ["Adventurer3", "Adventurer3"],
      ["Adventurer 4", "Adventurer4"],
      ["Guider2s", "Guider2s"],
      ["Guider 3 Ultra", "Guider3Ultra"],
      ["Adventurer5M", "Adventurer5M"],
      ["Adventurer 5M", "Adventurer5M"],
      ["Adventurer5MPro", "Adventurer5MPro"],
      ["Adventurer 5M Pro", "Adventurer5MPro"],
      ["AdventurerA5", "AdventurerA5"],
      ["Ad5x", "Ad5x"],
      ["Creator5", "Creator5"],
      ["Creator 5 Pro", "Creator5Pro"],
      ["Guider4", "Guider4"],
      ["Guider 4 Pro", "Guider4Pro"],
    ];
    for (const [model, expectedModelId] of cases) {
      const p = matchPrinterProfile("flashforge", model);
      expect(p.modelId, `flashforge/${model}`).toBe(expectedModelId);
    }
  });
});

describe("RE-verified printer profiles", () => {
  it("fixes FlashForge build volumes and extruder counts", () => {
    const g3u = matchPrinterProfile("flashforge", "Guider3Ultra");
    expect([g3u.bedWidth, g3u.bedDepth, g3u.bedHeight]).toEqual([300, 330, 600]);
    expect(g3u.gcodeFlavor).toBe("klipper");
    expect(g3u.origin).toBe("center");

    for (const id of ["Guider4", "Guider4Pro"]) {
      const p = matchPrinterProfile("flashforge", id);
      expect([p.bedWidth, p.bedDepth, p.bedHeight], id).toEqual([300, 300, 300]);
      expect(p.gcodeFlavor).toBe("klipper");
      expect(p.origin).toBe("bottom-left");
      expect(p.maxTravelAccelMmS2).toBe(30000);
      expect(p.supportsExcludeObject).toBe(true);
    }

    for (const id of ["Creator5", "Creator5Pro"]) {
      const p = matchPrinterProfile("flashforge", id);
      expect([p.bedWidth, p.bedDepth, p.bedHeight], id).toEqual([256, 256, 256]);
      expect(p.extruderCount).toBe(4);
      expect(p.gcodeFlavor).toBe("klipper");
      expect(p.origin).toBe("bottom-left");
      expect(p.maxTravelAccelMmS2).toBe(30000);
    }
  });

  it("sets accurate Bambu Lab hardware caps, exclude areas, PEI offsets, and G-code templates", () => {
    const p1s = matchPrinterProfile("bambulab", "P1S");
    expect(p1s.gcodeFlavor).toBe("marlin");
    expect(p1s.origin).toBe("bottom-left");
    expect(p1s.bedExcludeArea).toEqual({ x0: 0, y0: 0, x1: 18, y1: 28 });
    expect(p1s.texturedPeiZOffsetMm).toBe(-0.04);
    expect(p1s.nozzleVolumeMm3).toBe(107);
    expect(p1s.arcFittingDefault).toBe(true);
    expect(p1s.hasChamberHeater).toBe(false);
    expect(p1s.hasAuxFan).toBe(true);
    expect(p1s.startGcode).toContain("M412 S1");
    expect(p1s.startGcode).toContain("M975 S1");
    expect(p1s.startGcode).toContain("G29.1 Z-0.04");
    expect(p1s.endGcode).not.toContain("X256 Y256");
    expect(p1s.endGcode).toContain("M17 ");
    expect(p1s.layerChangeGcode).toContain("M73 L{layer}");
    expect(p1s.layerChangeGcode).toContain("M991 S0 P{layer_num}");
    expect(p1s.toolChangeGcode).toMatch(/^M620 S\{next_extruder\}A$/m);
    expect(p1s.toolChangeGcode).toMatch(/^M621 S\{next_extruder\}A$/m);

    const a1 = matchPrinterProfile("bambulab", "A1");
    expect(a1.defaultAccelLimitMmS2).toBe(6000);
    expect(a1.nozzleVolumeMm3).toBe(92);
    expect(a1.texturedPeiZOffsetMm).toBe(-0.02);
    expect(a1.hasAuxFan).toBe(false);

    const h2d = matchPrinterProfile("bambulab", "H2D");
    expect(h2d.hasChamberHeater).toBe(true);
    expect(h2d.nozzleVolumeMm3).toBe(130);
    expect(h2d.arcFittingDefault).toBe(false);

    const h2s = matchPrinterProfile("bambulab", "H2S");
    expect(h2s.nozzleVolumeMm3).toBe(145);
    expect(h2s.arcFittingDefault).toBe(false);

    const p2s = matchPrinterProfile("bambulab", "P2S");
    expect(p2s.nozzleVolumeMm3).toBe(110);
    expect(p2s.arcFittingDefault).toBe(false);

    const x1e = matchPrinterProfile("bambulab", "X1E");
    expect(x1e.hasChamberHeater).toBe(true);
  });

  it("assigns Klipper/Marlin flavors, thumbnails, and safe start G-code for FlashForge", () => {
    const ad5m = matchPrinterProfile("flashforge", "Adventurer5M");
    expect(ad5m.gcodeFlavor).toBe("klipper");
    expect(ad5m.origin).toBe("center");
    expect(ad5m.thumbnailSpec).toEqual([{ width: 140, height: 110, format: "PNG" }]);
    expect(ad5m.startGcode).not.toContain("M83");
    expect(ad5m.startGcode).toContain("SET_VELOCITY_LIMIT");
    expect(ad5m.startGcode).not.toContain("M141");
    expect(ad5m.layerChangeGcode).toContain(";BEFORE_LAYER_CHANGE");

    const ad5x = matchPrinterProfile("flashforge", "Ad5x");
    expect(ad5x.origin).toBe("bottom-left");
    expect(ad5x.supportsExcludeObject).toBe(true);

    const ad3 = matchPrinterProfile("flashforge", "Adventurer3");
    expect(ad3.gcodeFlavor).toBe("marlin");
    expect(ad3.origin).toBe("center");
    expect(ad3.thumbnailSpec).toEqual([{ width: 80, height: 60, format: "PNG" }]);

    for (const p of BUILTIN_PRINTER_PROFILES) {
      expect(p.gcodeFlavor).toBeDefined();
      expect(p.origin).toBeDefined();
      expect(p.startGcode.length).toBeGreaterThan(0);
      expect(p.endGcode.length).toBeGreaterThan(0);
      if (!p.hasChamberHeater) {
        expect(p.startGcode, `${p.id} should not emit M141`).not.toContain("M141");
      }
    }
  });
});

describe("filament and process defaults", () => {
  it("keeps Bambu PA undefined and provides Klipper PA helper defaults", () => {
    const bambu = matchPrinterProfile("bambulab", "X1C");
    const ffKlipper = matchPrinterProfile("flashforge", "Adventurer5M");

    for (const f of BUILTIN_FILAMENT_PROFILES) {
      expect(f.pressureAdvance, `${f.id} static PA should be undefined`).toBeUndefined();
      expect(f.maxVolumetricSpeedMm3S, `${f.id} MVS`).toBeGreaterThan(0);
      expect(f.closeFanFirstLayers, `${f.id} closeFanFirstLayers`).toBeGreaterThanOrEqual(1);
      expect(f.minLayerTimeS, `${f.id} minLayerTimeS`).toBeGreaterThan(0);
      expect(f.slowDownMinSpeedMmS, `${f.id} slowDownMinSpeedMmS`).toBeGreaterThan(0);
    }

    expect(getDefaultPressureAdvance(bambu, matchFilamentProfile("PLA"))).toBeUndefined();
    expect(getDefaultPressureAdvance(ffKlipper, matchFilamentProfile("PLA"))).toBe(0.03);
    expect(getDefaultPressureAdvance(ffKlipper, matchFilamentProfile("PLA-CF"))).toBe(0.025);
    expect(getDefaultPressureAdvance(ffKlipper, matchFilamentProfile("PETG"))).toBe(0.04);
    expect(getDefaultPressureAdvance(ffKlipper, matchFilamentProfile("ABS"))).toBe(0.035);
    expect(getDefaultPressureAdvance(ffKlipper, matchFilamentProfile("TPU"))).toBe(0.06);
  });

  it("uses gyroid default, role-based line widths, accel separation, and overhang curves", () => {
    const w04 = scaleLineWidthsForNozzle(0.4);
    expect(w04.initialLayerLineWidth).toBe(0.5);
    expect(w04.innerWallLineWidth).toBe(0.45);
    expect(w04.sparseInfillLineWidth).toBe(0.45);
    expect(w04.outerWallLineWidth).toBe(0.42);
    expect(w04.topSurfaceLineWidth).toBe(0.42);

    const w06 = scaleLineWidthsForNozzle(0.6);
    expect(w06.initialLayerLineWidth).toBeCloseTo(0.75, 2);

    const p020 = BUILTIN_PROCESS_PROFILES.find((p) => p.id === "020_standard")!;
    expect(p020.strength.infillPattern).toBe("gyroid");
    expect(p020.outerWallAccelMmS2).toBe(5000);
    expect(p020.topSurfaceAccelMmS2).toBe(2000);
    expect(p020.initialLayerAccelMmS2).toBe(500);
    expect(p020.travelAccelMmS2).toBe(10000);
    expect(p020.overhangSpeedsMmS).toEqual([0, 50, 30, 10]);
    expect(p020.bridgeSpeedMmS).toBe(50);
    expect(p020.elephantFootCompMm).toBe(0.15);
    expect(p020.wipeOnRetract).toBe(true);
    expect(p020.wipeDistanceMm).toBe(2);
    expect(p020.useRelativeE).toBeUndefined();
    expect(p020.others.adhesion).toBe("none");
    expect(p020.others.brimWidthMm).toBe(5);
    expect(p020.others.skirtLoops).toBe(0);
    expect(p020.others.skirtDistanceMm).toBe(2);
    expect(p020.others.raftLayers).toBe(0);

    for (const p of BUILTIN_PROCESS_PROFILES) {
      expect(p.others.adhesion, `${p.id} default adhesion`).toBe("none");
      expect(p.others.skirtLoops, `${p.id} default skirtLoops`).toBe(0);
      expect(p.others.raftLayers, `${p.id} default raftLayers`).toBe(0);
    }

    const p012 = BUILTIN_PROCESS_PROFILES.find((p) => p.id === "012_fine")!;
    expect(p012.overhangSpeedsMmS).toEqual([60, 30, 10, 10]);
    expect(p012.bridgeSpeedMmS).toBe(25);
  });
});
