import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { History, RotateCcw, Save } from "lucide-react";
import { formatDateTime } from "../../i18n/format";
import { Button, Drawer, Spinner, cn } from "../../components/ui";
import {
  createPageVersion,
  fetchPageVersionDetail,
  fetchPageVersions,
  pageExtKeys,
  restorePageVersion,
  usePageExtT,
} from "./api";

interface DiffLine {
  kind: "same" | "added" | "removed";
  text: string;
}

function computeLineDiff(before: string, after: string): DiffLine[] {
  const a = before.split(/\r?\n/);
  const b = after.split(/\r?\n/);
  const m = a.length;
  const n = b.length;

  // Cap DP table for very large docs to stay fast in browser.
  if (m * n > 250_000) {
    const out: DiffLine[] = [];
    const max = Math.max(m, n);
    for (let i = 0; i < max; i++) {
      if (a[i] === b[i]) {
        out.push({ kind: "same", text: a[i] ?? "" });
      } else {
        if (i < m) out.push({ kind: "removed", text: a[i] });
        if (i < n) out.push({ kind: "added", text: b[i] });
      }
    }
    return out;
  }

  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? 1 + dp[i + 1][j + 1] : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }

  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      out.push({ kind: "same", text: a[i] });
      i++;
      j++;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ kind: "removed", text: a[i] });
      i++;
    } else {
      out.push({ kind: "added", text: b[j] });
      j++;
    }
  }
  while (i < m) out.push({ kind: "removed", text: a[i++] });
  while (j < n) out.push({ kind: "added", text: b[j++] });
  return out;
}

export interface PageVersionsDrawerProps {
  open: boolean;
  onClose: () => void;
  workspaceId: string;
  pageId: string;
  currentContent: string;
  canWrite?: boolean;
  onRestored?: () => void;
}

export function PageVersionsDrawer({
  open,
  onClose,
  workspaceId,
  pageId,
  currentContent,
  canWrite = true,
  onRestored,
}: PageVersionsDrawerProps) {
  const t = usePageExtT();
  const queryClient = useQueryClient();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const versionsQuery = useQuery({
    queryKey: pageExtKeys.versions(workspaceId, pageId),
    queryFn: () => fetchPageVersions(workspaceId, pageId),
    enabled: open && Boolean(workspaceId && pageId),
  });

  const detailQuery = useQuery({
    queryKey: pageExtKeys.version(workspaceId, pageId, selectedId ?? ""),
    queryFn: () => fetchPageVersionDetail(workspaceId, pageId, selectedId!),
    enabled: open && Boolean(selectedId),
  });

  const snapshotMutation = useMutation({
    mutationFn: () => createPageVersion(workspaceId, pageId),
    onSuccess: (created) => {
      setActionError(null);
      setSelectedId(created.id);
      void queryClient.invalidateQueries({ queryKey: pageExtKeys.versions(workspaceId, pageId) });
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const restoreMutation = useMutation({
    mutationFn: (versionId: string) => restorePageVersion(workspaceId, pageId, versionId),
    onSuccess: () => {
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: pageExtKeys.versions(workspaceId, pageId) });
      onRestored?.();
      onClose();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const diffLines = useMemo(() => {
    if (!detailQuery.data?.content) return [];
    return computeLineDiff(detailQuery.data.content, currentContent);
  }, [detailQuery.data?.content, currentContent]);

  const versions = versionsQuery.data ?? [];

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t("versions.title")}
      size="lg"
      bodyClassName="p-4 sm:p-5"
    >
      <div className="flex min-w-0 flex-col gap-4">
        {canWrite && (
          <div className="flex min-w-0 justify-end">
            <Button
              variant="secondary"
              size="sm"
              className="shrink-0"
              loading={snapshotMutation.isPending}
              onClick={() => snapshotMutation.mutate()}
            >
              <Save className="h-3.5 w-3.5" />
              <span>{t("versions.saveSnapshot")}</span>
            </Button>
          </div>
        )}

        {actionError && (
          <p role="alert" className="text-12 text-danger-primary">
            {actionError}
          </p>
        )}

        {versionsQuery.isLoading ? (
          <div className="flex justify-center py-8">
            <Spinner size="sm" tone="muted" />
          </div>
        ) : versionsQuery.isError ? (
          <p role="alert" className="py-6 text-center text-12 text-danger-primary">
            {t("errors.loadFailed")}
          </p>
        ) : versions.length === 0 ? (
          <div className="flex flex-col items-center gap-2 py-8 text-12 text-tertiary">
            <History className="h-5 w-5" />
            <span>{t("versions.empty")}</span>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            <div className="flex flex-col gap-1 md:col-span-1">
              {versions.map((v) => (
                <button
                  key={v.id}
                  type="button"
                  onClick={() => setSelectedId(v.id)}
                  className={cn(
                    "flex flex-col items-start rounded-md border px-2.5 py-2 text-left transition-colors",
                    selectedId === v.id
                      ? "border-accent-subtle bg-accent-subtle text-accent-primary"
                      : "border-subtle bg-surface-1 text-primary hover:bg-layer-transparent-hover"
                  )}
                >
                  <span className="text-12 font-semibold">
                    {t("versions.versionLabel", { num: v.version_number })}
                  </span>
                  <span className="truncate text-11 text-secondary">{v.title}</span>
                  <span className="text-10 text-tertiary tabular-nums">
                    {formatDateTime(v.created_at)}
                  </span>
                </button>
              ))}
            </div>

            <div className="flex flex-col gap-2 md:col-span-2">
              {selectedId && detailQuery.isError ? (
                <p role="alert" className="py-6 text-center text-12 text-danger-primary">
                  {t("errors.loadFailed")}
                </p>
              ) : selectedId && detailQuery.data ? (
                <>
                  <div className="flex min-h-7 items-center justify-between gap-2">
                    <span className="text-12 font-semibold text-primary">
                      {t("versions.diff")}
                    </span>
                    {canWrite && (
                      <Button
                        variant="primary"
                        size="sm"
                        className="h-7 shrink-0"
                        loading={restoreMutation.isPending}
                        onClick={() => restoreMutation.mutate(selectedId)}
                      >
                        <RotateCcw className="h-3 w-3" />
                        <span>{t("versions.restore")}</span>
                      </Button>
                    )}
                  </div>
                  <div className="max-h-96 overflow-auto rounded-lg border border-subtle bg-layer-1 font-mono text-11">
                    {diffLines.map((line, idx) => (
                      <div
                        key={idx}
                        className={cn(
                          "whitespace-pre-wrap px-2.5 py-0.5",
                          line.kind === "added" && "bg-success-subtle text-success-primary",
                          line.kind === "removed" && "bg-danger-subtle text-danger-primary",
                          line.kind === "same" && "text-secondary"
                        )}
                      >
                        <span className="mr-2 select-none opacity-60">
                          {line.kind === "added" ? "+" : line.kind === "removed" ? "-" : " "}
                        </span>
                        {line.text || " "}
                      </div>
                    ))}
                  </div>
                </>
              ) : (
                <div className="flex items-center justify-center rounded-lg border border-dashed border-subtle py-12 text-12 text-tertiary">
                  {t("versions.title")}
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </Drawer>
  );
}
