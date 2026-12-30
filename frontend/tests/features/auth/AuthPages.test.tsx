import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { getBearerToken, setBearerToken } from "../../../src/api/client";
import { AuthProvider, authQueryKeys } from "../../../src/hooks/useAuth";
import { InviteAcceptPage } from "../../../src/features/auth/InviteAcceptPage";
import { LoginPage } from "../../../src/features/auth/LoginPage";
import { RegisterPage } from "../../../src/features/auth/RegisterPage";
import { SetupPage } from "../../../src/features/auth/SetupPage";
import type { AcceptInviteResponse, InvitePreview, SystemStatus, User } from "../../../src/types/api";

const STATUS_OPEN: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: true,
  ui_embedded: true,
};

const STATUS_CLOSED: SystemStatus = {
  ...STATUS_OPEN,
  registration_open: false,
};

const SIGNED_IN_USER: User = {
  id: "u-alice",
  email: "alice@example.com",
  name: "Alice",
  avatar_color: "#3b82f6",
  is_active: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const INVITE_PREVIEW: InvitePreview = {
  workspace_name: "Core Engineering",
  workspace_slug: "core-eng",
  role: "member",
  email_required: true,
  email_hint: "c***@example.com",
  expires_at: "2026-12-31T00:00:00Z",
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

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function LocationDisplay() {
  const loc = useLocation();
  return (
    <div>
      <div data-testid="dest-path">{loc.pathname + loc.search}</div>
      <div data-testid="dest-state">{JSON.stringify(loc.state ?? null)}</div>
    </div>
  );
}

describe("InviteAcceptPage", () => {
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

  it("renders unavailable screen when invite preview returns 404/410", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "no session", 401);
      if (url.includes("/api/v1/invites/")) return errJson("NOT_FOUND", "Invite expired", 410);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/expired-tok"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Invitation unavailable")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to sign in" })).toHaveAttribute("href", "/login");
  });

  it("matches backend preview and authenticated accept contract (POST {} and redirect to /w/:id)", async () => {
    const qc = createQueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    const acceptCalls: Array<{ url: string; body: unknown }> = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) return okJson(SIGNED_IN_USER);
      if (url === "/api/v1/invites/tok-auth-1" && (!init?.method || init.method === "GET")) {
        return okJson(INVITE_PREVIEW);
      }
      if (url === "/api/v1/invites/tok-auth-1/accept" && init?.method === "POST") {
        acceptCalls.push({ url, body: JSON.parse(String(init.body)) });
        const resp: AcceptInviteResponse = {
          workspace_id: "ws-core",
          workspace_name: "Core Engineering",
          workspace_slug: "core-eng",
          role: "member",
          user: {
            id: SIGNED_IN_USER.id,
            email: SIGNED_IN_USER.email,
            name: SIGNED_IN_USER.name,
            avatar_color: SIGNED_IN_USER.avatar_color,
          },
        };
        return okJson(resp);
      }
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-auth-1"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
              <Route path="/w/:wsId" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Join Core Engineering")).toBeInTheDocument();
    expect(screen.getByText("/core-eng")).toBeInTheDocument();
    expect(screen.getByText("member")).toBeInTheDocument();
    expect(screen.getByText("c***@example.com")).toBeInTheDocument();
    expect(screen.getByText("alice@example.com")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Accept invitation" }));

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/w/ws-core");
    expect(acceptCalls).toEqual([{ url: "/api/v1/invites/tok-auth-1/accept", body: {} }]);
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["workspaces"] });
  });

  it("matches new-user signup & accept contract, validates password length, updates session, and navigates", async () => {
    const qc = createQueryClient();
    setBearerToken("old-stale-token");
    qc.setQueryData(["issues", "ws-old", "p-old"], [{ id: "leaked" }]);

    const acceptBodies: unknown[] = [];
    let currentUser: User | null = null;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) {
        return currentUser ? okJson(currentUser) : errJson("UNAUTHORIZED", "unauth", 401);
      }
      if (url === "/api/v1/invites/tok-signup-1" && (!init?.method || init.method === "GET")) {
        return okJson(INVITE_PREVIEW);
      }
      if (url === "/api/v1/invites/tok-signup-1/accept" && init?.method === "POST") {
        acceptBodies.push(JSON.parse(String(init.body)));
        currentUser = {
          id: "u-carol",
          email: "carol@example.com",
          name: "Carol",
          avatar_color: "#8b5cf6",
          is_active: true,
          created_at: "2026-06-01T00:00:00Z",
          updated_at: "2026-06-01T00:00:00Z",
        };
        const resp: AcceptInviteResponse = {
          workspace_id: "ws-new-9",
          workspace_name: "Core Engineering",
          workspace_slug: "core-eng",
          role: "member",
          user: {
            id: "u-carol",
            email: "carol@example.com",
            name: "Carol",
            avatar_color: "#8b5cf6",
          },
          token: "carol-session-token",
        };
        return okJson(resp);
      }
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-signup-1"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
              <Route path="/w/:wsId" element={<LocationDisplay />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Join Core Engineering")).toBeInTheDocument();
    expect(screen.getByText(/Use the invited email \(c\*\*\*@example\.com\)/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Sign in first" })).toHaveAttribute("href", "/login");

    await user.type(screen.getByLabelText("Full name"), "  Carol  ");
    await user.type(screen.getByLabelText("Email"), "  carol@example.com  ");
    await user.type(screen.getByLabelText("Password"), "short");
    // Bypass HTML5 minLength and disabled button to verify React handler validation as well
    screen.getByLabelText("Password").removeAttribute("minLength");
    const submitBtn = screen.getByRole("button", { name: "Create account & join" });
    expect(submitBtn).toBeDisabled();
    fireEvent.submit(submitBtn.closest("form")!);

    expect(await screen.findByText("Password must be at least 12 characters.")).toBeInTheDocument();
    expect(acceptBodies).toHaveLength(0);

    await user.clear(screen.getByLabelText("Password"));
    await user.type(screen.getByLabelText("Password"), "Str0ng!Pass123");
    await user.click(submitBtn);

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/w/ws-new-9");
    expect(acceptBodies).toEqual([
      { name: "Carol", email: "carol@example.com", password: "Str0ng!Pass123" },
    ]);
    expect(getBearerToken()).toBe("carol-session-token");
    expect(qc.getQueryData(["issues", "ws-old", "p-old"])).toBeUndefined();
  });

  it("surfaces API error when accept request is rejected by backend", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) return okJson(SIGNED_IN_USER);
      if (url === "/api/v1/invites/tok-err" && (!init?.method || init.method === "GET")) {
        return okJson(INVITE_PREVIEW);
      }
      if (url === "/api/v1/invites/tok-err/accept" && init?.method === "POST") {
        return errJson("FORBIDDEN", "This invite is restricted to another email address.", 403);
      }
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-err"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.click(await screen.findByRole("button", { name: "Accept invitation" }));
    expect(
      await screen.findByText("This invite is restricted to another email address.")
    ).toBeInTheDocument();
  });
});

