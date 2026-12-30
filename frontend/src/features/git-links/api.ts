import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreatedGitIntegration,
  CreateGitIntegrationPayload,
  CreateGitLinkPayload,
  GitIntegration,
  GitLinksTFn,
  IssueGitLink,
} from "./types";

const integrationsBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/git-integrations`;
const linksBase = (wsId: string, projId: string, issueId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${issueId}/git-links`;

export const gitLinkKeys = {
  integrations: (wsId: string, projId: string) =>
    ["git-integrations", wsId, projId] as const,
  issueLinks: (wsId: string, projId: string, issueId: string) =>
    ["issue-git-links", wsId, projId, issueId] as const,
};

export function fetchGitIntegrations(wsId: string, projId: string) {
  return api.getData<GitIntegration[]>(integrationsBase(wsId, projId));
}

export function createGitIntegration(
  wsId: string,
  projId: string,
  payload: CreateGitIntegrationPayload
) {
  return api.postData<CreatedGitIntegration>(integrationsBase(wsId, projId), payload);
}

export function updateGitIntegration(
  wsId: string,
  projId: string,
  integrationId: string,
  payload: Partial<{ is_enabled: boolean; auto_link_issues: boolean }>
) {
  return api.patchData<GitIntegration>(
    `${integrationsBase(wsId, projId)}/${integrationId}`,
    payload
  );
}

export function deleteGitIntegration(wsId: string, projId: string, integrationId: string) {
  return api.delete<void>(`${integrationsBase(wsId, projId)}/${integrationId}`);
}

export function fetchIssueGitLinks(wsId: string, projId: string, issueId: string) {
  return api.getData<IssueGitLink[]>(linksBase(wsId, projId, issueId));
}

export function createIssueGitLink(
  wsId: string,
  projId: string,
  issueId: string,
  payload: CreateGitLinkPayload
) {
  return api.postData<IssueGitLink>(linksBase(wsId, projId, issueId), payload);
}

export function deleteIssueGitLink(
  wsId: string,
  projId: string,
  issueId: string,
  linkId: string
) {
  return api.delete<void>(`${linksBase(wsId, projId, issueId)}/${linkId}`);
}

export function useGitLinksT(): GitLinksTFn {
  const { t } = useTranslation("gitLinks" as never);
  return t as unknown as GitLinksTFn;
}
