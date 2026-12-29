import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { subscribeWorkspaceEvents } from "../../src/api/sse";
import type { RealtimeEvent } from "../../src/types/api";

function makeSSEStream(chunks: string[], keepOpen = false) {
  const encoder = new TextEncoder();
  let controllerRef: ReadableStreamDefaultController<Uint8Array> | null = null;
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controllerRef = controller;
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk));
      }
      if (!keepOpen) {
        controller.close();
      }
    },
  });
  return {
    stream,
    push: (chunk: string) => controllerRef?.enqueue(encoder.encode(chunk)),
    close: () => controllerRef?.close(),
  };
}

async function flushMicrotasks(ticks = 6) {
  for (let i = 0; i < ticks; i++) {
    await Promise.resolve();
  }
}

describe("subscribeWorkspaceEvents (SSE client)", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("parses SSE event:/data:/id: frames across chunk boundaries, ignores comments & malformed JSON, and dispatches update/resync", async () => {
    const { stream, push } = makeSSEStream([], true);

    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response(stream, {
        status: 200,
        headers: { "Content-Type": "text/event-stream; charset=utf-8" },
      })
    );

    const states: string[] = [];
    const updates: RealtimeEvent[] = [];
    const resyncs: Array<{ workspace_id?: string }> = [];

    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId: "ws/special id",
      onStateChange: (s) => states.push(s),
      onUpdate: (ev) => updates.push(ev),
      onResync: (payload) => resyncs.push(payload),
    });

    await flushMicrotasks();

    // Verify request URL encoding and headers
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe("/api/v1/workspaces/ws%2Fspecial%20id/events");
    expect(init?.credentials).toBe("include");
    const headers = init?.headers as Headers;
    expect(headers.get("Accept")).toBe("text/event-stream");
    expect(headers.get("Cache-Control")).toBe("no-cache");
    expect(headers.get("X-Requested-With")).toBe("InfoFlow");
    expect(states).toEqual(["connecting", "connected"]);

    // Heartbeat comment + split chunk frame with CRLF
    push(": keepalive comment\r\n\r\n");
    push("id: evt-1\r\nevent: update\r\ndata: {\"event_id\":\"evt-1\",\"type\":\"issue.updated\",");
    push("\"workspace_id\":\"ws-1\",\"project_id\":\"p-1\",\"entity_id\":\"i-1\",\"ts\":\"2026-01-01T00:00:00Z\"}\r\n\r\n");

    // Resync event
    push("id: evt-2\nevent: resync\ndata: {\"workspace_id\":\"ws-1\"}\n\n");

    // Default event (no event: line) with multi-line data
    push('data: {"event_id":"evt-3",\ndata: "type":"page.updated","workspace_id":"ws-1","ts":"2026-01-01T00:00:01Z"}\n\n');

    // Malformed JSON payload should be ignored silently
    push("event: update\ndata: {not-valid-json}\n\n");

    // Resync with invalid JSON falls back to {}
    push("event: resync\ndata: bad-json\n\n");

    await flushMicrotasks(12);

    expect(updates).toHaveLength(2);
    expect(updates[0]).toMatchObject({
      event_id: "evt-1",
      type: "issue.updated",
      project_id: "p-1",
      entity_id: "i-1",
    });
    expect(updates[1]).toMatchObject({
      event_id: "evt-3",
      type: "page.updated",
    });
    expect(resyncs).toEqual([{ workspace_id: "ws-1" }, {}]);

    unsubscribe();
  });

  it("rejects non-text/event-stream responses (e.g. HTML login redirect or JSON), cancels body, and schedules reconnect", async () => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(0);

    const htmlBody = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new TextEncoder().encode("<!doctype html><html><body>Login</body></html>"));
      },
    });
    const cancelSpy = vi.spyOn(htmlBody, "cancel");

    const jsonBody = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new TextEncoder().encode('{"ok":false}'));
      },
    });
    const jsonCancelSpy = vi.spyOn(jsonBody, "cancel");

    const valid = makeSSEStream([], true);

    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(htmlBody, {
          status: 200,
          headers: { "Content-Type": "text/html; charset=utf-8" },
        })
      )
      .mockResolvedValueOnce(
        new Response(jsonBody, {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      )
      .mockResolvedValueOnce(
        new Response(valid.stream, {
          status: 200,
          headers: { "Content-Type": "text/event-stream" },
        })
      );

    const states: string[] = [];
    const onUpdate = vi.fn();

    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId: "ws-1",
      onStateChange: (s) => states.push(s),
      onUpdate,
    });

    await flushMicrotasks();
    expect(cancelSpy).toHaveBeenCalledTimes(1);
    expect(states).toEqual(["connecting", "disconnected"]);
    expect(onUpdate).not.toHaveBeenCalled();

    // First backoff: 1000ms (with random=0)
    await vi.advanceTimersByTimeAsync(1000);
    await flushMicrotasks();
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(jsonCancelSpy).toHaveBeenCalledTimes(1);
    expect(states).toEqual(["connecting", "disconnected", "connecting", "disconnected"]);

    // Second backoff: 2000ms
    await vi.advanceTimersByTimeAsync(2000);
    await flushMicrotasks();
    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect(states[states.length - 1]).toBe("connected");

    unsubscribe();
  });

  it("sends Last-Event-ID on reconnect after stream closes", async () => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(0);

    const first = makeSSEStream(
      [
        'id: seq-42\nevent: update\ndata: {"event_id":"seq-42","type":"node.updated","workspace_id":"ws-1","ts":"2026-01-01T00:00:00Z"}\n\n',
      ],
      false // closes right after delivering frame
    );
    const second = makeSSEStream([], true);

    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(first.stream, {
          status: 200,
          headers: { "Content-Type": "text/event-stream" },
        })
      )
      .mockResolvedValueOnce(
        new Response(second.stream, {
          status: 200,
          headers: { "Content-Type": "text/event-stream" },
        })
      );

    const updates: RealtimeEvent[] = [];
    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId: "ws-1",
      onUpdate: (ev) => updates.push(ev),
    });

    await flushMicrotasks(10);
    expect(updates).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(1000);
    await flushMicrotasks();

    expect(fetchMock).toHaveBeenCalledTimes(2);
    const secondHeaders = fetchMock.mock.calls[1][1]?.headers as Headers;
    expect(secondHeaders.get("Last-Event-ID")).toBe("seq-42");

    unsubscribe();
  });

  it("stops retrying on 401/403/404 auth or missing workspace responses", async () => {
    vi.useFakeTimers();

    for (const status of [401, 403, 404]) {
      const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
        new Response("forbidden", { status })
      );
      const states: string[] = [];

      const unsubscribe = subscribeWorkspaceEvents({
        workspaceId: "ws-1",
        onStateChange: (s) => states.push(s),
      });

      await flushMicrotasks();
      expect(states).toEqual(["connecting", "disconnected"]);

      await vi.advanceTimersByTimeAsync(60_000);
      expect(fetchMock).toHaveBeenCalledTimes(1);

      unsubscribe();
      fetchMock.mockRestore();
    }
  });

  it("aborts in-flight fetch and cancels pending reconnect timer on unsubscribe/unmount", async () => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(0);

    let capturedSignal: AbortSignal | undefined;
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation((_url, init) => {
      capturedSignal = init?.signal ?? undefined;
      return new Promise<Response>((_resolve, reject) => {
        capturedSignal?.addEventListener("abort", () => {
          reject(new DOMException("The operation was aborted.", "AbortError"));
        });
      });
    });

    const states: string[] = [];
    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId: "ws-1",
      onStateChange: (s) => states.push(s),
    });

    await flushMicrotasks();
    expect(capturedSignal?.aborted).toBe(false);

    unsubscribe();
    expect(capturedSignal?.aborted).toBe(true);

    // Ensure no reconnect is scheduled after abort/dispose
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(states).toEqual(["connecting"]);
  });

  it("cancels scheduled reconnect timer if unsubscribed while waiting to reconnect", async () => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(0);

    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      new Response("Service Unavailable", { status: 503 })
    );

    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId: "ws-1",
    });

    await flushMicrotasks();
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Unsubscribe before the 1000ms reconnect timer fires
    unsubscribe();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
