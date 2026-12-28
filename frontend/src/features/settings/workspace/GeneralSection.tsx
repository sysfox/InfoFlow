import { useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Save, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { Workspace } from "../../../types/api";
import { Avatar, Button, Input } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import { formatDate } from "../constants";

export function GeneralSection({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const role = workspace.role;
  const canEdit = role === "owner" || role === "admin";
  const isOwner = role === "owner";

  const [name, setName] = useState(workspace.name);
  const [slug, setSlug] = useState(workspace.slug);
  const [description, setDescription] = useState(workspace.description ?? "");
  const [error, setError] = useState("");
  const [success, setSuccess] = useState("");
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  useEffect(() => {
    setName(workspace.name);
    setSlug(workspace.slug);
    setDescription(workspace.description ?? "");
  }, [workspace.id, workspace.name, workspace.slug, workspace.description]);

  const isDirty =
    name.trim() !== workspace.name ||
    slug.trim().toLowerCase() !== workspace.slug ||
    description.trim() !== (workspace.description ?? "");

  const updateMutation = useMutation({
    mutationFn: (payload: { name: string; slug: string; description: string }) =>
      api.patchData<Workspace>(`/api/v1/workspaces/${workspace.id}`, payload),
    onSuccess: (updated) => {
      setError("");
      setSuccess("工作区信息已保存。");
      queryClient.setQueryData(["workspace", workspace.id], updated);
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "SLUG_TAKEN") {
          setError("该工作区 Slug 已被占用，请换一个。");
          return;
        }
        setError(err.message);
      } else {
        setError("保存失败，请稍后重试。");
      }
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.delete(`/api/v1/workspaces/${workspace.id}`),
    onSuccess: async () => {
      setDeleteOpen(false);
      queryClient.removeQueries({ queryKey: ["workspace", workspace.id] });
      queryClient.removeQueries({ queryKey: ["projects", workspace.id] });
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      navigate("/", { replace: true });
    },
    onError: (err) => {
      setDeleteError(err instanceof ApiError ? err.message : "删除工作区失败。");
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canEdit) return;
    setError("");
    setSuccess("");

    const trimmedName = name.trim();
    const trimmedSlug = slug.trim().toLowerCase();
    const trimmedDesc = description.trim();

    if (!trimmedName || trimmedName.length > 120) {
      setError("工作区名称长度需在 1 到 120 个字符之间。");
      return;
    }
    if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(trimmedSlug) || trimmedSlug.length < 2 || trimmedSlug.length > 64) {
      setError("Slug 需为 2-64 位小写字母、数字或内部连字符（不能以连字符开头或结尾）。");
      return;
    }
    if (trimmedDesc.length > 1000) {
      setError("描述长度不能超过 1000 个字符。");
      return;
    }

    updateMutation.mutate({
      name: trimmedName,
      slug: trimmedSlug,
      description: trimmedDesc,
    });
  };

  return (
    <div className="space-y-6">
      {!canEdit && (
        <SettingsNotice variant="warning" title="只读视图">
          只有工作区 Owner 或 Admin 可以修改工作区基本信息。
        </SettingsNotice>
      )}

      <form onSubmit={handleSubmit}>
        <SettingsCard
          title="常规信息"
          description="配置工作区名称、访问标识（Slug）及简介。"
          footer={
            <>
              <span className="text-12 text-tertiary">
                创建于 {formatDate(workspace.created_at)}
              </span>
              {canEdit && (
                <div className="flex items-center gap-2">
                  {isDirty && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        setName(workspace.name);
                        setSlug(workspace.slug);
                        setDescription(workspace.description ?? "");
                        setError("");
                        setSuccess("");
                      }}
                    >
                      重置
                    </Button>
                  )}
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    loading={updateMutation.isPending}
                    disabled={!isDirty}
                  >
                    <Save className="h-3.5 w-3.5" />
                    <span>保存更改</span>
                  </Button>
                </div>
              )}
            </>
          }
        >
          <div className="space-y-5">
            <div className="flex items-center gap-4">
              <Avatar
                name={name || workspace.name}
                color="var(--bg-accent-primary)"
                size="lg"
                shape="square"
                className="h-12 w-12 text-16"
              />
              <div className="min-w-0">
                <p className="truncate text-14 font-semibold text-primary">
                  {name || workspace.name}
                </p>
                <p className="text-12 font-code text-tertiary">/{slug || workspace.slug}</p>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Input
                id="ws-settings-name"
                label="工作区名称"
                value={name}
                disabled={!canEdit}
                maxLength={120}
                onChange={(e) => {
                  setName(e.target.value);
                  setSuccess("");
                }}
                placeholder="例如：核心研发团队"
                required
              />
              <Input
                id="ws-settings-slug"
                label="URL Slug"
                value={slug}
                disabled={!canEdit}
                maxLength={64}
                onChange={(e) => {
                  setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""));
                  setSuccess("");
                }}
                hint="2-64 位小写字母、数字或连字符"
                placeholder="acme-engineering"
                className="font-code"
                required
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="ws-settings-desc" className="text-12 font-medium text-secondary">
                工作区描述
              </label>
              <textarea
                id="ws-settings-desc"
                rows={3}
                value={description}
                disabled={!canEdit}
                maxLength={1000}
                onChange={(e) => {
                  setDescription(e.target.value);
                  setSuccess("");
                }}
                placeholder="简要说明此工作区的用途、团队范围或协作规范…"
                className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle disabled:cursor-not-allowed disabled:bg-layer-disabled disabled:text-disabled resize-y"
              />
              <span className="text-right text-11 text-tertiary">{description.length} / 1000</span>
            </div>

            {error && <SettingsNotice variant="danger">{error}</SettingsNotice>}
            {success && <SettingsNotice variant="success">{success}</SettingsNotice>}
          </div>
        </SettingsCard>
      </form>

      {isOwner && (
        <SettingsCard
          danger
          title="危险区域"
          description="删除工作区将永久清除其下所有项目、工作项、迭代、模块、文档及成员关系，此操作不可恢复。"
          actions={
            <Button
              variant="danger"
              size="sm"
              onClick={() => {
                setDeleteError("");
                setDeleteOpen(true);
              }}
            >
              <Trash2 className="h-3.5 w-3.5" />
              <span>删除工作区</span>
            </Button>
          }
        />
      )}

      <ConfirmDeleteModal
        open={deleteOpen}
        onClose={() => setDeleteOpen(false)}
        onConfirm={() => deleteMutation.mutate()}
        title="永久删除工作区"
        description={
          <>
            你正在删除工作区 <strong className="text-primary">{workspace.name}</strong>。
            此操作将立即删除该工作区下的全部项目、工作项、页面与邀请链接，且无法撤销。
          </>
        }
        expectedValue={workspace.name}
        expectedLabel={`请输入工作区名称 "${workspace.name}" 以确认删除`}
        confirmText="永久删除工作区"
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
