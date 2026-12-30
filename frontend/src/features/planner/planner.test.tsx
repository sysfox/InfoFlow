import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { IssueTimeLogsPanel } from "./IssueTimeLogsPanel";
import { WorkloadPanel } from "./WorkloadPanel";
import { PlannerPage } from "./PlannerPage";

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
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

function wrapRouter(ui: React.ReactElement, route = "/w/ws-1/planner") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/w/:wsId/planner" element={ui} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("IssueTimeLogsPanel", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("uses translated delete aria-label and surfaces delete mutation errors", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        okJson([
          {
            id: "log-1",
            workspace_id: "ws-1",
            project_id: "p-1",
            issue_id: "i-1",
            user_id: "u-1",
            duration_minutes: 90,
            logged_date: "2026-12-01",
            note: "Pairing",
            is_billable: true,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ])
      )
      .mockResolvedValueOnce(errJson("ERR", "cannot delete", 500));

    render(wrap(<IssueTimeLogsPanel workspaceId="ws-1" projectId="p-1" issueId="i-1" />));
    expect(await screen.findByText("Pairing")).toBeInTheDocument();
    expect(screen.getByText("1h 30m")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Delete" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to save changes");

    await i18n.changeLanguage("zh-CN");
    expect(await screen.findByRole("button", { name: "删除" })).toBeInTheDocument();
  });

  it("renders error state when loading time logs fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "boom", 500));
    render(wrap(<IssueTimeLogsPanel workspaceId="ws-1" projectId="p-1" issueId="i-1" />));
    expect(await screen.findByText("Failed to load planner data")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});

describe("WorkloadPanel", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  it("renders workload entries and handles load errors", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      okJson([{ user_id: "u-1", user_name: "Alice", assigned_issues: 5, open_issues: 3, completed_issues: 2 }])
    );

    const { unmount } = render(wrap(<WorkloadPanel workspaceId="ws-1" />));
    expect(await screen.findByText("Alice")).toBeInTheDocument();
    unmount();

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "boom", 500));
    render(wrap(<WorkloadPanel workspaceId="ws-1" />));
    expect(await screen.findByText("Failed to load planner data")).toBeInTheDocument();
  });
});

describe("PlannerPage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  it("renders error UI when planner blocks fail and associates modal labels with inputs", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "boom", 500));

    render(wrapRouter(<PlannerPage />));
    expect(await screen.findByText("Failed to load planner data")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add block" }));
    expect(screen.getByLabelText("Title")).toBeInTheDocument();
    expect(screen.getByLabelText("Date")).toBeInTheDocument();
    expect(screen.getByLabelText("Start time")).toBeInTheDocument();
    expect(screen.getByLabelText("End time")).toBeInTheDocument();
  });

  it("formats day column headers using active i18n language", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(okJson([]));
    render(wrapRouter(<PlannerPage />));

    expect(await screen.findByText(/Mon/)).toBeInTheDocument();
    expect(screen.getByText(/Sun/)).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/\d+月\d+日/);
  });
});
