import { describe, expect, it, vi } from "vitest";
import { act, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n, {
  I18N_NAMESPACES,
  LANGUAGE_STORAGE_KEY,
  normalizeLanguage,
  resolveLanguage,
  resources,
} from "../../src/i18n";
import { useLanguage } from "../../src/i18n/useLanguage";
import {
  formatDate,
  formatDateRange,
  formatDateShort,
  formatDateTime,
  formatRelativeTime,
} from "../../src/i18n/format";
import { formatTimeAgo, formatUptime } from "../../src/features/nodes/utils";
import { AuthProvider } from "../../src/hooks/useAuth";
import { LoginPage } from "../../src/features/auth/LoginPage";
import { AppearanceSection } from "../../src/features/settings/workspace/AppearanceSection";
import { PagesPage } from "../../src/features/pages/PagesPage";
import type { Page, SystemStatus } from "../../src/types/api";

function flattenStrings(obj: unknown, prefix = ""): Record<string, string> {
  const out: Record<string, string> = {};
  if (obj && typeof obj === "object" && !Array.isArray(obj)) {
    for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
      const next = prefix ? `${prefix}.${k}` : k;
      if (typeof v === "string") {
        out[next] = v;
      } else if (v && typeof v === "object" && !Array.isArray(v)) {
        Object.assign(out, flattenStrings(v, next));
      } else {
        throw new Error(`Unexpected leaf value type at "${next}": ${typeof v}`);
      }
    }
  }
  return out;
}

