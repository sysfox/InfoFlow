import { useEffect, useId, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, KeyRound, PlugZap, Sparkles, Trash2 } from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, Input, SkeletonRow, cn } from "../../components/ui";
import {
  aiAssistKeys,
  fetchAISettings,
  testAIConnection,
  updateAISettings,
  useAiAssistT,
} from "./api";
import type { AIProvider, AISettingsView, TestAIConnectionResult } from "./types";

const PROVIDERS: AIProvider[] = [
  "openai_compatible",
  "openai",
  "anthropic",
  "ollama",
  "custom",
];

interface FormState {
  enabled: boolean;
  provider: AIProvider;
  base_url: string;
  model: string;
  api_key: string;
  clear_api_key: boolean;
  temperature: number;
  max_tokens: number;
  timeout_sec: number;
  allow_issue_assist: boolean;
  allow_page_assist: boolean;
  allow_triage_assist: boolean;
  allow_standup_summary: boolean;
}

function toForm(view: AISettingsView): FormState {
  return {
    enabled: view.enabled,
    provider: view.provider,
    base_url: view.base_url,
    model: view.model,
    api_key: "",
    clear_api_key: false,
    temperature: view.temperature,
    max_tokens: view.max_tokens,
    timeout_sec: view.timeout_sec,
    allow_issue_assist: view.allow_issue_assist,
    allow_page_assist: view.allow_page_assist,
    allow_triage_assist: view.allow_triage_assist,
    allow_standup_summary: view.allow_standup_summary,
  };
}

export interface AiSettingsPanelProps {
  className?: string;
}

