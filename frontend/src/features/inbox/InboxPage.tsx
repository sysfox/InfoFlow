import { useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ArchiveRestore,
  Bell,
  Check,
  CheckCheck,
  Clock,
  Inbox,
  Mail,
  Trash2,
} from "lucide-react";
import { formatRelativeTime } from "../../i18n/format";
import { stripMarkdownPreview } from "../../lib/plainText";
import { Avatar, Badge, Button, EmptyState, SkeletonRow, cn } from "../../components/ui";
import {
  deleteNotification,
  fetchInbox,
  inboxKeys,
  isSafeInternalUrl,
  localizeNotificationTitle,
  markAllNotificationsRead,
  updateNotification,
  useInboxT,
} from "./api";
import type { InboxQueryParams, InboxTab, NotificationItem, NotificationKind } from "./types";

const TABS: InboxTab[] = ["unread", "all", "snoozed", "archived"];

const KIND_OPTIONS: ("all" | NotificationKind)[] = [
  "all",
  "mention",
  "assigned",
  "comment",
  "reply",
  "state_changed",
  "intake_new",
  "intake_updated",
  "watcher",
  "system",
];

function computeSnoozeIso(preset: "1h" | "tomorrow" | "week"): string {
  const now = new Date();
  if (preset === "1h") {
    return new Date(now.getTime() + 60 * 60 * 1000).toISOString();
  }
  if (preset === "tomorrow") {
    const next = new Date(now);
    next.setDate(next.getDate() + 1);
    next.setHours(9, 0, 0, 0);
    return next.toISOString();
  }
  const next = new Date(now);
  next.setDate(next.getDate() + 7);
  next.setHours(9, 0, 0, 0);
  return next.toISOString();
}

