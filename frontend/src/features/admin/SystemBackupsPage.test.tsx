import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import { SystemBackupsPage } from "./SystemBackupsPage";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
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

const BACKUP_ROW = {
  id: "bk-1",
  filename: "infoflow-20270102.tar.gz",
  trigger_type: "manual",
  status: "completed",
  size_bytes: 4096,
  checksum_sha256: "abc123def456",
  schema_version: "0023",
  db_node: "primary",
  include_uploads: true,
  upload_count: 2,
  table_counts: {},
  note: "Pre-release snapshot",
  started_at: "2027-01-02T03:00:00Z",
  on_disk: true,
};

describe("SystemBackupsPage", () => {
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
      return okJson([]);
    });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemBackupsPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("System administrator access required")).toBeInTheDocument();
  });

  it("lists backups, creates a backup, and verifies SHA-256", async () => {
    let created = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({ name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false });
      }
      if (url.includes("/api/v1/auth/me")) return okJson(ADMIN_USER);
      if (url.endsWith("/api/v1/admin/backups/bk-1/verify") && init?.method === "POST") {
        return okJson({
          archive_path: "/backups/infoflow-20270102.tar.gz",
          valid: true,
          tables_checked: 20,
          uploads_checked: 2,
          archive_sha256: "deadbeef1234",
        });
      }
      if (url.endsWith("/api/v1/admin/backups") && init?.method === "POST") {
        created = true;
        return okJson(BACKUP_ROW, 201);
      }
      if (url.endsWith("/api/v1/admin/backups")) {
        return okJson([BACKUP_ROW]);
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter>
            <SystemBackupsPage />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("infoflow-20270102.tar.gz")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Verify" }));
    expect(await screen.findByText(/SHA-256: deadbeef1234/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create backup" }));
    await user.type(screen.getByLabelText("Note"), "Before upgrade");
    await user.click(screen.getByRole("button", { name: "Start backup" }));
    expect(created).toBe(true);
  });
});
