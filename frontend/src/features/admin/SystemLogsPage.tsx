import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  ChevronRight,
  Copy,
  Check,
  Download,
  Filter,
  RefreshCw,
  ScrollText,
  Search,
  ShieldAlert,
  X,
} from "lucide-react";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { ApiError } from "../../api/client";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  Input,
  Select,
  Skeleton,
  cn,
  type BadgeVariant,
} from "../../components/ui";
import { adminApi } from "./api";
import type {
  SystemLogEntry,
  SystemLogFilterParams,
  SystemLogLevel,
  SystemLogOutcome,
} from "./types";

const PAGE_SIZE = 30;

const LEVELS: readonly SystemLogLevel[] = ["debug", "info", "warn", "error", "security"];
const OUTCOMES: readonly SystemLogOutcome[] = ["success", "failure", "denied"];
const CATEGORIES = [
  "auth",
  "user",
  "workspace",
  "project",
  "node",
  "printer",
  "compute",
  "backup",
  "config",
  "release",
  "security",
  "report",
  "system",
] as const;

type TimeRangeKey = "1h" | "24h" | "7d" | "30d" | "all";

function levelVariant(level: string): BadgeVariant {
  switch (level) {
    case "error":
      return "danger";
    case "warn":
      return "warning";
    case "security":
      return "accent";
    case "debug":
      return "neutral";
    default:
      return "info";
  }
}

function outcomeVariant(outcome: string): BadgeVariant {
  switch (outcome) {
    case "failure":
      return "danger";
    case "denied":
      return "warning";
    default:
      return "success";
  }
}

function rangeToFromISO(range: TimeRangeKey): string | undefined {
  if (range === "all") return undefined;
  const now = Date.now();
  const ms =
    range === "1h"
      ? 3600_000
      : range === "24h"
        ? 24 * 3600_000
        : range === "7d"
          ? 7 * 24 * 3600_000
          : 30 * 24 * 3600_000;
  return new Date(now - ms).toISOString();
}

