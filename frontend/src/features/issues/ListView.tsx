import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Calendar,
  ChevronDown,
  ChevronRight,
  GitBranch,
  MessageSquare,
  Plus,
} from "lucide-react";
import { Avatar, cn } from "../../components/ui";
import { localizeStateName } from "../../lib/plainText";
import {
  LabelChip,
  PriorityBadge,
  STATE_GROUP_DEFAULT_COLORS,
  StateGroupIcon,
  compareLexPosition,
  formatDateShort,
  isDateOverdue,
  sortStatesByPosition,
} from "./issueMeta";
import type { IssueItem, State } from "./types";

export interface ListViewProps {
  states: State[];
  issues: IssueItem[];
  selectedIssueId?: string | null;
  canWrite: boolean;
  onSelectIssue: (issueId: string) => void;
  onCreateIssueInState: (stateId: string) => void;
}

export function ListView({
  states,
  issues,
  selectedIssueId,
  canWrite,
  onSelectIssue,
  onCreateIssueInState,
}: ListViewProps) {
  const { t } = useTranslation("issues");
  const sortedStates = useMemo(() => sortStatesByPosition(states), [states]);
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});

  const grouped = useMemo(() => {
    const map = new Map<string, IssueItem[]>();
    for (const s of sortedStates) {
      map.set(s.id, []);
    }
    for (const issue of issues) {
      const list = map.get(issue.state_id);
      if (list) {
        list.push(issue);
      } else {
        map.set(issue.state_id, [issue]);
      }
    }
    for (const list of map.values()) {
      list.sort((a, b) => {
        const cmp = compareLexPosition(a.position, b.position);
        if (cmp !== 0) return cmp;
        return a.sequence_id - b.sequence_id;
      });
    }
    return map;
  }, [sortedStates, issues]);

  const toggleGroup = (stateId: string) => {
    setCollapsed((prev) => ({ ...prev, [stateId]: !prev[stateId] }));
  };

  return (
    <div className="h-full overflow-y-auto scrollbar-sm p-3 sm:p-4 space-y-3">
      {sortedStates.map((state) => {
        const items = grouped.get(state.id) ?? [];
        const isCollapsed = Boolean(collapsed[state.id]);
        const dotColor = state.color || STATE_GROUP_DEFAULT_COLORS[state.state_group] || "#64748b";

        return (
          <section
            key={state.id}
            className="rounded-xl border border-subtle bg-surface-1 overflow-hidden shadow-raised-100"
          >
            {/* Group Header */}
            <div className="flex items-center justify-between gap-2 px-3 py-2 bg-layer-1 border-b border-subtle">
              <button
                type="button"
                onClick={() => toggleGroup(state.id)}
                className="flex items-center gap-2 min-w-0 text-left flex-1 py-0.5 rounded hover:text-primary transition-colors"
                aria-expanded={!isCollapsed}
              >
                {isCollapsed ? (
                  <ChevronRight className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
                ) : (
                  <ChevronDown className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
                )}
                <StateGroupIcon group={state.state_group} color={dotColor} />
                <span className="text-13 font-semibold text-primary truncate">{localizeStateName(state.name)}</span>
                <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-layer-2 border border-subtle px-1.5 text-11 font-medium text-secondary tabular-nums">
                  {items.length}
                </span>
              </button>

              {canWrite && (
                <button
                  type="button"
                  onClick={() => onCreateIssueInState(state.id)}
                  title={t("list.addToState", { state: localizeStateName(state.name) })}
                  aria-label={t("list.addToState", { state: localizeStateName(state.name) })}
                  className="inline-flex items-center gap-1 rounded-md px-2 h-8 sm:h-6 text-11 font-medium text-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span className="hidden sm:inline">{t("list.add")}</span>
                </button>
              )}
            </div>

            {/* Rows */}
            {!isCollapsed && (
              <div className="divide-y divide-subtle/70">
                {items.length === 0 ? (
                  <div className="px-4 py-4 text-12 text-tertiary flex items-center justify-between">
                    <span>{t("list.noIssuesInState", { state: localizeStateName(state.name) })}</span>
                    {canWrite && (
                      <button
                        type="button"
                        onClick={() => onCreateIssueInState(state.id)}
                        className="text-12 font-medium text-accent-primary hover:underline"
                      >
                        {t("list.addIssueInline")}
                      </button>
                    )}
                  </div>
                ) : (
                  items.map((issue) => {
                    const selected = selectedIssueId === issue.id;
                    const overdue = isDateOverdue(issue.due_date, state.state_group);
                    const labels = issue.labels ?? [];
                    const visibleLabels = labels.slice(0, 2);
                    const extraLabels = Math.max(0, labels.length - visibleLabels.length);
                    const commentCount = issue.comment_count ?? 0;
                    const subIssueCount = issue.sub_issue_count ?? 0;

                    return (
                      <button
                        key={issue.id}
                        type="button"
                        onClick={() => onSelectIssue(issue.id)}
                        className={cn(
                          "flex flex-col sm:flex-row w-full sm:items-center gap-1.5 sm:gap-3 px-3 sm:px-4 py-3 sm:py-2 text-left transition-colors",
                          selected
                            ? "bg-accent-subtle/60"
                            : "hover:bg-layer-1"
                        )}
                      >
                        {/* Primary line: Identifier (sm+) + State Icon + Title */}
                        <div className="flex items-start sm:items-center gap-2 sm:gap-3 min-w-0 flex-1 w-full">
                          {/* Identifier (desktop inline) */}
                          <span className="hidden sm:inline font-mono text-11 font-medium text-tertiary w-[76px] shrink-0 truncate">
                            {issue.identifier}
                          </span>

                          {/* State Icon */}
                          <span className="mt-0.5 sm:mt-0 shrink-0">
                            <StateGroupIcon group={state.state_group} color={dotColor} />
                          </span>

                          {/* Title */}
                          <div className="flex items-center gap-1.5 min-w-0 flex-1">
                            {issue.parent_id && (
                              <GitBranch
                                className="h-3 w-3 text-icon-tertiary shrink-0"
                                aria-label={t("list.subIssue")}
                              />
                            )}
                            <span className="text-13 font-medium text-primary line-clamp-2 sm:line-clamp-none sm:truncate">
                              {issue.title}
                            </span>
                          </div>
                        </div>

                        {/* Metadata cluster */}
                        <div className="flex items-center justify-between sm:justify-end gap-2 pl-6 sm:pl-0 shrink-0 w-full sm:w-auto">
                          <div className="flex items-center gap-1.5 sm:gap-2 min-w-0 flex-wrap">
                            <span className="sm:hidden font-mono text-11 font-medium text-tertiary">
                              {issue.identifier}
                            </span>

                            <PriorityBadge
                              priority={issue.priority}
                              showLabel={false}
                              className="inline-flex px-1"
                            />

                            <div className="hidden md:flex items-center gap-1">
                              {visibleLabels.map((label) => (
                                <LabelChip
                                  key={label.id}
                                  name={label.name}
                                  color={label.color}
                                  className="h-[18px] px-1.5 text-10"
                                />
                              ))}
                              {extraLabels > 0 && (
                                <span className="inline-flex items-center h-[18px] rounded-full border border-subtle bg-layer-2 px-1.5 text-10 text-tertiary">
                                  +{extraLabels}
                                </span>
                              )}
                            </div>

                            {issue.due_date && (
                              <span
                                className={cn(
                                  "inline-flex sm:hidden lg:inline-flex items-center gap-1 rounded px-1.5 h-5 text-11 font-medium whitespace-nowrap",
                                  overdue
                                    ? "bg-danger-subtle text-danger-primary"
                                    : "text-secondary bg-layer-1 border border-subtle"
                                )}
                              >
                                <Calendar className="h-3 w-3 shrink-0" />
                                {formatDateShort(issue.due_date)}
                              </span>
                            )}

                            {issue.estimate !== null && issue.estimate !== undefined && (
                              <span className="hidden xl:inline-flex items-center justify-center rounded bg-layer-2 border border-subtle px-1.5 h-5 text-11 font-medium text-secondary tabular-nums min-w-[24px]">
                                {issue.estimate}
                              </span>
                            )}

                            {subIssueCount > 0 && (
                              <span
                                className="inline-flex items-center gap-0.5 text-11 text-tertiary tabular-nums sm:w-8 sm:justify-end"
                                title={t("list.subIssuesCount", { count: subIssueCount })}
                              >
                                <GitBranch className="h-3 w-3" />
                                {subIssueCount}
                              </span>
                            )}

                            {commentCount > 0 && (
                              <span
                                className="inline-flex items-center gap-0.5 text-11 text-tertiary tabular-nums sm:w-8 sm:justify-end"
                                title={t("list.commentsCount", { count: commentCount })}
                              >
                                <MessageSquare className="h-3 w-3" />
                                {commentCount}
                              </span>
                            )}
                          </div>

                          <div className="w-6 flex items-center justify-end shrink-0">
                            {issue.assignee ? (
                              <Avatar
                                name={issue.assignee.name}
                                color={issue.assignee.avatar_color}
                                src={issue.assignee.avatar_url}
                                size="sm"
                              />
                            ) : (
                              <span
                                className="inline-flex h-5 w-5 items-center justify-center rounded-full border border-dashed border-strong text-10 text-tertiary"
                                title={t("list.unassigned")}
                              >
                                —
                              </span>
                            )}
                          </div>
                        </div>
                      </button>
                    );
                  })
                )}
              </div>
            )}
          </section>
        );
      })}
    </div>
  );
}