describe("LoginPage", () => {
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

  it("displays structured ApiError message when login fails and hides signup link when registration is closed", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_CLOSED);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      if (url.endsWith("/api/v1/auth/login")) {
        return errJson("INVALID_CREDENTIALS", "Incorrect email or password.", 401);
      }
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await waitFor(() =>
      expect(screen.getByText(/Ask a workspace admin for an invite link/)).toBeInTheDocument()
    );
    expect(screen.queryByRole("link", { name: "Create an account" })).not.toBeInTheDocument();

    await user.type(screen.getByLabelText("Email"), "alice@example.com");
    await user.type(screen.getByLabelText("Password"), "wrongpass");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByText("Incorrect email or password.")).toBeInTheDocument();
  });

  it("blocks unsafe redirect URLs in router state and redirects to / instead", async () => {
    for (const unsafeUrl of ["//evil.com/steal", "https://evil.com", "javascript:alert(1)", "/\\evil.com"]) {
      const qc = createQueryClient();
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
        if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
        if (url.endsWith("/api/v1/auth/login")) return okJson({ user: SIGNED_IN_USER });
        return errJson("NOT_FOUND", "unexpected", 404);
      });

      const user = userEvent.setup();
      const { unmount } = render(
        <QueryClientProvider client={qc}>
          <AuthProvider>
            <MemoryRouter initialEntries={[{ pathname: "/login", state: { from: unsafeUrl } }]}>
              <Routes>
                <Route path="/login" element={<LoginPage />} />
                <Route path="*" element={<LocationDisplay />} />
              </Routes>
            </MemoryRouter>
          </AuthProvider>
        </QueryClientProvider>
      );

      await user.type(screen.getByLabelText("Email"), "alice@example.com");
      await user.type(screen.getByLabelText("Password"), "validpassword");
      await user.click(screen.getByRole("button", { name: "Sign in" }));

      expect(await screen.findByTestId("dest-path")).toHaveTextContent("/");
      unmount();
      vi.restoreAllMocks();
    }
  });

  it("redirects to /setup when instance is not initialized", async () => {
    const qc = createQueryClient();
    const statusUninitialized: SystemStatus = { ...STATUS_CLOSED, initialized: false };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(statusUninitialized);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
              <Route path="/setup" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/setup");
  });

  it("redirects already-authenticated users to /", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) return okJson(SIGNED_IN_USER);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
              <Route path="/" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/");
  });

  it("blocks auth-route redirect loops (/setup, /login, /register) in router state", async () => {
    for (const authTarget of ["/setup", "/setup/extra", "/login", "/register?next=1"]) {
      const qc = createQueryClient();
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
        if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
        if (url.endsWith("/api/v1/auth/login")) return okJson({ user: SIGNED_IN_USER });
        return errJson("NOT_FOUND", "unexpected", 404);
      });

      const user = userEvent.setup();
      const { unmount } = render(
        <QueryClientProvider client={qc}>
          <AuthProvider>
            <MemoryRouter initialEntries={[{ pathname: "/login", state: { from: authTarget } }]}>
              <Routes>
                <Route path="/login" element={<LoginPage />} />
                <Route path="*" element={<LocationDisplay />} />
              </Routes>
            </MemoryRouter>
          </AuthProvider>
        </QueryClientProvider>
      );

      await user.type(screen.getByLabelText("Email"), "alice@example.com");
      await user.type(screen.getByLabelText("Password"), "validpassword");
      await user.click(screen.getByRole("button", { name: "Sign in" }));

      expect(await screen.findByTestId("dest-path")).toHaveTextContent("/");
      unmount();
      vi.restoreAllMocks();
    }
  });
});

