import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { SystemLogsPage } from "./SystemLogsPage";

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

const ADMIN_USER = {
  id: "u-admin",
  email: "admin@example.com",
  name: "Admin",
  avatar_color: "#3f76ff",
  avatar_url: "",
  is_active: true,
  is_system_admin: true,
  created_at: "2027-01-01T00:00:00Z",
  updated_at: "2027-01-01T00:00:00Z",
};

describe("SystemLogsPage exports", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
    vi.stubGlobal("URL", {
      ...URL,
      createObjectURL: vi.fn(() => "blob:mock-url"),
      revokeObjectURL: vi.fn(),
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("exports CSV with active filters and surfaces JSON errors on failure", async () => {
    const exportUrls: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false });
      }
      if (url.includes("/api/v1/auth/me")) return okJson(ADMIN_USER);
      if (url.includes("/api/v1/admin/logs/export")) {
        exportUrls.push(url);
        if (url.includes("format=csv")) {
          return new Response("id,level\n1,info\n", {
            status: 200,
            headers: {
              "Content-Type": "text/csv",
              "Content-Disposition": 'attachment; filename="audit.csv"',
            },
          });
        }
        return new Response(
          JSON.stringify({ error: { code: "RATE_LIMITED", message: "Export rate limited" } }),
          { status: 429, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.includes("/api/v1/admin/logs/summary")) {
        return okJson({ total: 1, by_level: [], by_category: [], by_outcome: [], window_hours: 24 });
      }
      if (url.includes("/api/v1/admin/logs")) {
        return new Response(
          JSON.stringify({
            data: [],
            meta: { total: 0, limit: 30, offset: 0 },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemLogsPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const csvBtn = await screen.findByRole("button", { name: "Export CSV" });
    await user.click(csvBtn);
    expect(exportUrls.some((u) => u.includes("format=csv"))).toBe(true);
    expect(exportUrls[0]).not.toContain("limit=");
    expect(exportUrls[0]).not.toContain("offset=");

    const jsonBtn = screen.getByRole("button", { name: "Export JSON" });
    await user.click(jsonBtn);
    expect(await screen.findByText("Export rate limited")).toBeInTheDocument();
  });
});
