import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import type { Cycle } from "../../types/api";
import { InsightsPage } from "./InsightsPage";
import { CycleBurndownCard } from "./CycleBurndownCard";
import { VelocityCard } from "./VelocityCard";
import { RolloverModal } from "./RolloverModal";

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

function wrapRouter(ui: React.ReactElement, route = "/w/ws-1/projects/p-1/insights") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/w/:wsId/projects/:projId/insights" element={ui} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("insights components", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("InsightsPage renders error UI when fetch fails and labels cycle select", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const url = String(input);
      if (url.endsWith("/insights")) {
        return Promise.resolve(errJson("ERR", "boom", 500));
      }
      if (url.endsWith("/cycles")) {
        return Promise.resolve(
          okJson([
            { id: "c-1", name: "Sprint 1", status: "active" },
            { id: "c-2", name: "Sprint 2", status: "upcoming" },
          ])
        );
      }
      return Promise.resolve(okJson([]));
    });

    render(wrapRouter(<InsightsPage />));
    expect(await screen.findByText("Failed to load insights")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Cycle" })).toBeInTheDocument();
  });

  it("CycleBurndownCard renders error UI and snapshot mutation error", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        okJson({
          cycle_id: "c-1",
          snapshots: [],
          points: [
            { date: "2026-12-01", remaining_issues: 10, ideal_remaining: 10 },
            { date: "2026-12-02", remaining_issues: 6, ideal_remaining: 5 },
          ],
        })
      )
      .mockResolvedValueOnce(errJson("ERR", "snap failed", 500));

    const { unmount } = render(
      wrap(<CycleBurndownCard workspaceId="ws-1" projectId="p-1" cycleId="c-1" />)
    );
    expect(await screen.findByText("2026-12-01")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Snapshot" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to complete action");
    unmount();

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "load failed", 500));
    render(wrap(<CycleBurndownCard workspaceId="ws-1" projectId="p-1" cycleId="c-1" />));
    expect(await screen.findByText("Failed to load insights")).toBeInTheDocument();
  });

  it("VelocityCard renders load error UI", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "boom", 500));
    render(wrap(<VelocityCard workspaceId="ws-1" projectId="p-1" />));
    expect(await screen.findByText("Failed to load insights")).toBeInTheDocument();
  });

  it("RolloverModal associates target cycle label and surfaces mutation errors", async () => {
    const user = userEvent.setup();
    const cycles = [
      { id: "c-1", name: "Sprint 1", status: "active" },
      { id: "c-2", name: "Sprint 2", status: "upcoming" },
    ] as Cycle[];

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "rollover failed", 500));
    const onSuccess = vi.fn();

    render(
      wrap(
        <RolloverModal
          open
          onClose={vi.fn()}
          workspaceId="ws-1"
          projectId="p-1"
          sourceCycleId="c-1"
          cycles={cycles}
          onSuccess={onSuccess}
        />
      )
    );

    expect(screen.getByLabelText("Target cycle")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Move issues" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to complete action");
    expect(onSuccess).not.toHaveBeenCalled();
  });
});
