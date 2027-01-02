import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Key, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Badge, Button, EmptyState, Input, Modal, Spinner } from "../../../components/ui";
import {
  ConfirmDeleteModal,
  CopyableSecretBanner,
  SettingsCard,
  SettingsNotice,
} from "../SettingsComponents";
import {
  formatDateTime,
  isExpired,
  type CreateTokenResponse,
  type TokenRow,
} from "../constants";
import { McpGuideCard } from "./McpGuideCard";

const EXPIRY_DAY_PRESETS = [
  { labelKey: "settings:tokens.presets.d30", value: "30" },
  { labelKey: "settings:tokens.presets.d90", value: "90" },
  { labelKey: "settings:tokens.presets.y1", value: "365" },
  { labelKey: "settings:tokens.presets.never", value: "" },
] as const;

const TOKEN_SCOPES = [
  { value: "*", labelKey: "tokens.scopes.all" },
  { value: "read", labelKey: "tokens.scopes.read" },
  { value: "write", labelKey: "tokens.scopes.write" },
  { value: "nodes", labelKey: "tokens.scopes.nodes" },
  { value: "printers", labelKey: "tokens.scopes.printers" },
  { value: "compute", labelKey: "tokens.scopes.compute" },
  { value: "admin", labelKey: "tokens.scopes.admin" },
] as const;

function scopeLabelKey(scope: string): (typeof TOKEN_SCOPES)[number]["labelKey"] | null {
  const match = TOKEN_SCOPES.find((item) => item.value === scope);
  return match ? match.labelKey : null;
}

