import { useMemo } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  BellRing,
  CircleDot,
  GitBranch,
  Lock,
  Settings,
  SlidersHorizontal,
  Tag,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { Badge, EmptyState, PageSkeleton } from "../../components/ui";
import {
  SettingsLayout,
  SettingsNotice,
  type SettingsNavItem,
} from "./SettingsComponents";
import {
  PROJECT_ROLE_META,
  type ProjectDetail,
} from "./constants";
import { ProjectGeneralSection } from "./project/ProjectGeneralSection";
import { StatesSection } from "./project/StatesSection";
import { LabelsSection } from "./project/LabelsSection";
import { ProjectMembersSection } from "./project/ProjectMembersSection";
import { AlertRoutesPanel } from "../alert-routes";
import { CustomFieldsManager } from "../custom-fields";
import { GitIntegrationsPanel } from "../git-links";

export type ProjectSettingsTab =
  | "general"
  | "states"
  | "labels"
  | "members"
  | "alert-routes"
  | "custom-fields"
  | "git-links";

const VALID_TABS: readonly ProjectSettingsTab[] = [
  "general",
  "states",
  "labels",
  "members",
  "alert-routes",
  "custom-fields",
  "git-links",
];

function isValidTab(value: string | null): value is ProjectSettingsTab {
  return Boolean(value && VALID_TABS.includes(value as ProjectSettingsTab));
}

export function ProjectSettingsPage() {
  const { t } = useTranslation(["settings", "common"]);
  const { t: tAlertRoutes } = useTranslation("alertRoutes" as never);
  const { t: tCustomFields } = useTranslation("customFields" as never);
  const { t: tGitLinks } = useTranslation("gitLinks" as never);
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();

  const tabParam = searchParams.get("tab");
  const activeTab: ProjectSettingsTab = isValidTab(tabParam) ? tabParam : "general";

  const setActiveTab = (next: ProjectSettingsTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "general") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<ProjectDetail>(`/api/v1/workspaces/${wsId}/projects/${projId}`),
    enabled: Boolean(wsId && projId),
  });

  const navItems: SettingsNavItem<ProjectSettingsTab>[] = useMemo(
    () => [
      {
        id: "general",
        label: t("settings:project.tabs.general"),
        icon: <Settings className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "states",
        label: t("settings:project.tabs.states"),
        icon: <CircleDot className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "labels",
        label: t("settings:project.tabs.labels"),
        icon: <Tag className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "members",
        label: t("settings:project.tabs.members"),
        icon: <Users className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "alert-routes",
        label: (tAlertRoutes as (k: string) => string)("title"),
        icon: <BellRing className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "custom-fields",
        label: (tCustomFields as (k: string) => string)("title"),
        icon: <SlidersHorizontal className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
      {
        id: "git-links",
        label: (tGitLinks as (k: string) => string)("title"),
        icon: <GitBranch className="h-4 w-4" />,
        group: t("settings:project.group"),
      },
    ],
    [t, tAlertRoutes, tCustomFields, tGitLinks]
  );

  if (projectQuery.isLoading) {
    return (
      <div className="mx-auto w-full max-w-6xl">
        <PageSkeleton variant="split" />
      </div>
    );
  }

  if (projectQuery.isError || !projectQuery.data || !wsId) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<Settings className="h-5 w-5" />}
          title={t("settings:project.loadErrorTitle")}
          description={
            projectQuery.error instanceof ApiError
              ? projectQuery.error.message
              : t("settings:project.loadErrorFallback")
          }
        />
      </div>
    );
  }

  const project = projectQuery.data;
  const roleMeta = PROJECT_ROLE_META[project.access.project_role];
  const roleLabel = t(roleMeta.labelKey);

  return (
    <SettingsLayout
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
      items={navItems}
      activeTab={activeTab}
      onSelectTab={setActiveTab}
    >
      {!project.access.can_admin && (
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
    </SettingsLayout>
  );
}
