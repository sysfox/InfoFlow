import type { NodeMetricPoint, NodeUpdateStatus, TelemetrySnapshot } from "../../types/api";

export interface SharedDataDirDTO {
  alias: string;
  path?: string;
}

export interface ComputeGPUMetric {
  index: number;
  name: string;
  util_percent: number;
  mem_used_mb: number;
  mem_total_mb: number;
  mem_percent: number;
  temp_c: number;
  power_w: number;
}

export type ComputeEnvKind = "matlab" | "python" | "conda" | "mamba" | "uv" | "venv" | string;

export interface ComputeEnvPreset {
  id: string;
  kind: ComputeEnvKind;
  name: string;
  version?: string;
  path?: string;
  read_only?: boolean;
  is_default?: boolean;
  managed?: boolean;
}

export interface ComputeSlicerInfo {
  available: boolean;
  engine?: string;
  version?: string;
  path?: string;
}

export interface ComputeCapabilities {
  gpus?: ComputeGPUMetric[];
  envs?: ComputeEnvPreset[];
  os_family?: string;
  has_desktop?: boolean;
  disk_free_bytes?: number;
  agent_platform?: string;
  slicer?: ComputeSlicerInfo;
  conda_available?: boolean;
  conda_bin?: string;
  cuda_version?: string;
  s3_transfer?: boolean;
}

export interface ComputeConfig {
  global_max_concurrency?: number;
  gc_retention_days?: number;
  gc_disk_high_watermark_pct?: number;
  data_root?: string;
  paused?: boolean;
  default_timeout_sec?: number;
  max_bundle_mb?: number;
  allow_slicer?: boolean;
  orca_slicer_bin?: string;
  allow_remote_env_manage?: boolean;
  env_read_only_overrides?: Record<string, boolean>;
}

export interface ComputeTelemetrySnapshot extends TelemetrySnapshot {
  gpus?: ComputeGPUMetric[];
}

export interface ComputeMetricPoint extends NodeMetricPoint {
  gpu_percent?: number;
  gpu_mem_percent?: number;
}

export interface WorkspaceBindingDTO {
  id: string;
  node_id: string;
  workspace_id: string;
  workspace_name?: string;
  workspace_slug?: string;
  node_name?: string;
  display_name: string;
  enabled: boolean;
  allow_mcp: boolean;
  allow_mcp_submit: boolean;
  allow_slicer?: boolean;
  allow_task_conda_env?: boolean;
  allow_shared_conda_env?: boolean;
  max_concurrency: number;
  storage_quota_gb: number;
  isolate_storage: boolean;
  isolate_python: boolean;
  shared_data_dirs: SharedDataDirDTO[];
  created_by?: string | null;
  created_at: string;
  updated_at: string;
}

export interface ComputeNodeMemberDTO {
  id: string;
  workspace_id: string;
  node_id: string;
  user_id: string;
  user_name?: string;
  user_email?: string;
  avatar_color?: string;
  avatar_url?: string;
  granted_by?: string | null;
  created_at: string;
}

export interface ComputeNodeDTO {
  id: string;
  workspace_id: string;
  name: string;
  display_name: string;
  node_kind: string;
  status: string;
  connected: boolean;
  hostname: string;
  os_name: string;
  os_version: string;
  arch: string;
  platform: string;
  cpu_model: string;
  cpu_cores: number;
  mem_total_bytes: number;
  disk_total_bytes: number;
  agent_version: string;
  auto_update?: boolean;
  available_version?: string;
  update_status?: NodeUpdateStatus | null;
  is_system_admin?: boolean;
  compute_config?: ComputeConfig | null;
  compute_capabilities?: ComputeCapabilities | null;
  latest_metrics?: ComputeTelemetrySnapshot | null;
  last_seen_at?: string | null;
  binding: WorkspaceBindingDTO;
  running_jobs: number;
  queued_jobs: number;
  is_admin: boolean;
  can_submit: boolean;
}

