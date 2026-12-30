import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { CheckCircle2, Square, XCircle } from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, cn, Input, Modal } from "../../components/ui";
import { computeApi } from "./api";
import {
  previewTaskDir,
  resolveAutoTorchCudaTag,
  TORCH_GPU_TAGS,
  type ComputeNodeDTO,
  type EnvOpState,
} from "./types";

const PYTHON_VERSIONS = ["3.10", "3.11", "3.12", "3.13"];
const CONDA_STAGES = [
  "validating",
  "creating_dir",
  "solving",
  "downloading",
  "pip_install",
  "verifying",
] as const;

export interface CondaEnvModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  node: ComputeNodeDTO | null;
  defaultMode?: "shared" | "task";
  allowSharedMode?: boolean;
  allowTaskMode?: boolean;
  onCreated?: (state: EnvOpState) => void;
}

function parsePackages(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function stageIndex(stage: string): number {
  const s = stage.toLowerCase();
  if (s === "extracting" || s === "linking") return 3;
  if (s === "torch_gpu") return 4;
  if (s === "succeeded") return CONDA_STAGES.length;
  const idx = CONDA_STAGES.indexOf(s as (typeof CONDA_STAGES)[number]);
  return idx >= 0 ? idx : 0;
}

export function CondaEnvModal({
  open,
  onClose,
  wsId,
  node,
  defaultMode = "shared",
  allowSharedMode = true,
  allowTaskMode = true,
  onCreated,
}: CondaEnvModalProps) {
  const { t } = useTranslation("compute");
  const queryClient = useQueryClient();

  const [mode, setMode] = useState<"shared" | "task">(defaultMode);
  const [name, setName] = useState("");
  const [pythonVersion, setPythonVersion] = useState("3.11");
  const [condaPackages, setCondaPackages] = useState("");
  const [pipPackages, setPipPackages] = useState("");
  const [torchGpuEnabled, setTorchGpuEnabled] = useState(false);
  const [torchCudaTag, setTorchCudaTag] = useState<string>("auto");
  const [readOnly, setReadOnly] = useState(false);

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [opState, setOpState] = useState<EnvOpState | null>(null);
  const [logs, setLogs] = useState("");
  const unsubRef = useRef<(() => void) | null>(null);
  const opStateRef = useRef<EnvOpState | null>(null);
  const initializedNodeIdRef = useRef<string | null>(null);
  const logEndRef = useRef<HTMLDivElement>(null);

  opStateRef.current = opState;

  useEffect(() => {
    return () => {
      unsubRef.current?.();
      unsubRef.current = null;
    };
  }, []);

  useEffect(() => {
    if (!open) {
      unsubRef.current?.();
      unsubRef.current = null;
      initializedNodeIdRef.current = null;
      return;
    }
    if (!node || initializedNodeIdRef.current === node.id) {
      return;
    }
    initializedNodeIdRef.current = node.id;
    const resolvedDefault =
      defaultMode === "shared" && allowSharedMode
        ? "shared"
        : allowTaskMode
          ? "task"
          : "shared";
    setMode(resolvedDefault);
    setName("");
    setPythonVersion("3.11");
    setCondaPackages("");
    setPipPackages("");
    const detected = node.compute_capabilities?.cuda_version;
    const nodeHasGpu = Boolean(
      (node.compute_capabilities?.gpus?.length ?? 0) > 0 ||
        (node.latest_metrics?.gpus?.length ?? 0) > 0 ||
        detected
    );
    setTorchGpuEnabled(false);
    setTorchCudaTag(nodeHasGpu ? "auto" : "cu124");
    setReadOnly(false);
    setSubmitting(false);
    setError("");
    opStateRef.current = null;
    setOpState(null);
    setLogs("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, node?.id, defaultMode, allowSharedMode, allowTaskMode]);

  useEffect(() => {
    if (logEndRef.current?.scrollIntoView) {
      logEndRef.current.scrollIntoView({ behavior: "auto" });
    }
  }, [logs]);

  if (!open || !node) return null;

  const isRunning = Boolean(opState && !opState.done);
  const isDone = Boolean(opState?.done);
  const isSucceeded = opState?.stage === "succeeded";
  const detectedCuda = node.compute_capabilities?.cuda_version;
  const autoTag = resolveAutoTorchCudaTag(detectedCuda);
  const dataRoot = node.compute_config?.data_root || "/root";
  const sep = dataRoot.includes("\\") ? "\\" : "/";
  const previewPath =
    mode === "shared"
      ? `${dataRoot.replace(/[\\/]+$/, "")}${sep}envs${sep}conda${sep}${name.trim() || "<name>"}`
      : previewTaskDir(dataRoot, name.trim() || "task");

  const handleStart = async () => {
    setError("");
    const trimmedName = name.trim();
    if (!trimmedName) {
      setError(t("conda.nameRequired"));
      return;
    }
    setSubmitting(true);
    setLogs("");
    try {
      const initial = await computeApi.createCondaEnv(wsId, node.id, {
        mode,
        name: trimmedName,
        python_version: pythonVersion.trim() || "3.11",
        conda_packages: parsePackages(condaPackages),
        pip_packages: parsePackages(pipPackages),
        torch_gpu: torchGpuEnabled ? torchCudaTag : undefined,
        read_only: mode === "shared" ? readOnly : false,
      });
      opStateRef.current = initial;
      setOpState(initial);
      unsubRef.current?.();
      unsubRef.current = computeApi.subscribeEnvOp({
        wsId,
        nodeId: node.id,
        opId: initial.operation_id,
        onEvent: (ev) => {
          if (ev.log_chunk) {
            setLogs((prev) => {
              const next = prev + ev.log_chunk;
              return next.length > 64_000 ? next.slice(next.length - 64_000) : next;
            });
          }
          const prev = opStateRef.current;
          if (!prev) return;
          const next: EnvOpState = {
            ...prev,
            stage: ev.stage || prev.stage,
            progress_pct: Math.max(prev.progress_pct, ev.progress_pct || 0),
            message: ev.message || prev.message,
            target_dir: ev.target_dir || prev.target_dir,
            env_preset: ev.env_preset ?? prev.env_preset,
            error: ev.error || prev.error,
            done: ev.done || prev.done,
          };
          opStateRef.current = next;
          setOpState(next);
        },
        onDone: (ev) => {
          const prev = opStateRef.current;
          if (!prev) return;
          const merged: EnvOpState = {
            ...prev,
            stage: ev.stage || prev.stage,
            progress_pct: 100,
            message: ev.message || prev.message,
            target_dir: ev.target_dir || prev.target_dir,
            env_preset: ev.env_preset ?? prev.env_preset,
            error: ev.error || prev.error,
            done: true,
          };
          opStateRef.current = merged;
          setOpState(merged);
          if (merged.stage === "succeeded") {
            void queryClient.invalidateQueries({ queryKey: ["compute-nodes", wsId] });
            onCreated?.(merged);
          }
        },
        onStateChange: (state) => {
          if (state === "connected") {
            setError("");
          }
        },
        onError: (err) => {
          setError(err.message);
        },
      });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("conda.createFailed"));
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async () => {
    if (!opState || opState.done) return;
    try {
      await computeApi.cancelEnvOp(wsId, node.id, opState.operation_id);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("conda.cancelFailed"));
    }
  };

  const activeStepIdx = opState ? stageIndex(opState.stage) : 0;

  return (
    <Modal
      open={open}
      onClose={isRunning ? () => {} : onClose}
      title={t("conda.title")}
      size="lg"
      footer={
        !opState ? (
          <>
            <Button variant="ghost" onClick={onClose}>
              {t("actions.cancel")}
            </Button>
            <Button variant="primary" loading={submitting} onClick={() => void handleStart()}>
              {t("conda.create")}
            </Button>
          </>
        ) : isRunning ? (
          <Button variant="danger" onClick={() => void handleCancel()}>
            <Square className="h-3 w-3" aria-hidden="true" />
            {t("conda.cancelOp")}
          </Button>
        ) : (
          <Button variant="primary" onClick={onClose}>
            {t("actions.close")}
          </Button>
        )
      }
    >
      <div className="space-y-4">
        {!opState ? (
          <>
            {allowSharedMode && allowTaskMode && (
              <div className="inline-flex rounded-md border border-subtle bg-layer-1 p-0.5">
                <button
                  type="button"
                  onClick={() => setMode("shared")}
                  className={cn(
                    "rounded px-3 py-1 text-12 font-medium transition-colors",
                    mode === "shared"
                      ? "bg-surface-1 text-primary shadow-raised-100"
                      : "text-secondary hover:text-primary"
                  )}
                >
                  {t("conda.modeShared")}
                </button>
                <button
                  type="button"
                  onClick={() => setMode("task")}
                  className={cn(
                    "rounded px-3 py-1 text-12 font-medium transition-colors",
                    mode === "task"
                      ? "bg-surface-1 text-primary shadow-raised-100"
                      : "text-secondary hover:text-primary"
                  )}
                >
                  {t("conda.modeTask")}
                </button>
              </div>
            )}

            <div className="space-y-1.5">
              <Input
                id="conda-env-name"
                label={mode === "shared" ? t("conda.sharedNameLabel") : t("conda.taskNameLabel")}
                placeholder={mode === "shared" ? "team-py311" : "rl-exp-01"}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
              <div className="text-11 font-code text-tertiary truncate" title={previewPath}>
                {previewPath}
              </div>
            </div>

            <div className="space-y-1.5">
              <label htmlFor="conda-py-ver" className="block text-12 font-medium text-secondary">
                {t("conda.pythonVersion")}
              </label>
              <div className="flex flex-wrap items-center gap-1.5">
                {PYTHON_VERSIONS.map((ver) => (
                  <button
                    key={ver}
                    type="button"
                    onClick={() => setPythonVersion(ver)}
                    className={cn(
                      "rounded-md border px-2.5 py-1 text-12 font-code transition-colors",
                      pythonVersion === ver
                        ? "border-accent-primary bg-accent-subtle text-accent-primary"
                        : "border-subtle bg-surface-1 text-secondary hover:text-primary"
                    )}
                  >
                    {ver}
                  </button>
                ))}
                <input
                  id="conda-py-ver"
                  type="text"
                  value={pythonVersion}
                  onChange={(e) => setPythonVersion(e.target.value)}
                  className="h-7 w-24 rounded-md border border-subtle bg-surface-1 px-2 text-12 font-code text-primary outline-none focus:border-accent-strong"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label htmlFor="conda-pkgs" className="block text-12 font-medium text-secondary">
                  {t("conda.condaPackages")}
                </label>
                <textarea
                  id="conda-pkgs"
                  rows={2}
                  placeholder="numpy pytorch"
                  value={condaPackages}
                  onChange={(e) => setCondaPackages(e.target.value)}
                  className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y"
                />
              </div>
              <div className="space-y-1.5">
                <label htmlFor="conda-pip-pkgs" className="block text-12 font-medium text-secondary">
                  {t("conda.pipPackages")}
                </label>
                <textarea
                  id="conda-pip-pkgs"
                  rows={2}
                  placeholder="gymnasium tqdm"
                  value={pipPackages}
                  onChange={(e) => setPipPackages(e.target.value)}
                  className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y"
                />
              </div>
            </div>

            <div className="space-y-2">
              <label className="inline-flex flex-wrap items-center gap-2 text-12 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={torchGpuEnabled}
                  onChange={(e) => setTorchGpuEnabled(e.target.checked)}
                />
                <span>{t("conda.torchGpuLabel")}</span>
                {detectedCuda && <Badge variant="info">CUDA {detectedCuda}</Badge>}
              </label>
              {torchGpuEnabled && (
                <div className="flex flex-wrap items-center gap-1.5 pl-5">
                  {TORCH_GPU_TAGS.map((tag) => (
                    <button
                      key={tag}
                      type="button"
                      onClick={() => setTorchCudaTag(tag)}
                      className={cn(
                        "rounded-md border px-2 py-0.5 text-11 font-code transition-colors",
                        torchCudaTag === tag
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
                  ))}
                </div>
              )}
            </div>

            {mode === "shared" && (
              <label className="inline-flex items-center gap-2 text-12 text-primary cursor-pointer">
                <input
                  type="checkbox"
                  checked={readOnly}
                  onChange={(e) => setReadOnly(e.target.checked)}
                />
                <span>{t("conda.setReadOnlyAfterCreate")}</span>
              </label>
            )}
          </>
        ) : (
          <div className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                {isSucceeded ? (
                  <CheckCircle2 className="h-4 w-4 text-success-primary shrink-0" aria-hidden="true" />
                ) : isDone ? (
                  <XCircle className="h-4 w-4 text-danger-primary shrink-0" aria-hidden="true" />
                ) : null}
                <span className="text-13 font-medium text-primary truncate">
                  {t(`conda.stage.${opState.stage}`, { defaultValue: opState.stage })}
                </span>
              </div>
              <Badge variant={isSucceeded ? "success" : isDone ? "danger" : "accent"}>
                {opState.progress_pct}%
              </Badge>
            </div>

            <div className="grid grid-cols-3 sm:grid-cols-6 gap-1.5">
              {CONDA_STAGES.map((st, idx) => (
                <div
                  key={st}
                  className={cn(
                    "rounded px-1.5 py-1 text-center text-10 font-medium truncate border",
                    idx < activeStepIdx || isSucceeded
                      ? "bg-success-subtle border-success-subtle text-success-primary"
                      : idx === activeStepIdx && !isDone
                        ? "bg-accent-subtle border-accent-primary/40 text-accent-primary"
                        : "bg-layer-1 border-subtle text-tertiary"
                  )}
                >
                  {t(`conda.stage.${st}`, { defaultValue: st })}
                </div>
              ))}
            </div>

            <div className="h-2 rounded-full bg-layer-2 overflow-hidden">
              <div
                className={cn(
                  "h-full rounded-full transition-all",
                  isSucceeded
                    ? "bg-success-primary"
                    : isDone
                      ? "bg-danger-primary"
                      : "bg-accent-primary"
                )}
                style={{ width: `${Math.max(2, Math.min(100, opState.progress_pct))}%` }}
              />
            </div>

            {opState.target_dir && (
              <div className="text-11 font-code text-tertiary truncate" title={opState.target_dir}>
                {opState.target_dir}
              </div>
            )}

            {opState.error && (
              <div role="alert" className="rounded-lg bg-danger-subtle px-3 py-2 text-12 text-danger-primary font-code break-words">
                {opState.error}
              </div>
            )}

            <div className="rounded-xl border border-subtle bg-surface-2 p-3 font-code text-11 min-h-[180px] max-h-[300px] overflow-auto whitespace-pre-wrap break-words text-primary">
              {logs || opState.message || "..."}
              <div ref={logEndRef} />
            </div>
          </div>
        )}

        {error && (
          <p role="alert" className="text-12 text-danger-primary">
            {error}
          </p>
        )}
      </div>
    </Modal>
  );
}
