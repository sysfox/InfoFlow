import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { CalendarPlus, ChevronDown, ChevronLeft, ChevronRight, ChevronUp } from "lucide-react";
import type { IssueItem, State } from "../types";
import { Avatar, Button, cn } from "../../../components/ui";

export interface TimelineViewProps {
  issues: IssueItem[];
  states?: State[];
  onSelectIssue?: (issue: IssueItem) => void;
  onUpdateDates?: (
    issueId: string,
    patch: { start_date: string | null; due_date: string | null }
  ) => void;
  canWrite?: boolean;
}

const DAY_MS = 86_400_000;
const WINDOW_DAYS = 28;
const DAY_W = 36;

function parseDay(raw: string | null): Date | null {
  if (!raw) return null;
  const d = new Date(`${raw.slice(0, 10)}T00:00:00`);
  return Number.isNaN(d.getTime()) ? null : d;
}

function formatDay(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function addDays(d: Date, delta: number): Date {
  const copy = new Date(d);
  copy.setDate(copy.getDate() + delta);
  return copy;
}

function diffDays(a: Date, b: Date): number {
  return Math.round((a.getTime() - b.getTime()) / DAY_MS);
}

export function TimelineView({
  issues,
  states = [],
  onSelectIssue,
  onUpdateDates,
  canWrite = false,
}: TimelineViewProps) {
  const { t } = useTranslation("issueExt");
  const [windowStart, setWindowStart] = useState(() => {
    const today = new Date();
    today.setHours(0, 0, 0, 0);
    return addDays(today, -3);
  });
  const [dragState, setDragState] = useState<{
    issueId: string;
    startX: number;
    deltaDays: number;
  } | null>(null);

  const stateMap = useMemo(() => {
    const map = new Map<string, State>();
    for (const s of states) map.set(s.id, s);
    return map;
  }, [states]);

  const days = useMemo(
    () => Array.from({ length: WINDOW_DAYS }, (_, i) => addDays(windowStart, i)),
    [windowStart]
  );

  const todayStr = formatDay(new Date());

  const scheduled = useMemo(
    () => issues.filter((i) => i.start_date || i.due_date),
    [issues]
  );
  const unscheduled = useMemo(
    () => issues.filter((i) => !i.start_date && !i.due_date),
    [issues]
  );
  const [unscheduledOpen, setUnscheduledOpen] = useState(false);
  const showUnscheduledPanel =
    unscheduled.length > 0 && (unscheduledOpen || scheduled.length === 0);

  const handleBarPointerDown = (e: React.PointerEvent<HTMLDivElement>, issue: IssueItem) => {
    if (!canWrite || !onUpdateDates) return;
    e.stopPropagation();
    e.currentTarget.setPointerCapture(e.pointerId);
    setDragState({ issueId: issue.id, startX: e.clientX, deltaDays: 0 });
  };

  const handleBarPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!dragState) return;
    const deltaDays = Math.round((e.clientX - dragState.startX) / DAY_W);
    if (deltaDays !== dragState.deltaDays) {
      setDragState({ ...dragState, deltaDays });
    }
  };

  const handleBarPointerUp = (issue: IssueItem) => {
    if (!dragState || dragState.issueId !== issue.id) return;
    const shift = dragState.deltaDays;
    setDragState(null);
    if (shift === 0 || !onUpdateDates) return;
    const s = parseDay(issue.start_date);
    const d = parseDay(issue.due_date);
    onUpdateDates(issue.id, {
      start_date: s ? formatDay(addDays(s, shift)) : null,
      due_date: d ? formatDay(addDays(d, shift)) : null,
    });
  };

  const totalWidth = WINDOW_DAYS * DAY_W;

  return (
    <div className="rounded-lg border border-subtle bg-surface-1 overflow-hidden">
      <div className="flex items-center justify-between gap-2 border-b border-subtle px-3 py-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className="text-xs font-medium text-secondary tabular-nums">
            {formatDay(days[0])} – {formatDay(days[days.length - 1])}
          </span>
          {unscheduled.length > 0 && (
            <button
              type="button"
              onClick={() => setUnscheduledOpen((prev) => !prev)}
              aria-expanded={showUnscheduledPanel}
              className="inline-flex items-center gap-1 rounded-full border border-subtle bg-layer-1 px-2 py-0.5 text-[11px] font-medium text-secondary hover:text-primary hover:bg-layer-2 transition-colors"
            >
              <span className="tabular-nums">
                {t("views.unscheduledCount", { count: unscheduled.length })}
              </span>
              {showUnscheduledPanel ? (
                <ChevronUp className="h-3 w-3" />
              ) : (
                <ChevronDown className="h-3 w-3" />
              )}
            </button>
          )}
        </div>
        <div className="flex items-center gap-1">
          <Button
            size="sm"
            variant="ghost"
            onClick={() => setWindowStart((prev) => addDays(prev, -7))}
            aria-label={t("views.previousWeek")}
          >
            <ChevronLeft className="h-4 w-4" />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => setWindowStart((prev) => addDays(prev, 7))}
            aria-label={t("views.nextWeek")}
          >
            <ChevronRight className="h-4 w-4" />
          </Button>
        </div>
      </div>

      <div className="overflow-x-auto">
        <div className="min-w-fit">
          {/* Header */}
          <div className="flex border-b border-subtle bg-layer-1">
            <div className="sticky left-0 z-10 w-60 shrink-0 border-r border-subtle bg-layer-1 px-3 py-2 text-xs font-medium text-tertiary">
              {t("views.issue")}
            </div>
            <div className="flex" style={{ width: totalWidth }}>
              {days.map((d) => {
                const key = formatDay(d);
                const isToday = key === todayStr;
                const isWeekend = d.getDay() === 0 || d.getDay() === 6;
                return (
                  <div
                    key={key}
                    className={cn(
                      "flex shrink-0 flex-col items-center justify-center border-r border-subtle py-1 text-[10px] tabular-nums",
                      isToday ? "bg-accent-subtle text-accent-primary font-semibold" : isWeekend ? "text-tertiary bg-layer-2/40" : "text-secondary"
                    )}
                    style={{ width: DAY_W }}
                  >
                    <span>{d.getDate()}</span>
                  </div>
                );
              })}
            </div>
          </div>

          {/* Rows */}
          {scheduled.map((issue) => {
            const state = issue.state ?? stateMap.get(issue.state_id);
            const rawStart = parseDay(issue.start_date) ?? parseDay(issue.due_date)!;
            const rawEnd = parseDay(issue.due_date) ?? rawStart;
            const shift = dragState?.issueId === issue.id ? dragState.deltaDays : 0;
            const startOffset = diffDays(rawStart, windowStart) + shift;
            const spanDays = Math.max(1, diffDays(rawEnd, rawStart) + 1);
            const barLeft = startOffset * DAY_W;
            const barWidth = spanDays * DAY_W;

            return (
              <div key={issue.id} className="flex border-b border-subtle hover:bg-layer-1/50">
                <button
                  type="button"
                  onClick={() => onSelectIssue?.(issue)}
                  className="sticky left-0 z-10 flex w-60 shrink-0 items-center gap-2 border-r border-subtle bg-surface-1 px-3 py-2 text-left text-xs hover:bg-layer-1"
                >
                  <span
                    className="h-2 w-2 shrink-0 rounded-full"
                    style={{ backgroundColor: state?.color ?? "#64748b" }}
                  />
                  <span className="shrink-0 font-mono text-[11px] text-tertiary">
                    {issue.identifier}
                  </span>
                  <span className="truncate text-primary">{issue.title}</span>
                </button>
                <div className="relative h-9" style={{ width: totalWidth }}>
                  {barLeft + barWidth > 0 && barLeft < totalWidth && (
                    <div
                      onPointerDown={(e) => handleBarPointerDown(e, issue)}
                      onPointerMove={handleBarPointerMove}
                      onPointerUp={() => handleBarPointerUp(issue)}
                      onClick={() => {
                        if (!dragState) onSelectIssue?.(issue);
                      }}
                      title={`${issue.identifier} · ${issue.start_date ?? issue.due_date} → ${issue.due_date ?? issue.start_date}`}
                      className={cn(
                        "absolute top-1.5 flex h-6 items-center gap-1.5 overflow-hidden rounded px-2 text-[11px] font-medium text-white shadow-xs select-none",
                        canWrite && onUpdateDates ? "cursor-grab active:cursor-grabbing" : "cursor-pointer"
                      )}
                      style={{
                        left: Math.max(0, barLeft),
                        width: Math.max(24, Math.min(totalWidth - Math.max(0, barLeft), barWidth - Math.max(0, -barLeft))),
                        backgroundColor: state?.color ?? "var(--bg-accent-primary)",
                      }}
                    >
                      {issue.assignee && (
                        <Avatar
                          name={issue.assignee.name}
                          color={issue.assignee.avatar_color}
                          src={issue.assignee.avatar_url}
                          size="xs"
                        />
                      )}
                      <span className="truncate">{issue.title}</span>
                    </div>
                  )}
                </div>
              </div>
            );
          })}

          {scheduled.length === 0 && issues.length === 0 && (
            <div className="px-4 py-8 text-center text-xs text-tertiary">
              {t("views.empty")}
            </div>
          )}
        </div>
      </div>

      {showUnscheduledPanel && (
        <div className="border-t border-subtle bg-layer-1/50 px-3 py-2">
          <div className="mb-1.5 flex items-center justify-between">
            <span className="text-[11px] font-medium text-tertiary">
              {t("views.unscheduledTitle", { count: unscheduled.length })}
            </span>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {unscheduled.map((issue) => {
              const state = issue.state ?? stateMap.get(issue.state_id);
              return (
                <div
                  key={issue.id}
                  className="inline-flex max-w-full items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-2 py-1 text-xs shadow-xs"
                >
                  <button
                    type="button"
                    onClick={() => onSelectIssue?.(issue)}
                    className="inline-flex min-w-0 items-center gap-1.5 text-left hover:text-accent-primary"
                  >
                    <span
                      className="h-2 w-2 shrink-0 rounded-full"
                      style={{ backgroundColor: state?.color ?? "#64748b" }}
                    />
                    <span className="shrink-0 font-mono text-[10px] text-tertiary">
                      {issue.identifier}
                    </span>
                    <span className="truncate max-w-[200px] text-primary">{issue.title}</span>
                  </button>
                  {canWrite && onUpdateDates && (
                    <button
                      type="button"
                      onClick={() =>
                        onUpdateDates(issue.id, {
                          start_date: todayStr,
                          due_date: todayStr,
                        })
                      }
                      title={t("views.scheduleToday")}
                      aria-label={t("views.scheduleToday")}
                      className="shrink-0 rounded p-0.5 text-tertiary hover:bg-layer-2 hover:text-primary"
                    >
                      <CalendarPlus className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