describe("SetupPage", () => {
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

  it("redirects unauthenticated user from /setup to /login when already initialized", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_CLOSED);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <Routes>
              <Route path="/setup" element={<SetupPage />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/login");
    expect(screen.queryByRole("button", { name: "Initialize InfoFlow" })).not.toBeInTheDocument();
  });

  it("redirects authenticated user from /setup to / when already initialized", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_CLOSED);
      if (url.endsWith("/api/v1/auth/me")) return okJson(SIGNED_IN_USER);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <Routes>
              <Route path="/setup" element={<SetupPage />} />
              <Route path="/" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/");
    expect(screen.queryByRole("button", { name: "Initialize InfoFlow" })).not.toBeInTheDocument();
  });

  it("fails closed with retry screen when /api/v1/system/status fails", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return errJson("INTERNAL_ERROR", "db down", 500);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <Routes>
              <Route path="/setup" element={<SetupPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(
      await screen.findByText("Unable to verify setup status", undefined, { timeout: 3000 })
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Initialize InfoFlow" })).not.toBeInTheDocument();
  });

  it("renders setup form when uninitialized, updates status cache, and navigates to /w/:wsId", async () => {
    const qc = createQueryClient();
    let initialized = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return okJson({ ...STATUS_CLOSED, initialized });
      }
      if (url.endsWith("/api/v1/auth/me")) {
        return initialized ? okJson(SIGNED_IN_USER) : errJson("UNAUTHORIZED", "unauth", 401);
      }
      if (url.endsWith("/api/v1/auth/setup") && init?.method === "POST") {
        initialized = true;
        return okJson({
          user: { ...SIGNED_IN_USER, is_system_admin: true },
          workspace: {
            id: "ws-init-1",
            name: "Acme",
            slug: "acme",
            description: "",
            owner_id: SIGNED_IN_USER.id,
            created_at: "",
            updated_at: "",
          },
        }, 201);
      }
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <Routes>
              <Route path="/setup" element={<SetupPage />} />
              <Route path="/w/:wsId" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.type(await screen.findByLabelText("Full name"), "Alice Admin");
    await user.type(screen.getByLabelText("Work email"), "alice@example.com");
    await user.type(screen.getByLabelText("Password"), "Str0ng!Pass123");
    await user.click(screen.getByRole("button", { name: "Initialize InfoFlow" }));

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/w/ws-init-1");
    expect(qc.getQueryData<SystemStatus>(authQueryKeys.status)?.initialized).toBe(true);
  });

  it("redirects to /login when setup submit hits 409 ALREADY_INITIALIZED race", async () => {
    const qc = createQueryClient();
    let initialized = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return okJson({ ...STATUS_CLOSED, initialized });
      }
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      if (url.endsWith("/api/v1/auth/setup") && init?.method === "POST") {
        initialized = true;
        return errJson("ALREADY_INITIALIZED", "instance has already been initialized", 409);
      }
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <Routes>
              <Route path="/setup" element={<SetupPage />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.type(await screen.findByLabelText("Full name"), "Alice Admin");
    await user.type(screen.getByLabelText("Work email"), "alice@example.com");
    await user.type(screen.getByLabelText("Password"), "Str0ng!Pass123");
    await user.click(screen.getByRole("button", { name: "Initialize InfoFlow" }));

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/login");
    expect(qc.getQueryData<SystemStatus>(authQueryKeys.status)?.initialized).toBe(true);
  });
});

