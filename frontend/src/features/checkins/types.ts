export type CheckinMood = "" | "great" | "good" | "okay" | "blocked" | "stressed";

export interface CheckinAuthor {
  id: string;
  name: string;
  email: string;
  avatar_color: string;
}

export interface CheckinItem {
  id: string;
  workspace_id: string;
  project_id: string | null;
  title: string;
  prompt: string;
  schedule_cron: string;
  participant_ids: string[];
  is_enabled: boolean;
  created_by: string | null;
  response_count: number;
  created_at: string;
  updated_at: string;
}

export interface CheckinResponse {
  id: string;
  checkin_id: string;
  user_id: string;
  author?: CheckinAuthor | null;
  response_date: string;
  body: string;
  mood: CheckinMood;
  created_at: string;
  updated_at: string;
}

export interface CheckinDateGroup {
  response_date: string;
  responses: CheckinResponse[];
}

export interface CheckinResponsesPayload {
  checkin_id: string;
  groups: CheckinDateGroup[];
}

export interface CreateCheckinPayload {
  project_id?: string | null;
  title: string;
  prompt?: string;
  schedule_cron?: string;
  participant_ids?: string[];
  is_enabled?: boolean;
}
