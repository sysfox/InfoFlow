import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Cloud, Plus, Printer, Radar, RefreshCw, Scissors, Search, Stethoscope } from "lucide-react";
import { api } from "../../api/client";
import { useTelemetryStream } from "../../hooks/useTelemetryStream";
import { nodesApi } from "../nodes/api";
import { printersApi } from "./api";
import {
  BAMBU_MODELS,
  brandLabel,
  FLASHFORGE_MODELS,
  isPrinterOnline,
  normalizeHexColor,
  normalizePrinterState,
  stateBadgeVariant,
} from "./constants";
import { PrinterCloudPanel } from "./PrinterCloudPanel";
import { PrinterHmsModal } from "./PrinterHmsModal";
import type { ManagedNode, Workspace } from "../../types/api";
import type { DiscoveredPrinter, PrinterBrand } from "./types";
import { Badge, Button, cn, EmptyState, Input, Modal, PageSkeleton, SkeletonCard } from "../../components/ui";

type HubTab = "fleet" | "cloud";

const VALID_HUB_TABS: readonly HubTab[] = ["fleet", "cloud"];

function isValidHubTab(value: string | null): value is HubTab {
  return Boolean(value && VALID_HUB_TABS.includes(value as HubTab));
}

export function PrintersPage() {
  const { t } = useTranslation(["printers", "nodes", "common"]);
  const { wsId = "" } = useParams<{ wsId: string }>();
  const queryClient = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const tabParam = searchParams.get("tab");
  const rawTab: HubTab = isValidHubTab(tabParam) ? tabParam : "fleet";

  const setTab = (next: HubTab) => {
    const params = new URLSearchParams(searchParams);
    if (next === "fleet") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params, { replace: true });
  };
  const [search, setSearch] = useState("");
  const [nodeFilter, setNodeFilter] = useState("");
  const [brandFilter, setBrandFilter] = useState<PrinterBrand | "">("");

  const [discoverOpen, setDiscoverOpen] = useState(false);
  const [pairOpen, setPairOpen] = useState(false);
  const [hmsOpen, setHmsOpen] = useState(false);

  // Pair form state
  const [pairNodeId, setPairNodeId] = useState("");
  const [pairBrand, setPairBrand] = useState<PrinterBrand>("bambulab");
  const [pairModel, setPairModel] = useState("");
  const [pairName, setPairName] = useState("");
  const [pairIp, setPairIp] = useState("");
  const [pairPort, setPairPort] = useState("");
  const [pairTcpPort, setPairTcpPort] = useState("");
  const [pairSerial, setPairSerial] = useState("");
  const [pairCode, setPairCode] = useState("");
  const [pairVerify, setPairVerify] = useState(true);
  const [pairNote, setPairNote] = useState("");
  const [pairError, setPairError] = useState("");

  // Discover state
  const [discNodeId, setDiscNodeId] = useState("");
  const [discBrand, setDiscBrand] = useState("all");
  const [discTimeout, setDiscTimeout] = useState("6");
  const [discResults, setDiscResults] = useState<DiscoveredPrinter[]>([]);
  const [discError, setDiscError] = useState("");

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const role = workspaceQuery.data?.role;
  const isGuest = role === "guest";
  const canManage = role === "owner" || role === "admin";
  const tab: HubTab = !workspaceQuery.isLoading && !canManage && rawTab === "cloud" ? "fleet" : rawTab;

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId],
    queryFn: () => nodesApi.listNodes(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const nodes: ManagedNode[] = nodesQuery.data?.data ?? [];
  const onlineNodes = nodes.filter((n) => n.status === "online");

  const telemetry = useTelemetryStream({
    wsId,
    scope: "printers",
    enabled: Boolean(wsId) && !workspaceQuery.isLoading && !isGuest,
  });

  const printersQuery = useQuery({
    queryKey: ["printers", wsId, nodeFilter, brandFilter, search],
    queryFn: () =>
      printersApi.list(wsId, {
        node_id: nodeFilter || undefined,
        brand: brandFilter || undefined,
        q: search.trim() || undefined,
        refresh: !telemetry.connected,
      }),
    enabled: Boolean(wsId) && !workspaceQuery.isLoading && !isGuest,
    refetchInterval: telemetry.connected ? 30_000 : 4000,
    refetchOnWindowFocus: true,
  });

  const discoverMutation = useMutation({
    mutationFn: () =>
      printersApi.discover(wsId, {
        node_id: discNodeId || onlineNodes[0]?.id || "",
        brand: discBrand,
        timeout_sec: Math.min(15, Math.max(1, Number(discTimeout) || 6)),
      }),
    onSuccess: (res) => {
      setDiscError("");
      setDiscResults(res.printers ?? []);
    },
    onError: (e: Error) => setDiscError(e.message),
  });

  const selectedPairNode = nodes.find((n) => n.id === (pairNodeId || onlineNodes[0]?.id || nodes[0]?.id));
  const isSelectedPairNodeOnline = selectedPairNode?.status === "online";

  const pairMutation = useMutation({
    mutationFn: () =>
      printersApi.create(wsId, {
        node_id: pairNodeId || onlineNodes[0]?.id || nodes[0]?.id || "",
        brand: pairBrand,
        model: pairModel || undefined,
        name: pairName.trim() || undefined,
        serial: pairSerial.trim() || undefined,
        ip: pairIp.trim(),
        port: pairPort ? Number(pairPort) : undefined,
        tcp_port: pairTcpPort ? Number(pairTcpPort) : undefined,
        access_code: pairCode || undefined,
        verify: isSelectedPairNodeOnline && pairVerify,
        note: pairNote.trim() || undefined,
      }),
    onSuccess: () => {
      setPairOpen(false);
      setPairError("");
      void queryClient.invalidateQueries({ queryKey: ["printers", wsId] });
    },
    onError: (e: Error) => setPairError(e.message || t("printers:pair.failed")),
  });

  function openPairWithPrefill(opts: {
    nodeId?: string;
    brand: PrinterBrand;
    ip?: string;
    serial?: string;
    name?: string;
    model?: string;
    accessCode?: string;
  }) {
    const nextNodeId = opts.nodeId || onlineNodes[0]?.id || nodes[0]?.id || "";
    const nextNode = nodes.find((n) => n.id === nextNodeId);
    setPairNodeId(nextNodeId);
    setPairVerify(nextNode?.status === "online");
    setPairBrand(opts.brand);
    setPairIp(opts.ip || "");
    setPairSerial(opts.serial || "");
    setPairName(opts.name || "");
    setPairModel(opts.model || "");
    setPairCode(opts.accessCode || "");
    setPairPort("");
    setPairTcpPort("");
    setPairError("");
    setDiscoverOpen(false);
    setPairOpen(true);
  }

  if (workspaceQuery.isLoading) {
    return <PageSkeleton variant="cards" />;
  }

  if (isGuest) {
    return (
      <div className="p-8 max-w-3xl mx-auto">
        <EmptyState
          icon={<Printer className="h-5 w-5" />}
          title={t("printers:hub.guestTitle")}
        />
      </div>
    );
  }

  const rawPrinters = printersQuery.data?.data ?? [];
  const printers =
    Object.keys(telemetry.livePrinters).length === 0
      ? rawPrinters
      : rawPrinters.map((p) => {
          const live = telemetry.livePrinters[p.id];
          if (!live) return p;
          return {
            ...p,
            online: live.online,
            last_state: live.state || p.last_state,
            last_status: live.status ?? p.last_status,
            last_seen_at: live.ts || p.last_seen_at,
          };
        });
  const summary = printersQuery.data?.summary;
  const modelOptions = pairBrand === "bambulab" ? BAMBU_MODELS : FLASHFORGE_MODELS;

  return (
    <div className="p-4 sm:p-5 lg:p-6 max-w-7xl mx-auto space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <h1 className="text-20 font-semibold text-primary">{t("printers:hub.title")}</h1>
        <div className="flex flex-wrap items-center gap-2">
          <Link
            to={`/w/${wsId}/slicer`}
            className="inline-flex items-center gap-1.5 h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 font-medium text-primary hover:bg-layer-transparent-hover transition-colors"
          >
            <Scissors className="h-3.5 w-3.5" />
            {t("printers:hub.openSlicer")}
          </Link>
          <Button size="sm" variant="secondary" onClick={() => setHmsOpen(true)}>
            <Stethoscope className="h-3.5 w-3.5" />
            {t("printers:hub.hmsBtn")}
          </Button>
          {canManage && (
            <>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  setDiscNodeId(onlineNodes[0]?.id || "");
                  setDiscError("");
                  setDiscoverOpen(true);
                }}
              >
                <Radar className="h-3.5 w-3.5" />
                {t("printers:hub.discoverBtn")}
              </Button>
              <Button
                size="sm"
                variant="primary"
                onClick={() => openPairWithPrefill({ brand: "bambulab" })}
              >
                <Plus className="h-3.5 w-3.5" />
                {t("printers:hub.addPrinterBtn")}
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Tabs */}
      <nav aria-label={t("printers:hub.title")} className="flex items-center gap-1 border-b border-subtle">
        <button
          type="button"
          aria-current={tab === "fleet" ? "page" : undefined}
          onClick={() => setTab("fleet")}
          className={cn(
            "inline-flex items-center gap-1.5 px-3 py-2 text-13 font-medium border-b-2 transition-colors",
            tab === "fleet"
              ? "border-accent-primary text-accent-primary"
              : "border-transparent text-secondary hover:text-primary"
          )}
        >
          <Printer className="h-3.5 w-3.5" />
          {t("printers:hub.tabs.fleet")}
        </button>
        {canManage && (
          <button
            type="button"
            aria-current={tab === "cloud" ? "page" : undefined}
            onClick={() => setTab("cloud")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-2 text-13 font-medium border-b-2 transition-colors",
              tab === "cloud"
                ? "border-accent-primary text-accent-primary"
                : "border-transparent text-secondary hover:text-primary"
            )}
          >
            <Cloud className="h-3.5 w-3.5" />
            {t("printers:hub.tabs.cloud")}
          </button>
        )}
      </nav>

      <div key={tab} className="if-tab-enter">
      {tab === "cloud" && canManage ? (
        <PrinterCloudPanel
          wsId={wsId}
          nodes={nodes}
          onImportDevice={(d) =>
            openPairWithPrefill({
              nodeId: d.nodeId,
              brand: d.brand,
              serial: d.serial,
              name: d.name,
              model: d.model,
              accessCode: d.accessCode,
            })
          }
        />
      ) : (
        <div className="space-y-4">
          {/* KPIs */}
          <div className="grid grid-cols-3 lg:grid-cols-6 gap-2 sm:gap-3">
            <KpiCard label={t("printers:kpi.total")} value={summary?.total_printers ?? 0} />
            <KpiCard label={t("printers:kpi.printing")} value={summary?.printing_count ?? 0} tone="accent" />
            <KpiCard label={t("printers:kpi.paused")} value={summary?.paused_count ?? 0} tone="warning" />
            <KpiCard label={t("printers:kpi.errors")} value={summary?.error_count ?? 0} tone="danger" />
            <KpiCard label={t("printers:kpi.flashforge")} value={summary?.flashforge_count ?? 0} />
            <KpiCard label={t("printers:kpi.bambulab")} value={summary?.bambulab_count ?? 0} />
          </div>

          {/* Filter bar */}
          <div className="flex flex-col sm:flex-row sm:items-center gap-2">
            <div className="flex items-center gap-2 sm:flex-1 min-w-0">
              <div className="relative flex-1 min-w-0">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-tertiary" />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={t("printers:filters.searchPlaceholder")}
                  className="h-9 w-full rounded-md border border-subtle bg-layer-1 pl-8 pr-3 text-13 text-primary placeholder:text-tertiary focus:border-accent-primary focus:outline-none"
                />
              </div>
              <Button
                size="icon"
                variant="ghost"
                className="sm:hidden if-touch-target h-9 w-9 shrink-0"
                aria-label={t("printers:detail.refresh")}
                onClick={() => void printersQuery.refetch()}
              >
                <RefreshCw className={cn("h-3.5 w-3.5", printersQuery.isFetching && "animate-spin")} />
              </Button>
            </div>
            <div className="grid grid-cols-2 sm:flex sm:items-center gap-2 shrink-0">
              <select
                aria-label={t("printers:filters.allNodes")}
                className="h-9 min-w-0 sm:min-w-[128px] rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
                value={nodeFilter}
                onChange={(e) => setNodeFilter(e.target.value)}
              >
                <option value="">{t("printers:filters.allNodes")}</option>
                {nodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
              </select>
              <select
                aria-label={t("printers:filters.allBrands")}
                className="h-9 min-w-0 sm:min-w-[120px] rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
                value={brandFilter}
                onChange={(e) => setBrandFilter(e.target.value as PrinterBrand | "")}
              >
                <option value="">{t("printers:filters.allBrands")}</option>
                <option value="flashforge">{t("printers:kpi.flashforge")}</option>
                <option value="bambulab">{t("printers:kpi.bambulab")}</option>
              </select>
              <span className="hidden sm:inline-flex shrink-0">
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t("printers:detail.refresh")}
                  onClick={() => void printersQuery.refetch()}
                >
                  <RefreshCw className={cn("h-3.5 w-3.5", printersQuery.isFetching && "animate-spin")} />
                </Button>
              </span>
            </div>
          </div>

          {/* Cards */}
          {printersQuery.isLoading ? (
            <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4" role="status" aria-busy="true">
              {Array.from({ length: 3 }).map((_, i) => (
                <SkeletonCard key={i} lines={2} hasFooter />
              ))}
            </div>
          ) : printersQuery.isError ? (
            <div className="rounded-xl border border-subtle bg-surface-1 p-6 text-13 text-danger-primary">
              {t("printers:fleet.loadFailed")}
            </div>
          ) : printers.length === 0 ? (
            <EmptyState
              icon={<Printer className="h-5 w-5" />}
              title={t("printers:fleet.emptyTitle")}
              action={
                canManage ? (
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setDiscNodeId(onlineNodes[0]?.id || "");
                        setDiscError("");
                        setDiscoverOpen(true);
                      }}
                    >
                      <Radar className="h-3.5 w-3.5" />
                      {t("printers:hub.discoverBtn")}
                    </Button>
                    <Button
                      size="sm"
                      variant="primary"
                      onClick={() => openPairWithPrefill({ brand: "bambulab" })}
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t("printers:hub.addPrinterBtn")}
                    </Button>
                  </div>
                ) : undefined
              }
            />
          ) : (
            <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
              {printers.map((p) => {
                const st = p.last_status;
                const printerOnline = isPrinterOnline(p);
                const stateKey = printerOnline ? normalizePrinterState(st?.state ?? p.last_state) : "offline";
                const nozzle = st?.nozzle_temps?.[0];
                const pct = st?.progress_percent ?? 0;
                const slots = st?.material_system?.slots ?? [];
                return (
                  <Link
                    key={p.id}
                    to={`/w/${wsId}/printers/${p.id}`}
                    className="group rounded-xl border border-subtle bg-surface-1 p-4 space-y-3 hover:border-strong transition-colors"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="text-14 font-semibold text-primary truncate group-hover:text-accent-primary transition-colors">
                            {p.name}
                          </span>
                          <Badge variant={stateBadgeVariant(stateKey)}>
                            {t(`printers:states.${stateKey}` as "printers:states.idle", { defaultValue: stateKey })}
                          </Badge>
                        </div>
                        <p className="mt-0.5 text-11 text-tertiary font-code truncate">
                          {brandLabel(p.brand)} · {p.model || "-"} · {p.ip || p.connection_mode}
                        </p>
                      </div>
                      <Badge variant={printerOnline ? "success" : "neutral"}>
                        {printerOnline ? t("printers:fleet.printerOnline") : t("printers:fleet.printerOffline")}
                      </Badge>
                    </div>

                    <div className="grid grid-cols-3 gap-2 text-12">
                      <div className="rounded-lg bg-layer-1 p-2">
                        <div className="text-10 text-tertiary">{t("printers:fleet.nozzle")}</div>
                        <div className="font-code text-primary tabular-nums">
                          {nozzle ? `${nozzle.current.toFixed(0)}/${nozzle.target.toFixed(0)}°` : "-"}
                        </div>
                      </div>
                      <div className="rounded-lg bg-layer-1 p-2">
                        <div className="text-10 text-tertiary">{t("printers:fleet.bed")}</div>
                        <div className="font-code text-primary tabular-nums">
                          {st?.bed_temp ? `${st.bed_temp.current.toFixed(0)}/${st.bed_temp.target.toFixed(0)}°` : "-"}
                        </div>
                      </div>
                      <div className="rounded-lg bg-layer-1 p-2">
                        <div className="text-10 text-tertiary">{t("printers:fleet.chamber")}</div>
                        <div className="font-code text-primary tabular-nums">
                          {st?.chamber_temp ? `${st.chamber_temp.current.toFixed(0)}°` : "-"}
                        </div>
                      </div>
                    </div>

                    {st?.current_file && !st.current_file.includes("__no_such_file__") && (
                      <div className="space-y-1">
                        <div className="flex items-center justify-between text-11 text-secondary">
                          <span className="truncate">{st.current_file}</span>
                          <span className="font-code ml-2 tabular-nums">{pct.toFixed(0)}%</span>
                        </div>
                        <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                          <div
                            className="h-full bg-accent-primary rounded-full transition-[width] duration-150 ease-linear"
                            style={{ width: `${Math.min(100, pct)}%` }}
                          />
                        </div>
                      </div>
                    )}

                    {slots.length > 0 && (
                      <div className="flex items-center gap-1.5 flex-wrap">
                        {slots.slice(0, 8).map((s) => (
                          <span
                            key={`${s.unit_id}-${s.slot_id}`}
                            title={`${s.material || "Empty"}`}
                            className={cn(
                              "h-4 w-4 rounded-full border",
                              s.active ? "border-accent-primary ring-2 ring-accent-subtle" : "border-subtle"
                            )}
                            style={{ backgroundColor: s.has_filament ? normalizeHexColor(s.color_rgba) : "transparent" }}
                          />
                        ))}
                      </div>
                    )}

                    <div className="flex items-center justify-between text-11 text-tertiary pt-1 border-t border-subtle">
                      <span className="truncate">{p.node_name || p.node_id.slice(0, 8)}</span>
                      <span className="text-accent-primary font-medium">{t("printers:fleet.openWorkbench")} →</span>
                    </div>
                  </Link>
                );
              })}
            </div>
          )}
        </div>
      )}
      </div>

      {/* Discover Modal */}
      <Modal
        open={discoverOpen}
        onClose={() => setDiscoverOpen(false)}
        title={t("printers:discover.title")}
      >
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("printers:discover.selectNode")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={discNodeId}
                onChange={(e) => setDiscNodeId(e.target.value)}
              >
                {onlineNodes.length === 0 && <option value="">{t("printers:discover.noOnlineNodes")}</option>}
                {onlineNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
              </select>
            </label>
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("printers:discover.brandFilter")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={discBrand}
                onChange={(e) => setDiscBrand(e.target.value)}
              >
                <option value="all">{t("printers:discover.allBrands")}</option>
                <option value="flashforge">{t("printers:kpi.flashforge")}</option>
                <option value="bambulab">{t("printers:kpi.bambulab")}</option>
              </select>
            </label>
            <Input
              label={t("printers:discover.timeoutSec")}
              type="number"
              min={1}
              max={15}
              value={discTimeout}
              onChange={(e) => setDiscTimeout(e.target.value)}
            />
          </div>

          <div className="flex justify-end">
            <Button
              size="sm"
              variant="primary"
              loading={discoverMutation.isPending}
              disabled={onlineNodes.length === 0}
              onClick={() => discoverMutation.mutate()}
            >
              <Radar className="h-3.5 w-3.5" />
              {discoverMutation.isPending ? t("printers:discover.scanning") : t("printers:discover.scanBtn")}
            </Button>
          </div>

          {discError && <p className="text-12 text-danger-primary">{discError}</p>}

          {discResults.length > 0 ? (
            <div className="space-y-2">
              <div className="text-12 text-secondary">{t("printers:discover.foundCount", { count: discResults.length })}</div>
              {discResults.map((dp, idx) => {
                const brandNorm: PrinterBrand = dp.brand.toLowerCase().includes("bambu") ? "bambulab" : "flashforge";
                return (
                  <div
                    key={`${dp.ip}-${dp.serial || idx}`}
                    className="flex items-center justify-between gap-2 rounded-lg border border-subtle bg-layer-1 px-3 py-2"
                  >
                    <div className="min-w-0">
                      <div className="text-13 font-medium text-primary truncate">
                        {dp.name || dp.model || brandLabel(brandNorm)}
                      </div>
                      <div className="text-11 font-code text-tertiary truncate">
                        {brandLabel(brandNorm)} · {dp.ip}:{dp.port} · {dp.serial || "-"}
                      </div>
                    </div>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() =>
                        openPairWithPrefill({
                          nodeId: discNodeId || onlineNodes[0]?.id,
                          brand: brandNorm,
                          ip: dp.ip,
                          serial: dp.serial || "",
                          name: dp.name || "",
                          model: dp.model || "",
                        })
                      }
                    >
                      {t("printers:discover.pairThis")}
                    </Button>
                  </div>
                );
              })}
            </div>
          ) : (
            !discoverMutation.isPending &&
            discoverMutation.isSuccess && <p className="text-12 text-tertiary">{t("printers:discover.noResults")}</p>
          )}
        </div>
      </Modal>

      {/* Pair Modal */}
      <Modal
        open={pairOpen}
        onClose={() => setPairOpen(false)}
        title={t("printers:pair.title")}
        footer={
          <>
            <Button variant="ghost" onClick={() => setPairOpen(false)}>
              {t("common:actions.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={pairMutation.isPending}
              disabled={!pairIp.trim() || (!pairNodeId && onlineNodes.length === 0 && nodes.length === 0)}
              onClick={() => {
                setPairError("");
                pairMutation.mutate();
              }}
            >
              {t("printers:pair.submit")}
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("printers:pair.nodeField")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={pairNodeId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setPairNodeId(nextId);
                  const nextNode = nodes.find((n) => n.id === nextId);
                  setPairVerify(nextNode?.status === "online");
                }}
              >
                {nodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({t(`nodes:fleet.statuses.${n.status}` as "nodes:fleet.statuses.offline", { defaultValue: n.status })})
                  </option>
                ))}
              </select>
            </label>
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("printers:pair.brandField")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={pairBrand}
                onChange={(e) => {
                  setPairBrand(e.target.value as PrinterBrand);
                  setPairModel("");
                }}
              >
                <option value="bambulab">{t("printers:kpi.bambulab")}</option>
                <option value="flashforge">{t("printers:kpi.flashforge")}</option>
              </select>
            </label>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("printers:pair.modelField")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={pairModel}
                onChange={(e) => setPairModel(e.target.value)}
              >
                <option value="">{t("printers:pair.autoDetect")}</option>
                {modelOptions.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.label}
                  </option>
                ))}
              </select>
            </label>
            <Input
              label={t("printers:pair.nameField")}
              placeholder={t("printers:pair.namePlaceholder")}
              value={pairName}
              onChange={(e) => setPairName(e.target.value)}
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <Input
              label={t("printers:pair.ipField")}
              placeholder={t("printers:pair.ipPlaceholder")}
              value={pairIp}
              onChange={(e) => setPairIp(e.target.value)}
            />
            <Input
              label={t("printers:pair.portField")}
              type="number"
              value={pairPort}
              onChange={(e) => setPairPort(e.target.value)}
            />
            <Input
              label={t("printers:pair.tcpPortField")}
              type="number"
              value={pairTcpPort}
              onChange={(e) => setPairTcpPort(e.target.value)}
            />
          </div>

          <Input
            label={t("printers:pair.serialField")}
            value={pairSerial}
            onChange={(e) => setPairSerial(e.target.value)}
          />
          <Input
            label={t("printers:pair.accessCodeField")}
            type="password"
            value={pairCode}
            onChange={(e) => setPairCode(e.target.value)}
          />
          <Input
            label={t("printers:pair.noteField")}
            value={pairNote}
            onChange={(e) => setPairNote(e.target.value)}
          />

          <label
            className={cn(
              "flex items-center gap-2 text-12 text-secondary",
              !isSelectedPairNodeOnline && "opacity-60 cursor-not-allowed"
            )}
          >
            <input
              type="checkbox"
              checked={isSelectedPairNodeOnline && pairVerify}
              disabled={!isSelectedPairNodeOnline}
              onChange={(e) => setPairVerify(e.target.checked)}
              className="rounded border-subtle disabled:cursor-not-allowed"
            />
            <span>{t("printers:pair.verifyToggle")}</span>
          </label>

          {pairError && <p className="text-12 text-danger-primary">{pairError}</p>}
        </div>
      </Modal>

      <PrinterHmsModal
        open={hmsOpen}
        onClose={() => setHmsOpen(false)}
        wsId={wsId}
        nodes={nodes}
        canManage={canManage}
      />
    </div>
  );
}

function KpiCard({
  label,
  value,
  tone,
}: {
  label: string;
  value: number;
  tone?: "accent" | "warning" | "danger";
}) {
  const color =
    tone === "accent"
      ? "text-accent-primary"
      : tone === "warning"
        ? "text-warning-primary"
        : tone === "danger"
          ? "text-danger-primary"
          : "text-primary";
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 px-2.5 py-2 sm:p-3.5">
      <div className="text-10 sm:text-11 text-tertiary truncate">{label}</div>
      <div className={cn("mt-0.5 sm:mt-1 text-16 sm:text-20 font-semibold font-code tabular-nums", color)}>{value}</div>
    </div>
  );
}
