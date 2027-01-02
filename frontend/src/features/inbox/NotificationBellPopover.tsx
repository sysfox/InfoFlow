import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Bell, CheckCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { formatRelativeTime } from "../../i18n/format";
import { stripMarkdownPreview } from "../../lib/plainText";
import { Avatar, Button, Spinner, cn } from "../../components/ui";
import {
  fetchInbox,
  inboxKeys,
  isSafeInternalUrl,
  localizeNotificationTitle,
  markAllNotificationsRead,
  updateNotification,
  useInboxT,
} from "./api";
import type { NotificationItem } from "./types";

export interface NotificationBellPopoverProps {
  workspaceId: string;
  className?: string;
}

export function NotificationBellPopover({ workspaceId, className }: NotificationBellPopoverProps) {
  const t = useInboxT();
  const { i18n } = useTranslation("inbox");
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);

  const inboxQuery = useQuery({
    queryKey: inboxKeys.list(workspaceId, { is_archived: false, limit: 15 }),
    queryFn: () => fetchInbox(workspaceId, { is_archived: false, limit: 15 }),
    enabled: Boolean(workspaceId),
    refetchInterval: 60_000,
  });

  const markReadMutation = useMutation({
    mutationFn: (item: NotificationItem) =>
      updateNotification(workspaceId, item.id, { is_read: true }),
    onSuccess: () => {
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: inboxKeys.all(workspaceId) });
    },
    onError: () => setActionError(t("errors.updateFailed")),
  });

  const readAllMutation = useMutation({
    mutationFn: () => markAllNotificationsRead(workspaceId),
    onSuccess: () => {
      setActionError(null);
      void queryClient.invalidateQueries({ queryKey: inboxKeys.all(workspaceId) });
    },
    onError: () => setActionError(t("errors.updateFailed")),
  });

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  const items = inboxQuery.data?.items ?? [];
  const unreadCount = inboxQuery.data?.unread_count ?? 0;

  const handleOpenItem = (item: NotificationItem) => {
    if (!item.is_read) {
      markReadMutation.mutate(item);
    }
    setOpen(false);
    if (isSafeInternalUrl(item.url)) {
      navigate(item.url);
    }
  };

  return (
    <div ref={containerRef} className={cn("relative inline-flex", className)}>
      <button
        type="button"
        onClick={() => {
          setActionError(null);
          setOpen((prev) => !prev);
        }}
        aria-label={t("bellAria")}
        aria-expanded={open}
        aria-haspopup="menu"
        className={cn(
          "relative inline-flex h-7 w-7 items-center justify-center rounded-md text-icon-secondary",
          "hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors",
          "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
          open && "bg-layer-transparent-active text-icon-primary"
        )}
      >
        <Bell className="h-4 w-4" />
        {unreadCount > 0 && (
          <span
            className="absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-danger-primary px-1 text-[10px] font-semibold text-on-color leading-none"
            aria-label={t("unreadCount", { count: unreadCount })}
          >
            {unreadCount > 99 ? "99+" : unreadCount}
          </span>
        )}
      </button>

      {open && (
        <div
          role="menu"
          className="absolute right-0 top-full z-50 mt-1.5 w-80 sm:w-96 rounded-xl border border-subtle bg-surface-1 shadow-overlay-200 overflow-hidden"
        >
          <div className="flex items-center justify-between gap-2 border-b border-subtle px-3 py-2.5">
            <div className="flex items-center gap-2 min-w-0">
              <span className="text-13 font-semibold text-primary truncate">{t("title")}</span>
              {unreadCount > 0 && (
                <span className="text-11 text-tertiary tabular-nums">
                  {t("unreadCount", { count: unreadCount })}
                </span>
              )}
            </div>
            {unreadCount > 0 && (
              <Button
                variant="ghost"
                size="xs"
                loading={readAllMutation.isPending}
                onClick={() => readAllMutation.mutate()}
              >
                <CheckCheck className="h-3.5 w-3.5" />
                <span>{t("markAllRead")}</span>
              </Button>
            )}
          </div>

          {actionError && (
            <div
              role="alert"
              className="border-b border-danger-subtle bg-danger-subtle px-3 py-1.5 text-11 text-danger-primary"
            >
              {actionError}
            </div>
          )}

          <div className="max-h-80 overflow-y-auto scrollbar-sm divide-y divide-subtle">
            {inboxQuery.isLoading ? (
              <div className="flex items-center justify-center py-8">
                <Spinner size="sm" tone="muted" />
              </div>
            ) : inboxQuery.isError ? (
              <div className="px-3 py-6 text-center text-12 text-danger-primary">
                {t("errors.loadFailed")}
              </div>
            ) : items.length === 0 ? (
              <div className="px-3 py-8 text-center text-12 text-tertiary">{t("empty.unread")}</div>
            ) : (
              items.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="menuitem"
                  onClick={() => handleOpenItem(item)}
                  className={cn(
                    "flex w-full items-start gap-2.5 px-3 py-2.5 text-left transition-colors hover:bg-layer-transparent-hover",
                    !item.is_read && "bg-accent-subtle/40"
                  )}
                >
                  <Avatar
                    size="sm"
                    name={item.actor?.name}
                    color={item.actor?.avatar_color}
                    src={item.actor?.avatar_url}
                    className="mt-0.5"
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span
                        className={cn(
                          "text-12 truncate",
                          item.is_read ? "font-normal text-secondary" : "font-semibold text-primary"
                        )}
                      >
                        {localizeNotificationTitle(item.title, i18n.language)}
                      </span>
                      <span className="text-10 text-tertiary shrink-0 tabular-nums">
                        {formatRelativeTime(item.created_at)}
                      </span>
                    </div>
                    {item.body && (
                      <p className="mt-0.5 text-11 text-tertiary line-clamp-2">
                        {stripMarkdownPreview(item.body)}
                      </p>
                    )}
                  </div>
                  {!item.is_read && (
                    <span
                      className="mt-1.5 h-2 w-2 rounded-full bg-accent-primary shrink-0"
                      aria-hidden="true"
                    />
                  )}
                </button>
              ))
            )}
          </div>

          <div className="border-t border-subtle bg-layer-1 px-3 py-2">
            <Button
              variant="ghost"
              size="xs"
              className="w-full justify-center"
              onClick={() => {
                setOpen(false);
                navigate(`/w/${workspaceId}/inbox`);
              }}
            >
              {t("viewAll")}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
