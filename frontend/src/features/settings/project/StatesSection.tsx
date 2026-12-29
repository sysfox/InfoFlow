import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Pencil, Plus, Star, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { StateGroup } from "../../../types/api";
import { Badge, Button, Input, Modal, Spinner } from "../../../components/ui";
import {
  ColorSwatchPicker,
  SettingsCard,
  SettingsNotice,
  StateGroupIcon,
  ToggleSwitch,
} from "../SettingsComponents";
import {
  isValidHexColor,
  STATE_GROUP_META,
  STATE_GROUP_ORDER,
  STATE_LABEL_COLOR_PALETTE,
  type ProjectDetail,
  type ProjectDetailState,
} from "../constants";

export function StatesSection({
  workspaceId,
  project,
}: {
  workspaceId: string;
  project: ProjectDetail;
}) {
  const { t } = useTranslation(["settings", "common"]);
  const queryClient = useQueryClient();
  const canAdmin = project.access.can_admin;

  const statesQuery = useQuery({
    queryKey: ["states", workspaceId, project.id],
    queryFn: () =>
      api.getData<ProjectDetailState[]>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states`
      ),
    initialData: project.states,
  });

  const states = statesQuery.data ?? [];

  const grouped = useMemo(() => {
    const map = new Map<StateGroup, ProjectDetailState[]>();
    for (const g of STATE_GROUP_ORDER) map.set(g, []);
    for (const st of states) {
      const list = map.get(st.state_group) ?? [];
      list.push(st);
      map.set(st.state_group, list);
    }
    return map;
  }, [states]);

  const [feedbackError, setFeedbackError] = useState("");
  const [feedbackSuccess, setFeedbackSuccess] = useState("");

  // Create / Edit modal state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingState, setEditingState] = useState<ProjectDetailState | null>(null);
  const [stateName, setStateName] = useState("");
  const [stateGroup, setStateGroup] = useState<StateGroup>("unstarted");
  const [stateColor, setStateColor] = useState(STATE_GROUP_META.unstarted.defaultColor);
  const [stateIsDefault, setStateIsDefault] = useState(false);
  const [editorError, setEditorError] = useState("");

  // Safe Delete modal state
  const [deleteTarget, setDeleteTarget] = useState<ProjectDetailState | null>(null);
  const [targetStateId, setTargetStateId] = useState("");
  const [requiresMigration, setRequiresMigration] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  const remainingStates = useMemo(
    () => (deleteTarget ? states.filter((s) => s.id !== deleteTarget.id) : []),
    [states, deleteTarget]
  );

  const invalidateProjectMeta = () => {
    void queryClient.invalidateQueries({ queryKey: ["states", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, project.id] });
    void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, project.id] });
  };

  const openCreate = (defaultGroup: StateGroup = "unstarted") => {
    setEditingState(null);
    setStateName("");
    setStateGroup(defaultGroup);
    setStateColor(STATE_GROUP_META[defaultGroup].defaultColor);
    setStateIsDefault(false);
    setEditorError("");
    setEditorOpen(true);
  };

  const openEdit = (st: ProjectDetailState) => {
    setEditingState(st);
    setStateName(st.name);
    setStateGroup(st.state_group);
    setStateColor(st.color);
    setStateIsDefault(st.is_default);
    setEditorError("");
    setEditorOpen(true);
  };

  const openDelete = (st: ProjectDetailState) => {
    setDeleteTarget(st);
    setTargetStateId("");
    setRequiresMigration(false);
    setDeleteError("");
  };

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload = {
        name: stateName.trim(),
        state_group: stateGroup,
        color: stateColor.trim(),
        is_default: stateIsDefault,
      };
      if (editingState) {
        return api.patchData<ProjectDetailState>(
          `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${editingState.id}`,
          payload
        );
      }
      return api.postData<ProjectDetailState>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states`,
        payload
      );
    },
    onSuccess: (saved) => {
      setEditorOpen(false);
      setFeedbackError("");
      setFeedbackSuccess(
        editingState
          ? t("settings:states.updatedSuccess", { name: saved.name })
          : t("settings:states.createdSuccess", { name: saved.name })
      );
      invalidateProjectMeta();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "STATE_EXISTS") {
        setEditorError(t("settings:states.existsError"));
        return;
      }
      setEditorError(err instanceof ApiError ? err.message : t("settings:states.saveFailed"));
    },
  });

  const setDefaultMutation = useMutation({
    mutationFn: (st: ProjectDetailState) =>
      api.patchData<ProjectDetailState>(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${st.id}`,
        { is_default: true }
      ),
    onSuccess: (saved) => {
      setFeedbackError("");
      setFeedbackSuccess(t("settings:states.defaultUpdated", { name: saved.name }));
      invalidateProjectMeta();
    },
    onError: (err) => {
      setFeedbackSuccess("");
      setFeedbackError(err instanceof ApiError ? err.message : t("settings:states.defaultUpdateFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: ({ stateId, migrateTo }: { stateId: string; migrateTo?: string }) =>
      api.delete(
        `/api/v1/workspaces/${workspaceId}/projects/${project.id}/states/${stateId}`,
        migrateTo ? { target_state_id: migrateTo } : undefined
      ),
    onSuccess: () => {
      const deletedName = deleteTarget?.name ?? "";
      setDeleteTarget(null);
      setTargetStateId("");
      setRequiresMigration(false);
      setDeleteError("");
      setFeedbackError("");
      setFeedbackSuccess(
        targetStateId
          ? t("settings:states.deletedMigratedSuccess", { name: deletedName })
          : t("settings:states.deletedSuccess", { name: deletedName })
      );
      invalidateProjectMeta();
    },
    onError: (err) => {
      if (err instanceof ApiError) {
        if (err.code === "STATE_IN_USE") {
          setRequiresMigration(true);
          if (!targetStateId && remainingStates[0]) {
            setTargetStateId(remainingStates[0].id);
          }
          setDeleteError(t("settings:states.inUseError"));
          return;
        }
        if (err.code === "LAST_STATE") {
          setDeleteError(t("settings:states.lastStateError"));
          return;
        }
        setDeleteError(err.message);
        return;
      }
      setDeleteError(t("settings:states.deleteFailed"));
    },
  });

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    setEditorError("");
    const trimmed = stateName.trim();
    if (!trimmed || trimmed.length > 60) {
      setEditorError(t("settings:states.nameValidation"));
      return;
    }
    if (!isValidHexColor(stateColor)) {
      setEditorError(t("settings:states.colorValidation"));
      return;
    }
    saveMutation.mutate();
  };

  const handleConfirmDelete = () => {
    if (!deleteTarget) return;
    setDeleteError("");
    if (requiresMigration && !targetStateId) {
      setDeleteError(t("settings:states.migrationRequired"));
      return;
    }
    deleteMutation.mutate({
      stateId: deleteTarget.id,
      migrateTo: targetStateId || undefined,
    });
  };

  return (
    <div className="space-y-4">
      {feedbackError && <SettingsNotice variant="danger">{feedbackError}</SettingsNotice>}
      {feedbackSuccess && <SettingsNotice variant="success">{feedbackSuccess}</SettingsNotice>}

      <SettingsCard
        title={
          states.length > 0
            ? t("settings:states.cardTitleWithCount", { count: states.length })
            : t("settings:states.cardTitle")
        }
        description={t("settings:states.cardDescription")}
        actions={
          canAdmin && (
            <Button variant="primary" size="sm" onClick={() => openCreate("unstarted")}>
              <Plus className="h-3.5 w-3.5" />
              <span>{t("settings:states.newButton")}</span>
            </Button>
          )
        }
      >
        {statesQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("settings:states.loading")} />
          </div>
        ) : (
          <div className="space-y-5">
            {STATE_GROUP_ORDER.map((groupKey) => {
              const meta = STATE_GROUP_META[groupKey];
              const groupStates = grouped.get(groupKey) ?? [];

              return (
                <div
                  key={groupKey}
                  className="rounded-lg border border-subtle bg-layer-1/30 overflow-hidden"
                >
                  <div className="flex items-center justify-between gap-2 border-b border-subtle bg-layer-1/70 px-4 py-2.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <StateGroupIcon group={groupKey} color={meta.defaultColor} />
                      <span className="text-13 font-semibold text-primary">{t(meta.labelKey)}</span>
                      <Badge variant="neutral" size="sm">
                        {groupStates.length}
                      </Badge>
                      <span className="hidden text-12 text-tertiary sm:inline truncate">
                        {t(meta.descriptionKey)}
                      </span>
                    </div>
                    {canAdmin && (
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => openCreate(groupKey)}
                      >
                        <Plus className="h-3 w-3" />
                        <span>{t("settings:common.add")}</span>
                      </Button>
                    )}
                  </div>

                  {groupStates.length === 0 ? (
                    <div className="px-4 py-3 text-12 text-tertiary">{t("settings:states.emptyGroup")}</div>
                  ) : (
                    <ul className="divide-y divide-subtle bg-surface-1">
                      {groupStates.map((st) => {
                        const isOnlyState = states.length <= 1;
                        return (
                          <li
                            key={st.id}
                            className="flex items-center justify-between gap-3 px-4 py-2.5 transition-colors hover:bg-layer-transparent-hover"
                          >
                            <div className="flex items-center gap-3 min-w-0">
                              <span
                                className="h-3 w-3 shrink-0 rounded-full ring-1 ring-black/10"
                                style={{ backgroundColor: st.color }}
                                aria-hidden="true"
                              />
                              <span className="truncate text-13 font-medium text-primary">
                                {st.name}
                              </span>
                              <code className="hidden rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary sm:inline">
                                {st.color}
                              </code>
                              {st.is_default && (
                                <Badge variant="accent" size="sm">
                                  {t("settings:common.default")}
                                </Badge>
                              )}
                            </div>

                            {canAdmin && (
                              <div className="flex items-center gap-1 shrink-0">
                                <button
                                  type="button"
                                  disabled={st.is_default || setDefaultMutation.isPending}
                                  onClick={() => setDefaultMutation.mutate(st)}
                                  title={
                                    st.is_default
                                      ? t("settings:states.defaultTooltip")
                                      : t("settings:states.setDefaultTooltip")
                                  }
                                  aria-label={
                                    st.is_default
                                      ? t("settings:states.isDefaultAria", { name: st.name })
                                      : t("settings:states.setDefaultAria", { name: st.name })
                                  }
                                  className={`rounded-md p-1.5 transition-colors ${
                                    st.is_default
                                      ? "text-warning-primary cursor-default"
                                      : "text-icon-tertiary hover:bg-layer-transparent-hover hover:text-warning-primary"
                                  }`}
                                >
                                  <Star
                                    className="h-3.5 w-3.5"
                                    fill={st.is_default ? "currentColor" : "none"}
                                  />
                                </button>
                                <button
                                  type="button"
                                  onClick={() => openEdit(st)}
                                  title={t("settings:states.editTooltip")}
                                  aria-label={t("settings:states.editAria", { name: st.name })}
                                  className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-layer-transparent-hover hover:text-icon-primary"
                                >
                                  <Pencil className="h-3.5 w-3.5" />
                                </button>
                                <button
                                  type="button"
                                  disabled={isOnlyState}
                                  onClick={() => openDelete(st)}
                                  title={
                                    isOnlyState
                                      ? t("settings:states.deleteLastTooltip")
                                      : t("settings:states.deleteTooltip")
                                  }
                                  aria-label={t("settings:states.deleteAria", { name: st.name })}
                                  className="rounded-md p-1.5 text-icon-tertiary transition-colors hover:bg-danger-subtle hover:text-danger-primary disabled:cursor-not-allowed disabled:opacity-40"
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              </div>
                            )}
                          </li>
                        );
                      })}
                    </ul>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </SettingsCard>

      {/* Create / Edit State Modal */}
      <Modal
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        title={
          editingState
            ? t("settings:states.editModalTitle", { name: editingState.name })
            : t("settings:states.createModalTitle")
        }
        description={t("settings:states.modalDescription")}
        size="md"
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditorOpen(false)}>
              {t("settings:common.cancel")}
            </Button>
            <Button
              type="submit"
              form="state-editor-form"
              variant="primary"
              loading={saveMutation.isPending}
            >
              {editingState ? t("settings:states.saveChanges") : t("settings:states.createState")}
            </Button>
          </>
        }
      >
        <form id="state-editor-form" onSubmit={handleSave} className="space-y-4">
          <Input
            id="state-name"
            label={t("settings:states.nameLabel")}
            placeholder={t("settings:states.namePlaceholder")}
            maxLength={60}
            value={stateName}
            autoFocus
            onChange={(e) => setStateName(e.target.value)}
            required
          />

          <div className="space-y-1.5">
            <label htmlFor="state-group" className="block text-12 font-medium text-secondary">
              {t("settings:states.groupLabel")}
            </label>
            <select
              id="state-group"
              value={stateGroup}
              onChange={(e) => setStateGroup(e.target.value as StateGroup)}
              className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              {STATE_GROUP_ORDER.map((g) => (
                <option key={g} value={g}>
                  {t(STATE_GROUP_META[g].labelKey)}
                </option>
              ))}
            </select>
          </div>

          <ColorSwatchPicker
            label={t("settings:states.colorLabel")}
            colors={STATE_LABEL_COLOR_PALETTE}
            value={stateColor}
            onChange={setStateColor}
            allowCustom
          />

          <div className="rounded-lg border border-subtle bg-layer-1/40 px-3.5 py-3">
            <ToggleSwitch
              id="state-default-toggle"
              checked={stateIsDefault}
              onChange={setStateIsDefault}
              label={t("settings:states.defaultToggleLabel")}
              description={t("settings:states.defaultToggleDescription")}
            />
          </div>

          {editorError && <SettingsNotice variant="danger">{editorError}</SettingsNotice>}
        </form>
      </Modal>

      {/* Safe Delete State Modal (with atomic migration on STATE_IN_USE) */}
      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title={t("settings:states.deleteModalTitle", { name: deleteTarget?.name ?? "" })}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)} disabled={deleteMutation.isPending}>
              {t("settings:common.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={deleteMutation.isPending}
              disabled={remainingStates.length === 0 || (requiresMigration && !targetStateId)}
              onClick={handleConfirmDelete}
            >
              {targetStateId ? t("settings:states.migrateAndDelete") : t("settings:states.deleteConfirmText")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          {remainingStates.length === 0 ? (
            <SettingsNotice variant="danger">
              {t("settings:states.lastStateError")}
            </SettingsNotice>
          ) : (
            <>
              <p className="text-13 text-secondary leading-relaxed">
                {t("settings:states.deleteModalBodyBefore")}
                <strong className="text-primary">{deleteTarget?.name}</strong>
                {t("settings:states.deleteModalBodyAfter")}
                {deleteTarget?.is_default && (
                  <span className="mt-1 block text-12 text-warning-primary">
                    {t("settings:states.deleteDefaultWarning")}
                  </span>
                )}
              </p>

              <div className="space-y-1.5">
                <label
                  htmlFor="delete-state-target"
                  className="block text-12 font-medium text-secondary"
                >
                  {requiresMigration
                    ? t("settings:states.migrateLabelRequired")
                    : t("settings:states.migrateLabelOptional")}
                </label>
                <select
                  id="delete-state-target"
                  value={targetStateId}
                  onChange={(e) => {
                    setTargetStateId(e.target.value);
                    if (e.target.value) setDeleteError("");
                  }}
                  className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                >
                  {!requiresMigration && <option value="">{t("settings:states.migrateUnsetOption")}</option>}
                  {remainingStates.map((st) => (
                    <option key={st.id} value={st.id}>
                      {st.name} ({t(STATE_GROUP_META[st.state_group].labelKey).split(" ")[0]})
                    </option>
                  ))}
                </select>
              </div>
            </>
          )}

          {deleteError && <SettingsNotice variant="danger">{deleteError}</SettingsNotice>}
        </div>
      </Modal>
    </div>
  );
}
