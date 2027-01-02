import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  ArrowUpCircle,
  Bell,
  Check,
  Copy,
  Download,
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
} from "lucide-react";
import { api } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { useTelemetryStream } from "../../hooks/useTelemetryStream";
import { formatDateTime } from "../../i18n/format";
import { nodesApi } from "./api";
import { NodeUpdateCenter } from "./NodeUpdateCenter";
import { NodeUninstallGuide } from "./NodeUninstallGuide";
import { FleetUpdateBar, NodeUpdateStatusBadge } from "./NodeUpdateFeedback";
import { useFleetUpdate } from "./useNodeUpdates";
import {
  copyText,
  formatBytes,
  formatSpeed,
  formatTimeAgo,
  formatUptime,
  formatVersion,
  getAgentMasterOrigin,
  pickLatestComputeReleases,
  resolveReleaseDownloadUrl,
  triggerSignedDownload,
  usageBarColor,
} from "./utils";
import type { ManagedNode, NodeAlertRule, NodeAuthCode, NodeAuthCodeCreateResult, NodeBatchUpdateItem, NodeKind, NodeRelease, NodeTaskRun, Workspace } from "../../types/api";
import { Badge, Button, cn, EmptyState, Input, Modal, PageSkeleton, SkeletonCard } from "../../components/ui";

type HubTab = "fleet" | "auth-codes" | "tasks" | "monitors" | "alerts" | "releases" | "audit";

const VALID_HUB_TABS: readonly HubTab[] = [
  "fleet",
  "auth-codes",
  "tasks",
  "monitors",
  "alerts",
  "releases",
  "audit",
];

