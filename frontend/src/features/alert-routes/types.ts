export type AlertSourceType = "node_alert" | "printer_fail" | "compute_fail" | "any";
export type AlertPriority = "urgent" | "high" | "medium" | "low" | "none";

export interface AlertRoute {
  id: string;
  workspace_id: string;
  project_id: string;
  name: string;
  source_type: AlertSourceType;
  severity_filter: string[];
  node_ids: string[];
  default_priority: AlertPriority;
  auto_create_issue: boolean;
  default_state_id: string | null;
  default_assignee_id: string | null;
  is_enabled: boolean;
  cooldown_sec: number;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface CreateAlertRoutePayload {
  name: string;
  source_type: AlertSourceType;
  severity_filter?: string[];
  node_ids?: string[];
  default_priority?: AlertPriority;
  auto_create_issue?: boolean;
  default_state_id?: string | null;
  default_assignee_id?: string | null;
  is_enabled?: boolean;
  cooldown_sec?: number;
}

export interface UpdateAlertRoutePayload {
  name?: string;
  source_type?: AlertSourceType;
  severity_filter?: string[];
  node_ids?: string[];
  default_priority?: AlertPriority;
  auto_create_issue?: boolean;
  default_state_id?: string | null;
  default_assignee_id?: string | null;
  is_enabled?: boolean;
  cooldown_sec?: number;
}

export interface StateOption {
  id: string;
  name: string;
  color?: string;
}

export interface MemberOption {
  id: string;
  name: string;
}

export interface NodeOption {
  id: string;
  name: string;
}

export type AlertRoutesTFn = (key: string, options?: Record<string, unknown>) => string;
