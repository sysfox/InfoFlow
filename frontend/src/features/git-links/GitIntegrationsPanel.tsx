import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, GitBranch, Plus, Trash2 } from "lucide-react";
import { Badge, Button, EmptyState, Input, Modal, SkeletonRow } from "../../components/ui";
import {
  createGitIntegration,
  deleteGitIntegration,
  fetchGitIntegrations,
  gitLinkKeys,
  updateGitIntegration,
  useGitLinksT,
} from "./api";
import type { CreatedGitIntegration, GitProvider } from "./types";

const PROVIDERS: GitProvider[] = ["github", "gitlab", "gitea", "generic"];

export interface GitIntegrationsPanelProps {
  workspaceId: string;
  projectId: string;
  readOnly?: boolean;
}

export function GitIntegrationsPanel({
  workspaceId,
  projectId,
  readOnly = false,
}: GitIntegrationsPanelProps) {
  const t = useGitLinksT();
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [createOpen, setCreateOpen] = useState(false);
  const [provider, setProvider] = useState<GitProvider>("github");
  const [repo, setRepo] = useState("");
  const [autoLink, setAutoLink] = useState(true);
  const [createdSecret, setCreatedSecret] = useState<CreatedGitIntegration | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const key = gitLinkKeys.integrations(workspaceId, projectId);
  const query = useQuery({
    queryKey: key,
    queryFn: () => fetchGitIntegrations(workspaceId, projectId),
    enabled: Boolean(workspaceId && projectId),
  });

  const createMut = useMutation({
    mutationFn: () =>
      createGitIntegration(workspaceId, projectId, {
        provider,
        repo_full_name: repo.trim(),
        auto_link_issues: autoLink,
      }),
    onSuccess: (created) => {
      setErrorMsg(null);
      setFormError(null);
      setCreateOpen(false);
      setRepo("");
      setCreatedSecret(created);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setFormError(t("errors.saveFailed")),
  });

  const toggleMut = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      updateGitIntegration(workspaceId, projectId, id, { is_enabled: enabled }),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteGitIntegration(workspaceId, projectId, id),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const copyValue = async (tag: string, value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedKey(tag);
      setTimeout(() => setCopiedKey(null), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const items = query.data ?? [];

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <GitBranch className="h-4 w-4 text-icon-secondary" />
          <h2 className="text-15 font-semibold text-primary">{t("title")}</h2>
        </div>
        {!readOnly && (
          <Button
            size="sm"
            onClick={() => {
              setFormError(null);
              setCreateOpen(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("newIntegration")}</span>
          </Button>
        )}
      </div>

      {errorMsg && (
        <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-3 py-1.5 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      {query.isLoading ? (
        <SkeletonRow />
      ) : query.isError ? (
        <p className="text-13 text-danger-primary">{t("errors.loadFailed")}</p>
      ) : items.length === 0 ? (
        <EmptyState icon={<GitBranch className="h-5 w-5" />} title={t("empty")} />
      ) : (
        <div className="divide-y divide-subtle rounded-lg border border-subtle bg-surface-1">
          {items.map((item) => (
            <div key={item.id} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <Badge variant="accent" size="sm">
                    {item.provider}
                  </Badge>
                  <span className="truncate text-13 font-medium text-primary">
                    {item.repo_full_name}
                  </span>
                  <Badge variant={item.is_enabled ? "success" : "neutral"} size="sm">
                    {item.is_enabled ? t("enabled") : t("disabled")}
                  </Badge>
                </div>
              </div>
              {!readOnly && (
                <div className="flex items-center gap-1.5">
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => toggleMut.mutate({ id: item.id, enabled: !item.is_enabled })}
                  >
                    {item.is_enabled ? t("disabled") : t("enabled")}
                  </Button>
                  <button
                    type="button"
                    aria-label={t("delete")}
                    onClick={() => deleteMut.mutate(item.id)}
                    className="rounded p-1.5 text-tertiary hover:bg-danger-subtle hover:text-danger-primary"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      <Modal
        open={createOpen}
        onClose={() => {
          setFormError(null);
          setCreateOpen(false);
        }}
        title={t("createIntegration")}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!repo.trim()) return;
            setFormError(null);
            createMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor={`${idPrefix}-provider`} className="text-12 font-medium text-secondary">
              {t("providerLabel")}
            </label>
            <select
              id={`${idPrefix}-provider`}
              aria-label={t("providerLabel")}
              value={provider}
              onChange={(e) => setProvider(e.target.value as GitProvider)}
              className="h-8 w-full rounded-md border border-subtle bg-canvas px-2.5 py-0 text-13 text-primary"
            >
              {PROVIDERS.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </select>
          </div>
          <div className="space-y-1">
            <label htmlFor={`${idPrefix}-repo`} className="text-12 font-medium text-secondary">
              {t("repoLabel")}
            </label>
            <Input
              id={`${idPrefix}-repo`}
              value={repo}
              onChange={(e) => setRepo(e.target.value)}
              placeholder={t("repoPlaceholder")}
              required
            />
          </div>
          <label className="flex items-center gap-2 text-13 text-secondary">
            <input
              type="checkbox"
              checked={autoLink}
              onChange={(e) => setAutoLink(e.target.checked)}
              className="rounded border-subtle"
            />
            {t("autoLinkLabel")}
          </label>
          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
          <div className="flex justify-end gap-2 pt-2">
            <Button
              type="button"
              variant="ghost"
              onClick={() => {
                setFormError(null);
                setCreateOpen(false);
              }}
            >
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={!repo.trim()} loading={createMut.isPending}>
              {t("createIntegration")}
            </Button>
          </div>
        </form>
      </Modal>

      <Modal
        open={Boolean(createdSecret)}
        onClose={() => setCreatedSecret(null)}
        title={t("secretNoticeTitle")}
      >
        {createdSecret && (
          <div className="space-y-3">
            <div className="space-y-1">
              <label htmlFor={`${idPrefix}-webhook-url`} className="text-12 font-medium text-secondary">
                {t("webhookUrlLabel")}
              </label>
              <div className="flex gap-1.5">
                <Input
                  id={`${idPrefix}-webhook-url`}
                  readOnly
                  value={createdSecret.webhook_url}
                  className="flex-1 font-mono text-12"
                />
                <Button
                  size="sm"
                  variant="secondary"
                  aria-label={copiedKey === "url" ? t("copied") : t("copy")}
                  onClick={() => void copyValue("url", createdSecret.webhook_url)}
                >
                  {copiedKey === "url" ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>
            <div className="space-y-1">
              <label htmlFor={`${idPrefix}-webhook-secret`} className="text-12 font-medium text-secondary">
                {t("webhookSecretLabel")}
              </label>
              <div className="flex gap-1.5">
                <Input
                  id={`${idPrefix}-webhook-secret`}
                  readOnly
                  value={createdSecret.webhook_secret}
                  className="flex-1 font-mono text-12"
                />
                <Button
                  size="sm"
                  variant="secondary"
                  aria-label={copiedKey === "secret" ? t("copied") : t("copy")}
                  onClick={() => void copyValue("secret", createdSecret.webhook_secret)}
                >
                  {copiedKey === "secret" ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>
            <div className="flex justify-end pt-2">
              <Button size="sm" onClick={() => setCreatedSecret(null)}>
                {t("close")}
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
}
