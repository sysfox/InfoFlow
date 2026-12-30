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

export function fetchProjectInsights(wsId: string, projId: string) {
  return api.getData<ProjectInsights>(`${projectBase(wsId, projId)}/insights`);
}

export function fetchCycleBurndown(wsId: string, projId: string, cycleId: string) {
  return api.getData<CycleBurndown>(
    `${projectBase(wsId, projId)}/cycles/${cycleId}/burndown`
  );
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
  return data?.cycles ?? [];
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
  const { t } = useTranslation("insights" as never);
  return t as unknown as InsightsTFn;
}
