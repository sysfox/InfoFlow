import { Cpu, Monitor, Play, Settings, Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge, Button, cn } from "../../components/ui";
import { NodeUpdateStatusBadge } from "../nodes/NodeUpdateFeedback";
import { formatBytes, formatVersion, usageBarColor } from "../nodes/utils";
import {
  isIsolatedVenvPreset,
  isReadOnlyHostCondaPreset,
  isWindowsComputeNode,
  type ComputeNodeDTO,
} from "./types";

export interface ComputeNodeCardProps {
  node: ComputeNodeDTO;
  selected?: boolean;
  onSelect?: (node: ComputeNodeDTO) => void;
  onSubmit: (node: ComputeNodeDTO) => void;
  onOpenSettings?: (node: ComputeNodeDTO) => void;
}

function formatShortEnvVersion(version?: string): string {
  if (!version) return "";
  return version
    .replace(/\s*\([^)]*\)\s*/g, "")
    .replace(/^uv\s+/i, "")
    .replace(/^Python\s+/i, "")
    .trim();
}

function MiniBar({
  label,
  pct,
  right,
}: {
  label: string;
  pct: number;
  right: string;
}) {
  const clamped = Math.max(0, Math.min(100, pct));
  return (
    <div className="space-y-0.5">
      <div className="flex items-center justify-between gap-2 text-11">
        <span className="text-tertiary font-medium shrink-0">{label}</span>
        <span className="font-code text-secondary whitespace-nowrap tabular-nums">{right}</span>
      </div>
      <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
        <div
          className={cn("h-full rounded-full transition-[width] duration-150 ease-linear", usageBarColor(clamped))}
          style={{ width: `${clamped}%` }}
        />
      </div>
    </div>
  );
}

