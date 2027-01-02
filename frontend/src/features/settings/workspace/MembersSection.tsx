import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { KeyRound, LogOut, Trash2, Users } from "lucide-react";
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
import { ResetPasswordModal } from "./ResetPasswordModal";

interface HandoffPreviewResponse {
  open_issue_count: number;
  issues: Array<{
    id: string;
    identifier: string;
    title: string;
    project_name: string;
    state_name: string;
    priority: string;
  }>;
}

const ALL_ROLES: WorkspaceRole[] = ["owner", "admin", "member", "guest"];

export function MembersSection({ workspace }: { workspace: Workspace }) {
  const { t } = useTranslation(["settings", "common"]);
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user } = useAuth();

  const callerRole = workspace.role ?? "member";
  const isOwner = callerRole === "owner";
  const isAdmin = callerRole === "admin";
  const isManager = isOwner || isAdmin;
  const isSystemAdmin = user?.is_system_admin === true;

  const [search, setSearch] = useState("");
  const [roleFilter, setRoleFilter] = useState<"" | WorkspaceRole>("");
  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");
  const [targetMember, setTargetMember] = useState<WorkspaceMemberRow | null>(null);
  const [handoffTargetId, setHandoffTargetId] = useState("");
  const [removeError, setRemoveError] = useState("");
  const [resetTarget, setResetTarget] = useState<WorkspaceMemberRow | null>(null);

  const isRemovingOther = Boolean(targetMember && targetMember.user_id !== user?.id && isManager);

  const handoffPreviewQuery = useQuery({
    queryKey: ["member-handoff-preview", workspace.id, targetMember?.user_id],
    queryFn: () =>
      api.getData<HandoffPreviewResponse>(
        `/api/v1/workspaces/${workspace.id}/members/${targetMember!.user_id}/handoff-preview`
      ),
    enabled: isRemovingOther,
    retry: false,
  });

  const membersQuery = useQuery({
    queryKey: ["workspace-members", workspace.id],
    queryFn: () => api.getData<WorkspaceMemberRow[]>(`/api/v1/workspaces/${workspace.id}/members`),
  });

  const members = membersQuery.data ?? [];
  const ownerCount = members.filter((m) => m.role === "owner").length;
  const q = search.trim().toLowerCase();
  const visibleMembers = members.filter((m) => {
    if (roleFilter && m.role !== roleFilter) return false;
    if (q && !m.name.toLowerCase().includes(q) && !m.email.toLowerCase().includes(q)) return false;
    return true;
  });

  const updateRoleMutation = useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: WorkspaceRole }) =>
      api.patchData<WorkspaceMemberRow>(
        `/api/v1/workspaces/${workspace.id}/members/${userId}`,
        { role }
      ),
    onSuccess: (updated) => {
      setFeedbackError("");
      setFeedbackSuccess(
        t("settings:wsMembers.roleUpdated", {
          name: updated.name,
          role: t(WORKSPACE_ROLE_META[updated.role].labelKey),
        })
      );
      void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["project-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["workspace", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setFeedbackSuccess("");
      if (err instanceof ApiError && err.code === "LAST_OWNER") {
        setFeedbackError(t("settings:wsMembers.lastOwnerDemote"));
        return;
      }
      setFeedbackError(err instanceof ApiError ? err.message : t("settings:wsMembers.updateRoleFailed"));
    },
  });

  const removeMutation = useMutation({
    mutationFn: async ({
      member,
      reassignTo,
    }: {
      member: WorkspaceMemberRow;
      reassignTo: string;
    }) => {
      let reassignedCount = 0;
      if (reassignTo && member.user_id !== user?.id) {
        const res = await api.postData<{ reassigned_count: number }>(
          `/api/v1/workspaces/${workspace.id}/members/${member.user_id}/handoff`,
          { target_user_id: reassignTo }
        );
        reassignedCount = res?.reassigned_count ?? 0;
      }
      await api.delete(`/api/v1/workspaces/${workspace.id}/members/${member.user_id}`);
      return { reassignedCount };
    },
    onSuccess: async (result, { member }) => {
      const isSelf = member.user_id === user?.id;
      setTargetMember(null);
      setHandoffTargetId("");
      setRemoveError("");
      setFeedbackError("");
      if (isSelf) {
        queryClient.removeQueries({ queryKey: ["workspace", workspace.id] });
        queryClient.removeQueries({ queryKey: ["projects", workspace.id] });
        await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
        navigate("/", { replace: true });
        return;
      }
      setFeedbackSuccess(
        result.reassignedCount > 0
          ? t("settings:wsMembers.handoffAndRemoved", {
              count: result.reassignedCount,
              name: member.name,
            })
          : t("settings:wsMembers.removedMember", { name: member.name })
      );
      void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["project-members", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspace.id] });
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "LAST_OWNER") {
        setRemoveError(t("settings:wsMembers.lastOwnerRemove"));
        return;
      }
      setRemoveError(err instanceof ApiError ? err.message : t("settings:wsMembers.actionFailed"));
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
          {t("settings:wsMembers.guestNotice")}
        </SettingsNotice>
      )}
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={
          members.length > 0
            ? t("settings:wsMembers.cardTitleWithCount", { count: members.length })
            : t("settings:wsMembers.cardTitle")
        }
      >
        {members.length > 0 && (
          <div className="mb-4 flex flex-wrap items-center gap-2">
            <input
              type="search"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("settings:wsMembers.searchPlaceholder")}
              aria-label={t("settings:wsMembers.searchPlaceholder")}
              className="h-8 w-full sm:w-60 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
            />
            <select
              value={roleFilter}
              onChange={(e) => setRoleFilter(e.target.value as "" | WorkspaceRole)}
              aria-label={t("settings:common.role")}
              className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
            >
              <option value="">{t("settings:wsMembers.allRoles")}</option>
              {ALL_ROLES.map((r) => (
                <option key={r} value={r}>
                  {t(WORKSPACE_ROLE_META[r].labelKey)}
                </option>
              ))}
            </select>
          </div>
        )}
        {membersQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("settings:wsMembers.loading")} />
          </div>
        ) : membersQuery.isError ? (
          <SettingsNotice variant="danger">
            {membersQuery.error instanceof ApiError
              ? membersQuery.error.message
              : t("settings:wsMembers.loadFailed")}
          </SettingsNotice>
        ) : members.length === 0 ? (
          <EmptyState icon={<Users className="h-5 w-5" />} title={t("settings:wsMembers.emptyTitle")} />
        ) : visibleMembers.length === 0 ? (
          <EmptyState icon={<Users className="h-5 w-5" />} title={t("settings:wsMembers.noMatches")} />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[600px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">{t("settings:common.member")}</th>
                  <th className="px-4 py-2.5">{t("settings:common.role")}</th>
                  <th className="px-4 py-2.5">{t("settings:common.joinedAt")}</th>
                  <th className="px-5 py-2.5 text-right">{t("settings:common.actions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {visibleMembers.map((member) => {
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
                          <Avatar
                            name={member.name}
                            color={member.avatar_color}
                            src={member.avatar_url}
                            size="lg"
                          />
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate font-medium text-primary">
                                {member.name}
                              </span>
                              {isSelf && (
                                <Badge variant="accent" size="sm">
                                  {t("settings:common.you")}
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
                            aria-label={t("settings:wsMembers.changeRoleAria", { name: member.name })}
                            value={member.role}
                            disabled={updateRoleMutation.isPending || isLastOwner}
                            title={isLastOwner ? t("settings:wsMembers.lastOwnerTooltip") : undefined}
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
                                {t(WORKSPACE_ROLE_META[roleOption].labelKey)}
                              </option>
                            ))}
                          </select>
                        ) : (
                          <Badge variant={meta.variant} size="md">
                            {t(meta.labelKey)}
                          </Badge>
                        )}
                      </td>

                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {formatDate(member.joined_at)}
                      </td>

                      <td className="px-5 py-3 text-right">
                        <div className="inline-flex items-center justify-end gap-1">
                          {isSystemAdmin && !isSelf && (
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => setResetTarget(member)}
                            >
                              <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>{t("settings:wsMembers.resetPassword")}</span>
                            </Button>
                          )}
                          {removable ? (
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => {
                                setRemoveError("");
                                setHandoffTargetId("");
                                setTargetMember(member);
                              }}
                              className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                            >
                              {isSelf ? (
                                <>
                                  <LogOut className="h-3.5 w-3.5" />
                                  <span>{t("settings:wsMembers.leave")}</span>
                                </>
                              ) : (
                                <>
                                  <Trash2 className="h-3.5 w-3.5" />
                                  <span>{t("settings:common.remove")}</span>
                                </>
                              )}
                            </Button>
                          ) : isLastOwner ? (
                            <span className="text-11 text-tertiary">{t("settings:wsMembers.soleOwner")}</span>
                          ) : !isSystemAdmin || isSelf ? (
                            <span className="text-11 text-tertiary">—</span>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SettingsCard>

      <ResetPasswordModal
        open={Boolean(resetTarget)}
        target={
          resetTarget
            ? {
                userId: resetTarget.user_id,
                name: resetTarget.name,
                email: resetTarget.email,
              }
            : null
        }
        onClose={() => setResetTarget(null)}
        onSuccess={(msg) => {
          setFeedbackError("");
          setFeedbackSuccess(msg);
        }}
      />

      <ConfirmDeleteModal
        open={Boolean(targetMember)}
        onClose={() => {
          setTargetMember(null);
          setHandoffTargetId("");
        }}
        onConfirm={() => {
          if (targetMember) {
            removeMutation.mutate({ member: targetMember, reassignTo: handoffTargetId });
          }
        }}
        title={
          targetMember?.user_id === user?.id
            ? t("settings:wsMembers.leaveModalTitle")
            : t("settings:wsMembers.removeModalTitle")
        }
        resourceType={
          targetMember?.user_id === user?.id
            ? t("common:confirmDeleteModal.resourceTypes.workspace")
            : t("common:confirmDeleteModal.resourceTypes.member")
        }
        resourceName={
          targetMember?.user_id === user?.id ? workspace.name : targetMember?.name
        }
        expectedValue={
          targetMember?.user_id === user?.id ? workspace.name : targetMember?.name
        }
        description={
          targetMember?.user_id === user?.id ? (
            <>
              {t("settings:wsMembers.leaveModalDescBefore")}
              <strong className="text-primary">{workspace.name}</strong>
              {t("settings:wsMembers.leaveModalDescAfter")}
            </>
          ) : (
            <div className="space-y-3">
              <p>
                {t("settings:wsMembers.removeModalDescBefore")}
                <strong className="text-primary">{targetMember?.name}</strong>
                {t("settings:wsMembers.removeModalDescMid", { email: targetMember?.email ?? "" })}
              </p>
              {handoffPreviewQuery.isLoading ? (
                <div className="flex items-center gap-2 text-12 text-tertiary">
                  <Spinner size="xs" />
                  <span>{t("settings:wsMembers.handoffLoading")}</span>
                </div>
              ) : handoffPreviewQuery.data && handoffPreviewQuery.data.open_issue_count > 0 ? (
                <div className="rounded-md border border-subtle bg-layer-1 p-3 space-y-2 text-12">
                  <p className="font-medium text-primary">
                    {t("settings:wsMembers.handoffCount", {
                      count: handoffPreviewQuery.data.open_issue_count,
                    })}
                  </p>
                  <label className="block space-y-1">
                    <span className="text-secondary">
                      {t("settings:wsMembers.handoffReassignLabel")}
                    </span>
                    <select
                      value={handoffTargetId}
                      onChange={(e) => setHandoffTargetId(e.target.value)}
                      className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
                    >
                      <option value="">{t("settings:wsMembers.handoffLeaveUnchanged")}</option>
                      {members
                        .filter((m) => m.user_id !== targetMember?.user_id)
                        .map((m) => (
                          <option key={m.user_id} value={m.user_id}>
                            {m.name} ({m.email})
                          </option>
                        ))}
                    </select>
                  </label>
                </div>
              ) : handoffPreviewQuery.data ? (
                <p className="text-12 text-tertiary">
                  {t("settings:wsMembers.handoffNoIssues")}
                </p>
              ) : null}
            </div>
          )
        }
        confirmText={
          targetMember?.user_id === user?.id
            ? t("settings:wsMembers.confirmLeave")
            : t("settings:wsMembers.confirmRemove")
        }
        loading={removeMutation.isPending}
        error={removeError}
      />
    </div>
  );
}