export function InboxPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const t = useInboxT();
  const { t: tCommon, i18n } = useTranslation("common");

  const [tab, setTab] = useState<InboxTab>("unread");
  const [kindFilter, setKindFilter] = useState<"all" | NotificationKind>("all");
  const [snoozeOpenId, setSnoozeOpenId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const queryParams = useMemo<InboxQueryParams>(() => {
    const params: InboxQueryParams = { limit: 100 };
    if (tab === "unread") {
      params.is_read = false;
      params.is_archived = false;
    } else if (tab === "all") {
      params.is_archived = false;
    } else if (tab === "snoozed") {
      params.snoozed = true;
    } else if (tab === "archived") {
      params.is_archived = true;
    }
    if (kindFilter !== "all") {
      params.kind = kindFilter;
    }
    return params;
  }, [tab, kindFilter]);

  const inboxQuery = useQuery({
    queryKey: inboxKeys.list(wsId ?? "", queryParams),
    queryFn: () => fetchInbox(wsId!, queryParams),
    enabled: Boolean(wsId),
  });

  const invalidate = () => {
    if (!wsId) return;
    void queryClient.invalidateQueries({ queryKey: inboxKeys.all(wsId) });
  };

  const updateMutation = useMutation({
    mutationFn: ({ id, payload }: { id: string; payload: Parameters<typeof updateNotification>[2] }) =>
      updateNotification(wsId!, id, payload),
    onSuccess: () => {
      setActionError(null);
      setSnoozeOpenId(null);
      invalidate();
    },
    onError: () => setActionError(t("errors.updateFailed")),
  });

  const readAllMutation = useMutation({
    mutationFn: () => markAllNotificationsRead(wsId!),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: () => setActionError(t("errors.updateFailed")),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => deleteNotification(wsId!, id),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: () => setActionError(t("errors.updateFailed")),
  });

  const items = inboxQuery.data?.items ?? [];
  const unreadCount = inboxQuery.data?.unread_count ?? 0;

  const handleRowClick = (item: NotificationItem) => {
    if (!item.is_read) {
      updateMutation.mutate({ id: item.id, payload: { is_read: true } });
    }
    if (isSafeInternalUrl(item.url)) {
      navigate(item.url);
    }
  };

  if (!wsId) return null;

  return (
    <div className="mx-auto flex h-full w-full max-w-5xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <Inbox className="h-5 w-5 text-icon-secondary" />
          <h1 className="text-18 font-semibold text-primary">{t("title")}</h1>
          {unreadCount > 0 && (
            <Badge variant="accent" size="sm">
              {t("unreadCount", { count: unreadCount })}
            </Badge>
          )}
        </div>
        <Button
          variant="secondary"
          size="sm"
          disabled={unreadCount === 0}
          loading={readAllMutation.isPending}
          onClick={() => readAllMutation.mutate()}
        >
          <CheckCheck className="h-3.5 w-3.5" />
          <span>{t("markAllRead")}</span>
        </Button>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-subtle pb-2.5">
        <div className="flex items-center gap-1" role="tablist">
          {TABS.map((key) => {
            const active = tab === key;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={cn(
                  "rounded-md px-2.5 py-1 text-12 font-medium transition-colors",
                  active
                    ? "bg-accent-subtle text-accent-primary"
                    : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
                )}
              >
                {t(`filters.${key}`)}
              </button>
            );
          })}
        </div>

        <select
          value={kindFilter}
          onChange={(e) => setKindFilter(e.target.value as "all" | NotificationKind)}
          aria-label={t("kinds.all")}
          className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          {KIND_OPTIONS.map((k) => (
            <option key={k} value={k}>
              {t(`kinds.${k}`)}
            </option>
          ))}
        </select>
      </div>

      {actionError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
          {actionError}
        </div>
      )}

      {inboxQuery.isLoading ? (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          <SkeletonRow />
          <SkeletonRow />
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : inboxQuery.isError ? (
        <EmptyState
          icon={<Bell className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void inboxQuery.refetch()}>
              {tCommon("actions.retry")}
            </Button>
          }
        />
      ) : items.length === 0 ? (
        <EmptyState
          icon={<Inbox className="h-5 w-5" />}
          title={t(`empty.${tab}`)}
        />
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          {items.map((item) => {
            const isSnoozed = Boolean(item.snoozed_until && new Date(item.snoozed_until).getTime() > Date.now());
            return (
              <div
                key={item.id}
                className={cn(
                  "group relative flex items-start gap-3 px-4 py-3 transition-colors hover:bg-layer-transparent-hover",
                  !item.is_read && "bg-accent-subtle/30"
                )}
              >
                <div className="mt-1.5 flex w-2 shrink-0 justify-center">
                  {!item.is_read && (
                    <span className="h-2 w-2 rounded-full bg-accent-primary" aria-hidden="true" />
                  )}
                </div>

                <Avatar
                  size="md"
                  name={item.actor?.name}
                  color={item.actor?.avatar_color}
                  src={item.actor?.avatar_url}
                  className="mt-0.5"
                />

                <button
                  type="button"
                  onClick={() => handleRowClick(item)}
                  className="min-w-0 flex-1 text-left"
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={cn(
                        "text-13 truncate",
                        item.is_read ? "font-medium text-secondary" : "font-semibold text-primary"
                      )}
                    >
                      {localizeNotificationTitle(item.title, i18n.language)}
                    </span>
                    <Badge variant="neutral" size="sm">
                      {t(`kinds.${item.kind}`)}
                    </Badge>
                    <span className="ml-auto text-11 text-tertiary tabular-nums">
                      {formatRelativeTime(item.created_at)}
                    </span>
                  </div>
                  {item.body && (
                    <p className="mt-1 text-12 text-secondary line-clamp-2">
                      {stripMarkdownPreview(item.body)}
                    </p>
                  )}
                </button>

                <div className="relative flex shrink-0 items-center gap-0.5">
                  <Button
                    variant="ghost"
                    size="icon"
                    title={item.is_read ? t("markUnread") : t("markRead")}
                    aria-label={item.is_read ? t("markUnread") : t("markRead")}
                    onClick={() =>
                      updateMutation.mutate({ id: item.id, payload: { is_read: !item.is_read } })
                    }
                  >
                    {item.is_read ? <Mail className="h-3.5 w-3.5" /> : <Check className="h-3.5 w-3.5" />}
                  </Button>

                  {isSnoozed ? (
                    <Button
                      variant="ghost"
                      size="icon"
                      title={t("unsnooze")}
                      aria-label={t("unsnooze")}
                      onClick={() =>
                        updateMutation.mutate({ id: item.id, payload: { snoozed_until: null } })
                      }
                    >
                      <Clock className="h-3.5 w-3.5 text-warning-primary" />
                    </Button>
                  ) : (
                    <div className="relative">
                      <Button
                        variant="ghost"
                        size="icon"
                        title={t("snooze")}
                        aria-label={t("snooze")}
                        onClick={() =>
                          setSnoozeOpenId((prev) => (prev === item.id ? null : item.id))
                        }
                      >
                        <Clock className="h-3.5 w-3.5" />
                      </Button>
                      {snoozeOpenId === item.id && (
                        <div className="absolute right-0 top-full z-20 mt-1 w-36 rounded-lg border border-subtle bg-surface-1 p-1 shadow-overlay-100">
                          {(
                            [
                              ["1h", "snooze1h"],
                              ["tomorrow", "snoozeTomorrow"],
                              ["week", "snoozeNextWeek"],
                            ] as const
                          ).map(([preset, labelKey]) => (
                            <button
                              key={preset}
                              type="button"
                              onClick={() =>
                                updateMutation.mutate({
                                  id: item.id,
                                  payload: { snoozed_until: computeSnoozeIso(preset) },
                                })
                              }
                              className="flex w-full items-center rounded-md px-2 py-1.5 text-left text-12 text-primary hover:bg-layer-transparent-hover"
                            >
                              {t(labelKey)}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  )}

                  <Button
                    variant="ghost"
                    size="icon"
                    title={item.is_archived ? t("unarchive") : t("archive")}
                    aria-label={item.is_archived ? t("unarchive") : t("archive")}
                    onClick={() =>
                      updateMutation.mutate({
                        id: item.id,
                        payload: { is_archived: !item.is_archived },
                      })
                    }
                  >
                    {item.is_archived ? (
                      <ArchiveRestore className="h-3.5 w-3.5" />
                    ) : (
                      <Archive className="h-3.5 w-3.5" />
                    )}
                  </Button>

                  <Button
                    variant="ghost"
                    size="icon"
                    title={tCommon("actions.delete")}
                    aria-label={tCommon("actions.delete")}
                    onClick={() => deleteMutation.mutate(item.id)}
                    className="text-tertiary opacity-40 transition-all hover:text-danger-primary hover:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 focus-visible:opacity-100"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
