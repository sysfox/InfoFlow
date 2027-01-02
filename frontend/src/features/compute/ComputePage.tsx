import { useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Cpu, History, ListOrdered, Lock, Plus, RefreshCw, Square } from "lucide-react";
import { api } from "../../api/client";
import { Badge, Button, cn, EmptyState, Skeleton, SkeletonCard, SkeletonRow } from "../../components/ui";
import { formatTimeAgo } from "../nodes/utils";
import { useTelemetryStream } from "../../hooks/useTelemetryStream";
import { computeApi } from "./api";
import { ComputeNodeCard } from "./ComputeNodeCard";
import { ComputeNodeSettingsDrawer } from "./ComputeNodeSettingsDrawer";
import { JobDetailDrawer } from "./JobDetailDrawer";
import { SubmitJobModal, type SubmitJobPrefill } from "./SubmitJobModal";
import {
  formatDurationSec,
  getJobNodeLabel,
  isActiveJobStatus,
  jobStatusBadgeVariant,
  type JobDTO,
  type LocalQueueEntry,
  type QueueEntry,
} from "./types";

type PageTab = "queue" | "jobs";

function useIsNarrowViewport(query = "(max-width: 767px)"): boolean {
  const [matches, setMatches] = useState(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return false;
    }
    return window.matchMedia(query).matches;
  });

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const mql = window.matchMedia(query);
    setMatches(mql.matches);
    const onChange = (e: MediaQueryListEvent) => setMatches(e.matches);
    if (typeof mql.addEventListener === "function") {
      mql.addEventListener("change", onChange);
      return () => mql.removeEventListener("change", onChange);
    }
    mql.addListener(onChange);
    return () => mql.removeListener(onChange);
  }, [query]);

  return matches;
}

function KpiCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 px-3.5 py-3 shadow-raised-100">
      <div className="text-11 text-tertiary">{label}</div>
      <div className="text-18 font-semibold font-code text-primary mt-0.5">{value}</div>
    </div>
  );
}

