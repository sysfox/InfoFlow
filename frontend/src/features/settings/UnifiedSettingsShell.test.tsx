import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { AuthProvider } from "../../hooks/useAuth";
import type { Project, User, Workspace } from "../../types/api";
import type { ProjectDetail } from "./constants";
import { WorkspaceSettingsPage } from "./WorkspaceSettingsPage";
import { ProjectSettingsPage } from "./ProjectSettingsPage";
import { isValidWorkspaceTab } from "./settingsNavConfig";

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

function makeUser(isSystemAdmin: boolean): User {
  return {
    id: "u-1",
    email: "owner@example.com",
    name: "Owner",
    avatar_color: "#3f76ff",
    avatar_url: "",
    is_active: true,
    is_system_admin: isSystemAdmin,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

function makeWorkspace(role: Workspace["role"] = "owner"): Workspace {
  return {
    id: "ws-1",
    name: "Core Team",
    slug: "core-team",
    description: "",
    owner_id: "u-1",
    role,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

const SAMPLE_PROJECTS: Project[] = [
  {
    id: "p-1",
    workspace_id: "ws-1",
    name: "Platform",
    identifier: "PLT",
    description: "",
    icon: "rocket",
    is_private: false,
    is_archived: false,
    issue_counter: 12,
    created_by: "u-1",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    role: "admin",
  },
  {
    id: "p-2",
    workspace_id: "ws-1",
    name: "Firmware",
    identifier: "FW",
    description: "",
    icon: "cpu",
    is_private: true,
    is_archived: false,
    issue_counter: 5,
    created_by: "u-1",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    role: "admin",
  },
];

const SAMPLE_PROJECT_DETAIL: ProjectDetail = {
  ...SAMPLE_PROJECTS[0],
  states: [],
  labels: [],
  access: {
    workspace_role: "owner",
    project_role: "admin",
    is_private: false,
    can_read: true,
    can_write: true,
    can_admin: true,
    can_delete_project: true,
  },
};

function mockApi(options: { role?: Workspace["role"]; isSystemAdmin?: boolean }) {
  const role = options.role ?? "owner";
  const isSystemAdmin = options.isSystemAdmin ?? false;
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url.includes("/api/v1/system/status")) {
      return okJson({
        data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
      });
    }
    if (url.includes("/api/v1/auth/me")) {
      return okJson({ data: makeUser(isSystemAdmin) });
    }
    if (url.includes("/api/v1/workspaces/ws-1/projects/p-1")) {
      return okJson({ data: SAMPLE_PROJECT_DETAIL });
    }
    if (url.includes("/api/v1/workspaces/ws-1/projects/p-2")) {
      return okJson({ data: { ...SAMPLE_PROJECT_DETAIL, ...SAMPLE_PROJECTS[1] } });
    }
    if (url.includes("/api/v1/workspaces/ws-1/projects")) {
      return okJson({ data: SAMPLE_PROJECTS });
    }
    if (url.includes("/api/v1/workspaces/ws-1")) {
      return okJson({ data: makeWorkspace(role) });
    }
    return okJson({ data: [] });
  });
}

describe("UnifiedSettingsShell", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("shows Workspace, Account, Operations, and System groups for owner system admin", async () => {
    mockApi({ role: "owner", isSystemAdmin: true });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/settings"]}>
            <Routes>
              <Route path="/w/:wsId/settings" element={<WorkspaceSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const nav = await screen.findByRole("navigation");
    expect(within(nav).getByText("Workspace")).toBeInTheDocument();
    expect(within(nav).getByText("Account")).toBeInTheDocument();
    expect(within(nav).getByText("Operations")).toBeInTheDocument();
    expect(within(nav).getByText("System")).toBeInTheDocument();

    expect(within(nav).getByRole("button", { name: "Projects" })).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: "Automations" })).toHaveAttribute(
      "href",
      "/w/ws-1/automations"
    );
    expect(within(nav).getByRole("link", { name: "Releases & OTA" })).toHaveAttribute(
      "href",
      "/w/ws-1/nodes?tab=releases"
    );
    expect(within(nav).getByRole("button", { name: "Object storage" })).toBeInTheDocument();
  });

  it("hides System group for non-system-admin owner and hides Operations/Invites for guest", async () => {
    mockApi({ role: "guest", isSystemAdmin: false });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/settings?tab=invites"]}>
            <Routes>
              <Route path="/w/:wsId/settings" element={<WorkspaceSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const nav = await screen.findByRole("navigation");
    expect(within(nav).queryByText("Operations")).not.toBeInTheDocument();
    expect(within(nav).queryByText("System")).not.toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Invites" })).not.toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Projects" })).not.toBeInTheDocument();
    // Guest defaults to profile when requesting forbidden tab
    expect(await screen.findByRole("heading", { name: "Account settings" })).toBeInTheDocument();
  });

  it("renders Projects directory with quick links into project settings tabs", async () => {
    mockApi({ role: "owner", isSystemAdmin: false });

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/settings?tab=projects"]}>
            <Routes>
              <Route path="/w/:wsId/settings" element={<WorkspaceSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Projects (2)")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Platform" })).toHaveAttribute(
      "href",
      "/w/ws-1/projects/p-1/settings"
    );
    expect(screen.getByRole("link", { name: "Firmware" })).toHaveAttribute(
      "href",
      "/w/ws-1/projects/p-2/settings"
    );
  });

  it("keeps unified sidebar and project switcher inside ProjectSettingsPage", async () => {
    mockApi({ role: "owner", isSystemAdmin: true });
    const user = userEvent.setup();

    render(
      <QueryClientProvider client={makeQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/projects/p-1/settings"]}>
            <Routes>
              <Route path="/w/:wsId/projects/:projId/settings" element={<ProjectSettingsPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const nav = await screen.findByRole("navigation");
    expect(within(nav).getByText("Workspace")).toBeInTheDocument();
    expect(within(nav).getByText("Project")).toBeInTheDocument();
    expect(within(nav).getByText("Operations")).toBeInTheDocument();
    expect(within(nav).getByText("System")).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: "Members" })).toHaveAttribute(
      "href",
      "/w/ws-1/settings?tab=members"
    );

    const switcher = within(nav).getByLabelText("Switch project");
    await user.selectOptions(switcher, "p-2");
    expect(await screen.findByRole("heading", { name: "Firmware settings" })).toBeInTheDocument();
  });

  it("validates workspace tab keys cleanly", () => {
    expect(isValidWorkspaceTab("projects")).toBe(true);
    expect(isValidWorkspaceTab("storage")).toBe(true);
    expect(isValidWorkspaceTab("ai")).toBe(true);
    expect(isValidWorkspaceTab("nonexistent")).toBe(false);
    expect(isValidWorkspaceTab(null)).toBe(false);
  });
});
