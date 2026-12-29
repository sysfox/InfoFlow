import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight, Plus, Trash2, Upload } from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, Input, Modal } from "../../components/ui";
import { formatBytes } from "../nodes/utils";
import { computeApi } from "./api";
import {
  canAutoInstallRequirements,
  DEFAULT_JOB_TIMEOUT_SEC,
  isIsolatedVenvPreset,
  isReadOnlyHostCondaPreset,
  isReservedEnvKey,
  isWindowsComputeNode,
  MAX_JOB_TIMEOUT_SEC,
  MIN_JOB_TIMEOUT_SEC,
  wrapWindowsCommand,
  type BundleDTO,
  type ComputeEnvPreset,
  type ComputeNodeDTO,
  type WindowsShell,
} from "./types";

export interface SubmitJobModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  nodes: ComputeNodeDTO[];
  initialNodeId?: string;
  onSubmitted?: (jobId: string) => void;
}

interface EnvPair {
  id: string;
  key: string;
  value: string;
}

const TIMEOUT_PRESETS = [
  { label: "1h", sec: 3600 },
  { label: "6h", sec: 21600 },
  { label: "24h", sec: 86400 },
  { label: "72h", sec: 259200 },
  { label: "7d", sec: 604800 },
];

export function SubmitJobModal({
  open,
  onClose,
  wsId,
  nodes,
  initialNodeId,
  onSubmitted,
}: SubmitJobModalProps) {
  const { t } = useTranslation("compute");
  const queryClient = useQueryClient();
  const fileInputRef = useRef<HTMLInputElement>(null);
  const uploadAbortRef = useRef<AbortController | null>(null);

  const submittableNodes = useMemo(
    () => nodes.filter((n) => n.binding.enabled && n.can_submit),
    [nodes]
  );

  const [nodeId, setNodeId] = useState("");
  const [name, setName] = useState("");
  const [envPreset, setEnvPreset] = useState("");
  const [command, setCommand] = useState("");
  const [workingSubdir, setWorkingSubdir] = useState("");
  const [outputSubdir, setOutputSubdir] = useState("outputs");
  const [timeoutSec, setTimeoutSec] = useState<string>(String(DEFAULT_JOB_TIMEOUT_SEC));
  const [priority, setPriority] = useState<string>("0");
  const [autoInstall, setAutoInstall] = useState(false);
  const [windowsShell, setWindowsShell] = useState<WindowsShell>("powershell");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [envPairs, setEnvPairs] = useState<EnvPair[]>([]);

  const [bundleMode, setBundleMode] = useState<"upload" | "cached">("upload");
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [uploadedBundle, setUploadedBundle] = useState<BundleDTO | null>(null);
  const [cachedBundleId, setCachedBundleId] = useState("");
  const [uploadProgress, setUploadProgress] = useState<number | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState("");
  const [submitError, setSubmitError] = useState("");

  useEffect(() => {
    if (!open) {
      uploadAbortRef.current?.abort();
      uploadAbortRef.current = null;
      return;
    }
    const target =
      (initialNodeId && submittableNodes.find((n) => n.id === initialNodeId)?.id) ||
      submittableNodes[0]?.id ||
      "";
    setNodeId(target);
    setName("");
    setCommand("");
    setWorkingSubdir("");
    setOutputSubdir("outputs");
    setTimeoutSec(String(DEFAULT_JOB_TIMEOUT_SEC));
    setPriority("0");
    setAutoInstall(false);
    setWindowsShell("powershell");
    setAdvancedOpen(false);
    setEnvPairs([]);
    setBundleMode("upload");
    setSelectedFile(null);
    setUploadedBundle(null);
    setCachedBundleId("");
    setUploadProgress(null);
    setUploading(false);
    setUploadError("");
    setSubmitError("");
  }, [open, initialNodeId, submittableNodes]);

  const selectedNode = useMemo(
    () => submittableNodes.find((n) => n.id === nodeId) ?? null,
    [submittableNodes, nodeId]
  );

  const envPresets: ComputeEnvPreset[] = useMemo(
    () => selectedNode?.compute_capabilities?.envs ?? [],
    [selectedNode]
  );

  useEffect(() => {
    if (!open) return;
    if (envPresets.length === 0) {
      setEnvPreset("");
      return;
    }
    const stillValid = envPresets.some((p) => p.id === envPreset);
    if (!stillValid) {
      const def = envPresets.find((p) => p.is_default) ?? envPresets[0];
      setEnvPreset(def.id);
    }
  }, [open, envPresets, envPreset]);

  const selectedPreset = useMemo(
    () => envPresets.find((p) => p.id === envPreset) ?? null,
    [envPresets, envPreset]
  );

  const isCondaReadOnly = isReadOnlyHostCondaPreset(selectedPreset);
  const autoInstallAllowed = canAutoInstallRequirements(selectedPreset);
  const isWin = isWindowsComputeNode(selectedNode);

  useEffect(() => {
    if (!autoInstallAllowed && autoInstall) {
      setAutoInstall(false);
    }
  }, [autoInstallAllowed, autoInstall]);

  const bundlesQuery = useQuery({
    queryKey: ["compute-bundles", wsId, nodeId],
    queryFn: async () => {
      const res = await computeApi.listBundles(wsId, nodeId);
      return (res.data ?? []).filter((b) => b.storage_mode === "node_cached");
    },
    enabled: Boolean(open && wsId && nodeId),
    staleTime: 10_000,
  });

  const handleUploadBundle = async (
    file: File
  ): Promise<{ bundle: BundleDTO | null; error: string | null }> => {
    if (!nodeId) return { bundle: null, error: t("submit.validationError") };
    if (selectedNode && !selectedNode.connected) {
      const msg = t("submit.nodeOfflineError");
      setUploadError(msg);
      return { bundle: null, error: msg };
    }
    setUploadError("");
    setUploading(true);
    setUploadProgress(0);
    const controller = new AbortController();
    uploadAbortRef.current = controller;
    try {
      const bundle = await computeApi.uploadBundle(
        wsId,
        nodeId,
        file,
        (pct) => setUploadProgress(pct),
        controller.signal
      );
      setUploadedBundle(bundle);
      void queryClient.invalidateQueries({ queryKey: ["compute-bundles", wsId, nodeId] });
      return { bundle, error: null };
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        return { bundle: null, error: null };
      }
      let msg: string;
      if (err instanceof ApiError && (err.status === 503 || err.code === "NODE_OFFLINE")) {
        msg = t("submit.nodeOfflineError");
      } else if (err instanceof ApiError) {
        msg = err.message;
      } else {
        msg = t("submit.uploadFailed");
      }
      setUploadError(msg);
      return { bundle: null, error: msg };
    } finally {
      uploadAbortRef.current = null;
      setUploading(false);
    }
  };

  const submitMutation = useMutation({
    mutationFn: async () => {
      if (!nodeId) {
        throw new Error(t("submit.validationError"));
      }
      const trimmedName = name.trim();
      const trimmedCmd = command.trim();
      if (!trimmedName || !trimmedCmd) {
        throw new Error(t("submit.validationError"));
      }
      const parsedTimeout = Number(timeoutSec);
      if (
        !Number.isFinite(parsedTimeout) ||
        parsedTimeout < MIN_JOB_TIMEOUT_SEC ||
        parsedTimeout > MAX_JOB_TIMEOUT_SEC
      ) {
        throw new Error(t("submit.timeoutError"));
      }

      const extraEnv: Record<string, string> = {};
      for (const pair of envPairs) {
        const k = pair.key.trim();
        if (!k) continue;
        if (isReservedEnvKey(k)) {
          throw new Error(t("submit.reservedEnvKey", { key: k }));
        }
        extraEnv[k] = pair.value;
      }

      let bundleId: string | undefined;
      if (bundleMode === "cached") {
        bundleId = cachedBundleId || undefined;
      } else if (uploadedBundle) {
        bundleId = uploadedBundle.id;
      } else if (selectedFile) {
        const { bundle: uploaded, error: bundleError } = await handleUploadBundle(selectedFile);
        if (!uploaded) {
          throw new Error(bundleError || t("submit.uploadFailed"));
        }
        bundleId = uploaded.id;
      }

      const finalCommand = isWin ? wrapWindowsCommand(trimmedCmd, windowsShell) : trimmedCmd;
      const parsedPriority = Number(priority);

      return computeApi.submitJob(wsId, nodeId, {
        name: trimmedName,
        command: finalCommand,
        env_preset: envPreset || undefined,
        auto_install_requirements: autoInstallAllowed ? autoInstall : false,
        extra_env: Object.keys(extraEnv).length > 0 ? extraEnv : undefined,
        bundle_id: bundleId,
        working_subdir: workingSubdir.trim() || undefined,
        output_subdir: outputSubdir.trim() || "outputs",
        priority: Number.isFinite(parsedPriority) ? Math.round(parsedPriority) : 0,
        timeout_sec: Math.round(parsedTimeout),
      });
    },
    onSuccess: (job) => {
      void queryClient.invalidateQueries({ queryKey: ["compute-jobs", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-queue", wsId] });
      void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
      onSubmitted?.(job.id);
      onClose();
    },
    onError: (err) => {
      setSubmitError(err instanceof Error ? err.message : t("submit.failed"));
    },
  });

  const cachedBundles = bundlesQuery.data ?? [];

  const getPresetTag = (preset: ComputeEnvPreset): string => {
    if (preset.kind.toLowerCase() === "matlab") return t("submit.envBadgeMatlab");
    if (isIsolatedVenvPreset(preset)) return t("submit.envBadgeIsolated");
    if (isReadOnlyHostCondaPreset(preset)) return t("submit.envBadgeReadOnly");
    return preset.kind;
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("submit.title")}
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            {t("actions.cancel")}
          </Button>
          <Button
            variant="primary"
            loading={submitMutation.isPending || uploading}
            disabled={submittableNodes.length === 0}
            onClick={() => {
              setSubmitError("");
              submitMutation.mutate();
            }}
          >
            {t("submit.submit")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {/* Node select */}
        <div className="space-y-1.5">
          <label htmlFor="compute-submit-node" className="block text-12 font-medium text-secondary">
            {t("submit.nodeLabel")}
          </label>
          <select
            id="compute-submit-node"
            value={nodeId}
            onChange={(e) => {
              setNodeId(e.target.value);
              setUploadedBundle(null);
              setCachedBundleId("");
              setUploadError("");
            }}
            className="w-full h-9 rounded-md border border-strong bg-surface-1 px-2.5 text-13 text-primary"
          >
            {submittableNodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.display_name || n.name} ({n.connected ? t("status.online") : t("status.offline")})
              </option>
            ))}
          </select>
          {selectedNode && !selectedNode.connected && (
            <p className="text-11 text-warning-primary">{t("submit.nodeOfflineWarning")}</p>
          )}
        </div>

        {/* Job name */}
        <Input
          id="compute-submit-name"
          label={t("submit.nameLabel")}
          placeholder={t("submit.namePlaceholder")}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />

        {/* Environment preset picker */}
        <div className="space-y-1.5">
          <label htmlFor="compute-submit-env" className="block text-12 font-medium text-secondary">
            {t("submit.envLabel")}
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <select
              id="compute-submit-env"
              value={envPreset}
              onChange={(e) => setEnvPreset(e.target.value)}
              className="flex-1 min-w-[200px] h-9 rounded-md border border-strong bg-surface-1 px-2.5 text-13 text-primary"
            >
              {envPresets.length === 0 && <option value="">{t("submit.envDefault")}</option>}
              {envPresets.map((preset) => (
                <option key={preset.id} value={preset.id}>
                  {preset.name}
                  {preset.version ? ` ${preset.version}` : ""} — {getPresetTag(preset)}
                </option>
              ))}
            </select>
            {selectedPreset && (
              <Badge
                variant={
                  isIsolatedVenvPreset(selectedPreset)
                    ? "success"
                    : isReadOnlyHostCondaPreset(selectedPreset)
                      ? "info"
                      : selectedPreset.kind.toLowerCase() === "matlab"
                        ? "warning"
                        : "neutral"
                }
              >
                {getPresetTag(selectedPreset)}
              </Badge>
            )}
          </div>
        </div>

        {/* Bundle upload OR cached bundle reuse */}
        <div className="space-y-2 rounded-lg border border-subtle bg-layer-1 p-3">
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setBundleMode("upload")}
              className={`rounded-md px-2.5 py-1 text-12 font-medium transition-colors ${
                bundleMode === "upload"
                  ? "bg-surface-1 text-primary shadow-raised-100"
                  : "text-secondary hover:text-primary"
              }`}
            >
              {t("submit.bundleModeUpload")}
            </button>
            <button
              type="button"
              onClick={() => setBundleMode("cached")}
              className={`rounded-md px-2.5 py-1 text-12 font-medium transition-colors ${
                bundleMode === "cached"
                  ? "bg-surface-1 text-primary shadow-raised-100"
                  : "text-secondary hover:text-primary"
              }`}
            >
              {t("submit.bundleModeCached")}
            </button>
          </div>

          {bundleMode === "upload" ? (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".zip,.tar.gz,.tgz,.tar"
                  aria-label={t("submit.chooseFile")}
                  className="text-12 text-secondary file:mr-2 file:rounded-md file:border file:border-strong file:bg-surface-1 file:px-2.5 file:py-1 file:text-12 file:text-primary hover:file:bg-layer-2"
                  onChange={(e) => {
                    const file = e.target.files?.[0] ?? null;
                    setSelectedFile(file);
                    setUploadedBundle(null);
                    setUploadProgress(null);
                    setUploadError("");
                  }}
                />
                {selectedFile && !uploadedBundle && (
                  <Button
                    size="xs"
                    variant="secondary"
                    loading={uploading}
                    onClick={() => void handleUploadBundle(selectedFile)}
                  >
                    <Upload className="h-3 w-3" aria-hidden="true" />
                    {t("actions.upload")}
                  </Button>
                )}
              </div>

              {uploadProgress !== null && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between text-11 text-secondary">
                    <span>{t("submit.uploading", { percent: uploadProgress })}</span>
                    {uploadedBundle && (
                      <Badge variant="success">{t("submit.uploaded")}</Badge>
                    )}
                  </div>
                  <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                    <div
                      className="h-full bg-accent-primary rounded-full transition-all"
                      style={{ width: `${uploadProgress}%` }}
                    />
                  </div>
                </div>
              )}

              {uploadedBundle && (
                <p className="text-11 font-code text-secondary">
                  {uploadedBundle.filename} ({formatBytes(uploadedBundle.size_bytes)})
                </p>
              )}

              {uploadError && (
                <p role="alert" className="text-12 text-danger-primary">
                  {uploadError}
                </p>
              )}
            </div>
          ) : (
            <select
              aria-label={t("submit.bundleModeCached")}
              value={cachedBundleId}
              onChange={(e) => setCachedBundleId(e.target.value)}
              className="w-full h-9 rounded-md border border-strong bg-surface-1 px-2.5 text-13 text-primary"
            >
              <option value="">{t("submit.bundleNone")}</option>
              {cachedBundles.map((b) => (
                <option key={b.id} value={b.id}>
                  {b.filename} · {formatBytes(b.size_bytes)} · {b.sha256.slice(0, 8)}
                </option>
              ))}
            </select>
          )}
          {bundleMode === "cached" && cachedBundles.length === 0 && !bundlesQuery.isLoading && (
            <p className="text-11 text-tertiary">{t("submit.noCachedBundles")}</p>
          )}
        </div>

        {/* Command + quick snippets */}
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <label htmlFor="compute-submit-cmd" className="text-12 font-medium text-secondary">
              {t("submit.commandLabel")}
            </label>
            <div className="flex items-center gap-1">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => setCommand("python train.py --epochs 100")}
              >
                {t("submit.snippetPython")}
              </Button>
              <Button
                size="xs"
                variant="ghost"
                onClick={() => setCommand("run('main.m')")}
              >
                {t("submit.snippetMatlab")}
              </Button>
            </div>
          </div>
          <textarea
            id="compute-submit-cmd"
            rows={3}
            placeholder={t("submit.commandPlaceholder")}
            value={command}
            onChange={(e) => setCommand(e.target.value)}
            className="w-full rounded-md border border-strong bg-surface-1 px-3 py-2 text-12 font-code text-primary focus:outline-none focus:border-accent-primary"
          />
        </div>

        {/* Subdirs + timeout */}
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <Input
            id="compute-submit-workdir"
            label={t("submit.workingSubdir")}
            placeholder="."
            value={workingSubdir}
            onChange={(e) => setWorkingSubdir(e.target.value)}
          />
          <Input
            id="compute-submit-outdir"
            label={t("submit.outputSubdir")}
            placeholder="outputs"
            value={outputSubdir}
            onChange={(e) => setOutputSubdir(e.target.value)}
          />
          <div className="space-y-1.5">
            <label htmlFor="compute-submit-timeout" className="block text-12 font-medium text-secondary">
              {t("submit.timeoutLabel")}
            </label>
            <input
              id="compute-submit-timeout"
              type="number"
              min={MIN_JOB_TIMEOUT_SEC}
              max={MAX_JOB_TIMEOUT_SEC}
              value={timeoutSec}
              onChange={(e) => setTimeoutSec(e.target.value)}
              className="w-full h-9 rounded-md border border-strong bg-surface-1 px-2.5 text-13 font-code text-primary"
            />
            <div className="flex flex-wrap gap-1">
              {TIMEOUT_PRESETS.map((p) => (
                <button
                  key={p.label}
                  type="button"
                  onClick={() => setTimeoutSec(String(p.sec))}
                  className="rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-10 font-code text-secondary hover:text-primary hover:bg-layer-2"
                >
                  {p.label}
                </button>
              ))}
            </div>
          </div>
        </div>

        {/* Collapsible advanced options */}
        <div className="rounded-lg border border-subtle bg-layer-1">
          <button
            type="button"
            onClick={() => setAdvancedOpen((v) => !v)}
            aria-expanded={advancedOpen}
            className="flex w-full items-center justify-between px-3 py-2 text-12 font-medium text-secondary hover:text-primary"
          >
            <span>{t("submit.advanced")}</span>
            {advancedOpen ? (
              <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
            )}
          </button>

          {advancedOpen && (
            <div className="px-3 pb-3 pt-1 space-y-3 border-t border-subtle">
              {/* auto_install_requirements */}
              <div className="space-y-1">
                <label className="inline-flex items-center gap-2 text-12 text-primary cursor-pointer">
                  <input
                    id="compute-auto-install"
                    type="checkbox"
                    checked={autoInstallAllowed ? autoInstall : false}
                    disabled={!autoInstallAllowed}
                    onChange={(e) => setAutoInstall(e.target.checked)}
                    className="rounded border-strong disabled:opacity-50"
                  />
                  <span className={!autoInstallAllowed ? "text-tertiary" : ""}>
                    {t("submit.autoInstall")}
                  </span>
                </label>
                {!autoInstallAllowed && (
                  <p className="text-11 text-warning-primary pl-5">
                    {isCondaReadOnly
                      ? t("submit.autoInstallDisabledConda")
                      : t("submit.autoInstallDisabledReadOnly")}
                  </p>
                )}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                {isWin && (
                  <div className="space-y-1">
                    <label
                      htmlFor="compute-win-shell"
                      className="block text-12 font-medium text-secondary"
                    >
                      {t("submit.windowsShell")}
                    </label>
                    <select
                      id="compute-win-shell"
                      value={windowsShell}
                      onChange={(e) => setWindowsShell(e.target.value as WindowsShell)}
                      className="w-full h-8 rounded-md border border-strong bg-surface-1 px-2 text-12 font-code text-primary"
                    >
                      <option value="powershell">powershell</option>
                      <option value="cmd">cmd</option>
                    </select>
                  </div>
                )}

                <Input
                  id="compute-submit-priority"
                  type="number"
                  min={-1000}
                  max={1000}
                  label={t("submit.priorityLabel")}
                  value={priority}
                  onChange={(e) => setPriority(e.target.value)}
                />
              </div>

              {/* extra_env */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between">
                  <span className="text-12 font-medium text-secondary">{t("submit.extraEnv")}</span>
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() =>
                      setEnvPairs((prev) => [
                        ...prev,
                        { id: `${Date.now()}-${prev.length}`, key: "", value: "" },
                      ])
                    }
                  >
                    <Plus className="h-3 w-3" aria-hidden="true" />
                    {t("actions.addEnv")}
                  </Button>
                </div>
                {envPairs.map((pair) => (
                  <div key={pair.id} className="flex items-center gap-2">
                    <input
                      type="text"
                      placeholder={t("submit.envKeyPlaceholder")}
                      value={pair.key}
                      onChange={(e) =>
                        setEnvPairs((prev) =>
                          prev.map((p) => (p.id === pair.id ? { ...p, key: e.target.value } : p))
                        )
                      }
                      className="w-40 h-8 rounded-md border border-strong bg-surface-1 px-2 text-12 font-code text-primary"
                    />
                    <input
                      type="text"
                      placeholder={t("submit.envValuePlaceholder")}
                      value={pair.value}
                      onChange={(e) =>
                        setEnvPairs((prev) =>
                          prev.map((p) => (p.id === pair.id ? { ...p, value: e.target.value } : p))
                        )
                      }
                      className="flex-1 h-8 rounded-md border border-strong bg-surface-1 px-2 text-12 font-code text-primary"
                    />
                    <Button
                      size="icon"
                      variant="ghost"
                      aria-label={t("actions.remove")}
                      onClick={() =>
                        setEnvPairs((prev) => prev.filter((p) => p.id !== pair.id))
                      }
                    >
                      <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>

        {submitError && (
          <p role="alert" className="text-12 text-danger-primary">
            {submitError}
          </p>
        )}
      </div>
    </Modal>
  );
}
