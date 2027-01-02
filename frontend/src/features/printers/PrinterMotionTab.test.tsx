import { describe, expect, it } from "vitest";
import { resolveJogFeedrate } from "./PrinterMotionTab";

describe("resolveJogFeedrate", () => {
  it("caps/replaces unsafe XYZ feedrates on E-axis jog", () => {
    expect(resolveJogFeedrate("E", "3000")).toBe(300);
    expect(resolveJogFeedrate("E", 1500)).toBe(300);
    expect(resolveJogFeedrate("E", 900)).toBe(900);
    expect(resolveJogFeedrate("E", 600)).toBe(600);
    expect(resolveJogFeedrate("E", 10)).toBe(60);
    expect(resolveJogFeedrate("E", "")).toBe(300);
    expect(resolveJogFeedrate("E", -5)).toBe(300);
  });

  it("preserves valid XYZ feedrates with 3000 fallback", () => {
    expect(resolveJogFeedrate("X", "3000")).toBe(3000);
    expect(resolveJogFeedrate("Y", 1200)).toBe(1200);
    expect(resolveJogFeedrate("Z", "")).toBe(3000);
  });
});
