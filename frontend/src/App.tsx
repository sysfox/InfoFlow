import { useState, type ReactNode } from "react";
import { Link, Navigate, Route, Routes, useLocation, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { FolderKanban } from "lucide-react";
import { api } from "./api/client";
import { useAuth } from "./hooks/useAuth";
import type { Project, Workspace } from "./types/api";
import { AppShell } from "./components/layout/AppShell";
import { EmptyState, Spinner } from "./components/ui";
import { InviteAcceptPage, LoginPage, RegisterPage, SetupPage } from "./features/auth";
import { ProjectIssuesPage } from "./features/issues";
import { CyclesPage } from "./features/cycles";
import { ModulesPage } from "./features/modules";
import { PagesPage } from "./features/pages";
import { CommandPalette } from "./features/search";
import { ProjectSettingsPage, WorkspaceSettingsPage } from "./features/settings";
import { NodeDetailPage, NodesPage } from "./features/nodes";
import { PrinterDetailPage, PrintersPage } from "./features/printers";

function FullPageLoader() {
  const { t } = useTranslation("common");
  return (
    <div className="min-h-screen flex items-center justify-center bg-canvas text-primary">
      <Spinner size="lg" label={t("loadingApp")} />
    </div>
  );
}

function RequireAuth({ children }: { children: ReactNode }) {
  const { isLoading, isAuthenticated, status } = useAuth();
  const location = useLocation();

  if (isLoading) return <FullPageLoader />;
  if (status && !status.initialized) return <Navigate to="/setup" replace />;
  if (!isAuthenticated) {
    return <Navigate to="/login" state={{ from: location.pathname + location.search }} replace />;
  }
  return <>{children}</>;
}

function HomeRedirect() {
  const { t } = useTranslation("common");
  const { isLoading, isAuthenticated, status } = useAuth();

  const workspacesQuery = useQuery({
    queryKey: ["workspaces"],
    queryFn: async () => {
      const res = await api.getList<Workspace>("/api/v1/workspaces");
      return res.data ?? [];
    },
    enabled: isAuthenticated,
  });

  if (isLoading || (isAuthenticated && workspacesQuery.isLoading)) {
    return <FullPageLoader />;
  }
  if (status && !status.initialized) return <Navigate to="/setup" replace />;
  if (!isAuthenticated) return <Navigate to="/login" replace />;

  const firstWs = workspacesQuery.data?.[0];
  if (firstWs) {
    return <Navigate to={`/w/${firstWs.id}`} replace />;
  }

  return (
    <AppShell>
      <div className="p-8 max-w-3xl mx-auto">
        <EmptyState
          icon={<FolderKanban className="h-5 w-5" />}
          title={t("home.noWorkspacesTitle")}
          description={t("home.noWorkspacesDescription")}
        />
      </div>
    </AppShell>
  );
}

function WorkspaceOverview() {
  const { t } = useTranslation("common");
  const { wsId } = useParams<{ wsId: string }>();
  const projectsQuery = useQuery({
    queryKey: ["projects", wsId],
    queryFn: async () => {
      const res = await api.getList<Project>(`/api/v1/workspaces/${wsId}/projects`);
      return res.data ?? [];
    },
    enabled: Boolean(wsId),
  });

  const projects = projectsQuery.data ?? [];

  return (
    <div className="p-6 lg:p-8 max-w-5xl mx-auto space-y-6">
      <div>
        <h1 className="text-20 font-semibold text-primary">{t("home.overviewTitle")}</h1>
        <p className="mt-1 text-13 text-secondary">
          {t("home.overviewDescription")}
        </p>
      </div>

      {projects.length === 0 && !projectsQuery.isLoading ? (
        <EmptyState
          icon={<FolderKanban className="h-5 w-5" />}
          title={t("home.noProjectsTitle")}
          description={t("home.noProjectsDescription")}
        />
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
          {projects.map((p) => (
            <Link
              key={p.id}
              to={`/w/${wsId}/projects/${p.id}/issues`}
              className="group rounded-xl bg-surface-1 border border-subtle p-4 shadow-raised-100 hover:border-strong transition-colors"
            >
              <div className="flex items-center gap-2.5">
                <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent-subtle text-accent-primary text-12 font-bold">
                  {p.identifier.slice(0, 2)}
                </span>
                <div className="min-w-0">
                  <p className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary transition-colors">
                    {p.name}
                  </p>
                  <p className="text-11 font-code text-tertiary">{p.identifier}</p>
                </div>
              </div>
              {p.description && (
                <p className="mt-3 text-12 text-secondary line-clamp-2">{p.description}</p>
              )}
            </Link>
          ))}
        </div>
      )}
    </div>
  );
}

function WorkspaceShell() {
  const { wsId, projId } = useParams<{ wsId: string; projId?: string }>();
  const [commandPaletteOpen, setCommandPaletteOpen] = useState(false);

  return (
    <>
      <AppShell onOpenCommandPalette={() => setCommandPaletteOpen(true)} />
      {wsId && (
        <CommandPalette
          open={commandPaletteOpen}
          onClose={() => setCommandPaletteOpen(false)}
          workspaceId={wsId}
          projectId={projId}
        />
      )}
    </>
  );
}

export function App() {
  return (
    <Routes>
      <Route path="/setup" element={<SetupPage />} />
      <Route path="/login" element={<LoginPage />} />
      <Route path="/register" element={<RegisterPage />} />
      <Route path="/invite/:token" element={<InviteAcceptPage />} />

      <Route path="/" element={<HomeRedirect />} />

      <Route
        path="/w/:wsId"
        element={
          <RequireAuth>
            <WorkspaceShell />
          </RequireAuth>
        }
      >
        <Route index element={<WorkspaceOverview />} />
        <Route path="nodes" element={<NodesPage />} />
        <Route path="nodes/:nodeId" element={<NodeDetailPage />} />
        <Route path="printers" element={<PrintersPage />} />
        <Route path="printers/:printerId" element={<PrinterDetailPage />} />
        <Route path="pages" element={<PagesPage />} />
        <Route path="settings" element={<WorkspaceSettingsPage />} />
        <Route path="projects/:projId">
          <Route index element={<Navigate to="issues" replace />} />
          <Route path="issues" element={<ProjectIssuesPage />} />
          <Route path="cycles" element={<CyclesPage />} />
          <Route path="modules" element={<ModulesPage />} />
          <Route path="pages" element={<PagesPage />} />
          <Route path="settings" element={<ProjectSettingsPage />} />
        </Route>
      </Route>

      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}
