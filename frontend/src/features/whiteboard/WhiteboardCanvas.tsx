import { useCallback, useEffect, useRef, useState, type PointerEvent, type WheelEvent } from "react";
import {
  ArrowUpRight,
  Circle,
  Hand,
  MousePointer2,
  PlusSquare,
  Redo2,
  RotateCcw,
  Save,
  Square,
  StickyNote,
  Trash2,
  Type,
  Undo2,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { Button, cn } from "../../components/ui";
import { useWhiteboardT } from "./api";
import type { WhiteboardElement, WhiteboardElementType, WhiteboardScene, WhiteboardTool } from "./types";

const STICKY_COLORS = ["#fef08a", "#bbf7d0", "#bfdbfe", "#fed7aa", "#fbcfe8"];

const TOOL_BUTTONS: { id: WhiteboardTool; labelKey: string; icon: typeof MousePointer2 }[] = [
  { id: "select", labelKey: "tools.select", icon: MousePointer2 },
  { id: "pan", labelKey: "tools.pan", icon: Hand },
  { id: "sticky", labelKey: "tools.sticky", icon: StickyNote },
  { id: "rect", labelKey: "tools.rect", icon: Square },
  { id: "ellipse", labelKey: "tools.ellipse", icon: Circle },
  { id: "text", labelKey: "tools.text", icon: Type },
  { id: "arrow", labelKey: "tools.arrow", icon: ArrowUpRight },
];

function createId(): string {
  return typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
    ? crypto.randomUUID()
    : `el_${Date.now()}_${Math.random().toString(36).slice(2, 8)}`;
}

function asFinite(val: unknown, fallback: number): number {
  return typeof val === "number" && Number.isFinite(val) ? val : fallback;
}

function normalizeElement(raw: WhiteboardElement & { fill?: string; stroke?: string }): WhiteboardElement {
  const rawType = typeof raw.type === "string" ? raw.type : "";
  const type: WhiteboardElementType =
    rawType === "sticky" || rawType === "rect" || rawType === "ellipse" || rawType === "text" || rawType === "arrow"
      ? rawType
      : "rect";

  const defaultW = type === "text" ? 180 : type === "arrow" ? 0 : 160;
  const defaultH = type === "text" ? 40 : type === "sticky" ? 120 : type === "arrow" ? 0 : 90;
  const defaultColor =
    type === "sticky"
      ? STICKY_COLORS[0]
      : type === "text"
        ? "transparent"
        : type === "arrow"
          ? "var(--txt-tertiary)"
          : "var(--border-accent-strong)";

  const color =
    (typeof raw.color === "string" && raw.color.trim()) ||
    (type === "sticky"
      ? (typeof raw.fill === "string" && raw.fill.trim()) || (typeof raw.stroke === "string" && raw.stroke.trim())
      : (typeof raw.stroke === "string" && raw.stroke.trim()) || (typeof raw.fill === "string" && raw.fill.trim())) ||
    defaultColor;

  return {
    ...raw,
    id: typeof raw.id === "string" && raw.id ? raw.id : createId(),
    type,
    x: asFinite(raw.x, 0),
    y: asFinite(raw.y, 0),
    width: type === "arrow" ? asFinite(raw.width, 0) : Math.max(20, asFinite(raw.width, defaultW)),
    height: type === "arrow" ? asFinite(raw.height, 0) : Math.max(20, asFinite(raw.height, defaultH)),
    x2: type === "arrow" ? asFinite(raw.x2, asFinite(raw.x, 0) + 80) : raw.x2,
    y2: type === "arrow" ? asFinite(raw.y2, asFinite(raw.y, 0)) : raw.y2,
    color,
  };
}

function normalizeElements(rawElements: unknown): WhiteboardElement[] {
  if (!Array.isArray(rawElements)) return [];
  return rawElements
    .filter((item): item is WhiteboardElement & { fill?: string; stroke?: string } => Boolean(item && typeof item === "object"))
    .map(normalizeElement);
}

function sceneKey(scene: WhiteboardScene): string {
  return JSON.stringify({
    elements: normalizeElements(scene.elements),
    viewBox: scene.viewBox ?? null,
  });
}

type DragState =
  | { kind: "pan"; startX: number; startY: number; originX: number; originY: number }
  | {
      kind: "move";
      id: string;
      startX: number;
      startY: number;
      origX: number;
      origY: number;
      origX2?: number;
      origY2?: number;
      origElements: WhiteboardElement[];
      moved: boolean;
    }
  | {
      kind: "resize";
      id: string;
      startX: number;
      startY: number;
      origW: number;
      origH: number;
      origElements: WhiteboardElement[];
      moved: boolean;
    }
  | { kind: "draw-arrow"; id: string };

export interface WhiteboardCanvasProps {
  initialScene: WhiteboardScene;
  canWrite?: boolean;
  saving?: boolean;
  onSave?: (scene: WhiteboardScene) => void;
  onConvertToIssue?: (element: WhiteboardElement) => void;
  className?: string;
}

export function WhiteboardCanvas({
  initialScene,
  canWrite = true,
  saving = false,
  onSave,
  onConvertToIssue,
  className,
}: WhiteboardCanvasProps) {
  const t = useWhiteboardT();
  const svgRef = useRef<SVGSVGElement>(null);

  const [elements, setElements] = useState<WhiteboardElement[]>(() => normalizeElements(initialScene.elements));
  const [undoStack, setUndoStack] = useState<WhiteboardElement[][]>([]);
  const [redoStack, setRedoStack] = useState<WhiteboardElement[][]>([]);
  const [tool, setTool] = useState<WhiteboardTool>("select");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [pan, setPan] = useState({
    x: initialScene.viewBox?.x ?? 0,
    y: initialScene.viewBox?.y ?? 0,
  });
  const [zoom, setZoom] = useState(initialScene.viewBox?.zoom ?? 1);
  const [dirty, setDirty] = useState(false);

  const dragRef = useRef<DragState | null>(null);
  const lastSceneKeyRef = useRef<string>(sceneKey(initialScene));
  const elementsRef = useRef<WhiteboardElement[]>(elements);
  elementsRef.current = elements;
  const editStartElementsRef = useRef<WhiteboardElement[] | null>(null);

  useEffect(() => {
    const nextKey = sceneKey(initialScene);
    if (nextKey === lastSceneKeyRef.current) return;
    lastSceneKeyRef.current = nextKey;
    setElements(normalizeElements(initialScene.elements));
    setUndoStack([]);
    setRedoStack([]);
    setSelectedId(null);
    setEditingId(null);
    setDirty(false);
    if (initialScene.viewBox) {
      setPan({ x: initialScene.viewBox.x, y: initialScene.viewBox.y });
      setZoom(initialScene.viewBox.zoom || 1);
    }
  }, [initialScene]);

  const commit = useCallback(
    (next: WhiteboardElement[]) => {
      setUndoStack((prev) => [...prev.slice(-49), elements]);
      setRedoStack([]);
      setElements(next);
      setDirty(true);
    },
    [elements]
  );

  const handleUndo = () => {
    if (undoStack.length === 0) return;
    const previous = undoStack[undoStack.length - 1];
    setRedoStack((r) => [...r, elements]);
    setUndoStack((u) => u.slice(0, -1));
    setElements(previous);
    setDirty(true);
  };

  const handleRedo = () => {
    if (redoStack.length === 0) return;
    const next = redoStack[redoStack.length - 1];
    setUndoStack((u) => [...u, elements]);
    setRedoStack((r) => r.slice(0, -1));
    setElements(next);
    setDirty(true);
  };

  const toCanvasPoint = (clientX: number, clientY: number) => {
    const rect = svgRef.current?.getBoundingClientRect();
    if (!rect) return { x: 0, y: 0 };
    return {
      x: (clientX - rect.left - pan.x) / zoom,
      y: (clientY - rect.top - pan.y) / zoom,
    };
  };

  const handleCanvasPointerDown = (e: PointerEvent<SVGSVGElement>) => {
    if (e.button !== 0 && e.button !== 1) return;
    if (tool === "pan" || e.button === 1) {
      dragRef.current = {
        kind: "pan",
        startX: e.clientX,
        startY: e.clientY,
        originX: pan.x,
        originY: pan.y,
      };
      return;
    }

    if (!canWrite) {
      setSelectedId(null);
      return;
    }

    const pt = toCanvasPoint(e.clientX, e.clientY);
    if (tool === "select") {
      setSelectedId(null);
      setEditingId(null);
      return;
    }

    const id = createId();
    if (tool === "arrow") {
      const el: WhiteboardElement = {
        id,
        type: "arrow",
        x: pt.x,
        y: pt.y,
        width: 0,
        height: 0,
        x2: pt.x + 80,
        y2: pt.y,
        color: "var(--txt-tertiary)",
      };
      commit([...elements, el]);
      setSelectedId(id);
      dragRef.current = { kind: "draw-arrow", id };
      return;
    }

    const newEl: WhiteboardElement = {
      id,
      type: tool,
      x: pt.x,
      y: pt.y,
      width: tool === "text" ? 180 : 160,
      height: tool === "text" ? 40 : tool === "sticky" ? 120 : 90,
      text: tool === "sticky" || tool === "text" ? "Note" : "",
      color:
        tool === "sticky"
          ? STICKY_COLORS[elements.length % STICKY_COLORS.length]
          : tool === "text"
            ? "transparent"
            : "var(--border-accent-strong)",
    };
    commit([...elements, newEl]);
    setSelectedId(id);
    setTool("select");
  };

  const handlePointerMove = (e: PointerEvent<SVGSVGElement>) => {
    const drag = dragRef.current;
    if (!drag) return;

    if (drag.kind === "pan") {
      setPan({
        x: drag.originX + (e.clientX - drag.startX),
        y: drag.originY + (e.clientY - drag.startY),
      });
      return;
    }

    const pt = toCanvasPoint(e.clientX, e.clientY);
    if (drag.kind === "draw-arrow") {
      setElements((prev) =>
        prev.map((el) => (el.id === drag.id ? { ...el, x2: pt.x, y2: pt.y } : el))
      );
      setDirty(true);
      return;
    }

    if (drag.kind === "move") {
      const dx = (e.clientX - drag.startX) / zoom;
      const dy = (e.clientY - drag.startY) / zoom;
      if (dx === 0 && dy === 0) return;
      drag.moved = true;
      setElements((prev) =>
        prev.map((el) =>
          el.id === drag.id
            ? {
                ...el,
                x: drag.origX + dx,
                y: drag.origY + dy,
                ...(el.type === "arrow"
                  ? { x2: (drag.origX2 ?? drag.origX) + dx, y2: (drag.origY2 ?? drag.origY) + dy }
                  : {}),
              }
            : el
        )
      );
      return;
    }

    if (drag.kind === "resize") {
      const dx = (e.clientX - drag.startX) / zoom;
      const dy = (e.clientY - drag.startY) / zoom;
      if (dx === 0 && dy === 0) return;
      drag.moved = true;
      setElements((prev) =>
        prev.map((el) =>
          el.id === drag.id
            ? {
                ...el,
                width: Math.max(48, drag.origW + dx),
                height: Math.max(32, drag.origH + dy),
              }
            : el
        )
      );
    }
  };

  const handlePointerUp = () => {
    const drag = dragRef.current;
    dragRef.current = null;
    if (drag && (drag.kind === "move" || drag.kind === "resize") && drag.moved) {
      setUndoStack((prev) => [...prev.slice(-49), drag.origElements]);
      setRedoStack([]);
      setDirty(true);
    }
  };

  const handleWheel = (e: WheelEvent<SVGSVGElement>) => {
    if (e.ctrlKey || e.metaKey) {
      e.preventDefault();
      const factor = e.deltaY < 0 ? 1.1 : 0.9;
      setZoom((z) => Math.min(3, Math.max(0.25, z * factor)));
    } else {
      setPan((p) => ({ x: p.x - e.deltaX, y: p.y - e.deltaY }));
    }
  };

  const handleDeleteSelected = () => {
    if (!selectedId || !canWrite) return;
    commit(elements.filter((el) => el.id !== selectedId));
    setSelectedId(null);
    setEditingId(null);
  };

  const selectedEl = elements.find((el) => el.id === selectedId) ?? null;

  return (
    <div className={cn("flex h-full w-full flex-col overflow-hidden rounded-xl border border-subtle bg-surface-1", className)}>
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-subtle bg-layer-1 px-2.5 py-1.5">
        <div className="flex flex-wrap items-center gap-1">
          {TOOL_BUTTONS.map(({ id, labelKey, icon: Icon }) => {
            const disabled = !canWrite && id !== "select" && id !== "pan";
            return (
              <Button
                key={id}
                variant={tool === id ? "secondary" : "ghost"}
                size="icon"
                disabled={disabled}
                title={t(labelKey)}
                aria-label={t(labelKey)}
                aria-pressed={tool === id}
                onClick={() => setTool(id)}
                className={cn(tool === id && "border-accent-subtle bg-accent-subtle text-accent-primary")}
              >
                <Icon className="h-3.5 w-3.5" />
              </Button>
            );
          })}

          <span className="mx-1 h-4 w-px bg-subtle" aria-hidden="true" />

          <Button
            variant="ghost"
            size="icon"
            disabled={!canWrite || undoStack.length === 0}
            title={t("actions.undo")}
            aria-label={t("actions.undo")}
            onClick={handleUndo}
          >
            <Undo2 className="h-3.5 w-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            disabled={!canWrite || redoStack.length === 0}
            title={t("actions.redo")}
            aria-label={t("actions.redo")}
            onClick={handleRedo}
          >
            <Redo2 className="h-3.5 w-3.5" />
          </Button>

          {selectedEl && canWrite && (
            <>
              <span className="mx-1 h-4 w-px bg-subtle" aria-hidden="true" />
              {selectedEl.type === "sticky" && onConvertToIssue && (
                <Button
                  variant="secondary"
                  size="xs"
                  onClick={() => onConvertToIssue(selectedEl)}
                >
                  <PlusSquare className="h-3 w-3" />
                  <span>{t("actions.convertToIssue")}</span>
                </Button>
              )}
              <Button
                variant="ghost"
                size="icon"
                title={t("actions.deleteSelected")}
                aria-label={t("actions.deleteSelected")}
                onClick={handleDeleteSelected}
              >
                <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
              </Button>
            </>
          )}
        </div>

        <div className="flex items-center gap-1">
          <Button
            variant="ghost"
            size="icon"
            title={t("actions.zoomOut")}
            aria-label={t("actions.zoomOut")}
            onClick={() => setZoom((z) => Math.max(0.25, z / 1.15))}
          >
            <ZoomOut className="h-3.5 w-3.5" />
          </Button>
          <span className="w-11 text-center text-11 text-secondary tabular-nums">
            {Math.round(zoom * 100)}%
          </span>
          <Button
            variant="ghost"
            size="icon"
            title={t("actions.zoomIn")}
            aria-label={t("actions.zoomIn")}
            onClick={() => setZoom((z) => Math.min(3, z * 1.15))}
          >
            <ZoomIn className="h-3.5 w-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            title={t("actions.resetZoom")}
            aria-label={t("actions.resetZoom")}
            onClick={() => {
              setPan({ x: 0, y: 0 });
              setZoom(1);
            }}
          >
            <RotateCcw className="h-3.5 w-3.5" />
          </Button>
          {canWrite && onSave && (
            <Button
              variant="primary"
              size="xs"
              loading={saving}
              disabled={!dirty && !saving}
              onClick={() => {
                onSave({ version: 1, elements, viewBox: { x: pan.x, y: pan.y, zoom } });
                setDirty(false);
              }}
            >
              <Save className="h-3 w-3" />
              <span>{saving ? t("actions.saving") : dirty ? t("actions.save") : t("actions.saved")}</span>
            </Button>
          )}
        </div>
      </div>

      <div className="relative flex-1 min-h-[420px] bg-canvas">
        <svg
          ref={svgRef}
          className={cn(
            "h-full w-full select-none touch-none",
            tool === "pan" ? "cursor-grab active:cursor-grabbing" : tool === "select" ? "cursor-default" : "cursor-crosshair"
          )}
          onPointerDown={handleCanvasPointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
          onPointerCancel={handlePointerUp}
          onWheel={handleWheel}
        >
          <defs>
            <marker
              id="wb-arrowhead"
              markerWidth="8"
              markerHeight="8"
              refX="7"
              refY="4"
              orient="auto"
            >
              <path d="M0,0 L8,4 L0,8 Z" fill="var(--txt-tertiary)" />
            </marker>
          </defs>
          <g transform={`translate(${pan.x}, ${pan.y}) scale(${zoom})`}>
            {elements.map((el) => {
              const selected = el.id === selectedId;
              const onElDown = (e: PointerEvent<SVGElement>) => {
                e.stopPropagation();
                setSelectedId(el.id);
                if (!canWrite || tool !== "select") return;
                dragRef.current = {
                  kind: "move",
                  id: el.id,
                  startX: e.clientX,
                  startY: e.clientY,
                  origX: el.x,
                  origY: el.y,
                  origX2: el.x2,
                  origY2: el.y2,
                  origElements: elementsRef.current,
                  moved: false,
                };
              };

              if (el.type === "arrow") {
                return (
                  <g key={el.id} onPointerDown={onElDown}>
                    <line
                      x1={el.x}
                      y1={el.y}
                      x2={el.x2 ?? el.x + 80}
                      y2={el.y2 ?? el.y}
                      stroke={selected ? "var(--bg-accent-primary)" : el.color}
                      strokeWidth={selected ? 2.5 : 2}
                      markerEnd="url(#wb-arrowhead)"
                    />
                  </g>
                );
              }

              return (
                <g
                  key={el.id}
                  onPointerDown={onElDown}
                  onDoubleClick={(e) => {
                    e.stopPropagation();
                    if (canWrite) {
                      editStartElementsRef.current = elementsRef.current;
                      setEditingId(el.id);
                    }
                  }}
                >
                  {el.type === "sticky" && (
                    <rect
                      x={el.x}
                      y={el.y}
                      width={el.width}
                      height={el.height}
                      rx={8}
                      fill={el.color}
                      stroke={selected ? "var(--bg-accent-primary)" : "var(--border-primary)"}
                      strokeWidth={selected ? 2 : 1}
                    />
                  )}
                  {el.type === "rect" && (
                    <rect
                      x={el.x}
                      y={el.y}
                      width={el.width}
                      height={el.height}
                      rx={6}
                      fill="var(--bg-surface-1)"
                      stroke={selected ? "var(--bg-accent-primary)" : el.color}
                      strokeWidth={2}
                    />
                  )}
                  {el.type === "ellipse" && (
                    <ellipse
                      cx={el.x + el.width / 2}
                      cy={el.y + el.height / 2}
                      rx={el.width / 2}
                      ry={el.height / 2}
                      fill="var(--bg-surface-1)"
                      stroke={selected ? "var(--bg-accent-primary)" : el.color}
                      strokeWidth={2}
                    />
                  )}

                  {editingId === el.id ? (
                    <foreignObject
                      x={el.x + 6}
                      y={el.y + 6}
                      width={Math.max(20, el.width - 12)}
                      height={Math.max(20, el.height - 12)}
                    >
                      <textarea
                        autoFocus
                        aria-label={t("tools.text")}
                        value={el.text ?? ""}
                        onChange={(e) => {
                          const txt = e.target.value;
                          setElements((prev) =>
                            prev.map((item) => (item.id === el.id ? { ...item, text: txt } : item))
                          );
                          setDirty(true);
                        }}
                        onBlur={() => {
                          const snapshot = editStartElementsRef.current;
                          editStartElementsRef.current = null;
                          if (snapshot) {
                            const prevEl = snapshot.find((item) => item.id === el.id);
                            const currEl = elementsRef.current.find((item) => item.id === el.id);
                            if (prevEl && currEl && (prevEl.text ?? "") !== (currEl.text ?? "")) {
                              setUndoStack((prev) => [...prev.slice(-49), snapshot]);
                              setRedoStack([]);
                              setDirty(true);
                            }
                          }
                          setEditingId(null);
                        }}
                        className={cn(
                          "h-full w-full resize-none bg-transparent text-12 outline-none",
                          el.type === "sticky" ? "text-slate-900" : "text-primary"
                        )}
                      />
                    </foreignObject>
                  ) : (
                    (el.text || el.type === "text") && (
                      <foreignObject
                        x={el.x + 8}
                        y={el.y + 8}
                        width={Math.max(20, el.width - 16)}
                        height={Math.max(20, el.height - 16)}
                        className="pointer-events-none"
                      >
                        <div
                          className={cn(
                            "h-full w-full overflow-hidden whitespace-pre-wrap break-words text-12",
                            el.type === "sticky" ? "text-slate-900" : "text-primary"
                          )}
                        >
                          {el.text}
                        </div>
                      </foreignObject>
                    )
                  )}

                  {selected && canWrite && (
                    <rect
                      x={el.x + el.width - 6}
                      y={el.y + el.height - 6}
                      width={12}
                      height={12}
                      rx={2}
                      fill="var(--bg-accent-primary)"
                      className="cursor-nwse-resize"
                      onPointerDown={(e) => {
                        e.stopPropagation();
                        dragRef.current = {
                          kind: "resize",
                          id: el.id,
                          startX: e.clientX,
                          startY: e.clientY,
                          origW: el.width,
                          origH: el.height,
                          origElements: elementsRef.current,
                          moved: false,
                        };
                      }}
                    />
                  )}
                </g>
              );
            })}
          </g>
        </svg>
      </div>
    </div>
  );
}
