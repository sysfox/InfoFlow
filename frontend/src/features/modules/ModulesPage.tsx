import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  Calendar,
  ExternalLink,
  Layers,
  Pencil,
  Plus,
  Search,
  Trash2,
  User as UserIcon,
  X,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { formatDateRange } from "../../i18n/format";
import type { Issue, Module, ModuleStatus, Project, WorkspaceMember } from "../../types/api";
import {
  Avatar,
  Badge,
  Button,
  Drawer,
  EmptyState,
  Input,
  Modal,
  SkeletonCard,
  SkeletonRow,
  Spinner,
  cn,
} from "../../components/ui";

interface ModuleWithStats extends Module {
  started_issues?: number;
}

interface ProjectDetailResponse extends Project {
  access?: {
    workspace_role: string;
    project_role: string;
    is_private: boolean;
    can_read: boolean;
    can_write: boolean;
    can_admin: boolean;
    can_delete_project: boolean;
  };
}

type ModuleFilter = "all" | ModuleStatus;

const FILTER_TABS: { key: ModuleFilter; labelKey: `modules:filters.${ModuleFilter}` }[] = [
  { key: "all", labelKey: "modules:filters.all" },
  { key: "planned", labelKey: "modules:filters.planned" },
  { key: "in_progress", labelKey: "modules:filters.in_progress" },
  { key: "paused", labelKey: "modules:filters.paused" },
  { key: "completed", labelKey: "modules:filters.completed" },
  { key: "cancelled", labelKey: "modules:filters.cancelled" },
];

const STATUS_META: Record<
  ModuleStatus,
  { labelKey: `modules:status.${ModuleStatus}`; badge: "neutral" | "info" | "warning" | "success" | "danger"; dot: string }
> = {
  planned: { labelKey: "modules:status.planned", badge: "neutral", dot: "#94a3b8" },
  in_progress: { labelKey: "modules:status.in_progress", badge: "info", dot: "#3b82f6" },
  paused: { labelKey: "modules:status.paused", badge: "warning", dot: "#f59e0b" },
  completed: { labelKey: "modules:status.completed", badge: "success", dot: "#10b981" },
  cancelled: { labelKey: "modules:status.cancelled", badge: "danger", dot: "#ef4444" },
};

const PRIORITY_META: Record<string, { labelKey: "common:priorities.urgent" | "common:priorities.high" | "common:priorities.medium" | "common:priorities.low" | "common:priorities.none"; className: string }> = {
  urgent: { labelKey: "common:priorities.urgent", className: "text-danger-primary bg-danger-subtle" },
  high: { labelKey: "common:priorities.high", className: "text-warning-primary bg-warning-subtle" },
  medium: { labelKey: "common:priorities.medium", className: "text-info-primary bg-info-subtle" },
  low: { labelKey: "common:priorities.low", className: "text-tertiary bg-layer-2" },
  none: { labelKey: "common:priorities.none", className: "text-tertiary bg-layer-2" },
};

function getProgress(mod: ModuleWithStats) {
  const total = mod.total_issues ?? 0;
  const completed = mod.completed_issues ?? 0;
  const started = mod.started_issues ?? 0;
  const pending = Math.max(0, total - completed - started);
  const completedPct = total > 0 ? Math.round((completed / total) * 100) : 0;
  return { total, completed, started, pending, completedPct };
}

function getMemberName(member: WorkspaceMember, fallback: string): string {
  return member.name || member.user?.name || member.email || member.user?.email || fallback;
}

interface ModuleFormState {
  name: string;
  description: string;
  status: ModuleStatus;
  lead_id: string;
  start_date: string;
  target_date: string;
}

const EMPTY_FORM: ModuleFormState = {
  name: "",
  description: "",
  status: "planned",
  lead_id: "",
  start_date: "",
  target_date: "",
};

