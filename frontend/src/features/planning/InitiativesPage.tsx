import { useState, type FormEvent } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Compass, Link2, Plus, Trash2, X } from "lucide-react";
import { api } from "../../api/client";
import type { Project } from "../../types/api";
import { Badge, Button, EmptyState, Input, Modal, Spinner, cn } from "../../components/ui";
import {
  attachProjectToInitiative,
  createInitiative,
  deleteInitiative,
  detachProjectFromInitiative,
  fetchInitiatives,
  planningKeys,
  usePlanningT,
} from "./api";
import { OkrPanel } from "./OkrPanel";
import type { InitiativeStatus } from "./types";

const STATUS_BADGE: Record<
  InitiativeStatus,
  "neutral" | "info" | "warning" | "success" | "danger"
> = {
  planned: "neutral",
  in_progress: "info",
  at_risk: "warning",
  completed: "success",
  cancelled: "danger",
};

type Tab = "initiatives" | "objectives";

export function InitiativesPage() {
  const { wsId = "" } = useParams<{ wsId: string }>();
  const t = usePlanningT();
  const qc = useQueryClient();
  const [tab, setTab] = useState<Tab>("initiatives");
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [color, setColor] = useState("#2563eb");
  const [status, setStatus] = useState<InitiativeStatus>("planned");
  const [targetDate, setTargetDate] = useState("");
  const [linkInitId, setLinkInitId] = useState<string | null>(null);
  const [linkProjId, setLinkProjId] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const initKey = planningKeys.initiatives(wsId);
  const { data: initiatives = [], isLoading, isError, refetch } = useQuery({
    queryKey: initKey,
    queryFn: () => fetchInitiatives(wsId),
    enabled: Boolean(wsId),
  });

  const { data: projects = [] } = useQuery({
    queryKey: ["projects", wsId],
    queryFn: () => api.getData<Project[]>(`/api/v1/workspaces/${wsId}/projects`),
    enabled: Boolean(wsId),
  });

  const createMut = useMutation({
    mutationFn: () =>
      createInitiative(wsId, {
        name: name.trim(),
        description: description.trim(),
        color,
        status,
        target_date: targetDate || null,
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: initKey });
      setOpen(false);
      setName("");
      setDescription("");
      setTargetDate("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteInitiative(wsId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: initKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const attachMut = useMutation({
    mutationFn: ({ initId, projId }: { initId: string; projId: string }) =>
      attachProjectToInitiative(wsId, initId, projId),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: initKey });
      setLinkInitId(null);
      setLinkProjId("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const detachMut = useMutation({
    mutationFn: ({ initId, projId }: { initId: string; projId: string }) =>
      detachProjectFromInitiative(wsId, initId, projId),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: initKey });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    createMut.mutate();
  };

  return (
    <div className="mx-auto max-w-6xl space-y-5 p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Compass className="h-5 w-5 text-accent-primary" />
          <h1 className="text-lg font-semibold text-primary">{t("title")}</h1>
        </div>
        {tab === "initiatives" && (
          <Button size="sm" onClick={() => setOpen(true)}>
            <Plus className="h-4 w-4" />
            {t("initiatives.new")}
          </Button>
        )}
      </div>

      <div className="flex gap-1 border-b border-subtle">
        {(["initiatives", "objectives"] as const).map((key) => (
          <button
            key={key}
            type="button"
            onClick={() => setTab(key)}
            className={cn(
              "border-b-2 px-3 py-2 text-sm font-medium transition-colors",
              tab === key
                ? "border-accent-primary text-primary"
                : "border-transparent text-secondary hover:text-primary"
            )}
          >
            {t(`tabs.${key}`)}
          </button>
        ))}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {tab === "objectives" ? (
        <OkrPanel workspaceId={wsId} />
      ) : isLoading ? (
        <div className="flex justify-center py-12">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<Compass className="h-6 w-6" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : initiatives.length === 0 ? (
        <EmptyState icon={<Compass className="h-6 w-6" />} title={t("initiatives.empty")} />
      ) : (
        <div className="grid gap-4 md:grid-cols-2">
          {initiatives.map((init) => {
            const linked = init.projects ?? [];
            return (
              <div
                key={init.id}
                className="rounded-lg border border-subtle bg-surface-1 p-4 space-y-3"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span
                        className="h-2.5 w-2.5 shrink-0 rounded-full"
                        style={{ backgroundColor: init.color }}
                      />
                      <h2 className="truncate text-sm font-semibold text-primary">
                        {init.name}
                      </h2>
                      <Badge variant={STATUS_BADGE[init.status]} size="sm">
                        {t(`status.${init.status}`)}
                      </Badge>
                    </div>
                    {init.description && (
                      <p className="mt-1 text-xs text-secondary">{init.description}</p>
                    )}
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => deleteMut.mutate(init.id)}
                    aria-label={t("common:actions.delete")}
                  >
                    <Trash2 className="h-3.5 w-3.5 text-tertiary" />
                  </Button>
                </div>

                {init.target_date && (
                  <div className="text-xs tabular-nums text-tertiary">
                    {t("initiatives.targetDate")}: {init.target_date}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-1.5 border-t border-subtle pt-2.5">
                  {linked.map((p) => (
                    <span
                      key={p.id}
                      className="inline-flex items-center gap-1 rounded bg-layer-2 px-2 py-0.5 text-xs text-primary"
                    >
                      {p.identifier}
                      <button
                        type="button"
                        onClick={() => detachMut.mutate({ initId: init.id, projId: p.id })}
                        className="text-tertiary hover:text-danger-primary"
                        aria-label={t("initiatives.detachProject")}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setLinkInitId(init.id)}
                  >
                    <Link2 className="h-3.5 w-3.5" />
                    {t("initiatives.attachProject")}
                  </Button>
                </div>
              </div>
            );
          })}
        </div>
      )}

      <Modal open={open} onClose={() => setOpen(false)} title={t("initiatives.new")}>
        <form onSubmit={handleCreate} className="space-y-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <div>
            <label htmlFor="initiative-name" className="mb-1 block text-xs font-medium text-secondary">
              {t("initiatives.name")}
            </label>
            <Input id="initiative-name" value={name} onChange={(e) => setName(e.target.value)} required />
          </div>
          <div>
            <label htmlFor="initiative-desc" className="mb-1 block text-xs font-medium text-secondary">
              {t("initiatives.description")}
            </label>
            <Input id="initiative-desc" value={description} onChange={(e) => setDescription(e.target.value)} />
          </div>
          <div className="grid grid-cols-3 gap-2">
            <div>
              <label htmlFor="initiative-status" className="mb-1 block text-xs font-medium text-secondary">
                {t("initiatives.status")}
              </label>
              <select
                id="initiative-status"
                value={status}
                onChange={(e) => setStatus(e.target.value as InitiativeStatus)}
                className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-sm text-primary"
              >
                {(
                  ["planned", "in_progress", "at_risk", "completed", "cancelled"] as const
                ).map((s) => (
                  <option key={s} value={s}>
                    {t(`status.${s}`)}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label htmlFor="initiative-color" className="mb-1 block text-xs font-medium text-secondary">
                {t("initiatives.color")}
              </label>
              <Input
                id="initiative-color"
                type="color"
                value={color}
                onChange={(e) => setColor(e.target.value)}
                className="h-9 p-1"
              />
            </div>
            <div>
              <label htmlFor="initiative-target-date" className="mb-1 block text-xs font-medium text-secondary">
                {t("initiatives.targetDate")}
              </label>
              <Input
                id="initiative-target-date"
                type="date"
                value={targetDate}
                onChange={(e) => setTargetDate(e.target.value)}
              />
            </div>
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

      <Modal
        open={linkInitId !== null}
        onClose={() => setLinkInitId(null)}
        title={t("initiatives.attachProject")}
      >
        <div className="space-y-3">
          <select
            aria-label={t("initiatives.attachProject")}
            value={linkProjId}
            onChange={(e) => setLinkProjId(e.target.value)}
            className="h-9 w-full rounded-md border border-subtle bg-surface-1 px-2 text-sm text-primary"
          >
            <option value="">--</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.identifier} · {p.name}
              </option>
            ))}
          </select>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setLinkInitId(null)}>
              {t("common:actions.cancel")}
            </Button>
            <Button
              disabled={!linkProjId || attachMut.isPending}
              onClick={() =>
                linkInitId && attachMut.mutate({ initId: linkInitId, projId: linkProjId })
              }
            >
              {t("common:actions.add")}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
