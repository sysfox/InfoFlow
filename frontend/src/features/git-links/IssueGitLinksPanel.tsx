import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, GitCommit, GitPullRequest, GitBranch, Plus, Trash2 } from "lucide-react";
import { Badge, Button, Input, SkeletonRow } from "../../components/ui";
import {
  createIssueGitLink,
  deleteIssueGitLink,
  fetchIssueGitLinks,
  gitLinkKeys,
  useGitLinksT,
} from "./api";
import type { GitLinkKind } from "./types";

const KINDS: GitLinkKind[] = ["pr", "mr", "commit", "branch"];

function isSafeHttpUrl(raw: string): boolean {
  try {
    const u = new URL(raw);
    return u.protocol === "https:" || u.protocol === "http:";
  } catch {
    return false;
  }
}

export interface IssueGitLinksPanelProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  readOnly?: boolean;
}

export function IssueGitLinksPanel({
  workspaceId,
  projectId,
  issueId,
  readOnly = false,
}: IssueGitLinksPanelProps) {
  const t = useGitLinksT();
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [adding, setAdding] = useState(false);
  const [kind, setKind] = useState<GitLinkKind>("pr");
  const [refId, setRefId] = useState("");
  const [title, setTitle] = useState("");
  const [url, setUrl] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const key = gitLinkKeys.issueLinks(workspaceId, projectId, issueId);
  const query = useQuery({
    queryKey: key,
    queryFn: () => fetchIssueGitLinks(workspaceId, projectId, issueId),
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  const addMut = useMutation({
    mutationFn: () =>
      createIssueGitLink(workspaceId, projectId, issueId, {
        kind,
        ref_id: refId.trim(),
        title: title.trim(),
        url: url.trim(),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      setAdding(false);
      setRefId("");
      setTitle("");
      setUrl("");
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (linkId: string) =>
      deleteIssueGitLink(workspaceId, projectId, issueId, linkId),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: key });
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const links = query.data ?? [];

  const renderIcon = (k: GitLinkKind) => {
    if (k === "commit") return <GitCommit className="h-3.5 w-3.5 text-icon-secondary" />;
    if (k === "branch") return <GitBranch className="h-3.5 w-3.5 text-icon-secondary" />;
    return <GitPullRequest className="h-3.5 w-3.5 text-icon-secondary" />;
  };

  return (
    <div className="space-y-2.5 rounded-lg border border-subtle bg-surface-1 p-3.5">
      <div className="flex items-center justify-between">
        <h3 className="text-12 font-semibold uppercase tracking-wide text-secondary">
          {t("linksTitle")}
        </h3>
        {!readOnly && (
          <Button size="sm" variant="ghost" onClick={() => setAdding((v) => !v)}>
            <Plus className="h-3.5 w-3.5" />
            <span>{t("addLink")}</span>
          </Button>
        )}
      </div>

      {errorMsg && (
        <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-2.5 py-1 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      {adding && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!refId.trim()) return;
            addMut.mutate();
          }}
          className="space-y-2 rounded-md border border-subtle bg-canvas p-2.5"
        >
          <div className="flex gap-1.5">
            <select
              id={`${idPrefix}-kind`}
              aria-label={t("kindLabel")}
              value={kind}
              onChange={(e) => setKind(e.target.value as GitLinkKind)}
              className="h-8 rounded-md border border-subtle bg-surface-1 px-2 py-0 text-12 text-primary"
            >
              {KINDS.map((k) => (
                <option key={k} value={k}>
                  {t(`kinds.${k}`)}
                </option>
              ))}
            </select>
            <Input
              id={`${idPrefix}-ref`}
              aria-label={t("refLabel")}
              value={refId}
              onChange={(e) => setRefId(e.target.value)}
              placeholder={t("refLabel")}
              className="flex-1"
              required
            />
          </div>
          <Input
            id={`${idPrefix}-title`}
            aria-label={t("linkTitleLabel")}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder={t("linkTitleLabel")}
          />
          <Input
            id={`${idPrefix}-url`}
            aria-label={t("urlLabel")}
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="https://..."
            type="url"
          />
          <div className="flex justify-end gap-1.5">
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => {
                setErrorMsg(null);
                setAdding(false);
              }}
            >
              {t("cancel")}
            </Button>
            <Button type="submit" size="sm" disabled={!refId.trim()} loading={addMut.isPending}>
              {t("add")}
            </Button>
          </div>
        </form>
      )}

      {query.isLoading ? (
        <SkeletonRow />
      ) : query.isError ? (
        <p className="text-12 text-danger-primary">{t("errors.loadFailed")}</p>
      ) : links.length === 0 ? (
        <p className="text-12 text-tertiary">{t("noLinks")}</p>
      ) : (
        <div className="space-y-1.5">
          {links.map((link) => (
            <div
              key={link.id}
              className="group flex items-center justify-between gap-2 rounded-md border border-subtle bg-canvas px-2.5 py-1.5"
            >
              <div className="flex min-w-0 items-center gap-2">
                {renderIcon(link.kind)}
                <span className="font-mono text-11 text-tertiary">{link.ref_id}</span>
                <span className="truncate text-12 text-primary">{link.title || link.ref_id}</span>
                {link.status && (
                  <Badge variant="neutral" size="sm">
                    {link.status}
                  </Badge>
                )}
              </div>
              <div className="flex items-center gap-1">
                {link.url && isSafeHttpUrl(link.url) && (
                  <a
                    href={link.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    aria-label={link.title || link.ref_id}
                    className="rounded p-1 text-tertiary hover:bg-layer-2 hover:text-primary"
                  >
                    <ExternalLink className="h-3 w-3" />
                  </a>
                )}
                {!readOnly && (
                  <button
                    type="button"
                    aria-label={t("delete")}
                    onClick={() => deleteMut.mutate(link.id)}
                    className="rounded p-1 text-tertiary opacity-0 transition-opacity hover:bg-danger-subtle hover:text-danger-primary group-hover:opacity-100"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
