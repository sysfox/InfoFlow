import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CheckinDateGroup,
  CheckinItem,
  CheckinMood,
  CheckinResponse,
  CheckinResponsesPayload,
  CreateCheckinPayload,
} from "./types";

const base = (wsId: string) => `/api/v1/workspaces/${wsId}/checkins`;

export const checkinKeys = {
  all: (wsId: string) => ["checkins", wsId] as const,
  list: (wsId: string) => ["checkins", wsId, "list"] as const,
  responses: (wsId: string, checkinId: string) =>
    ["checkins", wsId, checkinId, "responses"] as const,
};

export async function fetchCheckins(wsId: string): Promise<CheckinItem[]> {
  const res = await api.getData<CheckinItem[]>(base(wsId));
  return Array.isArray(res) ? res : [];
}

export function createCheckin(wsId: string, payload: CreateCheckinPayload) {
  return api.postData<CheckinItem>(base(wsId), payload);
}

export function updateCheckin(
  wsId: string,
  checkinId: string,
  payload: Partial<CreateCheckinPayload>
) {
  return api.patchData<CheckinItem>(`${base(wsId)}/${checkinId}`, payload);
}

export function deleteCheckin(wsId: string, checkinId: string) {
  return api.delete<void>(`${base(wsId)}/${checkinId}`);
}

export async function fetchCheckinResponses(
  wsId: string,
  checkinId: string
): Promise<CheckinDateGroup[]> {
  const res = await api.getData<CheckinResponsesPayload | CheckinDateGroup[]>(
    `${base(wsId)}/${checkinId}/responses`
  );
  if (Array.isArray(res)) return res;
  return Array.isArray(res?.groups) ? res.groups : [];
}

export function upsertCheckinResponse(
  wsId: string,
  checkinId: string,
  payload: { response_date: string; body: string; mood: CheckinMood }
) {
  return api.postData<CheckinResponse>(`${base(wsId)}/${checkinId}/responses`, payload);
}

export function deleteCheckinResponse(wsId: string, checkinId: string, responseId: string) {
  return api.delete<void>(`${base(wsId)}/${checkinId}/responses/${responseId}`);
}

export function useCheckinsT() {
  return useTranslation("checkins").t;
}
