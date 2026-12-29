import type { HTMLAttributes } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "./cn";

export interface SkeletonProps extends HTMLAttributes<HTMLDivElement> {
  rounded?: "sm" | "md" | "lg" | "full";
}

const roundedClasses: Record<NonNullable<SkeletonProps["rounded"]>, string> = {
  sm: "rounded",
  md: "rounded-md",
  lg: "rounded-xl",
  full: "rounded-full",
};

export function Skeleton({ className, rounded = "md", ...props }: SkeletonProps) {
  return (
    <div
      aria-hidden="true"
      className={cn(
        "if-skeleton-shimmer bg-layer-2",
        roundedClasses[rounded],
        className
      )}
      {...props}
    />
  );
}

export interface SkeletonTextProps extends HTMLAttributes<HTMLDivElement> {
  lines?: number;
}

const lineWidths = ["w-full", "w-11/12", "w-4/5", "w-2/3", "w-5/6"];

export function SkeletonText({ lines = 3, className, ...props }: SkeletonTextProps) {
  const safeLines = Math.max(1, lines);
  return (
    <div aria-hidden="true" className={cn("space-y-2", className)} {...props}>
      {Array.from({ length: safeLines }).map((_, i) => (
        <Skeleton
          key={i}
          rounded="sm"
          className={cn(
            "h-3.5",
            i === safeLines - 1 && safeLines > 1 ? "w-2/3" : lineWidths[i % lineWidths.length]
          )}
        />
      ))}
    </div>
  );
}

export interface SkeletonCardProps extends HTMLAttributes<HTMLDivElement> {
  lines?: number;
  hasHeader?: boolean;
  hasFooter?: boolean;
}

export function SkeletonCard({
  lines = 2,
  hasHeader = true,
  hasFooter = false,
  className,
  ...props
}: SkeletonCardProps) {
  return (
    <div
      aria-hidden="true"
      className={cn(
        "rounded-xl border border-subtle bg-surface-1 p-4 space-y-3",
        className
      )}
      {...props}
    >
      {hasHeader && (
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2.5 min-w-0 flex-1">
            <Skeleton rounded="md" className="h-7 w-7 shrink-0" />
            <Skeleton rounded="sm" className="h-4 w-32 max-w-[60%]" />
          </div>
          <Skeleton rounded="full" className="h-5 w-14 shrink-0" />
        </div>
      )}
      {lines > 0 && <SkeletonText lines={lines} />}
      {hasFooter && (
        <div className="flex items-center justify-between gap-2 pt-1">
          <Skeleton rounded="sm" className="h-3.5 w-20" />
          <Skeleton rounded="full" className="h-5 w-5" />
        </div>
      )}
    </div>
  );
}

export interface SkeletonRowProps extends HTMLAttributes<HTMLDivElement> {
  columns?: number;
  hasAvatar?: boolean;
}

