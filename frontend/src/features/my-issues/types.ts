import type { IssuePriority, StateGroup } from "../../types/api";

export type MyIssuesScope = "assigned" | "created" | "subscribed" | "all";

export type SavedViewType = "board" | "list" | "table" | "timeline" | "calendar" | "gallery";

export interface MyIssueStateSummary {
  id: string;
  name: string;
  color: string;
  state_group: StateGroup;
}

export interface MyIssueItem {
  id: string;
  workspace_id: string;
  project_id: string;
  project_name?: string;
  project_identifier?: string;
  sequence_id?: number;
  identifier: string;
  title: string;
  priority: IssuePriority;
  state_id: string;
  state?: MyIssueStateSummary | null;
  assignee_id: string | null;
  due_date: string | null;
  created_at: string;
  updated_at: string;
}

export interface MyIssuesQueryParams {
  scope: MyIssuesScope;
  state_group?: StateGroup;
  priority?: IssuePriority;
  project_id?: string;
  due_before?: string;
  search?: string;
  limit?: number;
  offset?: number;
}

export interface SavedView {
  id: string;
  workspace_id: string;
  project_id: string | null;
  owner_id: string;
  name: string;
  description: string;
  view_type: SavedViewType;
  filters: Record<string, unknown>;
  sort: Record<string, unknown>;
  display: Record<string, unknown>;
  is_shared: boolean;
  is_favorite: boolean;
  created_at: string;
  updated_at: string;
}

export interface CreateSavedViewPayload {
  name: string;
  description?: string;
  view_type?: SavedViewType;
  filters?: Record<string, unknown>;
  sort?: Record<string, unknown>;
  display?: Record<string, unknown>;
  is_shared?: boolean;
}

export interface UpdateSavedViewPayload {
  name?: string;
  description?: string;
  view_type?: SavedViewType;
  filters?: Record<string, unknown>;
  sort?: Record<string, unknown>;
  display?: Record<string, unknown>;
  is_shared?: boolean;
}

export type MyIssuesTFn = (key: string, opts?: Record<string, unknown>) => string;
