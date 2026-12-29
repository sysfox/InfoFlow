import { type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { getBearerToken, setBearerToken } from "../../src/api/client";
import { AuthProvider, authQueryKeys, useAuth } from "../../src/hooks/useAuth";
import { LoginPage } from "../../src/features/auth/LoginPage";
import type { AuthResponse, SystemStatus, User } from "../../src/types/api";

const STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: true,
  ui_embedded: true,
};

const USER_A: User = {
  id: "user-a",
  email: "alice@example.com",
  name: "Alice",
  avatar_color: "#3b82f6",
  is_active: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const USER_B: User = {
  id: "user-b",
  email: "bob@example.com",
  name: "Bob",
  avatar_color: "#10b981",
  is_active: true,
  created_at: "2026-01-02T00:00:00Z",
  updated_at: "2026-01-02T00:00:00Z",
};

function okJson(data: unknown, status = 200) {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errJson(code: string, message: string, status: number) {
  return new Response(JSON.stringify({ error: { code, message } }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function seedUserScopedCache(qc: QueryClient, tag: string) {
  qc.setQueryData(["workspaces"], [{ id: `ws-${tag}`, name: `Workspace ${tag}` }]);
  qc.setQueryData(["projects", `ws-${tag}`], [{ id: `proj-${tag}`, name: `Project ${tag}` }]);
  qc.setQueryData(["issues", `ws-${tag}`, `proj-${tag}`], [{ id: `issue-${tag}` }]);
  qc.setQueryData(["nodes", `ws-${tag}`], [{ id: `node-${tag}` }]);
  qc.setQueryData(["pages", `ws-${tag}`], [{ id: `page-${tag}` }]);
}

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="current-location">{location.pathname + location.search}</div>;
}

describe("useAuth & AuthProvider cache isolation", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  it("throws when useAuth is called outside AuthProvider", () => {
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    expect(() => renderHook(() => useAuth())).toThrow("useAuth must be used inside <AuthProvider>");
    spy.mockRestore();
  });

  it("purges all user-scoped React Query caches on logout while preserving system status", async () => {
    const qc = createTestQueryClient();
    setBearerToken("alice-token");

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS);
      if (url.endsWith("/api/v1/auth/me")) return okJson(USER_A);
      if (url.endsWith("/api/v1/auth/logout")) return new Response(null, { status: 204 });
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <AuthProvider>{children}</AuthProvider>
      </QueryClientProvider>
    );

    const { result } = renderHook(() => useAuth(), { wrapper });
    await waitFor(() => expect(result.current.isAuthenticated).toBe(true));
    expect(result.current.user?.id).toBe("user-a");

    seedUserScopedCache(qc, "alice");
    expect(qc.getQueryData(["issues", "ws-alice", "proj-alice"])).toBeDefined();

    await act(async () => {
      await result.current.logout();
    });

    await waitFor(() => expect(result.current.user).toBeNull());
    expect(result.current.isAuthenticated).toBe(false);
    expect(getBearerToken()).toBeNull();
    expect(qc.getQueryData(authQueryKeys.status)).toEqual(STATUS);
    expect(qc.getQueryData(["workspaces"])).toBeUndefined();
    expect(qc.getQueryData(["projects", "ws-alice"])).toBeUndefined();
    expect(qc.getQueryData(["issues", "ws-alice", "proj-alice"])).toBeUndefined();
    expect(qc.getQueryData(["nodes", "ws-alice"])).toBeUndefined();
    expect(qc.getQueryData(["pages", "ws-alice"])).toBeUndefined();
  });

  it("still purges local session and cache even if /api/v1/auth/logout network call fails", async () => {
    const qc = createTestQueryClient();
    setBearerToken("alice-token");

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS);
      if (url.endsWith("/api/v1/auth/me")) return okJson(USER_A);
      if (url.endsWith("/api/v1/auth/logout")) return errJson("SERVER_ERROR", "boom", 500);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <AuthProvider>{children}</AuthProvider>
      </QueryClientProvider>
    );

    const { result } = renderHook(() => useAuth(), { wrapper });
    await waitFor(() => expect(result.current.isAuthenticated).toBe(true));
    seedUserScopedCache(qc, "alice");

    await act(async () => {
      await result.current.logout();
    });

    await waitFor(() => expect(result.current.user).toBeNull());
    expect(getBearerToken()).toBeNull();
    expect(qc.getQueryData(["workspaces"])).toBeUndefined();
    expect(qc.getQueryData(["nodes", "ws-alice"])).toBeUndefined();
  });

  it("purges previous user cache on login / account switch (zero cross-account data leak)", async () => {
    const qc = createTestQueryClient();
    setBearerToken("alice-token");

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS);
      if (url.endsWith("/api/v1/auth/me")) return okJson(USER_A);
      if (url.endsWith("/api/v1/auth/login")) {
        const authRes: AuthResponse = { user: USER_B, token: "bob-token" };
        return okJson(authRes);
      }
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <AuthProvider>{children}</AuthProvider>
      </QueryClientProvider>
    );

    const { result } = renderHook(() => useAuth(), { wrapper });
    await waitFor(() => expect(result.current.user?.id).toBe("user-a"));

    // Populate Alice's sensitive workspace data in cache
    seedUserScopedCache(qc, "alice");

    // Switch account via login as Bob
    await act(async () => {
      await result.current.login({ email: "bob@example.com", password: "password123" });
    });

    await waitFor(() => expect(result.current.user?.id).toBe("user-b"));
    expect(getBearerToken()).toBe("bob-token");
    // System status retained, every single Alice-scoped query purged
    expect(qc.getQueryData(authQueryKeys.status)).toEqual(STATUS);
    expect(qc.getQueryData(["workspaces"])).toBeUndefined();
    expect(qc.getQueryData(["projects", "ws-alice"])).toBeUndefined();
    expect(qc.getQueryData(["issues", "ws-alice", "proj-alice"])).toBeUndefined();
    expect(qc.getQueryData(["nodes", "ws-alice"])).toBeUndefined();
    expect(qc.getQueryData(["pages", "ws-alice"])).toBeUndefined();
  });

  it("purges previous user cache on setSessionUser and on 401 from /api/v1/auth/me", async () => {
    const qc = createTestQueryClient();
    setBearerToken("expired-token");
    seedUserScopedCache(qc, "stale");

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "session expired", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <AuthProvider>{children}</AuthProvider>
      </QueryClientProvider>
    );

    const { result } = renderHook(() => useAuth(), { wrapper });
    await waitFor(() => expect(result.current.isLoading).toBe(false));

    expect(result.current.user).toBeNull();
    expect(getBearerToken()).toBeNull();
    expect(qc.getQueryData(["issues", "ws-stale", "proj-stale"])).toBeUndefined();
    expect(qc.getQueryData(["nodes", "ws-stale"])).toBeUndefined();
    expect(qc.getQueryData(authQueryKeys.status)).toEqual(STATUS);

    // Seed data then switch session via setSessionUser
    seedUserScopedCache(qc, "temp");
    act(() => {
      result.current.setSessionUser({ user: USER_B, token: "invite-token" });
    });

    await waitFor(() => expect(result.current.user?.id).toBe("user-b"));
    expect(getBearerToken()).toBe("invite-token");
    expect(qc.getQueryData(["issues", "ws-temp", "proj-temp"])).toBeUndefined();
  });

  it("immediately marks status initialized=true, sets user, and purges stale cache on setup()", async () => {
    const qc = createTestQueryClient();
    let initialized = false;
    setBearerToken("stale-token");
    seedUserScopedCache(qc, "stale");

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return okJson({ ...STATUS, initialized, registration_open: false });
      }
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "no session", 401);
      if (url.endsWith("/api/v1/auth/setup") && init?.method === "POST") {
        initialized = true;
        const authRes: AuthResponse = { user: USER_A, token: "owner-token" };
        return okJson(authRes, 201);
      }
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <AuthProvider>{children}</AuthProvider>
      </QueryClientProvider>
    );

    const { result } = renderHook(() => useAuth(), { wrapper });
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(result.current.status?.initialized).toBe(false);

    // Seed stale cache again right before setup to verify setup() purges it.
    seedUserScopedCache(qc, "pre-setup");

    await act(async () => {
      await result.current.setup({
        name: "Alice",
        email: "alice@example.com",
        password: "strongpassword123",
      });
    });

    await waitFor(() => {
      expect(result.current.status?.initialized).toBe(true);
      expect(result.current.user?.id).toBe("user-a");
    });
    expect(qc.getQueryData<SystemStatus>(authQueryKeys.status)?.initialized).toBe(true);
    expect(getBearerToken()).toBe("owner-token");
    expect(qc.getQueryData(["issues", "ws-pre-setup", "proj-pre-setup"])).toBeUndefined();
    expect(qc.getQueryData(["nodes", "ws-pre-setup"])).toBeUndefined();
  });
});

