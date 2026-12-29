import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Pencil, Plus, Search, Tag, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Button, EmptyState, Input, Modal, Spinner } from "../../../components/ui";
import {
  ColorSwatchPicker,
  ConfirmDeleteModal,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDate,
  isValidHexColor,
  STATE_LABEL_COLOR_PALETTE,
  type ProjectDetail,
  type ProjectDetailLabel,
} from "../constants";

export function LabelsSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const { t } = useTranslation("settings");
  const queryClient = useQueryClient();
  const canAdmin = project.access.can_admin;

  const labelsQuery = useQuery({
    queryKey: ["labels", workspaceId, project.id],
    queryFn: () =>
      api.getData<ProjectDetailLabel[]>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels`
      ),
    initialData: project.labels,
  });

  const labels = labelsQuery.data ?? [];

  const [search, setSearch] = useState("");
  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingLabel, setEditingLabel] = useState<ProjectDetailLabel | null>(null);
  const [labelName, setLabelName] = useState("");
  const [labelColor, setLabelColor] = useState<string>(STATE_LABEL_COLOR_PALETTE[2]);
  const [editorError, setEditorError] = useState("");

  const [deleteTarget, setDeleteTarget] = useState<ProjectDetailLabel | null>(null);
  const [deleteError, setDeleteError] = useState("");

  const filteredLabels = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return labels;
    return labels.filter((l) => l.name.toLowerCase().includes(q));
  }, [labels, search]);

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, project.id] });
  };

  const openCreate = () => {
    setEditingLabel(null);
    setLabelName("");
    setLabelColor(STATE_LABEL_COLOR_PALETTE[2]);
    setEditorError("");
    setEditorOpen(true);
  };

  const openEdit = (lbl: ProjectDetailLabel) => {
    setEditingLabel(lbl);
    setLabelName(lbl.name);
    setLabelColor(lbl.color);
    setEditorError("");
    setEditorOpen(true);
  };

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload = { name: labelName.trim(), color: labelColor.trim() };
      if (editingLabel) {
        return api.patchData<ProjectDetailLabel>(
          `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels/${editingLabel.id}`,
          payload
        );
      }
      return api.postData<ProjectDetailLabel>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels`,
        payload
      );
    },
    onSuccess: (saved) => {
      setEditorOpen(false);
      setFeedbackError("");
      setFeedbackSuccess(
        editingLabel
          ? t("labels.updatedSuccess", { name: saved.name })
          : t("labels.createdSuccess", { name: saved.name })
      );
      invalidate();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "LABEL_EXISTS") {
        setEditorError(t("labels.existsError"));
        return;
      }
      setEditorError(err instanceof ApiError ? err.message : t("labels.saveFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (labelId: string) =>
      api.delete(`/api/v1/workspaces/${workspaceId}/projects/${project.id}/labels/${labelId}`),
    onSuccess: () => {
      const deletedName = deleteTarget?.name ?? "";
      setDeleteTarget(null);
      setDeleteError("");
      setFeedbackError("");
      setFeedbackSuccess(t("labels.deletedSuccess", { name: deletedName }));
      invalidate();
    },
    onError: (err) => {
      setDeleteError(err instanceof ApiError ? err.message : t("labels.deleteFailed"));
    },
  });

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    setEditorError("");
    const trimmed = labelName.trim();
    if (!trimmed || trimmed.length > 60) {
      setEditorError(t("labels.nameValidation"));
      return;
    }
    if (!isValidHexColor(labelColor)) {
      setEditorError(t("labels.colorValidation"));
      return;
    }
    saveMutation.mutate();
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={
          labels.length > 0
            ? t("labels.cardTitleWithCount", { count: labels.length })
            : t("labels.cardTitle")
        }
        description={t("labels.cardDescription")}
        actions={
          canAdmin && (
            <Button variant="primary" size="sm" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              <span>{t("labels.newButton")}</span>
            </Button>
          )
        }
      >
        {labelsQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("labels.loading")} />
          </div>
        ) : labels.length === 0 ? (
          <EmptyState
            icon={<Tag className="h-5 w-5" />}
            title={t("labels.emptyTitle")}
            description={t("labels.emptyDescription")}
            action={
              canAdmin ? (
                <Button variant="primary" size="sm" onClick={openCreate}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t("labels.createFirstButton")}</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="space-y-4">
            {labels.length > 5 && (
              <div className="max-w-xs">
                <Input
                  placeholder={t("labels.searchPlaceholder")}
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  leftIcon={<Search className="h-3.5 w-3.5" />}
                />
              </div>
            )}

            {filteredLabels.length === 0 ? (
              <p className="py-6 text-center text-13 text-tertiary">
                {t("labels.noMatches", { query: search })}
              </p>
            ) : (
              <ul className="divide-y divide-subtle rounded-lg border border-subtle overflow-hidden">
                {filteredLabels.map((lbl) => (
                  <li
                    key={lbl.id}
                    className="flex items-center justify-between gap-3 bg-surface-1 px-4 py-2.5 transition-colors hover:bg-layer-transparent-hover"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      <span
                        className="h-3 w-3 shrink-0 rounded-full ring-1 ring-black/10"
                        style={{ backgroundColor: lbl.color }}
                        aria-hidden="true"
                      />
                      <span className="truncate text-13 font-medium text-primary">{lbl.name}</span>
                      <code className="hidden rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary sm:inline">
                        {lbl.color}
                      </code>
                    </div>

                    <div className="flex items-center gap-3 shrink-0">
                      <span className="hidden text-11 text-tertiary sm:inline">
                        {formatDate(lbl.created_at)}
                      </span>
                      {canAdmin && (
                        <div className="flex items-center gap-1">
                          <button
                            type="button"
                            onClick={() => openEdit(lbl)}
                            title={t("labels.editTooltip")}
                            aria-label={t("labels.editAria", { name: lbl.name })}
                            className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-layer-transparent-hover hover:text-icon-primary"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setDeleteError("");
                              setDeleteTarget(lbl);
                            }}
                            title={t("labels.deleteTooltip")}
                            aria-label={t("labels.deleteAria", { name: lbl.name })}
                            className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-danger-subtle hover:text-danger-primary"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </SettingsCard>

      {/* Create / Edit Label Modal */}
      <Modal
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        title={
          editingLabel
            ? t("labels.editModalTitle", { name: editingLabel.name })
            : t("labels.createModalTitle")
        }
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditorOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              form="label-editor-form"
              variant="primary"
              loading={saveMutation.isPending}
            >
              {editingLabel ? t("labels.saveChanges") : t("labels.createLabel")}
            </Button>
          </>
        }
      >
        <form id="label-editor-form" onSubmit={handleSave} className="space-y-4">
          <div className="flex items-center gap-2 rounded-lg border border-subtle bg-layer-1/50 px-3.5 py-2.5">
            <span className="text-12 text-tertiary">{t("labels.preview")}</span>
            <span className="inline-flex items-center gap-1.5 rounded-full border border-subtle bg-surface-1 px-2.5 py-0.5 text-12 font-medium text-primary">
              <span
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: isValidHexColor(labelColor) ? labelColor : "#3f76ff" }}
              />
              {labelName.trim() || t("labels.previewFallback")}
            </span>
          </div>

          <Input
            id="label-name"
            label={t("labels.nameLabel")}
            placeholder={t("labels.namePlaceholder")}
            maxLength={60}
            value={labelName}
            autoFocus
            onChange={(e) => setLabelName(e.target.value)}
            required
          />

          <ColorSwatchPicker
            label={t("labels.colorLabel")}
            colors={STATE_LABEL_COLOR_PALETTE}
            value={labelColor}
            onChange={setLabelColor}
            allowCustom
          />

          {editorError && <SettingsNotice variant="danger">{editorError}</SettingsNotice>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title={t("labels.deleteModalTitle")}
        description={
          <>
            {t("labels.deleteModalDescBefore")}
            <strong className="text-primary">{deleteTarget?.name}</strong>
            {t("labels.deleteModalDescAfter")}
          </>
        }
        confirmText={t("common.confirmDelete")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
