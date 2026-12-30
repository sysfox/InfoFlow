import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  PlannerBlock,
  PlannerTFn,
  ProjectTimeSummary,
  TimeLog,
  TimeLogListResult,
  WorkloadEntry,
} from "./types";

const timeLogsBase = (wsId: string, projId: string, issueId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${issueId}/time-logs`;
const plannerBase = (wsId: string) => `/api/v1/workspaces/${wsId}/planner/blocks`;

export const plannerKeys = {
  timeLogs: (wsId: string, projId: string, issueId: string) =>
    ["planner", wsId, projId, issueId, "time-logs"] as const,
  timeSummary: (wsId: string, projId: string) =>
    ["planner", wsId, projId, "time-summary"] as const,
  blocks: (wsId: string, start?: string, end?: string) =>
    ["planner", wsId, "blocks", start ?? "", end ?? ""] as const,
  workload: (wsId: string) => ["planner", wsId, "workload"] as const,
};

interface RawTimeLogsResponse {
  data?: TimeLog[] | { items?: TimeLog[]; total_minutes?: number };
  total_minutes?: number;
}

export async function fetchIssueTimeLogs(
  wsId: string,
  projId: string,
  issueId: string
): Promise<TimeLogListResult> {
  const res = await api.get<RawTimeLogsResponse>(timeLogsBase(wsId, projId, issueId));
  if (Array.isArray(res?.data)) {
    const items = res.data;
    const total =
      res.total_minutes ?? items.reduce((sum, l) => sum + (l.duration_minutes || 0), 0);
    return { items, total_minutes: total };
  }
  const items = res?.data?.items ?? [];
  return {
    items,
    total_minutes:
      res?.data?.total_minutes ??
      res?.total_minutes ??
      items.reduce((sum, l) => sum + (l.duration_minutes || 0), 0),
  };
}

export function createTimeLog(
  wsId: string,
  projId: string,
  issueId: string,
  payload: {
    duration_minutes: number;
    logged_date: string;
    note?: string;
    is_billable?: boolean;
  }
) {
  return api.postData<TimeLog>(timeLogsBase(wsId, projId, issueId), payload);
}

export function deleteTimeLog(
  wsId: string,
  projId: string,
  issueId: string,
  logId: string
) {
  return api.delete<void>(`${timeLogsBase(wsId, projId, issueId)}/${logId}`);
}

export function fetchProjectTimeSummary(wsId: string, projId: string) {
  return api.getData<ProjectTimeSummary>(
    `/api/v1/workspaces/${wsId}/projects/${projId}/time-summary`
  );
}

export function fetchPlannerBlocks(wsId: string, from?: string, to?: string) {
  return api.getData<PlannerBlock[]>(plannerBase(wsId), { from, to });
}

export function createPlannerBlock(
  wsId: string,
  payload: {
    title: string;
    start_at: string;
    end_at: string;
    color?: string;
    note?: string;
    issue_id?: string | null;
  }
) {
  return api.postData<PlannerBlock>(plannerBase(wsId), payload);
}

export function deletePlannerBlock(wsId: string, blockId: string) {
  return api.delete<void>(`${plannerBase(wsId)}/${blockId}`);
}

interface RawWorkloadEntry {
  user_id: string;
  user_name?: string;
  name?: string;
  email?: string;
  avatar_color?: string;
  open_issues?: number;
  assigned_issues?: number;
  started_issues?: number;
  completed_issues?: number;
  total_estimate?: number;
  logged_minutes?: number;
}

export async function fetchTeamWorkload(wsId: string): Promise<WorkloadEntry[]> {
  const rows = await api.getData<RawWorkloadEntry[]>(`/api/v1/workspaces/${wsId}/workload`);
  return (rows ?? []).map((r) => ({
    user_id: r.user_id,
    name: r.user_name ?? r.name ?? "",
    email: r.email,
    avatar_color: r.avatar_color,
    assigned_issues: r.assigned_issues ?? (r.open_issues ?? 0) + (r.completed_issues ?? 0),
    started_issues: r.started_issues ?? r.open_issues,
    completed_issues: r.completed_issues,
    total_estimate: r.total_estimate,
    logged_minutes: r.logged_minutes,
  }));
}

export function formatMinutes(minutes: number, t: PlannerTFn): string {
  const safe = Math.max(0, Math.round(minutes));
  if (safe < 60) return t("timeLogs.minutesShort", { m: safe });
  const h = Math.floor(safe / 60);
  const m = safe % 60;
  return t("timeLogs.hoursShort", { h, m });
}

export function usePlannerT(): PlannerTFn {
  const { t } = useTranslation("planner" as never);
  return t as unknown as PlannerTFn;
}
