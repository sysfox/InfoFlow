export interface TimeLog {
  id: string;
  workspace_id: string;
  project_id: string;
  issue_id: string;
  user_id: string;
  user_name?: string;
  duration_minutes: number;
  logged_date: string;
  note: string;
  is_billable: boolean;
  created_at: string;
  updated_at: string;
}

export interface TimeLogListResult {
  items: TimeLog[];
  total_minutes: number;
}

export interface ProjectTimeSummary {
  total_minutes: number;
  billable_minutes: number;
  by_user?: { user_id: string; name: string; total_minutes: number }[];
}

export interface PlannerBlock {
  id: string;
  workspace_id: string;
  user_id: string;
  issue_id: string | null;
  title: string;
  start_at: string;
  end_at: string;
  color: string;
  note: string;
  created_at: string;
  updated_at: string;
}

export interface WorkloadEntry {
  user_id: string;
  name: string;
  email?: string;
  avatar_color?: string;
  assigned_issues: number;
  started_issues?: number;
  completed_issues?: number;
  total_estimate?: number;
  logged_minutes?: number;
}

export type PlannerTFn = (key: string, opts?: Record<string, unknown>) => string;