export type ComputeJobStatus =
  | "queued"
  | "preparing"
  | "running"
  | "cancelling"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "timeout";

export type ComputeJobSource = "web" | "mcp" | "api";

export interface ForeignQueueEntry {
  is_external: true;
  status: ComputeJobStatus | string;
  queue_position: number;
  started_at: string | null;
}

export interface LocalQueueEntry {
  is_external: false;
  id: string;
  workspace_id: string;
  node_id: string;
  submitted_by?: string | null;
  submitter_name: string;
  source: ComputeJobSource | string;
  name: string;
  command: string;
  env_preset: string;
  auto_install_requirements: boolean;
  extra_env: Record<string, string>;
  bundle_id?: string | null;
  working_subdir: string;
  output_subdir: string;
  task_dir?: string;
  conda_env_mode?: "existing" | "per_task" | string;
  conda_python_version?: string;
  conda_packages?: string[];
  conda_pip_packages?: string[];
  conda_torch_gpu?: string;
  status: ComputeJobStatus | string;
  priority: number;
  timeout_sec: number;
  queue_position: number;
  queued_at: string;
  started_at: string | null;
  created_at: string;
  is_mine: boolean;
}

export type QueueEntry = ForeignQueueEntry | LocalQueueEntry;

export interface BundleDTO {
  id: string;
  workspace_id: string;
  node_id: string | null;
  uploaded_by?: string | null;
  filename: string;
  size_bytes: number;
  sha256: string;
  storage_backend?: "local" | "s3" | string;
  storage_key?: string;
  storage_bucket?: string;
  upload_status?: "pending" | "ready" | "failed" | string;
  storage_mode: "node_cached" | "s3_stored" | "purged" | string;
  expires_at?: string | null;
  created_at: string;
}

export interface WorkspaceBundlesResponse {
  bundles: BundleDTO[];
  s3_enabled: boolean;
}

export interface InitBundleRequest {
  filename: string;
  size_bytes: number;
  sha256: string;
  content_type?: string;
}

export interface InitBundlePart {
  part_number: number;
  upload_url: string;
}

export interface InitBundleResponse {
  bundle: BundleDTO;
  mode: "single" | "multipart";
  content_type?: string;
  upload_url?: string;
  upload_id?: string;
  part_size?: number;
  parts?: InitBundlePart[];
  expires_at: string;
}

export interface CompleteBundlePart {
  part_number: number;
  etag: string;
}

export interface CompleteBundleRequest {
  upload_id?: string;
  parts?: CompleteBundlePart[];
}

export type ArtifactArchiveStatus =
  | "none"
  | "pending"
  | "uploading"
  | "archived"
  | "skipped_limit"
  | "failed";

export interface JobDTO {
  id: string;
  workspace_id: string;
  node_id: string | null;
  node_name?: string;
  node_name_snapshot?: string;
  submitted_by?: string | null;
  submitter_name?: string;
  source: ComputeJobSource | string;
  name: string;
  command: string;
  env_preset: string;
  auto_install_requirements: boolean;
  extra_env: Record<string, string>;
  bundle_id?: string | null;
  working_subdir: string;
  output_subdir: string;
  task_dir?: string;
  conda_env_mode?: "existing" | "per_task" | string;
  conda_python_version?: string;
  conda_packages?: string[];
  conda_pip_packages?: string[];
  conda_torch_gpu?: string;
  status: ComputeJobStatus | string;
  priority: number;
  timeout_sec: number;
  exit_code?: number | null;
  error_message: string;
  log_tail: string;
  artifacts_purged: boolean;
  artifacts_summary: Record<string, unknown>;
  artifacts_storage_backend?: "node" | "s3" | string;
  artifacts_storage_bucket?: string;
  artifacts_storage_prefix?: string;
  artifacts_archive_status?: ArtifactArchiveStatus | string;
  artifacts_archive_error?: string;
  artifacts_archived_at?: string | null;
  artifacts_expires_at?: string | null;
  gpu_peak_util?: number | null;
  gpu_peak_mem_mb?: number | null;
  queued_at: string;
  started_at?: string | null;
  finished_at?: string | null;
  created_at: string;
  updated_at: string;
  is_mine: boolean;
}

