import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  Calendar,
  CheckCircle2,
  Clock,
  Contrast,
  ExternalLink,
  Pencil,
  Plus,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import type { Cycle, CycleStatus, Issue, Project } from "../../types/api";
import { Badge, Button, EmptyState, Input, Modal, Spinner, cn } from "../../components/ui";

interface CycleWithStats extends Cycle {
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

type CycleFilter = "all" | CycleStatus;

const FILTER_TABS: { key: CycleFilter; label: string }[] = [
  { key: "all", label: "全部" },
  { key: "active", label: "进行中" },
  { key: "upcoming", label: "即将开始" },
  { key: "completed", label: "已完成" },
];

const STATUS_META: Record<
  CycleStatus,
  { label: string; badge: "info" | "warning" | "success"; icon: typeof Clock }
> = {
  active: { label: "进行中", badge: "info", icon: Contrast },
  upcoming: { label: "即将开始", badge: "warning", icon: Clock },
  completed: { label: "已完成", badge: "success", icon: CheckCircle2 },
};

const PRIORITY_META: Record<string, { label: string; className: string }> = {
  urgent: { label: "紧急", className: "text-danger-primary bg-danger-subtle" },
  high: { label: "高", className: "text-warning-primary bg-warning-subtle" },
  medium: { label: "中", className: "text-info-primary bg-info-subtle" },
  low: { label: "低", className: "text-tertiary bg-layer-2" },
  none: { label: "无", className: "text-tertiary bg-layer-2" },
};

function formatDateRange(start?: string | null, end?: string | null): string {
  if (!start && !end) return "未设置日期";
  if (start && end) return `${start} ~ ${end}`;
  if (start) return `${start} 起`;
  return `至 ${end}`;
}

function getProgress(cycle: CycleWithStats) {
  const total = cycle.total_issues ?? 0;
  const completed = cycle.completed_issues ?? 0;
  const started = cycle.started_issues ?? 0;
  const pending = Math.max(0, total - completed - started);
  const completedPct = total > 0 ? Math.round((completed / total) * 100) : 0;
  const startedPct = total > 0 ? Math.round((started / total) * 100) : 0;
  return { total, completed, started, pending, completedPct, startedPct };
}

interface CycleFormState {
  name: string;
  description: string;
  start_date: string;
  end_date: string;
  status: CycleStatus;
}

const EMPTY_FORM: CycleFormState = {
  name: "",
  description: "",
  start_date: "",
  end_date: "",
  status: "upcoming",
};

export function CyclesPage() {
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [filter, setFilter] = useState<CycleFilter>("all");
  const [selectedCycleId, setSelectedCycleId] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [editingCycle, setEditingCycle] = useState<CycleWithStats | null>(null);
  const [form, setForm] = useState<CycleFormState>(EMPTY_FORM);
  const [formError, setFormError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<CycleWithStats | null>(null);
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

  const cyclesQuery = useQuery({
    queryKey: ["cycles", wsId, projId],
    queryFn: async () => {
      const data = await api.getData<CycleWithStats[]>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/cycles`
      );
      return data ?? [];
    },
    enabled: Boolean(wsId && projId),
  });

  const cycles = cyclesQuery.data ?? [];

  const filteredCycles = useMemo(() => {
    if (filter === "all") return cycles;
    return cycles.filter((c) => c.status === filter);
  }, [cycles, filter]);

  const counts = useMemo(() => {
    const map: Record<CycleFilter, number> = {
      all: cycles.length,
      active: 0,
      upcoming: 0,
      completed: 0,
    };
    for (const c of cycles) {
      map[c.status] = (map[c.status] ?? 0) + 1;
    }
    return map;
  }, [cycles]);

  const selectedCycle = useMemo(
    () => cycles.find((c) => c.id === selectedCycleId) ?? null,
    [cycles, selectedCycleId]
  );

  // Close drawer on Escape when no modal is open
  useEffect(() => {
    if (!selectedCycleId || modalOpen || deleteTarget) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setSelectedCycleId(null);
        setAddPickerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [selectedCycleId, modalOpen, deleteTarget]);

  const cycleIssuesQuery = useQuery({
    queryKey: ["issues", wsId, projId, "cycle", selectedCycleId],
    queryFn: () =>
      api.getList<Issue>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/issues`,
        { cycle_id: selectedCycleId, limit: 200 }
      ),
    enabled: Boolean(wsId && projId && selectedCycleId),
  });

  const allIssuesQuery = useQuery({
    queryKey: ["issues", wsId, projId, "picker"],
    queryFn: () =>
      api.getList<Issue>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/issues`,
        { limit: 200, sort: "updated_desc" }
      ),
    enabled: Boolean(wsId && projId && selectedCycleId && addPickerOpen && canWrite),
  });

  const invalidateCyclesAndIssues = () => {
    void queryClient.invalidateQueries({ queryKey: ["cycles", wsId, projId] });
    void queryClient.invalidateQueries({ queryKey: ["issues", wsId, projId] });
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      name: string;
      description: string;
      start_date: string | null;
      end_date: string | null;
      status: CycleStatus;
    }) =>
      api.postData<CycleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/cycles`,
        payload
      ),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: ["cycles", wsId, projId] });
      setModalOpen(false);
      setEditingCycle(null);
      setForm(EMPTY_FORM);
      setFormError("");
      setSelectedCycleId(created.id);
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : "创建迭代失败，请重试。");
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
        start_date: string | null;
        end_date: string | null;
        status: CycleStatus;
      };
    }) =>
      api.patchData<CycleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/cycles/${id}`,
        payload
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["cycles", wsId, projId] });
      setModalOpen(false);
      setEditingCycle(null);
      setForm(EMPTY_FORM);
      setFormError("");
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : "更新迭代失败，请重试。");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) =>
      api.delete(`/api/v1/workspaces/${wsId}/projects/${projId}/cycles/${id}`),
    onSuccess: (_, id) => {
      void queryClient.invalidateQueries({ queryKey: ["cycles", wsId, projId] });
      void queryClient.invalidateQueries({ queryKey: ["issues", wsId, projId] });
      if (selectedCycleId === id) {
        setSelectedCycleId(null);
        setAddPickerOpen(false);
      }
      setDeleteTarget(null);
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : "删除迭代失败。");
      setDeleteTarget(null);
    },
  });

  const addIssueMutation = useMutation({
    mutationFn: ({ cycleId, issueId }: { cycleId: string; issueId: string }) =>
      api.postData<CycleWithStats>(
        `/api/v1/workspaces/${wsId}/projects/${projId}/cycles/${cycleId}/issues/${issueId}`
      ),
    onSuccess: () => {
      setActionError("");
      invalidateCyclesAndIssues();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : "添加任务到迭代失败。");
    },
  });

  const removeIssueMutation = useMutation({
    mutationFn: ({ cycleId, issueId }: { cycleId: string; issueId: string }) =>
      api.delete(
        `/api/v1/workspaces/${wsId}/projects/${projId}/cycles/${cycleId}/issues/${issueId}`
      ),
    onSuccess: () => {
      setActionError("");
      invalidateCyclesAndIssues();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : "移除任务失败。");
    },
  });

  const openCreateModal = () => {
    setEditingCycle(null);
    setForm(EMPTY_FORM);
    setFormError("");
    setModalOpen(true);
  };

  const openEditModal = (cycle: CycleWithStats) => {
    setEditingCycle(cycle);
    setForm({
      name: cycle.name,
      description: cycle.description || "",
      start_date: cycle.start_date || "",
      end_date: cycle.end_date || "",
      status: cycle.status,
    });
    setFormError("");
    setModalOpen(true);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormError("");
    const name = form.name.trim();
    if (!name) {
      setFormError("请输入迭代名称。");
      return;
    }
    if (name.length > 200) {
      setFormError("迭代名称不能超过 200 个字符。");
      return;
    }
    if (form.start_date && form.end_date && form.end_date < form.start_date) {
      setFormError("结束日期不能早于开始日期。");
      return;
    }
    const payload = {
      name,
      description: form.description.trim(),
      start_date: form.start_date || null,
      end_date: form.end_date || null,
      status: form.status,
    };
    if (editingCycle) {
      updateMutation.mutate({ id: editingCycle.id, payload });
    } else {
      createMutation.mutate(payload);
    }
  };

  const cycleIssues = cycleIssuesQuery.data?.data ?? [];
  const cycleIssuesTotal = cycleIssuesQuery.data?.meta?.total ?? cycleIssues.length;
  const allPickerIssues = allIssuesQuery.data?.data ?? [];
  const allPickerIssuesTotal = allIssuesQuery.data?.meta?.total ?? allPickerIssues.length;
  const cycleIssueIds = useMemo(
    () => new Set(cycleIssues.map((i) => i.id)),
    [cycleIssues]
  );

  const availableIssues = useMemo(() => {
    const q = issueSearch.trim().toLowerCase();
    return allPickerIssues.filter((issue) => {
      if (cycleIssueIds.has(issue.id)) return false;
      if (!q) return true;
      return (
        issue.title.toLowerCase().includes(q) ||
        issue.identifier.toLowerCase().includes(q)
      );
    });
  }, [allIssuesQuery.data, cycleIssueIds, issueSearch]);

  if (!wsId || !projId) {
    return (
      <div className="p-8">
        <EmptyState
          icon={<Contrast className="h-5 w-5" />}
          title="未选择项目"
          description="请从左侧导航栏选择一个项目以管理迭代。"
        />
      </div>
    );
  }

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Top toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-6 py-4 border-b border-subtle bg-surface-1 shrink-0">
        <div className="flex items-center gap-3 min-w-0">
          <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent-subtle text-accent-primary shrink-0">
            <Contrast className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h1 className="text-16 font-semibold text-primary truncate">迭代</h1>
              <Badge variant="neutral" size="sm">
                {cycles.length}
              </Badge>
            </div>
            <p className="text-12 text-tertiary truncate">规划冲刺周期并追踪任务完成进度</p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          {/* Status filter tabs */}
          <div
            role="tablist"
            aria-label="迭代状态筛选"
            className="inline-flex items-center rounded-lg bg-layer-1 border border-subtle p-0.5"
          >
            {FILTER_TABS.map((tab) => {
              const active = filter === tab.key;
              return (
                <button
                  key={tab.key}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => setFilter(tab.key)}
                  className={cn(
                    "inline-flex items-center gap-1.5 rounded-md px-2.5 h-7 text-12 font-medium transition-colors",
                    active
                      ? "bg-surface-1 text-primary shadow-raised-100"
                      : "text-secondary hover:text-primary"
                  )}
                >
                  <span>{tab.label}</span>
                  <span
                    className={cn(
                      "rounded-full px-1.5 text-10 leading-4",
                      active ? "bg-accent-subtle text-accent-primary" : "bg-layer-2 text-tertiary"
                    )}
                  >
                    {counts[tab.key]}
                  </span>
                </button>
              );
            })}
          </div>

          {canWrite && (
            <Button variant="primary" size="md" onClick={openCreateModal}>
              <Plus className="h-4 w-4" />
              <span>新建迭代</span>
            </Button>
          )}
        </div>
      </div>

      {/* Main content */}
      <div className="flex-1 overflow-y-auto scrollbar-sm p-6 bg-canvas">
        {actionError && !selectedCycle && (
          <div className="mb-4 flex items-center justify-between gap-2 rounded-lg border border-danger-strong/40 bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
            <span className="inline-flex items-center gap-2">
              <AlertCircle className="h-4 w-4 shrink-0" />
              {actionError}
            </span>
            <button
              type="button"
              onClick={() => setActionError("")}
              className="text-danger-primary hover:opacity-80"
              aria-label="关闭提示"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {cyclesQuery.isLoading ? (
          <div className="flex items-center justify-center py-20">
            <Spinner size="lg" label="正在加载迭代..." />
          </div>
        ) : cyclesQuery.isError ? (
          <EmptyState
            icon={<AlertCircle className="h-5 w-5 text-danger-primary" />}
            title="加载迭代失败"
            description={
              cyclesQuery.error instanceof ApiError
                ? cyclesQuery.error.message
                : "无法获取项目迭代列表，请稍后重试。"
            }
            action={
              <Button variant="secondary" onClick={() => void cyclesQuery.refetch()}>
                重新加载
              </Button>
            }
          />
        ) : filteredCycles.length === 0 ? (
          <EmptyState
            icon={<Contrast className="h-5 w-5" />}
            title={filter === "all" ? "暂无迭代" : `暂无${STATUS_META[filter].label}的迭代`}
            description={
              filter === "all"
                ? "创建第一个迭代，将任务按时间盒组织并追踪燃尽进度。"
                : "可以切换其他状态标签或创建一个新迭代。"
            }
            action={
              canWrite ? (
                <Button variant="primary" onClick={openCreateModal}>
                  <Plus className="h-4 w-4" />
                  <span>新建迭代</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4 max-w-7xl">
            {filteredCycles.map((cycle) => {
              const meta = STATUS_META[cycle.status];
              const StatusIcon = meta.icon;
              const progress = getProgress(cycle);
              const isSelected = cycle.id === selectedCycleId;

              return (
                <div
                  key={cycle.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => {
                    setActionError("");
                    setSelectedCycleId(cycle.id);
                    setAddPickerOpen(false);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      setActionError("");
                      setSelectedCycleId(cycle.id);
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
                  {/* Card header */}
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2 flex-wrap">
                        <Badge variant={meta.badge} size="sm">
                          <StatusIcon className="h-3 w-3" />
                          <span>{meta.label}</span>
                        </Badge>
                      </div>
                      <h3 className="mt-2 text-15 font-semibold text-primary truncate group-hover:text-accent-primary transition-colors">
                        {cycle.name}
                      </h3>
                    </div>

                    {canWrite && (
                      <div
                        className="flex items-center gap-0.5 opacity-80 sm:opacity-0 sm:group-hover:opacity-100 sm:focus-within:opacity-100 transition-opacity shrink-0"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <button
                          type="button"
                          onClick={() => openEditModal(cycle)}
                          title="编辑迭代"
                          aria-label={`编辑 ${cycle.name}`}
                          className="rounded-md p-1.5 text-icon-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setDeleteTarget(cycle)}
                          title="删除迭代"
                          aria-label={`删除 ${cycle.name}`}
                          className="rounded-md p-1.5 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle transition-colors"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    )}
                  </div>

                  {/* Description */}
                  {cycle.description ? (
                    <p className="mt-1.5 text-12 text-secondary line-clamp-2 min-h-[2.25rem]">
                      {cycle.description}
                    </p>
                  ) : (
                    <p className="mt-1.5 text-12 text-tertiary italic min-h-[2.25rem]">
                      暂无描述
                    </p>
                  )}

                  {/* Date range */}
                  <div className="mt-3 flex items-center gap-1.5 text-12 text-tertiary">
                    <Calendar className="h-3.5 w-3.5 shrink-0" />
                    <span className="font-code text-11">
                      {formatDateRange(cycle.start_date, cycle.end_date)}
                    </span>
                  </div>

                  {/* Progress section */}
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
                    <div
                      className="flex h-2 w-full overflow-hidden rounded-full bg-layer-2"
                      aria-label={`已完成 ${progress.completedPct}%，进行中 ${progress.startedPct}%`}
                    >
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

      {/* Cycle detail slide-over drawer */}
      {selectedCycle && (
        <div className="fixed inset-0 z-40 flex justify-end">
          <div
            className="fixed inset-0 bg-backdrop backdrop-blur-[1px]"
            onClick={() => {
              setSelectedCycleId(null);
              setAddPickerOpen(false);
            }}
            aria-hidden="true"
          />
          <aside
            role="dialog"
            aria-modal="true"
            aria-label={`${selectedCycle.name} 详情`}
            className="relative z-10 flex h-full w-full max-w-xl flex-col bg-surface-1 border-l border-subtle shadow-overlay-200"
          >
            {/* Drawer header */}
            <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-subtle shrink-0">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2 flex-wrap">
                  <Badge variant={STATUS_META[selectedCycle.status].badge} size="sm">
                    {STATUS_META[selectedCycle.status].label}
                  </Badge>
                  <span className="inline-flex items-center gap-1 text-11 font-code text-tertiary">
                    <Calendar className="h-3 w-3" />
                    {formatDateRange(selectedCycle.start_date, selectedCycle.end_date)}
                  </span>
                </div>
                <h2 className="mt-2 text-18 font-semibold text-primary break-words">
                  {selectedCycle.name}
                </h2>
                {selectedCycle.description && (
                  <p className="mt-1 text-13 text-secondary whitespace-pre-wrap">
                    {selectedCycle.description}
                  </p>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {canWrite && (
                  <>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => openEditModal(selectedCycle)}
                      title="编辑迭代"
                      aria-label="编辑迭代"
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      onClick={() => setDeleteTarget(selectedCycle)}
                      title="删除迭代"
                      aria-label="删除迭代"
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
                    setSelectedCycleId(null);
                    setAddPickerOpen(false);
                  }}
                  aria-label="关闭详情"
                >
                  <X className="h-4 w-4" />
                </Button>
              </div>
            </div>

            {/* Drawer body */}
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

              {/* Progress breakdown */}
              {(() => {
                const progress = getProgress(selectedCycle);
                return (
                  <div className="rounded-xl bg-layer-1 border border-subtle p-4 space-y-3">
                    <div className="flex items-center justify-between">
                      <span className="text-12 font-semibold text-primary">进度概览</span>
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

              {/* Issues list header + add issue picker */}
              <div className="space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <h3 className="text-13 font-semibold text-primary">迭代任务</h3>
                    <Badge variant="neutral" size="sm">
                      {cycleIssuesTotal > cycleIssues.length
                        ? `${cycleIssues.length} / ${cycleIssuesTotal}`
                        : cycleIssues.length}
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

                {/* Inline searchable issue picker */}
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
                                  cycleId: selectedCycle.id,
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

                {/* Assigned issues */}
                {cycleIssuesTotal > cycleIssues.length && (
                  <p className="text-11 text-warning-primary">
                    当前仅展示前 {cycleIssues.length} 条任务（共 {cycleIssuesTotal} 条），其余任务请在任务列表中使用迭代筛选查看。
                  </p>
                )}
                {cycleIssuesQuery.isLoading ? (
                  <div className="flex items-center justify-center py-10">
                    <Spinner size="md" label="加载迭代任务..." />
                  </div>
                ) : cycleIssues.length === 0 ? (
                  <div className="rounded-xl border border-dashed border-subtle bg-layer-1/50 px-4 py-10 text-center">
                    <p className="text-13 font-medium text-secondary">此迭代暂无任务</p>
                    <p className="mt-1 text-12 text-tertiary">
                      {canWrite
                        ? "点击上方“添加任务”将项目任务加入本迭代。"
                        : "待项目成员将任务添加到本迭代。"}
                    </p>
                  </div>
                ) : (
                  <div className="rounded-lg border border-subtle bg-surface-1 overflow-hidden">
                    {cycleIssues.map((issue) => {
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
                                    cycleId: selectedCycle.id,
                                    issueId: issue.id,
                                  })
                                }
                                title="从迭代中移除"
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

      {/* Create / Edit Cycle Modal */}
      <Modal
        open={modalOpen}
        onClose={() => {
          setModalOpen(false);
          setEditingCycle(null);
          setFormError("");
        }}
        title={editingCycle ? "编辑迭代" : "新建迭代"}
        description={
          editingCycle
            ? "修改迭代信息、时间范围与当前状态。"
            : "创建一个新的时间盒迭代用于组织冲刺任务。"
        }
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => {
                setModalOpen(false);
                setEditingCycle(null);
                setFormError("");
              }}
            >
              取消
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="cycle-form"
              loading={createMutation.isPending || updateMutation.isPending}
            >
              {editingCycle ? "保存更改" : "创建迭代"}
            </Button>
          </>
        }
      >
        <form id="cycle-form" onSubmit={handleSubmit} className="space-y-4">
          <Input
            id="cycle-name"
            label="迭代名称"
            placeholder="例如：Sprint 12 - 核心体验优化"
            value={form.name}
            maxLength={200}
            autoFocus
            onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
          />

          <div className="flex flex-col gap-1.5">
            <label htmlFor="cycle-description" className="text-12 font-medium text-secondary">
              描述
            </label>
            <textarea
              id="cycle-description"
              rows={3}
              placeholder="本迭代的目标、里程碑或备注..."
              value={form.description}
              onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
              className="w-full rounded-md bg-surface-1 border border-subtle px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y scrollbar-sm"
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <Input
              id="cycle-start-date"
              label="开始日期"
              type="date"
              value={form.start_date}
              onChange={(e) => setForm((f) => ({ ...f, start_date: e.target.value }))}
            />
            <Input
              id="cycle-end-date"
              label="结束日期"
              type="date"
              value={form.end_date}
              onChange={(e) => setForm((f) => ({ ...f, end_date: e.target.value }))}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="cycle-status" className="text-12 font-medium text-secondary">
              状态
            </label>
            <select
              id="cycle-status"
              value={form.status}
              onChange={(e) =>
                setForm((f) => ({ ...f, status: e.target.value as CycleStatus }))
              }
              className="w-full h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              <option value="upcoming">即将开始</option>
              <option value="active">进行中</option>
              <option value="completed">已完成</option>
            </select>
          </div>

          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
        </form>
      </Modal>

      {/* Delete Confirmation Modal */}
      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title="确认删除迭代"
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
          确定要删除迭代{" "}
          <span className="font-semibold text-primary">{deleteTarget?.name}</span>{" "}
          吗？此操作仅移除迭代及任务关联，不会删除任务本身。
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
