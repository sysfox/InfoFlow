import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { BookmarkPlus, Star, Trash2 } from "lucide-react";
import { Button, Input, Modal, cn } from "../../components/ui";
import {
  createSavedView,
  deleteSavedView,
  fetchSavedViews,
  myIssuesKeys,
  toggleFavoriteSavedView,
  useMyIssuesT,
} from "./api";
import type { SavedView, SavedViewType } from "./types";

const VIEW_TYPES: SavedViewType[] = ["list", "board", "table", "timeline", "calendar", "gallery"];

export interface SavedViewsBarProps {
  workspaceId: string;
  projectId?: string;
  activeViewId?: string | null;
  currentFilters?: Record<string, unknown>;
  currentSort?: Record<string, unknown>;
  currentDisplay?: Record<string, unknown>;
  defaultViewType?: SavedViewType;
  onSelectView: (view: SavedView | null) => void;
  className?: string;
}

export function SavedViewsBar({
  workspaceId,
  projectId,
  activeViewId,
  currentFilters,
  currentSort,
  currentDisplay,
  defaultViewType = "list",
  onSelectView,
  className,
}: SavedViewsBarProps) {
  const t = useMyIssuesT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [viewType, setViewType] = useState<SavedViewType>(defaultViewType);
  const [isShared, setIsShared] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const viewsQuery = useQuery({
    queryKey: myIssuesKeys.views(workspaceId, projectId),
    queryFn: () => fetchSavedViews(workspaceId, projectId),
    enabled: Boolean(workspaceId),
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: myIssuesKeys.views(workspaceId, projectId) });
  };

  const createMutation = useMutation({
    mutationFn: () =>
      createSavedView(
        workspaceId,
        {
          name: name.trim(),
          view_type: viewType,
          filters: currentFilters ?? {},
          sort: currentSort ?? {},
          display: currentDisplay ?? {},
          is_shared: isShared,
        },
        projectId
      ),
    onSuccess: (created) => {
      setName("");
      setIsShared(false);
      setErrorMsg(null);
      setCreateOpen(false);
      invalidate();
      onSelectView(created);
    },
    onError: () => setErrorMsg(t("errors.saveViewFailed")),
  });

  const favMutation = useMutation({
    mutationFn: (viewId: string) => toggleFavoriteSavedView(workspaceId, viewId),
    onSuccess: invalidate,
  });

  const deleteMutation = useMutation({
    mutationFn: (viewId: string) => deleteSavedView(workspaceId, viewId),
    onSuccess: (_, viewId) => {
      if (activeViewId === viewId) {
        onSelectView(null);
      }
      invalidate();
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    createMutation.mutate();
  };

  const views = [...(viewsQuery.data ?? [])].sort((a, b) => {
    if (a.is_favorite !== b.is_favorite) return a.is_favorite ? -1 : 1;
    return a.name.localeCompare(b.name);
  });

  return (
    <div className={cn("flex items-center gap-1.5 overflow-x-auto scrollbar-sm", className)}>
      {views.map((view) => {
        const active = activeViewId === view.id;
        return (
          <div
            key={view.id}
            className={cn(
              "group inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-12 transition-colors",
              active
                ? "border-accent-subtle bg-accent-subtle text-accent-primary font-medium"
                : "border-subtle bg-surface-1 text-secondary hover:text-primary hover:bg-layer-transparent-hover"
            )}
          >
            <button
              type="button"
              onClick={() => onSelectView(active ? null : view)}
              className="max-w-[140px] truncate"
            >
              {view.name}
            </button>
            <button
              type="button"
              aria-label={view.is_favorite ? t("views.unfavorite") : t("views.favorite")}
              onClick={() => favMutation.mutate(view.id)}
              className={cn(
                "rounded p-0.5 transition-colors hover:bg-layer-transparent-hover",
                view.is_favorite
                  ? "text-warning-primary"
                  : "text-icon-tertiary opacity-0 group-hover:opacity-100"
              )}
            >
              <Star className="h-3 w-3" fill={view.is_favorite ? "currentColor" : "none"} />
            </button>
            <button
              type="button"
              aria-label={t("views.delete")}
              onClick={() => deleteMutation.mutate(view.id)}
              className="rounded p-0.5 text-icon-tertiary opacity-0 transition-opacity hover:text-danger-primary group-hover:opacity-100"
            >
              <Trash2 className="h-3 w-3" />
            </button>
          </div>
        );
      })}

      <Button
        variant="ghost"
        size="xs"
        className="shrink-0"
        onClick={() => {
          setViewType(defaultViewType);
          setErrorMsg(null);
          setCreateOpen(true);
        }}
      >
        <BookmarkPlus className="h-3.5 w-3.5" />
        <span>{t("views.save")}</span>
      </Button>

      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t("views.createTitle")}
        size="sm"
      >
        <form onSubmit={handleSubmit} className="flex flex-col gap-3">
          {errorMsg && (
            <div
              role="alert"
              className="rounded-md border border-danger-subtle bg-danger-subtle px-2.5 py-1.5 text-12 text-danger-primary"
            >
              {errorMsg}
            </div>
          )}
          <Input
            placeholder={t("views.namePlaceholder")}
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
          />
          <div className="flex flex-col gap-1">
            <label htmlFor="saved-view-type" className="text-12 font-medium text-secondary">
              {t("views.viewType")}
            </label>
            <select
              id="saved-view-type"
              value={viewType}
              onChange={(e) => setViewType(e.target.value as SavedViewType)}
              className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong"
            >
              {VIEW_TYPES.map((vt) => (
                <option key={vt} value={vt}>
                  {t(`views.types.${vt}`)}
                </option>
              ))}
            </select>
          </div>
          <label className="flex items-center gap-2 text-12 text-secondary cursor-pointer">
            <input
              type="checkbox"
              checked={isShared}
              onChange={(e) => setIsShared(e.target.checked)}
              className="rounded border-strong"
            />
            <span>{t("views.shared")}</span>
          </label>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" size="sm" onClick={() => setCreateOpen(false)}>
              {tCommon("actions.cancel")}
            </Button>
            <Button type="submit" variant="primary" size="sm" loading={createMutation.isPending}>
              {tCommon("actions.save")}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