export interface SubmitJobRequest {
  node_id?: string;
  name: string;
  command: string;
  env_preset?: string;
  auto_install_requirements?: boolean;
  extra_env?: Record<string, string>;
  bundle_id?: string;
  working_subdir?: string;
  output_subdir?: string;
  conda_env_mode?: "existing" | "per_task";
  conda_python_version?: string;
  conda_packages?: string[];
  conda_pip_packages?: string[];
  conda_torch_gpu?: string;
  priority?: number;
  timeout_sec?: number;
}

export interface UpdateWorkspaceBindingRequest {
  display_name?: string;
  enabled?: boolean;
  allow_mcp?: boolean;
  allow_mcp_submit?: boolean;
  allow_slicer?: boolean;
  allow_task_conda_env?: boolean;
  allow_shared_conda_env?: boolean;
  max_concurrency?: number;
  storage_quota_gb?: number;
  isolate_storage?: boolean;
  isolate_python?: boolean;
}

export interface LogChunk {
  job_id: string;
  stream: "stdout" | "stderr" | "system" | string;
  data: string;
  offset?: number;
  ts?: string;
  stage?: string;
  progress_pct?: number;
  eof?: boolean;
  overflow?: boolean;
}

export interface EnvOpState {
  operation_id: string;
  workspace_id: string;
  node_id: string;
  created_by: string;
  mode: "shared" | "task" | string;
  name: string;
  python_version: string;
  target_dir: string;
  stage: string;
  progress_pct: number;
  message?: string;
  error?: string;
  env_preset?: ComputeEnvPreset | null;
  done: boolean;
  updated_at: string;
}

export interface EnvOpProgressEvent {
  seq?: number;
  operation_id: string;
  stage: string;
  progress_pct: number;
  message?: string;
  log_chunk?: string;
  target_dir?: string;
  env_preset?: ComputeEnvPreset | null;
  error?: string;
  done: boolean;
  ts: string;
}

export interface CreateCondaEnvRequest {
  mode: "shared" | "task";
  name: string;
  python_version?: string;
  conda_packages?: string[];
  pip_packages?: string[];
  torch_gpu?: string;
  read_only?: boolean;
}

export interface InstalledPackageDTO {
  name: string;
  version: string;
}

export interface EnvPackagesDTO {
  env_id: string;
  env_name: string;
  python_version?: string | null;
  torch_cuda?: string | null;
  cuda_available?: boolean | null;
  host_cuda_version?: string | null;
  packages: InstalledPackageDTO[];
  truncated?: boolean;
  requirements_text?: string | null;
  requirements_source?: string | null;
}

export interface JobLogsDTO {
  job_id: string;
  status: string;
  stream: string;
  logs: string;
  truncated: boolean;
  source: string;
}

export interface ArtifactEntryDTO {
  name: string;
  path: string;
  size_bytes: number;
  is_dir: boolean;
  mod_time?: string | null;
  mime_type?: string;
}

export interface ArtifactListDTO {
  job_id: string;
  path: string;
  entries: ArtifactEntryDTO[];
}

export type WindowsShell = "powershell" | "cmd";

export const MIN_JOB_TIMEOUT_SEC = 60;
export const MAX_JOB_TIMEOUT_SEC = 604800; // 7 days
export const DEFAULT_JOB_TIMEOUT_SEC = 86400; // 24 hours

export const TEXT_PREVIEW_EXTS = new Set([
  ".txt",
  ".log",
  ".csv",
  ".json",
  ".md",
  ".yaml",
  ".yml",
  ".toml",
]);

export const IMAGE_PREVIEW_EXTS = new Set([".png", ".jpg", ".jpeg", ".webp"]);

