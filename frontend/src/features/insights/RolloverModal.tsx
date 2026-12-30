import { useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { Cycle } from "../../types/api";
import { Button, Modal } from "../../components/ui";
import { insightsKeys, rolloverCycle, useInsightsT } from "./api";

export interface RolloverModalProps {
  open: boolean;
  onClose: () => void;
  workspaceId: string;
  projectId: string;
  sourceCycleId: string;
  cycles: Cycle[];
  onSuccess?: (movedCount: number) => void;
}

export function RolloverModal({
  open,
  onClose,
  workspaceId,
  projectId,
  sourceCycleId,
  cycles,
  onSuccess,
}: RolloverModalProps) {
  const t = useInsightsT();
  const qc = useQueryClient();
  const candidates = cycles.filter((c) => c.id !== sourceCycleId);
  const [targetId, setTargetId] = useState(candidates[0]?.id ?? "");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const effectiveTargetId = targetId || candidates[0]?.id || "";

  const mut = useMutation({
    mutationFn: () => rolloverCycle(workspaceId, projectId, sourceCycleId, effectiveTargetId),
    onSuccess: (res) => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: insightsKeys.project(workspaceId, projectId) });
      void qc.invalidateQueries({ queryKey: insightsKeys.velocity(workspaceId, projectId) });
      void qc.invalidateQueries({ queryKey: ["cycles", workspaceId, projectId] });
      onSuccess?.(res.moved_count ?? res.moved ?? 0);
      onClose();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!effectiveTargetId) return;
    mut.mutate();
  };

  return (
    <Modal open={open} onClose={onClose} title={t("rollover.title")}>
      <form onSubmit={handleSubmit} className="space-y-4">
        {errorMsg && (
          <div
            role="alert"
            className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
          >
            {errorMsg}
          </div>
        )}
        <div>
          <label htmlFor="rollover-target-cycle" className="mb-1 block text-xs font-medium text-secondary">
            {t("rollover.targetCycle")}
          </label>
          <select
            id="rollover-target-cycle"
            value={effectiveTargetId}
            onChange={(e) => setTargetId(e.target.value)}
            required
            className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-13 text-primary"
          >
            <option value="">--</option>
            {candidates.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name} ({c.status})
              </option>
            ))}
          </select>
        </div>
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            {t("common:actions.cancel")}
          </Button>
          <Button type="submit" disabled={!effectiveTargetId || mut.isPending}>
            {t("rollover.submit")}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