function isValidHubTab(value: string | null): value is HubTab {
  return Boolean(value && VALID_HUB_TABS.includes(value as HubTab));
}

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodesPage() {
  const { t } = useTranslation("nodes");
  const { wsId = "" } = useParams<{ wsId: string }>();
  const { user } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const tabParam = searchParams.get("tab");
  const tab: HubTab = isValidHubTab(tabParam) ? tabParam : "fleet";

  const setTab = (next: HubTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "fleet") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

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
    { id: "fleet", label: t("hub.tabs.fleet"), icon: Server },
    { id: "auth-codes", label: t("hub.tabs.authCodes"), icon: KeyRound },
    { id: "tasks", label: t("hub.tabs.tasks"), icon: Terminal },
    { id: "monitors", label: t("hub.tabs.monitors"), icon: Activity },
    { id: "alerts", label: t("hub.tabs.alerts"), icon: Bell },
    { id: "releases", label: t("hub.tabs.releases"), icon: ArrowUpCircle },
    { id: "audit", label: t("hub.tabs.audit"), icon: FileSearch },
  ];

  if (workspaceQuery.isLoading) {
    return <PageSkeleton variant="cards" />;
  }

  if (workspaceQuery.isError) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-13 text-danger-primary">
          {errorMessage(workspaceQuery.error, t("hub.loadPermissionsFailed"))}
        </div>
      </div>
    );
  }

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Server className="h-5 w-5" />}
          title={t("hub.guestTitle")}
        />
      </div>
    );
  }

  return (
    <div className="p-4 sm:p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-20 font-semibold text-primary">{t("hub.title")}</h1>
        {canManage && (
          <Button size="sm" variant="primary" onClick={() => setTab("auth-codes")}>
            <KeyRound className="h-3.5 w-3.5" />
            {t("hub.addNode")}
          </Button>
        )}
      </div>

      <nav aria-label={t("hub.title")} className="if-scroll-fade-x flex items-center gap-1 border-b border-subtle overflow-x-auto scrollbar-none">
        {tabs.map((item) => {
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

      <div key={tab} className="if-tab-enter">
        {tab === "fleet" && (
          <FleetTab wsId={wsId} canManage={canManage} onAddNode={() => setTab("auth-codes")} />
        )}
        {tab === "auth-codes" && (
          <AuthCodesTab
            wsId={wsId}
            canManage={canManage}
            isSystemAdmin={isSystemAdmin}
            onOpenReleases={() => setTab("releases")}
          />
        )}
        {tab === "tasks" && <TasksTab wsId={wsId} canManage={canManage} />}
        {tab === "monitors" && <MonitorsTab wsId={wsId} canManage={canManage} />}
        {tab === "alerts" && <AlertsTab wsId={wsId} canManage={canManage} />}
        {tab === "releases" && <NodeUpdateCenter wsId={wsId} canManage={canManage} isSystemAdmin={isSystemAdmin} />}
        {tab === "audit" && <AuditTab wsId={wsId} canManage={canManage} />}
      </div>
    </div>
  );
}

function NodeKindBadge({ kind }: { kind?: NodeKind }) {
  const { t } = useTranslation("nodes");
  const normalized: NodeKind = kind === "compute" ? "compute" : "gateway";
  return (
    <Badge variant={normalized === "compute" ? "info" : "neutral"}>
      {t(`fleet.kinds.${normalized}`)}
    </Badge>
  );
}

// --- 1. Fleet Overview ---

function FleetTab({
  wsId,
  canManage,
  onAddNode,
}: {
  wsId: string;
  canManage: boolean;
  onAddNode: () => void;
}) {
  const { t } = useTranslation("nodes");
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [kindFilter, setKindFilter] = useState<"" | NodeKind>("");
  const [tagFilter, setTagFilter] = useState("");
  const [viewMode, setViewMode] = useState<"cards" | "table">("cards");
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [batchExecOpen, setBatchExecOpen] = useState(false);
  const [batchCmd, setBatchCmd] = useState("uptime");
  const [batchTimeoutSec, setBatchTimeoutSec] = useState(60);
  const [batchExecResults, setBatchExecResults] = useState<NodeTaskRun[] | null>(null);
  const [batchExecError, setBatchExecError] = useState("");
  const [batchUpdateSummary, setBatchUpdateSummary] = useState<NodeBatchUpdateItem[] | null>(null);
  const [batchUpdateError, setBatchUpdateError] = useState("");
  const fleetUpdate = useFleetUpdate(wsId);
  const telemetry = useTelemetryStream({ wsId, scope: "nodes", enabled: Boolean(wsId) });

  const deleteNodeMut = useMutation({
    mutationFn: (nodeId: string) => nodesApi.deleteNode(wsId, nodeId),
    onSuccess: (_res, nodeId) => {
      setSelectedIds((prev) => {
        if (!prev.has(nodeId)) return prev;
        const next = new Set(prev);
        next.delete(nodeId);
        return next;
      });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
  });

  const batchExecMut = useMutation({
    mutationFn: (payload: { node_ids: string[]; command: string; timeout_sec: number }) =>
      nodesApi.batchExec(wsId, payload),
    onSuccess: (res) => {
      setBatchExecError("");
      setBatchExecResults(res);
      void qc.invalidateQueries({ queryKey: ["node-task-runs", wsId] });
    },
    onError: (err) => {
      setBatchExecError(errorMessage(err, t("fleet.bulk.execFailed")));
    },
  });

  const batchUpdateMut = useMutation({
    mutationFn: (nodeIds: string[]) =>
      nodesApi.batchUpdate(wsId, { node_ids: nodeIds, sync_if_needed: true }),
    onSuccess: (res) => {
      setBatchUpdateError("");
      setBatchUpdateSummary(res);
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
    onError: (err) => {
      setBatchUpdateError(errorMessage(err, t("fleet.bulk.updateFailed")));
    },
  });

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId, search, statusFilter],
    queryFn: () => nodesApi.listNodes(wsId, { q: search || undefined, status: statusFilter || undefined }),
    refetchInterval: (q) => (q.state.error ? false : telemetry.connected ? 30_000 : 3000),
    enabled: Boolean(wsId),
  });

  const rawNodes = nodesQuery.data?.data ?? [];
  const nodes = rawNodes.map((n) => {
    const live = telemetry.liveNodes[n.id];
    return live ? { ...n, latest_metrics: live } : n;
  });
  const allTags = Array.from(
    new Set(nodes.flatMap((n) => n.tags ?? []).filter((tag) => Boolean(tag?.trim())))
  ).sort();
  const visibleNodes = nodes.filter((n) => {
    if (kindFilter && (n.node_kind === "compute" ? "compute" : "gateway") !== kindFilter) {
      return false;
    }
    if (tagFilter && !(n.tags ?? []).includes(tagFilter)) {
      return false;
    }
    return true;
  });
  const nodeIdSet = new Set(nodes.map((n) => n.id));
  const activeSelectedIds = Array.from(selectedIds).filter((id) => nodeIdSet.has(id));
  const allVisibleSelected =
    visibleNodes.length > 0 && visibleNodes.every((n) => selectedIds.has(n.id));
  const toggleSelectNode = (nodeId: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(nodeId)) next.delete(nodeId);
      else next.add(nodeId);
      return next;
    });
  };
  const toggleSelectAllVisible = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (allVisibleSelected) {
        for (const n of visibleNodes) next.delete(n.id);
      } else {
        for (const n of visibleNodes) next.add(n.id);
      }
      return next;
    });
  };
  const totalNodes = nodesQuery.data?.meta?.total ?? nodes.length;
  const baseSummary = nodesQuery.data?.summary;
  const summary = (() => {
    if (!baseSummary || Object.keys(telemetry.liveNodes).length === 0) return baseSummary;
    let cpuSum = 0;
    let memSum = 0;
    let netIn = 0;
    let netOut = 0;
    let count = 0;
    for (const n of nodes) {
      if (n.status === "online" && n.latest_metrics) {
        cpuSum += n.latest_metrics.cpu_percent;
        memSum += n.latest_metrics.mem_percent;
        netIn += n.latest_metrics.net_in_speed;
        netOut += n.latest_metrics.net_out_speed;
        count += 1;
      }
    }
    return count > 0
      ? {
          ...baseSummary,
          avg_cpu_percent: cpuSum / count,
          avg_mem_percent: memSum / count,
          total_net_in_speed: netIn,
          total_net_out_speed: netOut,
        }
      : baseSummary;
  })();

  return (
    <div className="space-y-4">
      {/* KPI strip */}
      <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-6 gap-3">
        <KpiCard label={t("fleet.kpi.onlineTotal")} value={`${summary?.online_nodes ?? 0} / ${summary?.total_nodes ?? 0}`} />
        <KpiCard label={t("fleet.kpi.avgCpu")} value={`${(summary?.avg_cpu_percent ?? 0).toFixed(1)}%`} />
        <KpiCard label={t("fleet.kpi.avgMem")} value={`${(summary?.avg_mem_percent ?? 0).toFixed(1)}%`} />
        <KpiCard label={t("fleet.kpi.netRx")} value={formatSpeed(summary?.total_net_in_speed)} />
        <KpiCard label={t("fleet.kpi.netTx")} value={formatSpeed(summary?.total_net_out_speed)} />
        <KpiCard
          label={t("fleet.kpi.firingAlerts")}
          value={String(summary?.firing_alerts ?? 0)}
          accent={(summary?.firing_alerts ?? 0) > 0 ? "danger" : undefined}
        />
      </div>

      {/* Single unified update bar (compressed to 1 button) */}
      <FleetUpdateBar
        nodes={nodes}
        summary={summary}
        canManage={canManage}
        pending={fleetUpdate.pending}
        results={fleetUpdate.results}
        error={fleetUpdate.error}
        onUpdate={fleetUpdate.run}
        onDismiss={fleetUpdate.dismiss}
      />

      {/* Filters */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto">
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("fleet.searchPlaceholder")}
            className="h-9 sm:h-8 w-full sm:w-60 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          />
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            className="h-9 sm:h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          >
            <option value="">{t("fleet.allStatuses")}</option>
            <option value="online">{t("fleet.statuses.online")}</option>
            <option value="offline">{t("fleet.statuses.offline")}</option>
            <option value="revoked">{t("fleet.statuses.revoked")}</option>
          </select>
          {allTags.length > 0 && (
            <select
              value={tagFilter}
              onChange={(e) => setTagFilter(e.target.value)}
              aria-label={t("fleet.bulk.allTags")}
              className="h-9 sm:h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
            >
              <option value="">{t("fleet.bulk.allTags")}</option>
              {allTags.map((tag) => (
                <option key={tag} value={tag}>
                  {tag}
                </option>
              ))}
            </select>
          )}
          <div
            role="group"
            aria-label={t("fleet.columns.kind")}
            className="inline-flex items-center rounded-lg border border-subtle bg-surface-2 p-0.5"
          >
            {(["", "gateway", "compute"] as const).map((kind) => (
              <button
                key={kind || "all"}
                type="button"
                aria-pressed={kindFilter === kind}
                onClick={() => setKindFilter(kind)}
                className={cn(
                  "px-2.5 py-1 text-11 font-medium rounded-md transition-colors whitespace-nowrap",
                  kindFilter === kind
                    ? "bg-surface-1 text-primary shadow-sm"
                    : "text-tertiary hover:text-primary"
                )}
              >
                {t(`fleet.kinds.${kind || "all"}`)}
              </button>
            ))}
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          {totalNodes > visibleNodes.length && (
            <span className="text-11 text-warning-primary mr-2">
              {t("fleet.showingCount", { shown: visibleNodes.length, total: totalNodes })}
            </span>
          )}
          <button
            type="button"
            onClick={() => setViewMode("cards")}
            className={cn("if-touch-target p-1.5 rounded-md inline-flex items-center justify-center", viewMode === "cards" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label={t("fleet.cardViewAria")}
          >
            <LayoutGrid className="h-4 w-4" />
          </button>
          <button
            type="button"
            onClick={() => setViewMode("table")}
            className={cn("if-touch-target p-1.5 rounded-md inline-flex items-center justify-center", viewMode === "table" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label={t("fleet.tableViewAria")}
          >
            <List className="h-4 w-4" />
          </button>
        </div>
      </div>

      {/* Inline batch action bar */}
      {canManage && activeSelectedIds.length > 0 && (
        <div
          role="region"
          aria-label={t("fleet.bulk.selectedCount", { count: activeSelectedIds.length })}
          className="rounded-lg border border-accent-subtle bg-accent-subtle/30 px-3.5 py-2 flex flex-wrap items-center justify-between gap-2"
        >
          <div className="flex items-center gap-3 text-12">
            <span className="font-semibold text-primary">
              {t("fleet.bulk.selectedCount", { count: activeSelectedIds.length })}
            </span>
            <button
              type="button"
              onClick={toggleSelectAllVisible}
              className="text-accent-primary hover:underline"
            >
              {allVisibleSelected ? t("fleet.bulk.clear") : t("fleet.bulk.selectAll")}
            </button>
            <button
              type="button"
              onClick={() => setSelectedIds(new Set())}
              className="text-tertiary hover:text-primary"
            >
              {t("fleet.bulk.clear")}
            </button>
          </div>
          <div className="flex items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                setBatchExecResults(null);
                setBatchExecError("");
                setBatchExecOpen(true);
              }}
            >
              <Terminal className="h-3.5 w-3.5" aria-hidden="true" />
              {t("fleet.bulk.batchExec")}
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={batchUpdateMut.isPending}
              onClick={() => {
                setBatchUpdateSummary(null);
                setBatchUpdateError("");
                batchUpdateMut.mutate(activeSelectedIds);
              }}
            >
              <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
              {t("fleet.bulk.batchUpdate")}
            </Button>
          </div>
        </div>
      )}

      {(batchUpdateError || batchUpdateSummary) && (
        <div
          className={cn(
            "rounded-lg border px-3.5 py-2 text-12 flex items-center justify-between gap-2",
            batchUpdateError
              ? "border-danger-subtle bg-danger-subtle text-danger-primary"
              : "border-subtle bg-surface-1 text-secondary"
          )}
        >
          <span>
            {batchUpdateError ||
              (() => {
                const items = batchUpdateSummary ?? [];
                const dispatched = items.filter((r) => r.status === "dispatched").length;
                const upToDate = items.filter((r) => r.status === "up_to_date").length;
                const offline = items.filter((r) => r.status === "offline").length;
                const failed = items.filter((r) => r.status === "error" || r.status === "no_release").length;
                return t("fleet.bulk.updateSummary", { dispatched, upToDate, offline, failed });
              })()}
          </span>
          <button
            type="button"
            onClick={() => {
              setBatchUpdateError("");
              setBatchUpdateSummary(null);
            }}
            className="text-tertiary hover:text-primary shrink-0"
          >
            {t("update.dismiss")}
          </button>
        </div>
      )}

      {nodesQuery.isLoading ? (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4" role="status" aria-busy="true">
          {Array.from({ length: 3 }).map((_, i) => (
            <SkeletonCard key={i} lines={3} hasFooter />
          ))}
        </div>
      ) : nodesQuery.isError ? (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-12 text-danger-primary flex items-center justify-between gap-3">
          <span>{errorMessage(nodesQuery.error, t("fleet.loadFailed"))}</span>
          <Button size="sm" variant="secondary" onClick={() => void nodesQuery.refetch()}>
            {t("fleet.retry")}
          </Button>
        </div>
      ) : visibleNodes.length === 0 ? (
        <EmptyState
          icon={<Server className="h-5 w-5" />}
          title={t("fleet.emptyTitle")}
          action={
            canManage ? (
              <Button variant="primary" size="sm" onClick={onAddNode}>
                {t("fleet.generateAuthCode")}
              </Button>
            ) : undefined
          }
        />
      ) : viewMode === "cards" ? (
        <div className="space-y-3">
          {canManage && visibleNodes.length > 0 && (
            <label className="inline-flex items-center gap-2 text-11 text-secondary cursor-pointer select-none">
              <input
                type="checkbox"
                checked={allVisibleSelected}
                onChange={toggleSelectAllVisible}
                className="h-3.5 w-3.5 rounded border-subtle accent-accent-primary"
              />
              <span>{t("fleet.bulk.selectAll")}</span>
            </label>
          )}
          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
            {visibleNodes.map((node) => (
              <NodeCard
                key={node.id}
                wsId={wsId}
                node={node}
                selectable={canManage}
                selected={selectedIds.has(node.id)}
                onToggleSelect={() => toggleSelectNode(node.id)}
                canDeleteRevoked={canManage && node.status === "revoked"}
                onDelete={() => {
                  if (window.confirm(t("detail.confirmDelete", { name: node.name }))) {
                    deleteNodeMut.mutate(node.id);
                  }
                }}
              />
            ))}
          </div>
        </div>
      ) : (
        <div
          tabIndex={0}
          role="region"
          aria-label={t("hub.tabs.fleet")}
          className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain"
        >
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                {canManage && (
                  <th scope="col" className="w-9 px-3 py-2">
                    <input
                      type="checkbox"
                      aria-label={t("fleet.bulk.selectAll")}
                      checked={allVisibleSelected}
                      onChange={toggleSelectAllVisible}
                      className="h-3.5 w-3.5 rounded border-subtle accent-accent-primary"
                    />
                  </th>
                )}
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.node")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.kind")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.status")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.cpu")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.mem")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.disk")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.net")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.uptime")}</th>
                <th scope="col" className="text-left px-3 py-2 font-medium">{t("fleet.columns.ver")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {visibleNodes.map((n) => {
                const m = n.latest_metrics;
                const isSelected = selectedIds.has(n.id);
                return (
                  <tr key={n.id} className={cn("hover:bg-layer-transparent-hover", isSelected && "bg-accent-subtle/20")}>
                    {canManage && (
                      <td className="px-3 py-2">
                        <input
                          type="checkbox"
                          aria-label={t("fleet.bulk.selectNode", { name: n.name })}
                          checked={isSelected}
                          onChange={() => toggleSelectNode(n.id)}
                          className="h-3.5 w-3.5 rounded border-subtle accent-accent-primary"
                        />
                      </td>
                    )}
                    <td className="px-3 py-2">
                      <Link to={`/w/${wsId}/nodes/${n.id}`} className="font-medium text-primary hover:text-accent-primary">
                        {n.name}
                      </Link>
                      <div className="text-11 text-tertiary font-code">{n.public_ip || n.hostname}</div>
                    </td>
                    <td className="px-3 py-2">
                      <NodeKindBadge kind={n.node_kind} />
                    </td>
                    <td className="px-3 py-2">
                      <Badge
                        variant={n.status === "online" ? "success" : n.status === "revoked" ? "danger" : "neutral"}
                        dotColor={n.status === "online" ? "var(--bg-success-primary)" : n.status === "revoked" ? "var(--bg-danger-primary)" : undefined}
                      >
                        {t(`fleet.statuses.${n.status}`)}
                      </Badge>
                    </td>
                    <td className="px-3 py-2 font-code">{m ? `${m.cpu_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `${m.mem_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `${m.disk_percent.toFixed(1)}%` : "-"}</td>
                    <td className="px-3 py-2 font-code">{m ? `↓${formatSpeed(m.net_in_speed)} ↑${formatSpeed(m.net_out_speed)}` : "-"}</td>
                    <td className="px-3 py-2 font-code">{formatUptime(m?.uptime_sec)}</td>
                    <td className="px-3 py-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-code text-tertiary">{formatVersion(n.agent_version)}</span>
                        <NodeUpdateStatusBadge status={n.update_status} availableVersion={n.available_version} />
                        {canManage && n.status === "revoked" && (
                          <Button
                            size="xs"
                            variant="ghost"
                            className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                            onClick={() => {
                              if (window.confirm(t("detail.confirmDelete", { name: n.name }))) {
                                deleteNodeMut.mutate(n.id);
                              }
                            }}
                          >
                            <Trash2 className="h-3 w-3" aria-hidden="true" />
                            {t("detail.delete")}
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <Modal
        open={batchExecOpen}
        onClose={() => setBatchExecOpen(false)}
        title={t("fleet.bulk.execModalTitle", { count: activeSelectedIds.length })}
        footer={
          <>
            <Button variant="ghost" onClick={() => setBatchExecOpen(false)}>
              {t("fleet.bulk.close")}
            </Button>
            <Button
              variant="primary"
              loading={batchExecMut.isPending}
              disabled={!batchCmd.trim() || activeSelectedIds.length === 0}
              onClick={() =>
                batchExecMut.mutate({
                  node_ids: activeSelectedIds,
                  command: batchCmd.trim(),
                  timeout_sec: Math.max(5, Math.min(3600, Number(batchTimeoutSec) || 60)),
                })
              }
            >
              <Play className="h-3.5 w-3.5" aria-hidden="true" />
              {t("fleet.bulk.runCommand")}
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <Input
            id="bulk-exec-cmd"
            label={t("fleet.bulk.commandLabel")}
            placeholder={t("fleet.bulk.commandPlaceholder")}
            value={batchCmd}
            className="font-code"
            onChange={(e) => setBatchCmd(e.target.value)}
          />
          <Input
            id="bulk-exec-timeout"
            label={t("fleet.bulk.timeoutLabel")}
            type="number"
            min={5}
            max={3600}
            value={String(batchTimeoutSec)}
            onChange={(e) => setBatchTimeoutSec(Number(e.target.value) || 60)}
          />
          {batchExecError && (
            <p className="text-12 text-danger-primary">{batchExecError}</p>
          )}
          {batchExecResults && (
            <div className="max-h-60 overflow-y-auto rounded-lg border border-subtle divide-y divide-subtle/60 bg-layer-1">
              {batchExecResults.map((run) => (
                <div key={run.id} className="p-2.5 space-y-1 text-11">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-primary">{run.node_name || run.node_id}</span>
                    <Badge variant={run.status === "succeeded" ? "success" : "danger"}>{run.status}</Badge>
                  </div>
                  {(run.stdout || run.stderr) && (
                    <pre className="whitespace-pre-wrap break-all font-code text-secondary max-h-24 overflow-y-auto">
                      {run.stdout || run.stderr}
                    </pre>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </Modal>
    </div>
  );
}

function KpiCard({ label, value, accent }: { label: string; value: string; accent?: "danger" }) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 px-3 py-2.5 sm:px-3.5 sm:py-3">
      <div className="text-11 text-tertiary truncate">{label}</div>
      <div className={cn("text-16 sm:text-18 font-semibold font-code mt-0.5 tabular-nums", accent === "danger" ? "text-danger-primary" : "text-primary")}>
        {value}
      </div>
    </div>
  );
}

function NodeCard({
  wsId,
  node,
  selectable = false,
  selected = false,
  onToggleSelect,
  canDeleteRevoked = false,
  onDelete,
}: {
  wsId: string;
  node: ManagedNode;
  selectable?: boolean;
  selected?: boolean;
  onToggleSelect?: () => void;
  canDeleteRevoked?: boolean;
  onDelete?: () => void;
}) {
  const { t } = useTranslation("nodes");
  const m = node.latest_metrics;
  const online = node.status === "online";
  const showUpdateRow = Boolean(node.update_status || node.available_version || canDeleteRevoked);

  return (
    <div
      className={cn(
        "group rounded-xl border bg-surface-1 hover:border-strong transition-colors shadow-raised-100 flex flex-col",
        selected ? "border-accent-strong ring-1 ring-accent-strong/40" : "border-subtle"
      )}
    >
      <Link to={`/w/${wsId}/nodes/${node.id}`} className="p-4 space-y-3 block flex-1">
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              {selectable && onToggleSelect && (
                <input
                  type="checkbox"
                  aria-label={t("fleet.bulk.selectNode", { name: node.name })}
                  checked={selected}
                  onClick={(e) => e.stopPropagation()}
                  onChange={onToggleSelect}
                  className="h-3.5 w-3.5 rounded border-subtle accent-accent-primary shrink-0"
                />
              )}
              <span className={cn("h-2 w-2 rounded-full shrink-0", online ? "bg-success-primary" : node.status === "revoked" ? "bg-danger-primary" : "bg-icon-placeholder")} />
              <span className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary">{node.name}</span>
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <NodeKindBadge kind={node.node_kind} />
              <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary max-w-[110px] truncate">{node.node_group}</span>
            </div>
          </div>
          <div className="text-11 text-tertiary font-code flex flex-wrap items-center gap-x-1.5 gap-y-0.5 leading-snug">
            <span className="whitespace-nowrap">{node.os_name || "Linux"}</span>
            <span aria-hidden="true">·</span>
            <span className="whitespace-nowrap">{node.arch || "amd64"}</span>
            <span aria-hidden="true">·</span>
            <span className="whitespace-nowrap text-secondary">{formatVersion(node.agent_version)}</span>
          </div>
        </div>

        <div className="space-y-2">
          <MiniBar label="CPU" pct={m?.cpu_percent ?? 0} right={`${(m?.cpu_percent ?? 0).toFixed(1)}% · ${node.cpu_cores || 0}c`} />
          <MiniBar label="MEM" pct={m?.mem_percent ?? 0} right={`${formatBytes(m?.mem_used_bytes)} / ${formatBytes(node.mem_total_bytes)}`} />
          <MiniBar label="DSK" pct={m?.disk_percent ?? 0} right={`${formatBytes(m?.disk_used_bytes)} / ${formatBytes(node.disk_total_bytes)}`} />
        </div>

        <div className="pt-2 border-t border-subtle/60 flex items-center justify-between text-11 font-code text-secondary">
          <span>↓ {formatSpeed(m?.net_in_speed)} · ↑ {formatSpeed(m?.net_out_speed)}</span>
          <span className="text-tertiary">{online ? t("fleet.upPrefix", { uptime: formatUptime(m?.uptime_sec) }) : formatTimeAgo(node.last_seen_at)}</span>
        </div>
      </Link>

      {showUpdateRow && (
        <div className="px-4 py-2 border-t border-subtle/60 bg-surface-2/50 rounded-b-xl flex items-center justify-between gap-2">
          <NodeUpdateStatusBadge status={node.update_status} availableVersion={node.available_version} />
          {canDeleteRevoked && onDelete && (
            <Button
              size="xs"
              variant="ghost"
              className="ml-auto text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
              onClick={onDelete}
            >
              <Trash2 className="h-3 w-3" aria-hidden="true" />
              {t("detail.delete")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

function MiniBar({ label, pct, right }: { label: string; pct: number; right: string }) {
  return (
    <div className="space-y-0.5">
      <div className="flex items-center justify-between text-11">
        <span className="text-tertiary font-medium">{label}</span>
        <span className="font-code text-secondary tabular-nums">{right}</span>
      </div>
      <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
        <div
          className={cn("h-full rounded-full transition-[width] duration-150 ease-linear", usageBarColor(pct))}
          style={{ width: `${Math.min(100, pct)}%` }}
        />
      </div>
    </div>
  );
}

// --- 2. Auth Codes & Guided Installer ---

function AuthCodesTab({
  wsId,
  canManage,
  isSystemAdmin,
  onOpenReleases,
}: {
  wsId: string;
  canManage: boolean;
  isSystemAdmin: boolean;
  onOpenReleases: () => void;
}) {
  const { t } = useTranslation("nodes");
  const qc = useQueryClient();
  const [label, setLabel] = useState("");
  const [nodeKind, setNodeKind] = useState<NodeKind>("gateway");
  const [group, setGroup] = useState("default");
  const [maxUses, setMaxUses] = useState(1);
  const [expiresHours, setExpiresHours] = useState(24);
  const [created, setCreated] = useState<NodeAuthCodeCreateResult | null>(null);
  const [copiedKey, setCopiedKey] = useState("");
  const [downloadingId, setDownloadingId] = useState("");
  const [downloadErr, setDownloadErr] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<NodeAuthCode | null>(null);

  const codesQuery = useQuery({
    queryKey: ["node-auth-codes", wsId],
    queryFn: () => nodesApi.listAuthCodes(wsId),
    enabled: Boolean(wsId) && canManage,
  });

  const computeReleasesQuery = useQuery({
    queryKey: ["node-releases", wsId, "compute"],
    queryFn: () => nodesApi.listReleases(wsId, { agent_kind: "compute" }),
    enabled: Boolean(wsId),
  });

  const latestCompute = pickLatestComputeReleases(computeReleasesQuery.data?.data ?? []);
  const availableInstallers = [
    latestCompute.windowsAmd64
      ? { rel: latestCompute.windowsAmd64, label: t("authCodes.downloadWindows"), primary: true }
      : null,
    latestCompute.linuxAmd64
      ? { rel: latestCompute.linuxAmd64, label: t("authCodes.downloadLinux", { arch: "amd64" }), primary: false }
      : null,
    latestCompute.linuxArm64
      ? { rel: latestCompute.linuxArm64, label: t("authCodes.downloadLinux", { arch: "arm64" }), primary: false }
      : null,
  ].filter((x): x is { rel: NodeRelease; label: string; primary: boolean } => x !== null);

  const handleDownloadInstaller = async (rel: NodeRelease) => {
    setDownloadErr("");
    setDownloadingId(rel.id);
    try {
      const res = await nodesApi.getReleaseDownloadUrl(wsId, rel.id, {
        agent_kind: rel.agent_kind,
        os: rel.os,
        arch: rel.arch,
      });
      triggerSignedDownload(resolveReleaseDownloadUrl(res));
    } catch (err) {
      setDownloadErr(errorMessage(err, t("authCodes.downloadFailed")));
    } finally {
      setDownloadingId("");
    }
  };

  const createMut = useMutation({
    mutationFn: () =>
      nodesApi.createAuthCode(wsId, {
        label: label.trim(),
        node_group: group.trim() || "default",
        node_kind: nodeKind,
        max_uses: maxUses,
        expires_in_hours: expiresHours,
      }),
    onSuccess: (res) => {
      setCreated(res);
      setLabel("");
      void qc.invalidateQueries({ queryKey: ["node-auth-codes", wsId] });
    },
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteAuthCode(wsId, id),
    onSuccess: () => {
      setDeleteTarget(null);
      void qc.invalidateQueries({ queryKey: ["node-auth-codes", wsId] });
    },
  });

  const doCopy = async (key: string, text: string) => {
    await copyText(text);
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(""), 1500);
  };

  const origin = getAgentMasterOrigin();
  const isComputeCreated = created?.auth_code.node_kind === "compute";
  const computeWinCmd = created
    ? created.install_cmd_windows ||
      `$env:INFOFLOW_AUTH_CODE='${created.code}'; $env:INFOFLOW_MASTER='${origin}'; irm ${origin}/api/v1/agent/install-compute.ps1 | iex`
    : "";
  const computeLinuxCmd = created
    ? created.install_cmd_linux ||
      created.install_cmd_headless ||
      `curl -fsSL ${origin}/api/v1/agent/install-compute.sh | INFOFLOW_AUTH_CODE='${created.code}' bash -s -- --master ${origin} --yes`
    : "";

  return (
    <div className="space-y-4">
      {canManage ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="text-13 font-semibold text-primary">{t("authCodes.title")}</div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-6 gap-3 items-end">
            <div className="lg:col-span-2">
              <Input id="ac-label" label={t("authCodes.labelField")} placeholder={nodeKind === "compute" ? "gpu-win-01" : "prod-sg-01"} value={label} onChange={(e) => setLabel(e.target.value)} />
            </div>
            <div>
              <label htmlFor="ac-kind" className="block text-12 font-medium text-secondary mb-1">
                {t("authCodes.kindField")}
              </label>
              <select
                id="ac-kind"
                value={nodeKind}
                onChange={(e) => setNodeKind(e.target.value === "compute" ? "compute" : "gateway")}
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
              >
                <option value="gateway">{t("authCodes.kinds.gateway")}</option>
                <option value="compute">{t("authCodes.kinds.compute")}</option>
              </select>
            </div>
            <Input id="ac-group" label={t("authCodes.groupField")} value={group} onChange={(e) => setGroup(e.target.value)} />
            <Input id="ac-uses" type="number" label={t("authCodes.maxUsesField")} value={maxUses} onChange={(e) => setMaxUses(Number(e.target.value) || 1)} />
            <Input id="ac-exp" type="number" label={t("authCodes.expiresField")} value={expiresHours} onChange={(e) => setExpiresHours(Number(e.target.value) || 24)} />
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <Button variant="primary" size="sm" disabled={!label.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              <Plus className="h-3.5 w-3.5" />
              {t("authCodes.generateButton")}
            </Button>
            {createMut.isError && <span className="text-12 text-danger-primary">{errorMessage(createMut.error, t("authCodes.createFailed"))}</span>}
          </div>
          {nodeKind === "compute" && (
            <div className="pt-2 border-t border-subtle flex flex-wrap items-center gap-2 text-12">
              <span className="text-secondary font-medium">{t("authCodes.installerTitle")}:</span>
              {availableInstallers.length > 0 ? (
                availableInstallers.map(({ rel, label: btnLabel, primary }) => (
                  <Button
                    key={rel.id}
                    size="xs"
                    variant={primary ? "secondary" : "ghost"}
                    loading={downloadingId === rel.id}
                    onClick={() => void handleDownloadInstaller(rel)}
                  >
                    <Download className="h-3 w-3" aria-hidden="true" />
                    {btnLabel} · {formatVersion(rel.version)}
                  </Button>
                ))
              ) : (
                <>
                  <span className="text-tertiary">{t("authCodes.noInstallerSynced")}</span>
                  {isSystemAdmin && (
                    <button
                      type="button"
                      onClick={onOpenReleases}
                      className="text-accent-primary hover:underline"
                    >
                      {t("authCodes.goToReleases")}
                    </button>
                  )}
                </>
              )}
              {downloadErr && <span className="text-danger-primary">{downloadErr}</span>}
            </div>
          )}
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("authCodes.readOnlyNotice")}
        </div>
      )}

      {canManage && codesQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(codesQuery.error, t("authCodes.loadFailed"))}
        </div>
      )}
      {deleteMut.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(deleteMut.error, t("authCodes.deleteFailed"))}
        </div>
      )}

      {canManage && (
      <div
        tabIndex={0}
        role="region"
        aria-label={t("hub.tabs.authCodes")}
        className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain"
      >
        {(codesQuery.data?.data ?? []).length === 0 && !codesQuery.isLoading ? (
          <EmptyState
            icon={<KeyRound className="h-5 w-5" />}
            title={t("authCodes.emptyTitle")}
          />
        ) : (
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.label")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.kind")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.prefix")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.group")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.uses")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.expires")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.status")}</th>
              <th className="text-right px-3 py-2 font-medium">{t("authCodes.columns.actions")}</th>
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
                  <td className="px-3 py-2"><NodeKindBadge kind={c.node_kind} /></td>
                  <td className="px-3 py-2 font-code text-secondary">{c.code_prefix}...</td>
                  <td className="px-3 py-2 text-tertiary">{c.node_group}</td>
                  <td className="px-3 py-2 font-code">{c.used_count} / {c.max_uses}</td>
                  <td className="px-3 py-2 text-tertiary">{formatDateTime(c.expires_at)}</td>
                  <td className="px-3 py-2">
                    <Badge variant={status === "active" ? "success" : status === "revoked" ? "danger" : "neutral"}>{t(`authCodes.status.${status}`)}</Badge>
                  </td>
                  <td className="px-3 py-2 text-right">
                    {canManage && (
                      <Button
                        size="sm"
                        variant="ghost"
                        className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                        onClick={() => {
                          deleteMut.reset();
                          setDeleteTarget(c);
                        }}
                      >
                        <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                        {t("authCodes.delete")}
                      </Button>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
        )}
      </div>
      )}

      <details className="rounded-xl border border-subtle bg-surface-1 group">
        <summary className="px-4 py-3 text-13 font-semibold text-primary cursor-pointer flex items-center gap-2 list-none select-none">
          <Terminal className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
          <span>{t("uninstall.title")}</span>
        </summary>
        <div className="px-4 pb-4 pt-3 border-t border-subtle">
          <NodeUninstallGuide />
        </div>
      </details>

      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => {
          if (!deleteMut.isPending) setDeleteTarget(null);
        }}
        title={t("authCodes.deleteModalTitle")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" disabled={deleteMut.isPending} onClick={() => setDeleteTarget(null)}>
              {t("detail.close")}
            </Button>
            <Button
              variant="danger"
              loading={deleteMut.isPending}
              onClick={() => {
                if (deleteTarget) deleteMut.mutate(deleteTarget.id);
              }}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              {t("authCodes.delete")}
            </Button>
          </>
        }
      >
        {deleteTarget && (
          <p className="text-13 text-secondary leading-relaxed">
            {!deleteTarget.revoked_at &&
            new Date(deleteTarget.expires_at).getTime() >= Date.now() &&
            deleteTarget.used_count < deleteTarget.max_uses
              ? t("authCodes.confirmDeleteActive", { label: deleteTarget.label })
              : t("authCodes.confirmDelete", { label: deleteTarget.label })}
          </p>
        )}
      </Modal>

      <Modal open={Boolean(created)} onClose={() => setCreated(null)} title={t("authCodes.modalTitle")}>
        {created && (
          <div className="space-y-4">
            {isComputeCreated && (
              <div className="rounded-lg border border-subtle bg-surface-2 p-3 space-y-2">
                <div className="text-12 font-medium text-primary">{t("authCodes.installerTitle")}</div>
                {availableInstallers.length > 0 ? (
                  <div className="flex flex-wrap items-center gap-2">
                    {availableInstallers.map(({ rel, label: btnLabel, primary }) => (
                      <Button
                        key={rel.id}
                        size="sm"
                        variant={primary ? "primary" : "secondary"}
                        loading={downloadingId === rel.id}
                        onClick={() => void handleDownloadInstaller(rel)}
                      >
                        <Download className="h-3.5 w-3.5" aria-hidden="true" />
                        {btnLabel} ({formatVersion(rel.version)} · {formatBytes(rel.size_bytes)})
                      </Button>
                    ))}
                  </div>
                ) : (
                  <div className="flex flex-wrap items-center gap-2 text-12">
                    <span className="text-tertiary">{t("authCodes.noInstallerSynced")}</span>
                    {isSystemAdmin && (
                      <button
                        type="button"
                        onClick={() => {
                          setCreated(null);
                          onOpenReleases();
                        }}
                        className="text-accent-primary hover:underline"
                      >
                        {t("authCodes.goToReleases")}
                      </button>
                    )}
                  </div>
                )}
                {downloadErr && <div className="text-11 text-danger-primary">{downloadErr}</div>}
              </div>
            )}
            <CopyBlock label={t("authCodes.copyCodeLabel")} value={created.code} copied={copiedKey === "code"} onCopy={() => void doCopy("code", created.code)} />
            {isComputeCreated ? (
              <>
                <CopyBlock label={t("authCodes.masterUrlLabel")} value={origin} copied={copiedKey === "master"} onCopy={() => void doCopy("master", origin)} />
                <details className="rounded-lg border border-subtle bg-layer-1 group">
                  <summary className="px-3 py-2 text-12 font-medium text-secondary cursor-pointer select-none flex items-center gap-1.5 list-none">
                    <Terminal className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
                    <span>{t("authCodes.cliFallbackTitle")}</span>
                  </summary>
                  <div className="px-3 pb-3 pt-2 border-t border-subtle space-y-3">
                    <CopyBlock label={t("authCodes.copyComputeWindowsLabel")} value={computeWinCmd} copied={copiedKey === "win"} onCopy={() => void doCopy("win", computeWinCmd)} />
                    <CopyBlock label={t("authCodes.copyComputeLinuxLabel")} value={computeLinuxCmd} copied={copiedKey === "linux"} onCopy={() => void doCopy("linux", computeLinuxCmd)} />
                  </div>
                </details>
              </>
            ) : (
              <>
                <CopyBlock label={t("authCodes.copyGuidedLabel")} value={created.install_cmd_guided} copied={copiedKey === "guided"} onCopy={() => void doCopy("guided", created.install_cmd_guided)} />
                <CopyBlock label={t("authCodes.copyHeadlessLabel")} value={created.install_cmd_headless} copied={copiedKey === "headless"} onCopy={() => void doCopy("headless", created.install_cmd_headless)} />
              </>
            )}
          </div>
        )}
      </Modal>
    </div>
  );
}

function CopyBlock({ label, value, copied, onCopy }: { label: string; value: string; copied: boolean; onCopy: () => void }) {
  const { t } = useTranslation("nodes");
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between text-11 text-secondary">
        <span>{label}</span>
        <button type="button" onClick={onCopy} className="inline-flex items-center gap-1 text-accent-primary hover:underline">
          {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
          {copied ? t("authCodes.copied") : t("authCodes.copy")}
        </button>
      </div>
      <pre className="rounded-lg bg-[#0d1117] text-[#e6edf3] p-2.5 text-11 font-code overflow-x-auto whitespace-pre-wrap break-all">{value}</pre>
    </div>
  );
}

// --- 3. Batch & Cron Tasks ---

function TasksTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const { t } = useTranslation("nodes");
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
            <div className="text-13 font-semibold text-primary">{t("tasks.batchTitle")}</div>
            <div className="flex flex-wrap gap-2">
              <input value={batchCmd} onChange={(e) => setBatchCmd(e.target.value)} className="flex-1 min-w-[240px] h-8 rounded-md border border-subtle bg-layer-1 px-2.5 font-code text-12 text-primary" />
              <input value={batchGroup} onChange={(e) => setBatchGroup(e.target.value)} placeholder={t("tasks.groupPlaceholder")} className="w-44 h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary" />
              <Button size="sm" variant="primary" loading={batchMut.isPending} onClick={() => batchMut.mutate()}>
                <Play className="h-3.5 w-3.5" />
                {t("tasks.runOnFleet")}
              </Button>
            </div>
            {batchMut.isError && <p className="text-12 text-danger-primary">{errorMessage(batchMut.error, t("tasks.batchFailed"))}</p>}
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
            <div className="text-13 font-semibold text-primary">{t("tasks.createTitle")}</div>
            <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
              <Input id="t-name" label={t("tasks.nameField")} value={name} onChange={(e) => setName(e.target.value)} placeholder={t("tasks.namePlaceholder")} />
              <Input id="t-cmd" label={t("tasks.commandField")} value={command} onChange={(e) => setCommand(e.target.value)} placeholder={t("tasks.commandPlaceholder")} />
              <Input id="t-cron" label={t("tasks.scheduleField")} value={cronExpr} onChange={(e) => setCronExpr(e.target.value)} placeholder={t("tasks.schedulePlaceholder")} />
              <Input id="t-grp" label={t("tasks.targetGroupField")} value={targetGroup} onChange={(e) => setTargetGroup(e.target.value)} placeholder={t("tasks.targetGroupPlaceholder")} />
            </div>
            <Button size="sm" variant="secondary" disabled={!name.trim() || !command.trim()} loading={createTaskMut.isPending} onClick={() => createTaskMut.mutate()}>
              {t("tasks.createButton")}
            </Button>
            {createTaskMut.isError && <p className="text-12 text-danger-primary">{errorMessage(createTaskMut.error, t("tasks.createFailed"))}</p>}
          </div>
        </>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("tasks.readOnlyNotice")}
        </div>
      )}

      {(tasksQuery.isError || runsQuery.isError || runTaskMut.isError || delTaskMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {tasksQuery.isError && <p>{errorMessage(tasksQuery.error, t("tasks.loadTasksFailed"))}</p>}
          {runsQuery.isError && <p>{errorMessage(runsQuery.error, t("tasks.loadRunsFailed"))}</p>}
          {runTaskMut.isError && <p>{errorMessage(runTaskMut.error, t("tasks.runFailed"))}</p>}
          {delTaskMut.isError && <p>{errorMessage(delTaskMut.error, t("tasks.deleteFailed"))}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("tasks.columns.name")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("tasks.columns.schedule")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("tasks.columns.command")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("tasks.columns.nextRun")}</th>
              <th className="text-right px-3 py-2 font-medium">{t("tasks.columns.actions")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(tasksQuery.data?.data ?? []).map((task) => (
              <tr key={task.id}>
                <td className="px-3 py-2 font-medium text-primary">{task.name}</td>
                <td className="px-3 py-2 font-code text-secondary">{task.cron_expr || t("tasks.manual")}</td>
                <td className="px-3 py-2 font-code text-tertiary max-w-xs truncate">{task.command}</td>
                <td className="px-3 py-2 text-tertiary">{task.next_run_at ? formatDateTime(task.next_run_at) : "-"}</td>
                <td className="px-3 py-2 text-right space-x-1">
                  {canManage && (
                    <>
                      <Button size="sm" variant="ghost" onClick={() => runTaskMut.mutate(task.id)}>{t("tasks.run")}</Button>
                      <Button size="sm" variant="ghost" onClick={() => delTaskMut.mutate(task.id)}>{t("tasks.delete")}</Button>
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
          <span className="text-12 font-semibold text-primary">{t("tasks.recentRuns")}</span>
          {runsTotal > runsPageSize && (
            <div className="flex items-center gap-2 text-11 text-secondary">
              <span>
                {t("tasks.pagination", {
                  from: runs.length === 0 ? 0 : runsOffset + 1,
                  to: runsOffset + runs.length,
                  total: runsTotal,
                })}
              </span>
              <Button
                size="xs"
                variant="ghost"
                disabled={runsOffset === 0}
                onClick={() => setRunsOffset((o) => Math.max(0, o - runsPageSize))}
              >
                {t("tasks.prev")}
              </Button>
              <Button
                size="xs"
                variant="ghost"
                disabled={runsOffset + runs.length >= runsTotal}
                onClick={() => setRunsOffset((o) => o + runsPageSize)}
              >
                {t("tasks.next")}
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
  const { t } = useTranslation("nodes");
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
          <div className="text-13 font-semibold text-primary">{t("monitors.title")}</div>
          <div className="grid grid-cols-1 md:grid-cols-5 gap-2 items-end">
            <Input id="m-name" label={t("monitors.nameField")} value={name} onChange={(e) => setName(e.target.value)} placeholder={t("monitors.namePlaceholder")} />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">{t("monitors.typeField")}</label>
              <select value={mType} onChange={(e) => setMType(e.target.value as "tcp" | "http")} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="tcp">TCP</option>
                <option value="http">HTTP(S)</option>
              </select>
            </div>
            <div className="md:col-span-2">
              <Input id="m-target" label={t("monitors.targetField")} value={target} onChange={(e) => setTarget(e.target.value)} placeholder={mType === "tcp" ? "example.com:443" : "https://example.com/healthz"} />
            </div>
            <Input id="m-int" type="number" label={t("monitors.intervalField")} value={intervalSec} onChange={(e) => setIntervalSec(Number(e.target.value) || 30)} />
          </div>
          <div className="flex items-center gap-3">
            <Button size="sm" variant="primary" disabled={!name.trim() || !target.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              {t("monitors.createButton")}
            </Button>
            {createMut.isError && <span className="text-12 text-danger-primary">{errorMessage(createMut.error, t("monitors.createFailed"))}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("monitors.readOnlyNotice")}
        </div>
      )}

      {(listQuery.isError || delMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {listQuery.isError && <p>{errorMessage(listQuery.error, t("monitors.loadFailed"))}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, t("monitors.deleteFailed"))}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.name")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.type")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.target")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.uptime24h")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.avgLatency")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("monitors.columns.lastCheck")}</th>
              <th className="text-right px-3 py-2 font-medium">{t("monitors.columns.actions")}</th>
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
                    <span className="text-tertiary">{t("monitors.pending")}</span>
                  ) : (
                    <Badge variant={m.last_success ? "success" : "danger"}>{m.last_success ? t("monitors.up") : t("monitors.down")}</Badge>
                  )}
                </td>
                <td className="px-3 py-2 text-right">
                  {canManage && <Button size="sm" variant="ghost" onClick={() => delMut.mutate(m.id)}>{t("monitors.delete")}</Button>}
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

const ALERT_OPERATOR_SYMBOLS: Record<string, string> = {
  gt: ">",
  gte: ">=",
  lt: "<",
  lte: "<=",
  eq: "=",
};

function formatAlertRuleCondition(metric: string, operator: string, threshold: number): string {
  const label = metric.replace(/_/g, " ").toUpperCase();
  const sym = ALERT_OPERATOR_SYMBOLS[operator] ?? operator;
  return `${label} ${sym} ${threshold}`;
}

function AlertsTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const { t } = useTranslation("nodes");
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
          <div className="text-13 font-semibold text-primary">{t("alerts.createTitle")}</div>
          <div className="grid grid-cols-1 md:grid-cols-6 gap-2 items-end">
            <div className="md:col-span-2">
              <Input id="a-name" label={t("alerts.nameField")} value={name} onChange={(e) => setName(e.target.value)} placeholder={t("alerts.namePlaceholder")} />
            </div>
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">{t("alerts.metricField")}</label>
              <select value={metric} onChange={(e) => setMetric(e.target.value as NodeAlertRule["metric"])} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="cpu">{t("alerts.metrics.cpu")}</option>
                <option value="memory">{t("alerts.metrics.memory")}</option>
                <option value="disk">{t("alerts.metrics.disk")}</option>
                <option value="load1">{t("alerts.metrics.load1")}</option>
                <option value="net_traffic">{t("alerts.metrics.net_traffic")}</option>
                <option value="offline">{t("alerts.metrics.offline")}</option>
              </select>
            </div>
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">{t("alerts.opField")}</label>
              <select value={operator} onChange={(e) => setOperator(e.target.value as NodeAlertRule["operator"])} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="gt">&gt;</option>
                <option value="lt">&lt;</option>
                <option value="eq">=</option>
              </select>
            </div>
            <Input id="a-thr" type="number" label={t("alerts.thresholdField")} value={threshold} onChange={(e) => setThreshold(Number(e.target.value))} />
            <Input id="a-dur" type="number" label={t("alerts.sustainField")} value={durationSec} onChange={(e) => setDurationSec(Number(e.target.value))} />
          </div>
          <div className="flex flex-wrap gap-2 items-end">
            <div className="flex-1 min-w-[240px]">
              <Input id="a-wh" label={t("alerts.webhookField")} value={webhookUrl} onChange={(e) => setWebhookUrl(e.target.value)} placeholder="https://hooks.example.com/alert" />
            </div>
            <Button size="sm" variant="primary" disabled={!name.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              {t("alerts.createButton")}
            </Button>
          </div>
          {createMut.isError && <p className="text-12 text-danger-primary">{errorMessage(createMut.error, t("alerts.createFailed"))}</p>}
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("alerts.readOnlyNotice")}
        </div>
      )}

      {(rulesQuery.isError || eventsQuery.isError || delMut.isError || resolveMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {rulesQuery.isError && <p>{errorMessage(rulesQuery.error, t("alerts.loadRulesFailed"))}</p>}
          {eventsQuery.isError && <p>{errorMessage(eventsQuery.error, t("alerts.loadEventsFailed"))}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, t("alerts.deleteRuleFailed"))}</p>}
          {resolveMut.isError && <p>{errorMessage(resolveMut.error, t("alerts.resolveFailed"))}</p>}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3 py-2 border-b border-subtle text-12 font-semibold text-primary">{t("alerts.rulesTitle")}</div>
        <table className="w-full text-12">
          <tbody className="divide-y divide-subtle/60">
            {(rulesQuery.data?.data ?? []).map((r) => (
              <tr key={r.id}>
                <td className="px-3 py-2 font-medium text-primary">{r.name}</td>
                <td className="px-3 py-2 font-code text-secondary">
                  {formatAlertRuleCondition(r.metric, r.operator, r.threshold)} {t("alerts.durationSuffix", { sec: r.duration_sec })}
                </td>
                <td className="px-3 py-2 text-right">
                  {canManage && <Button size="sm" variant="ghost" onClick={() => delMut.mutate(r.id)}>{t("alerts.delete")}</Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3 py-2 border-b border-subtle text-12 font-semibold text-primary">{t("alerts.eventsTitle")}</div>
        <table className="w-full text-12">
          <tbody className="divide-y divide-subtle/60">
            {(eventsQuery.data?.data ?? []).map((ev) => (
              <tr key={ev.id}>
                <td className="px-3 py-2"><Badge variant={ev.status === "firing" ? "danger" : "success"}>{ev.status}</Badge></td>
                <td className="px-3 py-2 text-primary">{ev.message}</td>
                <td className="px-3 py-2 text-tertiary">{formatTimeAgo(ev.triggered_at)}</td>
                <td className="px-3 py-2 text-right">
                  {canManage && ev.status === "firing" && (
                    <Button size="sm" variant="ghost" onClick={() => resolveMut.mutate(ev.id)}>{t("alerts.resolve")}</Button>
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

function AuditTab({ wsId, canManage }: { wsId: string; canManage: boolean }) {
  const { t } = useTranslation("nodes");
  const [action, setAction] = useState("");
  const [offset, setOffset] = useState(0);
  const pageSize = 100;
  const logsQuery = useQuery({
    queryKey: ["node-audit-logs", wsId, action, offset],
    queryFn: () => nodesApi.listAuditLogs(wsId, { action: action || undefined, limit: pageSize, offset }),
    enabled: Boolean(wsId) && canManage,
  });
  const logs = logsQuery.data?.data ?? [];
  const logsTotal = logsQuery.data?.meta?.total ?? logs.length;

  if (!canManage) {
    return (
      <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
        {t("audit.readOnlyNotice")}
      </div>
    );
  }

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
            placeholder={t("audit.filterPlaceholder")}
            className="h-8 w-72 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          />
          <Button size="sm" variant="secondary" onClick={() => void logsQuery.refetch()}>
            <RefreshCw className="h-3.5 w-3.5" />
            {t("audit.refresh")}
          </Button>
        </div>
        {logsTotal > pageSize && (
          <div className="flex items-center gap-2 text-11 text-secondary">
            <span>
              {t("audit.pagination", {
                from: logs.length === 0 ? 0 : offset + 1,
                to: offset + logs.length,
                total: logsTotal,
              })}
            </span>
            <Button
              size="xs"
              variant="ghost"
              disabled={offset === 0}
              onClick={() => setOffset((o) => Math.max(0, o - pageSize))}
            >
              {t("audit.prev")}
            </Button>
            <Button
              size="xs"
              variant="ghost"
              disabled={offset + logs.length >= logsTotal}
              onClick={() => setOffset((o) => o + pageSize)}
            >
              {t("audit.next")}
            </Button>
          </div>
        )}
      </div>
      {logsQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(logsQuery.error, t("audit.loadFailed"))}
        </div>
      )}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.time")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.action")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.node")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.target")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.actor")}</th>
              <th className="text-left px-3 py-2 font-medium">{t("audit.columns.ip")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-subtle/60">
            {(logsQuery.data?.data ?? []).map((log) => (
              <tr key={log.id}>
                <td className="px-3 py-1.5 text-tertiary whitespace-nowrap">{formatDateTime(log.created_at)}</td>
                <td className="px-3 py-1.5 font-code text-accent-primary">{log.action}</td>
                <td className="px-3 py-1.5 text-primary">{log.node_name || "-"}</td>
                <td className="px-3 py-1.5 font-code text-secondary max-w-xs truncate">{log.target}</td>
                <td className="px-3 py-1.5 text-tertiary">{log.actor_name || t("audit.systemActor")}</td>
                <td className="px-3 py-1.5 font-code text-tertiary">{log.source_ip || "-"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
