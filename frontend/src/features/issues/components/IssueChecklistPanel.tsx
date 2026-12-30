import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, CheckSquare, Plus, Trash2 } from "lucide-react";
import { api } from "../../../api/client";
import { Button, Input, Spinner, cn } from "../../../components/ui";

type TFn = (key: string, opts?: Record<string, unknown>) => string;

function useIssueExtT(): TFn {
  const { t } = useTranslation("issueExt");
  return t as unknown as TFn;
}

export interface ChecklistItem {
  id: string;
  issue_id: string;
  title: string;
  is_done: boolean;
  position: string;
  created_by: string | null;
  completed_by: string | null;
  completed_at: string | null;
  created_at: string;
  updated_at: string;
}

interface RawChecklistResponse {
  data?: ChecklistItem[] | { items?: ChecklistItem[]; total?: number; done?: number };
  meta?: { total?: number; done?: number };
}

const checklistKey = (wsId: string, projId: string, issueId: string) =>
  ["issue-checklist", wsId, projId, issueId] as const;

export interface IssueChecklistPanelProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  canWrite?: boolean;
  className?: string;
}

export function IssueChecklistPanel({
  workspaceId,
  projectId,
  issueId,
  canWrite = true,
  className,
}: IssueChecklistPanelProps) {
  const t = useIssueExtT();
  const queryClient = useQueryClient();
  const [newTitle, setNewTitle] = useState("");
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const basePath = `/api/v1/workspaces/${workspaceId}/projects/${projectId}/issues/${issueId}/checklist`;

  const checklistQuery = useQuery({
    queryKey: checklistKey(workspaceId, projectId, issueId),
    queryFn: async (): Promise<{ items: ChecklistItem[]; total: number; done: number }> => {
      const res = await api.get<RawChecklistResponse>(basePath);
      if (Array.isArray(res?.data)) {
        const items = res.data;
        return {
          items,
          total: res.meta?.total ?? items.length,
          done: res.meta?.done ?? items.filter((i) => i.is_done).length,
        };
      }
      const items = res?.data?.items ?? [];
      return {
        items,
        total: res?.data?.total ?? res?.meta?.total ?? items.length,
        done: res?.data?.done ?? res?.meta?.done ?? items.filter((i) => i.is_done).length,
      };
    },
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: checklistKey(workspaceId, projectId, issueId) });
  };

  const addMutation = useMutation({
    mutationFn: (title: string) => api.postData<ChecklistItem>(basePath, { title }),
    onSuccess: () => {
      setNewTitle("");
      setErrorMsg(null);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const updateMutation = useMutation({
    mutationFn: ({ id, payload }: { id: string; payload: { title?: string; is_done?: boolean } }) =>
      api.patchData<ChecklistItem>(`${basePath}/${id}`, payload),
    onSuccess: () => {
      setEditingId(null);
      setErrorMsg(null);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.delete<void>(`${basePath}/${id}`),
    onSuccess: () => {
      setErrorMsg(null);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const reorderMutation = useMutation({
    mutationFn: (itemIds: string[]) => api.post<void>(`${basePath}/reorder`, { item_ids: itemIds }),
    onSuccess: () => {
      setErrorMsg(null);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const items = checklistQuery.data?.items ?? [];
  const total = checklistQuery.data?.total ?? items.length;
  const done = checklistQuery.data?.done ?? items.filter((i) => i.is_done).length;
  const pct = total > 0 ? Math.round((done / total) * 100) : 0;

  const handleAdd = (e: FormEvent) => {
    e.preventDefault();
    if (!newTitle.trim()) return;
    addMutation.mutate(newTitle.trim());
  };

  const handleMove = (index: number, delta: -1 | 1) => {
    const nextIndex = index + delta;
    if (nextIndex < 0 || nextIndex >= items.length) return;
    const nextOrder = [...items];
    const [moved] = nextOrder.splice(index, 1);
    nextOrder.splice(nextIndex, 0, moved);
    reorderMutation.mutate(nextOrder.map((i) => i.id));
  };

  return (
    <section className={cn("flex flex-col gap-2.5", className)}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <CheckSquare className="h-3.5 w-3.5 text-icon-tertiary" />
          <h3 className="text-12 font-semibold text-primary">{t("checklist.title")}</h3>
          {total > 0 && (
            <span className="text-11 text-tertiary tabular-nums">
              {t("checklist.progress", { done, total })}
            </span>
          )}
        </div>
        {total > 0 && <span className="text-11 text-tertiary tabular-nums">{pct}%</span>}
      </div>

      {total > 0 && (
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-layer-2">
          <div
            className="h-full bg-success-primary transition-[width] duration-200"
            style={{ width: `${pct}%` }}
          />
        </div>
      )}

      {errorMsg && (
        <div
          role="alert"
          className="rounded-md border border-danger-subtle bg-danger-subtle px-2.5 py-1.5 text-11 text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {checklistQuery.isLoading ? (
        <div className="py-3">
          <Spinner size="xs" tone="muted" />
        </div>
      ) : checklistQuery.isError ? (
        <div role="alert" className="text-12 text-danger-primary">
          {t("errors.loadFailed")}
        </div>
      ) : items.length === 0 ? (
        <div className="text-12 text-tertiary">{t("checklist.empty")}</div>
      ) : (
        <div className="flex flex-col gap-1">
          {items.map((item, idx) => (
            <div
              key={item.id}
              className="group flex items-center gap-2 rounded-md border border-subtle bg-layer-1 px-2.5 py-1.5"
            >
              <input
                type="checkbox"
                aria-label={item.title}
                checked={item.is_done}
                disabled={!canWrite}
                onChange={() =>
                  updateMutation.mutate({ id: item.id, payload: { is_done: !item.is_done } })
                }
                className="h-3.5 w-3.5 rounded border-strong accent-[var(--bg-accent-primary)]"
              />
              {editingId === item.id ? (
                <input
                  type="text"
                  autoFocus
                  value={editingTitle}
                  onChange={(e) => setEditingTitle(e.target.value)}
                  onBlur={() => {
                    const trimmed = editingTitle.trim();
                    if (trimmed && trimmed !== item.title) {
                      updateMutation.mutate({ id: item.id, payload: { title: trimmed } });
                    } else {
                      setEditingId(null);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      const trimmed = editingTitle.trim();
                      if (trimmed && trimmed !== item.title) {
                        updateMutation.mutate({ id: item.id, payload: { title: trimmed } });
                      } else {
                        setEditingId(null);
                      }
                    } else if (e.key === "Escape") {
                      setEditingId(null);
                    }
                  }}
                  className="flex-1 rounded border border-accent-strong bg-surface-1 px-1.5 py-0.5 text-12 text-primary outline-none"
                />
              ) : (
                <button
                  type="button"
                  disabled={!canWrite}
                  onClick={() => {
                    setEditingId(item.id);
                    setEditingTitle(item.title);
                  }}
                  className={cn(
                    "min-w-0 flex-1 truncate text-left text-12",
                    item.is_done ? "text-tertiary line-through" : "text-primary"
                  )}
                >
                  {item.title}
                </button>
              )}

              {canWrite && (
                <div className="flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="h-6 w-6"
                    disabled={idx === 0 || reorderMutation.isPending}
                    aria-label={t("checklist.moveUp")}
                    onClick={() => handleMove(idx, -1)}
                  >
                    <ArrowUp className="h-3 w-3" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="h-6 w-6"
                    disabled={idx === items.length - 1 || reorderMutation.isPending}
                    aria-label={t("checklist.moveDown")}
                    onClick={() => handleMove(idx, 1)}
                  >
                    <ArrowDown className="h-3 w-3" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    className="h-6 w-6"
                    aria-label={t("checklist.delete")}
                    onClick={() => deleteMutation.mutate(item.id)}
                  >
                    <Trash2 className="h-3 w-3 text-danger-primary" />
                  </Button>
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      {canWrite && (
        <form onSubmit={handleAdd} className="flex items-center gap-1.5">
          <div className="flex-1">
            <Input
              placeholder={t("checklist.addPlaceholder")}
              value={newTitle}
              onChange={(e) => setNewTitle(e.target.value)}
            />
          </div>
          <Button
            type="submit"
            variant="secondary"
            size="sm"
            className="h-8 shrink-0"
            disabled={!newTitle.trim()}
            loading={addMutation.isPending}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("checklist.add")}</span>
          </Button>
        </form>
      )}
    </section>
  );
}
