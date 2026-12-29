import i18n from "../../i18n";
import { getActiveLocale } from "../../i18n/format";
import type { NodeUpdateStatus } from "../../types/api";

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
