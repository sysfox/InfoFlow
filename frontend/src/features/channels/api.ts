import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type { Workspace } from "../../types/api";
import type {
  ChannelItem,
  ChannelMessage,
  CreateChannelPayload,
  ReactionSummary,
  UpdateChannelPayload,
} from "./types";

const channelsBase = (wsId: string) => `/api/v1/workspaces/${wsId}/channels`;
const commentReactionsBase = (wsId: string, projId: string, issueId: string, commentId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${issueId}/comments/${commentId}/reactions`;

export const channelKeys = {
  all: (wsId: string) => ["channels", wsId] as const,
  list: (wsId: string, includeArchived: boolean) =>
    ["channels", wsId, "list", includeArchived] as const,
  messages: (wsId: string, channelId: string, pinnedOnly: boolean, q = "") =>
    ["channels", wsId, channelId, "messages", pinnedOnly, q] as const,
  projects: (wsId: string) => ["channels", wsId, "projects"] as const,
  thread: (wsId: string, channelId: string, parentId: string) =>
    ["channels", wsId, channelId, "thread", parentId] as const,
  commentReactions: (wsId: string, projId: string, issueId: string, commentId: string) =>
    ["comment-reactions", wsId, projId, issueId, commentId] as const,
  members: (wsId: string) => ["channels", wsId, "members"] as const,
};

export interface ChannelWorkspaceMember {
  user_id?: string;
  id?: string;
  role?: string;
  user?: {
    id: string;
    name: string;
    email?: string;
    avatar_color?: string;
  };
  name?: string;
  email?: string;
  avatar_color?: string;
}

export function fetchWorkspaceMembers(wsId: string) {
  return api.getData<ChannelWorkspaceMember[]>(
    `/api/v1/workspaces/${encodeURIComponent(wsId)}/members`
  );
}

export interface ChannelProjectSummary {
  id: string;
  name: string;
  identifier?: string;
}

export function fetchWorkspaceProjects(wsId: string) {
  return api.getData<ChannelProjectSummary[]>(
    `/api/v1/workspaces/${encodeURIComponent(wsId)}/projects`
  );
}

export function createTaskFromMessage(
  wsId: string,
  projId: string,
  payload: { title: string; description: string }
) {
  return api.postData<{ id: string; identifier?: string }>(
    `/api/v1/workspaces/${encodeURIComponent(wsId)}/projects/${encodeURIComponent(projId)}/issues`,
    payload
  );
}

export interface UploadedChannelAttachment {
  id: string;
  filename: string;
  contentType: string;
  canonicalUrl: string;
}

export async function uploadChannelAttachment(
  wsId: string,
  file: File
): Promise<UploadedChannelAttachment> {
  const form = new FormData();
  form.append("file", file);
  const res = await api.upload<{
    id: string;
    filename?: string;
    content_type?: string;
  }>(`/api/v1/workspaces/${encodeURIComponent(wsId)}/attachments`, form);
  const canonicalUrl = `/api/v1/workspaces/${encodeURIComponent(wsId)}/attachments/${encodeURIComponent(res.id)}`;
  return {
    id: res.id,
    filename: res.filename || file.name || "attachment",
    contentType: res.content_type || file.type || "application/octet-stream",
    canonicalUrl,
  };
}

export function fetchWorkspace(wsId: string) {
  return api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`);
}

export function fetchChannels(wsId: string, includeArchived = false) {
  return api.getData<ChannelItem[]>(channelsBase(wsId), {
    include_archived: includeArchived || undefined,
  });
}

export function createChannel(wsId: string, payload: CreateChannelPayload) {
  return api.postData<ChannelItem>(channelsBase(wsId), payload);
}

export function createDirectMessage(wsId: string, targetUserId: string) {
  return api.postData<ChannelItem>(`${channelsBase(wsId)}/dm`, {
    target_user_id: targetUserId,
  });
}

export function updateChannel(wsId: string, channelId: string, payload: UpdateChannelPayload) {
  return api.patchData<ChannelItem>(`${channelsBase(wsId)}/${channelId}`, payload);
}

export function deleteChannel(wsId: string, channelId: string) {
  return api.delete<void>(`${channelsBase(wsId)}/${channelId}`);
}

export function fetchMessages(
  wsId: string,
  channelId: string,
  opts: { parentId?: string; pinnedOnly?: boolean; q?: string; limit?: number; offset?: number } = {}
) {
  const trimmedQ = opts.q?.trim();
  return api.getList<ChannelMessage>(`${channelsBase(wsId)}/${channelId}/messages`, {
    parent_id: opts.parentId,
    pinned: opts.pinnedOnly ? true : undefined,
    q: trimmedQ || undefined,
    limit: opts.limit ?? 100,
    offset: opts.offset ?? 0,
  });
}

export function createMessage(
  wsId: string,
  channelId: string,
  payload: { parent_id?: string | null; body: string }
) {
  return api.postData<ChannelMessage>(`${channelsBase(wsId)}/${channelId}/messages`, payload);
}

export function updateMessage(
  wsId: string,
  channelId: string,
  messageId: string,
  payload: { body: string }
) {
  return api.patchData<ChannelMessage>(
    `${channelsBase(wsId)}/${channelId}/messages/${messageId}`,
    payload
  );
}

export function deleteMessage(wsId: string, channelId: string, messageId: string) {
  return api.delete<void>(`${channelsBase(wsId)}/${channelId}/messages/${messageId}`);
}

export function setMessagePin(wsId: string, channelId: string, messageId: string, isPinned: boolean) {
  return api.postData<ChannelMessage>(
    `${channelsBase(wsId)}/${channelId}/messages/${messageId}/pin`,
    { is_pinned: isPinned }
  );
}

export function toggleMessageReaction(
  wsId: string,
  channelId: string,
  messageId: string,
  emoji: string
) {
  return api.postData<ReactionSummary[]>(
    `${channelsBase(wsId)}/${channelId}/messages/${messageId}/reactions`,
    { emoji }
  );
}

export function fetchCommentReactions(
  wsId: string,
  projId: string,
  issueId: string,
  commentId: string
) {
  return api.getData<ReactionSummary[]>(commentReactionsBase(wsId, projId, issueId, commentId));
}

export function addCommentReaction(
  wsId: string,
  projId: string,
  issueId: string,
  commentId: string,
  emoji: string
) {
  return api.postData<ReactionSummary[]>(commentReactionsBase(wsId, projId, issueId, commentId), {
    emoji,
  });
}

export function removeCommentReaction(
  wsId: string,
  projId: string,
  issueId: string,
  commentId: string,
  emoji: string
) {
  return api.delete<void>(
    `${commentReactionsBase(wsId, projId, issueId, commentId)}/${encodeURIComponent(emoji)}`
  );
}

export function useChannelsT() {
  return useTranslation("channels").t;
}
