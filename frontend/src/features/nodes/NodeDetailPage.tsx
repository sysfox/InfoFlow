import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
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
  Plus,
  Power,
  Printer,
  RefreshCw,
  RotateCcw,
  Save,
  Terminal,
  Trash2,
  Upload,
} from "lucide-react";
import { api } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { mergeHistoryWithLiveTail, useTelemetryStream } from "../../hooks/useTelemetryStream";
import { nodesApi } from "./api";
import { computeApi } from "../compute/api";
import { printersApi } from "../printers/api";
import { brandLabel, isPrinterOnline, normalizePrinterState, stateBadgeVariant } from "../printers/constants";
import { NodeTerminal } from "./NodeTerminal";
import { NodeUninstallGuide } from "./NodeUninstallGuide";
import { MetricChart } from "./MetricChart";
import { NodeUpdateProgressBanner, useUpdateStageLabel } from "./NodeUpdateFeedback";
import { useSingleNodeUpdate } from "./useNodeUpdates";
import { EntityLinkedIssuesSection } from "../entity-links";
import { formatBytes, formatSpeed, formatTimeAgo, formatUptime, formatVersion, isReleaseCompatibleWithNode, isUpdateInProgress, normalizeReleaseOs, usageBarColor } from "./utils";
import type { ManagedNode, NodeRelease, NodeTaskRun, NodeWorkspaceBinding, RemoteFileEntry, RemoteProcess, RemoteService, Workspace } from "../../types/api";
import { Badge, Button, cn, ConfirmDeleteModal, Input, Modal, PageSkeleton, Spinner } from "../../components/ui";

type DetailTab = "overview" | "terminal" | "exec" | "files" | "processes" | "printers";

const VALID_DETAIL_TABS: readonly DetailTab[] = [
  "overview",
  "terminal",
  "exec",
  "files",
  "processes",
  "printers",
];

