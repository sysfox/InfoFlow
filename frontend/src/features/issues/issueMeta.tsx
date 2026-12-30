import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  Ban,
  CheckCircle2,
  Circle,
  CircleDashed,
  CircleDotDashed,
} from "lucide-react";
import i18n from "../../i18n";
import { formatDateShort, formatRelativeTime } from "../../i18n/format";
import { cn } from "../../components/ui";
import type { IssuePriority, NormalizedMember, State, StateGroup, WorkspaceMember } from "./types";

export { formatDateShort, formatRelativeTime };

export interface PriorityMeta {
  value: IssuePriority;
  labelKey: `common:priorities.${IssuePriority}`;
  rank: number;
  iconColorClass: string;
  badgeClass: string;
}

export const PRIORITY_OPTIONS: PriorityMeta[] = [
  {
    value: "urgent",
    labelKey: "common:priorities.urgent",
    rank: 1,
    iconColorClass: "text-danger-primary",
    badgeClass: "bg-danger-subtle text-danger-primary border-danger-subtle",
  },
  {
    value: "high",
    labelKey: "common:priorities.high",
    rank: 2,
    iconColorClass: "text-warning-primary",
    badgeClass: "bg-warning-subtle text-warning-primary border-warning-subtle",
  },
  {
    value: "medium",
    labelKey: "common:priorities.medium",
    rank: 3,
    iconColorClass: "text-info-primary",
    badgeClass: "bg-info-subtle text-info-primary border-info-subtle",
  },
  {
    value: "low",
    labelKey: "common:priorities.low",
    rank: 4,
    iconColorClass: "text-success-primary",
    badgeClass: "bg-success-subtle text-success-primary border-success-subtle",
  },
  {
    value: "none",
    labelKey: "common:priorities.none",
    rank: 5,
    iconColorClass: "text-icon-tertiary",
    badgeClass: "bg-layer-2 text-tertiary border-subtle",
  },
];

export const PRIORITY_MAP: Record<IssuePriority, PriorityMeta> = PRIORITY_OPTIONS.reduce(
  (acc, item) => {
    acc[item.value] = item;
    return acc;
  },
  {} as Record<IssuePriority, PriorityMeta>
);

export function getPriorityMeta(priority?: string | null): PriorityMeta {
  if (priority && priority in PRIORITY_MAP) {
    return PRIORITY_MAP[priority as IssuePriority];
  }
  return PRIORITY_MAP.none;
}

function PrioritySignalBars({
  level,
  className,
}: {
  level: 1 | 2 | 3;
  className?: string;
}) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <line
        x1="3"
        y1="10"
        x2="3"
        y2="13.5"
        stroke="currentColor"
        strokeWidth="2.2"
        strokeLinecap="round"
        opacity={level >= 1 ? 1 : 0.25}
      />
      <line
        x1="8"
        y1="6.5"
        x2="8"
        y2="13.5"
        stroke="currentColor"
        strokeWidth="2.2"
        strokeLinecap="round"
        opacity={level >= 2 ? 1 : 0.25}
      />
      <line
        x1="13"
        y1="2.5"
        x2="13"
        y2="13.5"
        stroke="currentColor"
        strokeWidth="2.2"
        strokeLinecap="round"
        opacity={level >= 3 ? 1 : 0.25}
      />
    </svg>
  );
}

export function PriorityIcon({
  priority,
  className,
}: {
  priority?: IssuePriority | string | null;
  className?: string;
}) {
  const meta = getPriorityMeta(priority);
  const iconClass = cn("h-3.5 w-3.5 shrink-0", meta.iconColorClass, className);

  switch (meta.value) {
    case "urgent":
      return <AlertCircle className={iconClass} strokeWidth={2.1} aria-hidden="true" />;
    case "high":
      return <PrioritySignalBars level={3} className={iconClass} />;
    case "medium":
      return <PrioritySignalBars level={2} className={iconClass} />;
    case "low":
      return <PrioritySignalBars level={1} className={iconClass} />;
    default:
      return <Ban className={cn("h-3.5 w-3.5 shrink-0 text-icon-tertiary", className)} strokeWidth={1.9} aria-hidden="true" />;
  }
}

