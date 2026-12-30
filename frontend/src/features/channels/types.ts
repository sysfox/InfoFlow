export interface ChannelUserSummary {
  id: string;
  name: string;
  email: string;
  avatar_color: string;
}

export interface ChannelItem {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  slug: string;
  description: string;
  is_private: boolean;
  is_archived: boolean;
  created_by: string | null;
  message_count: number;
  created_at: string;
  updated_at: string;
}

export interface ReactionSummary {
  emoji: string;
  count: number;
  user_ids: string[];
  reacted_by_me: boolean;
}

export interface ChannelMessage {
  id: string;
  channel_id: string;
  parent_id: string | null;
  author_id: string | null;
  author?: ChannelUserSummary | null;
  body: string;
  attachments?: unknown[];
  is_pinned: boolean;
  edited_at: string | null;
  reply_count: number;
  reactions: ReactionSummary[];
  created_at: string;
  updated_at: string;
}

export interface CreateChannelPayload {
  project_id?: string | null;
  name: string;
  slug?: string;
  description?: string;
  is_private?: boolean;
}

export interface UpdateChannelPayload {
  name?: string;
  slug?: string;
  description?: string;
  is_private?: boolean;
  is_archived?: boolean;
}

export type ChannelsTFn = (key: string, options?: Record<string, unknown>) => string;
