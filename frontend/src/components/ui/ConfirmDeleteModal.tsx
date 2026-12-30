import { useEffect, useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, CheckCircle2 } from "lucide-react";
import { Button } from "./Button";
import { cn } from "./cn";
import { Input } from "./Input";
import { Modal } from "./Modal";

export interface ConfirmDeleteModalProps {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void;
  title: string;
  description: ReactNode;
  /** Optional resource category label displayed in the impact summary (e.g. "Workspace"). */
  resourceType?: string;
  /** Optional resource identifier/name highlighted in the impact summary. */
  resourceName?: string;
  /** Confirm button label override. */
  confirmText?: string;
  /** Legacy alias for confirmText. */
  confirmLabel?: string;
  /** Exact text the user must type before confirm is enabled. */
  expectedValue?: string;
  /** Custom label for the typed confirmation field. */
  expectedLabel?: string;
  /** Require checking an explicit acknowledgement box before confirm is enabled. */
  requireAck?: boolean;
  /** Custom label for the acknowledgement checkbox. */
  acknowledgeLabel?: string;
  severity?: "danger" | "warning";
  loading?: boolean;
  error?: string;
}

export function ConfirmDeleteModal({
  open,
  onClose,
  onConfirm,
  title,
  description,
  resourceType,
  resourceName,
  confirmText,
  confirmLabel,
  expectedValue,
  expectedLabel,
  requireAck = false,
  acknowledgeLabel,
  severity = "danger",
  loading = false,
  error,
}: ConfirmDeleteModalProps) {
  const { t } = useTranslation("common");
  const inputId = useId();
  const ackId = useId();
  const [typed, setTyped] = useState("");
  const [acked, setAcked] = useState(false);

  const target = expectedValue?.trim() ?? "";
  const needsTyping = Boolean(target);
  const typedMatches = !needsTyping || typed.trim() === target;
  const typedMismatch = needsTyping && typed.length > 0 && !typedMatches;
  const ackOk = !requireAck || acked;
  const canConfirm = typedMatches && ackOk;
  const isWarning = severity === "warning";

  useEffect(() => {
    setTyped("");
    setAcked(false);
  }, [open, expectedValue, resourceName, requireAck]);

  if (!open) return null;

  const handleClose = () => {
    if (loading) return;
    setTyped("");
    setAcked(false);
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={title}
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={handleClose} disabled={loading}>
            {t("actions.cancel")}
          </Button>
          <Button
            variant="danger"
            loading={loading}
            disabled={!canConfirm || loading}
            onClick={() => {
              if (canConfirm && !loading) onConfirm();
            }}
          >
            {confirmText ?? confirmLabel ?? t("actions.delete")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div
          className={cn(
            "flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-13 leading-relaxed",
            isWarning
              ? "border-warning-subtle bg-warning-subtle/20 text-secondary"
              : "border-danger-subtle bg-danger-subtle/20 text-secondary"
          )}
        >
          <AlertTriangle
            aria-hidden="true"
            className={cn(
              "mt-0.5 h-4 w-4 shrink-0",
              isWarning ? "text-warning-primary" : "text-danger-primary"
            )}
          />
          <div className="min-w-0 flex-1">{description}</div>
        </div>

        {(resourceType || resourceName) && (
          <div
            className={cn(
              "flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-12",
              isWarning
                ? "border-warning-subtle bg-warning-subtle/10"
                : "border-danger-subtle bg-danger-subtle/10"
            )}
          >
            {resourceType && (
              <span className="text-11 font-medium uppercase tracking-wide text-secondary">
                {resourceType}
              </span>
            )}
            {resourceName && (
              <code className="font-code text-12 font-semibold text-primary break-all">
                {resourceName}
              </code>
            )}
          </div>
        )}

        {needsTyping && (
          <div className="space-y-1.5">
            <Input
              id={inputId}
              label={
                expectedLabel ?? t("confirmDeleteModal.typeToConfirm", { value: target })
              }
              placeholder={target}
              value={typed}
              autoComplete="off"
              spellCheck={false}
              autoFocus
              aria-invalid={typedMismatch || undefined}
              error={typedMismatch ? t("confirmDeleteModal.mismatch") : undefined}
              onChange={(e) => setTyped(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && canConfirm && !loading) {
                  e.preventDefault();
                  onConfirm();
                }
              }}
              className={cn(
                typedMatches && typed.length > 0 && "border-success-subtle focus:border-success-primary"
              )}
            />
            {typedMatches && typed.length > 0 && (
              <p className="inline-flex items-center gap-1 text-11 text-success-primary">
                <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
                {t("confirmDeleteModal.matched")}
              </p>
            )}
          </div>
        )}

        {requireAck && (
          <label
            htmlFor={ackId}
            className={cn(
              "flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-12 cursor-pointer select-none transition-colors",
              acked
                ? "border-danger-subtle bg-danger-subtle/20 text-primary"
                : "border-subtle bg-layer-1 text-secondary hover:border-strong"
            )}
          >
            <input
              id={ackId}
              type="checkbox"
              checked={acked}
              disabled={loading}
              onChange={(e) => setAcked(e.target.checked)}
              className="mt-0.5 h-4 w-4 shrink-0 rounded border-strong accent-danger-primary"
            />
            <span className="leading-snug">
              {acknowledgeLabel ?? t("confirmDeleteModal.acknowledge")}
            </span>
          </label>
        )}

        {error && (
          <div
            role="alert"
            className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary"
          >
            {error}
          </div>
        )}
      </div>
    </Modal>
  );
}
