import { Cpu, ListOrdered, Monitor, Play, Settings, Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge, Button, cn } from "../../components/ui";
import { formatBytes, usageBarColor } from "../nodes/utils";
import {
  isIsolatedVenvPreset,
  isReadOnlyHostCondaPreset,
  isWindowsComputeNode,
  type ComputeNodeDTO,
} from "./types";

export interface ComputeNodeCardProps {
  node: ComputeNodeDTO;
  selected?: boolean;
  onSubmit: (node: ComputeNodeDTO) => void;
  onViewQueue: (node: ComputeNodeDTO) => void;
  onOpenSettings?: (node: ComputeNodeDTO) => void;
}

export function ComputeNodeCard({
  node,
  selected,
  onSubmit,
  onViewQueue,
  onOpenSettings,
}: ComputeNodeCardProps) {
  const { t } = useTranslation("compute");
  const isWin = isWindowsComputeNode(node);
  const paused = Boolean(node.compute_config?.paused);
  const disabled = !node.binding.enabled;
  const gpus =
    node.latest_metrics?.gpus && node.latest_metrics.gpus.length > 0
      ? node.latest_metrics.gpus
      : node.compute_capabilities?.gpus ?? [];
  const envs = node.compute_capabilities?.envs ?? [];

  const statusBadge = disabled ? (
    <Badge variant="neutral">{t("status.disabled")}</Badge>
  ) : paused ? (
    <Badge variant="warning">{t("status.paused")}</Badge>
  ) : node.connected ? (
    <Badge variant="success" dotColor="var(--bg-success-primary)">
      {t("status.online")}
    </Badge>
  ) : (
    <Badge variant="neutral">{t("status.offline")}</Badge>
  );

  return (
    <div
      className={cn(
        "rounded-xl border bg-surface-1 p-4 flex flex-col gap-3 transition-colors",
        selected ? "border-accent-primary" : "border-subtle"
      )}
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            {isWin ? (
              <Monitor className="h-4 w-4 text-icon-secondary shrink-0" aria-hidden="true" />
            ) : (
              <Terminal className="h-4 w-4 text-icon-secondary shrink-0" aria-hidden="true" />
            )}
            <h3 className="text-14 font-semibold text-primary truncate">
              {node.display_name || node.name}
            </h3>
          </div>
          <p className="mt-0.5 text-11 text-tertiary font-code truncate">
            {node.os_name || (isWin ? "Windows" : "Linux")} · {node.arch || "-"} · {node.cpu_cores}C /{" "}
            {formatBytes(node.mem_total_bytes)}
          </p>
        </div>
        {statusBadge}
      </div>

      {/* GPUs */}
      <div className="space-y-2">
        {gpus.length === 0 ? (
          <div className="flex items-center gap-1.5 text-12 text-tertiary">
            <Cpu className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{t("nodeCard.noGpu")}</span>
          </div>
        ) : (
          gpus.slice(0, 4).map((gpu) => {
            const memPct =
              gpu.mem_percent ||
              (gpu.mem_total_mb > 0 ? Math.round((gpu.mem_used_mb / gpu.mem_total_mb) * 100) : 0);
            return (
              <div key={gpu.index} className="space-y-1">
                <div className="flex items-center justify-between gap-2 text-11">
                  <span className="text-secondary truncate">
                    #{gpu.index} {gpu.name}
                  </span>
                  <span className="font-code text-primary shrink-0">
                    {Math.round(gpu.util_percent)}% · {gpu.mem_used_mb}/{gpu.mem_total_mb} MB
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-1.5">
                  <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden" title={t("nodeCard.gpu")}>
                    <div
                      className={cn("h-full rounded-full transition-all", usageBarColor(gpu.util_percent))}
                      style={{ width: `${Math.max(0, Math.min(100, gpu.util_percent))}%` }}
                    />
                  </div>
                  <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden" title={t("nodeCard.vram")}>
                    <div
                      className={cn("h-full rounded-full transition-all", usageBarColor(memPct))}
                      style={{ width: `${Math.max(0, Math.min(100, memPct))}%` }}
                    />
                  </div>
                </div>
              </div>
            );
          })
        )}
      </div>

      {/* Env preset badges */}
      {envs.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {envs.slice(0, 5).map((env) => {
            const isCondaRO = isReadOnlyHostCondaPreset(env);
            const isVenv = isIsolatedVenvPreset(env);
            const variant =
              env.kind.toLowerCase() === "matlab"
                ? "warning"
                : isVenv
                  ? "success"
                  : isCondaRO
                    ? "info"
                    : "neutral";
            return (
              <Badge key={env.id} variant={variant} title={env.path || env.name}>
                {env.name}
                {env.version ? ` ${env.version}` : ""}
              </Badge>
            );
          })}
          {envs.length > 5 && <Badge variant="neutral">+{envs.length - 5}</Badge>}
        </div>
      )}

      {/* Counts + Actions */}
      <div className="mt-auto pt-2 border-t border-subtle flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-11 text-secondary">
          <span>{t("nodeCard.running", { count: node.running_jobs })}</span>
          <span className="text-tertiary">·</span>
          <span>{t("nodeCard.queued", { count: node.queued_jobs })}</span>
        </div>

        <div className="flex items-center gap-1">
          <Button
            size="xs"
            variant="ghost"
            onClick={() => onViewQueue(node)}
            title={t("actions.viewQueue")}
          >
            <ListOrdered className="h-3.5 w-3.5" aria-hidden="true" />
            <span className="hidden sm:inline">{t("actions.viewQueue")}</span>
          </Button>
          {node.is_admin && onOpenSettings && (
            <Button
              size="icon"
              variant="ghost"
              aria-label={t("actions.settings")}
              title={t("actions.settings")}
              onClick={() => onOpenSettings(node)}
            >
              <Settings className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          )}
          <Button
            size="xs"
            variant="primary"
            disabled={!node.can_submit || disabled}
            onClick={() => onSubmit(node)}
          >
            <Play className="h-3 w-3" aria-hidden="true" />
            {t("actions.submitJob")}
          </Button>
        </div>
      </div>
    </div>
  );
}
