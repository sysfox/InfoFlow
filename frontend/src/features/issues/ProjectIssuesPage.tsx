import { useCallback, useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams, Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  Columns3,
  Filter,
  GanttChart,
  LayoutGrid,
  List,
  Plus,
  Search,
  Table2,
  X,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { localizeStateName } from "../../lib/plainText";
import type { ListResponse } from "../../types/api";
import {
  Badge,
  Button,
  EmptyState,
  PageSkeleton,
  Select,
  ShortcutsModal,
  Skeleton,
  SkeletonBoard,
  SkeletonRow,
  cn,
  isEditableEventTarget,
} from "../../components/ui";
import {
  createIssue,
  fetchIssues,
  fetchProjectCycles,
  fetchProjectDetail,
  fetchProjectModules,
  fetchWorkspaceMembers,
  moveIssue,
  updateIssue,
  uploadIssueAttachment,
} from "./api";
import { CreateIssueModal, type CreateIssueSubmitOptions } from "./CreateIssueModal";
import { BulkActionBar } from "./components";
import { IssueDetailDrawer } from "./IssueDetailDrawer";
import { KanbanView } from "./KanbanView";
import { ListView } from "./ListView";
import { TableView } from "./TableView";
import { CalendarView, GalleryView, TimelineView } from "./views";
import { SavedViewsBar, type SavedView } from "../my-issues";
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
    if (
      val === "board" ||
      val === "list" ||
      val === "table" ||
      val === "timeline" ||
      val === "calendar" ||
      val === "gallery"
    ) {
      return val;
    }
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
  const { t } = useTranslation(["issues", "common", "issueExt"]);
  const { t: tMyIssues } = useTranslation("myIssues");
  const { wsId = "", projId = "" } = useParams<{ wsId: string; projId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();

  const selectedIssueId = searchParams.get("issue");
  const viewParam = searchParams.get("view") as IssueViewMode | null;

  const isValidView = (v: string | null): v is IssueViewMode =>
    v === "board" ||
    v === "list" ||
    v === "table" ||
    v === "timeline" ||
    v === "calendar" ||
    v === "gallery";

  const [viewMode, setViewMode] = useState<IssueViewMode>(() => {
    if (isValidView(viewParam)) {
      return viewParam;
    }
    return readStoredView(projId);
  });

  useEffect(() => {
    if (isValidView(viewParam)) {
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
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [createDefaultStateId, setCreateDefaultStateId] = useState<string | null>(null);
  const [activeViewId, setActiveViewId] = useState<string | null>(null);
  const [bulkSelectedIds, setBulkSelectedIds] = useState<string[]>([]);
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
  const handleCreateIssue = async (
    payload: CreateIssuePayload,
    options?: CreateIssueSubmitOptions
  ) => {
    const created = await createIssue(wsId, projId, payload);
    const files = options?.attachments ?? [];
    let uploadFailed = false;
    for (const file of files) {
      try {
        await uploadIssueAttachment(wsId, projId, created.id, file);
      } catch {
        uploadFailed = true;
      }
    }
    if (options?.watch) {
      try {
        await api.post(
          `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${created.id}/watch`
        );
      } catch {
        // Non-fatal: issue is already created.
      }
    }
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
    if (uploadFailed) {
      showToast("error", t("issues:createModal.attachmentUploadPartialError"));
    } else {
      showToast("success", t("issues:page.createdToast", { identifier: created.identifier }));
    }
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

  const openCreateModal = useCallback((defaultStateId?: string | null) => {
    setCreateParent(null);
    setCreateDefaultStateId(defaultStateId ?? null);
    setCreateModalOpen(true);
  }, []);

  // Keyboard shortcuts: `?` help modal, `c` quick-create, `j`/`k` navigate issues.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (isEditableEventTarget(e.target)) return;

      if (e.key === "?") {
        e.preventDefault();
        setShortcutsOpen((prev) => !prev);
        return;
      }

      if (shortcutsOpen || createModalOpen) return;
      if (e.target instanceof HTMLElement && e.target.closest("[role='dialog']")) return;

      const key = e.key.toLowerCase();
      if (key === "c" && canWrite) {
        e.preventDefault();
        openCreateModal();
        return;
      }
      if ((key === "j" || key === "k") && issues.length > 0) {
        e.preventDefault();
        const curIdx = selectedIssueId
          ? issues.findIndex((item) => item.id === selectedIssueId)
          : -1;
        const nextIdx =
          key === "j"
            ? curIdx < 0
              ? 0
              : Math.min(issues.length - 1, curIdx + 1)
            : curIdx <= 0
              ? 0
              : curIdx - 1;
        const next = issues[nextIdx];
        if (next) openIssueDrawer(next.id);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [canWrite, createModalOpen, issues, openCreateModal, openIssueDrawer, selectedIssueId, shortcutsOpen]);

  const openCreateSubIssueModal = (parentId: string, parentIdentifier: string) => {
    setCreateParent({ id: parentId, identifier: parentIdentifier });
    setCreateDefaultStateId(null);
    setCreateModalOpen(true);
  };

  // Loading & error states for project metadata
  if (projectQuery.isLoading) {
    return (
      <div className="h-full w-full overflow-hidden bg-canvas">
        <PageSkeleton variant={viewMode === "board" ? "board" : "default"} />
      </div>
    );
  }

  if (projectQuery.isError || !project) {
    const isNotFound =
      projectQuery.error instanceof ApiError &&
      (projectQuery.error.status === 404 || /project not found/i.test(projectQuery.error.message));
    return (
      <div className="flex h-full w-full items-center justify-center bg-canvas p-6">
        <EmptyState
          title={t("issues:page.projectNotFound")}
          description={
            isNotFound
              ? t("issues:page.projectNotFound")
              : projectQuery.error instanceof ApiError
                ? projectQuery.error.message
                : t("issues:page.projectLoadFailed")
          }
          action={
            wsId ? (
              <Link to={`/w/${wsId}`}>
                <Button variant="secondary" size="sm">
                  {t("common:actions.backToOverview")}
                </Button>
              </Link>
            ) : undefined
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
        value: stateMap.get(stateFilter)
          ? localizeStateName(stateMap.get(stateFilter)!.name)
          : t("issues:page.selectedFallback"),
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
      {/* Compact Header Toolbar */}
      <header className="shrink-0 border-b border-subtle bg-surface-1 px-3 sm:px-4 py-2 space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
          {/* Row 1 on mobile (left side on sm+): View Identity + mobile CTA */}
          <div className="flex items-center justify-between gap-2 min-w-0 w-full sm:w-auto shrink-0">
            <div className="flex items-center gap-2 min-w-0 shrink-0">
              <h1 className="text-15 font-semibold text-primary whitespace-nowrap shrink-0">
                {t("common:nav.issues")}
              </h1>
              <span className="inline-flex h-5 items-center rounded-full bg-layer-1 border border-subtle px-2 text-11 font-medium text-tertiary tabular-nums shrink-0 whitespace-nowrap">
                {totalIssues > issues.length ? `${issues.length} / ${totalIssues}` : totalIssues}
              </span>
              {totalIssues > issues.length && (
                <span className="hidden xl:inline text-11 text-warning-primary whitespace-nowrap shrink-0">
                  {t("issues:page.showingPartial", { shown: issues.length, total: totalIssues })}
                </span>
              )}
              {!canWrite && (
                <Badge variant="neutral" size="sm" className="shrink-0 whitespace-nowrap">
                  {t("issues:page.readOnly")}
                </Badge>
              )}
            </div>

            {canWrite && (
              <Button
                variant="primary"
                size="sm"
                onClick={() => openCreateModal(null)}
                className="sm:hidden h-9 shrink-0 whitespace-nowrap"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t("issues:page.newIssue")}</span>
              </Button>
            )}
          </div>

          {/* Row 2 on mobile (right side on sm+): Search, Filters Toggle, View Switcher, Desktop CTA */}
          <div className="flex flex-wrap items-center justify-end gap-1.5 sm:gap-2 w-full sm:w-auto min-w-0 max-w-full ml-auto">
            {/* Search Box */}
            <div className="relative flex items-center flex-1 min-w-[140px] max-w-full sm:max-w-[260px] sm:w-[190px] lg:w-[210px] sm:flex-initial">
              <Search className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-icon-tertiary" />
              <input
                type="search"
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t("issues:page.searchPlaceholder")}
                aria-label={t("issues:page.searchAria")}
                className="h-9 sm:h-8 w-full rounded-md border border-subtle bg-layer-1 pl-8 pr-7 text-12 text-primary placeholder:text-placeholder outline-none transition-colors focus:bg-surface-1 focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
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
              aria-label={t("issues:page.filters")}
              className={cn(
                "h-9 sm:h-8 shrink-0 px-2.5",
                activeFilterCount > 0 && "border-accent-strong text-accent-primary bg-accent-subtle/50"
              )}
            >
              <Filter className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">{t("issues:page.filters")}</span>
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
              className="inline-flex h-9 sm:h-8 items-stretch rounded-md border border-subtle bg-layer-1 p-0 overflow-hidden shrink-0"
            >
              {(
                [
                  { id: "board", label: t("issues:page.views.board"), icon: Columns3 },
                  { id: "list", label: t("issues:page.views.list"), icon: List },
                  { id: "table", label: t("issues:page.views.table"), icon: Table2 },
                  { id: "timeline", label: tMyIssues("views.types.timeline"), icon: GanttChart },
                  { id: "calendar", label: tMyIssues("views.types.calendar"), icon: Calendar },
                  { id: "gallery", label: tMyIssues("views.types.gallery"), icon: LayoutGrid },
                ] as const
              ).map(({ id, label, icon: Icon }) => {
                const active = viewMode === id;
                return (
                  <button
                    key={id}
                    type="button"
                    aria-pressed={active}
                    aria-label={label}
                    title={label}
                    onClick={() => handleViewChange(id)}
                    className={cn(
                      "inline-flex h-full items-center gap-1.5 px-2 text-12 font-medium transition-colors whitespace-nowrap shrink-0",
                      active
                        ? "bg-surface-1 text-primary shadow-raised-100"
                        : "text-tertiary hover:text-primary"
                    )}
                  >
                    <Icon className="h-3.5 w-3.5 shrink-0" />
                    <span className="hidden xl:inline">{label}</span>
                  </button>
                );
              })}
            </div>

            {/* Primary Create CTA (sm+ inline; mobile lives in row 1) */}
            {canWrite && (
              <span className="hidden sm:inline-flex shrink-0">
                <Button
                  variant="primary"
                  size="sm"
                  className="h-8"
                  onClick={() => openCreateModal(null)}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t("issues:page.newIssue")}</span>
                </Button>
              </span>
            )}
          </div>
        </div>

        {/* Filter Controls Row */}
        {filtersOpen && (
          <div className="grid grid-cols-2 sm:flex sm:flex-wrap items-center gap-2 pt-1.5 border-t border-subtle/70">
            <Select
              aria-label={t("issues:page.filterByState")}
              value={stateFilter}
              onChange={(e) => setStateFilter(e.target.value)}
              className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
            >
              <option value="">{t("issues:page.allStates")}</option>
              {states.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>

            <Select
              aria-label={t("issues:page.filterByPriority")}
              value={priorityFilter}
              onChange={(e) => setPriorityFilter(e.target.value as IssuePriority | "")}
              className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
            >
              <option value="">{t("issues:page.allPriorities")}</option>
              {PRIORITY_OPTIONS.map((p) => (
                <option key={p.value} value={p.value}>
                  {t(p.labelKey)}
                </option>
              ))}
            </Select>

            <Select
              aria-label={t("issues:page.filterByAssignee")}
              value={assigneeFilter}
              onChange={(e) => setAssigneeFilter(e.target.value)}
              className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
            >
              <option value="">{t("issues:page.allAssignees")}</option>
              <option value="unassigned">{t("issues:page.unassigned")}</option>
              {members.map((m) => (
                <option key={m.user_id} value={m.user_id}>
                  {m.name}
                </option>
              ))}
            </Select>

            <Select
              aria-label={t("issues:page.filterByLabel")}
              value={labelFilter}
              onChange={(e) => setLabelFilter(e.target.value)}
              className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
            >
              <option value="">{t("issues:page.allLabels")}</option>
              {labels.map((l) => (
                <option key={l.id} value={l.id}>
                  {l.name}
                </option>
              ))}
            </Select>

            {cycles.length > 0 && (
              <Select
                aria-label={t("issues:page.filterByCycle")}
                value={cycleFilter}
                onChange={(e) => setCycleFilter(e.target.value)}
                className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
              >
                <option value="">{t("issues:page.allCycles")}</option>
                {cycles.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </Select>
            )}

            {modules.length > 0 && (
              <Select
                aria-label={t("issues:page.filterByModule")}
                value={moduleFilter}
                onChange={(e) => setModuleFilter(e.target.value)}
                className="h-8 sm:h-7 w-full sm:w-auto bg-layer-1 px-2"
              >
                <option value="">{t("issues:page.allModules")}</option>
                {modules.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
              </Select>
            )}

            {activeFilterCount > 0 && (
              <Button variant="ghost" size="sm" className="h-8 sm:h-7" onClick={clearAllFilters}>
                {t("issues:page.clearFilters")}
              </Button>
            )}
          </div>
        )}

        <div className="flex items-center justify-between gap-2 pt-1.5 border-t border-subtle/50">
          <div className="min-w-0 flex-1">
            <SavedViewsBar
              workspaceId={wsId}
              projectId={projId}
              activeViewId={activeViewId}
              defaultViewType={viewMode}
              currentFilters={{
                state_id: stateFilter || undefined,
                priority: priorityFilter || undefined,
                assignee_id: assigneeFilter || undefined,
                label_id: labelFilter || undefined,
                cycle_id: cycleFilter || undefined,
                module_id: moduleFilter || undefined,
                q: searchInput.trim() || undefined,
              }}
              onSelectView={(view: SavedView | null) => {
                if (!view) {
                  setActiveViewId(null);
                  return;
                }
                setActiveViewId(view.id);
                const f = view.filters ?? {};
                setStateFilter(typeof f.state_id === "string" ? f.state_id : "");
                setPriorityFilter(typeof f.priority === "string" ? (f.priority as IssuePriority) : "");
                setAssigneeFilter(typeof f.assignee_id === "string" ? f.assignee_id : "");
                setLabelFilter(typeof f.label_id === "string" ? f.label_id : "");
                setCycleFilter(typeof f.cycle_id === "string" ? f.cycle_id : "");
                setModuleFilter(typeof f.module_id === "string" ? f.module_id : "");
                setSearchInput(typeof f.q === "string" ? f.q : "");
                if (
                  view.view_type === "board" ||
                  view.view_type === "list" ||
                  view.view_type === "table" ||
                  view.view_type === "timeline" ||
                  view.view_type === "calendar" ||
                  view.view_type === "gallery"
                ) {
                  handleViewChange(view.view_type);
                }
              }}
            />
          </div>
          {canWrite && issues.length > 0 && (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 shrink-0"
              onClick={() =>
                setBulkSelectedIds((prev) =>
                  prev.length === issues.length ? [] : issues.slice(0, 200).map((i) => i.id)
                )
              }
            >
              {bulkSelectedIds.length > 0
                ? t("common:actions.clear")
                : t("issueExt:bulk.selectAll")}
            </Button>
          )}
        </div>

        {/* Active Filter Chips */}
        {activeChips.length > 0 && (
          <div className="if-scroll-fade-x flex items-center gap-1.5 overflow-x-auto scrollbar-none pr-6 sm:pr-0 sm:flex-wrap">
            {activeChips.map((chip) => (
              <span
                key={chip.key}
                className="inline-flex h-5 shrink-0 items-center gap-1 rounded-full bg-accent-subtle border border-accent-subtle px-2 text-11 font-medium text-accent-primary whitespace-nowrap"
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
              className="shrink-0 whitespace-nowrap text-11 font-medium text-tertiary hover:text-primary px-1"
            >
              {t("issues:page.clearAll")}
            </button>
          </div>
        )}
      </header>

      {/* Main Content Area */}
      <main className="relative flex-1 min-h-0 overflow-hidden">
        {issuesQuery.isLoading ? (
          viewMode === "board" ? (
            <div className="h-full overflow-hidden p-3 sm:p-4">
              <SkeletonBoard columns={4} cardsPerColumn={3} />
            </div>
          ) : viewMode === "list" ? (
            <div className="h-full overflow-y-auto p-3 sm:p-4 space-y-3">
              {Array.from({ length: 3 }).map((_, g) => (
                <div
                  key={g}
                  className="rounded-xl border border-subtle bg-surface-1 overflow-hidden shadow-raised-100"
                >
                  <div className="flex items-center gap-2 px-3 py-2.5 bg-layer-1 border-b border-subtle">
                    <Skeleton rounded="full" className="h-3.5 w-3.5" />
                    <Skeleton rounded="sm" className="h-3.5 w-24" />
                    <Skeleton rounded="full" className="h-5 w-6" />
                  </div>
                  {Array.from({ length: g === 0 ? 4 : 2 }).map((__, r) => (
                    <SkeletonRow key={r} columns={3} hasAvatar />
                  ))}
                </div>
              ))}
            </div>
          ) : (
            <div className="h-full overflow-hidden bg-surface-1">
              <div className="flex items-center gap-3 px-4 py-2.5 bg-layer-1 border-b border-subtle">
                <Skeleton rounded="sm" className="h-3 w-12" />
                <Skeleton rounded="sm" className="h-3 w-24" />
                <Skeleton rounded="sm" className="h-3 w-16 ml-auto hidden sm:block" />
              </div>
              {Array.from({ length: 8 }).map((_, i) => (
                <SkeletonRow key={i} columns={5} hasAvatar />
              ))}
            </div>
          )
        ) : issuesQuery.isError ? (
          <div className="flex h-full items-center justify-center p-6">
            <EmptyState
              title={t("issues:page.loadFailedTitle")}
              description={issuesQuery.error instanceof ApiError ? issuesQuery.error.message : undefined}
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
              action={
                <Button variant="secondary" size="sm" onClick={clearAllFilters}>
                  {t("issues:page.clearFilters")}
                </Button>
              }
            />
          </div>
        ) : (
          <div key={viewMode} className="if-tab-enter h-full min-h-0">
            {viewMode === "board" ? (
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
            ) : viewMode === "timeline" ? (
              <div className="h-full overflow-auto p-3 sm:p-4">
                <TimelineView
                  issues={issues}
                  states={states}
                  canWrite={canWrite}
                  onSelectIssue={(issue) => openIssueDrawer(issue.id)}
                  onUpdateDates={(issueId, patch) =>
                    quickUpdateMutation.mutate({ issueId, payload: patch })
                  }
                />
              </div>
            ) : viewMode === "calendar" ? (
              <div className="h-full overflow-auto p-3 sm:p-4">
                <CalendarView
                  issues={issues}
                  states={states}
                  canWrite={canWrite}
                  onSelectIssue={(issue) => openIssueDrawer(issue.id)}
                  onUpdateDueDate={(issueId, dueDate) =>
                    quickUpdateMutation.mutate({ issueId, payload: { due_date: dueDate } })
                  }
                />
              </div>
            ) : viewMode === "gallery" ? (
              <div className="h-full overflow-auto p-3 sm:p-4">
                <GalleryView
                  issues={issues}
                  states={states}
                  onSelectIssue={(issue) => openIssueDrawer(issue.id)}
                />
              </div>
            ) : (
              <TableView
                states={states}
                issues={issues}
                selectedIssueId={selectedIssueId}
                selectedIssueIds={bulkSelectedIds}
                canWrite={canWrite}
                onSelectIssue={openIssueDrawer}
                onToggleSelectIssue={(issueId) =>
                  setBulkSelectedIds((prev) =>
                    prev.includes(issueId)
                      ? prev.filter((id) => id !== issueId)
                      : [...prev, issueId]
                  )
                }
                onQuickUpdateIssue={(issueId, payload) =>
                  quickUpdateMutation.mutate({ issueId, payload })
                }
              />
            )}
          </div>
        )}

        {/* Lightweight Toast */}
        {toast && (
          <div
            role="status"
            aria-live="polite"
            className={cn(
              "if-toast-enter fixed bottom-[max(1.25rem,env(safe-area-inset-bottom))] right-4 sm:right-5 z-[60] rounded-lg border px-3.5 py-2 text-12 font-medium shadow-overlay-200",
              toast.kind === "error"
                ? "bg-danger-subtle border-danger-strong text-danger-primary"
                : "bg-surface-1 border-subtle text-primary"
            )}
          >
            {toast.message}
          </div>
        )}
      </main>

      {canWrite && (
        <BulkActionBar
          workspaceId={wsId}
          projectId={projId}
          selectedIssueIds={bulkSelectedIds}
          states={states}
          members={members}
          cycles={cycles}
          modules={modules}
          onClearSelection={() => setBulkSelectedIds([])}
          onSuccess={() => {
            void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
          }}
        />
      )}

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
      <ShortcutsModal open={shortcutsOpen} onClose={() => setShortcutsOpen(false)} />
    </div>
  );
}

export default ProjectIssuesPage;
