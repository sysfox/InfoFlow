import { useQuery } from "@tanstack/react-query";
import { Users } from "lucide-react";
import { Avatar, Button, EmptyState, Spinner } from "../../components/ui";
import { fetchTeamWorkload, formatMinutes, plannerKeys, usePlannerT } from "./api";

export interface WorkloadPanelProps {
  workspaceId: string;
}

export function WorkloadPanel({ workspaceId }: WorkloadPanelProps) {
  const t = usePlannerT();
  const { data: entries = [], isLoading, isError, refetch } = useQuery({
    queryKey: plannerKeys.workload(workspaceId),
    queryFn: () => fetchTeamWorkload(workspaceId),
    enabled: Boolean(workspaceId),
  });

  const maxAssigned = Math.max(1, ...entries.map((e) => e.assigned_issues));

  return (
    <section className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3">
      <div className="flex items-center gap-2">
        <Users className="h-4 w-4 text-tertiary" />
        <h3 className="text-sm font-semibold text-primary">{t("workload.title")}</h3>
      </div>

      {isLoading ? (
        <div className="flex justify-center py-8">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<Users className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : entries.length === 0 ? (
        <EmptyState icon={<Users className="h-5 w-5" />} title={t("workload.empty")} />
      ) : (
        <ul className="space-y-3">
          {entries.map((entry) => {
            const pct = (entry.assigned_issues / maxAssigned) * 100;
            return (
              <li key={entry.user_id} className="space-y-1.5">
                <div className="flex items-center justify-between gap-2 text-xs">
                  <div className="flex min-w-0 items-center gap-2">
                    <Avatar
                      name={entry.name}
                      color={entry.avatar_color}
                      size="xs"
                    />
                    <span className="truncate font-medium text-primary">{entry.name}</span>
                  </div>
                  <div className="flex shrink-0 items-center gap-3 tabular-nums text-secondary">
                    <span>
                      {t("workload.assigned")}: {entry.assigned_issues}
                    </span>
                    {entry.started_issues !== undefined && (
                      <span>
                        {t("workload.started")}: {entry.started_issues}
                      </span>
                    )}
                    {entry.completed_issues !== undefined && (
                      <span>
                        {t("workload.completed")}: {entry.completed_issues}
                      </span>
                    )}
                    {entry.logged_minutes !== undefined && entry.logged_minutes > 0 && (
                      <span>
                        {t("workload.logged")}: {formatMinutes(entry.logged_minutes, t)}
                      </span>
                    )}
                  </div>
                </div>
                <div className="h-2 w-full overflow-hidden rounded-full bg-layer-2">
                  <div
                    className="h-full rounded-full bg-accent-primary"
                    style={{ width: `${pct}%` }}
                  />
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