export function PriorityBadge({
  priority,
  showLabel = true,
  className,
}: {
  priority?: IssuePriority | string | null;
  showLabel?: boolean;
  className?: string;
}) {
  const { t } = useTranslation(["issues", "common"]);
  const meta = getPriorityMeta(priority);
  const label = t(meta.labelKey);
  return (
    <span
      title={t("issues:kanban.priorityTitle", { priority: label })}
      className={cn(
        "inline-flex items-center gap-1 rounded-md border px-1.5 h-5 text-11 font-medium whitespace-nowrap shrink-0",
        meta.badgeClass,
        className
      )}
    >
      <PriorityIcon priority={meta.value} className="h-3 w-3" />
      {showLabel && <span>{label}</span>}
    </span>
  );
}

export const STATE_GROUP_DEFAULT_COLORS: Record<StateGroup, string> = {
  backlog: "#94a3b8",
  unstarted: "#64748b",
  started: "#f59e0b",
  completed: "#10b981",
  cancelled: "#ef4444",
};

export function StateGroupIcon({
  group,
  color,
  className,
}: {
  group?: StateGroup | string | null;
  color?: string | null;
  className?: string;
}) {
  const effectiveColor = color || STATE_GROUP_DEFAULT_COLORS[(group as StateGroup) ?? "unstarted"] || "#64748b";
  const style = { color: effectiveColor };
  const cls = cn("h-3.5 w-3.5 shrink-0", className);

  switch (group) {
    case "backlog":
      return <CircleDashed className={cls} style={style} aria-hidden="true" />;
    case "started":
      return <CircleDotDashed className={cls} style={style} aria-hidden="true" />;
    case "completed":
      return <CheckCircle2 className={cls} style={style} aria-hidden="true" />;
    case "cancelled":
      return <Ban className={cls} style={style} aria-hidden="true" />;
    case "unstarted":
    default:
      return <Circle className={cls} style={style} aria-hidden="true" />;
  }
}

export function LabelChip({
  name,
  color,
  className,
  onClick,
  active,
}: {
  name: string;
  color?: string | null;
  className?: string;
  onClick?: () => void;
  active?: boolean;
}) {
  const dot = color || "#64748b";
  const baseClasses = cn(
    "inline-flex items-center gap-1.5 rounded-full border px-2 h-5 text-11 font-medium whitespace-nowrap max-w-[140px] transition-colors",
    active
      ? "bg-accent-subtle text-accent-primary border-accent-strong"
      : "bg-layer-1 text-secondary border-subtle",
    onClick && "hover:bg-layer-2-hover cursor-pointer",
    className
  );

  if (onClick) {
    return (
      <button type="button" onClick={onClick} className={baseClasses} aria-pressed={active}>
        <span className="h-1.5 w-1.5 rounded-full shrink-0" style={{ backgroundColor: dot }} aria-hidden="true" />
        <span className="truncate">{name}</span>
      </button>
    );
  }

  return (
    <span className={baseClasses} title={name}>
      <span className="h-1.5 w-1.5 rounded-full shrink-0" style={{ backgroundColor: dot }} aria-hidden="true" />
      <span className="truncate">{name}</span>
    </span>
  );
}

export function sortStatesByPosition(states: State[]): State[] {
  return [...states].sort((a, b) => {
    if (a.position < b.position) return -1;
    if (a.position > b.position) return 1;
    return a.name.localeCompare(b.name);
  });
}

export function normalizeMembers(raw: WorkspaceMember[]): NormalizedMember[] {
  return raw.map((m) => ({
    user_id: m.user_id ?? m.user?.id ?? "",
    name: m.name ?? m.user?.name ?? m.email ?? m.user?.email ?? i18n.t("common:labels.unknown"),
    email: m.email ?? m.user?.email ?? "",
    avatar_color: m.avatar_color ?? m.user?.avatar_color ?? "#3f76ff",
    avatar_url: m.avatar_url ?? m.user?.avatar_url,
    role: m.role,
  }));
}

export function isDateOverdue(dateStr?: string | null, stateGroup?: StateGroup | string | null): boolean {
  if (!dateStr) return false;
  if (stateGroup === "completed" || stateGroup === "cancelled") return false;
  const parts = dateStr.split("-");
  if (parts.length !== 3) return false;
  const due = new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]));
  due.setHours(23, 59, 59, 999);
  return due.getTime() < Date.now();
}

export function formatFileSize(bytes?: number | null): string {
  if (!bytes || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function isSafeInlineImageType(contentType?: string | null): boolean {
  const mt = (contentType || "").split(";")[0].trim().toLowerCase();
  return mt === "image/png" || mt === "image/jpeg" || mt === "image/gif" || mt === "image/webp";
}

export function compareLexPosition(a: string, b: string): number {
  if (a < b) return -1;
  if (a > b) return 1;
  return 0;
}
