import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  BarChart3,
  CheckCircle2,
  CircleDot,
  FolderKanban,
  Inbox,
  Lock,
} from "lucide-react";
import { api } from "../../api/client";
import { Badge, Button, Skeleton, cn } from "../../components/ui";

export interface ProjectInsight {
  id: string;
  identifier: string;
  name: string;
  is_private: boolean;
  total_issues: number;
  open_issues: number;
  completed_issues: number;
  overdue_issues: number;
}

export interface WorkspaceInsights {
  project_count: number;
  open_issue_count: number;
  completed_issue_count: number;
  overdue_issue_count: number;
  total_issue_count: number;
  pending_intake_count: number;
  per_project: ProjectInsight[];
}

export interface PortfolioInsightsSectionProps {
  wsId: string;
  enabled?: boolean;
}

function getCompletionPct(project: ProjectInsight): number {
  const denom = project.open_issues + project.completed_issues;
  if (denom <= 0) return 0;
  return Math.round((project.completed_issues / denom) * 100);
}

export function PortfolioInsightsSection({ wsId, enabled = true }: PortfolioInsightsSectionProps) {
  const { t } = useTranslation("insights");

  const insightsQuery = useQuery({
    queryKey: ["workspace-insights", wsId],
    queryFn: () => api.getData<WorkspaceInsights>(`/api/v1/workspaces/${wsId}/insights`),
    enabled: Boolean(wsId && enabled),
    staleTime: 30_000,
  });

  if (!enabled) return null;

  const data = insightsQuery.data;
  const projects = data?.per_project ?? [];

  const kpis = [
    {
      key: "projects",
      label: t("portfolio.projects"),
      value: data?.project_count ?? 0,
      icon: FolderKanban,
      tone: "text-primary",
    },
    {
      key: "open",
      label: t("portfolio.open"),
      value: data?.open_issue_count ?? 0,
      icon: CircleDot,
      tone: "text-primary",
    },
    {
      key: "completed",
      label: t("portfolio.completed"),
      value: data?.completed_issue_count ?? 0,
      icon: CheckCircle2,
      tone: "text-success-primary",
    },
    {
      key: "overdue",
      label: t("portfolio.overdue"),
      value: data?.overdue_issue_count ?? 0,
      icon: AlertCircle,
      tone: (data?.overdue_issue_count ?? 0) > 0 ? "text-danger-primary" : "text-primary",
    },
    {
      key: "pendingIntake",
      label: t("portfolio.pendingIntake"),
      value: data?.pending_intake_count ?? 0,
      icon: Inbox,
      tone: (data?.pending_intake_count ?? 0) > 0 ? "text-warning-primary" : "text-primary",
    },
  ];

  return (
    <section aria-label={t("portfolio.title")} className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <BarChart3 className="h-4 w-4 text-icon-secondary" />
          <h2 className="text-15 font-semibold text-primary">{t("portfolio.title")}</h2>
        </div>
      </div>

      {insightsQuery.isError ? (
        <div className="flex items-center justify-between gap-3 rounded-xl border border-danger-subtle bg-danger-subtle/50 px-4 py-3 text-12 text-danger-primary">
          <span>{t("errors.loadFailed")}</span>
          <Button variant="secondary" size="xs" onClick={() => void insightsQuery.refetch()}>
            {t("portfolio.retry")}
          </Button>
        </div>
      ) : (
        <>
          <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-3">
            {kpis.map((item) => {
              const Icon = item.icon;
              return (
                <div
                  key={item.key}
                  className="flex flex-col justify-between rounded-xl border border-subtle bg-surface-1 p-3.5 shadow-raised-100"
                >
                  <div className="flex items-center justify-between gap-2 text-secondary">
                    <span className="text-12 font-medium truncate">{item.label}</span>
                    <Icon className="h-3.5 w-3.5 shrink-0 text-icon-tertiary" />
                  </div>
                  <div className="mt-2">
                    {insightsQuery.isLoading ? (
                      <Skeleton className="h-6 w-12" />
                    ) : (
                      <span
                        className={cn(
                          "block text-20 font-semibold leading-tight tabular-nums",
                          item.tone
                        )}
                      >
                        {item.value}
                      </span>
                    )}
                  </div>
                </div>
              );
            })}
          </div>

          <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden shadow-raised-100">
            {insightsQuery.isLoading ? (
              <div className="divide-y divide-subtle">
                {Array.from({ length: 3 }).map((_, idx) => (
                  <div key={idx} className="flex items-center gap-4 px-4 py-3">
                    <Skeleton className="h-4 w-40" />
                    <Skeleton className="h-2 flex-1" />
                    <Skeleton className="h-4 w-24" />
                  </div>
                ))}
              </div>
            ) : projects.length === 0 ? (
              <div className="px-4 py-6 text-center text-12 text-tertiary">
                {t("portfolio.empty")}
              </div>
            ) : (
              <div className="divide-y divide-subtle">
                {projects.map((p) => {
                  const pct = getCompletionPct(p);
                  return (
                    <div
                      key={p.id}
                      className="flex flex-wrap items-center gap-3 px-4 py-2.5 transition-colors hover:bg-layer-transparent-hover"
                    >
                      <div className="flex min-w-[160px] flex-1 items-center gap-2">
                        <span className="inline-flex shrink-0 rounded bg-layer-2 px-1.5 py-0.5 font-code text-10 font-medium text-secondary">
                          {p.identifier}
                        </span>
                        <span className="truncate text-13 font-medium text-primary">{p.name}</span>
                        {p.is_private && (
                          <Lock className="h-3 w-3 shrink-0 text-warning-primary" aria-hidden="true" />
                        )}
                        {p.overdue_issues > 0 && (
                          <Badge variant="danger" size="sm">
                            {t("portfolio.overdueBadge", { count: p.overdue_issues })}
                          </Badge>
                        )}
                      </div>

                      <div className="flex w-full sm:w-44 items-center gap-2">
                        <div
                          className="h-1.5 flex-1 overflow-hidden rounded-full bg-layer-2"
                          role="progressbar"
                          aria-valuenow={pct}
                          aria-valuemin={0}
                          aria-valuemax={100}
                          aria-label={`${p.name} ${t("portfolio.progress")}`}
                        >
                          <div
                            className="h-full rounded-full bg-accent-primary transition-all"
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                        <span className="w-9 text-right text-11 text-tertiary tabular-nums">
                          {pct}%
                        </span>
                      </div>

                      <div className="flex items-center gap-3 text-11 text-secondary tabular-nums">
                        <span>
                          {t("portfolio.open")} <strong className="font-semibold text-primary">{p.open_issues}</strong>
                        </span>
                        <span>
                          {t("portfolio.completed")} <strong className="font-semibold text-primary">{p.completed_issues}</strong>
                        </span>
                      </div>

                      <div className="flex items-center gap-1 shrink-0">
                        <Link
                          to={`/w/${wsId}/projects/${p.id}/issues`}
                          className="rounded px-2 py-1 text-11 font-medium text-secondary hover:bg-layer-transparent-active hover:text-primary transition-colors"
                        >
                          {t("portfolio.issuesLink")}
                        </Link>
                        <Link
                          to={`/w/${wsId}/projects/${p.id}/insights`}
                          className="rounded px-2 py-1 text-11 font-medium text-accent-primary hover:bg-accent-subtle transition-colors"
                        >
                          {t("portfolio.insightsLink")}
                        </Link>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </>
      )}
    </section>
  );
}