describe("RegisterPage", () => {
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

  it("redirects to /setup when instance is not initialized", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) {
        return okJson({ ...STATUS_CLOSED, initialized: false });
      }
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/register"]}>
            <Routes>
              <Route path="/register" element={<RegisterPage />} />
              <Route path="/setup" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/setup");
  });

  it("redirects already-authenticated users to /", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_OPEN);
      if (url.endsWith("/api/v1/auth/me")) return okJson(SIGNED_IN_USER);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/register"]}>
            <Routes>
              <Route path="/register" element={<RegisterPage />} />
              <Route path="/" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByTestId("dest-path")).toHaveTextContent("/");
  });

  it("fails closed when /api/v1/system/status returns 500", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return errJson("INTERNAL_ERROR", "db down", 500);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/register"]}>
            <Routes>
              <Route path="/register" element={<RegisterPage />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(
      await screen.findByText("Unable to verify registration status", undefined, { timeout: 3000 })
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Create account" })).not.toBeInTheDocument();
  });

  it("renders disabled screen when registration_open is false", async () => {
    const qc = createQueryClient();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(STATUS_CLOSED);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/register"]}>
            <Routes>
              <Route path="/register" element={<RegisterPage />} />
              <Route path="/login" element={<LocationDisplay />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Registration disabled")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Create account" })).not.toBeInTheDocument();
  });
});
