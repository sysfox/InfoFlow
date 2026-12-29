import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { SSEClientOptions } from "../../src/api/sse";
import { useRealtime } from "../../src/hooks/useRealtime";
import type { RealtimeEvent } from "../../src/types/api";

const subscribeMock = vi.fn();
const unsubscribeMock = vi.fn();
let capturedOptions: SSEClientOptions | null = null;

vi.mock("../../src/api/sse", () => ({
  subscribeWorkspaceEvents: (options: SSEClientOptions) => {
    capturedOptions = options;
    subscribeMock(options);
    return unsubscribeMock;
  },
}));

function makeEvent(overrides: Partial<RealtimeEvent> & { type: string }): RealtimeEvent {
  return {
    event_id: "evt-1",
    workspace_id: "ws-1",
    ts: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("useRealtime", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    capturedOptions = null;
    subscribeMock.mockClear();
    unsubscribeMock.mockClear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  function renderRealtime(workspaceId?: string | null) {
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client: queryClient }, children);
    return renderHook(({ wsId }) => useRealtime(wsId), {
      wrapper,
      initialProps: { wsId: workspaceId },
    });
  }

  it("stays idle and does not subscribe when workspaceId is missing", () => {
    const { result } = renderRealtime(undefined);
    expect(result.current.status).toBe("idle");
    expect(subscribeMock).not.toHaveBeenCalled();
  });

  it("tracks connection state transitions, handles resync, and unsubscribes on unmount", () => {
    const refetchSpy = vi.spyOn(queryClient, "refetchQueries").mockResolvedValue(undefined);
    const { result, unmount } = renderRealtime("ws-1");

    expect(subscribeMock).toHaveBeenCalledTimes(1);
    expect(capturedOptions?.workspaceId).toBe("ws-1");
    expect(result.current.status).toBe("connecting");

    act(() => {
      capturedOptions?.onStateChange?.("connected");
    });
    expect(result.current.status).toBe("connected");

    act(() => {
      capturedOptions?.onResync?.({ workspace_id: "ws-1" });
    });
    expect(refetchSpy).toHaveBeenCalledWith({ type: "active" });

    act(() => {
      capturedOptions?.onStateChange?.("disconnected");
    });
    expect(result.current.status).toBe("disconnected");

    unmount();
    expect(unsubscribeMock).toHaveBeenCalledTimes(1);
  });

  it("invalidates exact issue and comment queries on issue.* and comment.* events", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
    renderRealtime("ws-1");

    act(() => {
      capturedOptions?.onUpdate?.(
        makeEvent({ type: "issue.updated", project_id: "proj-1", entity_id: "iss-9" })
      );
    });

    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["issues", "ws-1", "proj-1"],
      ["issue", "ws-1", "iss-9"],
      ["issue-comments", "ws-1", "iss-9"],
      ["issue-activities", "ws-1", "iss-9"],
    ]);

    invalidateSpy.mockClear();

    // Without project_id, invalidates workspace-wide issues prefix
    act(() => {
      capturedOptions?.onUpdate?.(
        makeEvent({ type: "comment.created", entity_id: "iss-12" })
      );
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["issues", "ws-1"],
      ["issue", "ws-1", "iss-12"],
      ["issue-comments", "ws-1", "iss-12"],
      ["issue-activities", "ws-1", "iss-12"],
    ]);
  });

  it("invalidates pages cache on page.* events", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
    renderRealtime("ws-1");

    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "page.updated", entity_id: "pg-1" }));
    });

    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([["pages", "ws-1"]]);
  });

  it("invalidates node queries on node.* and includes node-auth-codes only on node.enrolled", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
    renderRealtime("ws-1");

    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "node.updated", entity_id: "node-7" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["nodes", "ws-1"],
      ["node", "ws-1", "node-7"],
      ["node-alert-events", "ws-1"],
    ]);

    invalidateSpy.mockClear();

    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "node.enrolled", entity_id: "node-8" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["nodes", "ws-1"],
      ["node", "ws-1", "node-8"],
      ["node-alert-events", "ws-1"],
      ["node-auth-codes", "ws-1"],
    ]);

    invalidateSpy.mockClear();

    // node.* without entity_id invalidates ["node", wsId] prefix
    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "node.alert" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["nodes", "ws-1"],
      ["node", "ws-1"],
      ["node-alert-events", "ws-1"],
    ]);
  });

  it("invalidates workspace caches on workspace.deleted", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
    renderRealtime("ws-1");

    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "workspace.deleted" }));
    });

    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["workspaces"],
      ["workspace", "ws-1"],
    ]);
  });

  it("invalidates member, project, state, label, cycle, and module queries accurately", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
    renderRealtime("ws-1");

    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "member.updated", project_id: "p-1" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["workspaces"],
      ["workspace", "ws-1"],
      ["workspace-members", "ws-1"],
      ["projects", "ws-1"],
      ["project", "ws-1", "p-1"],
      ["project-members", "ws-1", "p-1"],
    ]);

    invalidateSpy.mockClear();
    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "project.created", project_id: "p-2" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["projects", "ws-1"],
      ["project", "ws-1", "p-2"],
      ["states", "ws-1", "p-2"],
      ["labels", "ws-1", "p-2"],
    ]);

    invalidateSpy.mockClear();
    act(() => {
      capturedOptions?.onUpdate?.(makeEvent({ type: "state.updated", project_id: "p-2" }));
      capturedOptions?.onUpdate?.(makeEvent({ type: "label.deleted", project_id: "p-2" }));
      capturedOptions?.onUpdate?.(makeEvent({ type: "cycle.updated", project_id: "p-2" }));
      capturedOptions?.onUpdate?.(makeEvent({ type: "module.updated", project_id: "p-2" }));
    });
    expect(invalidateSpy.mock.calls.map(([arg]) => arg?.queryKey)).toEqual([
      ["states", "ws-1", "p-2"],
      ["labels", "ws-1", "p-2"],
      ["cycles", "ws-1", "p-2"],
      ["issues", "ws-1", "p-2"],
      ["modules", "ws-1", "p-2"],
      ["issues", "ws-1", "p-2"],
    ]);
  });
});
