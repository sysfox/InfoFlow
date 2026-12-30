export type AIProvider =
  | "openai_compatible"
  | "openai"
  | "anthropic"
  | "ollama"
  | "custom";

export interface AISettingsView {
  enabled: boolean;
  provider: AIProvider;
  base_url: string;
  model: string;
  has_api_key: boolean;
  api_key_hint: string;
  temperature: number;
  max_tokens: number;
  timeout_sec: number;
  allow_issue_assist: boolean;
  allow_page_assist: boolean;
  allow_triage_assist: boolean;
  allow_standup_summary: boolean;
  updated_by: string | null;
  updated_at: string;
}

export interface UpdateAISettingsPayload {
  enabled?: boolean;
  provider?: AIProvider;
  base_url?: string;
  model?: string;
  api_key?: string;
  clear_api_key?: boolean;
  temperature?: number;
  max_tokens?: number;
  timeout_sec?: number;
  allow_issue_assist?: boolean;
  allow_page_assist?: boolean;
  allow_triage_assist?: boolean;
  allow_standup_summary?: boolean;
}

export interface TestAIConnectionResult {
  ok: boolean;
  latency_ms: number;
  model: string;
  error?: string;
}

export interface AIStatusView {
  enabled: boolean;
  configured: boolean;
  allow_issue_assist: boolean;
  allow_page_assist: boolean;
  allow_triage_assist: boolean;
  allow_standup_summary: boolean;
}

export interface SummarizePagePayload {
  page_id?: string;
  title?: string;
  content?: string;
}

export interface SummarizePageResult {
  summary: string;
  key_points: string[];
}

export interface ActionCandidate {
  title: string;
  description: string;
  priority: "urgent" | "high" | "medium" | "low" | "none" | string;
}

export interface ExtractActionsPayload {
  text?: string;
  project_id?: string;
  issue_id?: string;
}

export interface ExtractActionsResult {
  items: ActionCandidate[];
}

export interface DraftUpdatePayload {
  project_id: string;
  days?: number;
  kind?: "project_update" | "standup";
}

export interface DraftUpdateResult {
  title: string;
  body: string;
  health: "on_track" | "at_risk" | "off_track";
}

export type AiAssistTFn = (key: string, options?: Record<string, unknown>) => string;
