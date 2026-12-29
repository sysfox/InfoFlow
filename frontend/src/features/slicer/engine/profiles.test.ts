import { describe, expect, it } from "vitest";
import { matchPrinterProfile } from "./profiles";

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
