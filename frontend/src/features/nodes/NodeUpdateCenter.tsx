import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowUpCircle, ChevronRight, Download, RefreshCw, Trash2, Upload } from "lucide-react";
import { formatDateTime } from "../../i18n/format";
import { nodesApi } from "./api";
import { UpdateResultStrip } from "./NodeUpdateFeedback";
import { deriveFleetUpdateState, useFleetUpdate } from "./useNodeUpdates";
import { formatBytes, formatVersion, isReleaseCompatibleWithNode, resolveReleaseDownloadUrl, triggerSignedDownload } from "./utils";
import type { ManagedNode, NodeKind, NodeRelease } from "../../types/api";
import { Badge, Button, cn, Input, Modal } from "../../components/ui";

const PLATFORM_TARGETS: ReadonlyArray<{
  kind: NodeKind;
  os: "linux" | "windows";
  arch: "amd64" | "arm64";
}> = [
  { kind: "gateway", os: "linux", arch: "amd64" },
  { kind: "gateway", os: "linux", arch: "arm64" },
  { kind: "compute", os: "windows", arch: "amd64" },
  { kind: "compute", os: "linux", arch: "amd64" },
  { kind: "compute", os: "linux", arch: "arm64" },
];

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function NodeUpdateCenter({
  wsId,
  canManage,
  isSystemAdmin,
}: {
  wsId: string;
  canManage: boolean;
  isSystemAdmin: boolean;
}) {
  const { t } = useTranslation("nodes");
  const qc = useQueryClient();
  const fleetUpdate = useFleetUpdate(wsId);

  const [version, setVersion] = useState("0.1.0");
  const [uploadKind, setUploadKind] = useState<NodeKind>("gateway");
  const [uploadOs, setUploadOs] = useState<"linux" | "windows">("linux");
  const [arch, setArch] = useState<"amd64" | "arm64">("amd64");
  const [kindFilter, setKindFilter] = useState<"" | NodeKind>("");
  const [osFilter, setOsFilter] = useState<"" | "linux" | "windows">("");
  const [notes, setNotes] = useState("");
  const [isLatest, setIsLatest] = useState(true);
  const [uploadMsg, setUploadMsg] = useState("");
  const [policyMsg, setPolicyMsg] = useState("");
  const [otaBaseUrl, setOtaBaseUrl] = useState("");
  const [otaAutoCheck, setOtaAutoCheck] = useState(true);
  const [otaIntervalMin, setOtaIntervalMin] = useState("360");
  const [otaAutoSync, setOtaAutoSync] = useState(true);
  const [otaAutoUpdateNodes, setOtaAutoUpdateNodes] = useState(false);
  const [otaDirty, setOtaDirty] = useState(false);
  const [pushRelease, setPushRelease] = useState<NodeRelease | null>(null);
  const [pushFeedback, setPushFeedback] = useState<Record<string, { kind: "ok" | "err"; text: string }>>({});
  const [downloadingId, setDownloadingId] = useState("");
  const [downloadErr, setDownloadErr] = useState("");
  const fileRef = useRef<HTMLInputElement>(null);

  const listQuery = useQuery({
    queryKey: ["node-releases", wsId],
    queryFn: () => nodesApi.listReleases(wsId),
  });

  const nodesQuery = useQuery({
    queryKey: ["nodes", wsId, "", ""],
    queryFn: () => nodesApi.listNodes(wsId),
    enabled: Boolean(wsId),
    refetchInterval: (q) => (q.state.error ? false : 5000),
  });

  const otaQuery = useQuery({
    queryKey: ["node-releases-ota", wsId],
    queryFn: () => nodesApi.getOTAStatus(wsId),
    enabled: isSystemAdmin,
    staleTime: 0,
    refetchInterval: (q) => (q.state.data?.sync_progress?.in_progress ? 1000 : false),
  });

  useEffect(() => {
    const s = otaQuery.data?.settings;
    if (!s || otaDirty) return;
    setOtaBaseUrl(s.update_base_url);
    setOtaAutoCheck(s.auto_check_enabled);
    setOtaIntervalMin(String(s.check_interval_minutes));
    setOtaAutoSync(s.auto_sync_releases);
    setOtaAutoUpdateNodes(s.auto_update_nodes);
  }, [otaQuery.data?.settings, otaDirty]);

  const saveOtaMut = useMutation({
    mutationFn: () => {
      const parsedInterval = Number.parseInt(otaIntervalMin, 10);
      return nodesApi.updateOTASettings(wsId, {
        update_base_url: otaBaseUrl.trim(),
        auto_check_enabled: otaAutoCheck,
        check_interval_minutes: Number.isFinite(parsedInterval) ? parsedInterval : 360,
        auto_sync_releases: otaAutoSync,
        auto_update_nodes: otaAutoUpdateNodes,
      });
    },
    onSuccess: () => {
      setOtaDirty(false);
      setPolicyMsg(t("releases.ota.settingsSaved"));
      void qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] });
    },
    onError: (e) =>
      setPolicyMsg(
        t("releases.ota.settingsFailed", {
          message: errorMessage(e, t("releases.ota.unknownError")),
        })
      ),
  });

  const delMut = useMutation({
    mutationFn: (id: string) => nodesApi.deleteRelease(wsId, id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
  });

  const latestMut = useMutation({
    mutationFn: (id: string) => nodesApi.setLatestRelease(wsId, id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    },
  });

  const pushMut = useMutation({
    mutationFn: ({ targetNode, release }: { targetNode: ManagedNode; release: NodeRelease }) =>
      nodesApi.triggerUpdate(wsId, targetNode.id, {
        release_id: release.id,
        sync_if_needed: false,
      }),
    onSuccess: (res, { targetNode, release }) => {
      const ver = formatVersion(res.version || release.version);
      const text =
        res.status === "up_to_date"
          ? t("releases.pushUpToDate", { name: targetNode.name, version: ver })
          : t("releases.pushDispatched", { name: targetNode.name });
      setPushFeedback((prev) => ({ ...prev, [targetNode.id]: { kind: "ok", text } }));
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
      void qc.invalidateQueries({ queryKey: ["node", wsId, targetNode.id] });
      void qc.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err, { targetNode }) => {
      setPushFeedback((prev) => ({
        ...prev,
        [targetNode.id]: {
          kind: "err",
          text: t("releases.pushFailed", {
            message: errorMessage(err, t("releases.ota.unknownError")),
          }),
        },
      }));
    },
  });

  const handleDownload = async (rel: NodeRelease) => {
    setDownloadErr("");
    setDownloadingId(rel.id);
    try {
      const res = await nodesApi.getReleaseDownloadUrl(wsId, rel.id, {
        agent_kind: rel.agent_kind,
        os: rel.os,
        arch: rel.arch,
      });
      triggerSignedDownload(resolveReleaseDownloadUrl(res));
    } catch (err) {
      setDownloadErr(
        t("releases.downloadFailed", {
          message: errorMessage(err, t("releases.ota.unknownError")),
        })
      );
    } finally {
      setDownloadingId("");
    }
  };

  const handleUpload = async () => {
    const f = fileRef.current?.files?.[0];
    if (!f || !version.trim()) return;
    const fd = new FormData();
    fd.append("agent_kind", uploadKind);
    fd.append("version", version.trim());
    fd.append("os", uploadOs);
    fd.append("arch", arch);
    fd.append("release_notes", notes);
    fd.append("is_latest", String(isLatest));
    fd.append("binary", f);
    try {
      await nodesApi.uploadRelease(wsId, fd);
      setUploadMsg(t("releases.uploadedMessage", { version, arch }));
      if (fileRef.current) fileRef.current.value = "";
      void qc.invalidateQueries({ queryKey: ["node-releases", wsId] });
      void qc.invalidateQueries({ queryKey: ["nodes", wsId] });
    } catch (e) {
      setUploadMsg(t("releases.uploadFailed", { message: errorMessage(e, t("releases.ota.unknownError")) }));
    }
  };

  const releases = listQuery.data?.data ?? [];
  const filteredReleases = releases.filter((rel) => {
    const rk: NodeKind = rel.agent_kind === "compute" ? "compute" : "gateway";
    if (kindFilter && rk !== kindFilter) return false;
    if (osFilter && rel.os.toLowerCase() !== osFilter) return false;
    return true;
  });
  const otaStatus = otaQuery.data;
  const nodes = nodesQuery.data?.data ?? [];
  const summary = nodesQuery.data?.summary;

  const state = deriveFleetUpdateState({
    nodes,
    summary,
    otaStatus,
    lastError: fleetUpdate.error,
  });

  const localLatestEntries = PLATFORM_TARGETS.map((target) => {
    const match =
      releases.find(
        (r) =>
          (r.agent_kind ?? "gateway") === target.kind &&
          r.os.toLowerCase() === target.os &&
          r.arch.toLowerCase() === target.arch &&
          r.is_latest
      ) ??
      releases.find(
        (r) =>
          (r.agent_kind ?? "gateway") === target.kind &&
          r.os.toLowerCase() === target.os &&
          r.arch.toLowerCase() === target.arch
      );
    return match ? { key: `${target.kind}-${target.os}-${target.arch}`, label: `${target.kind} ${target.os}/${target.arch}`, version: formatVersion(match.version) } : null;
  }).filter((x): x is { key: string; label: string; version: string } => x !== null);

  const compatiblePushNodes = pushRelease
    ? nodes.filter((n) => n.status === "online" && isReleaseCompatibleWithNode(pushRelease, n))
    : [];

  const hasAvailable = state.phase === "available";
  const busy = fleetUpdate.pending || state.updatingCount > 0;
  const primaryButtonLabel = hasAvailable
    ? t("releases.center.updateToButton", {
        version: formatVersion(state.targetVersion),
        count: state.outdatedCount,
      })
    : t("fleet.checkAndUpdate");

  let fleetSummaryText = "";
  switch (state.phase) {
    case "no_online":
      fleetSummaryText = t("releases.center.noOnlineNodes");
      break;
    case "updating":
      fleetSummaryText = t("fleet.statusUpdating", { count: state.updatingCount });
      break;
    case "available":
      fleetSummaryText = t("releases.center.outdatedCount", {
        outdated: state.outdatedCount,
        online: state.onlineCount,
      });
      break;
    case "error":
      fleetSummaryText = state.checkError
        ? t("fleet.statusCheckFailed")
        : state.failedCount > 0
        ? t("fleet.statusNodeFailed", { count: state.failedCount })
        : t("fleet.statusCheckFailed");
      break;
    case "up_to_date":
      fleetSummaryText = t("releases.center.allUpToDate", { online: state.onlineCount });
      break;
    default:
      fleetSummaryText = t("fleet.statusUnchecked", { online: state.onlineCount });
      break;
  }

  return (
    <div className="space-y-4">
      {/* 1. Unified Update Center — compressed to a single update button */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-14 font-semibold text-primary">{t("releases.center.title")}</h2>
          {canManage && (
            <Button
              size="sm"
              variant={hasAvailable ? "primary" : "secondary"}
              loading={busy}
              disabled={busy || state.onlineCount === 0}
              onClick={fleetUpdate.run}
            >
              {!busy &&
                (hasAvailable ? (
                  <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
                ) : (
                  <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                ))}
              {primaryButtonLabel}
            </Button>
          )}
        </div>

        <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-12">
          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.ota.remoteVersion")}</div>
            <div className="mt-0.5 font-code font-medium text-primary flex flex-wrap items-center gap-2">
              <span className={cn(!state.remoteVersion && state.checkFailed && "text-danger-primary")}>
                {state.remoteVersion
                  ? formatVersion(state.remoteVersion)
                  : state.checkFailed
                  ? t("releases.ota.checkFailedShort")
                  : t("releases.ota.notChecked")}
              </span>
              {otaStatus?.remote_manifest?.releaseDate && (
                <span className="text-11 text-tertiary">{otaStatus.remote_manifest.releaseDate}</span>
              )}
            </div>
            {state.remoteBehindServer && state.remoteVersion && state.serverVersion && (
              <div className="mt-1 text-11 font-code text-warning-primary">
                {t("update.remoteBehindServer", {
                  remote: formatVersion(state.remoteVersion),
                  server: formatVersion(state.serverVersion),
                })}
              </div>
            )}
            {state.lastCheckedAt && (
              <div className="mt-1 text-11 text-tertiary">
                {t("releases.ota.lastCheck")}: {formatDateTime(state.lastCheckedAt)}
              </div>
            )}
            {state.checkError && (
              <div className="mt-1 text-11 text-danger-primary break-words">
                {state.checkError}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.center.localReady")}</div>
            {localLatestEntries.length === 0 ? (
              <div className="mt-0.5 font-code font-medium text-primary">
                {t("releases.center.notSynced")}
              </div>
            ) : (
              <div className="mt-1 flex flex-wrap gap-x-2.5 gap-y-1 font-code text-11 text-primary">
                {localLatestEntries.map((entry) => (
                  <span key={entry.key} className="whitespace-nowrap">
                    <span className="text-tertiary">{entry.label}:</span> {entry.version}
                  </span>
                ))}
              </div>
            )}
            {otaStatus?.last_synced_at && (
              <div className="mt-1 text-11 text-tertiary">
                {t("releases.ota.lastSync")}: {formatDateTime(otaStatus.last_synced_at)}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-subtle bg-surface-2 px-3 py-2.5">
            <div className="text-tertiary">{t("releases.center.fleetStatus")}</div>
            <div
              className={cn(
                "mt-0.5 font-medium",
                state.phase === "error"
                  ? "text-danger-primary"
                  : state.phase === "up_to_date"
                  ? "text-success-primary"
                  : "text-primary"
              )}
            >
              {fleetSummaryText}
            </div>
          </div>
        </div>

        <UpdateResultStrip
          results={fleetUpdate.results}
          error={fleetUpdate.error}
          syncProgress={otaStatus?.sync_progress}
          onDismiss={fleetUpdate.dismiss}
        />

        {isSystemAdmin && (
          <details className="group border-t border-subtle pt-3">
            <summary className="cursor-pointer list-none inline-flex items-center gap-1.5 text-12 font-medium text-secondary hover:text-primary select-none">
              <ChevronRight className="h-3.5 w-3.5 transition-transform group-open:rotate-90" aria-hidden="true" />
              {t("releases.center.policyToggle")}
            </summary>
            <div className="mt-3 space-y-3">
              <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
                <div className="md:col-span-3">
                  <Input
                    id="ota-base-url"
                    label={t("releases.ota.mirrorUrlField")}
                    value={otaBaseUrl}
                    onChange={(e) => {
                      setOtaBaseUrl(e.target.value);
                      setOtaDirty(true);
                    }}
                    placeholder={
                      otaStatus?.settings?.effective_base_url ??
                      "https://github.com/sysfox/InfoFlow/releases/latest/download"
                    }
                  />
                </div>
                <Input
                  id="ota-interval"
                  type="number"
                  min={5}
                  max={43200}
                  label={t("releases.ota.intervalField")}
                  value={otaIntervalMin}
                  onChange={(e) => {
                    setOtaIntervalMin(e.target.value);
                    setOtaDirty(true);
                  }}
                />
              </div>
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-12 text-secondary">
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoCheck}
                    onChange={(e) => {
                      setOtaAutoCheck(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoCheck")}
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoSync}
                    onChange={(e) => {
                      setOtaAutoSync(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoSync")}
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={otaAutoUpdateNodes}
                    onChange={(e) => {
                      setOtaAutoUpdateNodes(e.target.checked);
                      setOtaDirty(true);
                    }}
                  />
                  {t("releases.ota.autoUpdateNodes")}
                </label>
                <Button
                  size="sm"
                  variant="secondary"
                  loading={saveOtaMut.isPending}
                  onClick={() => saveOtaMut.mutate()}
                >
                  {t("releases.ota.saveSettings")}
                </Button>
                {policyMsg && (
                  <span role="status" aria-live="polite" className="text-12 text-secondary">
                    {policyMsg}
                  </span>
                )}
              </div>
            </div>
          </details>
        )}
      </div>

      {(listQuery.isError || delMut.isError || latestMut.isError || Boolean(downloadErr)) && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3.5 py-2.5 text-12 text-danger-primary space-y-1"
        >
          {listQuery.isError && <p>{errorMessage(listQuery.error, t("releases.loadFailed"))}</p>}
          {delMut.isError && <p>{errorMessage(delMut.error, t("releases.deleteFailed"))}</p>}
          {latestMut.isError && <p>{errorMessage(latestMut.error, t("releases.setLatestFailed"))}</p>}
          {downloadErr && <p>{downloadErr}</p>}
        </div>
      )}

      {/* 2. Cached Release Packages Table (no redundant push button) */}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-x-auto">
        <div className="px-3.5 py-2.5 border-b border-subtle flex flex-wrap items-center justify-between gap-2">
          <span className="text-12 font-semibold text-primary">{t("releases.center.tableTitle")}</span>
          <div className="flex flex-wrap items-center gap-2">
            <select
              aria-label={t("releases.kindField")}
              value={kindFilter}
              onChange={(e) => setKindFilter(e.target.value as "" | NodeKind)}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-11 text-primary"
            >
              <option value="">{t("releases.allKinds")}</option>
              <option value="gateway">{t("releases.kinds.gateway")}</option>
              <option value="compute">{t("releases.kinds.compute")}</option>
            </select>
            <select
              aria-label={t("releases.osField")}
              value={osFilter}
              onChange={(e) => setOsFilter(e.target.value as "" | "linux" | "windows")}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-2 text-11 text-primary"
            >
              <option value="">{t("releases.allOs")}</option>
              <option value="linux">linux</option>
              <option value="windows">windows</option>
            </select>
          </div>
        </div>
        {filteredReleases.length === 0 ? (
          <div className="p-6 text-center text-13 font-medium text-primary">
            {t("releases.emptyTitle")}
          </div>
        ) : (
          <table className="w-full text-12">
            <thead className="bg-surface-2 text-tertiary border-b border-subtle">
              <tr>
                <th scope="col" className="text-left px-3 py-2 font-medium">
                  {t("releases.columns.version")}
                </th>
                <th scope="col" className="text-left px-3 py-2 font-medium">
                  {t("releases.columns.kind")}
                </th>
                <th scope="col" className="text-left px-3 py-2 font-medium">
                  {t("releases.columns.platform")}
                </th>
                <th scope="col" className="text-left px-3 py-2 font-medium">
                  {t("releases.columns.size")}
                </th>
                <th scope="col" className="text-left px-3 py-2 font-medium">
                  {t("releases.columns.sha256")}
                </th>
                <th scope="col" className="text-right px-3 py-2 font-medium">
                  {t("releases.columns.actions")}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle/60">
              {filteredReleases.map((rel) => {
                const relKind: NodeKind = rel.agent_kind === "compute" ? "compute" : "gateway";
                return (
                <tr key={rel.id}>
                  <td className="px-3 py-2 font-code font-medium text-primary">
                    {formatVersion(rel.version)}{" "}
                    {rel.is_latest && <Badge variant="success">{t("releases.latestBadge")}</Badge>}
                  </td>
                  <td className="px-3 py-2">
                    <Badge variant={relKind === "compute" ? "info" : "neutral"}>
                      {t(`releases.kinds.${relKind}`)}
                    </Badge>
                  </td>
                  <td className="px-3 py-2 font-code text-secondary">
                    {rel.os}/{rel.arch}
                  </td>
                  <td className="px-3 py-2 font-code text-tertiary">{formatBytes(rel.size_bytes)}</td>
                  <td className="px-3 py-2 font-code text-tertiary">{rel.sha256.slice(0, 16)}...</td>
                  <td className="px-3 py-2 text-right space-x-1 whitespace-nowrap">
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={downloadingId === rel.id}
                      onClick={() => void handleDownload(rel)}
                    >
                      <Download className="h-3 w-3" aria-hidden="true" />
                      {t("releases.downloadButton")}
                    </Button>
                    {isSystemAdmin && (
                      <>
                        <Button
                          size="xs"
                          variant="secondary"
                          onClick={() => {
                            setPushFeedback({});
                            setPushRelease(rel);
                          }}
                        >
                          <ArrowUpCircle className="h-3 w-3" aria-hidden="true" />
                          {t("releases.pushButton")}
                        </Button>
                        {!rel.is_latest && (
                          <Button size="xs" variant="ghost" onClick={() => latestMut.mutate(rel.id)}>
                            {t("releases.setLatest")}
                          </Button>
                        )}
                        <Button
                          size="xs"
                          variant="ghost"
                          aria-label={t("releases.deleteReleaseAria", { version: formatVersion(rel.version), arch: rel.arch })}
                          onClick={() => delMut.mutate(rel.id)}
                        >
                          <Trash2 className="h-3.5 w-3.5 text-danger-primary" aria-hidden="true" />
                        </Button>
                      </>
                    )}
                  </td>
                </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      {/* 3. Manual Offline Binary Upload (System Admin Only) */}
      {isSystemAdmin ? (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="text-13 font-semibold text-primary">{t("releases.uploadTitle")}</div>
          <div className="grid grid-cols-1 md:grid-cols-6 gap-2 items-end">
            <Input
              id="rel-ver"
              label={t("releases.versionField")}
              value={version}
              onChange={(e) => setVersion(e.target.value)}
              placeholder="0.2.0"
            />
            <div>
              <label htmlFor="rel-kind" className="block text-12 font-medium text-secondary mb-1">
                {t("releases.kindField")}
              </label>
              <select
                id="rel-kind"
                value={uploadKind}
                onChange={(e) => {
                  const nextKind: NodeKind = e.target.value === "compute" ? "compute" : "gateway";
                  setUploadKind(nextKind);
                  if (nextKind === "gateway") setUploadOs("linux");
                }}
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
              >
                <option value="gateway">{t("releases.kinds.gateway")}</option>
                <option value="compute">{t("releases.kinds.compute")}</option>
              </select>
            </div>
            <div>
              <label htmlFor="rel-os" className="block text-12 font-medium text-secondary mb-1">
                {t("releases.osField")}
              </label>
              <select
                id="rel-os"
                value={uploadOs}
                onChange={(e) => {
                  const nextOs = e.target.value === "windows" ? "windows" : "linux";
                  setUploadOs(nextOs);
                  if (nextOs === "windows") setArch("amd64");
                }}
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
              >
                <option value="linux">linux</option>
                {uploadKind === "compute" && <option value="windows">windows</option>}
              </select>
            </div>
            <div>
              <label htmlFor="rel-arch" className="block text-12 font-medium text-secondary mb-1">
                {t("releases.archField")}
              </label>
              <select
                id="rel-arch"
                value={arch}
                onChange={(e) => setArch(e.target.value as "amd64" | "arm64")}
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
              >
                <option value="amd64">{uploadOs}/amd64</option>
                {uploadOs === "linux" && <option value="arm64">{uploadOs}/arm64</option>}
              </select>
            </div>
            <Input
              id="rel-notes"
              label={t("releases.notesField")}
              value={notes}
              onChange={(e) => setNotes(e.target.value)}
              placeholder={t("releases.notesPlaceholder")}
            />
            <div>
              <label htmlFor="rel-bin" className="block text-12 font-medium text-secondary mb-1">
                {t("releases.binaryField")}
              </label>
              <input id="rel-bin" ref={fileRef} type="file" className="text-11 text-secondary w-full" />
            </div>
          </div>
          <div className="flex items-center gap-4">
            <label className="inline-flex items-center gap-1.5 text-12 text-secondary">
              <input
                type="checkbox"
                checked={isLatest}
                onChange={(e) => setIsLatest(e.target.checked)}
              />
              {t("releases.markLatest")}
            </label>
            <Button size="sm" variant="secondary" onClick={() => void handleUpload()}>
              <Upload className="h-3.5 w-3.5" aria-hidden="true" />
              {t("releases.uploadButton")}
            </Button>
            {uploadMsg && (
              <span role="status" aria-live="polite" className="text-12 text-secondary">
                {uploadMsg}
              </span>
            )}
          </div>
        </div>
      ) : (
        <div className="rounded-lg border border-subtle bg-surface-2 px-3.5 py-2.5 text-12 text-secondary">
          {t("releases.sysAdminOnlyNotice")}
        </div>
      )}

      <Modal
        open={Boolean(pushRelease)}
        onClose={() => {
          setPushRelease(null);
          setPushFeedback({});
        }}
        title={
          pushRelease
            ? t("releases.pushModalTitle", {
                version: formatVersion(pushRelease.version),
                platform: `${pushRelease.agent_kind === "compute" ? "compute" : "gateway"} ${pushRelease.os}/${pushRelease.arch}`,
              })
            : ""
        }
      >
        {pushRelease && (
          <div className="space-y-2 text-12">
            {compatiblePushNodes.length === 0 ? (
              <p className="text-tertiary py-2">{t("releases.noCompatibleNodes")}</p>
            ) : (
              compatiblePushNodes.map((targetNode) => {
                const fb = pushFeedback[targetNode.id];
                const isPushing =
                  pushMut.isPending && pushMut.variables?.targetNode.id === targetNode.id;
                return (
                  <div
                    key={targetNode.id}
                    className="rounded-lg border border-subtle bg-layer-1 px-3 py-2 flex items-center justify-between gap-3"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="font-medium text-primary truncate">{targetNode.name}</span>
                        <span className="font-code text-11 text-tertiary">
                          {formatVersion(targetNode.agent_version)}
                        </span>
                      </div>
                      {fb && (
                        <div
                          className={
                            fb.kind === "ok"
                              ? "text-11 text-success-primary mt-0.5"
                              : "text-11 text-danger-primary mt-0.5"
                          }
                        >
                          {fb.text}
                        </div>
                      )}
                    </div>
                    <Button
                      size="xs"
                      variant="primary"
                      loading={isPushing}
                      disabled={pushMut.isPending}
                      onClick={() => pushMut.mutate({ targetNode, release: pushRelease })}
                    >
                      {t("releases.pushButton")}
                    </Button>
                  </div>
                );
              })
            )}
          </div>
        )}
      </Modal>
    </div>
  );
}
