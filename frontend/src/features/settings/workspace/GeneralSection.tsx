import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Save, Trash2, Upload } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { Workspace } from "../../../types/api";
import { Avatar, Button, Input } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import { formatDate } from "../constants";

const MAX_LOGO_BYTES = 2 * 1024 * 1024;
const ALLOWED_LOGO_MIMES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

export function GeneralSection({ workspace }: { workspace: Workspace }) {
  const { t } = useTranslation(["settings", "common"]);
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
  const [logoError, setLogoError] = useState("");
  const [logoSuccess, setLogoSuccess] = useState("");
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const logoInputRef = useRef<HTMLInputElement>(null);

  const uploadLogoMutation = useMutation({
    mutationFn: (file: File) => {
      const formData = new FormData();
      formData.append("file", file);
      return api.upload<Workspace>(`/api/v1/workspaces/${workspace.id}/logo`, formData);
    },
    onSuccess: (updated) => {
      setLogoError("");
      setLogoSuccess(t("wsGeneral.logoUploaded"));
      queryClient.setQueryData(["workspace", workspace.id], updated);
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setLogoSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "CONTENT_MODERATION_REJECTED") {
          setLogoError(t("wsGeneral.logoModerationRejected"));
          return;
        }
        if (err.code === "MODERATION_UNAVAILABLE") {
          setLogoError(t("wsGeneral.logoModerationUnavailable"));
          return;
        }
        setLogoError(err.message);
        return;
      }
      setLogoError(t("wsGeneral.logoUploadFailed"));
    },
  });

  const deleteLogoMutation = useMutation({
    mutationFn: () => api.delete<{ data: Workspace }>(`/api/v1/workspaces/${workspace.id}/logo`),
    onSuccess: (res) => {
      setLogoError("");
      setLogoSuccess(t("wsGeneral.logoRemoved"));
      if (res && typeof res === "object" && "data" in res && res.data) {
        queryClient.setQueryData(["workspace", workspace.id], res.data);
      } else {
        queryClient.setQueryData<Workspace | null>(["workspace", workspace.id], (prev) =>
          prev ? { ...prev, logo_url: "" } : prev
        );
      }
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setLogoSuccess("");
      setLogoError(err instanceof ApiError ? err.message : t("wsGeneral.logoRemoveFailed"));
    },
  });

  const handleLogoSelected = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setLogoError("");
    setLogoSuccess("");
    if (!ALLOWED_LOGO_MIMES.has(file.type.toLowerCase())) {
      setLogoError(t("wsGeneral.logoTypeError"));
      return;
    }
    if (file.size > MAX_LOGO_BYTES) {
      setLogoError(t("wsGeneral.logoSizeError"));
      return;
    }
    uploadLogoMutation.mutate(file);
  };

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
      setSuccess(t("wsGeneral.saved"));
      queryClient.setQueryData(["workspace", workspace.id], updated);
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    onError: (err) => {
      setSuccess("");
      if (err instanceof ApiError) {
        if (err.code === "SLUG_TAKEN") {
          setError(t("wsGeneral.slugTaken"));
          return;
        }
        setError(err.message);
      } else {
        setError(t("wsGeneral.saveFailed"));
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
      setDeleteError(err instanceof ApiError ? err.message : t("wsGeneral.deleteFailed"));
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
      setError(t("wsGeneral.nameValidation"));
      return;
    }
    if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(trimmedSlug) || trimmedSlug.length < 2 || trimmedSlug.length > 64) {
      setError(t("wsGeneral.slugValidation"));
      return;
    }
    if (trimmedDesc.length > 1000) {
      setError(t("wsGeneral.descValidation"));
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
        <SettingsNotice variant="warning" title={t("common.readOnlyTitle")}>
          {t("wsGeneral.readOnlyDescription")}
        </SettingsNotice>
      )}

      <form onSubmit={handleSubmit}>
        <SettingsCard
          title={t("wsGeneral.cardTitle")}
          footer={
            <>
              <span className="text-12 text-tertiary">
                {t("common.createdAt", { date: formatDate(workspace.created_at) })}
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
              <Avatar
                name={name || workspace.name}
                color="var(--bg-accent-primary)"
                src={workspace.logo_url}
                size="lg"
                shape="square"
                className="h-12 w-12 text-16"
              />
              <div className="min-w-0 flex-1">
                <p className="truncate text-14 font-semibold text-primary">
                  {name || workspace.name}
                </p>
                <p className="text-12 font-code text-tertiary">/{slug || workspace.slug}</p>
              </div>
              {canEdit && (
                <div className="flex items-center gap-2">
                  <input
                    ref={logoInputRef}
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif"
                    aria-label={t("wsGeneral.logoUpload")}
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
                    <span>{t("wsGeneral.logoUpload")}</span>
                  </Button>
                  {workspace.logo_url && (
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
                      <span>{t("wsGeneral.logoRemove")}</span>
                    </Button>
                  )}
                </div>
              )}
            </div>
            {logoError && <SettingsNotice variant="danger">{logoError}</SettingsNotice>}
            {logoSuccess && <SettingsNotice variant="success">{logoSuccess}</SettingsNotice>}

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Input
                id="ws-settings-name"
                label={t("wsGeneral.nameLabel")}
                value={name}
                disabled={!canEdit}
                maxLength={120}
                onChange={(e) => {
                  setName(e.target.value);
                  setSuccess("");
                }}
                placeholder={t("wsGeneral.namePlaceholder")}
                required
              />
              <Input
                id="ws-settings-slug"
                label={t("wsGeneral.slugLabel")}
                value={slug}
                disabled={!canEdit}
                maxLength={64}
                onChange={(e) => {
                  setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""));
                  setSuccess("");
                }}
                placeholder={t("wsGeneral.slugPlaceholder")}
                className="font-code"
                required
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <label htmlFor="ws-settings-desc" className="text-12 font-medium text-secondary">
                {t("wsGeneral.descLabel")}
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
                placeholder={t("wsGeneral.descPlaceholder")}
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
              <span>{t("wsGeneral.deleteButton")}</span>
            </Button>
          }
        />
      )}

      <ConfirmDeleteModal
        open={deleteOpen}
        onClose={() => setDeleteOpen(false)}
        onConfirm={() => deleteMutation.mutate()}
        title={t("wsGeneral.deleteModalTitle")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.workspace")}
        resourceName={workspace.name}
        description={
          <>
            {t("wsGeneral.deleteModalDescBefore")}
            <strong className="text-primary">{workspace.name}</strong>
            {t("wsGeneral.deleteModalDescAfter")}
          </>
        }
        expectedValue={workspace.name}
        expectedLabel={t("wsGeneral.deleteExpectedLabel", { name: workspace.name })}
        requireAck
        confirmText={t("wsGeneral.deleteConfirmText")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
