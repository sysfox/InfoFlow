import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import enAdmin from "../../i18n/locales/en/admin.json";
import zhAdmin from "../../i18n/locales/zh-CN/admin.json";
import { AuthProvider } from "../../hooks/useAuth";
import type { User } from "../../types/api";
import { SystemLogsPage } from "./SystemLogsPage";
import { SystemReportsPage } from "./SystemReportsPage";
import type { StoredSystemReport, SystemLogEntry } from "./types";

function flattenKeys(obj: unknown, prefix = ""): string[] {
  const keys: string[] = [];
  if (obj && typeof obj === "object" && !Array.isArray(obj)) {
    for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
      const next = prefix ? `${prefix}.${k}` : k;
      if (typeof v === "string") keys.push(next);
      else keys.push(...flattenKeys(v, next));
    }
  }
  return keys.sort();
}

function okJson(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const ADMIN_USER: User = {
  id: "u-admin",
  email: "admin@infoflow.local",
  name: "System Admin",
  avatar_color: "#3f76ff",
  is_active: true,
  is_system_admin: true,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

const MEMBER_USER: User = {
  ...ADMIN_USER,
  id: "u-member",
  email: "member@infoflow.local",
  name: "Regular Member",
  is_system_admin: false,
};

const SAMPLE_LOG: SystemLogEntry = {
  id: "log-1",
  level: "security",
  category: "auth",
  action: "auth.login.failed",
  outcome: "failure",
  message: "login failed: invalid credentials",
  actor_email: "attacker@example.com",
  ip_address: "203.0.113.5",
  request_id: "req-999",
  http_method: "POST",
  http_path: "/api/v1/auth/login",
  http_status: 401,
  details: { password: "[REDACTED]", attempts: 3 },
  created_at: "2026-12-30T10:00:00Z",
};

const SAMPLE_REPORT: StoredSystemReport = {
  id: "rep-1",
  title: "Daily Report — 2026-12-29",
  period_type: "daily",
  period_key: "daily:2026-12-29",
  trigger_type: "scheduled",
  status: "completed",
  period_start: "2026-12-29T00:00:00Z",
  period_end: "2026-12-30T00:00:00Z",
  summary_markdown: "# InfoFlow Operational Report\n\nAll systems nominal.",
  webhook_status: "skipped",
  created_at: "2026-12-30T02:00:00Z",
  payload: {
    period_start: "2026-12-29T00:00:00Z",
    period_end: "2026-12-30T00:00:00Z",
    http: {
      total_requests: 1200,
      status_2xx: 1180,
      status_3xx: 5,
      status_4xx: 12,
      status_5xx: 3,
      error_rate_pct: 0.25,
      auth_errors: 4,
      rate_limited: 1,
      slow_requests: 2,
      slow_threshold_ms: 500,
      latency_p50_ms: 18,
      latency_p95_ms: 95,
      latency_p99_ms: 210,
    },
    logs: { debug: 0, info: 50, warn: 2, error: 1, top_errors: [{ message: "db timeout", count: 1 }] },
    runtime: { uptime_seconds: 86400, goroutines: 32, heap_alloc_mb: 24.5, sys_mb: 64, num_gc: 12, active_sse: 3 },
    database: { state: "healthy", active_node: "primary", failover_count: 0 },
    redis: { mode: "connected", circuit_state: "closed", fallback_hits: 0 },
    backup: { enabled: true, total_archives: 7, last_status: "completed" },
    users: { total: 42, active: 40, disabled: 2, new_in_period: 3, system_admins: 1 },
    entities: {
      users: 42,
      workspaces: 5,
      projects: 11,
      issues: 180,
      pages: 64,
      attachments: 30,
      issues_created_in_period: 9,
      issues_completed_in_period: 7,
      issues_open: 28,
      storage_bytes: 5242880,
    },
    infrastructure: {
      nodes_total: 4,
      nodes_online: 3,
      nodes_offline: 1,
      nodes_revoked: 0,
      compute_nodes_total: 2,
      compute_nodes_online: 2,
      printers_total: 3,
      printers_online: 2,
      printers_offline: 1,
      printers_printing: 1,
      printers_error: 0,
      node_task_runs_in_period: 20,
      node_task_runs_failed_in_period: 1,
      compute_jobs_in_period: 8,
      compute_jobs_succeeded_in_period: 7,
      compute_jobs_failed_in_period: 1,
      alert_events_firing: 1,
      alert_events_in_period: 2,
    },
    system_logs: {
      total_in_period: 95,
      info: 80,
      warn: 6,
      error: 2,
      security: 7,
      failed_auth: 4,
      rate_limited: 1,
      top_actions: [{ action: "auth.login.succeeded", count: 35 }],
    },
  },
};

function renderWithAuth(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <AuthProvider>{ui}</AuthProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("admin i18n symmetry", () => {
  it("keeps en and zh-CN admin keys identical", () => {
    expect(flattenKeys(zhAdmin)).toEqual(flattenKeys(enAdmin));
  });
});

describe("SystemLogsPage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("denies non-system-admin users without calling admin logs API", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ data: { initialized: true, registration_open: false } });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: MEMBER_USER });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });

    renderWithAuth(<SystemLogsPage />);
    expect(await screen.findByText("System administrator access required")).toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([u]) => String(u).includes("/api/v1/admin/logs"))).toBe(false);
  });

  it("renders log rows, supports filtering, and opens detail drawer", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ data: { initialized: true, registration_open: false } });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: ADMIN_USER });
      }
      if (url.includes("/api/v1/admin/logs/summary")) {
        return okJson({
          data: { total: 12, by_level: [{ key: "security", count: 3 }], by_category: [], by_outcome: [], window_hours: 24 },
        });
      }
      if (url.includes("/api/v1/admin/logs")) {
        return okJson({ data: [SAMPLE_LOG], meta: { total: 1, limit: 30, offset: 0 } });
      }
      return okJson({ data: {} });
    });

    renderWithAuth(<SystemLogsPage />);
    expect(await screen.findByText("auth.login.failed")).toBeInTheDocument();

    await user.click(screen.getByText("auth.login.failed"));
    expect(await screen.findByText("Log Detail")).toBeInTheDocument();
    expect(screen.getByText(/"password": "\[REDACTED\]"/)).toBeInTheDocument();
  });
});

