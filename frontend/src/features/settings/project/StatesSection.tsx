import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus, Star, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { StateGroup } from "../../../types/api";
import { Badge, Button, Input, Modal, Spinner } from "../../../components/ui";
import {
  ColorSwatchPicker,
  SettingsCard,
  SettingsNotice,
  StateGroupIcon,
  ToggleSwitch,
} from "../SettingsComponents";
import {
  isValidHexColor,
  STATE_GROUP_META,
  STATE_GROUP_ORDER,
  STATE_LABEL_COLOR_PALETTE,
  type ProjectDetail,
  type ProjectDetailState,
} from "../constants";

export function StatesSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const queryClient = useQueryClient();
  const canAdmin = project.access.can_admin;

  const statesQuery = useQuery({
    queryKey: ["states", workspaceId, project.id],
    queryFn: () =>
      api.getData<ProjectDetailState[]>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states`
      ),
    initialData: project.states,
  });

  const states = statesQuery.data ?? [];

  const grouped = useMemo(() => {
    const map = new Map<StateGroup, ProjectDetailState[]>();
    for (const g of STATE_GROUP_ORDER) map.set(g, []);
    for (const st of states) {
      const list = map.get(st.state_group) ?? [];
      list.push(st);
      map.set(st.state_group, list);
    }
    return map;
  }, [states]);

  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");

  // Create / Edit modal state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingState, setEditingState] = useState<ProjectDetailState | null>(null);
  const [stateName, setStateName] = useState("");
  const [stateGroup, setStateGroup] = useState<StateGroup>("unstarted");
  const [stateColor, setStateColor] = useState(STATE_GROUP_META.unstarted.defaultColor);
  const [stateIsDefault, setStateIsDefault] = useState(false);
  const [editorError, setEditorError] = useState("");

  // Safe Delete modal state
  const [deleteTarget, setDeleteTarget] = useState<ProjectDetailState | null>(null);
  const [targetStateId, setTargetStateId] = useState("");
  const [requiresMigration, setRequiresMigration] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  const remainingStates = useMemo(
    () => (deleteTarget ? states.filter((s) => s.id !== deleteTarget.id) : []),
    [states, deleteTarget]
  );

  const invalidateProjectMeta = () => {
    void queryClient.invalidateQueries({ queryKey: ["states", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, project.id] });
  };

  const openCreate = (defaultGroup: StateGroup = "unstarted") => {
    setEditingState(null);
    setStateName("");
    setStateGroup(defaultGroup);
    setStateColor(STATE_GROUP_META[defaultGroup].defaultColor);
    setStateIsDefault(false);
    setEditorError("");
    setEditorOpen(true);
  };

  const openEdit = (st: ProjectDetailState) => {
    setEditingState(st);
    setStateName(st.name);
    setStateGroup(st.state_group);
    setStateColor(st.color);
    setStateIsDefault(st.is_default);
    setEditorError("");
    setEditorOpen(true);
  };

  const openDelete = (st: ProjectDetailState) => {
    setDeleteTarget(st);
    setTargetStateId("");
    setRequiresMigration(false);
    setDeleteError("");
  };

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload = {
        name: stateName.trim(),
        state_group: stateGroup,
        color: stateColor.trim(),
        is_default: stateIsDefault,
      };
      if (editingState) {
        return api.patchData<ProjectDetailState>(
          `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${editingState.id}`,
          payload
        );
      }
      return api.postData<ProjectDetailState>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states`,
        payload
      );
    },
    onSuccess: (saved) => {
      setEditorOpen(false);
      setFeedbackError("");
      setFeedbackSuccess(editingState ? `状态「${saved.name}」已更新。` : `状态「${saved.name}」已创建。`);
      invalidateProjectMeta();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "STATE_EXISTS") {
        setEditorError("项目中已存在同名状态，请使用其他名称。");
        return;
      }
      setEditorError(err instanceof ApiError ? err.message : "保存状态失败。");
    },
  });

  const setDefaultMutation = useMutation({
    mutationFn: (st: ProjectDetailState) =>
      api.patchData<ProjectDetailState>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${st.id}`,
        { is_default: true }
      ),
    onSuccess: (saved) => {
      setFeedbackError("");
      setFeedbackSuccess(`已将「${saved.name}」设为新建工作项的默认状态。`);
      invalidateProjectMeta();
    },
    onError: (err) => {
      setFeedbackSuccess("");
      setFeedbackError(err instanceof ApiError ? err.message : "设置默认状态失败。");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: ({ stateId, migrateTo }: { stateId: string; migrateTo?: string }) =>
      api.delete(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${stateId}`,
        migrateTo ? { target_state_id: migrateTo } : undefined
      ),
    onSuccess: () => {
      const deletedName = deleteTarget?.name;
      setDeleteTarget(null);
      setTargetStateId("");
      setRequiresMigration(false);
      setDeleteError("");
      setFeedbackError("");
      setFeedbackSuccess(
        targetStateId
          ? `已删除状态「${deletedName}」，相关工作项已原子迁移至目标状态。`
          : `已删除状态「${deletedName}」。`
      );
      invalidateProjectMeta();
    },
    onError: (err) => {
      if (err instanceof ApiError) {
        if (err.code === "STATE_IN_USE") {
          setRequiresMigration(true);
          if (!targetStateId && remainingStates[0]) {
            setTargetStateId(remainingStates[0].id);
          }
          setDeleteError("该状态仍被现有工作项使用。请在下方选择目标状态，系统将在删除时原子迁移这些工作项。");
          return;
        }
        if (err.code === "LAST_STATE") {
          setDeleteError("项目至少需要保留一个状态，无法删除最后一个状态。");
          return;
        }
        setDeleteError(err.message);
        return;
      }
      setDeleteError("删除状态失败，请稍后重试。");
    },
  });

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    setEditorError("");
    const trimmed = stateName.trim();
    if (!trimmed || trimmed.length > 60) {
      setEditorError("状态名称长度需在 1 到 60 个字符之间。");
      return;
    }
    if (!isValidHexColor(stateColor)) {
      setEditorError("请输入有效的 6 位 Hex 颜色值（例如 #3f76ff）。");
      return;
    }
    saveMutation.mutate();
  };

  const handleConfirmDelete = () => {
    if (!deleteTarget) return;
    setDeleteError("");
    if (requiresMigration && !targetStateId) {
      setDeleteError("请选择一个目标状态以迁移原有工作项。");
      return;
    }
    deleteMutation.mutate({
      stateId: deleteTarget.id,
      migrateTo: targetStateId || undefined,
    });
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={`工作项状态流${states.length > 0 ? `（${states.length}）` : ""}`}
        description="按状态分组管理项目生命周期。点击星标可将某状态设为新建工作项的默认状态。"
        actions={
          canAdmin && (
            <Button variant="primary" size="sm" onClick={() => openCreate("unstarted")}>
              <Plus className="h-3.5 w-3.5" />
              <span>新建状态</span>
            </Button>
          )
        }
      >
        {statesQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label="加载状态流" />
          </div>
        ) : (
          <div className="space-y-5">
            {STATE_GROUP_ORDER.map((groupKey) => {
              const meta = STATE_GROUP_META[groupKey];
              const groupStates = grouped.get(groupKey) ?? [];

              return (
                <div
                  key={groupKey}
                  className="rounded-lg border border-subtle bg-layer-1/30 overflow-hidden"
                >
                  <div className="flex items-center justify-between gap-2 border-b border-subtle bg-layer-1/70 px-4 py-2.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <StateGroupIcon group={groupKey} color={meta.defaultColor} />
                      <span className="text-13 font-semibold text-primary">{meta.label}</span>
                      <Badge variant="neutral" size="sm">
                        {groupStates.length}
                      </Badge>
                      <span className="hidden text-12 text-tertiary sm:inline truncate">
                        {meta.description}
                      </span>
                    </div>
                    {canAdmin && (
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => openCreate(groupKey)}
                      >
                        <Plus className="h-3 w-3" />
                        <span>添加</span>
                      </Button>
                    )}
                  </div>

                  {groupStates.length === 0 ? (
                    <div className="px-4 py-3 text-12 text-tertiary">该分组暂无状态。</div>
                  ) : (
                    <ul className="divide-y divide-subtle bg-surface-1">
                      {groupStates.map((st) => {
                        const isOnlyState = states.length <= 1;
                        return (
                          <li
                            key={st.id}
                            className="flex items-center justify-between gap-3 px-4 py-2.5 transition-colors hover:bg-layer-transparent-hover"
                          >
                            <div className="flex items-center gap-3 min-w-0">
                              <span
                                className="h-3 w-3 shrink-0 rounded-full ring-1 ring-black/10"
                                style={{ backgroundColor: st.color }}
                                aria-hidden="true"
                              />
                              <span className="truncate text-13 font-medium text-primary">
                                {st.name}
                              </span>
                              <code className="hidden rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary sm:inline">
                                {st.color}
                              </code>
                              {st.is_default && (
                                <Badge variant="accent" size="sm">
                                  默认
                                </Badge>
                              )}
                            </div>

                            {canAdmin && (
                              <div className="flex items-center gap-1 shrink-0">
                                <button
                                  type="button"
                                  disabled={st.is_default || setDefaultMutation.isPending}
                                  onClick={() => setDefaultMutation.mutate(st)}
                                  title={st.is_default ? "当前默认状态" : "设为默认状态"}
                                  aria-label={
                                    st.is_default
                                      ? `${st.name} 是默认状态`
                                      : `将 ${st.name} 设为默认状态`
                                  }
                                  className={`rounded-md p-1.5 transition-colors ${
                                    st.is_default
                                      ? "text-warning-primary cursor-default"
                                      : "text-icon-tertiary hover:bg-layer-transparent-hover hover:text-warning-primary"
                                  }`}
                                >
                                  <Star
                                    className="h-3.5 w-3.5"
                                    fill={st.is_default ? "currentColor" : "none"}
                                  />
                                </button>
                                <button
                                  type="button"
                                  onClick={() => openEdit(st)}
                                  title="编辑状态"
                                  aria-label={`编辑状态 ${st.name}`}
                                  className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-layer-transparent-hover hover:text-icon-primary"
                                >
                                  <Pencil className="h-3.5 w-3.5" />
                                </button>
                                <button
                                  type="button"
                                  disabled={isOnlyState}
                                  onClick={() => openDelete(st)}
                                  title={isOnlyState ? "至少保留一个状态" : "删除状态"}
                                  aria-label={`删除状态 ${st.name}`}
                                  className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-danger-subtle hover:text-danger-primary disabled:cursor-not-allowed disabled:opacity-40"
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              </div>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </SettingsCard>

      {/* Create / Edit State Modal */}
      <Modal
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        title={editingState ? `编辑状态：${editingState.name}` : "新建状态"}
        description="配置状态名称、所属生命周期分组与标识颜色。"
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditorOpen(false)}>
              取消
            </Button>
            <Button
              type="submit"
              form="state-editor-form"
              variant="primary"
              loading={saveMutation.isPending}
            >
              {editingState ? "保存修改" : "创建状态"}
            </Button>
          </>
        }
      >
        <form id="state-editor-form" onSubmit={handleSave} className="space-y-4">
          <Input
            id="state-name"
            label="状态名称"
            placeholder="例如：代码评审中"
            maxLength={60}
            value={stateName}
            autoFocus
            onChange={(e) => setStateName(e.target.value)}
            required
          />

          <div className="space-y-1.5">
            <label htmlFor="state-group" className="block text-12 font-medium text-secondary">
              所属分组
            </label>
            <select
              id="state-group"
              value={stateGroup}
              onChange={(e) => setStateGroup(e.target.value as StateGroup)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              {STATE_GROUP_ORDER.map((g) => (
                <option key={g} value={g}>
                  {STATE_GROUP_META[g].label}
                </option>
              ))}
            </select>
          </div>

          <ColorSwatchPicker
            label="状态颜色"
            colors={STATE_LABEL_COLOR_PALETTE}
            value={stateColor}
            onChange={setStateColor}
            allowCustom
          />

          <div className="rounded-lg border border-subtle bg-layer-1/40 px-3.5 py-3">
            <ToggleSwitch
              id="state-default-toggle"
              checked={stateIsDefault}
              onChange={setStateIsDefault}
              label="设为默认状态"
              description="新建工作项且未指定状态时将自动归入此状态。"
            />
          </div>

          {editorError && <SettingsNotice variant="danger">{editorError}</SettingsNotice>}
        </form>
      </Modal>

      {/* Safe Delete State Modal (with atomic migration on STATE_IN_USE) */}
      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title={`删除状态：${deleteTarget?.name ?? ""}`}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)} disabled={deleteMutation.isPending}>
              取消
            </Button>
            <Button
              variant="danger"
              loading={deleteMutation.isPending}
              disabled={remainingStates.length === 0 || (requiresMigration && !targetStateId)}
              onClick={handleConfirmDelete}
            >
              {targetStateId ? "迁移并删除" : "确认删除"}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          {remainingStates.length === 0 ? (
            <SettingsNotice variant="danger">
              项目至少需要保留一个状态，无法删除最后一个状态（LAST_STATE）。
            </SettingsNotice>
          ) : (
            <>
              <p className="text-13 text-secondary leading-relaxed">
                确定要删除状态{" "}
                <strong className="text-primary">{deleteTarget?.name}</strong> 吗？
                {deleteTarget?.is_default && (
                  <span className="mt-1 block text-12 text-warning-primary">
                    提示：该状态当前是默认状态，删除后系统会自动将默认标记转移至目标状态或下一个可用状态。
                  </span>
                )}
              </p>

              <div className="space-y-1.5">
                <label
                  htmlFor="delete-state-target"
                  className="block text-12 font-medium text-secondary"
                >
                  {requiresMigration
                    ? "迁移现有工作项至（必选）"
                    : "迁移现有工作项至（可选，若该状态正在被使用则必填）"}
                </label>
                <select
                  id="delete-state-target"
                  value={targetStateId}
                  onChange={(e) => {
                    setTargetStateId(e.target.value);
                    if (e.target.value) setDeleteError("");
                  }}
                  className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                >
                  {!requiresMigration && <option value="">不指定（仅当无工作项引用时删除）</option>}
                  {remainingStates.map((st) => (
                    <option key={st.id} value={st.id}>
                      {st.name}（{STATE_GROUP_META[st.state_group].label.split(" ")[0]}）
                    </option>
                  ))}
                </select>
              </div>
            </>
          )}

          {deleteError && <SettingsNotice variant="danger">{deleteError}</SettingsNotice>}
        </div>
      </Modal>
    </div>
  );
}
