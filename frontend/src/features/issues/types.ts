import type {
  Attachment,
  Cycle,
  Issue,
  IssueActivity,
  IssueComment,
  IssuePriority,
  Label,
  Module,
  Project,
  ProjectRole,
  State,
  StateGroup,
  User,
  WorkspaceMember,
  WorkspaceRole,
} from "../../types/api";

export type IssueViewMode = "board" | "list" | "table" | "timeline" | "calendar" | "gallery";

export interface ProjectAccessSummary {
  workspace_role: WorkspaceRole;
  project_role: ProjectRole;
  is_private: boolean;
  can_read: boolean;
  can_write: boolean;
  can_admin: boolean;
  can_delete_project: boolean;
}

export interface ProjectDetailResponse extends Project {
  project_role?: ProjectRole;
  issue_count?: number;
  open_issue_count?: number;
  states: State[];
  labels: Label[];
  access: ProjectAccessSummary;
}

export interface IssueUserSummary {
  id: string;
  name: string;
  email: string;
  avatar_color: string;
  avatar_url?: string;
}

export interface IssueStateSummary {
  id: string;
  name: string;
  color: string;
  state_group: StateGroup;
}

export interface IssueLabelSummary {
  id: string;
  name: string;
  color: string;
}

export interface IssueItem extends Omit<Issue, "labels" | "assignee" | "state" | "cycle_ids" | "module_ids"> {
  state?: IssueStateSummary;
  assignee?: IssueUserSummary | User | null;
  labels?: IssueLabelSummary[];
  comment_count?: number;
  sub_issue_count?: number;
  cycle_ids?: string[];
  module_ids?: string[];
}

export interface SubIssueSummary {
  id: string;
  sequence_id: number;
  identifier: string;
  title: string;
  priority: IssuePriority;
  state_id: string;
  state: IssueStateSummary;
  assignee?: IssueUserSummary | null;
  position: string;
}

export interface AttachmentSummary {
  id: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  uploaded_by: string;
  created_at: string;
}

export interface IssueDetailResponse extends IssueItem {
  sub_issues?: SubIssueSummary[];
  attachments?: AttachmentSummary[];
}

export interface IssueCommentItem extends Omit<IssueComment, "author"> {
  author?: IssueUserSummary | User;
}

export interface IssueActivityItem extends Omit<IssueActivity, "actor"> {
  actor?: IssueUserSummary | User | null;
}

export interface CreateIssuePayload {
  title: string;
  description?: string;
  state_id?: string | null;
  priority?: IssuePriority;
  assignee_id?: string | null;
  parent_id?: string | null;
  start_date?: string | null;
  due_date?: string | null;
  estimate?: number | null;
  label_ids?: string[];
  cycle_id?: string | null;
  module_id?: string | null;
}

export interface UpdateIssuePayload {
  title?: string;
  description?: string;
  state_id?: string;
  priority?: IssuePriority;
  assignee_id?: string | null;
  parent_id?: string | null;
  start_date?: string | null;
  due_date?: string | null;
  estimate?: number | null;
  label_ids?: string[];
}

/**
 * Kanban move request semantics (matching backend `issue.MoveIssueRequest`):
 * - `after_issue_id`: issue immediately ABOVE (preceding in sort order)
 * - `before_issue_id`: issue immediately BELOW (following in sort order)
 */
export interface MoveIssuePayload {
  state_id: string;
  after_issue_id?: string | null;
  before_issue_id?: string | null;
}

export interface MoveIssueResult {
  id: string;
  state_id: string;
  position: string;
}

export interface SignedAttachmentResponse {
  url: string;
  exp?: number;
  expires_at?: string;
}

export interface IssueFilters {
  q?: string;
  state_id?: string;
  priority?: IssuePriority | "";
  assignee_id?: string;
  label_id?: string;
  cycle_id?: string;
  module_id?: string;
}

export interface NormalizedMember {
  user_id: string;
  name: string;
  email: string;
  avatar_color: string;
  avatar_url?: string;
  role: WorkspaceRole;
}

export type { Attachment, Cycle, IssuePriority, Label, Module, State, StateGroup, User, WorkspaceMember };

/**
 * Query keys strictly aligned with `frontend/src/hooks/useRealtime.ts`
 * so SSE events automatically invalidate the right caches.
 */
export const issueQueryKeys = {
  project: (wsId: string, projId: string) => ["project", wsId, projId] as const,
  states: (wsId: string, projId: string) => ["states", wsId, projId] as const,
  labels: (wsId: string, projId: string) => ["labels", wsId, projId] as const,
  workspaceMembers: (wsId: string) => ["workspace-members", wsId] as const,
  cycles: (wsId: string, projId: string) => ["cycles", wsId, projId] as const,
  modules: (wsId: string, projId: string) => ["modules", wsId, projId] as const,
  issuesRoot: (wsId: string, projId: string) => ["issues", wsId, projId] as const,
  issuesList: (wsId: string, projId: string, filters: IssueFilters) =>
    ["issues", wsId, projId, filters] as const,
  issueDetail: (wsId: string, issueId: string) => ["issue", wsId, issueId] as const,
  issueComments: (wsId: string, issueId: string) => ["issue-comments", wsId, issueId] as const,
  issueActivities: (wsId: string, issueId: string) => ["issue-activities", wsId, issueId] as const,
};
