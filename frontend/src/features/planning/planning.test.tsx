import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { InitiativesPage } from "./InitiativesPage";
import { MilestonesPanel } from "./MilestonesPanel";
import { OkrPanel } from "./OkrPanel";
import { ProjectUpdatesPanel } from "./ProjectUpdatesPanel";
import { HillChartPanel } from "./HillChartPanel";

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

function wrapRouter(ui: React.ReactElement, route = "/w/ws-1/planning") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/w/:wsId/planning" element={ui} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("planning panels", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("InitiativesPage translates delete aria-label, labels selects, and shows error UI", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const url = String(input);
      if (url.includes("/initiatives")) {
        return Promise.resolve(
          okJson([
            {
              id: "init-1",
              workspace_id: "ws-1",
              name: "Q1 Reliability",
              description: "",
              color: "#2563eb",
              status: "in_progress",
              lead_id: null,
              start_date: null,
              target_date: null,
              projects: [],
              created_by: null,
              created_at: "2026-12-01T00:00:00Z",
              updated_at: "2026-12-01T00:00:00Z",
            },
          ])
        );
      }
      return Promise.resolve(okJson([{ id: "p-1", name: "Core", identifier: "COR" }]));
    });

    const { unmount } = render(wrapRouter(<InitiativesPage />));
    expect(await screen.findByText("Q1 Reliability")).toBeInTheDocument();

    await i18n.changeLanguage("zh-CN");
    expect(await screen.findByRole("button", { name: "删除" })).toBeInTheDocument();
    await i18n.changeLanguage("en");

    await user.click(screen.getByRole("button", { name: "New initiative" }));
    expect(screen.getByLabelText("Status")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    await user.click(screen.getByRole("button", { name: "Link project" }));
    expect(screen.getByRole("combobox", { name: "Link project" })).toBeInTheDocument();
    unmount();

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "fail", 500));
    render(wrapRouter(<InitiativesPage />));
    expect(await screen.findByText("Failed to load planning data")).toBeInTheDocument();
  });

  it("MilestonesPanel shows load error and mutation error", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        okJson([
          {
            id: "ms-1",
            workspace_id: "ws-1",
            project_id: "p-1",
            name: "Beta",
            description: "",
            status: "open",
            target_date: null,
            completed_at: null,
            created_by: null,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ])
      )
      .mockResolvedValueOnce(errJson("ERR", "fail delete", 500));

    const { unmount } = render(wrap(<MilestonesPanel workspaceId="ws-1" projectId="p-1" />));
    expect(await screen.findByText("Beta")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to save changes");
    unmount();

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "fail load", 500));
    render(wrap(<MilestonesPanel workspaceId="ws-1" projectId="p-1" />));
    expect(await screen.findByText("Failed to load planning data")).toBeInTheDocument();
  });

  it("OkrPanel translates both delete buttons, labels KR input, and shows error UI", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      okJson([
        {
          id: "obj-1",
          workspace_id: "ws-1",
          project_id: "p-1",
          initiative_id: null,
          title: "Improve uptime",
          description: "",
          owner_id: null,
          period: "2026-Q1",
          status: "on_track",
          progress: 50,
          key_results: [
            {
              id: "kr-1",
              objective_id: "obj-1",
              title: "99.9% SLA",
              metric_type: "percentage",
              start_value: 0,
              current_value: 50,
              target_value: 100,
              unit: "%",
              linked_issue_id: null,
              linked_project_id: null,
              owner_id: null,
              created_at: "2026-12-01T00:00:00Z",
              updated_at: "2026-12-01T00:00:00Z",
            },
          ],
          created_by: null,
          created_at: "2026-12-01T00:00:00Z",
          updated_at: "2026-12-01T00:00:00Z",
        },
      ])
    );

    const { unmount } = render(wrap(<OkrPanel workspaceId="ws-1" projectId="p-1" />));
    expect(await screen.findByText("Improve uptime")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Delete" })).toHaveLength(2);
    expect(screen.getByRole("spinbutton", { name: "Current" })).toBeInTheDocument();
    unmount();

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "fail load", 500));
    render(wrap(<OkrPanel workspaceId="ws-1" projectId="p-1" />));
    expect(await screen.findByText("Failed to load planning data")).toBeInTheDocument();
  });

  it("ProjectUpdatesPanel and HillChartPanel show error UI and translated delete labels", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        okJson([
          {
            id: "upd-1",
            workspace_id: "ws-1",
            project_id: "p-1",
            author_id: null,
            health: "on_track",
            title: "Week 1 update",
            body: "All green",
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ])
      )
      .mockResolvedValueOnce(errJson("ERR", "hill failed", 500));

    render(
      wrap(
        <>
          <ProjectUpdatesPanel workspaceId="ws-1" projectId="p-1" />
          <HillChartPanel workspaceId="ws-1" projectId="p-1" />
        </>
      )
    );

    expect(await screen.findByText("Week 1 update")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete" })).toBeInTheDocument();
    expect(await screen.findByText("Failed to load planning data")).toBeInTheDocument();
  });
});
