import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { SmilePlus } from "lucide-react";
import { cn } from "../../components/ui";
import {
  addCommentReaction,
  channelKeys,
  fetchCommentReactions,
  removeCommentReaction,
  useChannelsT,
} from "./api";

const QUICK_EMOJIS = ["👍", "❤️", "🎉", "👀", "🚀", "😄"];

export interface CommentReactionsBarProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  commentId: string;
  readOnly?: boolean;
  className?: string;
}

export function CommentReactionsBar({
  workspaceId,
  projectId,
  issueId,
  commentId,
  readOnly = false,
  className,
}: CommentReactionsBarProps) {
  const t = useChannelsT();
  const queryClient = useQueryClient();
  const [pickerOpen, setPickerOpen] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const key = channelKeys.commentReactions(workspaceId, projectId, issueId, commentId);
  const { data: reactions = [], isError } = useQuery({
    queryKey: key,
    queryFn: () => fetchCommentReactions(workspaceId, projectId, issueId, commentId),
    enabled: Boolean(workspaceId && projectId && issueId && commentId),
  });

  const toggleMutation = useMutation({
    mutationFn: async ({ emoji, reacted }: { emoji: string; reacted: boolean }) => {
      if (reacted) {
        await removeCommentReaction(workspaceId, projectId, issueId, commentId, emoji);
      } else {
        await addCommentReaction(workspaceId, projectId, issueId, commentId, emoji);
      }
    },
    onSuccess: () => {
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setActionError(t("errors.saveFailed")),
  });

  return (
    <div className={cn("relative flex flex-wrap items-center gap-1", className)}>
      {reactions.map((r) => (
        <button
          key={r.emoji}
          type="button"
          disabled={readOnly || toggleMutation.isPending}
          onClick={() => toggleMutation.mutate({ emoji: r.emoji, reacted: r.reacted_by_me })}
          className={cn(
            "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-11 transition-colors",
            r.reacted_by_me
              ? "border-accent-primary bg-accent-subtle text-accent-primary"
              : "border-subtle bg-layer-1 text-secondary hover:bg-layer-2"
          )}
        >
          <span>{r.emoji}</span>
          <span>{r.count}</span>
        </button>
      ))}
      {!readOnly && (
        <div className="relative">
          <button
            type="button"
            aria-label={t("addReaction")}
            onClick={() => setPickerOpen((v) => !v)}
            className="inline-flex h-5 w-5 items-center justify-center rounded-full border border-subtle bg-layer-1 text-tertiary hover:bg-layer-2 hover:text-primary"
          >
            <SmilePlus className="h-3 w-3" />
          </button>
          {pickerOpen && (
            <div className="absolute left-0 top-full mt-1 z-30 flex items-center gap-0.5 rounded-lg border border-subtle bg-surface-1 p-1 shadow-md">
              {QUICK_EMOJIS.map((emoji) => {
                const existing = reactions.find((r) => r.emoji === emoji);
                return (
                  <button
                    key={emoji}
                    type="button"
                    aria-label={emoji}
                    onClick={() => {
                      toggleMutation.mutate({
                        emoji,
                        reacted: Boolean(existing?.reacted_by_me),
                      });
                      setPickerOpen(false);
                    }}
                    className="rounded px-1.5 py-0.5 text-13 hover:bg-layer-2"
                  >
                    {emoji}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
      {(isError || actionError) && (
        <span role="alert" className="text-11 text-danger-primary">
          {actionError ?? t("errors.loadFailed")}
        </span>
      )}
    </div>
  );
}
