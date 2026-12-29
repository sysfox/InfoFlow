import i18n, { normalizeLanguage, type SupportedLanguage } from "./index";

export function getActiveLocale(locale?: SupportedLanguage): SupportedLanguage {
  return locale ?? normalizeLanguage(i18n.language);
}

export function formatDate(value: string | null | undefined, locale?: SupportedLanguage): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleDateString(getActiveLocale(locale), {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
}

export function formatDateTime(value: string | null | undefined, locale?: SupportedLanguage): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString(getActiveLocale(locale), {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function formatDateShort(dateStr?: string | null, locale?: SupportedLanguage): string {
  if (!dateStr) return "";
  const loc = getActiveLocale(locale);
  const parts = dateStr.split("-");
  if (parts.length === 3) {
    const d = new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]));
    if (!Number.isNaN(d.getTime())) {
      return d.toLocaleDateString(loc, { month: "short", day: "numeric" });
    }
  }
  const parsed = new Date(dateStr);
  if (Number.isNaN(parsed.getTime())) return dateStr;
  return parsed.toLocaleDateString(loc, { month: "short", day: "numeric" });
}

export function formatDateRange(
  start?: string | null,
  end?: string | null,
  locale?: SupportedLanguage
): string {
  if (!start && !end) return i18n.t("common:time.noDates");
  const fmt = (raw: string) => formatDateShort(raw, locale) || raw;
  if (start && end) return `${fmt(start)} – ${fmt(end)}`;
  if (start) return i18n.t("common:time.fromDate", { date: fmt(start) });
  return i18n.t("common:time.untilDate", { date: fmt(end!) });
}

export function formatRelativeTime(iso?: string | null, locale?: SupportedLanguage): string {
  if (!iso) return "";
  const ts = new Date(iso).getTime();
  if (Number.isNaN(ts)) return "";
  const diffSec = Math.round((Date.now() - ts) / 1000);
  if (diffSec < 60) return i18n.t("common:time.justNowLower", { lng: getActiveLocale(locale) });
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) {
    return i18n.t("common:time.minutesAgo", {
      count: diffMin,
      lng: getActiveLocale(locale),
    });
  }
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 24) {
    return i18n.t("common:time.hoursAgo", {
      count: diffHr,
      lng: getActiveLocale(locale),
    });
  }
  const diffDay = Math.round(diffHr / 24);
  if (diffDay < 30) {
    return i18n.t("common:time.daysAgo", {
      count: diffDay,
      lng: getActiveLocale(locale),
    });
  }
  return new Date(iso).toLocaleDateString(getActiveLocale(locale), {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

export function compareLocaleStrings(a: string, b: string, locale?: SupportedLanguage): number {
  return a.localeCompare(b, getActiveLocale(locale));
}
