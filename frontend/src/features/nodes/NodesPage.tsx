import { useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  ArrowUpCircle,
  Bell,
  Check,
  Copy,
  FileSearch,
  KeyRound,
  LayoutGrid,
  List,
  Play,
  Plus,
  RefreshCw,
  Server,
  Terminal,
  Trash2,
  Upload,
} from "lucide-react";
import { api } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { nodesApi } from "./api";
import { copyText, formatBytes, formatSpeed, formatTimeAgo, formatUptime, usageBarColor } from "./utils";
import type { ManagedNode, NodeAlertRule, NodeAuthCodeCreateResult, NodeTaskRun, Workspace } from "../../types/api";
import { Badge, Button, cn, EmptyState, Input, Modal, Spinner } from "../../components/ui";

type HubTab = "fleet" | "auth-codes" | "tasks" | "monitors" | "alerts" | "releases" | "audit";

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodesPage() {
  const { wsId = "" } = useParams<{ wsId: string }>();
  const { user } = useAuth();
  const [tab, setTab] = useState<HubTab>("fleet");

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const role = workspaceQuery.data?.role;
  const isGuest = role === "guest";
  const canManage = role === "owner" || role === "admin";
  const isSystemAdmin = Boolean(user?.is_system_admin);

  const tabs: { id: HubTab; label: string; icon: typeof Server }[] = [
    { id: "fleet", label: "Fleet", icon: Server },
    { id: "auth-codes", label: "Auth Codes & Install", icon: KeyRound },
    { id: "tasks", label: "Batch & Cron Tasks", icon: Terminal },
    { id: "monitors", label: "Monitors", icon: Activity },
    { id: "alerts", label: "Alerts", icon: Bell },
    { id: "releases", label: "Releases", icon: ArrowUpCircle },
    { id: "audit", label: "Audit Logs", icon: FileSearch },
  ];

  if (workspaceQuery.isLoading) {
    return (
      <div className="py-12 flex justify-center">
        <Spinner size="md" label="Loading workspace permissions..." />
      </div>
    );
  }

  if (workspaceQuery.isError) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-13 text-danger-primary">
          {errorMessage(workspaceQuery.error, "Failed to load workspace permissions.")}
        </div>
      </div>
    );
  }

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Server className="h-5 w-5" />}
          title="Sub-node management unavailable"
          description="Guest members do not have access to workspace sub-nodes."
        />
      </div>
    );
  }

  return (
    <div className="p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-20 font-semibold text-primary">Sub-Node Management</h1>
          <p className="text-12 text-secondary mt-0.5">
            Authorize, monitor, remotely manage, and auto-update Linux sub-nodes.
          </p>
        </div>
        {canManage && (
          <Button size="sm" variant="primary" onClick={() => setTab("auth-codes")}>
            <KeyRound className="h-3.5 w-3.5" />
            Add Node
          </Button>
        )}
      </div>

      <div className="flex items-center gap-1 border-b border-subtle overflow-x-auto">
        {tabs.map((t) => {
          const Icon = t.icon;
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => setTab(t.id)}
              className={cn(
                "inline-flex items-center gap-1.5 px-3 py-2 text-13 font-medium border-b-2 transition-colors whitespace-nowrap",
                tab === t.id
                  ? "border-accent-primary text-accent-primary"
                  : "border-transparent text-secondary hover:text-primary"
              )}
            >
              <Icon className="h-3.5 w-3.5" />
              {t.label}
            </button>
          );
        })}
      </div>

      {tab === "fleet" && <FleetTab wsId={wsId} canManage={canManage} onAddNode={() => setTab("auth-codes")} />}
      {tab === "auth-codes" && <AuthCodesTab wsId={wsId} canManage={canManage} />}
      {tab === "tasks" && <TasksTab wsId={wsId} canManage={canManage} />}
      {tab === "monitors" && <MonitorsTab wsId={wsId} canManage={canManage} />}
      {tab === "alerts" && <AlertsTab wsId={wsId} canManage={canManage} />}
      {tab === "releases" && <ReleasesTab wsId={wsId} canManage={canManage} isSystemAdmin={isSystemAdmin} />}
      {tab === "audit" && <AuditTab wsId={wsId} />}
    </div>
  );
}

// --- 1. Fleet Overview ---