function extractPlaceholders(value: string): string[] {
  const matches = value.matchAll(/\{\{\s*([^},\s]+)[^}]*\}\}/g);
  return Array.from(new Set(Array.from(matches, (m) => m[1]))).sort();
}

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errJson(code: string, message: string, status: number): Response {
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

describe("i18n dictionary parity", () => {
  it("keeps identical keys, non-empty strings, and interpolation placeholders across all 29 namespaces", () => {
    expect(I18N_NAMESPACES).toEqual([
      "common",
      "auth",
      "issues",
      "cycles",
      "modules",
      "pages",
      "nodes",
      "compute",
      "printers",
      "slicer",
      "settings",
      "inbox",
      "intake",
      "myIssues",
      "issueExt",
      "pageExt",
      "whiteboard",
      "planning",
      "insights",
      "planner",
      "channels",
      "checkins",
      "customFields",
      "automations",
      "gitLinks",
      "entityLinks",
      "alertRoutes",
      "aiAssist",
      "admin",
    ]);

    for (const ns of I18N_NAMESPACES) {
      const enMap = flattenStrings(resources.en[ns]);
      const zhMap = flattenStrings(resources["zh-CN"][ns]);

      const enKeys = Object.keys(enMap).sort();
      const zhKeys = Object.keys(zhMap).sort();

      expect(zhKeys, `key mismatch in namespace "${ns}"`).toEqual(enKeys);

      for (const key of enKeys) {
        const enVal = enMap[key];
        const zhVal = zhMap[key];
        expect(enVal.trim().length, `empty en value at ${ns}:${key}`).toBeGreaterThan(0);
        expect(zhVal.trim().length, `empty zh-CN value at ${ns}:${key}`).toBeGreaterThan(0);
        expect(
          extractPlaceholders(zhVal),
          `placeholder mismatch at ${ns}:${key}`
        ).toEqual(extractPlaceholders(enVal));
      }
    }
  });
});

describe("language resolution, persistence, and <html lang> sync", () => {
  it("normalizes browser language tags to supported languages", () => {
    expect(normalizeLanguage("zh")).toBe("zh-CN");
    expect(normalizeLanguage("zh-CN")).toBe("zh-CN");
    expect(normalizeLanguage("zh-TW")).toBe("zh-CN");
    expect(normalizeLanguage("zh-Hans-CN")).toBe("zh-CN");
    expect(normalizeLanguage("en")).toBe("en");
    expect(normalizeLanguage("en-US")).toBe("en");
    expect(normalizeLanguage("ja")).toBe("en");
    expect(normalizeLanguage(null)).toBe("en");
    expect(normalizeLanguage(undefined)).toBe("en");
  });

  it("resolves explicit overrides and system fallback", () => {
    expect(resolveLanguage("system", "zh-CN")).toBe("zh-CN");
    expect(resolveLanguage("system", "en")).toBe("en");
    expect(resolveLanguage("en", "zh-CN")).toBe("en");
    expect(resolveLanguage("zh-CN", "en")).toBe("zh-CN");
  });

  it("persists preference in localStorage, toggles language, and syncs document.documentElement.lang", () => {
    const { result } = renderHook(() => useLanguage());

    expect(result.current.language).toBe("system");

    act(() => {
      result.current.setLanguage("zh-CN");
    });
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("zh-CN");
    expect(i18n.language).toBe("zh-CN");
    expect(document.documentElement.lang).toBe("zh-CN");
    expect(result.current.resolvedLanguage).toBe("zh-CN");

    act(() => {
      result.current.toggleLanguage();
    });
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("en");
    expect(i18n.language).toBe("en");
    expect(document.documentElement.lang).toBe("en");

    act(() => {
      result.current.toggleLanguage();
    });
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("zh-CN");
    expect(document.documentElement.lang).toBe("zh-CN");

    act(() => {
      result.current.setLanguage("system");
    });
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull();
  });
});

describe("live UI language switching", () => {
  it("switches LoginPage copy live via the AuthLayout language toggle", async () => {
    const status: SystemStatus = {
      name: "InfoFlow",
      initialized: true,
      registration_open: true,
      ui_embedded: false,
    };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson(status);
      if (url.endsWith("/api/v1/auth/me")) return errJson("UNAUTHORIZED", "unauth", 401);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/login"]}>
            <Routes>
              <Route path="/login" element={<LoginPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByRole("heading", { name: "Sign in to InfoFlow" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Switch language to Chinese" }));
    expect(await screen.findByRole("heading", { name: "登录 InfoFlow" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "登录" })).toBeInTheDocument();
    expect(document.documentElement.lang).toBe("zh-CN");

    await user.click(screen.getByRole("button", { name: "Switch language to English" }));
    expect(await screen.findByRole("heading", { name: "Sign in to InfoFlow" })).toBeInTheDocument();
    expect(document.documentElement.lang).toBe("en");
  });

  it("updates storage, <html lang>, and rendered text from AppearanceSection language selector", async () => {
    const user = userEvent.setup();
    render(<AppearanceSection />);

    const langGroup = screen.getByRole("radiogroup", { name: "Select interface language" });
    await user.click(within(langGroup).getByRole("radio", { name: /简体中文/ }));

    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("zh-CN");
    expect(document.documentElement.lang).toBe("zh-CN");
    expect(screen.getByText("界面语言")).toBeInTheDocument();

    const zhLangGroup = screen.getByRole("radiogroup", { name: "选择界面语言" });
    await user.click(within(zhLangGroup).getByRole("radio", { name: /English/ }));
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("en");
    expect(document.documentElement.lang).toBe("en");
    expect(screen.getByText("Interface language")).toBeInTheDocument();

    await user.click(within(langGroup).getByRole("radio", { name: /简体中文/ }));
    const zhLangGroupAgain = screen.getByRole("radiogroup", { name: "选择界面语言" });
    await user.click(within(zhLangGroupAgain).getByRole("radio", { name: /跟随系统/ }));
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBeNull();
  });

  it("renders PagesPage editor labels and save status in zh-CN when switched", async () => {
    await act(async () => {
      await i18n.changeLanguage("zh-CN");
    });

    const page: Page = {
      id: "page-1",
      workspace_id: "ws-1",
      project_id: null,
      parent_id: null,
      title: "架构文档",
      content: "内容",
      is_locked: false,
      author_id: "user-1",
      updated_by: "user-1",
      created_at: "2026-06-01T00:00:00Z",
      updated_at: "2026-06-01T00:00:00Z",
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({
          id: "ws-1",
          name: "Demo",
          slug: "demo",
          description: "",
          role: "owner",
          created_at: "2026-06-01T00:00:00Z",
          updated_at: "2026-06-01T00:00:00Z",
        });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/pages")) return okJson([page]);
      return errJson("NOT_FOUND", `unexpected ${url}`, 404);
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/pages"]}>
          <Routes>
            <Route path="/w/:wsId/pages" element={<PagesPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    const titleInput = (await screen.findByPlaceholderText("无标题文档")) as HTMLInputElement;
    const editor = (await screen.findByLabelText("Markdown 正文编辑器")) as HTMLTextAreaElement;
    await waitFor(() => {
      expect(titleInput.value).toBe("架构文档");
      expect(editor.value).toBe("内容");
    });
    expect(screen.getByText("已保存")).toBeInTheDocument();
  });
});

describe("locale-aware formatting", () => {
  it("formats uptime and relative timestamps in en and zh-CN", async () => {
    vi.useFakeTimers();
    try {
      const now = new Date("2026-06-15T12:00:00Z").getTime();
      vi.setSystemTime(now);

      await i18n.changeLanguage("en");
      expect(formatUptime(90060)).toBe("1d 1h");
      expect(formatUptime(3660)).toBe("1h 1m");
      expect(formatUptime(120)).toBe("2m");
      expect(formatTimeAgo(null)).toBe("Never");
      expect(formatTimeAgo(new Date(now - 2_000).toISOString())).toBe("Just now");
      expect(formatTimeAgo(new Date(now - 30_000).toISOString())).toBe("30s ago");
      expect(formatTimeAgo(new Date(now - 15 * 60_000).toISOString())).toBe("15m ago");
      expect(formatTimeAgo(new Date(now - 3 * 3600_000).toISOString())).toBe("3h ago");
      expect(formatTimeAgo(new Date(now - 2 * 86400_000).toISOString())).toBe("2d ago");
      expect(formatRelativeTime(new Date(now - 20_000).toISOString())).toBe("just now");
      expect(formatRelativeTime(new Date(now - 5 * 60_000).toISOString())).toBe("5m ago");
      expect(formatDateRange(null, null)).toBe("No dates");
      expect(formatDateRange("2026-06-01", null)).toContain("From ");
      expect(formatDateRange(null, "2026-06-30")).toContain("Until ");
      expect(formatDate("2026-06-15")).toContain("2026");
      expect(formatDateTime("2026-06-15T12:00:00Z")).toContain("2026");
      expect(formatDateShort("2026-06-15")).toBeTruthy();

      await i18n.changeLanguage("zh-CN");
      expect(formatUptime(90060)).toBe("1天 1小时");
      expect(formatUptime(3660)).toBe("1小时 1分");
      expect(formatUptime(120)).toBe("2分");
      expect(formatTimeAgo(null)).toBe("从未");
      expect(formatTimeAgo(new Date(now - 2_000).toISOString())).toBe("刚刚");
      expect(formatTimeAgo(new Date(now - 30_000).toISOString())).toBe("30秒前");
      expect(formatTimeAgo(new Date(now - 15 * 60_000).toISOString())).toBe("15分钟前");
      expect(formatTimeAgo(new Date(now - 3 * 3600_000).toISOString())).toBe("3小时前");
      expect(formatTimeAgo(new Date(now - 2 * 86400_000).toISOString())).toBe("2天前");
      expect(formatRelativeTime(new Date(now - 20_000).toISOString())).toBe("刚刚");
      expect(formatRelativeTime(new Date(now - 5 * 60_000).toISOString())).toBe("5分钟前");
      expect(formatDateRange(null, null)).toBe("未设置日期");
      expect(formatDateRange("2026-06-01", null)).toContain("起");
      expect(formatDateRange(null, "2026-06-30")).toContain("截至 ");
      expect(formatDate("2026-06-15")).toContain("2026");
      expect(formatDateTime("2026-06-15T12:00:00Z")).toContain("2026");
      expect(formatDateShort("2026-06-15")).toContain("6月");
    } finally {
      vi.useRealTimers();
    }
  });
});
