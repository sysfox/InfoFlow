import { useEffect, useRef, useState } from "react";
import { useInRouterContext, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Check, Copy, Lock, RotateCw, Square, X } from "lucide-react";
import { ApiError } from "../../api/client";
import type { NodeMetricPoint } from "../../types/api";
import { Badge, Button, cn, Drawer, Skeleton, SkeletonText } from "../../components/ui";
import { MetricChart } from "../nodes/MetricChart";
import { formatTimeAgo } from "../nodes/utils";
import { ArtifactBrowser } from "./ArtifactBrowser";
import { computeApi } from "./api";
import { EntityLinkedIssuesSection } from "../entity-links";
import {
  archiveStatusBadgeVariant,
  formatDurationSec,
  getJobNodeLabel,
  isActiveJobStatus,
  isTerminalJobStatus,
  jobStatusBadgeVariant,
  type ComputeMetricPoint,
  type ComputeNodeDTO,
  type JobDTO,
  type LogChunk,
} from "./types";

export interface JobDetailDrawerProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  jobId: string | null;
  nodes: ComputeNodeDTO[];
  isAdmin: boolean;
  onRerun?: (job: JobDTO) => void;
  onOpenIssue?: (projectId: string, issueId: string) => void;
}

function JobLinkedIssuesRouterFooter({
  wsId,
  jobId,
  onClose,
}: {
  wsId: string;
  jobId: string;
  onClose: () => void;
}) {
  const navigate = useNavigate();
  return (
    <EntityLinkedIssuesSection
      wsId={wsId}
      entityType="compute_job"
      entityId={jobId}
      onOpenIssue={(projId, issueId) => {
        onClose();
        navigate(`/w/${wsId}/projects/${projId}/issues?issue=${issueId}`);
      }}
    />
  );
}

type DrawerTab = "logs" | "metrics" | "artifacts";

