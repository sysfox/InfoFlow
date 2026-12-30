import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { MyIssuesPage } from "./MyIssuesPage";
import { SavedViewsBar } from "./SavedViewsBar";
import type { MyIssueItem, SavedView } from "./types";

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

describe("SavedViewsBar", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("lists saved views, selects one, and creates a new view", async () => {
    const existing: SavedView = {
      id: "v-1",
      workspace_id: "ws-1",
      project_id: null,
      owner_id: "u-1",
      name: "Urgent queue",
      description: "",
      view_type: "list",
      filters: { priority: "urgent" },
      sort: {},
      display: {},
      is_shared: false,
      is_favorite: true,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };
    const created: SavedView = {
      ...existing,
      id: "v-2",
      name: "Board view",
      view_type: "board",
      is_favorite: false,
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      if ((init?.method ?? "GET") === "POST") return okJson(created, 201);
      return okJson([existing]);
    });

    const onSelectView = vi.fn();
    const user = userEvent.setup();
    render(wrap(<SavedViewsBar workspaceId="ws-1" onSelectView={onSelectView} />));

    await user.click(await screen.findByRole("button", { name: "Urgent queue" }));
    expect(onSelectView).toHaveBeenCalledWith(existing);

    await user.click(screen.getByRole("button", { name: /Save/i }));
    await user.type(screen.getByPlaceholderText(/name/i), "Board view");
    await user.selectOptions(screen.getByLabelText("Layout"), "board");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(onSelectView).toHaveBeenCalledWith(created));
  });
});

describe("MyIssuesPage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders assigned issues and switches scope tabs", async () => {
    const item: MyIssueItem = {
      id: "iss-1",
      workspace_id: "ws-1",
      project_id: "proj-1",
      project_name: "Core",
      sequence_id: 7,
      identifier: "COR-7",
      title: "Fix SSE reconnect",
      state_id: "st-1",
      priority: "high",
      assignee_id: "u-1",
      due_date: null,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
      state: { id: "st-1", name: "In Progress", color: "#3b82f6", state_group: "started" },
    };

    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/projects")) return okJson([{ id: "proj-1", name: "Core" }]);
      if (url.includes("/views")) return okJson([]);
      if (url.includes("/my-issues")) return okJson([item]);
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    const user = userEvent.setup();
    render(
      wrap(
        <MemoryRouter initialEntries={["/w/ws-1/my-issues"]}>
          <Routes>
            <Route path="/w/:wsId/my-issues" element={<MyIssuesPage />} />
          </Routes>
        </MemoryRouter>
      )
    );

    expect(await screen.findByText("Fix SSE reconnect")).toBeInTheDocument();
    expect(screen.getByText("COR-7")).toBeInTheDocument();

    const createdTab = screen.getByRole("tab", { name: "Created" });
    await user.click(createdTab);
    await waitFor(() =>
      expect(fetchSpy).toHaveBeenCalledWith(
        expect.stringContaining("scope=created"),
        expect.anything()
      )
    );
  });

  it("renders error empty state when fetching issues fails", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/projects")) return okJson([]);
      if (url.includes("/views")) return okJson([]);
      return errJson("INTERNAL", "boom", 500);
    });

    render(
      wrap(
        <MemoryRouter initialEntries={["/w/ws-1/my-issues"]}>
          <Routes>
            <Route path="/w/:wsId/my-issues" element={<MyIssuesPage />} />
          </Routes>
        </MemoryRouter>
      )
    );

    expect(await screen.findByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});
