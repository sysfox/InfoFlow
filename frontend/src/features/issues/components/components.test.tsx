import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import i18n from "../../../i18n";
import type { State } from "../../../types/api";
import { BulkActionBar } from "./BulkActionBar";
import { IssueChecklistPanel } from "./IssueChecklistPanel";
import { IssueRelationsPanel } from "./IssueRelationsPanel";
import { IssueWatchButton } from "./IssueWatchButton";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errJson(code: string, message: string, status = 500): Response {
  return new Response(JSON.stringify({ error: { code, message } }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

const STATES: State[] = [
  {
    id: "st-1",
    project_id: "proj-1",
    name: "Todo",
    color: "#3b82f6",
    state_group: "unstarted",
    position: "a0",
    is_default: true,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  },
];

describe("issues/components", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("BulkActionBar submits labeled bulk state updates and clears selection", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(okJson({ updated: 2, issue_ids: ["i-1", "i-2"] }));
    const onClearSelection = vi.fn();
    const onSuccess = vi.fn();
    const user = userEvent.setup();

    render(
      wrap(
        <BulkActionBar
          workspaceId="ws-1"
          projectId="proj-1"
          selectedIssueIds={["i-1", "i-2"]}
          states={STATES}
          onClearSelection={onClearSelection}
          onSuccess={onSuccess}
        />
      )
    );

    expect(screen.getByText("2 selected")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("State"), "st-1");

    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(onClearSelection).toHaveBeenCalledTimes(1);
    expect(fetchSpy).toHaveBeenCalledWith(
      expect.stringContaining("/issues/bulk"),
      expect.objectContaining({ method: "POST" })
    );
  });

  it("IssueChecklistPanel lists items, toggles done state, and reports load errors", async () => {
    const item = {
      id: "chk-1",
      issue_id: "i-1",
      title: "Verify firmware",
      is_done: false,
      position: "a0",
      created_by: "u-1",
      completed_by: null,
      completed_at: null,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };

    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      if ((init?.method ?? "GET") === "PATCH") {
        return okJson({ ...item, is_done: true });
      }
      return okJson([item]);
    });

    const user = userEvent.setup();
    render(
      wrap(<IssueChecklistPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />)
    );

    const checkbox = await screen.findByRole("checkbox", { name: "Verify firmware" });
    expect(screen.getByText("0/1")).toBeInTheDocument();

    await user.click(checkbox);
    await waitFor(() =>
      expect(fetchSpy).toHaveBeenCalledWith(
        expect.stringContaining("/checklist/chk-1"),
        expect.objectContaining({ method: "PATCH" })
      )
    );
  });

  it("IssueChecklistPanel renders alert when loading fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "fail", 500));

    render(wrap(<IssueChecklistPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />));

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });

  it("IssueRelationsPanel displays related issue, handles cross-project navigation, and labels select", async () => {
    const rel = {
      id: "rel-1",
      source_issue_id: "i-1",
      target_issue_id: "i-9",
      relation_type: "blocks",
      direction: "outgoing",
      created_at: "2026-12-01T00:00:00Z",
      target_issue: {
        id: "i-9",
        identifier: "OPS-9",
        title: "Deploy proxy",
        priority: "urgent",
        project_id: "proj-2",
        state: { id: "st-9", name: "Open", color: "#ef4444", state_group: "unstarted" },
      },
    };
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(okJson([rel]));

    const onNavigateIssue = vi.fn();
    const user = userEvent.setup();
    render(
      wrap(
        <IssueRelationsPanel
          workspaceId="ws-1"
          projectId="proj-1"
          issueId="i-1"
          onNavigateIssue={onNavigateIssue}
        />
      )
    );

    await user.click(await screen.findByRole("button", { name: /OPS-9.*Deploy proxy/ }));
    expect(onNavigateIssue).toHaveBeenCalledWith("proj-2", "i-9");
    expect(screen.getByLabelText("Relations")).toBeInTheDocument();
  });

  it("IssueWatchButton toggles watching state", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      const method = init?.method ?? "GET";
      if (method === "GET") return okJson({ watching: false });
      if (method === "POST") return okJson({ watching: true });
      return okJson(null, 204);
    });

    const user = userEvent.setup();
    render(wrap(<IssueWatchButton workspaceId="ws-1" projectId="proj-1" issueId="i-1" />));

    const btn = await screen.findByRole("button", { name: "Watch" });
    expect(btn).toHaveAttribute("aria-pressed", "false");

    await user.click(btn);
    expect(await screen.findByRole("button", { name: "Watching" })).toHaveAttribute(
      "aria-pressed",
      "true"
    );
    expect(fetchSpy).toHaveBeenCalledWith(
      expect.stringContaining("/watch"),
      expect.objectContaining({ method: "POST" })
    );
  });
});
