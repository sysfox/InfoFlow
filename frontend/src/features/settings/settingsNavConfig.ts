import type { ReactNode } from "react";
import { Activity, Archive, BarChart3, Database, ScrollText, type LucideIcon } from "lucide-react";

export type WorkspaceSettingsTab =
  | "general"
  | "members"
  | "invites"
  | "projects"
  | "profile"
  | "tokens"
  | "appearance"
  | "users"
  | "storage"
  | "ai";

export type ProjectSettingsTab =
  | "general"
  | "states"
  | "labels"
  | "members"
  | "alert-routes"
  | "custom-fields"
  | "git-links";

export const VALID_WORKSPACE_TABS: readonly WorkspaceSettingsTab[] = [
  "general",
  "members",
  "invites",
  "projects",
  "profile",
  "tokens",
  "appearance",
  "users",
  "storage",
  "ai",
];

export const ACCOUNT_TABS: readonly WorkspaceSettingsTab[] = [
  "profile",
  "tokens",
  "appearance",
];

export const SYSTEM_ONLY_WORKSPACE_TABS: readonly WorkspaceSettingsTab[] = [
  "users",
  "storage",
  "ai",
];

export const VALID_PROJECT_TABS: readonly ProjectSettingsTab[] = [
  "general",
  "states",
  "labels",
  "members",
  "alert-routes",
  "custom-fields",
  "git-links",
];

export function isValidWorkspaceTab(value: string | null | undefined): value is WorkspaceSettingsTab {
  return Boolean(value && VALID_WORKSPACE_TABS.includes(value as WorkspaceSettingsTab));
}

export function isValidProjectTab(value: string | null | undefined): value is ProjectSettingsTab {
  return Boolean(value && VALID_PROJECT_TABS.includes(value as ProjectSettingsTab));
}

export function buildWorkspaceSettingsPath(
  wsId: string,
  tab: WorkspaceSettingsTab,
  defaultTab: WorkspaceSettingsTab = "general"
): string {
  const base = `/w/${encodeURIComponent(wsId)}/settings`;
  return tab === defaultTab ? base : `${base}?tab=${encodeURIComponent(tab)}`;
}

export function buildProjectSettingsPath(
  wsId: string,
  projId: string,
  tab: ProjectSettingsTab = "general"
): string {
  const base = `/w/${encodeURIComponent(wsId)}/projects/${encodeURIComponent(projId)}/settings`;
  return tab === "general" ? base : `${base}?tab=${encodeURIComponent(tab)}`;
}

export interface SettingsNavEntry {
  id: string;
  label: string;
  icon: ReactNode;
  active?: boolean;
  /** External/route link target. When omitted, renders an in-page tab button invoking `onSelect`. */
  to?: string;
  onSelect?: () => void;
  badge?: ReactNode;
}

export interface SettingsNavGroup {
  id: string;
  label: string;
  /** Optional control rendered directly below the group label (e.g., project switcher). */
  headerSlot?: ReactNode;
  items: SettingsNavEntry[];
}

/**
 * Extension descriptor for future System Admin settings modules (e.g., System Logs,
 * Periodic Reports) to plug into the unified Settings shell's Instance group.
 */
export interface SystemSettingsExtension {
  id: string;
  labelKey: string;
  icon: LucideIcon;
  to: (wsId: string) => string;
  isActive?: (pathname: string, search: string) => boolean;
}

export const SYSTEM_SETTINGS_EXTENSIONS: readonly SystemSettingsExtension[] = [
  {
    id: "system-overview",
    labelKey: "common:nav.systemOverview",
    icon: Activity,
    to: (wsId) => `/w/${encodeURIComponent(wsId)}/admin/overview`,
    isActive: (pathname) => /\/admin\/overview(?:\/|$)/.test(pathname),
  },
  {
    id: "system-backups",
    labelKey: "common:nav.systemBackups",
    icon: Archive,
    to: (wsId) => `/w/${encodeURIComponent(wsId)}/admin/backups`,
    isActive: (pathname) => /\/admin\/backups(?:\/|$)/.test(pathname),
  },
  {
    id: "system-database",
    labelKey: "common:nav.systemDatabase",
    icon: Database,
    to: (wsId) => `/w/${encodeURIComponent(wsId)}/admin/database`,
    isActive: (pathname) => /\/admin\/database(?:\/|$)/.test(pathname),
  },
  {
    id: "system-logs",
    labelKey: "common:nav.systemLogs",
    icon: ScrollText,
    to: (wsId) => `/w/${encodeURIComponent(wsId)}/admin/logs`,
    isActive: (pathname) => /\/admin\/logs(?:\/|$)/.test(pathname),
  },
  {
    id: "system-reports",
    labelKey: "common:nav.systemReports",
    icon: BarChart3,
    to: (wsId) => `/w/${encodeURIComponent(wsId)}/admin/reports`,
    isActive: (pathname) => /\/admin\/reports(?:\/|$)/.test(pathname),
  },
];
