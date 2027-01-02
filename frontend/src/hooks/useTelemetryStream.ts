import { useEffect, useRef, useState } from "react";
import {
  subscribeTelemetryStream,
  type TelemetryPrinterFrame,
  type TelemetryScope,
  type TelemetryStreamMessage,
} from "../api/telemetryStream";
import type { NodeMetricPoint, TelemetrySnapshot } from "../types/api";

export const LIVE_SERIES_MAX_POINTS = 300; // 60s @ 5Hz

export interface UseTelemetryStreamOptions {
  wsId?: string | null;
  enabled?: boolean;
  scope?: TelemetryScope;
  nodeId?: string;
  trackSeries?: boolean;
  maxSeriesPoints?: number;
}

export interface TelemetryStreamState {
  connected: boolean;
  status: "idle" | "connecting" | "connected" | "disconnected";
  liveNodes: Record<string, TelemetrySnapshot>;
  livePrinters: Record<string, TelemetryPrinterFrame>;
  liveSeries: Record<string, NodeMetricPoint[]>;
}

export function snapshotToMetricPoint(snap: TelemetrySnapshot): NodeMetricPoint {
  let gpuPct = 0;
  let gpuMemPct = 0;
  if (snap.gpus && snap.gpus.length > 0) {
    for (const g of snap.gpus) {
      if (g.util_percent > gpuPct) gpuPct = g.util_percent;
      const mp = g.mem_percent || (g.mem_total_mb > 0 ? (g.mem_used_mb * 100) / g.mem_total_mb : 0);
      if (mp > gpuMemPct) gpuMemPct = mp;
    }
  }
  return {
    recorded_at: snap.ts,
    cpu_percent: snap.cpu_percent,
    mem_percent: snap.mem_percent,
    swap_percent: snap.swap_percent,
    disk_percent: snap.disk_percent,
    load1: snap.load1,
    load5: snap.load5,
    load15: snap.load15,
    net_in_speed: snap.net_in_speed,
    net_out_speed: snap.net_out_speed,
    net_total_in: snap.net_total_in,
    net_total_out: snap.net_total_out,
    disk_read_speed: snap.disk_read_speed,
    disk_write_speed: snap.disk_write_speed,
    tcp_conns: snap.tcp_conns,
    udp_conns: snap.udp_conns,
    process_count: snap.process_count,
    uptime_sec: snap.uptime_sec,
    gpu_percent: gpuPct,
    gpu_mem_percent: gpuMemPct,
  };
}

export function appendSeriesPoint(
  prev: NodeMetricPoint[] | undefined,
  point: NodeMetricPoint,
  maxPoints: number = LIVE_SERIES_MAX_POINTS
): NodeMetricPoint[] {
  const base = prev ?? [];
  if (base.length > 0 && base[base.length - 1].recorded_at === point.recorded_at) {
    const copy = base.slice();
    copy[copy.length - 1] = point;
    return copy;
  }
  const next = base.length >= maxPoints ? base.slice(base.length - maxPoints + 1) : base.slice();
  next.push(point);
  return next;
}

export function mergeHistoryWithLiveTail(
  history: NodeMetricPoint[],
  live: NodeMetricPoint[] | undefined
): NodeMetricPoint[] {
  if (!live || live.length === 0) return history;
  if (history.length === 0) return live;
  const lastHistMs = Date.parse(history[history.length - 1].recorded_at);
  if (!Number.isFinite(lastHistMs)) return history;
  const newer = live.filter((pt) => {
    const ms = Date.parse(pt.recorded_at);
    return Number.isFinite(ms) && ms > lastHistMs;
  });
  if (newer.length === 0) return history;
  return [...history, ...newer];
}

