import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronLeft, ChevronRight } from "lucide-react";
import type { IssueItem, State } from "../types";
import { Button, cn } from "../../../components/ui";

export interface CalendarViewProps {
  issues: IssueItem[];
  states?: State[];
  onSelectIssue?: (issue: IssueItem) => void;
  onUpdateDueDate?: (issueId: string, dueDate: string) => void;
  canWrite?: boolean;
}

function formatDay(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export function CalendarView({
  issues,
  states = [],
  onSelectIssue,
  onUpdateDueDate,
  canWrite = false,
}: CalendarViewProps) {
  const { t, i18n } = useTranslation("issueExt");
  const [cursor, setCursor] = useState(() => {
    const now = new Date();
    return new Date(now.getFullYear(), now.getMonth(), 1);
  });
  const [dragIssueId, setDragIssueId] = useState<string | null>(null);
  const [hoverDay, setHoverDay] = useState<string | null>(null);

  const stateMap = useMemo(() => {
    const map = new Map<string, State>();
    for (const s of states) map.set(s.id, s);
    return map;
  }, [states]);

  const byDate = useMemo(() => {
    const map = new Map<string, IssueItem[]>();
    for (const issue of issues) {
      if (!issue.due_date) continue;
      const key = issue.due_date.slice(0, 10);
      const list = map.get(key) ?? [];
      list.push(issue);
      map.set(key, list);
    }
    return map;
  }, [issues]);

  const cells = useMemo(() => {
    const year = cursor.getFullYear();
    const month = cursor.getMonth();
    const first = new Date(year, month, 1);
    const startOffset = (first.getDay() + 6) % 7; // Monday-first
    const start = new Date(year, month, 1 - startOffset);
    return Array.from({ length: 42 }, (_, i) => {
      const d = new Date(start);
      d.setDate(start.getDate() + i);
      return {
        date: d,
        key: formatDay(d),
        inMonth: d.getMonth() === month,
      };
    });
  }, [cursor]);

  const todayStr = formatDay(new Date());
  const weekLabels = [
    t("views.weekdays.mon"),
    t("views.weekdays.tue"),
    t("views.weekdays.wed"),
    t("views.weekdays.thu"),
    t("views.weekdays.fri"),
    t("views.weekdays.sat"),
    t("views.weekdays.sun"),
  ];

  const shiftMonth = (delta: number) => {
    setCursor((prev) => new Date(prev.getFullYear(), prev.getMonth() + delta, 1));
  };

  return (
    <div className="rounded-lg border border-subtle bg-surface-1 overflow-hidden">
      <div className="flex items-center justify-between border-b border-subtle px-3 py-2">
        <span className="text-sm font-semibold text-primary">
          {cursor.toLocaleDateString(i18n.resolvedLanguage || undefined, {
            month: "long",
            year: "numeric",
          })}
        </span>
        <div className="flex items-center gap-1">
          <Button
            size="sm"
            variant="ghost"
            onClick={() => shiftMonth(-1)}
            aria-label={t("views.previousMonth")}
          >
            <ChevronLeft className="h-4 w-4" />
          </Button>
          <Button
            size="sm"
            variant="secondary"
            onClick={() => {
              const now = new Date();
              setCursor(new Date(now.getFullYear(), now.getMonth(), 1));
            }}
          >
            {t("views.today")}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => shiftMonth(1)}
            aria-label={t("views.nextMonth")}
          >
            <ChevronRight className="h-4 w-4" />
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-7 border-b border-subtle bg-layer-1">
        {weekLabels.map((lbl) => (
          <div key={lbl} className="px-2 py-1.5 text-center text-[11px] font-medium text-tertiary">
            {lbl}
          </div>
        ))}
      </div>

      <div className="grid grid-cols-7">
        {cells.map((cell) => {
          const items = byDate.get(cell.key) ?? [];
          const isToday = cell.key === todayStr;
          const isOver = hoverDay === cell.key;
          return (
            <div
              key={cell.key}
              onDragOver={(e) => {
                if (!canWrite || !onUpdateDueDate) return;
                e.preventDefault();
                setHoverDay(cell.key);
              }}
              onDragLeave={() => {
                if (hoverDay === cell.key) setHoverDay(null);
              }}
              onDrop={(e) => {
                e.preventDefault();
                setHoverDay(null);
                const id = e.dataTransfer.getData("text/plain") || dragIssueId;
                setDragIssueId(null);
                if (id && canWrite && onUpdateDueDate) {
                  onUpdateDueDate(id, cell.key);
                }
              }}
              className={cn(
                "min-h-24 border-b border-r border-subtle p-1.5 transition-colors",
                !cell.inMonth && "bg-layer-1/50",
                isOver && "bg-accent-subtle"
              )}
            >
              <div
                className={cn(
                  "mb-1 inline-flex h-5 w-5 items-center justify-center rounded-full text-[11px] tabular-nums",
                  isToday
                    ? "bg-accent-primary font-semibold text-white"
                    : cell.inMonth
                      ? "text-secondary"
                      : "text-tertiary"
                )}
              >
                {cell.date.getDate()}
              </div>
              <div className="space-y-1">
                {items.slice(0, 4).map((issue) => {
                  const state = issue.state ?? stateMap.get(issue.state_id);
                  return (
                    <button
                      key={issue.id}
                      type="button"
                      draggable={Boolean(canWrite && onUpdateDueDate)}
                      onDragStart={(e) => {
                        setDragIssueId(issue.id);
                        e.dataTransfer.setData("text/plain", issue.id);
                        e.dataTransfer.effectAllowed = "move";
                      }}
                      onDragEnd={() => {
                        setDragIssueId(null);
                        setHoverDay(null);
                      }}
                      onClick={() => onSelectIssue?.(issue)}
                      className="flex w-full items-center gap-1 truncate rounded bg-layer-2 px-1.5 py-0.5 text-left text-[11px] text-primary hover:bg-layer-2-hover"
                    >
                      <span
                        className="h-1.5 w-1.5 shrink-0 rounded-full"
                        style={{ backgroundColor: state?.color ?? "#64748b" }}
                      />
                      <span className="truncate">{issue.title}</span>
                    </button>
                  );
                })}
                {items.length > 4 && (
                  <div className="px-1 text-[10px] text-tertiary">+{items.length - 4}</div>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
