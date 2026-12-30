import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Copy, Link2, Trash2 } from "lucide-react";
import { formatDateTime } from "../../i18n/format";
import { Badge, Button, Input, Modal, Spinner } from "../../components/ui";
import {
  buildShareUrl,
  createPageShare,
  deletePageShare,
  fetchPageShares,
  pageExtKeys,
  usePageExtT,
} from "./api";

export interface PageShareModalProps {
  open: boolean;
  onClose: () => void;
  workspaceId: string;
  pageId: string;
}

export function PageShareModal({ open, onClose, workspaceId, pageId }: PageShareModalProps) {
  const t = usePageExtT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const [expiresAt, setExpiresAt] = useState("");
  const [newShareUrl, setNewShareUrl] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const sharesQuery = useQuery({
    queryKey: pageExtKeys.shares(workspaceId, pageId),
    queryFn: () => fetchPageShares(workspaceId, pageId),
    enabled: open && Boolean(workspaceId && pageId),
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: pageExtKeys.shares(workspaceId, pageId) });
  };

  const createMutation = useMutation({
    mutationFn: () =>
      createPageShare(workspaceId, pageId, {
        expires_at: expiresAt ? new Date(expiresAt).toISOString() : null,
      }),
    onSuccess: (created) => {
      setActionError(null);
      setExpiresAt("");
      setNewShareUrl(buildShareUrl(created));
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const revokeMutation = useMutation({
    mutationFn: (shareId: string) => deletePageShare(workspaceId, pageId, shareId),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const handleCopy = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const shares = sharesQuery.data ?? [];

  return (
    <Modal
      open={open}
      onClose={() => {
        setNewShareUrl(null);
        setActionError(null);
        onClose();
      }}
      title={t("shares.title")}
      size="md"
    >
      <div className="flex flex-col gap-4">
        <div className="flex flex-wrap items-end gap-2">
          <div className="flex-1 min-w-[180px]">
            <Input
              type="datetime-local"
              label={t("shares.expiresAt")}
              value={expiresAt}
              onChange={(e) => setExpiresAt(e.target.value)}
            />
          </div>
          <Button
            variant="primary"
            size="sm"
            loading={createMutation.isPending}
            onClick={() => createMutation.mutate()}
          >
            <Link2 className="h-3.5 w-3.5" />
            <span>{t("shares.create")}</span>
          </Button>
        </div>

        {newShareUrl && (
          <div className="flex flex-col gap-2 rounded-lg border border-accent-subtle bg-accent-subtle/40 p-3">
            <span className="text-11 font-medium text-accent-primary">{t("shares.tokenOnce")}</span>
            <div className="flex items-center gap-2">
              <span className="min-w-0 flex-1 truncate font-mono text-12 text-primary">
                {newShareUrl}
              </span>
              <Button variant="secondary" size="xs" onClick={() => void handleCopy(newShareUrl)}>
                <Copy className="h-3 w-3" />
                <span>{copied ? tCommon("actions.copied") : tCommon("actions.copy")}</span>
              </Button>
            </div>
          </div>
        )}

        {actionError && (
          <p role="alert" className="text-12 text-danger-primary">
            {actionError}
          </p>
        )}

        {sharesQuery.isLoading ? (
          <div className="flex justify-center py-4">
            <Spinner size="sm" tone="muted" />
          </div>
        ) : sharesQuery.isError ? (
          <p role="alert" className="py-4 text-center text-12 text-danger-primary">
            {t("errors.loadFailed")}
          </p>
        ) : shares.length === 0 ? (
          <p className="py-4 text-center text-12 text-tertiary">{t("shares.empty")}</p>
        ) : (
          <div className="divide-y divide-subtle rounded-lg border border-subtle">
            {shares.map((s) => (
              <div key={s.id} className="flex items-center justify-between gap-2 px-3 py-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <Badge variant="success" size="sm">
                      {t("shares.publicReadOnly")}
                    </Badge>
                    <span className="text-11 text-tertiary tabular-nums">
                      {s.expires_at ? formatDateTime(s.expires_at) : "∞"}
                    </span>
                  </div>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  className="text-danger-primary"
                  onClick={() => revokeMutation.mutate(s.id)}
                >
                  <Trash2 className="h-3 w-3" />
                  <span>{t("shares.revoke")}</span>
                </Button>
              </div>
            ))}
          </div>
        )}
      </div>
    </Modal>
  );
}
