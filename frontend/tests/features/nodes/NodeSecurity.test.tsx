import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "../../../src/hooks/useAuth";
import { NodeTerminal } from "../../../src/features/nodes/NodeTerminal";
import { NodesPage } from "../../../src/features/nodes/NodesPage";
import { NodeDetailPage } from "../../../src/features/nodes/NodeDetailPage";
import { nodesApi } from "../../../src/features/nodes/api";
import type {
  FleetSummary,
  ManagedNode,
  NodeAuthCode,
  NodeRelease,
  SystemStatus,
  User,
  Workspace,
  WorkspaceRole,
} from "../../../src/types/api";

// Lightweight xterm mocks for jsdom
const terminalInstances: Array<{
  cols: number;
  rows: number;
  open: ReturnType<typeof vi.fn>;
  loadAddon: ReturnType<typeof vi.fn>;
  writeln: ReturnType<typeof vi.fn>;
  write: ReturnType<typeof vi.fn>;
  clear: ReturnType<typeof vi.fn>;
  focus: ReturnType<typeof vi.fn>;
  dispose: ReturnType<typeof vi.fn>;
  onData: ReturnType<typeof vi.fn>;
  emitData: (s: string) => void;
}> = [];

vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

vi.mock("@xterm/xterm", () => {
  class FakeTerminal {
    cols = 80;
    rows = 24;
    private dataCb: ((data: string) => void) | null = null;
    open = vi.fn();
    loadAddon = vi.fn();
    writeln = vi.fn();
    write = vi.fn();
    clear = vi.fn();
    focus = vi.fn();
    dispose = vi.fn();
    onData = vi.fn((cb: (data: string) => void) => {
      this.dataCb = cb;
      return { dispose: vi.fn() };
    });
    emitData = (s: string) => {
      this.dataCb?.(s);
    };
    constructor() {
      terminalInstances.push(this);
    }
  }
  return { Terminal: FakeTerminal };
});

vi.mock("@xterm/addon-fit", () => {
  class FakeFitAddon {
    fit = vi.fn();
  }
  return { FitAddon: FakeFitAddon };
});

class FakeWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  readonly CONNECTING = 0;
  readonly OPEN = 1;
  readonly CLOSING = 2;
  readonly CLOSED = 3;

  static instances: FakeWebSocket[] = [];

  url: string;
  readyState: number = FakeWebSocket.CONNECTING;
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  send = vi.fn();
  close = vi.fn(() => {
    this.readyState = FakeWebSocket.CLOSED;
  });

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  triggerOpen() {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.(new Event("open"));
  }

  triggerMessage(payload: unknown) {
    this.onmessage?.(new MessageEvent("message", { data: JSON.stringify(payload) }));
  }
}

const SYSTEM_STATUS: SystemStatus = {
  name: "InfoFlow",
  initialized: true,
  registration_open: false,
  ui_embedded: true,
};

