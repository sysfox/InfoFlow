import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  HillChartDot,
  Initiative,
  InitiativeStatus,
  KeyResult,
  KeyResultMetricType,
  Milestone,
  MilestoneStatus,
  Objective,
  ObjectiveStatus,
  PlanningTFn,
  ProjectHealth,
  ProjectUpdate,
} from "./types";

const initiativesBase = (wsId: string) => `/api/v1/workspaces/${wsId}/initiatives`;
const milestonesBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/milestones`;
const objectivesBase = (wsId: string) => `/api/v1/workspaces/${wsId}/objectives`;
const updatesBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/updates`;
const hillChartBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/hill-chart`;

export const planningKeys = {
  initiatives: (wsId: string) => ["planning", wsId, "initiatives"] as const,
  milestones: (wsId: string, projId: string) =>
    ["planning", wsId, "projects", projId, "milestones"] as const,
  objectives: (wsId: string, projId?: string) =>
    ["planning", wsId, "objectives", projId ?? "all"] as const,
  updates: (wsId: string, projId: string) =>
    ["planning", wsId, "projects", projId, "updates"] as const,
  hillChart: (wsId: string, projId: string) =>
    ["planning", wsId, "projects", projId, "hill-chart"] as const,
};

// Initiatives
export function fetchInitiatives(wsId: string) {
  return api.getData<Initiative[]>(initiativesBase(wsId));
}

export function createInitiative(
  wsId: string,
  payload: {
    name: string;
    description?: string;
    color?: string;
    status?: InitiativeStatus;
    start_date?: string | null;
    target_date?: string | null;
  }
) {
  return api.postData<Initiative>(initiativesBase(wsId), payload);
}

export function updateInitiative(
  wsId: string,
  initiativeId: string,
  payload: Partial<{
    name: string;
    description: string;
    color: string;
    status: InitiativeStatus;
    start_date: string | null;
    target_date: string | null;
  }>
) {
  return api.patchData<Initiative>(`${initiativesBase(wsId)}/${initiativeId}`, payload);
}

export function deleteInitiative(wsId: string, initiativeId: string) {
  return api.delete<void>(`${initiativesBase(wsId)}/${initiativeId}`);
}

export function attachProjectToInitiative(
  wsId: string,
  initiativeId: string,
  projectId: string
) {
  return api.post<void>(`${initiativesBase(wsId)}/${initiativeId}/projects`, {
    project_id: projectId,
  });
}

export function detachProjectFromInitiative(
  wsId: string,
  initiativeId: string,
  projectId: string
) {
  return api.delete<void>(`${initiativesBase(wsId)}/${initiativeId}/projects/${projectId}`);
}

// Milestones
export function fetchMilestones(wsId: string, projId: string) {
  return api.getData<Milestone[]>(milestonesBase(wsId, projId));
}

export function createMilestone(
  wsId: string,
  projId: string,
  payload: {
    name: string;
    description?: string;
    status?: MilestoneStatus;
    target_date?: string | null;
  }
) {
  return api.postData<Milestone>(milestonesBase(wsId, projId), payload);
}

export function updateMilestone(
  wsId: string,
  projId: string,
  milestoneId: string,
  payload: Partial<{
    name: string;
    description: string;
    status: MilestoneStatus;
    target_date: string | null;
  }>
) {
  return api.patchData<Milestone>(
    `${milestonesBase(wsId, projId)}/${milestoneId}`,
    payload
  );
}

export function deleteMilestone(wsId: string, projId: string, milestoneId: string) {
  return api.delete<void>(`${milestonesBase(wsId, projId)}/${milestoneId}`);
}

// Objectives & Key Results
export function fetchObjectives(wsId: string, projId?: string) {
  return api.getData<Objective[]>(objectivesBase(wsId), projId ? { project_id: projId } : undefined);
}

export function createObjective(
  wsId: string,
  payload: {
    title: string;
    description?: string;
    period?: string;
    status?: ObjectiveStatus;
    project_id?: string | null;
    initiative_id?: string | null;
  }
) {
  return api.postData<Objective>(objectivesBase(wsId), payload);
}

export function updateObjective(
  wsId: string,
  objectiveId: string,
  payload: Partial<{
    title: string;
    description: string;
    period: string;
    status: ObjectiveStatus;
  }>
) {
  return api.patchData<Objective>(`${objectivesBase(wsId)}/${objectiveId}`, payload);
}

export function deleteObjective(wsId: string, objectiveId: string) {
  return api.delete<void>(`${objectivesBase(wsId)}/${objectiveId}`);
}

export function createKeyResult(
  wsId: string,
  objectiveId: string,
  payload: {
    title: string;
    metric_type: KeyResultMetricType;
    start_value: number;
    current_value: number;
    target_value: number;
    unit?: string;
  }
) {
  return api.postData<KeyResult>(`${objectivesBase(wsId)}/${objectiveId}/key-results`, payload);
}

export function updateKeyResult(
  wsId: string,
  objectiveId: string,
  krId: string,
  payload: Partial<{
    title: string;
    current_value: number;
    target_value: number;
    unit: string;
  }>
) {
  return api.patchData<KeyResult>(
    `${objectivesBase(wsId)}/${objectiveId}/key-results/${krId}`,
    payload
  );
}

export function deleteKeyResult(wsId: string, objectiveId: string, krId: string) {
  return api.delete<void>(`${objectivesBase(wsId)}/${objectiveId}/key-results/${krId}`);
}

// Project Updates
export function fetchProjectUpdates(wsId: string, projId: string) {
  return api.getData<ProjectUpdate[]>(updatesBase(wsId, projId));
}

export function createProjectUpdate(
  wsId: string,
  projId: string,
  payload: { health: ProjectHealth; title: string; body?: string }
) {
  return api.postData<ProjectUpdate>(updatesBase(wsId, projId), payload);
}

export function deleteProjectUpdate(wsId: string, projId: string, updateId: string) {
  return api.delete<void>(`${updatesBase(wsId, projId)}/${updateId}`);
}

// Hill Chart
export function fetchHillChartDots(wsId: string, projId: string) {
  return api.getData<HillChartDot[]>(hillChartBase(wsId, projId));
}

export function createHillChartDot(
  wsId: string,
  projId: string,
  payload: { label: string; color?: string; position_pct?: number; note?: string }
) {
  return api.postData<HillChartDot>(hillChartBase(wsId, projId), payload);
}

export function updateHillChartDot(
  wsId: string,
  projId: string,
  dotId: string,
  payload: Partial<{ label: string; color: string; position_pct: number; note: string }>
) {
  return api.patchData<HillChartDot>(`${hillChartBase(wsId, projId)}/${dotId}`, payload);
}

export function deleteHillChartDot(wsId: string, projId: string, dotId: string) {
  return api.delete<void>(`${hillChartBase(wsId, projId)}/${dotId}`);
}

export function usePlanningT(): PlanningTFn {
  const { t } = useTranslation("planning" as never);
  return t as unknown as PlanningTFn;
}
