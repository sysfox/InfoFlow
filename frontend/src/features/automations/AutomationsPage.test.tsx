import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import * as automationsApi from "./api";
import { AutomationsPage } from "./AutomationsPage";
import type { AutomationRule } from "./types";

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const SAMPLE_RULE: AutomationRule = {
  id: "ar-1",
  workspace_id: "ws-1",
  project_id: null,
  name: "Auto-priority urgent",
  description: "",
  trigger_event: "issue.created",
  conditions: [{ field: "priority", op: "eq", value: "urgent" }],
  actions: [{ type: "notify", params: { message: "Urgent!" } }],
  is_enabled: true,
  run_count: 3,
  last_run_at: new Date().toISOString(),
  created_by: "u-1",
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

describe("AutomationsPage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders rules and translates condition operators and delete buttons in create modal", async () => {
    const user = userEvent.setup();
    vi.spyOn(automationsApi, "fetchAutomations").mockResolvedValue([SAMPLE_RULE]);
    const deleteSpy = vi.spyOn(automationsApi, "deleteAutomation").mockResolvedValue(undefined);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/automations"]}>
          <Routes>
            <Route path="/w/:wsId/automations" element={<AutomationsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Auto-priority urgent")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Disable" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "New rule" }));
    const dialog = await screen.findByRole("dialog", { name: "Create rule" });
    expect(within(dialog).getByLabelText("Trigger")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Action type")).toHaveClass("whitespace-nowrap", "h-8");

    await user.click(within(dialog).getByRole("button", { name: "Add condition" }));
    const opSelect = within(dialog).getByLabelText("Operator");
    expect(opSelect).toHaveTextContent("Equals");
    expect(opSelect).toHaveTextContent("Not equals");
    expect(opSelect).toHaveTextContent("In list");

    const modalDeleteButtons = within(dialog).getAllByRole("button", { name: "Delete" });
    // One on condition row, one on action row
    expect(modalDeleteButtons).toHaveLength(2);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(dialog).not.toHaveAttribute("open"));
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith("ws-1", "ar-1"));
  });

  it("shows translated condition operators and toggle verb in zh-CN", async () => {
    const user = userEvent.setup();
    await i18n.changeLanguage("zh-CN");
    vi.spyOn(automationsApi, "fetchAutomations").mockResolvedValue([
      { ...SAMPLE_RULE, is_enabled: false },
    ]);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/automations"]}>
          <Routes>
            <Route path="/w/:wsId/automations" element={<AutomationsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByRole("button", { name: "启用" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "新建规则" }));
    await user.click(screen.getByRole("button", { name: "添加条件" }));
    const opSelect = screen.getByLabelText("运算符");
    expect(opSelect).toHaveTextContent("等于");
    expect(opSelect).toHaveTextContent("不等于");
    expect(opSelect).toHaveTextContent("包含于");
  });

  it("shows error state when rules fail to load", async () => {
    vi.spyOn(automationsApi, "fetchAutomations").mockRejectedValue(new Error("boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/automations"]}>
          <Routes>
            <Route path="/w/:wsId/automations" element={<AutomationsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Failed to load automations")).toBeInTheDocument();
  });

  it("shows error state when logs fail to load", async () => {
    const user = userEvent.setup();
    vi.spyOn(automationsApi, "fetchAutomations").mockResolvedValue([SAMPLE_RULE]);
    vi.spyOn(automationsApi, "fetchAutomationLogs").mockRejectedValue(new Error("logs boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/automations"]}>
          <Routes>
            <Route path="/w/:wsId/automations" element={<AutomationsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    await user.click(await screen.findByRole("button", { name: "Logs" }));
    expect(await screen.findByText("Failed to load automations")).toBeInTheDocument();
  });
});