export function ModulesPage() {
  const { t } = useTranslation(["modules", "common"]);
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [filter, setFilter] = useState<ModuleFilter>("all");
  const [selectedModuleId, setSelectedModuleId] = useState<string | null>(null);
  const [displayModuleId, setDisplayModuleId] = useState<string | null>(null);
  useEffect(() => {
    if (selectedModuleId) setDisplayModuleId(selectedModuleId);
  }, [selectedModuleId]);
  const [modalOpen, setModalOpen] = useState(false);
  const [editingModule, setEditingModule] = useState<ModuleWithStats | null>(null);
  const [form, setForm] = useState<ModuleFormState>(EMPTY_FORM);
  const [formError, setFormError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<ModuleWithStats | null>(null);
  const [issueSearch, setIssueSearch] = useState("");
  const [addPickerOpen, setAddPickerOpen] = useState(false);
  const [actionError, setActionError] = useState("");

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<ProjectDetailResponse>(`/api/v1/workspaces/${wsId}/projects/${projId}`),
    enabled: Boolean(wsId && projId),
    staleTime: 30_000,
  });

  const canWrite = projectQuery.data?.access?.can_write ?? false;

  const membersQuery = useQuery({
    queryKey: ["workspace-members", wsId],
    queryFn: async () => {
      const data = await api.getData<WorkspaceMember[]>(`/api/v1/workspaces/${wsId}/members`);
      return data ?? [];
    },
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const modulesQuery = useQuery({
    queryKey: ["modules", wsId, projId],
    queryFn: async () => {
      const data = await api.getData<ModuleWithStats[]>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/modules`
      );
      return data ?? [];
    },
    enabled: Boolean(wsId && projId),
  });

  const modules = modulesQuery.data ?? [];
  const members = membersQuery.data ?? [];

  const filteredModules = useMemo(() => {
    if (filter === "all") return modules;
    return modules.filter((m) => m.status === filter);
  }, [modules, filter]);

  const counts = useMemo(() => {
    const map: Record<ModuleFilter, number> = {
      all: modules.length,
      planned: 0,
      in_progress: 0,
      paused: 0,
      completed: 0,
      cancelled: 0,
    };
    for (const m of modules) {
      map[m.status] = (map[m.status] ?? 0) + 1;
    }
    return map;
  }, [modules]);

  const selectedModule = useMemo(
    () => modules.find((m) => m.id === selectedModuleId) ?? null,
    [modules, selectedModuleId]
  );

  const drawerModule = useMemo(
    () => modules.find((m) => m.id === (selectedModuleId ?? displayModuleId)) ?? null,
    [modules, selectedModuleId, displayModuleId]
  );

  const moduleIssuesQuery = useQuery({
    queryKey: ["issues", wsId, projId, "module", drawerModule?.id ?? null],
    queryFn: () =>
      api.getList<Issue>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/issues`,
        { module_id: drawerModule?.id, limit: 200 }
      ),
    enabled: Boolean(wsId && projId && drawerModule?.id),
  });

  const allIssuesQuery = useQuery({
    queryKey: ["issues", wsId, projId, "picker"],
    queryFn: () =>
      api.getList<Issue>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/issues`,
        { limit: 200, sort: "updated_desc" }
      ),
    enabled: Boolean(wsId && projId && selectedModuleId && addPickerOpen && canWrite),
  });

  const invalidateModulesAndIssues = () => {
    void queryClient.invalidateQueries({ queryKey: ["modules", wsId, projId] });
    void queryClient.invalidateQueries({ queryKey: ["issues", wsId, projId] });
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      name: string;
      description: string;
      status: ModuleStatus;
      lead_id: string | null;
      start_date: string | null;
      target_date: string | null;
    }) =>
      api.postData<ModuleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/modules`,
        payload
      ),
    onSuccess: (created) => {
      setModalOpen(false);
      setEditingModule(null);
      setForm(EMPTY_FORM);
      setFormError("");
      if (created?.id) {
        queryClient.setQueryData<ModuleWithStats[]>(["modules", wsId, projId], (prev) => {
          const list = prev ?? [];
          return list.some((m) => m.id === created.id) ? list : [created, ...list];
        });
        setSelectedModuleId(created.id);
      }
      void queryClient.invalidateQueries({ queryKey: ["modules", wsId, projId] });
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : t("modules:errors.createFailed"));
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({
      id,
      payload,
    }: {
      id: string;
      payload: {
        name: string;
        description: string;
        status: ModuleStatus;
        lead_id: string | null;
        start_date: string | null;
        target_date: string | null;
      };
    }) =>
      api.patchData<ModuleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/modules/${id}`,
        payload
      ),
    onSuccess: (updated) => {
      setModalOpen(false);
      setEditingModule(null);
      setForm(EMPTY_FORM);
      setFormError("");
      if (updated?.id) {
        queryClient.setQueryData<ModuleWithStats[]>(["modules", wsId, projId], (prev) =>
          (prev ?? []).map((m) => (m.id === updated.id ? { ...m, ...updated } : m))
        );
      }
      void queryClient.invalidateQueries({ queryKey: ["modules", wsId, projId] });
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : t("modules:errors.updateFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) =>
      api.delete(`/api/v1/workspaces/${wsId}/projects/${projId}/modules/${id}`),
    onSuccess: (_, id) => {
      invalidateModulesAndIssues();
      if (selectedModuleId === id) {
        setSelectedModuleId(null);
        setAddPickerOpen(false);
      }
      setDeleteTarget(null);
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("modules:errors.deleteFailed"));
      setDeleteTarget(null);
    },
  });

  const addIssueMutation = useMutation({
    mutationFn: ({ moduleId, issueId }: { moduleId: string; issueId: string }) =>
      api.postData<ModuleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/modules/${moduleId}/issues/${issueId}`
      ),
    onSuccess: () => {
      setActionError("");
      invalidateModulesAndIssues();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("modules:errors.addIssueFailed"));
    },
  });

  const removeIssueMutation = useMutation({
    mutationFn: ({ moduleId, issueId }: { moduleId: string; issueId: string }) =>
      api.delete(
        `/api/v1/workspaces/${wsId}/projects/${projId}/modules/${moduleId}/issues/${issueId}`
      ),
    onSuccess: () => {
      setActionError("");
      invalidateModulesAndIssues();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("modules:errors.removeIssueFailed"));
    },
  });

  const openCreateModal = () => {
    setEditingModule(null);
    setForm(EMPTY_FORM);
    setFormError("");
    setModalOpen(true);
  };

  const openEditModal = (mod: ModuleWithStats) => {
    setEditingModule(mod);
    setForm({
      name: mod.name,
      description: mod.description || "",
      status: mod.status,
      lead_id: mod.lead_id || "",
      start_date: mod.start_date || "",
      target_date: mod.target_date || "",
    });
    setFormError("");
    setModalOpen(true);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (createMutation.isPending || updateMutation.isPending) return;
    setFormError("");
    const name = form.name.trim();
    if (!name) {
      setFormError(t("modules:errors.nameRequired"));
      return;
    }
    if (name.length > 200) {
      setFormError(t("modules:errors.nameTooLong"));
      return;
    }
    if (form.start_date && form.target_date && form.target_date < form.start_date) {
      setFormError(t("modules:errors.dateOrder"));
      return;
    }
    const payload = {
      name,
      description: form.description.trim(),
      status: form.status,
      lead_id: form.lead_id || null,
      start_date: form.start_date || null,
      target_date: form.target_date || null,
    };
    if (editingModule) {
      updateMutation.mutate({ id: editingModule.id, payload });
    } else {
      createMutation.mutate(payload);
    }
  };

  const moduleIssues = moduleIssuesQuery.data?.data ?? [];
  const moduleIssuesTotal = moduleIssuesQuery.data?.meta?.total ?? moduleIssues.length;
  const allPickerIssues = allIssuesQuery.data?.data ?? [];
  const allPickerIssuesTotal = allIssuesQuery.data?.meta?.total ?? allPickerIssues.length;
  const moduleIssueIds = useMemo(
    () => new Set(moduleIssues.map((i) => i.id)),
    [moduleIssues]
  );

  const availableIssues = useMemo(() => {
    const q = issueSearch.trim().toLowerCase();
    return allPickerIssues.filter((issue) => {
      if (moduleIssueIds.has(issue.id)) return false;
      if (!q) return true;
      return (
        issue.title.toLowerCase().includes(q) ||
        issue.identifier.toLowerCase().includes(q)
      );
    });
  }, [allPickerIssues, moduleIssueIds, issueSearch]);

  if (!wsId || !projId) {
    return (
      <div className="p-8">
        <EmptyState
          icon={<Layers className="h-5 w-5" />}
          title={t("modules:noProjectTitle")}
        />
      </div>
    );
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Unified Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 sm:px-6 py-3 sm:py-3.5 border-b border-subtle bg-surface-1 shrink-0">
        <div className="flex items-center gap-3 min-w-0">
          <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent-subtle text-accent-primary shrink-0">
            <Layers className="h-4 w-4" />
          </span>
          <div className="flex items-center gap-2 min-w-0">
            <h1 className="text-16 font-semibold text-primary truncate">{t("modules:title")}</h1>
            <Badge variant="neutral" size="sm">
              {modules.length}
            </Badge>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2.5 max-w-full">
          <div className="if-scroll-fade-x overflow-x-auto scrollbar-none max-w-full pr-6 md:pr-0">
            <div
              role="tablist"
              aria-label={t("modules:filterAria")}
              className="inline-flex items-center rounded-lg bg-layer-1 border border-subtle p-0.5"
            >
              {FILTER_TABS.map((tab) => {
                const active = filter === tab.key;
                const dot = tab.key === "all" ? undefined : STATUS_META[tab.key].dot;
                return (
                  <button
                    key={tab.key}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    onClick={() => setFilter(tab.key)}
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md px-2.5 h-8 sm:h-7 text-12 font-medium whitespace-nowrap transition-colors",
                      active
                        ? "bg-surface-1 text-primary shadow-raised-100"
                        : "text-secondary hover:text-primary"
                    )}
                  >
                    {dot && (
                      <span
                        className="h-1.5 w-1.5 rounded-full shrink-0"
                        style={{ backgroundColor: dot }}
                      />
                    )}
                    <span>{t(tab.labelKey)}</span>
                    <span
                      className={cn(
                        "rounded-full px-1.5 text-10 leading-4",
                        active
                          ? "bg-accent-subtle text-accent-primary"
                          : "bg-layer-2 text-tertiary"
                      )}
                    >
                      {counts[tab.key]}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>

          {canWrite && (
            <Button variant="primary" size="md" onClick={openCreateModal}>
              <Plus className="h-4 w-4" />
              <span>{t("modules:newModule")}</span>
            </Button>
          )}
        </div>
      </div>

      {/* Cards Grid */}
      <div className="flex-1 overflow-y-auto scrollbar-sm p-4 sm:p-6 bg-canvas">
        {actionError && !selectedModule && (
          <div className="mb-4 flex items-center justify-between gap-2 rounded-lg border border-danger-strong/40 bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
            <span className="inline-flex items-center gap-2">
              <AlertCircle className="h-4 w-4 shrink-0" />
              {actionError}
            </span>
            <button
              type="button"
              onClick={() => setActionError("")}
              aria-label={t("modules:closeNotice")}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {modulesQuery.isLoading ? (
          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4 max-w-7xl">
            {Array.from({ length: 6 }).map((_, i) => (
              <SkeletonCard key={i} lines={2} hasFooter />
            ))}
          </div>
        ) : modulesQuery.isError ? (
          <EmptyState
            icon={<AlertCircle className="h-5 w-5 text-danger-primary" />}
            title={t("modules:loadFailedTitle")}
            description={
              modulesQuery.error instanceof ApiError
                ? modulesQuery.error.message
                : t("modules:loadFailedFallback")
            }
            action={
              <Button variant="secondary" onClick={() => void modulesQuery.refetch()}>
                {t("modules:retry")}
              </Button>
            }
          />
        ) : filteredModules.length === 0 ? (
          <EmptyState
            icon={<Layers className="h-5 w-5" />}
            title={
              filter === "all"
                ? t("modules:emptyAllTitle")
                : t("modules:emptyFilteredTitle", { status: t(STATUS_META[filter].labelKey) })
            }
            action={
              canWrite ? (
                <Button variant="primary" onClick={openCreateModal}>
                  <Plus className="h-4 w-4" />
                  <span>{t("modules:newModule")}</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div key={filter} className="if-tab-enter grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4 max-w-7xl">
            {filteredModules.map((mod) => {
              const meta = STATUS_META[mod.status];
              const progress = getProgress(mod);
              const isSelected = mod.id === selectedModuleId;

              return (
                <div
                  key={mod.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => {
                    setActionError("");
                    setSelectedModuleId(mod.id);
                    setAddPickerOpen(false);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      setActionError("");
                      setSelectedModuleId(mod.id);
                      setAddPickerOpen(false);
                    }
                  }}
                  className={cn(
                    "group flex flex-col rounded-xl bg-surface-1 border p-4 shadow-raised-100 transition-colors cursor-pointer text-left",
                    "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                    isSelected
                      ? "border-accent-strong ring-1 ring-accent-subtle"
                      : "border-subtle hover:border-strong"
                  )}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <Badge variant={meta.badge} dotColor={meta.dot} size="sm">
                        {t(meta.labelKey)}
                      </Badge>
                      <h3 className="mt-2 text-15 font-semibold text-primary truncate group-hover:text-accent-primary transition-colors">
                        {mod.name}
                      </h3>
                    </div>

                    {canWrite && (
                      <div
                        className="flex items-center gap-0.5 opacity-80 sm:opacity-0 sm:group-hover:opacity-100 sm:focus-within:opacity-100 transition-opacity shrink-0"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <button
                          type="button"
                          onClick={() => openEditModal(mod)}
                          title={t("modules:editModule")}
                          aria-label={t("modules:editAria", { name: mod.name })}
                          className="rounded-md p-1.5 text-icon-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setDeleteTarget(mod)}
                          title={t("modules:deleteModule")}
                          aria-label={t("modules:deleteAria", { name: mod.name })}
                          className="rounded-md p-1.5 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle transition-colors"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    )}
                  </div>

                  {mod.description ? (
                    <p className="mt-1.5 text-12 text-secondary line-clamp-2 min-h-[2.25rem]">
                      {mod.description}
                    </p>
                  ) : (
                    <p className="mt-1.5 text-12 text-tertiary italic min-h-[2.25rem]">
                      {t("modules:noDescription")}
                    </p>
                  )}

                  {/* Lead & dates */}
                  <div className="mt-3 flex items-center justify-between gap-2 text-12">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {mod.lead ? (
                        <>
                          <Avatar
                            name={mod.lead.name}
                            color={mod.lead.avatar_color}
                            src={mod.lead.avatar_url}
                            size="sm"
                          />
                          <span className="truncate text-secondary">{mod.lead.name}</span>
                        </>
                      ) : (
                        <>
                          <span className="flex h-5 w-5 items-center justify-center rounded-full bg-layer-2 text-icon-tertiary shrink-0">
                            <UserIcon className="h-3 w-3" />
                          </span>
                          <span className="text-tertiary">{t("modules:unassigned")}</span>
                        </>
                      )}
                    </div>
                    <span className="inline-flex items-center gap-1 font-code text-11 text-tertiary shrink-0">
                      <Calendar className="h-3 w-3" />
                      {formatDateRange(mod.start_date, mod.target_date)}
                    </span>
                  </div>

                  {/* Progress bar */}
                  <div className="mt-4 pt-3 border-t border-subtle">
                    <div className="flex items-center justify-between text-11 mb-1.5">
                      <span className="text-secondary font-medium">
                        {t("modules:progressSummary", {
                          completed: progress.completed,
                          total: progress.total,
                        })}
                        {progress.started > 0 && (
                          <span className="ml-1.5 text-warning-primary">
                            {t("modules:inProgressSuffix", { count: progress.started })}
                          </span>
                        )}
                      </span>
                      <span className="font-code font-medium text-primary">
                        {progress.completedPct}%
                      </span>
                    </div>
                    <div className="flex h-2 w-full overflow-hidden rounded-full bg-layer-2">
                      {progress.completed > 0 && (
                        <div
                          className="h-full bg-success-primary transition-all duration-300"
                          style={{
                            width: `${(progress.completed / progress.total) * 100}%`,
                          }}
                        />
                      )}
                      {progress.started > 0 && (
                        <div
                          className="h-full bg-warning-primary transition-all duration-300"
                          style={{
                            width: `${(progress.started / progress.total) * 100}%`,
                          }}
                        />
                      )}
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Module detail drawer */}
      <Drawer
        open={Boolean(selectedModule)}
        onClose={() => {
          if (modalOpen || deleteTarget) return;
          setSelectedModuleId(null);
          setAddPickerOpen(false);
        }}
        side="right"
        size="lg"
        mobilePlacement="side"
        swipeToClose
        ariaLabel={
          drawerModule
            ? t("modules:drawer.ariaLabel", { name: drawerModule.name })
            : t("modules:title")
        }
        bodyClassName="px-4 sm:px-5 py-4 space-y-5"
        header={
          drawerModule ? (
            <div
              data-drawer-handle
              className="flex items-start justify-between gap-3 px-4 sm:px-5 pt-[max(1rem,env(safe-area-inset-top))] pb-4 border-b border-subtle shrink-0"
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2 flex-wrap">
                  <Badge
                    variant={STATUS_META[drawerModule.status].badge}
                    dotColor={STATUS_META[drawerModule.status].dot}
                    size="sm"
                  >
                    {t(STATUS_META[drawerModule.status].labelKey)}
                  </Badge>
                  <span className="inline-flex items-center gap-1 text-11 font-code text-tertiary">
                    <Calendar className="h-3 w-3" />
                    {formatDateRange(drawerModule.start_date, drawerModule.target_date)}
                  </span>
                </div>
                <h2 className="mt-2 text-18 font-semibold text-primary break-words">
                  {drawerModule.name}
                </h2>
                {drawerModule.lead && (
                  <div className="mt-2 inline-flex items-center gap-1.5 text-12 text-secondary">
                    <Avatar
                      name={drawerModule.lead.name}
                      color={drawerModule.lead.avatar_color}
                      src={drawerModule.lead.avatar_url}
                      size="sm"
                    />
                    <span>{t("modules:leadLabel", { name: drawerModule.lead.name })}</span>
                  </div>
                )}
                {drawerModule.description && (
                  <p className="mt-2 text-13 text-secondary whitespace-pre-wrap">
                    {drawerModule.description}
                  </p>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {canWrite && (
                  <>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => openEditModal(drawerModule)}
                      title={t("modules:editModule")}
                      aria-label={t("modules:editModule")}
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => setDeleteTarget(drawerModule)}
                      title={t("modules:deleteModule")}
                      aria-label={t("modules:deleteModule")}
                      className="hover:text-danger-primary hover:bg-danger-subtle"
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </>
                )}
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => {
                    setSelectedModuleId(null);
                    setAddPickerOpen(false);
                  }}
                  aria-label={t("modules:drawer.close")}
                >
                  <X className="h-4 w-4" />
                </Button>
              </div>
            </div>
          ) : null
        }
      >
        {drawerModule && (
          <>
              {actionError && (
                <div className="flex items-center justify-between gap-2 rounded-lg border border-danger-strong/40 bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
                  <span className="inline-flex items-center gap-2">
                    <AlertCircle className="h-4 w-4 shrink-0" />
                    {actionError}
                  </span>
                  <button
                    type="button"
                    onClick={() => setActionError("")}
                    aria-label={t("modules:closeNotice")}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}

              {/* Progress summary */}
              {(() => {
                const progress = getProgress(drawerModule);
                return (
                  <div className="rounded-xl bg-layer-1 border border-subtle p-4 space-y-3">
                    <div className="flex items-center justify-between">
                      <span className="text-12 font-semibold text-primary">{t("modules:drawer.progressTitle")}</span>
                      <span className="text-13 font-code font-semibold text-primary">
                        {progress.completedPct}%
                      </span>
                    </div>
                    <div className="flex h-2.5 w-full overflow-hidden rounded-full bg-layer-2">
                      {progress.completed > 0 && (
                        <div
                          className="h-full bg-success-primary transition-all duration-300"
                          style={{
                            width: `${(progress.completed / progress.total) * 100}%`,
                          }}
                        />
                      )}
                      {progress.started > 0 && (
                        <div
                          className="h-full bg-warning-primary transition-all duration-300"
                          style={{
                            width: `${(progress.started / progress.total) * 100}%`,
                          }}
                        />
                      )}
                    </div>
                    <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 pt-1">
                      <StatCell label={t("modules:drawer.stats.total")} value={progress.total} dotClass="bg-icon-tertiary" />
                      <StatCell label={t("modules:drawer.stats.completed")} value={progress.completed} dotClass="bg-success-primary" />
                      <StatCell label={t("modules:drawer.stats.started")} value={progress.started} dotClass="bg-warning-primary" />
                      <StatCell label={t("modules:drawer.stats.pending")} value={progress.pending} dotClass="bg-layer-2 border border-strong" />
                    </div>
                  </div>
                );
              })()}

              {/* Issues list */}
              <div className="space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <h3 className="text-13 font-semibold text-primary">{t("modules:drawer.issuesHeading")}</h3>
                    <Badge variant="neutral" size="sm">
                      {moduleIssuesTotal > moduleIssues.length
                        ? `${moduleIssues.length} / ${moduleIssuesTotal}`
                        : moduleIssues.length}
                    </Badge>
                  </div>
                  {canWrite && (
                    <Button
                      variant={addPickerOpen ? "secondary" : "primary"}
                      size="sm"
                      onClick={() => {
                        setAddPickerOpen((o) => !o);
                        setIssueSearch("");
                      }}
                    >
                      {addPickerOpen ? (
                        <>
                          <X className="h-3.5 w-3.5" />
                          <span>{t("modules:drawer.collapse")}</span>
                        </>
                      ) : (
                        <>
                          <Plus className="h-3.5 w-3.5" />
                          <span>{t("modules:drawer.addIssue")}</span>
                        </>
                      )}
                    </Button>
                  )}
                </div>

                {addPickerOpen && canWrite && (
                  <div className="rounded-lg border border-subtle bg-layer-1 p-3 space-y-2.5">
                    <Input
                      placeholder={t("modules:drawer.searchPlaceholder")}
                      value={issueSearch}
                      onChange={(e) => setIssueSearch(e.target.value)}
                      leftIcon={<Search className="h-3.5 w-3.5" />}
                      autoFocus
                    />
                    {allPickerIssuesTotal > allPickerIssues.length && (
                      <p className="text-11 text-warning-primary">
                        {t("modules:drawer.pickerTruncated", {
                          shown: allPickerIssues.length,
                          total: allPickerIssuesTotal,
                        })}
                      </p>
                    )}
                    <div className="max-h-56 overflow-y-auto scrollbar-sm rounded-md border border-subtle bg-surface-1">
                      {allIssuesQuery.isLoading ? (
                        <div className="flex items-center justify-center py-6">
                          <Spinner size="sm" />
                        </div>
                      ) : availableIssues.length === 0 ? (
                        <p className="py-5 text-center text-12 text-tertiary">
                          {t("modules:drawer.noAvailableIssues")}
                        </p>
                      ) : (
                        availableIssues.map((issue) => (
                          <div
                            key={issue.id}
                            className="flex items-center justify-between gap-2 px-3 py-2 border-b border-subtle last:border-b-0 hover:bg-layer-transparent-hover transition-colors"
                          >
                            <div className="flex items-center gap-2 min-w-0 flex-1">
                              {issue.state?.color && (
                                <span
                                  className="h-2 w-2 rounded-full shrink-0"
                                  style={{ backgroundColor: issue.state.color }}
                                />
                              )}
                              <span className="font-code text-11 text-tertiary shrink-0">
                                {issue.identifier}
                              </span>
                              <span className="text-12 text-primary truncate">
                                {issue.title}
                              </span>
                            </div>
                            <Button
                              variant="secondary"
                              size="xs"
                              loading={
                                addIssueMutation.isPending &&
                                addIssueMutation.variables?.issueId === issue.id
                              }
                              onClick={() =>
                                addIssueMutation.mutate({
                                  moduleId: drawerModule.id,
                                  issueId: issue.id,
                                })
                              }
                            >
                              <Plus className="h-3 w-3" />
                              <span>{t("modules:drawer.joinButton")}</span>
                            </Button>
                          </div>
                        ))
                      )}
                    </div>
                  </div>
                )}

                {moduleIssuesTotal > moduleIssues.length && (
                  <p className="text-11 text-warning-primary">
                    {t("modules:drawer.issuesTruncated", {
                      shown: moduleIssues.length,
                      total: moduleIssuesTotal,
                    })}
                  </p>
                )}

                {moduleIssuesQuery.isLoading ? (
                  <div className="rounded-lg border border-subtle bg-surface-1 overflow-hidden">
                    {Array.from({ length: 4 }).map((_, i) => (
                      <SkeletonRow key={i} columns={3} />
                    ))}
                  </div>
                ) : moduleIssues.length === 0 ? (
                  <div className="rounded-xl border border-dashed border-subtle bg-layer-1/50 px-4 py-10 text-center">
                    <p className="text-13 font-medium text-secondary">{t("modules:drawer.emptyIssuesTitle")}</p>
                  </div>
                ) : (
                  <div className="rounded-lg border border-subtle bg-surface-1 overflow-hidden">
                    {moduleIssues.map((issue) => {
                      const prio = PRIORITY_META[issue.priority] ?? PRIORITY_META.none;
                      return (
                        <div
                          key={issue.id}
                          className="group flex items-center justify-between gap-2 px-3 py-2.5 border-b border-subtle last:border-b-0 hover:bg-layer-transparent-hover transition-colors"
                        >
                          <button
                            type="button"
                            onClick={() =>
                              navigate(
                                `/w/${wsId}/projects/${projId}/issues?issue=${issue.id}`
                              )
                            }
                            className="flex items-center gap-2.5 min-w-0 flex-1 text-left"
                          >
                            <span
                              className="h-2.5 w-2.5 rounded-full shrink-0"
                              style={{
                                backgroundColor: issue.state?.color || "var(--txt-tertiary)",
                              }}
                              title={issue.state?.name}
                            />
                            <span className="font-code text-11 text-tertiary shrink-0">
                              {issue.identifier}
                            </span>
                            <span className="text-13 text-primary truncate group-hover:text-accent-primary transition-colors">
                              {issue.title}
                            </span>
                            <ExternalLink className="h-3 w-3 text-icon-tertiary opacity-0 group-hover:opacity-100 shrink-0 transition-opacity" />
                          </button>

                          <div className="flex items-center gap-2 shrink-0">
                            {issue.state?.name && (
                              <span className="hidden sm:inline text-11 text-tertiary">
                                {issue.state.name}
                              </span>
                            )}
                            <span
                              className={cn(
                                "rounded px-1.5 py-0.5 text-10 font-medium",
                                prio.className
                              )}
                            >
                              {t(prio.labelKey)}
                            </span>
                            {canWrite && (
                              <button
                                type="button"
                                disabled={
                                  removeIssueMutation.isPending &&
                                  removeIssueMutation.variables?.issueId === issue.id
                                }
                                onClick={() =>
                                  removeIssueMutation.mutate({
                                    moduleId: drawerModule.id,
                                    issueId: issue.id,
                                  })
                                }
                                title={t("modules:drawer.removeFromModule")}
                                aria-label={t("modules:drawer.removeAria", { identifier: issue.identifier })}
                                className="rounded p-1 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle transition-colors disabled:opacity-50"
                              >
                                <X className="h-3.5 w-3.5" />
                              </button>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
          </>
        )}
      </Drawer>

      {/* Create / Edit Module Modal */}
      <Modal
        open={modalOpen}
        onClose={() => {
          setModalOpen(false);
          setEditingModule(null);
          setFormError("");
        }}
        title={editingModule ? t("modules:modal.editTitle") : t("modules:modal.createTitle")}
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => {
                setModalOpen(false);
                setEditingModule(null);
                setFormError("");
              }}
            >
              {t("modules:modal.cancel")}
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="module-form"
              loading={createMutation.isPending || updateMutation.isPending}
            >
              {editingModule ? t("modules:modal.saveChanges") : t("modules:modal.createSubmit")}
            </Button>
          </>
        }
      >
        <form id="module-form" onSubmit={handleSubmit} className="space-y-4">
          <Input
            id="module-name"
            label={t("modules:modal.nameLabel")}
            placeholder={t("modules:modal.namePlaceholder")}
            value={form.name}
            maxLength={200}
            autoFocus
            onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
          />

          <div className="flex flex-col gap-1.5">
            <label htmlFor="module-description" className="text-12 font-medium text-secondary">
              {t("modules:modal.descriptionLabel")}
            </label>
            <textarea
              id="module-description"
              rows={3}
              placeholder={t("modules:modal.descriptionPlaceholder")}
              value={form.description}
              onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
              className="w-full rounded-md bg-surface-1 border border-subtle px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y scrollbar-sm"
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="flex flex-col gap-1.5">
              <label htmlFor="module-status" className="text-12 font-medium text-secondary">
                {t("modules:modal.statusLabel")}
              </label>
              <select
                id="module-status"
                value={form.status}
                onChange={(e) =>
                  setForm((f) => ({ ...f, status: e.target.value as ModuleStatus }))
                }
                className="w-full h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                <option value="planned">{t("modules:status.planned")}</option>
                <option value="in_progress">{t("modules:status.in_progress")}</option>
                <option value="paused">{t("modules:status.paused")}</option>
                <option value="completed">{t("modules:status.completed")}</option>
                <option value="cancelled">{t("modules:status.cancelled")}</option>
              </select>
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="module-lead" className="text-12 font-medium text-secondary">
                {t("modules:modal.leadLabel")}
              </label>
              <select
                id="module-lead"
                value={form.lead_id}
                onChange={(e) => setForm((f) => ({ ...f, lead_id: e.target.value }))}
                className="w-full h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                <option value="">{t("modules:modal.unassigned")}</option>
                {members.map((m) => (
                  <option key={m.user_id} value={m.user_id}>
                    {getMemberName(m, t("modules:unknownMember"))} ({m.email || m.user?.email || m.role})
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              id="module-start-date"
              label={t("modules:modal.startDateLabel")}
              type="date"
              value={form.start_date}
              onChange={(e) => setForm((f) => ({ ...f, start_date: e.target.value }))}
            />
            <Input
              id="module-target-date"
              label={t("modules:modal.targetDateLabel")}
              type="date"
              value={form.target_date}
              onChange={(e) => setForm((f) => ({ ...f, target_date: e.target.value }))}
            />
          </div>

          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
        </form>
      </Modal>

      {/* Delete Confirmation Modal */}
      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title={t("modules:deleteModal.title")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>
              {t("modules:deleteModal.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={deleteMutation.isPending}
              onClick={() => {
                if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
              }}
            >
              {t("modules:deleteModal.confirm")}
            </Button>
          </>
        }
      >
        <p className="text-13 text-secondary">
          {t("modules:deleteModal.bodyBefore")}
          <span className="font-semibold text-primary">{deleteTarget?.name}</span>
          {t("modules:deleteModal.bodyAfter")}
        </p>
      </Modal>
    </div>
  );
}

function StatCell({
  label,
  value,
  dotClass,
}: {
  label: string;
  value: number;
  dotClass: string;
}) {
  return (
    <div className="rounded-lg bg-surface-1 border border-subtle px-2.5 py-2">
      <div className="flex items-center gap-1.5 text-11 text-tertiary">
        <span className={cn("h-2 w-2 rounded-full shrink-0", dotClass)} />
        <span>{label}</span>
      </div>
      <div className="mt-1 text-15 font-semibold font-code text-primary">{value}</div>
    </div>
  );
}
