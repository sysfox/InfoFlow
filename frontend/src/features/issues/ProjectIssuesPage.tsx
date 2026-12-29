import { useCallback, useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Columns3,
  Filter,
  List,
  Plus,
  Search,
  Table2,
  X,
} from "lucide-react";
import { ApiError } from "../../api/client";
import type { ListResponse } from "../../types/api";
import { Badge, Button, EmptyState, Spinner, cn } from "../../components/ui";
import {
  createIssue,
  fetchIssues,
  fetchProjectCycles,
  fetchProjectDetail,
  fetchProjectModules,
  fetchWorkspaceMembers,
  moveIssue,
  updateIssue,
} from "./api";
import { CreateIssueModal } from "./CreateIssueModal";
import { IssueDetailDrawer } from "./IssueDetailDrawer";
import { KanbanView } from "./KanbanView";
import { ListView } from "./ListView";
import { TableView } from "./TableView";
import {
  PRIORITY_OPTIONS,
  getPriorityMeta,
  normalizeMembers,
  sortStatesByPosition,
} from "./issueMeta";
import {
  issueQueryKeys,
  type CreateIssuePayload,
  type IssueFilters,
  type IssueItem,
  type IssuePriority,
  type IssueViewMode,
  type MoveIssuePayload,
  type UpdateIssuePayload,
} from "./types";

const VIEW_STORAGE_PREFIX = "infoflow-issues-view:";

function readStoredView(projId?: string): IssueViewMode {
  if (!projId) return "board";
  try {
    const val = localStorage.getItem(`${VIEW_STORAGE_PREFIX}${projId}`);
    if (val === "board" || val === "list" || val === "table") return val;
  } catch {
    // ignore storage errors
  }
  return "board";
}

function storeView(projId: string, view: IssueViewMode) {
  try {
    localStorage.setItem(`${VIEW_STORAGE_PREFIX}${projId}`, view);
  } catch {
    // ignore storage errors
  }
}

/**
 * Computes a provisional lexicographic position strictly between `afterPos` and `beforePos`
 * for instant optimistic Kanban rendering before the server returns the canonical position.
 */
function computeOptimisticPosition(afterPos: string, beforePos: string): string {
  const ALPHABET = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
  const BASE = ALPHABET.length;
  const MID = Math.floor(BASE / 2);
  const idxOf = (ch?: string) => (ch ? Math.max(0, ALPHABET.indexOf(ch)) : 0);

  if (!afterPos && !beforePos) return ALPHABET[MID];
  if (!afterPos) {
    for (let i = 0; i < beforePos.length; i++) {
      const d = idxOf(beforePos[i]);
      if (d === 0) continue;
      if (d === 1) return beforePos.slice(0, i) + "0" + ALPHABET[MID];
      return beforePos.slice(0, i) + ALPHABET[d - 1];
    }
    return "0";
  }
  if (!beforePos) {
    for (let i = 0; i < afterPos.length; i++) {
      const d = idxOf(afterPos[i]);
      if (d < BASE - 1) return afterPos.slice(0, i) + ALPHABET[d + 1];
    }
    return afterPos + ALPHABET[MID];
  }
  if (afterPos >= beforePos) return afterPos + ALPHABET[MID];

  let out = "";
  let nextUnbounded = false;
  for (let i = 0; i < 64; i++) {
    const p = i < afterPos.length ? idxOf(afterPos[i]) : 0;
    const n = !nextUnbounded && i < beforePos.length ? idxOf(beforePos[i]) : BASE;
    if (p === n) {
      if (!nextUnbounded && i >= afterPos.length && i >= beforePos.length) {
        return afterPos + ALPHABET[MID];
      }
      out += ALPHABET[p];
      continue;
    }
    if (n - p === 1) {
      out += ALPHABET[p];
      nextUnbounded = true;
      continue;
    }
    return out + ALPHABET[p + Math.floor((n - p) / 2)];
  }
  return afterPos + ALPHABET[MID];
}