export const RESERVED_ENV_KEYS = new Set([
  "PATH",
  "LD_PRELOAD",
  "LD_LIBRARY_PATH",
  "LD_AUDIT",
  "DYLD_INSERT_LIBRARIES",
  "BASH_ENV",
  "ENV",
  "PROMPT_COMMAND",
  "IFS",
  "COMSPEC",
  "PATHEXT",
]);

export function isReservedEnvKey(key: string): boolean {
  const upper = key.trim().toUpperCase();
  return upper.startsWith("INFOFLOW_") || RESERVED_ENV_KEYS.has(upper);
}

export function isTerminalJobStatus(status?: string | null): boolean {
  return (
    status === "succeeded" ||
    status === "failed" ||
    status === "cancelled" ||
    status === "timeout"
  );
}

export function isActiveJobStatus(status?: string | null): boolean {
  return status === "preparing" || status === "running" || status === "cancelling";
}

export function isWindowsComputeNode(node?: ComputeNodeDTO | null): boolean {
  if (!node) return false;
  const osFamily = (node.compute_capabilities?.os_family ?? "").toLowerCase();
  const osName = (node.os_name ?? "").toLowerCase();
  const platform = (node.platform ?? "").toLowerCase();
  return osFamily === "windows" || osName.includes("win") || platform.includes("win");
}

export function isReadOnlyHostCondaPreset(preset?: ComputeEnvPreset | null): boolean {
  if (!preset) return false;
  const kind = preset.kind.toLowerCase();
  if (kind === "conda" || kind === "mamba" || kind === "micromamba") {
    return preset.read_only !== false;
  }
  return Boolean(preset.read_only);
}

export function isReadOnlyPreset(preset?: ComputeEnvPreset | null): boolean {
  if (!preset) return false;
  if (preset.read_only) return true;
  const kind = preset.kind.toLowerCase();
  return kind === "matlab";
}

export function isIsolatedVenvPreset(preset?: ComputeEnvPreset | null): boolean {
  if (!preset) return false;
  return preset.kind.toLowerCase() === "venv" && !preset.read_only;
}

export function isToggleableEnvPreset(preset?: ComputeEnvPreset | null): boolean {
  if (!preset) return false;
  const kind = preset.kind.toLowerCase();
  return (
    kind === "conda" ||
    kind === "mamba" ||
    kind === "micromamba" ||
    kind === "python" ||
    kind === "venv"
  );
}

export function canAutoInstallRequirements(preset?: ComputeEnvPreset | null): boolean {
  if (!preset) return false;
  if (preset.read_only) return false;
  const kind = preset.kind.toLowerCase();
  return (
    kind === "venv" ||
    kind === "conda" ||
    kind === "mamba" ||
    kind === "micromamba" ||
    kind === "python"
  );
}

export function sanitizeTaskDirName(raw: string): string {
  const cleaned = raw
    .trim()
    .replace(/[\x00-\x1f\x7f]/g, "")
    .replace(/[^\p{L}\p{N}_]+/gu, "-")
    .replace(/^-+|-+$|^\.+|\.+$/g, "");
  if (!cleaned) return "task";
  const chars = Array.from(cleaned);
  return chars.length > 48
    ? chars.slice(0, 48).join("").replace(/[-.]+$/, "") || "task"
    : cleaned;
}

export function previewTaskDir(dataRoot: string | undefined, jobName: string): string {
  const root = (dataRoot || "/root").replace(/[\\/]+$/, "");
  const sep = root.includes("\\") ? "\\" : "/";
  const date = new Date().toISOString().slice(0, 10);
  const slug = sanitizeTaskDirName(jobName);
  return `${root}${sep}task${sep}${date}${sep}${slug}-<uuid>`;
}

export function getFileExtension(name: string): string {
  const idx = name.lastIndexOf(".");
  if (idx < 0 || idx === name.length - 1) return "";
  return name.slice(idx).toLowerCase();
}

