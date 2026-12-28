export interface ApiErrorPayload {
  code: string;
  message: string;
  details?: Record<string, unknown>;
}

export interface DataResponse<T> {
  data: T;
}

export interface ListMeta {
  total: number;
  limit: number;
  offset: number;
}

export interface ListResponse<T> {
  data: T[];
  meta: ListMeta;
}

export interface SystemStatus {
  name: string;
  initialized: boolean;
  registration_open: boolean;
  ui_embedded: boolean;
}

export interface User {
  id: string;
  email: string;
  name: string;
  avatar_color: string;
  is_active: boolean;
  created_at: string;
  updated_at: string;
}

export interface AuthResponse {
  user: User;
  token?: string;
  workspace?: Workspace;
}

export type WorkspaceRole = "owner" | "admin" | "member" | "guest";
export type ProjectRole = "admin" | "member" | "viewer";
export type StateGroup = "backlog" | "unstarted" | "started" | "completed" | "cancelled";
export type IssuePriority = "urgent" | "high" | "medium" | "low" | "none";
export type CycleStatus = "upcoming" | "active" | "completed";
export type ModuleStatus = "planned" | "in_progress" | "paused" | "completed" | "cancelled";

export interface Workspace {
  id: string;
  name: string;
  slug: string;
  description: string;
  owner_id: string;
  role?: WorkspaceRole;
  created_at: string;
  updated_at: string;
}

export interface WorkspaceMember {
  workspace_id: string;
  user_id: string;
  role: WorkspaceRole;
  joined_at: string;
  user?: User;
  email?: string;
  name?: string;
  avatar_color?: string;
}

export interface WorkspaceInvite {
  id: string;
  workspace_id: string;
  email: string | null;
  role: Exclude<WorkspaceRole, "owner">;
  project_ids: string[];
  max_uses: number | null;
  use_count: number;
  invited_by: string;
  expires_at: string;
  created_at: string;
  token?: string;
  invite_url?: string;
}

export interface InvitePreview {
  id: string;
  workspace_id: string;
  workspace_name: string;
  workspace_slug: string;
  email: string | null;
  role: Exclude<WorkspaceRole, "owner">;
  project_ids: string[];
  expires_at: string;
  invited_by_name?: string;
}

export interface APIToken {
  id: string;
  user_id: string;
  name: string;
  prefix: string;
  last_used_at: string | null;
  expires_at: string | null;
  created_at: string;
  token?: string;
}

export interface Project {
  id: string;
  workspace_id: string;
  name: string;
  identifier: string;
  description: string;
  icon: string;
  is_private: boolean;
  is_archived: boolean;
  issue_counter: number;
  created_by: string;
  role?: ProjectRole;
  created_at: string;
  updated_at: string;
}

export interface ProjectMember {
  project_id: string;
  user_id: string;
  role: ProjectRole;
  joined_at: string;
  user?: User;
  email?: string;
  name?: string;
  avatar_color?: string;
}

export interface State {
  id: string;
  project_id: string;
  name: string;
  color: string;
  state_group: StateGroup;
  position: string;
  is_default: boolean;
  created_at: string;
  updated_at: string;
}

export interface Label {
  id: string;
  project_id: string;
  name: string;
  color: string;
  created_at: string;
}

export interface Issue {
  id: string;
  workspace_id: string;
  project_id: string;
  sequence_id: number;
  identifier: string;
  title: string;
  description: string;
  state_id: string;
  priority: IssuePriority;
  assignee_id: string | null;
  reporter_id: string;
  parent_id: string | null;
  position: string;
  start_date: string | null;
  due_date: string | null;
  estimate: number | null;
  label_ids?: string[];
  labels?: Label[];
  assignee?: User | null;
  reporter?: User | null;
  state?: State;
  cycle_ids?: string[];
  module_ids?: string[];
  created_at: string;
  updated_at: string;
}

export interface IssueComment {
  id: string;
  issue_id: string;
  author_id: string;
  body: string;
  author?: User;
  created_at: string;
  updated_at: string;
}

export interface IssueActivity {
  id: string;
  issue_id: string;
  actor_id: string | null;
  action: string;
  field: string;
  old_value: unknown;
  new_value: unknown;
  actor?: User | null;
  created_at: string;
}

export interface Cycle {
  id: string;
  project_id: string;
  name: string;
  description: string;
  start_date: string | null;
  end_date: string | null;
  status: CycleStatus;
  created_by: string;
  total_issues?: number;
  completed_issues?: number;
  created_at: string;
  updated_at: string;
}

export interface Module {
  id: string;
  project_id: string;
  name: string;
  description: string;
  status: ModuleStatus;
  lead_id: string | null;
  lead?: User | null;
  start_date: string | null;
  target_date: string | null;
  created_by: string;
  total_issues?: number;
  completed_issues?: number;
  created_at: string;
  updated_at: string;
}

export interface Page {
  id: string;
  workspace_id: string;
  project_id: string | null;
  parent_id: string | null;
  title: string;
  content: string;
  is_locked: boolean;
  author_id: string;
  updated_by: string;
  created_at: string;
  updated_at: string;
}

export interface Attachment {
  id: string;
  workspace_id: string;
  project_id: string | null;
  issue_id: string | null;
  page_id: string | null;
  filename: string;
  content_type: string;
  size_bytes: number;
  storage_key?: string;
  uploaded_by: string;
  created_at: string;
  url?: string;
}

export interface SignedAttachmentURL {
  url: string;
  expires_at?: string;
}

export interface SearchResult {
  issues: Issue[];
  pages: Page[];
}

export interface RealtimeEvent {
  event_id: string;
  type: string;
  workspace_id: string;
  project_id?: string;
  entity_id?: string;
  ts: string;
}

export interface InfoFlowRuntimeConfig {
  apiBaseUrl?: string;
  authMode?: "cookie" | "bearer";
}

declare global {
  interface Window {
    __INFOFLOW_CONFIG__?: InfoFlowRuntimeConfig;
  }
}
