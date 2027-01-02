import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Check, MessageSquare, RotateCcw, Trash2 } from "lucide-react";
import { formatRelativeTime } from "../../i18n/format";
import { Avatar, Badge, Button, Input, Spinner, cn } from "../../components/ui";
import { authQueryKeys } from "../../hooks/useAuth";
import type { User, Workspace } from "../../types/api";
import {
  createPageComment,
  deletePageComment,
  fetchPageComments,
  pageExtKeys,
  resolvePageComment,
  usePageExtT,
} from "./api";
import type { PageComment } from "./types";

export interface PageCommentsPanelProps {
  workspaceId: string;
  pageId: string;
  canWrite?: boolean;
  canAdmin?: boolean;
  currentUserId?: string;
  defaultAnchorText?: string;
  className?: string;
}

export function PageCommentsPanel({
  workspaceId,
  pageId,
  canWrite = true,
  canAdmin,
  currentUserId,
  defaultAnchorText = "",
  className,
}: PageCommentsPanelProps) {
  const t = usePageExtT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const cachedUser = queryClient.getQueryData<User>(authQueryKeys.me);
  const cachedWorkspace = queryClient.getQueryData<Workspace>(["workspace", workspaceId]);
  const effectiveUserId = currentUserId ?? cachedUser?.id ?? null;
  const effectiveCanAdmin =
    canAdmin ?? (cachedWorkspace?.role === "owner" || cachedWorkspace?.role === "admin");

  const canDeleteComment = (comment: PageComment) =>
    canWrite &&
    (effectiveCanAdmin || (effectiveUserId !== null && comment.author_id === effectiveUserId));

  const [body, setBody] = useState("");
  const [replyTo, setReplyTo] = useState<string | null>(null);
  const [replyBody, setReplyBody] = useState("");
  const [showResolved, setShowResolved] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const commentsQuery = useQuery({
    queryKey: pageExtKeys.comments(workspaceId, pageId),
    queryFn: () => fetchPageComments(workspaceId, pageId),
    enabled: Boolean(workspaceId && pageId),
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: pageExtKeys.comments(workspaceId, pageId) });
  };

  const createMutation = useMutation({
    mutationFn: (payload: { parent_id?: string | null; anchor_text?: string; body: string }) =>
      createPageComment(workspaceId, pageId, payload),
    onSuccess: (_, vars) => {
      setActionError(null);
      if (vars.parent_id) {
        setReplyBody("");
        setReplyTo(null);
      } else {
        setBody("");
      }
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const resolveMutation = useMutation({
    mutationFn: ({ id, next }: { id: string; next: boolean }) =>
      resolvePageComment(workspaceId, pageId, id, next),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => deletePageComment(workspaceId, pageId, id),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const { roots, repliesByParent } = useMemo(() => {
    const all = commentsQuery.data ?? [];
    const map = new Map<string, PageComment[]>();
    const rootItems: PageComment[] = [];
    for (const c of all) {
      if (!c.parent_id) {
        rootItems.push(c);
      } else {
        const list = map.get(c.parent_id) ?? [];
        list.push(c);
        map.set(c.parent_id, list);
      }
    }
    return {
      roots: showResolved ? rootItems : rootItems.filter((c) => !c.is_resolved),
      repliesByParent: map,
    };
  }, [commentsQuery.data, showResolved]);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body.trim()) return;
    createMutation.mutate({ body: body.trim(), anchor_text: defaultAnchorText || undefined });
  };

  const handleReply = (e: FormEvent, parentId: string) => {
    e.preventDefault();
    if (!replyBody.trim()) return;
    createMutation.mutate({ parent_id: parentId, body: replyBody.trim() });
  };

  return (
    <section className={cn("flex flex-col gap-3", className)}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <MessageSquare className="h-3.5 w-3.5 text-icon-tertiary" />
          <h3 className="text-12 font-semibold text-primary">{t("comments.title")}</h3>
          <span className="text-11 text-tertiary tabular-nums">{roots.length}</span>
        </div>
        <label className="flex items-center gap-1.5 text-11 text-secondary cursor-pointer">
          <input
            type="checkbox"
            checked={showResolved}
            onChange={(e) => setShowResolved(e.target.checked)}
            className="rounded border-strong"
          />
          <span>{t("comments.showResolved")}</span>
        </label>
      </div>

      {actionError && (
        <p role="alert" className="text-12 text-danger-primary">
          {actionError}
        </p>
      )}

      {commentsQuery.isLoading ? (
        <div className="py-3">
          <Spinner size="xs" tone="muted" />
        </div>
      ) : commentsQuery.isError ? (
        <p role="alert" className="text-12 text-danger-primary">
          {t("errors.loadFailed")}
        </p>
      ) : roots.length === 0 ? (
        <p className="text-12 text-tertiary">{t("comments.empty")}</p>
      ) : (
        <div className="flex flex-col gap-2">
          {roots.map((comment) => {
            const replies = repliesByParent.get(comment.id) ?? [];
            return (
              <div
                key={comment.id}
                className={cn(
                  "rounded-lg border border-subtle bg-surface-1 p-3",
                  comment.is_resolved && "opacity-75"
                )}
              >
                {comment.anchor_text && (
                  <blockquote className="mb-2 border-l-2 border-accent-strong pl-2 text-11 text-tertiary line-clamp-2">
                    {comment.anchor_text}
                  </blockquote>
                )}

                <div className="flex items-start gap-2">
                  <Avatar
                    size="sm"
                    name={comment.author?.name}
                    color={comment.author?.avatar_color}
                    src={comment.author?.avatar_url}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-12 font-medium text-primary">
                        {comment.author?.name ?? tCommon("labels.unknown")}
                      </span>
                      <span className="text-10 text-tertiary tabular-nums">
                        {formatRelativeTime(comment.created_at)}
                      </span>
                      {comment.is_resolved && (
                        <Badge variant="success" size="sm">
                          {t("comments.resolved")}
                        </Badge>
                      )}
                    </div>
                    <p className="mt-1 whitespace-pre-wrap text-12 text-secondary">{comment.body}</p>
                  </div>
                </div>

                {canWrite && (
                  <div className="mt-2 flex items-center gap-1 pl-7">
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => setReplyTo((prev) => (prev === comment.id ? null : comment.id))}
                    >
                      {t("comments.reply")}
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() =>
                        resolveMutation.mutate({ id: comment.id, next: !comment.is_resolved })
                      }
                    >
                      {comment.is_resolved ? (
                        <>
                          <RotateCcw className="h-3 w-3" />
                          <span>{t("comments.reopen")}</span>
                        </>
                      ) : (
                        <>
                          <Check className="h-3 w-3" />
                          <span>{t("comments.resolve")}</span>
                        </>
                      )}
                    </Button>
                    {canDeleteComment(comment) && (
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-6 w-6 ml-auto"
                        aria-label={t("comments.delete")}
                        onClick={() => deleteMutation.mutate(comment.id)}
                      >
                        <Trash2 className="h-3 w-3 text-danger-primary" />
                      </Button>
                    )}
                  </div>
                )}

                {replies.length > 0 && (
                  <div className="mt-2 ml-7 flex flex-col gap-2 border-l border-subtle pl-3">
                    {replies.map((r) => (
                      <div key={r.id} className="flex items-start gap-2">
                        <Avatar
                          size="xs"
                          name={r.author?.name}
                          color={r.author?.avatar_color}
                          src={r.author?.avatar_url}
                        />
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2">
                            <span className="text-11 font-medium text-primary">
                              {r.author?.name ?? tCommon("labels.unknown")}
                            </span>
                            <span className="text-10 text-tertiary tabular-nums">
                              {formatRelativeTime(r.created_at)}
                            </span>
                          </div>
                          <p className="mt-0.5 whitespace-pre-wrap text-12 text-secondary">
                            {r.body}
                          </p>
                        </div>
                      </div>
                    ))}
                  </div>
                )}

                {replyTo === comment.id && canWrite && (
                  <form
                    onSubmit={(e) => handleReply(e, comment.id)}
                    className="mt-2 ml-7 flex items-center gap-1.5"
                  >
                    <div className="flex-1">
                      <Input
                        placeholder={t("comments.replyPlaceholder")}
                        value={replyBody}
                        onChange={(e) => setReplyBody(e.target.value)}
                      />
                    </div>
                    <Button
                      type="submit"
                      variant="secondary"
                      size="sm"
                      disabled={!replyBody.trim()}
                      loading={createMutation.isPending}
                    >
                      {t("comments.reply")}
                    </Button>
                  </form>
                )}
              </div>
            );
          })}
        </div>
      )}

      {canWrite && (
        <form onSubmit={handleSubmit} className="flex items-center gap-2">
          <div className="flex-1">
            <Input
              placeholder={t("comments.placeholder")}
              value={body}
              onChange={(e) => setBody(e.target.value)}
            />
          </div>
          <Button
            type="submit"
            variant="primary"
            size="sm"
            disabled={!body.trim()}
            loading={createMutation.isPending}
          >
            {tCommon("actions.add")}
          </Button>
        </form>
      )}
    </section>
  );
}
