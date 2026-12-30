import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  BacklinkItem,
  PageComment,
  PageExtTFn,
  PageLinkItem,
  PageLinkTargetType,
  PageShare,
  PageTemplate,
  PageVersion,
  PublicSharedPage,
  ReactionSummary,
} from "./types";

const pageBase = (wsId: string, pageId: string) =>
  `/api/v1/workspaces/${wsId}/pages/${pageId}`;

export const pageExtKeys = {
  links: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "links"] as const,
  backlinks: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "backlinks"] as const,
  entityBacklinks: (wsId: string, targetType: string, targetId: string) =>
    ["page-ext", wsId, "entity-backlinks", targetType, targetId] as const,
  comments: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "comments"] as const,
  reactions: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "reactions"] as const,
  versions: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "versions"] as const,
  version: (wsId: string, pageId: string, versionId: string) =>
    ["page-ext", wsId, pageId, "version", versionId] as const,
  templates: (wsId: string) => ["page-ext", wsId, "templates"] as const,
  shares: (wsId: string, pageId: string) => ["page-ext", wsId, pageId, "shares"] as const,
  publicShare: (token: string) => ["page-ext", "public-share", token] as const,
};

export function fetchPageLinks(wsId: string, pageId: string) {
  return api.getData<PageLinkItem[]>(`${pageBase(wsId, pageId)}/links`);
}

export function putPageLinks(
  wsId: string,
  pageId: string,
  links: { target_type: PageLinkTargetType; target_id: string }[]
) {
  return api.put<{ data: PageLinkItem[] }>(`${pageBase(wsId, pageId)}/links`, { links }).then((r) => r.data);
}

export function fetchPageBacklinks(wsId: string, pageId: string) {
  return api.getData<BacklinkItem[]>(`${pageBase(wsId, pageId)}/backlinks`);
}

export function fetchEntityBacklinks(wsId: string, targetType: PageLinkTargetType, targetId: string) {
  return api.getData<BacklinkItem[]>(
    `/api/v1/workspaces/${wsId}/entities/${encodeURIComponent(targetType)}/${encodeURIComponent(targetId)}/backlinks`
  );
}

export function fetchPageComments(wsId: string, pageId: string) {
  return api.getData<PageComment[]>(`${pageBase(wsId, pageId)}/comments`);
}

export function createPageComment(
  wsId: string,
  pageId: string,
  payload: { parent_id?: string | null; anchor_text?: string; body: string }
) {
  return api.postData<PageComment>(`${pageBase(wsId, pageId)}/comments`, payload);
}

export function updatePageComment(
  wsId: string,
  pageId: string,
  commentId: string,
  payload: { body?: string; anchor_text?: string }
) {
  return api.patchData<PageComment>(`${pageBase(wsId, pageId)}/comments/${commentId}`, payload);
}

export function deletePageComment(wsId: string, pageId: string, commentId: string) {
  return api.delete<void>(`${pageBase(wsId, pageId)}/comments/${commentId}`);
}

export function resolvePageComment(
  wsId: string,
  pageId: string,
  commentId: string,
  isResolved?: boolean
) {
  return api.postData<PageComment>(`${pageBase(wsId, pageId)}/comments/${commentId}/resolve`, {
    is_resolved: isResolved,
  });
}

export function fetchPageReactions(wsId: string, pageId: string) {
  return api.getData<ReactionSummary[]>(`${pageBase(wsId, pageId)}/reactions`);
}

export function addPageReaction(wsId: string, pageId: string, emoji: string) {
  return api.post<unknown>(`${pageBase(wsId, pageId)}/reactions`, { emoji });
}

export function removePageReaction(wsId: string, pageId: string, emoji: string) {
  return api.delete<void>(`${pageBase(wsId, pageId)}/reactions`, { emoji });
}

export function fetchPageVersions(wsId: string, pageId: string) {
  return api.getData<PageVersion[]>(`${pageBase(wsId, pageId)}/versions`);
}

export function fetchPageVersionDetail(wsId: string, pageId: string, versionId: string) {
  return api.getData<PageVersion>(`${pageBase(wsId, pageId)}/versions/${versionId}`);
}

export function createPageVersion(wsId: string, pageId: string) {
  return api.postData<PageVersion>(`${pageBase(wsId, pageId)}/versions`, {});
}

export function restorePageVersion(wsId: string, pageId: string, versionId: string) {
  return api.postData<unknown>(`${pageBase(wsId, pageId)}/versions/${versionId}/restore`, {});
}

export function fetchPageTemplates(wsId: string) {
  return api.getData<PageTemplate[]>(`/api/v1/workspaces/${wsId}/page-templates`);
}

export function createPageTemplate(
  wsId: string,
  payload: {
    name: string;
    description?: string;
    category?: string;
    title_template?: string;
    content_template?: string;
    project_id?: string | null;
  }
) {
  return api.postData<PageTemplate>(`/api/v1/workspaces/${wsId}/page-templates`, payload);
}

export function deletePageTemplate(wsId: string, templateId: string) {
  return api.delete<void>(`/api/v1/workspaces/${wsId}/page-templates/${templateId}`);
}

export function instantiatePageTemplate(
  wsId: string,
  templateId: string,
  payload: { title?: string; project_id?: string | null; parent_id?: string | null }
) {
  return api.postData<{ id: string; title: string; content: string }>(
    `/api/v1/workspaces/${wsId}/page-templates/${templateId}/instantiate`,
    payload
  );
}

export function fetchPageShares(wsId: string, pageId: string) {
  return api.getData<PageShare[]>(`${pageBase(wsId, pageId)}/shares`);
}

export function createPageShare(
  wsId: string,
  pageId: string,
  payload: { expires_at?: string | null } = {}
) {
  return api.postData<PageShare>(`${pageBase(wsId, pageId)}/shares`, payload);
}

export function deletePageShare(wsId: string, pageId: string, shareId: string) {
  return api.delete<void>(`${pageBase(wsId, pageId)}/shares/${shareId}`);
}

export function fetchPublicSharedPage(token: string) {
  return api.getData<PublicSharedPage>(`/api/v1/public/pages/${encodeURIComponent(token)}`);
}

export function buildShareUrl(share: PageShare): string | null {
  if (share.share_url) return share.share_url;
  if (!share.token) return null;
  if (typeof window === "undefined") return `/public/pages/${share.token}`;
  return `${window.location.origin}/public/pages/${share.token}`;
}

export function usePageExtT(): PageExtTFn {
  const { t } = useTranslation("pageExt" as never);
  return t as unknown as PageExtTFn;
}
