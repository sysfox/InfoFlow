import { useQuery } from "@tanstack/react-query";
import { BarChart3 } from "lucide-react";
import { Button, EmptyState, Spinner } from "../../components/ui";
import { fetchCycleVelocity, insightsKeys, useInsightsT } from "./api";

export interface VelocityCardProps {
  workspaceId: string;
  projectId: string;
}

const W = 520;
const H = 180;
const PAD = { left: 36, right: 12, top: 16, bottom: 32 };

export function VelocityCard({ workspaceId, projectId }: VelocityCardProps) {
  const t = useInsightsT();
  const { data: items = [], isLoading, isError, refetch } = useQuery({
    queryKey: insightsKeys.velocity(workspaceId, projectId),
    queryFn: () => fetchCycleVelocity(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const safeItems = Array.isArray(items) ? items : [];
  const safeNum = (v: unknown): number =>
    typeof v === "number" && Number.isFinite(v) ? v : 0;
  const maxVal = Math.max(
    1,
    ...safeItems.map((v) => Math.max(safeNum(v.total_issues), safeNum(v.completed_issues)))
  );
  const innerW = W - PAD.left - PAD.right;
  const innerH = H - PAD.top - PAD.bottom;
  const groupW = safeItems.length > 0 ? innerW / safeItems.length : innerW;
  const barW = Math.min(20, Math.max(6, groupW * 0.32));

  return (
    <div className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3">
      <div className="flex items-center gap-2">
        <BarChart3 className="h-4 w-4 text-tertiary" />
        <h3 className="text-sm font-semibold text-primary">{t("velocity.title")}</h3>
      </div>

      {isLoading ? (
        <div className="flex justify-center py-8">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<BarChart3 className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : safeItems.length === 0 ? (
        <EmptyState icon={<BarChart3 className="h-5 w-5" />} title={t("velocity.empty")} />
      ) : (
        <div className="space-y-2">
          <svg viewBox={`0 0 ${W} ${H}`} className="w-full overflow-visible">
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
              {maxVal}
            </text>
            {safeItems.map((item, i) => {
              const cx = PAD.left + groupW * i + groupW / 2;
              const planned = safeNum(item.total_issues);
              const completed = safeNum(item.completed_issues);
              const name = item.name ?? "";
              const plannedH = (planned / maxVal) * innerH;
              const doneH = (completed / maxVal) * innerH;
              return (
                <g key={item.cycle_id}>
                  <rect
                    x={cx - barW - 1}
                    y={PAD.top + innerH - plannedH}
                    width={barW}
                    height={plannedH}
                    rx={2}
                    fill="var(--bg-layer-2)"
                  >
                    <title>{`${name} (${t("velocity.planned")}): ${planned}`}</title>
                  </rect>
                  <rect
                    x={cx + 1}
                    y={PAD.top + innerH - doneH}
                    width={barW}
                    height={doneH}
                    rx={2}
                    fill="var(--bg-success-primary)"
                  >
                    <title>{`${name} (${t("velocity.completed")}): ${completed}`}</title>
                  </rect>
                  <text
                    x={cx}
                    y={H - 10}
                    textAnchor="middle"
                    fontSize={10}
                    fill="var(--txt-tertiary)"
                  >
                    {name.slice(0, 10)}
                  </text>
                </g>
              );
            })}
          </svg>
          <div className="flex items-center gap-4 text-xs text-secondary">
            <span className="inline-flex items-center gap-1.5">
              <span className="h-2.5 w-2.5 rounded-sm bg-layer-2" />
              {t("velocity.planned")}
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="h-2.5 w-2.5 rounded-sm bg-success-primary" />
              {t("velocity.completed")}
            </span>
          </div>
        </div>
      )}
    </div>
  );
}
