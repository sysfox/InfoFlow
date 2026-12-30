import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Clock, Plus, Trash2 } from "lucide-react";
import { Badge, Button, EmptyState, Input, Spinner } from "../../components/ui";
import {
  createTimeLog,
  deleteTimeLog,
  fetchIssueTimeLogs,
  formatMinutes,
  plannerKeys,
  usePlannerT,
} from "./api";

export interface IssueTimeLogsPanelProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  canWrite?: boolean;
}

export function IssueTimeLogsPanel({
  workspaceId,
  projectId,
  issueId,
  canWrite = true,
}: IssueTimeLogsPanelProps) {
  const t = usePlannerT();
  const qc = useQueryClient();
  const [minutes, setMinutes] = useState("30");
  const [loggedDate, setLoggedDate] = useState(() => new Date().toISOString().slice(0, 10));
  const [note, setNote] = useState("");
  const [billable, setBillable] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const queryKey = plannerKeys.timeLogs(workspaceId, projectId, issueId);
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey,
    queryFn: () => fetchIssueTimeLogs(workspaceId, projectId, issueId),
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  const addMut = useMutation({
    mutationFn: () =>
      createTimeLog(workspaceId, projectId, issueId, {
        duration_minutes: Math.max(1, Math.round(Number(minutes) || 0)),
        logged_date: loggedDate,
        note: note.trim(),
        is_billable: billable,
      }),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: plannerKeys.timeSummary(workspaceId, projectId) });
      setNote("");
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (logId: string) => deleteTimeLog(workspaceId, projectId, issueId, logId),
    onSuccess: () => {
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: plannerKeys.timeSummary(workspaceId, projectId) });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const n = Number(minutes);
    if (!n || n <= 0) return;
    addMut.mutate();
  };

  const items = data?.items ?? [];
  const totalMinutes = data?.total_minutes ?? 0;

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-semibold text-primary">
          <Clock className="h-3.5 w-3.5 text-tertiary" />
          <span>{t("timeLogs.title")}</span>
        </div>
        <span className="text-xs tabular-nums text-secondary">
          {t("timeLogs.total", { value: formatMinutes(totalMinutes, t) })}
        </span>
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-xs text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {canWrite && (
        <form onSubmit={handleSubmit} className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <Input
              type="number"
              min={1}
              max={14400}
              value={minutes}
              onChange={(e) => setMinutes(e.target.value)}
              aria-label={t("timeLogs.minutes")}
              placeholder={t("timeLogs.minutes")}
              className="w-24 shrink-0"
            />
            <Input
              type="date"
              value={loggedDate}
              onChange={(e) => setLoggedDate(e.target.value)}
              aria-label={t("timeLogs.date")}
              className="w-36 shrink-0"
            />
            <label className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-xs text-secondary">
              <input
                type="checkbox"
                checked={billable}
                onChange={(e) => setBillable(e.target.checked)}
              />
              <span>{t("timeLogs.billable")}</span>
            </label>
          </div>
          <div className="flex items-center gap-2">
            <Input
              value={note}
              onChange={(e) => setNote(e.target.value)}
              aria-label={t("timeLogs.note")}
              placeholder={t("timeLogs.note")}
              className="min-w-0 flex-1"
            />
            <Button
              type="submit"
              size="sm"
              disabled={addMut.isPending}
              className="shrink-0 whitespace-nowrap"
            >
              <Plus className="h-3.5 w-3.5" />
              {t("timeLogs.add")}
            </Button>
          </div>
        </form>
      )}

      {isLoading ? (
        <div className="flex justify-center py-4">
          <Spinner />
        </div>
      ) : isError ? (
        <EmptyState
          icon={<Clock className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void refetch()}>
              {t("common:actions.retry")}
            </Button>
          }
        />
      ) : items.length === 0 ? (
        <p className="text-xs text-tertiary">{t("timeLogs.empty")}</p>
      ) : (
        <ul className="divide-y divide-subtle rounded-md border border-subtle bg-surface-1">
          {items.map((log) => (
            <li key={log.id} className="flex items-center justify-between gap-2 px-3 py-2 text-xs">
              <div className="flex min-w-0 items-center gap-2">
                <span className="shrink-0 font-medium tabular-nums text-primary">
                  {formatMinutes(log.duration_minutes, t)}
                </span>
                <span className="shrink-0 tabular-nums text-tertiary">{log.logged_date}</span>
                {log.is_billable && (
                  <Badge variant="info" size="sm">
                    {t("timeLogs.billable")}
                  </Badge>
                )}
                {log.note && <span className="truncate text-secondary">{log.note}</span>}
              </div>
              {canWrite && (
                <button
                  type="button"
                  onClick={() => deleteMut.mutate(log.id)}
                  className="text-tertiary hover:text-danger-primary"
                  aria-label={t("common:actions.delete")}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
