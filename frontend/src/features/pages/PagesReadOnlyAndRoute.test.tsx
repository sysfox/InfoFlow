import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import i18n from "../../i18n";
import { PagesPage } from "./PagesPage";

function PathProbe() {
  const loc = useLocation();
  return <div data-testid="path-probe">{loc.pathname}</div>;
}

function okJson(data: unknown): Response {
  return new Response(JSON.stringify({ data }), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
}

const PAGES = [
  {
    id: "p-1",
    workspace_id: "ws-1",
    project_id: null,
    parent_id: null,
    title: "First Doc",
    content: "# First Doc Body",
    is_locked: false,
    author_id: "u-owner",
    updated_by: "u-owner",
    created_at: "2027-01-01T00:00:00Z",
    updated_at: "2027-01-01T00:00:00Z",
  },
  {
    id: "p-2",
    workspace_id: "ws-1",
    project_id: null,
    parent_id: null,
    title: "Deep Link Target",
    content: "Hello **deep link** content",
    is_locked: false,
    author_id: "u-owner",
    updated_by: "u-owner",
    created_at: "2027-01-02T00:00:00Z",
    updated_at: "2027-01-02T00:00:00Z",
  },
];

describe("PagesPage read-only guest preview & /pages/:pageId deep links", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("keeps guest users in pure preview mode without Edit/Split tabs or fake Saved badge", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({
          id: "ws-1",
          name: "Acme",
          slug: "acme",
          role: "guest",
          owner_id: "u-owner",
        });
      }
      if (url.includes("/api/v1/workspaces/ws-1/pages/p-1/") || url.includes("/api/v1/workspaces/ws-1/pages/p-2/")) {
        return okJson([]);
      }
      if (url.includes("/api/v1/workspaces/ws-1/pages")) {
        return okJson(PAGES);
      }
      return okJson([]);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/pages/p-2"]}>
          <Routes>
            <Route
              path="/w/:wsId/pages/:pageId"
              element={
                <>
                  <PathProbe />
                  <PagesPage />
                </>
              }
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    // Deep link should select p-2 directly
    expect(await screen.findByDisplayValue("Deep Link Target")).toBeInTheDocument();
    expect(screen.getByText("deep link")).toBeInTheDocument();

    // Guest should NOT see Edit/Split tabs, textarea editor, or fake Saved badge
    expect(screen.queryByRole("tab", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Split" })).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: /markdown/i })).not.toBeInTheDocument();
    expect(screen.queryByText("Saved")).not.toBeInTheDocument();

    // Switching pages after deep-link entry must navigate to /pages/p-1 and NOT snap back to p-2
    const firstDocBtn = screen.getByRole("button", { name: "First Doc" });
    expect(firstDocBtn).toHaveAttribute("title", "First Doc");
    expect(screen.getByRole("button", { name: "Deep Link Target" })).toHaveAttribute(
      "title",
      "Deep Link Target"
    );
    await user.click(firstDocBtn);
    expect(await screen.findByDisplayValue("First Doc")).toBeInTheDocument();
    expect(screen.getByTestId("path-probe")).toHaveTextContent("/w/ws-1/pages/p-1");
  });
});
