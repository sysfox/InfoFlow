import { useEffect, useRef, useState } from "react";
import { useIsFetching } from "@tanstack/react-query";
import { cn } from "./cn";

export interface RouteProgressBarProps {
  /** Manually force the bar active (e.g. during Suspense or imperative transitions). */
  active?: boolean;
  /** Optional route key (such as location.pathname) to reset visibility delay on navigation. */
  routeKey?: string;
  /** When true (default), only triggers for initial queries with no cached data yet. */
  onlyInitialLoad?: boolean;
  /** Delay before becoming visible so fast cache hits never flicker. */
  delayMs?: number;
  className?: string;
}

export function RouteProgressBar({
  active = false,
  routeKey,
  onlyInitialLoad = true,
  delayMs = 150,
  className,
}: RouteProgressBarProps) {
  const fetchingCount = useIsFetching(
    onlyInitialLoad
      ? {
          predicate: (query) =>
            query.state.fetchStatus === "fetching" && query.state.data === undefined,
        }
      : undefined
  );

  const isBusy = active || fetchingCount > 0;
  const [visible, setVisible] = useState(false);
  const showTimerRef = useRef<number | null>(null);
  const hideTimerRef = useRef<number | null>(null);
  const prevRouteRef = useRef<string | undefined>(routeKey);

  useEffect(() => {
    if (prevRouteRef.current !== routeKey) {
      prevRouteRef.current = routeKey;
      // Clear lingering hide timer so navigation transitions start cleanly.
      if (hideTimerRef.current !== null) {
        window.clearTimeout(hideTimerRef.current);
        hideTimerRef.current = null;
      }
      if (!isBusy) {
        setVisible(false);
      }
    }
  }, [routeKey, isBusy]);

  useEffect(() => {
    if (showTimerRef.current !== null) {
      window.clearTimeout(showTimerRef.current);
      showTimerRef.current = null;
    }
    if (hideTimerRef.current !== null) {
      window.clearTimeout(hideTimerRef.current);
      hideTimerRef.current = null;
    }

    if (isBusy) {
      showTimerRef.current = window.setTimeout(() => {
        showTimerRef.current = null;
        setVisible(true);
      }, delayMs);
    } else if (visible) {
      hideTimerRef.current = window.setTimeout(() => {
        hideTimerRef.current = null;
        setVisible(false);
      }, 140);
    }

    return () => {
      if (showTimerRef.current !== null) {
        window.clearTimeout(showTimerRef.current);
        showTimerRef.current = null;
      }
      if (hideTimerRef.current !== null) {
        window.clearTimeout(hideTimerRef.current);
        hideTimerRef.current = null;
      }
    };
  }, [isBusy, delayMs, visible]);

  return (
    <div
      aria-hidden="true"
      data-active={visible ? "true" : "false"}
      className={cn(
        "if-route-progress pointer-events-none fixed inset-x-0 top-0 z-[70] h-[2px] overflow-hidden",
        className
      )}
    >
      <div className="if-route-progress-bar h-full w-full bg-accent-primary" />
    </div>
  );
}
