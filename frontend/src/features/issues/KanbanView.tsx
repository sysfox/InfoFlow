import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  DndContext,
  DragOverlay,
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  closestCorners,
  useDroppable,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragOverEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  Calendar,
  GitBranch,
  MessageSquare,
  Plus,
} from "lucide-react";
import { Avatar, cn } from "../../components/ui";
import { localizeStateName } from "../../lib/plainText";
import {
  LabelChip,
  PriorityIcon,
  STATE_GROUP_DEFAULT_COLORS,
  StateGroupIcon,
  compareLexPosition,
  formatDateShort,
  getPriorityMeta,
  isDateOverdue,
  sortStatesByPosition,
} from "./issueMeta";
import type { IssueItem, MoveIssuePayload, State } from "./types";

const COLUMN_PREFIX = "col:";
const colDroppableId = (stateId: string) => `${COLUMN_PREFIX}${stateId}`;
const isColumnId = (id: string) => id.startsWith(COLUMN_PREFIX);
const stripColumnPrefix = (id: string) => id.slice(COLUMN_PREFIX.length);

export interface KanbanViewProps {
  states: State[];
  issues: IssueItem[];
  selectedIssueId?: string | null;
  canWrite: boolean;
  onSelectIssue: (issueId: string) => void;
  onCreateIssueInState: (stateId: string) => void;
  onMoveIssue: (issueId: string, payload: MoveIssuePayload) => void;
}

function IssueCardContent({
  issue,
  state,
  selected,
  dragging,
  overlay,
}: {
  issue: IssueItem;
  state?: State;
  selected?: boolean;
  dragging?: boolean;
  overlay?: boolean;
}) {
  const { t } = useTranslation(["issues", "common"]);
  const stateGroup = state?.state_group ?? issue.state?.state_group;
  const overdue = isDateOverdue(issue.due_date, stateGroup);
  const labels = issue.labels ?? [];
  const visibleLabels = labels.slice(0, 3);
  const extraLabelCount = Math.max(0, labels.length - visibleLabels.length);
  const priorityMeta = getPriorityMeta(issue.priority);
  const commentCount = issue.comment_count ?? 0;
  const subIssueCount = issue.sub_issue_count ?? 0;

  return (
    <div
      className={cn(
        "group relative rounded-lg border bg-surface-1 p-3 transition-all select-none text-left",
        overlay
          ? "border-accent-strong shadow-overlay-200 rotate-[1.2deg] scale-[1.02] cursor-grabbing"
          : selected
            ? "border-accent-strong ring-2 ring-accent-subtle shadow-raised-100"
            : "border-subtle hover:border-strong shadow-raised-100",
        dragging && !overlay && "opacity-35 border-dashed border-accent-strong bg-layer-1"
      )}
    >
      {/* Top row: Identifier + Priority icon */}
      <div className="flex items-center justify-between gap-2 mb-1.5">
        <div className="flex items-center gap-1.5 min-w-0">
          <span className="font-mono text-11 font-medium text-tertiary truncate">
            {issue.identifier}
          </span>
          {issue.parent_id && (
            <span
              className="inline-flex items-center text-icon-tertiary"
              title={t("issues:kanban.subIssue")}
            >
              <GitBranch className="h-3 w-3" />
            </span>
          )}
        </div>
        <span
          title={t("issues:kanban.priorityTitle", { priority: t(priorityMeta.labelKey) })}
          className="inline-flex items-center shrink-0"
        >
          <PriorityIcon priority={issue.priority} />
        </span>
      </div>

      {/* Title */}
      <h4 className="text-13 font-medium text-primary leading-snug line-clamp-2 break-words">
        {issue.title}
      </h4>

      {/* Labels */}
      {visibleLabels.length > 0 && (
        <div className="mt-2.5 flex flex-wrap items-center gap-1">
          {visibleLabels.map((label) => (
            <LabelChip
              key={label.id}
              name={label.name}
              color={label.color}
              className="h-[18px] px-1.5 text-10"
            />
          ))}
          {extraLabelCount > 0 && (
            <span className="inline-flex items-center h-[18px] rounded-full border border-subtle bg-layer-2 px-1.5 text-10 font-medium text-tertiary">
              +{extraLabelCount}
            </span>
          )}
        </div>
      )}

      {/* Footer metadata */}
      <div className="mt-3 pt-2 border-t border-subtle/60 flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0 text-11 text-tertiary">
          {issue.due_date && (
            <span
              className={cn(
                "inline-flex items-center gap-1 rounded px-1 py-0.5 font-medium whitespace-nowrap",
                overdue
                  ? "bg-danger-subtle text-danger-primary"
                  : "text-secondary"
              )}
              title={t("issues:kanban.dueDateTitle", { date: issue.due_date })}
            >
              <Calendar className="h-3 w-3 shrink-0" />
              {formatDateShort(issue.due_date)}
            </span>
          )}

          {issue.estimate !== null && issue.estimate !== undefined && (
            <span
              className="inline-flex items-center justify-center rounded bg-layer-2 border border-subtle px-1.5 h-4 text-10 font-medium text-secondary tabular-nums"
              title={t("issues:kanban.estimateTitle", { estimate: issue.estimate })}
            >
              {issue.estimate}
            </span>
          )}

          {subIssueCount > 0 && (
            <span
              className="inline-flex items-center gap-0.5 text-tertiary tabular-nums"
              title={t("issues:kanban.subIssuesCount", { count: subIssueCount })}
            >
              <GitBranch className="h-3 w-3" />
              {subIssueCount}
            </span>
          )}

          {commentCount > 0 && (
            <span
              className="inline-flex items-center gap-0.5 text-tertiary tabular-nums"
              title={t("issues:kanban.commentsCount", { count: commentCount })}
            >
              <MessageSquare className="h-3 w-3" />
              {commentCount}
            </span>
          )}
        </div>

        <div className="shrink-0">
          {issue.assignee ? (
            <Avatar
              name={issue.assignee.name}
              color={issue.assignee.avatar_color}
              src={issue.assignee.avatar_url}
              size="sm"
            />
          ) : (
            <span
              className="inline-flex h-5 w-5 items-center justify-center rounded-full border border-dashed border-strong text-10 text-tertiary"
              title={t("issues:kanban.unassigned")}
            >
              —
            </span>
          )}
        </div>
      </div>
    </div>
  );
}

