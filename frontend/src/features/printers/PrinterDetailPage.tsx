import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  ArrowLeft,
  Cloud,
  FileBox,
  Layers,
  Move,
  Plug,
  Printer,
  RefreshCw,
  Scissors,
  Settings,
  Trash2,
  Unplug,
} from "lucide-react";
import { api } from "../../api/client";
import { useTelemetryStream } from "../../hooks/useTelemetryStream";
import { nodesApi } from "../nodes/api";
import { printersApi } from "./api";
import { brandLabel, isPrinterOnline, normalizePrinterState, stateBadgeVariant } from "./constants";
import { PrinterOverviewTab } from "./PrinterOverviewTab";
import { PrinterMotionTab } from "./PrinterMotionTab";
import { PrinterMaterialTab } from "./PrinterMaterialTab";
import { PrinterFilesTab } from "./PrinterFilesTab";
import { PrinterAdvancedTab } from "./PrinterAdvancedTab";
import { PrinterCloudPanel } from "./PrinterCloudPanel";
import { EntityLinkedIssuesSection } from "../entity-links";
import type { ManagedNode, Workspace } from "../../types/api";
import { Badge, Button, cn, ConfirmDeleteModal, EmptyState, PageSkeleton } from "../../components/ui";

type DetailTab = "overview" | "motion" | "material" | "files" | "advanced" | "cloud";

const VALID_DETAIL_TABS: readonly DetailTab[] = [
  "overview",
  "motion",
  "material",
  "files",
  "advanced",
  "cloud",
];

function isValidDetailTab(value: string | null): value is DetailTab {
  return Boolean(value && VALID_DETAIL_TABS.includes(value as DetailTab));
}