export function ProjectIssuesPage() {
  const { t } = useTranslation(["issues", "common"]);
  const { wsId = "", projId = "" } = useParams<{ wsId: string; projId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();

  const selectedIssueId = searchParams.get("issue");
  const viewParam = searchParams.get("view") as IssueViewMode | null;

  const [viewMode, setViewMode] = useState<IssueViewMode>(() => {
    if (viewParam === "board" || viewParam === "list" || viewParam === "table") {
      return viewParam;
    }
    return readStoredView(projId);
  });

  useEffect(() => {
    if (viewParam === "board" || viewParam === "list" || viewParam === "table") {
      setViewMode(viewParam);
    } else if (projId) {
      setViewMode(readStoredView(projId));
    }
  }, [projId, viewParam]);

  const handleViewChange = (next: IssueViewMode) => {
    setViewMode(next);
    if (projId) storeView(projId, next);
    setSearchParams(
      (prev) => {
        const updated = new URLSearchParams(prev);
        updated.set("view", next);
        return updated;
      },
      { replace: true }
    );
  };

  // Search & Filter state
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [stateFilter, setStateFilter] = useState("");
  const [priorityFilter, setPriorityFilter] = useState<IssuePriority | "">("");
  const [assigneeFilter, setAssigneeFilter] = useState("");
  const [labelFilter, setLabelFilter] = useState("");
  const [cycleFilter, setCycleFilter] = useState("");
  const [moduleFilter, setModuleFilter] = useState("");
  const [filtersOpen, setFiltersOpen] = useState(false);

  // Create Modal state
  const [createModalOpen, setCreateModalOpen] = useState(false);
  const [createDefaultStateId, setCreateDefaultStateId] = useState<string | null>(null);
  const [createParent, setCreateParent] = useState<{ id: string; identifier: string } | null>(null);

  // Inline transient feedback toast
  const [toast, setToast] = useState<{ kind: "error" | "success"; message: string } | null>(null);
  const showToast = useCallback((kind: "error" | "success", message: string) => {
    setToast({ kind, message });
    setTimeout(() => {
      setToast((prev) => (prev?.message === message ? null : prev));
    }, 3200);
  }, []);

  // Debounce search input
  useEffect(() => {
    const timer = setTimeout(() => setDebouncedSearch(searchInput.trim()), 240);
    return () => clearTimeout(timer);
  }, [searchInput]);

  // Reset filters when switching project
  useEffect(() => {
    setSearchInput("");
    setDebouncedSearch("");
    setStateFilter("");
    setPriorityFilter("");
    setAssigneeFilter("");
    setLabelFilter("");
    setCycleFilter("");
    setModuleFilter("");
  }, [wsId, projId]);

  const filters = useMemo<IssueFilters>(
    () => ({
      q: debouncedSearch || undefined,
      state_id: stateFilter || undefined,
      priority: priorityFilter || undefined,
      assignee_id: assigneeFilter || undefined,
      label_id: labelFilter || undefined,
      cycle_id: cycleFilter || undefined,
      module_id: moduleFilter || undefined,
    }),
    [
      debouncedSearch,
      stateFilter,
      priorityFilter,
      assigneeFilter,
      labelFilter,
      cycleFilter,
      moduleFilter,
    ]
  );

  const activeFilterCount = useMemo(() => {
    let count = 0;
    if (debouncedSearch) count++;
    if (stateFilter) count++;
    if (priorityFilter) count++;
    if (assigneeFilter) count++;
    if (labelFilter) count++;
    if (cycleFilter) count++;
    if (moduleFilter) count++;
    return count;
  }, [
    debouncedSearch,
    stateFilter,
    priorityFilter,
    assigneeFilter,
    labelFilter,
    cycleFilter,
    moduleFilter,
  ]);

  const clearAllFilters = () => {
    setSearchInput("");
    setDebouncedSearch("");
    setStateFilter("");
    setPriorityFilter("");
    setAssigneeFilter("");
    setLabelFilter("");
    setCycleFilter("");
    setModuleFilter("");
  };

  // Queries aligned with useRealtime.ts keys
  const projectQuery = useQuery({
    queryKey: issueQueryKeys.project(wsId, projId),
    queryFn: () => fetchProjectDetail(wsId, projId),
    enabled: Boolean(wsId && projId),
  });

  const membersQuery = useQuery({
    queryKey: issueQueryKeys.workspaceMembers(wsId),
    queryFn: () => fetchWorkspaceMembers(wsId),
    enabled: Boolean(wsId),
  });

  const cyclesQuery = useQuery({
    queryKey: issueQueryKeys.cycles(wsId, projId),
    queryFn: () => fetchProjectCycles(wsId, projId),
    enabled: Boolean(wsId && projId),
  });

  const modulesQuery = useQuery({
    queryKey: issueQueryKeys.modules(wsId, projId),
    queryFn: () => fetchProjectModules(wsId, projId),
    enabled: Boolean(wsId && projId),
  });

  const issuesQuery = useQuery({
    queryKey: issueQueryKeys.issuesList(wsId, projId, filters),
    queryFn: () => fetchIssues(wsId, projId, filters),
    enabled: Boolean(wsId && projId),
    placeholderData: (prev) => prev,
  });

  const project = projectQuery.data;
  const states = useMemo(() => sortStatesByPosition(project?.states ?? []), [project?.states]);
  const labels = project?.labels ?? [];
  const members = useMemo(() => normalizeMembers(membersQuery.data ?? []), [membersQuery.data]);
  const cycles = cyclesQuery.data ?? [];
  const modules = modulesQuery.data ?? [];
  const canWrite = Boolean(project?.access?.can_write);
  const canAdmin = Boolean(project?.access?.can_admin);
  const issues = issuesQuery.data?.data ?? [];
  const totalIssues = issuesQuery.data?.meta?.total ?? issues.length;

  const stateMap = useMemo(() => new Map(states.map((s) => [s.id, s])), [states]);
  const labelMap = useMemo(() => new Map(labels.map((l) => [l.id, l])), [labels]);
  const memberMap = useMemo(() => new Map(members.map((m) => [m.user_id, m])), [members]);
  const cycleMap = useMemo(() => new Map(cycles.map((c) => [c.id, c])), [cycles]);
  const moduleMap = useMemo(() => new Map(modules.map((m) => [m.id, m])), [modules]);

  // URL drawer helpers
  const openIssueDrawer = useCallback(
    (issueId: string) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.set("issue", issueId);
        return next;
      });
    },
    [setSearchParams]
  );

  const closeIssueDrawer = useCallback(() => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.delete("issue");
      return next;
    });
  }, [setSearchParams]);

  // Create issue handler
  const handleCreateIssue = async (payload: CreateIssuePayload) => {
    const created = await createIssue(wsId, projId, payload);
    void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
    void queryClient.invalidateQueries({ queryKey: issueQueryKeys.project(wsId, projId) });
    if (payload.parent_id) {
      void queryClient.invalidateQueries({
        queryKey: issueQueryKeys.issueDetail(wsId, payload.parent_id),
      });
    }
    if (payload.cycle_id) {
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.cycles(wsId, projId) });
    }
    if (payload.module_id) {
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.modules(wsId, projId) });
    }
    showToast("success", t("issues:page.createdToast", { identifier: created.identifier }));
  };

  // Optimistic move mutation for Kanban drag-and-drop
  const moveMutation = useMutation({
    mutationFn: ({ issueId, payload }: { issueId: string; payload: MoveIssuePayload }) =>
      moveIssue(wsId, projId, issueId, payload),
    onMutate: async ({ issueId, payload }) => {
      const listKey = issueQueryKeys.issuesList(wsId, projId, filters);
      await queryClient.cancelQueries({ queryKey: listKey });

      const previous = queryClient.getQueryData<ListResponse<IssueItem>>(listKey);

      if (previous) {
        const afterIssue = payload.after_issue_id
          ? previous.data.find((i) => i.id === payload.after_issue_id)
          : undefined;
        const beforeIssue = payload.before_issue_id
          ? previous.data.find((i) => i.id === payload.before_issue_id)
          : undefined;
        const optimisticPos = computeOptimisticPosition(
          afterIssue?.position ?? "",
          beforeIssue?.position ?? ""
        );
        const targetState = stateMap.get(payload.state_id);

        queryClient.setQueryData<ListResponse<IssueItem>>(listKey, {
          ...previous,
          data: previous.data.map((item) =>
            item.id === issueId
              ? {
                  ...item,
                  state_id: payload.state_id,
                  position: optimisticPos,
                  state: targetState
                    ? {
                        id: targetState.id,
                        name: targetState.name,
                        color: targetState.color,
                        state_group: targetState.state_group,
                      }
                    : item.state,
                }
              : item
          ),
        });
      }

      return { previous, listKey };
    },
    onError: (err, _vars, ctx) => {
      if (ctx?.previous) {
        queryClient.setQueryData(ctx.listKey, ctx.previous);
      }
      showToast("error", err instanceof ApiError ? err.message : t("issues:page.moveFailed"));
    },
    onSuccess: (result, { issueId }) => {
      const listKey = issueQueryKeys.issuesList(wsId, projId, filters);
      queryClient.setQueryData<ListResponse<IssueItem>>(listKey, (current) => {
        if (!current) return current;
        return {
          ...current,
          data: current.data.map((item) =>
            item.id === issueId
              ? { ...item, state_id: result.state_id, position: result.position }
              : item
          ),
        };
      });
    },
    onSettled: (_data, _err, { issueId }) => {
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueDetail(wsId, issueId) });
      void queryClient.invalidateQueries({
        queryKey: issueQueryKeys.issueActivities(wsId, issueId),
      });
    },
  });

  // Quick update mutation for Table view inline selects
  const quickUpdateMutation = useMutation({
    mutationFn: ({ issueId, payload }: { issueId: string; payload: UpdateIssuePayload }) =>
      updateIssue(wsId, projId, issueId, payload),
    onSuccess: (updated) => {
      const listKey = issueQueryKeys.issuesList(wsId, projId, filters);
      queryClient.setQueryData<ListResponse<IssueItem>>(listKey, (current) => {
        if (!current) return current;
        return {
          ...current,
          data: current.data.map((item) => (item.id === updated.id ? { ...item, ...updated } : item)),
        };
      });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.cycles(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.modules(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueDetail(wsId, updated.id) });
      void queryClient.invalidateQueries({
        queryKey: issueQueryKeys.issueActivities(wsId, updated.id),
      });
    },
    onError: (err) => {
      showToast("error", err instanceof ApiError ? err.message : t("issues:page.updateFailed"));
    },
  });

  const openCreateModal = (defaultStateId?: string | null) => {
    setCreateParent(null);
    setCreateDefaultStateId(defaultStateId ?? null);
    setCreateModalOpen(true);
  };

  const openCreateSubIssueModal = (parentId: string, parentIdentifier: string) => {
    setCreateParent({ id: parentId, identifier: parentIdentifier });
    setCreateDefaultStateId(null);
    setCreateModalOpen(true);
  };

  // Loading & error states for project metadata
  if (projectQuery.isLoading) {
    return (
      <div className="flex h-full w-full items-center justify-center bg-canvas">
        <Spinner size="lg" />
      </div>
    );
  }

  if (projectQuery.isError || !project) {
    return (
      <div className="flex h-full w-full items-center justify-center bg-canvas p-6">
        <EmptyState
          title={t("issues:page.projectNotFound")}
          description={
            projectQuery.error instanceof ApiError
              ? projectQuery.error.message
              : t("issues:page.projectLoadFailed")
          }
        />
      </div>
    );
  }

  const activeChips: Array<{ key: string; label: string; onRemove: () => void }> = [];
  if (stateFilter) {
    activeChips.push({
      key: "state",
      label: t("issues:page.chipState", {
        value: stateMap.get(stateFilter)?.name ?? t("issues:page.selectedFallback"),
      }),
      onRemove: () => setStateFilter(""),
    });
  }
  if (priorityFilter) {
    activeChips.push({
      key: "priority",
      label: t("issues:page.chipPriority", {
        value: t(getPriorityMeta(priorityFilter).labelKey),
      }),
      onRemove: () => setPriorityFilter(""),
    });
  }
  if (assigneeFilter) {
    activeChips.push({
      key: "assignee",
      label: t("issues:page.chipAssignee", {
        value:
          assigneeFilter === "unassigned"
            ? t("issues:page.unassigned")
            : memberMap.get(assigneeFilter)?.name ?? t("issues:page.selectedFallback"),
      }),
      onRemove: () => setAssigneeFilter(""),
    });
  }
  if (labelFilter) {
    activeChips.push({
      key: "label",
      label: t("issues:page.chipLabel", {
        value: labelMap.get(labelFilter)?.name ?? t("issues:page.selectedFallback"),
      }),
      onRemove: () => setLabelFilter(""),
    });
  }
  if (cycleFilter) {
    activeChips.push({
      key: "cycle",
      label: t("issues:page.chipCycle", {
        value: cycleMap.get(cycleFilter)?.name ?? t("issues:page.selectedFallback"),
      }),
      onRemove: () => setCycleFilter(""),
    });
  }
  if (moduleFilter) {
    activeChips.push({
      key: "module",
      label: t("issues:page.chipModule", {
        value: moduleMap.get(moduleFilter)?.name ?? t("issues:page.selectedFallback"),
      }),
      onRemove: () => setModuleFilter(""),
    });
  }

  return (
    <div className="flex h-full min-h-0 w-full flex-col bg-canvas">
      {/* Compact Plane-style Header Toolbar */}
      <header className="shrink-0 border-b border-subtle bg-surface-1 px-4 py-2.5 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          {/* Left: Project Identity */}
          <div className="flex items-center gap-2 min-w-0">
            <span className="inline-flex h-6 items-center rounded-md bg-layer-2 border border-subtle px-2 font-mono text-11 font-semibold text-primary shrink-0">
              {project.identifier}
            </span>
            <h1 className="text-15 font-semibold text-primary truncate">{project.name}</h1>
            <span className="inline-flex h-5 items-center rounded-full bg-layer-1 border border-subtle px-2 text-11 font-medium text-tertiary tabular-nums shrink-0">
              {totalIssues > issues.length ? `${issues.length} / ${totalIssues}` : totalIssues}
            </span>
            {totalIssues > issues.length && (
              <span className="hidden sm:inline text-11 text-warning-primary shrink-0">
                {t("issues:page.showingPartial", { shown: issues.length, total: totalIssues })}
              </span>
            )}
            {!canWrite && (
              <Badge variant="neutral" size="sm">
                {t("issues:page.readOnly")}
              </Badge>
            )}
          </div>

          {/* Right: Search, View Switcher, Filters Toggle, Create Button */}
          <div className="flex flex-wrap items-center gap-2">
            {/* Search Box */}
            <div className="relative flex items-center">
              <Search className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-icon-tertiary" />
              <input
                type="search"
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t("issues:page.searchPlaceholder")}
                aria-label={t("issues:page.searchAria")}
                className="h-7 w-[170px] sm:w-[210px] rounded-md border border-subtle bg-layer-1 pl-8 pr-7 text-12 text-primary placeholder:text-placeholder outline-none transition-colors focus:bg-surface-1 focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              />
              {searchInput && (
                <button
                  type="button"
                  onClick={() => {
                    setSearchInput("");
                    setDebouncedSearch("");
                  }}
                  aria-label={t("issues:page.clearSearch")}
                  className="absolute right-1.5 rounded p-0.5 text-icon-tertiary hover:text-icon-primary"
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>

            {/* Filter Panel Toggle */}
            <Button
              variant={filtersOpen || activeFilterCount > 0 ? "secondary" : "outline"}
              size="sm"
              onClick={() => setFiltersOpen((o) => !o)}
              className={cn(
                activeFilterCount > 0 && "border-accent-strong text-accent-primary bg-accent-subtle/50"
              )}
            >
              <Filter className="h-3.5 w-3.5" />
              <span>{t("issues:page.filters")}</span>
              {activeFilterCount > 0 && (
                <span className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-accent-primary px-1 text-[10px] font-semibold text-on-color tabular-nums">
                  {activeFilterCount}
                </span>
              )}
            </Button>

            {/* View Switcher */}
            <div
              role="group"
              aria-label={t("issues:page.viewModeAria")}
              className="inline-flex items-center rounded-md border border-subtle bg-layer-1 p-0.5"
            >
              {(
                [
                  { id: "board", label: t("issues:page.views.board"), icon: Columns3 },
                  { id: "list", label: t("issues:page.views.list"), icon: List },
                  { id: "table", label: t("issues:page.views.table"), icon: Table2 },
                ] as const
              ).map(({ id, label, icon: Icon }) => {
                const active = viewMode === id;
                return (
                  <button
                    key={id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => handleViewChange(id)}
                    className={cn(
                      "inline-flex h-6 items-center gap-1.5 rounded-[5px] px-2 text-12 font-medium transition-colors",
                      active
                        ? "bg-surface-1 text-primary shadow-raised-100"
                        : "text-tertiary hover:text-primary"
                    )}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    <span className="hidden md:inline">{label}</span>
                  </button>
                );
              })}
            </div>

            {/* Primary Create CTA (hidden for read-only guests/viewers) */}
            {canWrite && (
              <Button variant="primary" size="sm" onClick={() => openCreateModal(null)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("issues:page.newIssue")}</span>
              </Button>
            )}
          </div>
        </div>

        {/* Filter Controls Row */}
        {filtersOpen && (
          <div className="flex flex-wrap items-center gap-2 pt-1 border-t border-subtle/70">
            <select
              aria-label={t("issues:page.filterByState")}
              value={stateFilter}
              onChange={(e) => setStateFilter(e.target.value)}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
            >
              <option value="">{t("issues:page.allStates")}</option>
              {states.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>

            <select
              aria-label={t("issues:page.filterByPriority")}
              value={priorityFilter}
              onChange={(e) => setPriorityFilter(e.target.value as IssuePriority | "")}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
            >
              <option value="">{t("issues:page.allPriorities")}</option>
              {PRIORITY_OPTIONS.map((p) => (
                <option key={p.value} value={p.value}>
                  {t(p.labelKey)}
                </option>
              ))}
            </select>

            <select
              aria-label={t("issues:page.filterByAssignee")}
              value={assigneeFilter}
              onChange={(e) => setAssigneeFilter(e.target.value)}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
            >
              <option value="">{t("issues:page.allAssignees")}</option>
              <option value="unassigned">{t("issues:page.unassigned")}</option>
              {members.map((m) => (
                <option key={m.user_id} value={m.user_id}>
                  {m.name}
                </option>
              ))}
            </select>

            <select
              aria-label={t("issues:page.filterByLabel")}
              value={labelFilter}
              onChange={(e) => setLabelFilter(e.target.value)}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
            >
              <option value="">{t("issues:page.allLabels")}</option>
              {labels.map((l) => (
                <option key={l.id} value={l.id}>
                  {l.name}
                </option>
              ))}
            </select>

            {cycles.length > 0 && (
              <select
                aria-label={t("issues:page.filterByCycle")}
                value={cycleFilter}
                onChange={(e) => setCycleFilter(e.target.value)}
                className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
              >
                <option value="">{t("issues:page.allCycles")}</option>
                {cycles.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
            )}

            {modules.length > 0 && (
              <select
                aria-label={t("issues:page.filterByModule")}
                value={moduleFilter}
                onChange={(e) => setModuleFilter(e.target.value)}
                className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
              >
                <option value="">{t("issues:page.allModules")}</option>
                {modules.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
              </select>
            )}

            {activeFilterCount > 0 && (
              <Button variant="ghost" size="xs" onClick={clearAllFilters}>
                {t("issues:page.clearFilters")}
              </Button>
            )}
          </div>
        )}

        {/* Active Filter Chips */}
        {activeChips.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            {activeChips.map((chip) => (
              <span
                key={chip.key}
                className="inline-flex h-5 items-center gap-1 rounded-full bg-accent-subtle border border-accent-subtle px-2 text-11 font-medium text-accent-primary"
              >
                <span>{chip.label}</span>
                <button
                  type="button"
                  onClick={chip.onRemove}
                  aria-label={t("issues:page.removeFilterAria", { label: chip.label })}
                  className="hover:opacity-75"
                >
                  <X className="h-3 w-3" />
                </button>
              </span>
            ))}
            <button
              type="button"
              onClick={clearAllFilters}
              className="text-11 font-medium text-tertiary hover:text-primary px-1"
            >
              {t("issues:page.clearAll")}
            </button>
          </div>
        )}
      </header>

      {/* Main Content Area */}
      <main className="relative flex-1 min-h-0 overflow-hidden">
        {issuesQuery.isLoading ? (
          <div className="flex h-full items-center justify-center">
            <Spinner size="lg" />
          </div>
        ) : issuesQuery.isError ? (
          <div className="flex h-full items-center justify-center p-6">
            <EmptyState
              title={t("issues:page.loadFailedTitle")}
              description={
                issuesQuery.error instanceof ApiError
                  ? issuesQuery.error.message
                  : t("issues:page.loadFailedDescription")
              }
              action={
                <Button variant="secondary" size="sm" onClick={() => void issuesQuery.refetch()}>
                  {t("issues:page.retry")}
                </Button>
              }
            />
          </div>
        ) : issues.length === 0 && activeFilterCount > 0 ? (
          <div className="flex h-full items-center justify-center p-6">
            <EmptyState
              title={t("issues:page.emptyFilteredTitle")}
              description={t("issues:page.emptyFilteredDescription")}
              action={
                <Button variant="secondary" size="sm" onClick={clearAllFilters}>
                  {t("issues:page.clearFilters")}
                </Button>
              }
            />
          </div>
        ) : viewMode === "board" ? (
          <KanbanView
            states={states}
            issues={issues}
            selectedIssueId={selectedIssueId}
            canWrite={canWrite}
            onSelectIssue={openIssueDrawer}
            onCreateIssueInState={(stateId) => openCreateModal(stateId)}
            onMoveIssue={(issueId, payload) => moveMutation.mutate({ issueId, payload })}
          />
        ) : viewMode === "list" ? (
          <ListView
            states={states}
            issues={issues}
            selectedIssueId={selectedIssueId}
            canWrite={canWrite}
            onSelectIssue={openIssueDrawer}
            onCreateIssueInState={(stateId) => openCreateModal(stateId)}
          />
        ) : (
          <TableView
            states={states}
            issues={issues}
            selectedIssueId={selectedIssueId}
            canWrite={canWrite}
            onSelectIssue={openIssueDrawer}
            onQuickUpdateIssue={(issueId, payload) =>
              quickUpdateMutation.mutate({ issueId, payload })
            }
          />
        )}

        {/* Lightweight Toast */}
        {toast && (
          <div
            role="status"
            aria-live="polite"
            className={cn(
              "fixed bottom-5 right-5 z-[60] rounded-lg border px-3.5 py-2 text-12 font-medium shadow-overlay-200 transition-all",
              toast.kind === "error"
                ? "bg-danger-subtle border-danger-strong text-danger-primary"
                : "bg-surface-1 border-subtle text-primary"
            )}
          >
            {toast.message}
          </div>
        )}
      </main>

      {/* Issue Detail Slide-Over Drawer (driven by ?issue= query param) */}
      <IssueDetailDrawer
        wsId={wsId}
        projId={projId}
        issueId={selectedIssueId}
        onClose={closeIssueDrawer}
        onSelectIssue={openIssueDrawer}
        states={states}
        labels={labels}
        members={members}
        cycles={cycles}
        modules={modules}
        canWrite={canWrite}
        canAdmin={canAdmin}
        onRequestCreateSubIssue={openCreateSubIssueModal}
      />

      {/* Create Issue / Sub-issue Modal */}
      {canWrite && (
        <CreateIssueModal
          open={createModalOpen}
          onClose={() => {
            setCreateModalOpen(false);
            setCreateParent(null);
            setCreateDefaultStateId(null);
          }}
          states={states}
          labels={labels}
          members={members}
          cycles={cycles}
          modules={modules}
          defaultStateId={createDefaultStateId}
          parentId={createParent?.id ?? null}
          parentIdentifier={createParent?.identifier ?? null}
          onSubmit={handleCreateIssue}
        />
      )}
    </div>
  );
}

export default ProjectIssuesPage;
