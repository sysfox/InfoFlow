import { Link, useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Archive, Lock, Settings } from "lucide-react";
import { api, ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import type { Project, Workspace } from "../../types/api";
import { Badge, Button, EmptyState, PageSkeleton } from "../../components/ui";
import { SettingsNotice } from "./SettingsComponents";
import { UnifiedSettingsShell } from "./UnifiedSettingsShell";
import { isValidProjectTab, type ProjectSettingsTab } from "./settingsNavConfig";
import { PROJECT_ROLE_META, type ProjectDetail } from "./constants";
import { ProjectGeneralSection } from "./project/ProjectGeneralSection";
import { StatesSection } from "./project/StatesSection";
import { LabelsSection } from "./project/LabelsSection";
import { ProjectMembersSection } from "./project/ProjectMembersSection";
import { AlertRoutesPanel } from "../alert-routes";
import { CustomFieldsManager } from "../custom-fields";
import { GitIntegrationsPanel } from "../git-links";

export type { ProjectSettingsTab };

export function ProjectSettingsPage() {
  const { t } = useTranslation(["settings", "common"]);
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useAuth();
  const isSystemAdmin = user?.is_system_admin === true;

  const tabParam = searchParams.get("tab");
  const activeTab: ProjectSettingsTab = isValidProjectTab(tabParam) ? tabParam : "general";

  const setActiveTab = (next: ProjectSettingsTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "general") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${wsId}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const projectsQuery = useQuery({
    queryKey: ["projects", wsId],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${wsId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(wsId),
    staleTime: 30_000,
  });

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<ProjectDetail>(`/api/v1/workspaces/${wsId}/projects/${projId}`),
    enabled: Boolean(wsId && projId),
  });

  if (projectQuery.isLoading) {
    return (
      <div className="mx-auto w-full max-w-6xl">
        <PageSkeleton variant="split" />
      </div>
    );
  }

  if (projectQuery.isError || !projectQuery.data || !wsId) {
    const isNotFound =
      projectQuery.error instanceof ApiError &&
      (projectQuery.error.status === 404 || /project not found/i.test(projectQuery.error.message));
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<Settings className="h-5 w-5" />}
          title={t("settings:project.loadErrorTitle")}
          description={
            isNotFound
              ? t("settings:project.loadErrorTitle")
              : projectQuery.error instanceof ApiError
                ? projectQuery.error.message
                : t("settings:project.loadErrorFallback")
          }
          action={
            wsId ? (
              <Link to={`/w/${wsId}`}>
                <Button variant="secondary" size="sm">
                  {t("common:actions.backToOverview")}
                </Button>
              </Link>
            ) : undefined
          }
        />
      </div>
    );
  }

  const project = projectQuery.data;
  const roleMeta = PROJECT_ROLE_META[project.access.project_role];
  const roleLabel = t(roleMeta.labelKey);

  return (
    <UnifiedSettingsShell
      wsId={wsId}
      role={workspaceQuery.data?.role ?? project.access.workspace_role}
      isSystemAdmin={isSystemAdmin}
      title={t("settings:project.title", { name: project.name })}
      headerBadge={
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant={roleMeta.variant} size="md">
            {roleLabel}
          </Badge>
          {project.is_private && (
            <Badge variant="warning" size="md">
              <Lock className="h-3 w-3" />
              {t("settings:common.private")}
            </Badge>
          )}
          {project.is_archived && (
            <Badge variant="neutral" size="md">
              <Archive className="h-3 w-3" />
              {t("settings:common.archived")}
            </Badge>
          )}
        </div>
      }
      activeProject={{
        id: project.id,
        name: project.name,
        tab: activeTab,
        onSelectTab: setActiveTab,
      }}
      projects={projectsQuery.data ?? []}
    >
      {!project.access.can_admin && !(activeTab === "alert-routes" && project.access.can_write) && (
        <SettingsNotice variant="warning" title={t("settings:common.readOnlyTitle")}>
          {t("settings:project.readOnlyDescription", { name: project.name, role: roleLabel })}
        </SettingsNotice>
      )}

      {activeTab === "general" && (
        <ProjectGeneralSection workspaceId={wsId} project={project} />
      )}
      {activeTab === "states" && (
        <StatesSection workspaceId={wsId} project={project} />
      )}
      {activeTab === "labels" && (
        <LabelsSection workspaceId={wsId} project={project} />
      )}
      {activeTab === "members" && (
        <ProjectMembersSection workspaceId={wsId} project={project} />
      )}
      {activeTab === "alert-routes" && (
        <AlertRoutesPanel
          wsId={wsId}
          projId={project.id}
          canWrite={project.access.can_write}
          states={project.states}
        />
      )}
      {activeTab === "custom-fields" && (
        <CustomFieldsManager
          workspaceId={wsId}
          projectId={project.id}
          readOnly={!project.access.can_admin}
        />
      )}
      {activeTab === "git-links" && (
        <GitIntegrationsPanel
          workspaceId={wsId}
          projectId={project.id}
          readOnly={!project.access.can_admin}
        />
      )}
    </UnifiedSettingsShell>
  );
}
