import { useQuery } from "@tanstack/react-query";
import { Link2 } from "lucide-react";
import { Badge, SkeletonRow, cn, type BadgeVariant } from "../../components/ui";
import { entityLinkKeys, fetchIssuesByEntity, useEntityLinksT } from "./api";
import type { EntityType, LinkedIssueSummary } from "./types";

function priorityVariant(priority: string): BadgeVariant {
  switch (priority) {
    case "urgent":
      return "danger";
    case "high":
      return "warning";
    case "medium":
      return "info";
    default:
      return "neutral";
  }
}

export interface EntityLinkedIssuesSectionProps {
  wsId: string;
  entityType: EntityType;
  entityId: string;
  onOpenIssue?: (projectId: string, issueId: string, item: LinkedIssueSummary) => void;
  className?: string;
}

export function EntityLinkedIssuesSection({
  wsId,
  entityType,
  entityId,
  onOpenIssue,
  className,
}: EntityLinkedIssuesSectionProps) {
  const t = useEntityLinksT();

  const query = useQuery({
    queryKey: entityLinkKeys.byEntity(wsId, entityType, entityId),
    queryFn: () => fetchIssuesByEntity(wsId, entityType, entityId),
    enabled: Boolean(wsId && entityType && entityId),
  });

  const items = Array.isArray(query.data) ? query.data : [];

  return (
    <section className={cn("flex flex-col gap-2", className)}>
      <div className="flex items-center gap-1.5 text-12 font-semibold text-secondary">
        <Link2 className="h-3.5 w-3.5 text-icon-tertiary" />
        <span>{t("reverseTitle")}</span>
        {items.length > 0 && (
          <Badge variant="neutral" size="sm">
            {items.length}
          </Badge>
        )}
      </div>

      {query.isLoading ? (
        <SkeletonRow />
      ) : query.isError ? (
        <p className="text-12 text-danger-primary">{t("loadError")}</p>
      ) : items.length === 0 ? (
        <p className="text-12 text-tertiary">{t("emptyReverse")}</p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {items.map((item) => {
            const inner = (
              <>
                <span
                  className="h-2 w-2 rounded-full shrink-0"
                  style={{ backgroundColor: item.state_color || undefined }}
                  aria-hidden="true"
                />
                <span className="font-mono text-12 text-tertiary shrink-0">
                  {item.identifier}
                </span>
                <span className="truncate flex-1 text-13 text-primary font-medium">
                  {item.title}
                </span>
                <Badge variant="neutral" size="sm">
                  {item.state_name}
                </Badge>
                {item.priority && item.priority !== "none" && (
                  <Badge variant={priorityVariant(item.priority)} size="sm">
                    {t(`priorities.${item.priority}`)}
                  </Badge>
                )}
              </>
            );

            return (
              <li key={item.link_id}>
                {onOpenIssue ? (
                  <button
                    type="button"
                    onClick={() => onOpenIssue(item.project_id, item.issue_id, item)}
                    className="flex w-full items-center gap-2 rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-left transition-colors hover:bg-layer-2"
                  >
                    {inner}
                  </button>
                ) : (
                  <div className="flex items-center gap-2 rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5">
                    {inner}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
