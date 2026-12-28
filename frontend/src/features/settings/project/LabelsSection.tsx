import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus, Search, Tag, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Button, EmptyState, Input, Modal, Spinner } from "../../../components/ui";
import {
  ColorSwatchPicker,
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDate,
  isValidHexColor,
  STATE_LABEL_COLOR_PALETTE,
  type ProjectDetail,
  type ProjectDetailLabel,
} from "../constants";

export function LabelsSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const queryClient = useQueryClient();
  const canAdmin = project.access.can_admin;

  const labelsQuery = useQuery({
    queryKey: ["labels", workspaceId, project.id],
    queryFn: () =>
      api.getData<ProjectDetailLabel[]>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels`
      ),
    initialData: project.labels,
  });

  const labels = labelsQuery.data ?? [];

  const [search, setSearch] = useState("");
  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingLabel, setEditingLabel] = useState<ProjectDetailLabel | null>(null);
  const [labelName, setLabelName] = useState("");
  const [labelColor, setLabelColor] = useState<string>(STATE_LABEL_COLOR_PALETTE[2]);
  const [editorError, setEditorError] = useState("");

  const [deleteTarget, setDeleteTarget] = useState<ProjectDetailLabel | null>(null);
  const [deleteError, setDeleteError] = useState("");

  const filteredLabels = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return labels;
    return labels.filter((l) => l.name.toLowerCase().includes(q));
  }, [labels, search]);

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, project.id] });
  };

  const openCreate = () => {
    setEditingLabel(null);
    setLabelName("");
    setLabelColor(STATE_LABEL_COLOR_PALETTE[2]);
    setEditorError("");
    setEditorOpen(true);
  };

  const openEdit = (lbl: ProjectDetailLabel) => {
    setEditingLabel(lbl);
    setLabelName(lbl.name);
    setLabelColor(lbl.color);
    setEditorError("");
    setEditorOpen(true);
  };

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload = { name: labelName.trim(), color: labelColor.trim() };
      if (editingLabel) {
        return api.patchData<ProjectDetailLabel>(
          `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels/${editingLabel.id}`,
          payload
        );
      }
      return api.postData<ProjectDetailLabel>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels`,
        payload
      );
    },
    onSuccess: (saved) => {
      setEditorOpen(false);
      setFeedbackError("");
      setFeedbackSuccess(editingLabel ? `标签「${saved.name}」已更新。` : `标签「${saved.name}」已创建。`);
      invalidate();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "LABEL_EXISTS") {
        setEditorError("项目中已存在同名标签，请使用其他名称。");
        return;
      }
      setEditorError(err instanceof ApiError ? err.message : "保存标签失败。");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (labelId: string) =>
      api.delete(`/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels/${labelId}`),
    onSuccess: () => {
      const deletedName = deleteTarget?.name;
      setDeleteTarget(null);
      setDeleteError("");
      setFeedbackError("");
      setFeedbackSuccess(`已删除标签「${deletedName}」。`);
      invalidate();
    },
    onError: (err) => {
      setDeleteError(err instanceof ApiError ? err.message : "删除标签失败。");
    },
  });

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    setEditorError("");
    const trimmed = labelName.trim();
    if (!trimmed || trimmed.length > 60) {
      setEditorError("标签名称长度需在 1 到 60 个字符之间。");
      return;
    }
    if (!isValidHexColor(labelColor)) {
      setEditorError("请输入有效的 6 位 Hex 颜色值（例如 #3f76ff）。");
      return;
    }
    saveMutation.mutate();
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={`项目标签${labels.length > 0 ? `（${labels.length}）` : ""}`}
        description="使用彩色标签对工作项进行分类筛选，如 Bug、Feature、Docs、P0。"
        actions={
          canAdmin && (
            <Button variant="primary" size="sm" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              <span>新建标签</span>
            </Button>
          )
        }
      >
        {labelsQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label="加载标签" />
          </div>
        ) : labels.length === 0 ? (
          <EmptyState
            icon={<Tag className="h-5 w-5" />}
            title="暂无项目标签"
            description="创建标签后即可在工作项详情与看板筛选中使用。"
            action={
              canAdmin ? (
                <Button variant="primary" size="sm" onClick={openCreate}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>创建第一个标签</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="space-y-4">
            {labels.length > 5 && (
              <div className="max-w-xs">
                <Input
                  placeholder="搜索标签…"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  leftIcon={<Search className="h-3.5 w-3.5" />}
                />
              </div>
            )}

            {filteredLabels.length === 0 ? (
              <p className="py-6 text-center text-13 text-tertiary">没有匹配「{search}」的标签。</p>
            ) : (
              <ul className="divide-y divide-subtle rounded-lg border border-subtle overflow-hidden">
                {filteredLabels.map((lbl) => (
                  <li
                    key={lbl.id}
                    className="flex items-center justify-between gap-3 bg-surface-1 px-4 py-2.5 transition-colors hover:bg-layer-transparent-hover"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      <span
                        className="h-3 w-3 shrink-0 rounded-full ring-1 ring-black/10"
                        style={{ backgroundColor: lbl.color }}
                        aria-hidden="true"
                      />
                      <span className="truncate text-13 font-medium text-primary">{lbl.name}</span>
                      <code className="hidden rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary sm:inline">
                        {lbl.color}
                      </code>
                    </div>

                    <div className="flex items-center gap-3 shrink-0">
                      <span className="hidden text-11 text-tertiary sm:inline">
                        {formatDate(lbl.created_at)}
                      </span>
                      {canAdmin && (
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            onClick={() => openEdit(lbl)}
                            title="编辑标签"
                            aria-label={`编辑标签 ${lbl.name}`}
                            className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-layer-transparent-hover hover:text-icon-primary"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setDeleteError("");
                              setDeleteTarget(lbl);
                            }}
                            title="删除标签"
                            aria-label={`删除标签 ${lbl.name}`}
                            className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-danger-subtle hover:text-danger-primary"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </SettingsCard>

      {/* Create / Edit Label Modal */}
      <Modal
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        title={editingLabel ? `编辑标签：${editingLabel.name}` : "新建标签"}
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditorOpen(false)}>
              取消
            </Button>
            <Button
              type="submit"
              form="label-editor-form"
              variant="primary"
              loading={saveMutation.isPending}
            >
              {editingLabel ? "保存修改" : "创建标签"}
            </Button>
          </>
        }
      >
        <form id="label-editor-form" onSubmit={handleSave} className="space-y-4">
          <div className="flex items-center gap-2 rounded-lg border border-subtle bg-layer-1/50 px-3.5 py-2.5">
            <span className="text-12 text-tertiary">预览：</span>
            <span className="inline-flex items-center gap-1.5 rounded-full border border-subtle bg-surface-1 px-2.5 py-0.5 text-12 font-medium text-primary">
              <span
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: isValidHexColor(labelColor) ? labelColor : "#3f76ff" }}
              />
              {labelName.trim() || "标签名称"}
            </span>
          </div>

          <Input
            id="label-name"
            label="标签名称"
            placeholder="例如：Bug、性能优化、前端"
            maxLength={60}
            value={labelName}
            autoFocus
            onChange={(e) => setLabelName(e.target.value)}
            required
          />

          <ColorSwatchPicker
            label="标签颜色"
            colors={STATE_LABEL_COLOR_PALETTE}
            value={labelColor}
            onChange={setLabelColor}
            allowCustom
          />

          {editorError && <SettingsNotice variant="danger">{editorError}</SettingsNotice>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title="删除标签"
        description={
          <>
            确定要删除标签 <strong className="text-primary">{deleteTarget?.name}</strong> 吗？
            删除后该标签会从所有关联的工作项上自动移除。
          </>
        }
        confirmText="确认删除"
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