function SortableIssueCard({
  issue,
  state,
  selected,
  canWrite,
  onSelectIssue,
}: {
  issue: IssueItem;
  state?: State;
  selected: boolean;
  canWrite: boolean;
  onSelectIssue: (issueId: string) => void;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({
    id: issue.id,
    disabled: !canWrite,
    data: { type: "issue", stateId: issue.state_id },
  });

  const style = {
    transform: CSS.Transform.toString(transform),
    transition,
  };

  const { "aria-disabled": _ariaDisabled, ...cardAttributes } = attributes;

  return (
    <div
      ref={setNodeRef}
      style={style}
      {...cardAttributes}
      {...listeners}
      role="button"
      tabIndex={0}
      onClick={() => onSelectIssue(issue.id)}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onSelectIssue(issue.id);
        }
      }}
      className={cn(
        "outline-none rounded-lg focus-visible:ring-2 focus-visible:ring-accent-strong",
        canWrite ? "cursor-grab active:cursor-grabbing" : "cursor-pointer"
      )}
    >
      <IssueCardContent
        issue={issue}
        state={state}
        selected={selected}
        dragging={isDragging}
      />
    </div>
  );
}

function KanbanColumn({
  state,
  issues,
  selectedIssueId,
  canWrite,
  isOverActive,
  onSelectIssue,
  onCreateIssueInState,
}: {
  state: State;
  issues: IssueItem[];
  selectedIssueId?: string | null;
  canWrite: boolean;
  isOverActive: boolean;
  onSelectIssue: (issueId: string) => void;
  onCreateIssueInState: (stateId: string) => void;
}) {
  const { t } = useTranslation("issues");
  const { setNodeRef, isOver } = useDroppable({
    id: colDroppableId(state.id),
    data: { type: "column", stateId: state.id },
  });

  const dotColor = state.color || STATE_GROUP_DEFAULT_COLORS[state.state_group] || "#64748b";
  const highlighted = isOver || isOverActive;
  const displayStateName = localizeStateName(state.name);

  return (
    <section
      aria-label={displayStateName}
      className={cn(
        "flex w-[min(80dvw,300px)] min-w-[min(80dvw,300px)] sm:w-[300px] sm:min-w-[300px] max-w-[300px] snap-start sm:snap-align-none flex-col rounded-xl bg-layer-1 border transition-colors h-full max-h-full",
        highlighted ? "border-accent-strong bg-accent-subtle/20" : "border-subtle"
      )}
    >
      {/* Column Header */}
      <header className="flex items-center justify-between gap-2 px-3 py-2.5 shrink-0">
        <div className="flex items-center gap-2 min-w-0">
          <StateGroupIcon group={state.state_group} color={dotColor} className="h-3.5 w-3.5" />
          <h3 className="text-13 font-semibold text-primary truncate">{displayStateName}</h3>
          <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-layer-2 border border-subtle px-1.5 text-11 font-medium text-secondary tabular-nums shrink-0">
            {issues.length}
          </span>
        </div>

        {canWrite && (
          <button
            type="button"
            onClick={() => onCreateIssueInState(state.id)}
            title={t("kanban.addToState", { state: displayStateName })}
            aria-label={t("kanban.addToState", { state: displayStateName })}
            className="inline-flex h-8 w-8 sm:h-6 sm:w-6 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover transition-colors shrink-0"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
        )}
      </header>

      {/* Cards Scroll Container */}
      <div
        ref={setNodeRef}
        className="flex-1 overflow-y-auto scrollbar-sm px-2.5 pb-2.5 space-y-2 min-h-[120px]"
      >
        <SortableContext
          items={issues.map((i) => i.id)}
          strategy={verticalListSortingStrategy}
        >
          {issues.map((issue) => (
            <SortableIssueCard
              key={issue.id}
              issue={issue}
              state={state}
              selected={selectedIssueId === issue.id}
              canWrite={canWrite}
              onSelectIssue={onSelectIssue}
            />
          ))}
        </SortableContext>

        {issues.length === 0 && (
          <div
            className={cn(
              "flex flex-col items-center justify-center rounded-lg border border-dashed py-8 px-3 text-center transition-colors",
              highlighted
                ? "border-accent-strong bg-accent-subtle/30 text-accent-primary"
                : "border-subtle/80 text-tertiary"
            )}
          >
            <span className="text-12">
              {highlighted ? t("kanban.dropHere") : t("kanban.noIssues")}
            </span>
          </div>
        )}
      </div>

      {/* Inline Bottom Quick Add */}
      {canWrite && (
        <div className="px-2.5 pb-2.5 pt-1 shrink-0">
          <button
            type="button"
            onClick={() => onCreateIssueInState(state.id)}
            className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-12 font-medium text-tertiary hover:text-primary hover:bg-layer-transparent-hover transition-colors"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("kanban.addIssue")}</span>
          </button>
        </div>
      )}
    </section>
  );
}

