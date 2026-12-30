import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Calendar } from "lucide-react";
import type { IssueItem, State } from "../types";
import { Avatar, Badge } from "../../../components/ui";

export interface GalleryViewProps {
  issues: IssueItem[];
  states?: State[];
  onSelectIssue?: (issue: IssueItem) => void;
}

const PRIORITY_BADGE: Record<string, "danger" | "warning" | "info" | "neutral"> = {
  urgent: "danger",
  high: "warning",
  medium: "info",
  low: "neutral",
  none: "neutral",
};

export function GalleryView({ issues, states = [], onSelectIssue }: GalleryViewProps) {
  const { t } = useTranslation(["issueExt", "common"]);
  const stateMap = useMemo(() => {
    const map = new Map<string, State>();
    for (const s of states) map.set(s.id, s);
    return map;
  }, [states]);

  if (issues.length === 0) {
    return (
      <div className="rounded-lg border border-subtle bg-surface-1 px-6 py-12 text-center text-sm text-tertiary">
        {t("issueExt:views.empty")}
      </div>
    );
  }

  return (
    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      {issues.map((issue) => {
        const state = issue.state ?? stateMap.get(issue.state_id);
        return (
          <button
            key={issue.id}
            type="button"
            onClick={() => onSelectIssue?.(issue)}
            className="flex flex-col justify-between gap-3 rounded-lg border border-subtle bg-surface-1 p-3.5 text-left transition-colors hover:border-strong hover:bg-layer-1"
          >
            <div className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-1.5">
                  <span
                    className="h-2 w-2 shrink-0 rounded-full"
                    style={{ backgroundColor: state?.color ?? "#64748b" }}
                  />
                  <span className="font-mono text-[11px] text-tertiary">
                    {issue.identifier}
                  </span>
                </div>
                {issue.priority !== "none" && (
                  <Badge variant={PRIORITY_BADGE[issue.priority] ?? "neutral"} size="sm">
                    {t(`common:priorities.${issue.priority}`)}
                  </Badge>
                )}
              </div>
              <h4 className="line-clamp-2 text-sm font-medium text-primary">{issue.title}</h4>
              {issue.labels && issue.labels.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  {issue.labels.slice(0, 3).map((lbl) => (
                    <span
                      key={lbl.id}
                      className="inline-flex items-center gap-1 rounded bg-layer-2 px-1.5 py-0.5 text-[10px] text-secondary"
                    >
                      <span
                        className="h-1.5 w-1.5 rounded-full"
                        style={{ backgroundColor: lbl.color }}
                      />
                      {lbl.name}
                    </span>
                  ))}
                </div>
              )}
            </div>

            <div className="flex items-center justify-between border-t border-subtle pt-2.5 text-[11px] text-tertiary">
              <div className="flex items-center gap-1.5">
                {issue.due_date && (
                  <span className="inline-flex items-center gap-1 tabular-nums">
                    <Calendar className="h-3 w-3" />
                    {issue.due_date.slice(0, 10)}
                  </span>
                )}
              </div>
              {issue.assignee && (
                <Avatar
                  name={issue.assignee.name}
                  color={issue.assignee.avatar_color}
                  src={issue.assignee.avatar_url}
                  size="xs"
                />
              )}
            </div>
          </button>
        );
      })}
    </div>
  );
}