export function classifyArtifactPreview(filename: string): "text" | "image" | "none" {
  const ext = getFileExtension(filename);
  if (TEXT_PREVIEW_EXTS.has(ext)) return "text";
  if (IMAGE_PREVIEW_EXTS.has(ext)) return "image";
  return "none";
}

export function wrapWindowsCommand(command: string, shell: WindowsShell): string {
  const trimmed = command.trim();
  if (shell !== "cmd" || !trimmed) return trimmed;
  if (/^cmd(\.exe)?\s+\/c\b/i.test(trimmed)) return trimmed;
  return `cmd.exe /C '${trimmed.replace(/'/g, "''")}'`;
}

export function formatDurationSec(sec: number | undefined | null): string {
  if (!sec || sec <= 0) return "0s";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  const parts: string[] = [];
  if (d > 0) parts.push(`${d}d`);
  if (h > 0) parts.push(`${h}h`);
  if (m > 0 && d === 0) parts.push(`${m}m`);
  if (s > 0 && d === 0 && h === 0) parts.push(`${s}s`);
  return parts.join(" ") || "0s";
}

export const TORCH_GPU_TAGS = ["auto", "cu128", "cu126", "cu124", "cu121", "cu118"] as const;

export function resolveAutoTorchCudaTag(cudaVersion?: string): string | null {
  if (!cudaVersion) return null;
  const parts = cudaVersion.trim().split(".");
  if (parts.length < 2) return null;
  const major = Number(parts[0]);
  const minor = Number(parts[1]);
  if (!Number.isFinite(major) || !Number.isFinite(minor)) return null;
  const score = major * 100 + minor;
  if (score >= 1208) return "cu128";
  if (score >= 1206) return "cu126";
  if (score >= 1204) return "cu124";
  if (score >= 1201) return "cu121";
  if (score >= 1108) return "cu118";
  return null;
}

export function jobStatusBadgeVariant(
  status: string
): "neutral" | "accent" | "success" | "warning" | "danger" | "info" {
  switch (status) {
    case "running":
      return "accent";
    case "preparing":
    case "queued":
      return "info";
    case "cancelling":
      return "warning";
    case "succeeded":
      return "success";
    case "failed":
    case "timeout":
      return "danger";
    case "cancelled":
    default:
      return "neutral";
  }
}

export function archiveStatusBadgeVariant(
  status?: string | null
): "neutral" | "accent" | "success" | "warning" | "danger" | "info" {
  switch (status) {
    case "archived":
      return "success";
    case "pending":
    case "uploading":
      return "info";
    case "skipped_limit":
      return "warning";
    case "failed":
      return "danger";
    default:
      return "neutral";
  }
}

export type BundleBadgeLabelKey =
  | "submit.bundleBadgeCos"
  | "submit.bundleBadgeNodeCached"
  | "submit.bundleBadgePending"
  | "submit.bundleBadgeFailed";

export function bundleStorageBadge(
  bundle: Pick<BundleDTO, "storage_mode" | "upload_status">
): {
  variant: "neutral" | "accent" | "success" | "warning" | "danger" | "info";
  labelKey: BundleBadgeLabelKey;
} {
  if (bundle.upload_status === "pending") {
    return { variant: "info", labelKey: "submit.bundleBadgePending" };
  }
  if (bundle.upload_status === "failed") {
    return { variant: "danger", labelKey: "submit.bundleBadgeFailed" };
  }
  if (bundle.storage_mode === "s3_stored") {
    return { variant: "accent", labelKey: "submit.bundleBadgeCos" };
  }
  return { variant: "neutral", labelKey: "submit.bundleBadgeNodeCached" };
}

export function getJobNodeLabel(
  job: { node_name?: string; node_name_snapshot?: string; node_id: string | null },
  fallbackNode?: { display_name?: string; name?: string } | null
): string {
  return (
    job.node_name ||
    job.node_name_snapshot ||
    fallbackNode?.display_name ||
    fallbackNode?.name ||
    (job.node_id ? job.node_id.slice(0, 8) : "-")
  );
}
