import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { AlertCircle, CheckCircle2, ChevronDown, ChevronRight, FileArchive, Plus, RotateCw, Trash2, Upload, X } from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, cn, Input, Modal } from "../../components/ui";
import { formatBytes } from "../nodes/utils";
import { computeApi } from "./api";
import { CondaEnvModal } from "./CondaEnvModal";
import { diffPackages, parseRequirementsText } from "./packages";
import {
  bundleStorageBadge,
  canAutoInstallRequirements,
  DEFAULT_JOB_TIMEOUT_SEC,
  isIsolatedVenvPreset,
  isReadOnlyHostCondaPreset,
  isReservedEnvKey,
  isWindowsComputeNode,
  MAX_JOB_TIMEOUT_SEC,
  MIN_JOB_TIMEOUT_SEC,
  previewTaskDir,
  resolveAutoTorchCudaTag,
  TORCH_GPU_TAGS,
  wrapWindowsCommand,
  type BundleDTO,
  type ComputeEnvPreset,
  type ComputeNodeDTO,
  type WindowsShell,
} from "./types";

export interface SubmitJobPrefill {
  nodeId?: string;
  name?: string;
  command?: string;
  envPreset?: string;
  bundleId?: string;
  workingSubdir?: string;
  outputSubdir?: string;
  condaEnvMode?: "existing" | "per_task";
  condaPythonVersion?: string;
  condaPackages?: string[];
  condaPipPackages?: string[];
  condaTorchGpu?: string;
  timeoutSec?: number;
}

export interface SubmitJobModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  nodes: ComputeNodeDTO[];
  initialNodeId?: string;
  prefill?: SubmitJobPrefill | null;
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

function stripArchiveExt(filename: string): string {
  return filename
    .replace(/\.tar\.gz$/i, "")
    .replace(/\.(zip|tgz|tar)$/i, "")
    .trim();
}

function formatShortEnvVersion(version?: string): string {
  if (!version) return "";
  return version
    .replace(/\s*\([^)]*\)\s*/g, "")
    .replace(/^uv\s+/i, "")
    .replace(/^Python\s+/i, "")
    .trim();
}

