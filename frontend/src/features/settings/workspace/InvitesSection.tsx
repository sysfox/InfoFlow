import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Globe, Link2, Mail, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { Project, Workspace, WorkspaceRole } from "../../../types/api";
import { Badge, Button, EmptyState, Input, Modal, Spinner } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  CopyableSecretBanner,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDateTime,
  isExpired,
  WORKSPACE_ROLE_META,
  type CreateInviteResponse,
  type WorkspaceInviteRow,
} from "../constants";

type InviteRole = Exclude<WorkspaceRole, "owner">;

const EXPIRY_PRESETS = [
  { label: "24 小时", value: 24 },
  { label: "7 天", value: 168 },
  { label: "30 天", value: 720 },
  { label: "90 天", value: 2160 },
];

export function InvitesSection({ workspace }: { workspace: Workspace }) {
  const queryClient = useQueryClient();
  const isManager = workspace.role === "owner" || workspace.role === "admin";

  const [createOpen, setCreateOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<InviteRole>("member");
  const [selectedProjectIds, setSelectedProjectIds] = useState<string[]>([]);
  const [expiresInHours, setExpiresInHours] = useState("168");
  const [maxUses, setMaxUses] = useState("");
  const [formError, setFormError] = useState("");

  const [createdInviteUrl, setCreatedInviteUrl] = useState<string | null>(null);
  const [createdInviteRole, setCreatedInviteRole] = useState<InviteRole | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<WorkspaceInviteRow | null>(null);
  const [deleteError, setDeleteError] = useState("");

  const invitesQuery = useQuery({
    queryKey: ["workspace-invites", workspace.id],
    queryFn: () => api.getData<WorkspaceInviteRow[]>(`/api/v1/workspaces/${workspace.id}/invites`),
    enabled: isManager,
  });

  const projectsQuery = useQuery({
    queryKey: ["projects", workspace.id],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${workspace.id}/projects`);
      return res.data ?? [];
    },
    enabled: isManager,
  });

  const projects = projectsQuery.data ?? [];
  const projectMap = useMemo(() => {
    const map = new Map<string, Project>();
    for (const p of projects) map.set(p.id, p);
    return map;
  }, [projects]);

  const resetForm = () => {
    setEmail("");
    setRole("member");
    setSelectedProjectIds([]);
    setExpiresInHours("168");
    setMaxUses("");
    setFormError("");
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      email?: string | null;
      role: InviteRole;
      project_ids: string[];
      expires_in_hours: number;
      max_uses?: number | null;
    }) => api.postData<CreateInviteResponse>(`/api/v1/workspaces/${workspace.id}/invites`, payload),
    onSuccess: (res) => {
      const fullUrl = `${window.location.origin}/invite/${res.token}`;
      setCreatedInviteUrl(fullUrl);
      setCreatedInviteRole(res.invite.role);
      setCreateOpen(false);
      resetForm();
      void queryClient.invalidateQueries({ queryKey: ["workspace-invites", workspace.id] });
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : "创建邀请链接失败。");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (inviteId: string) =>
      api.delete(`/api/v1/workspaces/${workspace.id}/invites/${inviteId}`),
    onSuccess: () => {
      setDeleteTarget(null);
      setDeleteError("");
      void queryClient.invalidateQueries({ queryKey: ["workspace-invites", workspace.id] });
    },
    onError: (err) => {
      setDeleteError(err instanceof ApiError ? err.message : "删除邀请链接失败。");
    },
  });

  const toggleProject = (projId: string) => {
    setSelectedProjectIds((prev) =>
      prev.includes(projId) ? prev.filter((id) => id !== projId) : [...prev, projId]
    );
  };

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    setFormError("");

    const hours = Number(expiresInHours);
    if (!Number.isInteger(hours) || hours < 1 || hours > 8760) {
      setFormError("有效期必须为 1 到 8760 小时之间的整数。");
      return;
    }

    const trimmedEmail = email.trim();
    const payload: {
      email?: string | null;
      role: InviteRole;
      project_ids: string[];
      expires_in_hours: number;
      max_uses?: number | null;
    } = {
      role,
      project_ids: selectedProjectIds,
      expires_in_hours: hours,
    };

    if (trimmedEmail) {
      payload.email = trimmedEmail;
    } else if (maxUses.trim()) {
      const parsedMax = Number(maxUses);
      if (!Number.isInteger(parsedMax) || parsedMax <= 0) {
        setFormError("最大使用次数必须为正整数。");
        return;
      }
      payload.max_uses = parsedMax;
    }

    createMutation.mutate(payload);
  };

  if (!isManager) {
    return (
      <SettingsNotice variant="warning" title="仅限管理员">
        只有工作区 Owner 或 Admin 可以查看和管理邀请链接。
      </SettingsNotice>
    );
  }

  const invites = invitesQuery.data ?? [];

  return (
    <div className="space-y-4">
      {createdInviteUrl && (
        <CopyableSecretBanner
          title="邀请链接已创建（仅显示一次）"
          description={`出于安全考虑，完整链接关闭后将无法再次查看。受邀者将获得 ${
            createdInviteRole ? WORKSPACE_ROLE_META[createdInviteRole].label : ""
          } 角色。`}
          value={createdInviteUrl}
          onDismiss={() => {
            setCreatedInviteUrl(null);
            setCreatedInviteRole(null);
          }}
        />
      )}

      <SettingsCard
        title={`邀请链接${invites.length > 0 ? `（${invites.length}）` : ""}`}
        description="生成定向邮箱邀请或可复用的公开链接，并可预先分配需要加入的项目。"
        actions={
          <Button
            variant="primary"
            size="sm"
            onClick={() => {
              resetForm();
              setCreateOpen(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>创建邀请</span>
          </Button>
        }
      >
        {invitesQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label="加载邀请列表" />
          </div>
        ) : invitesQuery.isError ? (
          <SettingsNotice variant="danger">
            {invitesQuery.error instanceof ApiError
              ? invitesQuery.error.message
              : "加载邀请列表失败。"}
          </SettingsNotice>
        ) : invites.length === 0 ? (
          <EmptyState
            icon={<Link2 className="h-5 w-5" />}
            title="暂无活跃邀请"
            description="点击右上角「创建邀请」生成邀请链接，发送给需要加入工作区的成员或外部访客。"
            action={
              <Button
                variant="primary"
                size="sm"
                onClick={() => {
                  resetForm();
                  setCreateOpen(true);
                }}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>创建第一个邀请</span>
              </Button>
            }
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">目标 / 类型</th>
                  <th className="px-4 py-2.5">角色</th>
                  <th className="px-4 py-2.5">预分配项目</th>
                  <th className="px-4 py-2.5">使用次数</th>
                  <th className="px-4 py-2.5">过期时间</th>
                  <th className="px-5 py-2.5 text-right">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {invites.map((inv) => {
                  const expired = isExpired(inv.expires_at);
                  const exhausted = inv.max_uses !== null && inv.use_count >= inv.max_uses;
                  const meta = WORKSPACE_ROLE_META[inv.role];
                  const inactive = expired || exhausted;

                  return (
                    <tr
                      key={inv.id}
                      className="transition-colors hover:bg-layer-transparent-hover"
                    >
                      <td className="px-5 py-3">
                        <div className="flex items-center gap-2">
                          {inv.email ? (
                            <>
                              <Mail className="h-3.5 w-3.5 shrink-0 text-icon-tertiary" />
                              <span className="font-medium text-primary">{inv.email}</span>
                            </>
                          ) : (
                            <>
                              <Globe className="h-3.5 w-3.5 shrink-0 text-accent-primary" />
                              <span className="font-medium text-primary">公开链接</span>
                            </>
                          )}
                          {expired && (
                            <Badge variant="danger" size="sm">
                              已过期
                            </Badge>
                          )}
                          {!expired && exhausted && (
                            <Badge variant="warning" size="sm">
                              已用尽
                            </Badge>
                          )}
                        </div>
                      </td>

                      <td className="px-4 py-3">
                        <Badge variant={meta.variant} size="sm">
                          {meta.label}
                        </Badge>
                      </td>

                      <td className="px-4 py-3">
                        {inv.project_ids && inv.project_ids.length > 0 ? (
                          <div className="flex flex-wrap gap-1">
                            {inv.project_ids.slice(0, 3).map((pid) => {
                              const proj = projectMap.get(pid);
                              return (
                                <Badge key={pid} variant="neutral" size="sm">
                                  {proj ? proj.identifier : pid.slice(0, 6)}
                                </Badge>
                              );
                            })}
                            {inv.project_ids.length > 3 && (
                              <Badge variant="neutral" size="sm">
                                +{inv.project_ids.length - 3}
                              </Badge>
                            )}
                          </div>
                        ) : (
                          <span className="text-12 text-tertiary">无</span>
                        )}
                      </td>

                      <td className="px-4 py-3 font-code text-12 text-secondary whitespace-nowrap">
                        <span className={inactive ? "text-tertiary" : "text-primary"}>
                          {inv.use_count}
                        </span>
                        <span className="text-tertiary">
                          {" / "}
                          {inv.max_uses === null ? "∞" : inv.max_uses}
                        </span>
                      </td>

                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {formatDateTime(inv.expires_at)}
                      </td>

                      <td className="px-5 py-3 text-right">
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setDeleteError("");
                            setDeleteTarget(inv);
                          }}
                          className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                          <span>撤销</span>
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SettingsCard>

      {/* Create Invite Modal */}
      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title="创建邀请链接"
        description="创建后将显示一次完整的邀请 URL，请及时复制并发送给受邀者。"
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button
              type="submit"
              form="create-invite-form"
              variant="primary"
              loading={createMutation.isPending}
            >
              生成邀请链接
            </Button>
          </>
        }
      >
        <form id="create-invite-form" onSubmit={handleCreate} className="space-y-4">
          <Input
            id="invite-email"
            type="email"
            label="受邀邮箱（可选）"
            placeholder="留空则创建可分享的公开链接"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            hint={email.trim() ? "指定邮箱的邀请将自动限制为仅可使用 1 次。" : "留空时可自定义最大使用次数。"}
          />

          <div className="space-y-1.5">
            <label htmlFor="invite-role" className="block text-12 font-medium text-secondary">
              工作区角色
            </label>
            <select
              id="invite-role"
              value={role}
              onChange={(e) => setRole(e.target.value as InviteRole)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              <option value="member">Member（普通成员）</option>
              <option value="admin">Admin（工作区管理员）</option>
              <option value="guest">Guest（访客 — 仅可只读访问指定项目）</option>
            </select>
            <p className="text-11 text-tertiary">{WORKSPACE_ROLE_META[role].description}</p>
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Input
                id="invite-expiry"
                type="number"
                min={1}
                max={8760}
                label="有效期（小时）"
                value={expiresInHours}
                onChange={(e) => setExpiresInHours(e.target.value)}
                required
              />
              <div className="flex flex-wrap gap-1">
                {EXPIRY_PRESETS.map((preset) => (
                  <button
                    key={preset.value}
                    type="button"
                    onClick={() => setExpiresInHours(String(preset.value))}
                    className={`rounded border px-2 py-0.5 text-11 transition-colors ${
                      expiresInHours === String(preset.value)
                        ? "border-accent-strong bg-accent-subtle text-accent-primary font-medium"
                        : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                    }`}
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
            </div>

            <Input
              id="invite-max-uses"
              type="number"
              min={1}
              label="最大使用次数（可选）"
              placeholder={email.trim() ? "绑定邮箱固定为 1" : "留空表示不限制"}
              value={email.trim() ? "1" : maxUses}
              disabled={Boolean(email.trim())}
              onChange={(e) => setMaxUses(e.target.value)}
            />
          </div>

          {/* Multi-select projects */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-12 font-medium text-secondary">
                预分配项目（可选{role === "guest" ? "，强烈建议为 Guest 勾选" : ""}）
              </span>
              {selectedProjectIds.length > 0 && (
                <button
                  type="button"
                  onClick={() => setSelectedProjectIds([])}
                  className="text-11 text-link-primary hover:underline"
                >
                  清空（{selectedProjectIds.length}）
                </button>
              )}
            </div>
            {projects.length === 0 ? (
              <p className="rounded-lg border border-dashed border-subtle bg-layer-1/50 px-3 py-2.5 text-12 text-tertiary">
                当前工作区暂无可选项目。
              </p>
            ) : (
              <div className="max-h-44 space-y-1 overflow-y-auto rounded-lg border border-subtle bg-layer-1/40 p-2 scrollbar-sm">
                {projects.map((proj) => {
                  const checked = selectedProjectIds.includes(proj.id);
                  return (
                    <label
                      key={proj.id}
                      className={`flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-13 transition-colors ${
                        checked ? "bg-accent-subtle/60 text-primary" : "hover:bg-layer-transparent-hover text-secondary"
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleProject(proj.id)}
                        className="h-3.5 w-3.5 rounded border-subtle accent-[var(--bg-accent-primary)]"
                      />
                      <span className="inline-flex h-5 w-5 items-center justify-center rounded bg-accent-subtle text-[10px] font-bold text-accent-primary shrink-0">
                        {proj.identifier.slice(0, 2)}
                      </span>
                      <span className="min-w-0 flex-1 truncate font-medium text-primary">
                        {proj.name}
                      </span>
                      <span className="text-11 font-code text-tertiary">{proj.identifier}</span>
                      {proj.is_private && (
                        <Badge variant="neutral" size="sm">
                          私有
                        </Badge>
                      )}
                    </label>
                  );
                })}
              </div>
            )}
            {role === "guest" && selectedProjectIds.length === 0 && (
              <SettingsNotice variant="warning">
                未勾选项目时，Guest 访客加入后将无法看到任何项目内容。
              </SettingsNotice>
            )}
          </div>

          {formError && <SettingsNotice variant="danger">{formError}</SettingsNotice>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title="撤销邀请链接"
        description={
          <>
            确定要撤销{" "}
            <strong className="text-primary">
              {deleteTarget?.email ?? "该公开邀请链接"}
            </strong>{" "}
            吗？撤销后任何人都无法再通过此链接加入工作区。
          </>
        }
        confirmText="确认撤销"
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
