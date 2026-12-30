import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { FilePlus2, Trash2 } from "lucide-react";
import { Badge, Button, Input, Modal, Spinner } from "../../components/ui";
import {
  createPageTemplate,
  deletePageTemplate,
  fetchPageTemplates,
  instantiatePageTemplate,
  pageExtKeys,
  usePageExtT,
} from "./api";

export interface PageTemplatesModalProps {
  open: boolean;
  onClose: () => void;
  workspaceId: string;
  projectId?: string | null;
  parentId?: string | null;
  canWrite?: boolean;
  onInstantiated?: (page: { id: string; title: string; content: string }) => void;
}

export function PageTemplatesModal({
  open,
  onClose,
  workspaceId,
  projectId,
  parentId,
  canWrite = true,
  onInstantiated,
}: PageTemplatesModalProps) {
  const t = usePageExtT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const [name, setName] = useState("");
  const [category, setCategory] = useState("");
  const [titleTpl, setTitleTpl] = useState("");
  const [contentTpl, setContentTpl] = useState("");
  const [actionError, setActionError] = useState<string | null>(null);

  const templatesQuery = useQuery({
    queryKey: pageExtKeys.templates(workspaceId),
    queryFn: () => fetchPageTemplates(workspaceId),
    enabled: open && Boolean(workspaceId),
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: pageExtKeys.templates(workspaceId) });
  };

  const createMutation = useMutation({
    mutationFn: () =>
      createPageTemplate(workspaceId, {
        name: name.trim(),
        category: category.trim(),
        title_template: titleTpl.trim() || name.trim(),
        content_template: contentTpl,
        project_id: projectId ?? null,
      }),
    onSuccess: () => {
      setActionError(null);
      setName("");
      setCategory("");
      setTitleTpl("");
      setContentTpl("");
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => deletePageTemplate(workspaceId, id),
    onSuccess: () => {
      setActionError(null);
      invalidate();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const instantiateMutation = useMutation({
    mutationFn: (id: string) =>
      instantiatePageTemplate(workspaceId, id, {
        project_id: projectId ?? null,
        parent_id: parentId ?? null,
      }),
    onSuccess: (created) => {
      setActionError(null);
      onInstantiated?.(created);
      onClose();
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("errors.actionFailed"));
    },
  });

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    createMutation.mutate();
  };

  const templates = templatesQuery.data ?? [];

  return (
    <Modal open={open} onClose={onClose} title={t("templates.title")} size="lg">
      <div className="flex flex-col gap-4">
        {actionError && (
          <p role="alert" className="text-12 text-danger-primary">
            {actionError}
          </p>
        )}

        {templatesQuery.isLoading ? (
          <div className="flex justify-center py-6">
            <Spinner size="sm" tone="muted" />
          </div>
        ) : templatesQuery.isError ? (
          <p role="alert" className="py-4 text-center text-12 text-danger-primary">
            {t("errors.loadFailed")}
          </p>
        ) : templates.length === 0 ? (
          <p className="py-4 text-center text-12 text-tertiary">{t("templates.empty")}</p>
        ) : (
          <div className="divide-y divide-subtle rounded-lg border border-subtle">
            {templates.map((tpl) => (
              <div key={tpl.id} className="flex items-center justify-between gap-3 px-3 py-2.5">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-13 font-medium text-primary">{tpl.name}</span>
                    {tpl.category && (
                      <Badge variant="neutral" size="sm">
                        {tpl.category}
                      </Badge>
                    )}
                  </div>
                  {tpl.title_template && (
                    <p className="truncate text-11 text-tertiary font-mono">{tpl.title_template}</p>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  {canWrite && (
                    <Button
                      variant="secondary"
                      size="xs"
                      loading={instantiateMutation.isPending}
                      onClick={() => instantiateMutation.mutate(tpl.id)}
                    >
                      <FilePlus2 className="h-3 w-3" />
                      <span>{t("templates.use")}</span>
                    </Button>
                  )}
                  {canWrite && !tpl.is_global && (
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-6 w-6"
                      aria-label={t("templates.delete")}
                      onClick={() => deleteMutation.mutate(tpl.id)}
                    >
                      <Trash2 className="h-3 w-3 text-danger-primary" />
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}

        {canWrite && (
          <form
            onSubmit={handleCreate}
            className="flex flex-col gap-2.5 rounded-lg border border-subtle bg-layer-1 p-3"
          >
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <Input
                placeholder={t("templates.namePlaceholder")}
                value={name}
                onChange={(e) => setName(e.target.value)}
                required
              />
              <Input
                placeholder={t("templates.categoryPlaceholder")}
                value={category}
                onChange={(e) => setCategory(e.target.value)}
              />
            </div>
            <Input
              placeholder={t("templates.titleTemplatePlaceholder")}
              value={titleTpl}
              onChange={(e) => setTitleTpl(e.target.value)}
            />
            <textarea
              rows={4}
              value={contentTpl}
              onChange={(e) => setContentTpl(e.target.value)}
              placeholder={t("templates.contentTemplatePlaceholder")}
              className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 font-mono text-12 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong"
            />
            <div className="flex justify-end">
              <Button type="submit" variant="primary" size="sm" loading={createMutation.isPending}>
                {tCommon("actions.create")}
              </Button>
            </div>
          </form>
        )}
      </div>
    </Modal>
  );
}
