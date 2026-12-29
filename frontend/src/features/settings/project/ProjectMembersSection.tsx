import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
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
  const { t } = useTranslation(["settings", "common"]);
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
      setFeedbackSuccess(
        t("settings:projMembers.addedSuccess", {
          name: added.name,
          role: t(PROJECT_ROLE_META[added.role].labelKey),
        })
      );
      invalidate();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "GUEST_READONLY") {
        setAddError(t("settings:projMembers.guestReadonly"));
        return;
      }
      setAddError(err instanceof ApiError ? err.message : t("settings:projMembers.addFailed"));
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
      setFeedbackSuccess(
        t("settings:projMembers.roleUpdated", {
          name: updated.name,
          role: t(PROJECT_ROLE_META[updated.role].labelKey),
        })
      );
      invalidate();
    },
    onError: (err) => {
      setFeedbackSuccess("");
      if (err instanceof ApiError && err.code === "GUEST_READONLY") {
        setFeedbackError(t("settings:projMembers.guestReadonly"));
        return;
      }
      setFeedbackError(err instanceof ApiError ? err.message : t("settings:projMembers.updateRoleFailed"));
    },
  });

  const removeMutation = useMutation({
    mutationFn: (userId: string) =>
      api.delete(`/api/v1/workspaces/${workspaceId}/projects/${project.id}/members/${userId}`),
    onSuccess: () => {
      const removedName = removeTarget?.name ?? "";
      setRemoveTarget(null);
      setRemoveError("");
      setFeedbackError("");
      setFeedbackSuccess(t("settings:projMembers.removedSuccess", { name: removedName }));
      invalidate();
    },
    onError: (err) => {
      setRemoveError(err instanceof ApiError ? err.message : t("settings:projMembers.removeFailed"));
    },
  });

  const handleAddSubmit = (e: FormEvent) => {
    e.preventDefault();
    setAddError("");
    if (!selectedUserId) {
      setAddError(t("settings:projMembers.selectMemberValidation"));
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
        {t("settings:projMembers.infoNoticeBefore")}
        <strong>{t("common:roles.workspace.guest.label")}</strong>
        {t("settings:projMembers.infoNoticeMid")}
        <strong>{t("common:roles.project.viewer.label")}</strong>
        {t("settings:projMembers.infoNoticeAfter")}
      </SettingsNotice>

      <SettingsCard
        title={
          projMembers.length > 0
            ? t("settings:projMembers.cardTitleWithCount", { count: projMembers.length })
            : t("settings:projMembers.cardTitle")
        }
        description={t("settings:projMembers.cardDescription")}
        actions={
          canAdmin && (
            <Button
              variant="primary"
              size="sm"
              disabled={candidates.length === 0}
              onClick={openAdd}
              title={candidates.length === 0 ? t("settings:projMembers.allAddedTooltip") : undefined}
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t("settings:projMembers.addButton")}</span>
            </Button>
          )
        }
      >
        {projMembersQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("settings:projMembers.loading")} />
          </div>
        ) : projMembersQuery.isError ? (
          <SettingsNotice variant="danger">
            {projMembersQuery.error instanceof ApiError
              ? projMembersQuery.error.message
              : t("settings:projMembers.loadFailed")}
          </SettingsNotice>
        ) : projMembers.length === 0 ? (
          <EmptyState
            icon={<Users className="h-5 w-5" />}
            title={t("settings:projMembers.emptyTitle")}
            description={t("settings:projMembers.emptyDescription")}
            action={
              canAdmin && candidates.length > 0 ? (
                <Button variant="primary" size="sm" onClick={openAdd}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t("settings:projMembers.addButton")}</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[620px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">{t("settings:projMembers.columns.member")}</th>
                  <th className="px-4 py-2.5">{t("settings:projMembers.columns.workspaceRole")}</th>
                  <th className="px-4 py-2.5">{t("settings:projMembers.columns.projectRole")}</th>
                  <th className="px-4 py-2.5">{t("settings:projMembers.columns.joinedAt")}</th>
                  {canAdmin && <th className="px-5 py-2.5 text-right">{t("settings:projMembers.columns.actions")}</th>}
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
                            {t(wMeta.labelKey)}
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
                                {t("common:roles.project.viewer.label")}
                              </Badge>
                              <span className="text-11 text-tertiary">{t("settings:projMembers.guestLockedBadge")}</span>
                            </div>
                          ) : (
                            <select
                              aria-label={t("settings:projMembers.changeRoleAria", { name: pm.name })}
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
                                  {t(PROJECT_ROLE_META[r].labelKey)}
                                </option>
                              ))}
                            </select>
                          )
                        ) : (
                          <Badge variant={pMeta.variant} size="md">
                            {t(pMeta.labelKey)}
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
                            <span>{t("settings:common.remove")}</span>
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
        title={t("settings:projMembers.addModalTitle")}
        description={t("settings:projMembers.addModalDescription")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setAddOpen(false)}>
              {t("settings:common.cancel")}
            </Button>
            <Button
              type="submit"
              form="add-project-member-form"
              variant="primary"
              loading={addMutation.isPending}
              disabled={!selectedUserId}
            >
              {t("settings:projMembers.addButton")}
            </Button>
          </>
        }
      >
        <form id="add-project-member-form" onSubmit={handleAddSubmit} className="space-y-4">
          <div className="space-y-1.5">
            <label htmlFor="add-member-select" className="block text-12 font-medium text-secondary">
              {t("settings:projMembers.selectMemberLabel")}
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
                  {wm.name} ({wm.email}) — {t(WORKSPACE_ROLE_META[wm.role].labelKey)}
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1.5">
            <label htmlFor="add-member-role" className="block text-12 font-medium text-secondary">
              {t("settings:projMembers.projectRoleLabel")}
            </label>
            <select
              id="add-member-role"
              value={selectedIsGuest ? "viewer" : selectedRole}
              disabled={selectedIsGuest}
              onChange={(e) => setSelectedRole(e.target.value as ProjectRole)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle disabled:cursor-not-allowed disabled:bg-layer-disabled disabled:text-disabled"
            >
              <option value="admin">{t("settings:projMembers.roleOptions.admin")}</option>
              <option value="member">{t("settings:projMembers.roleOptions.member")}</option>
              <option value="viewer">{t("settings:projMembers.roleOptions.viewer")}</option>
            </select>
            <p className="text-11 text-tertiary">
              {selectedIsGuest
                ? t("settings:projMembers.guestRoleLockedHint")
                : t(PROJECT_ROLE_META[selectedRole].descriptionKey)}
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
        title={t("settings:projMembers.removeModalTitle")}
        description={
          <>
            {t("settings:projMembers.removeModalDescBefore")}
            <strong className="text-primary">{removeTarget?.name}</strong>
            {t("settings:projMembers.removeModalDescMid")}
            <strong className="text-primary">{project.name}</strong>
            {t("settings:projMembers.removeModalDescEnd")}
            {project.is_private
              ? t("settings:projMembers.removePrivateHint")
              : t("settings:projMembers.removeGuestHint")}
          </>
        }
        confirmText={t("settings:projMembers.confirmRemove")}
        loading={removeMutation.isPending}
        error={removeError}
      />
    </div>
  );
}
