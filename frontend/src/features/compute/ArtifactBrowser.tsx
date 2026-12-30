import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ArrowUp,
  Download,
  Eye,
  File,
  FileImage,
  FileText,
  Folder,
  RefreshCw,
  RotateCw,
  X,
} from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, EmptyState, Spinner } from "../../components/ui";
import { formatBytes, formatTimeAgo } from "../nodes/utils";
import { computeApi } from "./api";
import {
  archiveStatusBadgeVariant,
  classifyArtifactPreview,
  type ArtifactArchiveStatus,
  type ArtifactEntryDTO,
} from "./types";

export interface ArtifactBrowserProps {
  wsId: string;
  jobId: string;
  artifactsPurged: boolean;
  nodeOnline: boolean;
  nodeDeleted?: boolean;
  artifactsStorageBackend?: "node" | "s3" | string;
  artifactsArchiveStatus?: ArtifactArchiveStatus | string;
  artifactsArchiveError?: string;
  onRetryArchive?: () => void;
  retryingArchive?: boolean;
}

export function ArtifactBrowser({
  wsId,
  jobId,
  artifactsPurged,
  nodeOnline,
  nodeDeleted = false,
  artifactsStorageBackend,
  artifactsArchiveStatus,
  artifactsArchiveError,
  onRetryArchive,
  retryingArchive = false,
}: ArtifactBrowserProps) {
  const { t } = useTranslation("compute");
  const [currentPath, setCurrentPath] = useState("");
  const [actionError, setActionError] = useState("");
  const [downloadingPath, setDownloadingPath] = useState<string | null>(null);
  const [downloadingZip, setDownloadingZip] = useState(false);

  const [previewEntry, setPreviewEntry] = useState<ArtifactEntryDTO | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [previewText, setPreviewText] = useState<string | null>(null);
  const [previewImageUrl, setPreviewImageUrl] = useState<string | null>(null);

  const activeObjectUrlsRef = useRef<string[]>([]);
  const revokeTimersRef = useRef<number[]>([]);
  const previewAbortRef = useRef<AbortController | null>(null);

  const scheduleRevokeObjectUrl = (url: string) => {
    const timer = window.setTimeout(() => {
      URL.revokeObjectURL(url);
      activeObjectUrlsRef.current = activeObjectUrlsRef.current.filter((u) => u !== url);
    }, 10_000);
    revokeTimersRef.current.push(timer);
  };

  useEffect(() => {
    return () => {
      previewAbortRef.current?.abort();
      for (const timer of revokeTimersRef.current) {
        window.clearTimeout(timer);
      }
      for (const url of activeObjectUrlsRef.current) {
        URL.revokeObjectURL(url);
      }
      activeObjectUrlsRef.current = [];
      revokeTimersRef.current = [];
    };
  }, []);

  useEffect(() => {
    setCurrentPath("");
    closePreview();
    setActionError("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [jobId]);

  const isArchivedS3 =
    artifactsStorageBackend === "s3" || artifactsArchiveStatus === "archived";
  const canBrowse = !artifactsPurged && (isArchivedS3 || (!nodeDeleted && nodeOnline));
  const showArchiveBanner = Boolean(
    artifactsArchiveStatus && artifactsArchiveStatus !== "none"
  );
  const canRetryArchive = Boolean(
    onRetryArchive &&
      artifactsArchiveStatus === "failed" &&
      !nodeDeleted &&
      nodeOnline &&
      !artifactsPurged
  );

  const listQuery = useQuery({
    queryKey: ["compute-artifacts", wsId, jobId, currentPath],
    queryFn: () => computeApi.listArtifacts(wsId, jobId, currentPath),
    enabled: Boolean(wsId && jobId && canBrowse),
    retry: false,
  });

  const closePreview = () => {
    previewAbortRef.current?.abort();
    previewAbortRef.current = null;
    if (previewImageUrl) {
      scheduleRevokeObjectUrl(previewImageUrl);
    }
    setPreviewEntry(null);
    setPreviewText(null);
    setPreviewImageUrl(null);
    setPreviewError("");
    setPreviewLoading(false);
  };

  const openPreview = async (entry: ArtifactEntryDTO) => {
    const kind = classifyArtifactPreview(entry.name);
    if (kind === "none") return;

    previewAbortRef.current?.abort();
    const controller = new AbortController();
    previewAbortRef.current = controller;

    if (previewImageUrl) {
      scheduleRevokeObjectUrl(previewImageUrl);
    }
    setPreviewEntry(entry);
    setPreviewText(null);
    setPreviewImageUrl(null);
    setPreviewError("");
    setPreviewLoading(true);

    try {
      const result = await computeApi.fetchArtifactPreview(
        wsId,
        jobId,
        entry.path,
        controller.signal
      );
      if (controller.signal.aborted) return;

      if (result.kind === "image") {
        const url = URL.createObjectURL(result.blob);
        activeObjectUrlsRef.current.push(url);
        setPreviewImageUrl(url);
      } else {
        setPreviewText(result.text);
      }
    } catch (err) {
      if (controller.signal.aborted) return;
      setPreviewError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : t("artifacts.previewError")
      );
    } finally {
      if (!controller.signal.aborted) {
        setPreviewLoading(false);
      }
    }
  };

  const handleDownload = async (entry: ArtifactEntryDTO) => {
    setActionError("");
    setDownloadingPath(entry.path);
    try {
      await computeApi.downloadArtifact(wsId, jobId, entry.path, entry.name);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : t("artifacts.downloadError")
      );
    } finally {
      setDownloadingPath(null);
    }
  };

  const handleDownloadArchive = async () => {
    setActionError("");
    setDownloadingZip(true);
    try {
      const baseName = currentPath
        ? `${currentPath.split("/").pop() || "outputs"}.zip`
        : `job-${jobId.slice(0, 8)}-artifacts.zip`;
      await computeApi.downloadArtifactArchive(wsId, jobId, currentPath, baseName);
    } catch (err) {
      setActionError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : t("artifacts.downloadError")
      );
    } finally {
      setDownloadingZip(false);
    }
  };

  const goParent = () => {
    if (!currentPath) return;
    const parts = currentPath.split("/").filter(Boolean);
    parts.pop();
    setCurrentPath(parts.join("/"));
  };

  const archiveBanner = showArchiveBanner ? (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-subtle bg-layer-1/60 px-3 py-2 text-12">
      <div className="flex flex-wrap items-center gap-2 min-w-0">
        <Badge variant={archiveStatusBadgeVariant(artifactsArchiveStatus)}>
          {t(`artifacts.archiveStatus.${artifactsArchiveStatus}`, {
            defaultValue: String(artifactsArchiveStatus),
          })}
        </Badge>
        {artifactsArchiveError && (
          <span className="text-11 text-secondary break-words font-code">
            {artifactsArchiveError}
          </span>
        )}
      </div>
      {canRetryArchive && (
        <Button
          size="xs"
          variant="secondary"
          loading={retryingArchive}
          onClick={onRetryArchive}
        >
          <RotateCw className="h-3 w-3" aria-hidden="true" />
          {t("artifacts.retryArchive")}
        </Button>
      )}
    </div>
  ) : null;

  if (artifactsPurged) {
    return (
      <div className="space-y-3">
        {archiveBanner}
        <EmptyState
          icon={<Archive className="h-5 w-5" aria-hidden="true" />}
          title={t("empty.artifactsPurged")}
          description={t("artifacts.purgedNotice")}
        />
      </div>
    );
  }

  if (!canBrowse) {
    return (
      <div className="space-y-3">
        {archiveBanner}
        <div className="rounded-xl border border-warning-subtle bg-warning-subtle/40 px-4 py-3 text-12 text-warning-primary">
          {nodeDeleted ? t("artifacts.nodeDeletedNotice") : t("artifacts.offlineNotice")}
        </div>
      </div>
    );
  }

  const entries = listQuery.data?.entries ?? [];
  const pathParts = currentPath ? currentPath.split("/").filter(Boolean) : [];

  return (
    <div className="space-y-3">
      {archiveBanner}
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1 min-w-0 text-12 font-code">
          <Button
            size="xs"
            variant="ghost"
            disabled={!currentPath}
            onClick={goParent}
            title={t("actions.parentDir")}
            aria-label={t("actions.parentDir")}
          >
            <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
          <button
            type="button"
            onClick={() => setCurrentPath("")}
            className="text-secondary hover:text-primary rounded px-1 py-0.5 hover:bg-layer-transparent-hover"
          >
            {t("artifacts.root")}
          </button>
          {pathParts.map((part, idx) => {
            const target = pathParts.slice(0, idx + 1).join("/");
            return (
              <span key={target} className="inline-flex items-center gap-1 min-w-0">
                <span className="text-tertiary">/</span>
                <button
                  type="button"
                  onClick={() => setCurrentPath(target)}
                  className="text-secondary hover:text-primary rounded px-1 py-0.5 hover:bg-layer-transparent-hover truncate max-w-[140px]"
                >
                  {part}
                </button>
              </span>
            );
          })}
        </div>

        <div className="flex items-center gap-1.5">
          <Button
            size="xs"
            variant="ghost"
            onClick={() => void listQuery.refetch()}
            disabled={listQuery.isFetching}
            title={t("actions.refresh")}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
          <Button
            size="xs"
            variant="secondary"
            loading={downloadingZip}
            onClick={() => void handleDownloadArchive()}
          >
            <Archive className="h-3.5 w-3.5" aria-hidden="true" />
            {t("actions.downloadZip")}
          </Button>
        </div>
      </div>

      {actionError && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary flex items-center justify-between gap-2"
        >
          <span className="break-words">{actionError}</span>
          <button
            type="button"
            onClick={() => setActionError("")}
            aria-label={t("actions.close")}
            className="text-danger-primary/80 hover:text-danger-primary shrink-0"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      )}

      {/* Listing */}
      {listQuery.isLoading ? (
        <div className="flex items-center justify-center py-10">
          <Spinner size="md" />
        </div>
      ) : listQuery.isError ? (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary"
        >
          {listQuery.error instanceof ApiError
            ? listQuery.error.message
            : t("artifacts.downloadError")}
        </div>
      ) : entries.length === 0 ? (
        <EmptyState
          icon={<Folder className="h-5 w-5" aria-hidden="true" />}
          title={t("empty.noArtifacts")}
        />
      ) : (
        <div className="rounded-xl border border-subtle overflow-hidden">
          <table className="w-full text-12">
            <thead className="bg-layer-1 border-b border-subtle text-tertiary text-left">
              <tr>
                <th className="py-2 px-3 font-medium">{t("artifacts.name")}</th>
                <th className="py-2 px-3 font-medium w-24 text-right">{t("artifacts.size")}</th>
                <th className="py-2 px-3 font-medium w-28 hidden sm:table-cell text-right">
                  {t("artifacts.modified")}
                </th>
                <th className="py-2 px-3 font-medium w-44 text-right">{t("queue.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle">
              {entries.map((entry) => {
                const previewKind = entry.is_dir ? "none" : classifyArtifactPreview(entry.name);
                const FileIcon = entry.is_dir
                  ? Folder
                  : previewKind === "image"
                    ? FileImage
                    : previewKind === "text"
                      ? FileText
                      : File;

                return (
                  <tr
                    key={entry.path}
                    className="hover:bg-layer-transparent-hover transition-colors"
                  >
                    <td className="py-2 px-3 min-w-0">
                      {entry.is_dir ? (
                        <button
                          type="button"
                          onClick={() => setCurrentPath(entry.path)}
                          className="inline-flex items-center gap-2 font-medium text-primary hover:text-accent-primary"
                        >
                          <FileIcon className="h-3.5 w-3.5 text-icon-secondary shrink-0" aria-hidden="true" />
                          <span className="truncate">{entry.name}</span>
                        </button>
                      ) : (
                        <span className="inline-flex items-center gap-2 text-primary min-w-0">
                          <FileIcon className="h-3.5 w-3.5 text-icon-tertiary shrink-0" aria-hidden="true" />
                          <span className="truncate font-code">{entry.name}</span>
                          {previewKind === "none" && (
                            <Badge variant="neutral">{t("artifacts.downloadOnly")}</Badge>
                          )}
                        </span>
                      )}
                    </td>
                    <td className="py-2 px-3 text-right font-code text-secondary whitespace-nowrap">
                      {entry.is_dir ? "-" : formatBytes(entry.size_bytes)}
                    </td>
                    <td className="py-2 px-3 text-right text-tertiary hidden sm:table-cell whitespace-nowrap">
                      {entry.mod_time ? formatTimeAgo(entry.mod_time) : "-"}
                    </td>
                    <td className="py-2 px-3 text-right whitespace-nowrap">
                      {!entry.is_dir && (
                        <div className="inline-flex items-center gap-1 justify-end">
                          {previewKind !== "none" && (
                            <Button
                              size="xs"
                              variant="ghost"
                              onClick={() => void openPreview(entry)}
                            >
                              <Eye className="h-3 w-3" aria-hidden="true" />
                              {t("actions.preview")}
                            </Button>
                          )}
                          <Button
                            size="xs"
                            variant="secondary"
                            loading={downloadingPath === entry.path}
                            onClick={() => void handleDownload(entry)}
                          >
                            <Download className="h-3 w-3" aria-hidden="true" />
                            {t("actions.download")}
                          </Button>
                        </div>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* Inline preview panel */}
      {previewEntry && (
        <div className="rounded-xl border border-subtle bg-surface-2 overflow-hidden">
          <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-subtle bg-surface-1">
            <span className="text-12 font-code font-medium text-primary truncate">
              {previewEntry.name}
            </span>
            <div className="flex items-center gap-1.5 shrink-0">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => void handleDownload(previewEntry)}
              >
                <Download className="h-3 w-3" aria-hidden="true" />
                {t("actions.download")}
              </Button>
              <Button
                size="xs"
                variant="ghost"
                aria-label={t("actions.closePreview")}
                onClick={closePreview}
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </div>
          </div>

          <div className="p-3">
            {previewLoading ? (
              <div className="flex items-center justify-center py-8">
                <Spinner size="md" />
              </div>
            ) : previewError ? (
              <div role="alert" className="text-12 text-danger-primary">
                {previewError}
              </div>
            ) : previewImageUrl ? (
              <div className="flex justify-center">
                <img
                  src={previewImageUrl}
                  alt={previewEntry.name}
                  className="max-h-96 max-w-full rounded border border-subtle object-contain"
                />
              </div>
            ) : (
              <pre className="max-h-96 overflow-auto rounded-lg bg-surface-1 border border-subtle p-3 text-12 font-code text-primary whitespace-pre-wrap break-words">
                {previewText ?? ""}
              </pre>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
