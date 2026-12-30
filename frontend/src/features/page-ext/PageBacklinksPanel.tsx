import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ArrowRight, Link2 } from "lucide-react";
import { Badge, Spinner, cn } from "../../components/ui";
import { fetchPageBacklinks, fetchPageLinks, pageExtKeys, usePageExtT } from "./api";
import type { PageLinkTargetType } from "./types";

export interface PageBacklinksPanelProps {
  workspaceId: string;
  pageId: string;
  onNavigate?: (targetType: PageLinkTargetType, targetId: string, projectId?: string | null) => void;
  className?: string;
}

export function PageBacklinksPanel({
  workspaceId,
  pageId,
  onNavigate,
  className,
}: PageBacklinksPanelProps) {
  const t = usePageExtT();

  const linksQuery = useQuery({
    queryKey: pageExtKeys.links(workspaceId, pageId),
    queryFn: () => fetchPageLinks(workspaceId, pageId),
    enabled: Boolean(workspaceId && pageId),
  });

  const backlinksQuery = useQuery({
    queryKey: pageExtKeys.backlinks(workspaceId, pageId),
    queryFn: () => fetchPageBacklinks(workspaceId, pageId),
    enabled: Boolean(workspaceId && pageId),
  });

  const outgoing = linksQuery.data ?? [];
  const backlinks = backlinksQuery.data ?? [];

  return (
    <section className={cn("flex flex-col gap-3", className)}>
      <div className="flex items-center gap-2">
        <Link2 className="h-3.5 w-3.5 text-icon-tertiary" />
        <h3 className="text-12 font-semibold text-primary">{t("links.title")}</h3>
      </div>

      {linksQuery.isLoading || backlinksQuery.isLoading ? (
        <div className="py-2">
          <Spinner size="xs" tone="muted" />
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5 rounded-lg border border-subtle bg-surface-1 p-2.5">
            <div className="flex items-center gap-1.5 text-11 font-medium text-tertiary">
              <ArrowRight className="h-3 w-3" />
              <span>{t("links.outgoing")}</span>
              <span className="ml-auto tabular-nums">{outgoing.length}</span>
            </div>
            {linksQuery.isError ? (
              <p role="alert" className="text-12 text-danger-primary">
                {t("errors.loadFailed")}
              </p>
            ) : outgoing.length === 0 ? (
              <p className="text-12 text-tertiary">{t("links.emptyOutgoing")}</p>
            ) : (
              outgoing.map((link) => (
                <button
                  key={link.id}
                  type="button"
                  disabled={!onNavigate}
                  onClick={() => onNavigate?.(link.target_type, link.target_id, link.project_id)}
                  className={cn(
                    "flex items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-12",
                    onNavigate && "hover:bg-layer-transparent-hover"
                  )}
                >
                  <span className="truncate text-primary">{link.target_title || link.target_id}</span>
                  <Badge variant="neutral" size="sm">
                    {link.target_type}
                  </Badge>
                </button>
              ))
            )}
          </div>

          <div className="flex flex-col gap-1.5 rounded-lg border border-subtle bg-surface-1 p-2.5">
            <div className="flex items-center gap-1.5 text-11 font-medium text-tertiary">
              <ArrowLeft className="h-3 w-3" />
              <span>{t("links.backlinks")}</span>
              <span className="ml-auto tabular-nums">{backlinks.length}</span>
            </div>
            {backlinksQuery.isError ? (
              <p role="alert" className="text-12 text-danger-primary">
                {t("errors.loadFailed")}
              </p>
            ) : backlinks.length === 0 ? (
              <p className="text-12 text-tertiary">{t("links.emptyBacklinks")}</p>
            ) : (
              backlinks.map((bl) => (
                <button
                  key={bl.link_id}
                  type="button"
                  disabled={!onNavigate}
                  onClick={() => onNavigate?.("page", bl.source_page_id, bl.project_id)}
                  className={cn(
                    "flex items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-12",
                    onNavigate && "hover:bg-layer-transparent-hover"
                  )}
                >
                  <span className="truncate text-primary">{bl.title}</span>
                </button>
              ))
            )}
          </div>
        </div>
      )}
    </section>
  );
}
