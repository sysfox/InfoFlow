import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  ArrowLeft,
  ArrowUpCircle,
  Cpu,
  Download,
  FileText,
  Folder,
  FolderPlus,
  HardDrive,
  Play,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  ShieldOff,
  Terminal,
  Trash2,
  Upload,
} from "lucide-react";
import { api } from "../../api/client";
import { nodesApi } from "./api";
import { NodeTerminal } from "./NodeTerminal";
import { MetricChart } from "./MetricChart";
import { formatBytes, formatSpeed, formatTimeAgo, formatUptime, usageBarColor } from "./utils";
import type { ManagedNode, NodeTaskRun, RemoteFileEntry, RemoteProcess, RemoteService, Workspace } from "../../types/api";
import { Badge, Button, cn, Input, Modal, Spinner } from "../../components/ui";

type DetailTab = "overview" | "terminal" | "exec" | "files" | "processes";

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodeDetailPage() {
  const { wsId = "", nodeId = "" } = useParams<{ wsId: string; nodeId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [tab, setTab] = useState<DetailTab>("overview");
  const [range, setRange] = useState<"15m" | "1h" | "6h" | "24h" | "7d">("1h");
  const [feedback, setFeedback] = useState<string>("");

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const role = workspaceQuery.data?.role;
  const isGuest = role === "guest";
  const canManage = role === "owner" || role === "admin";

  useEffect(() => {
    if (!canManage && tab !== "overview") {
      setTab("overview");
    }
  }, [canManage, tab]);

  const nodeQuery = useQuery({
    queryKey: ["node", wsId, nodeId],
    queryFn: () => nodesApi.getNode(wsId, nodeId),
    enabled: Boolean(wsId && nodeId) && !workspaceQuery.isLoading && !isGuest,
    refetchInterval: (q) => (q.state.error ? false : 3000),
  });

  const metricsQuery = useQuery({
    queryKey: ["node-metrics", wsId, nodeId, range],
    queryFn: () => nodesApi.getMetrics(wsId, nodeId, range),
    enabled: Boolean(wsId && nodeId && tab === "overview") && !workspaceQuery.isLoading && !isGuest,
    refetchInterval: (q) => (q.state.error ? false : 10000),
  });

  const updateMutation = useMutation({
    mutationFn: () => nodesApi.triggerUpdate(wsId, nodeId),
    onSuccess: () => {
      setFeedback("Auto-update command dispatched to agent.");
      void queryClient.invalidateQueries({ queryKey: ["node", wsId, nodeId] });
    },
    onError: (e: Error) => setFeedback(`Update error: ${e.message}`),
  });

  const powerMutation = useMutation({
    mutationFn: (action: "restart_agent" | "reboot" | "shutdown" | "uninstall") =>
      nodesApi.powerAction(wsId, nodeId, action),
    onSuccess: (_d, action) => {
      setFeedback(`Power action '${action}' dispatched.`);
    },
    onError: (e: Error) => setFeedback(`Power error: ${e.message}`),
  });

  const revokeMutation = useMutation({
    mutationFn: () => nodesApi.revokeNode(wsId, nodeId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["node", wsId, nodeId] });
      void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
      setFeedback("Node credentials revoked.");
    },
    onError: (e: Error) => setFeedback(`Revoke error: ${e.message}`),
  });

  const deleteMutation = useMutation({
    mutationFn: () => nodesApi.deleteNode(wsId, nodeId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
      navigate(`/w/${wsId}/nodes`, { replace: true });
    },
    onError: (e: Error) => setFeedback(`Delete error: ${e.message}`),
  });

  const node = nodeQuery.data;

  if (workspaceQuery.isLoading || nodeQuery.isLoading) {
    return (
      <div className="p-12 flex justify-center">
        <Spinner size="lg" label="Loading node..." />
      </div>
    );
  }
  if (workspaceQuery.isError) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          Back to nodes
        </Link>
        <p className="text-14 text-danger-primary">
          {errorMessage(workspaceQuery.error, "Failed to load workspace permissions.")}
        </p>
      </div>
    );
  }
  if (isGuest) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          Back to workspace
        </Link>
        <p className="text-14 text-danger-primary">Guest members do not have access to workspace sub-nodes.</p>
      </div>
    );
  }
  if (nodeQuery.isError || !node) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          Back to nodes
        </Link>
        <p className="text-14 text-danger-primary">
          {nodeQuery.isError ? errorMessage(nodeQuery.error, "Failed to load node.") : "Node not found."}
        </p>
      </div>
    );
  }

  const m = node.latest_metrics;
  const statusVariant = node.status === "online" ? "success" : node.status === "revoked" ? "danger" : "neutral";

  return (
    <div className="p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-1 min-w-0">
          <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1 text-12 text-tertiary hover:text-primary">
            <ArrowLeft className="h-3.5 w-3.5" />
            All nodes
          </Link>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-20 font-semibold text-primary truncate">{node.name}</h1>
            <Badge
              variant={statusVariant}
              dotColor={node.status === "online" ? "var(--bg-success-primary)" : node.status === "revoked" ? "var(--bg-danger-primary)" : undefined}
            >
              {node.status}
            </Badge>
            <span className="rounded bg-layer-2 px-1.5 py-0.5 text-11 font-code text-secondary">
              v{node.agent_version || "?"}
            </span>
            <span className="rounded bg-layer-2 px-1.5 py-0.5 text-11 font-code text-tertiary">
              {node.arch || "linux"}
            </span>
          </div>
          <p className="text-12 text-secondary">
            {node.hostname} · {node.os_name || "Linux"} · {node.public_ip || node.ip_addresses?.[0] || "-"} · Last seen {formatTimeAgo(node.last_seen_at)}
          </p>
        </div>

        {canManage && (
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              disabled={node.status !== "online"}
              loading={updateMutation.isPending}
              onClick={() => updateMutation.mutate()}
            >
              <ArrowUpCircle className="h-3.5 w-3.5" />
              Update Agent
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={node.status !== "online"}
              onClick={() => powerMutation.mutate("restart_agent")}
            >
              <RotateCcw className="h-3.5 w-3.5" />
              Restart Agent
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={node.status !== "online"}
              onClick={() => {
                if (window.confirm(`Reboot node '${node.name}'?`)) powerMutation.mutate("reboot");
              }}
            >
              <Power className="h-3.5 w-3.5" />
              Reboot
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={node.status === "revoked"}
              onClick={() => {
                if (window.confirm(`Revoke credentials for '${node.name}'? It will be disconnected immediately.`)) {
                  revokeMutation.mutate();
                }
              }}
            >
              <ShieldOff className="h-3.5 w-3.5" />
              Revoke
            </Button>
            <Button
              size="sm"
              variant="danger"
              onClick={() => {
                if (window.confirm(`Permanently delete '${node.name}'?`)) deleteMutation.mutate();
              }}
            >
              <Trash2 className="h-3.5 w-3.5" />
              Delete
            </Button>
          </div>
        )}
      </div>

      {feedback && (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2 text-12 text-secondary flex items-center justify-between">
          <span>{feedback}</span>
          <button type="button" className="text-tertiary hover:text-primary" onClick={() => setFeedback("")}>
            Dismiss
          </button>
        </div>
      )}

      {/* Tabs */}
      <div className="flex items-center gap-1 border-b border-subtle overflow-x-auto">
        {(
          [
            { id: "overview", label: "Overview", icon: Activity, adminOnly: false },
            { id: "terminal", label: "WebSSH Terminal", icon: Terminal, adminOnly: true },
            { id: "exec", label: "Remote Exec", icon: Play, adminOnly: true },
            { id: "files", label: "Files", icon: Folder, adminOnly: true },
            { id: "processes", label: "Processes & Services", icon: Cpu, adminOnly: true },
          ] as const
        )
          .filter((t) => !t.adminOnly || canManage)
          .map((t) => {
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

      {tab === "overview" && (
        <div className="space-y-5">
          {/* Quick live bars */}
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
            <StatBar label="CPU Usage" pct={m?.cpu_percent ?? 0} detail={`${node.cpu_cores} vCPU · Load ${m ? `${m.load1.toFixed(2)} / ${m.load5.toFixed(2)}` : "-"}`} />
            <StatBar
              label="Memory"
              pct={m?.mem_percent ?? 0}
              detail={`${formatBytes(m?.mem_used_bytes)} / ${formatBytes(node.mem_total_bytes)}`}
            />
            <StatBar
              label="Disk (/)"
              pct={m?.disk_percent ?? 0}
              detail={`${formatBytes(m?.disk_used_bytes)} / ${formatBytes(node.disk_total_bytes)}`}
            />
            <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
              <div className="text-12 text-secondary">Network &amp; Uptime</div>
              <div className="text-13 font-code text-primary">
                ↓ {formatSpeed(m?.net_in_speed)} · ↑ {formatSpeed(m?.net_out_speed)}
              </div>
              <div className="text-11 text-tertiary">
                Total ↓ {formatBytes(node.net_total_in)} / ↑ {formatBytes(node.net_total_out)} · Up {formatUptime(m?.uptime_sec)}
              </div>
            </div>
          </div>

          {/* Range selector + charts */}
          <div className="flex items-center justify-between">
            <h2 className="text-14 font-semibold text-primary">Telemetry History</h2>
            <div className="flex items-center gap-1 rounded-lg bg-surface-2 p-0.5 border border-subtle">
              {(["15m", "1h", "6h", "24h", "7d"] as const).map((r) => (
                <button
                  key={r}
                  type="button"
                  onClick={() => setRange(r)}
                  className={cn(
                    "px-2.5 py-1 text-11 rounded-md font-medium transition-colors",
                    range === r ? "bg-surface-1 text-primary shadow-sm" : "text-tertiary hover:text-primary"
                  )}
                >
                  {r}
                </button>
              ))}
            </div>
          </div>

          {metricsQuery.isError && (
            <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
              {errorMessage(metricsQuery.error, "Failed to load telemetry history.")}
            </div>
          )}

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <MetricChart
              title="CPU & Memory (%)"
              points={metricsQuery.data ?? []}
              maxValue={100}
              formatValue={(v) => `${v.toFixed(0)}%`}
              series={[
                { label: "CPU", color: "#3b82f6", accessor: (p) => p.cpu_percent },
                { label: "Mem", color: "#10b981", accessor: (p) => p.mem_percent },
              ]}
            />
            <MetricChart
              title="Network Speed"
              points={metricsQuery.data ?? []}
              formatValue={(v) => formatSpeed(v)}
              series={[
                { label: "RX", color: "#06b6d4", accessor: (p) => p.net_in_speed },
                { label: "TX", color: "#f59e0b", accessor: (p) => p.net_out_speed },
              ]}
            />
            <MetricChart
              title="Load Average"
              points={metricsQuery.data ?? []}
              formatValue={(v) => v.toFixed(2)}
              series={[
                { label: "1m", color: "#8b5cf6", accessor: (p) => p.load1 },
                { label: "5m", color: "#ec4899", accessor: (p) => p.load5 },
                { label: "15m", color: "#64748b", accessor: (p) => p.load15 },
              ]}
            />
            <MetricChart
              title="Disk I/O Speed"
              points={metricsQuery.data ?? []}
              formatValue={(v) => formatSpeed(v)}
              series={[
                { label: "Read", color: "#22c55e", accessor: (p) => p.disk_read_speed },
                { label: "Write", color: "#ef4444", accessor: (p) => p.disk_write_speed },
              ]}
            />
          </div>

          {/* Host spec + Disks */}
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <NodeSpecsCard node={node} />
            <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
              <div className="flex items-center gap-2 text-13 font-semibold text-primary">
                <HardDrive className="h-4 w-4 text-accent-primary" />
                Mounted Disks
              </div>
              {(m?.disks ?? []).length === 0 ? (
                <p className="text-12 text-tertiary">No disk mount telemetry reported yet.</p>
              ) : (
                <div className="space-y-2.5">
                  {(m?.disks ?? []).map((d) => (
                    <div key={d.mount_point} className="space-y-1">
                      <div className="flex items-center justify-between text-12">
                        <span className="font-code text-primary truncate">{d.mount_point}</span>
                        <span className="text-tertiary">
                          {formatBytes(d.used_bytes)} / {formatBytes(d.total_bytes)} ({d.used_percent.toFixed(1)}%)
                        </span>
                      </div>
                      <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                        <div className={cn("h-full rounded-full", usageBarColor(d.used_percent))} style={{ width: `${Math.min(100, d.used_percent)}%` }} />
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {canManage && tab === "terminal" && (
        <NodeTerminal
          wsId={wsId}
          nodeId={nodeId}
          nodeName={node.name}
          disabled={node.status !== "online" || !node.allow_terminal}
        />
      )}

      {canManage && tab === "exec" && <ExecPanel wsId={wsId} nodeId={nodeId} disabled={node.status !== "online" || !node.allow_remote_exec} />}
      {canManage && tab === "files" && <FilesPanel wsId={wsId} nodeId={nodeId} disabled={node.status !== "online" || !node.allow_file_manage} />}
      {canManage && tab === "processes" && <ProcessesPanel wsId={wsId} nodeId={nodeId} disabled={node.status !== "online"} />}
    </div>
  );
}

function StatBar({ label, pct, detail }: { label: string; pct: number; detail: string }) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
      <div className="flex items-center justify-between">
        <span className="text-12 text-secondary">{label}</span>
        <span className="text-14 font-code font-semibold text-primary">{pct.toFixed(1)}%</span>
      </div>
      <div className="h-2 rounded-full bg-layer-2 overflow-hidden">
        <div className={cn("h-full rounded-full transition-all", usageBarColor(pct))} style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
      <div className="text-11 text-tertiary truncate">{detail}</div>
    </div>
  );
}

function NodeSpecsCard({ node }: { node: ManagedNode }) {
  const m = node.latest_metrics;
  const rows: [string, string][] = [
    ["Hostname", node.hostname || "-"],
    ["OS", `${node.os_name || "-"} ${node.os_version || ""}`.trim()],
    ["Kernel", node.kernel_version || "-"],
    ["CPU", `${node.cpu_model || "Unknown"} (${node.cpu_cores} cores)`],
    ["Virtualization", node.virtualization || "-"],
    ["Local IPs", node.ip_addresses?.join(", ") || "-"],
    ["Public IP", node.public_ip || "-"],
    ["TCP / UDP / Procs", `${m?.tcp_conns ?? 0} / ${m?.udp_conns ?? 0} / ${m?.process_count ?? 0}`],
    ["Group", node.node_group],
    ["Capabilities", [node.allow_remote_exec && "exec", node.allow_terminal && "pty", node.allow_file_manage && "files", node.auto_update && "auto-update"].filter(Boolean).join(", ") || "read-only"],
  ];
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2.5">
      <div className="text-13 font-semibold text-primary">Host Specifications</div>
      <dl className="divide-y divide-subtle/60 text-12">
        {rows.map(([k, v]) => (
          <div key={k} className="flex items-start justify-between gap-4 py-1.5">
            <dt className="text-tertiary shrink-0">{k}</dt>
            <dd className="text-primary font-code text-right break-all">{v}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

function ExecPanel({ wsId, nodeId, disabled }: { wsId: string; nodeId: string; disabled: boolean }) {
  const [command, setCommand] = useState("uname -a && uptime && free -h");
  const [workingDir, setWorkingDir] = useState("");
  const [timeoutSec, setTimeoutSec] = useState(30);
  const [lastRun, setLastRun] = useState<NodeTaskRun | null>(null);
  const queryClient = useQueryClient();

  const historyQuery = useQuery({
    queryKey: ["node-runs", wsId, nodeId],
    queryFn: () => nodesApi.listTaskRuns(wsId, { node_id: nodeId, limit: 20 }),
  });

  const execMut = useMutation({
    mutationFn: () => nodesApi.execCommand(wsId, nodeId, { command, working_dir: workingDir, timeout_sec: timeoutSec }),
    onSuccess: (run) => {
      setLastRun(run);
      void queryClient.invalidateQueries({ queryKey: ["node-runs", wsId, nodeId] });
    },
  });

  return (
    <div className="space-y-4">
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <div className="text-13 font-semibold text-primary">Execute Shell Command</div>
        <textarea
          rows={3}
          value={command}
          onChange={(e) => setCommand(e.target.value)}
          disabled={disabled}
          placeholder="Enter shell command..."
          className="w-full rounded-lg border border-subtle bg-layer-1 px-3 py-2 font-code text-12 text-primary focus:outline-none focus:border-accent-primary"
        />
        <div className="flex flex-wrap items-end gap-3">
          <div className="w-60">
            <Input id="exec-wd" label="Working dir (optional)" value={workingDir} onChange={(e) => setWorkingDir(e.target.value)} placeholder="/root" />
          </div>
          <div className="w-28">
            <Input id="exec-timeout" type="number" label="Timeout (s)" value={timeoutSec} onChange={(e) => setTimeoutSec(Number(e.target.value) || 30)} />
          </div>
          <Button variant="primary" disabled={disabled || !command.trim()} loading={execMut.isPending} onClick={() => execMut.mutate()}>
            <Play className="h-3.5 w-3.5" />
            Run Command
          </Button>
        </div>
        {execMut.isError && <p className="text-12 text-danger-primary">{(execMut.error as Error).message}</p>}
      </div>

      {lastRun && (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
          <div className="flex items-center gap-2 text-12">
            <Badge variant={lastRun.status === "succeeded" ? "success" : "danger"}>{lastRun.status}</Badge>
            <span className="font-code text-tertiary">exit={lastRun.exit_code ?? "-"}</span>
            <span className="font-code text-tertiary">{lastRun.duration_ms}ms</span>
          </div>
          {lastRun.stdout && (
            <pre className="rounded-lg bg-[#0d1117] text-[#e6edf3] p-3 text-12 font-code overflow-x-auto whitespace-pre-wrap">{lastRun.stdout}</pre>
          )}
          {lastRun.stderr && (
            <pre className="rounded-lg bg-danger-subtle text-danger-primary p-3 text-12 font-code overflow-x-auto whitespace-pre-wrap">{lastRun.stderr}</pre>
          )}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
        <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">Recent Executions</div>
        {historyQuery.isError && (
          <div className="px-4 py-2.5 text-12 text-danger-primary bg-danger-subtle border-b border-danger-subtle">
            {errorMessage(historyQuery.error, "Failed to load execution history.")}
          </div>
        )}
        <div className="divide-y divide-subtle/60">
          {(historyQuery.data?.data ?? []).map((r) => (
            <button
              key={r.id}
              type="button"
              onClick={() => setLastRun(r)}
              className="w-full text-left px-4 py-2.5 hover:bg-layer-transparent-hover flex items-center justify-between gap-3 text-12"
            >
              <span className="font-code text-primary truncate">{r.command}</span>
              <div className="flex items-center gap-2 shrink-0">
                <Badge variant={r.status === "succeeded" ? "success" : r.status === "timeout" ? "warning" : "danger"}>{r.status}</Badge>
                <span className="text-11 text-tertiary">{formatTimeAgo(r.created_at)}</span>
              </div>
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}

function FilesPanel({ wsId, nodeId, disabled }: { wsId: string; nodeId: string; disabled: boolean }) {
  const [currentPath, setCurrentPath] = useState("/");
  const [pathInput, setPathInput] = useState("/");
  const [editing, setEditing] = useState<{ path: string; content: string } | null>(null);
  const [mkdirName, setMkdirName] = useState("");
  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [msg, setMsg] = useState("");
  const fileInputRef = useRef<HTMLInputElement>(null);

  const listQuery = useQuery({
    queryKey: ["node-files", wsId, nodeId, currentPath],
    queryFn: () => nodesApi.listFiles(wsId, nodeId, currentPath),
    enabled: !disabled,
  });

  const navigateTo = (p: string) => {
    setCurrentPath(p);
    setPathInput(p);
  };

  const goParent = () => {
    if (currentPath === "/") return;
    const parts = currentPath.split("/").filter(Boolean);
    parts.pop();
    navigateTo("/" + parts.join("/"));
  };

  const openFile = async (entry: RemoteFileEntry) => {
    if (entry.is_dir) {
      navigateTo(entry.path);
      return;
    }
    try {
      const res = await nodesApi.readFile(wsId, nodeId, entry.path);
      if (res.is_text && typeof res.content_text === "string") {
        setEditing({ path: res.path, content: res.content_text });
      } else {
        setMsg(`${entry.name} is binary (${formatBytes(res.size)}). Use Download instead.`);
      }
    } catch (e) {
      setMsg(`Failed to read file: ${(e as Error).message}`);
    }
  };

  const saveMut = useMutation({
    mutationFn: () => nodesApi.writeFile(wsId, nodeId, { path: editing!.path, content: editing!.content }),
    onSuccess: () => {
      setMsg(`Saved ${editing?.path}`);
      setEditing(null);
      void listQuery.refetch();
    },
    onError: (e: Error) => setMsg(`Save error: ${e.message}`),
  });

  const mkdirMut = useMutation({
    mutationFn: () => {
      const target = currentPath === "/" ? `/${mkdirName}` : `${currentPath}/${mkdirName}`;
      return nodesApi.mkdirFile(wsId, nodeId, target);
    },
    onSuccess: () => {
      setMkdirOpen(false);
      setMkdirName("");
      void listQuery.refetch();
    },
    onError: (e: Error) => setMsg(`Create folder error: ${e.message}`),
  });

  const delMut = useMutation({
    mutationFn: (p: string) => nodesApi.deleteFile(wsId, nodeId, p),
    onSuccess: () => void listQuery.refetch(),
    onError: (e: Error) => setMsg(`Delete error: ${e.message}`),
  });

  if (disabled) {
    return <div className="p-8 text-center text-13 text-secondary">File manager unavailable (node offline or disabled).</div>;
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="secondary" onClick={goParent} disabled={currentPath === "/"}>
          Up
        </Button>
        <input
          value={pathInput}
          onChange={(e) => setPathInput(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && navigateTo(pathInput || "/")}
          className="flex-1 min-w-[200px] h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 font-code text-primary"
        />
        <Button size="sm" variant="secondary" onClick={() => navigateTo(pathInput || "/")}>
          Go
        </Button>
        <Button size="sm" variant="secondary" onClick={() => void listQuery.refetch()}>
          <RefreshCw className="h-3.5 w-3.5" />
          Refresh
        </Button>
        <Button size="sm" variant="secondary" onClick={() => setMkdirOpen(true)}>
          <FolderPlus className="h-3.5 w-3.5" />
          New Folder
        </Button>
        <input
          ref={fileInputRef}
          type="file"
          className="hidden"
          onChange={async (e) => {
            const f = e.target.files?.[0];
            if (!f) return;
            const dest = currentPath === "/" ? `/${f.name}` : `${currentPath}/${f.name}`;
            try {
              await nodesApi.uploadFile(wsId, nodeId, dest, f);
              setMsg(`Uploaded ${dest}`);
              void listQuery.refetch();
            } catch (err) {
              setMsg(`Upload error: ${(err as Error).message}`);
            }
            e.target.value = "";
          }}
        />
        <Button size="sm" variant="primary" onClick={() => fileInputRef.current?.click()}>
          <Upload className="h-3.5 w-3.5" />
          Upload
        </Button>
      </div>

      {msg && <p className="text-12 text-secondary">{msg}</p>}
      {listQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(listQuery.error, "Failed to list directory.")}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">Name</th>
              <th className="text-left px-3 py-2 font-medium">Size</th>
              <th className="text-left px-3 py-2 font-medium">Mode</th>
              <th className="text-right px-3 py-2 font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(listQuery.data?.entries ?? []).map((entry) => (
              <tr key={entry.path} className="hover:bg-layer-transparent-hover">
                <td className="px-3 py-2">
                  <button
                    type="button"
                    onClick={() => void openFile(entry)}
                    className="inline-flex items-center gap-2 text-primary hover:text-accent-primary font-code"
                  >
                    {entry.is_dir ? <Folder className="h-4 w-4 text-accent-primary" /> : <FileText className="h-4 w-4 text-tertiary" />}
                    {entry.name}
                  </button>
                </td>
                <td className="px-3 py-2 text-tertiary font-code">{entry.is_dir ? "-" : formatBytes(entry.size)}</td>
                <td className="px-3 py-2 text-tertiary font-code">{entry.mode}</td>
                <td className="px-3 py-2 text-right space-x-1">
                  {!entry.is_dir && (
                    <button
                      type="button"
                      onClick={() => {
                        void nodesApi.downloadFile(wsId, nodeId, entry.path, entry.name).catch((err) => {
                          setMsg(`Download error: ${(err as Error).message}`);
                        });
                      }}
                      className="inline-flex items-center gap-1 rounded px-2 py-1 text-11 text-secondary hover:bg-layer-2"
                    >
                      <Download className="h-3 w-3" />
                      Download
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => {
                      if (window.confirm(`Delete ${entry.path}?`)) delMut.mutate(entry.path);
                    }}
                    className="inline-flex items-center gap-1 rounded px-2 py-1 text-11 text-danger-primary hover:bg-danger-subtle"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <Modal
        open={Boolean(editing)}
        onClose={() => setEditing(null)}
        title={editing?.path ?? "Edit file"}
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditing(null)}>Cancel</Button>
            <Button variant="primary" loading={saveMut.isPending} onClick={() => saveMut.mutate()}>
              <Save className="h-3.5 w-3.5" />
              Save File
            </Button>
          </>
        }
      >
        <textarea
          rows={16}
          value={editing?.content ?? ""}
          onChange={(e) => editing && setEditing({ ...editing, content: e.target.value })}
          className="w-full rounded-lg border border-subtle bg-[#0d1117] text-[#e6edf3] p-3 font-code text-12"
        />
      </Modal>

      <Modal
        open={mkdirOpen}
        onClose={() => setMkdirOpen(false)}
        title="Create Directory"
        footer={
          <>
            <Button variant="ghost" onClick={() => setMkdirOpen(false)}>Cancel</Button>
            <Button variant="primary" loading={mkdirMut.isPending} disabled={!mkdirName.trim()} onClick={() => mkdirMut.mutate()}>
              Create
            </Button>
          </>
        }
      >
        <Input id="mkdir-name" label="Folder name" value={mkdirName} onChange={(e) => setMkdirName(e.target.value)} autoFocus />
      </Modal>
    </div>
  );
}

function ProcessesPanel({ wsId, nodeId, disabled }: { wsId: string; nodeId: string; disabled: boolean }) {
  const [filter, setFilter] = useState("");
  const procsQuery = useQuery({
    queryKey: ["node-procs", wsId, nodeId],
    queryFn: () => nodesApi.listProcesses(wsId, nodeId),
    enabled: !disabled,
  });
  const svcsQuery = useQuery({
    queryKey: ["node-svcs", wsId, nodeId],
    queryFn: () => nodesApi.listServices(wsId, nodeId),
    enabled: !disabled,
  });

  const sigMut = useMutation({
    mutationFn: ({ pid, signal }: { pid: number; signal: string }) => nodesApi.signalProcess(wsId, nodeId, pid, signal),
    onSuccess: () => void procsQuery.refetch(),
  });
  const svcMut = useMutation({
    mutationFn: ({ name, action }: { name: string; action: string }) => nodesApi.controlService(wsId, nodeId, name, action),
    onSuccess: () => void svcsQuery.refetch(),
  });

  if (disabled) {
    return <div className="p-8 text-center text-13 text-secondary">Node is offline.</div>;
  }

  const procs: RemoteProcess[] = (procsQuery.data ?? []).filter(
    (p) => !filter || p.name.toLowerCase().includes(filter.toLowerCase()) || p.cmdline.toLowerCase().includes(filter.toLowerCase())
  );
  const svcs: RemoteService[] = (svcsQuery.data ?? []).filter(
    (s) => !filter || s.name.toLowerCase().includes(filter.toLowerCase())
  );

  return (
    <div className="space-y-5">
      <div className="flex items-center gap-2">
        <Input id="proc-filter" placeholder="Filter processes or services..." value={filter} onChange={(e) => setFilter(e.target.value)} />
        <Button size="sm" variant="secondary" onClick={() => { void procsQuery.refetch(); void svcsQuery.refetch(); }}>
          Refresh
        </Button>
      </div>

      {(procsQuery.isError || svcsQuery.isError || sigMut.isError || svcMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {procsQuery.isError && <p>{errorMessage(procsQuery.error, "Failed to load processes.")}</p>}
          {svcsQuery.isError && <p>{errorMessage(svcsQuery.error, "Failed to load services.")}</p>}
          {sigMut.isError && <p>{errorMessage(sigMut.error, "Failed to send signal.")}</p>}
          {svcMut.isError && <p>{errorMessage(svcMut.error, "Failed to control service.")}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">Processes ({procs.length})</div>
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">PID</th>
              <th className="text-left px-3 py-2 font-medium">Name</th>
              <th className="text-left px-3 py-2 font-medium">RSS</th>
              <th className="text-left px-3 py-2 font-medium">Command</th>
              <th className="text-right px-3 py-2 font-medium">Signal</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {procs.slice(0, 80).map((p) => (
              <tr key={p.pid} className="hover:bg-layer-transparent-hover">
                <td className="px-3 py-1.5 font-code text-tertiary">{p.pid}</td>
                <td className="px-3 py-1.5 font-medium text-primary">{p.name}</td>
                <td className="px-3 py-1.5 font-code text-secondary">{formatBytes(p.rss_bytes)}</td>
                <td className="px-3 py-1.5 font-code text-tertiary max-w-md truncate">{p.cmdline}</td>
                <td className="px-3 py-1.5 text-right space-x-1">
                  {p.pid > 1 && (
                    <>
                      <button type="button" onClick={() => sigMut.mutate({ pid: p.pid, signal: "SIGTERM" })} className="rounded px-1.5 py-0.5 text-10 text-warning-primary hover:bg-warning-subtle">
                        TERM
                      </button>
                      <button type="button" onClick={() => window.confirm(`SIGKILL PID ${p.pid}?`) && sigMut.mutate({ pid: p.pid, signal: "SIGKILL" })} className="rounded px-1.5 py-0.5 text-10 text-danger-primary hover:bg-danger-subtle">
                        KILL
                      </button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {svcs.length > 0 && (
        <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
          <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">systemd Services ({svcs.length})</div>
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">Unit</th>
                <th className="text-left px-3 py-2 font-medium">State</th>
                <th className="text-left px-3 py-2 font-medium">Description</th>
                <th className="text-right px-3 py-2 font-medium">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {svcs.slice(0, 80).map((s) => (
                <tr key={s.name} className="hover:bg-layer-transparent-hover">
                  <td className="px-3 py-1.5 font-code text-primary">{s.name}</td>
                  <td className="px-3 py-1.5">
                    <Badge variant={s.active_state === "active" ? "success" : "neutral"}>{s.active_state}/{s.sub_state}</Badge>
                  </td>
                  <td className="px-3 py-1.5 text-tertiary truncate max-w-md">{s.description}</td>
                  <td className="px-3 py-1.5 text-right space-x-1 whitespace-nowrap">
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "start" })} className="rounded px-1.5 py-0.5 text-10 text-success-primary hover:bg-success-subtle">Start</button>
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "restart" })} className="rounded px-1.5 py-0.5 text-10 text-accent-primary hover:bg-accent-subtle">Restart</button>
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "stop" })} className="rounded px-1.5 py-0.5 text-10 text-danger-primary hover:bg-danger-subtle">Stop</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
