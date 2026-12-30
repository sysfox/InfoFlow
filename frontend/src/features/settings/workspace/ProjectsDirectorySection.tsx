import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  BellRing,
  CircleDot,
  FolderKanban,
  GitBranch,
  Lock,
  Search,
  Settings,
  SlidersHorizontal,
  Tag,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type { Project } from "../../../types/api";
import { Badge, EmptyState, Input, ProjectIcon, Spinner } from "../../../components/ui";
import { SettingsCard, SettingsNotice } from "../SettingsComponents";
import { buildProjectSettingsPath, type ProjectSettingsTab } from "../settingsNavConfig";
import { PROJECT_ROLE_META } from "../constants";

export function ProjectsDirectorySection({ workspaceId }: { workspaceId: string }) {
  const { t } = useTranslation(["settings", "common"]);
  const { t: tAlertRoutes } = useTranslation("alertRoutes");
  const { t: tCustomFields } = useTranslation("customFields");
  const { t: tGitLinks } = useTranslation("gitLinks");
  const [query, setQuery] = useState("");

  const projectsQuery = useQuery({
    queryKey: ["projects", workspaceId],
    queryFn: async () => {
      const res = await api.getList<Project>(
        `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/projects`
      );
      return res.data ?? [];
    },
    enabled: Boolean(workspaceId),
    staleTime: 30_000,
  });

  const projects = projectsQuery.data ?? [];
  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return projects;
    return projects.filter(
      (p) =>
        p.name.toLowerCase().includes(q) ||
        p.identifier.toLowerCase().includes(q)
    );
  }, [projects, query]);

  const quickLinks: { tab: ProjectSettingsTab; label: string; icon: typeof Settings }[] = [
    { tab: "general", label: t("project.tabs.general"), icon: Settings },
    { tab: "states", label: t("project.tabs.states"), icon: CircleDot },
    { tab: "labels", label: t("project.tabs.labels"), icon: Tag },
    { tab: "members", label: t("project.tabs.members"), icon: Users },
    { tab: "alert-routes", label: tAlertRoutes("title"), icon: BellRing },
    { tab: "custom-fields", label: tCustomFields("title"), icon: SlidersHorizontal },
    { tab: "git-links", label: tGitLinks("title"), icon: GitBranch },
  ];

  return (
    <SettingsCard
      title={
        projectsQuery.isSuccess
          ? t("wsProjects.cardTitleWithCount", { count: projects.length })
          : t("wsProjects.cardTitle")
      }
      actions={
        projects.length > 4 ? (
          <Input
            aria-label={t("wsProjects.searchPlaceholder")}
            placeholder={t("wsProjects.searchPlaceholder")}
            leftIcon={<Search className="h-3.5 w-3.5" />}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="w-52"
          />
        ) : undefined
      }
    >
      {projectsQuery.isLoading ? (
        <div className="flex justify-center py-8">
          <Spinner size="md" label={t("wsProjects.loading")} />
        </div>
      ) : projectsQuery.isError ? (
        <SettingsNotice variant="danger">
          {projectsQuery.error instanceof ApiError
            ? projectsQuery.error.message
            : t("wsProjects.loadFailed")}
        </SettingsNotice>
      ) : projects.length === 0 ? (
        <EmptyState
          icon={<FolderKanban className="h-5 w-5" />}
          title={t("wsProjects.emptyTitle")}
        />
      ) : filtered.length === 0 ? (
        <p className="py-6 text-center text-13 text-secondary">
          {t("wsProjects.noMatches", { query: query.trim() })}
        </p>
      ) : (
        <div className="divide-y divide-subtle">
          {filtered.map((project) => {
            const roleMeta = project.role
              ? PROJECT_ROLE_META[project.role]
              : null;
            return (
              <div
                key={project.id}
                className="flex flex-col gap-3 py-3.5 first:pt-0 last:pb-0"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 items-center gap-2.5">
                    <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-accent-subtle text-accent-primary text-11 font-bold">
                      {project.icon ? (
                        <ProjectIcon name={project.icon} className="h-4 w-4" />
                      ) : (
                        project.identifier.slice(0, 2)
                      )}
                    </span>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <Link
                          to={buildProjectSettingsPath(workspaceId, project.id, "general")}
                          className="truncate text-14 font-medium text-primary hover:text-accent-primary transition-colors"
                        >
                          {project.name}
                        </Link>
                        <span className="rounded bg-layer-2 px-1.5 py-0.5 text-10 font-code text-tertiary">
                          {project.identifier}
                        </span>
                      </div>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    {roleMeta && (
                      <Badge variant={roleMeta.variant} size="sm">
                        {t(roleMeta.labelKey)}
                      </Badge>
                    )}
                    {project.is_private && (
                      <Badge variant="warning" size="sm">
                        <Lock className="h-3 w-3" />
                        {t("common.private")}
                      </Badge>
                    )}
                    {project.is_archived && (
                      <Badge variant="neutral" size="sm">
                        <Archive className="h-3 w-3" />
                        {t("common.archived")}
                      </Badge>
                    )}
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-1.5 pl-0 sm:pl-10">
                  {quickLinks.map(({ tab, label, icon: Icon }) => (
                    <Link
                      key={tab}
                      to={buildProjectSettingsPath(workspaceId, project.id, tab)}
                      className="inline-flex items-center gap-1.5 rounded-md border border-subtle bg-layer-1 px-2.5 py-1 text-12 text-secondary hover:border-strong hover:bg-layer-2 hover:text-primary transition-colors"
                    >
                      <Icon className="h-3 w-3 shrink-0" aria-hidden="true" />
                      <span>{label}</span>
                    </Link>
                  ))}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </SettingsCard>
  );
}
