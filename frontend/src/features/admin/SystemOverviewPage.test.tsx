import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { SystemOverviewPage } from "./SystemOverviewPage";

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

const OVERVIEW_PAYLOAD = {
  database: {
    mode: "single",
    state: "primary_active",
    active_node: "primary",
    auto_failback: false,
    failover_count: 0,
    primary: {
      role: "primary",
      configured: true,
      healthy: true,
      in_recovery: false,
      latency_ms: 2,
      consecutive_failures: 0,
      consecutive_successes: 5,
      pool_stats: { acquired_conns: 2, idle_conns: 4, total_conns: 6, max_conns: 20 },
    },
    secondary: {
      role: "secondary",
      configured: false,
      healthy: false,
      in_recovery: false,
      latency_ms: 0,
      consecutive_failures: 0,
      consecutive_successes: 0,
      pool_stats: { acquired_conns: 0, idle_conns: 0, total_conns: 0, max_conns: 0 },
    },
    events: [],
  },
  redis: {
    mode: "disabled",
    circuit_state: "closed",
    configured: false,
    consecutive_failures: 0,
    total_failures: 0,
    fallback_hits: 12,
    fallback_cache_size: 4,
  },
  migrations: {
    current_version: "0023",
    dirty: false,
    applied: [{ version: "0023" }],
    pending: [],
    checksum_mismatches: [],
    history: [],
  },
  backup: {
    enabled: true,
    backup_dir: "/backups",
    total_archives: 3,
    total_size_bytes: 2048,
    last_status: "completed",
    retention_count: 7,
    retention_days: 30,
  },
  runtime: {
    uptime_seconds: 3720,
    goroutines: 18,
    heap_alloc_mb: 24.5,
    sys_mb: 64.0,
    num_gc: 7,
    active_sse: 3,
  },
  http: {
    total_requests: 120,
    status_2xx: 118,
    status_3xx: 0,
    status_4xx: 2,
    status_5xx: 0,
    error_rate_pct: 0,
    auth_errors: 1,
    rate_limited: 0,
    slow_requests: 0,
    slow_threshold_ms: 500,
    latency_p50_ms: 4.2,
    latency_p95_ms: 12.8,
    latency_p99_ms: 21.0,
  },
  logs: { debug: 1, info: 20, warn: 2, error: 0 },
  entities: { users: 14, workspaces: 2, projects: 8, issues: 55, pages: 19, attachments: 7 },
};

describe("SystemOverviewPage", () => {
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
            <SystemOverviewPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("System administrator access required")).toBeInTheDocument();
  });

  it("renders DB, Redis, migration, backup, and live metrics and refreshes", async () => {
    let overviewCalls = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false });
      }
      if (url.includes("/api/v1/auth/me")) return okJson(ADMIN_USER);
      if (url.includes("/api/v1/admin/overview")) {
        overviewCalls += 1;
        return okJson(OVERVIEW_PAYLOAD);
      }
      if (url.includes("/api/v1/admin/metrics/live")) {
        return okJson(OVERVIEW_PAYLOAD);
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemOverviewPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("System Overview")).toBeInTheDocument();
    expect(await screen.findByText("primary_active")).toBeInTheDocument();
    expect(screen.getByText("disabled")).toBeInTheDocument();
    expect(screen.getByText("0023")).toBeInTheDocument();
    expect(screen.getByText("2.0 KB")).toBeInTheDocument();
    expect(screen.getByText("1h 2m")).toBeInTheDocument();
    expect(screen.getByText("120")).toBeInTheDocument();

    const callsBefore = overviewCalls;
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    expect(overviewCalls).toBeGreaterThan(callsBefore);
  });
});
