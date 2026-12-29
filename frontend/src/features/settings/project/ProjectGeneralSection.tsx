import { useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Archive, Lock, Save, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Badge, Button, cn, Input } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  ProjectIcon,
  SettingsCard,
  SettingsNotice,
  ToggleSwitch,
} from "../SettingsComponents";
import {
  formatDate,
  PROJECT_ICON_OPTIONS,
  type ProjectDetail,
} from "../constants";

export function ProjectGeneralSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const { t } = useTranslation("settings");
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const canAdmin = project.access.can_admin;
  const canDelete = project.access.can_delete_project;

  const [name, setName] = useState(project.name);
  const [description, setDescription] = useState(project.description ?? "");
  const [icon, setIcon] = useState(project.icon || "folder");
  const [isPrivate, setIsPrivate] = useState(project.is_private);
  const [isArchived, setIsArchived] = useState(project.is_archived);
  const [error, setError] = useState("");
  const [success, setSuccess] = useState("");

  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  useEffect(() => {
    setName(project.name);
    setDescription(project.description ?? "");
    setIcon(project.icon || "folder");
    setIsPrivate(project.is_private);
    setIsArchived(project.is_archived);
  }, [
    project.id,
    project.name,
    project.description,
    project.icon,
    project.is_private,
    project.is_archived,
  ]);

  const isDirty =
    name.trim() !== project.name ||
    description.trim() !== (project.description ?? "") ||
    icon !== (project.icon || "folder") ||
    isPrivate !== project.is_private ||
    isArchived !== project.is_archived;

  const updateMutation = useMutation({
    mutationFn: (payload: {
      name: string;
      description: string;
      icon: string;
      is_private: boolean;
      is_archived: boolean;
    }) =>
      api.patchData(`/api/v1/workspaces/${workspaceId}/projects/${project.id}`, payload),
    onSuccess: () => {
      setError("");
      setSuccess(t("projGeneral.saved"));
      void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
    },
    onError: (err) => {
      setSuccess("");
      setError(err instanceof ApiError ? err.message : t("projGeneral.saveFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () =>
      api.delete(`/api/v1/workspaces/${workspaceId}/projects/${project.id}`),
    onSuccess: async () => {
      setDeleteOpen(false);
      queryClient.removeQueries({ queryKey: ["project", workspaceId, project.id] });
      await queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
      navigate(`/w/${workspaceId}`, { replace: true });
    },
    onError: (err) => {
      setDeleteError(err instanceof ApiError ? err.message : t("projGeneral.deleteFailed"));
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canAdmin) return;
    setError("");
    setSuccess("");

    const trimmedName = name.trim();
    const trimmedDesc = description.trim();
    if (!trimmedName || trimmedName.length > 120) {
      setError(t("projGeneral.nameValidation"));
      return;
    }
    if (trimmedDesc.length > 2000) {
      setError(t("projGeneral.descValidation"));
      return;
    }

    updateMutation.mutate({
      name: trimmedName,
      description: trimmedDesc,
      icon,
      is_private: isPrivate,
      is_archived: isArchived,
    });
  };

  return (
    <div className="space-y-6">
      <form onSubmit={handleSubmit}>
        <SettingsCard
          title={t("projGeneral.cardTitle")}
          description={t("projGeneral.cardDescription")}
          footer={
            <>
              <div className="flex flex-wrap items-center gap-3 text-12 text-tertiary">
                <span>
                  {t("projGeneral.identifierLabel")}<code className="font-code text-primary">{project.identifier}</code>
                </span>
                <span>{t("common.createdAt", { date: formatDate(project.created_at) })}</span>
                {typeof project.issue_count === "number" && (
                  <span>{t("projGeneral.issueCount", { count: project.issue_count })}</span>
                )}
              </div>
              {canAdmin && (
                <div className="flex items-center gap-2">
                  {isDirty && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        setName(project.name);
                        setDescription(project.description ?? "");
                        setIcon(project.icon || "folder");
                        setIsPrivate(project.is_private);
                        setIsArchived(project.is_archived);
                        setError("");
                        setSuccess("");
                      }}
                    >
                      {t("common.reset")}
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
                    <span>{t("common.saveChanges")}</span>
                  </Button>
                </div>
              )}
            </>
          }
        >
          <div className="space-y-5">
            <div className="flex items-center gap-4">
              <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-accent-subtle text-accent-primary shrink-0">
                <ProjectIcon name={icon} className="h-6 w-6" />
              </div>
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="truncate text-15 font-semibold text-primary">
                    {name || project.name}
                  </p>
                  <Badge variant="neutral" size="sm" className="font-code">
                    {project.identifier}
                  </Badge>
                  {isPrivate && (
                    <Badge variant="warning" size="sm">
                      <Lock className="h-3 w-3" />
                      {t("common.private")}
                    </Badge>
                  )}
                  {isArchived && (
                    <Badge variant="neutral" size="sm">
                      <Archive className="h-3 w-3" />
                      {t("common.archived")}
                    </Badge>
                  )}
                </div>
                <p className="mt-0.5 text-12 text-tertiary">
                  {t("projGeneral.identifierHint", { identifier: project.identifier })}
                </p>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Input
                id="proj-settings-name"
                label={t("projGeneral.nameLabel")}
                value={name}
                disabled={!canAdmin}
                maxLength={120}
                onChange={(e) => {
                  setName(e.target.value);
                  setSuccess("");
                }}
                required
              />
              <Input
                id="proj-settings-identifier"
                label={t("projGeneral.projIdentifierLabel")}
                value={project.identifier}
                disabled
                className="font-code"
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="proj-settings-desc" className="text-12 font-medium text-secondary">
                {t("projGeneral.descLabel")}
              </label>
              <textarea
                id="proj-settings-desc"
                rows={3}
                value={description}
                disabled={!canAdmin}
                maxLength={2000}
                onChange={(e) => {
                  setDescription(e.target.value);
                  setSuccess("");
                }}
                placeholder={t("projGeneral.descPlaceholder")}
                className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle disabled:cursor-not-allowed disabled:bg-layer-disabled disabled:text-disabled resize-y"
              />
              <span className="text-right text-11 text-tertiary">{description.length} / 2000</span>
            </div>

            {/* Icon Picker */}
            <div className="space-y-2">
              <span className="block text-12 font-medium text-secondary">{t("projGeneral.iconLabel")}</span>
              <div
                className="grid grid-cols-4 gap-2 sm:grid-cols-6"
                role="radiogroup"
                aria-label={t("projGeneral.iconGroupAria")}
              >
                {PROJECT_ICON_OPTIONS.map((opt) => {
                  const selected = icon === opt.key;
                  return (
                    <button
                      key={opt.key}
                      type="button"
                      role="radio"
                      aria-checked={selected}
                      disabled={!canAdmin}
                      onClick={() => {
                        setIcon(opt.key);
                        setSuccess("");
                      }}
                      className={cn(
                        "flex flex-col items-center justify-center gap-1 rounded-lg border px-2 py-2.5 text-11 transition-colors",
                        "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                        "disabled:cursor-not-allowed disabled:opacity-60",
                        selected
                          ? "border-accent-strong bg-accent-subtle text-accent-primary font-medium"
                          : "border-subtle bg-surface-1 text-secondary hover:border-strong hover:text-primary"
                      )}
                    >
                      <ProjectIcon name={opt.key} className="h-4 w-4" />
                      <span>{t(`icons.${opt.key}` as const)}</span>
                    </button>
                  );
                })}
              </div>
            </div>

            {/* Toggles */}
            <div className="divide-y divide-subtle rounded-lg border border-subtle bg-layer-1/40 px-4">
              <div className="py-3.5">
                <ToggleSwitch
                  id="proj-private-toggle"
                  checked={isPrivate}
                  disabled={!canAdmin}
                  onChange={(next) => {
                    setIsPrivate(next);
                    setSuccess("");
                  }}
                  label={t("projGeneral.privateLabel")}
                  description={t("projGeneral.privateDescription")}
                />
              </div>
              <div className="py-3.5">
                <ToggleSwitch
                  id="proj-archived-toggle"
                  checked={isArchived}
                  disabled={!canAdmin}
                  onChange={(next) => {
                    setIsArchived(next);
                    setSuccess("");
                  }}
                  label={t("projGeneral.archivedLabel")}
                  description={t("projGeneral.archivedDescription")}
                />
              </div>
            </div>

            {error && <SettingsNotice variant="danger">{error}</SettingsNotice>}
            {success && <SettingsNotice variant="success">{success}</SettingsNotice>}
          </div>
        </SettingsCard>
      </form>

      {canDelete && (
        <SettingsCard
          danger
          title={t("common.dangerZone")}
          description={t("projGeneral.dangerDescription")}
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
              <span>{t("projGeneral.deleteButton")}</span>
            </Button>
          }
        />
      )}

      <ConfirmDeleteModal
        open={deleteOpen}
        onClose={() => setDeleteOpen(false)}
        onConfirm={() => deleteMutation.mutate()}
        title={t("projGeneral.deleteModalTitle")}
        description={
          <>
            {t("projGeneral.deleteModalDescBefore")}
            <strong className="text-primary">{project.name}</strong> (
            <code className="font-code text-12">{project.identifier}</code>)
            {t("projGeneral.deleteModalDescAfter")}
          </>
        }
        expectedValue={project.name}
        expectedLabel={t("projGeneral.deleteExpectedLabel", { name: project.name })}
        confirmText={t("projGeneral.deleteConfirmText")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
