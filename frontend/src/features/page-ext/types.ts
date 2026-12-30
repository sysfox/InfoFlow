export type PageLinkTargetType =
  | "page"
  | "issue"
  | "cycle"
  | "module"
  | "node"
  | "printer"
  | "compute_job";

export interface PageAuthorSummary {
  id: string;
  name: string;
  avatar_color?: string;
  avatar_url?: string;
}

export interface PageLinkItem {
  id: string;
  workspace_id: string;
  source_page_id: string;
  target_type: PageLinkTargetType;
  target_id: string;
  target_title: string;
  target_sub?: string;
  project_id?: string | null;
  created_at: string;
}

export interface BacklinkItem {
  link_id: string;
  source_page_id: string;
  title: string;
  project_id: string | null;
  updated_at: string;
  created_at: string;
}

export interface PageComment {
  id: string;
  page_id: string;
  parent_id: string | null;
  author_id: string | null;
  author?: PageAuthorSummary | null;
  anchor_text: string;
  anchor_meta?: Record<string, unknown>;
  body: string;
  is_resolved: boolean;
  resolved_by: string | null;
  resolved_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface ReactionSummary {
  emoji: string;
  count: number;
  reacted_by_me: boolean;
  user_ids: string[];
}

export interface PageVersion {
  id: string;
  page_id: string;
  version_number: number;
  title: string;
  content?: string;
  edited_by: string | null;
  editor?: PageAuthorSummary | null;
  created_at: string;
}

export interface PageTemplate {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  description: string;
  category: string;
  icon: string;
  title_template: string;
  content_template: string;
  is_global: boolean;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface PageShare {
  id: string;
  workspace_id: string;
  page_id: string;
  permission: "view";
  is_enabled: boolean;
  expires_at: string | null;
  token?: string;
  share_url?: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface PublicSharedPage {
  title: string;
  content: string;
  updated_at: string;
}

export type PageExtTFn = (key: string, opts?: Record<string, unknown>) => string;
