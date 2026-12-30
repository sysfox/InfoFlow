import { AlertCircle, ArrowUpCircle, CheckCircle2, Loader2, RefreshCw, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type {
  AgentOTAStatus,
  AgentOTASyncProgress,
  FleetSummary,
  ManagedNode,
  NodeBatchUpdateItem,
  NodeUpdateStatus,
} from "../../types/api";
import { Badge, Button, cn } from "../../components/ui";
import { deriveFleetUpdateState, type SingleNodeUpdateFeedback } from "./useNodeUpdates";
import { formatBytes, formatVersion, isUpdateInProgress } from "./utils";

const PROGRESS_STEPS = [
  "dispatched",
  "downloading",
  "verifying",
  "smoke_test",
  "replacing",
  "restarting",
] as const;

export function useUpdateStageLabel() {
  const { t } = useTranslation("nodes");
  return (stage: string, version?: string): string => {
    const ver = formatVersion(version);
    switch (stage) {
      case "dispatched":
        return t("update.stages.dispatched");
      case "downloading":
        return t("update.stages.downloading");
      case "verifying":
        return t("update.stages.verifying");
      case "smoke_test":
        return t("update.stages.smoke_test");
      case "replacing":
        return t("update.stages.replacing");
      case "restarting":
        return t("update.stages.restarting");
      case "succeeded":
        return t("update.stages.succeeded", { version: ver });
      case "up_to_date":
        return t("update.stages.up_to_date");
      case "failed":
        return t("update.stages.failed");
      default:
        return stage;
    }
  };
}

export function NodeUpdateStatusBadge({
  status,
  availableVersion,
}: {
  status?: NodeUpdateStatus | null;
  availableVersion?: string;
}) {
  const { t } = useTranslation("nodes");
  const stageLabel = useUpdateStageLabel();

  if (status) {
    if (isUpdateInProgress(status)) {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-accent-subtle px-2 py-0.5 text-11 font-medium text-accent-primary">
          <Loader2 className="h-3 w-3 animate-spin shrink-0" aria-hidden="true" />
          <span>{stageLabel(status.stage, status.target_version)}</span>
        </span>
      );
    }
    if (status.stage === "failed") {
      return (
        <span
          className="inline-flex items-center gap-1 rounded-full bg-danger-subtle px-2 py-0.5 text-11 font-medium text-danger-primary"
          title={status.message || undefined}
        >
          <AlertCircle className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span>{stageLabel("failed", status.target_version)}</span>
        </span>
      );
    }
    if (status.stage === "succeeded") {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-success-subtle px-2 py-0.5 text-11 font-medium text-success-primary">
          <CheckCircle2 className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span>{stageLabel("succeeded", status.target_version)}</span>
        </span>
      );
    }
  }

  if (availableVersion) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-accent-subtle px-2 py-0.5 text-11 font-medium text-accent-primary">
        <ArrowUpCircle className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span>{t("fleet.updateAvailableTag", { version: formatVersion(availableVersion) })}</span>
      </span>
    );
  }

  return null;
}

const SYNC_IN_PROGRESS_ERR = "an agent release sync is already in progress";

function SyncProgressBanner({ progress }: { progress: AgentOTASyncProgress }) {
  const pct =
    progress.total_bytes > 0
      ? Math.min(100, Math.round((progress.downloaded_bytes / progress.total_bytes) * 100))
      : 0;
  const phaseLabel =
    progress.phase === "fetching_manifest"
      ? "Fetching manifest…"
      : progress.phase === "importing"
      ? "Importing…"
      : progress.phase === "dispatching"
      ? "Dispatching…"
      : "Downloading…";

  return (
    <div
      role="status"
      aria-live="polite"
      className="rounded-xl border border-accent-subtle bg-accent-subtle/40 px-3.5 py-2.5 text-12 space-y-1.5"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <Loader2 className="h-3.5 w-3.5 animate-spin text-accent-primary shrink-0" aria-hidden="true" />
          <span className="font-medium text-primary truncate">
            {phaseLabel}
            {progress.version ? ` ${formatVersion(progress.version)}` : ""}
            {progress.current_file ? ` · ${progress.current_file}` : ""}
          </span>
        </div>
        <div className="flex items-center gap-2 text-11 text-tertiary shrink-0 font-code">
          {progress.total_assets > 0 && (
            <span>
              {progress.completed_assets}/{progress.total_assets}
            </span>
          )}
          {progress.total_bytes > 0 && (
            <span>
              {formatBytes(progress.downloaded_bytes)} / {formatBytes(progress.total_bytes)} ({pct}%)
            </span>
          )}
        </div>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-3">
        <div
          className={cn(
            "h-full rounded-full bg-accent-primary transition-all duration-300",
            progress.total_bytes <= 0 && "w-1/3 animate-pulse"
          )}
          style={progress.total_bytes > 0 ? { width: `${pct}%` } : undefined}
        />
      </div>
    </div>
  );
}

