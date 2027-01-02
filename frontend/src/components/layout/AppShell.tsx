import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  BarChart3,
  CalendarClock,
  Check,
  CheckSquare,
  ChevronRight,
  ChevronsUpDown,
  CircleDot,
  Contrast,
  Cpu,
  FileText,
  FolderKanban,
  Home,
  Inbox,
  Key,
  Layers,
  LayoutGrid,
  LogOut,
  Menu,
  MessageSquare,
  Monitor,
  Moon,
  Palette,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Printer,
  Scissors,
  ScrollText,
  Search,
  Server,
  Settings,
  Sun,
  Target,
  UserCog,
  Users,
  X,
  Zap,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { useRealtime } from "../../hooks/useRealtime";
import { useTheme, type ThemePreference } from "../../hooks/useTheme";
import { useLanguage } from "../../i18n/useLanguage";
import type { ManagedNode, Project, RealtimeEvent, Workspace } from "../../types/api";
import type { ManagedPrinter } from "../../features/printers/types";
import { computeApi } from "../../features/compute/api";
import type { JobDTO } from "../../features/compute/types";
import { fetchInbox, inboxKeys, NotificationBellPopover } from "../../features/inbox";
import { Avatar, Button, cn, Input, Modal, ProjectLogo, RouteProgressBar } from "../ui";
import {
  PROJECT_IDENTIFIER_MAX_RUNES,
  suggestProjectIdentifier,
  validateProjectIdentifier,
} from "../../lib/projectIdentifier";

const SIDEBAR_KEY = "infoflow-sidebar-collapsed";

export interface AppShellProps {
  onOpenCommandPalette?: () => void;
  children?: ReactNode;
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable;
}

