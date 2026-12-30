export type EntityType =
  | "node"
  | "printer"
  | "compute_job"
  | "compute_bundle"
  | "page"
  | "alert_event"
  | "task_run";

export interface EntitySnapshot {
  exists: boolean;
  name?: string;
  status?: string;
  summary?: string;
  updated_at?: string | null;
}

export interface EntityLink {
  id: string;
  workspace_id: string;
  project_id: string;
  issue_id: string;
  entity_type: EntityType;
  entity_id: string;
  label: string;
  metadata: Record<string, unknown>;
  created_by: string | null;
  created_at: string;
  live?: EntitySnapshot | null;
}

export interface LinkedIssueSummary {
  link_id: string;
  issue_id: string;
  project_id: string;
  identifier: string;
  title: string;
  priority: "urgent" | "high" | "medium" | "low" | "none" | string;
  state_name: string;
  state_color: string;
  state_group: string;
  label: string;
  created_at: string;
}

export interface CreateEntityLinkPayload {
  entity_type: EntityType;
  entity_id: string;
  label?: string;
  metadata?: Record<string, unknown>;
}

export type EntityLinksTFn = (key: string, options?: Record<string, unknown>) => string;
