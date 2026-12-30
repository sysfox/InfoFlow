import { useEffect, useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { SlidersHorizontal } from "lucide-react";
import { Button, Input, SkeletonRow, cn } from "../../components/ui";
import {
  customFieldKeys,
  fetchIssueFieldValues,
  upsertIssueFieldValues,
  useCustomFieldsT,
} from "./api";
import type { IssueCustomFieldValue } from "./types";

export interface IssueCustomFieldsPanelProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  readOnly?: boolean;
}

export function IssueCustomFieldsPanel({
  workspaceId,
  projectId,
  issueId,
  readOnly = false,
}: IssueCustomFieldsPanelProps) {
  const t = useCustomFieldsT();
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const [dirty, setDirty] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const key = customFieldKeys.values(workspaceId, projectId, issueId);
  const valuesQuery = useQuery({
    queryKey: key,
    queryFn: () => fetchIssueFieldValues(workspaceId, projectId, issueId),
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  useEffect(() => {
    if (valuesQuery.data) {
      const next: Record<string, unknown> = {};
      for (const row of valuesQuery.data) {
        next[row.field_id] = row.value ?? null;
      }
      setDraft(next);
      setDirty(false);
    }
  }, [valuesQuery.data]);

  const saveMut = useMutation({
    mutationFn: () =>
      upsertIssueFieldValues(
        workspaceId,
        projectId,
        issueId,
        Object.entries(draft).map(([field_id, value]) => ({ field_id, value }))
      ),
    onSuccess: () => {
      setDirty(false);
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const setField = (fieldId: string, value: unknown) => {
    setDraft((prev) => ({ ...prev, [fieldId]: value }));
    setDirty(true);
  };

  const fields = valuesQuery.data ?? [];

  if (valuesQuery.isLoading) {
    return <SkeletonRow />;
  }
  if (valuesQuery.isError) {
    return (
      <div className="rounded-lg border border-subtle bg-surface-1 p-3.5 text-12 text-danger-primary">
        {t("errors.loadFailed")}
      </div>
    );
  }
  if (fields.length === 0) {
    return null;
  }

  const renderControl = (field: IssueCustomFieldValue, controlId: string) => {
    const val = draft[field.field_id];
    switch (field.field_type) {
      case "checkbox":
        return (
          <input
            id={controlId}
            type="checkbox"
            disabled={readOnly}
            checked={Boolean(val)}
            onChange={(e) => setField(field.field_id, e.target.checked)}
            className="h-4 w-4 rounded border-subtle"
          />
        );
      case "number":
        return (
          <Input
            id={controlId}
            type="number"
            disabled={readOnly}
            value={val === null || val === undefined ? "" : String(val)}
            onChange={(e) =>
              setField(field.field_id, e.target.value === "" ? null : Number(e.target.value))
            }
          />
        );
      case "date":
        return (
          <Input
            id={controlId}
            type="date"
            disabled={readOnly}
            value={typeof val === "string" ? val : ""}
            onChange={(e) => setField(field.field_id, e.target.value || null)}
          />
        );
      case "select":
        return (
          <select
            id={controlId}
            aria-label={field.name}
            disabled={readOnly}
            value={typeof val === "string" ? val : ""}
            onChange={(e) => setField(field.field_id, e.target.value || null)}
            className="h-8 w-full rounded-md border border-subtle bg-canvas px-2.5 py-0 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
          >
            <option value="">{t("none")}</option>
            {(field.options ?? []).map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        );
      case "multi_select": {
        const selected = Array.isArray(val) ? (val as string[]) : [];
        return (
          <div role="group" aria-labelledby={controlId} className="flex flex-wrap gap-1">
            {(field.options ?? []).map((opt) => {
              const active = selected.includes(opt.value);
              return (
                <button
                  key={opt.value}
                  type="button"
                  aria-pressed={active}
                  disabled={readOnly}
                  onClick={() => {
                    const next = active
                      ? selected.filter((v) => v !== opt.value)
                      : [...selected, opt.value];
                    setField(field.field_id, next);
                  }}
                  className={cn(
                    "rounded-full border px-2 py-0.5 text-11 transition-colors",
                    active
                      ? "border-accent-primary bg-accent-subtle text-accent-primary"
                      : "border-subtle bg-layer-1 text-secondary hover:bg-layer-2"
                  )}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>
        );
      }
      case "url":
        return (
          <Input
            id={controlId}
            type="url"
            disabled={readOnly}
            value={typeof val === "string" ? val : ""}
            onChange={(e) => setField(field.field_id, e.target.value || null)}
            placeholder="https://"
          />
        );
      default:
        return (
          <Input
            id={controlId}
            type="text"
            disabled={readOnly}
            value={typeof val === "string" ? val : val === null || val === undefined ? "" : String(val)}
            onChange={(e) => setField(field.field_id, e.target.value || null)}
          />
        );
    }
  };

  return (
    <div className="space-y-3 rounded-lg border border-subtle bg-surface-1 p-3.5">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-1.5">
          <SlidersHorizontal className="h-3.5 w-3.5 text-icon-secondary" />
          <h3 className="text-12 font-semibold uppercase tracking-wide text-secondary">
            {t("title")}
          </h3>
        </div>
        {!readOnly && dirty && (
          <Button size="sm" loading={saveMut.isPending} onClick={() => saveMut.mutate()}>
            {t("save")}
          </Button>
        )}
      </div>

      {errorMsg && (
        <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-2.5 py-1 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      <div className="space-y-2.5">
        {fields.map((f) => {
          const controlId = `${idPrefix}-${f.field_id}`;
          return (
            <div key={f.field_id} className="grid grid-cols-3 items-center gap-2">
              {f.field_type === "multi_select" ? (
                <span id={controlId} className="truncate text-12 text-secondary">
                  {f.name}
                  {f.is_required && <span className="ml-0.5 text-danger-primary">*</span>}
                </span>
              ) : (
                <label htmlFor={controlId} className="truncate text-12 text-secondary">
                  {f.name}
                  {f.is_required && <span className="ml-0.5 text-danger-primary">*</span>}
                </label>
              )}
              <div className="col-span-2">{renderControl(f, controlId)}</div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
