import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, SlidersHorizontal, Trash2 } from "lucide-react";
import { Badge, Button, EmptyState, Input, Modal, SkeletonRow } from "../../components/ui";
import {
  createFieldDef,
  customFieldKeys,
  deleteFieldDef,
  fetchFieldDefs,
  useCustomFieldsT,
} from "./api";
import type { CustomFieldOption, CustomFieldType } from "./types";

const FIELD_TYPES: CustomFieldType[] = [
  "text",
  "number",
  "date",
  "select",
  "multi_select",
  "checkbox",
  "url",
  "user",
];

export interface CustomFieldsManagerProps {
  workspaceId: string;
  projectId: string;
  readOnly?: boolean;
}

export function CustomFieldsManager({
  workspaceId,
  projectId,
  readOnly = false,
}: CustomFieldsManagerProps) {
  const t = useCustomFieldsT();
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [fieldKey, setFieldKey] = useState("");
  const [keyEdited, setKeyEdited] = useState(false);
  const [fieldType, setFieldType] = useState<CustomFieldType>("text");
  const [optionsText, setOptionsText] = useState("");
  const [isRequired, setIsRequired] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const defsKey = customFieldKeys.defs(workspaceId, projectId);
  const defsQuery = useQuery({
    queryKey: defsKey,
    queryFn: () => fetchFieldDefs(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const createMut = useMutation({
    mutationFn: () => {
      const options: CustomFieldOption[] =
        fieldType === "select" || fieldType === "multi_select"
          ? optionsText
              .split(",")
              .map((s) => s.trim())
              .filter(Boolean)
              .map((v) => ({ value: v, label: v }))
          : [];
      return createFieldDef(workspaceId, projectId, {
        name: name.trim(),
        field_key: fieldKey.trim().toLowerCase().replace(/[^a-z0-9_]/g, "_"),
        field_type: fieldType,
        options,
        is_required: isRequired,
      });
    },
    onSuccess: () => {
      setErrorMsg(null);
      setFormError(null);
      setCreateOpen(false);
      setName("");
      setFieldKey("");
      setKeyEdited(false);
      setFieldType("text");
      setOptionsText("");
      setIsRequired(false);
      void queryClient.invalidateQueries({ queryKey: defsKey });
    },
    onError: () => setFormError(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (fieldId: string) => deleteFieldDef(workspaceId, projectId, fieldId),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: defsKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const defs = defsQuery.data ?? [];

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <SlidersHorizontal className="h-4 w-4 text-icon-secondary" />
          <h2 className="text-15 font-semibold text-primary">{t("title")}</h2>
        </div>
        {!readOnly && (
          <Button
            size="sm"
            onClick={() => {
              setFormError(null);
              setCreateOpen(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("newField")}</span>
          </Button>
        )}
      </div>

      {errorMsg && (
        <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-3 py-1.5 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      {defsQuery.isLoading ? (
        <div className="space-y-2">
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : defsQuery.isError ? (
        <p className="text-13 text-danger-primary">{t("errors.loadFailed")}</p>
      ) : defs.length === 0 ? (
        <EmptyState icon={<SlidersHorizontal className="h-5 w-5" />} title={t("empty")} />
      ) : (
        <div className="divide-y divide-subtle rounded-lg border border-subtle bg-surface-1">
          {defs.map((def) => (
            <div key={def.id} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className="text-13 font-medium text-primary">{def.name}</span>
                  <code className="rounded bg-layer-1 px-1.5 py-0.5 text-11 text-tertiary">
                    {def.field_key}
                  </code>
                  <Badge variant="neutral" size="sm">
                    {t(`types.${def.field_type}`)}
                  </Badge>
                  {def.is_required && (
                    <Badge variant="warning" size="sm">
                      {t("required")}
                    </Badge>
                  )}
                </div>
                {(def.options ?? []).length > 0 && (
                  <div className="mt-1 flex flex-wrap gap-1">
                    {def.options.map((o) => (
                      <span
                        key={o.value}
                        className="rounded bg-layer-2 px-1.5 py-0.5 text-11 text-secondary"
                      >
                        {o.label}
                      </span>
                    ))}
                  </div>
                )}
              </div>
              {!readOnly && (
                <button
                  type="button"
                  aria-label={t("delete")}
                  onClick={() => deleteMut.mutate(def.id)}
                  className="rounded p-1.5 text-tertiary hover:bg-danger-subtle hover:text-danger-primary"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      <Modal
        open={createOpen}
        onClose={() => {
          setFormError(null);
          setCreateOpen(false);
        }}
        title={t("createField")}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!name.trim() || !fieldKey.trim()) return;
            setFormError(null);
            createMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor={`${idPrefix}-name`} className="text-12 font-medium text-secondary">
              {t("nameLabel")}
            </label>
            <Input
              id={`${idPrefix}-name`}
              value={name}
              onChange={(e) => {
                const nextName = e.target.value;
                setName(nextName);
                if (!keyEdited) {
                  setFieldKey(
                    nextName
                      .toLowerCase()
                      .replace(/[^a-z0-9]+/g, "_")
                      .replace(/^_|_$/g, "")
                  );
                }
              }}
              placeholder={t("namePlaceholder")}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor={`${idPrefix}-key`} className="text-12 font-medium text-secondary">
              {t("keyLabel")}
            </label>
            <Input
              id={`${idPrefix}-key`}
              value={fieldKey}
              onChange={(e) => {
                setKeyEdited(true);
                setFieldKey(e.target.value);
              }}
              placeholder={t("keyPlaceholder")}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor={`${idPrefix}-type`} className="text-12 font-medium text-secondary">
              {t("typeLabel")}
            </label>
            <select
              id={`${idPrefix}-type`}
              aria-label={t("typeLabel")}
              value={fieldType}
              onChange={(e) => setFieldType(e.target.value as CustomFieldType)}
              className="h-8 w-full rounded-md border border-subtle bg-canvas px-2.5 py-0 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
            >
              {FIELD_TYPES.map((ft) => (
                <option key={ft} value={ft}>
                  {t(`types.${ft}`)}
                </option>
              ))}
            </select>
          </div>
          {(fieldType === "select" || fieldType === "multi_select") && (
            <div className="space-y-1">
              <label htmlFor={`${idPrefix}-options`} className="text-12 font-medium text-secondary">
                {t("optionsLabel")}
              </label>
              <Input
                id={`${idPrefix}-options`}
                value={optionsText}
                onChange={(e) => setOptionsText(e.target.value)}
                placeholder={t("optionsPlaceholder")}
              />
            </div>
          )}
          <label className="flex items-center gap-2 text-13 text-secondary">
            <input
              type="checkbox"
              checked={isRequired}
              onChange={(e) => setIsRequired(e.target.checked)}
              className="rounded border-subtle"
            />
            {t("requiredLabel")}
          </label>
          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button
              type="button"
              variant="ghost"
              onClick={() => {
                setFormError(null);
                setCreateOpen(false);
              }}
            >
              {t("cancel")}
            </Button>
            <Button
              type="submit"
              disabled={!name.trim() || !fieldKey.trim()}
              loading={createMut.isPending}
            >
              {t("createField")}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
