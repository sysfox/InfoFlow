import i18n from "../../i18n";
import { buildApiUrl, getApiBaseUrl } from "../../api/client";
import { isSafeHttpUrl, isSafeRelativePath } from "../../lib/safeUrl";
import { getActiveLocale } from "../../i18n/format";
import type { NodeRelease, NodeUpdateStatus } from "../../types/api";

const ACTIVE_UPDATE_STAGES = new Set([
  "dispatched",
  "downloading",
  "verifying",
  "smoke_test",
  "replacing",
  "restarting",
]);

export function isUpdateInProgress(status?: NodeUpdateStatus | null): boolean {
  return Boolean(status && ACTIVE_UPDATE_STAGES.has(status.stage));
}

export function formatVersion(v?: string | null): string {
  const trimmed = (v ?? "").trim();
  if (!trimmed) return "v?";
  return trimmed.startsWith("v") || trimmed.startsWith("V") ? `v${trimmed.slice(1)}` : `v${trimmed}`;
}

export function normalizeReleaseArch(arch?: string | null): string {
  const a = (arch ?? "").trim().toLowerCase();
  if (a === "x86_64" || a === "amd64") return "amd64";
  if (a === "aarch64" || a === "arm64") return "arm64";
  return a;
}

export function normalizeReleaseOs(
  kind?: string | null,
  platform?: string | null,
  osName?: string | null
): "windows" | "linux" {
  const k = (kind ?? "").trim().toLowerCase();
  if (k !== "compute") return "linux";
  for (const raw of [platform, osName]) {
    const v = (raw ?? "").trim().toLowerCase();
    if (!v || v.includes("darwin")) continue;
    if (v.includes("windows") || v.includes("win32") || v === "win") return "windows";
  }
  return "linux";
}

export function isReleaseCompatibleWithNode(
  release: Pick<NodeRelease, "agent_kind" | "os" | "arch">,
  node: { node_kind?: string | null; platform?: string | null; os_name?: string | null; arch?: string | null }
): boolean {
  const relKind = release.agent_kind === "compute" ? "compute" : "gateway";
  const nodeKind = node.node_kind === "compute" ? "compute" : "gateway";
  if (relKind !== nodeKind) return false;
  const relOs = release.os.trim().toLowerCase();
  const nodeOs = normalizeReleaseOs(nodeKind, node.platform, node.os_name);
  if (relOs !== nodeOs) return false;
  return normalizeReleaseArch(release.arch) === normalizeReleaseArch(node.arch);
}

export function formatBytes(bytes: number | undefined | null): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

export function formatSpeed(bytesPerSec: number | undefined | null): string {
  return `${formatBytes(bytesPerSec)}/s`;
}

export function formatUptime(sec: number | undefined | null): string {
  if (!sec || sec <= 0) return "-";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const lng = getActiveLocale();
  if (d > 0) return i18n.t("common:time.uptimeDaysHours", { days: d, hours: h, lng });
  if (h > 0) return i18n.t("common:time.uptimeHoursMinutes", { hours: h, minutes: m, lng });
  return i18n.t("common:time.uptimeMinutes", { minutes: m, lng });
}

export function formatTimeAgo(iso: string | null | undefined): string {
  const lng = getActiveLocale();
  if (!iso) return i18n.t("common:time.never", { lng });
  const diff = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (diff < 5) return i18n.t("common:time.justNow", { lng });
  if (diff < 60) return i18n.t("common:time.secondsAgo", { count: diff, lng });
  if (diff < 3600) return i18n.t("common:time.minutesAgo", { count: Math.floor(diff / 60), lng });
  if (diff < 86400) return i18n.t("common:time.hoursAgo", { count: Math.floor(diff / 3600), lng });
  return i18n.t("common:time.daysAgo", { count: Math.floor(diff / 86400), lng });
}

export function usageBarColor(pct: number): string {
  if (pct >= 85) return "bg-danger-primary";
  if (pct >= 65) return "bg-warning-primary";
  return "bg-accent-primary";
}

