import type { ProjectRole, StateGroup, WorkspaceRole } from "../../types/api";
import type { BadgeVariant } from "../../components/ui";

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
  { key: "folder", label: "文件夹" },
  { key: "rocket", label: "发布" },
  { key: "code", label: "代码" },
  { key: "layers", label: "架构" },
  { key: "zap", label: "敏捷" },
  { key: "shield", label: "安全" },
  { key: "globe", label: "全球" },
  { key: "database", label: "数据" },
  { key: "cpu", label: "算力" },
  { key: "target", label: "目标" },
  { key: "book", label: "文档" },
  { key: "compass", label: "探索" },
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
  { label: string; description: string; defaultColor: string }
> = {
  backlog: {
    label: "待规划 (Backlog)",
    description: "尚未排期的想法与需求池",
    defaultColor: "#94a3b8",
  },
  unstarted: {
    label: "未开始 (Unstarted)",
    description: "已确认待启动的任务",
    defaultColor: "#64748b",
  },
  started: {
    label: "进行中 (Started)",
    description: "正在开发或处理中的任务",
    defaultColor: "#f59e0b",
  },
  completed: {
    label: "已完成 (Completed)",
    description: "已交付并验收的任务",
    defaultColor: "#10b981",
  },
  cancelled: {
    label: "已取消 (Cancelled)",
    description: "不再继续或重复的任务",
    defaultColor: "#ef4444",
  },
};

export const WORKSPACE_ROLE_META: Record<
  WorkspaceRole,
  { label: string; description: string; variant: BadgeVariant }
> = {
  owner: {
    label: "Owner",
    description: "拥有工作区完全控制权，包括删除工作区与管理所有成员",
    variant: "accent",
  },
  admin: {
    label: "Admin",
    description: "可编辑工作区设置、管理成员/邀请与所有项目",
    variant: "info",
  },
  member: {
    label: "Member",
    description: "可访问公开项目、创建新项目并参与协作",
    variant: "neutral",
  },
  guest: {
    label: "Guest",
    description: "仅可只读访问被显式邀请加入的项目",
    variant: "warning",
  },
};

export const PROJECT_ROLE_META: Record<
  ProjectRole,
  { label: string; description: string; variant: BadgeVariant }
> = {
  admin: {
    label: "Admin",
    description: "可管理项目设置、状态流、标签与项目成员",
    variant: "accent",
  },
  member: {
    label: "Member",
    description: "可创建与编辑工作项、迭代、模块和文档",
    variant: "neutral",
  },
  viewer: {
    label: "Viewer",
    description: "仅可查看项目内容，无法修改",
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

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatDate(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleDateString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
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
