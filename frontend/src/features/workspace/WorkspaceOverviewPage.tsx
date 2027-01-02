import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertTriangle,
  Archive,
  CalendarClock,
  CheckSquare,
  CircleDot,
  Contrast,
  FileText,
  FolderKanban,
  Layers,
  Lock,
  Plus,
  Printer,
  Server,
  Settings,
} from "lucide-react";
import { api, ApiError } from "../../api/client";
import { isDateOverdue } from "../issues/issueMeta";
import { fetchMyIssues, myIssuesKeys } from "../my-issues/api";
import { nodesApi } from "../nodes/api";
import { printersApi } from "../printers/api";
import { PortfolioInsightsSection } from "./PortfolioInsightsSection";
import type { Page, Project, Workspace } from "../../types/api";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  ProjectLogo,
  Skeleton,
  SkeletonCard,
} from "../../components/ui";
import {
  PROJECT_IDENTIFIER_MAX_RUNES,
  suggestProjectIdentifier,
  validateProjectIdentifier,
} from "../../lib/projectIdentifier";

export function WorkspaceOverviewPage() {
  const { t } = useTranslation("common");
  const { wsId } = useParams<{ wsId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [createProjectOpen, setCreateProjectOpen] = useState(false);
  const [newProjName, setNewProjName] = useState("");
  const [newProjIdent, setNewProjIdent] = useState("");
  const [newProjIdentEdited, setNewProjIdentEdited] = useState(false);
  const [newProjError, setNewProjError] = useState("");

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
  });

  const workspace = workspaceQuery.data;
  const canAccessWorkspaceTools = Boolean(workspace && workspace.role !== "guest");

  const nodesSummaryQuery = useQuery({
    queryKey: ["nodes", wsId, "overview-summary"],
    queryFn: () => nodesApi.listNodes(wsId!),
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    staleTime: 15_000,
  });

  const printersSummaryQuery = useQuery({
    queryKey: ["printers", wsId, "overview-summary"],
    queryFn: () => printersApi.list(wsId!),
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    staleTime: 15_000,
  });

  const pagesQuery = useQuery({
    queryKey: ["pages", wsId, "workspace"],
    queryFn: async () => {
      const res = await api.getList<Page>(`/api/v1/workspaces/${wsId}/pages`);
      return res.data ?? [];
    },
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    staleTime: 30_000,
  });

  const myIssuesQuery = useQuery({
    queryKey: myIssuesKeys.list(wsId ?? "", { scope: "assigned", limit: 200 }),
    queryFn: () => fetchMyIssues(wsId!, { scope: "assigned", limit: 200 }),
    enabled: Boolean(wsId && canAccessWorkspaceTools),
    staleTime: 30_000,
  });

  const closeCreateProjectModal = () => {
    setCreateProjectOpen(false);
    setNewProjName("");
    setNewProjIdent("");
    setNewProjIdentEdited(false);
    setNewProjError("");
  };

  const createProjectMutation = useMutation({
    mutationFn: (payload: { name: string; identifier: string }) =>
      api.postData<Project>(`/api/v1/workspaces/${wsId}/projects`, payload),
    onSuccess: (project) => {
      void queryClient.invalidateQueries({ queryKey: ["projects", wsId] });
      closeCreateProjectModal();
      navigate(`/w/${wsId}/projects/${project.id}/issues`);
    },
    onError: (err) => {
      setNewProjError(err instanceof ApiError ? err.message : t("modals.createProject.failed"));
    },
  });

  const projects = projectsQuery.data ?? [];
  const nodesSummary = nodesSummaryQuery.data?.summary;
  const printersSummary = printersSummaryQuery.data?.summary;
  const hasHardware = Boolean(
    (nodesSummary?.total_nodes ?? 0) > 0 || (printersSummary?.total_printers ?? 0) > 0
  );
  const docsCount = pagesQuery.data?.length ?? 0;
  const openMyIssues = (myIssuesQuery.data ?? []).filter(
    (item) => item.state?.state_group !== "completed" && item.state?.state_group !== "cancelled"
  );
  const openTasksCount = openMyIssues.length;
  const highPriorityCount = openMyIssues.filter(
    (item) => item.priority === "urgent" || item.priority === "high"
  ).length;
  const overdueCount = openMyIssues.filter((item) => isDateOverdue(item.due_date)).length;

  return (
    <div className="p-4 sm:p-6 lg:p-8 max-w-6xl mx-auto space-y-5 sm:space-y-6">
      {/* Page Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          {workspace && (
            <Avatar
              name={workspace.name}
              color="var(--bg-accent-primary)"
              src={workspace.logo_url}
              size="lg"
              shape="square"
            />
          )}
          <h1 className="text-20 font-semibold tracking-tight text-primary truncate">
            {workspace?.name ?? t("home.overviewTitle")}
          </h1>
        </div>
        {wsId && (
          <div className="flex items-center gap-2 shrink-0">
            <Link
              to={`/w/${wsId}/settings`}
              className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-3 text-12 font-medium whitespace-nowrap text-secondary hover:text-primary hover:border-strong transition-colors"
            >
              <Settings className="h-3.5 w-3.5 shrink-0" />
              <span>{t("nav.settings")}</span>
            </Link>
            {canAccessWorkspaceTools && (
              <Button
                variant="primary"
                size="sm"
                className="h-8 px-3 shrink-0"
                onClick={() => setCreateProjectOpen(true)}
              >
                <Plus className="h-3.5 w-3.5 shrink-0" />
                <span>{t("nav.newProject")}</span>
              </Button>
            )}
          </div>
        )}
      </div>

      {/* Workspace Pulse Strip */}
      {wsId && canAccessWorkspaceTools && (
        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          {hasHardware ? (
            <>
              <Link
                to={`/w/${wsId}/my-issues`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.myTasks")}</span>
                  <CheckSquare className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {myIssuesQuery.isLoading ? (
                    <Skeleton className="h-6 w-10" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                      {openTasksCount}
                    </span>
                  )}
                  <div className="min-h-[18px]" aria-hidden="true" />
                </div>
              </Link>

              <Link
                to={`/w/${wsId}/nodes`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.nodes")}</span>
                  <Server className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {nodesSummaryQuery.isLoading ? (
                    <Skeleton className="h-6 w-14" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums whitespace-nowrap">
                      {nodesSummary
                        ? `${nodesSummary.online_nodes} / ${nodesSummary.total_nodes}`
                        : "0 / 0"}
                    </span>
                  )}
                  <div className="flex flex-wrap items-center gap-1.5 min-h-[18px]">
                    <span className="text-11 text-tertiary whitespace-nowrap">
                      {t("home.pulse.online")}
                    </span>
                    {nodesSummary && nodesSummary.firing_alerts > 0 && (
                      <Badge variant="warning" size="sm">
                        {t("home.pulse.alerts", { count: nodesSummary.firing_alerts })}
                      </Badge>
                    )}
                  </div>
                </div>
              </Link>

              <Link
                to={`/w/${wsId}/printers`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.printers")}</span>
                  <Printer className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {printersSummaryQuery.isLoading ? (
                    <Skeleton className="h-6 w-10" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                      {printersSummary ? printersSummary.total_printers : 0}
                    </span>
                  )}
                  <div className="flex flex-wrap items-center gap-1.5 min-h-[18px]">
                    {printersSummary && printersSummary.printing_count > 0 && (
                      <Badge variant="info" size="sm">
                        {t("home.pulse.printing", { count: printersSummary.printing_count })}
                      </Badge>
                    )}
                  </div>
                </div>
              </Link>
            </>
          ) : (
            <>
              <Link
                to={`/w/${wsId}/my-issues`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.myTasks")}</span>
                  <CheckSquare className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {myIssuesQuery.isLoading ? (
                    <Skeleton className="h-6 w-10" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                      {openTasksCount}
                    </span>
                  )}
                  <div className="min-h-[18px]" aria-hidden="true" />
                </div>
              </Link>

              <Link
                to={`/w/${wsId}/my-issues`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.highPriority")}</span>
                  <AlertTriangle className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {myIssuesQuery.isLoading ? (
                    <Skeleton className="h-6 w-10" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                      {highPriorityCount}
                    </span>
                  )}
                  <div className="min-h-[18px]" aria-hidden="true" />
                </div>
              </Link>

              <Link
                to={`/w/${wsId}/my-issues`}
                className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
              >
                <div className="flex items-center justify-between gap-2 text-secondary">
                  <span className="text-12 font-medium truncate">{t("home.pulse.overdue")}</span>
                  <CalendarClock className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
                </div>
                <div className="mt-2 space-y-1">
                  {myIssuesQuery.isLoading ? (
                    <Skeleton className="h-6 w-10" />
                  ) : (
                    <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                      {overdueCount}
                    </span>
                  )}
                  <div className="min-h-[18px]" aria-hidden="true" />
                </div>
              </Link>
            </>
          )}

          <Link
            to={`/w/${wsId}/pages`}
            className="group flex flex-col justify-between rounded-xl bg-surface-1 border border-subtle p-3.5 sm:p-4 min-h-[88px] sm:min-h-[96px] shadow-raised-100 hover:border-strong transition-colors"
          >
            <div className="flex items-center justify-between gap-2 text-secondary">
              <span className="text-12 font-medium truncate">{t("home.pulse.docs")}</span>
              <FileText className="h-4 w-4 shrink-0 text-icon-tertiary group-hover:text-accent-primary transition-colors" />
            </div>
            <div className="mt-2 space-y-1">
              {pagesQuery.isLoading ? (
                <Skeleton className="h-6 w-10" />
              ) : (
                <span className="block text-20 font-semibold leading-tight text-primary tabular-nums">
                  {docsCount}
                </span>
              )}
              <div className="min-h-[18px]" aria-hidden="true" />
            </div>
          </Link>
        </div>
      )}

      {/* Portfolio Insights Section */}
      {wsId && canAccessWorkspaceTools && (
        <PortfolioInsightsSection wsId={wsId} enabled={canAccessWorkspaceTools} />
      )}

      {/* Projects Section */}
      <section id="workspace-projects" className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <h2 className="text-15 font-semibold text-primary">{t("nav.projects")}</h2>
            <span className="inline-flex h-5 items-center rounded-full bg-layer-1 border border-subtle px-2 text-11 font-medium text-tertiary tabular-nums">
              {projects.length}
            </span>
          </div>
        </div>

        {projectsQuery.isLoading ? (
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
            {Array.from({ length: 3 }).map((_, i) => (
              <SkeletonCard key={i} lines={2} hasFooter />
            ))}
          </div>
        ) : projects.length === 0 ? (
          <EmptyState
            icon={<FolderKanban className="h-5 w-5" />}
            title={t("home.noProjectsTitle")}
            action={
              canAccessWorkspaceTools ? (
                <Button variant="primary" size="sm" onClick={() => setCreateProjectOpen(true)}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t("home.createProject")}</span>
                </Button>
              ) : undefined
            }
          />
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
            {projects.map((p) => (
              <div
                key={p.id}
                className="flex flex-col rounded-xl bg-surface-1 border border-subtle shadow-raised-100 hover:border-strong transition-colors overflow-hidden"
              >
                <Link
                  to={`/w/${wsId}/projects/${p.id}/issues`}
                  className="group flex-1 p-4 block"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <ProjectLogo
                        name={p.name}
                        identifier={p.identifier}
                        icon={p.icon}
                        logoUrl={p.logo_url}
                        className="h-8 w-8 text-12"
                        iconClassName="h-4 w-4"
                      />
                      <div className="min-w-0">
                        <p className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary transition-colors">
                          {p.name}
                        </p>
                        <p className="text-11 font-code text-tertiary">{p.identifier}</p>
                      </div>
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      {p.is_private && (
                        <Badge variant="warning" size="sm">
                          <Lock className="h-3 w-3" />
                        </Badge>
                      )}
                      {p.is_archived && (
                        <Badge variant="neutral" size="sm">
                          <Archive className="h-3 w-3" />
                        </Badge>
                      )}
                    </div>
                  </div>
                  {p.description && (
                    <p className="mt-3 text-12 text-secondary line-clamp-2">{p.description}</p>
                  )}
                </Link>

                <div className="flex items-center justify-between gap-1 border-t border-subtle bg-layer-1/50 px-2 py-1.5 min-w-0">
                  <div className="flex flex-wrap items-center gap-0.5 min-w-0">
                    <Link
                      to={`/w/${wsId}/projects/${p.id}/issues`}
                      className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded px-1.5 py-1.5 sm:py-1 text-11 font-medium text-secondary hover:text-accent-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <CircleDot className="h-3 w-3 shrink-0" />
                      <span>{t("nav.issues")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/projects/${p.id}/cycles`}
                      className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded px-1.5 py-1.5 sm:py-1 text-11 font-medium text-secondary hover:text-accent-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Contrast className="h-3 w-3 shrink-0" />
                      <span>{t("nav.cycles")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/projects/${p.id}/modules`}
                      className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded px-1.5 py-1.5 sm:py-1 text-11 font-medium text-secondary hover:text-accent-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <Layers className="h-3 w-3 shrink-0" />
                      <span>{t("nav.modules")}</span>
                    </Link>
                    <Link
                      to={`/w/${wsId}/projects/${p.id}/pages`}
                      className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded px-1.5 py-1.5 sm:py-1 text-11 font-medium text-secondary hover:text-accent-primary hover:bg-layer-transparent-hover transition-colors"
                    >
                      <FileText className="h-3 w-3 shrink-0" />
                      <span>{t("nav.pages")}</span>
                    </Link>
                  </div>
                  <Link
                    to={`/w/${wsId}/projects/${p.id}/settings`}
                    className="inline-flex shrink-0 items-center justify-center rounded px-2 py-1.5 sm:py-1 text-11 font-medium text-secondary hover:text-accent-primary hover:bg-layer-transparent-hover transition-colors"
                    aria-label={t("nav.settings")}
                    title={t("nav.settings")}
                  >
                    <Settings className="h-3 w-3" />
                  </Link>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <Modal
        open={createProjectOpen}
        onClose={closeCreateProjectModal}
        title={t("modals.createProject.title")}
        footer={
          <>
            <Button variant="ghost" onClick={closeCreateProjectModal}>
              {t("actions.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={createProjectMutation.isPending}
              onClick={() => {
                setNewProjError("");
                if (!newProjName.trim() || !newProjIdent.trim()) {
                  setNewProjError(t("modals.createProject.validationError"));
                  return;
                }
                const identRes = validateProjectIdentifier(newProjIdent);
                if (!identRes.ok) {
                  setNewProjError(t("modals.createProject.identifierInvalid"));
                  return;
                }
                createProjectMutation.mutate({
                  name: newProjName.trim(),
                  identifier: identRes.value,
                });
              }}
            >
              {t("modals.createProject.submit")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <Input
            id="overview-new-proj-name"
            label={t("modals.createProject.nameLabel")}
            placeholder={t("modals.createProject.namePlaceholder")}
            value={newProjName}
            autoFocus
            onChange={(e) => {
              const val = e.target.value;
              setNewProjName(val);
              if (!newProjIdentEdited) {
                setNewProjIdent(suggestProjectIdentifier(val));
              }
            }}
          />
          <Input
            id="overview-new-proj-ident"
            label={t("modals.createProject.identifierLabel")}
            placeholder={t("modals.createProject.identifierPlaceholder")}
            maxLength={PROJECT_IDENTIFIER_MAX_RUNES}
            value={newProjIdent}
            onChange={(e) => {
              const val = e.target.value;
              setNewProjIdent(val);
              setNewProjIdentEdited(val.trim().length > 0);
            }}
          />
          {newProjError && <p className="text-12 text-danger-primary">{newProjError}</p>}
        </div>
      </Modal>
    </div>
  );
}
