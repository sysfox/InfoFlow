import { useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Settings } from "lucide-react";
import { api, ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import type { Workspace } from "../../types/api";
import { Badge, EmptyState, PageSkeleton } from "../../components/ui";
import { UnifiedSettingsShell } from "./UnifiedSettingsShell";
import {
  ACCOUNT_TABS,
  isValidWorkspaceTab,
  SYSTEM_ONLY_WORKSPACE_TABS,
  type WorkspaceSettingsTab,
} from "./settingsNavConfig";
import { WORKSPACE_ROLE_META } from "./constants";
import { GeneralSection } from "./workspace/GeneralSection";
import { MembersSection } from "./workspace/MembersSection";
import { InvitesSection } from "./workspace/InvitesSection";
import { ProjectsDirectorySection } from "./workspace/ProjectsDirectorySection";
import { ProfileSection } from "./workspace/ProfileSection";
import { TokensSection } from "./workspace/TokensSection";
import { AppearanceSection } from "./workspace/AppearanceSection";
import { StorageSection } from "./workspace/StorageSection";
import { UsersSection } from "./workspace/UsersSection";
import { AiSettingsPanel } from "../ai-assist";

export type { WorkspaceSettingsTab };

export function WorkspaceSettingsPage() {
  const { t } = useTranslation(["settings", "common"]);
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
  const allowed =
    isValidWorkspaceTab(tabParam) &&
    (!SYSTEM_ONLY_WORKSPACE_TABS.includes(tabParam) || isSystemAdmin) &&
    (tabParam !== "invites" || isManager) &&
    (tabParam !== "projects" || !isGuest);
  const activeTab: WorkspaceSettingsTab = allowed ? tabParam : defaultTab;

  const setActiveTab = (next: WorkspaceSettingsTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === defaultTab) params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  if (workspaceQuery.isLoading) {
    return (
      <div className="mx-auto w-full max-w-6xl">
        <PageSkeleton variant="split" />
      </div>
    );
  }

  if (workspaceQuery.isError || !workspaceQuery.data || !wsId) {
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
  const isInstanceTab = SYSTEM_ONLY_WORKSPACE_TABS.includes(activeTab);

  const pageTitle = isAccountTab
    ? t("settings:workspace.accountTitle")
    : isInstanceTab
      ? t("settings:workspace.instanceTitle")
      : t("settings:workspace.title");

  return (
    <UnifiedSettingsShell
      wsId={wsId}
      role={workspace.role}
      isSystemAdmin={isSystemAdmin}
      title={pageTitle}
      headerBadge={
        roleMeta ? (
          <Badge variant={roleMeta.variant} size="md">
            {t(roleMeta.labelKey)}
          </Badge>
        ) : undefined
      }
      activeWorkspaceTab={activeTab}
      onSelectWorkspaceTab={setActiveTab}
    >
      {activeTab === "general" && <GeneralSection workspace={workspace} />}
      {activeTab === "members" && <MembersSection workspace={workspace} />}
      {activeTab === "invites" && isManager && <InvitesSection workspace={workspace} />}
      {activeTab === "projects" && !isGuest && <ProjectsDirectorySection workspaceId={wsId} />}
      {activeTab === "profile" && <ProfileSection />}
      {activeTab === "tokens" && <TokensSection workspaceId={wsId} />}
      {activeTab === "appearance" && <AppearanceSection />}
      {activeTab === "users" && isSystemAdmin && <UsersSection workspaceId={workspace.id} />}
      {activeTab === "storage" && isSystemAdmin && <StorageSection />}
      {activeTab === "ai" && isSystemAdmin && <AiSettingsPanel />}
    </UnifiedSettingsShell>
  );
}