export function UpdateResultStrip({
  results,
  error,
  syncProgress,
  onDismiss,
}: {
  results: NodeBatchUpdateItem[];
  error?: string | null;
  syncProgress?: AgentOTASyncProgress | null;
  onDismiss: () => void;
}) {
  const { t } = useTranslation("nodes");

  const visibleResults = results.filter(
    (r) => !(r.status === "error" && r.error?.toLowerCase().includes(SYNC_IN_PROGRESS_ERR))
  );
  const isSyncErr = Boolean(error?.toLowerCase().includes(SYNC_IN_PROGRESS_ERR));
  const visibleError = isSyncErr ? null : error;

  if (syncProgress?.in_progress && visibleResults.length === 0 && !visibleError) {
    return <SyncProgressBanner progress={syncProgress} />;
  }

  if (!visibleError && visibleResults.length === 0) return null;

  const hasFailures =
    Boolean(visibleError) ||
    visibleResults.some((r) => r.status === "error" || r.status === "no_release");

  if (visibleError) {
    return (
      <div className="space-y-2">
        {syncProgress?.in_progress && <SyncProgressBanner progress={syncProgress} />}
        <div
          role="alert"
          className="rounded-xl border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary flex items-start justify-between gap-3"
        >
          <div className="flex items-start gap-2 min-w-0">
            <AlertCircle className="h-4 w-4 shrink-0 mt-0.5" aria-hidden="true" />
            <span className="break-words">{visibleError}</span>
          </div>
          <button
            type="button"
            onClick={onDismiss}
            className="inline-flex items-center gap-1 text-11 text-danger-primary/80 hover:text-danger-primary shrink-0"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
            {t("update.dismiss")}
          </button>
        </div>
      </div>
    );
  }

  const dispatched = visibleResults.filter((r) => r.status === "dispatched").length;
  const upToDate = visibleResults.filter((r) => r.status === "up_to_date").length;
  const offline = visibleResults.filter((r) => r.status === "offline").length;
  const failed = visibleResults.filter((r) => r.status === "error" || r.status === "no_release").length;

  const parts: string[] = [];
  if (dispatched > 0) parts.push(t("update.resultParts.dispatched", { count: dispatched }));
  if (upToDate > 0) parts.push(t("update.resultParts.upToDate", { count: upToDate }));
  if (offline > 0) parts.push(t("update.resultParts.offline", { count: offline }));
  if (failed > 0) parts.push(t("update.resultParts.failed", { count: failed }));

  return (
    <div className="space-y-2">
      {syncProgress?.in_progress && <SyncProgressBanner progress={syncProgress} />}
      <div
        role={hasFailures ? "alert" : "status"}
        aria-live={hasFailures ? undefined : "polite"}
        className={cn(
          "rounded-xl border p-3 space-y-2 text-12",
          hasFailures ? "border-danger-subtle bg-danger-subtle/50" : "border-subtle bg-surface-1"
        )}
      >
        <div className="flex items-center justify-between gap-2">
          <span className={cn("font-medium", hasFailures ? "text-danger-primary" : "text-primary")}>
            {parts.join(" · ")}
          </span>
          <button
            type="button"
            onClick={onDismiss}
            className="inline-flex items-center gap-1 text-11 text-tertiary hover:text-primary shrink-0"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
            {t("update.dismiss")}
          </button>
        </div>
        <div className="flex flex-wrap gap-2">
          {visibleResults.map((item) => {
          const variant =
            item.status === "dispatched"
              ? "info"
              : item.status === "up_to_date"
              ? "success"
              : item.status === "offline"
              ? "neutral"
              : "danger";
          const statusText = t(`update.resultStatus.${item.status}`, { defaultValue: item.status });
          return (
            <div
              key={item.node_id}
              className="flex flex-wrap items-center gap-1.5 rounded-lg border border-subtle bg-surface-2 px-2.5 py-1 max-w-full"
            >
              <span className="font-medium text-primary">{item.name}</span>
              <Badge variant={variant}>{statusText}</Badge>
              {item.version && (
                <span className="font-code text-11 text-tertiary">{formatVersion(item.version)}</span>
              )}
              {item.error && (
                <span className="text-11 text-danger-primary break-words">{item.error}</span>
              )}
            </div>
          );
        })}
        </div>
      </div>
    </div>
  );
}

