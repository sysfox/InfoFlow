import { useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Save, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { Workspace } from "../../../types/api";
import { Avatar, Button, Input } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import { formatDate } from "../constants";

export function GeneralSection({ workspace }: { workspace: Workspace }) {
  const { t } = useTranslation("settings");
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
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");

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
          description={t("wsGeneral.cardDescription")}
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
            <div className="flex items-center gap-4">
              <Avatar
                name={name || workspace.name}
                color="var(--bg-accent-primary)"
                size="lg"
                shape="square"
                className="h-12 w-12 text-16"
              />
              <div className="min-w-0">
                <p className="truncate text-14 font-semibold text-primary">
                  {name || workspace.name}
                </p>
                <p className="text-12 font-code text-tertiary">/{slug || workspace.slug}</p>
              </div>
            </div>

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
                hint={t("wsGeneral.slugHint")}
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
          description={t("wsGeneral.dangerDescription")}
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
        description={
          <>
            {t("wsGeneral.deleteModalDescBefore")}
            <strong className="text-primary">{workspace.name}</strong>
            {t("wsGeneral.deleteModalDescAfter")}
          </>
        }
        expectedValue={workspace.name}
        expectedLabel={t("wsGeneral.deleteExpectedLabel", { name: workspace.name })}
        confirmText={t("wsGeneral.deleteConfirmText")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
