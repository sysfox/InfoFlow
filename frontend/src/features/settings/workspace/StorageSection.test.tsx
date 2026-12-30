import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../../i18n";
import enSettings from "../../../i18n/locales/en/settings.json";
import zhSettings from "../../../i18n/locales/zh-CN/settings.json";
import type { StorageSettingsResponse, User, Workspace } from "../../../types/api";
import { AuthProvider } from "../../../hooks/useAuth";
import { WorkspaceSettingsPage } from "../WorkspaceSettingsPage";
import { StorageSection } from "./StorageSection";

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
        throw new Error(`Unexpected leaf type at ${next}: ${typeof v}`);
      }
    }
  }
  return out;
}

function extractPlaceholders(value: string): string[] {
  const matches = value.matchAll(/\{\{\s*([^},\s]+)[^}]*\}\}/g);
  return Array.from(new Set(Array.from(matches, (m) => m[1]))).sort();
}

function okJson(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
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

const SAMPLE_STORAGE_RESPONSE: StorageSettingsResponse = {
  settings: {
    enabled: true,
    provider: "cos",
    endpoint: "https://cos.ap-guangzhou.myqcloud.com",
    region: "ap-guangzhou",
    bucket: "infoflow-1250000000",
    key_prefix: "prod",
    force_path_style: false,
    access_key_id_masked: "****1234",
    access_key_id_configured: true,
    secret_access_key_masked: "****5678",
    secret_access_key_configured: true,
    cdn_base_url: "https://cdn.example.com",
    cdn_auth_mode: "edgeone_type_a",
    cdn_auth_key_masked: "****9999",
    cdn_auth_key_configured: true,
    cdn_auth_param: "sign",
    cdn_ts_param: "t",
    cdn_url_ttl_sec: 600,
    upload_url_ttl_sec: 900,
    output_archive_enabled: true,
    output_max_archive_mb: 1024,
    output_max_archive_files: 1000,
    retention_days: 30,
    moderation_enabled: true,
    moderation_biz_type: "my-policy",
    moderation_block_suspect: true,
    moderation_fail_open: false,
    moderation_timeout_sec: 5,
    updated_at: "2026-12-30T00:00:00Z",
  },
  effective_mode: "s3",
  signing_secret_persistent: false,
  usage: {
    attachments: 12,
    avatars: 4,
    compute_bundles: 3,
    compute_outputs: 7,
  },
};

const SAMPLE_WORKSPACE: Workspace = {
  id: "ws-1",
  name: "Acme",
  slug: "acme",
  description: "",
  owner_id: "u-1",
  role: "owner",
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

function makeUser(isSystemAdmin: boolean): User {
  return {
    id: "u-1",
    email: "admin@example.com",
    name: "Admin",
    avatar_color: "#3f76ff",
    is_active: true,
    is_system_admin: isSystemAdmin,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

describe("StorageSection & admin gating", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("keeps en/settings.json and zh-CN/settings.json key sets and placeholders symmetric", () => {
    const enMap = flattenStrings(enSettings);
    const zhMap = flattenStrings(zhSettings);

    expect(Object.keys(zhMap).sort()).toEqual(Object.keys(enMap).sort());
    for (const key of Object.keys(enMap)) {
      expect(enMap[key].trim().length, `empty en key: ${key}`).toBeGreaterThan(0);
      expect(zhMap[key].trim().length, `empty zh-CN key: ${key}`).toBeGreaterThan(0);
      expect(extractPlaceholders(zhMap[key]), `placeholder mismatch: ${key}`).toEqual(
        extractPlaceholders(enMap[key])
      );
    }
  });

  it("renders only valid CDN auth modes (no 'none') and shows signing secret warning", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: {} });
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <StorageSection />
      </QueryClientProvider>
    );

    expect(await screen.findByText("Ephemeral signing secret")).toBeInTheDocument();
    expect(screen.getByText("S3 attachments")).toBeInTheDocument();
    expect(screen.getByText("S3 bundles")).toBeInTheDocument();
    expect(screen.getByText("Archived jobs")).toBeInTheDocument();
    expect(screen.getByText("12")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
    expect(screen.getByText("7")).toBeInTheDocument();

    const modeSelect = screen.getByLabelText("URL auth mode") as HTMLSelectElement;
    const optionValues = Array.from(modeSelect.options).map((o) => o.value);
    expect(optionValues).toEqual(["edgeone_type_a", "edgeone_type_d", "presigned_s3"]);
    expect(optionValues).not.toContain("none");

    // Masked placeholders displayed, input values stay blank
    expect(screen.getByLabelText("Access Key ID")).toHaveValue("");
    expect(screen.getByLabelText("Access Key ID")).toHaveAttribute("placeholder", "****1234");
    expect(screen.getByLabelText("Secret Access Key")).toHaveValue("");
    expect(screen.getByLabelText("Secret Access Key")).toHaveAttribute("placeholder", "****5678");
    expect(screen.getByLabelText("CDN auth key")).toHaveValue("");
    expect(screen.getByLabelText("CDN auth key")).toHaveAttribute("placeholder", "****9999");
  });

  it("preserves blank masked secrets on save and sends clear flags only when toggled", async () => {
    const patchBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/admin/storage/settings") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        patchBodies.push(body);
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: {} });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <StorageSection />
      </QueryClientProvider>
    );

    const prefixInput = await screen.findByLabelText("Key prefix");
    await user.clear(prefixInput);
    await user.type(prefixInput, "staging");
    await user.click(screen.getByRole("button", { name: "Save & hot-switch" }));

    await waitFor(() => expect(patchBodies).toHaveLength(1));
    expect(patchBodies[0].key_prefix).toBe("staging");
    expect("access_key_id" in patchBodies[0]).toBe(false);
    expect("secret_access_key" in patchBodies[0]).toBe(false);
    expect("cdn_auth_key" in patchBodies[0]).toBe(false);
    expect(patchBodies[0].clear_access_key).toBeUndefined();
    expect(patchBodies[0].clear_secret_key).toBeUndefined();
    expect(patchBodies[0].clear_cdn_auth_key).toBeUndefined();

    // Now explicitly mark CDN auth key for clear (no S3 bucket/AK/SK wipe, saves directly)
    const clearButtons = screen.getAllByRole("button", { name: "Clear saved" });
    await user.click(clearButtons[2]);
    await user.click(screen.getByRole("button", { name: "Save & hot-switch" }));

    await waitFor(() => expect(patchBodies).toHaveLength(2));
    expect(patchBodies[1].clear_cdn_auth_key).toBe(true);
    expect("cdn_auth_key" in patchBodies[1]).toBe(false);
  });

  it("prompts for force confirmation when changing bucket while S3 objects exist", async () => {
    const patchBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/admin/storage/settings") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        patchBodies.push(body);
        return okJson({
          data: {
            ...SAMPLE_STORAGE_RESPONSE,
            settings: { ...SAMPLE_STORAGE_RESPONSE.settings, bucket: String(body.bucket) },
          },
        });
      }
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: {} });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <StorageSection />
      </QueryClientProvider>
    );

    const bucketInput = await screen.findByLabelText("Bucket");
    await user.clear(bucketInput);
    await user.type(bucketInput, "new-bucket-1250000000");
    await user.click(screen.getByRole("button", { name: "Save & hot-switch" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Confirm storage credential/bucket change")).toBeInTheDocument();
    expect(patchBodies).toHaveLength(0);

    await user.click(within(dialog).getByRole("button", { name: "Force save" }));
    await waitFor(() => expect(patchBodies).toHaveLength(1));
    expect(patchBodies[0].force).toBe(true);
    expect(patchBodies[0].bucket).toBe("new-bucket-1250000000");
  });

  it("hides Storage tab and blocks ?tab=storage for non-system-admin users", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: makeUser(false) });
      }
      if (url.includes("/api/v1/workspaces/ws-1")) {
        return okJson({ data: SAMPLE_WORKSPACE });
      }
      return okJson({ data: [] });
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/settings?tab=storage"]}>
            <Routes>
              <Route path="/w/:wsId/settings" element={<WorkspaceSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("General information")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Object storage" })).not.toBeInTheDocument();
    expect(
      fetchSpy.mock.calls.some(([u]) => String(u).includes("/api/v1/admin/storage"))
    ).toBe(false);
  });

  it("shows Storage tab and renders StorageSection for system admin users", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: makeUser(true) });
      }
      if (url.includes("/api/v1/workspaces/ws-1")) {
        return okJson({ data: SAMPLE_WORKSPACE });
      }
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: [] });
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/settings?tab=storage"]}>
            <Routes>
              <Route path="/w/:wsId/settings" element={<WorkspaceSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Object storage (COS / S3)")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Object storage" }).length).toBeGreaterThan(0);
  });

  it("does not trigger force modal on unrelated 400 errors mentioning 'force'", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/admin/storage/settings") && init?.method === "PATCH") {
        return okJson(
          { error: { code: "INVALID_INPUT", message: "invalid force_path_style" } },
          400
        );
      }
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: {} });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <StorageSection />
      </QueryClientProvider>
    );

    await user.click(await screen.findByRole("switch", { name: "Force path-style addressing" }));
    await user.click(screen.getByRole("button", { name: "Save & hot-switch" }));

    expect(await screen.findByText("invalid force_path_style")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("displays S3 avatars usage, submits moderation settings, and runs test-moderation probe", async () => {
    const testModerationBodies: Array<Record<string, unknown>> = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/admin/storage/test-moderation") && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>;
        testModerationBodies.push(body);
        return okJson({
          data: {
            ok: true,
            result: 0,
            label: "Normal",
            score: 0,
            latency_ms: 85,
          },
        });
      }
      if (url.includes("/api/v1/admin/storage/settings")) {
        return okJson({ data: SAMPLE_STORAGE_RESPONSE });
      }
      if (url.includes("/api/v1/admin/storage/migrate-local")) {
        return okJson({
          data: { status: "idle", total: 0, migrated: 0, skipped: 0, failed: 0 },
        });
      }
      return okJson({ data: {} });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <StorageSection />
      </QueryClientProvider>
    );

    expect(await screen.findByText("S3 avatars")).toBeInTheDocument();
    expect(screen.getByText("4")).toBeInTheDocument();

    const bizInput = screen.getByLabelText("Biz type (optional)");
    expect(bizInput).toHaveValue("my-policy");

    await user.click(screen.getByRole("button", { name: "Test moderation" }));
    await waitFor(() => expect(testModerationBodies).toHaveLength(1));
    expect(testModerationBodies[0].moderation_enabled).toBe(true);
    expect(testModerationBodies[0].moderation_biz_type).toBe("my-policy");
    expect(testModerationBodies[0].moderation_block_suspect).toBe(true);
    expect(testModerationBodies[0].moderation_fail_open).toBe(false);
    expect(testModerationBodies[0].moderation_timeout_sec).toBe(5);
    expect(await screen.findByText("Moderation reachable (85 ms)")).toBeInTheDocument();
    expect(screen.getByText(/Label: Normal/)).toBeInTheDocument();

    // Switching provider to generic s3 disables moderation toggle & test button
    await user.selectOptions(screen.getByLabelText("Provider"), "s3");
    expect(
      screen.getByRole("switch", {
        name: "Enable image moderation for avatars and image attachments",
      })
    ).toBeDisabled();
    expect(screen.getByRole("button", { name: "Test moderation" })).toBeDisabled();
  });
});
