import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  ChevronDown,
  ChevronRight,
  PlugZap,
  RefreshCw,
  Save,
  Trash2,
  Undo2,
} from "lucide-react";
import { api, ApiError } from "../../../api/client";
import type {
  CdnAuthMode,
  ModerationTestResult,
  StorageMigrationStatus,
  StorageProvider,
  StoragePublicSettings,
  StorageSettingsInput,
  StorageSettingsResponse,
  StorageTestResult,
} from "../../../types/api";
import { Badge, Button, Input, Modal, Spinner } from "../../../components/ui";
import { SettingsCard, SettingsNotice, ToggleSwitch } from "../SettingsComponents";

const CORS_SNIPPET = `[
  {
    "AllowedOrigin": ["https://your-infoflow-domain.example.com"],
    "AllowedMethod": ["PUT", "GET", "HEAD"],
    "AllowedHeader": ["*"],
    "ExposeHeader": ["ETag"],
    "MaxAgeSeconds": 600
  }
]`;

const LIFECYCLE_SNIPPET = `{
  "Rules": [
    {
      "ID": "abort-incomplete-multipart-1d",
      "Status": "Enabled",
      "Filter": { "Prefix": "" },
      "AbortIncompleteMultipartUpload": { "DaysAfterInitiation": 1 }
    }
  ]
}`;

const CDN_AUTH_MODES: readonly CdnAuthMode[] = [
  "edgeone_type_a",
  "edgeone_type_d",
  "presigned_s3",
];

interface FormState {
  enabled: boolean;
  provider: StorageProvider;
  endpoint: string;
  region: string;
  bucket: string;
  key_prefix: string;
  force_path_style: boolean;
  access_key_id: string;
  secret_access_key: string;
  clear_access_key: boolean;
  clear_secret_key: boolean;
  cdn_base_url: string;
  cdn_auth_mode: CdnAuthMode;
  cdn_auth_key: string;
  clear_cdn_auth_key: boolean;
  cdn_auth_param: string;
  cdn_ts_param: string;
  cdn_url_ttl_sec: string;
  upload_url_ttl_sec: string;
  output_archive_enabled: boolean;
  output_max_archive_mb: string;
  output_max_archive_files: string;
  retention_days: string;
  moderation_enabled: boolean;
  moderation_biz_type: string;
  moderation_block_suspect: boolean;
  moderation_fail_open: boolean;
  moderation_timeout_sec: string;
}

function normalizeAuthMode(mode?: string): CdnAuthMode {
  if (mode === "edgeone_type_a" || mode === "edgeone_type_d" || mode === "presigned_s3") {
    return mode;
  }
  return "presigned_s3";
}

function toFormState(s: StoragePublicSettings): FormState {
  return {
    enabled: Boolean(s.enabled),
    provider: s.provider === "s3" ? "s3" : "cos",
    endpoint: s.endpoint ?? "",
    region: s.region ?? "",
    bucket: s.bucket ?? "",
    key_prefix: s.key_prefix ?? "",
    force_path_style: Boolean(s.force_path_style),
    access_key_id: "",
    secret_access_key: "",
    clear_access_key: false,
    clear_secret_key: false,
    cdn_base_url: s.cdn_base_url ?? "",
    cdn_auth_mode: normalizeAuthMode(s.cdn_auth_mode),
    cdn_auth_key: "",
    clear_cdn_auth_key: false,
    cdn_auth_param: s.cdn_auth_param || "sign",
    cdn_ts_param: s.cdn_ts_param || "t",
    cdn_url_ttl_sec: String(s.cdn_url_ttl_sec ?? 600),
    upload_url_ttl_sec: String(s.upload_url_ttl_sec ?? 900),
    output_archive_enabled: s.output_archive_enabled !== false,
    output_max_archive_mb: String(s.output_max_archive_mb ?? 1024),
    output_max_archive_files: String(s.output_max_archive_files ?? 1000),
    retention_days: String(s.retention_days ?? 30),
    moderation_enabled: Boolean(s.moderation_enabled),
    moderation_biz_type: s.moderation_biz_type ?? "",
    moderation_block_suspect: s.moderation_block_suspect !== false,
    moderation_fail_open: Boolean(s.moderation_fail_open),
    moderation_timeout_sec: String(s.moderation_timeout_sec ?? 5),
  };
}

