export interface CycleSnapshot {
  id: string;
  cycle_id: string;
  snapshot_date: string;
  total_issues: number;
  completed_issues: number;
  cancelled_issues: number;
  started_issues: number;
  total_points: number;
  completed_points: number;
  created_at: string;
}

export interface BurndownPoint {
  date: string;
  remaining_issues: number;
  ideal_remaining: number;
  completed_issues?: number;
}

export interface CycleBurndown {
  cycle_id: string;
  cycle_name?: string;
  status?: string;
  start_date?: string | null;
  end_date?: string | null;
  current_total_issues?: number;
  current_completed_issues?: number;
  current_cancelled_issues?: number;
  current_started_issues?: number;
  current_total_points?: number;
  current_completed_points?: number;
  snapshots: CycleSnapshot[];
  points?: BurndownPoint[];
  ideal?: { date: string; remaining_issues: number; remaining_points?: number }[];
}

export interface VelocityItem {
  cycle_id: string;
  name: string;
  status: string;
  total_issues: number;
  completed_issues: number;
  total_points?: number;
  completed_points?: number;
}

export interface RolloverResult {
  moved_count?: number;
  moved?: number;
  target_cycle_id: string;
}

export interface DistributionEntry {
  key?: string;
  name?: string;
  label?: string;
  color?: string;
  count: number;
}

export interface CfdPoint {
  date: string;
  backlog?: number;
  unstarted?: number;
  started?: number;
  completed?: number;
  cancelled?: number;
}

export interface ProjectInsights {
  project_id?: string;
  total_issues: number;
  open_issues?: number;
  completed_issues?: number;
  overdue_count: number;
  blocked_count: number;
  avg_cycle_time_hours?: number | null;
  avg_lead_time_hours?: number | null;
  avg_cycle_time_days?: number | null;
  avg_lead_time_days?: number | null;
  state_distribution: DistributionEntry[];
  priority_distribution: DistributionEntry[];
  cfd: CfdPoint[];
}

export type InsightsTFn = (key: string, opts?: Record<string, unknown>) => string;
