import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  ChevronsUpDown,
  CircleDot,
  Contrast,
  FileText,
  FolderKanban,
  Home,
  Layers,
  LogOut,
  Menu,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Search,
  Server,
  Settings,
  Sun,
  X,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { useRealtime } from "../../hooks/useRealtime";
import { useTheme } from "../../hooks/useTheme";
import type { Project, Workspace } from "../../types/api";
import { Avatar, Button, cn, Input, Modal } from "../ui";

const SIDEBAR_KEY = "infoflow-sidebar-collapsed";

export interface AppShellProps {
  onOpenCommandPalette?: () => void;
  children?: ReactNode;
}

export function AppShell({ onOpenCommandPalette, children }: AppShellProps) {
  const { wsId, projId } = useParams<{ wsId: string; projId?: string }>();
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user, logout } = useAuth();
  const { isDark, toggleTheme } = useTheme();
  const { status: realtimeStatus } = useRealtime(wsId);

  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SIDEBAR_KEY) === "1";
    } catch {
      return false;
    }
  });
  const [mobileOpen, setMobileOpen] = useState(false);
  const [wsMenuOpen, setWsMenuOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>({});
  const [createProjectOpen, setCreateProjectOpen] = useState(false);
  const [createWsOpen, setCreateWsOpen] = useState(false);

  const [newProjName, setNewProjName] = useState("");
  const [newProjIdent, setNewProjIdent] = useState("");
  const [newProjIdentEdited, setNewProjIdentEdited] = useState(false);
  const [newProjError, setNewProjError] = useState("");

  const [newWsName, setNewWsName] = useState("");
  const [newWsSlug, setNewWsSlug] = useState("");
  const [newWsError, setNewWsError] = useState("");

  const wsMenuRef = useRef<HTMLDivElement>(null);
  const userMenuRef = useRef<HTMLDivElement>(null);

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

  const workspaces = workspacesQuery.data ?? [];
  const projects = projectsQuery.data ?? [];
  const activeWorkspace = wsId ? workspaces.find((w) => w.id === wsId) : workspaces[0];
  const activeProject = projects.find((p) => p.id === projId);
  const canAccessWorkspaceTools = Boolean(activeWorkspace && activeWorkspace.role !== "guest");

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
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        onOpenCommandPalette?.();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onOpenCommandPalette]);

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

  const closeCreateProjectModal = () => {
    setCreateProjectOpen(false);
    setNewProjName("");
    setNewProjIdent("");
    setNewProjIdentEdited(false);
    setNewProjError("");
  };

  const createProjectMutation = useMutation({
    mutationFn: (payload: { name: string; identifier: string }) =>
      api.postData<Project>(`/api/v1/workspaces/${wsId}/projects`, payload),
    onSuccess: (project) => {
      void queryClient.invalidateQueries({ queryKey: ["projects", wsId] });
      closeCreateProjectModal();
      setExpandedProjects((prev) => ({ ...prev, [project.id]: true }));
      navigate(`/w/${wsId}/projects/${project.id}/issues`);
    },
    onError: (err) => {
      setNewProjError(err instanceof ApiError ? err.message : "Failed to create project");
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
      setNewWsError(err instanceof ApiError ? err.message : "Failed to create workspace");
    },
  });

  const handleLogout = async () => {
    await logout();
    navigate("/login", { replace: true });
  };

  const realtimeColor =
    realtimeStatus === "connected"
      ? "bg-success-primary"
      : realtimeStatus === "connecting"
        ? "bg-warning-primary"
        : "bg-icon-placeholder";

  const sidebarContent = (
    <div className="flex h-full flex-col bg-surface-2 border-r border-subtle">
      {/* Workspace switcher + collapse toggle */}
      <div className="flex h-12 items-center justify-between gap-1 px-2.5 border-b border-subtle shrink-0">
        <div ref={wsMenuRef} className="relative flex-1 min-w-0">
          <button
            type="button"
            onClick={() => setWsMenuOpen((o) => !o)}
            className={cn(
              "flex w-full items-center gap-2 rounded-md px-1.5 py-1 text-left transition-colors",
              "hover:bg-layer-transparent-hover",
              collapsed && "justify-center px-0"
            )}
            aria-expanded={wsMenuOpen}
            aria-label="Switch workspace"
          >
            <Avatar
              name={activeWorkspace?.name ?? "InfoFlow"}
              color="var(--bg-accent-primary)"
              size="md"
              shape="square"
            />
            {!collapsed && (
              <>
                <span className="truncate text-13 font-semibold text-primary flex-1">
                  {activeWorkspace?.name ?? "InfoFlow"}
                </span>
                <ChevronsUpDown className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
              </>
            )}
          </button>

          {wsMenuOpen && (
            <div className="absolute left-0 top-full z-40 mt-1 w-60 rounded-lg bg-surface-1 border border-subtle shadow-overlay-200 p-1">
              <div className="px-2 py-1.5 text-11 font-medium text-tertiary uppercase tracking-wider">
                Workspaces
              </div>
              <div className="max-h-56 overflow-y-auto scrollbar-sm">
                {workspaces.map((ws) => (
                  <button
                    key={ws.id}
                    type="button"
                    onClick={() => {
                      setWsMenuOpen(false);
                      navigate(`/w/${ws.id}`);
                    }}
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-13 text-primary hover:bg-layer-transparent-hover transition-colors"
                  >
                    <Avatar name={ws.name} size="sm" shape="square" />
                    <span className="truncate flex-1 text-left">{ws.name}</span>
                    {ws.id === activeWorkspace?.id && (
                      <Check className="h-3.5 w-3.5 text-accent-primary shrink-0" />
                    )}
                  </button>
                ))}
              </div>
              <div className="my-1 border-t border-subtle" />
              <button
                type="button"
                onClick={() => {
                  setWsMenuOpen(false);
                  setCreateWsOpen(true);
                }}
                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>Create workspace</span>
              </button>
            </div>
          )}
        </div>

        <button
          type="button"
          onClick={() => setMobileOpen(false)}
          aria-label="Close navigation"
          className="lg:hidden rounded-md p-1 text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover"
        >
          <X className="h-4 w-4" />
        </button>

        {!collapsed && (
          <button
            type="button"
            onClick={toggleCollapsed}
            title="Collapse sidebar"
            aria-label="Collapse sidebar"
            className="hidden lg:inline-flex rounded-md p-1 text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors"
          >
            <PanelLeftClose className="h-4 w-4" />
          </button>
        )}
      </div>

      {/* Search trigger */}
      <div className="px-2.5 pt-2.5 pb-1.5 shrink-0">
        <button
          type="button"
          onClick={() => onOpenCommandPalette?.()}
          className={cn(
            "flex w-full items-center gap-2 rounded-md bg-layer-1 border border-subtle px-2.5 h-8 text-12 text-tertiary",
            "hover:border-strong hover:text-secondary transition-colors",
            collapsed && "justify-center px-0"
          )}
          title="Search (Ctrl+K)"
          aria-label="Open command palette"
        >
          <Search className="h-3.5 w-3.5 shrink-0" />
          {!collapsed && (
            <>
              <span className="flex-1 text-left truncate">Search...</span>
              <kbd className="rounded border border-subtle bg-surface-1 px-1 py-0.5 text-10 font-code text-tertiary">
                Ctrl K
              </kbd>
            </>
          )}
        </button>
      </div>

      {/* Primary workspace navigation */}
      <nav className="flex-1 overflow-y-auto scrollbar-sm px-2 py-1.5 space-y-4">
        {wsId && (
          <div className="space-y-0.5">
            <SidebarLink to={`/w/${wsId}`} end collapsed={collapsed} icon={<Home className="h-4 w-4" />} label="Overview" />
            {canAccessWorkspaceTools && (
              <>
                <SidebarLink
                  to={`/w/${wsId}/nodes`}
                  collapsed={collapsed}
                  icon={<Server className="h-4 w-4" />}
                  label="Nodes"
                />
                <SidebarLink
                  to={`/w/${wsId}/pages`}
                  collapsed={collapsed}
                  icon={<FileText className="h-4 w-4" />}
                  label="Pages"
                />
              </>
            )}
            <SidebarLink
              to={`/w/${wsId}/settings`}
              collapsed={collapsed}
              icon={<Settings className="h-4 w-4" />}
              label="Settings"
            />
          </div>
        )}

        {/* Projects list */}
        {wsId && (
          <div>
            {!collapsed && (
              <div className="flex items-center justify-between px-2 mb-1">
                <span className="text-11 font-medium text-tertiary uppercase tracking-wider">
                  Projects
                </span>
                {canAccessWorkspaceTools && (
                  <button
                    type="button"
                    onClick={() => setCreateProjectOpen(true)}
                    title="New project"
                    aria-label="New project"
                    className="rounded p-0.5 text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors"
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
                    <div className="flex items-center group">
                      <button
                        type="button"
                        onClick={() => {
                          if (collapsed) {
                            navigate(`/w/${wsId}/projects/${project.id}/issues`);
                            return;
                          }
                          setExpandedProjects((prev) => ({
                            ...prev,
                            [project.id]: !prev[project.id],
                          }));
                        }}
                        title={collapsed ? project.name : undefined}
                        className={cn(
                          "flex w-full items-center gap-2 rounded-md px-2 h-8 text-13 transition-colors",
                          isActiveProj
                            ? "text-primary font-medium bg-layer-transparent-selected"
                            : "text-secondary hover:text-primary hover:bg-layer-transparent-hover",
                          collapsed && "justify-center px-0"
                        )}
                      >
                        <span className="flex h-4 w-4 items-center justify-center rounded bg-accent-subtle text-accent-primary text-[9px] font-bold shrink-0">
                          {project.identifier.slice(0, 2)}
                        </span>
                        {!collapsed && (
                          <>
                            <span className="truncate flex-1 text-left">{project.name}</span>
                            {isExpanded ? (
                              <ChevronDown className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
                            ) : (
                              <ChevronRight className="h-3.5 w-3.5 text-icon-tertiary shrink-0 opacity-0 group-hover:opacity-100" />
                            )}
                          </>
                        )}
                      </button>
                    </div>

                    {!collapsed && isExpanded && (
                      <div className="mt-0.5 ml-3 pl-2.5 border-l border-subtle space-y-0.5">
                        <SidebarLink
                          to={`/w/${wsId}/projects/${project.id}/issues`}
                          collapsed={false}
                          icon={<CircleDot className="h-3.5 w-3.5" />}
                          label="Issues"
                          compact
                        />
                        <SidebarLink
                          to={`/w/${wsId}/projects/${project.id}/cycles`}
                          collapsed={false}
                          icon={<Contrast className="h-3.5 w-3.5" />}
                          label="Cycles"
                          compact
                        />
                        <SidebarLink
                          to={`/w/${wsId}/projects/${project.id}/modules`}
                          collapsed={false}
                          icon={<Layers className="h-3.5 w-3.5" />}
                          label="Modules"
                          compact
                        />
                        <SidebarLink
                          to={`/w/${wsId}/projects/${project.id}/pages`}
                          collapsed={false}
                          icon={<FileText className="h-3.5 w-3.5" />}
                          label="Pages"
                          compact
                        />
                        <SidebarLink
                          to={`/w/${wsId}/projects/${project.id}/settings`}
                          collapsed={false}
                          icon={<Settings className="h-3.5 w-3.5" />}
                          label="Settings"
                          compact
                        />
                      </div>
                    )}
                  </div>
                );
              })}

              {!collapsed && projects.length === 0 && !projectsQuery.isLoading && (
                canAccessWorkspaceTools ? (
                  <button
                    type="button"
                    onClick={() => setCreateProjectOpen(true)}
                    className="flex w-full items-center gap-2 rounded-md px-2 py-2 text-12 text-tertiary hover:text-primary hover:bg-layer-transparent-hover border border-dashed border-subtle transition-colors"
                  >
                    <FolderKanban className="h-3.5 w-3.5 shrink-0" />
                    <span>Create your first project</span>
                  </button>
                ) : (
                  <p className="px-2 py-2 text-12 text-tertiary">No accessible projects</p>
                )
              )}
            </div>
          </div>
        )}
      </nav>

      {/* Bottom footer: expand toggle, theme toggle, user menu */}
      <div className="border-t border-subtle p-2 space-y-1 shrink-0">
        {collapsed && (
          <button
            type="button"
            onClick={toggleCollapsed}
            title="Expand sidebar"
            aria-label="Expand sidebar"
            className="hidden lg:flex w-full items-center justify-center rounded-md h-8 text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors"
          >
            <PanelLeftOpen className="h-4 w-4" />
          </button>
        )}

        <div className={cn("flex items-center gap-1", collapsed ? "flex-col" : "justify-between")}>
          <div ref={userMenuRef} className={cn("relative min-w-0", collapsed ? "" : "flex-1")}>
            <button
              type="button"
              onClick={() => setUserMenuOpen((o) => !o)}
              className={cn(
                "flex w-full items-center gap-2 rounded-md px-1.5 h-8 text-left hover:bg-layer-transparent-hover transition-colors",
                collapsed && "justify-center px-0"
              )}
              aria-expanded={userMenuOpen}
              aria-label="User menu"
            >
              <Avatar name={user?.name} color={user?.avatar_color} size="md" />
              {!collapsed && (
                <span className="truncate text-12 font-medium text-primary flex-1">
                  {user?.name ?? user?.email}
                </span>
              )}
            </button>

            {userMenuOpen && (
              <div
                className={cn(
                  "absolute bottom-full z-40 mb-1 w-56 rounded-lg bg-surface-1 border border-subtle shadow-overlay-200 p-1",
                  collapsed ? "left-0" : "left-0"
                )}
              >
                <div className="px-2.5 py-2 border-b border-subtle mb-1">
                  <p className="text-13 font-medium text-primary truncate">{user?.name}</p>
                  <p className="text-11 text-tertiary truncate">{user?.email}</p>
                </div>
                {wsId && (
                  <Link
                    to={`/w/${wsId}/settings`}
                    onClick={() => setUserMenuOpen(false)}
                    className="flex items-center gap-2 rounded-md px-2.5 py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                  >
                    <Settings className="h-3.5 w-3.5" />
                    <span>Account &amp; settings</span>
                  </Link>
                )}
                <button
                  type="button"
                  onClick={toggleTheme}
                  className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-13 text-secondary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
                >
                  {isDark ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
                  <span>Switch to {isDark ? "light" : "dark"} mode</span>
                </button>
                <div className="my-1 border-t border-subtle" />
                <button
                  type="button"
                  onClick={() => void handleLogout()}
                  className="flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-13 text-danger-primary hover:bg-danger-subtle transition-colors"
                >
                  <LogOut className="h-3.5 w-3.5" />
                  <span>Sign out</span>
                </button>
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={toggleTheme}
            title={isDark ? "Switch to light mode" : "Switch to dark mode"}
            aria-label={isDark ? "Switch to light mode" : "Switch to dark mode"}
            className="inline-flex h-8 w-8 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
          >
            {isDark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
          </button>
        </div>
      </div>
    </div>
  );

  return (
    <div className="flex h-screen w-full overflow-hidden bg-canvas text-primary">
      {/* Desktop sidebar */}
      <aside
        className={cn(
          "hidden lg:block h-full shrink-0 transition-[width] duration-150 ease-out",
          collapsed ? "w-14" : "w-60"
        )}
      >
        {sidebarContent}
      </aside>

      {/* Mobile sidebar drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 lg:hidden flex">
          <div
            className="fixed inset-0 bg-backdrop backdrop-blur-[1px]"
            onClick={() => setMobileOpen(false)}
            aria-hidden="true"
          />
          <aside className="relative z-10 h-full w-64 max-w-[85vw]">{sidebarContent}</aside>
        </div>
      )}

      {/* Main area */}
      <div className="flex flex-1 flex-col min-w-0 h-full">
        {/* Compact top header bar */}
        <header className="flex h-12 items-center justify-between gap-3 px-4 border-b border-subtle bg-surface-1 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <button
              type="button"
              onClick={() => setMobileOpen(true)}
              aria-label="Open navigation"
              className="lg:hidden rounded-md p-1.5 text-icon-secondary hover:bg-layer-transparent-hover"
            >
              <Menu className="h-4 w-4" />
            </button>
            <div className="flex items-center gap-1.5 text-13 min-w-0">
              <span className="font-medium text-secondary truncate">
                {activeWorkspace?.name ?? "InfoFlow"}
              </span>
              {activeProject && (
                <>
                  <span className="text-tertiary">/</span>
                  <span className="font-semibold text-primary truncate">{activeProject.name}</span>
                  <span className="hidden sm:inline rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary">
                    {activeProject.identifier}
                  </span>
                </>
              )}
            </div>
          </div>

          <div className="flex items-center gap-2.5 shrink-0">
            {wsId && (
              <span
                className="inline-flex items-center gap-1.5 text-11 text-tertiary"
                title={`Realtime status: ${realtimeStatus}`}
              >
                <span className={cn("h-1.5 w-1.5 rounded-full", realtimeColor)} />
                <span className="hidden sm:inline capitalize">{realtimeStatus}</span>
              </span>
            )}
          </div>
        </header>

        <main className="flex-1 min-h-0 overflow-y-auto scrollbar-sm bg-canvas">
          {children ?? <Outlet />}
        </main>
      </div>

      {/* Create Project Modal */}
      <Modal
        open={createProjectOpen}
        onClose={closeCreateProjectModal}
        title="Create project"
        description="Projects organize issues, cycles, modules, and pages."
        footer={
          <>
            <Button variant="ghost" onClick={closeCreateProjectModal}>
              Cancel
            </Button>
            <Button
              variant="primary"
              loading={createProjectMutation.isPending}
              onClick={() => {
                setNewProjError("");
                if (!newProjName.trim() || !newProjIdent.trim()) {
                  setNewProjError("Project name and identifier are required.");
                  return;
                }
                createProjectMutation.mutate({
                  name: newProjName.trim(),
                  identifier: newProjIdent.trim().toUpperCase(),
                });
              }}
            >
              Create project
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Input
            id="new-proj-name"
            label="Project name"
            placeholder="Core Platform"
            value={newProjName}
            autoFocus
            onChange={(e) => {
              const val = e.target.value;
              setNewProjName(val);
              if (!newProjIdentEdited) {
                const auto = val
                  .replace(/[^a-zA-Z0-9]/g, "")
                  .slice(0, 4)
                  .toUpperCase();
                setNewProjIdent(auto);
              }
            }}
          />
          <Input
            id="new-proj-ident"
            label="Identifier"
            placeholder="INF"
            hint="2–8 uppercase letters or digits used for issue keys (e.g. INF-12)."
            maxLength={8}
            value={newProjIdent}
            onChange={(e) => {
              const cleaned = e.target.value.toUpperCase().replace(/[^A-Z0-9]/g, "");
              setNewProjIdent(cleaned);
              setNewProjIdentEdited(cleaned.length > 0);
            }}
          />
          {newProjError && <p className="text-12 text-danger-primary">{newProjError}</p>}
        </div>
      </Modal>

      {/* Create Workspace Modal */}
      <Modal
        open={createWsOpen}
        onClose={() => setCreateWsOpen(false)}
        title="Create workspace"
        description="A workspace holds your team's projects, members, and pages."
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateWsOpen(false)}>
              Cancel
            </Button>
            <Button
              variant="primary"
              loading={createWorkspaceMutation.isPending}
              onClick={() => {
                setNewWsError("");
                if (!newWsName.trim() || !newWsSlug.trim()) {
                  setNewWsError("Workspace name and slug are required.");
                  return;
                }
                createWorkspaceMutation.mutate({
                  name: newWsName.trim(),
                  slug: newWsSlug.trim().toLowerCase(),
                });
              }}
            >
              Create workspace
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Input
            id="new-ws-name"
            label="Workspace name"
            placeholder="Acme Engineering"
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
            label="URL slug"
            placeholder="acme-engineering"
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
    </div>
  );
}

function SidebarLink({
  to,
  end,
  collapsed,
  icon,
  label,
  compact,
}: {
  to: string;
  end?: boolean;
  collapsed: boolean;
  icon: ReactNode;
  label: string;
  compact?: boolean;
}) {
  return (
    <NavLink
      to={to}
      end={end}
      title={collapsed ? label : undefined}
      className={({ isActive }) =>
        cn(
          "flex items-center gap-2 rounded-md transition-colors",
          compact ? "h-7 px-2 text-12" : "h-8 px-2 text-13",
          collapsed && "justify-center px-0",
          isActive
            ? "bg-accent-subtle text-accent-primary font-medium"
            : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
        )
      }
    >
      <span className="shrink-0">{icon}</span>
      {!collapsed && <span className="truncate">{label}</span>}
    </NavLink>
  );
}
