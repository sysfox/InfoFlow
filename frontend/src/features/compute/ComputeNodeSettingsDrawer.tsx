import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ArrowUpCircle, ArrowUpRight, Box, FolderLock, Lock, Package, Plus, RefreshCw, Terminal, Trash2, Unlock, X } from "lucide-react";
import { api, ApiError } from "../../api/client";
import type { WorkspaceMember } from "../../types/api";
import { Avatar, Badge, Button, Drawer, Input, Skeleton } from "../../components/ui";
import { nodesApi } from "../nodes/api";
import { NodeUninstallGuide } from "../nodes/NodeUninstallGuide";
import { NodeUpdateProgressBanner } from "../nodes/NodeUpdateFeedback";
import type { SingleNodeUpdateFeedback } from "../nodes/useNodeUpdates";
import {
  formatVersion,
  isReleaseCompatibleWithNode,
  isUpdateInProgress,
  normalizeReleaseArch,
  normalizeReleaseOs,
} from "../nodes/utils";
import { computeApi } from "./api";
import { CondaEnvModal } from "./CondaEnvModal";
import { EnvPackagesModal } from "./EnvPackagesModal";
import { slicerApi } from "../slicer/api";
import { isToggleableEnvPreset, type ComputeEnvPreset, type ComputeNodeDTO } from "./types";

export interface ComputeNodeSettingsDrawerProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  node: ComputeNodeDTO | null;
}

