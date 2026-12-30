export type NotificationKind =
  | "mention"
  | "assigned"
  | "comment"
  | "reply"
  | "state_changed"
  | "intake_new"
  | "intake_updated"
  | "watcher"
  | "system";

export type NotificationEntityType =
  | "issue"
  | "page"
  | "cycle"
  | "module"
  | "intake"
  | "channel"
  | "checkin";

export interface NotificationActor {
  id: string;
  name: string;
  email?: string;
  avatar_color?: string;
  avatar_url?: string;
}

export interface NotificationItem {
  id: string;
  workspace_id: string;
  project_id: string | null;
  user_id: string;
  actor_id: string | null;
  actor?: NotificationActor | null;
  kind: NotificationKind;
  entity_type: NotificationEntityType | null;
  entity_id: string | null;
  title: string;
  body: string;
  url: string;
  payload?: Record<string, unknown>;
  is_read: boolean;
  read_at: string | null;
  is_archived: boolean;
  snoozed_until: string | null;
  created_at: string;
}

export type InboxTab = "all" | "unread" | "snoozed" | "archived";

export interface InboxQueryParams {
  is_read?: boolean;
  is_archived?: boolean;
  snoozed?: boolean;
  kind?: NotificationKind;
  limit?: number;
  offset?: number;
}

export interface InboxListResult {
  items: NotificationItem[];
  total: number;
  unread_count: number;
}

export interface UpdateNotificationPayload {
  is_read?: boolean;
  is_archived?: boolean;
  snoozed_until?: string | null;
}

export type InboxTFn = (key: string, opts?: Record<string, unknown>) => string;