export function KanbanView({
  states,
  issues,
  selectedIssueId,
  canWrite,
  onSelectIssue,
  onCreateIssueInState,
  onMoveIssue,
}: KanbanViewProps) {
  const { i18n } = useTranslation("issues");
  const isZh = (i18n.language ?? "").toLowerCase().startsWith("zh");
  const [hideSubtasks, setHideSubtasks] = useState(false);

  const sortedStates = useMemo(() => sortStatesByPosition(states), [states]);
  const stateMap = useMemo(() => new Map(sortedStates.map((s) => [s.id, s])), [sortedStates]);
  const subtaskCount = useMemo(
    () => issues.reduce((acc, issue) => acc + (issue.parent_id ? 1 : 0), 0),
    [issues]
  );
  const visibleIssues = useMemo(
    () => (hideSubtasks ? issues.filter((issue) => !issue.parent_id) : issues),
    [issues, hideSubtasks]
  );
  const issueMap = useMemo(() => new Map(visibleIssues.map((i) => [i.id, i])), [visibleIssues]);

  const serverColumns = useMemo(() => {
    const map: Record<string, string[]> = {};
    for (const s of sortedStates) {
      map[s.id] = [];
    }
    for (const issue of visibleIssues) {
      if (!map[issue.state_id]) {
        map[issue.state_id] = [];
      }
      map[issue.state_id].push(issue.id);
    }
    for (const stateId of Object.keys(map)) {
      map[stateId].sort((aId, bId) => {
        const a = issueMap.get(aId);
        const b = issueMap.get(bId);
        if (!a || !b) return 0;
        const cmp = compareLexPosition(a.position, b.position);
        if (cmp !== 0) return cmp;
        return a.sequence_id - b.sequence_id;
      });
    }
    return map;
  }, [sortedStates, visibleIssues, issueMap]);

  const [activeId, setActiveId] = useState<string | null>(null);
  const [overStateId, setOverStateId] = useState<string | null>(null);
  const [dragColumns, setDragColumns] = useState<Record<string, string[]> | null>(null);

  const columns = dragColumns ?? serverColumns;

  const sensors = useSensors(
    useSensor(MouseSensor, {
      activationConstraint: { distance: 6 },
    }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 250, tolerance: 8 },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    })
  );

  const findColumnOfItem = (cols: Record<string, string[]>, id: string): string | null => {
    if (isColumnId(id)) return stripColumnPrefix(id);
    for (const [stateId, ids] of Object.entries(cols)) {
      if (ids.includes(id)) return stateId;
    }
    return null;
  };

  const handleDragStart = (event: DragStartEvent) => {
    if (!canWrite) return;
    const id = String(event.active.id);
    setActiveId(id);
    setDragColumns(
      Object.fromEntries(Object.entries(serverColumns).map(([k, v]) => [k, [...v]]))
    );
  };

  const handleDragOver = (event: DragOverEvent) => {
    const { active, over } = event;
    if (!over) {
      setOverStateId(null);
      return;
    }
    const activeItemId = String(active.id);
    const overItemId = String(over.id);

    const currentCols = dragColumns ?? serverColumns;
    const activeCol = findColumnOfItem(currentCols, activeItemId);
    const overCol = findColumnOfItem(currentCols, overItemId);
    setOverStateId(overCol);

    if (!activeCol || !overCol || activeCol === overCol) {
      return;
    }

    setDragColumns((prev) => {
      if (!prev) return prev;
      const srcCol = findColumnOfItem(prev, activeItemId);
      const dstCol = findColumnOfItem(prev, overItemId);
      if (!srcCol || !dstCol || srcCol === dstCol) {
        return prev;
      }

      const sourceItems = [...(prev[srcCol] ?? [])];
      const targetItems = [...(prev[dstCol] ?? [])];
      const activeIndex = sourceItems.indexOf(activeItemId);
      if (activeIndex === -1) return prev;

      sourceItems.splice(activeIndex, 1);

      let insertIndex = targetItems.length;
      if (!isColumnId(overItemId)) {
        const overIndex = targetItems.indexOf(overItemId);
        if (overIndex >= 0) {
          const isBelowOverItem =
            event.active.rect.current.translated &&
            event.active.rect.current.translated.top > over.rect.top + over.rect.height / 2;
          insertIndex = isBelowOverItem ? overIndex + 1 : overIndex;
        }
      }

      targetItems.splice(insertIndex, 0, activeItemId);

      return {
        ...prev,
        [srcCol]: sourceItems,
        [dstCol]: targetItems,
      };
    });
  };

  const handleDragEnd = (event: DragEndEvent) => {
    const { active, over } = event;
    const snapshot = dragColumns;

    setActiveId(null);
    setOverStateId(null);
    setDragColumns(null);

    if (!canWrite || !over || !snapshot) return;

    const movedId = String(active.id);
    const overItemId = String(over.id);
    const originalIssue = issueMap.get(movedId);
    if (!originalIssue) return;

    const currentCol = findColumnOfItem(snapshot, movedId);
    const overCol = findColumnOfItem(snapshot, overItemId);
    if (!currentCol || !overCol) return;

    let finalColIds = [...(snapshot[overCol] ?? [])];

    if (currentCol !== overCol) {
      finalColIds = finalColIds.filter((id) => id !== movedId);
      let insertIndex = finalColIds.length;
      if (!isColumnId(overItemId)) {
        const overIndex = finalColIds.indexOf(overItemId);
        if (overIndex >= 0) {
          const isBelowOverItem =
            event.active.rect.current.translated &&
            event.active.rect.current.translated.top > over.rect.top + over.rect.height / 2;
          insertIndex = isBelowOverItem ? overIndex + 1 : overIndex;
        }
      }
      finalColIds.splice(insertIndex, 0, movedId);
    } else if (!isColumnId(overItemId) && movedId !== overItemId) {
      const oldIdx = finalColIds.indexOf(movedId);
      const newIdx = finalColIds.indexOf(overItemId);
      if (oldIdx !== -1 && newIdx !== -1 && oldIdx !== newIdx) {
        finalColIds = arrayMove(finalColIds, oldIdx, newIdx);
      }
    }

    const newIndex = finalColIds.indexOf(movedId);
    if (newIndex === -1) return;

    // Check if anything actually changed relative to serverColumns
    const origColIds = serverColumns[originalIssue.state_id] ?? [];
    const origIndex = origColIds.indexOf(movedId);
    if (originalIssue.state_id === overCol && origIndex === newIndex) {
      return;
    }

    // Backend semantics:
    // after_issue_id = immediately ABOVE (preceding in sort order)
    // before_issue_id = immediately BELOW (following in sort order)
    const afterIssueId = newIndex > 0 ? finalColIds[newIndex - 1] : null;
    const beforeIssueId = newIndex < finalColIds.length - 1 ? finalColIds[newIndex + 1] : null;

    onMoveIssue(movedId, {
      state_id: overCol,
      after_issue_id: afterIssueId,
      before_issue_id: beforeIssueId,
    });
  };

  const handleDragCancel = () => {
    setActiveId(null);
    setOverStateId(null);
    setDragColumns(null);
  };

  const activeIssue = activeId ? issueMap.get(activeId) : null;

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={closestCorners}
      onDragStart={handleDragStart}
      onDragOver={handleDragOver}
      onDragEnd={handleDragEnd}
      onDragCancel={handleDragCancel}
    >
      <div className="flex h-full w-full flex-col overflow-hidden">
        {subtaskCount > 0 && (
          <div className="flex flex-wrap items-center justify-end gap-2 px-3 pt-2.5 sm:px-4 shrink-0">
            <button
              type="button"
              aria-pressed={hideSubtasks}
              onClick={() => setHideSubtasks((prev) => !prev)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-12 font-medium transition-colors whitespace-nowrap",
                hideSubtasks
                  ? "border-accent-strong bg-accent-subtle text-accent-primary"
                  : "border-subtle bg-layer-1 text-secondary hover:border-strong hover:text-primary"
              )}
            >
              <GitBranch className="h-3.5 w-3.5 shrink-0" />
              <span>{isZh ? "隐藏子任务" : "Hide subtasks"}</span>
              <span
                className={cn(
                  "inline-flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-10 tabular-nums",
                  hideSubtasks
                    ? "bg-accent-primary/15 text-accent-primary"
                    : "bg-layer-2 text-tertiary"
                )}
              >
                {subtaskCount}
              </span>
            </button>
          </div>
        )}

        <div className="flex flex-1 min-h-0 w-full items-start gap-3 overflow-x-auto overflow-y-hidden overscroll-x-contain snap-x snap-mandatory scroll-pl-3 sm:scroll-pl-0 sm:snap-none p-3 sm:p-4 scrollbar-sm">
          {sortedStates.map((state) => {
            const colIssues = (columns[state.id] ?? [])
              .map((id) => issueMap.get(id))
              .filter((item): item is IssueItem => Boolean(item));

            return (
              <KanbanColumn
                key={state.id}
                state={state}
                issues={colIssues}
                selectedIssueId={selectedIssueId}
                canWrite={canWrite}
                isOverActive={Boolean(activeId && overStateId === state.id)}
                onSelectIssue={onSelectIssue}
                onCreateIssueInState={onCreateIssueInState}
              />
            );
          })}
        </div>
      </div>

      <DragOverlay dropAnimation={{ duration: 160, easing: "cubic-bezier(0.22, 1, 0.36, 1)" }}>
        {activeIssue ? (
          <div className="w-[280px]">
            <IssueCardContent
              issue={activeIssue}
              state={stateMap.get(activeIssue.state_id)}
              overlay
            />
          </div>
        ) : null}
      </DragOverlay>
    </DndContext>
  );
}
