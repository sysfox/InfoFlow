import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import { isSafeRelativePath } from "../../lib/safeUrl";
import type {
  InboxListResult,
  InboxQueryParams,
  NotificationItem,
  UpdateNotificationPayload,
} from "./types";

const inboxBase = (wsId: string) => `/api/v1/workspaces/${wsId}/inbox`;

export const inboxKeys = {
  all: (wsId: string) => ["inbox", wsId] as const,
  list: (wsId: string, params: InboxQueryParams) => ["inbox", wsId, "list", params] as const,
  unreadCount: (wsId: string) => ["inbox", wsId, "unread"] as const,
};

interface RawInboxResponse {
  data?: NotificationItem[] | { items?: NotificationItem[]; total?: number; unread_count?: number };
  meta?: { total?: number; unread_count?: number; limit?: number; offset?: number };
  unread_count?: number;
}

export async function fetchInbox(wsId: string, params: InboxQueryParams = {}): Promise<InboxListResult> {
  const res = await api.get<RawInboxResponse>(inboxBase(wsId), {
    unread: params.is_read === false ? true : undefined,
    archived: params.is_archived,
    snoozed: params.snoozed,
    kind: params.kind,
    limit: params.limit ?? 50,
    offset: params.offset ?? 0,
  });

  if (Array.isArray(res?.data)) {
    const items = res.data;
    const total = res.meta?.total ?? items.length;
    const unread =
      res.meta?.unread_count ??
      res.unread_count ??
      items.filter((n) => !n.is_read && !n.is_archived).length;
    return { items, total, unread_count: unread };
  }

  const nested = res?.data;
  const items = nested?.items ?? [];
  return {
    items,
    total: nested?.total ?? res?.meta?.total ?? items.length,
    unread_count:
      nested?.unread_count ??
      res?.meta?.unread_count ??
      res?.unread_count ??
      items.filter((n) => !n.is_read && !n.is_archived).length,
  };
}

export function updateNotification(
  wsId: string,
  notifId: string,
  payload: UpdateNotificationPayload
) {
  return api.patchData<NotificationItem>(`${inboxBase(wsId)}/${notifId}`, payload);
}

export function markAllNotificationsRead(wsId: string) {
  return api.post<void>(`${inboxBase(wsId)}/read-all`);
}

export function deleteNotification(wsId: string, notifId: string) {
  return api.delete<void>(`${inboxBase(wsId)}/${notifId}`);
}

export function isSafeInternalUrl(url?: string | null): boolean {
  return isSafeRelativePath(url);
}

const ZH_CN_NOTIFICATION_PREFIXES: ReadonlyArray<[string, string]> = [
  ["Assigned to ", "指派给你："],
  ["Comment on ", "评论了 "],
  ["Mentioned in ", "在以下内容中提及了你："],
  ["State changed on ", "状态已变更："],
];

export function localizeNotificationTitle(title: string, language?: string): string {
  if (!language || !language.toLowerCase().startsWith("zh")) {
    return title;
  }
  for (const [prefix, localized] of ZH_CN_NOTIFICATION_PREFIXES) {
    if (title.startsWith(prefix)) {
      return `${localized}${title.slice(prefix.length)}`;
    }
  }
  return title;
}

export function useInboxT() {
  return useTranslation("inbox").t;
}
