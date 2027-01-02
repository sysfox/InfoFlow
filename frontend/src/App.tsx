import { lazy, Suspense, useState, type ReactNode } from "react";
import { Navigate, Route, Routes, useLocation, useNavigate, useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { FolderKanban } from "lucide-react";
import { api } from "./api/client";
import { useAuth } from "./hooks/useAuth";
import { useKeyboardShortcuts } from "./hooks/useKeyboardShortcuts";
import type { Workspace } from "./types/api";
import { AppShell } from "./components/layout/AppShell";
import { Button, EmptyState, PageSkeleton } from "./components/ui";
import { InviteAcceptPage, LoginPage, RegisterPage, SetupPage } from "./features/auth";
import { ProjectIssuesPage } from "./features/issues";
import { CyclesPage } from "./features/cycles";
import { ModulesPage } from "./features/modules";
import { PagesPage } from "./features/pages";
import { CommandPalette } from "./features/search";
import {
  isValidWorkspaceTab,
  ProjectSettingsPage,
  WorkspaceSettingsPage,
} from "./features/settings";
import { NodeDetailPage, NodesPage } from "./features/nodes";
import { PrinterDetailPage, PrintersPage } from "./features/printers";
import { WorkspaceOverviewPage } from "./features/workspace";

const SlicerPage = lazy(() =>
  import("./features/slicer/SlicerPage").then((m) => ({ default: m.SlicerPage }))
);
const ComputePage = lazy(() =>
  import("./features/compute/ComputePage").then((m) => ({ default: m.ComputePage }))
);
const InboxPage = lazy(() =>
  import("./features/inbox/InboxPage").then((m) => ({ default: m.InboxPage }))
);
const IntakePage = lazy(() =>
  import("./features/intake/IntakePage").then((m) => ({ default: m.IntakePage }))
);
const IntakePublicFormPage = lazy(() =>
  import("./features/intake/IntakePublicFormPage").then((m) => ({ default: m.IntakePublicFormPage }))
);
const MyIssuesPage = lazy(() =>
  import("./features/my-issues/MyIssuesPage").then((m) => ({ default: m.MyIssuesPage }))
);
const WhiteboardsPage = lazy(() =>
  import("./features/whiteboard/WhiteboardsPage").then((m) => ({ default: m.WhiteboardsPage }))
);
const PublicPageView = lazy(() =>
  import("./features/page-ext/PublicPageView").then((m) => ({ default: m.PublicPageView }))
);
const InitiativesPage = lazy(() =>
  import("./features/planning/InitiativesPage").then((m) => ({ default: m.InitiativesPage }))
);
const ProjectPlanningPage = lazy(() =>
  import("./features/planning/ProjectPlanningPage").then((m) => ({ default: m.ProjectPlanningPage }))
);
const PlannerPage = lazy(() =>
  import("./features/planner/PlannerPage").then((m) => ({ default: m.PlannerPage }))
);
const InsightsPage = lazy(() =>
  import("./features/insights/InsightsPage").then((m) => ({ default: m.InsightsPage }))
);
const ChannelsPage = lazy(() =>
  import("./features/channels/ChannelsPage").then((m) => ({ default: m.ChannelsPage }))
);
const CheckinsPage = lazy(() =>
  import("./features/checkins/CheckinsPage").then((m) => ({ default: m.CheckinsPage }))
);
const AutomationsPage = lazy(() =>
  import("./features/automations/AutomationsPage").then((m) => ({ default: m.AutomationsPage }))
);
const SystemOverviewPage = lazy(() =>
  import("./features/admin/SystemOverviewPage").then((m) => ({ default: m.SystemOverviewPage }))
);
const SystemBackupsPage = lazy(() =>
  import("./features/admin/SystemBackupsPage").then((m) => ({ default: m.SystemBackupsPage }))
);
const SystemDatabasePage = lazy(() =>
  import("./features/admin/SystemDatabasePage").then((m) => ({ default: m.SystemDatabasePage }))
);
const SystemLogsPage = lazy(() =>
  import("./features/admin/SystemLogsPage").then((m) => ({ default: m.SystemLogsPage }))
);
const SystemReportsPage = lazy(() =>
  import("./features/admin/SystemReportsPage").then((m) => ({ default: m.SystemReportsPage }))
);

function FullPageLoader() {
  const { t } = useTranslation("common");
  return (
    <div
      role="status"
      aria-live="polite"
      aria-label={t("loadingApp")}
      className="min-h-[100dvh] flex flex-col items-center justify-center gap-6 bg-canvas text-primary overflow-hidden"
    >
      <div className="relative flex h-36 w-36 items-center justify-center">
        <span
          aria-hidden="true"
          className="if-splash-glow pointer-events-none absolute -inset-6 rounded-full"
        />
        <span
          aria-hidden="true"
          className="if-splash-ripple pointer-events-none absolute h-24 w-24 rounded-full border border-accent-strong/40"
        />
        <span
          aria-hidden="true"
          className="if-splash-ripple-delayed pointer-events-none absolute h-24 w-24 rounded-full border border-accent-strong/30"
        />
        <svg
          aria-hidden="true"
          viewBox="0 0 120 120"
          className="if-splash-orbit-inner pointer-events-none absolute h-32 w-32"
        >
          <circle
            cx="60"
            cy="60"
            r="54"
            fill="none"
            stroke="var(--border-accent-subtle)"
            strokeWidth="1.25"
            strokeDasharray="3 7"
            strokeLinecap="round"
            opacity="0.7"
          />
          <circle cx="60" cy="6" r="2.75" fill="var(--bg-accent-primary)" opacity="0.85" />
        </svg>
        <svg
          aria-hidden="true"
          viewBox="0 0 100 100"
          className="if-splash-orbit-outer pointer-events-none absolute h-[108px] w-[108px]"
        >
          <circle
            cx="50"
            cy="50"
            r="44"
            fill="none"
            stroke="var(--border-primary)"
            strokeWidth="2.25"
            opacity="0.65"
          />
          <circle
            cx="50"
            cy="50"
            r="44"
            fill="none"
            stroke="var(--bg-accent-primary)"
            strokeWidth="2.5"
            strokeLinecap="round"
            strokeDasharray="72 205"
            className="if-splash-orbit-arc"
          />
        </svg>
        <div className="if-splash-float relative">
          <div className="if-splash-badge relative flex h-[68px] w-[68px] items-center justify-center overflow-hidden rounded-[20px] text-on-color select-none">
            <span
              aria-hidden="true"
              className="if-splash-shimmer pointer-events-none absolute inset-y-0 -left-4 w-8"
            />
            <span className="relative text-[24px] font-bold tracking-[-0.03em] leading-none">
              IF
            </span>
          </div>
        </div>
      </div>
      <div
        aria-hidden="true"
        className="relative h-[3px] w-24 overflow-hidden rounded-full bg-layer-2"
      >
        <div className="if-splash-bar h-full w-full rounded-full" />
      </div>
    </div>
  );
}

function ServiceUnavailableState({ onRetry }: { onRetry: () => void }) {
  const { t } = useTranslation("common");
  return (
    <div
      role="alert"
      className="min-h-[100dvh] flex flex-col items-center justify-center gap-4 bg-canvas text-primary px-6 text-center"
    >
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-accent-primary text-on-color text-15 font-bold shadow-overlay-100 select-none">
        IF
      </div>
      <p className="text-14 font-medium text-primary">{t("serviceUnavailable")}</p>
      <Button variant="secondary" size="sm" onClick={onRetry}>
        {t("actions.retry")}
      </Button>
    </div>
  );
}

function RequireAuth({ children }: { children: ReactNode }) {
  const { isLoading, isAuthenticated, status, userError, refetchAuth } = useAuth();
  const location = useLocation();

  if (isLoading) return <FullPageLoader />;
  if (status && !status.initialized) return <Navigate to="/setup" replace />;
  if (!isAuthenticated && userError) {
    return <ServiceUnavailableState onRetry={() => void refetchAuth()} />;
  }
  if (!isAuthenticated) {
    return <Navigate to="/login" state={{ from: location.pathname + location.search }} replace />;
  }
  return <>{children}</>;
}

function HomeRedirect() {
  const { t } = useTranslation("common");
  const { isLoading, isAuthenticated, status, userError, refetchAuth } = useAuth();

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
  if (!isAuthenticated && userError) {
    return <ServiceUnavailableState onRetry={() => void refetchAuth()} />;
  }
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
        />
      </div>
    </AppShell>
  );
}

