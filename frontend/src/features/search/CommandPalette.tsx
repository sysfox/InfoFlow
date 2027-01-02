import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Command } from "cmdk";
import {
  Check,
  CircleDot,
  Contrast,
  FileText,
  FolderKanban,
  Globe,
  HardDrive,
  Home,
  Key,
  Languages,
  Layers,
  Lock,
  MessageSquare,
  Monitor,
  Moon,
  Palette,
  Printer,
  Search,
  Server,
  Settings,
  Sparkles,
  Sun,
  UserCog,
  Users,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { useTheme, type ThemePreference } from "../../hooks/useTheme";
import { useLanguage } from "../../i18n/useLanguage";
import type { LanguagePreference } from "../../i18n/types";
import type { Project, Workspace } from "../../types/api";
import { Spinner, cn } from "../../components/ui";

export interface CommandPaletteProps {
  open: boolean;
  onClose: () => void;
  workspaceId: string;
  projectId?: string;
}

interface SearchIssueHit {
  id: string;
  project_id: string;
  project_identifier: string;
  sequence_id: number;
  identifier: string;
  title: string;
  priority: string;
  state_id: string;
  state_name: string;
  state_color: string;
  state_group: string;
  updated_at: string;
}

interface SearchPageHit {
  id: string;
  project_id: string | null;
  title: string;
  snippet: string;
  is_locked: boolean;
  updated_at: string;
}

interface SearchChannelMessageHit {
  id: string;
  channel_id: string;
  channel_name: string;
  project_id: string | null;
  author_name: string;
  snippet: string;
  updated_at: string;
}

interface SearchApiResponse {
  issues: SearchIssueHit[];
  pages: SearchPageHit[];
  channel_messages?: SearchChannelMessageHit[];
}

function stripMarkdownSnippet(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/\|(?:\s*:?-{3,}:?\s*\|)+/g, " ")
    .replace(/^#{1,6}\s+/gm, "")
    .replace(/[`*_~>|]/g, " ")
    .replace(/\s+/g, " ")
    .trim();
}

export function CommandPalette({
  open,
  onClose,
  workspaceId,
  projectId,
}: CommandPaletteProps) {
  const { t } = useTranslation("common");
  const { user } = useAuth();
  const isSystemAdmin = user?.is_system_admin === true;
  const navigate = useNavigate();
  const { theme, setTheme } = useTheme();
  const { language, setLanguage } = useLanguage();

  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [scopeToProject, setScopeToProject] = useState(Boolean(projectId));
  const [mounted, setMounted] = useState(open);
  const [dataState, setDataState] = useState<"open" | "closing">(open ? "open" : "closing");
  const [isMobile, setIsMobile] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia("(max-width: 639px)").matches
      : false
  );
  const exitTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia("(max-width: 639px)");
    const onChange = (e: MediaQueryListEvent) => setIsMobile(e.matches);
    setIsMobile(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  // Reset input, scope & handle mount/exit transition
  useEffect(() => {
    if (exitTimerRef.current !== null) {
      window.clearTimeout(exitTimerRef.current);
      exitTimerRef.current = null;
    }

    if (open) {
      setScopeToProject(Boolean(projectId));
      setMounted(true);
      setDataState("open");
      return;
    }

    if (mounted) {
      setDataState("closing");
      const reduced =
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      exitTimerRef.current = window.setTimeout(() => {
        exitTimerRef.current = null;
        setMounted(false);
        setQuery("");
        setDebouncedQuery("");
      }, reduced ? 80 : 180);
    }
  }, [open, mounted, projectId]);

  useEffect(() => {
    return () => {
      if (exitTimerRef.current !== null) {
        window.clearTimeout(exitTimerRef.current);
        exitTimerRef.current = null;
      }
    };
  }, []);

  // Close on Escape
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  // Debounce live search query
  useEffect(() => {
    const trimmed = query.trim();
    if (!trimmed) {
      setDebouncedQuery("");
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmed);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [query]);

  const workspacesQuery = useQuery({
    queryKey: ["workspaces"],
    queryFn: async () => {
      const res = await api.getList<Workspace>("/api/v1/workspaces");
      return res.data ?? [];
    },
    enabled: Boolean(open),
    staleTime: 60_000,
  });

  const projectsQuery = useQuery({
    queryKey: ["projects", workspaceId],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${workspaceId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(open && workspaceId),
    staleTime: 30_000,
  });

  const activeWorkspace = (workspacesQuery.data ?? []).find((w) => w.id === workspaceId);
  const canAccessWorkspaceTools = Boolean(activeWorkspace && activeWorkspace.role !== "guest");

  const effectiveProjectScope = scopeToProject && projectId ? projectId : undefined;

  const searchQuery = useQuery({
    queryKey: ["workspace-search", workspaceId, effectiveProjectScope ?? "all", debouncedQuery],
    queryFn: () =>
      api.getData<SearchApiResponse>(`/api/v1/workspaces/${workspaceId}/search`, {
        q: debouncedQuery,
        project_id: effectiveProjectScope,
      }),
    enabled: Boolean(open && workspaceId && debouncedQuery.length > 0),
    staleTime: 10_000,
  });

  const qLower = query.trim().toLowerCase();

  const quickJumpItems = useMemo(() => {
    const projects = projectsQuery.data ?? [];
    const items: {
      id: string;
      label: string;
      sub?: string;
      keywords: string;
      icon: typeof FolderKanban;
      to: string;
    }[] = [];

    if (projectId) {
      items.push(
        {
          id: "proj-issues",
          label: t("commandPalette.items.currentProjectIssues"),
          keywords: t("commandPalette.keywords.issues"),
          icon: CircleDot,
          to: `/w/${workspaceId}/projects/${projectId}/issues`,
        },
        {
          id: "proj-cycles",
          label: t("commandPalette.items.currentProjectCycles"),
          keywords: t("commandPalette.keywords.cycles"),
          icon: Contrast,
          to: `/w/${workspaceId}/projects/${projectId}/cycles`,
        },
        {
          id: "proj-modules",
          label: t("commandPalette.items.currentProjectModules"),
          keywords: t("commandPalette.keywords.modules"),
          icon: Layers,
          to: `/w/${workspaceId}/projects/${projectId}/modules`,
        },
        {
          id: "proj-pages",
          label: t("commandPalette.items.currentProjectPages"),
          keywords: t("commandPalette.keywords.projectPages"),
          icon: FileText,
          to: `/w/${workspaceId}/projects/${projectId}/pages`,
        },
        {
          id: "proj-settings",
          label: t("commandPalette.items.currentProjectSettings"),
          keywords: t("commandPalette.keywords.projectSettings"),
          icon: Settings,
          to: `/w/${workspaceId}/projects/${projectId}/settings`,
        }
      );
    }

    for (const p of projects) {
      items.push({
        id: `project-${p.id}`,
        label: p.name,
        sub: p.identifier,
        keywords: `${p.name} ${p.identifier} ${t("commandPalette.keywords.project")}`,
        icon: FolderKanban,
        to: `/w/${workspaceId}/projects/${p.id}/issues`,
      });
    }

    items.push({
      id: "ws-overview",
      label: t("commandPalette.items.workspaceOverview"),
      keywords: t("commandPalette.keywords.workspaceOverview"),
      icon: Home,
      to: `/w/${workspaceId}`,
    });

    if (canAccessWorkspaceTools) {
      items.push(
        {
          id: "ws-nodes",
          label: t("commandPalette.items.nodes"),
          keywords: t("commandPalette.keywords.nodes"),
          icon: Server,
          to: `/w/${workspaceId}/nodes`,
        },
        {
          id: "ws-printers",
          label: t("commandPalette.items.printers"),
          keywords: t("commandPalette.keywords.printers"),
          icon: Printer,
          to: `/w/${workspaceId}/printers`,
        },
        {
          id: "ws-pages",
          label: t("commandPalette.items.workspacePages"),
          keywords: t("commandPalette.keywords.workspacePages"),
          icon: FileText,
          to: `/w/${workspaceId}/pages`,
        }
      );
    }

    items.push(
      {
        id: "ws-settings",
        label: t("commandPalette.items.workspaceSettings"),
        keywords: t("commandPalette.keywords.workspaceSettings"),
        icon: Settings,
        to: `/w/${workspaceId}/settings`,
      },
      {
        id: "ws-members",
        label: t("commandPalette.items.workspaceMembers"),
        keywords: t("commandPalette.keywords.workspaceMembers"),
        icon: Users,
        to: `/w/${workspaceId}/settings?tab=members`,
      },
      ...(canAccessWorkspaceTools
        ? [
            {
              id: "ws-projects-settings",
              label: t("commandPalette.items.projectSettingsHub"),
              keywords: t("commandPalette.keywords.projectSettingsHub"),
              icon: FolderKanban,
              to: `/w/${workspaceId}/settings?tab=projects`,
            },
          ]
        : []),
      {
        id: "acct-profile",
        label: t("commandPalette.items.profileSettings"),
        keywords: t("commandPalette.keywords.profileSettings"),
        icon: UserCog,
        to: `/w/${workspaceId}/settings?tab=profile`,
      },
      {
        id: "acct-tokens",
        label: t("commandPalette.items.apiTokens"),
        keywords: t("commandPalette.keywords.apiTokens"),
        icon: Key,
        to: `/w/${workspaceId}/settings?tab=tokens`,
      },
      {
        id: "acct-appearance",
        label: t("commandPalette.items.appearanceSettings"),
        keywords: t("commandPalette.keywords.appearanceSettings"),
        icon: Palette,
        to: `/w/${workspaceId}/settings?tab=appearance`,
      },
      ...(isSystemAdmin
        ? [
            {
              id: "sys-storage",
              label: t("commandPalette.items.storageSettings"),
              keywords: t("commandPalette.keywords.storageSettings"),
              icon: HardDrive,
              to: `/w/${workspaceId}/settings?tab=storage`,
            },
            {
              id: "sys-ai",
              label: t("commandPalette.items.aiSettings"),
              keywords: t("commandPalette.keywords.aiSettings"),
              icon: Sparkles,
              to: `/w/${workspaceId}/settings?tab=ai`,
            },
          ]
        : [])
    );

    if (!qLower) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(qLower) ||
        (item.sub && item.sub.toLowerCase().includes(qLower)) ||
        item.keywords.toLowerCase().includes(qLower)
    );
  }, [projectsQuery.data, workspaceId, projectId, canAccessWorkspaceTools, isSystemAdmin, qLower, t]);

  const themeOptions = useMemo<{ value: ThemePreference; label: string; keywords: string; icon: typeof Sun }[]>(
    () => [
      { value: "light", label: t("theme.lightMode"), keywords: t("commandPalette.keywords.light"), icon: Sun },
      { value: "dark", label: t("theme.darkMode"), keywords: t("commandPalette.keywords.dark"), icon: Moon },
      { value: "system", label: t("theme.followSystem"), keywords: t("commandPalette.keywords.system"), icon: Monitor },
    ],
    [t]
  );

  const languageOptions = useMemo<{ value: LanguagePreference; label: string; keywords: string; icon: typeof Globe }[]>(
    () => [
      { value: "zh-CN", label: t("language.zhCN"), keywords: t("language.keywords.zhCN"), icon: Languages },
      { value: "en", label: t("language.english"), keywords: t("language.keywords.en"), icon: Globe },
      { value: "system", label: t("language.followSystem"), keywords: t("language.keywords.system"), icon: Monitor },
    ],
    [t]
  );

  const themeItems = useMemo(() => {
    if (!qLower) return themeOptions;
    return themeOptions.filter(
      (opt) =>
        opt.label.toLowerCase().includes(qLower) ||
        opt.keywords.toLowerCase().includes(qLower)
    );
  }, [qLower, themeOptions]);

  const languageItems = useMemo(() => {
    if (!qLower) return languageOptions;
    return languageOptions.filter(
      (opt) =>
        opt.label.toLowerCase().includes(qLower) ||
        opt.keywords.toLowerCase().includes(qLower)
    );
  }, [qLower, languageOptions]);

  const issueHits = debouncedQuery ? (searchQuery.data?.issues ?? []) : [];
  const pageHits = debouncedQuery ? (searchQuery.data?.pages ?? []) : [];
  const channelHits = debouncedQuery ? (searchQuery.data?.channel_messages ?? []) : [];
  const isSearching = Boolean(
    query.trim() && (query.trim() !== debouncedQuery || searchQuery.isFetching)
  );
  const hasAnyResults =
    quickJumpItems.length > 0 ||
    issueHits.length > 0 ||
    pageHits.length > 0 ||
    channelHits.length > 0 ||
    themeItems.length > 0 ||
    languageItems.length > 0;

  if (!mounted) return null;

  const runAndClose = (fn: () => void) => {
    fn();
    onClose();
  };

  const isOpen = dataState === "open";
  return (
    <div
      data-state={dataState}
      className={cn(
        "fixed inset-0 z-50 flex items-start justify-center pt-0 sm:pt-[12dvh] px-0 sm:px-4",
        !isOpen && "pointer-events-none"
      )}
      role={isOpen ? "dialog" : undefined}
      aria-modal={isOpen ? "true" : undefined}
      aria-hidden={!isOpen ? "true" : undefined}
      aria-label={isOpen ? t("commandPalette.ariaLabel") : undefined}
      inert={!isOpen}
    >
      {/* Backdrop */}
      <div
        data-state={dataState}
        className="if-cmdk-backdrop fixed inset-0 bg-backdrop backdrop-blur-[2px]"
        onClick={onClose}
        aria-hidden="true"
      />

      {/* Palette container */}
      <div
        data-state={dataState}
        className="if-cmdk-panel relative z-10 w-full max-w-2xl overflow-hidden rounded-b-2xl rounded-t-none sm:rounded-xl bg-surface-1 border-b sm:border border-subtle shadow-overlay-200 pt-[env(safe-area-inset-top)] sm:pt-0"
      >
        <Command shouldFilter={false} loop className="flex flex-col">
          {/* Search input header */}
          <div className="flex items-center gap-2 sm:gap-2.5 px-3 sm:px-4 h-13 sm:h-12 border-b border-subtle shrink-0">
            <Search className="h-4 w-4 text-icon-tertiary shrink-0" />
            <Command.Input
              autoFocus
              value={query}
              onValueChange={setQuery}
              placeholder={
                isMobile
                  ? t("commandPalette.placeholderShort")
                  : t("commandPalette.placeholder")
              }
              className="flex-1 min-w-0 bg-transparent text-14 text-primary placeholder:text-placeholder outline-none"
            />
            {isSearching && <Spinner size="xs" label={t("commandPalette.searching")} />}
            {projectId && (
              <button
                type="button"
                onClick={() => setScopeToProject((v) => !v)}
                className={cn(
                  "rounded-md border px-2 h-8 sm:h-auto sm:py-0.5 text-11 font-medium transition-colors shrink-0 inline-flex items-center",
                  scopeToProject
                    ? "border-accent-strong/50 bg-accent-subtle text-accent-primary"
                    : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                )}
                title={t("commandPalette.toggleScope")}
              >
                {scopeToProject ? t("commandPalette.scopeProject") : t("commandPalette.scopeWorkspace")}
              </button>
            )}
            <kbd className="hidden sm:inline-flex items-center rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-10 font-code text-tertiary">
              ESC
            </kbd>
            <button
              type="button"
              onClick={onClose}
              aria-label={t("actions.close")}
              className="if-touch-target sm:hidden inline-flex h-10 w-10 -mr-1.5 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover shrink-0"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          {/* Results list */}
          <Command.List className="max-h-[calc(100dvh-5.5rem-env(safe-area-inset-top))] sm:max-h-[60dvh] overflow-y-auto overscroll-contain scrollbar-sm p-2 pb-[max(0.75rem,env(safe-area-inset-bottom))] space-y-2 scroll-pb-4">
            {!hasAnyResults && !isSearching && (
              <div className="py-10 text-center text-13 text-tertiary">
                {t("commandPalette.noResults", { query: query.trim() })}
              </div>
            )}

            {/* Quick Jump */}
            {quickJumpItems.length > 0 && (
              <Command.Group
                heading={t("commandPalette.groups.quickJump")}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {quickJumpItems.map((item) => {
                  const Icon = item.icon;
                  return (
                    <Command.Item
                      key={item.id}
                      value={item.id}
                      onSelect={() => runAndClose(() => navigate(item.to))}
                      className="flex items-center justify-between gap-2 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2.5 sm:py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                    >
                      <div className="flex items-center gap-2.5 min-w-0">
                        <Icon className="h-4 w-4 text-icon-tertiary shrink-0" />
                        <span className="truncate">{item.label}</span>
                      </div>
                      {item.sub && (
                        <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary shrink-0">
                          {item.sub}
                        </span>
                      )}
                    </Command.Item>
                  );
                })}
              </Command.Group>
            )}

            {/* Matching Issues */}
            {issueHits.length > 0 && (
              <Command.Group
                heading={t("commandPalette.groups.issues")}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {issueHits.map((issue) => (
                  <Command.Item
                    key={`issue-${issue.id}`}
                    value={`issue-${issue.id}`}
                    onSelect={() =>
                      runAndClose(() =>
                        navigate(
                          `/w/${workspaceId}/projects/${issue.project_id}/issues?issue=${issue.id}`
                        )
                      )
                    }
                    className="flex items-center justify-between gap-3 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                  >
                    <div className="flex items-center gap-2 min-w-0 flex-1">
                      <span
                        className="h-2.5 w-2.5 rounded-full shrink-0"
                        style={{ backgroundColor: issue.state_color || "var(--txt-tertiary)" }}
                        title={issue.state_name}
                      />
                      <span className="font-code text-11 text-tertiary shrink-0">
                        {issue.identifier}
                      </span>
                      <span className="truncate">{issue.title}</span>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      <span className="hidden sm:inline text-11 text-tertiary">
                        {issue.state_name}
                      </span>
                      <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 text-secondary">
                        {t(`priorities.${issue.priority}` as "priorities.none", {
                          defaultValue: issue.priority,
                        })}
                      </span>
                    </div>
                  </Command.Item>
                ))}
              </Command.Group>
            )}

            {/* Matching Pages */}
            {pageHits.length > 0 && (
              <Command.Group
                heading={t("commandPalette.groups.pages")}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {pageHits.map((page) => (
                  <Command.Item
                    key={`page-${page.id}`}
                    value={`page-${page.id}`}
                    onSelect={() =>
                      runAndClose(() =>
                        navigate(
                          page.project_id
                            ? `/w/${workspaceId}/projects/${page.project_id}/pages?page=${page.id}`
                            : `/w/${workspaceId}/pages?page=${page.id}`
                        )
                      )
                    }
                    className="flex items-start gap-2.5 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                  >
                    <FileText className="h-4 w-4 mt-0.5 text-icon-tertiary shrink-0" />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate font-medium">{page.title}</span>
                        {page.is_locked && (
                          <Lock className="h-3 w-3 text-warning-primary shrink-0" />
                        )}
                        <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 text-tertiary shrink-0">
                          {page.project_id
                            ? t("commandPalette.scopeBadges.project")
                            : t("commandPalette.scopeBadges.workspace")}
                        </span>
                      </div>
                      {page.snippet && (
                        <p className="mt-0.5 text-11 text-tertiary line-clamp-1">
                          {stripMarkdownSnippet(page.snippet)}
                        </p>
                      )}
                    </div>
                  </Command.Item>
                ))}
              </Command.Group>
            )}

            {/* Matching Channel Messages */}
            {channelHits.length > 0 && (
              <Command.Group
                heading={t("nav.channels", { defaultValue: "Channels" })}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {channelHits.map((msg) => (
                  <Command.Item
                    key={`chmsg-${msg.id}`}
                    value={`chmsg-${msg.id}`}
                    onSelect={() =>
                      runAndClose(() =>
                        navigate(`/w/${workspaceId}/channels?channel=${encodeURIComponent(msg.channel_id)}`)
                      )
                    }
                    className="flex items-start gap-2.5 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                  >
                    <MessageSquare className="h-4 w-4 mt-0.5 text-icon-tertiary shrink-0" />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate font-medium">#{msg.channel_name}</span>
                        {msg.author_name && (
                          <span className="text-11 text-tertiary truncate">{msg.author_name}</span>
                        )}
                      </div>
                      {msg.snippet && (
                        <p className="mt-0.5 text-11 text-tertiary line-clamp-1">
                          {stripMarkdownSnippet(msg.snippet)}
                        </p>
                      )}
                    </div>
                  </Command.Item>
                ))}
              </Command.Group>
            )}

            {/* Theme switcher */}
            {themeItems.length > 0 && (
              <Command.Group
                heading={t("commandPalette.groups.appearance")}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {themeItems.map((opt) => {
                  const Icon = opt.icon;
                  const active = theme === opt.value;
                  return (
                    <Command.Item
                      key={`theme-${opt.value}`}
                      value={`theme-${opt.value}`}
                      onSelect={() => runAndClose(() => setTheme(opt.value))}
                      className="flex items-center justify-between gap-2 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2.5 sm:py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                    >
                      <div className="flex items-center gap-2.5">
                        <Icon className="h-4 w-4 text-icon-tertiary shrink-0" />
                        <span>{t("theme.switchTo", { label: opt.label })}</span>
                      </div>
                      {active && <Check className="h-4 w-4 text-accent-primary shrink-0" />}
                    </Command.Item>
                  );
                })}
              </Command.Group>
            )}

            {/* Language switcher */}
            {languageItems.length > 0 && (
              <Command.Group
                heading={t("commandPalette.groups.language")}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {languageItems.map((opt) => {
                  const Icon = opt.icon;
                  const active = language === opt.value;
                  return (
                    <Command.Item
                      key={`lang-${opt.value}`}
                      value={`lang-${opt.value}`}
                      onSelect={() => runAndClose(() => setLanguage(opt.value))}
                      className="flex items-center justify-between gap-2 rounded-lg px-2.5 min-h-[44px] sm:min-h-0 py-2.5 sm:py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                    >
                      <div className="flex items-center gap-2.5">
                        <Icon className="h-4 w-4 text-icon-tertiary shrink-0" />
                        <span>{t("language.switchCommand", { label: opt.label })}</span>
                      </div>
                      {active && <Check className="h-4 w-4 text-accent-primary shrink-0" />}
                    </Command.Item>
                  );
                })}
              </Command.Group>
            )}
          </Command.List>

          {debouncedQuery && (
            <div className="flex items-center justify-end px-4 py-2 border-t border-subtle bg-layer-1 text-11 text-tertiary shrink-0">
              <span>
                {t("commandPalette.hints.resultSummary", {
                  issues: issueHits.length,
                  pages: pageHits.length,
                })}
              </span>
            </div>
          )}
        </Command>
      </div>
    </div>
  );
}
