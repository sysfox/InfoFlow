import { describe, expect, it } from "vitest";
import {
  appendSeriesPoint,
  LIVE_SERIES_MAX_POINTS,
  mergeHistoryWithLiveTail,
  snapshotToMetricPoint,
} from "./useTelemetryStream";
import type { NodeMetricPoint, TelemetrySnapshot } from "../types/api";

function makeSnapshot(ts: string, cpu: number, gpuUtil = 0): TelemetrySnapshot {
  return {
    ts,
    cpu_percent: cpu,
    mem_used_bytes: 1024,
    mem_total_bytes: 4096,
    mem_percent: 25,
    swap_used_bytes: 0,
    swap_total_bytes: 0,
    swap_percent: 0,
    disk_used_bytes: 100,
    disk_total_bytes: 1000,
    disk_percent: 10,
    load1: 0.5,
    load5: 0.4,
    load15: 0.3,
    net_in_speed: 1000,
    net_out_speed: 500,
    net_total_in: 10000,
    net_total_out: 5000,
    disk_read_speed: 0,
    disk_write_speed: 0,
    tcp_conns: 10,
    udp_conns: 2,
    process_count: 50,
    uptime_sec: 120,
    gpus: gpuUtil
      ? [
          {
            index: 0,
            name: "RTX 4090",
            util_percent: gpuUtil,
            mem_used_mb: 8192,
            mem_total_mb: 24576,
            mem_percent: 33.3,
            temp_c: 60,
            power_w: 250,
          },
        ]
      : [],
  };
}

describe("useTelemetryStream helpers", () => {
  it("maps telemetry snapshot including peak GPU metrics", () => {
    const pt = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:00.000Z", 42.5, 78));
    expect(pt.cpu_percent).toBe(42.5);
    expect(pt.gpu_percent).toBe(78);
    expect(pt.gpu_mem_percent).toBeCloseTo(33.3, 1);
  });

  it("caps sliding live series at maxPoints and replaces duplicate timestamps", () => {
    let series: NodeMetricPoint[] | undefined;
    for (let i = 0; i < LIVE_SERIES_MAX_POINTS + 15; i++) {
      const ts = new Date(Date.UTC(2026, 11, 30, 10, 0, 0, i * 200)).toISOString();
      series = appendSeriesPoint(series, snapshotToMetricPoint(makeSnapshot(ts, i)));
    }
    expect(series?.length).toBe(LIVE_SERIES_MAX_POINTS);
    expect(series?.[0].cpu_percent).toBe(15);
    expect(series?.[series.length - 1].cpu_percent).toBe(LIVE_SERIES_MAX_POINTS + 14);

    const lastTs = series![series!.length - 1].recorded_at;
    const replaced = appendSeriesPoint(series, snapshotToMetricPoint(makeSnapshot(lastTs, 99.9)));
    expect(replaced.length).toBe(LIVE_SERIES_MAX_POINTS);
    expect(replaced[replaced.length - 1].cpu_percent).toBe(99.9);
  });

  it("merges history with strictly newer live tail points", () => {
    const h1 = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:00.000Z", 10));
    const h2 = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:15.000Z", 20));
    const oldLive = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:10.000Z", 15));
    const newLive1 = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:15.200Z", 25));
    const newLive2 = snapshotToMetricPoint(makeSnapshot("2026-12-30T10:00:15.400Z", 30));

    const merged = mergeHistoryWithLiveTail([h1, h2], [oldLive, newLive1, newLive2]);
    expect(merged.map((p) => p.cpu_percent)).toEqual([10, 20, 25, 30]);
  });
});
