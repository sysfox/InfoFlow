import { useMemo, type ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowUpRight,
  BellRing,
  CircleDot,
  Cpu,
  FolderKanban,
  GitBranch,
  HardDrive,
  Link2,
  Package,
  Palette,
  Printer,
  Server,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Tag,
  UserCog,
  Users,
  Workflow,
  Key,
} from "lucide-react";
import type { Project, WorkspaceRole } from "../../types/api";
import { cn, Select } from "../../components/ui";
import {
  buildProjectSettingsPath,
  buildWorkspaceSettingsPath,
  SYSTEM_SETTINGS_EXTENSIONS,
  type ProjectSettingsTab,
  type SettingsNavEntry,
  type SettingsNavGroup,
  type WorkspaceSettingsTab,
} from "./settingsNavConfig";

export interface UnifiedSettingsShellProps {
  wsId: string;
  role?: WorkspaceRole;
  isSystemAdmin: boolean;
  title: string;
  headerBadge?: ReactNode;
  /** Active workspace tab when rendering WorkspaceSettingsPage. */
  activeWorkspaceTab?: WorkspaceSettingsTab;
  onSelectWorkspaceTab?: (tab: WorkspaceSettingsTab) => void;
  /** Active project context when rendering ProjectSettingsPage. */
  activeProject?: {
    id: string;
    name: string;
    tab: ProjectSettingsTab;
    onSelectTab: (tab: ProjectSettingsTab) => void;
  };
  projects?: Project[];
  children: ReactNode;
}

