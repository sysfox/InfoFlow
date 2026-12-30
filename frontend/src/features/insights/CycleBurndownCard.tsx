import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Camera, TrendingDown } from "lucide-react";
import { Button, EmptyState, Spinner } from "../../components/ui";
import {
  captureCycleSnapshot,
  fetchCycleBurndown,
  insightsKeys,
  useInsightsT,
} from "./api";

export interface CycleBurndownCardProps {
  workspaceId: string;
  projectId: string;
  cycleId: string;
  canWrite?: boolean;
}

const W = 520;
const H = 180;
const PAD = { left: 36, right: 16, top: 16, bottom: 28 };

export function CycleBurndownCard({
  workspaceId,
  projectId,
  cycleId,
  canWrite = true,
}: CycleBurndownCardProps) {
  const t = useInsightsT();
  const qc = useQueryClient();
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const queryKey = insightsKeys.burndown(workspaceId, projectId, cycleId);

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchCycleBurndown(workspaceId, projectId, cycleId),
    enabled: Boolean(workspaceId && projectId && cycleId),
  });

  const snapMut = useMutation({
    mutationFn: () => captureCycleSnapshot(workspaceId, projectId, cycleId),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const snapshots = Array.isArray(data?.snapshots) ? data.snapshots : [];
  const idealPoints = Array.isArray(data?.ideal) ? data.ideal : [];
  const rawPoints = Array.isArray(data?.points) ? data.points : [];
  const safeNum = (v: unknown): number =>
    typeof v === "number" && Number.isFinite(v) ? v : 0;

  const points =
    rawPoints.length > 0
      ? rawPoints.map((p) => ({
          date: p.date ?? "",
          remaining_issues: safeNum(p.remaining_issues),
          ideal_remaining: safeNum(p.ideal_remaining),
        }))
      : snapshots.map((s, idx, arr) => {
          const maxTotal = safeNum(arr[0]?.total_issues ?? s.total_issues);
          const remaining = Math.max(
            0,
            safeNum(s.total_issues) - safeNum(s.completed_issues) - safeNum(s.cancelled_issues)
          );
          const matchedIdeal = idealPoints.find((pt) => pt.date === s.snapshot_date);
          const ideal = matchedIdeal
            ? safeNum(matchedIdeal.remaining_issues)
            : arr.length <= 1
              ? maxTotal
              : Math.max(0, maxTotal * (1 - idx / (arr.length - 1)));
          return {
            date: s.snapshot_date ?? "",
            remaining_issues: remaining,
            ideal_remaining: Number(ideal.toFixed(1)),
          };
        });

  const maxY = Math.max(
    1,
    ...points.map((p) => Math.max(p.remaining_issues, p.ideal_remaining))
  );
  const innerW = W - PAD.left - PAD.right;
  const innerH = H - PAD.top - PAD.bottom;

  const toX = (i: number) =>
    points.length <= 1 ? PAD.left + innerW / 2 : PAD.left + (i / (points.length - 1)) * innerW;
  const toY = (v: number) => PAD.top + (1 - v / maxY) * innerH;

  const actualPath = points
    .map((p, i) => `${i === 0 ? "M" : "L"}${toX(i).toFixed(1)},${toY(p.remaining_issues).toFixed(1)}`)
    .join(" ");
  const idealPath = points
    .map((p, i) => `${i === 0 ? "M" : "L"}${toX(i).toFixed(1)},${toY(p.ideal_remaining).toFixed(1)}`)
    .join(" ");

  return (
    <div className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <TrendingDown className="h-4 w-4 text-tertiary" />
          <h3 className="text-sm font-semibold text-primary">{t("burndown.title")}</h3>
        </div>
        {canWrite && cycleId && (
          <Button
            size="sm"
            variant="secondary"
            disabled={snapMut.isPending}
            onClick={() => snapMut.mutate()}
          >
            <Camera className="h-3.5 w-3.5" />
            {t("burndown.captureSnapshot")}
          </Button>
        )}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {isLoading ? (
        <div className="flex justify-center py-8">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<TrendingDown className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : points.length === 0 ? (
        <EmptyState icon={<TrendingDown className="h-5 w-5" />} title={t("burndown.empty")} />
      ) : (
        <div className="space-y-2">
          <svg viewBox={`0 0 ${W} ${H}`} className="w-full overflow-visible">
            <line
              x1={PAD.left}
              y1={PAD.top}
              x2={PAD.left}
              y2={PAD.top + innerH}
              stroke="var(--border-subtle)"
            />
            <line
              x1={PAD.left}
              y1={PAD.top + innerH}
              x2={PAD.left + innerW}
              y2={PAD.top + innerH}
              stroke="var(--border-subtle)"
            />
            <text
              x={PAD.left - 6}
              y={PAD.top + 4}
              textAnchor="end"
              fontSize={10}
              fill="var(--txt-tertiary)"
            >
              {Math.ceil(maxY)}
            </text>
            <text
              x={PAD.left - 6}
              y={PAD.top + innerH}
              textAnchor="end"
              fontSize={10}
              fill="var(--txt-tertiary)"
            >
              0
            </text>
            <path
              d={idealPath}
              fill="none"
              stroke="var(--border-strong)"
              strokeWidth={1.5}
              strokeDasharray="4 4"
            />
            <path
              d={actualPath}
              fill="none"
              stroke="var(--bg-accent-primary)"
              strokeWidth={2}
            />
            {points.map((p, i) => (
              <circle
                key={p.date}
                cx={toX(i)}
                cy={toY(p.remaining_issues)}
                r={3}
                fill="var(--bg-accent-primary)"
              >
                <title>{`${p.date}: ${p.remaining_issues}`}</title>
              </circle>
            ))}
            <text
              x={PAD.left}
              y={H - 8}
              fontSize={10}
              fill="var(--txt-tertiary)"
            >
              {points[0].date}
            </text>
            {points.length > 1 && (
              <text
                x={PAD.left + innerW}
                y={H - 8}
                textAnchor="end"
                fontSize={10}
                fill="var(--txt-tertiary)"
              >
                {points[points.length - 1].date}
              </text>
            )}
          </svg>
          <div className="flex items-center gap-4 text-xs text-secondary">
            <span className="inline-flex items-center gap-1.5">
              <span className="h-0.5 w-3 bg-accent-primary" />
              {t("burndown.actual")}
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="h-0.5 w-3 border-t border-dashed border-strong" />
              {t("burndown.ideal")}
            </span>
          </div>
        </div>
      )}
    </div>
  );
}
