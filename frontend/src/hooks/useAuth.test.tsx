import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import "../i18n";
import { AuthProvider } from "./useAuth";
import { App } from "../App";
import enCommon from "../i18n/locales/en/common.json";
import zhCommon from "../i18n/locales/zh-CN/common.json";
import type { SystemStatus, User, Workspace } from "../types/api";

const BEARER_TOKEN_KEY = "infoflow-bearer-token";
const AUTH_MODE_KEY = "infoflow-auth-mode";

const SYSTEM_STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: false,
  ui_embedded: true,
};

const USER: User = {
  id: "u-1",
  email: "alice@example.com",
  name: "Alice",
  avatar_color: "#3f76ff",
  is_active: true,
  is_system_admin: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const WORKSPACE: Workspace = {
  id: "ws-1",
  name: "Core",
  slug: "core",
  description: "",
  owner_id: "u-1",
  role: "owner",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderApp(initialEntries = ["/w/ws-1"]) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={initialEntries}>
        <AuthProvider>
          <App />
        </AuthProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("useAuth transient error resilience", () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    localStorage.clear();
    localStorage.setItem(AUTH_MODE_KEY, "bearer");
    localStorage.setItem(BEARER_TOKEN_KEY, "if_sess_existing");
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("retries transient 503 on /api/v1/auth/me without redirecting to /login or clearing token", async () => {
    let meAttempts = 0;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return jsonResponse({ data: SYSTEM_STATUS });
      }
      if (url.endsWith("/api/v1/auth/me")) {
        meAttempts += 1;
        if (meAttempts <= 2) {
          return jsonResponse(
            { error: { code: "SERVICE_UNAVAILABLE", message: "authentication service temporarily unavailable" } },
            503
          );
        }
        return jsonResponse({ data: USER });
      }
      if (url.includes("/api/v1/workspaces/ws-1/events")) {
        return new Response("", { status: 404 });
      }
      if (url.endsWith("/api/v1/workspaces")) {
        return jsonResponse({ data: [WORKSPACE], meta: { total: 1, limit: 50, offset: 0 } });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return jsonResponse({ data: WORKSPACE });
      }
      return jsonResponse({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    }) as typeof fetch;

    renderApp(["/w/ws-1"]);

    await waitFor(() => {
      expect(meAttempts).toBe(3);
    });
    expect(screen.queryByLabelText(/email/i)).not.toBeInTheDocument();
    expect(localStorage.getItem(BEARER_TOKEN_KEY)).toBe("if_sess_existing");
  });

  it("shows service unavailable retry screen on persistent 503 and recovers on retry", async () => {
    let backendUp = false;
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return jsonResponse({ data: SYSTEM_STATUS });
      }
      if (url.endsWith("/api/v1/auth/me")) {
        if (!backendUp) {
          return jsonResponse(
            { error: { code: "SERVICE_UNAVAILABLE", message: "temporarily unavailable" } },
            503
          );
        }
        return jsonResponse({ data: USER });
      }
      if (url.includes("/api/v1/workspaces/ws-1/events")) {
        return new Response("", { status: 404 });
      }
      if (url.endsWith("/api/v1/workspaces")) {
        return jsonResponse({ data: [WORKSPACE], meta: { total: 1, limit: 50, offset: 0 } });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return jsonResponse({ data: WORKSPACE });
      }
      return jsonResponse({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    }) as typeof fetch;

    const user = userEvent.setup();
    renderApp(["/w/ws-1"]);

    const retryButton = await screen.findByRole("button", { name: new RegExp(enCommon.actions.retry, "i") });
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(screen.queryByLabelText(/email/i)).not.toBeInTheDocument();
    expect(localStorage.getItem(BEARER_TOKEN_KEY)).toBe("if_sess_existing");

    backendUp = true;
    await user.click(retryButton);

    await waitFor(() => {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
    expect(localStorage.getItem(BEARER_TOKEN_KEY)).toBe("if_sess_existing");
  });

  it("clears token and redirects to /login on explicit 401", async () => {
    globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return jsonResponse({ data: SYSTEM_STATUS });
      }
      if (url.endsWith("/api/v1/auth/me")) {
        return jsonResponse(
          { error: { code: "UNAUTHORIZED", message: "invalid or expired session" } },
          401
        );
      }
      return jsonResponse({ data: [] });
    }) as typeof fetch;

    renderApp(["/w/ws-1"]);

    await waitFor(() => {
      expect(screen.getByRole("textbox")).toBeInTheDocument();
    });
    expect(localStorage.getItem(BEARER_TOKEN_KEY)).toBeNull();
  });

  it("defines symmetric serviceUnavailable keys in en and zh-CN common locales", () => {
    expect(enCommon.serviceUnavailable).toBe("Service temporarily unavailable");
    expect(zhCommon.serviceUnavailable).toBe("服务暂时不可用");
  });
});
