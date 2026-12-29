import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "../../../src/hooks/useAuth";
import { NodesPage } from "../../../src/features/nodes/NodesPage";
import { NodeDetailPage } from "../../../src/features/nodes/NodeDetailPage";
import type {
  AgentOTAStatus,
  FleetSummary,
  ManagedNode,
  NodeRelease,
  SystemStatus,
  User,
  Workspace,
} from "../../../src/types/api";

const SYSTEM_STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: false,
  ui_embedded: true,
};

const ADMIN_USER: User = {
  id: "u-admin",
  email: "admin@example.com",
  name: "Admin",
  avatar_color: "#3b82f6",
  is_active: true,
  is_system_admin: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const WORKSPACE: Workspace = {
  id: "ws-1",
  name: "Infra",
  slug: "infra",
  description: "",
  owner_id: "u-admin",
  role: "owner",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const BASE_NODE: ManagedNode = {
  id: "node-1",
  workspace_id: "ws-1",
  name: "edge-hk-01",
  node_group: "edge",
  tags: [],
  note: "",
  machine_id: "mid-1",
  status: "online",
  connected: true,
  auto_update: true,
  allow_remote_exec: true,
  allow_terminal: true,
  allow_file_manage: true,
  hostname: "edge-hk-01.internal",
  os_name: "Ubuntu",
  os_version: "24.04",
  kernel_version: "6.8.0",
  arch: "amd64",
  platform: "linux",
  virtualization: "kvm",
  cpu_model: "AMD EPYC",
  cpu_cores: 4,
  mem_total_bytes: 8 * 1024 * 1024 * 1024,
  swap_total_bytes: 0,
  disk_total_bytes: 100 * 1024 * 1024 * 1024,
  ip_addresses: ["10.0.0.10"],
  public_ip: "203.0.113.10",
  agent_version: "0.3.0",
  latest_metrics: null,
  net_total_in: 1024,
  net_total_out: 2048,
  last_seen_at: "2026-06-01T00:00:00Z",
  enrolled_at: "2026-01-01T00:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
};

const OUTDATED_NODE: ManagedNode = {
  ...BASE_NODE,
  agent_version: "0.2.0",
  available_version: "0.3.1",
};

const BASE_SUMMARY: FleetSummary = {
  total_nodes: 1,
  online_nodes: 1,
  offline_nodes: 0,
  revoked_nodes: 0,
  total_cpu_cores: 4,
  avg_cpu_percent: 10,
  avg_mem_percent: 20,
  total_net_in_speed: 0,
  total_net_out_speed: 0,
  total_net_in: 1024,
  total_net_out: 2048,
  firing_alerts: 0,
  outdated_nodes: 0,
  latest_agent_version: "0.3.0",
  server_version: "0.3.1",
};

const RELEASES: NodeRelease[] = [
  {
    id: "rel-030",
    version: "0.3.0",
    os: "linux",
    arch: "amd64",
    filename: "infoflow-agent-0.3.0-linux-amd64",
    sha256: "abcdef1234567890abcdef1234567890",
    signature: "sig-030",
    size_bytes: 6 * 1024 * 1024,
    release_notes: "cached release",
    is_latest: true,
    created_at: "2026-06-01T00:00:00Z",
  },
];

const BASE_OTA_SETTINGS = {
  update_base_url: "",
  effective_base_url: "https://github.com/sysfox/InfoFlow/releases/latest/download",
  auto_check_enabled: true,
  check_interval_minutes: 360,
  auto_sync_releases: true,
  auto_update_nodes: false,
};

function okJson(payload: unknown, status = 200) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderRoute(initialPath: string) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <MemoryRouter initialEntries={[initialPath]}>
          <Routes>
            <Route path="/w/:wsId/nodes" element={<NodesPage />} />
            <Route path="/w/:wsId/nodes/:nodeId" element={<NodeDetailPage />} />
          </Routes>
        </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>
  );
}

