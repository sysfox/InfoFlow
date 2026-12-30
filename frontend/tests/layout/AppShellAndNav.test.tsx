import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import i18n, { LANGUAGE_STORAGE_KEY } from "../../src/i18n";
import { AuthProvider } from "../../src/hooks/useAuth";
import { AppShell } from "../../src/components/layout/AppShell";
import { WorkspaceOverviewPage } from "../../src/features/workspace";
import { CommandPalette } from "../../src/features/search";
import { NodesPage } from "../../src/features/nodes";
import { PrintersPage } from "../../src/features/printers";
import type { Project, SystemStatus, User, Workspace, WorkspaceRole } from "../../src/types/api";

const SYSTEM_STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: false,
  ui_embedded: true,
};

const SAMPLE_USER: User = {
  id: "u-1",
  email: "alice@example.com",
  name: "Alice",
  avatar_color: "#3b82f6",
  is_active: true,
  is_system_admin: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function makeWorkspace(role: WorkspaceRole = "owner"): Workspace {
  return {
    id: "ws-1",
    name: "Acme Lab",
    slug: "acme-lab",
    description: "Main workspace",
    owner_id: "u-1",
    role,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const SAMPLE_PROJECT: Project = {
  id: "p-1",
  workspace_id: "ws-1",
  name: "Core Platform",
  identifier: "CORE",
  description: "Backend & UI platform",
  icon: "rocket",
  is_private: false,
  is_archived: false,
  issue_counter: 12,
  created_by: "u-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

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

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="location-probe">{loc.pathname + loc.search}</div>;
}

function mockWorkspaceApi({
  role = "owner",
  projects = [SAMPLE_PROJECT],
}: {
  role?: WorkspaceRole;
  projects?: Project[];
} = {}) {
  const ws = makeWorkspace(role);
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    const parsed = new URL(url, "http://localhost");
    const path = parsed.pathname;

    if (path === "/api/v1/system/status") return okJson({ data: SYSTEM_STATUS });
    if (path === "/api/v1/auth/me") return okJson({ data: SAMPLE_USER });
    if (path === "/api/v1/workspaces") return okJson({ data: [ws], meta: { total: 1, limit: 50, offset: 0 } });
    if (path === "/api/v1/workspaces/ws-1") return okJson({ data: ws });
    if (path === "/api/v1/workspaces/ws-1/projects") {
      return okJson({ data: projects, meta: { total: projects.length, limit: 50, offset: 0 } });
    }
    if (path === "/api/v1/workspaces/ws-1/pages") {
      return okJson({
        data: [
          {
            id: "pg-1",
            workspace_id: "ws-1",
            project_id: null,
            parent_id: null,
            title: "Runbook",
            content: "",
            is_locked: false,
            author_id: "u-1",
            updated_by: "u-1",
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          },
        ],
        meta: { total: 1, limit: 50, offset: 0 },
      });
    }
    if (path === "/api/v1/workspaces/ws-1/nodes") {
      return okJson({
        data: [],
        summary: {
          total_nodes: 4,
          online_nodes: 3,
          offline_nodes: 1,
          revoked_nodes: 0,
          total_cpu_cores: 16,
          avg_cpu_percent: 10,
          avg_mem_percent: 40,
          total_net_in_speed: 0,
          total_net_out_speed: 0,
          total_net_in: 0,
          total_net_out: 0,
          firing_alerts: 2,
        },
        meta: { total: 0, limit: 50, offset: 0 },
      });
    }
    if (path === "/api/v1/workspaces/ws-1/printers") {
      return okJson({
        data: [],
        summary: {
          total_printers: 2,
          flashforge_count: 1,
          bambulab_count: 1,
          printing_count: 1,
          paused_count: 0,
          error_count: 0,
          online_node_count: 1,
        },
        meta: { total: 0, limit: 50, offset: 0 },
      });
    }
    if (path === "/api/v1/workspaces/ws-1/nodes/auth-codes") {
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    }
    if (path === "/api/v1/workspaces/ws-1/nodes/releases") {
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    }
    if (path === "/api/v1/workspaces/ws-1/nodes/releases/ota") {
      return okJson({ data: { settings: {}, remote_manifest: null } });
    }
    return okJson({ data: [] });
  });
}

describe("AppShell, WorkspaceOverviewPage, CommandPalette & URL-synced tabs", () => {
  beforeEach(async () => {
    localStorage.clear();
    await i18n.changeLanguage("en");
    Element.prototype.scrollIntoView = vi.fn();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("groups sidebar into Workspace, Projects, and Infrastructure domains and separates project navigation from chevron toggle", async () => {
    mockWorkspaceApi({ role: "owner" });
    const user = userEvent.setup();

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <Routes>
              <Route path="/w/:wsId" element={<AppShell />}>
                <Route index element={<LocationProbe />} />
                <Route path="projects/:projId/issues" element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const sidebar = await screen.findByRole("complementary");
    const wsGroup = within(sidebar).getByText("Workspace").parentElement!;
    const infraGroup = within(sidebar).getByText("Infrastructure").parentElement!;
    expect(within(sidebar).getByText("Projects")).toBeInTheDocument();
    expect(within(wsGroup).getByRole("link", { name: "3D Slicer" })).toBeInTheDocument();
    expect(within(infraGroup).queryByRole("link", { name: "3D Slicer" })).not.toBeInTheDocument();
    expect(within(infraGroup).getByRole("link", { name: "Nodes" })).toBeInTheDocument();
    expect(within(infraGroup).getByRole("link", { name: "3D Printers" })).toBeInTheDocument();
    expect(within(sidebar).getByRole("link", { name: "Settings" })).toBeInTheDocument();

    // Toggle chevron independently without navigating away from /w/ws-1
    const chevron = await within(sidebar).findByRole("button", {
      name: "Toggle Core Platform sections",
    });
    expect(chevron).toHaveAttribute("aria-expanded", "false");
    await user.click(chevron);
    expect(chevron).toHaveAttribute("aria-expanded", "true");
    expect(within(sidebar).getByRole("link", { name: "Cycles" })).toBeInTheDocument();
    expect(screen.getByTestId("location-probe")).toHaveTextContent("/w/ws-1");

    // Clicking the project link navigates directly to issues
    await user.click(within(sidebar).getByRole("link", { name: "Core Platform" }));
    expect(await screen.findByTestId("location-probe")).toHaveTextContent(
      "/w/ws-1/projects/p-1/issues"
    );
  });

  it("toggles sidebar collapse from the top header and Ctrl+B while keeping project context nav visible", async () => {
    mockWorkspaceApi({ role: "owner" });
    const user = userEvent.setup();

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/projects/p-1/issues"]}>
            <Routes>
              <Route path="/w/:wsId" element={<AppShell />}>
                <Route path="projects/:projId/issues" element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const collapseBtn = await screen.findByRole("button", { name: "Collapse sidebar" });
    await user.click(collapseBtn);
    expect(localStorage.getItem("infoflow-sidebar-collapsed")).toBe("1");
    expect(screen.getByRole("button", { name: "Expand sidebar" })).toBeInTheDocument();

    // Inline project context nav remains in the header even when sidebar is collapsed
    const projectNav = screen.getByRole("navigation", { name: "Project navigation" });
    expect(projectNav).toHaveClass("justify-start", "overflow-x-auto");
    expect(projectNav.className).not.toContain("justify-center");
    const issuesNavLink = within(projectNav).getByRole("link", { name: "Issues" });
    expect(issuesNavLink).toHaveAttribute("aria-current", "page");
    expect(issuesNavLink).toHaveClass("shrink-0", "whitespace-nowrap");
    expect(within(projectNav).getByRole("link", { name: "Cycles" })).toBeInTheDocument();
    expect(within(projectNav).getByRole("link", { name: "Modules" })).toBeInTheDocument();
    expect(within(projectNav).getByRole("link", { name: "Pages" })).toBeInTheDocument();
    expect(within(projectNav).getByRole("link", { name: "Settings" })).toBeInTheDocument();

    // Ctrl+B expands sidebar back
    fireEvent.keyDown(window, { key: "b", ctrlKey: true });
    expect(localStorage.getItem("infoflow-sidebar-collapsed")).toBe("0");
    expect(screen.getByRole("button", { name: "Collapse sidebar" })).toBeInTheDocument();
  });

  it("exposes direct account links and inline theme & language controls in the Account popover", async () => {
    mockWorkspaceApi({ role: "owner" });
    const user = userEvent.setup();

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <Routes>
              <Route path="/w/:wsId" element={<AppShell />}>
                <Route index element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const userMenuBtn = await screen.findByRole("button", { name: "User menu" });
    await user.click(userMenuBtn);

    expect(screen.getByRole("link", { name: "Profile & security" })).toHaveAttribute(
      "href",
      "/w/ws-1/settings?tab=profile"
    );
    expect(screen.getByRole("link", { name: "API tokens" })).toHaveAttribute(
      "href",
      "/w/ws-1/settings?tab=tokens"
    );
    expect(screen.getByRole("link", { name: "Appearance" })).toHaveAttribute(
      "href",
      "/w/ws-1/settings?tab=appearance"
    );

    await user.click(screen.getByRole("button", { name: "Switch to Dark" }));
    expect(localStorage.getItem("infoflow-theme")).toBe("dark");

    await user.click(screen.getByRole("button", { name: "Switch language to 简体中文" }));
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe("zh-CN");
    expect(document.documentElement.lang).toBe("zh-CN");

    // Pressing Escape closes the user menu and restores focus to the trigger button
    await user.keyboard("{Escape}");
    expect(userMenuBtn).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("link", { name: "API tokens" })).not.toBeInTheDocument();
    expect(userMenuBtn).toHaveFocus();
  });

  it("renders WorkspaceOverviewPage pulse strip, project quick links, and empty-state create button", async () => {
    mockWorkspaceApi({ role: "owner" });

    const qc = createQueryClient();
    const { unmount } = render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <Routes>
              <Route path="/w/:wsId" element={<WorkspaceOverviewPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByRole("heading", { name: "Acme Lab" })).toBeInTheDocument();
    expect(await screen.findByText("3 / 4")).toBeInTheDocument();
    expect(screen.getByText("2 alerts")).toBeInTheDocument();
    expect(screen.getByText("1 printing")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Core Platform/ })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Cycles" })).toHaveAttribute(
      "href",
      "/w/ws-1/projects/p-1/cycles"
    );
    const settingsLinks = screen.getAllByRole("link", { name: "Settings" });
    const cardSettingsLink = settingsLinks.find(
      (el) => el.getAttribute("href") === "/w/ws-1/projects/p-1/settings"
    );
    expect(cardSettingsLink).toBeDefined();
    expect(cardSettingsLink).toHaveClass("shrink-0");
    expect(cardSettingsLink!.parentElement).toHaveClass("justify-between");
    expect(screen.getByRole("link", { name: "Cycles" }).parentElement).toHaveClass("flex-wrap");
    unmount();

    // Empty projects state shows Create project CTA
    vi.restoreAllMocks();
    mockWorkspaceApi({ role: "owner", projects: [] });
    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <Routes>
              <Route path="/w/:wsId" element={<WorkspaceOverviewPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("No projects in this workspace")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create project" })).toBeInTheDocument();
  });

  it("includes nodes, printers, overview, and settings tabs in CommandPalette and hides workspace tools for guest", async () => {
    mockWorkspaceApi({ role: "owner" });

    const qc = createQueryClient();
    const { unmount } = render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <CommandPalette open={true} onClose={vi.fn()} workspaceId="ws-1" />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Workspace overview")).toBeInTheDocument();
    expect(await screen.findByText("Nodes")).toBeInTheDocument();
    expect(screen.getByText("3D Printers")).toBeInTheDocument();
    expect(screen.getByText("Workspace docs")).toBeInTheDocument();
    expect(screen.getByText("Workspace members")).toBeInTheDocument();
    expect(screen.getByText("Profile & security")).toBeInTheDocument();
    expect(screen.getByText("API tokens")).toBeInTheDocument();
    expect(screen.getByText("Appearance & language")).toBeInTheDocument();
    unmount();

    vi.restoreAllMocks();
    mockWorkspaceApi({ role: "guest" });
    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <CommandPalette open={true} onClose={vi.fn()} workspaceId="ws-1" />
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Workspace overview")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText("Nodes")).not.toBeInTheDocument();
    });
    expect(screen.queryByText("3D Printers")).not.toBeInTheDocument();
    expect(screen.queryByText("Workspace docs")).not.toBeInTheDocument();
  });

  it("syncs NodesPage and PrintersPage tabs with ?tab= search param", async () => {
    mockWorkspaceApi({ role: "owner" });
    const user = userEvent.setup();

    const nodesView = render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/nodes"]}>
            <Routes>
              <Route
                path="/w/:wsId/nodes"
                element={
                  <>
                    <LocationProbe />
                    <NodesPage />
                  </>
                }
              />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const releasesBtn = await screen.findByRole("button", { name: "Releases" });
    await user.click(releasesBtn);
    expect(screen.getByTestId("location-probe")).toHaveTextContent("/w/ws-1/nodes?tab=releases");
    expect(releasesBtn).toHaveAttribute("aria-current", "page");
    nodesView.unmount();

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/printers"]}>
            <Routes>
              <Route
                path="/w/:wsId/printers"
                element={
                  <>
                    <LocationProbe />
                    <PrintersPage />
                  </>
                }
              />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const cloudBtn = await screen.findByRole("button", { name: "Cloud Accounts" });
    await user.click(cloudBtn);
    expect(screen.getByTestId("location-probe")).toHaveTextContent("/w/ws-1/printers?tab=cloud");
    expect(cloudBtn).toHaveAttribute("aria-current", "page");
  });

  it("opens mobile navigation drawer always expanded even when desktop sidebar is collapsed and closes on Escape", async () => {
    localStorage.setItem("infoflow-sidebar-collapsed", "1");
    mockWorkspaceApi({ role: "owner" });
    const user = userEvent.setup();

    render(
      <QueryClientProvider client={createQueryClient()}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1"]}>
            <Routes>
              <Route path="/w/:wsId" element={<AppShell />}>
                <Route index element={<LocationProbe />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    const openBtn = await screen.findByRole("button", { name: "Open navigation" });
    await user.click(openBtn);

    const drawer = screen.getByRole("dialog", { name: "Navigation menu" });
    expect(within(drawer).getByText("Workspace")).toBeInTheDocument();
    expect(within(drawer).getByRole("link", { name: "Overview" })).toBeInTheDocument();

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Navigation menu" })).not.toBeInTheDocument();
  });
});