export function ComputeNodeCard({
  node,
  selected,
  onSelect,
  onSubmit,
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
      onClick={
        onSelect
          ? (e) => {
              if ((e.target as HTMLElement).closest("button, a, input, select, textarea")) {
                return;
              }
              onSelect(node);
            }
          : undefined
      }
      className={cn(
        "rounded-xl border bg-surface-1 p-4 flex flex-col gap-3 shadow-raised-100 transition-colors text-left",
        onSelect && "cursor-pointer",
        selected
          ? "border-accent-primary ring-1 ring-accent-subtle"
          : "border-subtle hover:border-strong"
      )}
    >
      {/* Header */}
      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            {isWin ? (
              <Monitor className="h-4 w-4 text-icon-secondary shrink-0" aria-hidden="true" />
            ) : (
              <Terminal className="h-4 w-4 text-icon-secondary shrink-0" aria-hidden="true" />
            )}
            <h3 className="text-14 font-semibold text-primary truncate">
              {onSelect ? (
                <button
                  type="button"
                  onClick={() => onSelect(node)}
                  className="max-w-full truncate text-left rounded hover:text-accent-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-subtle"
                >
                  {node.display_name || node.name}
                </button>
              ) : (
                node.display_name || node.name
              )}
            </h3>
          </div>

          <div className="flex items-center gap-1 shrink-0">
            {statusBadge}
            {node.is_admin && onOpenSettings && (
              <Button
                size="icon"
                variant="ghost"
                className="if-touch-target"
                aria-label={t("actions.settings")}
                title={t("actions.settings")}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenSettings(node);
                }}
              >
                <Settings className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            )}
          </div>
        </div>

        <p className="text-11 text-tertiary font-code flex flex-wrap items-center gap-x-1.5 gap-y-0.5 leading-snug">
          <span className="whitespace-nowrap">{node.os_name || (isWin ? "Windows" : "Linux")}</span>
          <span aria-hidden="true">·</span>
          <span className="whitespace-nowrap">{node.arch || "-"}</span>
          <span aria-hidden="true">·</span>
          <span className="whitespace-nowrap tabular-nums">
            {node.cpu_cores}C / {formatBytes(node.mem_total_bytes)}
          </span>
          {node.agent_version && (
            <>
              <span aria-hidden="true">·</span>
              <span className="whitespace-nowrap text-secondary">{formatVersion(node.agent_version)}</span>
            </>
          )}
        </p>

        {((node.update_status && node.update_status.stage !== "up_to_date") ||
          node.available_version) && (
          <div>
            <NodeUpdateStatusBadge
              status={node.update_status}
              availableVersion={node.available_version}
            />
          </div>
        )}
      </div>

      {/* GPUs */}
      <div className="space-y-2.5">
        {gpus.length === 0 ? (
          <div className="flex items-center gap-1.5 text-12 text-tertiary py-1">
            <Cpu className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{t("nodeCard.noGpu")}</span>
          </div>
        ) : (
          gpus.slice(0, 4).map((gpu) => {
            const memPct =
              gpu.mem_percent ||
              (gpu.mem_total_mb > 0 ? Math.round((gpu.mem_used_mb / gpu.mem_total_mb) * 100) : 0);
            const extras = [
              gpu.temp_c > 0 ? `${Math.round(gpu.temp_c)}°C` : "",
              gpu.power_w > 0 ? `${Math.round(gpu.power_w)}W` : "",
            ]
              .filter(Boolean)
              .join(" · ");
            return (
              <div key={gpu.index} className="space-y-1.5 rounded-lg bg-layer-1/70 px-2.5 py-2 border border-subtle/60">
                <div className="flex items-center justify-between gap-2 text-11">
                  <span className="font-medium text-primary truncate">
                    #{gpu.index} {gpu.name}
                  </span>
                  {extras && (
                    <span className="font-code text-tertiary shrink-0">{extras}</span>
                  )}
                </div>
                <MiniBar
                  label={t("nodeCard.gpu")}
                  pct={gpu.util_percent}
                  right={`${Math.round(gpu.util_percent)}%`}
                />
                <MiniBar
                  label={t("nodeCard.vram")}
                  pct={memPct}
                  right={`${gpu.mem_used_mb} / ${gpu.mem_total_mb} MB`}
                />
              </div>
            );
          })
        )}
      </div>

      {/* Compact environment chips */}
      {(envs.length > 0 || (node.binding.allow_slicer && node.compute_capabilities?.slicer?.available)) && (
        <div className="flex flex-wrap gap-1">
          {node.binding.allow_slicer && node.compute_capabilities?.slicer?.available && (
            <Badge variant="accent">
              OrcaSlicer
            </Badge>
          )}
          {envs.slice(0, 4).map((env) => {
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
            const shortVer = formatShortEnvVersion(env.version);
            const showVer = Boolean(shortVer) && !env.name.toLowerCase().includes(shortVer.toLowerCase());
            return (
              <Badge
                key={env.id}
                variant={variant}
                title={env.path || `${env.name}${showVer ? ` ${env.version}` : ""}`}
                className="max-w-[160px] truncate"
              >
                {env.name}
                {showVer ? ` ${shortVer}` : ""}
              </Badge>
            );
          })}
          {envs.length > 4 && (
            <Badge variant="neutral">+{envs.length - 4}</Badge>
          )}
        </div>
      )}

      {/* Footer */}
      <div className="mt-auto pt-2.5 border-t border-subtle/60 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-11 text-secondary font-code">
          <span>{t("nodeCard.running", { count: node.running_jobs })}</span>
          <span className="text-tertiary">·</span>
          <span>{t("nodeCard.queued", { count: node.queued_jobs })}</span>
        </div>

        <Button
          size="xs"
          variant="primary"
          disabled={!node.can_submit || disabled}
          onClick={(e) => {
            e.stopPropagation();
            onSubmit(node);
          }}
        >
          <Play className="h-3 w-3" aria-hidden="true" />
          {t("actions.submitJob")}
        </Button>
      </div>
    </div>
  );
}
