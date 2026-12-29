import { useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  ArrowUpCircle,
  Bell,
  Check,
  ChevronRight,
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
  Upload,
} from "lucide-react";
import { api } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { nodesApi } from "./api";
import { BatchUpdateResultsBanner, NodeUpdateStatusBadge } from "./NodeUpdateFeedback";
import { copyText, formatBytes, formatSpeed, formatTimeAgo, formatUptime, formatVersion, isUpdateInProgress, usageBarColor } from "./utils";
import type { ManagedNode, NodeAlertRule, NodeAuthCodeCreateResult, NodeBatchUpdateItem, NodeTaskRun, Workspace } from "../../types/api";
import { Badge, Button, cn, EmptyState, Input, Modal, Spinner } from "../../components/ui";

type HubTab = "fleet" | "auth-codes" | "tasks" | "monitors" | "alerts" | "releases" | "audit";

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodesPage() {
  const { t } = useTranslation("nodes");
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
    { id: "fleet", label: t("hub.tabs.fleet"), icon: Server },
    { id: "auth-codes", label: t("hub.tabs.authCodes"), icon: KeyRound },
    { id: "tasks", label: t("hub.tabs.tasks"), icon: Terminal },
    { id: "monitors", label: t("hub.tabs.monitors"), icon: Activity },
    { id: "alerts", label: t("hub.tabs.alerts"), icon: Bell },
    { id: "releases", label: t("hub.tabs.releases"), icon: ArrowUpCircle },
    { id: "audit", label: t("hub.tabs.audit"), icon: FileSearch },
  ];

  if (workspaceQuery.isLoading) {
    return (
      <div className="py-12 flex justify-center">
        <Spinner size="md" label={t("hub.loadingPermissions")} />
      </div>
    );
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
          description={t("hub.guestDescription")}
        />
      </div>
    );
  }

  return (
    <div className="p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-20 font-semibold text-primary">{t("hub.title")}</h1>
          <p className="text-12 text-secondary mt-0.5">
            {t("hub.subtitle")}
          </p>
        </div>
        {canManage && (
          <Button size="sm" variant="primary" onClick={() => setTab("auth-codes")}>
            <KeyRound className="h-3.5 w-3.5" />
            {t("hub.addNode")}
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

      {tab === "fleet" && (
        <FleetTab wsId={wsId} canManage={canManage} isSystemAdmin={isSystemAdmin} onAddNode={() => setTab("auth-codes")} />
      )}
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

function FleetTab({
  wsId,
  canManage,
  isSystemAdmin,
  onAddNode,
}: {
  wsId: string;
  canManage: boolean;
  isSystemAdmin: boolean;
  onAddNode: () => void;
}) {
  const { t } = useTranslation("nodes");
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [viewMode, setViewMode] = useState<"cards" | "table">("cards");
  const [batchResults, setBatchResults] = useState<NodeBatchUpdateItem[]>([]);
  const [updatingNodeId, setUpdatingNodeId] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: "info" | "error"; text: string } | null>(null);

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId, search, statusFilter],
    queryFn: () => nodesApi.listNodes(wsId, { q: search || undefined, status: statusFilter || undefined }),
    refetchInterval: (q) => (q.state.error ? false : 3000),
    enabled: Boolean(wsId),
  });

  const checkOtaMut = useMutation({
    mutationFn: () => nodesApi.checkOTA(wsId),
    onSuccess: (snap) => {
      setNotice({
        kind: "info",
        text: snap.remote_manifest
          ? t("releases.ota.checkedLatest", { version: snap.remote_manifest.version })
          : t("releases.ota.checkedDone"),
      });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onError: (e) => {
      setNotice({
        kind: "error",
        text: t("releases.ota.checkFailed", { message: errorMessage(e, t("releases.ota.unknownError")) }),
      });
    },
  });

  const batchUpdateMut = useMutation({
    mutationFn: () => nodesApi.batchUpdate(wsId, { sync_if_needed: true }),
    onSuccess: (res) => {
      setBatchResults(Array.isArray(res) ? res : []);
      setNotice(null);
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onError: (e) => {
      setNotice({ kind: "error", text: errorMessage(e, t("releases.batchFailed")) });
    },
  });

  const singleUpdateMut = useMutation({
    mutationFn: (nodeId: string) => nodesApi.triggerUpdate(wsId, nodeId, { sync_if_needed: true }),
    onMutate: (nodeId) => {
      setUpdatingNodeId(nodeId);
    },
    onSuccess: (res) => {
      if (res.status === "up_to_date") {
        setNotice({ kind: "info", text: t("detail.updateUpToDate", { version: formatVersion(res.version) }) });
      } else if (res.synced_version) {
        setNotice({ kind: "info", text: t("detail.updateSyncedAndDispatched", { version: formatVersion(res.version) }) });
      } else {
        setNotice(null);
      }
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onError: (e) => {
      setNotice({ kind: "error", text: t("detail.updateError", { message: errorMessage(e, t("releases.ota.unknownError")) }) });
    },
    onSettled: () => {
      setUpdatingNodeId(null);
    },
  });

  const nodes = nodesQuery.data?.data ?? [];
  const totalNodes = nodesQuery.data?.meta?.total ?? nodes.length;
  const summary = nodesQuery.data?.summary;
  const outdatedOnlineNodes = nodes.filter(
    (n) => n.status === "online" && Boolean(n.available_version) && !isUpdateInProgress(n.update_status)
  );
  const latestTargetVersion = summary?.latest_agent_version || outdatedOnlineNodes[0]?.available_version || "";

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

      {/* One-click update callout when outdated online nodes exist */}
      {canManage && outdatedOnlineNodes.length > 0 && (
        <div className="rounded-xl border border-accent-subtle bg-accent-subtle/40 px-4 py-3 flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-start gap-2.5 min-w-0">
            <ArrowUpCircle className="h-4 w-4 text-accent-primary shrink-0 mt-0.5" />
            <div className="min-w-0">
              <div className="text-13 font-semibold text-primary">
                {t("fleet.updateAllBanner", {
                  count: outdatedOnlineNodes.length,
                  version: formatVersion(latestTargetVersion),
                })}
              </div>
              <p className="text-12 text-secondary">{t("fleet.updateAllBannerDesc")}</p>
            </div>
          </div>
          <Button
            size="sm"
            variant="primary"
            loading={batchUpdateMut.isPending}
            onClick={() => batchUpdateMut.mutate()}
          >
            <ArrowUpCircle className="h-3.5 w-3.5" />
            {t("fleet.updateAllButton", { count: outdatedOnlineNodes.length })}
          </Button>
        </div>
      )}

      {batchResults.length > 0 && (
        <BatchUpdateResultsBanner results={batchResults} onDismiss={() => setBatchResults([])} />
      )}

      {notice && (
        <div
          role="status"
          aria-live="polite"
          className={cn(
            "rounded-lg border px-3.5 py-2 text-12 flex items-center justify-between gap-3",
            notice.kind === "error"
              ? "border-danger-subtle bg-danger-subtle text-danger-primary"
              : "border-subtle bg-surface-2 text-secondary"
          )}
        >
          <span>{notice.text}</span>
          <button type="button" className="text-tertiary hover:text-primary shrink-0" onClick={() => setNotice(null)}>
            {t("detail.dismiss")}
          </button>
        </div>
      )}

      {/* Filters */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("fleet.searchPlaceholder")}
            className="h-8 w-60 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          />
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            className="h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary"
          >
            <option value="">{t("fleet.allStatuses")}</option>
            <option value="online">{t("fleet.statuses.online")}</option>
            <option value="offline">{t("fleet.statuses.offline")}</option>
            <option value="revoked">{t("fleet.statuses.revoked")}</option>
          </select>
        </div>
        <div className="flex items-center gap-1.5">
          {totalNodes > nodes.length && (
            <span className="text-11 text-warning-primary mr-2">
              {t("fleet.showingCount", { shown: nodes.length, total: totalNodes })}
            </span>
          )}
          {canManage && isSystemAdmin && (
            <Button size="xs" variant="secondary" loading={checkOtaMut.isPending} onClick={() => checkOtaMut.mutate()}>
              <RefreshCw className="h-3 w-3" />
              {t("fleet.checkUpdates")}
            </Button>
          )}
          <button
            type="button"
            onClick={() => setViewMode("cards")}
            className={cn("p-1.5 rounded-md", viewMode === "cards" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label={t("fleet.cardViewAria")}
          >
            <LayoutGrid className="h-4 w-4" />
          </button>
          <button
            type="button"
            onClick={() => setViewMode("table")}
            className={cn("p-1.5 rounded-md", viewMode === "table" ? "bg-accent-subtle text-accent-primary" : "text-tertiary hover:text-primary")}
            aria-label={t("fleet.tableViewAria")}
          >
            <List className="h-4 w-4" />
          </button>
        </div>
      </div>

      {nodesQuery.isLoading ? (
        <div className="py-12 flex justify-center">
          <Spinner size="md" label={t("fleet.loading")} />
        </div>
      ) : nodesQuery.isError ? (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-12 text-danger-primary flex items-center justify-between gap-3">
          <span>{errorMessage(nodesQuery.error, t("fleet.loadFailed"))}</span>
          <Button size="sm" variant="secondary" onClick={() => void nodesQuery.refetch()}>
            {t("fleet.retry")}
          </Button>
        </div>
      ) : nodes.length === 0 ? (
        <EmptyState
          icon={<Server className="h-5 w-5" />}
          title={t("fleet.emptyTitle")}
          description={
            canManage
              ? t("fleet.emptyDescriptionAdmin")
              : t("fleet.emptyDescriptionMember")
          }
          action={
            canManage ? (
              <Button variant="primary" size="sm" onClick={onAddNode}>
                {t("fleet.generateAuthCode")}
              </Button>
            ) : undefined
          }
        />
      ) : viewMode === "cards" ? (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {nodes.map((node) => (
            <NodeCard
              key={node.id}
              wsId={wsId}
              node={node}
              canManage={canManage}
              updating={updatingNodeId === node.id}
              onUpdate={() => singleUpdateMut.mutate(node.id)}
            />
          ))}
        </div>
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.node")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.status")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.cpu")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.mem")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.disk")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.net")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.uptime")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("fleet.columns.ver")}</th>
                {canManage && <th className="text-right px-3 py-2 font-medium">{t("fleet.columns.actions")}</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {nodes.map((n) => {
                const m = n.latest_metrics;
                const canUpdateRow =
                  canManage &&
                  n.status === "online" &&
                  !isUpdateInProgress(n.update_status) &&
                  (Boolean(n.available_version) || n.update_status?.stage === "failed");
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
                      </div>
                    </td>
                    {canManage && (
                      <td className="px-3 py-2 text-right">
                        {canUpdateRow && (
                          <Button
                            size="xs"
                            variant={n.update_status?.stage === "failed" ? "secondary" : "primary"}
                            loading={updatingNodeId === n.id}
                            onClick={() => singleUpdateMut.mutate(n.id)}
                          >
                            <ArrowUpCircle className="h-3 w-3" />
                            {n.update_status?.stage === "failed" ? t("fleet.retryUpdate") : t("fleet.updateNow")}
                          </Button>
                        )}
                      </td>
                    )}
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

function NodeCard({
  wsId,
  node,
  canManage,
  updating,
  onUpdate,
}: {
  wsId: string;
  node: ManagedNode;
  canManage: boolean;
  updating: boolean;
  onUpdate: () => void;
}) {
  const { t } = useTranslation("nodes");
  const m = node.latest_metrics;
  const online = node.status === "online";
  const inProgress = isUpdateInProgress(node.update_status);
  const failed = node.update_status?.stage === "failed";
  const showUpdateRow = Boolean(node.update_status || node.available_version);
  const showUpdateAction = canManage && online && !inProgress && (Boolean(node.available_version) || failed);

  return (
    <div className="group rounded-xl border border-subtle bg-surface-1 hover:border-strong transition-colors shadow-raised-100 flex flex-col">
      <Link to={`/w/${wsId}/nodes/${node.id}`} className="p-4 space-y-3 block flex-1">
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className={cn("h-2 w-2 rounded-full shrink-0", online ? "bg-success-primary" : node.status === "revoked" ? "bg-danger-primary" : "bg-icon-placeholder")} />
              <span className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary">{node.name}</span>
            </div>
            <div className="text-11 text-tertiary truncate mt-0.5 font-code">
              {node.os_name || "Linux"} · {node.arch || "amd64"} · {formatVersion(node.agent_version)}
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
          <span className="text-tertiary">{online ? t("fleet.upPrefix", { uptime: formatUptime(m?.uptime_sec) }) : formatTimeAgo(node.last_seen_at)}</span>
        </div>
      </Link>

      {showUpdateRow && (
        <div className="px-4 py-2.5 border-t border-subtle/60 bg-surface-2/50 rounded-b-xl flex items-center justify-between gap-2">
          <NodeUpdateStatusBadge status={node.update_status} availableVersion={node.available_version} />
          {showUpdateAction && (
            <Button
              size="xs"
              variant={failed ? "secondary" : "primary"}
              loading={updating}
              onClick={onUpdate}
            >
              <ArrowUpCircle className="h-3 w-3" />
              {failed ? t("fleet.retryUpdate") : t("fleet.updateNow")}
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
  const { t } = useTranslation("nodes");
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
          <div className="text-13 font-semibold text-primary">{t("authCodes.title")}</div>
          <p className="text-12 text-secondary">
            {t("authCodes.description")}
          </p>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-3 items-end">
            <div className="lg:col-span-2">
              <Input id="ac-label" label={t("authCodes.labelField")} placeholder="prod-sg-01" value={label} onChange={(e) => setLabel(e.target.value)} />
            </div>
            <Input id="ac-group" label={t("authCodes.groupField")} value={group} onChange={(e) => setGroup(e.target.value)} />
            <Input id="ac-uses" type="number" label={t("authCodes.maxUsesField")} value={maxUses} onChange={(e) => setMaxUses(Number(e.target.value) || 1)} />
            <Input id="ac-exp" type="number" label={t("authCodes.expiresField")} value={expiresHours} onChange={(e) => setExpiresHours(Number(e.target.value) || 24)} />
          </div>
          <div className="flex items-center gap-3">
            <Button variant="primary" size="sm" disabled={!label.trim()} loading={createMut.isPending} onClick={() => createMut.mutate()}>
              <Plus className="h-3.5 w-3.5" />
              {t("authCodes.generateButton")}
            </Button>
            {createMut.isError && <span className="text-12 text-danger-primary">{errorMessage(createMut.error, t("authCodes.createFailed"))}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("authCodes.readOnlyNotice")}
        </div>
      )}

      {codesQuery.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(codesQuery.error, t("authCodes.loadFailed"))}
        </div>
      )}
      {revokeMut.isError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary">
          {errorMessage(revokeMut.error, t("authCodes.revokeFailed"))}
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <table className="w-full text-12">
          <thead className="bg-surface-2 text-tertiary border-b border-subtle">
            <tr>
              <th className="text-left px-3 py-2 font-medium">{t("authCodes.columns.label")}</th>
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
                  <td className="px-3 py-2 font-code text-secondary">{c.code_prefix}...</td>
                  <td className="px-3 py-2 text-tertiary">{c.node_group}</td>
                  <td className="px-3 py-2 font-code">{c.used_count} / {c.max_uses}</td>
                  <td className="px-3 py-2 text-tertiary">{formatDateTime(c.expires_at)}</td>
                  <td className="px-3 py-2">
                    <Badge variant={status === "active" ? "success" : status === "revoked" ? "danger" : "neutral"}>{t(`authCodes.status.${status}`)}</Badge>
                  </td>
                  <td className="px-3 py-2 text-right">
                    {canManage && !c.revoked_at && (
                      <Button size="sm" variant="ghost" onClick={() => revokeMut.mutate(c.id)}>
                        {t("authCodes.revoke")}
                      </Button>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      <Modal open={Boolean(created)} onClose={() => setCreated(null)} title={t("authCodes.modalTitle")} description={t("authCodes.modalDescription")}>
        {created && (
          <div className="space-y-4">
            <CopyBlock label={t("authCodes.copyCodeLabel")} value={created.code} copied={copiedKey === "code"} onCopy={() => void doCopy("code", created.code)} />
            <CopyBlock label={t("authCodes.copyGuidedLabel")} value={created.install_cmd_guided} copied={copiedKey === "guided"} onCopy={() => void doCopy("guided", created.install_cmd_guided)} />
            <CopyBlock label={t("authCodes.copyHeadlessLabel")} value={created.install_cmd_headless} copied={copiedKey === "headless"} onCopy={() => void doCopy("headless", created.install_cmd_headless)} />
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
                <td className="px-3 py-2 font-code text-secondary">{r.metric} {r.operator} {r.threshold} {t("alerts.durationSuffix", { sec: r.duration_sec })}</td>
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
  const { t } = useTranslation("nodes");
  const qc = useQueryClient();
  const [version, setVersion] = useState("0.1.0");
  const [arch, setArch] = useState<"amd64" | "arm64">("amd64");
  const [notes, setNotes] = useState("");
  const [isLatest, setIsLatest] = useState(true);
  const [msg, setMsg] = useState("");
  const [otaMsg, setOtaMsg] = useState("");
  const [batchResults, setBatchResults] = useState<NodeBatchUpdateItem[]>([]);
  const [pushingReleaseId, setPushingReleaseId] = useState<string | null>(null);
  const [otaBaseUrl, setOtaBaseUrl] = useState("");
  const [otaAutoCheck, setOtaAutoCheck] = useState(true);
  const [otaIntervalMin, setOtaIntervalMin] = useState("360");
  const [otaAutoSync, setOtaAutoSync] = useState(true);
  const [otaAutoUpdateNodes, setOtaAutoUpdateNodes] = useState(false);
  const [otaDirty, setOtaDirty] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const listQuery = useQuery({ queryKey: ["node-releases", wsId], queryFn: () => nodesApi.listReleases(wsId) });
  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId, "", ""],
    queryFn: () => nodesApi.listNodes(wsId),
    enabled: Boolean(wsId),
    refetchInterval: (q) => (q.state.error ? false : 5000),
  });
  const otaQuery = useQuery({
    queryKey: ["node-releases-ota", wsId],
    queryFn: () => nodesApi.getOTAStatus(wsId),
    enabled: isSystemAdmin,
    staleTime: 30_000,
  });

  useEffect(() => {
    const s = otaQuery.data?.settings;
    if (!s || otaDirty) return;
    setOtaBaseUrl(s.update_base_url);
    setOtaAutoCheck(s.auto_check_enabled);
    setOtaIntervalMin(String(s.check_interval_minutes));
    setOtaAutoSync(s.auto_sync_releases);
    setOtaAutoUpdateNodes(s.auto_update_nodes);
  }, [otaQuery.data?.settings, otaDirty]);

  const checkOtaMut = useMutation({
    mutationFn: () => nodesApi.checkOTA(wsId),
    onSuccess: (snap) => {
      setOtaMsg(
        snap.remote_manifest
          ? t("releases.ota.checkedLatest", { version: snap.remote_manifest.version })
          : t("releases.ota.checkedDone")
      );
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
    onError: (e) => setOtaMsg(t("releases.ota.checkFailed", { message: errorMessage(e, t("releases.ota.unknownError")) })),
  });
  const syncOnlyMut = useMutation({
    mutationFn: () => nodesApi.syncReleases(wsId, false),
    onSuccess: (res) => {
      setOtaMsg(t("releases.ota.syncedMessage", { version: res.version }));
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
    onError: (e) => setOtaMsg(t("releases.ota.syncFailed", { message: errorMessage(e, t("releases.ota.unknownError")) })),
  });
  const saveOtaMut = useMutation({
    mutationFn: () => {
      const parsedInterval = Number.parseInt(otaIntervalMin, 10);
      return nodesApi.updateOTASettings(wsId, {
        update_base_url: otaBaseUrl.trim(),
        auto_check_enabled: otaAutoCheck,
        check_interval_minutes: Number.isFinite(parsedInterval) ? parsedInterval : 360,
        auto_sync_releases: otaAutoSync,
        auto_update_nodes: otaAutoUpdateNodes,
      });
    },
    onSuccess: () => {
      setOtaDirty(false);
      setOtaMsg(t("releases.ota.settingsSaved"));
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onError: (e) => setOtaMsg(t("releases.ota.settingsFailed", { message: errorMessage(e, t("releases.ota.unknownError")) })),
  });

  const delMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteRelease(wsId, id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
  });
  const latestMut = useMutation({
    mutationFn: (id: string) => nodesApi.setLatestRelease(wsId, id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
  });
  const batchUpdMut = useMutation({
    mutationFn: (releaseId?: string) =>
      nodesApi.batchUpdate(wsId, releaseId ? { release_id: releaseId } : { sync_if_needed: true }),
    onMutate: (releaseId) => {
      setPushingReleaseId(releaseId ?? null);
    },
    onSuccess: (res) => {
      setBatchResults(Array.isArray(res) ? res : []);
      setOtaMsg("");
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onSettled: () => {
      setPushingReleaseId(null);
    },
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
      setMsg(t("releases.uploadedMessage", { version, arch }));
      if (fileRef.current) fileRef.current.value = "";
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    } catch (e) {
      setMsg(t("releases.uploadFailed", { message: (e as Error).message }));
    }
  };

  const releases = listQuery.data?.data ?? [];
  const otaStatus = otaQuery.data;
  const remoteManifest = otaStatus?.remote_manifest;
  const fleetNodes = nodesQuery.data?.data ?? [];
  const onlineNodes = fleetNodes.filter((n) => n.status === "online");
  const outdatedOnlineCount = onlineNodes.filter((n) => Boolean(n.available_version)).length;

  const localLatestSummary = (["amd64", "arm64"] as const)
    .map((a) => {
      const match = releases.find((r) => r.arch === a && r.is_latest) ?? releases.find((r) => r.arch === a);
      return match ? `${a}: ${formatVersion(match.version)}` : null;
    })
    .filter(Boolean)
    .join(" · ");

  return (
    <div className="space-y-4">
      {/* 1. Unified One-Click Update Center */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div className="text-14 font-semibold text-primary">{t("releases.center.title")}</div>
            <p className="text-12 text-tertiary mt-0.5">{t("releases.center.subtitle")}</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {isSystemAdmin && (
              <>
                <Button size="sm" variant="secondary" loading={checkOtaMut.isPending} onClick={() => checkOtaMut.mutate()}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  {t("releases.ota.checkButton")}
                </Button>
                <Button size="sm" variant="ghost" loading={syncOnlyMut.isPending} onClick={() => syncOnlyMut.mutate()}>
                  <Download className="h-3.5 w-3.5" />
                  {t("releases.center.cacheOnlyButton")}
                </Button>
              </>
            )}
            {canManage && (
              <Button
                size="sm"
                variant="primary"
                loading={batchUpdMut.isPending && pushingReleaseId === null}
                onClick={() => batchUpdMut.mutate(undefined)}
              >
                <ArrowUpCircle className="h-3.5 w-3.5" />
                {t("releases.updateAll")}
              </Button>
            )}
          </div>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-12">
          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.ota.remoteVersion")}</div>
            <div className="mt-0.5 font-code font-medium text-primary">
              {remoteManifest
                ? formatVersion(remoteManifest.version)
                : nodesQuery.data?.summary?.latest_agent_version
                ? formatVersion(nodesQuery.data.summary.latest_agent_version)
                : t("releases.ota.notChecked")}
              {remoteManifest?.releaseDate ? <span className="ml-2 text-11 text-tertiary">{remoteManifest.releaseDate}</span> : null}
            </div>
            {otaStatus?.last_checked_at && (
              <div className="mt-1 text-11 text-tertiary">
                {t("releases.ota.lastCheck")}: {formatDateTime(otaStatus.last_checked_at)}
              </div>
            )}
            {otaStatus?.last_check_error && (
              <div className="mt-1 text-11 text-danger-primary truncate" title={otaStatus.last_check_error}>
                {otaStatus.last_check_error}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.center.localReady")}</div>
            <div className="mt-0.5 font-code font-medium text-primary">
              {localLatestSummary || t("releases.center.notSynced")}
            </div>
            {otaStatus?.last_synced_at && (
              <div className="mt-1 text-11 text-tertiary">
                {t("releases.ota.lastSync")}: {formatDateTime(otaStatus.last_synced_at)}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.center.fleetStatus")}</div>
            <div className="mt-0.5 font-medium text-primary">
              {onlineNodes.length === 0
                ? t("releases.center.noOnlineNodes")
                : outdatedOnlineCount > 0
                ? t("releases.center.outdatedCount", { outdated: outdatedOnlineCount, online: onlineNodes.length })
                : t("releases.center.allUpToDate", { online: onlineNodes.length })}
            </div>
          </div>
        </div>

        {batchResults.length > 0 && (
          <BatchUpdateResultsBanner results={batchResults} onDismiss={() => setBatchResults([])} />
        )}

        {otaMsg && <p className="text-12 text-secondary">{otaMsg}</p>}

        {isSystemAdmin && (
          <details className="group border-t border-subtle pt-3">
            <summary className="cursor-pointer list-none inline-flex items-center gap-1.5 text-12 font-medium text-secondary hover:text-primary select-none">
              <ChevronRight className="h-3.5 w-3.5 transition-transform group-open:rotate-90" />
              {t("releases.center.policyToggle")}
            </summary>
            <div className="mt-3 space-y-3">
              <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
                <div className="md:col-span-3">
                  <Input
                    id="ota-base-url"
                    label={t("releases.ota.mirrorUrlField")}
                    value={otaBaseUrl}
                    onChange={(e) => {
                      setOtaBaseUrl(e.target.value);
                      setOtaDirty(true);
                    }}
                    placeholder={otaStatus?.settings?.effective_base_url ?? "https://github.com/sysfox/InfoFlow/releases/latest/download"}
                  />
                </div>
                <Input
                  id="ota-interval"
                  type="number"
                  min={5}
                  max={43200}
                  label={t("releases.ota.intervalField")}
                  value={otaIntervalMin}
                  onChange={(e) => {
                    setOtaIntervalMin(e.target.value);
                    setOtaDirty(true);
                  }}
                />
              </div>
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-12 text-secondary">
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoCheck}
                    onChange={(e) => {
                      setOtaAutoCheck(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoCheck")}
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoSync}
                    onChange={(e) => {
                      setOtaAutoSync(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoSync")}
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoUpdateNodes}
                    onChange={(e) => {
                      setOtaAutoUpdateNodes(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoUpdateNodes")}
                </label>
                <Button size="sm" variant="secondary" loading={saveOtaMut.isPending} onClick={() => saveOtaMut.mutate()}>
                  {t("releases.ota.saveSettings")}
                </Button>
              </div>
            </div>
          </details>
        )}
      </div>

      {(listQuery.isError || delMut.isError || latestMut.isError || batchUpdMut.isError) && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1">
          {listQuery.isError && <p>{errorMessage(listQuery.error, t("releases.loadFailed"))}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, t("releases.deleteFailed"))}</p>}
          {latestMut.isError && <p>{errorMessage(latestMut.error, t("releases.setLatestFailed"))}</p>}
          {batchUpdMut.isError && <p>{errorMessage(batchUpdMut.error, t("releases.batchFailed"))}</p>}
        </div>
      )}

      {/* 2. Cached Release Packages Table */}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3.5 py-2.5 border-b border-subtle text-12 font-semibold text-primary">
          {t("releases.center.tableTitle")}
        </div>
        {releases.length === 0 ? (
          <div className="p-6 text-center space-y-1">
            <div className="text-13 font-medium text-primary">{t("releases.emptyTitle")}</div>
            <p className="text-12 text-tertiary">{t("releases.emptyDescription")}</p>
          </div>
        ) : (
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th className="text-left px-3 py-2 font-medium">{t("releases.columns.version")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("releases.columns.platform")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("releases.columns.size")}</th>
                <th className="text-left px-3 py-2 font-medium">{t("releases.columns.sha256")}</th>
                <th className="text-right px-3 py-2 font-medium">{t("releases.columns.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {releases.map((rel) => (
                <tr key={rel.id}>
                  <td className="px-3 py-2 font-code font-medium text-primary">
                    {formatVersion(rel.version)} {rel.is_latest && <Badge variant="success">{t("releases.latestBadge")}</Badge>}
                  </td>
                  <td className="px-3 py-2 font-code text-secondary">{rel.os}/{rel.arch}</td>
                  <td className="px-3 py-2 font-code text-tertiary">{formatBytes(rel.size_bytes)}</td>
                  <td className="px-3 py-2 font-code text-tertiary">{rel.sha256.slice(0, 16)}...</td>
                  <td className="px-3 py-2 text-right space-x-1 whitespace-nowrap">
                    {canManage && (
                      <Button
                        size="xs"
                        variant="secondary"
                        loading={batchUpdMut.isPending && pushingReleaseId === rel.id}
                        onClick={() => batchUpdMut.mutate(rel.id)}
                      >
                        <ArrowUpCircle className="h-3 w-3" />
                        {t("releases.pushVersion")}
                      </Button>
                    )}
                    {isSystemAdmin && (
                      <>
                        {!rel.is_latest && (
                          <Button size="xs" variant="ghost" onClick={() => latestMut.mutate(rel.id)}>
                            {t("releases.setLatest")}
                          </Button>
                        )}
                        <Button size="xs" variant="ghost" onClick={() => delMut.mutate(rel.id)}>
                          <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                        </Button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {/* 3. Manual Offline Binary Upload (System Admin Only) */}
      {isSystemAdmin ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div>
            <div className="text-13 font-semibold text-primary">{t("releases.uploadTitle")}</div>
            <p className="text-12 text-tertiary mt-0.5">{t("releases.uploadSubtitle")}</p>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2 items-end">
            <Input id="rel-ver" label={t("releases.versionField")} value={version} onChange={(e) => setVersion(e.target.value)} placeholder="0.2.0" />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">{t("releases.archField")}</label>
              <select value={arch} onChange={(e) => setArch(e.target.value as "amd64" | "arm64")} className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary">
                <option value="amd64">linux/amd64</option>
                <option value="arm64">linux/arm64</option>
              </select>
            </div>
            <Input id="rel-notes" label={t("releases.notesField")} value={notes} onChange={(e) => setNotes(e.target.value)} placeholder={t("releases.notesPlaceholder")} />
            <div>
              <label className="block text-12 font-medium text-secondary mb-1">{t("releases.binaryField")}</label>
              <input ref={fileRef} type="file" className="text-11 text-secondary w-full" />
            </div>
          </div>
          <div className="flex items-center gap-4">
            <label className="inline-flex items-center gap-1.5 text-12 text-secondary">
              <input type="checkbox" checked={isLatest} onChange={(e) => setIsLatest(e.target.checked)} />
              {t("releases.markLatest")}
            </label>
            <Button size="sm" variant="secondary" onClick={() => void handleUpload()}>
              <Upload className="h-3.5 w-3.5" />
              {t("releases.uploadButton")}
            </Button>
            {msg && <span className="text-12 text-secondary">{msg}</span>}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("releases.sysAdminOnlyNotice")}
        </div>
      )}
    </div>
  );
}

// --- 7. Audit Logs ---

function AuditTab({ wsId }: { wsId: string }) {
  const { t } = useTranslation("nodes");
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
