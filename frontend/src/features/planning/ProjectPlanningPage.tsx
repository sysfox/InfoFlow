import { useState } from "react";
import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Activity, Flag, Target, TrendingUp } from "lucide-react";
import { api } from "../../api/client";
import { cn } from "../../components/ui";
import { MilestonesPanel } from "./MilestonesPanel";
import { OkrPanel } from "./OkrPanel";
import { ProjectUpdatesPanel } from "./ProjectUpdatesPanel";
import { HillChartPanel } from "./HillChartPanel";

type PlanningTab = "milestones" | "okr" | "updates" | "hill";

export function ProjectPlanningPage() {
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const { t } = useTranslation("planning");
  const [tab, setTab] = useState<PlanningTab>("milestones");

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<{ access?: { can_write?: boolean } }>(
        `/api/v1/workspaces/${wsId}/projects/${projId}`
      ),
    enabled: Boolean(wsId && projId),
    staleTime: 30_000,
  });
  const canWrite = projectQuery.data?.access?.can_write ?? false;

  if (!wsId || !projId) return null;

  const tabs: { id: PlanningTab; label: string; icon: typeof Flag }[] = [
    { id: "milestones", label: t("milestones.title"), icon: Flag },
    { id: "okr", label: t("okr.title"), icon: Target },
    { id: "updates", label: t("updates.title"), icon: Activity },
    { id: "hill", label: t("hillChart.title"), icon: TrendingUp },
  ];

  return (
    <div className="mx-auto flex h-full w-full max-w-6xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center gap-1 border-b border-subtle pb-2.5" role="tablist">
        {tabs.map(({ id, label, icon: Icon }) => {
          const active = tab === id;
          return (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => setTab(id)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-12 font-medium transition-colors",
                active
                  ? "bg-accent-subtle text-accent-primary"
                  : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
              )}
            >
              <Icon className="h-3.5 w-3.5" />
              <span>{label}</span>
            </button>
          );
        })}
      </div>

      {tab === "milestones" && <MilestonesPanel workspaceId={wsId} projectId={projId} canWrite={canWrite} />}
      {tab === "okr" && <OkrPanel workspaceId={wsId} projectId={projId} canWrite={canWrite} />}
      {tab === "updates" && <ProjectUpdatesPanel workspaceId={wsId} projectId={projId} canWrite={canWrite} />}
      {tab === "hill" && <HillChartPanel workspaceId={wsId} projectId={projId} canWrite={canWrite} />}
    </div>
  );
}