export function FleetUpdateBar({
  nodes,
  summary,
  otaStatus,
  canManage,
  pending,
  results,
  error,
  onUpdate,
  onDismiss,
}: {
  nodes: ManagedNode[];
  summary?: FleetSummary;
  otaStatus?: AgentOTAStatus;
  canManage: boolean;
  pending: boolean;
  results: NodeBatchUpdateItem[];
  error?: string | null;
  onUpdate: () => void;
  onDismiss: () => void;
}) {
  const { t } = useTranslation("nodes");
  const state = deriveFleetUpdateState({ nodes, summary, otaStatus, lastError: error });

  if (!canManage || (state.onlineCount === 0 && results.length === 0 && !error)) {
    return null;
  }

  let statusText = "";
  let toneClass = "border-subtle bg-surface-1";
  let icon = <RefreshCw className="h-4 w-4 text-tertiary shrink-0" aria-hidden="true" />;

  switch (state.phase) {
    case "available":
      statusText = t("fleet.updateAllBanner", {
        count: state.outdatedCount,
        version: formatVersion(state.targetVersion),
      });
      toneClass = "border-accent-subtle bg-accent-subtle/40";
      icon = <ArrowUpCircle className="h-4 w-4 text-accent-primary shrink-0" aria-hidden="true" />;
      break;
    case "updating":
      statusText = t("fleet.statusUpdating", { count: state.updatingCount });
      toneClass = "border-accent-subtle bg-surface-1";
      icon = <Loader2 className="h-4 w-4 text-accent-primary animate-spin shrink-0" aria-hidden="true" />;
      break;
    case "error":
      statusText = state.checkError
        ? t("fleet.statusCheckFailedDetail", { message: state.checkError })
        : error
        ? t("fleet.statusCheckFailed")
        : state.failedCount > 0
        ? t("fleet.statusNodeFailed", { count: state.failedCount })
        : t("fleet.statusCheckFailed");
      toneClass = "border-danger-subtle bg-danger-subtle/40";
      icon = <AlertCircle className="h-4 w-4 text-danger-primary shrink-0" aria-hidden="true" />;
      break;
    case "up_to_date":
      statusText = state.remoteVersion
        ? t("fleet.statusUpToDateVersion", {
            online: state.onlineCount,
            version: formatVersion(state.remoteVersion),
          })
        : t("fleet.statusUpToDate", { online: state.onlineCount });
      icon = <CheckCircle2 className="h-4 w-4 text-success-primary shrink-0" aria-hidden="true" />;
      break;
    case "no_online":
      statusText = t("fleet.statusNoOnline");
      break;
    default:
      statusText = t("fleet.statusUnchecked", { online: state.onlineCount });
      break;
  }

  const busy = pending || state.updatingCount > 0;
  const hasAvailable = state.phase === "available";
  const buttonLabel = hasAvailable
    ? t("fleet.updateAllButton", { count: state.outdatedCount })
    : t("fleet.checkAndUpdate");

  return (
    <div className="space-y-2.5">
      <div
        className={cn(
          "rounded-xl border px-4 py-2.5 flex flex-wrap items-center justify-between gap-3",
          toneClass
        )}
      >
        <div className="flex flex-wrap items-center gap-2 min-w-0 text-13">
          {icon}
          <span
            className={cn(
              "font-medium break-words",
              state.phase === "error" ? "text-danger-primary" : "text-primary"
            )}
          >
            {statusText}
          </span>
          {state.remoteBehindServer && state.remoteVersion && state.serverVersion && (
            <span className="rounded bg-warning-subtle px-2 py-0.5 text-11 font-code text-warning-primary">
              {t("update.remoteBehindServer", {
                remote: formatVersion(state.remoteVersion),
                server: formatVersion(state.serverVersion),
              })}
            </span>
          )}
        </div>
        {state.onlineCount > 0 && (
          <Button
            size="sm"
            variant={hasAvailable ? "primary" : "secondary"}
            loading={busy}
            disabled={busy}
            onClick={onUpdate}
          >
            {!busy &&
              (hasAvailable ? (
                <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
              ) : (
                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              ))}
            {buttonLabel}
          </Button>
        )}
      </div>

      <UpdateResultStrip results={results} error={error} onDismiss={onDismiss} />
    </div>
  );
}

