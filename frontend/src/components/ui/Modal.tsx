import { useEffect, useId, useRef, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { X } from "lucide-react";
import { cn } from "./cn";

export interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: string;
  description?: string;
  size?: "sm" | "md" | "lg" | "xl";
  dismissOnBackdrop?: boolean;
  children: ReactNode;
  footer?: ReactNode;
  className?: string;
}

const sizeMaxWidth: Record<NonNullable<ModalProps["size"]>, string> = {
  sm: "max-w-sm",
  md: "max-w-lg",
  lg: "max-w-2xl",
  xl: "max-w-4xl",
};

export function Modal({
  open,
  onClose,
  title,
  description,
  size = "md",
  dismissOnBackdrop = true,
  children,
  footer,
  className,
}: ModalProps) {
  const { t } = useTranslation("common");
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descId = useId();

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;

    if (open) {
      if (!dialog.open) {
        dialog.showModal();
      }
    } else if (dialog.open) {
      dialog.close();
    }
  }, [open]);

  // Fallback light-dismiss for browsers without <dialog closedby> support (e.g. Safari)
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog || !dismissOnBackdrop) return;
    if ("closedBy" in HTMLDialogElement.prototype) return;

    let pressedOutside = false;
    const isOutside = (e: PointerEvent) => {
      const rect = dialog.getBoundingClientRect();
      return e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom;
    };

    const onDown = (e: PointerEvent) => {
      pressedOutside = isOutside(e);
    };
    const onUp = (e: PointerEvent) => {
      if (pressedOutside && isOutside(e)) {
        dialog.close();
      }
    };

    dialog.addEventListener("pointerdown", onDown);
    dialog.addEventListener("pointerup", onUp);
    return () => {
      dialog.removeEventListener("pointerdown", onDown);
      dialog.removeEventListener("pointerup", onUp);
    };
  }, [dismissOnBackdrop]);

  return (
    <dialog
      ref={dialogRef}
      {...({ closedby: dismissOnBackdrop ? "any" : "closerequest" } as Record<string, string>)}
      aria-labelledby={title ? titleId : undefined}
      aria-describedby={description ? descId : undefined}
      onClose={() => {
        if (dialogRef.current) {
          dialogRef.current.returnValue = "";
        }
        if (open) onClose();
      }}
      className={cn("if-modal", sizeMaxWidth[size])}
    >
      <div
        className={cn(
          "flex flex-col rounded-t-2xl sm:rounded-xl bg-surface-1 border border-subtle border-b-0 sm:border-b shadow-overlay-200 overflow-hidden max-h-[90dvh] sm:max-h-[85dvh]",
          className
        )}
      >
        {(title || description) && (
          <div className="flex items-start justify-between gap-3 sm:gap-4 px-4 py-3.5 sm:px-5 sm:py-4 border-b border-subtle shrink-0">
            <div className="min-w-0">
              {title && (
                <h1 id={titleId} className="text-16 font-semibold text-primary leading-tight">
                  {title}
                </h1>
              )}
              {description && (
                <p id={descId} className="mt-1 text-12 text-secondary">
                  {description}
                </p>
              )}
            </div>
            <button
              type="button"
              onClick={onClose}
              aria-label={t("actions.closeDialog")}
              className="inline-flex h-8 w-8 sm:h-7 sm:w-7 -mr-1 -mt-1 sm:m-0 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}
        <div
          className={cn(
            "px-4 py-3.5 sm:px-5 sm:py-4 overflow-y-auto overscroll-contain scrollbar-sm flex-1",
            !footer && "pb-[max(1rem,env(safe-area-inset-bottom))] sm:pb-4"
          )}
        >
          {children}
        </div>
        {footer && (
          <div className="flex flex-wrap items-center justify-end gap-2 px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] sm:px-5 sm:py-3 border-t border-subtle bg-layer-1 shrink-0">
            {footer}
          </div>
        )}
      </div>
    </dialog>
  );
}
