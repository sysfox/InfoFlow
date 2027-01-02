import { useCallback, useEffect, useId, useRef, type ReactNode } from "react";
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

const EXIT_MS = 220;
const REDUCED_EXIT_MS = 90;

function getExitDuration(): number {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return EXIT_MS;
  }
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches ? REDUCED_EXIT_MS : EXIT_MS;
}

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
  const closeTimerRef = useRef<number | null>(null);
  const onCloseRef = useRef(onClose);
  const openRef = useRef(open);
  onCloseRef.current = onClose;
  openRef.current = open;

  const titleId = useId();
  const descId = useId();

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const animatedClose = useCallback(() => {
    const dialog = dialogRef.current;
    if (!dialog || !dialog.open) return;
    if (dialog.hasAttribute("data-closing")) return;

    dialog.setAttribute("data-closing", "");
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null;
      dialog.removeAttribute("data-closing");
      if (dialog.open) {
        dialog.close();
      }
    }, getExitDuration());
  }, [clearCloseTimer]);

  const requestClose = useCallback(() => {
    if (openRef.current) {
      onCloseRef.current();
    } else {
      animatedClose();
    }
  }, [animatedClose]);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;

    if (open) {
      clearCloseTimer();
      dialog.removeAttribute("data-closing");
      if (!dialog.open) {
        dialog.showModal();
      }
      const focusTarget = dialog.querySelector<HTMLElement>(
        "[data-autofocus], input:not([type='hidden']):not(:disabled), textarea:not(:disabled), select:not(:disabled)"
      );
      if (focusTarget) {
        focusTarget.focus();
      }
    } else if (dialog.open) {
      animatedClose();
    }
  }, [open, animatedClose, clearCloseTimer]);

  useEffect(() => {
    return () => {
      clearCloseTimer();
    };
  }, [clearCloseTimer]);

  // Light-dismiss on backdrop press (handles Safari/Firefox & ensures smooth data-closing exit)
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog || !dismissOnBackdrop) return;

    let pressedOutside = false;
    const isOutside = (e: PointerEvent) => {
      const rect = dialog.getBoundingClientRect();
      return (
        e.clientX < rect.left ||
        e.clientX > rect.right ||
        e.clientY < rect.top ||
        e.clientY > rect.bottom
      );
    };

    const onDown = (e: PointerEvent) => {
      pressedOutside = e.target === dialog && isOutside(e);
    };
    const onUp = (e: PointerEvent) => {
      if (pressedOutside && e.target === dialog && isOutside(e)) {
        requestClose();
      }
      pressedOutside = false;
    };

    dialog.addEventListener("pointerdown", onDown);
    dialog.addEventListener("pointerup", onUp);
    return () => {
      dialog.removeEventListener("pointerdown", onDown);
      dialog.removeEventListener("pointerup", onUp);
    };
  }, [dismissOnBackdrop, requestClose]);

  return (
    <dialog
      ref={dialogRef}
      role="dialog"
      aria-modal="true"
      {...({ closedby: dismissOnBackdrop ? "any" : "closerequest" } as Record<string, string>)}
      aria-labelledby={title ? titleId : undefined}
      aria-describedby={description ? descId : undefined}
      onKeyDown={(e) => {
        if (e.key === "Escape" && !e.nativeEvent.isComposing && !e.defaultPrevented) {
          e.preventDefault();
          e.stopPropagation();
          requestClose();
        }
      }}
      onCancel={(e) => {
        e.preventDefault();
        requestClose();
      }}
      onClose={() => {
        const dialog = dialogRef.current;
        if (dialog) {
          dialog.removeAttribute("data-closing");
          dialog.returnValue = "";
        }
        clearCloseTimer();
        if (openRef.current) onCloseRef.current();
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
              onClick={() => requestClose()}
              aria-label={t("actions.closeDialog")}
              className="if-touch-target inline-flex h-10 w-10 sm:h-7 sm:w-7 -mr-2 -mt-1.5 sm:m-0 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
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
