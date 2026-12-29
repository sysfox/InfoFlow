import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
  type TouchEvent as ReactTouchEvent,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { X } from "lucide-react";
import { cn } from "./cn";

export type DrawerSide = "right" | "left";
export type DrawerSize = "sm" | "md" | "lg" | "xl" | "full";
export type DrawerMobilePlacement = "side" | "bottom";

export interface DrawerProps {
  open: boolean;
  onClose: () => void;
  side?: DrawerSide;
  size?: DrawerSize;
  mobilePlacement?: DrawerMobilePlacement;
  title?: ReactNode;
  description?: ReactNode;
  headerActions?: ReactNode;
  header?: ReactNode;
  footer?: ReactNode;
  dismissOnBackdrop?: boolean;
  swipeToClose?: boolean;
  ariaLabel?: string;
  className?: string;
  bodyClassName?: string;
  children: ReactNode;
}

const sizeClasses: Record<DrawerSize, string> = {
  sm: "sm:max-w-sm",
  md: "sm:max-w-md",
  lg: "sm:max-w-xl",
  xl: "sm:max-w-2xl",
  full: "sm:max-w-4xl",
};

const EXIT_MS = 220;
const REDUCED_EXIT_MS = 80;

// Track stacked drawers so Escape only dismisses the topmost one.
const drawerStack: symbol[] = [];

