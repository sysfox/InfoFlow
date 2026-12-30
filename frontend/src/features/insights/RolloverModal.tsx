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

  const mut = useMutation({
    mutationFn: () => rolloverCycle(workspaceId, projectId, sourceCycleId, targetId),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: insightsKeys.project(workspaceId, projectId) });
      void qc.invalidateQueries({ queryKey: insightsKeys.velocity(workspaceId, projectId) });
      void qc.invalidateQueries({ queryKey: ["cycles", workspaceId, projectId] });
      onSuccess?.(res.moved_count ?? res.moved ?? 0);
      onClose();
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!targetId) return;
    mut.mutate();
  };

  return (
    <Modal open={open} onClose={onClose} title={t("rollover.title")}>
      <form onSubmit={handleSubmit} className="space-y-4">
        <div>
          <label className="mb-1 block text-xs font-medium text-secondary">
            {t("rollover.targetCycle")}
          </label>
          <select
            value={targetId}
            onChange={(e) => setTargetId(e.target.value)}
            required
            className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-sm text-primary"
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
          <Button type="submit" disabled={!targetId || mut.isPending}>
            {t("rollover.submit")}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
