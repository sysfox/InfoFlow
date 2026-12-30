import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AlertRoutesPanel } from "./AlertRoutesPanel";
import type { AlertRoute } from "./types";

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderWithQuery(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const SAMPLE_ROUTE: AlertRoute = {
  id: "rt-1",
  workspace_id: "ws-1",
  project_id: "proj-1",
  name: "Critical node alerts",
  source_type: "node_alert",
  severity_filter: ["critical", "custom_sev"],
  node_ids: [],
  default_priority: "urgent",
  auto_create_issue: true,
  default_state_id: "st-1",
  default_assignee_id: "m-1",
  is_enabled: true,
  cooldown_sec: 300,
  created_by: "u-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

describe("AlertRoutesPanel", () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders empty state and error state cleanly", async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ data: [] }));
    const { unmount } = renderWithQuery(<AlertRoutesPanel wsId="ws-1" projId="proj-1" />);
    expect(await screen.findByText("No alert routing rules")).toBeInTheDocument();
    unmount();

    fetchMock.mockResolvedValueOnce(
      jsonResponse({ error: { code: "INTERNAL", message: "DB error" } }, 500)
    );
    renderWithQuery(<AlertRoutesPanel wsId="ws-1" projId="proj-1" />);
    expect(await screen.findByText("Failed to load routing rules")).toBeInTheDocument();
  });

  it("renders routes with unknown severity fallback and hides write controls when read-only", async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ data: [SAMPLE_ROUTE] }));

    renderWithQuery(<AlertRoutesPanel wsId="ws-1" projId="proj-1" canWrite={false} />);

    const list = within(await screen.findByRole("list"));
    expect(list.getByText("Critical node alerts")).toBeInTheDocument();
    expect(list.getByText("Node Alert")).toBeInTheDocument();
    expect(list.getByText("Urgent")).toBeInTheDocument();
    expect(list.getByText("Auto Issue")).toBeInTheDocument();
    expect(list.getByText("300s")).toBeInTheDocument();
    expect(list.getByText("Critical")).toBeInTheDocument();
    expect(list.getByText("custom_sev")).toBeInTheDocument();

    expect(screen.queryByRole("button", { name: "New Rule" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit Rule" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
  });

  it("validates and creates a new alert route using labeled form controls", async () => {
    const user = userEvent.setup();
    let createdPayload: Record<string, unknown> | null = null;
    fetchMock.mockImplementation(async (_input, init) => {
      if (init?.method === "POST") {
        createdPayload = JSON.parse(String(init.body)) as Record<string, unknown>;
        return jsonResponse({ data: { ...SAMPLE_ROUTE, id: "rt-2", ...createdPayload } });
      }
      return jsonResponse({ data: [] });
    });

    renderWithQuery(
      <AlertRoutesPanel
        wsId="ws-1"
        projId="proj-1"
        states={[{ id: "st-1", name: "Todo" }]}
        members={[{ id: "m-1", name: "Alice" }]}
      />
    );

    await screen.findByText("No alert routing rules");
    await user.click(screen.getAllByRole("button", { name: "New Rule" })[0]);

    const nameInput = screen.getByLabelText("Name");
    await user.type(nameInput, "   ");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Name is required")).toBeInTheDocument();

    await user.clear(nameInput);
    await user.type(nameInput, "Printer failures");
    await user.selectOptions(screen.getByLabelText("Source"), "printer_fail");
    await user.selectOptions(screen.getByLabelText("Default Priority"), "medium");
    await user.selectOptions(screen.getByLabelText("Default State"), "st-1");
    await user.selectOptions(screen.getByLabelText("Default Assignee"), "m-1");

    const warningBtn = screen.getByRole("button", { name: "Warning" });
    expect(warningBtn).toHaveAttribute("aria-pressed", "false");
    await user.click(warningBtn);
    expect(warningBtn).toHaveAttribute("aria-pressed", "true");

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(createdPayload).toMatchObject({
        name: "Printer failures",
        source_type: "printer_fail",
        default_priority: "medium",
        default_state_id: "st-1",
        default_assignee_id: "m-1",
        severity_filter: ["warning"],
      });
    });
  });

  it("shows error feedback when toggle or delete mutations fail", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(async (_input, init) => {
      if (init?.method === "PATCH") {
        return jsonResponse({ error: { code: "FAIL", message: "Toggle failed" } }, 500);
      }
      if (init?.method === "DELETE") {
        return jsonResponse({ error: { code: "FAIL", message: "Delete failed" } }, 500);
      }
      return jsonResponse({ data: [SAMPLE_ROUTE] });
    });

    renderWithQuery(<AlertRoutesPanel wsId="ws-1" projId="proj-1" />);
    await screen.findByText("Critical node alerts");

    await user.click(screen.getByRole("button", { name: "Enabled" }));
    expect(await screen.findByText("Toggle failed")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Delete" }));
    const confirmInput = await screen.findByRole("textbox");
    await user.type(confirmInput, SAMPLE_ROUTE.name);
    const confirmButtons = screen.getAllByRole("button", { name: "Delete" });
    await user.click(confirmButtons[confirmButtons.length - 1]);
    expect(await screen.findByText("Delete failed")).toBeInTheDocument();
  });
});
