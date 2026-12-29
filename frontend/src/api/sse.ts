import { buildApiUrl, buildAuthHeaders } from "./client";
import type { RealtimeEvent } from "../types/api";

export interface SSEClientOptions {
  workspaceId: string;
  onResync?: (payload: { workspace_id?: string }) => void;
  onUpdate?: (event: RealtimeEvent) => void;
  onStateChange?: (state: "connecting" | "connected" | "disconnected") => void;
  maxBackoffMs?: number;
}

interface ParsedSSEMessage {
  event: string;
  data: string;
  id?: string;
}

export function subscribeWorkspaceEvents(options: SSEClientOptions): () => void {
  const { workspaceId, onResync, onUpdate, onStateChange, maxBackoffMs = 30_000 } = options;

  let disposed = false;
  let controller: AbortController | null = null;
  let reconnectTimer: number | null = null;
  let attempt = 0;
  let lastEventId = "";

  const clearTimer = () => {
    if (reconnectTimer !== null) {
      window.clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  };

  const dispatchMessage = (msg: ParsedSSEMessage) => {
    if (msg.id) {
      lastEventId = msg.id;
    }
    if (!msg.data) return;

    if (msg.event === "resync") {
      try {
        onResync?.(JSON.parse(msg.data) as { workspace_id?: string });
      } catch {
        onResync?.({});
      }
      return;
    }

    if (msg.event === "update" || msg.event === "message" || !msg.event) {
      try {
        const parsed = JSON.parse(msg.data) as RealtimeEvent;
        onUpdate?.(parsed);
      } catch {
        // ignore malformed event payloads
      }
    }
  };

  const scheduleReconnect = () => {
    if (disposed) return;
    onStateChange?.("disconnected");
    const base = Math.min(1000 * 2 ** attempt, maxBackoffMs);
    const jitter = Math.floor(Math.random() * 400);
    attempt += 1;
    clearTimer();
    reconnectTimer = window.setTimeout(() => {
      void connect();
    }, base + jitter);
  };

  const connect = async () => {
    if (disposed) return;
    controller?.abort();
    controller = new AbortController();
    onStateChange?.("connecting");

    const headers = buildAuthHeaders({
      Accept: "text/event-stream",
      "Cache-Control": "no-cache",
    });
    if (lastEventId) {
      headers.set("Last-Event-ID", lastEventId);
    }

    try {
      const res = await fetch(buildApiUrl(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}/events`), {
        method: "GET",
        headers,
        credentials: "include",
        signal: controller.signal,
      });

      if (!res.ok || !res.body) {
        // Do not aggressively retry on explicit auth rejection.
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
      let eventId = "";

      while (!disposed) {
        const { done, value } = await reader.read();
        if (done) break;

        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split(/\r?\n/);
        buffer = lines.pop() ?? "";

        for (const line of lines) {
          if (line === "") {
            if (dataLines.length > 0 || eventName) {
              dispatchMessage({
                event: eventName,
                data: dataLines.join("\n"),
                id: eventId || undefined,
              });
            }
            eventName = "";
            dataLines = [];
            eventId = "";
            continue;
          }

          if (line.startsWith(":")) {
            continue;
          }

          const colonIndex = line.indexOf(":");
          const field = colonIndex === -1 ? line : line.slice(0, colonIndex);
          let val = colonIndex === -1 ? "" : line.slice(colonIndex + 1);
          if (val.startsWith(" ")) {
            val = val.slice(1);
          }

          if (field === "event") eventName = val;
          else if (field === "data") dataLines.push(val);
          else if (field === "id") eventId = val;
        }
      }

      if (!disposed) {
        scheduleReconnect();
      }
    } catch (err) {
      if (disposed || (err instanceof DOMException && err.name === "AbortError")) {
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
    controller = null;
  };
}
