import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { LogOut, Trash2, Users } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { useAuth } from "../../../hooks/useAuth";
import type { Workspace, WorkspaceRole } from "../../../types/api";
import { Avatar, Badge, Button, EmptyState, Spinner } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDate,
  WORKSPACE_ROLE_META,
  type WorkspaceMemberRow,
} from "../constants";

const ALL_ROLES: WorkspaceRole[] = ["owner", "admin", "member", "guest"];

export function MembersSection({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user } = useAuth();

  const callerRole = workspace.role ?? "member";
  const isOwner = callerRole === "owner";
  const isAdmin = callerRole === "admin";
  const isManager = isOwner || isAdmin;

  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");
  const [targetMember, setTargetMember] = useState<WorkspaceMemberRow | null>(null);
  const [removeError, setRemoveError] = useState("");

  const membersQuery = useQuery({
    queryKey: ["workspace-members", workspace.id],
    queryFn: () => api.getData<WorkspaceMemberRow[]>(`/api/v1/workspaces/${workspace.id}/members`),
  });

  const members = membersQuery.data ?? [];
  const ownerCount = members.filter((m) => m.role === "owner").length;

  const updateRoleMutation = useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: WorkspaceRole }) =>
      api.patchData<WorkspaceMemberRow>(
        `/api/v1/workspaces/${workspace.id}/members/${userId}`,
        { role }
      ),
    onSuccess: (updated) => {
      setFeedbackError("");
      setFeedbackSuccess(`已将 ${updated.name} 的角色更新为 ${WORKSPACE_ROLE_META[updated.role].label}。`);
      void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["project-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["workspace", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setFeedbackSuccess("");
      if (err instanceof ApiError && err.code === "LAST_OWNER") {
        setFeedbackError("无法降级工作区最后一位 Owner，请先指定其他成员为 Owner。");
        return;
      }
      setFeedbackError(err instanceof ApiError ? err.message : "更新成员角色失败。");
    },
  });

  const removeMutation = useMutation({
    mutationFn: (member: WorkspaceMemberRow) =>
      api.delete(`/api/v1/workspaces/${workspace.id}/members/${member.user_id}`),
    onSuccess: async (_data, member) => {
      const isSelf = member.user_id === user?.id;
      setTargetMember(null);
      setRemoveError("");
      setFeedbackError("");
      if (isSelf) {
        queryClient.removeQueries({ queryKey: ["workspace", workspace.id] });
        queryClient.removeQueries({ queryKey: ["projects", workspace.id] });
        await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
        navigate("/", { replace: true });
        return;
      }
      setFeedbackSuccess(`已移除成员 ${member.name}。`);
      void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["project-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspace.id] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "LAST_OWNER") {
        setRemoveError("无法移除或退出工作区的最后一位 Owner。");
        return;
      }
      setRemoveError(err instanceof ApiError ? err.message : "操作失败，请稍后重试。");
    },
  });

  const canChangeRole = (member: WorkspaceMemberRow): boolean => {
    if (!isManager) return false;
    if (isAdmin && member.role === "owner") return false;
    return true;
  };

  const getAvailableRoles = (member: WorkspaceMemberRow): WorkspaceRole[] => {
    if (isOwner) return ALL_ROLES;
    // Admin cannot promote to owner
    return ALL_ROLES.filter((r) => r !== "owner" || member.role === "owner");
  };

  const canRemove = (member: WorkspaceMemberRow): boolean => {
    const isSelf = member.user_id === user?.id;
    if (isSelf) {
      return !(member.role === "owner" && ownerCount <= 1);
    }
    if (!isManager) return false;
    if (isAdmin && member.role === "owner") return false;
    if (member.role === "owner" && ownerCount <= 1) return false;
    return true;
  };

  return (
    <div className="space-y-4">
      {callerRole === "guest" && (
        <SettingsNotice variant="info">
          你当前为 Guest 访客角色，仅显示你自己的成员信息。
        </SettingsNotice>
      )}
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={`工作区成员${members.length > 0 ? `（${members.length}）` : ""}`}
        description="管理工作区内的成员权限。如需添加新成员，请前往「邀请链接」创建邀请。"
      >
        {membersQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label="加载成员列表" />
          </div>
        ) : membersQuery.isError ? (
          <SettingsNotice variant="danger">
            {membersQuery.error instanceof ApiError
              ? membersQuery.error.message
              : "加载成员列表失败。"}
          </SettingsNotice>
        ) : members.length === 0 ? (
          <EmptyState icon={<Users className="h-5 w-5" />} title="暂无成员" />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[600px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">成员</th>
                  <th className="px-4 py-2.5">角色</th>
                  <th className="px-4 py-2.5">加入时间</th>
                  <th className="px-5 py-2.5 text-right">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {members.map((member) => {
                  const isSelf = member.user_id === user?.id;
                  const meta = WORKSPACE_ROLE_META[member.role];
                  const editable = canChangeRole(member);
                  const removable = canRemove(member);
                  const isLastOwner = member.role === "owner" && ownerCount <= 1;

                  return (
                    <tr
                      key={member.user_id}
                      className="transition-colors hover:bg-layer-transparent-hover"
                    >
                      <td className="px-5 py-3">
                        <div className="flex items-center gap-3 min-w-0">
                          <Avatar name={member.name} color={member.avatar_color} size="lg" />
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate font-medium text-primary">
                                {member.name}
                              </span>
                              {isSelf && (
                                <Badge variant="accent" size="sm">
                                  我
                                </Badge>
                              )}
                            </div>
                            <p className="truncate text-12 text-tertiary">{member.email}</p>
                          </div>
                        </div>
                      </td>

                      <td className="px-4 py-3">
                        {editable ? (
                          <select
                            aria-label={`修改 ${member.name} 的角色`}
                            value={member.role}
                            disabled={updateRoleMutation.isPending || isLastOwner}
                            title={isLastOwner ? "无法降级最后一位 Owner" : undefined}
                            onChange={(e) => {
                              const nextRole = e.target.value as WorkspaceRole;
                              if (nextRole !== member.role) {
                                updateRoleMutation.mutate({ userId: member.user_id, role: nextRole });
                              }
                            }}
                            className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 font-medium text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle disabled:cursor-not-allowed disabled:opacity-60"
                          >
                            {getAvailableRoles(member).map((roleOption) => (
                              <option key={roleOption} value={roleOption}>
                                {WORKSPACE_ROLE_META[roleOption].label}
                              </option>
                            ))}
                          </select>
                        ) : (
                          <Badge variant={meta.variant} size="md">
                            {meta.label}
                          </Badge>
                        )}
                      </td>

                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {formatDate(member.joined_at)}
                      </td>

                      <td className="px-5 py-3 text-right">
                        {removable ? (
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => {
                              setRemoveError("");
                              setTargetMember(member);
                            }}
                            className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                          >
                            {isSelf ? (
                              <>
                                <LogOut className="h-3.5 w-3.5" />
                                <span>退出</span>
                              </>
                            ) : (
                              <>
                                <Trash2 className="h-3.5 w-3.5" />
                                <span>移除</span>
                              </>
                            )}
                          </Button>
                        ) : isLastOwner ? (
                          <span className="text-11 text-tertiary">唯一 Owner</span>
                        ) : (
                          <span className="text-11 text-tertiary">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SettingsCard>

      <SettingsCard title="角色权限说明">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {ALL_ROLES.map((r) => {
            const info = WORKSPACE_ROLE_META[r];
            return (
              <div
                key={r}
                className="rounded-lg border border-subtle bg-layer-1/50 p-3"
              >
                <Badge variant={info.variant} size="sm">
                  {info.label}
                </Badge>
                <p className="mt-1.5 text-12 text-secondary leading-relaxed">{info.description}</p>
              </div>
            );
          })}
        </div>
      </SettingsCard>

      <ConfirmDeleteModal
        open={Boolean(targetMember)}
        onClose={() => setTargetMember(null)}
        onConfirm={() => {
          if (targetMember) removeMutation.mutate(targetMember);
        }}
        title={targetMember?.user_id === user?.id ? "退出工作区" : "移除工作区成员"}
        description={
          targetMember?.user_id === user?.id ? (
            <>
              确定要退出工作区 <strong className="text-primary">{workspace.name}</strong> 吗？
              退出后将失去该工作区及其下所有项目的访问权限。
            </>
          ) : (
            <>
              确定要将 <strong className="text-primary">{targetMember?.name}</strong>（
              {targetMember?.email}）从工作区移除吗？该成员在工作区所有项目中的成员关系也会被一并清除。
            </>
          )
        }
        confirmText={targetMember?.user_id === user?.id ? "确认退出" : "确认移除"}
        loading={removeMutation.isPending}
        error={removeError}
      />
    </div>
  );
}