function FleetTab({ wsId, canManage, onAddNode }: { wsId: string; canManage: boolean; onAddNode: () => void }) {
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [viewMode, setViewMode] = useState<"cards" | "table">("cards");

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId, search, statusFilter],
    queryFn: () => nodesApi.listNodes(wsId, { q: search || undefined, status: statusFilter || undefined }),
    refetchInterval: (q) => (q.state.error ? false : 3000),
    enabled: Boolean(wsId),
  });

  const nodes = nodesQuery.data?.data ?? [];
  const totalNodes = nodesQuery.data?.meta?.total ?? nodes.length;
  const summary = nodesQuery.data?.summary;

  return (
    <div className="space-y-4">
      {/* KPI strip */}
      <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-6 gap-3">
        <KpiCard label="Online / Total" value={`${summary?.online_nodes ?? 0} / ${summary?.total_nodes ?? 0}`} />
        <KpiCard label="Avg CPU" value={`${(summary?.avg_cpu_percent ?? 0).toFixed(1)}%`} />
        <KpiCard label="Avg Memory" value={`${(summary?.avg_mem_percent ?? 0).toFixed(1)}%`} />
        <KpiCard label="Net RX Speed" value={formatSpeed(summary?.total_net_in_speed)} />
        <KpiCard label="Net TX Speed" value={formatSpeed(summary?.total_net_out_speed)} />
        <KpiCard
          label="Firing Alerts"
          value={String(summary?.firing_alerts ?? 0)}
          accent={(summary?.firing_alerts ?? 0) > 0 ? "danger" : undefined}
        />
      </div>

      {/* Filters */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search node, hostname, IP..."
            className="h-8 w-60 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          />
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            className="h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          >
            <option value="">All statuses</option>
            <option value="online">Online</option>
            <option value="offline">Offline</option>
            <option value="revoked">Revoked</option>
          </select>
        </div>
        <div className="flex items-center gap-1.5">
          {totalNodes > nodes.length && (
            <span className="text-11 text-warning-primary mr-2">
              Showing {nodes.length} of {totalNodes} nodes
            </span>
          )}
          <button
            type="button"
            onClick={() => setViewMode("cards")}
            className={cn("p-1.5 rounded-md", viewMode === "cards" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label="Card view"
          >
            <LayoutGrid className="h-4 w-4" />
          </button>
          <button
            type="button"
            onClick={() => setViewMode("table")}
            className={cn("p-1.5 rounded-md", viewMode === "table" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label="Table view"
          >
            <List className="h-4 w-4" />
          </button>
        </div>
      </div>

      {nodesQuery.isLoading ? (
        <div className="py-12 flex justify-center">
          <Spinner size="md" label="Loading nodes..." />
        </div>
      ) : nodesQuery.isError ? (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-12 text-danger-primary flex items-center justify-between gap-3">
          <span>{errorMessage(nodesQuery.error, "Failed to load sub-nodes.")}</span>
          <Button size="sm" variant="secondary" onClick={() => void nodesQuery.refetch()}>
            Retry
          </Button>
        </div>
      ) : nodes.length === 0 ? (
        <EmptyState
          icon={<Server className="h-5 w-5" />}
          title="No sub-nodes enrolled yet"
          description={
            canManage
              ? "Generate an authorization code and run the guided one-click installer on any Linux host."
              : "Ask a workspace admin to enroll sub-nodes into this workspace."
          }
          action={
            canManage ? (
              <Button variant="primary" size="sm" onClick={onAddNode}>
                Generate Auth Code
              </Button>
            ) : undefined
          }
        />
      ) : viewMode === "cards" ? (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {nodes.map((node) => (
            <NodeCard key={node.id} wsId={wsId} node={node} />
          ))}
        </div>
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">Node</th>
                <th className="text-left px-3 py-2 font-medium">Status</th>
                <th className="text-left px-3 py-2 font-medium">CPU</th>
                <th className="text-left px-3 py-2 font-medium">Mem</th>
                <th className="text-left px-3 py-2 font-medium">Disk</th>
                <th className="text-left px-3 py-2 font-medium">Net (RX/TX)</th>
                <th className="text-left px-3 py-2 font-medium">Uptime</th>
                <th className="text-left px-3 py-2 font-medium">Ver</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {nodes.map((n) => {
                const m = n.latest_metrics;
                return (
                  <tr key={n.id} className="hover:bg-layer-transparent-hover">
                    <td className="px-3 py-2">
                      <Link to={`/w/${wsId}/nodes/${n.id}`} className="font-medium text-primary hover:text-accent-primary">
                        {n.name}
                      </Link>
                      <div className="text-11 text-tertiary font-code">{n.public_ip || n.hostname}</div>
                    </td>
                    <td className="px-3 py-2">
                      <Badge
                        variant={n.status === "online" ? "success" : n.status === "revoked" ? "danger" : "neutral"}
                        dotColor={n.status === "online" ? "var(--bg-success-primary)" : n.status === "revoked" ? "var(--bg-danger-primary)" : undefined}
                      >
                        {n.status}
                      </Badge>
                    </td>
                    <td className="px-3 py-2 font-code">{m ? `${m.cpu_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `${m.mem_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `${m.disk_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `↓${formatSpeed(m.net_in_speed)} ↑${formatSpeed(m.net_out_speed)}` : "-"}</td>
                    <td className="px-3 py-2 font-code">{formatUptime(m?.uptime_sec)}</td>
                    <td className="px-3 py-2 font-code text-tertiary">v{n.agent_version || "?"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function KpiCard({ label, value, accent }: { label: string; value: string; accent?: "danger" }) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 px-3.5 py-3">
      <div className="text-11 text-tertiary">{label}</div>
      <div className={cn("text-18 font-semibold font-code mt-0.5", accent === "danger" ? "text-danger-primary" : "text-primary")}>
        {value}
      </div>
    </div>
  );
}

function NodeCard({ wsId, node }: { wsId: string; node: ManagedNode }) {
  const m = node.latest_metrics;
  const online = node.status === "online";

  return (
    <Link
      to={`/w/${wsId}/nodes/${node.id}`}
      className="group rounded-xl border border-subtle bg-surface-1 p-4 space-y-3 hover:border-strong transition-colors shadow-raised-100 block"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <span className={cn("h-2 w-2 rounded-full shrink-0", online ? "bg-success-primary" : node.status === "revoked" ? "bg-danger-primary" : "bg-icon-placeholder")} />
            <span className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary">{node.name}</span>
          </div>
          <div className="text-11 text-tertiary truncate mt-0.5 font-code">
            {node.os_name || "Linux"} · {node.arch || "amd64"} · v{node.agent_version || "?"}
          </div>
        </div>
        <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary shrink-0">{node.node_group}</span>
      </div>

      <div className="space-y-2">
        <MiniBar label="CPU" pct={m?.cpu_percent ?? 0} right={`${(m?.cpu_percent ?? 0).toFixed(1)}% · ${node.cpu_cores || 0}c`} />
        <MiniBar label="MEM" pct={m?.mem_percent ?? 0} right={`${formatBytes(m?.mem_used_bytes)} / ${formatBytes(node.mem_total_bytes)}`} />
        <MiniBar label="DSK" pct={m?.disk_percent ?? 0} right={`${formatBytes(m?.disk_used_bytes)} / ${formatBytes(node.disk_total_bytes)}`} />
      </div>

      <div className="pt-2 border-t border-subtle/60 flex items-center justify-between text-11 font-code text-secondary">
        <span>↓ {formatSpeed(m?.net_in_speed)} · ↑ {formatSpeed(m?.net_out_speed)}</span>
        <span className="text-tertiary">{online ? `Up ${formatUptime(m?.uptime_sec)}` : formatTimeAgo(node.last_seen_at)}</span>
      </div>
    </Link>
  );
}

function MiniBar({ label, pct, right }: { label: string; pct: number; right: string }) {
  return (
    <div className="space-y-0.5">
      <div className="flex items-center justify-between text-11">
        <span className="text-tertiary font-medium">{label}</span>
        <span className="font-code text-secondary">{right}</span>
      </div>
      <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
        <div className={cn("h-full rounded-full transition-all", usageBarColor(pct))} style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
    </div>
  );
}

// --- 2. Auth Codes & Guided Installer ---

function AuthCodesTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const qc = useQueryClient();
  const [label, setLabel] = useState("");
  const [group, setGroup] = useState("default");
  const [maxUses, setMaxUses] = useState(1);
  const [expiresHours, setExpiresHours] = useState(24);
  const [created, setCreated] = useState<NodeAuthCodeCreateResult | null>(null);
  const [copiedKey, setCopiedKey] = useState("");

  const codesQuery = useQuery({
    queryKey: ["node-auth-codes", wsId],
    queryFn: () => nodesApi.listAuthCodes(wsId),
    enabled: Boolean(wsId),
  });

  const createMut = useMutation({
    mutationFn: () => nodesApi.createAuthCode(wsId, { label: label.trim(), node_group: group.trim() || "default", max_uses: maxUses, expires_in_hours: expiresHours }),
    onSuccess: (res) => {
      setCreated(res);
      setLabel("");
      void qc.invalidateQueries({ queryKey: ["node-auth-codes", wsId] });
    },
  });

  const revokeMut = useMutation({
    mutationFn: (id: string) => nodesApi.revokeAuthCode(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-auth-codes", wsId] }),
  });

  const doCopy = async (key: string, text: string) => {
    await copyText(text);
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(""), 1500);
  };

  return (
    <div className="space-y-4">
      {canManage ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="text-13 font-semibold text-primary">Generate Node Authorization Code</div>
          <p className="text-12 text-secondary">
            Sub-nodes must present a valid authorization code from this master to enroll and receive their own per-node credentials.
          </p>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-3 items-end">
            <div className="lg:col-span-2">
              <Input id="ac-label" label="Label" placeholder="prod-sg-01" value={label} onChange={(e) => setLabel(e.target.value)} />
            </div>
            <Input id="ac-group" label="Group" value={group} onChange={(e) => setGroup(e.target.value)} />
            <Input id="ac-uses" type="number" label="Max Uses" value={maxUses} onChange={(e) => setMaxUses(Number(e.target.value) || 1)} />
            <Input id="ac-exp" type="number" label="Expires (h)" value={expiresHours} onChange={(e) => setExpiresHours(Number(e.target.value) || 24)} />
          </div>
          <div className="flex items-center gap-3">
            <Button variant="primary" size="sm" disabled={!label.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              <Plus className="h-3.5 w-3.5" />
              Generate Code
            </Button>
            {createMut.isError && <span className="text-12 text-danger-primary">{errorMessage(createMut.error, "Failed to create code.")}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          Read-only view: workspace admins and owners can generate or revoke node authorization codes.
        </div>
      )}

      {codesQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(codesQuery.error, "Failed to load authorization codes.")}
        </div>
      )}
      {revokeMut.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(revokeMut.error, "Failed to revoke authorization code.")}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Label</th>
              <th className="text-left px-3 py-2 font-medium">Prefix</th>
              <th className="text-left px-3 py-2 font-medium">Group</th>
              <th className="text-left px-3 py-2 font-medium">Uses</th>
              <th className="text-left px-3 py-2 font-medium">Expires</th>
              <th className="text-left px-3 py-2 font-medium">Status</th>
              <th className="text-right px-3 py-2 font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(codesQuery.data?.data ?? []).map((c) => {
              const expired = new Date(c.expires_at).getTime() < Date.now();
              const exhausted = c.used_count >= c.max_uses;
              const status = c.revoked_at ? "revoked" : expired ? "expired" : exhausted ? "used" : "active";
              return (
                <tr key={c.id}>
                  <td className="px-3 py-2 font-medium text-primary">{c.label}</td>
                  <td className="px-3 py-2 font-code text-secondary">{c.code_prefix}...</td>
                  <td className="px-3 py-2 text-tertiary">{c.node_group}</td>
                  <td className="px-3 py-2 font-code">{c.used_count} / {c.max_uses}</td>
                  <td className="px-3 py-2 text-tertiary">{new Date(c.expires_at).toLocaleString()}</td>
                  <td className="px-3 py-2">
                    <Badge variant={status === "active" ? "success" : status === "revoked" ? "danger" : "neutral"}>{status}</Badge>
                  </td>
                  <td className="px-3 py-2 text-right">
                    {canManage && !c.revoked_at && (
                      <Button size="sm" variant="ghost" onClick={() => revokeMut.mutate(c.id)}>
                        Revoke
                      </Button>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      <Modal open={Boolean(created)} onClose={() => setCreated(null)} title="Authorization Code Created" description="Copy this code now — for security it will not be shown again.">
        {created && (
          <div className="space-y-4">
            <CopyBlock label="Authorization Code" value={created.code} copied={copiedKey === "code"} onCopy={() => void doCopy("code", created.code)} />
            <CopyBlock label="Guided One-Click Installer (Interactive)" value={created.install_cmd_guided} copied={copiedKey === "guided"} onCopy={() => void doCopy("guided", created.install_cmd_guided)} />
            <CopyBlock label="Headless One-Click Installer (Non-Interactive)" value={created.install_cmd_headless} copied={copiedKey === "headless"} onCopy={() => void doCopy("headless", created.install_cmd_headless)} />
          </div>
        )}
      </Modal>
    </div>
  );
}

function CopyBlock({ label, value, copied, onCopy }: { label: string; value: string; copied: boolean; onCopy: () => void }) {
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between text-11 text-secondary">
        <span>{label}</span>
        <button type="button" onClick={onCopy} className="inline-flex items-center gap-1 text-accent-primary hover:underline">
          {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre className="rounded-lg bg-[#0d1117] text-[#e6edf3] p-2.5 text-11 font-code overflow-x-auto whitespace-pre-wrap break-all">{value}</pre>
    </div>
  );
}

// --- 3. Batch & Cron Tasks ---

function TasksTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const qc = useQueryClient();
  const [batchCmd, setBatchCmd] = useState("uptime");
  const [batchGroup, setBatchGroup] = useState("");
  const [batchResults, setBatchResults] = useState<NodeTaskRun[]>([]);

  const [name, setName] = useState("");
  const [command, setCommand] = useState("");
  const [cronExpr, setCronExpr] = useState("@every 1h");
  const [targetGroup, setTargetGroup] = useState("");
  const [runsOffset, setRunsOffset] = useState(0);
  const runsPageSize = 25;

  const tasksQuery = useQuery({ queryKey: ["node-tasks", wsId], queryFn: () => nodesApi.listTasks(wsId) });
  const runsQuery = useQuery({
    queryKey: ["node-task-runs", wsId, runsOffset],
    queryFn: () => nodesApi.listTaskRuns(wsId, { limit: runsPageSize, offset: runsOffset }),
  });
  const runs = runsQuery.data?.data ?? [];
  const runsTotal = runsQuery.data?.meta?.total ?? runs.length;

  const batchMut = useMutation({
    mutationFn: () => nodesApi.batchExec(wsId, { command: batchCmd, node_group: batchGroup || undefined }),
    onSuccess: (res) => {
      setBatchResults(res);
      void qc.invalidateQueries({ queryKey: ["node-task-runs", wsId] });
    },
  });

  const createTaskMut = useMutation({
    mutationFn: () => nodesApi.createTask(wsId, { name, command, cron_expr: cronExpr, target_group: targetGroup }),
    onSuccess: () => {
      setName("");
      setCommand("");
      void qc.invalidateQueries({ queryKey: ["node-tasks", wsId] });
    },
  });

  const runTaskMut = useMutation({
    mutationFn: (id: string) => nodesApi.runTaskNow(wsId, id),
    onSuccess: (res) => {
      setBatchResults(res);
      void qc.invalidateQueries({ queryKey: ["node-task-runs", wsId] });
    },
  });

  const delTaskMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteTask(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-tasks", wsId] }),
  });

  return (
    <div className="space-y-4">
      {canManage ? (
        <>
          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <div className="text-13 font-semibold text-primary">Ad-Hoc Batch Command</div>
            <div className="flex flex-wrap gap-2">
              <input value={batchCmd} onChange={(e) => setBatchCmd(e.target.value)} className="flex-1 min-w-[240px] h-8 rounded-md border border-subtle bg-layer-1 px-2.5 font-code text-12 text-primary" />
              <input value={batchGroup} onChange={(e) => setBatchGroup(e.target.value)} placeholder="Group (all if empty)" className="w-44 h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary" />
              <Button size="sm" variant="primary" loading={batchMut.isPending} onClick={() => batchMut.mutate()}>
                <Play className="h-3.5 w-3.5" />
                Run on Fleet
              </Button>
            </div>
            {batchMut.isError && <p className="text-12 text-danger-primary">{errorMessage(batchMut.error, "Batch command failed.")}</p>}
            {batchResults.length > 0 && (
              <div className="space-y-2 pt-2">
                {batchResults.map((r) => (
                  <div key={r.id} className="rounded-lg border border-subtle bg-surface-2 p-2.5 text-12">
                    <div className="flex items-center gap-2 mb-1">
                      <span className="font-semibold text-primary">{r.node_name || r.node_id}</span>
                      <Badge variant={r.status === "succeeded" ? "success" : "danger"}>{r.status}</Badge>
                      <span className="font-code text-tertiary">{r.duration_ms}ms</span>
                    </div>
                    {r.stdout && <pre className="font-code text-11 text-primary whitespace-pre-wrap">{r.stdout}</pre>}
                    {r.stderr && <pre className="font-code text-11 text-danger-primary whitespace-pre-wrap">{r.stderr}</pre>}
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <div className="text-13 font-semibold text-primary">Create Scheduled Task (Cron / @every)</div>
            <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
              <Input id="t-name" label="Task Name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Disk cleanup" />
              <Input id="t-cmd" label="Command" value={command} onChange={(e) => setCommand(e.target.value)} placeholder="df -h" />
              <Input id="t-cron" label="Schedule" value={cronExpr} onChange={(e) => setCronExpr(e.target.value)} placeholder="0 3 * * * or @every 1h" />
              <Input id="t-grp" label="Target Group" value={targetGroup} onChange={(e) => setTargetGroup(e.target.value)} placeholder="(all nodes)" />
            </div>
            <Button size="sm" variant="secondary" disabled={!name.trim() || !command.trim()} loading={createTaskMut.isPending} onClick={() => createTaskMut.mutate()}>
              Create Task
            </Button>
            {createTaskMut.isError && <p className="text-12 text-danger-primary">{errorMessage(createTaskMut.error, "Failed to create task.")}</p>}
          </div>
        </>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          Read-only view: workspace admins and owners can execute batch commands or manage scheduled tasks.
        </div>
      )}

      {(tasksQuery.isError || runsQuery.isError || runTaskMut.isError || delTaskMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {tasksQuery.isError && <p>{errorMessage(tasksQuery.error, "Failed to load scheduled tasks.")}</p>}
          {runsQuery.isError && <p>{errorMessage(runsQuery.error, "Failed to load task runs.")}</p>}
          {runTaskMut.isError && <p>{errorMessage(runTaskMut.error, "Failed to run task.")}</p>}
          {delTaskMut.isError && <p>{errorMessage(delTaskMut.error, "Failed to delete task.")}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Name</th>
              <th className="text-left px-3 py-2 font-medium">Schedule</th>
              <th className="text-left px-3 py-2 font-medium">Command</th>
              <th className="text-left px-3 py-2 font-medium">Next Run</th>
              <th className="text-right px-3 py-2 font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(tasksQuery.data?.data ?? []).map((t) => (
              <tr key={t.id}>
                <td className="px-3 py-2 font-medium text-primary">{t.name}</td>
                <td className="px-3 py-2 font-code text-secondary">{t.cron_expr || "manual"}</td>
                <td className="px-3 py-2 font-code text-tertiary max-w-xs truncate">{t.command}</td>
                <td className="px-3 py-2 text-tertiary">{t.next_run_at ? new Date(t.next_run_at).toLocaleString() : "-"}</td>
                <td className="px-3 py-2 text-right space-x-1">
                  {canManage && (
                    <>
                      <Button size="sm" variant="ghost" onClick={() => runTaskMut.mutate(t.id)}>Run</Button>
                      <Button size="sm" variant="ghost" onClick={() => delTaskMut.mutate(t.id)}>Delete</Button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3 py-2 border-b border-subtle flex flex-wrap items-center justify-between gap-2">
          <span className="text-12 font-semibold text-primary">Recent Task Runs</span>
          {runsTotal > runsPageSize && (
            <div className="flex items-center gap-2 text-11 text-secondary">
              <span>
                Showing {runs.length === 0 ? 0 : runsOffset + 1}–{runsOffset + runs.length} of {runsTotal}
              </span>
              <Button
                size="xs"
                variant="ghost"
                disabled={runsOffset === 0}
                onClick={() => setRunsOffset((o) => Math.max(0, o - runsPageSize))}
              >
                Prev
              </Button>
              <Button
                size="xs"
                variant="ghost"
                disabled={runsOffset + runs.length >= runsTotal}
                onClick={() => setRunsOffset((o) => o + runsPageSize)}
              >
                Next
              </Button>
            </div>
          )}
        </div>
        <table className="w-full text-12">
          <tbody className="divide-y divide-subtle/60">
            {runs.map((r) => (
              <tr key={r.id}>
                <td className="px-3 py-2 font-medium text-primary">{r.node_name || r.node_id}</td>
                <td className="px-3 py-2 font-code text-tertiary truncate max-w-xs">{r.command}</td>
                <td className="px-3 py-2"><Badge variant={r.status === "succeeded" ? "success" : "danger"}>{r.status}</Badge></td>
                <td className="px-3 py-2 text-tertiary">{formatTimeAgo(r.created_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- 4. Monitors ---

function MonitorsTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [mType, setMType] = useState<"tcp" | "http">("tcp");
  const [target, setTarget] = useState("");
  const [intervalSec, setIntervalSec] = useState(30);

  const listQuery = useQuery({
    queryKey: ["node-monitors", wsId],
    queryFn: () => nodesApi.listMonitors(wsId),
    refetchInterval: (q) => (q.state.error ? false : 10000),
  });
  const createMut = useMutation({
    mutationFn: () => nodesApi.createMonitor(wsId, { name, monitor_type: mType, target, interval_sec: intervalSec, timeout_sec: 5 }),
    onSuccess: () => {
      setName("");
      setTarget("");
      void qc.invalidateQueries({ queryKey: ["node-monitors", wsId] });
    },
  });
  const delMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteMonitor(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-monitors", wsId] }),
  });

  return (
    <div className="space-y-4">
      {canManage ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="text-13 font-semibold text-primary">Add Service Probe</div>
          <div className="grid grid-cols-1 md:grid-cols-5 gap-2 items-end">
            <Input id="m-name" label="Name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Master Health" />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">Type</label>
              <select value={mType} onChange={(e) => setMType(e.target.value as "tcp" | "http")} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="tcp">TCP</option>
                <option value="http">HTTP(S)</option>
              </select>
            </div>
            <div className="md:col-span-2">
              <Input id="m-target" label="Target" value={target} onChange={(e) => setTarget(e.target.value)} placeholder={mType === "tcp" ? "example.com:443" : "https://example.com/healthz"} />
            </div>
            <Input id="m-int" type="number" label="Interval (s)" value={intervalSec} onChange={(e) => setIntervalSec(Number(e.target.value) || 30)} />
          </div>
          <div className="flex items-center gap-3">
            <Button size="sm" variant="primary" disabled={!name.trim() || !target.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              Create Monitor
            </Button>
            {createMut.isError && <span className="text-12 text-danger-primary">{errorMessage(createMut.error, "Failed to create monitor.")}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          Read-only view: workspace admins and owners can create or delete service monitors.
        </div>
      )}

      {(listQuery.isError || delMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {listQuery.isError && <p>{errorMessage(listQuery.error, "Failed to load monitors.")}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, "Failed to delete monitor.")}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Name</th>
              <th className="text-left px-3 py-2 font-medium">Type</th>
              <th className="text-left px-3 py-2 font-medium">Target</th>
              <th className="text-left px-3 py-2 font-medium">24h Uptime</th>
              <th className="text-left px-3 py-2 font-medium">Avg Latency</th>
              <th className="text-left px-3 py-2 font-medium">Last Check</th>
              <th className="text-right px-3 py-2 font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(listQuery.data?.data ?? []).map((m) => (
              <tr key={m.id}>
                <td className="px-3 py-2 font-medium text-primary">{m.name}</td>
                <td className="px-3 py-2 uppercase font-code text-tertiary">{m.monitor_type}</td>
                <td className="px-3 py-2 font-code text-secondary">{m.target}</td>
                <td className="px-3 py-2 font-code">{m.uptime_pct_24h.toFixed(1)}%</td>
                <td className="px-3 py-2 font-code">{m.avg_latency_ms.toFixed(0)} ms</td>
                <td className="px-3 py-2">
                  {m.last_success == null ? (
                    <span className="text-tertiary">Pending</span>
                  ) : (
                    <Badge variant={m.last_success ? "success" : "danger"}>{m.last_success ? "UP" : "DOWN"}</Badge>
                  )}
                </td>
                <td className="px-3 py-2 text-right">
                  {canManage && <Button size="sm" variant="ghost" onClick={() => delMut.mutate(m.id)}>Delete</Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- 5. Alerts ---

function AlertsTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [metric, setMetric] = useState<NodeAlertRule["metric"]>("cpu");
  const [operator, setOperator] = useState<NodeAlertRule["operator"]>("gt");
  const [threshold, setThreshold] = useState(85);
  const [durationSec, setDurationSec] = useState(30);
  const [webhookUrl, setWebhookUrl] = useState("");

  const rulesQuery = useQuery({ queryKey: ["node-alert-rules", wsId], queryFn: () => nodesApi.listAlertRules(wsId) });
  const eventsQuery = useQuery({
    queryKey: ["node-alert-events", wsId],
    queryFn: () => nodesApi.listAlertEvents(wsId),
    refetchInterval: (q) => (q.state.error ? false : 10000),
  });

  const createMut = useMutation({
    mutationFn: () => nodesApi.createAlertRule(wsId, { name, metric, operator, threshold, duration_sec: durationSec, cooldown_sec: 300, webhook_url: webhookUrl }),
    onSuccess: () => {
      setName("");
      void qc.invalidateQueries({ queryKey: ["node-alert-rules", wsId] });
    },
  });
  const delMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteAlertRule(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-alert-rules", wsId] }),
  });
  const resolveMut = useMutation({
    mutationFn: (id: string) => nodesApi.resolveAlertEvent(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-alert-events", wsId] }),
  });

  return (
    <div className="space-y-4">
      {canManage ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="text-13 font-semibold text-primary">Create Alert Rule</div>
          <div className="grid grid-cols-1 md:grid-cols-6 gap-2 items-end">
            <div className="md:col-span-2">
              <Input id="a-name" label="Rule Name" value={name} onChange={(e) => setName(e.target.value)} placeholder="High CPU Usage" />
            </div>
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">Metric</label>
              <select value={metric} onChange={(e) => setMetric(e.target.value as NodeAlertRule["metric"])} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="cpu">CPU %</option>
                <option value="memory">Memory %</option>
                <option value="disk">Disk %</option>
                <option value="load1">Load 1m</option>
                <option value="net_traffic">Net Traffic (B)</option>
                <option value="offline">Node Offline</option>
              </select>
            </div>
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">Op</label>
              <select value={operator} onChange={(e) => setOperator(e.target.value as NodeAlertRule["operator"])} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="gt">&gt;</option>
                <option value="lt">&lt;</option>
                <option value="eq">=</option>
              </select>
            </div>
            <Input id="a-thr" type="number" label="Threshold" value={threshold} onChange={(e) => setThreshold(Number(e.target.value))} />
            <Input id="a-dur" type="number" label="Sustain (s)" value={durationSec} onChange={(e) => setDurationSec(Number(e.target.value))} />
          </div>
          <div className="flex flex-wrap gap-2 items-end">
            <div className="flex-1 min-w-[240px]">
              <Input id="a-wh" label="Webhook URL (optional)" value={webhookUrl} onChange={(e) => setWebhookUrl(e.target.value)} placeholder="https://hooks.example.com/alert" />
            </div>
            <Button size="sm" variant="primary" disabled={!name.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              Create Rule
            </Button>
          </div>
          {createMut.isError && <p className="text-12 text-danger-primary">{errorMessage(createMut.error, "Failed to create alert rule.")}</p>}
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          Read-only view: workspace admins and owners can manage alert rules and resolve alert events.
        </div>
      )}

      {(rulesQuery.isError || eventsQuery.isError || delMut.isError || resolveMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {rulesQuery.isError && <p>{errorMessage(rulesQuery.error, "Failed to load alert rules.")}</p>}
          {eventsQuery.isError && <p>{errorMessage(eventsQuery.error, "Failed to load alert events.")}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, "Failed to delete alert rule.")}</p>}
          {resolveMut.isError && <p>{errorMessage(resolveMut.error, "Failed to resolve alert event.")}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3 py-2 border-b border-subtle text-12 font-semibold text-primary">Alert Rules</div>
        <table className="w-full text-12">
          <tbody className="divide-y divide-subtle/60">
            {(rulesQuery.data?.data ?? []).map((r) => (
              <tr key={r.id}>
                <td className="px-3 py-2 font-medium text-primary">{r.name}</td>
                <td className="px-3 py-2 font-code text-secondary">{r.metric} {r.operator} {r.threshold} (for {r.duration_sec}s)</td>
                <td className="px-3 py-2 text-right">
                  {canManage && <Button size="sm" variant="ghost" onClick={() => delMut.mutate(r.id)}>Delete</Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3 py-2 border-b border-subtle text-12 font-semibold text-primary">Alert Events</div>
        <table className="w-full text-12">
          <tbody className="divide-y divide-subtle/60">
            {(eventsQuery.data?.data ?? []).map((ev) => (
              <tr key={ev.id}>
                <td className="px-3 py-2"><Badge variant={ev.status === "firing" ? "danger" : "success"}>{ev.status}</Badge></td>
                <td className="px-3 py-2 text-primary">{ev.message}</td>
                <td className="px-3 py-2 text-tertiary">{formatTimeAgo(ev.triggered_at)}</td>
                <td className="px-3 py-2 text-right">
                  {canManage && ev.status === "firing" && (
                    <Button size="sm" variant="ghost" onClick={() => resolveMut.mutate(ev.id)}>Resolve</Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- 6. Releases & Auto-Update ---

function ReleasesTab({
  wsId,
  canManage,
  isSystemAdmin,
}: {
  wsId: string;
  canManage: boolean;
  isSystemAdmin: boolean;
}) {
  const qc = useQueryClient();
  const [version, setVersion] = useState("0.1.0");
  const [arch, setArch] = useState<"amd64" | "arm64">("amd64");
  const [notes, setNotes] = useState("");
  const [isLatest, setIsLatest] = useState(true);
  const [msg, setMsg] = useState("");
  const fileRef = useRef<HTMLInputElement>(null);

  const listQuery = useQuery({ queryKey: ["node-releases", wsId], queryFn: () => nodesApi.listReleases(wsId) });
  const delMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteRelease(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-releases", wsId] }),
  });
  const latestMut = useMutation({
    mutationFn: (id: string) => nodesApi.setLatestRelease(wsId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["node-releases", wsId] }),
  });
  const batchUpdMut = useMutation({
    mutationFn: () => nodesApi.batchUpdate(wsId),
    onSuccess: () => setMsg("Batch auto-update dispatched to online nodes."),
  });

  const handleUpload = async () => {
    const f = fileRef.current?.files?.[0];
    if (!f || !version.trim()) return;
    const fd = new FormData();
    fd.append("version", version.trim());
    fd.append("os", "linux");
    fd.append("arch", arch);
    fd.append("release_notes", notes);
    fd.append("is_latest", String(isLatest));
    fd.append("binary", f);
    try {
      await nodesApi.uploadRelease(wsId, fd);
      setMsg(`Uploaded infoflow-agent v${version} (${arch})`);
      if (fileRef.current) fileRef.current.value = "";
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
    } catch (e) {
      setMsg(`Upload failed: ${(e as Error).message}`);
    }
  };

  return (
    <div className="space-y-4">
      {isSystemAdmin ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center justify-between">
            <div className="text-13 font-semibold text-primary">Upload Linux Agent Binary</div>
            {canManage && (
              <Button size="sm" variant="secondary" loading={batchUpdMut.isPending} onClick={() => batchUpdMut.mutate()}>
                <ArrowUpCircle className="h-3.5 w-3.5" />
                Update All Online Nodes
              </Button>
            )}
          </div>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2 items-end">
            <Input id="rel-ver" label="Version" value={version} onChange={(e) => setVersion(e.target.value)} placeholder="0.2.0" />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">Arch</label>
              <select value={arch} onChange={(e) => setArch(e.target.value as "amd64" | "arm64")} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="amd64">linux/amd64</option>
                <option value="arm64">linux/arm64</option>
              </select>
            </div>
            <Input id="rel-notes" label="Release Notes" value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="Bug fixes..." />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">Binary</label>
              <input ref={fileRef} type="file" className="text-11 text-secondary w-full" />
            </div>
          </div>
          <div className="flex items-center gap-4">
            <label className="inline-flex items-center gap-1.5 text-12 text-secondary">
              <input type="checkbox" checked={isLatest} onChange={(e) => setIsLatest(e.target.checked)} />
              Mark as latest
            </label>
            <Button size="sm" variant="primary" onClick={() => void handleUpload()}>
              <Upload className="h-3.5 w-3.5" />
              Upload Release
            </Button>
            {msg && <span className="text-12 text-secondary">{msg}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary flex flex-wrap items-center justify-between gap-2">
          <span>Only instance system admins can upload, promote, or delete global agent releases.</span>
          {canManage && (
            <Button size="sm" variant="secondary" loading={batchUpdMut.isPending} onClick={() => batchUpdMut.mutate()}>
              <ArrowUpCircle className="h-3.5 w-3.5" />
              Update All Online Nodes
            </Button>
          )}
        </div>
      )}

      {!isSystemAdmin && msg && <p className="text-12 text-secondary">{msg}</p>}

      {(listQuery.isError || delMut.isError || latestMut.isError || batchUpdMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {listQuery.isError && <p>{errorMessage(listQuery.error, "Failed to load releases.")}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, "Failed to delete release.")}</p>}
          {latestMut.isError && <p>{errorMessage(latestMut.error, "Failed to set latest release.")}</p>}
          {batchUpdMut.isError && <p>{errorMessage(batchUpdMut.error, "Failed to dispatch batch update.")}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Version</th>
              <th className="text-left px-3 py-2 font-medium">Platform</th>
              <th className="text-left px-3 py-2 font-medium">Size</th>
              <th className="text-left px-3 py-2 font-medium">SHA-256</th>
              <th className="text-right px-3 py-2 font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(listQuery.data?.data ?? []).map((rel) => (
              <tr key={rel.id}>
                <td className="px-3 py-2 font-code font-medium text-primary">
                  v{rel.version} {rel.is_latest && <Badge variant="success">latest</Badge>}
                </td>
                <td className="px-3 py-2 font-code text-secondary">{rel.os}/{rel.arch}</td>
                <td className="px-3 py-2 font-code text-tertiary">{formatBytes(rel.size_bytes)}</td>
                <td className="px-3 py-2 font-code text-tertiary">{rel.sha256.slice(0, 16)}...</td>
                <td className="px-3 py-2 text-right space-x-1">
                  {isSystemAdmin && (
                    <>
                      {!rel.is_latest && <Button size="sm" variant="ghost" onClick={() => latestMut.mutate(rel.id)}>Set Latest</Button>}
                      <Button size="sm" variant="ghost" onClick={() => delMut.mutate(rel.id)}>
                        <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                      </Button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- 7. Audit Logs ---

function AuditTab({ wsId }: { wsId: string }) {
  const [action, setAction] = useState("");
  const [offset, setOffset] = useState(0);
  const pageSize = 100;
  const logsQuery = useQuery({
    queryKey: ["node-audit-logs", wsId, action, offset],
    queryFn: () => nodesApi.listAuditLogs(wsId, { action: action || undefined, limit: pageSize, offset }),
  });
  const logs = logsQuery.data?.data ?? [];
  const logsTotal = logsQuery.data?.meta?.total ?? logs.length;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <input
            value={action}
            onChange={(e) => {
              setAction(e.target.value);
              setOffset(0);
            }}
            placeholder="Filter by action (e.g. enroll, exec, terminal)..."
            className="h-8 w-72 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          />
          <Button size="sm" variant="secondary" onClick={() => void logsQuery.refetch()}>
            <RefreshCw className="h-3.5 w-3.5" />
            Refresh
          </Button>
        </div>
        {logsTotal > pageSize && (
          <div className="flex items-center gap-2 text-11 text-secondary">
            <span>
              Showing {logs.length === 0 ? 0 : offset + 1}–{offset + logs.length} of {logsTotal}
            </span>
            <Button
              size="xs"
              variant="ghost"
              disabled={offset === 0}
              onClick={() => setOffset((o) => Math.max(0, o - pageSize))}
            >
              Prev
            </Button>
            <Button
              size="xs"
              variant="ghost"
              disabled={offset + logs.length >= logsTotal}
              onClick={() => setOffset((o) => o + pageSize)}
            >
              Next
            </Button>
          </div>
        )}
      </div>
      {logsQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(logsQuery.error, "Failed to load audit logs.")}
        </div>
      )}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Time</th>
              <th className="text-left px-3 py-2 font-medium">Action</th>
              <th className="text-left px-3 py-2 font-medium">Node</th>
              <th className="text-left px-3 py-2 font-medium">Target</th>
              <th className="text-left px-3 py-2 font-medium">Actor</th>
              <th className="text-left px-3 py-2 font-medium">IP</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(logsQuery.data?.data ?? []).map((log) => (
              <tr key={log.id}>
                <td className="px-3 py-1.5 text-tertiary whitespace-nowrap">{new Date(log.created_at).toLocaleString()}</td>
                <td className="px-3 py-1.5 font-code text-accent-primary">{log.action}</td>
                <td className="px-3 py-1.5 text-primary">{log.node_name || "-"}</td>
                <td className="px-3 py-1.5 font-code text-secondary max-w-xs truncate">{log.target}</td>
                <td className="px-3 py-1.5 text-tertiary">{log.actor_name || "system/agent"}</td>
                <td className="px-3 py-1.5 font-code text-tertiary">{log.source_ip || "-"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
