import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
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
import type { Issue, Module, ModuleStatus, Project, WorkspaceMember } from "../../types/api";
import { Avatar, Badge, Button, EmptyState, Input, Modal, Spinner, cn } from "../../components/ui";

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

const FILTER_TABS: { key: ModuleFilter; label: string }[] = [
  { key: "all", label: "全部" },
  { key: "planned", label: "计划中" },
  { key: "in_progress", label: "进行中" },
  { key: "paused", label: "已暂停" },
  { key: "completed", label: "已完成" },
  { key: "cancelled", label: "已取消" },
];

const STATUS_META: Record<
  ModuleStatus,
  { label: string; badge: "neutral" | "info" | "warning" | "success" | "danger"; dot: string }
> = {
  planned: { label: "计划中", badge: "neutral", dot: "#94a3b8" },
  in_progress: { label: "进行中", badge: "info", dot: "#3b82f6" },
  paused: { label: "已暂停", badge: "warning", dot: "#f59e0b" },
  completed: { label: "已完成", badge: "success", dot: "#10b981" },
  cancelled: { label: "已取消", badge: "danger", dot: "#ef4444" },
};

const PRIORITY_META: Record<string, { label: string; className: string }> = {
  urgent: { label: "紧急", className: "text-danger-primary bg-danger-subtle" },
  high: { label: "高", className: "text-warning-primary bg-warning-subtle" },
  medium: { label: "中", className: "text-info-primary bg-info-subtle" },
  low: { label: "低", className: "text-tertiary bg-layer-2" },
  none: { label: "无", className: "text-tertiary bg-layer-2" },
};

function formatDateRange(start?: string | null, target?: string | null): string {
  if (!start && !target) return "未设置日期";
  if (start && target) return `${start} ~ ${target}`;
  if (start) return `${start} 起`;
  return `目标 ${target}`;
}

function getProgress(mod: ModuleWithStats) {
  const total = mod.total_issues ?? 0;
  const completed = mod.completed_issues ?? 0;
  const started = mod.started_issues ?? 0;
  const pending = Math.max(0, total - completed - started);
  const completedPct = total > 0 ? Math.round((completed / total) * 100) : 0;
  return { total, completed, started, pending, completedPct };
}

