import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, Circle, Flag, Plus, Trash2, XCircle } from "lucide-react";
import { Badge, Button, EmptyState, Input, Modal, Spinner } from "../../components/ui";
import {
  createMilestone,
  deleteMilestone,
  fetchMilestones,
  planningKeys,
  updateMilestone,
  usePlanningT,
} from "./api";
import type { Milestone, MilestoneStatus } from "./types";

export interface MilestonesPanelProps {
  workspaceId: string;
  projectId: string;
  canWrite?: boolean;
}

const STATUS_BADGE: Record<MilestoneStatus, "info" | "success" | "danger"> = {
  open: "info",
  achieved: "success",
  missed: "danger",
};

const NEXT_STATUS: Record<MilestoneStatus, MilestoneStatus> = {
  open: "achieved",
  achieved: "missed",
  missed: "open",
};

export function MilestonesPanel({
  workspaceId,
  projectId,
  canWrite = true,
}: MilestonesPanelProps) {
  const t = usePlanningT();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [targetDate, setTargetDate] = useState("");

  const queryKey = planningKeys.milestones(workspaceId, projectId);
  const { data: milestones = [], isLoading } = useQuery({
    queryKey,
    queryFn: () => fetchMilestones(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const createMut = useMutation({
    mutationFn: () =>
      createMilestone(workspaceId, projectId, {
        name: name.trim(),
        description: description.trim(),
        target_date: targetDate || null,
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
      setOpen(false);
      setName("");
      setDescription("");
      setTargetDate("");
    },
  });

  const toggleMut = useMutation({
    mutationFn: (m: Milestone) =>
      updateMilestone(workspaceId, projectId, m.id, { status: NEXT_STATUS[m.status] }),
    onSuccess: () => void qc.invalidateQueries({ queryKey }),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteMilestone(workspaceId, projectId, id),
    onSuccess: () => void qc.invalidateQueries({ queryKey }),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    createMut.mutate();
  };

  return (
    <section className="rounded-lg border border-subtle bg-surface-1 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Flag className="h-4 w-4 text-tertiary" />
          <h3 className="text-sm font-semibold text-primary">{t("milestones.title")}</h3>
        </div>
        {canWrite && (
          <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            {t("milestones.new")}
          </Button>
        )}
      </div>

      {isLoading ? (
        <div className="flex justify-center py-6">
          <Spinner />
        </div>
      ) : milestones.length === 0 ? (
        <EmptyState icon={<Flag className="h-5 w-5" />} title={t("milestones.empty")} />
      ) : (
        <ul className="divide-y divide-subtle">
          {milestones.map((m) => (
            <li key={m.id} className="flex items-center justify-between gap-3 py-2.5">
              <div className="flex min-w-0 items-start gap-2.5">
                <button
                  type="button"
                  disabled={!canWrite || toggleMut.isPending}
                  onClick={() => toggleMut.mutate(m)}
                  className="mt-0.5 text-tertiary hover:text-primary disabled:opacity-50"
                  aria-label={t(`milestones.status.${m.status}`)}
                >
                  {m.status === "achieved" ? (
                    <CheckCircle2 className="h-4 w-4 text-success-primary" />
                  ) : m.status === "missed" ? (
                    <XCircle className="h-4 w-4 text-danger-primary" />
                  ) : (
                    <Circle className="h-4 w-4" />
                  )}
                </button>
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-medium text-primary">{m.name}</span>
                    <Badge variant={STATUS_BADGE[m.status]} size="sm">
                      {t(`milestones.status.${m.status}`)}
                    </Badge>
                  </div>
                  {m.description && (
                    <p className="truncate text-xs text-secondary">{m.description}</p>
                  )}
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-2">
                {m.target_date && (
                  <span className="text-xs tabular-nums text-tertiary">{m.target_date}</span>
                )}
                {canWrite && (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => deleteMut.mutate(m.id)}
                    aria-label="Delete"
                  >
                    <Trash2 className="h-3.5 w-3.5 text-tertiary" />
                  </Button>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={t("milestones.new")}>
        <form onSubmit={handleSubmit} className="space-y-3">
          <div>
            <label className="mb-1 block text-xs font-medium text-secondary">
              {t("milestones.name")}
            </label>
            <Input value={name} onChange={(e) => setName(e.target.value)} required />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-secondary">
              {t("milestones.description")}
            </label>
            <Input value={description} onChange={(e) => setDescription(e.target.value)} />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-secondary">
              {t("milestones.targetDate")}
            </label>
            <Input
              type="date"
              value={targetDate}
              onChange={(e) => setTargetDate(e.target.value)}
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setOpen(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createMut.isPending || !name.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
    </section>
  );
}
