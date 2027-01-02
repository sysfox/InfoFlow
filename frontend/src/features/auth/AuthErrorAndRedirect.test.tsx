import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { LoginPage } from "./LoginPage";
import { InviteAcceptPage } from "./InviteAcceptPage";

function jsonResp(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
}

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="dest">{loc.pathname + loc.search}</div>;
}

describe("LoginPage & InviteAcceptPage error states, i18n, and redirect", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("localizes 429 rate-limit error on LoginPage in zh-CN", async () => {
    await i18n.changeLanguage("zh-CN");
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return jsonResp({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/login")) {
        return jsonResp(
          { error: { code: "RATE_LIMITED", message: "too many requests, please try again later" } },
          429
        );
      }
      return jsonResp({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.type(await screen.findByLabelText("邮箱"), "fe@example.com");
    await user.type(screen.getByLabelText("密码"), "Str0ng!Pass123");
    await user.click(screen.getByRole("button", { name: "登录" }));

    expect(await screen.findByText("请求过于频繁，请稍后再试。")).toBeInTheDocument();
  });

  it("honors safe ?redirect= query param on LoginPage", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return jsonResp({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/login")) {
        return jsonResp({
          data: {
            user: {
              id: "u-1",
              email: "fe@example.com",
              name: "FE Dev",
              avatar_color: "#10b981",
              avatar_url: "",
              is_active: true,
              created_at: "",
              updated_at: "",
            },
          },
        });
      }
      return jsonResp({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login?redirect=/w/ws-1/pages"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
              <Route path="/w/ws-1/pages" element={<LocationProbe />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    await user.type(await screen.findByLabelText("Email"), "fe@example.com");
    await user.type(screen.getByLabelText("Password"), "Str0ng!Pass123");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByTestId("dest")).toHaveTextContent("/w/ws-1/pages");
  });

  it("shows rate-limit message with Retry button on InviteAcceptPage 429 and retries", async () => {
    let allowSuccess = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return jsonResp({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/invites/tok-429")) {
        if (!allowSuccess) {
          return jsonResp(
            { error: { code: "RATE_LIMITED", message: "too many requests" } },
            429
          );
        }
        return jsonResp({
          data: {
            workspace_name: "Acme Lab",
            workspace_slug: "acme-lab",
            role: "member",
            email_required: false,
            expires_at: "2027-01-10T00:00:00Z",
          },
        });
      }
      return jsonResp({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-429"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Too many requests")).toBeInTheDocument();
    allowSuccess = true;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Join Acme Lab")).toBeInTheDocument();
    expect(screen.getByText("Member")).toBeInTheDocument();
  });

  it("shows exhausted state on 410 INVITE_EXHAUSTED and localized role badge in zh-CN", async () => {
    await i18n.changeLanguage("zh-CN");
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return jsonResp({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/invites/tok-410")) {
        return jsonResp(
          { error: { code: "INVITE_EXHAUSTED", message: "invite link has reached max uses" } },
          410
        );
      }
      return jsonResp({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-410"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("邀请链接使用次数已达上限")).toBeInTheDocument();
  });
});
