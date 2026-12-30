import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreateSavedViewPayload,
  MyIssueItem,
  MyIssuesQueryParams,
  MyIssuesTFn,
  SavedView,
  UpdateSavedViewPayload,
} from "./types";

const wsViewsBase = (wsId: string) => `/api/v1/workspaces/${wsId}/views`;
const projViewsBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/views`;

export const myIssuesKeys = {
  all: (wsId: string) => ["my-issues", wsId] as const,
  list: (wsId: string, params: MyIssuesQueryParams) => ["my-issues", wsId, params] as const,
  views: (wsId: string, projId?: string) =>
    projId ? (["saved-views", wsId, projId] as const) : (["saved-views", wsId] as const),
};

export async function fetchMyIssues(
  wsId: string,
  params: MyIssuesQueryParams
): Promise<MyIssueItem[]> {
  const res = await api.get<{ data?: MyIssueItem[] }>(
    `/api/v1/workspaces/${wsId}/my-issues`,
    {
      scope: params.scope,
      state_group: params.state_group,
      priority: params.priority,
      project_id: params.project_id,
      due_before: params.due_before,
      search: params.search?.trim() || undefined,
      limit: params.limit ?? 200,
      offset: params.offset ?? 0,
    }
  );
  return Array.isArray(res?.data) ? res.data : [];
}

export async function fetchSavedViews(wsId: string, projId?: string): Promise<SavedView[]> {
  const path = projId ? projViewsBase(wsId, projId) : wsViewsBase(wsId);
  const res = await api.get<{ data?: SavedView[] }>(path);
  return Array.isArray(res?.data) ? res.data : [];
}

export function createSavedView(
  wsId: string,
  payload: CreateSavedViewPayload,
  projId?: string
) {
  const path = projId ? projViewsBase(wsId, projId) : wsViewsBase(wsId);
  return api.postData<SavedView>(path, payload);
}

export function updateSavedView(
  wsId: string,
  viewId: string,
  payload: UpdateSavedViewPayload
) {
  return api.patchData<SavedView>(`${wsViewsBase(wsId)}/${viewId}`, payload);
}

export function deleteSavedView(wsId: string, viewId: string) {
  return api.delete<void>(`${wsViewsBase(wsId)}/${viewId}`);
}

export function toggleFavoriteSavedView(wsId: string, viewId: string) {
  return api.postData<SavedView>(`${wsViewsBase(wsId)}/${viewId}/favorite`, {});
}

export function useMyIssuesT(): MyIssuesTFn {
  const { t } = useTranslation("myIssues" as never);
  return t as unknown as MyIssuesTFn;
}