describe("SystemReportsPage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("displays KPI metrics, generates a report, and deletes with confirmation", async () => {
    const user = userEvent.setup();
    let deleted = false;
    let generated = false;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.includes("/api/v1/system/status")) {
        return okJson({ data: { initialized: true, registration_open: false } });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: ADMIN_USER });
      }
      if (url.includes("/api/v1/admin/reports/schedule")) {
        return okJson({
          data: {
            enabled: true,
            period_type: "daily",
            run_hour_utc: 2,
            run_weekday: 1,
            run_day_of_month: 1,
            retention_days: 90,
          },
        });
      }
      if (url.includes("/api/v1/admin/reports/generate") && method === "POST") {
        generated = true;
        return okJson({ data: { ...SAMPLE_REPORT, id: "rep-2", title: "Manual Check" } }, 201);
      }
      if (url.includes("/api/v1/admin/reports/rep-1") && method === "DELETE") {
        deleted = true;
        return new Response(null, { status: 204 });
      }
      if (url.includes("/api/v1/admin/reports")) {
        return okJson({ data: deleted ? [] : [SAMPLE_REPORT], meta: { total: deleted ? 0 : 1, limit: 15, offset: 0 } });
      }
      return okJson({ data: {} });
    });

    renderWithAuth(<SystemReportsPage />);
    expect((await screen.findAllByText("Daily Report — 2026-12-29")).length).toBeGreaterThan(0);
    expect(screen.getByText("42")).toBeInTheDocument();
    expect(screen.getByText("1200")).toBeInTheDocument();

    // Generate manual report
    await user.click(screen.getByRole("button", { name: "Generate now" }));
    await user.click(screen.getByRole("button", { name: "Generate" }));
    await waitFor(() => expect(generated).toBe(true));

    // Delete report via typed confirmation modal
    await user.click(screen.getAllByRole("button", { name: "Delete" })[0]);
    expect(await screen.findByText(/Permanently delete/)).toBeInTheDocument();
    const confirmInput = screen.getByPlaceholderText(SAMPLE_REPORT.title);
    await user.type(confirmInput, SAMPLE_REPORT.title);
    await user.click(screen.getByRole("button", { name: "Delete report" }));
    await waitFor(() => expect(deleted).toBe(true));
  });
});
