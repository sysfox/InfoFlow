import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CycleBurndown,
  CycleSnapshot,
  InsightsTFn,
  ProjectInsights,
  RolloverResult,
  VelocityItem,
} from "./types";

const projectBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}`;

export const insightsKeys = {
  project: (wsId: string, projId: string) =>
    ["insights", wsId, projId, "summary"] as const,
  burndown: (wsId: string, projId: string, cycleId: string) =>
    ["insights", wsId, projId, "burndown", cycleId] as const,
  velocity: (wsId: string, projId: string) =>
    ["insights", wsId, projId, "velocity"] as const,
};

export async function fetchProjectInsights(wsId: string, projId: string): Promise<ProjectInsights> {
  const data = await api.getData<Partial<ProjectInsights>>(`${projectBase(wsId, projId)}/insights`);
  return {
    project_id: data?.project_id,
    total_issues: typeof data?.total_issues === "number" && Number.isFinite(data.total_issues) ? data.total_issues : 0,
    open_issues: typeof data?.open_issues === "number" && Number.isFinite(data.open_issues) ? data.open_issues : undefined,
    completed_issues: typeof data?.completed_issues === "number" && Number.isFinite(data.completed_issues) ? data.completed_issues : undefined,
    overdue_count: typeof data?.overdue_count === "number" && Number.isFinite(data.overdue_count) ? data.overdue_count : 0,
    blocked_count: typeof data?.blocked_count === "number" && Number.isFinite(data.blocked_count) ? data.blocked_count : 0,
    avg_cycle_time_hours: typeof data?.avg_cycle_time_hours === "number" && Number.isFinite(data.avg_cycle_time_hours) ? data.avg_cycle_time_hours : null,
    avg_lead_time_hours: typeof data?.avg_lead_time_hours === "number" && Number.isFinite(data.avg_lead_time_hours) ? data.avg_lead_time_hours : null,
    avg_cycle_time_days: typeof data?.avg_cycle_time_days === "number" && Number.isFinite(data.avg_cycle_time_days) ? data.avg_cycle_time_days : null,
    avg_lead_time_days: typeof data?.avg_lead_time_days === "number" && Number.isFinite(data.avg_lead_time_days) ? data.avg_lead_time_days : null,
    state_distribution: Array.isArray(data?.state_distribution) ? data.state_distribution : [],
    priority_distribution: Array.isArray(data?.priority_distribution) ? data.priority_distribution : [],
    cfd: Array.isArray(data?.cfd) ? data.cfd : [],
  };
}

export async function fetchCycleBurndown(
  wsId: string,
  projId: string,
  cycleId: string
): Promise<CycleBurndown> {
  const data = await api.getData<CycleBurndown>(
    `${projectBase(wsId, projId)}/cycles/${cycleId}/burndown`
  );
  return {
    ...data,
    snapshots: Array.isArray(data?.snapshots) ? data.snapshots : [],
    ideal: Array.isArray(data?.ideal) ? data.ideal : [],
    points: Array.isArray(data?.points) ? data.points : undefined,
  };
}

export function captureCycleSnapshot(wsId: string, projId: string, cycleId: string) {
  return api.postData<CycleSnapshot>(
    `${projectBase(wsId, projId)}/cycles/${cycleId}/burndown`
  );
}

export async function fetchCycleVelocity(wsId: string, projId: string): Promise<VelocityItem[]> {
  const data = await api.getData<VelocityItem[] | { cycles?: VelocityItem[] }>(
    `${projectBase(wsId, projId)}/cycles/velocity`
  );
  if (Array.isArray(data)) return data;
  return Array.isArray(data?.cycles) ? data.cycles : [];
}

export function rolloverCycle(
  wsId: string,
  projId: string,
  cycleId: string,
  targetCycleId: string
) {
  return api.postData<RolloverResult>(
    `${projectBase(wsId, projId)}/cycles/${cycleId}/rollover`,
    { target_cycle_id: targetCycleId }
  );
}

export function useInsightsT(): InsightsTFn {
  const { t } = useTranslation("insights");
  return t as unknown as InsightsTFn;
}
