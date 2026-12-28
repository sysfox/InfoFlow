import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Trash2, Users } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { ProjectRole } from "../../../types/api";
import { Avatar, Badge, Button, EmptyState, Modal, Spinner } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDate,
  PROJECT_ROLE_META,
  WORKSPACE_ROLE_META,
  type ProjectDetail,
  type ProjectMemberRow,
  type WorkspaceMemberRow,
} from "../constants";

const PROJECT_ROLES: ProjectRole[] = ["admin", "member", "viewer"];

export function ProjectMembersSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const queryClient = useQueryClient();
  const canAdmin = project.access.can_admin;

  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");

  const [addOpen, setAddOpen] = useState(false);
  const [selectedUserId, setSelectedUserId] = useState("");
  const [selectedRole, setSelectedRole] = useState<ProjectRole>("member");
  const [addError, setAddError] = useState("");

  const [removeTarget, setRemoveTarget] = useState<ProjectMemberRow | null>(null);
  const [removeError, setRemoveError] = useState("");

  const projMembersQuery = useQuery({
    queryKey: ["project-members", workspaceId, project.id],
    queryFn: () =>
      api.getData<ProjectMemberRow[]>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/members`
      ),
  });

  const wsMembersQuery = useQuery({
    queryKey: ["workspace-members", workspaceId],
    queryFn: () => api.getData<WorkspaceMemberRow[]>(`/api/v1/workspaces/${workspaceId}/members`),
  });

  const projMembers = projMembersQuery.data ?? [];
  const wsMembers = wsMembersQuery.data ?? [];

  const wsMemberMap = useMemo(() => {
    const map = new Map<string, WorkspaceMemberRow>();
    for (const wm of wsMembers) map.set(wm.user_id, wm);
    return map;
  }, [wsMembers]);

  const candidates = useMemo(() => {
    const existingIds = new Set(projMembers.map((pm) => pm.user_id));
    return wsMembers.filter((wm) => !existingIds.has(wm.user_id));
  }, [wsMembers, projMembers]);

  const selectedCandidate = wsMemberMap.get(selectedUserId);
  const selectedIsGuest = selectedCandidate?.role === "guest";

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ["project-members", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
  };

  const openAdd = () => {
    const first = candidates[0];
    setSelectedUserId(first?.user_id ?? "");
    setSelectedRole(first?.role === "guest" ? "viewer" : "member");
    setAddError("");
    setAddOpen(true);
  };

  const addMutation = useMutation({
    mutationFn: (payload: { user_id: string; role: ProjectRole }) =>
      api.postData<ProjectMemberRow>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/members`,
        payload
      ),
    onSuccess: (added) => {
      setAddOpen(false);
      setAddError("");
      setFeedbackError("");
      setFeedbackSuccess(`已将 ${added.name} 添加到项目（${PROJECT_ROLE_META[added.role].label}）。`);
      invalidate();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "GUEST_READONLY") {
        setAddError("工作区 Guest 访客在项目中只能被授予 Viewer 只读角色。");
        return;
      }
      setAddError(err instanceof ApiError ? err.message : "添加项目成员失败。");
    },
  });

  const updateRoleMutation = useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: ProjectRole }) =>
      api.patchData<ProjectMemberRow>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/members/${userId}`,
        { role }
      ),
    onSuccess: (updated) => {
      setFeedbackError("");
      setFeedbackSuccess(`已将 ${updated.name} 的项目角色更新为 ${PROJECT_ROLE_META[updated.role].label}。`);
      invalidate();
    },
    onError: (err) => {
      setFeedbackSuccess("");
      if (err instanceof ApiError && err.code === "GUEST_READONLY") {
        setFeedbackError("工作区 Guest 访客在项目中只能被授予 Viewer 只读角色。");
        return;
      }
      setFeedbackError(err instanceof ApiError ? err.message : "更新项目成员角色失败。");
    },
  });

  const removeMutation = useMutation({
    mutationFn: (userId: string) =>
      api.delete(`/api/v1/workspaces/${workspaceId}/projects/${project.id}/members/${userId}`),
    onSuccess: () => {
      const removedName = removeTarget?.name;
      setRemoveTarget(null);
      setRemoveError("");
      setFeedbackError("");
      setFeedbackSuccess(`已将 ${removedName} 移出该项目。`);
      invalidate();
    },
    onError: (err) => {
      setRemoveError(err instanceof ApiError ? err.message : "移除项目成员失败。");
    },
  });

  const handleAddSubmit = (e: FormEvent) => {
    e.preventDefault();
    setAddError("");
    if (!selectedUserId) {
      setAddError("请选择一位要添加的工作区成员。");
      return;
    }
    const finalRole: ProjectRole = selectedIsGuest ? "viewer" : selectedRole;
    addMutation.mutate({ user_id: selectedUserId, role: finalRole });
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsNotice variant="info">
        工作区 Owner/Admin 默认拥有所有项目的管理权限；公开项目对普通 Member 默认可写；
        工作区 <strong>Guest</strong> 访客必须显式添加到此列表，且仅能授予 <strong>Viewer</strong> 只读角色。
      </SettingsNotice>

      <SettingsCard
        title={`项目成员${projMembers.length > 0 ? `（${projMembers.length}）` : ""}`}
        description="管理显式分配到此项目的成员及角色。"
        actions={
          canAdmin && (
            <Button
              variant="primary"
              size="sm"
              disabled={candidates.length === 0}
              onClick={openAdd}
              title={candidates.length === 0 ? "所有工作区成员均已加入此项目" : undefined}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>添加成员</span>
            </Button>
          )
        }
      >
        {projMembersQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label="加载项目成员" />
          </div>
        ) : projMembersQuery.isError ? (
          <SettingsNotice variant="danger">
            {projMembersQuery.error instanceof ApiError
              ? projMembersQuery.error.message
              : "加载项目成员失败。"}
          </SettingsNotice>
        ) : projMembers.length === 0 ? (
          <EmptyState
            icon={<Users className="h-5 w-5" />}
            title="暂无显式项目成员"
            description="将工作区成员添加到此项目以精细控制角色权限（私有项目和 Guest 访客必须显式添加）。"
            action={
              canAdmin && candidates.length > 0 ? (
                <Button variant="primary" size="sm" onClick={openAdd}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>添加成员</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[620px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">成员</th>
                  <th className="px-4 py-2.5">工作区角色</th>
                  <th className="px-4 py-2.5">项目角色</th>
                  <th className="px-4 py-2.5">加入时间</th>
                  {canAdmin && <th className="px-5 py-2.5 text-right">操作</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {projMembers.map((pm) => {
                  const wsMember = wsMemberMap.get(pm.user_id);
                  const isWsGuest = wsMember?.role === "guest";
                  const pMeta = PROJECT_ROLE_META[pm.role];
                  const wMeta = wsMember ? WORKSPACE_ROLE_META[wsMember.role] : null;

                  return (
                    <tr
                      key={pm.user_id}
                      className="transition-colors hover:bg-layer-transparent-hover"
                    >
                      <td className="px-5 py-3">
                        <div className="flex items-center gap-3 min-w-0">
                          <Avatar name={pm.name} color={pm.avatar_color} size="lg" />
                          <div className="min-w-0">
                            <p className="truncate font-medium text-primary">{pm.name}</p>
                            <p className="truncate text-12 text-tertiary">{pm.email}</p>
                          </div>
                        </div>
                      </td>

                      <td className="px-4 py-3">
                        {wMeta ? (
                          <Badge variant={wMeta.variant} size="sm">
                            {wMeta.label}
                          </Badge>
                        ) : (
                          <span className="text-12 text-tertiary">—</span>
                        )}
                      </td>

                      <td className="px-4 py-3">
                        {canAdmin ? (
                          isWsGuest ? (
                            <div className="flex items-center gap-2">
                              <Badge variant="warning" size="md">
                                Viewer
                              </Badge>
                              <span className="text-11 text-tertiary">Guest 固定只读</span>
                            </div>
                          ) : (
                            <select
                              aria-label={`修改 ${pm.name} 的项目角色`}
                              value={pm.role}
                              disabled={updateRoleMutation.isPending}
                              onChange={(e) => {
                                const next = e.target.value as ProjectRole;
                                if (next !== pm.role) {
                                  updateRoleMutation.mutate({ userId: pm.user_id, role: next });
                                }
                              }}
                              className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 font-medium text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                            >
                              {PROJECT_ROLES.map((r) => (
                                <option key={r} value={r}>
                                  {PROJECT_ROLE_META[r].label}
                                </option>
                              ))}
                            </select>
                          )
                        ) : (
                          <Badge variant={pMeta.variant} size="md">
                            {pMeta.label}
                          </Badge>
                        )}
                      </td>

                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {formatDate(pm.joined_at)}
                      </td>

                      {canAdmin && (
                        <td className="px-5 py-3 text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => {
                              setRemoveError("");
                              setRemoveTarget(pm);
                            }}
                            className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            <span>移除</span>
                          </Button>
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SettingsCard>

      {/* Add Member Modal */}
      <Modal
        open={addOpen}
        onClose={() => setAddOpen(false)}
        title="添加项目成员"
        description="从当前工作区成员中选择要加入此项目的成员并分配角色。"
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setAddOpen(false)}>
              取消
            </Button>
            <Button
              type="submit"
              form="add-project-member-form"
              variant="primary"
              loading={addMutation.isPending}
              disabled={!selectedUserId}
            >
              添加成员
            </Button>
          </>
        }
      >
        <form id="add-project-member-form" onSubmit={handleAddSubmit} className="space-y-4">
          <div className="space-y-1.5">
            <label htmlFor="add-member-select" className="block text-12 font-medium text-secondary">
              选择成员
            </label>
            <select
              id="add-member-select"
              value={selectedUserId}
              onChange={(e) => {
                const uid = e.target.value;
                setSelectedUserId(uid);
                if (wsMemberMap.get(uid)?.role === "guest") {
                  setSelectedRole("viewer");
                }
              }}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              required
            >
              {candidates.map((wm) => (
                <option key={wm.user_id} value={wm.user_id}>
                  {wm.name}（{wm.email}）— {WORKSPACE_ROLE_META[wm.role].label}
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1.5">
            <label htmlFor="add-member-role" className="block text-12 font-medium text-secondary">
              项目角色
            </label>
            <select
              id="add-member-role"
              value={selectedIsGuest ? "viewer" : selectedRole}
              disabled={selectedIsGuest}
              onChange={(e) => setSelectedRole(e.target.value as ProjectRole)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle disabled:cursor-not-allowed disabled:bg-layer-disabled disabled:text-disabled"
            >
              <option value="admin">Admin（项目管理员）</option>
              <option value="member">Member（可读写成员）</option>
              <option value="viewer">Viewer（只读查看者）</option>
            </select>
            <p className="text-11 text-tertiary">
              {selectedIsGuest
                ? "该成员在工作区中为 Guest 访客，项目角色自动锁定为 Viewer。"
                : PROJECT_ROLE_META[selectedRole].description}
            </p>
          </div>

          {addError && <SettingsNotice variant="danger">{addError}</SettingsNotice>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(removeTarget)}
        onClose={() => setRemoveTarget(null)}
        onConfirm={() => {
          if (removeTarget) removeMutation.mutate(removeTarget.user_id);
        }}
        title="移除项目成员"
        description={
          <>
            确定要将 <strong className="text-primary">{removeTarget?.name}</strong> 从项目{" "}
            <strong className="text-primary">{project.name}</strong> 中移除吗？
            {project.is_private
              ? "由于这是私有项目，移除后该成员将无法再访问该项目。"
              : "若该成员是工作区 Guest，移除后将无法再访问此项目。"}
          </>
        }
        confirmText="确认移除"
        loading={removeMutation.isPending}
        error={removeError}
      />
    </div>
  );
}