function isValidDetailTab(value: string | null): value is DetailTab {
  return Boolean(value && VALID_DETAIL_TABS.includes(value as DetailTab));
}

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodeDetailPage() {
  const { t } = useTranslation(["nodes", "common"]);
  const { user } = useAuth();
  const stageLabel = useUpdateStageLabel();
  const { wsId = "", nodeId = "" } = useParams<{ wsId: string; nodeId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const tabParam = searchParams.get("tab");
  const rawTab: DetailTab = isValidDetailTab(tabParam) ? tabParam : "overview";
  const [range, setRange] = useState<"60s" | "15m" | "1h" | "6h" | "24h" | "7d">("60s");
  const [feedback, setFeedback] = useState<string>("");
  const [pushModalOpen, setPushModalOpen] = useState(false);
  const [pushModalError, setPushModalError] = useState("");
  const [uninstallModalOpen, setUninstallModalOpen] = useState(false);
  const [deleteNodeOpen, setDeleteNodeOpen] = useState(false);
  const [deleteNodeError, setDeleteNodeError] = useState("");
  const [rebootOpen, setRebootOpen] = useState(false);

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
  // Keep latest SSE connection status in a ref so nodeQuery can be declared before
  // useTelemetryStream and the SSE stream waits until nodeQuery hydrates (preventing
  // HTTP/1.1 connection-slot contention on direct URL reloads).
  const telemetryConnectedRef = useRef(false);
  const nodeQuery = useQuery({
    queryKey: ["node", wsId, nodeId],
    queryFn: () => nodesApi.getNode(wsId, nodeId),
    enabled: Boolean(wsId && nodeId) && workspaceQuery.isSuccess && !isGuest,
    refetchInterval: (q) => (q.state.error ? false : telemetryConnectedRef.current ? 30_000 : 3000),
  });
  const telemetry = useTelemetryStream({
    wsId,
    scope: "nodes,compute",
    nodeId,
    trackSeries: true,
    enabled: Boolean(wsId && nodeId) && workspaceQuery.isSuccess && !isGuest && nodeQuery.isSuccess,
  });
  telemetryConnectedRef.current = telemetry.connected;

  const isComputeNode = nodeQuery.data?.node_kind === "compute";
  const tab: DetailTab =
    !workspaceQuery.isLoading && (!canManage || isComputeNode) ? "overview" : rawTab;

  const setTab = (next: DetailTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "overview") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const metricsQuery = useQuery({
    queryKey: ["node-metrics", wsId, nodeId, range],
    queryFn: () => nodesApi.getMetrics(wsId, nodeId, range === "60s" ? "15m" : range),
    enabled:
      Boolean(wsId && nodeId && tab === "overview" && range !== "60s") &&
      workspaceQuery.isSuccess &&
      !isGuest &&
      nodeQuery.isSuccess,
    refetchInterval: (q) => (q.state.error || range === "60s" ? false : telemetry.connected ? 30_000 : 10000),
  });

  const nodeUpdate = useSingleNodeUpdate(wsId, nodeId);

  const releasesQuery = useQuery({
    queryKey: ["node-releases", wsId],
    queryFn: () => nodesApi.listReleases(wsId),
    enabled: Boolean(wsId && isSystemAdmin && pushModalOpen),
  });

  const pushReleaseMutation = useMutation({
    mutationFn: (release: NodeRelease) =>
      nodesApi.triggerUpdate(wsId, nodeId, { release_id: release.id, sync_if_needed: false }),
    onSuccess: (res, release) => {
      const ver = formatVersion(res.version || release.version);
      setPushModalError("");
      setPushModalOpen(false);
      setFeedback(
        res.status === "up_to_date"
          ? t("detail.updateUpToDate", { version: ver })
          : t("detail.updateDispatched")
      );
      void queryClient.invalidateQueries({ queryKey: ["node", wsId, nodeId] });
      void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setPushModalError(t("detail.updateError", { message: errorMessage(err, t("releases.ota.unknownError")) }));
    },
  });

  const powerMutation = useMutation({
    mutationFn: (action: "restart_agent" | "reboot" | "shutdown" | "uninstall") =>
      nodesApi.powerAction(wsId, nodeId, action),
    onSuccess: (_d, action) => {
      setFeedback(t("detail.powerDispatched", { action }));
    },
    onError: (e: Error) => setFeedback(t("detail.powerError", { message: e.message })),
  });

  const deleteMutation = useMutation({
    mutationFn: () => nodesApi.deleteNode(wsId, nodeId),
    onSuccess: () => {
      setDeleteNodeOpen(false);
      void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
      navigate(`/w/${wsId}/nodes`, { replace: true });
    },
    onError: (e: Error) => setDeleteNodeError(e.message),
  });

  const node = nodeQuery.data;

  if (workspaceQuery.isLoading || nodeQuery.isLoading) {
    return <PageSkeleton variant="detail" />;
  }
  if (workspaceQuery.isError) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          {t("detail.backToNodes")}
        </Link>
        <p className="text-14 text-danger-primary">
          {errorMessage(workspaceQuery.error, t("detail.loadPermissionsFailed"))}
        </p>
      </div>
    );
  }
  if (isGuest) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          {t("detail.backToWorkspace")}
        </Link>
        <p className="text-14 text-danger-primary">{t("detail.guestBlocked")}</p>
      </div>
    );
  }
  if (nodeQuery.isError || !node) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          {t("detail.backToNodes")}
        </Link>
        <p className="text-14 text-danger-primary">
          {nodeQuery.isError ? errorMessage(nodeQuery.error, t("detail.loadFailed")) : t("detail.notFound")}
        </p>
      </div>
    );
  }

  const m = telemetry.liveNodes[nodeId] ?? node.latest_metrics;
  const livePoints = telemetry.liveSeries[nodeId] ?? [];
  const chartPoints =
    range === "60s"
      ? livePoints
      : mergeHistoryWithLiveTail(metricsQuery.data ?? [], livePoints);
  const isCompute = node.node_kind === "compute";
  const statusVariant = node.status === "online" ? "success" : node.status === "revoked" ? "danger" : "neutral";
  const updateInProgress = isUpdateInProgress(node.update_status);
  const updateFailed = node.update_status?.stage === "failed";
  const updateBusy = nodeUpdate.pending || updateInProgress;
  const updateButtonLabel = updateInProgress
    ? t("detail.updatingStage", { stage: stageLabel(node.update_status!.stage, node.update_status!.target_version) })
    : node.available_version
    ? t("detail.updateToVersion", { version: formatVersion(node.available_version) })
    : updateFailed
    ? t("fleet.retryUpdate")
    : t("fleet.checkAndUpdate");

  return (
    <div className="p-4 sm:p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-1 min-w-0">
          <Link to={`/w/${wsId}/nodes`} className="inline-flex items-center gap-1 text-12 text-tertiary hover:text-primary">
            <ArrowLeft className="h-3.5 w-3.5" />
            {t("detail.allNodes")}
          </Link>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-20 font-semibold text-primary truncate">{node.name}</h1>
            <Badge variant={isCompute ? "info" : "neutral"}>
              {t(`fleet.kinds.${isCompute ? "compute" : "gateway"}`)}
            </Badge>
            <Badge
              variant={statusVariant}
              dotColor={node.status === "online" ? "var(--bg-success-primary)" : node.status === "revoked" ? "var(--bg-danger-primary)" : undefined}
            >
              {t(`fleet.statuses.${node.status}`)}
            </Badge>
            <span className="rounded bg-layer-2 px-1.5 py-0.5 text-11 font-code text-secondary">
              {formatVersion(node.agent_version)}
            </span>
            <span className="rounded bg-layer-2 px-1.5 py-0.5 text-11 font-code text-tertiary">
              {node.arch || "linux"}
            </span>
          </div>
          <p className="text-12 text-secondary">
            {node.hostname} · {node.os_name || "Linux"} · {node.public_ip || node.ip_addresses?.[0] || "-"} · {t("detail.lastSeen", { time: formatTimeAgo(node.last_seen_at) })}
          </p>
        </div>

        {canManage && (
          <div className="grid grid-cols-2 sm:flex sm:flex-wrap items-center gap-2 w-full sm:w-auto [&>*]:justify-center sm:[&>*]:justify-start">
            {isCompute && (
              <Link
                to={`/w/${wsId}/compute`}
                className="if-btn inline-flex items-center justify-center gap-1.5 h-9 sm:h-8 rounded-md bg-accent-primary px-3 text-12 font-medium text-on-color hover:bg-accent-primary-hover transition-colors whitespace-nowrap"
              >
                <Cpu className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                {t("detail.openComputeCenter")}
              </Link>
            )}
            <Button
              size="sm"
              variant={node.available_version && !updateBusy ? "primary" : "secondary"}
              disabled={node.status !== "online" || updateBusy}
              loading={updateBusy}
              onClick={nodeUpdate.run}
            >
              {!updateBusy &&
                (node.available_version ? (
                  <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
                ) : (
                  <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                ))}
              {updateButtonLabel}
            </Button>
            {isSystemAdmin && node.status === "online" && (
              <Button
                size="sm"
                variant="secondary"
                disabled={updateBusy}
                onClick={() => {
                  setPushModalError("");
                  setPushModalOpen(true);
                }}
              >
                <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
                {t("detail.pushVersion")}
              </Button>
            )}
            {!isCompute && (
              <>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={node.status !== "online"}
                  onClick={() => powerMutation.mutate("restart_agent")}
                >
                  <RotateCcw className="h-3.5 w-3.5" />
                  {t("detail.restartAgent")}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={node.status !== "online"}
                  onClick={() => setRebootOpen(true)}
                >
                  <Power className="h-3.5 w-3.5" />
                  {t("detail.reboot")}
                </Button>
              </>
            )}
            <Button
              size="sm"
              variant="ghost"
              onClick={() => setUninstallModalOpen(true)}
            >
              <Terminal className="h-3.5 w-3.5" aria-hidden="true" />
              {t("detail.uninstall")}
            </Button>
            <Button
              size="sm"
              variant="danger"
              onClick={() => {
                setDeleteNodeError("");
                setDeleteNodeOpen(true);
              }}
            >
              <Trash2 className="h-3.5 w-3.5" />
              {t("detail.delete")}
            </Button>
          </div>
        )}
      </div>

      <NodeUpdateProgressBanner
        status={node.update_status}
        feedback={nodeUpdate.feedback}
        onDismissFeedback={nodeUpdate.dismiss}
      />

      {feedback && (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2 text-12 text-secondary flex items-center justify-between">
          <span>{feedback}</span>
          <button type="button" className="text-tertiary hover:text-primary" onClick={() => setFeedback("")}>
            {t("detail.dismiss")}
          </button>
        </div>
      )}

      {/* Tabs */}
      <nav aria-label={node.name} className="if-scroll-fade-x flex items-center gap-1 border-b border-subtle overflow-x-auto scrollbar-none">
        {(
          [
            { id: "overview", label: t("detail.tabs.overview"), icon: Activity, adminOnly: false },
            { id: "terminal", label: t("detail.tabs.terminal"), icon: Terminal, adminOnly: true },
            { id: "exec", label: t("detail.tabs.exec"), icon: Play, adminOnly: true },
            { id: "files", label: t("detail.tabs.files"), icon: Folder, adminOnly: true },
            { id: "processes", label: t("detail.tabs.processes"), icon: Cpu, adminOnly: true },
            { id: "printers", label: t("detail.tabs.printers"), icon: Printer, adminOnly: false },
          ] as const
        )
          .filter((item) => (!item.adminOnly || canManage) && (!isCompute || item.id === "overview"))
          .map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => setTab(item.id)}
                className={cn(
                  "inline-flex items-center gap-1.5 px-3 py-2.5 sm:py-2 text-13 font-medium border-b-2 transition-colors whitespace-nowrap shrink-0",
                  active
                    ? "border-accent-primary text-accent-primary"
                    : "border-transparent text-secondary hover:text-primary"
                )}
              >
                <Icon className="h-3.5 w-3.5" />
                {item.label}
              </button>
            );
          })}
      </nav>

      <div key={tab} className="if-tab-enter space-y-5">
      {tab === "overview" && (
        <div className="space-y-5">
          {/* Quick live bars */}
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
            <StatBar
              label={t("detail.stats.cpuUsage")}
              pct={m?.cpu_percent ?? 0}
              detail={t("detail.stats.cpuDetail", {
                cores: node.cpu_cores,
                load: m ? `${m.load1.toFixed(2)} / ${m.load5.toFixed(2)}` : "-",
              })}
            />
            <StatBar
              label={t("detail.stats.memory")}
              pct={m?.mem_percent ?? 0}
              detail={`${formatBytes(m?.mem_used_bytes)} / ${formatBytes(node.mem_total_bytes)}`}
            />
            <StatBar
              label={t("detail.stats.diskRoot")}
              pct={m?.disk_percent ?? 0}
              detail={`${formatBytes(m?.disk_used_bytes)} / ${formatBytes(node.disk_total_bytes)}`}
            />
            <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
              <div className="text-12 text-secondary">{t("detail.stats.netUptime")}</div>
              <div className="text-13 font-code text-primary tabular-nums">
                ↓ {formatSpeed(m?.net_in_speed)} · ↑ {formatSpeed(m?.net_out_speed)}
              </div>
              <div className="text-11 text-tertiary">
                {t("detail.stats.totalUptime", {
                  rx: formatBytes(m?.net_total_in ?? node.net_total_in),
                  tx: formatBytes(m?.net_total_out ?? node.net_total_out),
                  uptime: formatUptime(m?.uptime_sec),
                })}
              </div>
            </div>
          </div>

          {/* Range selector + charts */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-14 font-semibold text-primary">{t("detail.telemetryHistory")}</h2>
            <div className="flex items-center gap-1 rounded-lg bg-surface-2 p-0.5 border border-subtle">
              {(["60s", "15m", "1h", "6h", "24h", "7d"] as const).map((r) => (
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

          {range !== "60s" && metricsQuery.isError && (
            <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
              {errorMessage(metricsQuery.error, t("detail.telemetryLoadFailed"))}
            </div>
          )}

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <MetricChart
              title={t("detail.charts.cpuMemTitle")}
              points={chartPoints}
              maxValue={100}
              formatValue={(v) => `${v.toFixed(0)}%`}
              series={[
                { label: t("detail.charts.cpu"), color: "#3b82f6", accessor: (p) => p.cpu_percent },
                { label: t("detail.charts.mem"), color: "#10b981", accessor: (p) => p.mem_percent },
              ]}
            />
            <MetricChart
              title={t("detail.charts.netTitle")}
              points={chartPoints}
              formatValue={(v) => formatSpeed(v)}
              series={[
                { label: t("detail.charts.rx"), color: "#06b6d4", accessor: (p) => p.net_in_speed },
                { label: t("detail.charts.tx"), color: "#f59e0b", accessor: (p) => p.net_out_speed },
              ]}
            />
            <MetricChart
              title={t("detail.charts.loadTitle")}
              points={chartPoints}
              formatValue={(v) => v.toFixed(2)}
              series={[
                { label: "1m", color: "#8b5cf6", accessor: (p) => p.load1 },
                { label: "5m", color: "#ec4899", accessor: (p) => p.load5 },
                { label: "15m", color: "#64748b", accessor: (p) => p.load15 },
              ]}
            />
            <MetricChart
              title={t("detail.charts.diskIoTitle")}
              points={chartPoints}
              formatValue={(v) => formatSpeed(v)}
              series={[
                { label: t("detail.charts.read"), color: "#22c55e", accessor: (p) => p.disk_read_speed },
                { label: t("detail.charts.write"), color: "#ef4444", accessor: (p) => p.disk_write_speed },
              ]}
            />
          </div>

          {/* System-Admin Shared Workspaces Panel (compute nodes only) */}
          {isSystemAdmin && isCompute && (
            <NodeBindingsPanel
              wsId={wsId}
              nodeId={nodeId}
              globalMaxConcurrency={node.compute_config?.global_max_concurrency ?? 1}
              connected={Boolean(node.connected)}
            />
          )}

          {/* Host spec + Disks */}
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <NodeSpecsCard node={node} />
            <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
              <div className="flex items-center gap-2 text-13 font-semibold text-primary">
                <HardDrive className="h-4 w-4 text-accent-primary" />
                {t("detail.mountedDisks")}
              </div>
              {(m?.disks ?? []).length === 0 ? (
                <p className="text-12 text-tertiary">{t("detail.noDisks")}</p>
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

          <div className="rounded-xl border border-subtle bg-surface-1 p-4">
            <EntityLinkedIssuesSection
              wsId={wsId}
              entityType="node"
              entityId={nodeId}
              onOpenIssue={(projId, issueId) =>
                navigate(`/w/${wsId}/projects/${projId}/issues?issue=${issueId}`)
              }
            />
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
      {!isCompute && tab === "printers" && <NodePrintersPanel wsId={wsId} nodeId={nodeId} />}
      </div>

      {canManage && (
        <Modal
          open={uninstallModalOpen}
          onClose={() => setUninstallModalOpen(false)}
          title={t("detail.uninstallModalTitle", { name: node.name })}
          footer={
            <>
              <Button variant="ghost" onClick={() => setUninstallModalOpen(false)}>
                {t("detail.close")}
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  setDeleteNodeError("");
                  setDeleteNodeOpen(true);
                }}
              >
                <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                {t("detail.delete")}
              </Button>
            </>
          }
        >
          <NodeUninstallGuide
            fixedPlatform={
              isCompute
                ? normalizeReleaseOs("compute", node.platform, node.os_name) === "windows"
                  ? "compute-windows"
                  : "compute-linux"
                : "gateway-linux"
            }
            compact
          />
        </Modal>
      )}

      {canManage && (
        <>
          <ConfirmDeleteModal
            open={deleteNodeOpen}
            onClose={() => setDeleteNodeOpen(false)}
            onConfirm={() => deleteMutation.mutate()}
            title={t("detail.delete")}
            resourceType={t("common:confirmDeleteModal.resourceTypes.node")}
            resourceName={node.name}
            description={t("detail.confirmDelete", { name: node.name })}
            expectedValue={node.name}
            requireAck
            confirmText={t("detail.delete")}
            loading={deleteMutation.isPending}
            error={deleteNodeError}
          />
          <ConfirmDeleteModal
            open={rebootOpen}
            onClose={() => setRebootOpen(false)}
            onConfirm={() => {
              setRebootOpen(false);
              powerMutation.mutate("reboot");
            }}
            title={t("detail.reboot")}
            resourceType={t("common:confirmDeleteModal.resourceTypes.node")}
            resourceName={node.name}
            description={t("detail.confirmReboot", { name: node.name })}
            expectedValue={node.name}
            severity="warning"
            requireAck
            confirmText={t("detail.reboot")}
          />
        </>
      )}

      {isSystemAdmin && (
        <Modal
          open={pushModalOpen}
          onClose={() => {
            setPushModalOpen(false);
            setPushModalError("");
          }}
          title={t("detail.pushModalTitle", { name: node.name })}
          footer={
            <Button variant="ghost" onClick={() => setPushModalOpen(false)}>
              {t("detail.close")}
            </Button>
          }
        >
          <div className="space-y-2 text-12">
            {pushModalError && (
              <p role="alert" className="text-12 text-danger-primary">
                {pushModalError}
              </p>
            )}
            {releasesQuery.isLoading ? (
              <div className="py-4 flex justify-center">
                <Spinner size="sm" />
              </div>
            ) : (
              (() => {
                const compatible = (releasesQuery.data?.data ?? []).filter((rel) =>
                  isReleaseCompatibleWithNode(rel, node)
                );
                if (compatible.length === 0) {
                  return <p className="text-tertiary py-2">{t("detail.noCompatibleReleases")}</p>;
                }
                return compatible.map((rel) => (
                  <div
                    key={rel.id}
                    className="rounded-lg border border-subtle bg-layer-1 px-3 py-2 flex items-center justify-between gap-3"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 font-code">
                        <span className="font-medium text-primary">
                          {formatVersion(rel.version)}
                        </span>
                        {rel.is_latest && (
                          <Badge variant="success">{t("releases.latestBadge")}</Badge>
                        )}
                      </div>
                      <div className="text-11 font-code text-tertiary">
                        {rel.os}/{rel.arch} · {formatBytes(rel.size_bytes)} · {rel.sha256.slice(0, 12)}
                      </div>
                    </div>
                    <Button
                      size="xs"
                      variant="primary"
                      loading={
                        pushReleaseMutation.isPending &&
                        pushReleaseMutation.variables?.id === rel.id
                      }
                      disabled={pushReleaseMutation.isPending}
                      onClick={() => pushReleaseMutation.mutate(rel)}
                    >
                      {t("releases.pushButton")}
                    </Button>
                  </div>
                ));
              })()
            )}
          </div>
        </Modal>
      )}
    </div>
  );
}

interface BindingFormState {
  mode: "create" | "edit";
  workspace_id: string;
  workspace_name?: string;
  display_name: string;
  enabled: boolean;
  allow_mcp: boolean;
  allow_mcp_submit: boolean;
  max_concurrency: number;
  storage_quota_gb: number;
  isolate_storage: boolean;
  isolate_python: boolean;
  shared_data_dirs: { alias: string; path: string }[];
}

function NodeBindingsPanel({
  wsId,
  nodeId,
  globalMaxConcurrency,
  connected,
}: {
  wsId: string;
  nodeId: string;
  globalMaxConcurrency: number;
  connected: boolean;
}) {
  const { t } = useTranslation(["nodes", "common"]);
  const qc = useQueryClient();
  const [form, setForm] = useState<BindingFormState | null>(null);
  const [actionError, setActionError] = useState("");
  const [removeBindingTarget, setRemoveBindingTarget] = useState<{ workspaceId: string; label: string } | null>(null);
  const [globalConcInput, setGlobalConcInput] = useState(String(globalMaxConcurrency || 1));
  const [globalConcSaved, setGlobalConcSaved] = useState(false);

  useEffect(() => {
    setGlobalConcInput(String(globalMaxConcurrency || 1));
  }, [globalMaxConcurrency]);

  const updateGlobalConcMut = useMutation({
    mutationFn: (conc: number) =>
      computeApi.updateNodeConfig(wsId, nodeId, { global_max_concurrency: conc }),
    onSuccess: (res) => {
      setActionError("");
      setGlobalConcInput(String(res.global_max_concurrency));
      setGlobalConcSaved(true);
      void qc.invalidateQueries({ queryKey: ["node", wsId, nodeId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setGlobalConcSaved(false);
      setActionError(errorMessage(err, t("detail.bindings.saveFailed")));
    },
  });

  const bindingsQuery = useQuery({
    queryKey: ["node-bindings", wsId, nodeId],
    queryFn: () => nodesApi.listBindings(wsId, nodeId),
    enabled: Boolean(wsId && nodeId),
  });

  const workspacesQuery = useQuery({
    queryKey: ["workspaces"],
    queryFn: () => api.getList<Workspace>("/api/v1/workspaces"),
    enabled: Boolean(form?.mode === "create"),
    staleTime: 60_000,
  });

  const saveMut = useMutation({
    mutationFn: (payload: BindingFormState) =>
      nodesApi.upsertBinding(wsId, nodeId, {
        workspace_id: payload.workspace_id,
        display_name: payload.display_name.trim(),
        enabled: payload.enabled,
        allow_mcp: payload.allow_mcp,
        allow_mcp_submit: payload.allow_mcp_submit,
        max_concurrency: payload.max_concurrency,
        storage_quota_gb: payload.storage_quota_gb,
        isolate_storage: payload.isolate_storage,
        isolate_python: payload.isolate_python,
      }),
    onSuccess: () => {
      setActionError("");
      setForm(null);
      void qc.invalidateQueries({ queryKey: ["node-bindings", wsId, nodeId] });
    },
    onError: (err) => setActionError(errorMessage(err, t("detail.bindings.saveFailed"))),
  });

  const deleteMut = useMutation({
    mutationFn: (targetWsId: string) => nodesApi.deleteBinding(wsId, nodeId, targetWsId),
    onSuccess: () => {
      setRemoveBindingTarget(null);
      setActionError("");
      void qc.invalidateQueries({ queryKey: ["node-bindings", wsId, nodeId] });
    },
    onError: (err) => setActionError(errorMessage(err, t("detail.bindings.deleteFailed"))),
  });

  const bindings: NodeWorkspaceBinding[] = bindingsQuery.data?.data ?? [];
  const boundWsIds = new Set(bindings.map((b) => b.workspace_id));
  const availableWorkspaces = (workspacesQuery.data?.data ?? []).filter((w) => !boundWsIds.has(w.id));

  const openCreate = () => {
    setActionError("");
    setForm({
      mode: "create",
      workspace_id: "",
      display_name: "",
      enabled: true,
      allow_mcp: true,
      allow_mcp_submit: true,
      max_concurrency: 1,
      storage_quota_gb: 100,
      isolate_storage: true,
      isolate_python: true,
      shared_data_dirs: [],
    });
  };

  const openEdit = (b: NodeWorkspaceBinding) => {
    setActionError("");
    setForm({
      mode: "edit",
      workspace_id: b.workspace_id,
      workspace_name: b.workspace_name || b.workspace_slug || b.workspace_id,
      display_name: b.display_name,
      enabled: b.enabled,
      allow_mcp: b.allow_mcp,
      allow_mcp_submit: b.allow_mcp_submit,
      max_concurrency: b.max_concurrency,
      storage_quota_gb: b.storage_quota_gb,
      isolate_storage: b.isolate_storage,
      isolate_python: b.isolate_python,
      shared_data_dirs: b.shared_data_dirs ?? [],
    });
  };

  return (
    <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
      <div className="px-4 py-3 border-b border-subtle flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-13 font-semibold text-primary">{t("detail.bindings.title")}</h2>
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5">
            <label
              htmlFor="node-global-max-concurrency"
              className="text-11 text-secondary whitespace-nowrap"
            >
              {t("detail.bindings.globalMaxConcurrency")}
            </label>
            <input
              id="node-global-max-concurrency"
              type="number"
              min={1}
              max={64}
              value={globalConcInput}
              disabled={!connected || updateGlobalConcMut.isPending}
              onChange={(e) => {
                setGlobalConcSaved(false);
                setGlobalConcInput(e.target.value);
              }}
              className="w-16 h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 font-code text-primary disabled:opacity-60"
            />
            <Button
              size="xs"
              variant="secondary"
              disabled={!connected}
              loading={updateGlobalConcMut.isPending}
              onClick={() => {
                const conc = Math.max(1, Math.min(64, Math.round(Number(globalConcInput) || 1)));
                setGlobalConcSaved(false);
                updateGlobalConcMut.mutate(conc);
              }}
            >
              {t("detail.bindings.saveGlobalConcurrency")}
            </Button>
            {globalConcSaved && (
              <span className="text-11 text-success-primary whitespace-nowrap">
                {t("detail.bindings.globalConcurrencySaved")}
              </span>
            )}
          </div>
          <Button size="xs" variant="primary" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t("detail.bindings.addButton")}
          </Button>
        </div>
      </div>

      {(bindingsQuery.isError || actionError) && (
        <div className="px-4 py-2 text-12 text-danger-primary bg-danger-subtle border-b border-danger-subtle">
          {actionError || errorMessage(bindingsQuery.error, t("detail.bindings.loadFailed"))}
        </div>
      )}

      {bindingsQuery.isLoading ? (
        <div className="p-6 flex justify-center">
          <Spinner size="sm" />
        </div>
      ) : bindings.length === 0 ? (
        <div className="p-5 text-12 text-tertiary">{t("detail.bindings.empty")}</div>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">{t("detail.bindings.columns.workspace")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("detail.bindings.columns.status")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("detail.bindings.columns.limits")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("detail.bindings.columns.policies")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("detail.bindings.columns.sharedDirs")}</th>
                <th className="text-right px-3 py-2 font-medium">{t("detail.bindings.columns.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {bindings.map((b) => {
                const wsLabel = b.workspace_name || b.workspace_slug || b.workspace_id;
                const flags = [
                  b.isolate_storage && t("detail.bindings.isolateStorage"),
                  b.isolate_python && t("detail.bindings.isolatePython"),
                  b.allow_mcp && "MCP",
                  b.allow_mcp && b.allow_mcp_submit && "MCP submit",
                ].filter(Boolean) as string[];
                return (
                  <tr key={b.id}>
                    <td className="px-3 py-2">
                      <div className="font-medium text-primary">{wsLabel}</div>
                      {b.display_name && (
                        <div className="text-11 text-tertiary font-code">{b.display_name}</div>
                      )}
                    </td>
                    <td className="px-3 py-2">
                      <Badge variant={b.enabled ? "success" : "neutral"}>
                        {b.enabled ? t("detail.bindings.enabled") : t("detail.bindings.disabled")}
                      </Badge>
                    </td>
                    <td className="px-3 py-2 font-code text-secondary whitespace-nowrap">
                      {b.max_concurrency} / {b.storage_quota_gb} GB
                    </td>
                    <td className="px-3 py-2">
                      <div className="flex flex-wrap gap-1">
                        {flags.map((f) => (
                          <span key={f} className="rounded bg-layer-2 px-1.5 py-0.5 text-10 text-secondary">
                            {f}
                          </span>
                        ))}
                      </div>
                    </td>
                    <td className="px-3 py-2">
                      {b.shared_data_dirs && b.shared_data_dirs.length > 0 ? (
                        <div className="flex flex-wrap gap-1">
                          {b.shared_data_dirs.map((d) => (
                            <span
                              key={`${d.alias}:${d.path}`}
                              className="rounded bg-surface-2 border border-subtle px-1.5 py-0.5 text-10 font-code text-secondary"
                              title={t("detail.specs.readOnly")}
                            >
                              {d.alias}: {d.path}
                            </span>
                          ))}
                        </div>
                      ) : (
                        <span className="text-11 text-tertiary">{t("detail.bindings.noSharedDirs")}</span>
                      )}
                    </td>
                    <td className="px-3 py-2 text-right space-x-1 whitespace-nowrap">
                      <Button size="xs" variant="ghost" onClick={() => openEdit(b)}>
                        {t("detail.bindings.edit")}
                      </Button>
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => {
                          setActionError("");
                          setRemoveBindingTarget({ workspaceId: b.workspace_id, label: wsLabel });
                        }}
                      >
                        {t("detail.bindings.remove")}
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <Modal
        open={Boolean(form)}
        onClose={() => setForm(null)}
        title={
          form?.mode === "edit"
            ? t("detail.bindings.editModalTitle", { name: form.workspace_name ?? form.workspace_id })
            : t("detail.bindings.modalTitle")
        }
        footer={
          form ? (
            <>
              <Button variant="ghost" onClick={() => setForm(null)}>
                {t("detail.bindings.cancel")}
              </Button>
              <Button
                variant="primary"
                disabled={!form.workspace_id}
                loading={saveMut.isPending}
                onClick={() => saveMut.mutate(form)}
              >
                {t("detail.bindings.save")}
              </Button>
            </>
          ) : undefined
        }
      >
        {form && (
          <div className="space-y-3 text-12">
            {form.mode === "create" && (
              <div>
                <label htmlFor="binding-ws" className="block text-12 font-medium text-secondary mb-1">
                  {t("detail.bindings.workspaceField")}
                </label>
                <select
                  id="binding-ws"
                  value={form.workspace_id}
                  onChange={(e) => setForm({ ...form, workspace_id: e.target.value })}
                  className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
                >
                  <option value="">{t("detail.bindings.selectWorkspace")}</option>
                  {availableWorkspaces.map((w) => (
                    <option key={w.id} value={w.id}>
                      {w.name} ({w.slug})
                    </option>
                  ))}
                </select>
              </div>
            )}

            <Input
              id="binding-display-name"
              label={t("detail.bindings.displayNameField")}
              value={form.display_name}
              onChange={(e) => setForm({ ...form, display_name: e.target.value })}
            />

            <div className="grid grid-cols-2 gap-3">
              <Input
                id="binding-concurrency"
                type="number"
                min={1}
                max={64}
                label={t("detail.bindings.maxConcurrencyField")}
                value={form.max_concurrency}
                onChange={(e) =>
                  setForm({ ...form, max_concurrency: Math.max(1, Math.min(64, Number(e.target.value) || 1)) })
                }
              />
              <Input
                id="binding-quota"
                type="number"
                min={1}
                max={102400}
                label={t("detail.bindings.storageQuotaField")}
                value={form.storage_quota_gb}
                onChange={(e) =>
                  setForm({
                    ...form,
                    storage_quota_gb: Math.max(1, Math.min(102400, Number(e.target.value) || 100)),
                  })
                }
              />
            </div>

            <div className="grid grid-cols-2 gap-2 pt-1 text-secondary">
              <label className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={form.enabled}
                  onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
                />
                {t("detail.bindings.enabled")}
              </label>
              <label className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={form.isolate_storage}
                  onChange={(e) => setForm({ ...form, isolate_storage: e.target.checked })}
                />
                {t("detail.bindings.isolateStorage")}
              </label>
              <label className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={form.isolate_python}
                  onChange={(e) => setForm({ ...form, isolate_python: e.target.checked })}
                />
                {t("detail.bindings.isolatePython")}
              </label>
              <label className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={form.allow_mcp}
                  onChange={(e) => setForm({ ...form, allow_mcp: e.target.checked })}
                />
                {t("detail.bindings.allowMcp")}
              </label>
              <label className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={form.allow_mcp_submit}
                  disabled={!form.allow_mcp}
                  onChange={(e) => setForm({ ...form, allow_mcp_submit: e.target.checked })}
                />
                {t("detail.bindings.allowMcpSubmit")}
              </label>
            </div>

            {form.mode === "edit" && (
              <div className="pt-2 border-t border-subtle space-y-1.5">
                <div className="text-11 font-medium text-secondary">
                  {t("detail.bindings.sharedDataDirs")}
                </div>
                {form.shared_data_dirs.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {form.shared_data_dirs.map((d) => (
                      <span
                        key={`${d.alias}:${d.path}`}
                        className="rounded bg-surface-2 border border-subtle px-2 py-0.5 text-11 font-code text-secondary"
                      >
                        {d.alias}: {d.path}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="text-11 text-tertiary">{t("detail.bindings.noSharedDirs")}</p>
                )}
              </div>
            )}
          </div>
        )}
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(removeBindingTarget)}
        onClose={() => setRemoveBindingTarget(null)}
        onConfirm={() => {
          if (removeBindingTarget) deleteMut.mutate(removeBindingTarget.workspaceId);
        }}
        title={t("detail.bindings.remove")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.binding")}
        resourceName={removeBindingTarget?.label}
        description={t("detail.bindings.confirmRemove", { name: removeBindingTarget?.label ?? "" })}
        expectedValue={removeBindingTarget?.label}
        confirmText={t("detail.bindings.remove")}
        loading={deleteMut.isPending}
        error={actionError}
      />
    </div>
  );
}

function NodePrintersPanel({ wsId, nodeId }: { wsId: string; nodeId: string }) {
  const { t } = useTranslation(["printers", "nodes"]);
  const printersQuery = useQuery({
    queryKey: ["printers", wsId, nodeId],
    queryFn: () => printersApi.list(wsId, { node_id: nodeId, refresh: true }),
    enabled: Boolean(wsId && nodeId),
  });
  const list = printersQuery.data?.data ?? [];

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h2 className="text-14 font-semibold text-primary">{t("printers:hub.title")}</h2>
        <Link
          to={`/w/${wsId}/printers`}
          className="text-12 font-medium text-accent-primary hover:underline"
        >
          {t("printers:fleet.openWorkbench")} →
        </Link>
      </div>
      {printersQuery.isLoading ? (
        <div className="py-8 flex justify-center">
          <Spinner size="md" />
        </div>
      ) : list.length === 0 ? (
        <div className="rounded-xl border border-dashed border-subtle bg-surface-1 p-6 text-center text-13 text-tertiary">
          {t("printers:fleet.emptyTitle")}
        </div>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
          {list.map((p) => {
            const stateKey = isPrinterOnline(p)
              ? normalizePrinterState(p.last_status?.state ?? p.last_state)
              : "offline";
            return (
              <Link
                key={p.id}
                to={`/w/${wsId}/printers/${p.id}`}
                className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-14 font-semibold text-primary truncate">{p.name}</span>
                  <Badge variant={stateBadgeVariant(stateKey)}>
                    {t(`printers:states.${stateKey}` as "printers:states.idle", { defaultValue: stateKey })}
                  </Badge>
                </div>
                <p className="text-11 font-code text-tertiary truncate">
                  {brandLabel(p.brand)} · {p.model || "-"} · {p.ip || "-"}
                </p>
              </Link>
            );
          })}
        </div>
      )}
    </div>
  );
}

function StatBar({ label, pct, detail }: { label: string; pct: number; detail: string }) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
      <div className="flex items-center justify-between">
        <span className="text-12 text-secondary">{label}</span>
        <span className="text-14 font-code font-semibold text-primary tabular-nums">{pct.toFixed(1)}%</span>
      </div>
      <div className="h-2 rounded-full bg-layer-2 overflow-hidden">
        <div
          className={cn("h-full rounded-full transition-[width] duration-150 ease-linear", usageBarColor(pct))}
          style={{ width: `${Math.min(100, pct)}%` }}
        />
      </div>
      <div className="text-11 text-tertiary truncate">{detail}</div>
    </div>
  );
}

function NodeSpecsCard({ node }: { node: ManagedNode }) {
  const { t } = useTranslation(["nodes", "common"]);
  const m = node.latest_metrics;
  const rows: [string, string][] = [
    [t("detail.specs.hostname"), node.hostname || "-"],
    [t("detail.specs.os"), `${node.os_name || "-"} ${node.os_version || ""}`.trim()],
    [t("detail.specs.kernel"), node.kernel_version || "-"],
    [
      t("detail.specs.cpu"),
      t("detail.specs.cpuFormat", {
        model: node.cpu_model || t("common:labels.unknown"),
        cores: node.cpu_cores,
      }),
    ],
    [t("detail.specs.virtualization"), node.virtualization || "-"],
    [t("detail.specs.localIps"), node.ip_addresses?.join(", ") || "-"],
    [t("detail.specs.publicIp"), node.public_ip || "-"],
    [t("detail.specs.socketsProcs"), `${m?.tcp_conns ?? 0} / ${m?.udp_conns ?? 0} / ${m?.process_count ?? 0}`],
    [t("detail.specs.group"), node.node_group],
    [t("detail.specs.capabilities"), [node.allow_remote_exec && "exec", node.allow_terminal && "pty", node.allow_file_manage && "files", node.auto_update && "auto-update"].filter(Boolean).join(", ") || t("detail.specs.readOnly")],
  ];
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2.5">
      <div className="text-13 font-semibold text-primary">{t("detail.specs.title")}</div>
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
  const { t } = useTranslation("nodes");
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
        <div className="text-13 font-semibold text-primary">{t("exec.title")}</div>
        <textarea
          rows={3}
          value={command}
          onChange={(e) => setCommand(e.target.value)}
          disabled={disabled}
          placeholder={t("exec.placeholder")}
          className="w-full rounded-lg border border-subtle bg-layer-1 px-3 py-2 font-code text-12 text-primary focus:outline-none focus:border-accent-primary"
        />
        <div className="flex flex-wrap items-end gap-3">
          <div className="w-full sm:w-60">
            <Input id="exec-wd" label={t("exec.workingDir")} value={workingDir} onChange={(e) => setWorkingDir(e.target.value)} placeholder="/root" />
          </div>
          <div className="flex-1 sm:flex-initial sm:w-28">
            <Input id="exec-timeout" type="number" label={t("exec.timeout")} value={timeoutSec} onChange={(e) => setTimeoutSec(Number(e.target.value) || 30)} />
          </div>
          <Button variant="primary" disabled={disabled || !command.trim()} loading={execMut.isPending} onClick={() => execMut.mutate()}>
            <Play className="h-3.5 w-3.5" />
            {t("exec.runButton")}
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
        <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">{t("exec.recentTitle")}</div>
        {historyQuery.isError && (
          <div className="px-4 py-2.5 text-12 text-danger-primary bg-danger-subtle border-b border-danger-subtle">
            {errorMessage(historyQuery.error, t("exec.loadHistoryFailed"))}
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
  const { t } = useTranslation(["nodes", "common"]);
  const [currentPath, setCurrentPath] = useState("/");
  const [pathInput, setPathInput] = useState("/");
  const [editing, setEditing] = useState<{ path: string; content: string } | null>(null);
  const [mkdirName, setMkdirName] = useState("");
  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [msg, setMsg] = useState("");
  const [deleteFileTarget, setDeleteFileTarget] = useState<RemoteFileEntry | null>(null);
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
        setMsg(t("files.binaryNotice", { name: entry.name, size: formatBytes(res.size) }));
      }
    } catch (e) {
      setMsg(t("files.readFailed", { message: (e as Error).message }));
    }
  };

  const saveMut = useMutation({
    mutationFn: () => nodesApi.writeFile(wsId, nodeId, { path: editing!.path, content: editing!.content }),
    onSuccess: () => {
      setMsg(t("files.saved", { path: editing?.path ?? "" }));
      setEditing(null);
      void listQuery.refetch();
    },
    onError: (e: Error) => setMsg(t("files.saveError", { message: e.message })),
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
    onError: (e: Error) => setMsg(t("files.mkdirError", { message: e.message })),
  });

  const delMut = useMutation({
    mutationFn: (p: string) => nodesApi.deleteFile(wsId, nodeId, p),
    onSuccess: () => void listQuery.refetch(),
    onError: (e: Error) => setMsg(t("files.deleteError", { message: e.message })),
  });

  if (disabled) {
    return <div className="p-8 text-center text-13 text-secondary">{t("files.unavailable")}</div>;
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="secondary" onClick={goParent} disabled={currentPath === "/"}>
          {t("files.up")}
        </Button>
        <input
          value={pathInput}
          onChange={(e) => setPathInput(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && navigateTo(pathInput || "/")}
          className="flex-1 min-w-[160px] h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 font-code text-primary"
        />
        <Button size="sm" variant="secondary" onClick={() => navigateTo(pathInput || "/")}>
          {t("files.go")}
        </Button>
        <Button size="sm" variant="secondary" onClick={() => void listQuery.refetch()}>
          <RefreshCw className="h-3.5 w-3.5" />
          {t("files.refresh")}
        </Button>
        <Button size="sm" variant="secondary" onClick={() => setMkdirOpen(true)}>
          <FolderPlus className="h-3.5 w-3.5" />
          {t("files.newFolder")}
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
              setMsg(t("files.uploaded", { path: dest }));
              void listQuery.refetch();
            } catch (err) {
              setMsg(t("files.uploadError", { message: (err as Error).message }));
            }
            e.target.value = "";
          }}
        />
        <Button size="sm" variant="primary" onClick={() => fileInputRef.current?.click()}>
          <Upload className="h-3.5 w-3.5" />
          {t("files.upload")}
        </Button>
      </div>

      {msg && <p className="text-12 text-secondary">{msg}</p>}
      {listQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(listQuery.error, t("files.listFailed"))}
        </div>
      )}

      <div
        tabIndex={0}
        role="region"
        aria-label={t("detail.tabs.files")}
        className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain"
      >
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("files.columns.name")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("files.columns.size")}</th>
              <th className="text-left px-3 py-2 font-medium hidden sm:table-cell">{t("files.columns.mode")}</th>
              <th className="text-right px-3 py-2 font-medium">{t("files.columns.actions")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(listQuery.data?.entries ?? []).map((entry) => (
              <tr key={entry.path} className="hover:bg-layer-transparent-hover">
                <td className="px-3 py-2.5 sm:py-2">
                  <button
                    type="button"
                    onClick={() => void openFile(entry)}
                    className="inline-flex items-center gap-2 text-primary hover:text-accent-primary font-code"
                  >
                    {entry.is_dir ? <Folder className="h-4 w-4 text-accent-primary shrink-0" /> : <FileText className="h-4 w-4 text-tertiary shrink-0" />}
                    <span className="break-all text-left">{entry.name}</span>
                  </button>
                </td>
                <td className="px-3 py-2.5 sm:py-2 text-tertiary font-code whitespace-nowrap">{entry.is_dir ? "-" : formatBytes(entry.size)}</td>
                <td className="px-3 py-2.5 sm:py-2 text-tertiary font-code hidden sm:table-cell">{entry.mode}</td>
                <td className="px-3 py-2.5 sm:py-2 text-right space-x-1 whitespace-nowrap">
                  {!entry.is_dir && (
                    <button
                      type="button"
                      onClick={() => {
                        void nodesApi.downloadFile(wsId, nodeId, entry.path, entry.name).catch((err) => {
                          setMsg(t("files.downloadError", { message: (err as Error).message }));
                        });
                      }}
                      className="inline-flex items-center gap-1 rounded px-2 py-1.5 sm:py-1 text-11 text-secondary hover:bg-layer-2"
                    >
                      <Download className="h-3 w-3" />
                      <span className="hidden sm:inline">{t("files.download")}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => setDeleteFileTarget(entry)}
                    className="inline-flex items-center gap-1 rounded px-2 py-1.5 sm:py-1 text-11 text-danger-primary hover:bg-danger-subtle"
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
        title={editing?.path ?? t("files.editTitleFallback")}
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditing(null)}>{t("files.cancel")}</Button>
            <Button variant="primary" loading={saveMut.isPending} onClick={() => saveMut.mutate()}>
              <Save className="h-3.5 w-3.5" />
              {t("files.saveFile")}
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
        title={t("files.mkdirTitle")}
        footer={
          <>
            <Button variant="ghost" onClick={() => setMkdirOpen(false)}>{t("files.cancel")}</Button>
            <Button variant="primary" loading={mkdirMut.isPending} disabled={!mkdirName.trim()} onClick={() => mkdirMut.mutate()}>
              {t("files.create")}
            </Button>
          </>
        }
      >
        <Input id="mkdir-name" label={t("files.folderNameLabel")} value={mkdirName} onChange={(e) => setMkdirName(e.target.value)} autoFocus />
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteFileTarget)}
        onClose={() => setDeleteFileTarget(null)}
        onConfirm={() => {
          if (deleteFileTarget) {
            delMut.mutate(deleteFileTarget.path);
            setDeleteFileTarget(null);
          }
        }}
        title={t("common:actions.delete")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.file")}
        resourceName={deleteFileTarget?.path}
        description={t("files.confirmDelete", { path: deleteFileTarget?.path ?? "" })}
        expectedValue={deleteFileTarget?.name || deleteFileTarget?.path}
        confirmText={t("common:actions.delete")}
        loading={delMut.isPending}
      />
    </div>
  );
}

function ProcessesPanel({ wsId, nodeId, disabled }: { wsId: string; nodeId: string; disabled: boolean }) {
  const { t } = useTranslation(["nodes", "common"]);
  const [filter, setFilter] = useState("");
  const [killTarget, setKillTarget] = useState<RemoteProcess | null>(null);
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
    return <div className="p-8 text-center text-13 text-secondary">{t("processes.offline")}</div>;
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
        <Input id="proc-filter" placeholder={t("processes.filterPlaceholder")} value={filter} onChange={(e) => setFilter(e.target.value)} />
        <Button size="sm" variant="secondary" onClick={() => { void procsQuery.refetch(); void svcsQuery.refetch(); }}>
          {t("processes.refresh")}
        </Button>
      </div>

      {(procsQuery.isError || svcsQuery.isError || sigMut.isError || svcMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {procsQuery.isError && <p>{errorMessage(procsQuery.error, t("processes.loadProcsFailed"))}</p>}
          {svcsQuery.isError && <p>{errorMessage(svcsQuery.error, t("processes.loadSvcsFailed"))}</p>}
          {sigMut.isError && <p>{errorMessage(sigMut.error, t("processes.signalFailed"))}</p>}
          {svcMut.isError && <p>{errorMessage(svcMut.error, t("processes.serviceFailed"))}</p>}
        </div>
      )}

      <div
        tabIndex={0}
        role="region"
        aria-label={t("processes.procsTitle", { count: procs.length })}
        className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain"
      >
        <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">{t("processes.procsTitle", { count: procs.length })}</div>
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("processes.procColumns.pid")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("processes.procColumns.name")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("processes.procColumns.rss")}</th>
              <th className="text-left px-3 py-2 font-medium hidden md:table-cell">{t("processes.procColumns.command")}</th>
              <th className="text-right px-3 py-2 font-medium">{t("processes.procColumns.signal")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {procs.slice(0, 80).map((p) => (
              <tr key={p.pid} className="hover:bg-layer-transparent-hover">
                <td className="px-3 py-2 sm:py-1.5 font-code text-tertiary">{p.pid}</td>
                <td className="px-3 py-2 sm:py-1.5 font-medium text-primary">{p.name}</td>
                <td className="px-3 py-2 sm:py-1.5 font-code text-secondary whitespace-nowrap">{formatBytes(p.rss_bytes)}</td>
                <td className="px-3 py-2 sm:py-1.5 font-code text-tertiary max-w-md truncate hidden md:table-cell">{p.cmdline}</td>
                <td className="px-3 py-2 sm:py-1.5 text-right space-x-1 whitespace-nowrap">
                  {p.pid > 1 && (
                    <>
                      <button type="button" onClick={() => sigMut.mutate({ pid: p.pid, signal: "SIGTERM" })} className="rounded px-2 py-1 sm:px-1.5 sm:py-0.5 text-10 text-warning-primary hover:bg-warning-subtle">
                        TERM
                      </button>
                      <button type="button" onClick={() => setKillTarget(p)} className="rounded px-2 py-1 sm:px-1.5 sm:py-0.5 text-10 text-danger-primary hover:bg-danger-subtle">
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
        <div
          tabIndex={0}
          role="region"
          aria-label={t("processes.svcsTitle", { count: svcs.length })}
          className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain"
        >
          <div className="px-4 py-2.5 border-b border-subtle text-12 font-semibold text-primary">{t("processes.svcsTitle", { count: svcs.length })}</div>
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">{t("processes.svcColumns.unit")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("processes.svcColumns.state")}</th>
                <th className="text-left px-3 py-2 font-medium hidden md:table-cell">{t("processes.svcColumns.description")}</th>
                <th className="text-right px-3 py-2 font-medium">{t("processes.svcColumns.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {svcs.slice(0, 80).map((s) => (
                <tr key={s.name} className="hover:bg-layer-transparent-hover">
                  <td className="px-3 py-2 sm:py-1.5 font-code text-primary">{s.name}</td>
                  <td className="px-3 py-2 sm:py-1.5 whitespace-nowrap">
                    <Badge variant={s.active_state === "active" ? "success" : "neutral"}>{s.active_state}/{s.sub_state}</Badge>
                  </td>
                  <td className="px-3 py-2 sm:py-1.5 text-tertiary truncate max-w-md hidden md:table-cell">{s.description}</td>
                  <td className="px-3 py-2 sm:py-1.5 text-right space-x-1 whitespace-nowrap">
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "start" })} className="rounded px-2 py-1 sm:px-1.5 sm:py-0.5 text-10 text-success-primary hover:bg-success-subtle">{t("processes.start")}</button>
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "restart" })} className="rounded px-2 py-1 sm:px-1.5 sm:py-0.5 text-10 text-accent-primary hover:bg-accent-subtle">{t("processes.restart")}</button>
                    <button type="button" onClick={() => svcMut.mutate({ name: s.name, action: "stop" })} className="rounded px-2 py-1 sm:px-1.5 sm:py-0.5 text-10 text-danger-primary hover:bg-danger-subtle">{t("processes.stop")}</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmDeleteModal
        open={Boolean(killTarget)}
        onClose={() => setKillTarget(null)}
        onConfirm={() => {
          if (killTarget) {
            sigMut.mutate({ pid: killTarget.pid, signal: "SIGKILL" });
            setKillTarget(null);
          }
        }}
        title="SIGKILL"
        resourceType={t("common:confirmDeleteModal.resourceTypes.process")}
        resourceName={killTarget ? `${killTarget.name} (PID ${killTarget.pid})` : undefined}
        description={t("processes.confirmKill", { pid: killTarget?.pid ?? 0 })}
        expectedValue={killTarget ? String(killTarget.pid) : undefined}
        severity="warning"
        confirmText="SIGKILL"
        loading={sigMut.isPending}
      />
    </div>
  );
}