export function TokensSection({ workspaceId }: { workspaceId?: string } = {}) {
  const { t } = useTranslation("settings");
  const queryClient = useQueryClient();

  const workspaceQuery = useQuery({
    queryKey: ["workspace", workspaceId],
    queryFn: () => api.getData<{ role?: string }>(`/api/v1/workspaces/${encodeURIComponent(workspaceId!)}`),
    enabled: Boolean(workspaceId),
    staleTime: 60_000,
  });
  const isGuest = workspaceQuery.data?.role === "guest";

  useEffect(() => {
    if (typeof window !== "undefined" && window.location.hash === "#mcp-guide") {
      window.document.getElementById("mcp-guide")?.scrollIntoView?.({ block: "start" });
    }
  }, []);

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [expiresInDays, setExpiresInDays] = useState("90");
  const [selectedScopes, setSelectedScopes] = useState<string[]>(["*"]);
  const [formError, setFormError] = useState("");

  const [newRawToken, setNewRawToken] = useState<string | null>(null);
  const [newTokenName, setNewTokenName] = useState<string>("");
  const [revokeTarget, setRevokeTarget] = useState<TokenRow | null>(null);
  const [revokeError, setRevokeError] = useState("");

  const tokensQuery = useQuery({
    queryKey: ["api-tokens"],
    queryFn: () => api.getData<TokenRow[]>("/api/v1/tokens"),
  });

  const createMutation = useMutation({
    mutationFn: (payload: { name: string; expires_in_days?: number; scopes: string[] }) =>
      api.postData<CreateTokenResponse>("/api/v1/tokens", payload),
    onSuccess: (res) => {
      setNewRawToken(res.token);
      setNewTokenName(res.item.name);
      setCreateOpen(false);
      setName("");
      setExpiresInDays("90");
      setSelectedScopes(["*"]);
      setFormError("");
      void queryClient.invalidateQueries({ queryKey: ["api-tokens"] });
    },
    onError: (err) => {
      setFormError(err instanceof ApiError ? err.message : t("tokens.createFailed"));
    },
  });

  const revokeMutation = useMutation({
    mutationFn: (tokenId: string) => api.delete(`/api/v1/tokens/${tokenId}`),
    onSuccess: () => {
      setRevokeTarget(null);
      setRevokeError("");
      void queryClient.invalidateQueries({ queryKey: ["api-tokens"] });
    },
    onError: (err) => {
      setRevokeError(err instanceof ApiError ? err.message : t("tokens.revokeFailed"));
    },
  });

  const toggleScope = (scope: string) => {
    setFormError("");
    setSelectedScopes((prev) => {
      if (scope === "*") {
        return prev.includes("*") ? [] : ["*"];
      }
      const withoutAll = prev.filter((s) => s !== "*");
      return withoutAll.includes(scope)
        ? withoutAll.filter((s) => s !== scope)
        : [...withoutAll, scope];
    });
  };

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    setFormError("");
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 100) {
      setFormError(t("tokens.nameValidation"));
      return;
    }
    if (selectedScopes.length === 0) {
      setFormError(t("tokens.scopeValidation"));
      return;
    }

    const payload: { name: string; expires_in_days?: number; scopes: string[] } = {
      name: trimmed,
      scopes: selectedScopes,
    };
    if (expiresInDays.trim()) {
      const days = Number(expiresInDays);
      if (!Number.isInteger(days) || days < 1 || days > 3650) {
        setFormError(t("tokens.daysValidation"));
        return;
      }
      payload.expires_in_days = days;
    }

    createMutation.mutate(payload);
  };

  const tokens = tokensQuery.data ?? [];

  return (
    <div className="space-y-4">
      {newRawToken && (
        <CopyableSecretBanner
          title={t("tokens.bannerTitle", { name: newTokenName })}
          description={t("tokens.bannerDescription")}
          value={newRawToken}
          onDismiss={() => {
            setNewRawToken(null);
            setNewTokenName("");
          }}
        />
      )}

      <SettingsCard
        title={
          tokens.length > 0
            ? t("tokens.cardTitleWithCount", { count: tokens.length })
            : t("tokens.cardTitle")
        }
        actions={
          <Button
            variant="primary"
            size="sm"
            onClick={() => {
              setFormError("");
              setName("");
              setExpiresInDays("90");
              setSelectedScopes(["*"]);
              setCreateOpen(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("tokens.newTokenButton")}</span>
          </Button>
        }
      >
        {tokensQuery.isLoading ? (
          <div className="flex justify-center py-10">
            <Spinner size="md" label={t("tokens.loading")} />
          </div>
        ) : tokensQuery.isError ? (
          <SettingsNotice variant="danger">
            {tokensQuery.error instanceof ApiError
              ? tokensQuery.error.message
              : t("tokens.loadFailed")}
          </SettingsNotice>
        ) : tokens.length === 0 ? (
          <EmptyState
            icon={<Key className="h-5 w-5" />}
            title={t("tokens.emptyTitle")}
            action={
              <Button
                variant="primary"
                size="sm"
                onClick={() => {
                  setFormError("");
                  setSelectedScopes(["*"]);
                  setCreateOpen(true);
                }}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t("tokens.newTokenButton")}</span>
              </Button>
            }
          />
        ) : (
          <div className="-mx-5 overflow-x-auto">
            <table className="w-full min-w-[640px] text-left text-13">
              <thead>
                <tr className="border-b border-subtle bg-layer-1/50 text-11 font-medium uppercase tracking-wider text-tertiary">
                  <th className="px-5 py-2.5">{t("tokens.columns.name")}</th>
                  <th className="px-4 py-2.5">{t("tokens.columns.prefix")}</th>
                  <th className="px-4 py-2.5">{t("tokens.columns.scopes")}</th>
                  <th className="px-4 py-2.5">{t("tokens.columns.lastUsed")}</th>
                  <th className="px-4 py-2.5">{t("tokens.columns.expires")}</th>
                  <th className="px-5 py-2.5 text-right">{t("tokens.columns.actions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-subtle">
                {tokens.map((tok) => {
                  const expired = isExpired(tok.expires_at);
                  return (
                    <tr
                      key={tok.id}
                      className="transition-colors hover:bg-layer-transparent-hover"
                    >
                      <td className="px-5 py-3">
                        <div className="flex items-center gap-2">
                          <span className="font-medium text-primary">{tok.name}</span>
                          {expired && (
                            <Badge variant="danger" size="sm">
                              {t("common.expired")}
                            </Badge>
                          )}
                        </div>
                        <p className="text-11 text-tertiary">
                          {t("common.createdAt", { date: formatDateTime(tok.created_at) })}
                        </p>
                      </td>
                      <td className="px-4 py-3">
                        <code className="rounded border border-subtle bg-layer-2 px-1.5 py-0.5 font-code text-12 text-secondary">
                          {tok.prefix}…
                        </code>
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex flex-wrap gap-1">
                          {(tok.scopes && tok.scopes.length > 0 ? tok.scopes : ["*"]).map((scope) => {
                            const key = scopeLabelKey(scope);
                            return (
                              <Badge
                                key={scope}
                                variant={scope === "*" ? "neutral" : "accent"}
                                size="sm"
                              >
                                {key ? t(key) : scope}
                              </Badge>
                            );
                          })}
                        </div>
                      </td>
                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {tok.last_used_at ? formatDateTime(tok.last_used_at) : t("common.neverUsed")}
                      </td>
                      <td className="px-4 py-3 text-12 text-secondary whitespace-nowrap">
                        {tok.expires_at ? formatDateTime(tok.expires_at) : t("common.neverExpires")}
                      </td>
                      <td className="px-5 py-3 text-right">
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setRevokeError("");
                            setRevokeTarget(tok);
                          }}
                          className="text-danger-primary hover:bg-danger-subtle hover:text-danger-primary"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                          <span>{t("common.revoke")}</span>
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SettingsCard>

      {!isGuest && <McpGuideCard workspaceId={workspaceId} />}

      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t("tokens.modalTitle")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              form="create-token-form"
              variant="primary"
              loading={createMutation.isPending}
            >
              {t("tokens.modalSubmit")}
            </Button>
          </>
        }
      >
        <form id="create-token-form" onSubmit={handleCreate} className="space-y-4">
          <Input
            id="token-name"
            label={t("tokens.nameLabel")}
            placeholder={t("tokens.namePlaceholder")}
            maxLength={100}
            value={name}
            autoFocus
            onChange={(e) => setName(e.target.value)}
            required
          />

          <div className="space-y-1.5">
            <Input
              id="token-expires-days"
              type="number"
              min={1}
              max={3650}
              label={t("tokens.expiryDaysLabel")}
              placeholder={t("tokens.expiryDaysPlaceholder")}
              value={expiresInDays}
              onChange={(e) => setExpiresInDays(e.target.value)}
            />
            <div className="flex flex-wrap gap-1.5">
              {EXPIRY_DAY_PRESETS.map((preset) => (
                <button
                  key={preset.value || "never"}
                  type="button"
                  onClick={() => setExpiresInDays(preset.value)}
                  className={`rounded border px-2 py-0.5 text-11 transition-colors ${
                    expiresInDays === preset.value
                      ? "border-accent-strong bg-accent-subtle text-accent-primary font-medium"
                      : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                  }`}
                >
                  {t(preset.labelKey.replace("settings:", "") as "tokens.presets.never")}
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-1.5">
            <span className="block text-12 font-medium text-secondary">
              {t("tokens.scopesLabel")}
            </span>
            <div className="flex flex-wrap gap-2">
              {TOKEN_SCOPES.map((scope) => {
                const checked = selectedScopes.includes(scope.value);
                return (
                  <label
                    key={scope.value}
                    className={`inline-flex items-center gap-1.5 rounded border px-2 py-1 text-12 cursor-pointer transition-colors ${
                      checked
                        ? "border-accent-strong bg-accent-subtle text-accent-primary font-medium"
                        : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={() => toggleScope(scope.value)}
                      className="h-3.5 w-3.5 rounded border-strong"
                    />
                    <span>{t(scope.labelKey)}</span>
                  </label>
                );
              })}
            </div>
          </div>

          {formError && <SettingsNotice variant="danger">{formError}</SettingsNotice>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(revokeTarget)}
        onClose={() => setRevokeTarget(null)}
        onConfirm={() => {
          if (revokeTarget) revokeMutation.mutate(revokeTarget.id);
        }}
        title={t("tokens.revokeModalTitle")}
        description={
          <>
            {t("tokens.revokeModalDescBefore")}
            <strong className="text-primary">{revokeTarget?.name}</strong> (
            <code className="font-code text-12">{revokeTarget?.prefix}…</code>)
            {t("tokens.revokeModalDescAfter")}
          </>
        }
        confirmText={t("tokens.confirmRevoke")}
        loading={revokeMutation.isPending}
        error={revokeError}
      />
    </div>
  );
}
