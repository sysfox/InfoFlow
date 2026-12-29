import type { ProjectRole, StateGroup, WorkspaceRole } from "../../types/api";
import type { BadgeVariant } from "../../components/ui";
import { formatDate, formatDateTime } from "../../i18n/format";

export { formatDate, formatDateTime };

export const AVATAR_COLOR_PALETTE = [
  "#3f76ff",
  "#6366f1",
  "#8b5cf6",
  "#ec4899",
  "#ef4444",
  "#f97316",
  "#eab308",
  "#10b981",
  "#14b8a6",
  "#06b6d4",
  "#0ea5e9",
] as const;

export const STATE_LABEL_COLOR_PALETTE = [
  "#64748b",
  "#94a3b8",
  "#3f76ff",
  "#6366f1",
  "#8b5cf6",
  "#ec4899",
  "#ef4444",
  "#f97316",
  "#f59e0b",
  "#eab308",
  "#10b981",
  "#14b8a6",
  "#06b6d4",
  "#0ea5e9",
] as const;

export const PROJECT_ICON_OPTIONS = [
  { key: "folder", labelKey: "settings:icons.folder" },
  { key: "rocket", labelKey: "settings:icons.rocket" },
  { key: "code", labelKey: "settings:icons.code" },
  { key: "layers", labelKey: "settings:icons.layers" },
  { key: "zap", labelKey: "settings:icons.zap" },
  { key: "shield", labelKey: "settings:icons.shield" },
  { key: "globe", labelKey: "settings:icons.globe" },
  { key: "database", labelKey: "settings:icons.database" },
  { key: "cpu", labelKey: "settings:icons.cpu" },
  { key: "target", labelKey: "settings:icons.target" },
  { key: "book", labelKey: "settings:icons.book" },
  { key: "compass", labelKey: "settings:icons.compass" },
] as const;

export type ProjectIconKey = (typeof PROJECT_ICON_OPTIONS)[number]["key"];

export const STATE_GROUP_ORDER: StateGroup[] = [
  "backlog",
  "unstarted",
  "started",
  "completed",
  "cancelled",
];

export const STATE_GROUP_META: Record<
  StateGroup,
  { labelKey: `common:stateGroups.${StateGroup}.label`; descriptionKey: `common:stateGroups.${StateGroup}.description`; defaultColor: string }
> = {
  backlog: {
    labelKey: "common:stateGroups.backlog.label",
    descriptionKey: "common:stateGroups.backlog.description",
    defaultColor: "#94a3b8",
  },
  unstarted: {
    labelKey: "common:stateGroups.unstarted.label",
    descriptionKey: "common:stateGroups.unstarted.description",
    defaultColor: "#64748b",
  },
  started: {
    labelKey: "common:stateGroups.started.label",
    descriptionKey: "common:stateGroups.started.description",
    defaultColor: "#f59e0b",
  },
  completed: {
    labelKey: "common:stateGroups.completed.label",
    descriptionKey: "common:stateGroups.completed.description",
    defaultColor: "#10b981",
  },
  cancelled: {
    labelKey: "common:stateGroups.cancelled.label",
    descriptionKey: "common:stateGroups.cancelled.description",
    defaultColor: "#ef4444",
  },
};

export const WORKSPACE_ROLE_META: Record<
  WorkspaceRole,
  { labelKey: `common:roles.workspace.${WorkspaceRole}.label`; descriptionKey: `common:roles.workspace.${WorkspaceRole}.description`; variant: BadgeVariant }
> = {
  owner: {
    labelKey: "common:roles.workspace.owner.label",
    descriptionKey: "common:roles.workspace.owner.description",
    variant: "accent",
  },
  admin: {
    labelKey: "common:roles.workspace.admin.label",
    descriptionKey: "common:roles.workspace.admin.description",
    variant: "info",
  },
  member: {
    labelKey: "common:roles.workspace.member.label",
    descriptionKey: "common:roles.workspace.member.description",
    variant: "neutral",
  },
  guest: {
    labelKey: "common:roles.workspace.guest.label",
    descriptionKey: "common:roles.workspace.guest.description",
    variant: "warning",
  },
};

export const PROJECT_ROLE_META: Record<
  ProjectRole,
  { labelKey: `common:roles.project.${ProjectRole}.label`; descriptionKey: `common:roles.project.${ProjectRole}.description`; variant: BadgeVariant }
> = {
  admin: {
    labelKey: "common:roles.project.admin.label",
    descriptionKey: "common:roles.project.admin.description",
    variant: "accent",
  },
  member: {
    labelKey: "common:roles.project.member.label",
    descriptionKey: "common:roles.project.member.description",
    variant: "neutral",
  },
  viewer: {
    labelKey: "common:roles.project.viewer.label",
    descriptionKey: "common:roles.project.viewer.description",
    variant: "warning",
  },
};

/** Exact backend payloads for workspace & project settings routes */

export interface WorkspaceMemberRow {
  user_id: string;
  email: string;
  name: string;
  avatar_color: string;
  role: WorkspaceRole;
  joined_at: string;
}

export interface WorkspaceInviteRow {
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
}

export interface CreateInviteResponse {
  token: string;
  invite: WorkspaceInviteRow;
}

export interface TokenRow {
  id: string;
  name: string;
  prefix: string;
  last_used_at: string | null;
  expires_at: string | null;
  created_at: string;
}

export interface CreateTokenResponse {
  token: string;
  item: TokenRow;
}

export interface ProjectAccess {
  workspace_role: WorkspaceRole;
  project_role: ProjectRole;
  is_private: boolean;
  can_read: boolean;
  can_write: boolean;
  can_admin: boolean;
  can_delete_project: boolean;
}

export interface ProjectDetailState {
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

export interface ProjectDetailLabel {
  id: string;
  project_id: string;
  name: string;
  color: string;
  created_at: string;
}

export interface ProjectDetail {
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
  created_at: string;
  updated_at: string;
  project_role?: ProjectRole;
  issue_count?: number;
  open_issue_count?: number;
  states: ProjectDetailState[];
  labels: ProjectDetailLabel[];
  access: ProjectAccess;
}

export interface ProjectMemberRow {
  project_id: string;
  user_id: string;
  email: string;
  name: string;
  avatar_color: string;
  role: ProjectRole;
  joined_at: string;
}

export function isExpired(value: string | null | undefined): boolean {
  if (!value) return false;
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return false;
  return d.getTime() < Date.now();
}

export function isValidHexColor(value: string): boolean {
  return /^#[0-9a-fA-F]{6}$/.test(value.trim());
}

export function copyToClipboard(text: string): Promise<void> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text);
  }
  return new Promise((resolve, reject) => {
    try {
      const textarea = document.createElement("textarea");
      textarea.value = text;
      textarea.style.position = "fixed";
      textarea.style.opacity = "0";
      document.body.appendChild(textarea);
      textarea.select();
      const ok = document.execCommand("copy");
      document.body.removeChild(textarea);
      if (ok) resolve();
      else reject(new Error("copy failed"));
    } catch (err) {
      reject(err);
    }
  });
}
