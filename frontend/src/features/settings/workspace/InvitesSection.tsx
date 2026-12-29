import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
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
  { labelKey: "settings:wsInvites.presets.h24", value: 24 },
  { labelKey: "settings:wsInvites.presets.d7", value: 168 },
  { labelKey: "settings:wsInvites.presets.d30", value: 720 },
  { labelKey: "settings:wsInvites.presets.d90", value: 2160 },
] as const;

export function InvitesSection({ workspace }: { workspace: Workspace }) {
  const { t } = useTranslation(["settings", "common"]);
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
      setFormError(err instanceof ApiError ? err.message : t("settings:wsInvites.createFailed"));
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
      setDeleteError(err instanceof ApiError ? err.message : t("settings:wsInvites.deleteFailed"));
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
      setFormError(t("settings:wsInvites.hoursValidation"));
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
        setFormError(t("settings:wsInvites.maxUsesValidation"));
        return;
      }
      payload.max_uses = parsedMax;
    }

    createMutation.mutate(payload);
  };

  if (!isManager) {
    return (
      <SettingsNotice variant="warning" title={t("settings:common.adminsOnlyTitle")}>
        {t("settings:wsInvites.adminsOnlyDescription")}
      </SettingsNotice>
    );
  }

  const invites = invitesQuery.data ?? [];

  return (
    <div className="space-y-4">
      {createdInviteUrl && (
        <CopyableSecretBanner
          title={t("settings:wsInvites.bannerTitle")}
          description={t("settings:wsInvites.bannerDescription", {
            role: createdInviteRole ? t(WORKSPACE_ROLE_META[createdInviteRole].labelKey) : "",
          })}
          value={createdInviteUrl}
          onDismiss={() => {
            setCreatedInviteUrl(null);
            setCreatedInviteRole(null);
          }}
        />
      )}

      <SettingsCard
        title={
          invites.length > 0
            ? t("settings:wsInvites.cardTitleWithCount", { count: invites.length })
            : t("settings:wsInvites.cardTitle")
        }
        description={t("settings:wsInvites.cardDescription")}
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
            <span>{t("settings:wsInvites.createButton")}</span>
          </Button>
        }
      >
        {invitesQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("settings:wsInvites.loading")} />
          </div>
        ) : invitesQuery.isError ? (
          <SettingsNotice variant="danger">
            {invitesQuery.error instanceof ApiError
              ? invitesQuery.error.message
              : t("settings:wsInvites.loadFailed")}
          </SettingsNotice>
        ) : invites.length === 0 ? (
          <EmptyState
            icon={<Link2 className="h-5 w-5" />}
            title={t("settings:wsInvites.emptyTitle")}
            description={t("settings:wsInvites.emptyDescription")}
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
                <span>{t("settings:wsInvites.createFirstButton")}</span>
              </Button>
            }
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">{t("settings:wsInvites.columns.target")}</th>
                  <th className="px-4 py-2.5">{t("settings:wsInvites.columns.role")}</th>
                  <th className="px-4 py-2.5">{t("settings:wsInvites.columns.projects")}</th>
                  <th className="px-4 py-2.5">{t("settings:wsInvites.columns.uses")}</th>
                  <th className="px-4 py-2.5">{t("settings:wsInvites.columns.expires")}</th>
                  <th className="px-5 py-2.5 text-right">{t("settings:wsInvites.columns.actions")}</th>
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
                              <span className="font-medium text-primary">{t("settings:wsInvites.publicLink")}</span>
                            </>
                          )}
                          {expired && (
                            <Badge variant="danger" size="sm">
                              {t("settings:common.expired")}
                            </Badge>
                          )}
                          {!expired && exhausted && (
                            <Badge variant="warning" size="sm">
                              {t("settings:common.exhausted")}
                            </Badge>
                          )}
                        </div>
                      </td>

                      <td className="px-4 py-3">
                        <Badge variant={meta.variant} size="sm">
                          {t(meta.labelKey)}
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
                          <span className="text-12 text-tertiary">{t("settings:common.none")}</span>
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
                          <span>{t("settings:wsInvites.revokeButton")}</span>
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
        title={t("settings:wsInvites.modalTitle")}
        description={t("settings:wsInvites.modalDescription")}
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("settings:common.cancel")}
            </Button>
            <Button
              type="submit"
              form="create-invite-form"
              variant="primary"
              loading={createMutation.isPending}
            >
              {t("settings:wsInvites.modalSubmit")}
            </Button>
          </>
        }
      >
        <form id="create-invite-form" onSubmit={handleCreate} className="space-y-4">
          <Input
            id="invite-email"
            type="email"
            label={t("settings:wsInvites.emailLabel")}
            placeholder={t("settings:wsInvites.emailPlaceholder")}
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            hint={email.trim() ? t("settings:wsInvites.emailHintRestricted") : t("settings:wsInvites.emailHintPublic")}
          />

          <div className="space-y-1.5">
            <label htmlFor="invite-role" className="block text-12 font-medium text-secondary">
              {t("settings:wsInvites.roleLabel")}
            </label>
            <select
              id="invite-role"
              value={role}
              onChange={(e) => setRole(e.target.value as InviteRole)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              <option value="member">{t("settings:wsInvites.roleOptions.member")}</option>
              <option value="admin">{t("settings:wsInvites.roleOptions.admin")}</option>
              <option value="guest">{t("settings:wsInvites.roleOptions.guest")}</option>
            </select>
            <p className="text-11 text-tertiary">{t(WORKSPACE_ROLE_META[role].descriptionKey)}</p>
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Input
                id="invite-expiry"
                type="number"
                min={1}
                max={8760}
                label={t("settings:wsInvites.expiryLabel")}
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
                    {t(preset.labelKey)}
                  </button>
                ))}
              </div>
            </div>

            <Input
              id="invite-max-uses"
              type="number"
              min={1}
              label={t("settings:wsInvites.maxUsesLabel")}
              placeholder={
                email.trim()
                  ? t("settings:wsInvites.maxUsesPlaceholderBound")
                  : t("settings:wsInvites.maxUsesPlaceholderPublic")
              }
              value={email.trim() ? "1" : maxUses}
              disabled={Boolean(email.trim())}
              onChange={(e) => setMaxUses(e.target.value)}
            />
          </div>

          {/* Multi-select projects */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-12 font-medium text-secondary">
                {role === "guest"
                  ? t("settings:wsInvites.projectsLabelGuest")
                  : t("settings:wsInvites.projectsLabel")}
              </span>
              {selectedProjectIds.length > 0 && (
                <button
                  type="button"
                  onClick={() => setSelectedProjectIds([])}
                  className="text-11 text-link-primary hover:underline"
                >
                  {t("settings:wsInvites.clearSelection", { count: selectedProjectIds.length })}
                </button>
              )}
            </div>
            {projects.length === 0 ? (
              <p className="rounded-lg border border-dashed border-subtle bg-layer-1/50 px-3 py-2.5 text-12 text-tertiary">
                {t("settings:wsInvites.noProjects")}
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
                          {t("settings:common.private")}
                        </Badge>
                      )}
                    </label>
                  );
                })}
              </div>
            )}
            {role === "guest" && selectedProjectIds.length === 0 && (
              <SettingsNotice variant="warning">
                {t("settings:wsInvites.guestNoProjectWarning")}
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
        title={t("settings:wsInvites.revokeModalTitle")}
        description={
          <>
            {t("settings:wsInvites.revokeModalDescBefore")}
            <strong className="text-primary">
              {deleteTarget?.email ?? t("settings:wsInvites.revokeModalPublicTarget")}
            </strong>
            {t("settings:wsInvites.revokeModalDescAfter")}
          </>
        }
        confirmText={t("settings:wsInvites.confirmRevoke")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
