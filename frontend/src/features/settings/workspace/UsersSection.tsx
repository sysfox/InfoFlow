import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Ban,
  Check,
  CheckCircle2,
  Copy,
  KeyRound,
  Plus,
  RefreshCw,
  Shield,
  ShieldOff,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { useAuth } from "../../../hooks/useAuth";
import type { WorkspaceRole } from "../../../types/api";
import { Avatar, Badge, Button, EmptyState, Input, Modal, Spinner } from "../../../components/ui";
import { ConfirmDeleteModal, SettingsCard, SettingsNotice } from "../SettingsComponents";
import { copyToClipboard, formatDate, WORKSPACE_ROLE_META } from "../constants";
import {
  evaluateStrongPassword,
  generateStrongPassword,
  ResetPasswordModal,
  StrongPasswordChecklist,
} from "./ResetPasswordModal";

interface AdminUserRow {
  id: string;
  email: string;
  name: string;
  avatar_color: string;
  avatar_url?: string;
  is_active: boolean;
  is_system_admin: boolean;
  workspace_count: number;
  created_at: string;
  updated_at: string;
}

export function UsersSection({ workspaceId }: { workspaceId?: string }) {
  const { t } = useTranslation(["settings", "common"]);
  const { user: currentUser } = useAuth();
  const queryClient = useQueryClient();

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<"" | "active" | "disabled">("");
  const [roleFilter, setRoleFilter] = useState<"" | "admin" | "user">("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");
  const [feedbackError, setFeedbackError] = useState("");

  const [createOpen, setCreateOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [isSysAdmin, setIsSysAdmin] = useState(false);
  const [addToWorkspace, setAddToWorkspace] = useState(Boolean(workspaceId));
  const [wsRole, setWsRole] = useState<WorkspaceRole>("member");
  const [createError, setCreateError] = useState("");
  const [copiedPw, setCopiedPw] = useState(false);

  const [resetTarget, setResetTarget] = useState<AdminUserRow | null>(null);
  const [disableTarget, setDisableTarget] = useState<AdminUserRow | null>(null);
  const [disableError, setDisableError] = useState("");

  const usersQuery = useQuery({
    queryKey: ["admin-users", search, statusFilter, roleFilter],
    queryFn: () =>
      api.getList<AdminUserRow>("/api/v1/admin/users", {
        q: search.trim() || undefined,
        status: statusFilter || undefined,
        role: roleFilter || undefined,
        limit: 100,
      }),
  });

  const users = usersQuery.data?.data ?? [];
  const total = usersQuery.data?.meta?.total ?? users.length;
  const activeAdminCount = users.filter((u) => u.is_active && u.is_system_admin).length;

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ["admin-users"] });
    if (workspaceId) {
      void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspaceId] });
    }
  };

  const createMutation = useMutation({
    mutationFn: (payload: {
      email: string;
      name: string;
      password: string;
      is_system_admin: boolean;
      workspace_id?: string;
      workspace_role?: WorkspaceRole;
    }) => api.postData<AdminUserRow>("/api/v1/admin/users", payload),
    onSuccess: (created) => {
      setCreateOpen(false);
      setEmail("");
      setName("");
      setPassword("");
      setIsSysAdmin(false);
      setCreateError("");
      setFeedbackError("");
      setFeedbackSuccess(t("settings:adminUsers.createdSuccess", { name: created.name }));
      invalidate();
    },
    onError: (err) => {
      setCreateError(err instanceof ApiError ? err.message : t("settings:adminUsers.createFailed"));
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({
      userId,
      patch,
    }: {
      userId: string;
      patch: { is_active?: boolean; is_system_admin?: boolean };
    }) => api.patchData<AdminUserRow>(`/api/v1/admin/users/${encodeURIComponent(userId)}`, patch),
    onSuccess: (updated, vars) => {
      setDisableTarget(null);
      setDisableError("");
      setFeedbackError("");
      if (vars.patch.is_active === false) {
        setFeedbackSuccess(t("settings:adminUsers.disabledSuccess", { name: updated.name }));
      } else if (vars.patch.is_active === true) {
        setFeedbackSuccess(t("settings:adminUsers.enabledSuccess", { name: updated.name }));
      } else {
        setFeedbackSuccess(t("settings:adminUsers.updatedSuccess", { name: updated.name }));
      }
      invalidate();
    },
    onError: (err) => {
      const msg = err instanceof ApiError ? err.message : t("settings:adminUsers.updateFailed");
      if (disableTarget) {
        setDisableError(msg);
      } else {
        setFeedbackSuccess("");
        setFeedbackError(msg);
      }
    },
  });

  const handleCreateSubmit = (e: FormEvent) => {
    e.preventDefault();
    setCreateError("");
    if (!evaluateStrongPassword(password).valid) {
      setCreateError(t("settings:adminUsers.passwordWeakError"));
      return;
    }
    const payload: {
      email: string;
      name: string;
      password: string;
      is_system_admin: boolean;
      workspace_id?: string;
      workspace_role?: WorkspaceRole;
    } = {
      email: email.trim(),
      name: name.trim(),
      password,
      is_system_admin: isSysAdmin,
    };
    if (workspaceId && addToWorkspace) {
      payload.workspace_id = workspaceId;
      payload.workspace_role = wsRole;
    }
    createMutation.mutate(payload);
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={
          total > 0
            ? t("settings:adminUsers.cardTitleWithCount", { count: total })
            : t("settings:adminUsers.cardTitle")
        }
        actions={
          <Button
            variant="primary"
            size="sm"
            onClick={() => {
              setCreateError("");
              setEmail("");
              setName("");
              setPassword("");
              setIsSysAdmin(false);
              setAddToWorkspace(Boolean(workspaceId));
              setWsRole("member");
              setCopiedPw(false);
              setCreateOpen(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{t("settings:adminUsers.addUser")}</span>
          </Button>
        }
      >
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("settings:adminUsers.searchPlaceholder")}
            aria-label={t("settings:adminUsers.searchPlaceholder")}
            className="h-8 w-full sm:w-64 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
          />
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value as "" | "active" | "disabled")}
            aria-label={t("settings:adminUsers.columns.status")}
            className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
          >
            <option value="">{t("settings:adminUsers.filters.allStatuses")}</option>
            <option value="active">{t("settings:adminUsers.status.active")}</option>
            <option value="disabled">{t("settings:adminUsers.status.disabled")}</option>
          </select>
          <select
            value={roleFilter}
            onChange={(e) => setRoleFilter(e.target.value as "" | "admin" | "user")}
            aria-label={t("settings:adminUsers.columns.role")}
            className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
          >
            <option value="">{t("settings:adminUsers.filters.allRoles")}</option>
            <option value="admin">{t("settings:adminUsers.roles.admin")}</option>
            <option value="user">{t("settings:adminUsers.roles.user")}</option>
          </select>
        </div>

        {usersQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("settings:adminUsers.loading")} />
          </div>
        ) : usersQuery.isError ? (
          <SettingsNotice variant="danger">
            {usersQuery.error instanceof ApiError
              ? usersQuery.error.message
              : t("settings:adminUsers.loadFailed")}
          </SettingsNotice>
        ) : users.length === 0 ? (
          <EmptyState
            icon={<Users className="h-5 w-5" />}
            title={t("settings:adminUsers.emptyTitle")}
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-4 py-2.5 whitespace-nowrap">{t("settings:common.member")}</th>
                  <th className="px-3 py-2.5 whitespace-nowrap">{t("settings:adminUsers.columns.role")}</th>
                  <th className="px-3 py-2.5 whitespace-nowrap">{t("settings:adminUsers.columns.status")}</th>
                  <th className="px-3 py-2.5 whitespace-nowrap">{t("settings:adminUsers.columns.workspaces")}</th>
                  <th className="px-3 py-2.5 whitespace-nowrap">{t("settings:common.joinedAt")}</th>
                  <th className="px-4 py-2.5 text-right whitespace-nowrap">{t("settings:common.actions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {users.map((u) => {
                  const isSelf = u.id === currentUser?.id;
                  const isLastAdmin = u.is_active && u.is_system_admin && activeAdminCount <= 1;
                  return (
                    <tr key={u.id} className="transition-colors hover:bg-layer-transparent-hover">
                      <td className="px-4 py-3 max-w-[240px]">
                        <div className="flex items-center gap-3 min-w-0">
                          <Avatar name={u.name} color={u.avatar_color} src={u.avatar_url} size="lg" />
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="truncate font-medium text-primary">{u.name}</span>
                              {isSelf && (
                                <Badge variant="accent" size="sm">
                                  {t("settings:common.you")}
                                </Badge>
                              )}
                            </div>
                            <p className="truncate text-12 text-tertiary">{u.email}</p>
                          </div>
                        </div>
                      </td>
                      <td className="px-3 py-3 whitespace-nowrap">
                        <Badge variant={u.is_system_admin ? "accent" : "neutral"} size="sm">
                          {t(u.is_system_admin ? "settings:adminUsers.roles.admin" : "settings:adminUsers.roles.user")}
                        </Badge>
                      </td>
                      <td className="px-3 py-3 whitespace-nowrap">
                        <Badge variant={u.is_active ? "success" : "danger"} size="sm">
                          {t(u.is_active ? "settings:adminUsers.status.active" : "settings:adminUsers.status.disabled")}
                        </Badge>
                      </td>
                      <td className="px-3 py-3 font-code text-12 text-secondary whitespace-nowrap">
                        {u.workspace_count}
                      </td>
                      <td className="px-3 py-3 text-12 text-secondary whitespace-nowrap">
                        {formatDate(u.created_at)}
                      </td>
                      <td className="px-4 py-3 text-right whitespace-nowrap">
                        <div className="inline-flex items-center justify-end gap-1">
                          {!isSelf && (
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => setResetTarget(u)}
                              title={t("settings:adminUsers.resetPassword")}
                              className="whitespace-nowrap"
                            >
                              <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>{t("settings:adminUsers.resetPassword")}</span>
                            </Button>
                          )}
                          {!isSelf && !isLastAdmin && (
                            <Button
                              variant="ghost"
                              size="sm"
                              disabled={updateMutation.isPending}
                              onClick={() =>
                                updateMutation.mutate({
                                  userId: u.id,
                                  patch: { is_system_admin: !u.is_system_admin },
                                })
                              }
                              title={t(
                                u.is_system_admin
                                  ? "settings:adminUsers.removeAdmin"
                                  : "settings:adminUsers.makeAdmin"
                              )}
                            >
                              {u.is_system_admin ? (
                                <ShieldOff className="h-3.5 w-3.5" aria-hidden="true" />
                              ) : (
                                <Shield className="h-3.5 w-3.5" aria-hidden="true" />
                              )}
                            </Button>
                          )}
                          {!isSelf && (u.is_active ? !isLastAdmin : true) && (
                            <Button
                              variant="ghost"
                              size="sm"
                              disabled={updateMutation.isPending}
                              className={
                                u.is_active
                                  ? "text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                                  : "text-success-primary hover:bg-success-subtle"
                              }
                              onClick={() => {
                                if (u.is_active) {
                                  setDisableError("");
                                  setDisableTarget(u);
                                } else {
                                  updateMutation.mutate({
                                    userId: u.id,
                                    patch: { is_active: true },
                                  });
                                }
                              }}
                              title={t(
                                u.is_active ? "settings:adminUsers.disableUser" : "settings:adminUsers.enableUser"
                              )}
                            >
                              {u.is_active ? (
                                <Ban className="h-3.5 w-3.5" aria-hidden="true" />
                              ) : (
                                <CheckCircle2 className="h-3.5 w-3.5" aria-hidden="true" />
                              )}
                            </Button>
                          )}
                          {isSelf && <span className="text-11 text-tertiary">—</span>}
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

      <Modal
        open={createOpen}
        onClose={() => {
          if (!createMutation.isPending) {
            setPassword("");
            setCreateOpen(false);
          }
        }}
        title={t("settings:adminUsers.createModalTitle")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" disabled={createMutation.isPending} onClick={() => setCreateOpen(false)}>
              {t("settings:common.cancel")}
            </Button>
            <Button
              type="submit"
              form="admin-create-user-form"
              variant="primary"
              loading={createMutation.isPending}
              disabled={!email.trim() || !name.trim() || !evaluateStrongPassword(password).valid}
            >
              {t("settings:adminUsers.createSubmit")}
            </Button>
          </>
        }
      >
        <form id="admin-create-user-form" onSubmit={handleCreateSubmit} className="space-y-4">
          <Input
            id="admin-user-email"
            type="email"
            label={t("settings:adminUsers.emailLabel")}
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            required
            autoFocus
          />
          <Input
            id="admin-user-name"
            label={t("settings:adminUsers.nameLabel")}
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
          />
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <label htmlFor="admin-user-password" className="text-12 font-medium text-secondary">
                {t("settings:adminUsers.newPasswordLabel")}
              </label>
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    setPassword(generateStrongPassword(16));
                    setCopiedPw(false);
                  }}
                >
                  <RefreshCw className="h-3 w-3" aria-hidden="true" />
                  <span>{t("settings:adminUsers.generatePassword")}</span>
                </Button>
                {password && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={async () => {
                      await copyToClipboard(password).catch(() => {});
                      setCopiedPw(true);
                      window.setTimeout(() => setCopiedPw(false), 1800);
                    }}
                  >
                    {copiedPw ? (
                      <Check className="h-3 w-3 text-success-primary" aria-hidden="true" />
                    ) : (
                      <Copy className="h-3 w-3" aria-hidden="true" />
                    )}
                    <span>{copiedPw ? t("settings:common.copied") : t("settings:common.copy")}</span>
                  </Button>
                )}
              </div>
            </div>
            <Input
              id="admin-user-password"
              type="text"
              value={password}
              autoComplete="new-password"
              onChange={(e) => setPassword(e.target.value)}
              className="font-code"
              required
            />
            <StrongPasswordChecklist password={password} />
          </div>

          <label className="flex items-center gap-2 text-12 text-secondary cursor-pointer">
            <input
              type="checkbox"
              checked={isSysAdmin}
              onChange={(e) => setIsSysAdmin(e.target.checked)}
              className="h-3.5 w-3.5 rounded border-subtle accent-[var(--bg-accent-primary)]"
            />
            <span>{t("settings:adminUsers.isSystemAdminLabel")}</span>
          </label>

          {workspaceId && (
            <div className="space-y-2 rounded-lg border border-subtle bg-layer-1/50 p-3">
              <label className="flex items-center gap-2 text-12 text-secondary cursor-pointer">
                <input
                  type="checkbox"
                  checked={addToWorkspace}
                  onChange={(e) => setAddToWorkspace(e.target.checked)}
                  className="h-3.5 w-3.5 rounded border-subtle accent-[var(--bg-accent-primary)]"
                />
                <span>{t("settings:adminUsers.addToCurrentWorkspace")}</span>
              </label>
              {addToWorkspace && (
                <select
                  aria-label={t("settings:common.role")}
                  value={wsRole}
                  onChange={(e) => setWsRole(e.target.value as WorkspaceRole)}
                  className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary outline-none focus:border-accent-strong"
                >
                  {(["member", "admin", "guest", "owner"] as WorkspaceRole[]).map((r) => (
                    <option key={r} value={r}>
                      {t(WORKSPACE_ROLE_META[r].labelKey)}
                    </option>
                  ))}
                </select>
              )}
            </div>
          )}

          {createError && <SettingsNotice variant="danger">{createError}</SettingsNotice>}
        </form>
      </Modal>

      <ResetPasswordModal
        open={Boolean(resetTarget)}
        target={
          resetTarget
            ? { userId: resetTarget.id, name: resetTarget.name, email: resetTarget.email }
            : null
        }
        onClose={() => setResetTarget(null)}
        onSuccess={(msg) => {
          setFeedbackError("");
          setFeedbackSuccess(msg);
        }}
      />

      <ConfirmDeleteModal
        open={Boolean(disableTarget)}
        onClose={() => setDisableTarget(null)}
        onConfirm={() => {
          if (disableTarget) {
            updateMutation.mutate({ userId: disableTarget.id, patch: { is_active: false } });
          }
        }}
        title={t("settings:adminUsers.disableModalTitle")}
        description={t("settings:adminUsers.disableModalDesc", { name: disableTarget?.name ?? "" })}
        confirmText={t("settings:adminUsers.confirmDisable")}
        loading={updateMutation.isPending}
        error={disableError}
      />
    </div>
  );
}
