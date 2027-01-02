import { useState, type FormEvent } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowLeft, LayoutGrid, Plus, Trash2 } from "lucide-react";
import { formatRelativeTime } from "../../i18n/format";
import { Button, ConfirmDeleteModal, EmptyState, Input, Modal, SkeletonCard, Spinner } from "../../components/ui";
import type { Workspace } from "../../types/api";
import {
  createWhiteboard,
  deleteWhiteboard,
  fetchWhiteboard,
  fetchWhiteboards,
  updateWhiteboard,
  useWhiteboardT,
  whiteboardKeys,
} from "./api";
import { WhiteboardCanvas } from "./WhiteboardCanvas";
import type { WhiteboardElement, WhiteboardScene } from "./types";

export interface WhiteboardsPageProps {
  projectId?: string;
  pageId?: string;
  canWrite?: boolean;
  onConvertStickyToIssue?: (element: WhiteboardElement) => void;
}

export function WhiteboardsPage({
  projectId: propProjectId,
  pageId,
  canWrite = true,
  onConvertStickyToIssue,
}: WhiteboardsPageProps) {
  const params = useParams<{ wsId: string; projId?: string }>();
  const wsId = params.wsId ?? "";
  const projectId = propProjectId ?? params.projId;
  const queryClient = useQueryClient();
  const t = useWhiteboardT();
  const { t: tCommon } = useTranslation("common");

  const [searchParams, setSearchParams] = useSearchParams();
  const [localActiveBoardId, setLocalActiveBoardId] = useState<string | null>(null);
  const activeBoardId = pageId ? localActiveBoardId : searchParams.get("board") || null;
  const setActiveBoardId = (nextId: string | null) => {
    if (pageId) {
      setLocalActiveBoardId(nextId);
      return;
    }
    const next = new URLSearchParams(searchParams);
    if (nextId) next.set("board", nextId);
    else next.delete("board");
    setSearchParams(next);
  };

  // Subscribe to workspace cache populated by AppLayout without triggering an extra fetch.
  const workspaceQuery = useQuery<Workspace>({
    queryKey: ["workspace", wsId],
    enabled: false,
  });
  const isWorkspaceGuest = workspaceQuery.data?.role === "guest";
  const effectiveCanWrite = canWrite && !isWorkspaceGuest;

  const [createOpen, setCreateOpen] = useState(false);
  const [title, setTitle] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<{ id: string; title: string } | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  const listQuery = useQuery({
    queryKey: whiteboardKeys.list(wsId, projectId, pageId),
    queryFn: () => fetchWhiteboards(wsId, { project_id: projectId, page_id: pageId }),
    enabled: Boolean(wsId),
  });

  const detailQuery = useQuery({
    queryKey: whiteboardKeys.detail(wsId, activeBoardId ?? ""),
    queryFn: () => fetchWhiteboard(wsId, activeBoardId!),
    enabled: Boolean(wsId && activeBoardId),
  });

  const createMutation = useMutation({
    mutationFn: () =>
      createWhiteboard(wsId, {
        title: title.trim() || t("untitled"),
        project_id: projectId ?? null,
        page_id: pageId ?? null,
      }),
    onSuccess: (created) => {
      setTitle("");
      setCreateOpen(false);
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: whiteboardKeys.all(wsId) });
      setActiveBoardId(created.id);
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const saveMutation = useMutation({
    mutationFn: (scene: WhiteboardScene) => updateWhiteboard(wsId, activeBoardId!, { scene }),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: whiteboardKeys.detail(wsId, activeBoardId!) });
      void queryClient.invalidateQueries({ queryKey: whiteboardKeys.all(wsId) });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMutation = useMutation({
    mutationFn: (boardId: string) => deleteWhiteboard(wsId, boardId),
    onSuccess: (_, boardId) => {
      setDeleteTarget(null);
      setDeleteError(null);
      setErrorMsg(null);
      if (activeBoardId === boardId) setActiveBoardId(null);
      void queryClient.invalidateQueries({ queryKey: whiteboardKeys.all(wsId) });
    },
    onError: () => {
      setDeleteError(t("errors.saveFailed"));
    },
  });

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    createMutation.mutate();
  };

  if (!wsId) return null;

  if (activeBoardId) {
    return (
      <div className="flex h-full flex-col gap-3 p-4 sm:p-6">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 min-w-0">
            <Button variant="ghost" size="xs" onClick={() => setActiveBoardId(null)}>
              <ArrowLeft className="h-3.5 w-3.5" />
              <span>{t("actions.back")}</span>
            </Button>
            <h1 className="truncate text-16 font-semibold text-primary">
              {detailQuery.data?.title ?? t("untitled")}
            </h1>
          </div>
        </div>

        {errorMsg && (
          <div
            role="alert"
            className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary"
          >
            {errorMsg}
          </div>
        )}

        {detailQuery.isError ? (
          <EmptyState
            icon={<LayoutGrid className="h-5 w-5" />}
            title={t("errors.loadFailed")}
            action={
              <Button variant="secondary" size="sm" onClick={() => void detailQuery.refetch()}>
                {tCommon("actions.retry")}
              </Button>
            }
          />
        ) : detailQuery.isLoading || !detailQuery.data ? (
          <div className="flex flex-1 items-center justify-center py-16">
            <Spinner size="md" tone="muted" />
          </div>
        ) : (
          <div className="flex-1 min-h-0">
            <WhiteboardCanvas
              key={detailQuery.data.id}
              initialScene={detailQuery.data.scene}
              canWrite={effectiveCanWrite}
              saving={saveMutation.isPending}
              onSave={(scene) => saveMutation.mutate(scene)}
              onConvertToIssue={onConvertStickyToIssue}
            />
          </div>
        )}
      </div>
    );
  }

  const boards = listQuery.data ?? [];

  return (
    <div className="mx-auto flex h-full w-full max-w-6xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <LayoutGrid className="h-5 w-5 text-icon-secondary" />
          <h1 className="text-18 font-semibold text-primary">{t("title")}</h1>
        </div>
        {effectiveCanWrite && boards.length > 0 && (
          <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            <span>{t("newBoard")}</span>
          </Button>
        )}
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {listQuery.isLoading ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <SkeletonCard />
          <SkeletonCard />
          <SkeletonCard />
        </div>
      ) : listQuery.isError ? (
        <EmptyState
          icon={<LayoutGrid className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void listQuery.refetch()}>
              {tCommon("actions.retry")}
            </Button>
          }
        />
      ) : boards.length === 0 ? (
        <EmptyState
          icon={<LayoutGrid className="h-5 w-5" />}
          title={t("empty")}
          action={
            effectiveCanWrite ? (
              <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("newBoard")}</span>
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {boards.map((board) => (
            <div
              key={board.id}
              className="group flex flex-col justify-between rounded-xl border border-subtle bg-surface-1 p-4 transition-colors hover:border-strong"
            >
              <button
                type="button"
                onClick={() => setActiveBoardId(board.id)}
                className="flex flex-1 flex-col items-start gap-1 text-left"
              >
                <span className="text-14 font-semibold text-primary truncate w-full">
                  {board.title}
                </span>
                <span className="text-11 text-tertiary tabular-nums">
                  {formatRelativeTime(board.updated_at)}
                </span>
              </button>
              {effectiveCanWrite && (
                <div className="mt-3 flex justify-end">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="h-6 w-6 opacity-0 transition-opacity group-hover:opacity-100"
                    aria-label={tCommon("actions.delete")}
                    onClick={() => {
                      setDeleteError(null);
                      setDeleteTarget({ id: board.id, title: board.title });
                    }}
                  >
                    <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                  </Button>
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      <Modal open={createOpen} onClose={() => setCreateOpen(false)} title={t("newBoard")} size="sm">
        <form onSubmit={handleCreate} className="flex flex-col gap-3">
          <Input
            aria-label={t("titlePlaceholder")}
            placeholder={t("titlePlaceholder")}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            required
          />
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" size="sm" onClick={() => setCreateOpen(false)}>
              {tCommon("actions.cancel")}
            </Button>
            <Button type="submit" variant="primary" size="sm" loading={createMutation.isPending}>
              {tCommon("actions.create")}
            </Button>
          </div>
        </form>
      </Modal>
      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title={tCommon("actions.delete")}
        resourceType={tCommon("confirmDeleteModal.resourceTypes.whiteboard")}
        resourceName={deleteTarget?.title}
        description={deleteTarget?.title ?? ""}
        expectedValue={deleteTarget?.title}
        confirmText={tCommon("actions.delete")}
        loading={deleteMutation.isPending}
        error={deleteError ?? undefined}
      />
    </div>
  );
}
