import { describe, expect, it } from "vitest";
import {
  cleanupPolygon,
  emitInfillSegments,
  generateInfillSegments,
  isOuterPolygon,
  makeRectPolygon,
  offsetPolygon,
  pointInPolygons,
  polygonSelfIntersects,
  type Polygon2D,
} from "./geometry2d";

describe("geometry2d", () => {
  it("distinguishes outer CCW contours from CW holes", () => {
    const outer = makeRectPolygon(50, 50, 40, 40);
    const hole = [...makeRectPolygon(50, 50, 10, 10)].reverse();
    expect(isOuterPolygon(outer)).toBe(true);
    expect(isOuterPolygon(hole)).toBe(false);
  });

  it("matches requested grid infill density without 1.43x double-density inflation", () => {
    const rect = makeRectPolygon(50, 50, 40, 40); // area = 1600 mm²
    const lineWidth = 0.4;
    const densityPct = 20;

    const totalLen = (pattern: "rectilinear" | "grid") => {
      let sum = 0;
      emitInfillSegments([rect], pattern, densityPct, lineWidth, 0, 0.2, (x1, y1, x2, y2) => {
        sum += Math.hypot(x2 - x1, y2 - y1);
      });
      return sum;
    };

    const rectLen = totalLen("rectilinear");
    const gridLen = totalLen("grid");
    // Expected extrusion area ≈ 1600 * 0.20 = 320 mm² => length ≈ 800 mm
    expect(gridLen).toBeGreaterThan(rectLen * 0.85);
    expect(gridLen).toBeLessThan(rectLen * 1.15);
  });

  it("generates regular hexagonal honeycomb segments at 0°, +60°, and -60°", () => {
    const rect = makeRectPolygon(50, 50, 40, 40);
    const segs = generateInfillSegments([rect], "honeycomb", 20, 0.4, 0, 0.2);
    expect(segs.length).toBeGreaterThan(20);

    let horizontal = 0;
    let diagPos = 0;
    let diagNeg = 0;
    for (const [a, b] of segs) {
      const dx = b[0] - a[0];
      const dy = b[1] - a[1];
      const len = Math.hypot(dx, dy);
      if (len < 0.05) continue;
      const angle = ((Math.atan2(dy, dx) * 180) / Math.PI + 180) % 180;
      if (angle < 5 || angle > 175) horizontal++;
      else if (Math.abs(angle - 60) < 5) diagPos++;
      else if (Math.abs(angle - 120) < 5) diagNeg++;
    }
    expect(horizontal).toBeGreaterThan(0);
    expect(diagPos).toBeGreaterThan(0);
    expect(diagNeg).toBeGreaterThan(0);
  });

  it("anchors lightning infill ribs inside current layer regions", () => {
    const outer = makeRectPolygon(50, 50, 50, 50);
    const topIsland = makeRectPolygon(50, 50, 12, 12);
    const segs = generateInfillSegments([outer], "lightning", 15, 0.4, 0, 1.0, [topIsland]);
    expect(segs.length).toBeGreaterThan(0);
    for (const [a, b] of segs) {
      const mx = (a[0] + b[0]) * 0.5;
      const my = (a[1] + b[1]) * 0.5;
      expect(pointInPolygons([mx, my], [outer])).toBe(true);
    }
    // At least one rib should extend outside the small top island toward the shell wall
    const reachesShell = segs.some(
      ([a, b]) => !pointInPolygons(a, [topIsland]) || !pointInPolygons(b, [topIsland])
    );
    expect(reachesShell).toBe(true);
  });

  it("cleans duplicate vertices and backtracking spikes and resolves self-intersections on offset", () => {
    const messy: Polygon2D = [
      [0, 0],
      [0, 0],
      [20, 0],
      [20.005, 0],
      [20, 20],
      [15, 20],
      [20, 20], // spike backtrack
      [0, 20],
    ];
    const cleaned = cleanupPolygon(messy);
    expect(cleaned).not.toBeNull();
    expect(cleaned!.length).toBeGreaterThanOrEqual(4);
    expect(polygonSelfIntersects(cleaned!)).toBe(false);

    // Narrow U-shape pinched inward aggressively should not return a self-intersecting loop
    const uShape: Polygon2D = [
      [0, 0],
      [20, 0],
      [20, 20],
      [14, 20],
      [14, 6],
      [6, 6],
      [6, 20],
      [0, 20],
    ];
    const shrunk = offsetPolygon(uShape, -2.5);
    if (shrunk) {
      expect(polygonSelfIntersects(shrunk)).toBe(false);
    }
  });
});
