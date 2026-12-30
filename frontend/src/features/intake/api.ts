import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreateIntakeFormPayload,
  CreateIntakePayload,
  IntakeForm,
  IntakeItem,
  IntakeStatus,
  IntakeTFn,
  PublicIntakeForm,
  SubmitPublicIntakePayload,
  UpdateIntakeFormPayload,
} from "./types";

const projectBase = (wsId: string, projId: string) =>
  `/api/v1/workspaces/${wsId}/projects/${projId}`;

export const intakeKeys = {
  all: (wsId: string, projId: string) => ["intake", wsId, projId] as const,
  list: (wsId: string, projId: string, status?: IntakeStatus) =>
    ["intake", wsId, projId, "list", status ?? "all"] as const,
  forms: (wsId: string, projId: string) => ["intake", wsId, projId, "forms"] as const,
  publicForm: (token: string) => ["intake", "public", token] as const,
};

export async function fetchIntakeItems(
  wsId: string,
  projId: string,
  status?: IntakeStatus
): Promise<IntakeItem[]> {
  const res = await api.get<{ data?: IntakeItem[] }>(
    `${projectBase(wsId, projId)}/intake`,
    { status, limit: 200 }
  );
  return Array.isArray(res?.data) ? res.data : [];
}

export function createIntakeItem(wsId: string, projId: string, payload: CreateIntakePayload) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake`, payload);
}

export function acceptIntakeItem(wsId: string, projId: string, intakeId: string) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake/${intakeId}/accept`, {});
}

export function declineIntakeItem(wsId: string, projId: string, intakeId: string) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake/${intakeId}/decline`, {});
}

export function duplicateIntakeItem(
  wsId: string,
  projId: string,
  intakeId: string,
  duplicateOfIssueId: string
) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake/${intakeId}/duplicate`, {
    duplicate_of_issue_id: duplicateOfIssueId,
  });
}

export function snoozeIntakeItem(
  wsId: string,
  projId: string,
  intakeId: string,
  snoozedUntil: string
) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake/${intakeId}/snooze`, {
    snoozed_until: snoozedUntil,
  });
}

export function reopenIntakeItem(wsId: string, projId: string, intakeId: string) {
  return api.postData<IntakeItem>(`${projectBase(wsId, projId)}/intake/${intakeId}/reopen`, {});
}

export function deleteIntakeItem(wsId: string, projId: string, intakeId: string) {
  return api.delete<void>(`${projectBase(wsId, projId)}/intake/${intakeId}`);
}

export async function fetchIntakeForms(wsId: string, projId: string): Promise<IntakeForm[]> {
  const res = await api.get<{ data?: IntakeForm[] }>(
    `${projectBase(wsId, projId)}/intake-forms`
  );
  return Array.isArray(res?.data) ? res.data : [];
}

export function createIntakeForm(wsId: string, projId: string, payload: CreateIntakeFormPayload) {
  return api.postData<IntakeForm>(`${projectBase(wsId, projId)}/intake-forms`, payload);
}

export function updateIntakeForm(
  wsId: string,
  projId: string,
  formId: string,
  payload: UpdateIntakeFormPayload
) {
  return api.patchData<IntakeForm>(`${projectBase(wsId, projId)}/intake-forms/${formId}`, payload);
}

export function deleteIntakeForm(wsId: string, projId: string, formId: string) {
  return api.delete<void>(`${projectBase(wsId, projId)}/intake-forms/${formId}`);
}

export function fetchPublicIntakeForm(token: string) {
  return api.getData<PublicIntakeForm>(`/api/v1/intake/forms/${encodeURIComponent(token)}`);
}

export function submitPublicIntakeForm(token: string, payload: SubmitPublicIntakePayload) {
  return api.postData<IntakeItem>(
    `/api/v1/intake/forms/${encodeURIComponent(token)}/submit`,
    payload
  );
}

export function buildPublicFormUrl(form: IntakeForm): string | null {
  if (form.public_url) return form.public_url;
  if (!form.token) return null;
  if (typeof window === "undefined") return `/intake/${form.token}`;
  return `${window.location.origin}/intake/${form.token}`;
}

export function useIntakeT(): IntakeTFn {
  const { t } = useTranslation("intake" as never);
  return t as unknown as IntakeTFn;
}