export function UnifiedSettingsShell({
  wsId,
  role,
  isSystemAdmin,
  title,
  headerBadge,
  activeWorkspaceTab,
  onSelectWorkspaceTab,
  activeProject,
  projects = [],
  children,
}: UnifiedSettingsShellProps) {
  const { t } = useTranslation(["settings", "common"]);
  const { t: tAi } = useTranslation("aiAssist");
  const { t: tAlertRoutes } = useTranslation("alertRoutes");
  const { t: tCustomFields } = useTranslation("customFields");
  const { t: tGitLinks } = useTranslation("gitLinks");
  const navigate = useNavigate();
  const location = useLocation();

  const isManager = role === "owner" || role === "admin";
  const isGuest = role === "guest";
  const defaultWsTab: WorkspaceSettingsTab = isGuest ? "profile" : "general";

  const groups: SettingsNavGroup[] = useMemo(() => {
    const result: SettingsNavGroup[] = [];

    const makeWsTabItem = (
      id: WorkspaceSettingsTab,
      label: string,
      icon: ReactNode
    ): SettingsNavEntry => {
      const isActive = !activeProject && activeWorkspaceTab === id;
      if (onSelectWorkspaceTab) {
        return {
          id: `ws-${id}`,
          label,
          icon,
          active: isActive,
          onSelect: () => onSelectWorkspaceTab(id),
        };
      }
      return {
        id: `ws-${id}`,
        label,
        icon,
        active: isActive,
        to: buildWorkspaceSettingsPath(wsId, id, defaultWsTab),
      };
    };

    // 1. Workspace group
    const workspaceItems: SettingsNavEntry[] = [
      makeWsTabItem(
        "general",
        t("settings:workspace.tabs.general"),
        <Settings className="h-4 w-4" />
      ),
      makeWsTabItem(
        "members",
        t("settings:workspace.tabs.members"),
        <Users className="h-4 w-4" />
      ),
    ];
    if (isManager) {
      workspaceItems.push(
        makeWsTabItem(
          "invites",
          t("settings:workspace.tabs.invites"),
          <Link2 className="h-4 w-4" />
        )
      );
    }
    if (!isGuest) {
      workspaceItems.push(
        makeWsTabItem(
          "projects",
          t("settings:workspace.tabs.projects"),
          <FolderKanban className="h-4 w-4" />
        )
      );
      workspaceItems.push({
        id: "ops-automations",
        label: t("settings:workspace.tabs.automations"),
        icon: <Workflow className="h-4 w-4" />,
        to: `/w/${encodeURIComponent(wsId)}/automations`,
      });
    }
    result.push({
      id: "workspace",
      label: t("settings:workspace.groups.workspace"),
      items: workspaceItems,
    });

    // 2. Active Project group (inside ProjectSettingsPage)
    if (activeProject) {
      const switcher =
        projects.length > 1 ? (
          <div className="px-1.5 pb-1.5">
            <Select
              aria-label={t("settings:project.switchProject")}
              value={activeProject.id}
              onChange={(e) => {
                const nextProjId = e.target.value;
                if (nextProjId && nextProjId !== activeProject.id) {
                  navigate(buildProjectSettingsPath(wsId, nextProjId, activeProject.tab));
                }
              }}
              className="h-8 text-12"
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          </div>
        ) : undefined;

      result.push({
        id: "project",
        label: t("settings:project.group"),
        headerSlot: switcher,
        items: [
          {
            id: "proj-general",
            label: t("settings:project.tabs.general"),
            icon: <Settings className="h-4 w-4" />,
            active: activeProject.tab === "general",
            onSelect: () => activeProject.onSelectTab("general"),
          },
          {
            id: "proj-states",
            label: t("settings:project.tabs.states"),
            icon: <CircleDot className="h-4 w-4" />,
            active: activeProject.tab === "states",
            onSelect: () => activeProject.onSelectTab("states"),
          },
          {
            id: "proj-labels",
            label: t("settings:project.tabs.labels"),
            icon: <Tag className="h-4 w-4" />,
            active: activeProject.tab === "labels",
            onSelect: () => activeProject.onSelectTab("labels"),
          },
          {
            id: "proj-members",
            label: t("settings:project.tabs.members"),
            icon: <Users className="h-4 w-4" />,
            active: activeProject.tab === "members",
            onSelect: () => activeProject.onSelectTab("members"),
          },
          {
            id: "proj-alert-routes",
            label: tAlertRoutes("title"),
            icon: <BellRing className="h-4 w-4" />,
            active: activeProject.tab === "alert-routes",
            onSelect: () => activeProject.onSelectTab("alert-routes"),
          },
          {
            id: "proj-custom-fields",
            label: tCustomFields("title"),
            icon: <SlidersHorizontal className="h-4 w-4" />,
            active: activeProject.tab === "custom-fields",
            onSelect: () => activeProject.onSelectTab("custom-fields"),
          },
          {
            id: "proj-git-links",
            label: tGitLinks("title"),
            icon: <GitBranch className="h-4 w-4" />,
            active: activeProject.tab === "git-links",
            onSelect: () => activeProject.onSelectTab("git-links"),
          },
        ],
      });
    }

    // 3. Account group
    result.push({
      id: "account",
      label: t("settings:workspace.groups.account"),
      items: [
        makeWsTabItem(
          "profile",
          t("settings:workspace.tabs.profile"),
          <UserCog className="h-4 w-4" />
        ),
        makeWsTabItem(
          "tokens",
          t("settings:workspace.tabs.tokens"),
          <Key className="h-4 w-4" />
        ),
        makeWsTabItem(
          "appearance",
          t("settings:workspace.tabs.appearance"),
          <Palette className="h-4 w-4" />
        ),
      ],
    });

    // 4. Operations / Infrastructure group (owners, admins, or system admins)
    if (isManager || isSystemAdmin) {
      const encodedWs = encodeURIComponent(wsId);
      result.push({
        id: "operations",
        label: t("settings:workspace.groups.operations"),
        items: [
          {
            id: "ops-nodes",
            label: t("settings:workspace.tabs.nodes"),
            icon: <Server className="h-4 w-4" />,
            to: `/w/${encodedWs}/nodes`,
          },
          {
            id: "ops-releases",
            label: t("settings:workspace.tabs.releases"),
            icon: <Package className="h-4 w-4" />,
            to: `/w/${encodedWs}/nodes?tab=releases`,
          },
          {
            id: "ops-printers",
            label: t("settings:workspace.tabs.printers"),
            icon: <Printer className="h-4 w-4" />,
            to: `/w/${encodedWs}/printers`,
          },
          {
            id: "ops-compute",
            label: t("settings:workspace.tabs.compute"),
            icon: <Cpu className="h-4 w-4" />,
            to: `/w/${encodedWs}/compute`,
          },
        ],
      });
    }

    // 5. System / Instance Admin group (is_system_admin only)
    if (isSystemAdmin) {
      const instanceItems: SettingsNavEntry[] = [
        makeWsTabItem(
          "users",
          t("settings:workspace.tabs.users"),
          <ShieldCheck className="h-4 w-4" />
        ),
        makeWsTabItem(
          "storage",
          t("settings:workspace.tabs.storage"),
          <HardDrive className="h-4 w-4" />
        ),
        makeWsTabItem("ai", tAi("settingsTitle"), <Sparkles className="h-4 w-4" />),
      ];
      for (const ext of SYSTEM_SETTINGS_EXTENSIONS) {
        const Icon = ext.icon;
        instanceItems.push({
          id: `ext-${ext.id}`,
          label: t(ext.labelKey as never),
          icon: <Icon className="h-4 w-4" />,
          to: ext.to(wsId),
          active: ext.isActive?.(location.pathname, location.search) ?? false,
        });
      }
      result.push({
        id: "instance",
        label: t("settings:workspace.groups.instance"),
        items: instanceItems,
      });
    }

    return result;
  }, [
    wsId,
    defaultWsTab,
    isManager,
    isGuest,
    isSystemAdmin,
    activeWorkspaceTab,
    onSelectWorkspaceTab,
    activeProject,
    projects,
    navigate,
    location.pathname,
    location.search,
    t,
    tAi,
    tAlertRoutes,
    tCustomFields,
    tGitLinks,
  ]);

  const flatItems = useMemo(() => groups.flatMap((g) => g.items), [groups]);
  const contentKey = activeProject
    ? `project-${activeProject.id}-${activeProject.tab}`
    : `ws-${activeWorkspaceTab ?? "default"}`;

  const renderDesktopItem = (item: SettingsNavEntry) => {
    const className = cn(
      "flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-13 transition-colors",
      item.active
        ? "bg-accent-subtle font-medium text-accent-primary"
        : "text-secondary hover:bg-layer-transparent-hover hover:text-primary"
    );

    if (item.to && !item.onSelect) {
      return (
        <Link
          key={item.id}
          to={item.to}
          aria-current={item.active ? "page" : undefined}
          className={className}
        >
          <span className="shrink-0">{item.icon}</span>
          <span className="min-w-0 flex-1 truncate">{item.label}</span>
          {item.badge}
          <ArrowUpRight className="h-3 w-3 shrink-0 text-tertiary opacity-70" aria-hidden="true" />
        </Link>
      );
    }

    return (
      <button
        key={item.id}
        type="button"
        onClick={item.onSelect}
        aria-current={item.active ? "page" : undefined}
        className={className}
      >
        <span className="shrink-0">{item.icon}</span>
        <span className="min-w-0 flex-1 truncate">{item.label}</span>
        {item.badge}
      </button>
    );
  };

  const renderMobileItem = (item: SettingsNavEntry) => {
    const className = cn(
      "inline-flex shrink-0 items-center gap-1.5 rounded-md px-3 py-2.5 sm:py-2 text-12 transition-colors whitespace-nowrap",
      item.active
        ? "bg-accent-subtle font-medium text-accent-primary"
        : "text-secondary hover:bg-layer-transparent-hover hover:text-primary"
    );

    if (item.to && !item.onSelect) {
      return (
        <Link key={item.id} to={item.to} className={className}>
          <span className="shrink-0">{item.icon}</span>
          <span>{item.label}</span>
          <ArrowUpRight className="h-3 w-3 shrink-0 opacity-70" aria-hidden="true" />
        </Link>
      );
    }

    return (
      <button
        key={item.id}
        type="button"
        role="tab"
        aria-selected={Boolean(item.active)}
        onClick={item.onSelect}
        className={className}
      >
        <span className="shrink-0">{item.icon}</span>
        <span>{item.label}</span>
      </button>
    );
  };

  return (
    <div className="mx-auto w-full max-w-6xl px-4 py-6 sm:px-6 lg:px-8 lg:py-8">
      <div className="mb-6 flex flex-wrap items-start justify-between gap-3 border-b border-subtle pb-5">
        <div className="flex flex-wrap items-center gap-2.5 min-w-0">
          <h1 className="text-20 font-semibold tracking-tight text-primary">{title}</h1>
          {headerBadge}
        </div>
      </div>

      <div className="flex flex-col gap-6 lg:flex-row lg:items-start lg:gap-8">
        <aside className="hidden w-60 shrink-0 lg:block" aria-label={t("settings:layout.navAriaLabel")}>
          <nav className="sticky top-6 space-y-5">
            {groups.map((group) => (
              <div key={group.id} className="space-y-1">
                <p className="px-2.5 pb-1 text-11 font-medium uppercase tracking-wider text-tertiary">
                  {group.label}
                </p>
                {group.headerSlot}
                {group.items.map(renderDesktopItem)}
              </div>
            ))}
          </nav>
        </aside>

        <div
          className="if-scroll-fade-x -mx-4 flex gap-1 overflow-x-auto border-b border-subtle pl-4 pr-8 pb-2 scrollbar-none lg:hidden"
          role="tablist"
          aria-label={t("settings:layout.navAriaLabel")}
        >
          {flatItems.map(renderMobileItem)}
        </div>

        <div key={contentKey} className="if-tab-enter min-w-0 flex-1 space-y-6">
          {children}
        </div>
      </div>
    </div>
  );
}
