import { useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { ArrowRightLeft, BarChart2 } from "lucide-react";
import { api } from "../../api/client";
import { localizeStateName } from "../../lib/plainText";
import type { Cycle } from "../../types/api";
import { Button, EmptyState, Spinner } from "../../components/ui";
import { fetchProjectInsights, insightsKeys, useInsightsT } from "./api";
import { CycleBurndownCard } from "./CycleBurndownCard";
import { VelocityCard } from "./VelocityCard";
import { RolloverModal } from "./RolloverModal";
import type { DistributionEntry } from "./types";

function formatDurationDays(
  hours: number | null | undefined,
  days: number | null | undefined,
  completedIssues?: number
): string {
  if (typeof days === "number" && Number.isFinite(days)) {
    return days.toFixed(1);
  }
  if (typeof hours === "number" && Number.isFinite(hours)) {
    if (completedIssues === 0 && hours === 0) return "—";
    return (hours / 24).toFixed(1);
  }
  return "—";
}

function DistributionCard({
  title,
  entries,
  emptyLabel,
}: {
  title: string;
  entries: DistributionEntry[];
  emptyLabel: string;
}) {
  const max = Math.max(1, ...entries.map((e) => e.count));
  return (
    <div className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3">
      <h3 className="text-sm font-semibold text-primary">{title}</h3>
      {entries.length === 0 ? (
        <p className="text-xs text-tertiary">{emptyLabel}</p>
      ) : (
        <ul className="space-y-2">
          {entries.map((e, i) => {
            const label = e.label ?? e.name ?? e.key ?? String(i);
            return (
              <li key={label} className="flex items-center gap-2 text-xs">
                <span className="w-24 shrink-0 truncate text-secondary">{label}</span>
                <div className="h-2 flex-1 overflow-hidden rounded-full bg-layer-2">
                  <div
                    className="h-full rounded-full"
                    style={{
                      width: `${(e.count / max) * 100}%`,
                      backgroundColor: e.color || "var(--bg-accent-primary)",
                    }}
                  />
                </div>
                <span className="w-8 shrink-0 text-right tabular-nums text-primary">{e.count}</span>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

export function InsightsPage() {
  const { wsId = "", projId = "" } = useParams<{ wsId: string; projId: string }>();
  const t = useInsightsT();
  const [selectedCycleId, setSelectedCycleId] = useState("");
  const [rolloverOpen, setRolloverOpen] = useState(false);

  const { data: projectDetail } = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<{ access?: { can_write?: boolean } }>(
        `/api/v1/workspaces/${wsId}/projects/${projId}`
      ),
    enabled: Boolean(wsId && projId),
    staleTime: 30_000,
  });
  const canWrite = projectDetail?.access?.can_write ?? false;

  const { data: insights, isLoading, isError, refetch } = useQuery({
    queryKey: insightsKeys.project(wsId, projId),
    queryFn: () => fetchProjectInsights(wsId, projId),
    enabled: Boolean(wsId && projId),
  });

  const { data: cycles = [] } = useQuery({
    queryKey: ["cycles", wsId, projId],
    queryFn: () =>
      api.getData<Cycle[]>(`/api/v1/workspaces/${wsId}/projects/${projId}/cycles`),
    enabled: Boolean(wsId && projId),
  });

  const activeCycleId = selectedCycleId || cycles.find((c) => c.status === "active")?.id || cycles[0]?.id || "";
  const cfd = Array.isArray(insights?.cfd) ? insights.cfd : [];
  const stateDistribution = (
    Array.isArray(insights?.state_distribution) ? insights.state_distribution : []
  ).map((e) => ({
    ...e,
    label: localizeStateName(e.label ?? e.key),
  }));
  const priorityDistribution = (
    Array.isArray(insights?.priority_distribution) ? insights.priority_distribution : []
  ).map((e) => ({
    ...e,
    label: t(`common:priorities.${e.key}` as never, { defaultValue: e.label ?? e.key }),
  }));
  const maxCfd = Math.max(
    1,
    ...cfd.map(
      (p) => (p.backlog ?? 0) + (p.unstarted ?? 0) + (p.started ?? 0) + (p.completed ?? 0)
    )
  );

  return (
    <div className="mx-auto max-w-6xl space-y-5 p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <BarChart2 className="h-5 w-5 text-accent-primary" />
          <h1 className="text-lg font-semibold text-primary">{t("title")}</h1>
        </div>
        {cycles.length > 0 && (
          <div className="flex items-center gap-2">
            <select
              aria-label={t("burndown.selectCycle")}
              value={activeCycleId}
              onChange={(e) => setSelectedCycleId(e.target.value)}
              className="h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary"
            >
              {cycles.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
            {canWrite && cycles.length > 1 && (
              <Button size="sm" variant="secondary" onClick={() => setRolloverOpen(true)}>
                <ArrowRightLeft className="h-3.5 w-3.5" />
                {t("rollover.button")}
              </Button>
            )}
          </div>
        )}
      </div>

      {isLoading ? (
        <div className="flex justify-center py-12">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<BarChart2 className="h-6 w-6" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : !insights ? (
        <EmptyState icon={<BarChart2 className="h-6 w-6" />} title={t("charts.noData")} />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
            {[
              { label: t("kpis.totalIssues"), val: insights.total_issues },
              { label: t("kpis.overdue"), val: insights.overdue_count },
              { label: t("kpis.blocked"), val: insights.blocked_count },
              {
                label: t("kpis.avgCycleDays"),
                val: formatDurationDays(
                  insights.avg_cycle_time_hours,
                  insights.avg_cycle_time_days,
                  insights.completed_issues
                ),
              },
              {
                label: t("kpis.avgLeadDays"),
                val: formatDurationDays(
                  insights.avg_lead_time_hours,
                  insights.avg_lead_time_days,
                  insights.completed_issues
                ),
              },
            ].map((kpi) => (
              <div
                key={kpi.label}
                className="rounded-lg border border-subtle bg-surface-1 px-4 py-3"
              >
                <div className="text-xs text-tertiary">{kpi.label}</div>
                <div className="mt-1 text-xl font-semibold tabular-nums text-primary">
                  {kpi.val}
                </div>
              </div>
            ))}
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            {activeCycleId && (
              <CycleBurndownCard
                workspaceId={wsId}
                projectId={projId}
                cycleId={activeCycleId}
                canWrite={canWrite}
              />
            )}
            <VelocityCard workspaceId={wsId} projectId={projId} />
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <DistributionCard
              title={t("charts.stateDistribution")}
              entries={stateDistribution}
              emptyLabel={t("charts.noData")}
            />
            <DistributionCard
              title={t("charts.priorityDistribution")}
              entries={priorityDistribution}
              emptyLabel={t("charts.noData")}
            />
          </div>

          <div className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-sm font-semibold text-primary">{t("charts.cfd")}</h3>
            {cfd.length === 0 ? (
              <p className="text-xs text-tertiary">{t("charts.noData")}</p>
            ) : (
              <div className="flex h-32 items-end gap-1">
                {cfd.map((pt) => {
                  const total =
                    (pt.backlog ?? 0) +
                    (pt.unstarted ?? 0) +
                    (pt.started ?? 0) +
                    (pt.completed ?? 0);
                  const hPct = (total / maxCfd) * 100;
                  const donePct = total > 0 ? ((pt.completed ?? 0) / total) * 100 : 0;
                  const startedPct = total > 0 ? ((pt.started ?? 0) / total) * 100 : 0;
                  return (
                    <div
                      key={pt.date}
                      title={`${pt.date}: ${total}`}
                      className="flex flex-1 flex-col justify-end overflow-hidden rounded-t bg-layer-2"
                      style={{ height: `${Math.max(4, hPct)}%` }}
                    >
                      <div
                        className="w-full bg-info-primary"
                        style={{ height: `${startedPct}%` }}
                      />
                      <div
                        className="w-full bg-success-primary"
                        style={{ height: `${donePct}%` }}
                      />
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </>
      )}

      {activeCycleId && (
        <RolloverModal
          open={rolloverOpen}
          onClose={() => setRolloverOpen(false)}
          workspaceId={wsId}
          projectId={projId}
          sourceCycleId={activeCycleId}
          cycles={cycles}
        />
      )}
    </div>
  );
}
