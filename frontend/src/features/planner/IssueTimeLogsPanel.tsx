import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Clock, Plus, Trash2 } from "lucide-react";
import { Badge, Button, Input, Spinner } from "../../components/ui";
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

  const queryKey = plannerKeys.timeLogs(workspaceId, projectId, issueId);
  const { data, isLoading } = useQuery({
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
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: plannerKeys.timeSummary(workspaceId, projectId) });
      setNote("");
    },
  });

  const deleteMut = useMutation({
    mutationFn: (logId: string) => deleteTimeLog(workspaceId, projectId, issueId, logId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: plannerKeys.timeSummary(workspaceId, projectId) });
    },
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

      {canWrite && (
        <form onSubmit={handleSubmit} className="grid grid-cols-2 gap-2 sm:grid-cols-12">
          <Input
            type="number"
            min={1}
            max={14400}
            value={minutes}
            onChange={(e) => setMinutes(e.target.value)}
            placeholder={t("timeLogs.minutes")}
            className="sm:col-span-2"
          />
          <Input
            type="date"
            value={loggedDate}
            onChange={(e) => setLoggedDate(e.target.value)}
            className="sm:col-span-3"
          />
          <Input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder={t("timeLogs.note")}
            className="col-span-2 sm:col-span-4"
          />
          <label className="flex items-center gap-1.5 text-xs text-secondary sm:col-span-1">
            <input
              type="checkbox"
              checked={billable}
              onChange={(e) => setBillable(e.target.checked)}
            />
            <span className="truncate">{t("timeLogs.billable")}</span>
          </label>
          <Button
            type="submit"
            size="sm"
            disabled={addMut.isPending}
            className="sm:col-span-2"
          >
            <Plus className="h-3.5 w-3.5" />
            {t("timeLogs.add")}
          </Button>
        </form>
      )}

      {isLoading ? (
        <div className="flex justify-center py-4">
          <Spinner />
        </div>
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
                  aria-label="Delete"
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