function buildInputPayload(form: FormState, force?: boolean): StorageSettingsInput {
  const payload: StorageSettingsInput = {
    enabled: form.enabled,
    provider: form.provider,
    endpoint: form.endpoint.trim(),
    region: form.region.trim(),
    bucket: form.bucket.trim(),
    key_prefix: form.key_prefix.trim(),
    force_path_style: form.force_path_style,
    cdn_base_url: form.cdn_base_url.trim(),
    cdn_auth_mode: form.cdn_auth_mode,
    cdn_auth_param: form.cdn_auth_param.trim() || "sign",
    cdn_ts_param: form.cdn_ts_param.trim() || "t",
    cdn_url_ttl_sec: Number(form.cdn_url_ttl_sec) || 600,
    upload_url_ttl_sec: Number(form.upload_url_ttl_sec) || 900,
    output_archive_enabled: form.output_archive_enabled,
    output_max_archive_mb: Number(form.output_max_archive_mb) || 1024,
    output_max_archive_files: Number(form.output_max_archive_files) || 1000,
    retention_days: Number(form.retention_days),
    moderation_enabled: form.moderation_enabled,
    moderation_biz_type: form.moderation_biz_type.trim(),
    moderation_block_suspect: form.moderation_block_suspect,
    moderation_fail_open: form.moderation_fail_open,
    moderation_timeout_sec: Number(form.moderation_timeout_sec) || 5,
  };

  if (form.clear_access_key) {
    payload.clear_access_key = true;
  } else if (form.access_key_id.trim()) {
    payload.access_key_id = form.access_key_id.trim();
  }

  if (form.clear_secret_key) {
    payload.clear_secret_key = true;
  } else if (form.secret_access_key.trim()) {
    payload.secret_access_key = form.secret_access_key.trim();
  }

  if (form.clear_cdn_auth_key) {
    payload.clear_cdn_auth_key = true;
  } else if (form.cdn_auth_key.trim()) {
    payload.cdn_auth_key = form.cdn_auth_key.trim();
  }

  if (force) {
    payload.force = true;
  }

  return payload;
}

function isForceRequiredError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 409) return true;
  const code = (err.code || "").toUpperCase();
  const msg = (err.message || "").toLowerCase();
  return (
    code === "STORAGE_S3_OBJECTS_EXIST" ||
    code.includes("FORCE_REQUIRED") ||
    code.includes("IN_USE") ||
    msg.includes("force=true")
  );
}

const KNOWN_USAGE_KEYS = [
  "attachments",
  "avatars",
  "compute_bundles",
  "compute_outputs",
  "backups",
  "releases",
  "reports",
] as const;

