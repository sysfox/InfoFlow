import { useMemo } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  Key,
  Link2,
  Palette,
  Settings,
  UserCog,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import type { Workspace } from "../../types/api";
import { Badge, EmptyState, Spinner } from "../../components/ui";
import { SettingsLayout, type SettingsNavItem } from "./SettingsComponents";
import { WORKSPACE_ROLE_META } from "./constants";
import { GeneralSection } from "./workspace/GeneralSection";
import { MembersSection } from "./workspace/MembersSection";
import { InvitesSection } from "./workspace/InvitesSection";
import { ProfileSection } from "./workspace/ProfileSection";
import { TokensSection } from "./workspace/TokensSection";
import { AppearanceSection } from "./workspace/AppearanceSection";

export type WorkspaceSettingsTab =
  | "general"
  | "members"
  | "invites"
  | "profile"
  | "tokens"
  | "appearance";

const VALID_TABS: readonly WorkspaceSettingsTab[] = [
  "general",
  "members",
  "invites",
  "profile",
  "tokens",
  "appearance",
];

function isValidTab(value: string | null): value is WorkspaceSettingsTab {
  return Boolean(value && VALID_TABS.includes(value as WorkspaceSettingsTab));
}

export function WorkspaceSettingsPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();

  const tabParam = searchParams.get("tab");
  const activeTab: WorkspaceSettingsTab = isValidTab(tabParam) ? tabParam : "general";

  const setActiveTab = (next: WorkspaceSettingsTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "general") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${wsId}`),
    enabled: Boolean(wsId),
  });

  const navItems: SettingsNavItem<WorkspaceSettingsTab>[] = useMemo(
    () => [
      {
        id: "general",
        label: "常规",
        icon: <Settings className="h-4 w-4" />,
        group: "工作区",
      },
      {
        id: "members",
        label: "成员",
        icon: <Users className="h-4 w-4" />,
        group: "工作区",
      },
      {
        id: "invites",
        label: "邀请链接",
        icon: <Link2 className="h-4 w-4" />,
        group: "工作区",
      },
      {
        id: "profile",
        label: "个人资料与安全",
        icon: <UserCog className="h-4 w-4" />,
        group: "账户",
      },
      {
        id: "tokens",
        label: "API 令牌",
        icon: <Key className="h-4 w-4" />,
        group: "账户",
      },
      {
        id: "appearance",
        label: "外观",
        icon: <Palette className="h-4 w-4" />,
        group: "账户",
      },
    ],
    []
  );

  if (workspaceQuery.isLoading) {
    return (
      <div className="flex min-h-[50vh] items-center justify-center">
        <Spinner size="lg" label="加载工作区设置" />
      </div>
    );
  }

  if (workspaceQuery.isError || !workspaceQuery.data) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<Settings className="h-5 w-5" />}
          title="无法加载工作区设置"
          description={
            workspaceQuery.error instanceof ApiError
              ? workspaceQuery.error.message
              : "未找到该工作区，或你没有访问权限。"
          }
        />
      </div>
    );
  }

  const workspace = workspaceQuery.data;
  const roleMeta = workspace.role ? WORKSPACE_ROLE_META[workspace.role] : null;

  return (
    <SettingsLayout
      title="工作区设置"
      subtitle={`${workspace.name}（/${workspace.slug}）`}
      headerBadge={
        roleMeta ? (
          <Badge variant={roleMeta.variant} size="md">
            {roleMeta.label}
          </Badge>
        ) : undefined
      }
      items={navItems}
      activeTab={activeTab}
      onSelectTab={setActiveTab}
    >
      {activeTab === "general" && <GeneralSection workspace={workspace} />}
      {activeTab === "members" && <MembersSection workspace={workspace} />}
      {activeTab === "invites" && <InvitesSection workspace={workspace} />}
      {activeTab === "profile" && <ProfileSection />}
      {activeTab === "tokens" && <TokensSection />}
      {activeTab === "appearance" && <AppearanceSection />}
    </SettingsLayout>
  );
}
