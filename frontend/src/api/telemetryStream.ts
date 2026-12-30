import { buildApiUrl, buildAuthHeaders } from "./client";
import type { TelemetrySnapshot } from "../types/api";
import type { HmsDecodedAlert, PrinterStatus } from "../features/printers/types";

export type TelemetryScope = "all" | "nodes" | "compute" | "printers" | string;

export interface TelemetryNodeFrame {
  id: string;
  kind: string;
  metrics: TelemetrySnapshot;
}

export interface TelemetryPrinterFrame {
  id: string;
  online: boolean;
  state: string;
  status?: PrinterStatus | null;
  hms_decoded?: HmsDecodedAlert[];
  ts: string;
}

export interface TelemetryStreamMessage {
  seq: number;
  ts: string;
  nodes?: TelemetryNodeFrame[];
  printers?: TelemetryPrinterFrame[];
}

export interface TelemetryStreamOptions {
  workspaceId: string;
  scope?: TelemetryScope;
  nodeId?: string;
  onMessage: (msg: TelemetryStreamMessage) => void;
  onStateChange?: (state: "connecting" | "connected" | "disconnected") => void;
  maxBackoffMs?: number;
}

export function subscribeTelemetryStream(options: TelemetryStreamOptions): () => void {
  const {
    workspaceId,
    scope = "all",
    nodeId,
    onMessage,
    onStateChange,
    maxBackoffMs = 15_000,
  } = options;

  let disposed = false;
  let controller: AbortController | null = null;
  let reconnectTimer: number | null = null;
  let attempt = 0;

  const clearTimer = () => {
    if (reconnectTimer !== null) {
      window.clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  };

  const scheduleReconnect = () => {
    if (disposed) return;
    onStateChange?.("disconnected");
    const base = Math.min(500 * 2 ** attempt, maxBackoffMs);
    const jitter = Math.floor(Math.random() * 250);
    attempt += 1;
    clearTimer();
    reconnectTimer = window.setTimeout(() => {
      void connect();
    }, base + jitter);
  };

  const params = new URLSearchParams();
  if (scope) params.set("scope", scope);
  if (nodeId) params.set("node_id", nodeId);
  const query = params.toString();
  const path = `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/telemetry/stream${query ? `?${query}` : ""}`;

  const connect = async () => {
    if (disposed) return;
    controller?.abort();
    controller = new AbortController();
    onStateChange?.("connecting");

    const headers = buildAuthHeaders({
      Accept: "text/event-stream",
      "Cache-Control": "no-cache",
    });

    try {
      const res = await fetch(buildApiUrl(path), {
        method: "GET",
        headers,
        credentials: "include",
        signal: controller.signal,
      });

      if (!res.ok || !res.body) {
        if (res.status === 401 || res.status === 403 || res.status === 404) {
          onStateChange?.("disconnected");
          return;
        }
        scheduleReconnect();
        return;
      }

      const contentType = (res.headers.get("content-type") || "").toLowerCase();
      if (!contentType.includes("text/event-stream")) {
        void res.body.cancel().catch(() => {});
        scheduleReconnect();
        return;
      }

      attempt = 0;
      onStateChange?.("connected");

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      let eventName = "";
      let dataLines: string[] = [];

      const flushEvent = () => {
        if (dataLines.length > 0 && (eventName === "telemetry" || !eventName)) {
          const raw = dataLines.join("\n");
          try {
            const parsed = JSON.parse(raw) as TelemetryStreamMessage;
            onMessage(parsed);
          } catch {
            // ignore malformed frames
          }
        }
        eventName = "";
        dataLines = [];
      };

      while (!disposed) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });

        let newlineIdx = buffer.indexOf("\n");
        while (newlineIdx !== -1) {
          const line = buffer.slice(0, newlineIdx).replace(/\r$/, "");
          buffer = buffer.slice(newlineIdx + 1);

          if (line === "") {
            flushEvent();
          } else if (line.startsWith(":")) {
            // keepalive or ready comment
          } else if (line.startsWith("event:")) {
            eventName = line.slice(6).trim();
          } else if (line.startsWith("data:")) {
            dataLines.push(line.slice(5).trimStart());
          }
          newlineIdx = buffer.indexOf("\n");
        }
      }

      if (!disposed) {
        scheduleReconnect();
      }
    } catch (err) {
      if (disposed) return;
      if (err instanceof DOMException && err.name === "AbortError") {
        return;
      }
      scheduleReconnect();
    }
  };

  void connect();

  return () => {
    disposed = true;
    clearTimer();
    controller?.abort();
  };
}
