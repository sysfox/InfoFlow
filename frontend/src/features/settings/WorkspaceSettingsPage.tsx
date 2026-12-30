import { useMemo } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  HardDrive,
  Key,
  Link2,
  Palette,
  Settings,
  ShieldCheck,
  Sparkles,
  UserCog,
  Users,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import type { Workspace } from "../../types/api";
import { Badge, EmptyState, PageSkeleton } from "../../components/ui";
import { SettingsLayout, type SettingsNavItem } from "./SettingsComponents";
import { WORKSPACE_ROLE_META } from "./constants";
import { GeneralSection } from "./workspace/GeneralSection";
import { MembersSection } from "./workspace/MembersSection";
import { InvitesSection } from "./workspace/InvitesSection";
import { ProfileSection } from "./workspace/ProfileSection";
import { TokensSection } from "./workspace/TokensSection";
import { AppearanceSection } from "./workspace/AppearanceSection";
import { StorageSection } from "./workspace/StorageSection";
import { UsersSection } from "./workspace/UsersSection";
import { AiSettingsPanel } from "../ai-assist";

export type WorkspaceSettingsTab =
  | "general"
  | "members"
  | "invites"
  | "profile"
  | "tokens"
  | "appearance"
  | "users"
  | "storage"
  | "ai";

const VALID_TABS: readonly WorkspaceSettingsTab[] = [
  "general",
  "members",
  "invites",
  "profile",
  "tokens",
  "appearance",
  "users",
  "storage",
  "ai",
];

const ACCOUNT_TABS: readonly WorkspaceSettingsTab[] = ["profile", "tokens", "appearance"];

function isValidTab(value: string | null): value is WorkspaceSettingsTab {
  return Boolean(value && VALID_TABS.includes(value as WorkspaceSettingsTab));
}

export function WorkspaceSettingsPage() {
  const { t } = useTranslation(["settings", "common"]);
  const { t: tAi } = useTranslation("aiAssist");
  const { wsId } = useParams<{ wsId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useAuth();
  const isSystemAdmin = user?.is_system_admin === true;

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${wsId}`),
    enabled: Boolean(wsId),
  });

  const role = workspaceQuery.data?.role;
  const isManager = role === "owner" || role === "admin";
  const isGuest = role === "guest";

  const tabParam = searchParams.get("tab");
  const defaultTab: WorkspaceSettingsTab = isGuest ? "profile" : "general";
  const activeTab: WorkspaceSettingsTab =
    isValidTab(tabParam) &&
    ((tabParam !== "users" && tabParam !== "storage" && tabParam !== "ai") || isSystemAdmin)
      ? tabParam
      : defaultTab;

  const setActiveTab = (next: WorkspaceSettingsTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === defaultTab) params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const navItems: SettingsNavItem<WorkspaceSettingsTab>[] = useMemo(() => {
    const items: SettingsNavItem<WorkspaceSettingsTab>[] = [
      {
        id: "general",
        label: t("settings:workspace.tabs.general"),
        icon: <Settings className="h-4 w-4" />,
        group: t("settings:workspace.groups.workspace"),
      },
      {
        id: "members",
        label: t("settings:workspace.tabs.members"),
        icon: <Users className="h-4 w-4" />,
        group: t("settings:workspace.groups.workspace"),
      },
    ];
    if (isManager) {
      items.push({
        id: "invites",
        label: t("settings:workspace.tabs.invites"),
        icon: <Link2 className="h-4 w-4" />,
        group: t("settings:workspace.groups.workspace"),
      });
    }
    items.push(
      {
        id: "profile",
        label: t("settings:workspace.tabs.profile"),
        icon: <UserCog className="h-4 w-4" />,
        group: t("settings:workspace.groups.account"),
      },
      {
        id: "tokens",
        label: t("settings:workspace.tabs.tokens"),
        icon: <Key className="h-4 w-4" />,
        group: t("settings:workspace.groups.account"),
      },
      {
        id: "appearance",
        label: t("settings:workspace.tabs.appearance"),
        icon: <Palette className="h-4 w-4" />,
        group: t("settings:workspace.groups.account"),
      }
    );
    if (isSystemAdmin) {
      items.push(
        {
          id: "users",
          label: t("settings:workspace.tabs.users"),
          icon: <ShieldCheck className="h-4 w-4" />,
          group: t("settings:workspace.groups.instance"),
        },
        {
          id: "storage",
          label: t("settings:workspace.tabs.storage"),
          icon: <HardDrive className="h-4 w-4" />,
          group: t("settings:workspace.groups.instance"),
        },
        {
          id: "ai",
          label: tAi("settingsTitle"),
          icon: <Sparkles className="h-4 w-4" />,
          group: t("settings:workspace.groups.instance"),
        }
      );
    }
    return items;
  }, [t, tAi, isManager, isSystemAdmin]);

  if (workspaceQuery.isLoading) {
    return (
      <div className="mx-auto w-full max-w-6xl">
        <PageSkeleton variant="split" />
      </div>
    );
  }

  if (workspaceQuery.isError || !workspaceQuery.data) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<Settings className="h-5 w-5" />}
          title={t("settings:workspace.loadErrorTitle")}
          description={
            workspaceQuery.error instanceof ApiError
              ? workspaceQuery.error.message
              : t("settings:workspace.loadErrorFallback")
          }
        />
      </div>
    );
  }

  const workspace = workspaceQuery.data;
  const roleMeta = workspace.role ? WORKSPACE_ROLE_META[workspace.role] : null;
  const isAccountTab = ACCOUNT_TABS.includes(activeTab);

  return (
    <SettingsLayout
      title={isAccountTab ? t("settings:workspace.accountTitle") : t("settings:workspace.title")}
      headerBadge={
        roleMeta ? (
          <Badge variant={roleMeta.variant} size="md">
            {t(roleMeta.labelKey)}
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
      {activeTab === "users" && isSystemAdmin && <UsersSection workspaceId={workspace.id} />}
      {activeTab === "storage" && isSystemAdmin && <StorageSection />}
      {activeTab === "ai" && isSystemAdmin && <AiSettingsPanel />}
    </SettingsLayout>
  );
}
