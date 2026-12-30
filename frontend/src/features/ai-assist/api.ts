import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  AiAssistTFn,
  AISettingsView,
  AIStatusView,
  DraftUpdatePayload,
  DraftUpdateResult,
  ExtractActionsPayload,
  ExtractActionsResult,
  SummarizePagePayload,
  SummarizePageResult,
  TestAIConnectionResult,
  UpdateAISettingsPayload,
} from "./types";

export const aiAssistKeys = {
  status: (wsId: string) => ["aiAssist", "status", wsId] as const,
  settings: () => ["aiAssist", "adminSettings"] as const,
};

export function fetchAIStatus(wsId: string) {
  return api.getData<AIStatusView>(`/api/v1/workspaces/${wsId}/ai/status`);
}

export function fetchAISettings() {
  return api.getData<AISettingsView>("/api/v1/admin/ai-settings");
}

export function updateAISettings(payload: UpdateAISettingsPayload) {
  return api.patchData<AISettingsView>("/api/v1/admin/ai-settings", payload);
}

export function testAIConnection() {
  return api.postData<TestAIConnectionResult>("/api/v1/admin/ai-settings/test");
}

export function summarizePage(wsId: string, payload: SummarizePagePayload) {
  return api.postData<SummarizePageResult>(
    `/api/v1/workspaces/${wsId}/ai/summarize-page`,
    payload
  );
}

export function extractActions(wsId: string, payload: ExtractActionsPayload) {
  return api.postData<ExtractActionsResult>(
    `/api/v1/workspaces/${wsId}/ai/extract-actions`,
    payload
  );
}

export function draftUpdate(wsId: string, payload: DraftUpdatePayload) {
  return api.postData<DraftUpdateResult>(
    `/api/v1/workspaces/${wsId}/ai/draft-update`,
    payload
  );
}

export function useAiAssistT(): AiAssistTFn {
  const { t } = useTranslation("aiAssist" as never);
  return t as unknown as AiAssistTFn;
}
