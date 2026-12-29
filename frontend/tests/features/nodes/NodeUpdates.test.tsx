import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "../../../src/hooks/useAuth";
import { NodesPage } from "../../../src/features/nodes/NodesPage";
import { NodeDetailPage } from "../../../src/features/nodes/NodeDetailPage";
import type {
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

const OUTDATED_NODE: ManagedNode = {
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
  agent_version: "0.2.0",
  available_version: "0.3.0",
  latest_metrics: null,
  net_total_in: 1024,
  net_total_out: 2048,
  last_seen_at: "2026-06-01T00:00:00Z",
  enrolled_at: "2026-01-01T00:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
};

const SUMMARY: FleetSummary = {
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
  outdated_nodes: 1,
  latest_agent_version: "0.3.0",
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
    release_notes: "new release",
    is_latest: true,
    created_at: "2026-06-01T00:00:00Z",
  },
];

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

describe("Sub-node one-click update UX", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("shows outdated banner & per-node Update button in FleetTab and displays structured batch update results", async () => {
    const batchBodies: unknown[] = [];
    const singleBodies: unknown[] = [];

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
              { node_id: "node-1", name: "edge-hk-01", status: "dispatched", version: "0.3.0" },
            ],
          },
          202
        );
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-1/update" && method === "POST") {
        singleBodies.push(init?.body ? JSON.parse(String(init.body)) : null);
        return okJson(
          {
            data: {
              node_id: "node-1",
              release_id: "rel-030",
              version: "0.3.0",
              status: "dispatched",
              synced_version: "0.3.0",
            },
          },
          202
        );
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [OUTDATED_NODE],
          summary: SUMMARY,
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const user = userEvent.setup();
    renderRoute("/w/ws-1/nodes");

    expect(await screen.findByText("1 online node(s) can be updated to v0.3.0")).toBeInTheDocument();
    expect(screen.getByText("Update to v0.3.0")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Update All (1)" }));

    await waitFor(() => {
      expect(batchBodies).toEqual([{ sync_if_needed: true }]);
    });
    expect(await screen.findByText(/1 dispatched, 0 up to date/)).toBeInTheDocument();

    // Per-card one-click update button also triggers auto-sync update
    await user.click(screen.getByRole("button", { name: "Update" }));
    await waitFor(() => {
      expect(singleBodies).toEqual([{ sync_if_needed: true }]);
    });
    expect(await screen.findByText("Synced v0.3.0 and dispatched update to agent.")).toBeInTheDocument();
  });

  it("supports one-click Update All and Push This Version in ReleasesTab", async () => {
    const batchBodies: unknown[] = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: ADMIN_USER });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/releases/ota") {
        return okJson({
          data: {
            server_version: "0.3.0",
            settings: {
              update_base_url: "",
              effective_base_url: "https://github.com/sysfox/InfoFlow/releases/latest/download",
              auto_check_enabled: true,
              check_interval_minutes: 360,
              auto_sync_releases: true,
              auto_update_nodes: false,
            },
          },
        });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/releases") {
        return okJson({ data: RELEASES, meta: { total: RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/update/batch" && method === "POST") {
        batchBodies.push(init?.body ? JSON.parse(String(init.body)) : null);
        return okJson(
          {
            data: [
              { node_id: "node-1", name: "edge-hk-01", status: "dispatched", version: "0.3.0" },
            ],
          },
          202
        );
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [OUTDATED_NODE],
          summary: SUMMARY,
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });

    const user = userEvent.setup();
    renderRoute("/w/ws-1/nodes");

    await user.click(await screen.findByRole("button", { name: "Releases" }));
    expect(await screen.findByText("One-Click Sub-Node Updates")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Update All Online Nodes" }));
    await waitFor(() => {
      expect(batchBodies[0]).toEqual({ sync_if_needed: true });
    });

    await user.click(screen.getByRole("button", { name: "Push This Version" }));
    await waitFor(() => {
      expect(batchBodies[1]).toEqual({ release_id: "rel-030" });
    });
  });

  it("shows target version button and live update progress banner on NodeDetailPage", async () => {
    const nodeInProgress: ManagedNode = {
      ...OUTDATED_NODE,
      update_status: {
        target_version: "0.3.0",
        stage: "downloading",
        message: "downloading 0.3.0",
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

    renderRoute("/w/ws-1/nodes/node-1");

    expect(await screen.findByText("Agent Update Progress (v0.3.0) · Downloading")).toBeInTheDocument();
    const btn = screen.getByRole("button", { name: /Updating: Downloading/ });
    expect(btn).toBeDisabled();
  });
});