export function useTelemetryStream(options: UseTelemetryStreamOptions): TelemetryStreamState {
  const {
    wsId,
    enabled = true,
    scope = "all",
    nodeId,
    trackSeries = false,
    maxSeriesPoints = LIVE_SERIES_MAX_POINTS,
  } = options;

  const [status, setStatus] = useState<TelemetryStreamState["status"]>(
    wsId && enabled ? "connecting" : "idle"
  );
  const [liveNodes, setLiveNodes] = useState<Record<string, TelemetrySnapshot>>({});
  const [livePrinters, setLivePrinters] = useState<Record<string, TelemetryPrinterFrame>>({});
  const [liveSeries, setLiveSeries] = useState<Record<string, NodeMetricPoint[]>>({});

  const pendingNodesRef = useRef<Record<string, TelemetrySnapshot>>({});
  const pendingPrintersRef = useRef<Record<string, TelemetryPrinterFrame>>({});
  const pendingSeriesRef = useRef<Record<string, NodeMetricPoint[]>>({});
  const rafRef = useRef<number | null>(null);

  useEffect(() => {
    pendingNodesRef.current = {};
    pendingPrintersRef.current = {};
    pendingSeriesRef.current = {};
    setLiveNodes({});
    setLivePrinters({});
    setLiveSeries({});
    if (!wsId || !enabled) {
      setStatus("idle");
      return;
    }

    const flush = () => {
      rafRef.current = null;
      const pNodes = pendingNodesRef.current;
      const pPrinters = pendingPrintersRef.current;
      const pSeries = pendingSeriesRef.current;

      if (Object.keys(pNodes).length > 0) {
        pendingNodesRef.current = {};
        setLiveNodes((prev) => ({ ...prev, ...pNodes }));
      }
      if (Object.keys(pPrinters).length > 0) {
        pendingPrintersRef.current = {};
        setLivePrinters((prev) => ({ ...prev, ...pPrinters }));
      }
      if (trackSeries && Object.keys(pSeries).length > 0) {
        pendingSeriesRef.current = {};
        setLiveSeries((prev) => {
          const next = { ...prev };
          for (const [nid, pts] of Object.entries(pSeries)) {
            let cur = next[nid];
            for (const pt of pts) {
              cur = appendSeriesPoint(cur, pt, maxSeriesPoints);
            }
            next[nid] = cur ?? [];
          }
          return next;
        });
      }
    };

    const scheduleFlush = () => {
      if (rafRef.current !== null) return;
      if (typeof window.requestAnimationFrame === "function") {
        rafRef.current = window.requestAnimationFrame(flush);
      } else {
        rafRef.current = window.setTimeout(flush, 16) as unknown as number;
      }
    };

    const handleMessage = (msg: TelemetryStreamMessage) => {
      let dirty = false;
      if (msg.nodes && msg.nodes.length > 0) {
        for (const frame of msg.nodes) {
          pendingNodesRef.current[frame.id] = frame.metrics;
          if (trackSeries) {
            const pt = snapshotToMetricPoint(frame.metrics);
            const list = pendingSeriesRef.current[frame.id] ?? [];
            list.push(pt);
            pendingSeriesRef.current[frame.id] = list;
          }
        }
        dirty = true;
      }
      if (msg.printers && msg.printers.length > 0) {
        for (const frame of msg.printers) {
          pendingPrintersRef.current[frame.id] = frame;
        }
        dirty = true;
      }
      if (dirty) scheduleFlush();
    };

    const unsubscribe = subscribeTelemetryStream({
      workspaceId: wsId,
      scope,
      nodeId,
      onStateChange: setStatus,
      onMessage: handleMessage,
    });

    return () => {
      unsubscribe();
      if (rafRef.current !== null) {
        if (typeof window.cancelAnimationFrame === "function") {
          window.cancelAnimationFrame(rafRef.current);
        } else {
          window.clearTimeout(rafRef.current);
        }
        rafRef.current = null;
      }
      pendingNodesRef.current = {};
      pendingPrintersRef.current = {};
      pendingSeriesRef.current = {};
    };
  }, [wsId, enabled, scope, nodeId, trackSeries, maxSeriesPoints]);

  return {
    connected: status === "connected",
    status,
    liveNodes,
    livePrinters,
    liveSeries,
  };
}
