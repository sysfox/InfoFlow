import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  CheckCircle2,
  Download,
  Plus,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  XCircle,
} from "lucide-react";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { ApiError } from "../../api/client";
import {
  Badge,
  Button,
  ConfirmDeleteModal,
  EmptyState,
  Input,
  Modal,
  Skeleton,
  type BadgeVariant,
} from "../../components/ui";
import { adminApi } from "./api";
import type { BackupRecord, BackupVerifyResult } from "./types";

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  return `${val >= 10 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

function statusVariant(status: string): BadgeVariant {
  switch (status) {
    case "completed":
      return "success";
    case "failed":
      return "danger";
    case "running":
      return "info";
    default:
      return "neutral";
  }
}

export function SystemBackupsPage() {
  const { t } = useTranslation("admin");
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const isSystemAdmin = user?.is_system_admin === true;

  const [createOpen, setCreateOpen] = useState(false);
  const [note, setNote] = useState("");
  const [includeUploads, setIncludeUploads] = useState(true);
  const [actionError, setActionError] = useState("");
  const [verifyResult, setVerifyResult] = useState<{
    filename: string;
    result: BackupVerifyResult;
  } | null>(null);
  const [verifyingId, setVerifyingId] = useState<string | null>(null);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<BackupRecord | null>(null);

  const backupsQuery = useQuery({
    queryKey: ["admin", "backups"],
    queryFn: () => adminApi.listBackups(),
    enabled: isSystemAdmin,
    staleTime: 10_000,
  });

  const createMutation = useMutation({
    mutationFn: () => adminApi.createBackup({ note: note.trim(), include_uploads: includeUploads }),
    onSuccess: async () => {
      setCreateOpen(false);
      setNote("");
      setIncludeUploads(true);
      setActionError("");
      await queryClient.invalidateQueries({ queryKey: ["admin", "backups"] });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("backups.createError"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (backupId: string) => adminApi.deleteBackup(backupId),
    onSuccess: async () => {
      setDeleteTarget(null);
      setActionError("");
      await queryClient.invalidateQueries({ queryKey: ["admin", "backups"] });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("backups.deleteError"));
    },
  });

  const handleVerify = async (rec: BackupRecord) => {
    setActionError("");
    setVerifyResult(null);
    setVerifyingId(rec.id);
    try {
      const result = await adminApi.verifyBackup(rec.id);
      setVerifyResult({ filename: rec.filename, result });
    } catch (err) {
      setActionError(err instanceof ApiError ? err.message : t("backups.verifyError"));
    } finally {
      setVerifyingId(null);
    }
  };

  const handleDownload = async (rec: BackupRecord) => {
    setActionError("");
    setDownloadingId(rec.id);
    try {
      await adminApi.downloadBackup(rec.id, rec.filename);
    } catch (err) {
      setActionError(err instanceof ApiError ? err.message : t("backups.downloadError"));
    } finally {
      setDownloadingId(null);
    }
  };

  const handleCreateSubmit = (e: FormEvent) => {
    e.preventDefault();
    createMutation.mutate();
  };

  if (!isSystemAdmin) {
    return (
      <div className="flex flex-1 items-center justify-center p-8">
        <EmptyState
          icon={<ShieldAlert className="h-5 w-5" />}
          title={t("accessDeniedTitle")}
        />
      </div>
    );
  }

  const rows = backupsQuery.data ?? [];

  return (
    <div className="flex flex-1 flex-col min-h-0 overflow-y-auto scrollbar-sm">
      <div className="w-full max-w-6xl mx-auto px-4 sm:px-6 py-5 sm:py-6 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2 min-w-0">
            <Archive className="h-5 w-5 text-icon-secondary shrink-0" />
            <h1 className="text-18 font-semibold text-primary truncate">{t("backups.title")}</h1>
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void backupsQuery.refetch()}
              loading={backupsQuery.isFetching}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              <span>{t("common.refresh")}</span>
            </Button>
            {rows.length > 0 && (
              <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("backups.create")}</span>
              </Button>
            )}
          </div>
        </div>

        {(backupsQuery.isError || actionError) && (
          <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-2.5 text-12 text-danger-primary">
            {actionError || t("backups.loadError")}
          </div>
        )}

        {verifyResult && (
          <div
            className={
              verifyResult.result.valid
                ? "flex items-start gap-2.5 rounded-lg border border-success-subtle bg-success-subtle px-4 py-3 text-12 text-success-primary"
                : "flex items-start gap-2.5 rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-3 text-12 text-danger-primary"
            }
          >
            {verifyResult.result.valid ? (
              <CheckCircle2 className="h-4 w-4 shrink-0 mt-0.5" />
            ) : (
              <XCircle className="h-4 w-4 shrink-0 mt-0.5" />
            )}
            <div className="min-w-0 space-y-0.5">
              <p className="font-medium">
                {verifyResult.result.valid
                  ? t("backups.verifyValid", { filename: verifyResult.filename })
                  : t("backups.verifyInvalid", { filename: verifyResult.filename })}
              </p>
              <p className="font-mono text-11 opacity-90 break-all">
                SHA-256: {verifyResult.result.archive_sha256}
              </p>
              {verifyResult.result.errors && verifyResult.result.errors.length > 0 && (
                <p className="text-11">{verifyResult.result.errors.join("; ")}</p>
              )}
            </div>
          </div>
        )}

        {backupsQuery.isLoading ? (
          <Skeleton className="h-56 rounded-xl" />
        ) : rows.length === 0 ? (
          <EmptyState
            icon={<Archive className="h-5 w-5" />}
            title={t("backups.emptyTitle")}
            action={
              <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("backups.create")}</span>
              </Button>
            }
          />
        ) : (
          <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
            <table className="w-full border-collapse text-left">
              <thead className="bg-layer-1 border-b border-subtle">
                <tr className="text-11 font-semibold tracking-wide text-tertiary whitespace-nowrap">
                  <th className="px-4 py-2.5">{t("backups.table.filename")}</th>
                  <th className="px-3 py-2.5">{t("backups.table.status")}</th>
                  <th className="px-3 py-2.5">{t("backups.table.size")}</th>
                  <th className="px-3 py-2.5">{t("backups.table.trigger")}</th>
                  <th className="px-3 py-2.5">{t("backups.table.createdAt")}</th>
                  <th className="px-4 py-2.5 text-right">{t("backups.table.actions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle text-12">
                {rows.map((rec) => (
                  <tr key={rec.id} className="hover:bg-layer-transparent-hover transition-colors">
                    <td className="px-4 py-3 min-w-0">
                      <p className="font-mono text-primary truncate max-w-[260px]" title={rec.filename}>
                        {rec.filename}
                      </p>
                      {rec.note && (
                        <p className="text-11 text-tertiary truncate max-w-[260px]" title={rec.note}>
                          {rec.note}
                        </p>
                      )}
                    </td>
                    <td className="px-3 py-3 whitespace-nowrap">
                      <Badge variant={statusVariant(rec.status)} size="sm">
                        {rec.status}
                      </Badge>
                    </td>
                    <td className="px-3 py-3 whitespace-nowrap font-mono tabular-nums text-secondary">
                      {formatBytes(rec.size_bytes)}
                    </td>
                    <td className="px-3 py-3 whitespace-nowrap text-secondary">
                      {rec.trigger_type}
                    </td>
                    <td className="px-3 py-3 whitespace-nowrap text-tertiary tabular-nums">
                      {formatDateTime(rec.started_at)}
                    </td>
                    <td className="px-4 py-3 whitespace-nowrap">
                      <div className="flex items-center justify-end gap-1.5">
                        <Button
                          variant="secondary"
                          size="xs"
                          loading={verifyingId === rec.id}
                          disabled={!rec.on_disk && !(rec.storage_backend === "s3" && Boolean(rec.storage_key))}
                          onClick={() => void handleVerify(rec)}
                        >
                          <ShieldCheck className="h-3.5 w-3.5" />
                          <span>{t("backups.verify")}</span>
                        </Button>
                        <Button
                          variant="secondary"
                          size="xs"
                          loading={downloadingId === rec.id}
                          disabled={!rec.on_disk && !(rec.storage_backend === "s3" && Boolean(rec.storage_key))}
                          onClick={() => void handleDownload(rec)}
                        >
                          <Download className="h-3.5 w-3.5" />
                          <span>{t("backups.download")}</span>
                        </Button>
                        <Button
                          variant="ghost"
                          size="xs"
                          aria-label={t("backups.delete")}
                          onClick={() => setDeleteTarget(rec)}
                          className="text-icon-tertiary hover:text-danger-primary"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* Create Backup Modal */}
      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t("backups.createModal.title")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              form="create-backup-form"
              variant="primary"
              loading={createMutation.isPending}
            >
              {t("backups.createModal.submit")}
            </Button>
          </>
        }
      >
        <form id="create-backup-form" onSubmit={handleCreateSubmit} className="space-y-4">
          <Input
            id="backup-note"
            label={t("backups.createModal.noteLabel")}
            placeholder={t("backups.createModal.notePlaceholder")}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            maxLength={200}
          />
          <label className="flex items-center gap-2 text-13 text-primary cursor-pointer select-none">
            <input
              type="checkbox"
              checked={includeUploads}
              onChange={(e) => setIncludeUploads(e.target.checked)}
              className="rounded border-subtle"
            />
            <span>{t("backups.createModal.includeUploads")}</span>
          </label>
        </form>
      </Modal>

      {/* Delete Confirm Modal */}
      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title={t("backups.deleteModal.title")}
        description={t("backups.deleteModal.description", {
          filename: deleteTarget?.filename ?? "",
        })}
        confirmLabel={t("backups.deleteModal.confirm")}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}
