export type IntakeStatus = "pending" | "accepted" | "declined" | "duplicate" | "snoozed";

export type IntakeSource =
  | "manual"
  | "form"
  | "webhook"
  | "node_alert"
  | "printer_fail"
  | "compute_fail";

export type IntakePriority = "urgent" | "high" | "medium" | "low" | "none";

export interface IntakeItem {
  id: string;
  workspace_id: string;
  project_id: string;
  form_id: string | null;
  source: IntakeSource;
  status: IntakeStatus;
  title: string;
  description: string;
  priority: IntakePriority;
  reporter_id: string | null;
  reporter_name: string;
  reporter_email: string;
  issue_id: string | null;
  duplicate_of_issue_id: string | null;
  snoozed_until: string | null;
  reviewed_by: string | null;
  reviewed_at: string | null;
  metadata?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface IntakeForm {
  id: string;
  workspace_id: string;
  project_id: string;
  name: string;
  description: string;
  is_enabled: boolean;
  default_state_id: string | null;
  default_priority: IntakePriority;
  default_label_ids?: string[];
  token?: string;
  public_url?: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface PublicIntakeForm {
  id?: string;
  name: string;
  description: string;
  project_name?: string;
  project_identifier?: string;
  default_priority: IntakePriority;
  is_enabled?: boolean;
}

export interface CreateIntakePayload {
  title: string;
  description?: string;
  priority?: IntakePriority;
  source?: IntakeSource;
  reporter_name?: string;
  reporter_email?: string;
}

export interface CreateIntakeFormPayload {
  name: string;
  description?: string;
  default_priority?: IntakePriority;
  is_enabled?: boolean;
}

export interface UpdateIntakeFormPayload {
  name?: string;
  description?: string;
  default_priority?: IntakePriority;
  is_enabled?: boolean;
}

export interface SubmitPublicIntakePayload {
  title: string;
  description?: string;
  priority?: IntakePriority;
  reporter_name?: string;
  reporter_email?: string;
}

export type IntakeTFn = (key: string, opts?: Record<string, unknown>) => string;
