import { useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import {
  AlertTriangle,
  Cpu,
  FileText,
  Link2,
  Package,
  Play,
  Plus,
  Printer,
  Server,
  Trash2,
  X,
} from "lucide-react";
import { Badge, Button, Input, SkeletonRow, cn, type BadgeVariant } from "../../components/ui";
import {
  createIssueEntityLink,
  deleteIssueEntityLink,
  entityLinkKeys,
  fetchIssueEntityLinks,
  useEntityLinksT,
} from "./api";
import type { EntityLink, EntityType } from "./types";

const ENTITY_TYPES: EntityType[] = [
  "node",
  "printer",
  "compute_job",
  "compute_bundle",
  "page",
  "alert_event",
  "task_run",
];

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function entityIcon(type: EntityType) {
  switch (type) {
    case "node":
      return Server;
    case "printer":
      return Printer;
    case "compute_job":
      return Cpu;
    case "compute_bundle":
      return Package;
    case "page":
      return FileText;
    case "alert_event":
      return AlertTriangle;
    case "task_run":
      return Play;
  }
}

function statusBadgeVariant(status?: string): BadgeVariant {
  if (!status) return "neutral";
  const s = status.toLowerCase();
  if (["online", "active", "running", "succeeded", "completed", "resolved", "printing", "ready"].includes(s)) {
    return "success";
  }
  if (["offline", "failed", "error", "critical", "revoked", "open", "firing"].includes(s)) {
    return "danger";
  }
  if (["warning", "pending", "queued", "paused", "locked"].includes(s)) {
    return "warning";
  }
  return "neutral";
}

export interface IssueEntityLinksPanelProps {
  wsId: string;
  projId: string;
  issueId: string;
  canWrite?: boolean;
  onOpenPage?: (pageId: string) => void;
  className?: string;
}

export function IssueEntityLinksPanel({
  wsId,
  projId,
  issueId,
  canWrite = true,
  onOpenPage,
  className,
}: IssueEntityLinksPanelProps) {
  const t = useEntityLinksT();
  const queryClient = useQueryClient();

  const [adding, setAdding] = useState(false);
  const [entityType, setEntityType] = useState<EntityType>("node");
  const [entityId, setEntityId] = useState("");
  const [label, setLabel] = useState("");
  const [formError, setFormError] = useState<string | null>(null);

  const queryKey = entityLinkKeys.byIssue(wsId, projId, issueId);

  const supportsPicker = entityType === "node" || entityType === "printer" || entityType === "page";
  const candidatesQuery = useQuery({
    queryKey: ["entity-link-candidates", wsId, projId, entityType],
    queryFn: async (): Promise<Array<{ id: string; name: string; meta?: string }>> => {
      if (entityType === "node") {
        const res = await api.getData<Array<{ id: string; name: string; status?: string }>>(`/api/v1/workspaces/${wsId}/nodes`);
        return Array.isArray(res) ? res.map((n) => ({ id: n.id, name: n.name, meta: n.status })) : [];
      }
      if (entityType === "printer") {
        const res = await api.getData<Array<{ id: string; name: string; status?: string }>>(`/api/v1/workspaces/${wsId}/printers`);
        return Array.isArray(res) ? res.map((p) => ({ id: p.id, name: p.name, meta: p.status })) : [];
      }
      if (entityType === "page") {
        const res = await api.getData<Array<{ id: string; title: string }>>(`/api/v1/workspaces/${wsId}/projects/${projId}/pages`);
        return Array.isArray(res) ? res.map((p) => ({ id: p.id, name: p.title })) : [];
      }
      return [];
    },
    enabled: Boolean(adding && wsId && supportsPicker),
    staleTime: 30_000,
  });

  const filteredCandidates = useMemo(() => {
    const list = candidatesQuery.data ?? [];
    const q = entityId.trim().toLowerCase();
    if (!q) return list.slice(0, 8);
    return list
      .filter((c) => c.name.toLowerCase().includes(q) || c.id.toLowerCase().includes(q))
      .slice(0, 8);
  }, [candidatesQuery.data, entityId]);

  const linksQuery = useQuery({
    queryKey,
    queryFn: () => fetchIssueEntityLinks(wsId, projId, issueId),
    enabled: Boolean(wsId && projId && issueId),
  });

  const createMutation = useMutation({
    mutationFn: () =>
      createIssueEntityLink(wsId, projId, issueId, {
        entity_type: entityType,
        entity_id: entityId.trim(),
        label: label.trim() || undefined,
      }),
    onSuccess: (created) => {
      queryClient.setQueryData<EntityLink[]>(queryKey, (prev) =>
        prev ? [...prev, created] : [created]
      );
      setEntityId("");
      setLabel("");
      setFormError(null);
      setAdding(false);
      void queryClient.invalidateQueries({
        queryKey: entityLinkKeys.byEntity(wsId, created.entity_type, created.entity_id),
      });
    },
    onError: (err) => {
      setFormError(err instanceof Error ? err.message : t("saveError"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (link: EntityLink) =>
      deleteIssueEntityLink(wsId, projId, issueId, link.id).then(() => link),
    onSuccess: (removed) => {
      queryClient.setQueryData<EntityLink[]>(queryKey, (prev) =>
        prev ? prev.filter((item) => item.id !== removed.id) : []
      );
      void queryClient.invalidateQueries({
        queryKey: entityLinkKeys.byEntity(wsId, removed.entity_type, removed.entity_id),
      });
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = entityId.trim();
    if (!UUID_RE.test(trimmed)) {
      setFormError(t("invalidId"));
      return;
    }
    setFormError(null);
    createMutation.mutate();
  };

  const links = linksQuery.data ?? [];

  return (
    <section className={cn("flex flex-col gap-2.5", className)}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-12 font-semibold text-secondary">
          <Link2 className="h-3.5 w-3.5 text-icon-tertiary" />
          <span>{t("title")}</span>
          {links.length > 0 && (
            <Badge variant="neutral" size="sm">
              {links.length}
            </Badge>
          )}
        </div>
        {canWrite && !adding && (
          <Button
            variant="ghost"
            size="xs"
            onClick={() => {
              setFormError(null);
              setAdding(true);
            }}
          >
            <Plus className="h-3.5 w-3.5" />
            {t("addLink")}
          </Button>
        )}
      </div>

      {adding && (
        <form
          onSubmit={handleSubmit}
          className="flex flex-col gap-2 rounded-lg border border-subtle bg-layer-1 p-2.5"
        >
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <select
              aria-label={t("entityType")}
              value={entityType}
              onChange={(e) => {
                setEntityType(e.target.value as EntityType);
                setEntityId("");
              }}
              className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              {ENTITY_TYPES.map((type) => (
                <option key={type} value={type}>
                  {t(`types.${type}`)}
                </option>
              ))}
            </select>
            <Input
              aria-label={t("entityId")}
              value={entityId}
              onChange={(e) => setEntityId(e.target.value)}
              placeholder={t("entityIdPlaceholder")}
              className="font-mono sm:col-span-2"
            />
          </div>
          {supportsPicker && filteredCandidates.length > 0 && !UUID_RE.test(entityId.trim()) && (
            <div className="max-h-36 overflow-y-auto rounded-md border border-subtle bg-surface-1 divide-y divide-subtle">
              {filteredCandidates.map((cand) => (
                <button
                  key={cand.id}
                  type="button"
                  onClick={() => {
                    setEntityId(cand.id);
                    if (!label.trim()) setLabel(cand.name);
                    setFormError(null);
                  }}
                  className="flex w-full items-center justify-between gap-2 px-2.5 py-1.5 text-left text-12 hover:bg-layer-transparent-hover"
                >
                  <span className="truncate font-medium text-primary">{cand.name}</span>
                  <span className="shrink-0 font-mono text-[10px] text-tertiary">
                    {cand.meta ? `${cand.meta} · ` : ""}
                    {cand.id.slice(0, 8)}
                  </span>
                </button>
              ))}
            </div>
          )}
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <Input
              aria-label={t("label")}
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder={t("labelPlaceholder")}
            />
            <div className="flex items-center justify-end gap-1.5 shrink-0">
              <Button
                variant="ghost"
                size="sm"
                onClick={() => {
                  setAdding(false);
                  setFormError(null);
                }}
              >
                <X className="h-3.5 w-3.5" />
                {t("cancel")}
              </Button>
              <Button
                type="submit"
                variant="primary"
                size="sm"
                loading={createMutation.isPending}
              >
                {t("link")}
              </Button>
            </div>
          </div>
          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
        </form>
      )}

      {linksQuery.isLoading ? (
        <div className="flex flex-col gap-1.5">
          <SkeletonRow />
        </div>
      ) : linksQuery.isError ? (
        <p className="text-12 text-danger-primary">{t("loadError")}</p>
      ) : links.length === 0 ? (
        <p className="text-12 text-tertiary">{t("empty")}</p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {links.map((item) => {
            const Icon = entityIcon(item.entity_type);
            const live = item.live;
            const displayName = live?.exists ? live.name || item.label || item.entity_id : item.label || item.entity_id;
            const clickablePage = item.entity_type === "page" && live?.exists && Boolean(onOpenPage);

            return (
              <li
                key={item.id}
                className="flex items-center justify-between gap-2 rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-13"
              >
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <Icon className="h-3.5 w-3.5 shrink-0 text-icon-secondary" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 min-w-0">
                      {clickablePage ? (
                        <button
                          type="button"
                          onClick={() => onOpenPage?.(item.entity_id)}
                          className="truncate font-medium text-accent-primary hover:underline text-left"
                        >
                          {displayName}
                        </button>
                      ) : (
                        <span className="truncate font-medium text-primary">{displayName}</span>
                      )}
                      <Badge variant="neutral" size="sm">
                        {t(`types.${item.entity_type}`)}
                      </Badge>
                      {live && !live.exists ? (
                        <Badge variant="danger" size="sm">
                          {t("deleted")}
                        </Badge>
                      ) : live?.status ? (
                        <Badge variant={statusBadgeVariant(live.status)} size="sm">
                          {live.status}
                        </Badge>
                      ) : null}
                    </div>
                    {live?.summary && (
                      <p className="truncate text-11 text-tertiary">{live.summary}</p>
                    )}
                  </div>
                </div>
                {canWrite && (
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={t("unlink")}
                    disabled={deleteMutation.isPending}
                    onClick={() => deleteMutation.mutate(item)}
                    className="h-6 w-6 text-icon-tertiary hover:text-danger-primary shrink-0"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
