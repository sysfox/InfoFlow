export type InitiativeStatus =
  | "planned"
  | "in_progress"
  | "at_risk"
  | "completed"
  | "cancelled";

export type MilestoneStatus = "open" | "achieved" | "missed";
export type ObjectiveStatus =
  | "on_track"
  | "at_risk"
  | "behind"
  | "completed"
  | "cancelled";
export type KeyResultMetricType = "number" | "percentage" | "currency" | "boolean";
export type ProjectHealth = "on_track" | "at_risk" | "off_track";

export interface InitiativeProjectSummary {
  id: string;
  name: string;
  identifier: string;
  icon?: string;
}

export interface Initiative {
  id: string;
  workspace_id: string;
  name: string;
  description: string;
  color: string;
  status: InitiativeStatus;
  lead_id: string | null;
  start_date: string | null;
  target_date: string | null;
  position?: string;
  projects?: InitiativeProjectSummary[];
  project_ids?: string[];
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface Milestone {
  id: string;
  workspace_id: string;
  project_id: string;
  name: string;
  description: string;
  status: MilestoneStatus;
  target_date: string | null;
  completed_at: string | null;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface KeyResult {
  id: string;
  objective_id: string;
  title: string;
  metric_type: KeyResultMetricType;
  start_value: number;
  current_value: number;
  target_value: number;
  unit: string;
  linked_issue_id: string | null;
  linked_project_id: string | null;
  owner_id: string | null;
  created_at: string;
  updated_at: string;
}

export interface Objective {
  id: string;
  workspace_id: string;
  project_id: string | null;
  initiative_id: string | null;
  title: string;
  description: string;
  owner_id: string | null;
  period: string;
  status: ObjectiveStatus;
  progress: number;
  key_results?: KeyResult[];
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface ProjectUpdate {
  id: string;
  workspace_id: string;
  project_id: string;
  author_id: string | null;
  author_name?: string;
  health: ProjectHealth;
  title: string;
  body: string;
  created_at: string;
  updated_at: string;
}

export interface HillChartDot {
  id: string;
  workspace_id: string;
  project_id: string;
  cycle_id: string | null;
  module_id: string | null;
  issue_id: string | null;
  label: string;
  color: string;
  position_pct: number;
  note: string;
  updated_by: string | null;
  created_at: string;
  updated_at: string;
}

export type PlanningTFn = (key: string, opts?: Record<string, unknown>) => string;