describe("Login redirect sanitization (isSafeRedirect / getSafeRedirectPath)", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  async function submitLoginWithRedirectState(from: unknown) {
    const qc = createTestQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "not signed in", 401);
      if (url.endsWith("/api/v1/auth/login")) return okJson({ user: USER_A });
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={[{ pathname: "/login", state: { from } }]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
              <Route path="*" element={<LocationProbe />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.type(screen.getByLabelText("Email"), "alice@example.com");
    await user.type(screen.getByLabelText("Password"), "secret1234");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    return (await screen.findByTestId("current-location")).textContent;
  }

  it.each([
    ["protocol-relative URL", "//evil.com"],
    ["protocol-relative with path", "//evil.com/phish"],
    ["backslash protocol-relative URL", "/\\evil.com"],
    ["absolute https URL", "https://evil.com/steal"],
    ["absolute http URL", "http://evil.com"],
    ["javascript URI", "javascript:alert(1)"],
    ["relative path without leading slash", "w/ws-1"],
    ["non-string object", { pathname: "/w/ws-1" }],
  ])("blocks unsafe redirect target (%s) and falls back to /", async (_label, unsafeTarget) => {
    const dest = await submitLoginWithRedirectState(unsafeTarget);
    expect(dest).toBe("/");
  });

  it.each([
    "/w/ws-123",
    "/w/ws-123/projects/proj-9/issues?view=table&issue=iss-7",
    "/invite/tok-abc",
  ])("allows safe internal redirect path %s", async (safeTarget) => {
    const dest = await submitLoginWithRedirectState(safeTarget);
    expect(dest).toBe(safeTarget);
  });
});
