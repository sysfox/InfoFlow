import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "../../hooks/useAuth";
import { NodesPage } from "./NodesPage";
import { NodeDetailPage } from "./NodeDetailPage";
import enNodes from "../../i18n/locales/en/nodes.json";
import zhNodes from "../../i18n/locales/zh-CN/nodes.json";
import type {
  FleetSummary,
  ManagedNode,
  NodeAuthCode,
  NodeRelease,
  NodeWorkspaceBinding,
  SystemStatus,
  User,
  Workspace,
} from "../../types/api";

const SYSTEM_STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: false,
  ui_embedded: true,
};

function makeUser(isSystemAdmin: boolean): User {
  return {
    id: isSystemAdmin ? "u-sysadmin" : "u-owner",
    email: isSystemAdmin ? "sysadmin@example.com" : "owner@example.com",
    name: isSystemAdmin ? "SysAdmin" : "Owner",
    avatar_color: "#3b82f6",
    is_active: true,
    is_system_admin: isSystemAdmin,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const WORKSPACE: Workspace = {
  id: "ws-1",
  name: "Lab Core",
  slug: "lab-core",
  description: "",
  owner_id: "u-owner",
  role: "owner",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const SECOND_WORKSPACE: Workspace = {
  id: "ws-2",
  name: "RL Research",
  slug: "rl-research",
  description: "",
  owner_id: "u-sysadmin",
  role: "owner",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const GATEWAY_NODE: ManagedNode = {
  id: "node-gw-1",
  workspace_id: "ws-1",
  name: "gw-edge-01",
  node_group: "edge",
  node_kind: "gateway",
  tags: [],
  note: "",
  machine_id: "mid-gw-1",
  status: "online",
  connected: true,
  auto_update: true,
  allow_remote_exec: true,
  allow_terminal: true,
  allow_file_manage: true,
  hostname: "gw-edge-01.local",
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
  agent_version: "0.3.1",
  latest_metrics: null,
  net_total_in: 1024,
  net_total_out: 2048,
  last_seen_at: "2026-06-01T00:00:00Z",
  enrolled_at: "2026-01-01T00:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
};

const COMPUTE_NODE: ManagedNode = {
  ...GATEWAY_NODE,
  id: "node-cp-1",
  name: "gpu-win-01",
  node_group: "gpu",
  node_kind: "compute",
  machine_id: "mid-cp-1",
  allow_remote_exec: false,
  allow_terminal: false,
  allow_file_manage: false,
  hostname: "gpu-win-01.local",
  os_name: "Windows 11",
  platform: "windows",
  cpu_cores: 16,
  mem_total_bytes: 64 * 1024 * 1024 * 1024,
  compute_config: {
    global_max_concurrency: 2,
    gc_retention_days: 30,
    gc_disk_high_watermark_pct: 85,
  },
  compute_capabilities: {
    os_family: "windows",
    has_desktop: true,
    gpus: [
      {
        index: 0,
        name: "NVIDIA RTX 4090",
        util_percent: 45,
        mem_used_mb: 8192,
        mem_total_mb: 24576,
        mem_percent: 33.3,
        temp_c: 62,
        power_w: 220,
      },
    ],
  },
};

const MIXED_SUMMARY: FleetSummary = {
  total_nodes: 2,
  online_nodes: 2,
  offline_nodes: 0,
  revoked_nodes: 0,
  total_cpu_cores: 20,
  avg_cpu_percent: 20,
  avg_mem_percent: 30,
  total_net_in_speed: 0,
  total_net_out_speed: 0,
  total_net_in: 2048,
  total_net_out: 4096,
  firing_alerts: 0,
};

const MIXED_RELEASES: NodeRelease[] = [
  {
    id: "rel-gw-linux",
    agent_kind: "gateway",
    version: "0.3.1",
    os: "linux",
    arch: "amd64",
    filename: "infoflow-agent-0.3.1-linux-amd64",
    sha256: "aaaa1111bbbb2222cccc3333dddd4444",
    signature: "sig-1",
    size_bytes: 5 * 1024 * 1024,
    release_notes: "",
    is_latest: true,
    created_at: "2026-06-01T00:00:00Z",
  },
  {
    id: "rel-cp-win",
    agent_kind: "compute",
    version: "0.3.1",
    os: "windows",
    arch: "amd64",
    filename: "infoflow-compute-agent-0.3.1-windows-amd64.exe",
    sha256: "eeee5555ffff6666aaaa7777bbbb8888",
    signature: "sig-2",
    size_bytes: 12 * 1024 * 1024,
    release_notes: "",
    is_latest: true,
    created_at: "2026-06-02T00:00:00Z",
  },
  {
    id: "rel-cp-linux",
    agent_kind: "compute",
    version: "0.3.0",
    os: "linux",
    arch: "arm64",
    filename: "infoflow-compute-agent-0.3.0-linux-arm64",
    sha256: "99990000888877776666555544443333",
    signature: "sig-3",
    size_bytes: 10 * 1024 * 1024,
    release_notes: "",
    is_latest: false,
    created_at: "2026-05-28T00:00:00Z",
  },
];

const SAMPLE_BINDINGS: NodeWorkspaceBinding[] = [
  {
    id: "bind-1",
    node_id: "node-cp-1",
    workspace_id: "ws-1",
    workspace_name: "Lab Core",
    workspace_slug: "lab-core",
    node_name: "gpu-win-01",
    display_name: "Lab RTX 4090",
    enabled: true,
    allow_mcp: true,
    allow_mcp_submit: true,
    max_concurrency: 1,
    storage_quota_gb: 200,
    isolate_storage: true,
    isolate_python: true,
    shared_data_dirs: [{ alias: "rl_datasets", path: "D:/datasets/rl" }],
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-01T00:00:00Z",
  },
];

function okJson(payload: unknown, status = 200) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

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

function renderNodesRoute(initialPath: string) {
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

describe("Nodes taxonomy, dual-platform install, releases & bindings", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("filters fleet cards using All / Gateway / Compute pills and renders type badges", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [GATEWAY_NODE, COMPUTE_NODE],
          summary: MIXED_SUMMARY,
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes");

    expect(await screen.findByText("gw-edge-01")).toBeInTheDocument();
    expect(screen.getByText("gpu-win-01")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");

    await user.click(screen.getByRole("button", { name: "Gateway" }));
    expect(screen.getByText("gw-edge-01")).toBeInTheDocument();
    expect(screen.queryByText("gpu-win-01")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Compute" }));
    expect(screen.queryByText("gw-edge-01")).not.toBeInTheDocument();
    expect(screen.getByText("gpu-win-01")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "All" }));
    expect(screen.getByText("gw-edge-01")).toBeInTheDocument();
    expect(screen.getByText("gpu-win-01")).toBeInTheDocument();
  });

  it("switches Auth Code creation modal between Linux gateway script and dual-platform compute guidance", async () => {
    const createPayloads: Array<Record<string, unknown>> = [];
    const existingCodes: NodeAuthCode[] = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/auth-codes" && method === "GET") {
        return okJson({ data: existingCodes, meta: { total: existingCodes.length, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: MIXED_RELEASES.filter((r) => r.agent_kind === "compute"), meta: { total: 2, limit: 50, offset: 0 } });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/auth-codes" && method === "POST") {
        const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        createPayloads.push(body);
        const kind = body.node_kind === "compute" ? "compute" : "gateway";
        const authCode: NodeAuthCode = {
          id: `ac-${createPayloads.length}`,
          workspace_id: "ws-1",
          label: String(body.label ?? "test"),
          code_prefix: "ifac_test123",
          node_group: String(body.node_group ?? "default"),
          node_kind: kind,
          max_uses: 1,
          used_count: 0,
          expires_at: "2029-01-01T00:00:00Z",
          created_at: "2026-06-01T00:00:00Z",
        };
        if (kind === "compute") {
          return okJson(
            {
              data: {
                auth_code: authCode,
                code: "ifac_compute_secret",
                install_cmd_guided: "curl -fsSL https://example.com/api/v1/agent/install-compute.sh | bash",
                install_cmd_headless:
                  "curl -fsSL https://example.com/api/v1/agent/install-compute.sh | INFOFLOW_AUTH_CODE='ifac_compute_secret' bash -s -- --master https://example.com --yes",
                install_cmd_linux:
                  "curl -fsSL https://example.com/api/v1/agent/install-compute.sh | INFOFLOW_AUTH_CODE='ifac_compute_secret' bash -s -- --master https://example.com --yes",
                install_cmd_windows:
                  "$env:INFOFLOW_AUTH_CODE='ifac_compute_secret'; $env:INFOFLOW_MASTER='https://example.com'; irm https://example.com/api/v1/agent/install-compute.ps1 | iex",
              },
            },
            201
          );
        }
        return okJson(
          {
            data: {
              auth_code: authCode,
              code: "ifac_gw_secret",
              install_cmd_guided: "curl -fsSL https://example.com/api/v1/agent/install.sh | sudo bash",
              install_cmd_headless:
                "curl -fsSL https://example.com/api/v1/agent/install.sh | sudo bash -s -- --master https://example.com --auth-code ifac_gw_secret --yes",
            },
          },
          201
        );
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=auth-codes");

    // 1. Default gateway creation shows Linux install.sh commands
    await user.type(await screen.findByLabelText("Label"), "edge-gw");
    await user.click(screen.getByRole("button", { name: "Generate Code" }));

    const gwModal = await screen.findByRole("dialog");
    expect(within(gwModal).getAllByText(/install\.sh/).length).toBeGreaterThanOrEqual(2);
    expect(within(gwModal).queryByText(/install-compute\.ps1/)).not.toBeInTheDocument();
    await user.click(within(gwModal).getByRole("button", { name: /close/i }));

    // 2. Switch node_kind to compute -> creates compute code and shows dual-platform modal
    await user.selectOptions(screen.getByLabelText("Node Type"), "compute");
    await user.type(screen.getByLabelText("Label"), "gpu-box");
    await user.click(screen.getByRole("button", { name: "Generate Code" }));

    const cpModal = await screen.findByRole("dialog");
    expect(within(cpModal).getByText(/install-compute\.ps1/)).toBeInTheDocument();
    expect(within(cpModal).getByText(/install-compute\.sh/)).toBeInTheDocument();

    await waitFor(() => {
      expect(createPayloads.map((p) => p.node_kind)).toEqual(["gateway", "compute"]);
    });
  });

  it("filters Releases tab by agent_kind and os", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: MIXED_RELEASES, meta: { total: MIXED_RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [GATEWAY_NODE, COMPUTE_NODE],
          summary: MIXED_SUMMARY,
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=releases");

    const table = await screen.findByRole("table");
    const tableCard = table.parentElement!;
    expect(within(table).getByText("windows/amd64")).toBeInTheDocument();
    expect(within(table).getByText("linux/amd64")).toBeInTheDocument();
    expect(within(table).getByText("linux/arm64")).toBeInTheDocument();

    const kindFilterSelect = within(tableCard).getByLabelText("Agent Kind");
    const osFilterSelect = within(tableCard).getByLabelText("OS");

    await user.selectOptions(kindFilterSelect, "compute");
    expect(within(table).queryByText("linux/amd64")).not.toBeInTheDocument();
    expect(within(table).getByText("windows/amd64")).toBeInTheDocument();
    expect(within(table).getByText("linux/arm64")).toBeInTheDocument();

    await user.selectOptions(osFilterSelect, "windows");
    expect(within(table).getByText("windows/amd64")).toBeInTheDocument();
    expect(within(table).queryByText("linux/arm64")).not.toBeInTheDocument();
  });

  it("shows Shared Workspaces binding panel with read-only shared_data_dirs only to system admins on compute nodes", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces") {
        return okJson({ data: [WORKSPACE, SECOND_WORKSPACE], meta: { total: 2, limit: 50, offset: 0 } });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-cp-1/bindings") {
        return okJson({ data: SAMPLE_BINDINGS, meta: { total: 1, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-cp-1/metrics")) {
        return okJson({ data: [] });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-cp-1") {
        return okJson({ data: COMPUTE_NODE });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const sysView = renderNodesRoute("/w/ws-1/nodes/node-cp-1");
    expect(await screen.findByText("Shared Workspaces")).toBeInTheDocument();
    expect(await screen.findByText("rl_datasets: D:/datasets/rl")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "3D Printers" })).not.toBeInTheDocument();
    sysView.unmount();

    // Non-system-admin owner must NOT see Shared Workspaces panel
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(false) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-cp-1/metrics")) {
        return okJson({ data: [] });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-cp-1") {
        return okJson({ data: COMPUTE_NODE });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    renderNodesRoute("/w/ws-1/nodes/node-cp-1");
    expect(await screen.findByRole("heading", { name: "gpu-win-01" })).toBeInTheDocument();
    expect(screen.queryByText("Shared Workspaces")).not.toBeInTheDocument();
  });

  it("displays multi-platform cached versions and supports Push modal on NodeUpdateCenter and NodeDetailPage", async () => {
    const updateBodies: Array<{ url: string; body: Record<string, unknown> }> = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.includes("/update") && method === "POST") {
        updateBodies.push({ url, body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown> });
        return okJson({ data: { status: "dispatched", version: "0.3.1" } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: MIXED_RELEASES, meta: { total: MIXED_RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-cp-1/bindings")) {
        return okJson({ data: SAMPLE_BINDINGS, meta: { total: 1, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-cp-1/metrics")) {
        return okJson({ data: [] });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-cp-1") {
        return okJson({ data: COMPUTE_NODE });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [GATEWAY_NODE, COMPUTE_NODE],
          summary: MIXED_SUMMARY,
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    const releasesView = renderNodesRoute("/w/ws-1/nodes?tab=releases");

    expect(await screen.findByText(/gateway linux\/amd64:/)).toBeInTheDocument();
    expect(screen.getByText(/compute windows\/amd64:/)).toBeInTheDocument();
    expect(screen.getByText(/compute linux\/arm64:/)).toBeInTheDocument();

    // Click Push on the compute windows/amd64 row
    const table = await screen.findByRole("table");
    const winRow = within(table).getByText("windows/amd64").closest("tr")!;
    await user.click(within(winRow).getByRole("button", { name: "Push" }));

    const pushDialog = await screen.findByRole("dialog");
    expect(within(pushDialog).getByText("gpu-win-01")).toBeInTheDocument();
    expect(within(pushDialog).queryByText("gw-edge-01")).not.toBeInTheDocument();

    await user.click(within(pushDialog).getByRole("button", { name: "Push" }));
    await waitFor(() =>
      expect(updateBodies).toContainEqual({
        url: "/api/v1/workspaces/ws-1/nodes/node-cp-1/update",
        body: { release_id: "rel-cp-win", sync_if_needed: false },
      })
    );
    expect(await within(pushDialog).findByText("Update dispatched to gpu-win-01")).toBeInTheDocument();
    releasesView.unmount();

    // NodeDetailPage Push Version modal
    updateBodies.length = 0;
    renderNodesRoute("/w/ws-1/nodes/node-cp-1");
    await user.click(await screen.findByRole("button", { name: "Push Version" }));
    const detailDialog = await screen.findByRole("dialog");
    expect(within(detailDialog).getByText(/windows\/amd64/)).toBeInTheDocument();
    expect(within(detailDialog).queryByText(/linux\/amd64/)).not.toBeInTheDocument();
    expect(within(detailDialog).queryByText(/linux\/arm64/)).not.toBeInTheDocument();

    await user.click(within(detailDialog).getByRole("button", { name: "Push" }));
    await waitFor(() =>
      expect(updateBodies).toContainEqual({
        url: "/api/v1/workspaces/ws-1/nodes/node-cp-1/update",
        body: { release_id: "rel-cp-win", sync_if_needed: false },
      })
    );
  });

  it("shows collapsible Uninstall Node guide on Auth Codes tab with platform switching", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(true) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/auth-codes")) {
        return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=auth-codes");

    const summary = await screen.findByText("Uninstall Node");
    await user.click(summary);

    // Default tab: Compute · Windows
    expect(await screen.findByText(/install-compute\.ps1/)).toBeInTheDocument();
    expect(screen.getByText(/InfoFlowComputeAgent/)).toBeInTheDocument();

    // Switch to Compute · Linux
    await user.click(screen.getByRole("tab", { name: "Compute · Linux" }));
    expect(screen.getByText(/install-compute\.sh \| bash -s -- --uninstall/)).toBeInTheDocument();
    expect(screen.getByText(/install-compute\.sh \| sudo bash -s -- --uninstall/)).toBeInTheDocument();

    // Switch to Gateway · Linux
    await user.click(screen.getByRole("tab", { name: "Gateway · Linux" }));
    expect(screen.getByText(/install\.sh \| sudo bash -s -- --uninstall/)).toBeInTheDocument();
  });

  it("shows direct Windows .exe download in Compute auth code modal and calls download-url", async () => {
    const downloadUrlCalls: string[] = [];
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(false) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/auth-codes" && method === "GET") {
        return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases/rel-cp-win/download-url")) {
        downloadUrlCalls.push(url);
        return okJson({
          data: {
            release: MIXED_RELEASES[1],
            download_url: "https://master.example.com/api/v1/agent/releases/rel-cp-win/download?exp=9999999999&sig=abc",
          },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({
          data: MIXED_RELEASES.filter((r) => r.agent_kind === "compute"),
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/auth-codes" && method === "POST") {
        return okJson(
          {
            data: {
              auth_code: {
                id: "ac-cp-dl",
                workspace_id: "ws-1",
                label: "win-desktop",
                code_prefix: "ifac_dl",
                node_group: "default",
                node_kind: "compute",
                max_uses: 1,
                used_count: 0,
                expires_at: "2029-01-01T00:00:00Z",
                created_at: "2026-06-01T00:00:00Z",
              },
              code: "ifac_compute_dl_secret",
              install_cmd_guided: "curl -fsSL https://example.com/api/v1/agent/install-compute.sh | bash",
              install_cmd_headless: "curl -fsSL https://example.com/api/v1/agent/install-compute.sh | bash",
            },
          },
          201
        );
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=auth-codes");

    await user.selectOptions(await screen.findByLabelText("Node Type"), "compute");
    expect(await screen.findByRole("button", { name: /Windows \(\.exe\) · v0\.3\.1/ })).toBeInTheDocument();

    await user.type(screen.getByLabelText("Label"), "win-desktop");
    await user.click(screen.getByRole("button", { name: "Generate Code" }));

    const dialog = await screen.findByRole("dialog");
    const dlBtn = await within(dialog).findByRole("button", { name: /Windows \(\.exe\) \(v0\.3\.1/ });
    await user.click(dlBtn);

    await waitFor(() => {
      expect(downloadUrlCalls.length).toBe(1);
      expect(anchorClickSpy).toHaveBeenCalledTimes(1);
    });
  });

  it("renders Download action for non-admin users in Releases table", async () => {
    const downloadUrlCalls: string[] = [];
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(false) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases/rel-cp-win/download-url")) {
        downloadUrlCalls.push(url);
        return okJson({
          data: {
            release: MIXED_RELEASES[1],
            download_url: "https://master.example.com/api/v1/agent/releases/rel-cp-win/download?exp=9999999999&sig=xyz",
          },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: MIXED_RELEASES, meta: { total: MIXED_RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [GATEWAY_NODE, COMPUTE_NODE],
          summary: MIXED_SUMMARY,
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=releases");

    const table = await screen.findByRole("table");
    const winRow = within(table).getByText("windows/amd64").closest("tr")!;
    expect(within(winRow).queryByRole("button", { name: "Push" })).not.toBeInTheDocument();
    const dlBtn = within(winRow).getByRole("button", { name: "Download" });
    await user.click(dlBtn);

    await waitFor(() => {
      expect(downloadUrlCalls.length).toBe(1);
      expect(anchorClickSpy).toHaveBeenCalledTimes(1);
    });
  });

  it("falls back to /api/v1/agent/releases/latest on 404 HTTP_ERROR and uses download_path", async () => {
    const clickedHrefs: string[] = [];
    const anchorClickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(function (this: HTMLAnchorElement) {
        clickedHrefs.push(this.getAttribute("href") ?? "");
      });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(false) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases/rel-cp-win/download-url")) {
        return new Response("404 page not found", { status: 404, statusText: "Not Found" });
      }
      if (url.startsWith("/api/v1/agent/releases/latest")) {
        return okJson({
          data: {
            release: MIXED_RELEASES[1],
            download_url: "http://internal-host:8080/api/v1/agent/releases/rel-cp-win/download?exp=9999999999&sig=fallback",
            download_path: "/api/v1/agent/releases/rel-cp-win/download?exp=9999999999&sig=fallback",
          },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: MIXED_RELEASES, meta: { total: MIXED_RELEASES.length, limit: 50, offset: 0 } });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [GATEWAY_NODE, COMPUTE_NODE],
          summary: MIXED_SUMMARY,
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=releases");

    const table = await screen.findByRole("table");
    const winRow = within(table).getByText("windows/amd64").closest("tr")!;
    await user.click(within(winRow).getByRole("button", { name: "Download" }));

    await waitFor(() => {
      expect(anchorClickSpy).toHaveBeenCalledTimes(1);
      expect(clickedHrefs[0]).toBe("/api/v1/agent/releases/rel-cp-win/download?exp=9999999999&sig=fallback");
    });
  });

  it("allows deleting both revoked and active auth codes with confirmation", async () => {
    const deletedIds: string[] = [];
    const authCodes: NodeAuthCode[] = [
      {
        id: "ac-revoked",
        workspace_id: "ws-1",
        label: "old-revoked-code",
        code_prefix: "ifac_old",
        node_group: "default",
        node_kind: "gateway",
        max_uses: 1,
        used_count: 0,
        expires_at: "2029-01-01T00:00:00Z",
        revoked_at: "2026-06-01T00:00:00Z",
        created_at: "2026-05-01T00:00:00Z",
      },
      {
        id: "ac-active",
        workspace_id: "ws-1",
        label: "active-code",
        code_prefix: "ifac_act",
        node_group: "default",
        node_kind: "gateway",
        max_uses: 5,
        used_count: 0,
        expires_at: "2029-01-01T00:00:00Z",
        revoked_at: null,
        created_at: "2026-06-01T00:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(false) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: WORKSPACE });
      if (url === "/api/v1/workspaces/ws-1/nodes/auth-codes" && method === "GET") {
        return okJson({
          data: authCodes.filter((c) => !deletedIds.includes(c.id)),
          meta: { total: authCodes.length - deletedIds.length, limit: 50, offset: 0 },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/auth-codes/") && method === "DELETE") {
        const id = url.split("/").pop() ?? "";
        deletedIds.push(id);
        return new Response(null, { status: 204 });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
      }
      return okJson({ error: { code: "NOT_FOUND", message: url } }, 404);
    });

    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes?tab=auth-codes");

    const table = await screen.findByRole("table");
    const revokedRow = within(table).getByText("old-revoked-code").closest("tr")!;
    expect(within(revokedRow).getByText("revoked")).toBeInTheDocument();
    await user.click(within(revokedRow).getByRole("button", { name: "Delete" }));

    const dlg1 = await screen.findByRole("dialog");
    expect(within(dlg1).getByText(/Permanently delete authorization code 'old-revoked-code'/)).toBeInTheDocument();
    await user.click(within(dlg1).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deletedIds).toEqual(["ac-revoked"]));

    const activeRow = within(await screen.findByRole("table")).getByText("active-code").closest("tr")!;
    await user.click(within(activeRow).getByRole("button", { name: "Delete" }));

    const dlg2 = await screen.findByRole("dialog");
    expect(within(dlg2).getByText(/New nodes will immediately be unable to enroll with it/)).toBeInTheDocument();
    await user.click(within(dlg2).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deletedIds).toEqual(["ac-revoked", "ac-active"]));
  });

  it("maintains identical keys, non-empty values, and matching placeholders between en and zh-CN nodes.json", () => {
    const enMap = flattenStrings(enNodes);
    const zhMap = flattenStrings(zhNodes);
    const enKeys = Object.keys(enMap).sort();
    const zhKeys = Object.keys(zhMap).sort();

    expect(zhKeys).toEqual(enKeys);
    for (const key of enKeys) {
      expect(enMap[key].trim().length, `empty en key: ${key}`).toBeGreaterThan(0);
      expect(zhMap[key].trim().length, `empty zh-CN key: ${key}`).toBeGreaterThan(0);
      expect(extractPlaceholders(zhMap[key]), `placeholder mismatch: ${key}`).toEqual(
        extractPlaceholders(enMap[key])
      );
    }
  });
});
