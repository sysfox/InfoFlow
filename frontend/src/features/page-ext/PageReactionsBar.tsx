import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { SmilePlus } from "lucide-react";
import { cn } from "../../components/ui";
import {
  addPageReaction,
  fetchPageReactions,
  pageExtKeys,
  removePageReaction,
  usePageExtT,
} from "./api";

const QUICK_EMOJIS = ["👍", "❤️", "🎉", "👀", "🚀", "✅"];

export interface PageReactionsBarProps {
  workspaceId: string;
  pageId: string;
  canWrite?: boolean;
  className?: string;
}

export function PageReactionsBar({
  workspaceId,
  pageId,
  canWrite = true,
  className,
}: PageReactionsBarProps) {
  const t = usePageExtT();
  const queryClient = useQueryClient();
  const [pickerOpen, setPickerOpen] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const reactionsQuery = useQuery({
    queryKey: pageExtKeys.reactions(workspaceId, pageId),
    queryFn: () => fetchPageReactions(workspaceId, pageId),
    enabled: Boolean(workspaceId && pageId),
  });

  const toggleMutation = useMutation({
    mutationFn: ({ emoji, reacted }: { emoji: string; reacted: boolean }) =>
      reacted
        ? removePageReaction(workspaceId, pageId, emoji)
        : addPageReaction(workspaceId, pageId, emoji),
    onSuccess: () => {
      setActionError(null);
      setPickerOpen(false);
      void queryClient.invalidateQueries({ queryKey: pageExtKeys.reactions(workspaceId, pageId) });
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const items = reactionsQuery.data ?? [];

  return (
    <div className={cn("relative flex flex-wrap items-center gap-1.5", className)}>
      {items.map((item) => (
        <button
          key={item.emoji}
          type="button"
          disabled={!canWrite || toggleMutation.isPending}
          onClick={() =>
            toggleMutation.mutate({ emoji: item.emoji, reacted: item.reacted_by_me })
          }
          className={cn(
            "inline-flex h-7 items-center gap-1.5 rounded-full border px-2.5 text-12 transition-colors",
            item.reacted_by_me
              ? "border-accent-subtle bg-accent-subtle text-accent-primary font-medium"
              : "border-subtle bg-surface-1 text-secondary hover:bg-layer-transparent-hover"
          )}
        >
          <span>{item.emoji}</span>
          <span className="tabular-nums text-11">{item.count}</span>
        </button>
      ))}

      {canWrite && (
        <div className="relative">
          <button
            type="button"
            aria-label={t("reactions.add")}
            onClick={() => setPickerOpen((v) => !v)}
            className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-subtle bg-surface-1 text-icon-tertiary hover:text-primary hover:bg-layer-transparent-hover"
          >
            <SmilePlus className="h-3.5 w-3.5" />
          </button>
          {pickerOpen && (
            <div className="absolute left-0 top-full z-20 mt-1 flex items-center gap-1 rounded-lg border border-subtle bg-surface-1 p-1 shadow-overlay-100">
              {QUICK_EMOJIS.map((emoji) => {
                const existing = items.find((i) => i.emoji === emoji);
                return (
                  <button
                    key={emoji}
                    type="button"
                    onClick={() =>
                      toggleMutation.mutate({
                        emoji,
                        reacted: Boolean(existing?.reacted_by_me),
                      })
                    }
                    className="flex h-7 w-7 items-center justify-center rounded-md text-14 hover:bg-layer-transparent-hover"
                  >
                    {emoji}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
      {(reactionsQuery.isError || actionError) && (
        <span role="alert" className="text-11 text-danger-primary">
          {actionError ?? t("errors.loadFailed")}
        </span>
      )}
    </div>
  );
}
