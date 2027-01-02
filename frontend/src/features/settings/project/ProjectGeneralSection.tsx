import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Archive, Lock, Save, Trash2, Upload } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Badge, Button, cn, Input, ProjectLogo } from "../../../components/ui";
import {
  PROJECT_IDENTIFIER_MAX_RUNES,
  validateProjectIdentifier,
} from "../../../lib/projectIdentifier";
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

const MAX_LOGO_BYTES = 2 * 1024 * 1024;
const ALLOWED_LOGO_MIMES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

export function ProjectGeneralSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const { t } = useTranslation(["settings", "common"]);
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const canAdmin = project.access.can_admin;
  const canDelete = project.access.can_delete_project;

  const [name, setName] = useState(project.name);
  const [identifier, setIdentifier] = useState(project.identifier);
  const [description, setDescription] = useState(project.description ?? "");
  const [icon, setIcon] = useState(project.icon || "folder");
  const [isPrivate, setIsPrivate] = useState(project.is_private);
  const [isArchived, setIsArchived] = useState(project.is_archived);
  const [error, setError] = useState("");
  const [success, setSuccess] = useState("");
  const [logoError, setLogoError] = useState("");
  const [logoSuccess, setLogoSuccess] = useState("");
  const logoInputRef = useRef<HTMLInputElement>(null);

  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  useEffect(() => {
    setName(project.name);
    setIdentifier(project.identifier);
    setDescription(project.description ?? "");
    setIcon(project.icon || "folder");
    setIsPrivate(project.is_private);
    setIsArchived(project.is_archived);
  }, [
    project.id,
    project.name,
    project.identifier,
    project.description,
    project.icon,
    project.is_private,
    project.is_archived,
  ]);

  const isDirty =
    name.trim() !== project.name ||
    identifier.trim() !== project.identifier ||
    description.trim() !== (project.description ?? "") ||
    icon !== (project.icon || "folder") ||
    isPrivate !== project.is_private ||
    isArchived !== project.is_archived;

  const uploadLogoMutation = useMutation({
    mutationFn: (file: File) => {
      const formData = new FormData();
      formData.append("file", file);
      return api.upload<ProjectDetail>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/logo`,
        formData
      );
    },
    onSuccess: (updated) => {
      setLogoError("");
      setLogoSuccess(t("projGeneral.logoUploaded"));
      queryClient.setQueryData<ProjectDetail | undefined>(
        ["project", workspaceId, project.id],
        (prev) => (prev ? { ...prev, logo_url: updated.logo_url } : prev)
      );
      void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
    },
    onError: (err) => {
      setLogoSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "CONTENT_MODERATION_REJECTED") {
          setLogoError(t("projGeneral.logoModerationRejected"));
          return;
        }
        if (err.code === "MODERATION_UNAVAILABLE") {
          setLogoError(t("projGeneral.logoModerationUnavailable"));
          return;
        }
        setLogoError(err.message);
        return;
      }
      setLogoError(t("projGeneral.logoUploadFailed"));
    },
  });

  const deleteLogoMutation = useMutation({
    mutationFn: () =>
      api.delete<{ data: ProjectDetail }>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/logo`
      ),
    onSuccess: () => {
      setLogoError("");
      setLogoSuccess(t("projGeneral.logoRemoved"));
      queryClient.setQueryData<ProjectDetail | undefined>(
        ["project", workspaceId, project.id],
        (prev) => (prev ? { ...prev, logo_url: "" } : prev)
      );
      void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
      void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
    },
    onError: (err) => {
      setLogoSuccess("");
      setLogoError(err instanceof ApiError ? err.message : t("projGeneral.logoRemoveFailed"));
    },
  });

  const handleLogoSelected = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setLogoError("");
    setLogoSuccess("");
    if (!ALLOWED_LOGO_MIMES.has(file.type.toLowerCase())) {
      setLogoError(t("projGeneral.logoTypeError"));
      return;
    }
    if (file.size > MAX_LOGO_BYTES) {
      setLogoError(t("projGeneral.logoSizeError"));
      return;
    }
    uploadLogoMutation.mutate(file);
  };

  const updateMutation = useMutation({
    mutationFn: (payload: {
      name: string;
      identifier: string;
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
      void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, project.id] });
    },
    onError: (err) => {
      setSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "IDENTIFIER_TAKEN") {
          setError(t("projGeneral.identifierTaken"));
          return;
        }
        if (err.code === "ISSUE_IDENTIFIER_CONFLICT") {
          setError(t("projGeneral.issueIdentifierConflict"));
          return;
        }
        setError(err.message);
        return;
      }
      setError(t("projGeneral.saveFailed"));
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
    const identRes = validateProjectIdentifier(identifier);
    if (!identRes.ok) {
      setError(t("projGeneral.identifierInvalid"));
      return;
    }
    if (trimmedDesc.length > 2000) {
      setError(t("projGeneral.descValidation"));
      return;
    }

    updateMutation.mutate({
      name: trimmedName,
      identifier: identRes.value,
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
          footer={
            <>
              <div className="flex flex-wrap items-center gap-3 text-12 text-tertiary">
                <span>
                  {t("projGeneral.identifierLabel")}{" "}
                  <code className="font-code text-primary">{project.identifier}</code>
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
                        setIdentifier(project.identifier);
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
            <div className="flex flex-wrap items-center gap-4">
              <ProjectLogo
                name={name || project.name}
                identifier={identifier || project.identifier}
                icon={icon}
                logoUrl={project.logo_url}
                className="h-12 w-12 rounded-xl"
                iconClassName="h-6 w-6"
              />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="truncate text-15 font-semibold text-primary">
                    {name || project.name}
                  </p>
                  <Badge variant="neutral" size="sm" className="font-code">
                    {identifier || project.identifier}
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
              </div>
              {canAdmin && (
                <div className="flex items-center gap-2">
                  <input
                    ref={logoInputRef}
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif"
                    aria-label={t("projGeneral.logoUpload")}
                    className="sr-only"
                    onChange={handleLogoSelected}
                  />
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    loading={uploadLogoMutation.isPending}
                    onClick={() => logoInputRef.current?.click()}
                  >
                    <Upload className="h-3.5 w-3.5" />
                    <span>{t("projGeneral.logoUpload")}</span>
                  </Button>
                  {project.logo_url && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      loading={deleteLogoMutation.isPending}
                      onClick={() => {
                        setLogoError("");
                        setLogoSuccess("");
                        deleteLogoMutation.mutate();
                      }}
                      className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      <span>{t("projGeneral.logoRemove")}</span>
                    </Button>
                  )}
                </div>
              )}
            </div>
            {logoError && <SettingsNotice variant="danger">{logoError}</SettingsNotice>}
            {logoSuccess && <SettingsNotice variant="success">{logoSuccess}</SettingsNotice>}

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
                value={identifier}
                disabled={!canAdmin}
                maxLength={PROJECT_IDENTIFIER_MAX_RUNES}
                onChange={(e) => {
                  setIdentifier(e.target.value);
                  setSuccess("");
                }}
                className="font-code"
                required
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
        resourceType={t("common:confirmDeleteModal.resourceTypes.project")}
        resourceName={`${project.name} (${project.identifier})`}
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
        requireAck
        confirmText={t("projGeneral.deleteConfirmText")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
