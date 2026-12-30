import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { FileText } from "lucide-react";
import { formatDateTime } from "../../i18n/format";
import { Badge, EmptyState, Spinner } from "../../components/ui";
import { fetchPublicSharedPage, pageExtKeys, usePageExtT } from "./api";

export function PublicPageView() {
  const { token } = useParams<{ token: string }>();
  const t = usePageExtT();

  const pageQuery = useQuery({
    queryKey: pageExtKeys.publicShare(token ?? ""),
    queryFn: () => fetchPublicSharedPage(token!),
    enabled: Boolean(token),
    retry: false,
  });

  if (!token) return null;

  return (
    <div className="min-h-[100dvh] bg-canvas px-4 py-10">
      <div className="mx-auto w-full max-w-3xl rounded-2xl border border-subtle bg-surface-1 p-6 sm:p-8 shadow-overlay-100">
        {pageQuery.isLoading ? (
          <div className="flex justify-center py-14">
            <Spinner size="md" tone="muted" />
          </div>
        ) : pageQuery.isError || !pageQuery.data ? (
          <EmptyState icon={<FileText className="h-5 w-5" />} title={t("shares.publicUnavailable")} />
        ) : (
          <article className="flex flex-col gap-4">
            <header className="flex flex-wrap items-center justify-between gap-2 border-b border-subtle pb-4">
              <h1 className="text-20 font-semibold text-primary">{pageQuery.data.title}</h1>
              <div className="flex items-center gap-2">
                <Badge variant="neutral" size="sm">
                  {t("shares.publicReadOnly")}
                </Badge>
                <span className="text-11 text-tertiary tabular-nums">
                  {formatDateTime(pageQuery.data.updated_at)}
                </span>
              </div>
            </header>
            <div className="whitespace-pre-wrap font-mono text-13 leading-relaxed text-primary">
              {pageQuery.data.content}
            </div>
          </article>
        )}
      </div>
    </div>
  );
}
