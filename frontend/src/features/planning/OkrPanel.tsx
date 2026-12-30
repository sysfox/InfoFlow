import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, Target, Trash2 } from "lucide-react";
import { Badge, Button, EmptyState, Input, Modal, Spinner } from "../../components/ui";
import {
  createKeyResult,
  createObjective,
  deleteKeyResult,
  deleteObjective,
  fetchObjectives,
  planningKeys,
  updateKeyResult,
  usePlanningT,
} from "./api";
import type { KeyResultMetricType, ObjectiveStatus } from "./types";

export interface OkrPanelProps {
  workspaceId: string;
  projectId?: string;
  canWrite?: boolean;
}

const OBJ_BADGE: Record<ObjectiveStatus, "success" | "warning" | "danger" | "info" | "neutral"> = {
  on_track: "success",
  at_risk: "warning",
  behind: "danger",
  completed: "info",
  cancelled: "neutral",
};

function krPct(start: number, current: number, target: number): number {
  const denom = target - start;
  if (denom === 0) return current >= target ? 100 : 0;
  return Math.max(0, Math.min(100, Math.round(((current - start) / denom) * 100)));
}

export function OkrPanel({ workspaceId, projectId, canWrite = true }: OkrPanelProps) {
  const t = usePlanningT();
  const qc = useQueryClient();
  const [objModal, setObjModal] = useState(false);
  const [objTitle, setObjTitle] = useState("");
  const [objPeriod, setObjPeriod] = useState("");
  const [objDesc, setObjDesc] = useState("");

  const [krModalObjId, setKrModalObjId] = useState<string | null>(null);
  const [krTitle, setKrTitle] = useState("");
  const [krMetric, setKrMetric] = useState<KeyResultMetricType>("percentage");
  const [krStart, setKrStart] = useState("0");
  const [krCurrent, setKrCurrent] = useState("0");
  const [krTarget, setKrTarget] = useState("100");
  const [krUnit, setKrUnit] = useState("%");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const queryKey = planningKeys.objectives(workspaceId, projectId);
  const { data: objectives = [], isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchObjectives(workspaceId, projectId),
    enabled: Boolean(workspaceId),
  });

  const createObjMut = useMutation({
    mutationFn: () =>
      createObjective(workspaceId, {
        title: objTitle.trim(),
        period: objPeriod.trim(),
        description: objDesc.trim(),
        project_id: projectId ?? null,
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      setObjModal(false);
      setObjTitle("");
      setObjPeriod("");
      setObjDesc("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteObjMut = useMutation({
    mutationFn: (id: string) => deleteObjective(workspaceId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const createKrMut = useMutation({
    mutationFn: () =>
      createKeyResult(workspaceId, krModalObjId!, {
        title: krTitle.trim(),
        metric_type: krMetric,
        start_value: Number(krStart) || 0,
        current_value: Number(krCurrent) || 0,
        target_value: Number(krTarget) || 100,
        unit: krUnit.trim(),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      setKrModalObjId(null);
      setKrTitle("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const updateKrMut = useMutation({
    mutationFn: ({ objId, krId, value }: { objId: string; krId: string; value: number }) =>
      updateKeyResult(workspaceId, objId, krId, { current_value: value }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteKrMut = useMutation({
    mutationFn: ({ objId, krId }: { objId: string; krId: string }) =>
      deleteKeyResult(workspaceId, objId, krId),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleCreateObj = (e: FormEvent) => {
    e.preventDefault();
    if (!objTitle.trim()) return;
    createObjMut.mutate();
  };

  const handleCreateKr = (e: FormEvent) => {
    e.preventDefault();
    if (!krModalObjId || !krTitle.trim()) return;
    createKrMut.mutate();
  };

  return (
    <section className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Target className="h-4 w-4 text-tertiary" />
          <h3 className="text-sm font-semibold text-primary">{t("okr.title")}</h3>
        </div>
        {canWrite && (
          <Button size="sm" variant="secondary" onClick={() => setObjModal(true)}>
            <Plus className="h-3.5 w-3.5" />
            {t("okr.newObjective")}
          </Button>
        )}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {isLoading ? (
        <div className="flex justify-center py-8">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<Target className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : objectives.length === 0 ? (
        <EmptyState icon={<Target className="h-5 w-5" />} title={t("okr.empty")} />
      ) : (
        <div className="space-y-3">
          {objectives.map((obj) => (
            <div
              key={obj.id}
              className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3"
            >
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h4 className="text-sm font-semibold text-primary">{obj.title}</h4>
                    <Badge variant={OBJ_BADGE[obj.status]} size="sm">
                      {t(`okr.status.${obj.status}`)}
                    </Badge>
                    {obj.period && (
                      <Badge variant="neutral" size="sm">
                        {obj.period}
                      </Badge>
                    )}
                  </div>
                  {obj.description && (
                    <p className="mt-1 text-xs text-secondary">{obj.description}</p>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <span className="text-sm font-semibold tabular-nums text-primary">
                    {Math.round(obj.progress)}%
                  </span>
                  {canWrite && (
                    <>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setKrModalObjId(obj.id)}
                        aria-label={t("okr.addKr")}
                      >
                        <Plus className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => deleteObjMut.mutate(obj.id)}
                        aria-label={t("common:actions.delete")}
                      >
                        <Trash2 className="h-3.5 w-3.5 text-tertiary" />
                      </Button>
                    </>
                  )}
                </div>
              </div>

              <div className="h-1.5 w-full overflow-hidden rounded-full bg-layer-2">
                <div
                  className="h-full rounded-full bg-accent-primary transition-all"
                  style={{ width: `${Math.max(0, Math.min(100, obj.progress))}%` }}
                />
              </div>

              {(obj.key_results?.length ?? 0) > 0 && (
                <ul className="space-y-2 border-t border-subtle pt-3">
                  {obj.key_results!.map((kr) => {
                    const pct = krPct(kr.start_value, kr.current_value, kr.target_value);
                    return (
                      <li key={kr.id} className="flex items-center gap-3 text-xs">
                        <span className="min-w-0 flex-1 truncate text-primary">{kr.title}</span>
                        <div className="h-1.5 w-24 shrink-0 overflow-hidden rounded-full bg-layer-2">
                          <div
                            className="h-full rounded-full bg-success-primary"
                            style={{ width: `${pct}%` }}
                          />
                        </div>
                        <input
                          type="number"
                          aria-label={t("okr.currentValue")}
                          disabled={!canWrite}
                          defaultValue={kr.current_value}
                          onBlur={(e) => {
                            const val = Number(e.target.value);
                            if (!Number.isNaN(val) && val !== kr.current_value) {
                              updateKrMut.mutate({ objId: obj.id, krId: kr.id, value: val });
                            }
                          }}
                          className="w-16 rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-right tabular-nums text-primary disabled:opacity-60"
                        />
                        <span className="w-16 shrink-0 text-right tabular-nums text-tertiary">
                          / {kr.target_value}
                          {kr.unit}
                        </span>
                        {canWrite && (
                          <button
                            type="button"
                            onClick={() => deleteKrMut.mutate({ objId: obj.id, krId: kr.id })}
                            className="text-tertiary hover:text-danger-primary"
                            aria-label={t("common:actions.delete")}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          ))}
        </div>
      )}

      <Modal open={objModal} onClose={() => setObjModal(false)} title={t("okr.newObjective")}>
        <form onSubmit={handleCreateObj} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="okr-obj-title" className="mb-1 block text-xs font-medium text-secondary">
              {t("okr.objectiveTitle")}
            </label>
            <Input id="okr-obj-title" value={objTitle} onChange={(e) => setObjTitle(e.target.value)} required />
          </div>
          <div>
            <label htmlFor="okr-obj-period" className="mb-1 block text-xs font-medium text-secondary">
              {t("okr.period")}
            </label>
            <Input
              id="okr-obj-period"
              value={objPeriod}
              placeholder={t("okr.periodPlaceholder")}
              onChange={(e) => setObjPeriod(e.target.value)}
            />
          </div>
          <div>
            <label htmlFor="okr-obj-desc" className="mb-1 block text-xs font-medium text-secondary">
              {t("okr.description")}
            </label>
            <Input id="okr-obj-desc" value={objDesc} onChange={(e) => setObjDesc(e.target.value)} />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setObjModal(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createObjMut.isPending || !objTitle.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>

      <Modal
        open={krModalObjId !== null}
        onClose={() => setKrModalObjId(null)}
        title={t("okr.addKr")}
      >
        <form onSubmit={handleCreateKr} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="okr-kr-title" className="mb-1 block text-xs font-medium text-secondary">
              {t("okr.krTitle")}
            </label>
            <Input id="okr-kr-title" value={krTitle} onChange={(e) => setKrTitle(e.target.value)} required />
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label htmlFor="okr-kr-metric" className="mb-1 block text-xs font-medium text-secondary">
                {t("okr.metricType")}
              </label>
              <select
                id="okr-kr-metric"
                value={krMetric}
                onChange={(e) => setKrMetric(e.target.value as KeyResultMetricType)}
                className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-13 text-primary"
              >
                {(["number", "percentage", "currency", "boolean"] as const).map((m) => (
                  <option key={m} value={m}>
                    {t(`okr.metric.${m}`)}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label htmlFor="okr-kr-unit" className="mb-1 block text-xs font-medium text-secondary">
                {t("okr.unit")}
              </label>
              <Input id="okr-kr-unit" value={krUnit} onChange={(e) => setKrUnit(e.target.value)} />
            </div>
          </div>
          <div className="grid grid-cols-3 gap-2">
            <div>
              <label htmlFor="okr-kr-start" className="mb-1 block text-xs font-medium text-secondary">
                {t("okr.startValue")}
              </label>
              <Input
                id="okr-kr-start"
                type="number"
                value={krStart}
                onChange={(e) => setKrStart(e.target.value)}
              />
            </div>
            <div>
              <label htmlFor="okr-kr-current" className="mb-1 block text-xs font-medium text-secondary">
                {t("okr.currentValue")}
              </label>
              <Input
                id="okr-kr-current"
                type="number"
                value={krCurrent}
                onChange={(e) => setKrCurrent(e.target.value)}
              />
            </div>
            <div>
              <label htmlFor="okr-kr-target" className="mb-1 block text-xs font-medium text-secondary">
                {t("okr.targetValue")}
              </label>
              <Input
                id="okr-kr-target"
                type="number"
                value={krTarget}
                onChange={(e) => setKrTarget(e.target.value)}
              />
            </div>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setKrModalObjId(null)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createKrMut.isPending || !krTitle.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
    </section>
  );
}