function prefersReducedMotion(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function isMobileViewport(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia("(max-width: 639px)").matches;
}

export function Drawer({
  open,
  onClose,
  side = "right",
  size = "md",
  mobilePlacement = "side",
  title,
  description,
  headerActions,
  header,
  footer,
  dismissOnBackdrop = true,
  swipeToClose = true,
  ariaLabel,
  className,
  bodyClassName,
  children,
}: DrawerProps) {
  const { t } = useTranslation("common");
  const titleId = useId();
  const descId = useId();
  const instanceIdRef = useRef<symbol>(Symbol("drawer"));
  const panelRef = useRef<HTMLDivElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const exitTimerRef = useRef<number | null>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  const [mounted, setMounted] = useState(open);
  const [dataState, setDataState] = useState<"open" | "closing">(open ? "open" : "closing");

  const dragStateRef = useRef<{
    startX: number;
    startY: number;
    delta: number;
    axis: "x" | "y" | null;
    fromHandle: boolean;
    startedAtTop: boolean;
    startTime: number;
  } | null>(null);
  const [dragOffset, setDragOffset] = useState<number | null>(null);

  const isBottomSheetActive = useCallback(
    () => mobilePlacement === "bottom" && isMobileViewport(),
    [mobilePlacement]
  );

  // Mount / exit transition lifecycle
  useEffect(() => {
    if (exitTimerRef.current !== null) {
      window.clearTimeout(exitTimerRef.current);
      exitTimerRef.current = null;
    }

    if (open) {
      previousFocusRef.current =
        document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setMounted(true);
      setDataState("open");
      setDragOffset(null);
      return;
    }

    if (mounted) {
      setDataState("closing");
      setDragOffset(null);
      const waitMs = prefersReducedMotion() ? REDUCED_EXIT_MS : EXIT_MS;
      exitTimerRef.current = window.setTimeout(() => {
        exitTimerRef.current = null;
        setMounted(false);
        previousFocusRef.current?.focus?.();
        previousFocusRef.current = null;
      }, waitMs);
    }
  }, [open, mounted]);

  useEffect(() => {
    return () => {
      if (exitTimerRef.current !== null) {
        window.clearTimeout(exitTimerRef.current);
        exitTimerRef.current = null;
      }
    };
  }, []);

  // Focus panel on open
  useEffect(() => {
    if (!open || !mounted) return;
    const panel = panelRef.current;
    if (panel && !panel.contains(document.activeElement)) {
      panel.focus({ preventScroll: true });
    }
  }, [open, mounted]);

  // Escape handler scoped to the topmost mounted/open drawer
  useEffect(() => {
    if (!open) return;
    const id = instanceIdRef.current;
    drawerStack.push(id);

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (drawerStack[drawerStack.length - 1] !== id) return;
      e.preventDefault();
      onCloseRef.current();
    };

    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      const idx = drawerStack.lastIndexOf(id);
      if (idx !== -1) drawerStack.splice(idx, 1);
    };
  }, [open]);

  const handleTouchStart = (e: ReactTouchEvent<HTMLDivElement>) => {
    if (!swipeToClose || !open) return;
    const touch = e.touches[0];
    if (!touch) return;
    const target = e.target instanceof HTMLElement ? e.target : null;
    if (target?.closest("[data-drawer-no-swipe]")) return;

    const fromHandle = Boolean(target?.closest("[data-drawer-handle]"));
    const bodyEl = bodyRef.current;
    const startedAtTop = !bodyEl || bodyEl.scrollTop <= 0;

    dragStateRef.current = {
      startX: touch.clientX,
      startY: touch.clientY,
      delta: 0,
      axis: null,
      fromHandle,
      startedAtTop,
      startTime: Date.now(),
    };
  };

  const handleTouchMove = (e: ReactTouchEvent<HTMLDivElement>) => {
    const state = dragStateRef.current;
    if (!state || !swipeToClose) return;
    const touch = e.touches[0];
    if (!touch) return;

    const dx = touch.clientX - state.startX;
    const dy = touch.clientY - state.startY;
    const bottomMode = isBottomSheetActive();

    if (!state.axis) {
      if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
      if (bottomMode) {
        if (dy > Math.abs(dx) && (state.fromHandle || state.startedAtTop)) {
          state.axis = "y";
        } else {
          dragStateRef.current = null;
          return;
        }
      } else {
        const towardDismiss = side === "left" ? dx < 0 : dx > 0;
        if (towardDismiss && Math.abs(dx) > Math.abs(dy) * 1.25) {
          state.axis = "x";
        } else {
          dragStateRef.current = null;
          return;
        }
      }
    }

    if (state.axis === "y") {
      const clamped = Math.max(0, dy);
      state.delta = clamped;
      setDragOffset(clamped);
    } else if (state.axis === "x") {
      const clamped = side === "left" ? Math.min(0, dx) : Math.max(0, dx);
      state.delta = clamped;
      setDragOffset(clamped);
    }
  };

  const handleTouchEnd = () => {
    const state = dragStateRef.current;
    dragStateRef.current = null;
    if (!state || !state.axis) {
      setDragOffset(null);
      return;
    }

    const elapsed = Math.max(1, Date.now() - state.startTime);
    const distance = Math.abs(state.delta);
    const velocity = distance / elapsed;

    if (distance > 72 || (distance > 36 && velocity > 0.45)) {
      setDragOffset(null);
      onCloseRef.current();
    } else {
      setDragOffset(null);
    }
  };

  if (!mounted) return null;

  const hasDrag = dragOffset !== null;
  const bottomSheet = mobilePlacement === "bottom";
  const panelStyle = hasDrag
    ? {
        transform: isBottomSheetActive()
          ? `translate3d(0, ${dragOffset}px, 0)`
          : `translate3d(${dragOffset}px, 0, 0)`,
        transition: "none",
      }
    : undefined;

  const isOpen = dataState === "open";
  const content = (
    <div
      className={cn(
        "fixed inset-0 z-50 flex",
        !isOpen && "pointer-events-none",
        bottomSheet
          ? side === "left"
            ? "items-end sm:items-stretch justify-start"
            : "items-end sm:items-stretch justify-end"
          : side === "left"
            ? "justify-start"
            : "justify-end"
      )}
      role={isOpen ? "dialog" : undefined}
      aria-modal={isOpen ? "true" : undefined}
      aria-hidden={!isOpen ? "true" : undefined}
      aria-label={isOpen && !title ? ariaLabel : undefined}
      aria-labelledby={isOpen && title ? titleId : undefined}
      aria-describedby={isOpen && description ? descId : undefined}
      inert={!isOpen}
      data-state={dataState}
    >
      <div
        data-state={dataState}
        className="if-drawer-backdrop fixed inset-0 bg-backdrop backdrop-blur-[2px] touch-none overscroll-contain"
        onClick={dismissOnBackdrop ? onClose : undefined}
        aria-hidden="true"
      />

      <div
        ref={panelRef}
        tabIndex={-1}
        data-state={dataState}
        style={panelStyle}
        onTouchStart={handleTouchStart}
        onTouchMove={handleTouchMove}
        onTouchEnd={handleTouchEnd}
        onTouchCancel={handleTouchEnd}
        className={cn(
          "relative z-10 flex flex-col bg-surface-1 border-subtle shadow-overlay-200 outline-none overscroll-contain",
          bottomSheet
            ? cn(
                "if-drawer-panel-bottom w-full max-h-[92dvh] rounded-t-2xl border-t sm:rounded-none sm:h-full sm:max-h-none sm:border-t-0",
                side === "left" ? "sm:border-r if-drawer-panel-left" : "sm:border-l if-drawer-panel-right",
                sizeClasses[size]
              )
            : cn(
                "h-full w-full max-w-[100dvw]",
                side === "left"
                  ? "if-drawer-panel-left border-r"
                  : "if-drawer-panel-right border-l",
                sizeClasses[size]
              ),
          !bottomSheet && "pt-[env(safe-area-inset-top)]",
          className
        )}
      >
        {bottomSheet && (
          <div
            data-drawer-handle
            className="sm:hidden flex justify-center pt-2 pb-1 shrink-0 touch-none cursor-grab"
            aria-hidden="true"
          >
            <span className="h-1 w-9 rounded-full bg-strong/70" />
          </div>
        )}

        {header !== undefined ? (
          header
        ) : (title || description || headerActions) ? (
          <div
            data-drawer-handle
            className="flex items-start justify-between gap-3 px-4 py-3 sm:px-5 sm:py-3.5 border-b border-subtle shrink-0"
          >
            <div className="min-w-0 flex-1">
              {title && (
                <h2
                  id={titleId}
                  className="text-15 font-semibold text-primary leading-snug truncate"
                >
                  {title}
                </h2>
              )}
              {description && (
                <p id={descId} className="mt-0.5 text-12 text-secondary">
                  {description}
                </p>
              )}
            </div>
            <div className="flex items-center gap-1 shrink-0">
              {headerActions}
              <button
                type="button"
                onClick={onClose}
                aria-label={t("actions.closeDialog")}
                className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 -mr-1 sm:mr-0 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>
        ) : null}

        <div
          ref={bodyRef}
          className={cn(
            "flex-1 min-h-0 overflow-y-auto overscroll-contain scrollbar-sm scroll-pb-[calc(1rem+env(safe-area-inset-bottom))]",
            !footer && "pb-[env(safe-area-inset-bottom)]",
            bodyClassName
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
    </div>
  );

  if (typeof document === "undefined") return null;
  return createPortal(content, document.body);
}
