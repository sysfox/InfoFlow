import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreateFieldDefPayload,
  CustomFieldDef,
  CustomFieldsTFn,
  IssueCustomFieldValue,
  UpsertFieldValueEntry,
} from "./types";

const defsBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/custom-fields`;
const valuesBase = (wsId: string, projId: string, issueId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}/issues/${issueId}/custom-fields`;

export const customFieldKeys = {
  defs: (wsId: string, projId: string) => ["custom-fields", wsId, projId, "defs"] as const,
  values: (wsId: string, projId: string, issueId: string) =>
    ["custom-fields", wsId, projId, "issue", issueId] as const,
};

export function fetchFieldDefs(wsId: string, projId: string) {
  return api.getData<CustomFieldDef[]>(defsBase(wsId, projId));
}

export function createFieldDef(wsId: string, projId: string, payload: CreateFieldDefPayload) {
  return api.postData<CustomFieldDef>(defsBase(wsId, projId), payload);
}

export function updateFieldDef(
  wsId: string,
  projId: string,
  fieldId: string,
  payload: Partial<Pick<CreateFieldDefPayload, "name" | "options" | "is_required" | "position">>
) {
  return api.patchData<CustomFieldDef>(`${defsBase(wsId, projId)}/${fieldId}`, payload);
}

export function deleteFieldDef(wsId: string, projId: string, fieldId: string) {
  return api.delete<void>(`${defsBase(wsId, projId)}/${fieldId}`);
}

export function fetchIssueFieldValues(wsId: string, projId: string, issueId: string) {
  return api.getData<IssueCustomFieldValue[]>(valuesBase(wsId, projId, issueId));
}

export async function upsertIssueFieldValues(
  wsId: string,
  projId: string,
  issueId: string,
  values: UpsertFieldValueEntry[]
) {
  const res = await api.put<{ data: IssueCustomFieldValue[] }>(
    valuesBase(wsId, projId, issueId),
    { values }
  );
  return res.data;
}

export function deleteIssueFieldValue(
  wsId: string,
  projId: string,
  issueId: string,
  fieldId: string
) {
  return api.delete<void>(`${valuesBase(wsId, projId, issueId)}/${fieldId}`);
}

export function useCustomFieldsT(): CustomFieldsTFn {
  const { t } = useTranslation("customFields" as never);
  return t as unknown as CustomFieldsTFn;
}
