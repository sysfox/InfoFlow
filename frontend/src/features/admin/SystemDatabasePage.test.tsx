import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { SystemDatabasePage } from "./SystemDatabasePage";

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

const DB_STATUS = {
  mode: "dual",
  state: "primary_active",
  active_node: "primary",
  auto_failback: false,
  failover_count: 1,
  primary: {
    role: "primary",
    configured: true,
    healthy: true,
    in_recovery: false,
    latency_ms: 2,
    consecutive_failures: 0,
    consecutive_successes: 10,
    pool_stats: { acquired_conns: 1, idle_conns: 5, total_conns: 6, max_conns: 20 },
  },
  secondary: {
    role: "secondary",
    configured: true,
    healthy: true,
    in_recovery: true,
    latency_ms: 4,
    consecutive_failures: 0,
    consecutive_successes: 10,
    pool_stats: { acquired_conns: 0, idle_conns: 2, total_conns: 2, max_conns: 20 },
  },
  events: [
    {
      timestamp: "2027-01-02T01:00:00Z",
      from: "secondary",
      to: "primary",
      reason: "manual switchback",
      automatic: false,
    },
  ],
};

describe("SystemDatabasePage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("denies access to non-system admins", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ ...ADMIN_USER, is_system_admin: false });
      }
      return okJson({});
    });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemDatabasePage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("System administrator access required")).toBeInTheDocument();
  });

  it("renders cluster status, triggers sync, and confirms failover", async () => {
    let synced = false;
    let failoverBody: unknown = null;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false });
      }
      if (url.includes("/api/v1/auth/me")) return okJson(ADMIN_USER);
      if (url.endsWith("/api/v1/admin/db/sync") && init?.method === "POST") {
        synced = true;
        return okJson({
          started_at: "2027-01-02T04:00:00Z",
          completed_at: "2027-01-02T04:00:01Z",
          source: "primary",
          target: "secondary",
          tables_synced: 23,
          total_rows: 500,
          duration_ms: 420,
        });
      }
      if (url.endsWith("/api/v1/admin/db/failover") && init?.method === "POST") {
        failoverBody = JSON.parse(String(init.body));
        return okJson({ ...DB_STATUS, active_node: "secondary" });
      }
      if (url.endsWith("/api/v1/admin/db/status")) {
        return okJson(DB_STATUS);
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemDatabasePage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("primary_active")).toBeInTheDocument();
    expect(screen.getByText("manual switchback")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Sync standby" }));
    expect(await screen.findByText("420 ms")).toBeInTheDocument();
    expect(synced).toBe(true);

    await user.click(screen.getByRole("button", { name: "Failover" }));
    await user.click(screen.getByRole("button", { name: "Confirm failover" }));
    expect(failoverBody).toEqual({ target: "secondary", force: false });
  });
});
