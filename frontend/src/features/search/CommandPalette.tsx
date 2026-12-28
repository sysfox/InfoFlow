import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { Command } from "cmdk";
import {
  Check,
  CircleDot,
  Contrast,
  FileText,
  FolderKanban,
  Layers,
  Lock,
  Monitor,
  Moon,
  Search,
  Settings,
  Sun,
} from "lucide-react";
import { api } from "../../api/client";
import { useTheme, type ThemePreference } from "../../hooks/useTheme";
import type { Project } from "../../types/api";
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

interface SearchApiResponse {
  issues: SearchIssueHit[];
  pages: SearchPageHit[];
}

const PRIORITY_LABEL: Record<string, string> = {
  urgent: "紧急",
  high: "高",
  medium: "中",
  low: "低",
  none: "无",
};

const THEME_OPTIONS: { value: ThemePreference; label: string; keywords: string; icon: typeof Sun }[] = [
  { value: "light", label: "浅色模式", keywords: "light theme 浅色 明亮", icon: Sun },
  { value: "dark", label: "深色模式", keywords: "dark theme 深色 暗黑", icon: Moon },
  { value: "system", label: "跟随系统", keywords: "system theme 自动 系统", icon: Monitor },
];

export function CommandPalette({
  open,
  onClose,
  workspaceId,
  projectId,
}: CommandPaletteProps) {
  const navigate = useNavigate();
  const { theme, setTheme } = useTheme();

  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [scopeToProject, setScopeToProject] = useState(Boolean(projectId));

  // Reset input & default scope when opening/closing
  useEffect(() => {
    if (open) {
      setScopeToProject(Boolean(projectId));
    } else {
      setQuery("");
      setDebouncedQuery("");
    }
  }, [open, projectId]);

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

  const projectsQuery = useQuery({
    queryKey: ["projects", workspaceId],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${workspaceId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(open && workspaceId),
    staleTime: 30_000,
  });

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
          label: "当前项目 · 任务",
          keywords: "issues tasks 任务 看板",
          icon: CircleDot,
          to: `/w/${workspaceId}/projects/${projectId}/issues`,
        },
        {
          id: "proj-cycles",
          label: "当前项目 · 迭代",
          keywords: "cycles sprints 迭代 冲刺",
          icon: Contrast,
          to: `/w/${workspaceId}/projects/${projectId}/cycles`,
        },
        {
          id: "proj-modules",
          label: "当前项目 · 模块",
          keywords: "modules features 模块",
          icon: Layers,
          to: `/w/${workspaceId}/projects/${projectId}/modules`,
        },
        {
          id: "proj-pages",
          label: "当前项目 · 文档",
          keywords: "pages docs wiki 项目文档",
          icon: FileText,
          to: `/w/${workspaceId}/projects/${projectId}/pages`,
        },
        {
          id: "proj-settings",
          label: "当前项目 · 设置",
          keywords: "project settings 项目设置",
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
        keywords: `${p.name} ${p.identifier} project 项目`,
        icon: FolderKanban,
        to: `/w/${workspaceId}/projects/${p.id}/issues`,
      });
    }

    items.push(
      {
        id: "ws-pages",
        label: "工作区文档",
        keywords: "workspace pages docs wiki 文档",
        icon: FileText,
        to: `/w/${workspaceId}/pages`,
      },
      {
        id: "ws-settings",
        label: "工作区设置",
        keywords: "workspace settings 成员 令牌 设置",
        icon: Settings,
        to: `/w/${workspaceId}/settings`,
      }
    );

    if (!qLower) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(qLower) ||
        (item.sub && item.sub.toLowerCase().includes(qLower)) ||
        item.keywords.toLowerCase().includes(qLower)
    );
  }, [projectsQuery.data, workspaceId, projectId, qLower]);

  const themeItems = useMemo(() => {
    if (!qLower) return THEME_OPTIONS;
    return THEME_OPTIONS.filter(
      (opt) =>
        opt.label.toLowerCase().includes(qLower) ||
        opt.keywords.toLowerCase().includes(qLower)
    );
  }, [qLower]);

  const issueHits = debouncedQuery ? (searchQuery.data?.issues ?? []) : [];
  const pageHits = debouncedQuery ? (searchQuery.data?.pages ?? []) : [];
  const isSearching = Boolean(
    query.trim() && (query.trim() !== debouncedQuery || searchQuery.isFetching)
  );
  const hasAnyResults =
    quickJumpItems.length > 0 ||
    issueHits.length > 0 ||
    pageHits.length > 0 ||
    themeItems.length > 0;

  if (!open) return null;

  const runAndClose = (fn: () => void) => {
    fn();
    onClose();
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4"
      role="dialog"
      aria-modal="true"
      aria-label="命令面板"
    >
      {/* Backdrop */}
      <div
        className="fixed inset-0 bg-backdrop backdrop-blur-[2px]"
        onClick={onClose}
        aria-hidden="true"
      />

      {/* Palette container */}
      <div className="relative z-10 w-full max-w-2xl overflow-hidden rounded-xl bg-surface-1 border border-subtle shadow-overlay-200">
        <Command shouldFilter={false} loop className="flex flex-col">
          {/* Search input header */}
          <div className="flex items-center gap-2.5 px-4 h-12 border-b border-subtle shrink-0">
            <Search className="h-4 w-4 text-icon-tertiary shrink-0" />
            <Command.Input
              autoFocus
              value={query}
              onValueChange={setQuery}
              placeholder="搜索任务、文档、项目或输入命令..."
              className="flex-1 bg-transparent text-14 text-primary placeholder:text-placeholder outline-none"
            />
            {isSearching && <Spinner size="xs" label="搜索中" />}
            {projectId && (
              <button
                type="button"
                onClick={() => setScopeToProject((v) => !v)}
                className={cn(
                  "rounded-md border px-2 py-0.5 text-11 font-medium transition-colors shrink-0",
                  scopeToProject
                    ? "border-accent-strong/50 bg-accent-subtle text-accent-primary"
                    : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                )}
                title="切换搜索范围"
              >
                {scopeToProject ? "当前项目" : "全部工作区"}
              </button>
            )}
            <kbd className="hidden sm:inline-flex items-center rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-10 font-code text-tertiary">
              ESC
            </kbd>
          </div>

          {/* Results list */}
          <Command.List className="max-h-[60vh] overflow-y-auto scrollbar-sm p-2 space-y-2">
            {!hasAnyResults && !isSearching && (
              <div className="py-10 text-center text-13 text-tertiary">
                未找到与 “{query.trim()}” 匹配的内容
              </div>
            )}

            {/* Quick Jump */}
            {quickJumpItems.length > 0 && (
              <Command.Group
                heading="快速跳转"
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-11 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-tertiary"
              >
                {quickJumpItems.map((item) => {
                  const Icon = item.icon;
                  return (
                    <Command.Item
                      key={item.id}
                      value={item.id}
                      onSelect={() => runAndClose(() => navigate(item.to))}
                      className="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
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
                heading="任务"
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
                    className="flex items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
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
                        {PRIORITY_LABEL[issue.priority] ?? issue.priority}
                      </span>
                    </div>
                  </Command.Item>
                ))}
              </Command.Group>
            )}

            {/* Matching Pages */}
            {pageHits.length > 0 && (
              <Command.Group
                heading="文档"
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
                    className="flex items-start gap-2.5 rounded-lg px-2.5 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                  >
                    <FileText className="h-4 w-4 mt-0.5 text-icon-tertiary shrink-0" />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate font-medium">{page.title}</span>
                        {page.is_locked && (
                          <Lock className="h-3 w-3 text-warning-primary shrink-0" />
                        )}
                        <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 text-tertiary shrink-0">
                          {page.project_id ? "项目" : "工作区"}
                        </span>
                      </div>
                      {page.snippet && (
                        <p className="mt-0.5 text-11 text-tertiary line-clamp-1">
                          {page.snippet}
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
                heading="外观"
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
                      className="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-13 text-primary cursor-pointer transition-colors data-[selected=true]:bg-accent-subtle data-[selected=true]:text-accent-primary"
                    >
                      <div className="flex items-center gap-2.5">
                        <Icon className="h-4 w-4 text-icon-tertiary shrink-0" />
                        <span>切换为{opt.label}</span>
                      </div>
                      {active && <Check className="h-4 w-4 text-accent-primary shrink-0" />}
                    </Command.Item>
                  );
                })}
              </Command.Group>
            )}
          </Command.List>

          {/* Footer hints */}
          <div className="flex items-center justify-between gap-3 px-4 py-2 border-t border-subtle bg-layer-1 text-11 text-tertiary shrink-0">
            <div className="flex items-center gap-3">
              <span className="inline-flex items-center gap-1">
                <kbd className="rounded border border-subtle bg-surface-1 px-1 py-0.5 font-code text-10">
                  ↑↓
                </kbd>
                <span>选择</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="rounded border border-subtle bg-surface-1 px-1 py-0.5 font-code text-10">
                  ↵
                </kbd>
                <span>打开</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="rounded border border-subtle bg-surface-1 px-1 py-0.5 font-code text-10">
                  ESC
                </kbd>
                <span>关闭</span>
              </span>
            </div>
            {debouncedQuery && (
              <span>
                找到 {issueHits.length} 个任务 · {pageHits.length} 篇文档
              </span>
            )}
          </div>
        </Command>
      </div>
    </div>
  );
}