export function PrinterDetailPage() {
  const { t } = useTranslation(["printers", "common"]);
  const { wsId = "", printerId = "" } = useParams<{ wsId: string; printerId: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const tabParam = searchParams.get("tab");
  const rawTab: DetailTab = isValidDetailTab(tabParam) ? tabParam : "overview";
  const [feedback, setFeedback] = useState("");
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  const setTab = (next: DetailTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "overview") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });
  const role = workspaceQuery.data?.role;
  const canManage = role === "owner" || role === "admin";
  const tab: DetailTab = !workspaceQuery.isLoading && !canManage && rawTab === "cloud" ? "overview" : rawTab;

  const printerQuery = useQuery({
    queryKey: ["printer", wsId, printerId],
    queryFn: () => printersApi.get(wsId, printerId),
    enabled: Boolean(wsId && printerId),
  });

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId],
    queryFn: () => nodesApi.listNodes(wsId),
    enabled: Boolean(wsId && tab === "cloud"),
  });

  const printer = printerQuery.data;
  const telemetry = useTelemetryStream({
    wsId,
    scope: "printers",
    enabled: Boolean(wsId && printerId && printer?.node_connected),
  });
  const livePrinter = telemetry.livePrinters[printerId];

  const statusQuery = useQuery({
    queryKey: ["printer-status", wsId, printerId],
    queryFn: () => printersApi.status(wsId, printerId),
    enabled: Boolean(wsId && printerId && printer?.node_connected),
    refetchInterval: (q) => {
      if (!printer?.node_connected) return false;
      if (telemetry.connected && livePrinter) return 30_000;
      return q.state.error ? 10_000 : 4000;
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => printersApi.remove(wsId, printerId),
    onSuccess: () => {
      setDeleteOpen(false);
      void queryClient.invalidateQueries({ queryKey: ["printers", wsId] });
      navigate(`/w/${wsId}/printers`, { replace: true });
    },
    onError: (e: Error) => setDeleteError(e.message),
  });

  async function runCommand(action: string, params: Record<string, unknown> = {}): Promise<Record<string, unknown> | void> {
    try {
      const res = await printersApi.command(wsId, printerId, action, params);
      setFeedback(t("overview.commandOk", { action }));
      void statusQuery.refetch();
      return res;
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setFeedback(t("overview.commandFailed", { message: msg }));
      return undefined;
    }
  }

  async function handleForceSync() {
    try {
      await printersApi.status(wsId, printerId, { forcePushall: true });
      void statusQuery.refetch();
      setFeedback(t("overview.commandOk", { action: "pushall" }));
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    }
  }

  if (printerQuery.isLoading || workspaceQuery.isLoading) {
    return <PageSkeleton variant="detail" />;
  }

  if (!printer) {
    return (
      <div className="p-8 max-w-4xl mx-auto space-y-4">
        <Link to={`/w/${wsId}/printers`} className="inline-flex items-center gap-1.5 text-13 text-secondary hover:text-primary">
          <ArrowLeft className="h-4 w-4" />
          {t("detail.backToFleet")}
        </Link>
        <EmptyState
          icon={<Printer className="h-5 w-5" />}
          title={t("detail.notFound")}
        />
      </div>
    );
  }

  const printerOnline = !printer.node_connected
    ? false
    : livePrinter
      ? livePrinter.online && normalizePrinterState(livePrinter.state) !== "offline"
      : statusQuery.isError
        ? false
        : statusQuery.isSuccess
          ? normalizePrinterState(statusQuery.data.status.state) !== "offline"
          : isPrinterOnline(printer);
  const liveStatus = livePrinter?.status
    ? livePrinter.status
    : statusQuery.isError
      ? null
      : (statusQuery.data?.status ?? printer.last_status ?? null);
  const cameraInfo = statusQuery.data?.camera_info ?? null;
  const hmsDecoded = livePrinter?.hms_decoded ?? statusQuery.data?.hms_decoded ?? [];
  const stateKey = printerOnline
    ? normalizePrinterState(livePrinter?.state ?? liveStatus?.state ?? printer.last_state)
    : "offline";
  const nodes: ManagedNode[] = nodesQuery.data?.data ?? [];

  const tabs: Array<{ id: DetailTab; label: string; icon: typeof Activity; adminOnly?: boolean }> = [
    { id: "overview", label: t("detail.tabs.overview"), icon: Activity },
    { id: "motion", label: t("detail.tabs.motion"), icon: Move },
    { id: "material", label: t("detail.tabs.material"), icon: Layers },
    { id: "files", label: t("detail.tabs.files"), icon: FileBox },
    { id: "advanced", label: t("detail.tabs.advanced"), icon: Settings },
    { id: "cloud", label: t("detail.tabs.cloud"), icon: Cloud, adminOnly: true },
  ];

  return (
    <div className="p-4 sm:p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-1 min-w-0">
          <Link to={`/w/${wsId}/printers`} className="inline-flex items-center gap-1 text-12 text-tertiary hover:text-primary">
            <ArrowLeft className="h-3.5 w-3.5" />
            {t("detail.backToFleet")}
          </Link>
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-20 font-semibold text-primary truncate">{printer.name}</h1>
            <Badge variant={stateBadgeVariant(stateKey)}>
              {t(`states.${stateKey}` as "states.idle", { defaultValue: stateKey })}
            </Badge>
            <Badge variant={printerOnline ? "success" : "neutral"}>
              {printerOnline ? t("fleet.printerOnline") : t("fleet.printerOffline")}
            </Badge>
          </div>
          <p className="text-12 font-code text-tertiary">
            {brandLabel(printer.brand)} · {printer.model || "-"} · {printer.ip || printer.connection_mode} · SN: {printer.serial || "-"}
            {printer.firmware_version ? ` · FW ${printer.firmware_version}` : ""}
          </p>
        </div>

        <div className="grid grid-cols-2 sm:flex sm:flex-wrap items-center gap-2 w-full sm:w-auto [&>*]:justify-center sm:[&>*]:justify-start">
          <Link
            to={`/w/${wsId}/slicer?printerId=${encodeURIComponent(printerId)}`}
            className="if-btn inline-flex items-center justify-center gap-1.5 h-9 sm:h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 font-medium text-primary hover:bg-layer-transparent-hover transition-colors whitespace-nowrap"
          >
            <Scissors className="h-3.5 w-3.5 shrink-0" />
            {t("detail.openSlicer")}
          </Link>
          <Button size="sm" variant="secondary" disabled={!printer.node_connected} onClick={() => void statusQuery.refetch()}>
            <RefreshCw className={cn("h-3.5 w-3.5", statusQuery.isFetching && "animate-spin")} />
            {t("detail.refresh")}
          </Button>
          {printer.brand === "bambulab" && canManage && (
            <Button size="sm" variant="ghost" disabled={!printer.node_connected} onClick={() => void handleForceSync()}>
              {t("detail.forcePushall")}
            </Button>
          )}
          {canManage && (
            <>
              <Button
                size="sm"
                variant="ghost"
                disabled={!printer.node_connected}
                onClick={() =>
                  void printersApi
                    .connect(wsId, printerId)
                    .then(() => {
                      setFeedback(t("overview.commandOk", { action: "connect" }));
                      void statusQuery.refetch();
                      void printerQuery.refetch();
                    })
                    .catch((e: Error) => setFeedback(e.message))
                }
              >
                <Plug className="h-3.5 w-3.5" />
                {t("detail.connect")}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={!printer.node_connected}
                onClick={() =>
                  void printersApi
                    .disconnect(wsId, printerId)
                    .then(() => setFeedback(t("overview.commandOk", { action: "disconnect" })))
                    .catch((e: Error) => setFeedback(e.message))
                }
              >
                <Unplug className="h-3.5 w-3.5" />
                {t("detail.disconnect")}
              </Button>
              <Button
                size="sm"
                variant="danger"
                onClick={() => {
                  setDeleteError("");
                  setDeleteOpen(true);
                }}
              >
                <Trash2 className="h-3.5 w-3.5" />
                {t("detail.delete")}
              </Button>
            </>
          )}
        </div>
      </div>

      {!printer.node_connected && (
        <div className="rounded-lg border border-warning-subtle bg-warning-subtle/20 px-3 py-2 text-12 text-warning-primary">
          {t("detail.nodeOfflineBanner")}
        </div>
      )}

      {feedback && (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2 text-12 text-secondary flex items-center justify-between">
          <span>{feedback}</span>
          <button type="button" className="text-tertiary hover:text-primary" onClick={() => setFeedback("")}>
            {t("detail.dismiss")}
          </button>
        </div>
      )}

      {/* Tabs */}
      <nav aria-label={printer.name} className="if-scroll-fade-x flex items-center gap-1 border-b border-subtle overflow-x-auto scrollbar-none">
        {tabs
          .filter((tb) => !tb.adminOnly || canManage)
          .map((tb) => {
            const Icon = tb.icon;
            const active = tab === tb.id;
            return (
              <button
                key={tb.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => setTab(tb.id)}
                className={cn(
                  "inline-flex items-center gap-1.5 px-3 py-2.5 sm:py-2 text-13 font-medium border-b-2 transition-colors whitespace-nowrap shrink-0",
                  active
                    ? "border-accent-primary text-accent-primary"
                    : "border-transparent text-secondary hover:text-primary"
                )}
              >
                <Icon className="h-3.5 w-3.5" />
                {tb.label}
              </button>
            );
          })}
      </nav>

      <div key={tab} className="if-tab-enter">
      {tab === "overview" && (
        <div className="space-y-4">
          <PrinterOverviewTab
            wsId={wsId}
            printer={printer}
            status={liveStatus}
            cameraInfo={cameraInfo}
            hmsDecoded={hmsDecoded}
            canManage={canManage}
            onCommand={async (a, p) => {
              await runCommand(a, p);
            }}
          />
          <div className="rounded-xl border border-subtle bg-surface-1 p-4">
            <EntityLinkedIssuesSection
              wsId={wsId}
              entityType="printer"
              entityId={printerId}
              onOpenIssue={(projId, issueId) =>
                navigate(`/w/${wsId}/projects/${projId}/issues?issue=${issueId}`)
              }
            />
          </div>
        </div>
      )}
      {tab === "motion" && <PrinterMotionTab printer={printer} canManage={canManage} onCommand={runCommand} />}
      {tab === "material" && (
        <PrinterMaterialTab
          printer={printer}
          status={liveStatus}
          canManage={canManage}
          onCommand={async (a, p) => {
            await runCommand(a, p);
          }}
        />
      )}
      {tab === "files" && (
        <PrinterFilesTab wsId={wsId} printer={printer} canManage={canManage} onFeedback={setFeedback} />
      )}
      {tab === "advanced" && (
        <PrinterAdvancedTab
          wsId={wsId}
          printer={printer}
          canManage={canManage}
          onCommand={runCommand}
          onFeedback={setFeedback}
        />
      )}
      {tab === "cloud" && canManage && (
        <PrinterCloudPanel
          wsId={wsId}
          nodes={nodes}
          defaultNodeId={printer.node_id}
          defaultBrand={printer.brand}
        />
      )}
      </div>

      <ConfirmDeleteModal
        open={deleteOpen}
        onClose={() => setDeleteOpen(false)}
        onConfirm={() => deleteMutation.mutate()}
        title={t("detail.delete")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.printer")}
        resourceName={printer.name}
        description={t("detail.confirmDelete", { name: printer.name })}
        expectedValue={printer.name}
        requireAck
        confirmText={t("detail.delete")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </div>
  );
}
