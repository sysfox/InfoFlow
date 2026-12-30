import { useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { CheckSquare, Search } from "lucide-react";
import type { IssuePriority, Project, StateGroup } from "../../types/api";
import { api } from "../../api/client";
import { formatDateShort } from "../../i18n/format";
import { Badge, Button, EmptyState, Input, SkeletonRow, cn } from "../../components/ui";
import { PriorityIcon, StateGroupIcon, isDateOverdue } from "../issues/issueMeta";
import { fetchMyIssues, myIssuesKeys, useMyIssuesT } from "./api";
import { SavedViewsBar } from "./SavedViewsBar";
import type { MyIssuesQueryParams, MyIssuesScope, SavedView } from "./types";

const SCOPES: MyIssuesScope[] = ["assigned", "created", "subscribed", "all"];
const STATE_GROUPS: StateGroup[] = ["backlog", "unstarted", "started", "completed", "cancelled"];
const PRIORITIES: IssuePriority[] = ["urgent", "high", "medium", "low", "none"];

export function MyIssuesPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const navigate = useNavigate();
  const t = useMyIssuesT();
  const { t: tCommon } = useTranslation("common");

  const [scope, setScope] = useState<MyIssuesScope>("assigned");
  const [search, setSearch] = useState("");
  const [stateGroup, setStateGroup] = useState<"" | StateGroup>("");
  const [priority, setPriority] = useState<"" | IssuePriority>("");
  const [projectId, setProjectId] = useState("");
  const [overdueOnly, setOverdueOnly] = useState(false);
  const [activeViewId, setActiveViewId] = useState<string | null>(null);

  const projectsQuery = useQuery({
    queryKey: ["projects", wsId],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${wsId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(wsId),
  });

  const dueBefore = useMemo(() => {
    if (!overdueOnly) return undefined;
    return new Date().toISOString().slice(0, 10);
  }, [overdueOnly]);

  const queryParams = useMemo<MyIssuesQueryParams>(
    () => ({
      scope,
      state_group: stateGroup || undefined,
      priority: priority || undefined,
      project_id: projectId || undefined,
      due_before: dueBefore,
      search: search.trim() || undefined,
      limit: 200,
    }),
    [scope, stateGroup, priority, projectId, dueBefore, search]
  );

  const issuesQuery = useQuery({
    queryKey: myIssuesKeys.list(wsId ?? "", queryParams),
    queryFn: () => fetchMyIssues(wsId!, queryParams),
    enabled: Boolean(wsId),
  });

  const currentFilters = useMemo<Record<string, unknown>>(
    () => ({
      scope,
      state_group: stateGroup || undefined,
      priority: priority || undefined,
      project_id: projectId || undefined,
      overdue: overdueOnly || undefined,
      search: search.trim() || undefined,
    }),
    [scope, stateGroup, priority, projectId, overdueOnly, search]
  );

  const handleSelectView = (view: SavedView | null) => {
    if (!view) {
      setActiveViewId(null);
      return;
    }
    setActiveViewId(view.id);
    const f = view.filters ?? {};
    if (typeof f.scope === "string" && SCOPES.includes(f.scope as MyIssuesScope)) {
      setScope(f.scope as MyIssuesScope);
    }
    setStateGroup(typeof f.state_group === "string" ? (f.state_group as StateGroup) : "");
    setPriority(typeof f.priority === "string" ? (f.priority as IssuePriority) : "");
    setProjectId(typeof f.project_id === "string" ? f.project_id : "");
    setOverdueOnly(Boolean(f.overdue));
    setSearch(typeof f.search === "string" ? f.search : "");
  };

  if (!wsId) return null;

  const issues = issuesQuery.data ?? [];
  const projects = projectsQuery.data ?? [];

  return (
    <div className="mx-auto flex h-full w-full max-w-6xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <CheckSquare className="h-5 w-5 text-icon-secondary" />
          <h1 className="text-18 font-semibold text-primary">{t("title")}</h1>
        </div>
        <SavedViewsBar
          workspaceId={wsId}
          activeViewId={activeViewId}
          currentFilters={currentFilters}
          onSelectView={handleSelectView}
        />
      </div>

      <div className="flex flex-wrap items-center gap-1 border-b border-subtle pb-2.5" role="tablist">
        {SCOPES.map((s) => {
          const active = scope === s;
          return (
            <button
              key={s}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => {
                setScope(s);
                setActiveViewId(null);
              }}
              className={cn(
                "rounded-md px-2.5 py-1 text-12 font-medium transition-colors",
                active
                  ? "bg-accent-subtle text-accent-primary"
                  : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
              )}
            >
              {t(`scopes.${s}`)}
            </button>
          );
        })}
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="w-full sm:w-64">
          <Input
            leftIcon={<Search className="h-3.5 w-3.5" />}
            placeholder={t("filters.searchPlaceholder")}
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setActiveViewId(null);
            }}
          />
        </div>

        <select
          aria-label={t("filters.allProjects")}
          value={projectId}
          onChange={(e) => {
            setProjectId(e.target.value);
            setActiveViewId(null);
          }}
          className="h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("filters.allProjects")}</option>
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>

        <select
          aria-label={t("filters.allStates")}
          value={stateGroup}
          onChange={(e) => {
            setStateGroup(e.target.value as "" | StateGroup);
            setActiveViewId(null);
          }}
          className="h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("filters.allStates")}</option>
          {STATE_GROUPS.map((sg) => (
            <option key={sg} value={sg}>
              {tCommon(`stateGroups.${sg}.label`)}
            </option>
          ))}
        </select>

        <select
          aria-label={t("filters.allPriorities")}
          value={priority}
          onChange={(e) => {
            setPriority(e.target.value as "" | IssuePriority);
            setActiveViewId(null);
          }}
          className="h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("filters.allPriorities")}</option>
          {PRIORITIES.map((p) => (
            <option key={p} value={p}>
              {tCommon(`priorities.${p}`)}
            </option>
          ))}
        </select>

        <Button
          variant={overdueOnly ? "secondary" : "ghost"}
          size="sm"
          onClick={() => {
            setOverdueOnly((prev) => !prev);
            setActiveViewId(null);
          }}
          className={cn(overdueOnly && "border-danger-subtle bg-danger-subtle text-danger-primary")}
        >
          {t("filters.overdueOnly")}
        </Button>
      </div>

      {issuesQuery.isLoading ? (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          <SkeletonRow />
          <SkeletonRow />
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : issuesQuery.isError ? (
        <EmptyState
          icon={<CheckSquare className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void issuesQuery.refetch()}>
              {tCommon("actions.retry")}
            </Button>
          }
        />
      ) : issues.length === 0 ? (
        <EmptyState icon={<CheckSquare className="h-5 w-5" />} title={t("empty")} />
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          {issues.map((issue) => {
            const overdue = isDateOverdue(issue.due_date, issue.state?.state_group);
            return (
              <button
                key={issue.id}
                type="button"
                onClick={() => navigate(`/w/${wsId}/projects/${issue.project_id}/issues?issue=${issue.id}`)}
                className="flex w-full items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-layer-transparent-hover"
              >
                <StateGroupIcon group={issue.state?.state_group} color={issue.state?.color} />
                <span className="w-20 shrink-0 font-mono text-12 text-tertiary">
                  {issue.identifier}
                </span>
                <span className="min-w-0 flex-1 truncate text-13 font-medium text-primary">
                  {issue.title}
                </span>
                {issue.project_name && (
                  <Badge variant="neutral" size="sm" className="hidden sm:inline-flex">
                    {issue.project_name}
                  </Badge>
                )}
                <PriorityIcon priority={issue.priority} />
                {issue.due_date && (
                  <span
                    className={cn(
                      "w-20 shrink-0 text-right text-11 tabular-nums",
                      overdue ? "text-danger-primary font-medium" : "text-tertiary"
                    )}
                  >
                    {formatDateShort(issue.due_date)}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