function WorkspaceShell() {
  const { wsId, projId } = useParams<{ wsId: string; projId?: string }>();
  const navigate = useNavigate();
  const [commandPaletteOpen, setCommandPaletteOpen] = useState(false);

  useKeyboardShortcuts(
    [
      { keys: "g i", handler: () => wsId && navigate(`/w/${wsId}/inbox`) },
      { keys: "g m", handler: () => wsId && navigate(`/w/${wsId}/my-issues`) },
      { keys: "g w", handler: () => wsId && navigate(`/w/${wsId}/whiteboards`) },
    ],
    { enabled: Boolean(wsId) }
  );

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

function WorkspaceSettingsTabRedirect() {
  const { wsId, tab } = useParams<{ wsId: string; tab: string }>();
  if (!wsId) return <Navigate to="/" replace />;
  const target =
    isValidWorkspaceTab(tab) && tab !== "general"
      ? `/w/${encodeURIComponent(wsId)}/settings?tab=${encodeURIComponent(tab)}`
      : `/w/${encodeURIComponent(wsId)}/settings`;
  return <Navigate to={target} replace />;
}

export function App() {
  return (
    <Routes>
      <Route path="/setup" element={<SetupPage />} />
      <Route path="/login" element={<LoginPage />} />
      <Route path="/register" element={<RegisterPage />} />
      <Route path="/invite/:token" element={<InviteAcceptPage />} />
      <Route
        path="/intake/:token"
        element={
          <Suspense fallback={<FullPageLoader />}>
            <IntakePublicFormPage />
          </Suspense>
        }
      />
      <Route
        path="/public/pages/:token"
        element={
          <Suspense fallback={<FullPageLoader />}>
            <PublicPageView />
          </Suspense>
        }
      />

      <Route path="/" element={<HomeRedirect />} />

      <Route
        path="/w/:wsId"
        element={
          <RequireAuth>
            <WorkspaceShell />
          </RequireAuth>
        }
      >
        <Route index element={<WorkspaceOverviewPage />} />
        <Route path="nodes" element={<NodesPage />} />
        <Route path="nodes/:nodeId" element={<NodeDetailPage />} />
        <Route
          path="compute"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <ComputePage />
            </Suspense>
          }
        />
        <Route path="printers" element={<PrintersPage />} />
        <Route path="printers/:printerId" element={<PrinterDetailPage />} />
        <Route
          path="slicer"
          element={
            <Suspense fallback={<PageSkeleton variant="split" />}>
              <SlicerPage />
            </Suspense>
          }
        />
        <Route path="pages" element={<PagesPage />} />
        <Route path="pages/:pageId" element={<PagesPage />} />
        <Route
          path="inbox"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <InboxPage />
            </Suspense>
          }
        />
        <Route
          path="my-issues"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <MyIssuesPage />
            </Suspense>
          }
        />
        <Route
          path="whiteboards"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <WhiteboardsPage />
            </Suspense>
          }
        />
        <Route
          path="planning"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <InitiativesPage />
            </Suspense>
          }
        />
        <Route
          path="planner"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <PlannerPage />
            </Suspense>
          }
        />
        <Route
          path="channels"
          element={
            <Suspense fallback={<PageSkeleton variant="split" />}>
              <ChannelsPage />
            </Suspense>
          }
        />
        <Route
          path="checkins"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <CheckinsPage />
            </Suspense>
          }
        />
        <Route
          path="automations"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <AutomationsPage />
            </Suspense>
          }
        />
        <Route path="settings" element={<WorkspaceSettingsPage />} />
        <Route path="settings/:tab" element={<WorkspaceSettingsTabRedirect />} />
        <Route
          path="admin/overview"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemOverviewPage />
            </Suspense>
          }
        />
        <Route
          path="admin/migrations"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemOverviewPage />
            </Suspense>
          }
        />
        <Route
          path="admin/backups"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemBackupsPage />
            </Suspense>
          }
        />
        <Route
          path="admin/database"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemDatabasePage />
            </Suspense>
          }
        />
        <Route
          path="admin/logs"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemLogsPage />
            </Suspense>
          }
        />
        <Route
          path="admin/reports"
          element={
            <Suspense fallback={<PageSkeleton variant="default" />}>
              <SystemReportsPage />
            </Suspense>
          }
        />
        <Route path="projects/:projId">
          <Route index element={<Navigate to="issues" replace />} />
          <Route path="issues" element={<ProjectIssuesPage />} />
          <Route
            path="intake"
            element={
              <Suspense fallback={<PageSkeleton variant="default" />}>
                <IntakePage />
              </Suspense>
            }
          />
          <Route path="cycles" element={<CyclesPage />} />
          <Route path="modules" element={<ModulesPage />} />
          <Route
            path="planning"
            element={
              <Suspense fallback={<PageSkeleton variant="default" />}>
                <ProjectPlanningPage />
              </Suspense>
            }
          />
          <Route
            path="insights"
            element={
              <Suspense fallback={<PageSkeleton variant="default" />}>
                <InsightsPage />
              </Suspense>
            }
          />
          <Route path="pages" element={<PagesPage />} />
          <Route path="pages/:pageId" element={<PagesPage />} />
          <Route
            path="whiteboards"
            element={
              <Suspense fallback={<PageSkeleton variant="default" />}>
                <WhiteboardsPage />
              </Suspense>
            }
          />
          <Route path="settings" element={<ProjectSettingsPage />} />
        </Route>
      </Route>

      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}
