import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  AlertRoute,
  AlertRoutesTFn,
  CreateAlertRoutePayload,
  UpdateAlertRoutePayload,
} from "./types";

const base = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/alert-routes`;

export const alertRouteKeys = {
  list: (wsId: string, projId: string) => ["alertRoutes", wsId, projId] as const,
};

export function fetchAlertRoutes(wsId: string, projId: string) {
  return api.getData<AlertRoute[]>(base(wsId, projId));
}

export function createAlertRoute(
  wsId: string,
  projId: string,
  payload: CreateAlertRoutePayload
) {
  return api.postData<AlertRoute>(base(wsId, projId), payload);
}

export function updateAlertRoute(
  wsId: string,
  projId: string,
  routeId: string,
  payload: UpdateAlertRoutePayload
) {
  return api.patchData<AlertRoute>(`${base(wsId, projId)}/${routeId}`, payload);
}

export function deleteAlertRoute(wsId: string, projId: string, routeId: string) {
  return api.delete<{ deleted: boolean; id: string }>(`${base(wsId, projId)}/${routeId}`);
}

export function useAlertRoutesT(): AlertRoutesTFn {
  const { t } = useTranslation("alertRoutes" as never);
  return t as unknown as AlertRoutesTFn;
}
