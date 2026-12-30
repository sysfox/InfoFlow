import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CheckinDateGroup,
  CheckinItem,
  CheckinMood,
  CheckinResponse,
  CheckinsTFn,
  CreateCheckinPayload,
} from "./types";

const base = (wsId: string) => `/api/v1/workspaces/${wsId}/checkins`;

export const checkinKeys = {
  all: (wsId: string) => ["checkins", wsId] as const,
  list: (wsId: string) => ["checkins", wsId, "list"] as const,
  responses: (wsId: string, checkinId: string) =>
    ["checkins", wsId, checkinId, "responses"] as const,
};

export function fetchCheckins(wsId: string) {
  return api.getData<CheckinItem[]>(base(wsId));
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

export function fetchCheckinResponses(wsId: string, checkinId: string) {
  return api.getData<CheckinDateGroup[]>(`${base(wsId)}/${checkinId}/responses`);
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

export function useCheckinsT(): CheckinsTFn {
  const { t } = useTranslation("checkins" as never);
  return t as unknown as CheckinsTFn;
}
