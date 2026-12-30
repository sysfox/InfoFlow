import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  AutomationLog,
  AutomationRule,
  AutomationsTFn,
  AutomationTestResult,
  CreateRulePayload,
} from "./types";

const base = (wsId: string) => `/api/v1/workspaces/${wsId}/automations`;

export const automationKeys = {
  all: (wsId: string) => ["automations", wsId] as const,
  list: (wsId: string) => ["automations", wsId, "list"] as const,
  logs: (wsId: string, ruleId: string) => ["automations", wsId, ruleId, "logs"] as const,
};

export function fetchAutomations(wsId: string) {
  return api.getData<AutomationRule[]>(base(wsId));
}

export function createAutomation(wsId: string, payload: CreateRulePayload) {
  return api.postData<AutomationRule>(base(wsId), payload);
}

export function updateAutomation(
  wsId: string,
  ruleId: string,
  payload: Partial<CreateRulePayload>
) {
  return api.patchData<AutomationRule>(`${base(wsId)}/${ruleId}`, payload);
}

export function deleteAutomation(wsId: string, ruleId: string) {
  return api.delete<void>(`${base(wsId)}/${ruleId}`);
}

export function toggleAutomation(wsId: string, ruleId: string, isEnabled?: boolean) {
  return api.postData<AutomationRule>(`${base(wsId)}/${ruleId}/toggle`, {
    is_enabled: isEnabled,
  });
}

export function testAutomation(
  wsId: string,
  ruleId: string,
  sampleData: Record<string, unknown> = {}
) {
  return api.postData<AutomationTestResult>(`${base(wsId)}/${ruleId}/test`, {
    data: sampleData,
  });
}

export function fetchAutomationLogs(wsId: string, ruleId: string) {
  return api.getList<AutomationLog>(`${base(wsId)}/${ruleId}/logs`, { limit: 100 });
}

export function useAutomationsT(): AutomationsTFn {
  const { t } = useTranslation("automations" as never);
  return t as unknown as AutomationsTFn;
}
