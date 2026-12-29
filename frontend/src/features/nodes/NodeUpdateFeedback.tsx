import { AlertCircle, ArrowUpCircle, CheckCircle2, Loader2, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { NodeBatchUpdateItem, NodeUpdateStatus } from "../../types/api";
import { Badge, Button, cn } from "../../components/ui";
import { formatVersion, isUpdateInProgress } from "./utils";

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
          <Loader2 className="h-3 w-3 animate-spin shrink-0" />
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
          <AlertCircle className="h-3 w-3 shrink-0" />
          <span>{stageLabel("failed", status.target_version)}</span>
        </span>
      );
    }
    if (status.stage === "succeeded") {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-success-subtle px-2 py-0.5 text-11 font-medium text-success-primary">
          <CheckCircle2 className="h-3 w-3 shrink-0" />
          <span>{stageLabel("succeeded", status.target_version)}</span>
        </span>
      );
    }
  }

  if (availableVersion) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-accent-subtle px-2 py-0.5 text-11 font-medium text-accent-primary">
        <ArrowUpCircle className="h-3 w-3 shrink-0" />
        <span>{t("fleet.updateAvailableTag", { version: formatVersion(availableVersion) })}</span>
      </span>
    );
  }

  return null;
}

export function BatchUpdateResultsBanner({
  results,
  onDismiss,
}: {
  results: NodeBatchUpdateItem[];
  onDismiss: () => void;
}) {
  const { t } = useTranslation("nodes");
  if (results.length === 0) return null;

  const dispatched = results.filter((r) => r.status === "dispatched").length;
  const upToDate = results.filter((r) => r.status === "up_to_date").length;
  const offline = results.filter((r) => r.status === "offline").length;
  const failed = results.filter((r) => r.status === "error" || r.status === "no_release").length;

  const extraParts: string[] = [];
  if (offline > 0) extraParts.push(t("update.resultExtraOffline", { count: offline }));
  if (failed > 0) extraParts.push(t("update.resultExtraFailed", { count: failed }));

  return (
    <div
      role="status"
      aria-live="polite"
      className="rounded-xl border border-subtle bg-surface-1 p-3.5 space-y-2.5 text-12"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium text-primary">
          {t("update.resultSummary", {
            dispatched,
            upToDate,
            extra: extraParts.join(""),
          })}
        </span>
        <button
          type="button"
          onClick={onDismiss}
          className="inline-flex items-center gap-1 text-11 text-tertiary hover:text-primary"
        >
          <X className="h-3.5 w-3.5" />
          {t("update.dismiss")}
        </button>
      </div>
      <div className="flex flex-wrap gap-2">
        {results.map((item) => {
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
              className="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-surface-2 px-2.5 py-1"
              title={item.error || undefined}
            >
              <span className="font-medium text-primary">{item.name}</span>
              <Badge variant={variant}>{statusText}</Badge>
              {item.version && <span className="font-code text-11 text-tertiary">{formatVersion(item.version)}</span>}
              {item.error && <span className="text-11 text-danger-primary truncate max-w-[260px]">{item.error}</span>}
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function NodeUpdateProgressBanner({
  status,
  canManage,
  onRetry,
  retrying,
}: {
  status?: NodeUpdateStatus | null;
  canManage: boolean;
  onRetry?: () => void;
  retrying?: boolean;
}) {
  const { t } = useTranslation("nodes");
  const stageLabel = useUpdateStageLabel();

  if (!status || status.stage === "up_to_date") return null;

  const active = isUpdateInProgress(status);
  const failed = status.stage === "failed";
  const succeeded = status.stage === "succeeded";
  const currentStepIdx = PROGRESS_STEPS.indexOf(status.stage as (typeof PROGRESS_STEPS)[number]);

  return (
    <div
      role="status"
      aria-live="polite"
      className={cn(
        "rounded-xl border px-4 py-3 space-y-2.5 text-12",
        failed
          ? "border-danger-subtle bg-danger-subtle"
          : succeeded
          ? "border-success-subtle bg-success-subtle"
          : "border-accent-subtle bg-surface-1"
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 font-medium">
          {active && <Loader2 className="h-4 w-4 animate-spin text-accent-primary shrink-0" />}
          {failed && <AlertCircle className="h-4 w-4 text-danger-primary shrink-0" />}
          {succeeded && <CheckCircle2 className="h-4 w-4 text-success-primary shrink-0" />}
          <span className={failed ? "text-danger-primary" : succeeded ? "text-success-primary" : "text-primary"}>
            {t("detail.updateProgressTitle", { version: formatVersion(status.target_version) })}
            {" · "}
            {stageLabel(status.stage, status.target_version)}
          </span>
        </div>
        {failed && canManage && onRetry && (
          <Button size="xs" variant="secondary" loading={retrying} onClick={onRetry}>
            {t("fleet.retryUpdate")}
          </Button>
        )}
      </div>

      {failed && status.message && <p className="text-12 text-danger-primary font-code break-all">{status.message}</p>}

      {active && (
        <div className="grid grid-cols-3 sm:grid-cols-6 gap-1.5">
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
      )}
    </div>
  );
}