export function SystemLogsPage() {
  const { t } = useTranslation("admin");
  const { user } = useAuth();
  const isSystemAdmin = user?.is_system_admin === true;

  const [search, setSearch] = useState("");
  const [level, setLevel] = useState("");
  const [category, setCategory] = useState("");
  const [outcome, setOutcome] = useState("");
  const [range, setRange] = useState<TimeRangeKey>("24h");
  const [showAdvanced, setShowAdvanced] = useState(false);

  const [action, setAction] = useState("");
  const [actor, setActor] = useState("");
  const [target, setTarget] = useState("");
  const [ip, setIp] = useState("");
  const [requestId, setRequestId] = useState("");
  const [workspaceId, setWorkspaceId] = useState("");
  const [customFrom, setCustomFrom] = useState("");
  const [customTo, setCustomTo] = useState("");

  const [sortBy, setSortBy] = useState("created_at");
  const [sortOrder, setSortOrder] = useState<"asc" | "desc">("desc");
  const [page, setPage] = useState(0);
  const [selectedLog, setSelectedLog] = useState<SystemLogEntry | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [exportingFormat, setExportingFormat] = useState<"csv" | "json" | null>(null);
  const [exportError, setExportError] = useState("");

  const filters: SystemLogFilterParams = useMemo(() => {
    const fromVal = customFrom ? new Date(customFrom).toISOString() : rangeToFromISO(range);
    const toVal = customTo ? new Date(customTo).toISOString() : undefined;
    return {
      level: level || undefined,
      category: category || undefined,
      outcome: outcome || undefined,
      action: action.trim() || undefined,
      actor: actor.trim() || undefined,
      target: target.trim() || undefined,
      ip: ip.trim() || undefined,
      request_id: requestId.trim() || undefined,
      workspace_id: workspaceId.trim() || undefined,
      q: search.trim() || undefined,
      from: fromVal,
      to: toVal,
      sort: sortBy,
      order: sortOrder,
      limit: PAGE_SIZE,
      offset: page * PAGE_SIZE,
    };
  }, [
    level,
    category,
    outcome,
    action,
    actor,
    target,
    ip,
    requestId,
    workspaceId,
    search,
    range,
    customFrom,
    customTo,
    sortBy,
    sortOrder,
    page,
  ]);

  const logsQuery = useQuery({
    queryKey: ["admin-system-logs", filters],
    queryFn: () => adminApi.listLogs(filters),
    enabled: isSystemAdmin,
    placeholderData: (prev) => prev,
  });

  const summaryQuery = useQuery({
    queryKey: ["admin-system-logs-summary"],
    queryFn: () => adminApi.getLogSummary(24),
    enabled: isSystemAdmin,
    staleTime: 30_000,
  });

  if (!isSystemAdmin) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<ShieldAlert className="h-5 w-5" />}
          title={t("accessDeniedTitle")}
        />
      </div>
    );
  }

  const rows = logsQuery.data?.data ?? [];
  const total = logsQuery.data?.meta?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  const levelMap = new Map((summaryQuery.data?.by_level ?? []).map((it) => [it.key, it.count]));

  const hasFilters = Boolean(
    search ||
      level ||
      category ||
      outcome ||
      action ||
      actor ||
      target ||
      ip ||
      requestId ||
      workspaceId ||
      customFrom ||
      customTo ||
      range !== "24h"
  );

  const resetFilters = () => {
    setSearch("");
    setLevel("");
    setCategory("");
    setOutcome("");
    setRange("24h");
    setAction("");
    setActor("");
    setTarget("");
    setIp("");
    setRequestId("");
    setWorkspaceId("");
    setCustomFrom("");
    setCustomTo("");
    setPage(0);
  };

  const toggleSort = (col: string) => {
    setPage(0);
    if (sortBy === col) {
      setSortOrder((prev) => (prev === "desc" ? "asc" : "desc"));
    } else {
      setSortBy(col);
      setSortOrder("desc");
    }
  };

  const copyText = async (key: string, value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(null), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const SortIcon = ({ col }: { col: string }) => {
    if (sortBy !== col) return null;
    return sortOrder === "asc" ? (
      <ArrowUp className="h-3 w-3 inline ml-1" />
    ) : (
      <ArrowDown className="h-3 w-3 inline ml-1" />
    );
  };

  const handleExport = async (format: "csv" | "json") => {
    setExportError("");
    setExportingFormat(format);
    try {
      await adminApi.exportLogs(filters, format);
    } catch (err) {
      setExportError(err instanceof ApiError ? err.message : t("logs.exportError"));
    } finally {
      setExportingFormat(null);
    }
  };

  return (
    <div className="mx-auto w-full max-w-7xl px-4 py-6 sm:px-6 lg:px-8 space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <ScrollText className="h-5 w-5 text-accent-primary shrink-0" />
          <h1 className="text-20 font-semibold tracking-tight text-primary truncate">
            {t("logs.title")}
          </h1>
          <Badge variant="neutral" size="md">
            {logsQuery.isLoading ? "—" : total}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void handleExport("csv")}
            loading={exportingFormat === "csv"}
            disabled={exportingFormat !== null}
          >
            <Download className="h-3.5 w-3.5" />
            <span>{t("logs.exportCsv")}</span>
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void handleExport("json")}
            loading={exportingFormat === "json"}
            disabled={exportingFormat !== null}
          >
            <Download className="h-3.5 w-3.5" />
            <span>{t("logs.exportJson")}</span>
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              void logsQuery.refetch();
              void summaryQuery.refetch();
            }}
            loading={logsQuery.isFetching}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            <span>{t("common.refresh")}</span>
          </Button>
        </div>
      </div>

      {exportError && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-2.5 text-12 text-danger-primary">
          {exportError}
        </div>
      )}

      {/* Summary KPI strip */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <div className="rounded-xl border border-subtle bg-surface-1 px-4 py-3">
          <div className="text-12 text-tertiary">{t("logs.summary.total24h")}</div>
          <div className="mt-1 text-20 font-semibold text-primary tabular-nums">
            {summaryQuery.isLoading ? (
              <Skeleton className="h-6 w-12" />
            ) : (
              summaryQuery.data?.total ?? "—"
            )}
          </div>
        </div>
        <button
          type="button"
          onClick={() => {
            setLevel(level === "error" ? "" : "error");
            setPage(0);
          }}
          className={cn(
            "text-left rounded-xl border px-4 py-3 transition-colors",
            level === "error"
              ? "border-danger-subtle bg-danger-subtle/40"
              : "border-subtle bg-surface-1 hover:border-strong"
          )}
        >
          <div className="text-12 text-tertiary">{t("logs.summary.errors24h")}</div>
          <div className="mt-1 text-20 font-semibold text-danger-primary tabular-nums">
            {summaryQuery.isLoading ? (
              <Skeleton className="h-6 w-10" />
            ) : summaryQuery.data ? (
              levelMap.get("error") ?? 0
            ) : (
              "—"
            )}
          </div>
        </button>
        <button
          type="button"
          onClick={() => {
            setLevel(level === "warn" ? "" : "warn");
            setPage(0);
          }}
          className={cn(
            "text-left rounded-xl border px-4 py-3 transition-colors",
            level === "warn"
              ? "border-warning-subtle bg-warning-subtle/40"
              : "border-subtle bg-surface-1 hover:border-strong"
          )}
        >
          <div className="text-12 text-tertiary">{t("logs.summary.warnings24h")}</div>
          <div className="mt-1 text-20 font-semibold text-warning-primary tabular-nums">
            {summaryQuery.isLoading ? (
              <Skeleton className="h-6 w-10" />
            ) : summaryQuery.data ? (
              levelMap.get("warn") ?? 0
            ) : (
              "—"
            )}
          </div>
        </button>
        <button
          type="button"
          onClick={() => {
            setLevel(level === "security" ? "" : "security");
            setPage(0);
          }}
          className={cn(
            "text-left rounded-xl border px-4 py-3 transition-colors",
            level === "security"
              ? "border-accent-subtle bg-accent-subtle/50"
              : "border-subtle bg-surface-1 hover:border-strong"
          )}
        >
          <div className="text-12 text-tertiary">{t("logs.summary.security24h")}</div>
          <div className="mt-1 text-20 font-semibold text-accent-primary tabular-nums">
            {summaryQuery.isLoading ? (
              <Skeleton className="h-6 w-10" />
            ) : summaryQuery.data ? (
              levelMap.get("security") ?? 0
            ) : (
              "—"
            )}
          </div>
        </button>
      </div>

      {/* Filter toolbar */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-3 space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative flex-1 min-w-[220px]">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-tertiary" />
            <Input
              aria-label={t("logs.searchPlaceholder")}
              placeholder={t("logs.searchPlaceholder")}
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setPage(0);
              }}
              className="pl-8"
            />
          </div>

          <Select
            aria-label={t("logs.filters.level")}
            value={level}
            onChange={(e) => {
              setLevel(e.target.value);
              setPage(0);
            }}
          >
            <option value="">{t("logs.filters.level")}: {t("common.all")}</option>
            {LEVELS.map((lv) => (
              <option key={lv} value={lv}>
                {t(`logs.levels.${lv}`)}
              </option>
            ))}
          </Select>

          <Select
            aria-label={t("logs.filters.category")}
            value={category}
            onChange={(e) => {
              setCategory(e.target.value);
              setPage(0);
            }}
          >
            <option value="">{t("logs.filters.category")}: {t("common.all")}</option>
            {CATEGORIES.map((cat) => (
              <option key={cat} value={cat}>
                {t(`logs.categories.${cat}`)}
              </option>
            ))}
          </Select>

          <Select
            aria-label={t("logs.filters.outcome")}
            value={outcome}
            onChange={(e) => {
              setOutcome(e.target.value);
              setPage(0);
            }}
          >
            <option value="">{t("logs.filters.outcome")}: {t("common.all")}</option>
            {OUTCOMES.map((oc) => (
              <option key={oc} value={oc}>
                {t(`logs.outcomes.${oc}`)}
              </option>
            ))}
          </Select>

          <Select
            aria-label={t("logs.filters.timeRange")}
            value={range}
            onChange={(e) => {
              setRange(e.target.value as TimeRangeKey);
              setCustomFrom("");
              setCustomTo("");
              setPage(0);
            }}
          >
            <option value="1h">{t("logs.ranges.1h")}</option>
            <option value="24h">{t("logs.ranges.24h")}</option>
            <option value="7d">{t("logs.ranges.7d")}</option>
            <option value="30d">{t("logs.ranges.30d")}</option>
            <option value="all">{t("logs.ranges.all")}</option>
          </Select>

          <Button
            variant={showAdvanced ? "secondary" : "ghost"}
            size="sm"
            onClick={() => setShowAdvanced((v) => !v)}
          >
            <Filter className="h-3.5 w-3.5" />
            <span>{showAdvanced ? t("logs.hideFilters") : t("logs.moreFilters")}</span>
          </Button>

          {hasFilters && (
            <Button variant="ghost" size="sm" onClick={resetFilters}>
              <X className="h-3.5 w-3.5" />
              <span>{t("common.resetFilters")}</span>
            </Button>
          )}
        </div>

        {showAdvanced && (
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5 border-t border-subtle pt-3">
            <Input
              label={t("logs.filters.action")}
              value={action}
              placeholder="auth.login"
              onChange={(e) => {
                setAction(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.actor")}
              value={actor}
              placeholder="email / name"
              onChange={(e) => {
                setActor(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.target")}
              value={target}
              placeholder="node / project / id"
              onChange={(e) => {
                setTarget(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.ip")}
              value={ip}
              placeholder="10.0.0.1"
              onChange={(e) => {
                setIp(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.requestId")}
              value={requestId}
              placeholder="UUID"
              onChange={(e) => {
                setRequestId(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.workspaceId")}
              value={workspaceId}
              placeholder="UUID"
              onChange={(e) => {
                setWorkspaceId(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.from")}
              type="datetime-local"
              value={customFrom}
              onChange={(e) => {
                setCustomFrom(e.target.value);
                setPage(0);
              }}
            />
            <Input
              label={t("logs.filters.to")}
              type="datetime-local"
              value={customTo}
              onChange={(e) => {
                setCustomTo(e.target.value);
                setPage(0);
              }}
            />
          </div>
        )}
      </div>

      {/* Table */}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
        {logsQuery.isError ? (
          <div className="p-8">
            <EmptyState
              icon={<ShieldAlert className="h-5 w-5" />}
              title={t("logs.loadError")}
              description={logsQuery.error instanceof ApiError ? logsQuery.error.message : undefined}
            />
          </div>
        ) : logsQuery.isLoading ? (
          <div className="p-4 space-y-2.5">
            {Array.from({ length: 6 }).map((_, idx) => (
              <Skeleton key={idx} className="h-10 w-full" />
            ))}
          </div>
        ) : rows.length === 0 ? (
          <div className="p-8">
            <EmptyState
              icon={<ScrollText className="h-5 w-5" />}
              title={t("logs.emptyTitle")}
            />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-12 border-collapse">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/60 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-3.5 py-2.5 whitespace-nowrap">
                    <button type="button" onClick={() => toggleSort("created_at")} className="hover:text-primary">
                      {t("logs.table.time")}
                      <SortIcon col="created_at" />
                    </button>
                  </th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">
                    <button type="button" onClick={() => toggleSort("level")} className="hover:text-primary">
                      {t("logs.table.level")}
                      <SortIcon col="level" />
                    </button>
                  </th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">
                    <button type="button" onClick={() => toggleSort("category")} className="hover:text-primary">
                      {t("logs.table.category")}
                      <SortIcon col="category" />
                    </button>
                  </th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">
                    <button type="button" onClick={() => toggleSort("action")} className="hover:text-primary">
                      {t("logs.table.action")}
                      <SortIcon col="action" />
                    </button>
                  </th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">{t("logs.table.actor")}</th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">{t("logs.table.target")}</th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">
                    <button type="button" onClick={() => toggleSort("outcome")} className="hover:text-primary">
                      {t("logs.table.outcome")}
                      <SortIcon col="outcome" />
                    </button>
                  </th>
                  <th className="px-3.5 py-2.5 whitespace-nowrap">{t("logs.table.ip")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {rows.map((entry) => (
                  <tr
                    key={entry.id}
                    tabIndex={0}
                    onClick={() => setSelectedLog(entry)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        setSelectedLog(entry);
                      }
                    }}
                    className="cursor-pointer hover:bg-layer-transparent-hover focus-visible:bg-layer-transparent-hover outline-none transition-colors"
                  >
                    <td className="px-3.5 py-2.5 whitespace-nowrap font-code text-11 text-secondary">
                      {formatDateTime(entry.created_at)}
                    </td>
                    <td className="px-3.5 py-2.5 whitespace-nowrap">
                      <Badge variant={levelVariant(entry.level)} size="sm">
                        {t(`logs.levels.${entry.level}`, { defaultValue: entry.level })}
                      </Badge>
                    </td>
                    <td className="px-3.5 py-2.5 whitespace-nowrap text-secondary">
                      {t(`logs.categories.${entry.category}`, { defaultValue: entry.category })}
                    </td>
                    <td className="px-3.5 py-2.5 font-code text-12 text-primary max-w-[260px] truncate">
                      {entry.action}
                    </td>
                    <td className="px-3.5 py-2.5 text-secondary max-w-[180px] truncate">
                      {entry.actor_email || entry.actor_name || "—"}
                    </td>
                    <td className="px-3.5 py-2.5 text-secondary max-w-[180px] truncate">
                      {entry.target_label || entry.target_id || "—"}
                    </td>
                    <td className="px-3.5 py-2.5 whitespace-nowrap">
                      <Badge variant={outcomeVariant(entry.outcome)} size="sm">
                        {t(`logs.outcomes.${entry.outcome}`, { defaultValue: entry.outcome })}
                      </Badge>
                    </td>
                    <td className="px-3.5 py-2.5 whitespace-nowrap font-code text-11 text-tertiary">
                      {entry.ip_address || "—"}
                      {entry.http_status ? ` · ${entry.http_status}` : ""}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        {/* Pagination */}
        {total > 0 && (
          <div className="flex items-center justify-between gap-3 border-t border-subtle px-4 py-2.5 text-12 text-secondary">
            <span>{t("common.pageOf", { page: page + 1, total: totalPages })}</span>
            <div className="flex items-center gap-1.5">
              <Button
                variant="secondary"
                size="sm"
                disabled={page === 0}
                onClick={() => setPage((p) => Math.max(0, p - 1))}
              >
                <ChevronLeft className="h-3.5 w-3.5" />
                <span>{t("common.previous")}</span>
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={(page + 1) * PAGE_SIZE >= total}
                onClick={() => setPage((p) => p + 1)}
              >
                <span>{t("common.next")}</span>
                <ChevronRight className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        )}
      </div>

      {/* Expandable detail drawer */}
      <Drawer
        open={Boolean(selectedLog)}
        onClose={() => setSelectedLog(null)}
        size="lg"
        title={t("logs.detail.title")}
        description={selectedLog?.action}
      >
        {selectedLog && (
          <div className="p-5 space-y-5">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={levelVariant(selectedLog.level)} size="md">
                {t(`logs.levels.${selectedLog.level}`, { defaultValue: selectedLog.level })}
              </Badge>
              <Badge variant={outcomeVariant(selectedLog.outcome)} size="md">
                {t(`logs.outcomes.${selectedLog.outcome}`, { defaultValue: selectedLog.outcome })}
              </Badge>
              <Badge variant="neutral" size="md">
                {t(`logs.categories.${selectedLog.category}`, { defaultValue: selectedLog.category })}
              </Badge>
            </div>

            <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-12">
              <DetailRow label={t("logs.detail.timestamp")} value={formatDateTime(selectedLog.created_at)} mono />
              <DetailRow label={t("logs.detail.message")} value={selectedLog.message || "—"} />
              <DetailRow
                label={t("logs.detail.actor")}
                value={
                  [selectedLog.actor_name, selectedLog.actor_email].filter(Boolean).join(" · ") ||
                  selectedLog.actor_user_id ||
                  "—"
                }
              />
              <DetailRow
                label={t("logs.detail.target")}
                value={
                  [selectedLog.target_type, selectedLog.target_label, selectedLog.target_id]
                    .filter(Boolean)
                    .join(" / ") || "—"
                }
                mono
              />
              <DetailRow label={t("logs.detail.workspace")} value={selectedLog.workspace_id || "—"} mono />
              <DetailRow label={t("logs.detail.ip")} value={selectedLog.ip_address || "—"} mono />
              <DetailRow
                label={t("logs.detail.http")}
                value={
                  selectedLog.http_method || selectedLog.http_path || selectedLog.http_status
                    ? `${selectedLog.http_method ?? ""} ${selectedLog.http_path ?? ""} ${selectedLog.http_status ?? ""}`.trim()
                    : "—"
                }
                mono
              />
              <div className="rounded-lg border border-subtle bg-layer-1/50 px-3 py-2">
                <dt className="text-11 text-tertiary flex items-center justify-between">
                  <span>{t("logs.detail.requestId")}</span>
                  {selectedLog.request_id && (
                    <button
                      type="button"
                      onClick={() => void copyText("req", selectedLog.request_id ?? "")}
                      className="inline-flex items-center gap-1 text-11 text-accent-primary hover:underline"
                    >
                      {copiedKey === "req" ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
                    </button>
                  )}
                </dt>
                <dd className="mt-1 font-code text-12 text-primary break-all">
                  {selectedLog.request_id || "—"}
                </dd>
              </div>
              {selectedLog.user_agent && (
                <div className="sm:col-span-2 rounded-lg border border-subtle bg-layer-1/50 px-3 py-2">
                  <dt className="text-11 text-tertiary">{t("logs.detail.userAgent")}</dt>
                  <dd className="mt-1 font-code text-11 text-secondary break-all">
                    {selectedLog.user_agent}
                  </dd>
                </div>
              )}
            </dl>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="text-12 font-medium text-primary">{t("logs.detail.payload")}</span>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() =>
                    void copyText("json", JSON.stringify(selectedLog, null, 2))
                  }
                >
                  {copiedKey === "json" ? (
                    <Check className="h-3.5 w-3.5 text-success-primary" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" />
                  )}
                  <span>{copiedKey === "json" ? t("common.copied") : t("logs.detail.copyJson")}</span>
                </Button>
              </div>
              <pre className="max-h-96 overflow-auto rounded-lg border border-subtle bg-layer-1 p-3 font-code text-11 text-primary leading-relaxed">
                {JSON.stringify(selectedLog.details ?? {}, null, 2)}
              </pre>
            </div>
          </div>
        )}
      </Drawer>
    </div>
  );
}

function DetailRow({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="rounded-lg border border-subtle bg-layer-1/50 px-3 py-2">
      <dt className="text-11 text-tertiary">{label}</dt>
      <dd className={cn("mt-1 text-12 text-primary break-all", mono && "font-code")}>
        {value}
      </dd>
    </div>
  );
}