export function SubmitJobModal({
  open,
  onClose,
  wsId,
  nodes,
  initialNodeId,
  prefill,
  onSubmitted,
}: SubmitJobModalProps) {
  const { t } = useTranslation("compute");
  const queryClient = useQueryClient();
  const fileInputRef = useRef<HTMLInputElement>(null);
  const uploadAbortRef = useRef<AbortController | null>(null);
  const wasOpenRef = useRef(false);

  const submittableNodes = useMemo(
    () => nodes.filter((n) => n.binding.enabled && n.can_submit),
    [nodes]
  );

  const [nodeId, setNodeId] = useState("");
  const [name, setName] = useState("");
  const [envPreset, setEnvPreset] = useState("");
  const [condaEnvMode, setCondaEnvMode] = useState<"existing" | "per_task">("existing");
  const [condaPythonVersion, setCondaPythonVersion] = useState("3.11");
  const [condaPackages, setCondaPackages] = useState("");
  const [condaPipPackages, setCondaPipPackages] = useState("");
  const [condaTorchGpuEnabled, setCondaTorchGpuEnabled] = useState(false);
  const [condaTorchCudaTag, setCondaTorchCudaTag] = useState<string>("auto");
  const [condaModalOpen, setCondaModalOpen] = useState(false);
  const [pendingCreatedPreset, setPendingCreatedPreset] = useState<ComputeEnvPreset | null>(null);
  const [command, setCommand] = useState("");
  const [workingSubdir, setWorkingSubdir] = useState("");
  const [outputSubdir, setOutputSubdir] = useState("outputs");
  const [timeoutSec, setTimeoutSec] = useState<string>(String(DEFAULT_JOB_TIMEOUT_SEC));
  const [priority, setPriority] = useState<string>("0");
  const [autoInstall, setAutoInstall] = useState(false);
  const [windowsShell, setWindowsShell] = useState<WindowsShell>("powershell");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [envDiffOpen, setEnvDiffOpen] = useState(false);
  const [envPairs, setEnvPairs] = useState<EnvPair[]>([]);

  const [bundleMode, setBundleMode] = useState<"upload" | "cached">("upload");
  const [dragActive, setDragActive] = useState(false);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [uploadedBundle, setUploadedBundle] = useState<BundleDTO | null>(null);
  const [cachedBundleId, setCachedBundleId] = useState("");
  const [uploadProgress, setUploadProgress] = useState<number | null>(null);
  const [uploadStage, setUploadStage] = useState<"hashing" | "uploading" | "completing" | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState("");
  const [submitError, setSubmitError] = useState("");

  useEffect(() => {
    return () => {
      uploadAbortRef.current?.abort();
      uploadAbortRef.current = null;
    };
  }, []);

  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      uploadAbortRef.current?.abort();
      uploadAbortRef.current = null;
      return;
    }
    if (wasOpenRef.current) return;
    wasOpenRef.current = true;
    const desiredNode = prefill?.nodeId || initialNodeId;
    const target =
      (desiredNode && submittableNodes.find((n) => n.id === desiredNode)?.id) ||
      submittableNodes[0]?.id ||
      "";
    const targetNodeObj = submittableNodes.find((n) => n.id === target) ?? null;
    const targetHasGpu = Boolean(
      (targetNodeObj?.compute_capabilities?.gpus?.length ?? 0) > 0 ||
        (targetNodeObj?.latest_metrics?.gpus?.length ?? 0) > 0 ||
        targetNodeObj?.compute_capabilities?.cuda_version
    );
    setNodeId(target);
    setName(prefill?.name || "");
    setEnvPreset(prefill?.envPreset || "");
    setCondaEnvMode(prefill?.condaEnvMode === "per_task" ? "per_task" : "existing");
    setCondaPythonVersion(prefill?.condaPythonVersion || "3.11");
    setCondaPackages((prefill?.condaPackages ?? []).join(" "));
    setCondaPipPackages((prefill?.condaPipPackages ?? []).join(" "));
    if (prefill?.condaTorchGpu) {
      setCondaTorchGpuEnabled(true);
      setCondaTorchCudaTag(prefill.condaTorchGpu);
    } else {
      setCondaTorchGpuEnabled(false);
      setCondaTorchCudaTag(targetHasGpu ? "auto" : "cu124");
    }
    setCondaModalOpen(false);
    setPendingCreatedPreset(null);
    setCommand(prefill?.command || "");
    setWorkingSubdir(prefill?.workingSubdir || "");
    setOutputSubdir(prefill?.outputSubdir || "outputs");
    setTimeoutSec(String(prefill?.timeoutSec || DEFAULT_JOB_TIMEOUT_SEC));
    setPriority("0");
    setAutoInstall(false);
    setWindowsShell("powershell");
    setAdvancedOpen(false);
    setEnvPairs([]);
    setBundleMode(prefill?.bundleId ? "cached" : "upload");
    setDragActive(false);
    setSelectedFile(null);
    setUploadedBundle(null);
    setCachedBundleId(prefill?.bundleId || "");
    setUploadProgress(null);
    setUploadStage(null);
    setUploading(false);
    setUploadError("");
    setSubmitError("");
  }, [open, initialNodeId, prefill, submittableNodes]);

  useEffect(() => {
    if (!open || nodeId || submittableNodes.length === 0) return;
    const desiredNode = prefill?.nodeId || initialNodeId;
    const target =
      (desiredNode && submittableNodes.find((n) => n.id === desiredNode)?.id) ||
      submittableNodes[0].id;
    setNodeId(target);
  }, [open, nodeId, submittableNodes, initialNodeId, prefill]);

  const selectedNode = useMemo(
    () => submittableNodes.find((n) => n.id === nodeId) ?? null,
    [submittableNodes, nodeId]
  );

  const envPresets: ComputeEnvPreset[] = useMemo(() => {
    const base = selectedNode?.compute_capabilities?.envs ?? [];
    if (
      pendingCreatedPreset &&
      !base.some((p) => p.id === pendingCreatedPreset.id)
    ) {
      return [...base, pendingCreatedPreset];
    }
    return base;
  }, [selectedNode, pendingCreatedPreset]);

  useEffect(() => {
    if (!pendingCreatedPreset) return;
    const base = selectedNode?.compute_capabilities?.envs ?? [];
    if (base.some((p) => p.id === pendingCreatedPreset.id)) {
      setPendingCreatedPreset(null);
    }
  }, [selectedNode, pendingCreatedPreset]);

  useEffect(() => {
    if (!open || !selectedNode) return;
    if (envPresets.length === 0) {
      if (envPreset) setEnvPreset("");
      return;
    }
    const stillValid = envPresets.some((p) => p.id === envPreset);
    if (!stillValid) {
      const def = envPresets.find((p) => p.is_default) ?? envPresets[0];
      setEnvPreset(def.id);
    }
  }, [open, selectedNode, envPresets, envPreset]);

  const selectedPreset = useMemo(
    () => envPresets.find((p) => p.id === envPreset) ?? null,
    [envPresets, envPreset]
  );

  const isCondaReadOnly = isReadOnlyHostCondaPreset(selectedPreset);
  const hasConda = Boolean(
    selectedNode?.compute_capabilities?.conda_available ||
      envPresets.some((p) => ["conda", "mamba", "micromamba"].includes(p.kind.toLowerCase()))
  );
  const canPerTaskConda = Boolean(
    hasConda &&
      selectedNode?.binding.allow_task_conda_env !== false &&
      selectedNode?.compute_config?.allow_remote_env_manage !== false
  );
  const canCreateSharedConda = Boolean(
    selectedNode?.is_admin &&
      selectedNode?.connected &&
      hasConda &&
      selectedNode?.binding.allow_shared_conda_env !== false &&
      selectedNode?.compute_config?.allow_remote_env_manage !== false
  );
  const autoInstallAllowed =
    condaEnvMode === "per_task" ? canPerTaskConda : canAutoInstallRequirements(selectedPreset);
  const isWin = isWindowsComputeNode(selectedNode);

  useEffect(() => {
    if (!canPerTaskConda && condaEnvMode === "per_task") {
      setCondaEnvMode("existing");
    }
  }, [canPerTaskConda, condaEnvMode]);

  useEffect(() => {
    if (!autoInstallAllowed && autoInstall) {
      setAutoInstall(false);
    }
  }, [autoInstallAllowed, autoInstall]);

  const bundlesQuery = useQuery({
    queryKey: ["compute-bundles", wsId, nodeId],
    queryFn: async () => {
      const res = await computeApi.listWorkspaceBundles(wsId, nodeId || undefined);
      if (Array.isArray(res)) {
        return { bundles: res as BundleDTO[], s3_enabled: false };
      }
      return {
        bundles: res?.bundles ?? [],
        s3_enabled: Boolean(res?.s3_enabled),
      };
    },
    enabled: Boolean(open && wsId && (nodeId || submittableNodes.length === 0)),
    staleTime: 10_000,
  });

  const s3Enabled = Boolean(bundlesQuery.data?.s3_enabled);

  const handleUploadBundle = async (
    file: File
  ): Promise<{ bundle: BundleDTO | null; error: string | null }> => {
    if (!s3Enabled && !nodeId) return { bundle: null, error: t("submit.validationError") };
    if (!s3Enabled && selectedNode && !selectedNode.connected) {
      const msg = t("submit.nodeOfflineError");
      setUploadError(msg);
      return { bundle: null, error: msg };
    }
    uploadAbortRef.current?.abort();
    setUploadError("");
    setUploading(true);
    setUploadProgress(0);
    setUploadStage(s3Enabled ? "hashing" : "uploading");
    const controller = new AbortController();
    uploadAbortRef.current = controller;
    try {
      const bundle = s3Enabled
        ? await computeApi.uploadBundleDirect(wsId, file, {
            onProgress: (pct) => setUploadProgress(pct),
            onStage: (st) => setUploadStage(st),
            signal: controller.signal,
          })
        : await computeApi.uploadBundle(
            wsId,
            nodeId,
            file,
            (pct) => setUploadProgress(pct),
            controller.signal
          );
      setUploadedBundle(bundle);
      void queryClient.invalidateQueries({ queryKey: ["compute-bundles", wsId] });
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
      if (uploadAbortRef.current === controller) {
        uploadAbortRef.current = null;
        setUploading(false);
        setUploadStage(null);
      }
    }
  };

  const handleFilePicked = (file: File | null) => {
    if (!file) return;
    setSelectedFile(file);
    setUploadedBundle(null);
    setUploadProgress(null);
    setUploadStage(null);
    setUploadError("");
    setName((prev) => (prev.trim() ? prev : stripArchiveExt(file.name)));
    void handleUploadBundle(file);
  };

  const clearSelectedFile = () => {
    uploadAbortRef.current?.abort();
    uploadAbortRef.current = null;
    setUploading(false);
    setSelectedFile(null);
    setUploadedBundle(null);
    setUploadProgress(null);
    setUploadStage(null);
    setUploadError("");
    if (fileInputRef.current) fileInputRef.current.value = "";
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
        if (uploadError) {
          throw new Error(uploadError);
        }
        const { bundle: uploaded, error: bundleError } = await handleUploadBundle(selectedFile);
        if (!uploaded) {
          throw new Error(bundleError || t("submit.uploadFailed"));
        }
        bundleId = uploaded.id;
      }

      const finalCommand = isWin ? wrapWindowsCommand(trimmedCmd, windowsShell) : trimmedCmd;
      const parsedPriority = Number(priority);
      const parsedCondaPkgs = condaPackages
        .split(/[\s,]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const parsedCondaPipPkgs = condaPipPackages
        .split(/[\s,]+/)
        .map((s) => s.trim())
        .filter(Boolean);

      return computeApi.submitJob(wsId, nodeId, {
        name: trimmedName,
        command: finalCommand,
        env_preset: condaEnvMode === "existing" ? envPreset || undefined : undefined,
        conda_env_mode: condaEnvMode === "per_task" ? "per_task" : "existing",
        conda_python_version:
          condaEnvMode === "per_task" ? condaPythonVersion.trim() || "3.11" : undefined,
        conda_packages:
          condaEnvMode === "per_task" && parsedCondaPkgs.length > 0 ? parsedCondaPkgs : undefined,
        conda_pip_packages:
          condaEnvMode === "per_task" && parsedCondaPipPkgs.length > 0
            ? parsedCondaPipPkgs
            : undefined,
        conda_torch_gpu:
          condaEnvMode === "per_task" && condaTorchGpuEnabled ? condaTorchCudaTag : undefined,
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

  const cachedBundles = (bundlesQuery.data?.bundles ?? []).filter(
    (b) => b.storage_mode !== "purged"
  );
  const selectedCachedBundle =
    bundleMode === "cached" && cachedBundleId
      ? cachedBundles.find((b) => b.id === cachedBundleId) ?? null
      : null;
  const activeBundle = bundleMode === "cached" ? selectedCachedBundle : uploadedBundle;

  const isPythonEnvSelected = Boolean(
    condaEnvMode === "existing" &&
      selectedPreset &&
      ["conda", "mamba", "micromamba", "python", "venv"].includes(
        selectedPreset.kind.trim().toLowerCase()
      )
  );
  const envPackagesQuery = useQuery({
    queryKey: [
      "compute-env-packages",
      wsId,
      nodeId,
      selectedPreset?.id ?? "",
      selectedCachedBundle?.id ?? "",
      workingSubdir.trim(),
    ],
    queryFn: () =>
      computeApi.getNodeEnvPackages(wsId, nodeId, selectedPreset!.id, {
        bundleId: selectedCachedBundle?.id,
        workingSubdir: workingSubdir.trim() || undefined,
      }),
    enabled:
      open &&
      Boolean(selectedNode?.connected) &&
      isPythonEnvSelected &&
      Boolean(selectedCachedBundle?.id),
    staleTime: 30_000,
    retry: false,
  });
  const bundleEnvDiff = useMemo(() => {
    const reqText = envPackagesQuery.data?.requirements_text;
    if (!reqText || !envPackagesQuery.data) return null;
    const specs = parseRequirementsText(reqText);
    if (specs.length === 0) return null;
    return diffPackages(specs, envPackagesQuery.data.packages, {
      torchCuda: envPackagesQuery.data.torch_cuda,
      hostCudaVersion: envPackagesQuery.data.host_cuda_version,
    });
  }, [envPackagesQuery.data]);
  const nodeMissingS3Support = Boolean(
    activeBundle?.storage_mode === "s3_stored" &&
      selectedNode &&
      selectedNode.compute_capabilities?.s3_transfer !== true
  );

  const getPresetTag = (preset: ComputeEnvPreset): string => {
    if (preset.kind.toLowerCase() === "matlab") return t("submit.envBadgeMatlab");
    if (isIsolatedVenvPreset(preset)) return t("submit.envBadgeIsolated");
    if (preset.managed) {
      return preset.read_only
        ? t("submit.envBadgeSharedReadOnly")
        : t("submit.envBadgeSharedWritable");
    }
    if (isReadOnlyHostCondaPreset(preset)) return t("submit.envBadgeReadOnly");
    if (preset.read_only) return t("submit.envBadgeReadOnly");
    return t("submit.envBadgeWritable");
  };

  const selectClass =
    "w-full h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle";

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
        {/* 1. Node + Name */}
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div className="space-y-1.5">
            <label htmlFor="compute-submit-node" className="block text-12 font-medium text-secondary">
              {t("submit.nodeLabel")}
            </label>
            <select
              id="compute-submit-node"
              value={nodeId}
              onChange={(e) => {
                setNodeId(e.target.value);
                setPendingCreatedPreset(null);
                if (!s3Enabled) {
                  clearSelectedFile();
                }
                if (selectedCachedBundle?.storage_mode !== "s3_stored") {
                  setCachedBundleId("");
                }
              }}
              className={selectClass}
            >
              {submittableNodes.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.display_name || n.name} ({n.connected ? t("status.online") : t("status.offline")})
                </option>
              ))}
            </select>
          </div>

          <Input
            id="compute-submit-name"
            label={t("submit.nameLabel")}
            placeholder={t("submit.namePlaceholder")}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </div>

        {/* 2. Bundle dropzone / cached selector */}
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span className="text-12 font-medium text-secondary">{t("submit.bundleLabel")}</span>
            <div className="inline-flex rounded-md border border-subtle bg-layer-1 p-0.5">
              <button
                type="button"
                onClick={() => setBundleMode("upload")}
                className={cn(
                  "rounded px-2 py-0.5 text-11 font-medium transition-colors",
                  bundleMode === "upload"
                    ? "bg-surface-1 text-primary shadow-raised-100"
                    : "text-secondary hover:text-primary"
                )}
              >
                {t("submit.bundleModeUpload")}
              </button>
              <button
                type="button"
                onClick={() => setBundleMode("cached")}
                className={cn(
                  "rounded px-2 py-0.5 text-11 font-medium transition-colors",
                  bundleMode === "cached"
                    ? "bg-surface-1 text-primary shadow-raised-100"
                    : "text-secondary hover:text-primary"
                )}
              >
                {t("submit.bundleModeCached")}
              </button>
            </div>
          </div>

          {bundleMode === "upload" ? (
            <div
              onDragOver={(e) => {
                e.preventDefault();
                setDragActive(true);
              }}
              onDragLeave={() => setDragActive(false)}
              onDrop={(e) => {
                e.preventDefault();
                setDragActive(false);
                const dropped = e.dataTransfer.files?.[0] ?? null;
                if (dropped) handleFilePicked(dropped);
              }}
              className={cn(
                "rounded-lg border border-dashed px-3.5 py-3 transition-colors",
                dragActive
                  ? "border-accent-primary bg-accent-subtle/40"
                  : uploadError
                    ? "border-danger-subtle bg-danger-subtle/30"
                    : "border-strong bg-layer-1/60 hover:bg-layer-1"
              )}
            >
              <input
                ref={fileInputRef}
                id="compute-submit-file"
                type="file"
                accept=".zip,.tar.gz,.tgz,.tar"
                aria-label={t("submit.chooseFile")}
                className="sr-only"
                onChange={(e) => {
                  const picked = e.target.files?.[0] ?? null;
                  e.target.value = "";
                  if (picked) handleFilePicked(picked);
                }}
              />

              {!selectedFile ? (
                <button
                  type="button"
                  onClick={() => fileInputRef.current?.click()}
                  className="w-full flex items-center justify-center gap-2 py-1.5 text-12 text-secondary hover:text-primary"
                >
                  <Upload className="h-4 w-4 text-icon-tertiary shrink-0" aria-hidden="true" />
                  <span>{t("submit.dropHint")}</span>
                </button>
              ) : (
                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <FileArchive className="h-4 w-4 text-icon-secondary shrink-0" aria-hidden="true" />
                      <span className="text-12 font-code text-primary truncate">
                        {selectedFile.name}
                      </span>
                      <span className="text-11 font-code text-tertiary shrink-0">
                        {formatBytes(selectedFile.size)}
                      </span>
                      {uploadedBundle && (
                        <>
                          <Badge variant={bundleStorageBadge(uploadedBundle).variant}>
                            {t(bundleStorageBadge(uploadedBundle).labelKey)}
                          </Badge>
                          <Badge variant="success">{t("submit.uploaded")}</Badge>
                        </>
                      )}
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      {uploadError && (
                        <Button
                          size="xs"
                          variant="secondary"
                          onClick={() => void handleUploadBundle(selectedFile)}
                        >
                          <RotateCw className="h-3 w-3" aria-hidden="true" />
                          {t("actions.retry")}
                        </Button>
                      )}
                      <Button
                        size="icon"
                        variant="ghost"
                        aria-label={t("actions.remove")}
                        onClick={clearSelectedFile}
                      >
                        <X className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>
                    </div>
                  </div>

                  {uploading && uploadProgress !== null && (
                    <div className="space-y-1">
                      <div className="text-11 text-secondary">
                        {uploadStage === "completing"
                          ? t("submit.bundleDirectCompleting")
                          : s3Enabled
                            ? t("submit.bundleDirectUploading", { percent: uploadProgress })
                            : t("submit.uploading", { percent: uploadProgress })}
                      </div>
                      <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                        <div
                          className="h-full bg-accent-primary rounded-full transition-all"
                          style={{ width: `${uploadProgress}%` }}
                        />
                      </div>
                    </div>
                  )}

                  {uploadError && (
                    <p role="alert" className="text-12 text-danger-primary">
                      {uploadError}
                    </p>
                  )}
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-1.5">
              <select
                aria-label={t("submit.bundleModeCached")}
                value={cachedBundleId}
                onChange={(e) => setCachedBundleId(e.target.value)}
                className={selectClass}
              >
                <option value="">{t("submit.bundleNone")}</option>
                {cachedBundles.map((b) => {
                  const badge = bundleStorageBadge(b);
                  const selectable = !b.upload_status || b.upload_status === "ready";
                  return (
                    <option key={b.id} value={b.id} disabled={!selectable}>
                      [{t(badge.labelKey)}] {b.filename} · {formatBytes(b.size_bytes)} ·{" "}
                      {b.sha256.slice(0, 8)}
                    </option>
                  );
                })}
              </select>
              {selectedCachedBundle && (
                <div className="flex flex-wrap items-center gap-2 text-11 text-tertiary">
                  <Badge variant={bundleStorageBadge(selectedCachedBundle).variant}>
                    {t(bundleStorageBadge(selectedCachedBundle).labelKey)}
                  </Badge>
                  <span className="font-code">{formatBytes(selectedCachedBundle.size_bytes)}</span>
                </div>
              )}
            </div>
          )}
          {nodeMissingS3Support && (
            <p role="alert" className="text-11 text-warning-primary">
              {t("submit.agentNoS3Support")}
            </p>
          )}
        </div>

        {/* 3. Environment mode & preset */}
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label htmlFor="compute-submit-env" className="block text-12 font-medium text-secondary">
              {t("submit.envLabel")}
            </label>
            {canPerTaskConda && (
              <div className="inline-flex rounded-md border border-subtle bg-layer-1 p-0.5">
                <button
                  type="button"
                  onClick={() => setCondaEnvMode("existing")}
                  className={cn(
                    "rounded px-2 py-0.5 text-11 font-medium transition-colors",
                    condaEnvMode === "existing"
                      ? "bg-surface-1 text-primary shadow-raised-100"
                      : "text-secondary hover:text-primary"
                  )}
                >
                  {t("submit.envModeExisting")}
                </button>
                <button
                  type="button"
                  onClick={() => setCondaEnvMode("per_task")}
                  className={cn(
                    "rounded px-2 py-0.5 text-11 font-medium transition-colors",
                    condaEnvMode === "per_task"
                      ? "bg-surface-1 text-primary shadow-raised-100"
                      : "text-secondary hover:text-primary"
                  )}
                >
                  {t("submit.envModePerTask")}
                </button>
              </div>
            )}
          </div>

          {condaEnvMode === "existing" ? (
            <div className="flex flex-wrap items-center gap-2">
              <select
                id="compute-submit-env"
                value={envPreset}
                onChange={(e) => setEnvPreset(e.target.value)}
                className={cn(selectClass, "flex-1 min-w-[200px]")}
              >
                {envPresets.length === 0 && <option value="">{t("submit.envDefault")}</option>}
                {envPresets.map((preset) => {
                  const sv = formatShortEnvVersion(preset.version);
                  const showVer = Boolean(sv) && !preset.name.toLowerCase().includes(sv.toLowerCase());
                  return (
                    <option key={preset.id} value={preset.id}>
                      {preset.name}
                      {showVer ? ` ${sv}` : ""} — {getPresetTag(preset)}
                    </option>
                  );
                })}
              </select>
              {selectedPreset && (
                <Badge
                  variant={
                    isIsolatedVenvPreset(selectedPreset) || !selectedPreset.read_only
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
              {canCreateSharedConda && (
                <Button
                  size="xs"
                  variant="secondary"
                  onClick={() => setCondaModalOpen(true)}
                >
                  <Plus className="h-3 w-3" aria-hidden="true" />
                  {t("submit.newSharedConda")}
                </Button>
              )}
              {isPythonEnvSelected && selectedCachedBundle && envPackagesQuery.isFetching && (
                <span className="text-11 text-tertiary">{t("packages.checking")}</span>
              )}
              {bundleEnvDiff && (
                <div className="w-full space-y-1.5 pt-1">
                  <button
                    type="button"
                    onClick={() => setEnvDiffOpen((prev) => !prev)}
                    className="inline-flex flex-wrap items-center gap-1.5 text-11 hover:opacity-90"
                  >
                    {envDiffOpen ? (
                      <ChevronDown className="h-3 w-3 text-tertiary" aria-hidden="true" />
                    ) : (
                      <ChevronRight className="h-3 w-3 text-tertiary" aria-hidden="true" />
                    )}
                    {bundleEnvDiff.pending.length === 0 ? (
                      <Badge variant="success">
                        {t("packages.allReady", { count: bundleEnvDiff.installed.length })}
                      </Badge>
                    ) : (
                      <>
                        <Badge variant="success">
                          {t("packages.installedCount", { count: bundleEnvDiff.installed.length })}
                        </Badge>
                        <Badge variant="warning">
                          {t("packages.pendingCount", { count: bundleEnvDiff.pending.length })}
                        </Badge>
                      </>
                    )}
                    {envPackagesQuery.data?.requirements_source && (
                      <span className="font-code text-tertiary">
                        {envPackagesQuery.data.requirements_source}
                      </span>
                    )}
                  </button>
                  {envDiffOpen && (
                    <div className="rounded-md border border-subtle bg-layer-1 p-2 flex flex-wrap gap-1.5">
                      {bundleEnvDiff.items.map((item) => (
                        <span
                          key={item.normalized}
                          className={
                            item.status === "installed"
                              ? "inline-flex items-center gap-1 rounded border border-success-subtle bg-success-subtle px-1.5 py-0.5 text-11 font-code text-success-primary"
                              : "inline-flex items-center gap-1 rounded border border-warning-subtle bg-warning-subtle px-1.5 py-0.5 text-11 font-code text-warning-primary"
                          }
                          title={item.raw}
                        >
                          {item.status === "installed" ? (
                            <CheckCircle2 className="h-3 w-3 shrink-0" aria-hidden="true" />
                          ) : (
                            <AlertCircle className="h-3 w-3 shrink-0" aria-hidden="true" />
                          )}
                          <span>{item.name}</span>
                          {item.installedVersion && (
                            <span className="opacity-80">{item.installedVersion}</span>
                          )}
                          {item.note === "cpu_torch" && (
                            <span>({t("packages.cpuTorchTag")})</span>
                          )}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          ) : (
            <div className="rounded-lg border border-subtle bg-layer-1/70 p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-12 text-secondary">{t("conda.pythonVersion")}</span>
                {["3.10", "3.11", "3.12", "3.13"].map((ver) => (
                  <button
                    key={ver}
                    type="button"
                    onClick={() => setCondaPythonVersion(ver)}
                    className={cn(
                      "rounded border px-2 py-0.5 text-11 font-code transition-colors",
                      condaPythonVersion === ver
                        ? "border-accent-primary bg-accent-subtle text-accent-primary"
                        : "border-subtle bg-surface-1 text-secondary hover:text-primary"
                    )}
                  >
                    {ver}
                  </button>
                ))}
                <input
                  aria-label={t("conda.pythonVersion")}
                  type="text"
                  value={condaPythonVersion}
                  onChange={(e) => setCondaPythonVersion(e.target.value)}
                  className="h-7 w-20 rounded-md border border-subtle bg-surface-1 px-2 text-11 font-code text-primary outline-none focus:border-accent-strong"
                />
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <label
                    htmlFor="compute-submit-conda-pkgs"
                    className="block text-12 font-medium text-secondary"
                  >
                    {t("conda.condaPackages")}
                  </label>
                  <textarea
                    id="compute-submit-conda-pkgs"
                    rows={2}
                    placeholder="numpy pytorch"
                    value={condaPackages}
                    onChange={(e) => setCondaPackages(e.target.value)}
                    className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y"
                  />
                </div>
                <div className="space-y-1.5">
                  <label
                    htmlFor="compute-submit-conda-pip-pkgs"
                    className="block text-12 font-medium text-secondary"
                  >
                    {t("conda.pipPackages")}
                  </label>
                  <textarea
                    id="compute-submit-conda-pip-pkgs"
                    rows={2}
                    placeholder="gymnasium tqdm"
                    value={condaPipPackages}
                    onChange={(e) => setCondaPipPackages(e.target.value)}
                    className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y"
                  />
                </div>
              </div>
              <div className="space-y-1.5">
                <label className="inline-flex flex-wrap items-center gap-2 text-12 text-primary cursor-pointer">
                  <input
                    type="checkbox"
                    checked={condaTorchGpuEnabled}
                    onChange={(e) => setCondaTorchGpuEnabled(e.target.checked)}
                  />
                  <span>{t("conda.torchGpuLabel")}</span>
                  {selectedNode?.compute_capabilities?.cuda_version && (
                    <Badge variant="info">
                      CUDA {selectedNode.compute_capabilities.cuda_version}
                    </Badge>
                  )}
                </label>
                {condaTorchGpuEnabled && (
                  <div className="flex flex-wrap items-center gap-1.5 pl-5">
                    {TORCH_GPU_TAGS.map((tag) => {
                      const autoTag = resolveAutoTorchCudaTag(
                        selectedNode?.compute_capabilities?.cuda_version
                      );
                      return (
                        <button
                          key={tag}
                          type="button"
                          onClick={() => setCondaTorchCudaTag(tag)}
                          className={cn(
                            "rounded border px-2 py-0.5 text-11 font-code transition-colors",
                            condaTorchCudaTag === tag
                              ? "border-accent-primary bg-accent-subtle text-accent-primary"
                              : "border-subtle bg-surface-1 text-secondary hover:text-primary"
                          )}
                        >
                          {tag === "auto"
                            ? autoTag
                              ? t("conda.torchGpuAutoDetected", { tag: autoTag })
                              : t("conda.torchGpuAuto")
                            : tag}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
              <div className="text-11 font-code text-tertiary truncate" title={previewTaskDir(selectedNode?.compute_config?.data_root, name || "task")}>
                {previewTaskDir(selectedNode?.compute_config?.data_root, name || "task")}
              </div>
            </div>
          )}
        </div>

        {/* 4. Command + quick snippets */}
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <label htmlFor="compute-submit-cmd" className="text-12 font-medium text-secondary">
              {t("submit.commandLabel")}
            </label>
            <div className="flex items-center gap-1">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => setCommand("python run_python_demo.py")}
              >
                {t("submit.snippetPython")}
              </Button>
              <Button
                size="xs"
                variant="ghost"
                onClick={() => setCommand("run_matlab_demo")}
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
            className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
          />
        </div>

        {/* 5. Collapsible Advanced */}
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
            <div className="px-3 pb-3 pt-2.5 space-y-3 border-t border-subtle">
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
                    className="w-full h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 font-code text-primary outline-none focus:border-accent-strong"
                  />
                  <div className="flex flex-wrap gap-1">
                    {TIMEOUT_PRESETS.map((p) => (
                      <button
                        key={p.label}
                        type="button"
                        onClick={() => setTimeoutSec(String(p.sec))}
                        className="rounded border border-subtle bg-surface-1 px-1.5 py-0.5 text-10 font-code text-secondary hover:text-primary hover:bg-layer-2"
                      >
                        {p.label}
                      </button>
                    ))}
                  </div>
                </div>
              </div>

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
                  <div className="space-y-1.5">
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
                      className={cn(selectClass, "font-code")}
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
                      className="w-40 h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 font-code text-primary outline-none focus:border-accent-strong"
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
                      className="flex-1 h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 font-code text-primary outline-none focus:border-accent-strong"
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

      <CondaEnvModal
        open={condaModalOpen}
        onClose={() => setCondaModalOpen(false)}
        wsId={wsId}
        node={selectedNode}
        defaultMode="shared"
        allowSharedMode={canCreateSharedConda}
        allowTaskMode={false}
        onCreated={(st) => {
          if (st.env_preset?.id) {
            setPendingCreatedPreset(st.env_preset);
            setEnvPreset(st.env_preset.id);
            setCondaEnvMode("existing");
          }
        }}
      />
    </Modal>
  );
}
