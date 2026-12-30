export type AutomationTrigger =
  | "issue.created"
  | "issue.updated"
  | "issue.state_changed"
  | "issue.assigned"
  | "issue.commented"
  | "intake.created"
  | "cycle.completed"
  | "schedule";

export type AutomationConditionOp = "eq" | "neq" | "in";

export type AutomationActionType =
  | "assign"
  | "set_state"
  | "set_priority"
  | "add_label"
  | "notify"
  | "webhook";

export interface AutomationCondition {
  field: string;
  op: AutomationConditionOp;
  value: unknown;
}

export interface AutomationAction {
  type: AutomationActionType;
  params?: Record<string, unknown>;
}

export interface AutomationRule {
  id: string;
  workspace_id: string;
  project_id: string | null;
  name: string;
  description: string;
  trigger_event: AutomationTrigger;
  conditions: AutomationCondition[];
  actions: AutomationAction[];
  is_enabled: boolean;
  run_count: number;
  last_run_at: string | null;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface AutomationLog {
  id: string;
  rule_id: string;
  workspace_id: string;
  issue_id: string | null;
  trigger_event: string;
  status: "succeeded" | "skipped" | "failed";
  summary: string;
  error_message: string;
  duration_ms: number;
  executed_at: string;
}

export interface AutomationTestResult {
  rule_id: string;
  matched: boolean;
  condition_results: Array<{
    field: string;
    op: string;
    expected: unknown;
    actual: unknown;
    matched: boolean;
  }>;
  planned_actions: AutomationAction[];
}

export interface CreateRulePayload {
  project_id?: string | null;
  name: string;
  description?: string;
  trigger_event: AutomationTrigger;
  conditions: AutomationCondition[];
  actions: AutomationAction[];
  is_enabled?: boolean;
}

export type AutomationsTFn = (key: string, options?: Record<string, unknown>) => string;