export function copyText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text);
  }
  const ta = document.createElement("textarea");
  ta.value = text;
  document.body.appendChild(ta);
  ta.select();
  document.execCommand("copy");
  document.body.removeChild(ta);
  return Promise.resolve();
}

export function resolveReleaseDownloadUrl(res: {
  download_url: string;
  download_path?: string;
}): string {
  if (isSafeRelativePath(res.download_path)) {
    return buildApiUrl(res.download_path!);
  }
  try {
    const baseOrigin = typeof window !== "undefined" ? window.location.origin : "http://localhost";
    const parsed = new URL(res.download_url, baseOrigin);
    if (parsed.pathname.startsWith("/api/v1/agent/releases/")) {
      return buildApiUrl(`${parsed.pathname}${parsed.search}`);
    }
  } catch {
    // fall through to raw download_url
  }
  return isSafeHttpUrl(res.download_url) ? res.download_url : "";
}

export function triggerSignedDownload(url: string): void {
  if (!isSafeHttpUrl(url) && !isSafeRelativePath(url)) return;
  const link = document.createElement("a");
  link.href = url;
  link.rel = "noopener";
  link.style.display = "none";
  document.body.appendChild(link);
  link.click();
  link.remove();
}

export function pickLatestComputeReleases(releases: NodeRelease[]): {
  windowsAmd64: NodeRelease | null;
  linuxAmd64: NodeRelease | null;
  linuxArm64: NodeRelease | null;
} {
  const pick = (os: "windows" | "linux", arch: "amd64" | "arm64"): NodeRelease | null => {
    const matches = releases.filter((r) => {
      const kind = r.agent_kind === "compute" ? "compute" : "gateway";
      return (
        kind === "compute" &&
        r.os.trim().toLowerCase() === os &&
        normalizeReleaseArch(r.arch) === arch
      );
    });
    if (matches.length === 0) return null;
    const latest = matches.find((r) => r.is_latest);
    if (latest) return latest;
    return [...matches].sort(
      (a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime()
    )[0];
  };
  return {
    windowsAmd64: pick("windows", "amd64"),
    linuxAmd64: pick("linux", "amd64"),
    linuxArm64: pick("linux", "arm64"),
  };
}

export type UninstallPlatform = "compute-windows" | "compute-linux" | "gateway-linux";

export interface NodeUninstallCommands {
  computeWindowsScript: string;
  computeWindowsPurge: string;
  computeLinuxUser: string;
  computeLinuxRoot: string;
  gatewayLinux: string;
}

export function getAgentMasterOrigin(): string {
  const base =
    getApiBaseUrl() || (typeof window !== "undefined" ? window.location.origin : "");
  return base.trim().replace(/\/+$/, "");
}

export function buildNodeUninstallCommands(origin: string): NodeUninstallCommands {
  const base = origin.trim().replace(/\/+$/, "") || "https://<master>";
  return {
    computeWindowsScript: `$s = irm ${base}/api/v1/agent/install-compute.ps1; & ([scriptblock]::Create($s)) -Uninstall`,
    computeWindowsPurge: `Get-Process infoflow-compute-agent -EA 0 | Stop-Process -Force; Remove-ItemProperty 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Run' -Name 'InfoFlowComputeAgent' -EA 0; Remove-Item -Recurse -Force -EA 0 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\InfoFlowComputeAgent'; Remove-Item -Recurse -Force -EA 0 (Join-Path $env:LOCALAPPDATA 'InfoFlow\\ComputeAgent'), (Join-Path $env:LOCALAPPDATA 'InfoFlowCompute')`,
    computeLinuxUser: `curl -fsSL ${base}/api/v1/agent/install-compute.sh | bash -s -- --uninstall`,
    computeLinuxRoot: `curl -fsSL ${base}/api/v1/agent/install-compute.sh | sudo bash -s -- --uninstall`,
    gatewayLinux: `curl -fsSL ${base}/api/v1/agent/install.sh | sudo bash -s -- --uninstall`,
  };
}