function makeUser(isSystemAdmin: boolean): User {
  return {
    id: isSystemAdmin ? "u-sysadmin" : "u-regular",
    email: isSystemAdmin ? "sysadmin@example.com" : "user@example.com",
    name: isSystemAdmin ? "SysAdmin" : "Regular User",
    avatar_color: "#3b82f6",
    is_active: true,
    is_system_admin: isSystemAdmin,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

function makeWorkspace(role: WorkspaceRole): Workspace {
  return {
    id: "ws-1",
    name: "Infra Ops",
    slug: "infra-ops",
    description: "",
    owner_id: "u-owner",
    role,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const SAMPLE_NODE: ManagedNode = {
  id: "node-1",
  workspace_id: "ws-1",
  name: "prod-sg-01",
  node_group: "prod",
  tags: ["edge"],
  note: "",
  machine_id: "mid-1",
  status: "online",
  connected: true,
  auto_update: true,
  allow_remote_exec: true,
  allow_terminal: true,
  allow_file_manage: true,
  hostname: "prod-sg-01.internal",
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
  latest_metrics: null,
  net_total_in: 1024,
  net_total_out: 2048,
  last_seen_at: "2026-06-01T00:00:00Z",
  enrolled_at: "2026-01-01T00:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
};

const SAMPLE_SUMMARY: FleetSummary = {
  total_nodes: 1,
  online_nodes: 1,
  offline_nodes: 0,
  revoked_nodes: 0,
  total_cpu_cores: 4,
  avg_cpu_percent: 12.5,
  avg_mem_percent: 34.0,
  total_net_in_speed: 1024,
  total_net_out_speed: 2048,
  total_net_in: 1024,
  total_net_out: 2048,
  firing_alerts: 0,
};

const SAMPLE_RELEASES: NodeRelease[] = [
  {
    id: "rel-1",
    version: "0.2.0",
    os: "linux",
    arch: "amd64",
    filename: "infoflow-agent-0.2.0-linux-amd64",
    sha256: "abcdef1234567890abcdef1234567890",
    signature: "sig-1",
    size_bytes: 5 * 1024 * 1024,
    release_notes: "latest release",
    is_latest: true,
    created_at: "2026-05-01T00:00:00Z",
  },
  {
    id: "rel-2",
    version: "0.1.9",
    os: "linux",
    arch: "amd64",
    filename: "infoflow-agent-0.1.9-linux-amd64",
    sha256: "11112222333344445555666677778888",
    signature: "sig-2",
    size_bytes: 4 * 1024 * 1024,
    release_notes: "previous release",
    is_latest: false,
    created_at: "2026-04-01T00:00:00Z",
  },
];

const SAMPLE_AUTH_CODES: NodeAuthCode[] = [
  {
    id: "ac-1",
    workspace_id: "ws-1",
    label: "sg-batch",
    code_prefix: "ifn_abc123",
    node_group: "prod",
    max_uses: 5,
    used_count: 1,
    expires_at: "2029-01-01T00:00:00Z",
    revoked_at: null,
    created_at: "2026-01-01T00:00:00Z",
  },
];

function okJson(payload: unknown, status = 200) {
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

describe("NodeTerminal WebSocket lifecycle & PTY leak prevention", () => {
  const originalWebSocket = globalThis.WebSocket;

  beforeEach(() => {
    terminalInstances.length = 0;
    FakeWebSocket.instances = [];
    vi.stubGlobal("WebSocket", FakeWebSocket);
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.stubGlobal("WebSocket", originalWebSocket);
    vi.restoreAllMocks();
  });

  it("closes WebSocket cleanly and nulls handlers when unmounted while readyState === WebSocket.CONNECTING", async () => {
    const ticketSpy = vi
      .spyOn(nodesApi, "createTerminalTicket")
      .mockResolvedValueOnce({ ticket: "tk/123+abc", expires_in: 60 });

    const { unmount } = render(
      <NodeTerminal wsId="ws/1" nodeId="node/1" nodeName="prod-sg-01" />
    );

    await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1));
    const ws = FakeWebSocket.instances[0];
    const term = terminalInstances[0];

    expect(ticketSpy).toHaveBeenCalledWith("ws/1", "node/1");
    expect(ws.url).toContain(
      "/api/v1/workspaces/ws%2F1/nodes/node%2F1/terminal/ws?ticket=tk%2F123%2Babc"
    );
    expect(ws.readyState).toBe(FakeWebSocket.CONNECTING);
    expect(ws.close).not.toHaveBeenCalled();

    // Unmount BEFORE onopen fires (still CONNECTING)
    unmount();

    expect(ws.close).toHaveBeenCalledTimes(1);
    expect(ws.onopen).toBeNull();
    expect(ws.onmessage).toBeNull();
    expect(ws.onerror).toBeNull();
    expect(ws.onclose).toBeNull();
    expect(term.dispose).toHaveBeenCalledTimes(1);
  });

  it("does not construct a WebSocket if unmounted before createTerminalTicket resolves", async () => {
    let resolveTicket!: (v: { ticket: string; expires_in: number }) => void;
    vi.spyOn(nodesApi, "createTerminalTicket").mockReturnValueOnce(
      new Promise((resolve) => {
        resolveTicket = resolve;
      })
    );

    const { unmount } = render(
      <NodeTerminal wsId="ws-1" nodeId="node-1" nodeName="prod-sg-01" />
    );

    unmount();

    await act(async () => {
      resolveTicket({ ticket: "late-ticket", expires_in: 60 });
      await Promise.resolve();
    });

    expect(FakeWebSocket.instances).toHaveLength(0);
    expect(terminalInstances[0].dispose).toHaveBeenCalledTimes(1);
  });

  it("handles open/resize/input/output/exit frames and closes socket when unmounted while OPEN", async () => {
    vi.spyOn(nodesApi, "createTerminalTicket").mockResolvedValueOnce({
      ticket: "tk-open",
      expires_in: 60,
    });

    const { unmount } = render(
      <NodeTerminal wsId="ws-1" nodeId="node-1" nodeName="prod-sg-01" />
    );

    await waitFor(() => expect(FakeWebSocket.instances).toHaveLength(1));
    const ws = FakeWebSocket.instances[0];
    const term = terminalInstances[0];

    act(() => {
      ws.triggerOpen();
    });

    expect(screen.getByText("connected")).toBeInTheDocument();
    expect(ws.send).toHaveBeenCalledWith(JSON.stringify({ type: "resize", cols: 80, rows: 24 }));

    // Send terminal input -> base64 encoded JSON frame
    act(() => {
      term.emitData("ls\n");
    });
    expect(ws.send).toHaveBeenLastCalledWith(
      JSON.stringify({ type: "input", data: btoa("ls\n") })
    );

    // Receive base64 output frame
    act(() => {
      ws.triggerMessage({ type: "output", data: btoa("ok") });
    });
    expect(term.write).toHaveBeenCalledWith(new Uint8Array([111, 107]));

    // Receive exit frame
    act(() => {
      ws.triggerMessage({ type: "exit", exit_code: 0, reason: "shell exited" });
    });
    expect(screen.getByText("closed")).toBeInTheDocument();

    unmount();
    expect(ws.close).toHaveBeenCalledTimes(1);
    expect(term.dispose).toHaveBeenCalledTimes(1);
  });

  it("does not request ticket or open WebSocket when disabled", () => {
    const ticketSpy = vi.spyOn(nodesApi, "createTerminalTicket");
    render(<NodeTerminal wsId="ws-1" nodeId="node-1" nodeName="prod-sg-01" disabled />);

    expect(
      screen.getByText("Terminal is unavailable (node is offline or terminal access is disabled).")
    ).toBeInTheDocument();
    expect(ticketSpy).not.toHaveBeenCalled();
    expect(FakeWebSocket.instances).toHaveLength(0);
  });
});

describe("NodesPage & NodeDetailPage RBAC UI gating", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  function mockBackend({
    role,
    isSystemAdmin,
  }: {
    role: WorkspaceRole;
    isSystemAdmin: boolean;
  }) {
    return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/system/status")) return okJson({ data: SYSTEM_STATUS });
      if (url.endsWith("/api/v1/auth/me")) return okJson({ data: makeUser(isSystemAdmin) });
      if (url === "/api/v1/workspaces/ws-1") return okJson({ data: makeWorkspace(role) });
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/releases")) {
        return okJson({
          data: SAMPLE_RELEASES,
          meta: { total: SAMPLE_RELEASES.length, limit: 50, offset: 0 },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/auth-codes")) {
        return okJson({
          data: SAMPLE_AUTH_CODES,
          meta: { total: SAMPLE_AUTH_CODES.length, limit: 50, offset: 0 },
        });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes/node-1/metrics")) {
        return okJson({ data: [] });
      }
      if (url === "/api/v1/workspaces/ws-1/nodes/node-1") {
        return okJson({ data: SAMPLE_NODE });
      }
      if (url.startsWith("/api/v1/workspaces/ws-1/nodes")) {
        return okJson({
          data: [SAMPLE_NODE],
          summary: SAMPLE_SUMMARY,
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unmocked ${url}` } }, 404);
    });
  }

  function renderNodesRoute(initialPath: string) {
    const qc = createQueryClient();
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

  it("blocks guest users completely from NodesPage", async () => {
    mockBackend({ role: "guest", isSystemAdmin: false });
    renderNodesRoute("/w/ws-1/nodes");

    expect(await screen.findByText("Sub-node management unavailable")).toBeInTheDocument();
    expect(
      screen.getByText("Guest members do not have access to workspace sub-nodes.")
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add Node" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Releases" })).not.toBeInTheDocument();
  });

  it("hides system-admin release upload/promote/delete controls for non-is_system_admin workspace owners", async () => {
    mockBackend({ role: "owner", isSystemAdmin: false });
    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes");

    expect(await screen.findByRole("button", { name: "Add Node" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Releases" }));

    expect(
      await screen.findByText(
        "Only instance system admins can upload, promote, or delete global agent releases."
      )
    ).toBeInTheDocument();
    // Workspace owner CAN trigger workspace fleet update
    expect(screen.getByRole("button", { name: "Update All Online Nodes" })).toBeInTheDocument();
    // Releases list is visible
    expect(await screen.findByText(/v0\.1\.9/)).toBeInTheDocument();
    // Global release mutations MUST be hidden for non-system-admins
    expect(screen.queryByText("Upload Linux Agent Binary")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Upload Release" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set Latest" })).not.toBeInTheDocument();
  });

  it("shows system-admin release upload/promote/delete controls ONLY when user.is_system_admin is true", async () => {
    mockBackend({ role: "owner", isSystemAdmin: true });
    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes");

    await user.click(await screen.findByRole("button", { name: "Releases" }));

    expect(await screen.findByText("Upload Linux Agent Binary")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Upload Release" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Set Latest" })).toBeInTheDocument();
  });

  it("enforces read-only UI for regular workspace members in NodesPage (no Add Node, Generate Code, Revoke, or Batch Update)", async () => {
    mockBackend({ role: "member", isSystemAdmin: false });
    const user = userEvent.setup();
    renderNodesRoute("/w/ws-1/nodes");

    expect(await screen.findByText("prod-sg-01")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add Node" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Auth Codes & Install" }));
    expect(
      await screen.findByText(
        "Read-only view: workspace admins and owners can generate or revoke node authorization codes."
      )
    ).toBeInTheDocument();
    expect(await screen.findByText("sg-batch")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Generate Code" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Releases" }));
    expect(
      await screen.findByText(
        "Only instance system admins can upload, promote, or delete global agent releases."
      )
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update All Online Nodes" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set Latest" })).not.toBeInTheDocument();
  });

  it("gates NodeDetailPage destructive actions and remote control tabs by workspace role (guest / member / admin)", async () => {
    // 1. Guest: blocked completely and never queries node detail
    const guestFetch = mockBackend({ role: "guest", isSystemAdmin: false });
    const guestView = renderNodesRoute("/w/ws-1/nodes/node-1");
    expect(
      await screen.findByText("Guest members do not have access to workspace sub-nodes.")
    ).toBeInTheDocument();
    expect(
      guestFetch.mock.calls.some(([u]) => String(u).includes("/nodes/node-1"))
    ).toBe(false);
    guestView.unmount();

    // 2. Member (viewer-level on sub-nodes): overview only, no destructive/control actions
    mockBackend({ role: "member", isSystemAdmin: false });
    const memberView = renderNodesRoute("/w/ws-1/nodes/node-1");
    expect(await screen.findByRole("heading", { name: "prod-sg-01" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Overview" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "WebSSH Terminal" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remote Exec" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Files" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Processes & Services" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Update Agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart Agent" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reboot" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    memberView.unmount();

    // 3. Admin: full access to tabs and lifecycle buttons
    mockBackend({ role: "admin", isSystemAdmin: false });
    const adminView = renderNodesRoute("/w/ws-1/nodes/node-1");
    expect(await screen.findByRole("heading", { name: "prod-sg-01" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "WebSSH Terminal" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remote Exec" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Files" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Processes & Services" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Update Agent" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Restart Agent" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reboot" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete" })).toBeInTheDocument();
    adminView.unmount();
  });
});