export function JobDetailDrawer({
  open,
  onClose,
  wsId,
  jobId,
  nodes,
  isAdmin,
  onRerun,
  onOpenIssue,
}: JobDetailDrawerProps) {
  const { t } = useTranslation("compute");
  const inRouter = useInRouterContext();
  const queryClient = useQueryClient();

  const [tab, setTab] = useState<DrawerTab>("logs");
  const [autoScroll, setAutoScroll] = useState(true);
  const [logChunks, setLogChunks] = useState<LogChunk[]>([]);
  const [logStreamState, setLogStreamState] = useState<
    "idle" | "connecting" | "connected" | "disconnected" | "error"
  >("idle");
  const [logError, setLogError] = useState("");
  const [prepProgress, setPrepProgress] = useState<{ stage: string; pct: number } | null>(null);
  const [cancelError, setCancelError] = useState("");
  const [archiveRetryError, setArchiveRetryError] = useState("");
  const [copiedLogs, setCopiedLogs] = useState(false);
  const logEndRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    setTab("logs");
    setLogChunks([]);
    setLogStreamState("idle");
    setLogError("");
    setPrepProgress(null);
    setCancelError("");
    setArchiveRetryError("");
  }, [open, jobId]);

  const jobQuery = useQuery({
    queryKey: ["compute-job", wsId, jobId],
    queryFn: () => computeApi.getJob(wsId, jobId!),
    enabled: Boolean(open && wsId && jobId),
    refetchInterval: (query) => {
      const data = query.state.data;
      if (!data) return false;
      const archiving =
        data.artifacts_archive_status === "pending" ||
        data.artifacts_archive_status === "uploading";
      return !isTerminalJobStatus(data.status) || archiving ? 5_000 : false;
    },
  });

  const job = jobQuery.data ?? null;
  const canInspect = Boolean(job && (isAdmin || job.is_mine));
  const node = job && job.node_id ? nodes.find((n) => n.id === job.node_id) ?? null : null;
  const nodeOnline = Boolean(node?.connected);
  const nodeDeleted = Boolean(job && !job.node_id);

  // Live SSE log stream (or fallback static log tail for terminal jobs)
  useEffect(() => {
    if (!open || !job || !canInspect) return;

    if (isTerminalJobStatus(job.status)) {
      setLogStreamState("idle");
      if (job.log_tail) {
        setLogChunks([{ job_id: job.id, stream: "stdout", data: job.log_tail, eof: true }]);
      } else {
        void computeApi
          .getJobLogs(wsId, job.id, { tail_lines: 500 })
          .then((res) => {
            if (res.logs) {
              setLogChunks([{ job_id: job.id, stream: "stdout", data: res.logs, eof: true }]);
            }
          })
          .catch(() => {});
      }
      return;
    }

    setLogChunks([]);
    setLogError("");
    const unsubscribe = computeApi.subscribeJobLogs({
      wsId,
      jobId: job.id,
      onStateChange: setLogStreamState,
      onChunk: (chunk) => {
        if (chunk.stage && typeof chunk.progress_pct === "number") {
          setPrepProgress({ stage: chunk.stage, pct: chunk.progress_pct });
        }
        setLogChunks((prev) => {
          const next = prev.length >= 2000 ? prev.slice(prev.length - 1999) : prev;
          return [...next, chunk];
        });
      },
      onDone: () => {
        setLogStreamState("idle");
        void queryClient.invalidateQueries({ queryKey: ["compute-job", wsId, job.id] });
        void queryClient.invalidateQueries({ queryKey: ["compute-jobs", wsId] });
        void queryClient.invalidateQueries({ queryKey: ["compute-queue", wsId] });
      },
      onError: (err) => {
        setLogError(err.message);
      },
    });

    return () => {
      unsubscribe();
    };
  }, [open, wsId, job?.id, job?.status, canInspect, queryClient]);

  useEffect(() => {
    if (autoScroll && tab === "logs" && logEndRef.current?.scrollIntoView) {
      logEndRef.current.scrollIntoView({ behavior: "auto" });
    }
  }, [logChunks, autoScroll, tab]);

  const metricsQuery = useQuery({
    queryKey: ["compute-node-metrics", wsId, job?.node_id],
    queryFn: () => computeApi.getNodeMetrics(wsId, job!.node_id!, "1h"),
    enabled: Boolean(open && job && job.node_id && tab === "metrics" && canInspect),
    refetchInterval: job && !isTerminalJobStatus(job.status) ? 10_000 : false,
  });

  const retryArchiveMutation = useMutation({
    mutationFn: () => computeApi.retryArtifactArchive(wsId, job!.id),
    onSuccess: () => {
      setArchiveRetryError("");
      void queryClient.invalidateQueries({ queryKey: ["compute-job", wsId, job?.id] });
    },
    onError: (err) => {
      setArchiveRetryError(
        err instanceof ApiError ? err.message : t("artifacts.retryArchiveFailed")
      );
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => computeApi.cancelJob(wsId, job!.id),
    onSuccess: (updated) => {
      setCancelError("");
      queryClient.setQueryData(["compute-job", wsId, updated.id], updated);
      void queryClient.invalidateQueries({ queryKey: ["compute-jobs", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-queue", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setCancelError(err instanceof ApiError ? err.message : t("submit.failed"));
    },
  });

  const canCancel = Boolean(
    job &&
      (isAdmin || job.is_mine) &&
      (job.status === "queued" || isActiveJobStatus(job.status)) &&
      job.status !== "cancelling"
  );

  const metricPoints: NodeMetricPoint[] = (metricsQuery.data ?? []) as NodeMetricPoint[];
  const durationSec =
    job?.started_at && job?.finished_at
      ? Math.max(0, Math.round((new Date(job.finished_at).getTime() - new Date(job.started_at).getTime()) / 1000))
      : null;

  const drawerHeader = (
    <div
      data-drawer-handle
      className="flex flex-wrap sm:flex-nowrap items-start justify-between gap-2 sm:gap-3 px-4 sm:px-5 pt-[max(0.875rem,env(safe-area-inset-top))] pb-3 sm:pb-3.5 border-b border-subtle shrink-0"
    >
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="text-15 font-semibold text-primary truncate">
            {job?.name ?? (jobId ? jobId.slice(0, 8) : t("title"))}
          </h2>
          {job && (
            <>
              <Badge variant={jobStatusBadgeVariant(job.status)}>
                {t(`status.${job.status}`, { defaultValue: job.status })}
              </Badge>
              <Badge variant="neutral">
                {t(`source.${job.source}`, { defaultValue: job.source })}
              </Badge>
              {job.artifacts_archive_status && job.artifacts_archive_status !== "none" && (
                <Badge variant={archiveStatusBadgeVariant(job.artifacts_archive_status)}>
                  {t(`artifacts.archiveStatus.${job.artifacts_archive_status}`, {
                    defaultValue: job.artifacts_archive_status,
                  })}
                </Badge>
              )}
            </>
          )}
        </div>
        {job && (
          <p className="text-11 text-tertiary font-code truncate">
            {getJobNodeLabel(job, node)} · {job.submitter_name || "-"} · {job.id.slice(0, 8)}
          </p>
        )}
      </div>

      <div className="flex items-center gap-1.5 shrink-0">
        {job && isTerminalJobStatus(job.status) && canInspect && onRerun && (
          <Button
            size="xs"
            variant="secondary"
            onClick={() => onRerun(job)}
          >
            <RotateCw className="h-3 w-3" aria-hidden="true" />
            {t("actions.rerun")}
          </Button>
        )}
        {canCancel && (
          <Button
            size="xs"
            variant="danger"
            loading={cancelMutation.isPending}
            onClick={() => cancelMutation.mutate()}
          >
            <Square className="h-3 w-3" aria-hidden="true" />
            {t("actions.cancelJob")}
          </Button>
        )}
        <Button size="icon" variant="ghost" className="if-touch-target" aria-label={t("actions.close")} onClick={onClose}>
          <X className="h-4 w-4" aria-hidden="true" />
        </Button>
      </div>
    </div>
  );

  return (
    <Drawer
      open={Boolean(open && jobId)}
      onClose={onClose}
      side="right"
      size="xl"
      mobilePlacement="side"
      ariaLabel={job?.name ?? t("title")}
      header={drawerHeader}
      className="sm:max-w-3xl"
      bodyClassName="flex flex-col p-0 overflow-hidden"
    >
      {/* Body */}
      {jobQuery.isLoading ? (
        <div className="p-4 sm:p-5 space-y-4" role="status" aria-busy="true">
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
            {Array.from({ length: 8 }).map((_, i) => (
              <div key={i} className="space-y-1.5">
                <Skeleton rounded="sm" className="h-3 w-14" />
                <Skeleton rounded="sm" className="h-4 w-20" />
              </div>
            ))}
          </div>
          <Skeleton rounded="lg" className="h-10 w-full" />
          <SkeletonText lines={6} />
        </div>
      ) : jobQuery.isError || !job ? (
          <div className="p-5 text-13 text-danger-primary">
            {jobQuery.error instanceof ApiError ? jobQuery.error.message : t("empty.noJobs")}
          </div>
        ) : (
          <div className="flex-1 min-h-0 flex flex-col">
            {cancelError && (
              <div role="alert" className="mx-5 mt-3 rounded-lg bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
                {cancelError}
              </div>
            )}

            {/* Metadata summary */}
            <div className="px-4 sm:px-5 py-3 border-b border-subtle bg-layer-1/50 grid grid-cols-2 sm:grid-cols-4 gap-3 text-11 shrink-0">
              <div>
                <div className="text-tertiary">{t("detail.envPreset")}</div>
                <div className="font-code text-primary truncate">
                  {job.conda_env_mode === "per_task"
                    ? `Conda Py ${job.conda_python_version || "3.11"}`
                    : job.env_preset || "-"}
                </div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.timeout")}</div>
                <div className="font-code text-primary">{formatDurationSec(job.timeout_sec)}</div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.exitCode")}</div>
                <div className="font-code text-primary">
                  {job.exit_code !== null && job.exit_code !== undefined ? job.exit_code : "-"}
                </div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.gpuPeak")}</div>
                <div className="font-code text-primary">
                  {job.gpu_peak_util !== null && job.gpu_peak_util !== undefined
                    ? `${Math.round(job.gpu_peak_util)}%${
                        job.gpu_peak_mem_mb ? ` · ${job.gpu_peak_mem_mb} MB` : ""
                      }`
                    : "-"}
                </div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.queuedAt")}</div>
                <div className="text-secondary">{formatTimeAgo(job.queued_at)}</div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.startedAt")}</div>
                <div className="text-secondary">
                  {job.started_at ? formatTimeAgo(job.started_at) : "-"}
                </div>
              </div>
              <div>
                <div className="text-tertiary">{t("detail.finishedAt")}</div>
                <div className="text-secondary">
                  {job.finished_at ? formatTimeAgo(job.finished_at) : "-"}
                </div>
              </div>
              <div>
                <div className="text-tertiary">{t("jobs.duration")}</div>
                <div className="font-code text-primary">
                  {durationSec !== null ? formatDurationSec(durationSec) : "-"}
                </div>
              </div>
              {job.task_dir && (
                <div className="col-span-2 sm:col-span-4">
                  <div className="text-tertiary">{t("detail.taskDir")}</div>
                  <div className="font-code text-primary truncate" title={job.task_dir}>
                    {job.task_dir}
                  </div>
                </div>
              )}
            </div>

            {!canInspect ? (
              <div className="p-6 flex items-center gap-2 text-13 text-secondary">
                <Lock className="h-4 w-4 text-icon-tertiary shrink-0" aria-hidden="true" />
                <span>{t("detail.privateNotice")}</span>
              </div>
            ) : (
              <>
                {job.command && (
                  <div className="px-5 py-2.5 border-b border-subtle shrink-0">
                    <div className="text-11 text-tertiary mb-1">{t("detail.command")}</div>
                    <pre className="text-12 font-code text-primary bg-surface-2 rounded-md px-2.5 py-1.5 overflow-x-auto border border-subtle">
                      {job.command}
                    </pre>
                  </div>
                )}

                {job.error_message && (
                  <div className="mx-5 mt-3 rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary shrink-0">
                    <span className="font-medium">{t("detail.error")}: </span>
                    <span className="font-code break-words">{job.error_message}</span>
                  </div>
                )}

                {/* Tabs */}
                <div className="flex flex-wrap items-center justify-between gap-2 px-4 sm:px-5 pt-3 border-b border-subtle shrink-0">
                  <div className="if-scroll-fade-x flex items-center gap-1 overflow-x-auto scrollbar-none">
                    {(["logs", "metrics", "artifacts"] as const).map((key) => (
                      <button
                        key={key}
                        type="button"
                        onClick={() => setTab(key)}
                        className={cn(
                          "px-3 pb-2 text-12 font-medium border-b-2 transition-colors whitespace-nowrap shrink-0",
                          tab === key
                            ? "border-accent-primary text-accent-primary"
                            : "border-transparent text-secondary hover:text-primary"
                        )}
                      >
                        {t(`detail.tabs.${key}`)}
                      </button>
                    ))}
                  </div>

                  {tab === "logs" && (
                    <div className="flex flex-wrap items-center gap-2.5 sm:gap-3 pb-2 text-11">
                      {logStreamState !== "idle" && (
                        <span className="inline-flex items-center gap-1 text-secondary">
                          <span
                            className={cn(
                              "h-1.5 w-1.5 rounded-full",
                              logStreamState === "connected"
                                ? "bg-success-primary"
                                : logStreamState === "connecting"
                                  ? "bg-warning-primary"
                                  : "bg-danger-primary"
                            )}
                          />
                          {logStreamState === "connected"
                            ? t("detail.liveConnected")
                            : logStreamState === "connecting"
                              ? t("detail.liveConnecting")
                              : t("detail.liveDisconnected")}
                        </span>
                      )}
                      <button
                        type="button"
                        onClick={() => {
                          const text = logChunks.map((c) => c.data).join("");
                          if (!text) return;
                          void navigator.clipboard?.writeText(text).then(() => {
                            setCopiedLogs(true);
                            window.setTimeout(() => setCopiedLogs(false), 1500);
                          });
                        }}
                        className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-secondary hover:text-primary hover:bg-layer-transparent-hover"
                      >
                        {copiedLogs ? (
                          <Check className="h-3 w-3 text-success-primary" aria-hidden="true" />
                        ) : (
                          <Copy className="h-3 w-3" aria-hidden="true" />
                        )}
                        <span>{copiedLogs ? t("actions.copied") : t("actions.copyLogs")}</span>
                      </button>
                      <label className="inline-flex items-center gap-1.5 text-secondary cursor-pointer">
                        <input
                          type="checkbox"
                          checked={autoScroll}
                          onChange={(e) => setAutoScroll(e.target.checked)}
                        />
                        <span>{t("detail.autoScroll")}</span>
                      </label>
                    </div>
                  )}
                </div>

                {/* Tab Content */}
                <div key={tab} className="if-tab-enter flex-1 min-h-0 overflow-y-auto overscroll-contain scrollbar-sm p-4 sm:p-5 pb-[max(1.25rem,env(safe-area-inset-bottom))]">
                  {tab === "logs" && (
                    <div className="space-y-2">
                      {job.status === "preparing" && prepProgress && (
                        <div className="rounded-lg border border-subtle bg-layer-1 px-3 py-2 space-y-1.5">
                          <div className="flex items-center justify-between text-11">
                            <span className="font-medium text-primary">
                              {t(`conda.stage.${prepProgress.stage}`, {
                                defaultValue: prepProgress.stage,
                              })}
                            </span>
                            <span className="font-code text-secondary">{prepProgress.pct}%</span>
                          </div>
                          <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                            <div
                              className="h-full rounded-full bg-accent-primary transition-all"
                              style={{ width: `${Math.max(2, Math.min(100, prepProgress.pct))}%` }}
                            />
                          </div>
                        </div>
                      )}
                      {logError && (
                        <div role="alert" className="text-12 text-danger-primary">
                          {logError}
                        </div>
                      )}
                      <div className="rounded-xl border border-subtle bg-surface-2 p-3 font-code text-12 min-h-[220px] sm:min-h-[260px] max-h-[55dvh] sm:max-h-[60dvh] overflow-auto">
                        {logChunks.length === 0 ? (
                          <div className="text-tertiary">{t("detail.waitingLogs")}</div>
                        ) : (
                          logChunks.map((chunk, idx) => (
                            <span
                              key={idx}
                              className={cn(
                                "whitespace-pre-wrap break-words",
                                chunk.stream === "stderr"
                                  ? "text-danger-primary"
                                  : chunk.stream === "system"
                                    ? "text-warning-primary"
                                    : "text-primary"
                              )}
                            >
                              {chunk.data}
                            </span>
                          ))
                        )}
                        <div ref={logEndRef} />
                      </div>
                    </div>
                  )}

                  {tab === "metrics" && (
                    <div className="space-y-4">
                      {nodeDeleted ? (
                        <div className="rounded-xl border border-warning-subtle bg-warning-subtle/40 px-4 py-3 text-12 text-warning-primary">
                          {t("artifacts.nodeDeletedNotice")}
                        </div>
                      ) : metricsQuery.isLoading ? (
                        <div className="space-y-4" role="status" aria-busy="true">
                          <Skeleton rounded="lg" className="h-[190px] w-full" />
                          <Skeleton rounded="lg" className="h-[190px] w-full" />
                        </div>
                      ) : (
                        <>
                          <MetricChart
                            title={t("detail.gpuChartTitle")}
                            points={metricPoints}
                            maxValue={100}
                            formatValue={(v) => `${Math.round(v)}%`}
                            series={[
                              {
                                label: t("detail.gpuUtil"),
                                color: "#22c55e",
                                accessor: (pt) => (pt as ComputeMetricPoint).gpu_percent ?? 0,
                              },
                              {
                                label: t("detail.gpuMem"),
                                color: "#3b82f6",
                                accessor: (pt) => (pt as ComputeMetricPoint).gpu_mem_percent ?? 0,
                              },
                            ]}
                          />
                          <MetricChart
                            title={t("detail.cpuChartTitle")}
                            points={metricPoints}
                            maxValue={100}
                            formatValue={(v) => `${Math.round(v)}%`}
                            series={[
                              {
                                label: t("detail.cpu"),
                                color: "#f59e0b",
                                accessor: (pt) => pt.cpu_percent,
                              },
                              {
                                label: t("detail.memory"),
                                color: "#8b5cf6",
                                accessor: (pt) => pt.mem_percent,
                              },
                            ]}
                          />
                        </>
                      )}
                    </div>
                  )}

                  {tab === "artifacts" && (
                    <div className="space-y-3">
                      {archiveRetryError && (
                        <div
                          role="alert"
                          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary"
                        >
                          {archiveRetryError}
                        </div>
                      )}
                      <ArtifactBrowser
                        wsId={wsId}
                        jobId={job.id}
                        artifactsPurged={job.artifacts_purged}
                        nodeOnline={nodeOnline}
                        nodeDeleted={nodeDeleted}
                        artifactsStorageBackend={job.artifacts_storage_backend}
                        artifactsArchiveStatus={job.artifacts_archive_status}
                        artifactsArchiveError={job.artifacts_archive_error}
                        onRetryArchive={
                          !nodeDeleted && nodeOnline
                            ? () => retryArchiveMutation.mutate()
                            : undefined
                        }
                        retryingArchive={retryArchiveMutation.isPending}
                      />
                    </div>
                  )}
                </div>

                <div className="shrink-0 max-h-48 overflow-y-auto border-t border-subtle px-5 py-3">
                  {onOpenIssue ? (
                    <EntityLinkedIssuesSection
                      wsId={wsId}
                      entityType="compute_job"
                      entityId={job.id}
                      onOpenIssue={(projId, issueId) => {
                        onClose();
                        onOpenIssue(projId, issueId);
                      }}
                    />
                  ) : inRouter ? (
                    <JobLinkedIssuesRouterFooter wsId={wsId} jobId={job.id} onClose={onClose} />
                  ) : (
                    <EntityLinkedIssuesSection
                      wsId={wsId}
                      entityType="compute_job"
                      entityId={job.id}
                    />
                  )}
                </div>
              </>
            )}
          </div>
        )}
    </Drawer>
  );
}