export function StorageSection() {
  const { t } = useTranslation("settings");
  const queryClient = useQueryClient();

  const [form, setForm] = useState<FormState | null>(null);
  const [saveError, setSaveError] = useState("");
  const [saveSuccess, setSaveSuccess] = useState("");
  const [testResult, setTestResult] = useState<StorageTestResult | null>(null);
  const [testError, setTestError] = useState("");
  const [moderationTestResult, setModerationTestResult] = useState<ModerationTestResult | null>(null);
  const [moderationTestError, setModerationTestError] = useState("");
  const [forceModalOpen, setForceModalOpen] = useState(false);
  const [pendingPayload, setPendingPayload] = useState<StorageSettingsInput | null>(null);
  const [helpOpen, setHelpOpen] = useState(false);
  const [dryRun, setDryRun] = useState(false);
  const [deleteLocal, setDeleteLocal] = useState(false);
  const [migrateError, setMigrateError] = useState("");

  const settingsQuery = useQuery({
    queryKey: ["admin", "storage", "settings"],
    queryFn: () => api.getData<StorageSettingsResponse>("/api/v1/admin/storage/settings"),
  });

  const migrateStatusQuery = useQuery({
    queryKey: ["admin", "storage", "migrate-local"],
    queryFn: () => api.getData<StorageMigrationStatus>("/api/v1/admin/storage/migrate-local"),
    refetchInterval: (query) => (query.state.data?.status === "running" ? 2_000 : false),
    retry: false,
  });

  useEffect(() => {
    if (settingsQuery.data?.settings && form === null) {
      setForm(toFormState(settingsQuery.data.settings));
    }
  }, [settingsQuery.data, form]);

  const saved = settingsQuery.data?.settings ?? null;
  const usage = settingsQuery.data?.usage ?? {};

  const s3ObjectCount = useMemo(() => {
    let total = 0;
    for (const [k, v] of Object.entries(usage)) {
      if (k !== "attachments_local" && Number.isFinite(v)) {
        total += v;
      }
    }
    return total;
  }, [usage]);

  const isDirty = useMemo(() => {
    if (!form || !saved) return false;
    const base = toFormState(saved);
    return JSON.stringify(form) !== JSON.stringify(base);
  }, [form, saved]);

  const saveMutation = useMutation({
    mutationFn: (payload: StorageSettingsInput) =>
      api.patchData<StorageSettingsResponse>("/api/v1/admin/storage/settings", payload),
    onSuccess: (res) => {
      queryClient.setQueryData(["admin", "storage", "settings"], res);
      setForm(toFormState(res.settings));
      setSaveError("");
      setSaveSuccess(t("storage.saved"));
      setForceModalOpen(false);
      setPendingPayload(null);
    },
    onError: (err, variables) => {
      setSaveSuccess("");
      if (!variables.force && isForceRequiredError(err)) {
        setPendingPayload(variables);
        setForceModalOpen(true);
        return;
      }
      setSaveError(err instanceof ApiError ? err.message : t("storage.saveFailed"));
    },
  });

  const testMutation = useMutation({
    mutationFn: (payload: StorageSettingsInput) =>
      api.postData<StorageTestResult>("/api/v1/admin/storage/test", payload),
    onSuccess: (res) => {
      setTestError("");
      setTestResult(res);
    },
    onError: (err) => {
      setTestResult(null);
      setTestError(err instanceof ApiError ? err.message : t("storage.testFailed"));
    },
  });

  const testModerationMutation = useMutation({
    mutationFn: (payload: StorageSettingsInput) =>
      api.postData<ModerationTestResult>("/api/v1/admin/storage/test-moderation", payload),
    onSuccess: (res) => {
      setModerationTestError("");
      setModerationTestResult(res);
    },
    onError: (err) => {
      setModerationTestResult(null);
      setModerationTestError(
        err instanceof ApiError ? err.message : t("storage.moderation.testFailed")
      );
    },
  });

  const migrateMutation = useMutation({
    mutationFn: () =>
      api.postData<StorageMigrationStatus>("/api/v1/admin/storage/migrate-local", {
        dry_run: dryRun,
        delete_local: deleteLocal,
      }),
    onSuccess: (res) => {
      setMigrateError("");
      queryClient.setQueryData(["admin", "storage", "migrate-local"], res);
      void queryClient.invalidateQueries({ queryKey: ["admin", "storage", "settings"] });
    },
    onError: (err) => {
      setMigrateError(err instanceof ApiError ? err.message : t("storage.migrateFailed"));
    },
  });

  const handleSave = (e: FormEvent) => {
    e.preventDefault();
    if (!form || !saved) return;
    setSaveError("");
    setSaveSuccess("");
    const payload = buildInputPayload(form);
    const destructiveChange =
      s3ObjectCount > 0 &&
      (Boolean(payload.clear_access_key) ||
        Boolean(payload.clear_secret_key) ||
        (saved.bucket && payload.bucket !== saved.bucket));
    if (destructiveChange) {
      setPendingPayload(payload);
      setForceModalOpen(true);
      return;
    }
    saveMutation.mutate(payload);
  };

  const handleTest = () => {
    if (!form) return;
    setTestError("");
    setTestResult(null);
    testMutation.mutate(buildInputPayload(form));
  };

  const handleTestModeration = () => {
    if (!form) return;
    setModerationTestError("");
    setModerationTestResult(null);
    testModerationMutation.mutate(buildInputPayload(form));
  };

  const updateField = <K extends keyof FormState>(key: K, value: FormState[K]) => {
    setSaveSuccess("");
    setForm((prev) => (prev ? { ...prev, [key]: value } : prev));
  };

  if (settingsQuery.isLoading || (!form && settingsQuery.isSuccess)) {
    return (
      <div className="flex justify-center py-12">
        <Spinner size="md" />
      </div>
    );
  }

  if (settingsQuery.isError || !settingsQuery.data || !saved || !form) {
    return (
      <SettingsNotice variant="danger">
        {settingsQuery.error instanceof ApiError
          ? settingsQuery.error.message
          : t("storage.loadFailed")}
      </SettingsNotice>
    );
  }

  const { effective_mode, signing_secret_persistent } = settingsQuery.data;
  const readFallbackActive =
    !saved.enabled &&
    Boolean(saved.bucket) &&
    saved.access_key_id_configured &&
    saved.secret_access_key_configured;
  const usageEntries = [
    ...KNOWN_USAGE_KEYS.filter((k) => k in usage).map((k) => [k, usage[k]] as const),
    ...Object.entries(usage).filter(
      ([k]) => !(KNOWN_USAGE_KEYS as readonly string[]).includes(k)
    ),
  ];

  const selectClass =
    "w-full h-9 rounded-md border border-subtle bg-surface-1 px-3 text-13 text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle";

  const migration = migrateStatusQuery.data;

  return (
    <div className="space-y-6">
      {!signing_secret_persistent && (
        <SettingsNotice
          variant="warning"
          title={t("storage.signingSecretWarningTitle")}
        >
          {t("storage.signingSecretWarning")}
        </SettingsNotice>
      )}

      {/* Status & usage */}
      <SettingsCard
        title={t("storage.statusTitle")}
        actions={
          <div className="flex items-center gap-2">
            <Badge variant={effective_mode === "s3" ? "accent" : "neutral"} size="md">
              {effective_mode === "s3" ? t("storage.modeS3") : t("storage.modeLocal")}
            </Badge>
            {readFallbackActive && (
              <Badge variant="info" size="sm">
                {t("storage.readFallbackBadge")}
              </Badge>
            )}
            <Button
              variant="ghost"
              size="icon"
              aria-label={t("common.reset")}
              onClick={() => void settingsQuery.refetch()}
            >
              <RefreshCw className="h-3.5 w-3.5" />
            </Button>
          </div>
        }
      >
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          {usageEntries.length === 0
            ? KNOWN_USAGE_KEYS.map((key) => (
                <div
                  key={key}
                  className="rounded-lg border border-subtle bg-layer-1/60 px-3 py-2.5"
                >
                  <div className="text-11 text-tertiary">{t(`storage.usage.${key}`)}</div>
                  <div className="mt-0.5 font-code text-16 font-semibold text-primary">0</div>
                </div>
              ))
            : usageEntries.map(([key, count]) => (
                <div
                  key={key}
                  className="rounded-lg border border-subtle bg-layer-1/60 px-3 py-2.5"
                >
                  <div className="text-11 text-tertiary">
                    {t(`storage.usage.${key}`, { defaultValue: key })}
                  </div>
                  <div className="mt-0.5 font-code text-16 font-semibold text-primary">
                    {count}
                  </div>
                </div>
              ))}
        </div>
      </SettingsCard>

      {/* Main configuration form */}
      <form onSubmit={handleSave}>
        <SettingsCard
          title={t("storage.cardTitle")}
          actions={
            <Badge variant="neutral" size="sm">
              {t("storage.instanceBadge")}
            </Badge>
          }
          footer={
            <div className="flex w-full flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  loading={testMutation.isPending}
                  onClick={handleTest}
                >
                  <PlugZap className="h-3.5 w-3.5" />
                  <span>{t("storage.testButton")}</span>
                </Button>
              </div>
              <div className="flex items-center gap-2">
                {isDirty && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setForm(toFormState(saved));
                      setSaveError("");
                      setSaveSuccess("");
                    }}
                  >
                    {t("common.reset")}
                  </Button>
                )}
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  loading={saveMutation.isPending}
                  disabled={!isDirty}
                >
                  <Save className="h-3.5 w-3.5" />
                  <span>{t("storage.saveButton")}</span>
                </Button>
              </div>
            </div>
          }
        >
          <div className="space-y-6">
            <ToggleSwitch
              id="storage-enabled"
              checked={form.enabled}
              onChange={(next) => updateField("enabled", next)}
              label={t("storage.enabledLabel")}
            />

            {/* Bucket & endpoint */}
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div className="space-y-1.5">
                <label htmlFor="storage-provider" className="block text-12 font-medium text-secondary">
                  {t("storage.providerLabel")}
                </label>
                <select
                  id="storage-provider"
                  value={form.provider}
                  onChange={(e) => updateField("provider", e.target.value as StorageProvider)}
                  className={selectClass}
                >
                  <option value="cos">{t("storage.providerCos")}</option>
                  <option value="s3">{t("storage.providerS3")}</option>
                </select>
              </div>

              <Input
                id="storage-region"
                label={t("storage.regionLabel")}
                placeholder={t("storage.regionPlaceholder")}
                value={form.region}
                onChange={(e) => updateField("region", e.target.value)}
                className="font-code"
              />

              <Input
                id="storage-endpoint"
                label={t("storage.endpointLabel")}
                placeholder={t("storage.endpointPlaceholder")}
                value={form.endpoint}
                onChange={(e) => updateField("endpoint", e.target.value)}
                className="font-code"
              />

              <Input
                id="storage-bucket"
                label={t("storage.bucketLabel")}
                placeholder={t("storage.bucketPlaceholder")}
                value={form.bucket}
                onChange={(e) => updateField("bucket", e.target.value)}
                className="font-code"
              />

              <Input
                id="storage-key-prefix"
                label={t("storage.keyPrefixLabel")}
                placeholder={t("storage.keyPrefixPlaceholder")}
                value={form.key_prefix}
                onChange={(e) => updateField("key_prefix", e.target.value)}
                className="font-code"
              />

              <div className="flex items-end pb-1">
                <ToggleSwitch
                  id="storage-force-path-style"
                  checked={form.force_path_style}
                  onChange={(next) => updateField("force_path_style", next)}
                  label={t("storage.forcePathStyleLabel")}
                />
              </div>
            </div>

            {/* Credentials */}
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 border-t border-subtle pt-5">
              <MaskedSecretField
                id="storage-access-key"
                label={t("storage.accessKeyLabel")}
                value={form.access_key_id}
                maskedValue={saved.access_key_id_masked}
                configured={saved.access_key_id_configured}
                markedForClear={form.clear_access_key}
                onChange={(v) => updateField("access_key_id", v)}
                onToggleClear={() =>
                  setForm((prev) =>
                    prev
                      ? {
                          ...prev,
                          clear_access_key: !prev.clear_access_key,
                          access_key_id: "",
                        }
                      : prev
                  )
                }
                inputType="text"
              />
              <MaskedSecretField
                id="storage-secret-key"
                label={t("storage.secretKeyLabel")}
                value={form.secret_access_key}
                maskedValue={saved.secret_access_key_masked}
                configured={saved.secret_access_key_configured}
                markedForClear={form.clear_secret_key}
                onChange={(v) => updateField("secret_access_key", v)}
                onToggleClear={() =>
                  setForm((prev) =>
                    prev
                      ? {
                          ...prev,
                          clear_secret_key: !prev.clear_secret_key,
                          secret_access_key: "",
                        }
                      : prev
                  )
                }
                inputType="password"
              />
            </div>

            {/* EdgeOne & signed URLs */}
            <div className="space-y-4 border-t border-subtle pt-5">
              <h3 className="text-13 font-semibold text-primary">{t("storage.cdnTitle")}</h3>
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Input
                  id="storage-cdn-base-url"
                  label={t("storage.cdnBaseUrlLabel")}
                  placeholder={t("storage.cdnBaseUrlPlaceholder")}
                  value={form.cdn_base_url}
                  onChange={(e) => updateField("cdn_base_url", e.target.value)}
                  className="font-code"
                />

                <div className="space-y-1.5">
                  <label htmlFor="storage-cdn-auth-mode" className="block text-12 font-medium text-secondary">
                    {t("storage.cdnAuthModeLabel")}
                  </label>
                  <select
                    id="storage-cdn-auth-mode"
                    value={form.cdn_auth_mode}
                    onChange={(e) =>
                      updateField("cdn_auth_mode", normalizeAuthMode(e.target.value))
                    }
                    className={selectClass}
                  >
                    {CDN_AUTH_MODES.map((mode) => (
                      <option key={mode} value={mode}>
                        {t(`storage.cdnAuthModes.${mode}`)}
                      </option>
                    ))}
                  </select>
                </div>

                <MaskedSecretField
                  id="storage-cdn-auth-key"
                  label={t("storage.cdnAuthKeyLabel")}
                  value={form.cdn_auth_key}
                  maskedValue={saved.cdn_auth_key_masked}
                  configured={saved.cdn_auth_key_configured}
                  markedForClear={form.clear_cdn_auth_key}
                  onChange={(v) => updateField("cdn_auth_key", v)}
                  onToggleClear={() =>
                    setForm((prev) =>
                      prev
                        ? {
                            ...prev,
                            clear_cdn_auth_key: !prev.clear_cdn_auth_key,
                            cdn_auth_key: "",
                          }
                        : prev
                    )
                  }
                  inputType="password"
                />

                <div className="grid grid-cols-2 gap-3">
                  <Input
                    id="storage-cdn-auth-param"
                    label={t("storage.cdnAuthParamLabel")}
                    value={form.cdn_auth_param}
                    onChange={(e) => updateField("cdn_auth_param", e.target.value)}
                    className="font-code"
                  />
                  <Input
                    id="storage-cdn-ts-param"
                    label={t("storage.cdnTsParamLabel")}
                    value={form.cdn_ts_param}
                    onChange={(e) => updateField("cdn_ts_param", e.target.value)}
                    className="font-code"
                  />
                </div>

                <Input
                  id="storage-cdn-url-ttl"
                  type="number"
                  min={60}
                  max={86400}
                  label={t("storage.cdnUrlTtlLabel")}
                  value={form.cdn_url_ttl_sec}
                  onChange={(e) => updateField("cdn_url_ttl_sec", e.target.value)}
                  className="font-code"
                />

                <Input
                  id="storage-upload-url-ttl"
                  type="number"
                  min={60}
                  max={3600}
                  label={t("storage.uploadUrlTtlLabel")}
                  value={form.upload_url_ttl_sec}
                  onChange={(e) => updateField("upload_url_ttl_sec", e.target.value)}
                  className="font-code"
                />
              </div>
            </div>

            {/* Compute archiving & retention */}
            <div className="space-y-4 border-t border-subtle pt-5">
              <h3 className="text-13 font-semibold text-primary">{t("storage.archiveTitle")}</h3>
              <ToggleSwitch
                id="storage-output-archive-enabled"
                checked={form.output_archive_enabled}
                onChange={(next) => updateField("output_archive_enabled", next)}
                label={t("storage.outputArchiveEnabledLabel")}
              />
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                <Input
                  id="storage-output-max-mb"
                  type="number"
                  min={1}
                  max={51200}
                  label={t("storage.outputMaxArchiveMbLabel")}
                  value={form.output_max_archive_mb}
                  onChange={(e) => updateField("output_max_archive_mb", e.target.value)}
                  className="font-code"
                />
                <Input
                  id="storage-output-max-files"
                  type="number"
                  min={1}
                  max={10000}
                  label={t("storage.outputMaxArchiveFilesLabel")}
                  value={form.output_max_archive_files}
                  onChange={(e) => updateField("output_max_archive_files", e.target.value)}
                  className="font-code"
                />
                <Input
                  id="storage-retention-days"
                  type="number"
                  min={0}
                  max={3650}
                  label={t("storage.retentionDaysLabel")}
                  value={form.retention_days}
                  onChange={(e) => updateField("retention_days", e.target.value)}
                  className="font-code"
                />
              </div>
            </div>

            {/* Content moderation (Tencent Cloud CI) */}
            <div className="space-y-4 border-t border-subtle pt-5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <h3 className="text-13 font-semibold text-primary">
                    {t("storage.moderation.title")}
                  </h3>
                  <Badge variant="neutral" size="sm">
                    {t("storage.moderation.cosOnlyBadge")}
                  </Badge>
                </div>
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  loading={testModerationMutation.isPending}
                  disabled={form.provider !== "cos"}
                  onClick={handleTestModeration}
                >
                  <PlugZap className="h-3.5 w-3.5" />
                  <span>{t("storage.moderation.testButton")}</span>
                </Button>
              </div>
              <ToggleSwitch
                id="storage-moderation-enabled"
                checked={form.moderation_enabled}
                disabled={form.provider !== "cos"}
                onChange={(next) => updateField("moderation_enabled", next)}
                label={t("storage.moderation.enabledLabel")}
              />
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <Input
                  id="storage-moderation-biz-type"
                  label={t("storage.moderation.bizTypeLabel")}
                  placeholder={t("storage.moderation.bizTypePlaceholder")}
                  value={form.moderation_biz_type}
                  onChange={(e) => updateField("moderation_biz_type", e.target.value)}
                  className="font-code"
                />
                <Input
                  id="storage-moderation-timeout"
                  type="number"
                  min={1}
                  max={30}
                  label={t("storage.moderation.timeoutLabel")}
                  value={form.moderation_timeout_sec}
                  onChange={(e) => updateField("moderation_timeout_sec", e.target.value)}
                  className="font-code"
                />
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <ToggleSwitch
                  id="storage-moderation-block-suspect"
                  checked={form.moderation_block_suspect}
                  onChange={(next) => updateField("moderation_block_suspect", next)}
                  label={t("storage.moderation.blockSuspectLabel")}
                />
                <ToggleSwitch
                  id="storage-moderation-fail-open"
                  checked={form.moderation_fail_open}
                  onChange={(next) => updateField("moderation_fail_open", next)}
                  label={t("storage.moderation.failOpenLabel")}
                />
              </div>
              {moderationTestResult && (
                <SettingsNotice variant={moderationTestResult.ok ? "success" : "danger"}>
                  <div className="space-y-1">
                    <p className="font-medium">
                      {moderationTestResult.ok
                        ? t("storage.moderation.testOk", {
                            latency: moderationTestResult.latency_ms,
                          })
                        : moderationTestResult.error || t("storage.moderation.testFailed")}
                    </p>
                    <div className="flex flex-wrap gap-2 text-11 font-code">
                      <span>
                        {t("storage.moderation.testResultLabel")}: {moderationTestResult.result}
                      </span>
                      {moderationTestResult.label && (
                        <span>
                          {t("storage.moderation.testLabelLabel")}: {moderationTestResult.label}
                        </span>
                      )}
                      <span>
                        {t("storage.moderation.testScoreLabel")}: {moderationTestResult.score}
                      </span>
                    </div>
                  </div>
                </SettingsNotice>
              )}
              {moderationTestError && (
                <SettingsNotice variant="danger">{moderationTestError}</SettingsNotice>
              )}
            </div>

            {testResult && (
              <SettingsNotice variant={testResult.ok ? "success" : "danger"}>
                <div className="space-y-1">
                  <p className="font-medium">
                    {testResult.ok
                      ? t("storage.testOk", { latency: testResult.latency_ms })
                      : testResult.error || t("storage.testFailed")}
                  </p>
                  <div className="flex flex-wrap gap-2 text-11">
                    <Badge variant={testResult.bucket_reachable ? "success" : "danger"} size="sm">
                      {t("storage.testBucket")}
                    </Badge>
                    <Badge variant={testResult.put_head_delete_ok ? "success" : "danger"} size="sm">
                      {t("storage.testPutHeadDelete")}
                    </Badge>
                  </div>
                  {testResult.edgeone_sample_url && (
                    <code className="block break-all rounded bg-surface-1/80 px-2 py-1 font-code text-11">
                      {t("storage.testSampleUrl")}: {testResult.edgeone_sample_url}
                    </code>
                  )}
                </div>
              </SettingsNotice>
            )}
            {testError && <SettingsNotice variant="danger">{testError}</SettingsNotice>}
            {saveError && <SettingsNotice variant="danger">{saveError}</SettingsNotice>}
            {saveSuccess && <SettingsNotice variant="success">{saveSuccess}</SettingsNotice>}
          </div>
        </SettingsCard>
      </form>

      {/* Migration */}
      <SettingsCard
        title={t("storage.migrateTitle")}
        actions={
          <Button
            variant="secondary"
            size="sm"
            loading={migrateMutation.isPending}
            disabled={migration?.status === "running"}
            onClick={() => migrateMutation.mutate()}
          >
            {t("storage.migrateStart")}
          </Button>
        }
      >
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-6">
            <label className="inline-flex items-center gap-2 text-12 text-primary cursor-pointer">
              <input
                type="checkbox"
                checked={dryRun}
                onChange={(e) => setDryRun(e.target.checked)}
              />
              <span>{t("storage.migrateDryRun")}</span>
            </label>
            <label className="inline-flex items-center gap-2 text-12 text-primary cursor-pointer">
              <input
                type="checkbox"
                checked={deleteLocal}
                onChange={(e) => setDeleteLocal(e.target.checked)}
              />
              <span>{t("storage.migrateDeleteLocal")}</span>
            </label>
          </div>

          {migration && migration.status !== "idle" && (
            <div className="rounded-lg border border-subtle bg-layer-1/60 px-3 py-2.5 text-12 space-y-1.5">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-secondary">{t("storage.migrateStatus")}:</span>
                <Badge
                  variant={
                    migration.status === "completed"
                      ? "success"
                      : migration.status === "failed"
                        ? "danger"
                        : "info"
                  }
                >
                  {t(`storage.migrateStatuses.${migration.status}`, {
                    defaultValue: migration.status,
                  })}
                </Badge>
                <span className="font-code text-11 text-secondary">
                  {t("storage.migrateStats", {
                    total: migration.total,
                    migrated: migration.migrated,
                    skipped: migration.skipped,
                    failed: migration.failed,
                  })}
                </span>
              </div>
              {migration.errors && migration.errors.length > 0 && (
                <ul className="list-disc pl-4 text-11 text-danger-primary font-code space-y-0.5">
                  {migration.errors.slice(0, 10).map((msg, idx) => (
                    <li key={idx} className="break-all">
                      {msg}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          {migrateError && <SettingsNotice variant="danger">{migrateError}</SettingsNotice>}
        </div>
      </SettingsCard>

      {/* Collapsible COS CORS & lifecycle helper */}
      <div className="rounded-xl border border-subtle bg-surface-1 shadow-raised-100">
        <button
          type="button"
          onClick={() => setHelpOpen((v) => !v)}
          aria-expanded={helpOpen}
          className="flex w-full items-center justify-between px-4 py-3 text-13 font-medium text-secondary hover:text-primary"
        >
          <span>{t("storage.helpToggle")}</span>
          {helpOpen ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
        </button>
        {helpOpen && (
          <div className="space-y-4 border-t border-subtle px-4 py-4">
            <div className="space-y-1.5">
              <p className="text-12 font-medium text-secondary">{t("storage.corsTitle")}</p>
              <pre className="overflow-x-auto rounded-lg border border-subtle bg-surface-2 p-3 font-code text-11 text-primary">
                {CORS_SNIPPET}
              </pre>
            </div>
            <div className="space-y-1.5">
              <p className="text-12 font-medium text-secondary">{t("storage.lifecycleTitle")}</p>
              <pre className="overflow-x-auto rounded-lg border border-subtle bg-surface-2 p-3 font-code text-11 text-primary">
                {LIFECYCLE_SNIPPET}
              </pre>
            </div>
          </div>
        )}
      </div>

      {/* Force confirmation modal */}
      <Modal
        open={forceModalOpen}
        onClose={() => {
          setForceModalOpen(false);
          setPendingPayload(null);
        }}
        title={t("storage.forceTitle")}
        size="sm"
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => {
                setForceModalOpen(false);
                setPendingPayload(null);
              }}
            >
              {t("common.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={saveMutation.isPending}
              onClick={() => {
                if (!pendingPayload) return;
                saveMutation.mutate({ ...pendingPayload, force: true });
              }}
            >
              {t("storage.forceConfirm")}
            </Button>
          </>
        }
      >
        <p className="text-13 leading-relaxed text-secondary">{t("storage.forceDesc")}</p>
      </Modal>
    </div>
  );
}

function MaskedSecretField({
  id,
  label,
  value,
  maskedValue,
  configured,
  markedForClear,
  onChange,
  onToggleClear,
  inputType,
}: {
  id: string;
  label: string;
  value: string;
  maskedValue: string;
  configured: boolean;
  markedForClear: boolean;
  onChange: (next: string) => void;
  onToggleClear: () => void;
  inputType: "text" | "password";
}) {
  const { t } = useTranslation("settings");
  const placeholder = markedForClear
    ? t("storage.markedForClear")
    : configured
      ? maskedValue || t("storage.keepSavedPlaceholder")
      : "";

  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={id} className="text-12 font-medium text-secondary">
          {label}
        </label>
        {configured && (
          <button
            type="button"
            onClick={onToggleClear}
            className="inline-flex items-center gap-1 text-11 text-secondary hover:text-danger-primary transition-colors"
          >
            {markedForClear ? (
              <>
                <Undo2 className="h-3 w-3" />
                <span>{t("storage.undoClear")}</span>
              </>
            ) : (
              <>
                <Trash2 className="h-3 w-3" />
                <span>{t("storage.clearSecret")}</span>
              </>
            )}
          </button>
        )}
      </div>
      <Input
        id={id}
        type={inputType}
        value={value}
        disabled={markedForClear}
        placeholder={placeholder}
        autoComplete="off"
        onChange={(e) => onChange(e.target.value)}
        className="font-code"
      />
    </div>
  );
}
