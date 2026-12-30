export type GitProvider = "github" | "gitlab" | "gitea" | "generic";
export type GitLinkKind = "commit" | "branch" | "pr" | "mr";

export interface GitIntegration {
  id: string;
  workspace_id: string;
  project_id: string;
  provider: GitProvider;
  repo_full_name: string;
  has_webhook_secret: boolean;
  is_enabled: boolean;
  auto_link_issues: boolean;
  auto_transition_state_id: string | null;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface CreatedGitIntegration extends GitIntegration {
  webhook_url: string;
  webhook_secret: string;
}

export interface IssueGitLink {
  id: string;
  workspace_id: string;
  issue_id: string;
  integration_id: string | null;
  kind: GitLinkKind;
  ref_id: string;
  title: string;
  url: string;
  status: string;
  author_name: string;
  metadata?: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface CreateGitIntegrationPayload {
  provider: GitProvider;
  repo_full_name: string;
  auto_link_issues?: boolean;
  auto_transition_state_id?: string | null;
}

export interface CreateGitLinkPayload {
  kind: GitLinkKind;
  ref_id: string;
  title?: string;
  url?: string;
  status?: string;
  author_name?: string;
}

export type GitLinksTFn = (key: string, options?: Record<string, unknown>) => string;