export function SkeletonRow({
  columns = 4,
  hasAvatar = false,
  className,
  ...props
}: SkeletonRowProps) {
  const extraCols = Math.max(0, columns - 1);
  return (
    <div
      aria-hidden="true"
      className={cn(
        "flex items-center gap-3 px-4 py-3 border-b border-subtle last:border-b-0",
        className
      )}
      {...props}
    >
      {hasAvatar && <Skeleton rounded="full" className="h-6 w-6 shrink-0" />}
      <Skeleton rounded="sm" className="h-3.5 w-14 shrink-0" />
      <Skeleton rounded="sm" className="h-3.5 flex-1 min-w-0 max-w-md" />
      {extraCols > 0 && (
        <div className="hidden sm:flex items-center gap-3 ml-auto shrink-0">
          {Array.from({ length: extraCols }).map((_, i) => (
            <Skeleton
              key={i}
              rounded={i === 0 ? "full" : "sm"}
              className={cn("h-4", i === 0 ? "w-16" : "w-12")}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export interface SkeletonBoardProps extends HTMLAttributes<HTMLDivElement> {
  columns?: number;
  cardsPerColumn?: number;
}

export function SkeletonBoard({
  columns = 4,
  cardsPerColumn = 3,
  className,
  ...props
}: SkeletonBoardProps) {
  return (
    <div
      aria-hidden="true"
      className={cn("flex gap-3 overflow-x-auto scrollbar-none pb-2", className)}
      {...props}
    >
      {Array.from({ length: columns }).map((_, colIdx) => (
        <div
          key={colIdx}
          className="flex flex-col gap-2.5 w-[272px] sm:w-[288px] shrink-0 rounded-xl border border-subtle bg-layer-1/60 p-2.5"
        >
          <div className="flex items-center justify-between px-1 py-0.5">
            <div className="flex items-center gap-2">
              <Skeleton rounded="full" className="h-2.5 w-2.5" />
              <Skeleton rounded="sm" className="h-3.5 w-20" />
            </div>
            <Skeleton rounded="full" className="h-4 w-6" />
          </div>
          {Array.from({ length: Math.max(1, cardsPerColumn - (colIdx % 2)) }).map(
            (__, cardIdx) => (
              <SkeletonCard key={cardIdx} lines={1} hasHeader={false} hasFooter className="p-3" />
            )
          )}
        </div>
      ))}
    </div>
  );
}

export interface PageSkeletonProps extends HTMLAttributes<HTMLDivElement> {
  variant?: "default" | "board" | "cards" | "split" | "detail";
}

export function PageSkeleton({
  variant = "default",
  className,
  ...props
}: PageSkeletonProps) {
  const { t } = useTranslation("common");

  return (
    <div
      role="status"
      aria-live="polite"
      aria-label={t("loading")}
      className={cn("if-page-enter p-4 sm:p-6 space-y-5 max-w-[1600px] mx-auto w-full", className)}
      {...props}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-2 min-w-0">
          <Skeleton rounded="md" className="h-6 w-44 max-w-[70vw]" />
          <Skeleton rounded="sm" className="h-3.5 w-64 max-w-[85vw]" />
        </div>
        <div className="flex items-center gap-2 shrink-0">
          <Skeleton rounded="md" className="h-8 w-20" />
          <Skeleton rounded="md" className="h-8 w-24" />
        </div>
      </div>

      {variant === "board" && <SkeletonBoard />}

      {variant === "cards" && (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3.5">
          {Array.from({ length: 6 }).map((_, i) => (
            <SkeletonCard key={i} lines={2} hasFooter />
          ))}
        </div>
      )}

      {variant === "split" && (
        <div className="grid grid-cols-1 lg:grid-cols-[260px_1fr] gap-4">
          <div className="hidden lg:block rounded-xl border border-subtle bg-surface-1 p-3 space-y-2">
            {Array.from({ length: 6 }).map((_, i) => (
              <Skeleton key={i} rounded="md" className="h-8 w-full" />
            ))}
          </div>
          <div className="rounded-xl border border-subtle bg-surface-1 p-5 space-y-4">
            <Skeleton rounded="md" className="h-7 w-1/2" />
            <SkeletonText lines={5} />
            <Skeleton rounded="lg" className="h-44 w-full" />
          </div>
        </div>
      )}

      {variant === "detail" && (
        <div className="grid grid-cols-1 lg:grid-cols-[1fr_320px] gap-4">
          <div className="space-y-4">
            <SkeletonCard lines={4} />
            <SkeletonCard lines={3} />
          </div>
          <div className="space-y-4">
            <SkeletonCard lines={3} />
            <SkeletonCard lines={2} />
          </div>
        </div>
      )}

      {variant === "default" && (
        <>
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            {Array.from({ length: 4 }).map((_, i) => (
              <div
                key={i}
                className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2"
              >
                <Skeleton rounded="sm" className="h-3 w-16" />
                <Skeleton rounded="md" className="h-6 w-12" />
              </div>
            ))}
          </div>
          <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
            {Array.from({ length: 5 }).map((_, i) => (
              <SkeletonRow key={i} hasAvatar />
            ))}
          </div>
        </>
      )}
    </div>
  );
}