describe("Compressed & truthful sub-node update UX", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("compresses FleetTab to a single update button and displays structured batch results", async () => {
    const batchBodies: unknown[] = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/update/batch" && method === "POST") {
        batchBodies.push(init?.body ? JSON.parse(String(init.body)) : null);
        return okJson(
          {
            data: [
              { node_id: "node-1", name: "edge-hk-01", status: "dispatched", version: "0.3.1" },
            ],
          },
          202
        );
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [OUTDATED_NODE],
          summary: { ...BASE_SUMMARY, outdated_nodes: 1, latest_agent_version: "0.3.1", remote_agent_version: "0.3.1" },
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const user = userEvent.setup();
    renderRoute("/w/ws-1/nodes");

    expect(await screen.findByText("1 online node(s) can be updated to v0.3.1")).toBeInTheDocument();
    expect(screen.getByText("Update to v0.3.1")).toBeInTheDocument();

    // Only ONE update button in FleetTab: no Check Updates, no per-card Update button.
    expect(screen.getByRole("button", { name: "Update Nodes (1)" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Check Updates" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Update Nodes (1)" }));

    await waitFor(() => {
      expect(batchBodies).toEqual([{ sync_if_needed: true }]);
    });
    expect(await screen.findByText("1 dispatched")).toBeInTheDocument();
    expect(screen.getByText("Dispatched")).toBeInTheDocument();
  });

  it("never claims 'up to date' when remote has never been checked or remote check fails", async () => {
    // 1. Unchecked remote -> must say Not checked yet, NOT up to date.
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [BASE_NODE],
          summary: BASE_SUMMARY,
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const viewUnchecked = renderRoute("/w/ws-1/nodes");
    expect(await screen.findByText("1 online node(s) · Not checked yet")).toBeInTheDocument();
    expect(screen.queryByText(/up to date/i)).not.toBeInTheDocument();
    viewUnchecked.unmount();

    // 2. Failed remote check + batch returning error -> renders alert, NEVER lies "up to date".
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/releases/ota") {
        const ota: AgentOTAStatus = {
          server_version: "0.3.1",
          settings: BASE_OTA_SETTINGS,
          remote_manifest: null,
          last_checked_at: "2026-06-01T00:05:00Z",
          last_check_error: "remote update check failed: HTTP 502",
        };
        return okJson({ data: ota });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/releases") {
        return okJson({ data: RELEASES, meta: { total: RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/update/batch" && method === "POST") {
        return okJson(
          {
            data: [
              {
                node_id: "node-1",
                name: "edge-hk-01",
                status: "error",
                version: "0.3.0",
                error: "remote update check failed: HTTP 502",
              },
            ],
          },
          202
        );
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [BASE_NODE],
          summary: {
            ...BASE_SUMMARY,
            ota_last_checked_at: "2026-06-01T00:05:00Z",
            ota_check_failed: true,
          },
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const user = userEvent.setup();
    renderRoute("/w/ws-1/nodes?tab=releases");

    expect(await screen.findByText("Check failed")).toBeInTheDocument();
    expect(await screen.findByText("remote update check failed: HTTP 502")).toBeInTheDocument();
    expect(screen.queryByText(/up to date/i)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Check & Update" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("1 failed");
    expect(alert).toHaveTextContent("remote update check failed: HTTP 502");
  });

  it("compresses ReleasesTab to 1 update button and flags remote version lagging behind server version", async () => {
    const batchBodies: unknown[] = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/releases/ota") {
        const ota: AgentOTAStatus = {
          server_version: "0.3.1",
          settings: BASE_OTA_SETTINGS,
          last_checked_at: "2026-06-01T00:05:00Z",
          remote_manifest: {
            version: "0.3.0",
            tag: "v0.3.0",
            releaseDate: "2026-06-01",
            minAgentVersion: "0.1.0",
            minServerVersion: "0.1.0",
            releaseNotes: "",
            assets: {},
          },
        };
        return okJson({ data: ota });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/releases") {
        return okJson({ data: RELEASES, meta: { total: RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/update/batch" && method === "POST") {
        batchBodies.push(init?.body ? JSON.parse(String(init.body)) : null);
        return okJson(
          {
            data: [{ node_id: "node-1", name: "edge-hk-01", status: "up_to_date", version: "0.3.0" }],
          },
          202
        );
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [BASE_NODE],
          summary: {
            ...BASE_SUMMARY,
            remote_agent_version: "0.3.0",
            ota_last_checked_at: "2026-06-01T00:05:00Z",
          },
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const user = userEvent.setup();
    renderRoute("/w/ws-1/nodes?tab=releases");

    expect(await screen.findByText("One-Click Sub-Node Updates")).toBeInTheDocument();
    expect(screen.getByText("Remote v0.3.0 · Server v0.3.1")).toBeInTheDocument();

    // Redundant buttons must be gone.
    expect(screen.queryByRole("button", { name: "Check Updates" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cache Packages Only" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Push This Version" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Check & Update" }));
    await waitFor(() => {
      expect(batchBodies).toEqual([{ sync_if_needed: true }]);
    });
  });

  it("shows single header update button and live progress bar on NodeDetailPage without duplicate retry button", async () => {
    const nodeInProgress: ManagedNode = {
      ...OUTDATED_NODE,
      update_status: {
        target_version: "0.3.1",
        stage: "downloading",
        message: "downloading 0.3.1",
        updated_at: "2026-06-01T00:00:00Z",
      },
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/node-1") return okJson({ data: nodeInProgress });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-1/metrics")) return okJson({ data: [] });
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const view = renderRoute("/w/ws-1/nodes/node-1");
    expect(await screen.findByText("Agent Update Progress (v0.3.1) · Downloading")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Updating: Downloading/ })).toBeDisabled();
    expect(screen.getByRole("progressbar")).toBeInTheDocument();
    view.unmount();

    // Failed state: only ONE Retry button (in header, NOT duplicated in banner)
    const nodeFailed: ManagedNode = {
      ...BASE_NODE,
      update_status: {
        target_version: "0.3.1",
        stage: "failed",
        message: "checksum mismatch",
        updated_at: "2026-06-01T00:00:00Z",
      },
    };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/node-1") return okJson({ data: nodeFailed });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-1/metrics")) return okJson({ data: [] });
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    renderRoute("/w/ws-1/nodes/node-1");
    expect(await screen.findByText("checksum mismatch")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Retry" })).toHaveLength(1);
  });
});