export function ComputeNodeSettingsDrawer({
  open,
  onClose,
  wsId,
  node,
}: ComputeNodeSettingsDrawerProps) {
  const { t } = useTranslation("compute");
  const queryClient = useQueryClient();

  const [displayName, setDisplayName] = useState("");
  const [globalMaxConcurrency, setGlobalMaxConcurrency] = useState("1");
  const [maxConcurrency, setMaxConcurrency] = useState("1");
  const [enabled, setEnabled] = useState(true);
  const [allowMCP, setAllowMCP] = useState(true);
  const [allowMCPSubmit, setAllowMCPSubmit] = useState(true);
  const [allowSlicer, setAllowSlicer] = useState(false);
  const [allowTaskCondaEnv, setAllowTaskCondaEnv] = useState(true);
  const [allowSharedCondaEnv, setAllowSharedCondaEnv] = useState(true);
  const [saveFeedback, setSaveFeedback] = useState<{ kind: "ok" | "err"; text: string } | null>(
    null
  );
  const [memberError, setMemberError] = useState("");
  const [envFeedback, setEnvFeedback] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [condaModalOpen, setCondaModalOpen] = useState(false);
  const [inspectingEnv, setInspectingEnv] = useState<ComputeEnvPreset | null>(null);
  const [selectedReleaseId, setSelectedReleaseId] = useState("");
  const [updateFeedback, setUpdateFeedback] = useState<SingleNodeUpdateFeedback | null>(null);
  const [slicerInstallMsg, setSlicerInstallMsg] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  const initializedKeyRef = useRef<string | null>(null);
  const nodeId = node?.id ?? null;

  useEffect(() => {
    if (!open || !node) {
      initializedKeyRef.current = null;
      return;
    }
    if (initializedKeyRef.current === node.id) return;
    initializedKeyRef.current = node.id;
    setDisplayName(node.binding.display_name || "");
    setGlobalMaxConcurrency(String(node.compute_config?.global_max_concurrency || 1));
    setMaxConcurrency(String(node.binding.max_concurrency || 1));
    setEnabled(Boolean(node.binding.enabled));
    setAllowMCP(Boolean(node.binding.allow_mcp));
    setAllowMCPSubmit(Boolean(node.binding.allow_mcp_submit));
    setAllowSlicer(Boolean(node.binding.allow_slicer));
    setAllowTaskCondaEnv(node.binding.allow_task_conda_env !== false);
    setAllowSharedCondaEnv(node.binding.allow_shared_conda_env !== false);
    setSaveFeedback(null);
    setMemberError("");
    setEnvFeedback(null);
    setCondaModalOpen(false);
    setUpdateFeedback(null);
    setSelectedReleaseId("");
    setSlicerInstallMsg(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, nodeId]);

  const membersQuery = useQuery({
    queryKey: ["workspace-members", wsId],
    queryFn: async () => {
      const res = await api.getList<WorkspaceMember>(`/api/v1/workspaces/${encodeURIComponent(wsId)}/members`);
      return res.data ?? [];
    },
    enabled: Boolean(open && wsId && node),
  });

  const nodeMembersQuery = useQuery({
    queryKey: ["compute-node-members", wsId, node?.id],
    queryFn: async () => {
      if (!node) return [];
      const res = await computeApi.listNodeMembers(wsId, node.id);
      return res.data ?? [];
    },
    enabled: Boolean(open && wsId && node),
    retry: false,
  });

  const releasesQuery = useQuery({
    queryKey: ["node-releases", wsId],
    queryFn: () => nodesApi.listReleases(wsId),
    enabled: Boolean(open && wsId && node?.is_system_admin),
  });

  const compatibleReleases = useMemo(() => {
    if (!node) return [];
    return (releasesQuery.data?.data ?? []).filter((rel) =>
      isReleaseCompatibleWithNode(rel, node)
    );
  }, [releasesQuery.data?.data, node]);

  useEffect(() => {
    if (compatibleReleases.length === 0) {
      if (selectedReleaseId) setSelectedReleaseId("");
      return;
    }
    if (!compatibleReleases.some((r) => r.id === selectedReleaseId)) {
      const preferred = compatibleReleases.find((r) => r.is_latest) ?? compatibleReleases[0];
      setSelectedReleaseId(preferred.id);
    }
  }, [compatibleReleases, selectedReleaseId]);

  const invalidateUpdateQueries = () => {
    void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
    void queryClient.invalidateQueries({ queryKey: ["node-releases", wsId] });
  };

  const triggerUpdateMutation = useMutation({
    mutationFn: (payload: { release_id?: string; sync_if_needed: boolean }) => {
      if (!node) throw new Error("No node selected");
      return nodesApi.triggerUpdate(wsId, node.id, payload);
    },
    onMutate: () => setUpdateFeedback(null),
    onSuccess: (res) => {
      if (res.status === "up_to_date") {
        setUpdateFeedback({ kind: "up_to_date", version: res.version });
      } else {
        setUpdateFeedback({
          kind: "dispatched",
          version: res.version,
          synced: Boolean(res.synced_version),
        });
      }
      invalidateUpdateQueries();
    },
    onError: (err) => {
      setUpdateFeedback({
        kind: "error",
        message: err instanceof Error && err.message ? err.message : t("settings.saveFailed"),
      });
      invalidateUpdateQueries();
    },
  });

  const installSlicerMutation = useMutation({
    mutationFn: () => {
      if (!node) throw new Error("No node selected");
      return slicerApi.installComputeNodeSlicer(wsId, node.id, false);
    },
    onSuccess: () => {
      setSlicerInstallMsg({ kind: "ok", text: t("settings.installSlicerStarted") });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", wsId] });
    },
    onError: (err) => {
      setSlicerInstallMsg({
        kind: "err",
        text: err instanceof Error && err.message ? err.message : t("settings.installSlicerFailed"),
      });
    },
  });

  const saveMutation = useMutation({
    mutationFn: async () => {
      if (!node) throw new Error("No node selected");
      const conc = Math.max(1, Math.min(64, Math.round(Number(maxConcurrency) || 1)));
      const nextGlobalConc = Math.max(
        1,
        Math.min(64, Math.round(Number(globalMaxConcurrency) || 1))
      );
      const currentGlobalConc = node.compute_config?.global_max_concurrency || 1;
      const shouldUpdateGlobal =
        Boolean(node.is_system_admin) &&
        Boolean(node.connected) &&
        nextGlobalConc !== currentGlobalConc;

      if (shouldUpdateGlobal) {
        await computeApi.updateNodeConfig(wsId, node.id, {
          global_max_concurrency: nextGlobalConc,
        });
      }
      return computeApi.updateBinding(wsId, node.id, {
        display_name: displayName.trim(),
        max_concurrency: conc,
        enabled,
        allow_mcp: allowMCP,
        allow_mcp_submit: allowMCP ? allowMCPSubmit : false,
        allow_slicer: allowSlicer,
        allow_task_conda_env: allowTaskCondaEnv,
        allow_shared_conda_env: allowSharedCondaEnv,
      });
    },
    onSuccess: () => {
      setSaveFeedback({ kind: "ok", text: t("settings.saved") });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["nodes", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", wsId] });
    },
    onError: (err) => {
      setSaveFeedback({
        kind: "err",
        text: err instanceof ApiError ? err.message : t("settings.saveFailed"),
      });
    },
  });

  const toggleMemberMutation = useMutation({
    mutationFn: async ({ userId, grant }: { userId: string; grant: boolean }) => {
      if (!node) return;
      if (grant) {
        await computeApi.grantNodeMember(wsId, node.id, userId);
      } else {
        await computeApi.revokeNodeMember(wsId, node.id, userId);
      }
    },
    onSuccess: () => {
      setMemberError("");
      void queryClient.invalidateQueries({ queryKey: ["compute-node-members", wsId, node?.id] });
    },
    onError: (err) => {
      setMemberError(err instanceof ApiError ? err.message : t("settings.memberFailed"));
    },
  });

  const setEnvReadOnlyMutation = useMutation({
    mutationFn: (payload: { overrides?: Record<string, boolean>; set_all_readonly?: boolean }) => {
      if (!node) throw new Error("No node selected");
      return computeApi.setNodeEnvsReadOnly(wsId, node.id, payload);
    },
    onSuccess: () => {
      setEnvFeedback({ kind: "ok", text: t("settings.envUpdated") });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setEnvFeedback({
        kind: "err",
        text: err instanceof ApiError ? err.message : t("settings.envUpdateFailed"),
      });
    },
  });

  const rescanEnvsMutation = useMutation({
    mutationFn: () => {
      if (!node) throw new Error("No node selected");
      return computeApi.rescanNodeEnvs(wsId, node.id);
    },
    onSuccess: () => {
      setEnvFeedback({ kind: "ok", text: t("settings.envRescanned") });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setEnvFeedback({
        kind: "err",
        text: err instanceof ApiError ? err.message : t("settings.envUpdateFailed"),
      });
    },
  });

  const deleteEnvMutation = useMutation({
    mutationFn: (envId: string) => {
      if (!node) throw new Error("No node selected");
      return computeApi.deleteCondaEnv(wsId, node.id, envId);
    },
    onSuccess: () => {
      setEnvFeedback({ kind: "ok", text: t("settings.envDeleted") });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
    },
    onError: (err) => {
      setEnvFeedback({
        kind: "err",
        text: err instanceof ApiError ? err.message : t("settings.envUpdateFailed"),
      });
    },
  });

  const grantedIds = new Set((nodeMembersQuery.data ?? []).map((m) => m.user_id));
  const eligibleMembers = (membersQuery.data ?? []).filter((m) => m.role === "member");
  const sharedDirs = node?.binding.shared_data_dirs ?? [];
  const nodeOs = node ? normalizeReleaseOs("compute", node.platform, node.os_name) : "linux";
  const nodeArch = node ? normalizeReleaseArch(node.arch) || "-" : "-";
  const updateBusy = Boolean(node && (triggerUpdateMutation.isPending || isUpdateInProgress(node.update_status)));

  return (
    <>
      <Drawer
        open={Boolean(open && node)}
        onClose={onClose}
        side="right"
        size="md"
        mobilePlacement="side"
        ariaLabel={t("settings.title")}
        header={
          <div
            data-drawer-handle
            className="flex items-center justify-between gap-3 px-4 sm:px-5 pt-[max(0.875rem,env(safe-area-inset-top))] pb-3 sm:pb-3.5 border-b border-subtle shrink-0"
          >
            <div className="min-w-0">
              <h2 className="text-15 font-semibold text-primary truncate">{t("settings.title")}</h2>
              {node && <p className="text-11 font-code text-tertiary truncate">{node.name}</p>}
            </div>
            <Button size="icon" variant="ghost" className="if-touch-target" aria-label={t("actions.close")} onClick={onClose}>
              <X className="h-4 w-4" aria-hidden="true" />
            </Button>
          </div>
        }
        bodyClassName="px-4 sm:px-5 py-4 pb-[max(1.25rem,env(safe-area-inset-bottom))] space-y-6"
      >
        {node && (
          <>
          {/* Workspace binding policy */}
          <div className="space-y-3">
            <Input
              id="compute-setting-name"
              label={t("settings.displayName")}
              value={displayName}
              placeholder={node.name}
              onChange={(e) => setDisplayName(e.target.value)}
            />
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <Input
                id="compute-setting-global-concurrency"
                type="number"
                min={1}
                max={64}
                label={t("settings.globalMaxConcurrency")}
                value={globalMaxConcurrency}
                disabled={!node.is_system_admin || !node.connected}
                onChange={(e) => setGlobalMaxConcurrency(e.target.value)}
              />
              <Input
                id="compute-setting-concurrency"
                type="number"
                min={1}
                max={64}
                label={t("settings.maxConcurrency")}
                value={maxConcurrency}
                onChange={(e) => setMaxConcurrency(e.target.value)}
              />
            </div>
            <div className="space-y-2 pt-1">
              <label className="flex items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={enabled}
                  onChange={(e) => setEnabled(e.target.checked)}
                />
                <span>{t("settings.enabled")}</span>
              </label>
              <label className="flex items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={allowMCP}
                  onChange={(e) => setAllowMCP(e.target.checked)}
                />
                <span>{t("settings.allowMcp")}</span>
              </label>
              <label className="flex items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={allowMCP ? allowMCPSubmit : false}
                  disabled={!allowMCP}
                  onChange={(e) => setAllowMCPSubmit(e.target.checked)}
                />
                <span className={!allowMCP ? "text-tertiary" : ""}>
                  {t("settings.allowMcpSubmit")}
                </span>
              </label>
              <Link
                to={`/w/${encodeURIComponent(wsId)}/settings?tab=tokens#mcp-guide`}
                onClick={onClose}
                className="inline-flex w-fit items-center gap-1 pl-5 text-12 text-accent-primary hover:underline"
              >
                <span>{t("settings.mcpGuideLink")}</span>
                <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
              </Link>
              <label className="flex items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={allowTaskCondaEnv}
                  onChange={(e) => setAllowTaskCondaEnv(e.target.checked)}
                />
                <span>{t("settings.allowTaskConda")}</span>
              </label>
              <label className="flex items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={allowSharedCondaEnv}
                  onChange={(e) => setAllowSharedCondaEnv(e.target.checked)}
                />
                <span>{t("settings.allowSharedConda")}</span>
              </label>
              <label className="flex flex-wrap items-center gap-2 text-13 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={allowSlicer}
                  onChange={(e) => setAllowSlicer(e.target.checked)}
                />
                <span>{t("settings.allowSlicer")}</span>
                {node.compute_config?.allow_slicer === false ? (
                  <Badge variant="warning">{t("settings.slicerHostDisabled")}</Badge>
                ) : node.compute_capabilities?.slicer?.available ? (
                  <Badge variant="success">
                    OrcaSlicer {node.compute_capabilities.slicer.version || ""}
                  </Badge>
                ) : (
                  <Badge variant="neutral">{t("settings.slicerNotDetected")}</Badge>
                )}
              </label>
              {node.binding.allow_slicer &&
                node.connected &&
                node.compute_config?.allow_slicer !== false &&
                !node.compute_capabilities?.slicer?.available && (
                  <div className="flex flex-wrap items-center gap-2 pl-6">
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={installSlicerMutation.isPending}
                      onClick={() => {
                        setSlicerInstallMsg(null);
                        installSlicerMutation.mutate();
                      }}
                    >
                      {t("settings.installSlicer")}
                    </Button>
                    {slicerInstallMsg && (
                      <span
                        className={
                          slicerInstallMsg.kind === "ok"
                            ? "text-11 text-success-primary"
                            : "text-11 text-danger-primary"
                        }
                      >
                        {slicerInstallMsg.text}
                      </span>
                    )}
                  </div>
                )}
            </div>

            <div className="flex items-center justify-between gap-2 pt-1">
              {saveFeedback ? (
                <span
                  className={
                    saveFeedback.kind === "ok"
                      ? "text-12 text-success-primary"
                      : "text-12 text-danger-primary"
                  }
                >
                  {saveFeedback.text}
                </span>
              ) : (
                <span />
              )}
              <Button
                size="sm"
                variant="primary"
                loading={saveMutation.isPending}
                onClick={() => {
                  setSaveFeedback(null);
                  saveMutation.mutate();
                }}
              >
                {t("actions.save")}
              </Button>
            </div>
          </div>

          {/* Agent Update */}
          <div className="space-y-3 pt-4 border-t border-subtle">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-12 font-semibold text-primary">
                <ArrowUpCircle className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
                <span>{t("settings.updateTitle")}</span>
              </div>
              {typeof node.auto_update === "boolean" && (
                <Badge variant={node.auto_update ? "success" : "neutral"}>
                  {node.auto_update ? t("settings.autoUpdateOn") : t("settings.autoUpdateOff")}
                </Badge>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 text-11 font-code text-secondary">
              <span className="rounded bg-layer-2 px-1.5 py-0.5 text-primary">
                {t("settings.currentVersion")}: {formatVersion(node.agent_version)}
              </span>
              <span className="rounded bg-layer-2 px-1.5 py-0.5 text-tertiary">
                {nodeOs}/{nodeArch}
              </span>
            </div>

            <NodeUpdateProgressBanner
              status={node.update_status}
              feedback={updateFeedback}
              onDismissFeedback={() => setUpdateFeedback(null)}
            />

            {node.is_system_admin && (
              <div className="space-y-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    variant={node.available_version && !updateBusy ? "primary" : "secondary"}
                    loading={updateBusy}
                    disabled={!node.connected || updateBusy}
                    onClick={() => triggerUpdateMutation.mutate({ sync_if_needed: true })}
                  >
                    {!updateBusy &&
                      (node.available_version ? (
                        <ArrowUpCircle className="h-3.5 w-3.5" aria-hidden="true" />
                      ) : (
                        <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                      ))}
                    {t("settings.checkAndUpdate")}
                  </Button>
                  <Link
                    to={`/w/${wsId}/nodes?tab=releases`}
                    className="text-12 text-accent-primary hover:underline"
                  >
                    {t("settings.manageReleases")}
                  </Link>
                </div>

                <div className="space-y-1.5">
                  <label
                    htmlFor="compute-setting-release"
                    className="block text-11 font-medium text-secondary"
                  >
                    {t("settings.pushRelease")}
                  </label>
                  {releasesQuery.isLoading ? (
                    <Skeleton rounded="md" className="h-8 w-full" />
                  ) : compatibleReleases.length === 0 ? (
                    <p className="text-11 text-tertiary">{t("settings.noCompatibleReleases")}</p>
                  ) : (
                    <div className="flex items-center gap-2">
                      <select
                        id="compute-setting-release"
                        value={selectedReleaseId}
                        onChange={(e) => setSelectedReleaseId(e.target.value)}
                        className="flex-1 min-w-0 h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 font-code text-primary outline-none focus:border-accent-strong"
                      >
                        {compatibleReleases.map((rel) => (
                          <option key={rel.id} value={rel.id}>
                            {formatVersion(rel.version)} ({rel.os}/{rel.arch})
                            {rel.is_latest ? " *" : ""}
                          </option>
                        ))}
                      </select>
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={!node.connected || !selectedReleaseId || updateBusy}
                        loading={triggerUpdateMutation.isPending}
                        onClick={() =>
                          triggerUpdateMutation.mutate({
                            release_id: selectedReleaseId,
                            sync_if_needed: false,
                          })
                        }
                      >
                        {t("settings.push")}
                      </Button>
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>

          {/* Environments Management */}
          <div className="space-y-2.5 pt-4 border-t border-subtle">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-12 font-semibold text-primary">
                <Box className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
                <span>{t("settings.envsTitle")}</span>
              </div>
              <div className="flex items-center gap-1">
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={!node.connected || rescanEnvsMutation.isPending}
                  aria-label={t("actions.refresh")}
                  onClick={() => {
                    setEnvFeedback(null);
                    rescanEnvsMutation.mutate();
                  }}
                >
                  <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={
                    !node.connected ||
                    node.compute_config?.allow_remote_env_manage === false ||
                    !node.compute_capabilities?.conda_available ||
                    node.binding.allow_shared_conda_env === false
                  }
                  onClick={() => setCondaModalOpen(true)}
                >
                  <Plus className="h-3 w-3" aria-hidden="true" />
                  {t("settings.newCondaEnv")}
                </Button>
              </div>
            </div>

            {node.compute_config?.allow_remote_env_manage === false && (
              <Badge variant="warning">{t("settings.envHostDisabled")}</Badge>
            )}

            {node.connected && node.compute_config?.allow_remote_env_manage !== false && (
              <div className="flex items-center gap-2">
                <Button
                  size="xs"
                  variant="ghost"
                  loading={setEnvReadOnlyMutation.isPending}
                  onClick={() => setEnvReadOnlyMutation.mutate({ set_all_readonly: true })}
                >
                  <Lock className="h-3 w-3" aria-hidden="true" />
                  {t("settings.setAllReadOnly")}
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  loading={setEnvReadOnlyMutation.isPending}
                  onClick={() => setEnvReadOnlyMutation.mutate({ set_all_readonly: false })}
                >
                  <Unlock className="h-3 w-3" aria-hidden="true" />
                  {t("settings.setAllWritable")}
                </Button>
              </div>
            )}

            {envFeedback && (
              <p
                className={
                  envFeedback.kind === "ok"
                    ? "text-11 text-success-primary"
                    : "text-11 text-danger-primary"
                }
              >
                {envFeedback.text}
              </p>
            )}

            {(node.compute_capabilities?.envs ?? []).length === 0 ? (
              <p className="text-12 text-tertiary">{t("settings.noEnvs")}</p>
            ) : (
              <div className="space-y-1.5">
                {(node.compute_capabilities?.envs ?? []).map((env) => {
                  const toggleable = isToggleableEnvPreset(env);
                  const canManage =
                    node.connected && node.compute_config?.allow_remote_env_manage !== false;
                  return (
                    <div
                      key={env.id}
                      className="rounded-lg border border-subtle bg-layer-1 px-3 py-2 flex items-center justify-between gap-2"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="text-12 font-medium text-primary truncate">
                            {env.name}
                          </span>
                          {env.managed && (
                            <Badge variant="accent">{t("settings.envSharedBadge")}</Badge>
                          )}
                        </div>
                        <div className="text-10 font-code text-tertiary truncate" title={env.path || env.id}>
                          {env.version || env.kind}
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        {toggleable && (
                          <Button
                            size="icon"
                            variant="ghost"
                            disabled={!node.connected}
                            aria-label={`${env.name} ${t("packages.button")}`}
                            title={t("packages.title")}
                            onClick={() => setInspectingEnv(env)}
                          >
                            <Package className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
                          </Button>
                        )}
                        {toggleable ? (
                          <Button
                            size="xs"
                            variant={env.read_only ? "secondary" : "ghost"}
                            disabled={!canManage || setEnvReadOnlyMutation.isPending}
                            aria-label={`${env.name} ${env.read_only ? t("nodeCard.readOnly") : t("nodeCard.writable")}`}
                            onClick={() => {
                              setEnvFeedback(null);
                              setEnvReadOnlyMutation.mutate({
                                overrides: { [env.id]: !env.read_only },
                              });
                            }}
                          >
                            {env.read_only ? (
                              <Lock className="h-3 w-3" aria-hidden="true" />
                            ) : (
                              <Unlock className="h-3 w-3" aria-hidden="true" />
                            )}
                            {env.read_only ? t("nodeCard.readOnly") : t("nodeCard.writable")}
                          </Button>
                        ) : (
                          <Badge variant="neutral">{t("nodeCard.readOnly")}</Badge>
                        )}
                        {env.managed && (
                          <Button
                            size="icon"
                            variant="ghost"
                            disabled={!canManage || deleteEnvMutation.isPending || node.binding.allow_shared_conda_env === false}
                            aria-label={t("actions.remove")}
                            onClick={() => {
                              setEnvFeedback(null);
                              deleteEnvMutation.mutate(env.id);
                            }}
                          >
                            <Trash2 className="h-3.5 w-3.5 text-danger-primary" aria-hidden="true" />
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {/* Read-only shared_data_dirs */}
          <div className="space-y-2 pt-4 border-t border-subtle">
            <div className="flex items-center gap-1.5 text-12 font-semibold text-primary">
              <FolderLock className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
              <span>{t("settings.sharedDirs")}</span>
            </div>
            {sharedDirs.length === 0 ? (
              <p className="text-12 text-tertiary">{t("settings.noSharedDirs")}</p>
            ) : (
              <div className="space-y-1.5">
                {sharedDirs.map((dir) => (
                  <div
                    key={dir.alias}
                    className="rounded-lg border border-subtle bg-layer-1 px-3 py-2 flex items-center justify-between gap-2 text-11"
                  >
                    <Badge variant="neutral" className="font-code">
                      INFOFLOW_SHARED_{dir.alias.toUpperCase()}
                    </Badge>
                    {dir.path && (
                      <span className="font-code text-tertiary truncate" title={dir.path}>
                        {dir.path}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* Member ACL */}
          <div className="space-y-2 pt-4 border-t border-subtle">
            <div className="text-12 font-semibold text-primary">{t("settings.members")}</div>

            {memberError && (
              <p role="alert" className="text-12 text-danger-primary">
                {memberError}
              </p>
            )}

            {membersQuery.isLoading || nodeMembersQuery.isLoading ? (
              <div className="space-y-1.5">
                {Array.from({ length: 3 }).map((_, i) => (
                  <Skeleton key={i} rounded="lg" className="h-12 w-full" />
                ))}
              </div>
            ) : eligibleMembers.length === 0 ? (
              <p className="text-12 text-tertiary">{t("empty.noMembers")}</p>
            ) : (
              <div className="space-y-1.5">
                {eligibleMembers.map((member) => {
                  const display = member.name || member.user?.name || member.email || member.user_id;
                  const email = member.email || member.user?.email || "";
                  const color = member.avatar_color || member.user?.avatar_color;
                  const avatarUrl = member.avatar_url || member.user?.avatar_url;
                  const granted = grantedIds.has(member.user_id);

                  return (
                    <label
                      key={member.user_id}
                      className="flex items-center gap-2.5 rounded-lg border border-subtle bg-layer-1 px-3 py-2 cursor-pointer hover:bg-layer-2 transition-colors"
                    >
                      <input
                        type="checkbox"
                        checked={granted}
                        disabled={toggleMemberMutation.isPending}
                        onChange={(e) =>
                          toggleMemberMutation.mutate({
                            userId: member.user_id,
                            grant: e.target.checked,
                          })
                        }
                      />
                      <Avatar name={display} color={color} src={avatarUrl} size="sm" />
                      <div className="min-w-0 flex-1">
                        <div className="text-12 font-medium text-primary truncate">{display}</div>
                        {email && <div className="text-11 text-tertiary truncate">{email}</div>}
                      </div>
                    </label>
                  );
                })}
              </div>
            )}
          </div>

          {/* Uninstall Guide */}
          <details className="pt-4 border-t border-subtle group">
            <summary className="text-12 font-semibold text-primary cursor-pointer flex items-center gap-1.5 list-none select-none">
              <Terminal className="h-3.5 w-3.5 text-icon-tertiary" aria-hidden="true" />
              <span>{t("settings.uninstallTitle")}</span>
            </summary>
            <div className="pt-3">
              <NodeUninstallGuide
                fixedPlatform={nodeOs === "windows" ? "compute-windows" : "compute-linux"}
                compact
              />
            </div>
          </details>
          </>
        )}
      </Drawer>

      {node && (
        <CondaEnvModal
          open={condaModalOpen}
          onClose={() => setCondaModalOpen(false)}
          wsId={wsId}
          node={node}
          defaultMode="shared"
          allowSharedMode={node.binding.allow_shared_conda_env !== false}
          allowTaskMode={node.binding.allow_task_conda_env !== false}
        />
      )}

      {node && (
        <EnvPackagesModal
          open={Boolean(inspectingEnv)}
          onClose={() => setInspectingEnv(null)}
          wsId={wsId}
          nodeId={node.id}
          env={inspectingEnv}
        />
      )}
    </>
  );
}
