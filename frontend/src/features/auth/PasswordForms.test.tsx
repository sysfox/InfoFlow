import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { SetupPage } from "./SetupPage";
import { RegisterPage } from "./RegisterPage";
import { InviteAcceptPage } from "./InviteAcceptPage";
import { ProfileSection } from "../settings/workspace/ProfileSection";
import type { User } from "../../types/api";

function okJson(payload: unknown, status = 200): Response {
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

const SAMPLE_USER: User = {
  id: "u-1",
  email: "alice@example.com",
  name: "Alice",
  avatar_color: "#3f76ff",
  avatar_url: "",
  is_active: true,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

describe("Strong password enforcement across forms", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("blocks SetupPage submit for weak password and enables it for strong password", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: false, registration_open: false, ui_embedded: false },
        });
      }
      return okJson({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/setup"]}>
            <SetupPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const passwordInput = await screen.findByLabelText("Password");
    const submitBtn = screen.getByRole("button", { name: "Initialize InfoFlow" });
    expect(submitBtn).toBeDisabled();

    await user.type(passwordInput, "weakpass123");
    expect(submitBtn).toBeDisabled();
    expect(screen.getByText("Weak")).toBeInTheDocument();

    // Even direct form submit shows inline error and does not POST /setup
    const fetchSpy = vi.mocked(globalThis.fetch);
    const form = submitBtn.closest("form")!;
    fireEvent.submit(form);
    expect(
      await screen.findByText("Password must be at least 12 characters.")
    ).toBeInTheDocument();
    expect(fetchSpy.mock.calls.some(([u]) => String(u).includes("/api/v1/auth/setup"))).toBe(false);

    await user.clear(passwordInput);
    await user.type(passwordInput, "Str0ng!Pass1");
    expect(screen.getByText("Strong")).toBeInTheDocument();
    expect(submitBtn).toBeEnabled();
  });

  it("blocks RegisterPage submit until password is strong", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: true, ui_embedded: false },
        });
      }
      return okJson({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/register"]}>
            <RegisterPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const passwordInput = await screen.findByLabelText("Password");
    const submitBtn = screen.getByRole("button", { name: "Create account" });
    expect(submitBtn).toBeDisabled();

    await user.type(passwordInput, "AllLowerNoSym12");
    expect(submitBtn).toBeDisabled();

    await user.clear(passwordInput);
    await user.type(passwordInput, "Str0ng!Pass1");
    expect(submitBtn).toBeEnabled();
  });

  it("blocks InviteAcceptPage signup submit until password is strong", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/invites/tok-1")) {
        return okJson({
          data: {
            workspace_name: "Acme",
            workspace_slug: "acme",
            role: "member",
            email_required: false,
            expires_at: "2027-01-01T00:00:00Z",
          },
        });
      }
      return okJson({ error: { code: "UNAUTHORIZED", message: "nope" } }, 401);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/invite/tok-1"]}>
            <Routes>
              <Route path="/invite/:token" element={<InviteAcceptPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const passwordInput = await screen.findByLabelText("Password");
    const submitBtn = screen.getByRole("button", { name: "Create account & join" });
    expect(submitBtn).toBeDisabled();

    await user.type(passwordInput, "NoSpecial1234");
    expect(submitBtn).toBeDisabled();

    await user.clear(passwordInput);
    await user.type(passwordInput, "Str0ng!Pass1");
    expect(submitBtn).toBeEnabled();
  });

  it("blocks ProfileSection password change until strong and matching", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: SAMPLE_USER });
      }
      return okJson({ data: {} });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <ProfileSection />
        </AuthProvider>
      </QueryClientProvider>
    );

    const currentInput = await screen.findByLabelText("Current password");
    const newInput = screen.getByLabelText("New password");
    const confirmInput = screen.getByLabelText("Confirm new password");
    const submitBtn = screen.getByRole("button", { name: "Update password" });

    expect(submitBtn).toBeDisabled();

    await user.type(currentInput, "OldPass!1234");
    await user.type(newInput, "weak1234");
    await user.type(confirmInput, "weak1234");
    expect(submitBtn).toBeDisabled();

    await user.clear(newInput);
    await user.type(newInput, "Str0ng!Pass2");
    expect(await screen.findByText("The two new passwords do not match.")).toBeInTheDocument();
    expect(submitBtn).toBeDisabled();

    await user.clear(confirmInput);
    await user.type(confirmInput, "Str0ng!Pass2");
    expect(submitBtn).toBeEnabled();
  });
});
