import { useMemo } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  Archive,
  CircleDot,
  Lock,
  Settings,
  Tag,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { Badge, EmptyState, Spinner } from "../../components/ui";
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

export type ProjectSettingsTab = "general" | "states" | "labels" | "members";

const VALID_TABS: readonly ProjectSettingsTab[] = [
  "general",
  "states",
  "labels",
  "members",
];

function isValidTab(value: string | null): value is ProjectSettingsTab {
  return Boolean(value && VALID_TABS.includes(value as ProjectSettingsTab));
}

export function ProjectSettingsPage() {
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
        label: "常规",
        icon: <Settings className="h-4 w-4" />,
        group: "项目设置",
      },
      {
        id: "states",
        label: "状态流",
        icon: <CircleDot className="h-4 w-4" />,
        group: "项目设置",
      },
      {
        id: "labels",
        label: "标签",
        icon: <Tag className="h-4 w-4" />,
        group: "项目设置",
      },
      {
        id: "members",
        label: "项目成员",
        icon: <Users className="h-4 w-4" />,
        group: "项目设置",
      },
    ],
    []
  );

  if (projectQuery.isLoading) {
    return (
      <div className="flex min-h-[50vh] items-center justify-center">
        <Spinner size="lg" label="加载项目设置" />
      </div>
    );
  }

  if (projectQuery.isError || !projectQuery.data || !wsId) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<Settings className="h-5 w-5" />}
          title="无法加载项目设置"
          description={
            projectQuery.error instanceof ApiError
              ? projectQuery.error.message
              : "未找到该项目，或你没有访问权限。"
          }
        />
      </div>
    );
  }

  const project = projectQuery.data;
  const roleMeta = PROJECT_ROLE_META[project.access.project_role];

  return (
    <SettingsLayout
      title={`${project.name} 设置`}
      subtitle={`项目标识符：${project.identifier}`}
      headerBadge={
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant={roleMeta.variant} size="md">
            {roleMeta.label}
          </Badge>
          {project.is_private && (
            <Badge variant="warning" size="md">
              <Lock className="h-3 w-3" />
              私有
            </Badge>
          )}
          {project.is_archived && (
            <Badge variant="neutral" size="md">
              <Archive className="h-3 w-3" />
              已归档
            </Badge>
          )}
        </div>
      }
      items={navItems}
      activeTab={activeTab}
      onSelectTab={setActiveTab}
    >
      {!project.access.can_admin && (
        <SettingsNotice variant="warning" title="只读视图">
          你当前对项目「{project.name}」的权限为{" "}
          <strong>{roleMeta.label}</strong>，仅项目 Admin 或工作区 Owner/Admin
          可以修改设置、状态流、标签与项目成员。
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
    </SettingsLayout>
  );
}