export function AiSettingsPanel({ className }: AiSettingsPanelProps) {
  const t = useAiAssistT();
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [form, setForm] = useState<FormState | null>(null);
  const [saveMessage, setSaveMessage] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<TestAIConnectionResult | null>(null);

  const settingsQuery = useQuery({
    queryKey: aiAssistKeys.settings(),
    queryFn: fetchAISettings,
    retry: (count, err) => {
      if (err instanceof ApiError && (err.status === 401 || err.status === 403)) return false;
      return count < 1;
    },
  });

  useEffect(() => {
    if (settingsQuery.data && !form) {
      setForm(toForm(settingsQuery.data));
    }
  }, [settingsQuery.data, form]);

  const saveMutation = useMutation({
    mutationFn: (state: FormState) =>
      updateAISettings({
        enabled: state.enabled,
        provider: state.provider,
        base_url: state.base_url.trim(),
        model: state.model.trim(),
        api_key: state.api_key.trim() || undefined,
        clear_api_key: state.clear_api_key || undefined,
        temperature: Number(state.temperature),
        max_tokens: Number(state.max_tokens),
        timeout_sec: Number(state.timeout_sec),
        allow_issue_assist: state.allow_issue_assist,
        allow_page_assist: state.allow_page_assist,
        allow_triage_assist: state.allow_triage_assist,
        allow_standup_summary: state.allow_standup_summary,
      }),
    onSuccess: (updated) => {
      queryClient.setQueryData(aiAssistKeys.settings(), updated);
      setForm(toForm(updated));
      setSaveError(null);
      setSaveMessage(t("saved"));
      void queryClient.invalidateQueries({ queryKey: ["aiAssist", "status"] });
    },
    onError: (err) => {
      setSaveMessage(null);
      setSaveError(err instanceof Error ? err.message : t("saveError"));
    },
  });

  const testMutation = useMutation({
    mutationFn: testAIConnection,
    onSuccess: (res) => {
      setTestResult(res);
    },
    onError: (err) => {
      setTestResult({
        ok: false,
        latency_ms: 0,
        model: form?.model ?? "",
        error: err instanceof Error ? err.message : t("requestError"),
      });
    },
  });

  if (settingsQuery.isLoading) {
    return (
      <div className={cn("flex flex-col gap-2", className)}>
        <SkeletonRow />
        <SkeletonRow />
      </div>
    );
  }

  if (settingsQuery.isError) {
    const isForbidden =
      settingsQuery.error instanceof ApiError && settingsQuery.error.status === 403;
    return (
      <div className={cn("rounded-lg border border-subtle bg-layer-1 p-4 text-13", className)}>
        <p className="text-danger-primary">
          {isForbidden ? t("adminRequired") : t("loadError")}
        </p>
      </div>
    );
  }

  if (!form || !settingsQuery.data) {
    return null;
  }

  const current = settingsQuery.data;

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setSaveMessage(null);
    setTestResult(null);
    saveMutation.mutate(form);
  };

  return (
    <form
      onSubmit={handleSubmit}
      className={cn(
        "flex flex-col gap-4 rounded-xl border border-subtle bg-surface-1 p-4",
        className
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-15 font-semibold text-primary">
          <Sparkles className="h-4 w-4 text-accent-primary" />
          <span>{t("settingsTitle")}</span>
          <Badge variant={form.enabled ? "success" : "neutral"} size="sm">
            {form.enabled ? t("enabled") : t("disabled")}
          </Badge>
        </div>
        <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
          <input
            type="checkbox"
            checked={form.enabled}
            onChange={(e) => setForm((p) => (p ? { ...p, enabled: e.target.checked } : p))}
            className="h-4 w-4"
          />
          <span>{t("enabled")}</span>
        </label>
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label
          htmlFor={`${idPrefix}-provider`}
          className="flex flex-col gap-1.5 text-12 font-medium text-secondary"
        >
          {t("provider")}
          <select
            id={`${idPrefix}-provider`}
            aria-label={t("provider")}
            value={form.provider}
            onChange={(e) =>
              setForm((p) => (p ? { ...p, provider: e.target.value as AIProvider } : p))
            }
            className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
          >
            {PROVIDERS.map((prov) => (
              <option key={prov} value={prov}>
                {t(`providers.${prov}`)}
              </option>
            ))}
          </select>
        </label>

        <Input
          id={`${idPrefix}-model`}
          label={t("model")}
          value={form.model}
          onChange={(e) => setForm((p) => (p ? { ...p, model: e.target.value } : p))}
          placeholder={t("modelPlaceholder")}
        />
      </div>

      <Input
        id={`${idPrefix}-base-url`}
        label={t("baseUrl")}
        value={form.base_url}
        onChange={(e) => setForm((p) => (p ? { ...p, base_url: e.target.value } : p))}
        placeholder={t("baseUrlPlaceholder")}
        className="font-mono"
      />

      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between gap-2">
          <label
            htmlFor={`${idPrefix}-api-key`}
            className="text-12 font-medium text-secondary"
          >
            {t("apiKey")}
          </label>
          {current.has_api_key && !form.clear_api_key && (
            <div className="flex items-center gap-2">
              <span className="inline-flex items-center gap-1 font-mono text-11 text-tertiary">
                <KeyRound className="h-3 w-3" />
                {t("apiKeyConfigured", { hint: current.api_key_hint || "****" })}
              </span>
              <Button
                variant="ghost"
                size="xs"
                onClick={() =>
                  setForm((p) => (p ? { ...p, api_key: "", clear_api_key: true } : p))
                }
                className="text-danger-primary"
              >
                <Trash2 className="h-3 w-3" />
                {t("clearKey")}
              </Button>
            </div>
          )}
        </div>
        <Input
          id={`${idPrefix}-api-key`}
          type="password"
          value={form.api_key}
          onChange={(e) =>
            setForm((p) =>
              p ? { ...p, api_key: e.target.value, clear_api_key: false } : p
            )
          }
          placeholder={t("apiKeyPlaceholder")}
          autoComplete="new-password"
        />
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <Input
          id={`${idPrefix}-temperature`}
          label={t("temperature")}
          type="number"
          step="0.1"
          min={0}
          max={2}
          value={form.temperature}
          onChange={(e) =>
            setForm((p) => (p ? { ...p, temperature: Number(e.target.value) } : p))
          }
        />
        <Input
          id={`${idPrefix}-max-tokens`}
          label={t("maxTokens")}
          type="number"
          min={64}
          max={32768}
          value={form.max_tokens}
          onChange={(e) =>
            setForm((p) => (p ? { ...p, max_tokens: Number(e.target.value) } : p))
          }
        />
        <Input
          id={`${idPrefix}-timeout-sec`}
          label={t("timeoutSec")}
          type="number"
          min={5}
          max={180}
          value={form.timeout_sec}
          onChange={(e) =>
            setForm((p) => (p ? { ...p, timeout_sec: Number(e.target.value) } : p))
          }
        />
      </div>

      <div className="flex flex-col gap-2">
        <span className="text-12 font-medium text-secondary">{t("features")}</span>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
            <input
              type="checkbox"
              checked={form.allow_page_assist}
              onChange={(e) =>
                setForm((p) => (p ? { ...p, allow_page_assist: e.target.checked } : p))
              }
              className="h-4 w-4"
            />
            <span>{t("allowPage")}</span>
          </label>
          <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
            <input
              type="checkbox"
              checked={form.allow_issue_assist}
              onChange={(e) =>
                setForm((p) => (p ? { ...p, allow_issue_assist: e.target.checked } : p))
              }
              className="h-4 w-4"
            />
            <span>{t("allowIssue")}</span>
          </label>
          <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
            <input
              type="checkbox"
              checked={form.allow_triage_assist}
              onChange={(e) =>
                setForm((p) => (p ? { ...p, allow_triage_assist: e.target.checked } : p))
              }
              className="h-4 w-4"
            />
            <span>{t("allowTriage")}</span>
          </label>
          <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
            <input
              type="checkbox"
              checked={form.allow_standup_summary}
              onChange={(e) =>
                setForm((p) =>
                  p ? { ...p, allow_standup_summary: e.target.checked } : p
                )
              }
              className="h-4 w-4"
            />
            <span>{t("allowStandup")}</span>
          </label>
        </div>
      </div>

      {saveError && <p className="text-12 text-danger-primary">{saveError}</p>}
      {saveMessage && (
        <p className="inline-flex items-center gap-1 text-12 text-success-primary">
          <Check className="h-3.5 w-3.5" />
          {saveMessage}
        </p>
      )}
      {testResult && (
        <p
          className={cn(
            "text-12",
            testResult.ok ? "text-success-primary" : "text-danger-primary"
          )}
        >
          {testResult.ok
            ? t("testOk", { ms: testResult.latency_ms, model: testResult.model })
            : t("testFailed", { error: testResult.error ?? "" })}
        </p>
      )}

      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-subtle pt-3">
        <Button
          variant="outline"
          size="sm"
          loading={testMutation.isPending}
          onClick={() => {
            setTestResult(null);
            testMutation.mutate();
          }}
        >
          <PlugZap className="h-3.5 w-3.5" />
          {t("test")}
        </Button>
        <Button
          type="submit"
          variant="primary"
          size="sm"
          loading={saveMutation.isPending}
        >
          {t("save")}
        </Button>
      </div>
    </form>
  );
}
