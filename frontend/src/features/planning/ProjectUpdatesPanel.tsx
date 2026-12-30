import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, Plus, Trash2 } from "lucide-react";
import { Badge, Button, EmptyState, Input, Modal, Spinner } from "../../components/ui";
import {
  createProjectUpdate,
  deleteProjectUpdate,
  fetchProjectUpdates,
  planningKeys,
  usePlanningT,
} from "./api";
import type { ProjectHealth } from "./types";

export interface ProjectUpdatesPanelProps {
  workspaceId: string;
  projectId: string;
  canWrite?: boolean;
}

const HEALTH_BADGE: Record<ProjectHealth, "success" | "warning" | "danger"> = {
  on_track: "success",
  at_risk: "warning",
  off_track: "danger",
};

export function ProjectUpdatesPanel({
  workspaceId,
  projectId,
  canWrite = true,
}: ProjectUpdatesPanelProps) {
  const t = usePlanningT();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [health, setHealth] = useState<ProjectHealth>("on_track");
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const queryKey = planningKeys.updates(workspaceId, projectId);
  const { data: updates = [], isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchProjectUpdates(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const createMut = useMutation({
    mutationFn: () =>
      createProjectUpdate(workspaceId, projectId, {
        health,
        title: title.trim(),
        body: body.trim(),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      setOpen(false);
      setTitle("");
      setBody("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteProjectUpdate(workspaceId, projectId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) return;
    createMut.mutate();
  };

  return (
    <section className="rounded-lg border border-subtle bg-surface-1 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Activity className="h-4 w-4 text-tertiary" />
          <h3 className="text-sm font-semibold text-primary">{t("updates.title")}</h3>
        </div>
        {canWrite && (
          <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            {t("updates.new")}
          </Button>
        )}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="mb-3 rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {isLoading ? (
        <div className="flex justify-center py-6">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<Activity className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : updates.length === 0 ? (
        <EmptyState icon={<Activity className="h-5 w-5" />} title={t("updates.empty")} />
      ) : (
        <ol className="space-y-3">
          {updates.map((u) => (
            <li
              key={u.id}
              className="rounded-md border border-subtle bg-layer-1 p-3 space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2">
                  <Badge variant={HEALTH_BADGE[u.health]} size="sm">
                    {t(`updates.health.${u.health}`)}
                  </Badge>
                  <span className="truncate text-sm font-medium text-primary">{u.title}</span>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <span className="text-xs tabular-nums text-tertiary">
                    {u.created_at.slice(0, 10)}
                  </span>
                  {canWrite && (
                    <button
                      type="button"
                      onClick={() => deleteMut.mutate(u.id)}
                      className="text-tertiary hover:text-danger-primary"
                      aria-label={t("common:actions.delete")}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
              {u.body && <p className="whitespace-pre-wrap text-xs text-secondary">{u.body}</p>}
            </li>
          ))}
        </ol>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={t("updates.new")}>
        <form onSubmit={handleSubmit} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="project-update-health" className="mb-1 block text-xs font-medium text-secondary">
              {t("initiatives.status")}
            </label>
            <select
              id="project-update-health"
              value={health}
              onChange={(e) => setHealth(e.target.value as ProjectHealth)}
              className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-13 text-primary"
            >
              {(["on_track", "at_risk", "off_track"] as const).map((h) => (
                <option key={h} value={h}>
                  {t(`updates.health.${h}`)}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label htmlFor="project-update-title" className="mb-1 block text-xs font-medium text-secondary">
              {t("updates.updateTitle")}
            </label>
            <Input id="project-update-title" value={title} onChange={(e) => setTitle(e.target.value)} required />
          </div>
          <div>
            <label htmlFor="project-update-body" className="mb-1 block text-xs font-medium text-secondary">
              {t("updates.body")}
            </label>
            <textarea
              id="project-update-body"
              value={body}
              onChange={(e) => setBody(e.target.value)}
              rows={3}
              className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-2 text-sm text-primary outline-none focus:border-accent-primary"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setOpen(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button type="submit" disabled={createMut.isPending || !title.trim()}>
              {t("common:actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
    </section>
  );
}