function getMemberName(member: WorkspaceMember): string {
  return member.name || member.user?.name || member.email || member.user?.email || "未知成员";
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
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [filter, setFilter] = useState<ModuleFilter>("all");
  const [selectedModuleId, setSelectedModuleId] = useState<string | null>(null);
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

  useEffect(() => {
    if (!selectedModuleId || modalOpen || deleteTarget) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setSelectedModuleId(null);
        setAddPickerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [selectedModuleId, modalOpen, deleteTarget]);

  const moduleIssuesQuery = useQuery({
    queryKey: ["issues", wsId, projId, "module", selectedModuleId],
    queryFn: () =>
      api.getList<Issue>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/issues`,
        { module_id: selectedModuleId, limit: 200 }
      ),
    enabled: Boolean(wsId && projId && selectedModuleId),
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
      void queryClient.invalidateQueries({ queryKey: ["modules", wsId, projId] });
      setModalOpen(false);
      setEditingModule(null);
      setForm(EMPTY_FORM);
      setFormError("");
      setSelectedModuleId(created.id);
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : "创建模块失败，请重试。");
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
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["modules", wsId, projId] });
      setModalOpen(false);
      setEditingModule(null);
      setForm(EMPTY_FORM);
      setFormError("");
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : "更新模块失败，请重试。");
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
      setActionError(err instanceof ApiError ? err.message : "删除模块失败。");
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
      setActionError(err instanceof ApiError ? err.message : "添加任务到模块失败。");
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
      setActionError(err instanceof ApiError ? err.message : "移除任务失败。");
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
    setFormError("");
    const name = form.name.trim();
    if (!name) {
      setFormError("请输入模块名称。");
      return;
    }
    if (name.length > 200) {
      setFormError("模块名称不能超过 200 个字符。");
      return;
    }
    if (form.start_date && form.target_date && form.target_date < form.start_date) {
      setFormError("目标日期不能早于开始日期。");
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
          title="未选择项目"
          description="请从左侧导航栏选择一个项目以管理模块。"
        />
      </div>
    );
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-6 py-4 border-b border-subtle bg-surface-1 shrink-0">
        <div className="flex items-center gap-3 min-w-0">
          <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent-subtle text-accent-primary shrink-0">
            <Layers className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h1 className="text-16 font-semibold text-primary truncate">模块</h1>
              <Badge variant="neutral" size="sm">
                {modules.length}
              </Badge>
            </div>
            <p className="text-12 text-tertiary truncate">按功能域拆分工作并指派模块负责人</p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          {canWrite && (
            <Button variant="primary" size="md" onClick={openCreateModal}>
              <Plus className="h-4 w-4" />
              <span>新建模块</span>
            </Button>
          )}
        </div>
      </div>

      {/* Status filter bar */}
      <div className="px-6 py-2.5 border-b border-subtle bg-surface-1/60 overflow-x-auto scrollbar-sm shrink-0">
        <div
          role="tablist"
          aria-label="模块状态筛选"
          className="inline-flex items-center gap-1"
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
                  "inline-flex items-center gap-1.5 rounded-md px-2.5 h-7 text-12 font-medium whitespace-nowrap transition-colors",
                  active
                    ? "bg-accent-subtle text-accent-primary"
                    : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
                )}
              >
                {dot && (
                  <span
                    className="h-1.5 w-1.5 rounded-full shrink-0"
                    style={{ backgroundColor: dot }}
                  />
                )}
                <span>{tab.label}</span>
                <span
                  className={cn(
                    "rounded-full px-1.5 text-10 leading-4",
                    active
                      ? "bg-surface-1/80 text-accent-primary"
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

      {/* Cards Grid */}
      <div className="flex-1 overflow-y-auto scrollbar-sm p-6 bg-canvas">
        {actionError && !selectedModule && (
          <div className="mb-4 flex items-center justify-between gap-2 rounded-lg border border-danger-strong/40 bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
            <span className="inline-flex items-center gap-2">
              <AlertCircle className="h-4 w-4 shrink-0" />
              {actionError}
            </span>
            <button
              type="button"
              onClick={() => setActionError("")}
              aria-label="关闭提示"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {modulesQuery.isLoading ? (
          <div className="flex items-center justify-center py-20">
            <Spinner size="lg" label="正在加载模块..." />
          </div>
        ) : modulesQuery.isError ? (
          <EmptyState
            icon={<AlertCircle className="h-5 w-5 text-danger-primary" />}
            title="加载模块失败"
            description={
              modulesQuery.error instanceof ApiError
                ? modulesQuery.error.message
                : "无法获取项目模块列表，请稍后重试。"
            }
            action={
              <Button variant="secondary" onClick={() => void modulesQuery.refetch()}>
                重新加载
              </Button>
            }
          />
        ) : filteredModules.length === 0 ? (
          <EmptyState
            icon={<Layers className="h-5 w-5" />}
            title={filter === "all" ? "暂无模块" : `暂无“${STATUS_META[filter].label}”状态的模块`}
            description={
              filter === "all"
                ? "创建功能模块来聚合相关任务、设置负责人和目标交付日期。"
                : "切换其他状态或新建一个模块。"
            }
            action={
              canWrite ? (
                <Button variant="primary" onClick={openCreateModal}>
                  <Plus className="h-4 w-4" />
                  <span>新建模块</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4 max-w-7xl">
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
                        {meta.label}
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
                          title="编辑模块"
                          aria-label={`编辑 ${mod.name}`}
                          className="rounded-md p-1.5 text-icon-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setDeleteTarget(mod)}
                          title="删除模块"
                          aria-label={`删除 ${mod.name}`}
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
                      暂无描述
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
                            size="sm"
                          />
                          <span className="truncate text-secondary">{mod.lead.name}</span>
                        </>
                      ) : (
                        <>
                          <span className="flex h-5 w-5 items-center justify-center rounded-full bg-layer-2 text-icon-tertiary shrink-0">
                            <UserIcon className="h-3 w-3" />
                          </span>
                          <span className="text-tertiary">未指派</span>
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
                        {progress.completed} / {progress.total} 已完成
                        {progress.started > 0 && (
                          <span className="ml-1.5 text-warning-primary">
                            · {progress.started} 进行中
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
      {selectedModule && (
        <div className="fixed inset-0 z-40 flex justify-end">
          <div
            className="fixed inset-0 bg-backdrop backdrop-blur-[1px]"
            onClick={() => {
              setSelectedModuleId(null);
              setAddPickerOpen(false);
            }}
            aria-hidden="true"
          />
          <aside
            role="dialog"
            aria-modal="true"
            aria-label={`${selectedModule.name} 详情`}
            className="relative z-10 flex h-full w-full max-w-xl flex-col bg-surface-1 border-l border-subtle shadow-overlay-200"
          >
            <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-subtle shrink-0">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2 flex-wrap">
                  <Badge
                    variant={STATUS_META[selectedModule.status].badge}
                    dotColor={STATUS_META[selectedModule.status].dot}
                    size="sm"
                  >
                    {STATUS_META[selectedModule.status].label}
                  </Badge>
                  <span className="inline-flex items-center gap-1 text-11 font-code text-tertiary">
                    <Calendar className="h-3 w-3" />
                    {formatDateRange(selectedModule.start_date, selectedModule.target_date)}
                  </span>
                </div>
                <h2 className="mt-2 text-18 font-semibold text-primary break-words">
                  {selectedModule.name}
                </h2>
                {selectedModule.lead && (
                  <div className="mt-2 inline-flex items-center gap-1.5 text-12 text-secondary">
                    <Avatar
                      name={selectedModule.lead.name}
                      color={selectedModule.lead.avatar_color}
                      size="sm"
                    />
                    <span>负责人：{selectedModule.lead.name}</span>
                  </div>
                )}
                {selectedModule.description && (
                  <p className="mt-2 text-13 text-secondary whitespace-pre-wrap">
                    {selectedModule.description}
                  </p>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {canWrite && (
                  <>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => openEditModal(selectedModule)}
                      title="编辑模块"
                      aria-label="编辑模块"
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => setDeleteTarget(selectedModule)}
                      title="删除模块"
                      aria-label="删除模块"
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
                  aria-label="关闭详情"
                >
                  <X className="h-4 w-4" />
                </Button>
              </div>
            </div>

            <div className="flex-1 overflow-y-auto scrollbar-sm px-5 py-4 space-y-5">
              {actionError && (
                <div className="flex items-center justify-between gap-2 rounded-lg border border-danger-strong/40 bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
                  <span className="inline-flex items-center gap-2">
                    <AlertCircle className="h-4 w-4 shrink-0" />
                    {actionError}
                  </span>
                  <button
                    type="button"
                    onClick={() => setActionError("")}
                    aria-label="关闭提示"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}

              {/* Progress summary */}
              {(() => {
                const progress = getProgress(selectedModule);
                return (
                  <div className="rounded-xl bg-layer-1 border border-subtle p-4 space-y-3">
                    <div className="flex items-center justify-between">
                      <span className="text-12 font-semibold text-primary">模块进度</span>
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
                    <div className="grid grid-cols-4 gap-2 pt-1">
                      <StatCell label="总任务" value={progress.total} dotClass="bg-icon-tertiary" />
                      <StatCell label="已完成" value={progress.completed} dotClass="bg-success-primary" />
                      <StatCell label="进行中" value={progress.started} dotClass="bg-warning-primary" />
                      <StatCell label="待开始" value={progress.pending} dotClass="bg-layer-2 border border-strong" />
                    </div>
                  </div>
                );
              })()}

              {/* Issues list */}
              <div className="space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <h3 className="text-13 font-semibold text-primary">模块任务</h3>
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
                          <span>收起</span>
                        </>
                      ) : (
                        <>
                          <Plus className="h-3.5 w-3.5" />
                          <span>添加任务</span>
                        </>
                      )}
                    </Button>
                  )}
                </div>

                {addPickerOpen && canWrite && (
                  <div className="rounded-lg border border-subtle bg-layer-1 p-3 space-y-2.5">
                    <Input
                      placeholder="搜索任务编号或标题..."
                      value={issueSearch}
                      onChange={(e) => setIssueSearch(e.target.value)}
                      leftIcon={<Search className="h-3.5 w-3.5" />}
                      autoFocus
                    />
                    {allPickerIssuesTotal > allPickerIssues.length && (
                      <p className="text-11 text-warning-primary">
                        仅展示最近更新的前 {allPickerIssues.length} 条（共 {allPickerIssuesTotal} 条）任务。
                      </p>
                    )}
                    <div className="max-h-56 overflow-y-auto scrollbar-sm rounded-md border border-subtle bg-surface-1">
                      {allIssuesQuery.isLoading ? (
                        <div className="flex items-center justify-center py-6">
                          <Spinner size="sm" />
                        </div>
                      ) : availableIssues.length === 0 ? (
                        <p className="py-5 text-center text-12 text-tertiary">
                          没有可添加的任务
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
                                  moduleId: selectedModule.id,
                                  issueId: issue.id,
                                })
                              }
                            >
                              <Plus className="h-3 w-3" />
                              <span>加入</span>
                            </Button>
                          </div>
                        ))
                      )}
                    </div>
                  </div>
                )}

                {moduleIssuesTotal > moduleIssues.length && (
                  <p className="text-11 text-warning-primary">
                    当前仅展示前 {moduleIssues.length} 条任务（共 {moduleIssuesTotal} 条），其余任务请在任务列表中使用模块筛选查看。
                  </p>
                )}

                {moduleIssuesQuery.isLoading ? (
                  <div className="flex items-center justify-center py-10">
                    <Spinner size="md" label="加载模块任务..." />
                  </div>
                ) : moduleIssues.length === 0 ? (
                  <div className="rounded-xl border border-dashed border-subtle bg-layer-1/50 px-4 py-10 text-center">
                    <p className="text-13 font-medium text-secondary">此模块暂无任务</p>
                    <p className="mt-1 text-12 text-tertiary">
                      {canWrite
                        ? "点击上方“添加任务”将项目任务归入此模块。"
                        : "待项目成员将任务添加到此模块。"}
                    </p>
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
                              {prio.label}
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
                                    moduleId: selectedModule.id,
                                    issueId: issue.id,
                                  })
                                }
                                title="从模块中移除"
                                aria-label={`移除 ${issue.identifier}`}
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
            </div>
          </aside>
        </div>
      )}

      {/* Create / Edit Module Modal */}
      <Modal
        open={modalOpen}
        onClose={() => {
          setModalOpen(false);
          setEditingModule(null);
          setFormError("");
        }}
        title={editingModule ? "编辑模块" : "新建模块"}
        description={
          editingModule
            ? "更新模块属性、负责人与目标交付日期。"
            : "创建功能模块以清晰组织相关任务与里程碑。"
        }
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
              取消
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="module-form"
              loading={createMutation.isPending || updateMutation.isPending}
            >
              {editingModule ? "保存更改" : "创建模块"}
            </Button>
          </>
        }
      >
        <form id="module-form" onSubmit={handleSubmit} className="space-y-4">
          <Input
            id="module-name"
            label="模块名称"
            placeholder="例如：身份认证与权限系统"
            value={form.name}
            maxLength={200}
            autoFocus
            onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
          />

          <div className="flex flex-col gap-1.5">
            <label htmlFor="module-description" className="text-12 font-medium text-secondary">
              描述
            </label>
            <textarea
              id="module-description"
              rows={3}
              placeholder="模块范围、关键目标或验收标准..."
              value={form.description}
              onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
              className="w-full rounded-md bg-surface-1 border border-subtle px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y scrollbar-sm"
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="flex flex-col gap-1.5">
              <label htmlFor="module-status" className="text-12 font-medium text-secondary">
                状态
              </label>
              <select
                id="module-status"
                value={form.status}
                onChange={(e) =>
                  setForm((f) => ({ ...f, status: e.target.value as ModuleStatus }))
                }
                className="w-full h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                <option value="planned">计划中</option>
                <option value="in_progress">进行中</option>
                <option value="paused">已暂停</option>
                <option value="completed">已完成</option>
                <option value="cancelled">已取消</option>
              </select>
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="module-lead" className="text-12 font-medium text-secondary">
                负责人
              </label>
              <select
                id="module-lead"
                value={form.lead_id}
                onChange={(e) => setForm((f) => ({ ...f, lead_id: e.target.value }))}
                className="w-full h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                <option value="">未指派</option>
                {members.map((m) => (
                  <option key={m.user_id} value={m.user_id}>
                    {getMemberName(m)} ({m.email || m.user?.email || m.role})
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              id="module-start-date"
              label="开始日期"
              type="date"
              value={form.start_date}
              onChange={(e) => setForm((f) => ({ ...f, start_date: e.target.value }))}
            />
            <Input
              id="module-target-date"
              label="目标日期"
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
        title="确认删除模块"
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>
              取消
            </Button>
            <Button
              variant="danger"
              loading={deleteMutation.isPending}
              onClick={() => {
                if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
              }}
            >
              确认删除
            </Button>
          </>
        }
      >
        <p className="text-13 text-secondary">
          确定要删除模块{" "}
          <span className="font-semibold text-primary">{deleteTarget?.name}</span>{" "}
          吗？此操作仅移除模块及任务关联，不会删除任务本身。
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
