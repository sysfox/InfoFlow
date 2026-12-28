import { useState, type ReactNode } from "react";
import { Link, Navigate, Route, Routes, useLocation, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { CircleDot, Contrast, FileText, FolderKanban, Layers, Settings } from "lucide-react";
import { api } from "./api/client";
import { useAuth } from "./hooks/useAuth";
import type { Project, Workspace } from "./types/api";
import { AppShell } from "./components/layout/AppShell";
import { EmptyState, Spinner } from "./components/ui";
import { InviteAcceptPage, LoginPage, RegisterPage, SetupPage } from "./features/auth";

function FullPageLoader() {
  return (
    <div className="min-h-screen flex items-center justify-center bg-canvas text-primary">
      <Spinner size="lg" label="Loading InfoFlow" />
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
          title="No workspaces yet"
          description="Use the workspace switcher in the top-left sidebar to create your first workspace."
        />
      </div>
    </AppShell>
  );
}

function WorkspaceOverviewPlaceholder() {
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
        <h1 className="text-20 font-semibold text-primary">Workspace Overview</h1>
        <p className="mt-1 text-13 text-secondary">
          Select a project from the sidebar to manage issues, cycles, modules, and pages.
        </p>
      </div>

      {projects.length === 0 && !projectsQuery.isLoading ? (
        <EmptyState
          icon={<FolderKanban className="h-5 w-5" />}
          title="No projects in this workspace"
          description="Click the + button next to Projects in the sidebar to create your first project."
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

function SectionPlaceholder({
  title,
  description,
  icon,
}: {
  title: string;
  description: string;
  icon: ReactNode;
}) {
  return (
    <div className="p-6 lg:p-8 max-w-4xl mx-auto">
      <EmptyState icon={icon} title={title} description={description} />
    </div>
  );
}

export function App() {
  const [, setCommandPaletteOpen] = useState(false);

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
            <AppShell onOpenCommandPalette={() => setCommandPaletteOpen(true)} />
          </RequireAuth>
        }
      >
        <Route index element={<WorkspaceOverviewPlaceholder />} />
        <Route
          path="pages"
          element={
            <SectionPlaceholder
              icon={<FileText className="h-5 w-5" />}
              title="Workspace Pages"
              description="Nested Markdown documentation will plug into this route."
            />
          }
        />
        <Route
          path="settings"
          element={
            <SectionPlaceholder
              icon={<Settings className="h-5 w-5" />}
              title="Workspace Settings"
              description="Members, invites, Personal API Tokens, and profile settings will plug into this route."
            />
          }
        />
        <Route path="projects/:projId">
          <Route index element={<Navigate to="issues" replace />} />
          <Route
            path="issues"
            element={
              <SectionPlaceholder
                icon={<CircleDot className="h-5 w-5" />}
                title="Issues"
                description="Kanban board, list view, table view, and issue detail drawer will plug into this route."
              />
            }
          />
          <Route
            path="cycles"
            element={
              <SectionPlaceholder
                icon={<Contrast className="h-5 w-5" />}
                title="Cycles"
                description="Sprint cycles and progress tracking will plug into this route."
              />
            }
          />
          <Route
            path="modules"
            element={
              <SectionPlaceholder
                icon={<Layers className="h-5 w-5" />}
                title="Modules"
                description="Feature modules and progress tracking will plug into this route."
              />
            }
          />
          <Route
            path="pages"
            element={
              <SectionPlaceholder
                icon={<FileText className="h-5 w-5" />}
                title="Project Pages"
                description="Project-scoped Markdown docs will plug into this route."
              />
            }
          />
          <Route
            path="settings"
            element={
              <SectionPlaceholder
                icon={<Settings className="h-5 w-5" />}
                title="Project Settings"
                description="Project states, labels, and member roles will plug into this route."
              />
            }
          />
        </Route>
      </Route>

      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}