export function NodeUpdateProgressBanner({
  status,
  feedback,
  onDismissFeedback,
}: {
  status?: NodeUpdateStatus | null;
  feedback?: SingleNodeUpdateFeedback | null;
  onDismissFeedback?: () => void;
}) {
  const { t } = useTranslation("nodes");
  const stageLabel = useUpdateStageLabel();

  const showStatus = Boolean(status && status.stage !== "up_to_date");
  const active = Boolean(showStatus && isUpdateInProgress(status));
  const statusFailed = Boolean(showStatus && status?.stage === "failed");
  const statusSucceeded = Boolean(showStatus && status?.stage === "succeeded");
  const currentStepIdx = showStatus
    ? PROGRESS_STEPS.indexOf(status!.stage as (typeof PROGRESS_STEPS)[number])
    : -1;

  if (!showStatus && !feedback) return null;

  return (
    <div className="space-y-2.5">
      {showStatus && status && (
        <div
          role={statusFailed ? "alert" : "status"}
          aria-live={statusFailed ? undefined : "polite"}
          className={cn(
            "rounded-xl border px-4 py-3 space-y-2.5 text-12",
            statusFailed
              ? "border-danger-subtle bg-danger-subtle"
              : statusSucceeded
              ? "border-success-subtle bg-success-subtle"
              : "border-accent-subtle bg-surface-1"
          )}
        >
          <div className="flex items-center gap-2 font-medium">
            {active && <Loader2 className="h-4 w-4 animate-spin text-accent-primary shrink-0" aria-hidden="true" />}
            {statusFailed && <AlertCircle className="h-4 w-4 text-danger-primary shrink-0" aria-hidden="true" />}
            {statusSucceeded && <CheckCircle2 className="h-4 w-4 text-success-primary shrink-0" aria-hidden="true" />}
            <span
              className={
                statusFailed
                  ? "text-danger-primary"
                  : statusSucceeded
                  ? "text-success-primary"
                  : "text-primary"
              }
            >
              {t("detail.updateProgressTitle", { version: formatVersion(status.target_version) })}
              {" · "}
              {stageLabel(status.stage, status.target_version)}
            </span>
          </div>

          {statusFailed && status.message && (
            <p className="text-12 text-danger-primary font-code break-words">{status.message}</p>
          )}

          {active && (
            <div className="space-y-2">
              <progress
                className="sr-only"
                value={Math.max(1, currentStepIdx + 1)}
                max={PROGRESS_STEPS.length}
              >
                {stageLabel(status.stage, status.target_version)}
              </progress>
              <div className="grid grid-cols-3 sm:grid-cols-6 gap-1.5" aria-hidden="true">
                {PROGRESS_STEPS.map((step, idx) => {
                  const done = currentStepIdx > idx;
                  const current = currentStepIdx === idx;
                  return (
                    <div
                      key={step}
                      className={cn(
                        "rounded-md px-2 py-1 text-center text-11 border transition-colors",
                        current
                          ? "border-accent-primary bg-accent-subtle text-accent-primary font-medium"
                          : done
                          ? "border-success-subtle bg-success-subtle text-success-primary"
                          : "border-subtle bg-surface-2 text-tertiary"
                      )}
                    >
                      {stageLabel(step)}
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      )}

      {feedback && (
        <div
          role={feedback.kind === "error" ? "alert" : "status"}
          aria-live={feedback.kind === "error" ? undefined : "polite"}
          className={cn(
            "rounded-lg border px-3.5 py-2 text-12 flex items-center justify-between gap-3",
            feedback.kind === "error"
              ? "border-danger-subtle bg-danger-subtle text-danger-primary"
              : "border-subtle bg-surface-2 text-secondary"
          )}
        >
          <span className="break-words">
            {feedback.kind === "error"
              ? t("detail.updateError", { message: feedback.message ?? "" })
              : feedback.kind === "up_to_date"
              ? t("detail.updateUpToDate", { version: formatVersion(feedback.version) })
              : feedback.synced
              ? t("detail.updateSyncedAndDispatched", { version: formatVersion(feedback.version) })
              : t("detail.updateDispatched")}
          </span>
          {onDismissFeedback && (
            <button
              type="button"
              onClick={onDismissFeedback}
              className="text-tertiary hover:text-primary shrink-0"
            >
              {t("detail.dismiss")}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
