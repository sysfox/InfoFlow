import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { UsersSection } from "./UsersSection";
import { evaluateStrongPassword, generateStrongPassword } from "./ResetPasswordModal";
import enSettings from "../../../i18n/locales/en/settings.json";
import zhSettings from "../../../i18n/locales/zh-CN/settings.json";

vi.mock("../../../hooks/useAuth", () => ({
  useAuth: () => ({
    user: {
      id: "admin-1",
      email: "admin@example.com",
      name: "Admin One",
      is_system_admin: true,
    },
  }),
}));

function okJson(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function flattenStrings(obj: unknown, prefix = ""): Record<string, string> {
  const out: Record<string, string> = {};
  if (!obj || typeof obj !== "object") return out;
  for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
    const key = prefix ? `${prefix}.${k}` : k;
    if (typeof v === "string") out[key] = v;
    else Object.assign(out, flattenStrings(v, key));
  }
  return out;
}

describe("admin user management & password reset", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("enforces strong password rules and generates compliant passwords", () => {
    expect(evaluateStrongPassword("weak").valid).toBe(false);
    expect(evaluateStrongPassword("NoSpecialChar123").valid).toBe(false);
    expect(evaluateStrongPassword("lowercase123!@#").valid).toBe(false);
    expect(evaluateStrongPassword("UPPERCASE123!@#").valid).toBe(false);
    expect(evaluateStrongPassword("NoDigitsHere!@#").valid).toBe(false);
    expect(evaluateStrongPassword("Str0ng!Pass#123").valid).toBe(true);

    for (let i = 0; i < 10; i++) {
      const pw = generateStrongPassword(16);
      expect(pw.length).toBeGreaterThanOrEqual(16);
      expect(evaluateStrongPassword(pw).valid).toBe(true);
    }
  });

  it("resets another user's password via POST /api/v1/admin/users/:id/password", async () => {
    let resetPayload: { url: string; body: unknown } | null = null;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.startsWith("/api/v1/admin/users?") && method === "GET") {
        return okJson({
          data: [
            {
              id: "admin-1",
              email: "admin@example.com",
              name: "Admin One",
              avatar_color: "#3f76ff",
              is_active: true,
              is_system_admin: true,
              workspace_count: 1,
              created_at: "2026-01-01T00:00:00Z",
              updated_at: "2026-01-01T00:00:00Z",
            },
            {
              id: "user-2",
              email: "alice@example.com",
              name: "Alice",
              avatar_color: "#10b981",
              is_active: true,
              is_system_admin: false,
              workspace_count: 1,
              created_at: "2026-02-01T00:00:00Z",
              updated_at: "2026-02-01T00:00:00Z",
            },
          ],
          meta: { total: 2, limit: 100, offset: 0 },
        });
      }
      if (url === "/api/v1/admin/users/user-2/password" && method === "POST") {
        resetPayload = { url, body: JSON.parse(String(init?.body ?? "{}")) };
        return okJson({ data: { message: "password updated", sessions_revoked: true } });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <UsersSection workspaceId="ws-1" />
      </QueryClientProvider>
    );

    const aliceRow = (await screen.findByText("Alice")).closest("tr")!;
    await user.click(within(aliceRow).getByRole("button", { name: "Reset password" }));

    const dialog = await screen.findByRole("dialog");
    const submitBtn = within(dialog).getByRole("button", { name: "Reset password" });
    expect(submitBtn).toBeDisabled();

    await user.type(within(dialog).getByLabelText("New password"), "Str0ng!Pass#123");
    await user.type(within(dialog).getByLabelText("Confirm password"), "Str0ng!Pass#123");
    expect(submitBtn).toBeEnabled();

    await user.click(submitBtn);
    await waitFor(() => {
      expect(resetPayload).toEqual({
        url: "/api/v1/admin/users/user-2/password",
        body: { new_password: "Str0ng!Pass#123" },
      });
    });
    expect(await screen.findByText("Password reset for Alice.")).toBeInTheDocument();
  });

  it("keeps en and zh-CN settings.json adminUsers keys symmetric", () => {
    const enKeys = Object.keys(flattenStrings(enSettings.adminUsers)).sort();
    const zhKeys = Object.keys(flattenStrings(zhSettings.adminUsers)).sort();
    expect(zhKeys).toEqual(enKeys);
  });
});
