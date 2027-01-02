import { api, buildApiUrl } from "../../api/client";
import { resolveSafeUrl } from "../../lib/safeUrl";
import type {
  Attachment,
  CreateIssuePayload,
  Cycle,
  IssueActivityItem,
  IssueCommentItem,
  IssueDetailResponse,
  IssueFilters,
  IssueItem,
  Module,
  MoveIssuePayload,
  MoveIssueResult,
  ProjectDetailResponse,
  SignedAttachmentResponse,
  UpdateIssuePayload,
  WorkspaceMember,
} from "./types";

const projectBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}`;

export function fetchProjectDetail(wsId: string, projId: string) {
  return api.getData<ProjectDetailResponse>(projectBase(wsId, projId));
}

export function fetchWorkspaceMembers(wsId: string) {
  return api.getData<WorkspaceMember[]>(`/api/v1/workspaces/${wsId}/members`);
}

export function fetchProjectCycles(wsId: string, projId: string) {
  return api.getData<Cycle[]>(`${projectBase(wsId, projId)}/cycles`);
}

export function fetchProjectModules(wsId: string, projId: string) {
  return api.getData<Module[]>(`${projectBase(wsId, projId)}/modules`);
}

export function fetchIssues(wsId: string, projId: string, filters: IssueFilters) {
  return api.getList<IssueItem>(`${projectBase(wsId, projId)}/issues`, {
    limit: 500,
    q: filters.q?.trim() || undefined,
    state_id: filters.state_id || undefined,
    priority: filters.priority || undefined,
    assignee_id: filters.assignee_id || undefined,
    label_id: filters.label_id || undefined,
    cycle_id: filters.cycle_id || undefined,
    module_id: filters.module_id || undefined,
  });
}

export function fetchIssueDetail(wsId: string, projId: string, issueId: string) {
  return api.getData<IssueDetailResponse>(`${projectBase(wsId, projId)}/issues/${issueId}`);
}

export function createIssue(wsId: string, projId: string, payload: CreateIssuePayload) {
  return api.postData<IssueItem>(`${projectBase(wsId, projId)}/issues`, payload);
}

export function updateIssue(
  wsId: string,
  projId: string,
  issueId: string,
  payload: UpdateIssuePayload
) {
  return api.patchData<IssueItem>(`${projectBase(wsId, projId)}/issues/${issueId}`, payload);
}

export function deleteIssue(wsId: string, projId: string, issueId: string) {
  return api.delete<void>(`${projectBase(wsId, projId)}/issues/${issueId}`);
}

export function moveIssue(
  wsId: string,
  projId: string,
  issueId: string,
  payload: MoveIssuePayload
) {
  return api.postData<MoveIssueResult>(
    `${projectBase(wsId, projId)}/issues/${issueId}/move`,
    payload
  );
}

export function fetchIssueComments(wsId: string, projId: string, issueId: string) {
  return api.getList<IssueCommentItem>(
    `${projectBase(wsId, projId)}/issues/${issueId}/comments`,
    { limit: 200 }
  );
}

export function createIssueComment(wsId: string, projId: string, issueId: string, body: string) {
  return api.postData<IssueCommentItem>(
    `${projectBase(wsId, projId)}/issues/${issueId}/comments`,
    { body }
  );
}

export function updateIssueComment(
  wsId: string,
  projId: string,
  issueId: string,
  commentId: string,
  body: string
) {
  return api.patchData<IssueCommentItem>(
    `${projectBase(wsId, projId)}/issues/${issueId}/comments/${commentId}`,
    { body }
  );
}

export function deleteIssueComment(
  wsId: string,
  projId: string,
  issueId: string,
  commentId: string
) {
  return api.delete<void>(
    `${projectBase(wsId, projId)}/issues/${issueId}/comments/${commentId}`
  );
}

export function fetchIssueActivities(wsId: string, projId: string, issueId: string) {
  return api.getList<IssueActivityItem>(
    `${projectBase(wsId, projId)}/issues/${issueId}/activities`,
    { limit: 200 }
  );
}

export function uploadIssueAttachment(
  wsId: string,
  projId: string,
  issueId: string,
  file: File
) {
  const form = new FormData();
  form.append("file", file);
  form.append("project_id", projId);
  form.append("issue_id", issueId);
  return api.upload<Attachment>(`/api/v1/workspaces/${wsId}/attachments`, form);
}

export async function signAttachmentUrl(wsId: string, attachmentId: string) {
  const res = await api.postData<SignedAttachmentResponse>(
    `/api/v1/workspaces/${wsId}/attachments/${attachmentId}/sign`
  );
  const fullUrl = resolveSafeUrl(res.url, buildApiUrl);
  if (!fullUrl) throw new Error("Unsafe signed attachment URL");
  return { ...res, url: fullUrl };
}

export function deleteAttachment(wsId: string, attachmentId: string) {
  return api.delete<void>(`/api/v1/workspaces/${wsId}/attachments/${attachmentId}`);
}

export function addIssueToCycle(wsId: string, projId: string, cycleId: string, issueId: string) {
  return api.postData<Cycle>(`${projectBase(wsId, projId)}/cycles/${cycleId}/issues/${issueId}`);
}

export function removeIssueFromCycle(
  wsId: string,
  projId: string,
  cycleId: string,
  issueId: string
) {
  return api.delete<unknown>(`${projectBase(wsId, projId)}/cycles/${cycleId}/issues/${issueId}`);
}

export function addIssueToModule(wsId: string, projId: string, moduleId: string, issueId: string) {
  return api.postData<Module>(
    `${projectBase(wsId, projId)}/modules/${moduleId}/issues/${issueId}`
  );
}

export function removeIssueFromModule(
  wsId: string,
  projId: string,
  moduleId: string,
  issueId: string
) {
  return api.delete<unknown>(
    `${projectBase(wsId, projId)}/modules/${moduleId}/issues/${issueId}`
  );
}