export function AppShell({ onOpenCommandPalette, children }: AppShellProps) {
  const { t } = useTranslation(["common", "settings"]);
  const { wsId, projId, nodeId, printerId } = useParams<{
    wsId: string;
    projId?: string;
    nodeId?: string;
    printerId?: string;
  }>();
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user, logout } = useAuth();
  const { theme, setTheme } = useTheme();
  const { resolvedLanguage, setLanguage } = useLanguage();
  const [computeToasts, setComputeToasts] = useState<
    Array<{ id: string; workspaceId: string; jobId: string; name?: string; status?: string; closing?: boolean }>
  >([]);
  const toastTimersRef = useRef<Record<string, number>>({});
  const toastExitTimersRef = useRef<Record<string, number>>({});

  const dismissComputeToast = (id: string) => {
    const timer = toastTimersRef.current[id];
    if (timer !== undefined) {
      window.clearTimeout(timer);
      delete toastTimersRef.current[id];
    }
    if (toastExitTimersRef.current[id] !== undefined) return;
    setComputeToasts((prev) =>
      prev.map((item) => (item.id === id ? { ...item, closing: true } : item))
    );
    const reduced =
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    toastExitTimersRef.current[id] = window.setTimeout(() => {
      delete toastExitTimersRef.current[id];
      setComputeToasts((prev) => prev.filter((item) => item.id !== id));
    }, reduced ? 80 : 190);
  };

  useEffect(() => {
    return () => {
      for (const timer of Object.values(toastTimersRef.current)) {
        window.clearTimeout(timer);
      }
      toastTimersRef.current = {};
      for (const timer of Object.values(toastExitTimersRef.current)) {
        window.clearTimeout(timer);
      }
      toastExitTimersRef.current = {};
    };
  }, []);

  const handleComputeJobFinished = (ev: RealtimeEvent) => {
    if (!ev.entity_id || !ev.workspace_id) return;
    const toastId = ev.event_id || `${ev.entity_id}-${Date.now()}`;
    const jobId = ev.entity_id;
    const targetWsId = ev.workspace_id;

    setComputeToasts((prev) => {
      const filtered = prev.filter((item) => item.jobId !== jobId);
      return [{ id: toastId, workspaceId: targetWsId, jobId }, ...filtered].slice(0, 3);
    });

    void computeApi
      .getJob(targetWsId, jobId)
      .then((job: JobDTO) => {
        setComputeToasts((prev) =>
          prev.map((item) =>
            item.id === toastId ? { ...item, name: job.name, status: job.status } : item
          )
        );
      })
      .catch(() => {
        // fallback to generic toast label
      });

    if (toastTimersRef.current[toastId] !== undefined) {
      window.clearTimeout(toastTimersRef.current[toastId]);
    }
    toastTimersRef.current[toastId] = window.setTimeout(() => {
      dismissComputeToast(toastId);
    }, 10_000);
  };

  useRealtime(wsId, {
    onComputeJobFinished: handleComputeJobFinished,
  });

  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SIDEBAR_KEY) === "1";
    } catch {
      return false;
    }
  });
  const [mobileOpen, setMobileOpen] = useState(false);
  const [drawerMounted, setDrawerMounted] = useState(false);
  const [drawerState, setDrawerState] = useState<"open" | "closing">("closing");
  const [drawerDragX, setDrawerDragX] = useState<number | null>(null);
  const drawerExitTimerRef = useRef<number | null>(null);
  const [wsMenuOpen, setWsMenuOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>({});
  const [createProjectOpen, setCreateProjectOpen] = useState(false);
  const [createWsOpen, setCreateWsOpen] = useState(false);

  const [newProjName, setNewProjName] = useState("");
  const [newProjIdent, setNewProjIdent] = useState("");
  const [newProjDesc, setNewProjDesc] = useState("");
  const [newProjPrivate, setNewProjPrivate] = useState(false);
  const [newProjIdentEdited, setNewProjIdentEdited] = useState(false);
  const [newProjError, setNewProjError] = useState("");

  const [newWsName, setNewWsName] = useState("");
  const [newWsSlug, setNewWsSlug] = useState("");
  const [newWsError, setNewWsError] = useState("");

  const wsMenuRef = useRef<HTMLDivElement>(null);
  const userMenuRef = useRef<HTMLDivElement>(null);
  const userMenuButtonRef = useRef<HTMLButtonElement>(null);
  const drawerTouchStartRef = useRef<{ x: number; y: number; axis: "x" | null; startTime: number } | null>(null);

  // Mobile sidebar drawer mount/exit animation lifecycle
  useEffect(() => {
    if (drawerExitTimerRef.current !== null) {
      window.clearTimeout(drawerExitTimerRef.current);
      drawerExitTimerRef.current = null;
    }
    if (mobileOpen) {
      setDrawerMounted(true);
      setDrawerState("open");
      setDrawerDragX(null);
      return;
    }
    setWsMenuOpen(false);
    setUserMenuOpen(false);
    if (drawerMounted) {
      setDrawerState("closing");
      setDrawerDragX(null);
      const reduced =
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      drawerExitTimerRef.current = window.setTimeout(() => {
        drawerExitTimerRef.current = null;
        setDrawerMounted(false);
      }, reduced ? 80 : 220);
    }
  }, [mobileOpen, drawerMounted]);

  useEffect(() => {
    return () => {
      if (drawerExitTimerRef.current !== null) {
        window.clearTimeout(drawerExitTimerRef.current);
        drawerExitTimerRef.current = null;
      }
    };
  }, []);

  const workspacesQuery = useQuery({
    queryKey: ["workspaces"],
    queryFn: async () => {
      const res = await api.getList<Workspace>("/api/v1/workspaces");
      return res.data ?? [];
    },
    staleTime: 60_000,
  });

  const projectsQuery = useQuery({
    queryKey: ["projects", wsId],
    queryFn: async () => {
      if (!wsId) return [];
      const res = await api.getList<Project>(`/api/v1/workspaces/${wsId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(wsId),
    staleTime: 30_000,
  });

  // Subscribe to cached detail queries for breadcrumb display without duplicate fetches
  const cachedNodeQuery = useQuery<ManagedNode>({
    queryKey: ["node", wsId, nodeId],
    queryFn: () => Promise.reject(new Error("cache only")),
    enabled: false,
  });
  const cachedPrinterQuery = useQuery<ManagedPrinter>({
    queryKey: ["printer", wsId, printerId],
    queryFn: () => Promise.reject(new Error("cache only")),
    enabled: false,
  });

  const workspaces = workspacesQuery.data ?? [];
  const projects = projectsQuery.data ?? [];
  const activeWorkspace = wsId ? workspaces.find((w) => w.id === wsId) : workspaces[0];
  const activeProject = projects.find((p) => p.id === projId);
  const canAccessWorkspaceTools = Boolean(activeWorkspace && activeWorkspace.role !== "guest");
  const inboxUnreadQuery = useQuery({
    queryKey: inboxKeys.list(wsId ?? "", { is_archived: false, limit: 15 }),
    queryFn: () => fetchInbox(wsId!, { is_archived: false, limit: 15 }),
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    refetchInterval: 60_000,
  });
  const inboxUnreadCount = inboxUnreadQuery.data?.unread_count ?? 0;
  const isWorkspaceAdmin = Boolean(
    activeWorkspace && (activeWorkspace.role === "owner" || activeWorkspace.role === "admin")
  );

  const computeNodesQuery = useQuery({
    queryKey: ["compute-nodes", wsId],
    queryFn: async () => {
      if (!wsId) return [];
      const res = await computeApi.listNodes(wsId);
      return res.data ?? [];
    },
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    staleTime: 30_000,
    retry: false,
  });

  const canAccessCompute = Boolean(
    canAccessWorkspaceTools &&
      (isWorkspaceAdmin || (computeNodesQuery.data?.length ?? 0) >= 1)
  );

  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SIDEBAR_KEY, next ? "1" : "0");
      } catch {
        // ignore storage errors
      }
      return next;
    });
  };

  useEffect(() => {
    setMobileOpen(false);
  }, [location.pathname, location.search]);

  useEffect(() => {
    if (projId) {
      setExpandedProjects((prev) => (prev[projId] ? prev : { ...prev, [projId]: true }));
    }
  }, [projId]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const key = e.key.toLowerCase();
      if ((e.metaKey || e.ctrlKey) && key === "k") {
        e.preventDefault();
        onOpenCommandPalette?.();
        return;
      }
      if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && key === "b") {
        if (!isEditableTarget(e.target)) {
          e.preventDefault();
          toggleCollapsed();
        }
        return;
      }
      if (key === "escape") {
        if (wsMenuOpen) {
          setWsMenuOpen(false);
        } else if (userMenuOpen) {
          setUserMenuOpen(false);
          userMenuButtonRef.current?.focus();
        } else if (mobileOpen) {
          setMobileOpen(false);
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onOpenCommandPalette, wsMenuOpen, userMenuOpen, mobileOpen]);

  useEffect(() => {
    if (!userMenuOpen) return;
    const onEscape = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setUserMenuOpen(false);
        userMenuButtonRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onEscape, true);
    return () => document.removeEventListener("keydown", onEscape, true);
  }, [userMenuOpen]);

  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      if (wsMenuRef.current && !wsMenuRef.current.contains(e.target as Node)) {
        setWsMenuOpen(false);
      }
      if (userMenuRef.current && !userMenuRef.current.contains(e.target as Node)) {
        setUserMenuOpen(false);
      }
    };
    document.addEventListener("mousedown", onDocClick);
    return () => document.removeEventListener("mousedown", onDocClick);
  }, []);

  const closeCreateProjectModal = () => {
    setCreateProjectOpen(false);
    setNewProjName("");
    setNewProjIdent("");
    setNewProjDesc("");
    setNewProjPrivate(false);
    setNewProjIdentEdited(false);
    setNewProjError("");
  };

  const createProjectMutation = useMutation({
    mutationFn: (payload: { name: string; identifier: string; description?: string; is_private?: boolean }) =>
      api.postData<Project>(`/api/v1/workspaces/${wsId}/projects`, payload),
    onSuccess: (project) => {
      void queryClient.invalidateQueries({ queryKey: ["projects", wsId] });
      closeCreateProjectModal();
      setExpandedProjects((prev) => ({ ...prev, [project.id]: true }));
      navigate(`/w/${wsId}/projects/${project.id}/issues`);
    },
    onError: (err) => {
      setNewProjError(err instanceof ApiError ? err.message : t("modals.createProject.failed"));
    },
  });

  const createWorkspaceMutation = useMutation({
    mutationFn: (payload: { name: string; slug: string }) =>
      api.postData<Workspace>("/api/v1/workspaces", payload),
    onSuccess: (ws) => {
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      setCreateWsOpen(false);
      setNewWsName("");
      setNewWsSlug("");
      setNewWsError("");
      setWsMenuOpen(false);
      navigate(`/w/${ws.id}`);
    },
    onError: (err) => {
      setNewWsError(err instanceof ApiError ? err.message : t("modals.createWorkspace.failed"));
    },
  });

  const handleLogout = async () => {
    await logout();
    navigate("/login", { replace: true });
  };

  const pathname = location.pathname;
  const isNodesRoute = Boolean(wsId && pathname.startsWith(`/w/${wsId}/nodes`));
  const isComputeRoute = Boolean(wsId && pathname.startsWith(`/w/${wsId}/compute`));
  const isPrintersRoute = Boolean(wsId && pathname.startsWith(`/w/${wsId}/printers`));
  const isSlicerRoute = Boolean(wsId && pathname.startsWith(`/w/${wsId}/slicer`));
  const isWorkspacePagesRoute = Boolean(wsId && !projId && pathname.startsWith(`/w/${wsId}/pages`));
  const isWorkspaceSettingsRoute = Boolean(wsId && !projId && pathname.startsWith(`/w/${wsId}/settings`));

  const projectNavItems =
    wsId && projId
      ? [
          { to: `/w/${wsId}/projects/${projId}/issues`, label: t("nav.issues"), icon: CircleDot },
          { to: `/w/${wsId}/projects/${projId}/intake`, label: t("nav.intake"), icon: Inbox },
          { to: `/w/${wsId}/projects/${projId}/cycles`, label: t("nav.cycles"), icon: Contrast },
          { to: `/w/${wsId}/projects/${projId}/modules`, label: t("nav.modules"), icon: Layers },
          { to: `/w/${wsId}/projects/${projId}/planning`, label: t("nav.planning"), icon: Target },
          { to: `/w/${wsId}/projects/${projId}/insights`, label: t("nav.insights"), icon: BarChart3 },
          { to: `/w/${wsId}/projects/${projId}/pages`, label: t("nav.pages"), icon: FileText },
          { to: `/w/${wsId}/projects/${projId}/whiteboards`, label: t("nav.whiteboards"), icon: LayoutGrid },
          { to: `/w/${wsId}/projects/${projId}/settings`, label: t("nav.settings"), icon: Settings },
        ]
      : [];

  const themeChoices: { value: ThemePreference; label: string; icon: typeof Sun }[] = [
    { value: "light", label: t("theme.light"), icon: Sun },
    { value: "dark", label: t("theme.dark"), icon: Moon },
    { value: "system", label: t("theme.system"), icon: Monitor },
  ];

  const renderProjectBadge = (project: Project) => (
    <ProjectLogo
      name={project.name}
      identifier={project.identifier}
      icon={project.icon}
      logoUrl={project.logo_url}
      className="h-5 w-5 rounded text-[9px]"
      iconClassName="h-3.5 w-3.5"
    />
  );

  const renderSidebar = (isMobileDrawer: boolean) => {
    const isCollapsed = !isMobileDrawer && collapsed;
    return (
      <div
        className={cn(
          "flex h-full flex-col bg-surface-2 border-r border-subtle",
          isMobileDrawer && "pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]"
        )}
      >
        {/* Workspace switcher */}
        <div className="flex h-12 items-center justify-between gap-1 px-2.5 border-b border-subtle shrink-0">
          <div ref={isMobileDrawer === mobileOpen ? wsMenuRef : undefined} className="relative flex-1 min-w-0">
            <button
              type="button"
              onClick={() => setWsMenuOpen((o) => !o)}
              className={cn(
                "flex w-full items-center gap-2 rounded-md px-1.5 py-1.5 lg:py-1 text-left transition-colors",
                "hover:bg-layer-transparent-hover",
                isCollapsed && "justify-center px-0"
              )}
              aria-expanded={wsMenuOpen}
              aria-label={t("nav.switchWorkspace")}
            >
              <Avatar
                name={activeWorkspace?.name ?? t("appName")}
                color="var(--bg-accent-primary)"
                src={activeWorkspace?.logo_url}
                size="md"
                shape="square"
              />
              {!isCollapsed && (
                <>
                  <span className="truncate text-13 font-semibold text-primary flex-1">
                    {activeWorkspace?.name ?? t("appName")}
                  </span>
                  <ChevronsUpDown className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
                </>
              )}
            </button>

            {wsMenuOpen && (
              <div className="if-popover-enter absolute left-0 top-full z-40 mt-1 w-60 max-w-[calc(100vw-2rem)] rounded-lg bg-surface-1 border border-subtle shadow-overlay-200 p-1">
                <div className="px-2 py-1.5 text-11 font-medium text-tertiary uppercase tracking-wider">
                  {t("nav.workspaces")}
                </div>
                <div className="max-h-56 overflow-y-auto overscroll-contain scrollbar-sm">
                  {workspaces.map((ws) => (
                    <button
                      key={ws.id}
                      type="button"
                      onClick={() => {
                        setWsMenuOpen(false);
                        navigate(`/w/${ws.id}`);
                      }}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-2 lg:py-1.5 text-13 text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Avatar name={ws.name} src={ws.logo_url} size="sm" shape="square" />
                      <span className="truncate flex-1 text-left">{ws.name}</span>
                      {ws.id === activeWorkspace?.id && (
                        <Check className="h-3.5 w-3.5 text-accent-primary shrink-0" />
                      )}
                    </button>
                  ))}
                </div>
                {wsId && (
                  <>
                    <div className="my-1 border-t border-subtle" />
                    <Link
                      to={`/w/${wsId}/settings`}
                      onClick={() => setWsMenuOpen(false)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Settings className="h-3.5 w-3.5" />
                      <span>{t("nav.workspaceSettings")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/settings?tab=members`}
                      onClick={() => setWsMenuOpen(false)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Users className="h-3.5 w-3.5" />
                      <span>{t("nav.workspaceMembers")}</span>
                    </Link>
                  </>
                )}
                <div className="my-1 border-t border-subtle" />
                <button
                  type="button"
                  onClick={() => {
                    setWsMenuOpen(false);
                    setCreateWsOpen(true);
                  }}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t("nav.createWorkspace")}</span>
                </button>
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={() => setMobileOpen(false)}
            aria-label={t("nav.closeNavigation")}
            className="if-touch-target lg:hidden inline-flex h-10 w-10 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover shrink-0"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Search trigger */}
        <div className="px-2.5 pt-2.5 pb-1.5 shrink-0">
          <button
            type="button"
            onClick={() => {
              if (isMobileDrawer) setMobileOpen(false);
              onOpenCommandPalette?.();
            }}
            className={cn(
              "flex w-full items-center gap-2 rounded-md bg-layer-1 border border-subtle px-2.5 text-12 text-tertiary",
              isMobileDrawer ? "h-10" : "h-8",
              "hover:border-strong hover:text-secondary transition-colors",
              isCollapsed && "justify-center px-0"
            )}
            title={t("nav.searchTooltip")}
            aria-label={t("nav.openCommandPalette")}
          >
            <Search className="h-3.5 w-3.5 shrink-0" />
            {!isCollapsed && (
              <>
                <span className="flex-1 text-left truncate">{t("nav.searchPlaceholder")}</span>
                {!isMobileDrawer && (
                  <kbd className="rounded border border-subtle bg-surface-1 px-1 py-0.5 text-10 font-code text-tertiary">
                    Ctrl K
                  </kbd>
                )}
              </>
            )}
          </button>
        </div>

        {/* Grouped navigation */}
        <nav className="flex-1 overflow-y-auto overscroll-contain scrollbar-sm px-2 py-1.5 space-y-4">
          {/* Domain 1: Workspace */}
          {wsId && (
            <div className="space-y-0.5">
              {!isCollapsed && (
                <div className="px-2 mb-1 text-11 font-medium text-tertiary uppercase tracking-wider">
                  {t("nav.groups.workspace")}
                </div>
              )}
              <SidebarLink
                to={`/w/${wsId}`}
                end
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<Home className="h-4 w-4" />}
                label={t("nav.overview")}
              />
              {canAccessWorkspaceTools && (
                <>
                  <SidebarLink
                    to={`/w/${wsId}/inbox`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<Inbox className="h-4 w-4" />}
                    label={t("nav.inbox")}
                    badge={inboxUnreadCount > 0 ? (inboxUnreadCount > 99 ? "99+" : String(inboxUnreadCount)) : undefined}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/my-issues`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<CheckSquare className="h-4 w-4" />}
                    label={t("nav.myIssues")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/pages`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<FileText className="h-4 w-4" />}
                    label={t("nav.pages")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/whiteboards`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<LayoutGrid className="h-4 w-4" />}
                    label={t("nav.whiteboards")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/planning`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<Target className="h-4 w-4" />}
                    label={t("nav.planning")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/planner`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<CalendarClock className="h-4 w-4" />}
                    label={t("nav.planner")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/channels`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<MessageSquare className="h-4 w-4" />}
                    label={t("nav.channels")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/checkins`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<CheckSquare className="h-4 w-4" />}
                    label={t("nav.checkins")}
                  />
                  <SidebarLink
                    to={`/w/${wsId}/automations`}
                    collapsed={isCollapsed}
                    touch={isMobileDrawer}
                    icon={<Zap className="h-4 w-4" />}
                    label={t("nav.automations")}
                  />
                </>
              )}
            </div>
          )}

          {/* Domain 2: Projects */}
          {wsId && (
            <div>
              {isCollapsed ? (
                projects.length > 0 && <div className="my-2 border-t border-subtle" />
              ) : (
                <div className="flex items-center justify-between px-2 mb-1">
                  <span className="text-11 font-medium text-tertiary uppercase tracking-wider">
                    {t("nav.projects")}
                  </span>
                  {canAccessWorkspaceTools && (
                    <button
                      type="button"
                      onClick={() => {
                        if (isMobileDrawer) setMobileOpen(false);
                        setCreateProjectOpen(true);
                      }}
                      title={t("nav.newProject")}
                      aria-label={t("nav.newProject")}
                      className={cn(
                        "inline-flex items-center justify-center rounded text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors",
                        isMobileDrawer ? "h-9 w-9" : "p-0.5"
                      )}
                    >
                      <Plus className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              )}

              <div className="space-y-0.5">
                {projects.map((project) => {
                  const isExpanded = Boolean(expandedProjects[project.id]);
                  const isActiveProj = project.id === projId;
                  return (
                    <div key={project.id}>
                      <div
                        className={cn(
                          "flex items-center rounded-md transition-colors group",
                          isActiveProj
                            ? "bg-layer-transparent-selected text-primary font-medium"
                            : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
                        )}
                      >
                        <Link
                          to={`/w/${wsId}/projects/${project.id}/issues`}
                          onClick={() => {
                            if (!isCollapsed) {
                              setExpandedProjects((prev) => ({ ...prev, [project.id]: true }));
                            }
                          }}
                          title={isCollapsed ? project.name : undefined}
                          className={cn(
                            "flex flex-1 min-w-0 items-center gap-2 text-13",
                            isMobileDrawer ? "h-11" : "h-8",
                            isCollapsed ? "justify-center px-0" : "pl-2 pr-1"
                          )}
                        >
                          {renderProjectBadge(project)}
                          {!isCollapsed && <span className="truncate flex-1">{project.name}</span>}
                        </Link>
                        {!isCollapsed && (
                          <button
                            type="button"
                            onClick={() =>
                              setExpandedProjects((prev) => ({
                                ...prev,
                                [project.id]: !prev[project.id],
                              }))
                            }
                            aria-expanded={isExpanded}
                            aria-label={t("nav.toggleProjectNav", { name: project.name })}
                            className={cn(
                              "mr-1 inline-flex items-center justify-center rounded text-icon-tertiary/70 hover:text-icon-primary hover:bg-layer-transparent-hover shrink-0 transition-colors",
                              isMobileDrawer ? "h-9 w-9" : "h-6 w-6"
                            )}
                          >
                            <ChevronRight
                              className={cn(
                                "h-3.5 w-3.5 transition-transform duration-150 motion-reduce:transition-none",
                                isExpanded && "rotate-90"
                              )}
                            />
                          </button>
                        )}
                      </div>

                      {!isCollapsed && (
                        <div
                          className="if-collapsible"
                          data-open={isExpanded ? "true" : "false"}
                          aria-hidden={!isExpanded}
                          inert={!isExpanded}
                        >
                          <div className="if-collapsible-inner">
                            <div className="mt-0.5 ml-3 pl-2.5 border-l border-subtle space-y-0.5 pb-0.5">
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/issues`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<CircleDot className="h-3.5 w-3.5" />}
                                label={t("nav.issues")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/intake`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<Inbox className="h-3.5 w-3.5" />}
                                label={t("nav.intake")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/cycles`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<Contrast className="h-3.5 w-3.5" />}
                                label={t("nav.cycles")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/modules`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<Layers className="h-3.5 w-3.5" />}
                                label={t("nav.modules")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/planning`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<Target className="h-3.5 w-3.5" />}
                                label={t("nav.planning")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/insights`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<BarChart3 className="h-3.5 w-3.5" />}
                                label={t("nav.insights")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/pages`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<FileText className="h-3.5 w-3.5" />}
                                label={t("nav.pages")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/whiteboards`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<LayoutGrid className="h-3.5 w-3.5" />}
                                label={t("nav.whiteboards")}
                                compact
                              />
                              <SidebarLink
                                to={`/w/${wsId}/projects/${project.id}/settings`}
                                collapsed={false}
                                touch={isMobileDrawer}
                                icon={<Settings className="h-3.5 w-3.5" />}
                                label={t("nav.settings")}
                                compact
                              />
                            </div>
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}

                {!isCollapsed && projects.length === 0 && !projectsQuery.isLoading && (
                  canAccessWorkspaceTools ? (
                    <button
                      type="button"
                      onClick={() => {
                        if (isMobileDrawer) setMobileOpen(false);
                        setCreateProjectOpen(true);
                      }}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-2.5 lg:py-2 text-12 text-tertiary hover:text-primary hover:bg-layer-transparent-hover border border-dashed border-subtle transition-colors"
                    >
                      <FolderKanban className="h-3.5 w-3.5 shrink-0" />
                      <span>{t("nav.createFirstProject")}</span>
                    </button>
                  ) : (
                    <p className="px-2 py-2 text-12 text-tertiary">{t("nav.noAccessibleProjects")}</p>
                  )
                )}
              </div>
            </div>
          )}

          {/* Domain 3: Infrastructure */}
          {wsId && canAccessWorkspaceTools && (
            <div className="space-y-0.5">
              {isCollapsed ? (
                <div className="my-2 border-t border-subtle" />
              ) : (
                <div className="px-2 mb-1 text-11 font-medium text-tertiary uppercase tracking-wider">
                  {t("nav.groups.infrastructure")}
                </div>
              )}
              <SidebarLink
                to={`/w/${wsId}/nodes`}
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<Server className="h-4 w-4" />}
                label={t("nav.nodes")}
              />
              {canAccessCompute && (
                <SidebarLink
                  to={`/w/${wsId}/compute`}
                  collapsed={isCollapsed}
                  touch={isMobileDrawer}
                  icon={<Cpu className="h-4 w-4" />}
                  label={t("nav.compute")}
                />
              )}
              <SidebarLink
                to={`/w/${wsId}/printers`}
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<Printer className="h-4 w-4" />}
                label={t("nav.printers")}
              />
              <SidebarLink
                to={`/w/${wsId}/slicer`}
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<Scissors className="h-4 w-4" />}
                label={t("nav.slicer")}
              />
            </div>
          )}

          {/* Domain 4: System Admin (explicit is_system_admin only) */}
          {wsId && user?.is_system_admin === true && (
            <div className="space-y-0.5">
              {isCollapsed ? (
                <div className="my-2 border-t border-subtle" />
              ) : (
                <div className="px-2 mb-1 text-11 font-medium text-tertiary uppercase tracking-wider">
                  {t("nav.groups.admin")}
                </div>
              )}
              <SidebarLink
                to={`/w/${wsId}/admin/logs`}
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<ScrollText className="h-4 w-4" />}
                label={t("nav.systemLogs")}
              />
              <SidebarLink
                to={`/w/${wsId}/admin/reports`}
                collapsed={isCollapsed}
                touch={isMobileDrawer}
                icon={<BarChart3 className="h-4 w-4" />}
                label={t("nav.systemReports")}
              />
            </div>
          )}
        </nav>

        {/* Pinned bottom Settings + Account menu */}
        <div className="border-t border-subtle p-2 space-y-1 shrink-0">
          {wsId && (
            <SidebarLink
              to={`/w/${wsId}/settings`}
              collapsed={isCollapsed}
              touch={isMobileDrawer}
              icon={<Settings className="h-4 w-4" />}
              label={t("nav.settings")}
            />
          )}

          <div ref={isMobileDrawer === mobileOpen ? userMenuRef : undefined} className="relative">
            <button
              ref={isMobileDrawer === mobileOpen ? userMenuButtonRef : undefined}
              type="button"
              onClick={() => setUserMenuOpen((o) => !o)}
              className={cn(
                "flex w-full items-center gap-2 rounded-md px-1.5 text-left hover:bg-layer-transparent-hover transition-colors",
                isMobileDrawer ? "h-10" : "h-9",
                isCollapsed && "justify-center px-0"
              )}
              aria-expanded={userMenuOpen}
              aria-label={t("nav.userMenu")}
            >
              <Avatar
                name={user?.name}
                color={user?.avatar_color}
                src={user?.avatar_url}
                size="md"
              />
              {!isCollapsed && (
                <>
                  <span className="truncate text-12 font-medium text-primary flex-1">
                    {user?.name ?? user?.email}
                  </span>
                  <ChevronsUpDown className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
                </>
              )}
            </button>

            {userMenuOpen && (
              <div className="if-popover-enter-up absolute bottom-full left-0 z-40 mb-1.5 w-64 max-w-[calc(100vw-2rem)] rounded-lg bg-surface-1 border border-subtle shadow-overlay-200 p-1">
                <div className="px-2.5 py-2 border-b border-subtle mb-1">
                  <p className="text-13 font-medium text-primary truncate">{user?.name}</p>
                  <p className="text-11 text-tertiary truncate">{user?.email}</p>
                </div>
                {wsId && (
                  <>
                    <Link
                      to={`/w/${wsId}/settings?tab=profile`}
                      onClick={() => setUserMenuOpen(false)}
                      className="flex items-center gap-2 rounded-md px-2.5 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <UserCog className="h-3.5 w-3.5" />
                      <span>{t("nav.profileAndSecurity")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/settings?tab=tokens`}
                      onClick={() => setUserMenuOpen(false)}
                      className="flex items-center gap-2 rounded-md px-2.5 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Key className="h-3.5 w-3.5" />
                      <span>{t("nav.apiTokens")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/settings?tab=appearance`}
                      onClick={() => setUserMenuOpen(false)}
                      className="flex items-center gap-2 rounded-md px-2.5 py-2 lg:py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Palette className="h-3.5 w-3.5" />
                      <span>{t("nav.appearance")}</span>
                    </Link>
                  </>
                )}

                <div className="my-1 border-t border-subtle" />

                {/* Compact Quick Preferences */}
                <div className="px-2.5 py-1.5 space-y-2">
                  <div className="text-11 font-medium text-tertiary uppercase tracking-wider">
                    {t("nav.preferences")}
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-12 text-secondary">{t("nav.themeLabel")}</span>
                    <div
                      role="group"
                      aria-label={t("nav.themeLabel")}
                      className="inline-flex items-center rounded-md border border-subtle bg-layer-1 p-0.5"
                    >
                      {themeChoices.map(({ value, label, icon: Icon }) => {
                        const active = theme === value;
                        return (
                          <button
                            key={value}
                            type="button"
                            aria-pressed={active}
                            aria-label={t("theme.switchTo", { label })}
                            title={label}
                            onClick={() => setTheme(value)}
                            className={cn(
                              "inline-flex h-9 w-9 lg:h-6 lg:w-7 items-center justify-center rounded-[5px] transition-colors",
                              active
                                ? "bg-surface-1 text-primary shadow-raised-100"
                                : "text-tertiary hover:text-primary"
                            )}
                          >
                            <Icon className="h-3.5 w-3.5" />
                          </button>
                        );
                      })}
                    </div>
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-12 text-secondary">{t("nav.languageLabel")}</span>
                    <div
                      role="group"
                      aria-label={t("nav.languageLabel")}
                      className="inline-flex items-center rounded-md border border-subtle bg-layer-1 p-0.5"
                    >
                      <button
                        type="button"
                        aria-pressed={resolvedLanguage === "zh-CN"}
                        aria-label={t("language.switchTo", { label: t("language.zhCN") })}
                        onClick={() => setLanguage("zh-CN")}
                        className={cn(
                          "inline-flex h-9 lg:h-6 items-center rounded-[5px] px-3 lg:px-2 text-11 font-medium transition-colors",
                          resolvedLanguage === "zh-CN"
                            ? "bg-surface-1 text-primary shadow-raised-100"
                            : "text-tertiary hover:text-primary"
                        )}
                      >
                        中文
                      </button>
                      <button
                        type="button"
                        aria-pressed={resolvedLanguage === "en"}
                        aria-label={t("language.switchTo", { label: t("language.english") })}
                        onClick={() => setLanguage("en")}
                        className={cn(
                          "inline-flex h-9 lg:h-6 items-center rounded-[5px] px-3 lg:px-2 text-11 font-medium transition-colors",
                          resolvedLanguage === "en"
                            ? "bg-surface-1 text-primary shadow-raised-100"
                            : "text-tertiary hover:text-primary"
                        )}
                      >
                        EN
                      </button>
                    </div>
                  </div>
                </div>

                <div className="my-1 border-t border-subtle" />
                <button
                  type="button"
                  onClick={() => void handleLogout()}
                  className="flex w-full items-center gap-2 rounded-md px-2.5 py-2 lg:py-1.5 text-13 text-danger-primary hover:bg-danger-subtle transition-colors"
                >
                  <LogOut className="h-3.5 w-3.5" />
                  <span>{t("nav.signOut")}</span>
                </button>
              </div>
            )}
          </div>
        </div>
      </div>
    );
  };

  const nodeLabel = cachedNodeQuery.data?.name ?? (nodeId ? nodeId.slice(0, 8) : "");
  const printerLabel = cachedPrinterQuery.data?.name ?? (printerId ? printerId.slice(0, 8) : "");
  const hasBreadcrumbChild = Boolean(
    activeProject ||
      isNodesRoute ||
      isComputeRoute ||
      isPrintersRoute ||
      isSlicerRoute ||
      isWorkspacePagesRoute ||
      isWorkspaceSettingsRoute
  );

  return (
    <div className="flex h-[100dvh] w-full overflow-hidden bg-canvas text-primary">
      <RouteProgressBar routeKey={location.pathname} />

      {/* Desktop sidebar */}
      <aside
        className={cn(
          "hidden lg:block h-full shrink-0 transition-[width] duration-[220ms] ease-[var(--ease-out-expo)] motion-reduce:transition-none",
          collapsed ? "w-14" : "w-60"
        )}
      >
        {renderSidebar(false)}
      </aside>

      {/* Mobile sidebar drawer */}
      {drawerMounted && (
        <div
          data-state={drawerState}
          className={cn("fixed inset-0 z-50 lg:hidden flex", drawerState === "closing" && "pointer-events-none")}
          role={drawerState === "open" ? "dialog" : undefined}
          aria-modal={drawerState === "open" ? "true" : undefined}
          aria-hidden={drawerState === "closing" ? "true" : undefined}
          aria-label={drawerState === "open" ? t("nav.navigationDrawer") : undefined}
          inert={drawerState === "closing"}
        >
          <div
            data-state={drawerState}
            className="if-drawer-backdrop fixed inset-0 bg-backdrop backdrop-blur-[1px] touch-none overscroll-contain"
            onClick={() => setMobileOpen(false)}
            aria-hidden="true"
          />
          <aside
            data-state={drawerState}
            style={
              drawerDragX !== null
                ? { transform: `translate3d(${drawerDragX}px, 0, 0)`, transition: "none" }
                : undefined
            }
            className="if-drawer-panel-left relative z-10 h-full w-72 max-w-[85dvw] shadow-overlay-200 overscroll-contain"
            onTouchStart={(e) => {
              const touch = e.touches[0];
              if (touch) {
                drawerTouchStartRef.current = {
                  x: touch.clientX,
                  y: touch.clientY,
                  axis: null,
                  startTime: Date.now(),
                };
              }
            }}
            onTouchMove={(e) => {
              const start = drawerTouchStartRef.current;
              const touch = e.touches[0];
              if (!start || !touch) return;
              const dx = touch.clientX - start.x;
              const dy = touch.clientY - start.y;
              if (!start.axis) {
                if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
                if (dx < 0 && Math.abs(dx) > Math.abs(dy) * 1.25) {
                  start.axis = "x";
                } else {
                  drawerTouchStartRef.current = null;
                  return;
                }
              }
              setDrawerDragX(Math.min(0, dx));
            }}
            onTouchEnd={(e) => {
              const start = drawerTouchStartRef.current;
              drawerTouchStartRef.current = null;
              const touch = e.changedTouches[0];
              if (!start || !start.axis || !touch) {
                setDrawerDragX(null);
                return;
              }
              const dx = Math.min(0, touch.clientX - start.x);
              const elapsed = Math.max(1, Date.now() - start.startTime);
              const velocity = Math.abs(dx) / elapsed;
              setDrawerDragX(null);
              if (dx < -72 || (dx < -36 && velocity > 0.45)) {
                setMobileOpen(false);
              }
            }}
            onTouchCancel={() => {
              drawerTouchStartRef.current = null;
              setDrawerDragX(null);
            }}
          >
            {renderSidebar(true)}
          </aside>
        </div>
      )}

      {/* Main area */}
      <div className="flex flex-1 flex-col min-w-0 h-full">
        {/* Compact top header bar (wraps project nav cleanly onto a dedicated scrollable row below 2xl) */}
        <header className="flex flex-wrap 2xl:flex-nowrap min-h-12 2xl:h-12 items-center justify-between gap-x-2 2xl:gap-x-3 px-3 pt-[env(safe-area-inset-top)] border-b border-subtle bg-surface-1 shrink-0">
          <div className="flex h-12 2xl:h-auto flex-1 2xl:flex-initial items-center gap-1.5 min-w-0 2xl:shrink-0">
            <button
              type="button"
              onClick={toggleCollapsed}
              title={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
              aria-label={collapsed ? t("nav.expandSidebar") : t("nav.collapseSidebar")}
              className="hidden lg:inline-flex h-8 w-8 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
            >
              {collapsed ? (
                <PanelLeftOpen className="h-4 w-4" />
              ) : (
                <PanelLeftClose className="h-4 w-4" />
              )}
            </button>
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              aria-label={t("nav.openNavigation")}
              aria-expanded={mobileOpen}
              className="if-touch-target lg:hidden inline-flex h-10 w-10 -ml-1.5 items-center justify-center rounded-md text-icon-secondary hover:bg-layer-transparent-hover shrink-0"
            >
              <Menu className="h-4 w-4" />
            </button>

            <nav aria-label={t("nav.breadcrumb")} className="flex items-center gap-1 sm:gap-1.5 text-13 min-w-0 overflow-hidden">
              {wsId ? (
                <Link
                  to={`/w/${wsId}`}
                  className={cn(
                    "truncate rounded px-1 py-0.5 transition-colors hover:bg-layer-transparent-hover hover:text-primary",
                    hasBreadcrumbChild
                      ? "max-w-[116px] sm:max-w-[180px] font-medium text-secondary"
                      : "max-w-[min(65vw,260px)] sm:max-w-[280px] font-semibold text-primary"
                  )}
                >
                  {activeWorkspace?.name ?? t("appName")}
                </Link>
              ) : (
                <span className="font-semibold text-primary truncate">{t("appName")}</span>
              )}

              {wsId && activeProject && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  <Link
                    to={`/w/${wsId}/projects/${activeProject.id}/issues`}
                    className="flex items-center gap-1.5 min-w-0 rounded px-1 py-0.5 hover:bg-layer-transparent-hover transition-colors"
                  >
                    <ProjectLogo
                      name={activeProject.name}
                      identifier={activeProject.identifier}
                      icon={activeProject.icon}
                      logoUrl={activeProject.logo_url}
                      className="h-4 w-4 rounded text-[8px]"
                      iconClassName="h-3 w-3"
                    />
                    <span className="truncate max-w-[140px] sm:max-w-[180px] font-semibold text-primary">
                      {activeProject.name}
                    </span>
                    <span className="hidden sm:inline rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary shrink-0">
                      {activeProject.identifier}
                    </span>
                  </Link>
                </>
              )}

              {wsId && isNodesRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  {nodeId ? (
                    <>
                      <Link
                        to={`/w/${wsId}/nodes`}
                        className="font-medium text-secondary rounded px-1 py-0.5 hover:bg-layer-transparent-hover hover:text-primary transition-colors shrink-0"
                      >
                        {t("nav.nodes")}
                      </Link>
                      <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                      <span className="font-semibold text-primary truncate max-w-[120px] sm:max-w-[180px]">
                        {nodeLabel}
                      </span>
                    </>
                  ) : (
                    <span className="font-semibold text-primary truncate">{t("nav.nodes")}</span>
                  )}
                </>
              )}

              {wsId && isComputeRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  <span className="font-semibold text-primary truncate">{t("nav.compute")}</span>
                </>
              )}

              {wsId && isPrintersRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  {printerId ? (
                    <>
                      <Link
                        to={`/w/${wsId}/printers`}
                        className="font-medium text-secondary rounded px-1 py-0.5 hover:bg-layer-transparent-hover hover:text-primary transition-colors shrink-0"
                      >
                        {t("nav.printers")}
                      </Link>
                      <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                      <span className="font-semibold text-primary truncate max-w-[120px] sm:max-w-[180px]">
                        {printerLabel}
                      </span>
                    </>
                  ) : (
                    <span className="font-semibold text-primary truncate">{t("nav.printers")}</span>
                  )}
                </>
              )}

              {wsId && isSlicerRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  <span className="font-semibold text-primary truncate">{t("nav.slicer")}</span>
                </>
              )}

              {wsId && isWorkspacePagesRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  <span className="font-semibold text-primary truncate">{t("nav.pages")}</span>
                </>
              )}

              {wsId && isWorkspaceSettingsRoute && (
                <>
                  <span className="text-tertiary shrink-0" aria-hidden="true">/</span>
                  <span className="font-semibold text-primary truncate">{t("nav.settings")}</span>
                </>
              )}
            </nav>
          </div>

          {/* Inline Project Context Nav (full-width scrollable sub-bar below 2xl, inline on 2xl+) */}
          {projectNavItems.length > 0 && (
            <nav
              aria-label={t("nav.projectNav")}
              className="if-scroll-fade-x order-3 2xl:order-2 flex basis-full 2xl:basis-auto 2xl:flex-1 items-center gap-1 overflow-x-auto scrollbar-none min-w-0 justify-start -mx-3 px-3 pr-7 2xl:mx-0 2xl:px-1 2xl:pr-1 py-1.5 2xl:py-0 border-t border-subtle 2xl:border-t-0"
            >
              {projectNavItems.map(({ to, label, icon: Icon }) => (
                <NavLink
                  key={to}
                  to={to}
                  className={({ isActive }) =>
                    cn(
                      "inline-flex shrink-0 items-center gap-1.5 md:gap-1 rounded-md px-2.5 md:px-2 h-8 md:h-7 text-12 whitespace-nowrap transition-colors",
                      isActive
                        ? "bg-accent-subtle text-accent-primary font-medium"
                        : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
                    )
                  }
                >
                  <Icon className="h-3.5 w-3.5 shrink-0" />
                  <span>{label}</span>
                </NavLink>
              ))}
            </nav>
          )}

          {/* Right utility cluster */}
          <div className="order-2 2xl:order-3 flex items-center gap-1 shrink-0">
            {wsId && canAccessWorkspaceTools && (
              <NotificationBellPopover workspaceId={wsId} />
            )}
            <button
              type="button"
              onClick={() => onOpenCommandPalette?.()}
              aria-label={t("nav.openCommandPalette")}
              title={t("nav.searchTooltip")}
              className="if-touch-target lg:hidden inline-flex h-10 w-10 items-center justify-center rounded-md text-icon-secondary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors"
            >
              <Search className="h-4 w-4" />
            </button>
          </div>
        </header>

        <main className="flex-1 min-h-0 overflow-y-auto scrollbar-sm scroll-pb-[calc(1rem+env(safe-area-inset-bottom))] bg-canvas pb-[env(safe-area-inset-bottom)]">
          <div key={location.pathname} className="if-page-enter h-full">
            {children ?? <Outlet />}
          </div>
        </main>
      </div>

      <Modal
        open={createProjectOpen}
        onClose={closeCreateProjectModal}
        title={t("modals.createProject.title")}
        footer={
          <>
            <Button variant="ghost" onClick={closeCreateProjectModal}>
              {t("actions.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={createProjectMutation.isPending}
              onClick={() => {
                setNewProjError("");
                if (!newProjName.trim() || !newProjIdent.trim()) {
                  setNewProjError(t("modals.createProject.validationError"));
                  return;
                }
                const identRes = validateProjectIdentifier(newProjIdent);
                if (!identRes.ok) {
                  setNewProjError(t("modals.createProject.identifierInvalid"));
                  return;
                }
                createProjectMutation.mutate({
                  name: newProjName.trim(),
                  identifier: identRes.value,
                  description: newProjDesc.trim(),
                  is_private: newProjPrivate,
                });
              }}
            >
              {t("modals.createProject.submit")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Input
            id="new-proj-name"
            label={t("modals.createProject.nameLabel")}
            placeholder={t("modals.createProject.namePlaceholder")}
            value={newProjName}
            autoFocus
            onChange={(e) => {
              const val = e.target.value;
              setNewProjName(val);
              if (!newProjIdentEdited) {
                setNewProjIdent(suggestProjectIdentifier(val));
              }
            }}
          />
          <Input
            id="new-proj-ident"
            label={t("modals.createProject.identifierLabel")}
            placeholder={t("modals.createProject.identifierPlaceholder")}
            maxLength={PROJECT_IDENTIFIER_MAX_RUNES}
            value={newProjIdent}
            onChange={(e) => {
              const val = e.target.value;
              setNewProjIdent(val);
              setNewProjIdentEdited(val.trim().length > 0);
            }}
          />
          <Input
            id="new-proj-desc"
            label={t("settings:projGeneral.descLabel")}
            placeholder={t("settings:projGeneral.descPlaceholder")}
            maxLength={2000}
            value={newProjDesc}
            onChange={(e) => setNewProjDesc(e.target.value)}
          />
          <label
            htmlFor="new-proj-private"
            className="flex items-center gap-2 text-13 text-secondary cursor-pointer select-none"
          >
            <input
              id="new-proj-private"
              type="checkbox"
              checked={newProjPrivate}
              onChange={(e) => setNewProjPrivate(e.target.checked)}
              className="h-4 w-4 rounded border-subtle accent-accent-primary"
            />
            <span>{t("settings:projGeneral.privateLabel")}</span>
          </label>
          {newProjError && <p className="text-12 text-danger-primary">{newProjError}</p>}
        </div>
      </Modal>

      <Modal
        open={createWsOpen}
        onClose={() => setCreateWsOpen(false)}
        title={t("modals.createWorkspace.title")}
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateWsOpen(false)}>
              {t("actions.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={createWorkspaceMutation.isPending}
              onClick={() => {
                setNewWsError("");
                if (!newWsName.trim() || !newWsSlug.trim()) {
                  setNewWsError(t("modals.createWorkspace.validationError"));
                  return;
                }
                createWorkspaceMutation.mutate({
                  name: newWsName.trim(),
                  slug: newWsSlug.trim().toLowerCase(),
                });
              }}
            >
              {t("modals.createWorkspace.submit")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Input
            id="new-ws-name"
            label={t("modals.createWorkspace.nameLabel")}
            placeholder={t("modals.createWorkspace.namePlaceholder")}
            value={newWsName}
            autoFocus
            onChange={(e) => {
              const val = e.target.value;
              setNewWsName(val);
              setNewWsSlug(
                val
                  .toLowerCase()
                  .replace(/[^a-z0-9]+/g, "-")
                  .replace(/^-+|-+$/g, "")
                  .slice(0, 40)
              );
            }}
          />
          <Input
            id="new-ws-slug"
            label={t("modals.createWorkspace.slugLabel")}
            placeholder={t("modals.createWorkspace.slugPlaceholder")}
            value={newWsSlug}
            onChange={(e) =>
              setNewWsSlug(
                e.target.value
                  .toLowerCase()
                  .replace(/[^a-z0-9-]/g, "")
              )
            }
          />
          {newWsError && <p className="text-12 text-danger-primary">{newWsError}</p>}
        </div>
      </Modal>

      {computeToasts.length > 0 && (
        <div
          aria-live="polite"
          className="fixed bottom-[max(1rem,env(safe-area-inset-bottom))] right-4 z-50 flex flex-col gap-2 w-80 max-w-[calc(100vw-2rem)]"
        >
          {computeToasts.map((toast) => (
            <div
              key={toast.id}
              className={cn(
                "rounded-xl border border-subtle bg-surface-1 shadow-overlay-200 px-3.5 py-2.5 flex items-start justify-between gap-2.5 text-12",
                toast.closing ? "if-toast-exit" : "if-toast-enter"
              )}
            >
              <div className="flex items-start gap-2 min-w-0">
                <Cpu className="h-4 w-4 text-accent-primary shrink-0 mt-0.5" aria-hidden="true" />
                <div className="min-w-0">
                  <div className="font-medium text-primary truncate">
                    {toast.name || t("computeToast.title")}
                  </div>
                  <div className="flex items-center gap-2 mt-0.5 text-11 text-secondary">
                    {toast.status && (
                      <span>
                        {t(`computeToast.status.${toast.status}`, { defaultValue: toast.status })}
                      </span>
                    )}
                    <Link
                      to={`/w/${toast.workspaceId}/compute?job=${encodeURIComponent(toast.jobId)}`}
                      onClick={() => dismissComputeToast(toast.id)}
                      className="text-accent-primary hover:underline font-medium"
                    >
                      {t("computeToast.view")}
                    </Link>
                  </div>
                </div>
              </div>
              <button
                type="button"
                aria-label={t("actions.close")}
                onClick={() => dismissComputeToast(toast.id)}
                className="inline-flex h-8 w-8 -mr-1.5 -mt-1 items-center justify-center rounded-md text-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function SidebarLink({
  to,
  end,
  collapsed,
  touch,
  icon,
  label,
  compact,
  badge,
}: {
  to: string;
  end?: boolean;
  collapsed: boolean;
  touch?: boolean;
  icon: ReactNode;
  label: string;
  compact?: boolean;
  badge?: string;
}) {
  return (
    <NavLink
      to={to}
      end={end}
      title={collapsed ? label : undefined}
      className={({ isActive }) =>
        cn(
          "flex items-center gap-2 rounded-md transition-colors",
          compact
            ? touch
              ? "h-10 px-2 text-13"
              : "h-7 px-2 text-12"
            : touch
              ? "h-11 px-2.5 text-13"
              : "h-8 px-2 text-13",
          collapsed && "justify-center px-0",
          isActive
            ? "bg-accent-subtle text-accent-primary font-medium"
            : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
        )
      }
    >
      <span className="shrink-0 relative">
        {icon}
        {collapsed && badge && (
          <span
            aria-hidden="true"
            className="absolute -top-0.5 -right-0.5 h-1.5 w-1.5 rounded-full bg-danger-primary"
          />
        )}
      </span>
      {!collapsed && <span className="truncate flex-1">{label}</span>}
      {!collapsed && badge && (
        <span className="ml-auto inline-flex h-4 min-w-[16px] shrink-0 items-center justify-center rounded-full bg-danger-primary px-1 text-[10px] font-semibold leading-none text-on-color tabular-nums">
          {badge}
        </span>
      )}
    </NavLink>
  );
}