export function ComputePage() {
  const { wsId } = useParams<{ wsId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const { t } = useTranslation("compute");
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<{ role?: string }>(`/api/v1/workspaces/${encodeURIComponent(wsId!)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });
  const isGuest = workspaceQuery.data?.role === "guest";

  const tabParam = searchParams.get("tab") === "jobs" ? "jobs" : "queue";
  const jobParam = searchParams.get("job");

  const [selectedNodeId, setSelectedNodeId] = useState<string>("");
  const [statusFilter, setStatusFilter] = useState("");
  const [mineOnly, setMineOnly] = useState(false);

  const [submitOpen, setSubmitOpen] = useState(false);
  const [submitNodeId, setSubmitNodeId] = useState<string | undefined>(undefined);
  const [submitPrefill, setSubmitPrefill] = useState<SubmitJobPrefill | null>(null);
  const [settingsNodeId, setSettingsNodeId] = useState<string | null>(null);

  const telemetry = useTelemetryStream({ wsId, scope: "compute", enabled: Boolean(wsId) && !isGuest });

  const nodesQuery = useQuery({
    queryKey: ["compute-nodes", wsId],
    queryFn: async () => {
      const res = await computeApi.listNodes(wsId!);
      return res.data ?? [];
    },
    enabled: Boolean(wsId) && !isGuest,
    refetchInterval: telemetry.connected ? 30_000 : 10_000,
  });

  const nodes = useMemo(() => {
    const raw = nodesQuery.data ?? [];
    if (Object.keys(telemetry.liveNodes).length === 0) return raw;
    return raw.map((n) => {
      const live = telemetry.liveNodes[n.id];
      return live ? { ...n, latest_metrics: live } : n;
    });
  }, [nodesQuery.data, telemetry.liveNodes]);
  const isAdmin = nodes.some((n) => n.is_admin);
  const hasSubmittable = nodes.some((n) => n.binding.enabled && n.can_submit);

  useEffect(() => {
    if (nodes.length === 0) {
      setSelectedNodeId("");
      return;
    }
    if (!selectedNodeId || !nodes.some((n) => n.id === selectedNodeId)) {
      setSelectedNodeId(nodes[0].id);
    }
  }, [nodes, selectedNodeId]);

  const queueQuery = useQuery({
    queryKey: ["compute-queue", wsId, selectedNodeId],
    queryFn: async () => {
      const res = await computeApi.getNodeQueue(wsId!, selectedNodeId);
      return res.data ?? [];
    },
    enabled: Boolean(wsId && selectedNodeId && tabParam === "queue") && !isGuest,
    refetchInterval: 5_000,
  });

  const jobsQuery = useQuery({
    queryKey: ["compute-jobs", wsId, selectedNodeId, statusFilter, mineOnly],
    queryFn: async () => {
      const res = await computeApi.listJobs(wsId!, {
        node_id: selectedNodeId || undefined,
        status: statusFilter || undefined,
        mine: mineOnly || undefined,
        limit: 100,
      });
      return res.data ?? [];
    },
    enabled: Boolean(wsId && tabParam === "jobs") && !isGuest,
    refetchInterval: 8_000,
  });

  const cancelMutation = useMutation({
    mutationFn: (jobId: string) => computeApi.cancelJob(wsId!, jobId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["compute-queue", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-jobs", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
  });

  const priorityMutation = useMutation({
    mutationFn: ({ jobId, priority }: { jobId: string; priority: number }) =>
      computeApi.updateJobPriority(wsId!, jobId, priority),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["compute-queue", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-jobs", wsId] });
    },
  });

  const setTab = (next: PageTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "queue") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Cpu className="h-5 w-5" />}
          title={tCommon("guestRestricted")}
        />
      </div>
    );
  }

  const openJobDrawer = (jobId: string) => {
    const params = new URLSearchParams(searchParams);
    params.set("job", jobId);
    setSearchParams(params, { replace: true });
  };

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Cpu className="h-5 w-5" />}
          title={tCommon("guestRestricted")}
        />
      </div>
    );
  }

  const closeJobDrawer = () => {
    const params = new URLSearchParams(searchParams);
    params.delete("job");
    setSearchParams(params, { replace: true });
  };

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Cpu className="h-5 w-5" />}
          title={tCommon("guestRestricted")}
        />
      </div>
    );
  }

  const handleRerun = (job: JobDTO) => {
    closeJobDrawer();
    setSubmitNodeId(job.node_id || undefined);
    setSubmitPrefill({
      nodeId: job.node_id || undefined,
      name: `${job.name}-rerun`,
      command: job.command,
      envPreset: job.env_preset,
      bundleId: job.bundle_id || undefined,
      workingSubdir: job.working_subdir || "",
      outputSubdir: job.output_subdir || "outputs",
      condaEnvMode: job.conda_env_mode === "per_task" ? "per_task" : "existing",
      condaPythonVersion: job.conda_python_version || undefined,
      condaPackages: job.conda_packages,
      condaPipPackages: job.conda_pip_packages,
      condaTorchGpu: job.conda_torch_gpu || undefined,
      timeoutSec: job.timeout_sec,
    });
    setSubmitOpen(true);
  };

  const selectedNode = useMemo(
    () => nodes.find((n) => n.id === selectedNodeId) ?? null,
    [nodes, selectedNodeId]
  );

  const settingsNode = useMemo(
    () => (settingsNodeId ? nodes.find((n) => n.id === settingsNodeId) ?? null : null),
    [nodes, settingsNodeId]
  );

  const summary = useMemo(() => {
    let online = 0;
    let totalGpus = 0;
    let running = 0;
    let queued = 0;
    for (const n of nodes) {
      if (n.connected && n.binding.enabled) online += 1;
      const g =
        n.latest_metrics?.gpus && n.latest_metrics.gpus.length > 0
          ? n.latest_metrics.gpus.length
          : n.compute_capabilities?.gpus?.length ?? 0;
      totalGpus += g;
      running += n.running_jobs ?? 0;
      queued += n.queued_jobs ?? 0;
    }
    return { online, total: nodes.length, totalGpus, running, queued };
  }, [nodes]);

  if (!wsId) return null;

  return (
    <div className="p-4 sm:p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-20 font-semibold text-primary">{t("title")}</h1>
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              void nodesQuery.refetch();
              if (tabParam === "queue") void queueQuery.refetch();
              else void jobsQuery.refetch();
            }}
            aria-label={t("actions.refresh")}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            {t("actions.refresh")}
          </Button>
          {hasSubmittable && (
            <Button
              size="sm"
              variant="primary"
              onClick={() => {
                setSubmitPrefill(null);
                setSubmitNodeId(selectedNodeId || undefined);
                setSubmitOpen(true);
              }}
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              {t("actions.submitJob")}
            </Button>
          )}
        </div>
      </div>

      {/* Nodes & KPI strip */}
      {nodesQuery.isLoading ? (
        <div className="space-y-4" role="status" aria-busy="true">
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="rounded-xl border border-subtle bg-surface-1 px-3.5 py-3 space-y-2">
                <Skeleton rounded="sm" className="h-3 w-16" />
                <Skeleton rounded="md" className="h-5 w-12" />
              </div>
            ))}
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
            {Array.from({ length: 3 }).map((_, i) => (
              <SkeletonCard key={i} lines={3} hasFooter />
            ))}
          </div>
          <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
            {Array.from({ length: 3 }).map((_, i) => (
              <SkeletonRow key={i} columns={4} />
            ))}
          </div>
        </div>
      ) : nodes.length === 0 ? (
        <EmptyState
          icon={<Cpu className="h-5 w-5" aria-hidden="true" />}
          title={t("empty.noNodes")}
        />
      ) : (
        <>
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            <KpiCard
              label={t("kpi.onlineNodes")}
              value={`${summary.online} / ${summary.total}`}
            />
            <KpiCard label={t("kpi.gpus")} value={String(summary.totalGpus)} />
            <KpiCard label={t("kpi.running")} value={String(summary.running)} />
            <KpiCard label={t("kpi.queued")} value={String(summary.queued)} />
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
            {nodes.map((node) => (
              <ComputeNodeCard
                key={node.id}
                node={node}
                selected={node.id === selectedNodeId}
                onSelect={(target) => setSelectedNodeId(target.id)}
                onSubmit={(target) => {
                  setSubmitPrefill(null);
                  setSubmitNodeId(target.id);
                  setSubmitOpen(true);
                }}
                onOpenSettings={node.is_admin ? (target) => setSettingsNodeId(target.id) : undefined}
              />
            ))}
          </div>

          {/* Underline Tabs matching NodesPage */}
          <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2 sm:gap-3 border-b border-subtle">
              <nav aria-label={t("title")} className="if-scroll-fade-x flex items-center gap-1 overflow-x-auto scrollbar-none min-w-0">
                <button
                  type="button"
                  onClick={() => setTab("queue")}
                  aria-current={tabParam === "queue" ? "page" : undefined}
                  className={cn(
                    "inline-flex items-center gap-1.5 px-3 py-2 text-13 font-medium border-b-2 transition-colors whitespace-nowrap",
                    tabParam === "queue"
                      ? "border-accent-primary text-accent-primary"
                      : "border-transparent text-secondary hover:text-primary"
                  )}
                >
                  <ListOrdered className="h-3.5 w-3.5" aria-hidden="true" />
                  {t("tabs.queue")}
                </button>
                <button
                  type="button"
                  onClick={() => setTab("jobs")}
                  aria-current={tabParam === "jobs" ? "page" : undefined}
                  className={cn(
                    "inline-flex items-center gap-1.5 px-3 py-2 text-13 font-medium border-b-2 transition-colors whitespace-nowrap",
                    tabParam === "jobs"
                      ? "border-accent-primary text-accent-primary"
                      : "border-transparent text-secondary hover:text-primary"
                  )}
                >
                  <History className="h-3.5 w-3.5" aria-hidden="true" />
                  {t("tabs.jobs")}
                </button>
              </nav>

              <div className="flex flex-wrap items-center gap-2 pb-1.5">
                {nodes.length > 1 && (
                  <select
                    aria-label={t("jobs.node")}
                    value={selectedNodeId}
                    onChange={(e) => setSelectedNodeId(e.target.value)}
                    className="h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
                  >
                    {nodes.map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.display_name || n.name}
                      </option>
                    ))}
                  </select>
                )}

                {tabParam === "jobs" && (
                  <>
                    <select
                      aria-label={t("jobs.status")}
                      value={statusFilter}
                      onChange={(e) => setStatusFilter(e.target.value)}
                      className="h-8 rounded-md border border-subtle bg-layer-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
                    >
                      <option value="">{t("jobs.allStatuses")}</option>
                      {([
                        "queued",
                        "preparing",
                        "running",
                        "cancelling",
                        "succeeded",
                        "failed",
                        "cancelled",
                        "timeout",
                      ] as const).map((st) => (
                        <option key={st} value={st}>
                          {t(`status.${st}`)}
                        </option>
                      ))}
                    </select>
                    <label className="inline-flex items-center gap-1.5 text-12 text-secondary cursor-pointer">
                      <input
                        type="checkbox"
                        checked={mineOnly}
                        onChange={(e) => setMineOnly(e.target.checked)}
                      />
                      <span>{t("jobs.mineOnly")}</span>
                    </label>
                  </>
                )}
              </div>
            </div>

            <div key={tabParam} className="if-tab-enter">
              {tabParam === "queue" ? (
                <QueueTable
                  entries={queueQuery.data ?? []}
                  loading={queueQuery.isLoading}
                  isAdmin={Boolean(selectedNode?.is_admin)}
                  cancelling={cancelMutation.isPending}
                  onOpenJob={openJobDrawer}
                  onCancel={(jobId) => cancelMutation.mutate(jobId)}
                  onChangePriority={(jobId, priority) =>
                    priorityMutation.mutate({ jobId, priority })
                  }
                />
              ) : (
                <JobsTable
                  jobs={jobsQuery.data ?? []}
                  loading={jobsQuery.isLoading}
                  isAdmin={isAdmin}
                  onOpenJob={openJobDrawer}
                />
              )}
            </div>
          </div>
        </>
      )}

      <SubmitJobModal
        open={submitOpen}
        onClose={() => {
          setSubmitOpen(false);
          setSubmitPrefill(null);
        }}
        wsId={wsId}
        nodes={nodes}
        initialNodeId={submitNodeId}
        prefill={submitPrefill}
        onSubmitted={(jobId) => openJobDrawer(jobId)}
      />

      <JobDetailDrawer
        open={Boolean(jobParam)}
        onClose={closeJobDrawer}
        wsId={wsId}
        jobId={jobParam}
        nodes={nodes}
        isAdmin={isAdmin}
        onRerun={handleRerun}
      />

      <ComputeNodeSettingsDrawer
        open={Boolean(settingsNode)}
        onClose={() => setSettingsNodeId(null)}
        wsId={wsId}
        node={settingsNode}
      />
    </div>
  );
}

function QueueTable({
  entries,
  loading,
  isAdmin,
  cancelling,
  onOpenJob,
  onCancel,
  onChangePriority,
}: {
  entries: QueueEntry[];
  loading: boolean;
  isAdmin: boolean;
  cancelling: boolean;
  onOpenJob: (jobId: string) => void;
  onCancel: (jobId: string) => void;
  onChangePriority: (jobId: string, priority: number) => void;
}) {
  const { t } = useTranslation("compute");
  const isMobile = useIsNarrowViewport();

  if (loading) {
    return (
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden shadow-raised-100" role="status" aria-busy="true">
        {Array.from({ length: 4 }).map((_, i) => (
          <SkeletonRow key={i} columns={4} />
        ))}
      </div>
    );
  }
  if (entries.length === 0) {
    return <EmptyState title={t("empty.noQueue")} />;
  }

  if (isMobile) {
    return (
      <div
        role="region"
        aria-label={t("tabs.queue")}
        className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle/70 shadow-raised-100 overflow-hidden"
      >
        {entries.map((entry, idx) => {
          if (entry.is_external) {
            return (
              <div
                key={`ext-${idx}`}
                data-testid="foreign-queue-row"
                className="p-3.5 bg-layer-1/40 text-tertiary space-y-1.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-13 font-medium">
                    <span className="font-code text-11">
                      {entry.queue_position > 0
                        ? t("queue.position", { pos: entry.queue_position })
                        : "-"}
                    </span>
                    <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                    <span>{t("queue.externalJob")}</span>
                  </span>
                  <Badge variant={jobStatusBadgeVariant(entry.status)} className="shrink-0">
                    {t(`status.${entry.status}`, { defaultValue: entry.status })}
                  </Badge>
                </div>
                {entry.started_at && (
                  <div className="text-11 text-tertiary">{formatTimeAgo(entry.started_at)}</div>
                )}
              </div>
            );
          }

          const local = entry as LocalQueueEntry;
          const canInspect = isAdmin || local.is_mine;
          const canCancel =
            canInspect &&
            (local.status === "queued" || isActiveJobStatus(local.status)) &&
            local.status !== "cancelling";

          return (
            <div key={local.id} className="p-3.5 space-y-2">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-code text-11 text-tertiary shrink-0">
                      {local.queue_position > 0
                        ? t("queue.position", { pos: local.queue_position })
                        : "-"}
                    </span>
                    <Badge variant={jobStatusBadgeVariant(local.status)} className="shrink-0">
                      {t(`status.${local.status}`, { defaultValue: local.status })}
                    </Badge>
                  </div>
                  {canInspect ? (
                    <button
                      type="button"
                      onClick={() => onOpenJob(local.id)}
                      className="block w-full text-left text-13 font-medium text-primary hover:text-accent-primary break-all sm:break-normal leading-snug"
                    >
                      {local.name}
                    </button>
                  ) : (
                    <div className="flex flex-wrap items-center gap-1.5 text-13 text-secondary">
                      <span className="break-all leading-snug">{local.name}</span>
                      <Badge variant="neutral">{t("queue.privateJob")}</Badge>
                    </div>
                  )}
                </div>

                {canCancel && (
                  <Button
                    size="icon"
                    variant="ghost"
                    className="if-touch-target shrink-0 -mr-1"
                    disabled={cancelling}
                    aria-label={t("actions.cancelJob")}
                    title={t("actions.cancelJob")}
                    onClick={() => onCancel(local.id)}
                  >
                    <Square className="h-3.5 w-3.5 text-danger-primary" aria-hidden="true" />
                  </Button>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 text-11 text-tertiary">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 min-w-0">
                  <span className="text-secondary truncate max-w-[180px]">
                    {local.submitter_name || "-"}
                  </span>
                  {local.env_preset && (
                    <>
                      <span aria-hidden="true">·</span>
                      <span className="font-code truncate max-w-[140px]">{local.env_preset}</span>
                    </>
                  )}
                  {local.started_at && (
                    <>
                      <span aria-hidden="true">·</span>
                      <span className="whitespace-nowrap">{formatTimeAgo(local.started_at)}</span>
                    </>
                  )}
                </div>
                {isAdmin && local.status === "queued" && (
                  <label className="inline-flex items-center gap-1 shrink-0">
                    <span>{t("queue.priority")}</span>
                    <input
                      type="number"
                      aria-label={t("queue.priority")}
                      defaultValue={local.priority}
                      className="w-14 h-7 rounded border border-subtle bg-layer-1 px-1.5 text-11 font-code text-primary text-right"
                      onBlur={(e) => {
                        const next = Math.round(Number(e.target.value));
                        if (Number.isFinite(next) && next !== local.priority) {
                          onChangePriority(local.id, next);
                        }
                      }}
                    />
                  </label>
                )}
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  return (
    <div
      tabIndex={0}
      role="region"
      aria-label={t("tabs.queue")}
      className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain shadow-raised-100"
    >
      <table className="w-full min-w-[620px] text-12">
        <thead className="bg-surface-2 border-b border-subtle text-tertiary text-left">
          <tr>
            <th className="py-2 px-3 font-medium w-16">#</th>
            <th className="py-2 px-3 font-medium">{t("jobs.name")}</th>
            <th className="py-2 px-3 font-medium w-28">{t("jobs.status")}</th>
            <th className="py-2 px-3 font-medium w-32">{t("queue.submitter")}</th>
            <th className="py-2 px-3 font-medium w-32 hidden md:table-cell">{t("queue.preset")}</th>
            <th className="py-2 px-3 font-medium w-24 hidden sm:table-cell">{t("queue.startedAt")}</th>
            <th className="py-2 px-3 font-medium w-28 text-right">{t("queue.actions")}</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-subtle/60">
          {entries.map((entry, idx) => {
            if (entry.is_external) {
              // Strictly redacted placeholder for foreign workspace jobs — zero leakable fields rendered.
              return (
                <tr
                  key={`ext-${idx}`}
                  data-testid="foreign-queue-row"
                  className="bg-layer-1/40 text-tertiary"
                >
                  <td className="py-2.5 px-3 font-code">
                    {entry.queue_position > 0
                      ? t("queue.position", { pos: entry.queue_position })
                      : "-"}
                  </td>
                  <td className="py-2.5 px-3">
                    <span className="inline-flex items-center gap-1.5">
                      <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>{t("queue.externalJob")}</span>
                    </span>
                  </td>
                  <td className="py-2.5 px-3">
                    <Badge variant={jobStatusBadgeVariant(entry.status)}>
                      {t(`status.${entry.status}`, { defaultValue: entry.status })}
                    </Badge>
                  </td>
                  <td className="py-2.5 px-3">-</td>
                  <td className="py-2.5 px-3 hidden md:table-cell">-</td>
                  <td className="py-2.5 px-3 hidden sm:table-cell">
                    {entry.started_at ? formatTimeAgo(entry.started_at) : "-"}
                  </td>
                  <td className="py-2.5 px-3 text-right">-</td>
                </tr>
              );
            }

            const local = entry as LocalQueueEntry;
            const canInspect = isAdmin || local.is_mine;
            const canCancel =
              canInspect &&
              (local.status === "queued" || isActiveJobStatus(local.status)) &&
              local.status !== "cancelling";

            return (
              <tr
                key={local.id}
                className="hover:bg-layer-transparent-hover transition-colors"
              >
                <td className="py-2.5 px-3 font-code text-secondary whitespace-nowrap">
                  {local.queue_position > 0
                    ? t("queue.position", { pos: local.queue_position })
                    : "-"}
                </td>
                <td className="py-2.5 px-3 whitespace-nowrap">
                  {canInspect ? (
                    <button
                      type="button"
                      onClick={() => onOpenJob(local.id)}
                      className="font-medium text-primary hover:text-accent-primary text-left"
                    >
                      {local.name}
                    </button>
                  ) : (
                    <span className="inline-flex items-center gap-1.5 text-secondary">
                      <span>{local.name}</span>
                      <Badge variant="neutral">{t("queue.privateJob")}</Badge>
                    </span>
                  )}
                </td>
                <td className="py-2.5 px-3 whitespace-nowrap">
                  <Badge variant={jobStatusBadgeVariant(local.status)}>
                    {t(`status.${local.status}`, { defaultValue: local.status })}
                  </Badge>
                </td>
                <td className="py-2.5 px-3 text-secondary truncate max-w-[140px]">
                  {local.submitter_name || "-"}
                </td>
                <td className="py-2.5 px-3 font-code text-tertiary hidden md:table-cell truncate max-w-[140px]">
                  {local.env_preset || "-"}
                </td>
                <td className="py-2.5 px-3 text-tertiary hidden sm:table-cell">
                  {local.started_at ? formatTimeAgo(local.started_at) : "-"}
                </td>
                <td className="py-2.5 px-3 text-right whitespace-nowrap">
                  <div className="inline-flex items-center gap-1 justify-end">
                    {isAdmin && local.status === "queued" && (
                      <input
                        type="number"
                        aria-label={t("queue.priority")}
                        defaultValue={local.priority}
                        className="w-14 h-6 rounded border border-subtle bg-surface-1 px-1 text-11 font-code text-primary text-right"
                        onBlur={(e) => {
                          const next = Math.round(Number(e.target.value));
                          if (Number.isFinite(next) && next !== local.priority) {
                            onChangePriority(local.id, next);
                          }
                        }}
                      />
                    )}
                    {canCancel && (
                      <Button
                        size="icon"
                        variant="ghost"
                        disabled={cancelling}
                        aria-label={t("actions.cancelJob")}
                        title={t("actions.cancelJob")}
                        onClick={() => onCancel(local.id)}
                      >
                        <Square className="h-3 w-3 text-danger-primary" aria-hidden="true" />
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
  );
}

function JobsTable({
  jobs,
  loading,
  isAdmin,
  onOpenJob,
}: {
  jobs: Array<{
    id: string;
    name: string;
    node_name?: string;
    node_name_snapshot?: string;
    node_id: string | null;
    status: string;
    source: string;
    submitter_name?: string;
    exit_code?: number | null;
    started_at?: string | null;
    finished_at?: string | null;
    created_at: string;
    is_mine: boolean;
  }>;
  loading: boolean;
  isAdmin: boolean;
  onOpenJob: (jobId: string) => void;
}) {
  const { t } = useTranslation("compute");
  const isMobile = useIsNarrowViewport();

  if (loading) {
    return (
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden shadow-raised-100" role="status" aria-busy="true">
        {Array.from({ length: 4 }).map((_, i) => (
          <SkeletonRow key={i} columns={4} />
        ))}
      </div>
    );
  }
  if (jobs.length === 0) {
    return <EmptyState title={t("empty.noJobs")} />;
  }

  if (isMobile) {
    return (
      <div
        role="region"
        aria-label={t("tabs.jobs")}
        className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle/70 shadow-raised-100 overflow-hidden"
      >
        {jobs.map((job) => {
          const canInspect = isAdmin || job.is_mine;
          const durationSec =
            job.started_at && job.finished_at
              ? Math.max(
                  0,
                  Math.round(
                    (new Date(job.finished_at).getTime() - new Date(job.started_at).getTime()) /
                      1000
                  )
                )
              : null;
          return (
            <div key={job.id} className="p-3.5 space-y-1.5">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0 flex-1">
                  {canInspect ? (
                    <button
                      type="button"
                      onClick={() => onOpenJob(job.id)}
                      className="block w-full text-left text-13 font-medium text-primary hover:text-accent-primary break-all leading-snug"
                    >
                      {job.name}
                    </button>
                  ) : (
                    <div className="flex flex-wrap items-center gap-1.5 text-13 text-secondary">
                      <span className="break-all leading-snug">{job.name}</span>
                      <Badge variant="neutral">{t("queue.privateJob")}</Badge>
                    </div>
                  )}
                </div>
                <Badge variant={jobStatusBadgeVariant(job.status)} className="shrink-0">
                  {t(`status.${job.status}`, { defaultValue: job.status })}
                </Badge>
              </div>
              <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-11 text-tertiary">
                <span className="truncate max-w-[160px]">
                  {getJobNodeLabel(job)}
                </span>
                <span aria-hidden="true">·</span>
                <span>{t(`source.${job.source}`, { defaultValue: job.source })}</span>
                {durationSec !== null && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span className="font-code text-secondary">{formatDurationSec(durationSec)}</span>
                  </>
                )}
                <span className="ml-auto whitespace-nowrap">{formatTimeAgo(job.created_at)}</span>
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  return (
    <div
      tabIndex={0}
      role="region"
      aria-label={t("tabs.jobs")}
      className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto overscroll-x-contain shadow-raised-100"
    >
      <table className="w-full min-w-[600px] text-12">
        <thead className="bg-surface-2 border-b border-subtle text-tertiary text-left">
          <tr>
            <th className="py-2 px-3 font-medium">{t("jobs.name")}</th>
            <th className="py-2 px-3 font-medium w-32 hidden md:table-cell">{t("jobs.node")}</th>
            <th className="py-2 px-3 font-medium w-28">{t("jobs.status")}</th>
            <th className="py-2 px-3 font-medium w-20 hidden sm:table-cell">{t("jobs.source")}</th>
            <th className="py-2 px-3 font-medium w-28 hidden lg:table-cell">{t("jobs.submitter")}</th>
            <th className="py-2 px-3 font-medium w-24 hidden sm:table-cell">{t("jobs.duration")}</th>
            <th className="py-2 px-3 font-medium w-28 text-right">{t("jobs.createdAt")}</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-subtle/60">
          {jobs.map((job) => {
            const canInspect = isAdmin || job.is_mine;
            const durationSec =
              job.started_at && job.finished_at
                ? Math.max(
                    0,
                    Math.round(
                      (new Date(job.finished_at).getTime() - new Date(job.started_at).getTime()) /
                        1000
                    )
                  )
                : null;
            return (
              <tr key={job.id} className="hover:bg-layer-transparent-hover transition-colors">
                <td className="py-2.5 px-3">
                  {canInspect ? (
                    <button
                      type="button"
                      onClick={() => onOpenJob(job.id)}
                      className="font-medium text-primary hover:text-accent-primary text-left"
                    >
                      {job.name}
                    </button>
                  ) : (
                    <span className="inline-flex items-center gap-1.5 text-secondary">
                      <span>{job.name}</span>
                      <Badge variant="neutral">{t("queue.privateJob")}</Badge>
                    </span>
                  )}
                </td>
                <td className="py-2.5 px-3 text-secondary hidden md:table-cell truncate max-w-[140px]">
                  {getJobNodeLabel(job)}
                </td>
                <td className="py-2.5 px-3">
                  <Badge variant={jobStatusBadgeVariant(job.status)}>
                    {t(`status.${job.status}`, { defaultValue: job.status })}
                  </Badge>
                </td>
                <td className="py-2.5 px-3 hidden sm:table-cell">
                  <Badge variant="neutral">
                    {t(`source.${job.source}`, { defaultValue: job.source })}
                  </Badge>
                </td>
                <td className="py-2.5 px-3 text-secondary hidden lg:table-cell truncate max-w-[120px]">
                  {job.submitter_name || "-"}
                </td>
                <td className="py-2.5 px-3 font-code text-secondary hidden sm:table-cell">
                  {durationSec !== null ? formatDurationSec(durationSec) : "-"}
                </td>
                <td className="py-2.5 px-3 text-right text-tertiary whitespace-nowrap">
                  {formatTimeAgo(job.created_at)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
