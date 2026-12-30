import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreateEntityLinkPayload,
  EntityLink,
  EntityLinksTFn,
  EntityType,
  LinkedIssueSummary,
} from "./types";

const issueLinksBase = (wsId: string, projId: string, issueId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${issueId}/entity-links`;

export const entityLinkKeys = {
  byIssue: (wsId: string, projId: string, issueId: string) =>
    ["entityLinks", wsId, projId, issueId] as const,
  byEntity: (wsId: string, entityType: EntityType, entityId: string) =>
    ["entityLinks", "reverse", wsId, entityType, entityId] as const,
};

export function fetchIssueEntityLinks(wsId: string, projId: string, issueId: string) {
  return api.getData<EntityLink[]>(issueLinksBase(wsId, projId, issueId));
}

export function createIssueEntityLink(
  wsId: string,
  projId: string,
  issueId: string,
  payload: CreateEntityLinkPayload
) {
  return api.postData<EntityLink>(issueLinksBase(wsId, projId, issueId), payload);
}

export function deleteIssueEntityLink(
  wsId: string,
  projId: string,
  issueId: string,
  linkId: string
) {
  return api.delete<{ deleted: boolean; id: string }>(
    `${issueLinksBase(wsId, projId, issueId)}/${linkId}`
  );
}

export function fetchIssuesByEntity(wsId: string, entityType: EntityType, entityId: string) {
  return api.getData<LinkedIssueSummary[]>(
    `/api/v1/workspaces/${wsId}/entities/${entityType}/${entityId}/issues`
  );
}

export function useEntityLinksT(): EntityLinksTFn {
  const { t } = useTranslation("entityLinks" as never);
  return t as unknown as EntityLinksTFn;
}
