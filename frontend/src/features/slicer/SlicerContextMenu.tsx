import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import {
  ArrowDownToLine,
  Copy,
  Crosshair,
  LayoutGrid,
  Maximize2,
  Plus,
  RotateCcw,
  Sparkles,
  Trash2,
} from "lucide-react";
import type { FilamentProfile, SceneObject } from "./engine/types";

interface SlicerContextMenuProps {
  x: number;
  y: number;
  object: SceneObject | null;
  filaments: FilamentProfile[];
  onClose: () => void;
  onCenter: () => void;
  onDropToBed: () => void;
  onLayOnFace: () => void;
  onAutoOrient: () => void;
  onRotate90: (axisIdx: 0 | 1 | 2) => void;
  onMirror: (axisIdx: 0 | 1 | 2) => void;
  onSetFilament: (slotIdx: number) => void;
  onClone: () => void;
  onResetTransform: () => void;
  onDelete: () => void;
  onArrange: () => void;
  onFitView: () => void;
  onResetView: () => void;
  onAddPlate: () => void;
}

export function SlicerContextMenu(props: SlicerContextMenuProps) {
  const { t } = useTranslation("slicer");
  const menuRef = useRef<HTMLDivElement>(null);
  const onCloseRef = useRef(props.onClose);
  onCloseRef.current = props.onClose;

  useEffect(() => {
    const onPointerDown = (e: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        onCloseRef.current();
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onCloseRef.current();
    };
    window.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  const act = (fn: () => void) => {
    fn();
    props.onClose();
  };

  // Clamp loosely inside parent viewport
  const left = `min(${Math.max(8, Math.round(props.x))}px, calc(100% - 220px))`;
  const top = `min(${Math.max(8, Math.round(props.y))}px, calc(100% - 340px))`;

  return (
    <div
      ref={menuRef}
      style={{ left, top }}
      className="absolute z-30 w-52 rounded-lg border border-subtle bg-surface-1/96 p-1 shadow-overlay-200 backdrop-blur-sm text-12 text-primary"
      onContextMenu={(e) => e.preventDefault()}
    >
      {props.object ? (
        <div className="space-y-0.5">
          <div className="px-2 py-1 text-10 font-semibold text-tertiary truncate border-b border-subtle mb-0.5">
            {props.object.name}
          </div>

          <button
            type="button"
            onClick={() => act(props.onCenter)}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <Crosshair className="h-3.5 w-3.5 text-tertiary" />
            <span>{t("context.center")}</span>
          </button>
          <button
            type="button"
            onClick={() => act(props.onDropToBed)}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <ArrowDownToLine className="h-3.5 w-3.5 text-tertiary" />
            <span>{t("context.dropToBed")}</span>
          </button>
          <button
            type="button"
            onClick={() => act(props.onLayOnFace)}
            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <span className="inline-flex items-center gap-2">
              <ArrowDownToLine className="h-3.5 w-3.5 text-accent-primary" />
              {t("context.layOnFace")}
            </span>
            <span className="text-10 font-code text-tertiary">F</span>
          </button>
          <button
            type="button"
            onClick={() => act(props.onAutoOrient)}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <Sparkles className="h-3.5 w-3.5 text-tertiary" />
            <span>{t("context.autoFlat")}</span>
          </button>

          <div className="border-t border-subtle my-1 pt-1 px-2 flex items-center justify-between gap-1">
            <span className="text-10 text-tertiary">{t("context.rotate90")}</span>
            <div className="flex gap-1">
              {(["X", "Y", "Z"] as const).map((axis, idx) => (
                <button
                  key={axis}
                  type="button"
                  onClick={() => act(() => props.onRotate90(idx as 0 | 1 | 2))}
                  className="rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-10 font-code hover:bg-layer-transparent-hover"
                >
                  {axis}
                </button>
              ))}
            </div>
          </div>

          <div className="px-2 pb-1 flex items-center justify-between gap-1">
            <span className="text-10 text-tertiary">{t("context.mirror")}</span>
            <div className="flex gap-1">
              {(["X", "Y", "Z"] as const).map((axis, idx) => (
                <button
                  key={axis}
                  type="button"
                  onClick={() => act(() => props.onMirror(idx as 0 | 1 | 2))}
                  className="rounded border border-subtle bg-layer-1 px-1.5 py-0.5 text-10 font-code hover:bg-layer-transparent-hover"
                >
                  {axis}
                </button>
              ))}
            </div>
          </div>

          {props.filaments.length > 0 && (
            <div className="border-t border-subtle my-1 pt-1 px-2 pb-1">
              <div className="text-10 text-tertiary mb-1">{t("context.filament")}</div>
              <div className="flex flex-wrap gap-1.5">
                {props.filaments.map((f, idx) => (
                  <button
                    key={f.id}
                    type="button"
                    title={`#${idx + 1} ${f.name}`}
                    onClick={() => act(() => props.onSetFilament(idx))}
                    className={`h-4 w-4 rounded-full border transition-transform hover:scale-110 ${
                      props.object?.filamentSlot === idx ? "border-white ring-1 ring-accent-primary" : "border-white/25"
                    }`}
                    style={{ backgroundColor: f.color }}
                  />
                ))}
              </div>
            </div>
          )}

          <div className="border-t border-subtle my-1 pt-0.5 space-y-0.5">
            <button
              type="button"
              onClick={() => act(props.onClone)}
              className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
            >
              <span className="inline-flex items-center gap-2">
                <Copy className="h-3.5 w-3.5 text-tertiary" />
                {t("context.clone")}
              </span>
              <span className="text-10 font-code text-tertiary">Ctrl+D</span>
            </button>
            <button
              type="button"
              onClick={() => act(props.onResetTransform)}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
            >
              <RotateCcw className="h-3.5 w-3.5 text-tertiary" />
              <span>{t("context.resetTransform")}</span>
            </button>
            <button
              type="button"
              onClick={() => act(props.onDelete)}
              className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-danger-primary hover:bg-danger-subtle/20"
            >
              <span className="inline-flex items-center gap-2">
                <Trash2 className="h-3.5 w-3.5" />
                {t("context.delete")}
              </span>
              <span className="text-10 font-code opacity-75">Del</span>
            </button>
          </div>
        </div>
      ) : (
        <div className="space-y-0.5">
          <button
            type="button"
            onClick={() => act(props.onArrange)}
            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <span className="inline-flex items-center gap-2">
              <LayoutGrid className="h-3.5 w-3.5 text-tertiary" />
              {t("context.arrange")}
            </span>
            <span className="text-10 font-code text-tertiary">A</span>
          </button>
          <button
            type="button"
            onClick={() => act(props.onFitView)}
            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <span className="inline-flex items-center gap-2">
              <Maximize2 className="h-3.5 w-3.5 text-tertiary" />
              {t("context.fitView")}
            </span>
            <span className="text-10 font-code text-tertiary">Space</span>
          </button>
          <button
            type="button"
            onClick={() => act(props.onResetView)}
            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
          >
            <span className="inline-flex items-center gap-2">
              <RotateCcw className="h-3.5 w-3.5 text-tertiary" />
              {t("context.resetView")}
            </span>
            <span className="text-10 font-code text-tertiary">0</span>
          </button>
          <div className="border-t border-subtle my-1 pt-0.5">
            <button
              type="button"
              onClick={() => act(props.onAddPlate)}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left hover:bg-layer-transparent-hover"
            >
              <Plus className="h-3.5 w-3.5 text-tertiary" />
              <span>{t("context.addPlate")}</span>
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
