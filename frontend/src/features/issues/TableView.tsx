import { useMemo, useState, type UIEvent } from "react";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowUp, ChevronDown, ChevronsUpDown, GitBranch } from "lucide-react";
import { Avatar, EmptyState, cn } from "../../components/ui";
import {
  LabelChip,
  PRIORITY_OPTIONS,
  PriorityIcon,
  STATE_GROUP_DEFAULT_COLORS,
  StateGroupIcon,
  formatDateShort,
  getPriorityMeta,
  isDateOverdue,
  sortStatesByPosition,
} from "./issueMeta";
import type { IssueItem, IssuePriority, State, UpdateIssuePayload } from "./types";

type SortKey =
  | "identifier"
  | "title"
  | "state"
  | "priority"
  | "assignee"
  | "due_date"
  | "estimate";

type SortDir = "asc" | "desc";

export interface TableViewProps {
  states: State[];
  issues: IssueItem[];
  selectedIssueId?: string | null;
  selectedIssueIds?: string[];
  canWrite: boolean;
  onSelectIssue: (issueId: string) => void;
  onToggleSelectIssue?: (issueId: string) => void;
  onQuickUpdateIssue: (issueId: string, payload: UpdateIssuePayload) => void;
}

export function TableView({
  states,
  issues,
  selectedIssueId,
  selectedIssueIds = [],
  canWrite,
  onSelectIssue,
  onToggleSelectIssue,
  onQuickUpdateIssue,
}: TableViewProps) {
  const { t } = useTranslation(["issues", "common"]);
  const [sortKey, setSortKey] = useState<SortKey>("identifier");
  const [sortDir, setSortDir] = useState<SortDir>("asc");
  const [scrollState, setScrollState] = useState<{ left: boolean; right: boolean }>({
    left: false,
    right: true,
  });

  const handleScroll = (e: UIEvent<HTMLDivElement>) => {
    const el = e.currentTarget;
    const left = el.scrollLeft > 4;
    const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 4;
    setScrollState((prev) =>
      prev.left === left && prev.right === right ? prev : { left, right }
    );
  };

  const sortedStates = useMemo(() => sortStatesByPosition(states), [states]);
  const stateMap = useMemo(() => new Map(sortedStates.map((s) => [s.id, s])), [sortedStates]);
  const stateRank = useMemo(
    () => new Map(sortedStates.map((s, idx) => [s.id, idx])),
    [sortedStates]
  );

  const handleSort = (key: SortKey) => {
    if (sortKey === key) {
      setSortDir((d) => (d === "asc" ? "desc" : "asc"));
    } else {
      setSortKey(key);
      setSortDir("asc");
    }
  };

  const sortedIssues = useMemo(() => {
    const dir = sortDir === "asc" ? 1 : -1;
    return [...issues].sort((a, b) => {
      switch (sortKey) {
        case "identifier":
          return (a.sequence_id - b.sequence_id) * dir;
        case "title":
          return a.title.localeCompare(b.title) * dir;
        case "state": {
          const ra = stateRank.get(a.state_id) ?? 999;
          const rb = stateRank.get(b.state_id) ?? 999;
          return (ra - rb) * dir || a.sequence_id - b.sequence_id;
        }
        case "priority": {
          const pa = getPriorityMeta(a.priority).rank;
          const pb = getPriorityMeta(b.priority).rank;
          return (pa - pb) * dir || a.sequence_id - b.sequence_id;
        }
        case "assignee": {
          const na = a.assignee?.name?.trim() || "";
          const nb = b.assignee?.name?.trim() || "";
          if (!na && !nb) return a.sequence_id - b.sequence_id;
          if (!na) return 1;
          if (!nb) return -1;
          return na.localeCompare(nb) * dir || a.sequence_id - b.sequence_id;
        }
        case "due_date": {
          const da = a.due_date?.trim() || "";
          const db = b.due_date?.trim() || "";
          if (!da && !db) return a.sequence_id - b.sequence_id;
          if (!da) return 1;
          if (!db) return -1;
          return da.localeCompare(db) * dir || a.sequence_id - b.sequence_id;
        }
        case "estimate": {
          const ea = a.estimate;
          const eb = b.estimate;
          if (ea == null && eb == null) return a.sequence_id - b.sequence_id;
          if (ea == null) return 1;
          if (eb == null) return -1;
          return (ea - eb) * dir || a.sequence_id - b.sequence_id;
        }
        default:
          return 0;
      }
    });
  }, [issues, sortKey, sortDir, stateRank]);

  const selectedSet = useMemo(() => new Set(selectedIssueIds), [selectedIssueIds]);

  const renderSortIcon = (key: SortKey) => {
    if (sortKey !== key) {
      return <ChevronsUpDown className="h-3 w-3 text-icon-tertiary opacity-60" />;
    }
    return sortDir === "asc" ? (
      <ArrowUp className="h-3 w-3 text-accent-primary" />
    ) : (
      <ArrowDown className="h-3 w-3 text-accent-primary" />
    );
  };

  if (issues.length === 0) {
    return (
      <div className="p-6">
        <EmptyState title={t("issues:table.emptyTitle")} />
      </div>
    );
  }

  return (
    <div className="relative h-full min-h-0 bg-canvas">
      <div
        tabIndex={0}
        role="region"
        aria-label={t("common:nav.issues")}
        onScroll={handleScroll}
        className="h-full overflow-auto overscroll-x-contain scrollbar-sm bg-canvas"
      >
        <table className="w-full min-w-[1160px] table-fixed border-collapse text-left">
          <thead className="sticky top-0 z-20 bg-layer-1 border-b border-subtle">
            <tr className="text-11 font-semibold uppercase tracking-wide text-tertiary whitespace-nowrap">
              <th
                className={cn(
                  "sticky left-0 z-20 bg-layer-1 w-[112px] px-2.5 sm:px-3 py-2.5 sm:py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap transition-shadow",
                  scrollState.left && "shadow-[4px_0_8px_-4px_rgba(0,0,0,0.12)]"
                )}
              >
                <button
                  type="button"
                  onClick={() => handleSort("identifier")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.id")} {renderSortIcon("identifier")}
                </button>
              </th>
              <th className="w-[240px] px-3 py-2.5 sm:py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("title")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.title")} {renderSortIcon("title")}
                </button>
              </th>
              <th className="w-[172px] px-3 py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("state")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.state")} {renderSortIcon("state")}
                </button>
              </th>
              <th className="w-[140px] px-3 py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("priority")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.priority")} {renderSortIcon("priority")}
                </button>
              </th>
              <th className="w-[168px] px-3 py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("assignee")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.assignee")} {renderSortIcon("assignee")}
                </button>
              </th>
              <th className="w-[152px] px-3 py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                {t("issues:table.columns.labels")}
              </th>
              <th className="w-[124px] px-3 py-2 border-r border-subtle/60 align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("due_date")}
                  className="inline-flex shrink-0 items-center gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.dueDate")} {renderSortIcon("due_date")}
                </button>
              </th>
              <th className="w-[92px] px-3 py-2 text-right align-middle overflow-hidden whitespace-nowrap">
                <button
                  type="button"
                  onClick={() => handleSort("estimate")}
                  className="inline-flex shrink-0 items-center justify-end gap-1 hover:text-primary transition-colors whitespace-nowrap"
                >
                  {t("issues:table.columns.est")} {renderSortIcon("estimate")}
                </button>
              </th>
            </tr>
          </thead>
        <tbody className="divide-y divide-subtle/70 bg-surface-1">
          {sortedIssues.map((issue) => {
            const state = stateMap.get(issue.state_id);
            const stateGroup = state?.state_group ?? issue.state?.state_group;
            const dotColor =
              state?.color ??
              issue.state?.color ??
              STATE_GROUP_DEFAULT_COLORS[stateGroup ?? "unstarted"] ??
              "#64748b";
            const overdue = isDateOverdue(issue.due_date, stateGroup);
            const selected = selectedIssueId === issue.id;
            const labels = issue.labels ?? [];

            return (
              <tr
                key={issue.id}
                onClick={() => onSelectIssue(issue.id)}
                className={cn(
                  "cursor-pointer transition-colors text-13",
                  selected ? "bg-accent-subtle/50" : "hover:bg-layer-1"
                )}
              >
                <td
                  className={cn(
                    "sticky left-0 z-10 px-2.5 sm:px-3 py-3 sm:py-2 border-r border-subtle/40 font-mono text-11 font-medium text-tertiary align-middle overflow-hidden whitespace-nowrap transition-shadow",
                    selected ? "bg-accent-subtle" : "bg-surface-1",
                    scrollState.left && "shadow-[4px_0_8px_-4px_rgba(0,0,0,0.12)]"
                  )}
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    {canWrite && onToggleSelectIssue && (
                      <input
                        type="checkbox"
                        aria-label={issue.identifier}
                        checked={selectedSet.has(issue.id)}
                        onClick={(e) => e.stopPropagation()}
                        onChange={() => onToggleSelectIssue(issue.id)}
                        className="h-3.5 w-3.5 shrink-0 rounded border-strong accent-[var(--bg-accent-primary)]"
                      />
                    )}
                    <span className="truncate">{issue.identifier}</span>
                  </div>
                </td>

                <td className="px-3 py-3 sm:py-2 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap">
                  <div className="flex items-center gap-1.5 min-w-0 overflow-hidden">
                    {issue.parent_id && (
                      <GitBranch
                        className="h-3 w-3 text-icon-tertiary shrink-0"
                        aria-label={t("issues:table.subIssue")}
                      />
                    )}
                    <span className="font-medium text-primary truncate">
                      {issue.title}
                    </span>
                  </div>
                </td>

                <td
                  className="px-2.5 py-1.5 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap"
                  onClick={(e) => {
                    if (canWrite) e.stopPropagation();
                  }}
                >
                  {canWrite ? (
                    <div className="relative flex h-7 w-full min-w-0 items-center gap-1.5 overflow-hidden rounded px-1 whitespace-nowrap transition-colors hover:bg-layer-2 focus-within:ring-2 focus-within:ring-accent-subtle">
                      <span className="shrink-0 flex items-center">
                        <StateGroupIcon group={stateGroup} color={dotColor} />
                      </span>
                      <span className="min-w-0 flex-1 truncate text-12 text-primary">
                        {state?.name ?? issue.state?.name ?? "—"}
                      </span>
                      <ChevronDown
                        className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
                        aria-hidden="true"
                      />
                      <select
                        aria-label={t("issues:table.stateFor", { identifier: issue.identifier })}
                        value={issue.state_id}
                        onChange={(e) =>
                          onQuickUpdateIssue(issue.id, { state_id: e.target.value })
                        }
                        className="absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0"
                      >
                        {sortedStates.map((s) => (
                          <option key={s.id} value={s.id}>
                            {s.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  ) : (
                    <div className="flex h-7 min-w-0 items-center gap-1.5 px-1 text-12 text-secondary overflow-hidden whitespace-nowrap">
                      <span className="shrink-0 flex items-center">
                        <StateGroupIcon group={stateGroup} color={dotColor} />
                      </span>
                      <span className="truncate">{state?.name ?? issue.state?.name ?? "—"}</span>
                    </div>
                  )}
                </td>

                <td
                  className="px-2.5 py-1.5 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap"
                  onClick={(e) => {
                    if (canWrite) e.stopPropagation();
                  }}
                >
                  {canWrite ? (
                    <div className="relative flex h-7 w-full min-w-0 items-center gap-1.5 overflow-hidden rounded px-1 whitespace-nowrap transition-colors hover:bg-layer-2 focus-within:ring-2 focus-within:ring-accent-subtle">
                      <span className="shrink-0 flex items-center">
                        <PriorityIcon priority={issue.priority} />
                      </span>
                      <span className="min-w-0 flex-1 truncate text-12 text-primary">
                        {t(getPriorityMeta(issue.priority).labelKey)}
                      </span>
                      <ChevronDown
                        className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
                        aria-hidden="true"
                      />
                      <select
                        aria-label={t("issues:table.priorityFor", { identifier: issue.identifier })}
                        value={issue.priority}
                        onChange={(e) =>
                          onQuickUpdateIssue(issue.id, {
                            priority: e.target.value as IssuePriority,
                          })
                        }
                        className="absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0"
                      >
                        {PRIORITY_OPTIONS.map((opt) => (
                          <option key={opt.value} value={opt.value}>
                            {t(opt.labelKey)}
                          </option>
                        ))}
                      </select>
                    </div>
                  ) : (
                    <div className="flex h-7 min-w-0 items-center gap-1.5 px-1 text-12 text-secondary overflow-hidden whitespace-nowrap">
                      <span className="shrink-0 flex items-center">
                        <PriorityIcon priority={issue.priority} />
                      </span>
                      <span className="truncate">{t(getPriorityMeta(issue.priority).labelKey)}</span>
                    </div>
                  )}
                </td>

                <td className="px-3 py-2 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap">
                  {issue.assignee ? (
                    <div className="flex items-center gap-2 min-w-0 overflow-hidden">
                      <span className="shrink-0 flex items-center">
                        <Avatar
                          name={issue.assignee.name}
                          color={issue.assignee.avatar_color}
                          src={issue.assignee.avatar_url}
                          size="sm"
                        />
                      </span>
                      <span className="text-12 text-primary truncate">{issue.assignee.name}</span>
                    </div>
                  ) : (
                    <span className="text-12 text-tertiary truncate">{t("issues:table.unassigned")}</span>
                  )}
                </td>

                <td className="px-3 py-2 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap">
                  {labels.length > 0 ? (
                    <div className="flex items-center gap-1 overflow-hidden">
                      {labels.slice(0, 2).map((label) => (
                        <LabelChip
                          key={label.id}
                          name={label.name}
                          color={label.color}
                          className="h-[18px] px-1.5 text-10"
                        />
                      ))}
                      {labels.length > 2 && (
                        <span className="text-10 text-tertiary font-medium shrink-0">
                          +{labels.length - 2}
                        </span>
                      )}
                    </div>
                  ) : (
                    <span className="text-12 text-tertiary">—</span>
                  )}
                </td>

                <td className="px-3 py-2 border-r border-subtle/40 align-middle overflow-hidden whitespace-nowrap">
                  {issue.due_date ? (
                    <span
                      className={cn(
                        "text-12 font-medium tabular-nums whitespace-nowrap",
                        overdue ? "text-danger-primary" : "text-secondary"
                      )}
                    >
                      {formatDateShort(issue.due_date)}
                    </span>
                  ) : (
                    <span className="text-12 text-tertiary">—</span>
                  )}
                </td>

                <td className="px-3 py-2 text-right align-middle overflow-hidden whitespace-nowrap tabular-nums text-12 text-secondary">
                  {issue.estimate !== null && issue.estimate !== undefined ? issue.estimate : "—"}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      </div>
      {scrollState.right && (
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 right-0 z-30 w-8 bg-gradient-to-l from-canvas/95 to-transparent sm:hidden"
        />
      )}
    </div>
  );
}
