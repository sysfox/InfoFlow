import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowDownToLine, ChevronDown, ChevronUp, Crosshair, Lock, RotateCcw, Sparkles, Unlock } from "lucide-react";
import { cn } from "../../components/ui";
import { computeWorldBounds } from "./engine/transformMath";
import type { SceneObject, TransformMode } from "./engine/types";

interface SlicerTransformHudProps {
  object: SceneObject;
  livePatch: Partial<SceneObject> | null;
  transformMode: TransformMode;
  uniformScale: boolean;
  onToggleUniformScale: () => void;
  onUpdateObject: (id: string, patch: Partial<SceneObject>) => void;
  onCenter: () => void;
  onDropToBed: () => void;
  onAutoOrient: () => void;
  onResetTransform: () => void;
}

const RAD_TO_DEG = 180 / Math.PI;
const DEG_TO_RAD = Math.PI / 180;

function round1(n: number): number {
  return Math.round(n * 10) / 10;
}

function round2(n: number): number {
  return Math.round(n * 100) / 100;
}

function round3(n: number): number {
  return Math.round(n * 1000) / 1000;
}

function AxisInput({
  axis,
  colorClass,
  value,
  step,
  suffix,
  onChange,
}: {
  axis: "X" | "Y" | "Z";
  colorClass: string;
  value: number;
  step: number;
  suffix: string;
  onChange: (val: number) => void;
}) {
  return (
    <label className="flex items-center gap-1.5 text-11">
      <span className={cn("w-3 font-code font-semibold shrink-0", colorClass)}>{axis}</span>
      <input
        type="number"
        step={step}
        value={value}
        onChange={(e) => {
          const n = Number(e.target.value);
          if (Number.isFinite(n)) onChange(n);
        }}
        className="h-6 flex-1 min-w-0 rounded border border-subtle bg-layer-1 px-1.5 text-right text-11 font-code text-primary focus:outline-none focus:border-accent-primary"
      />
      <span className="w-6 text-10 text-tertiary shrink-0">{suffix}</span>
    </label>
  );
}

const AXES = ["X", "Y", "Z"] as const;
const AXIS_COLORS = ["text-rose-400", "text-emerald-400", "text-sky-400"] as const;

export function SlicerTransformHud({
  object,
  livePatch,
  transformMode,
  uniformScale,
  onToggleUniformScale,
  onUpdateObject,
  onCenter,
  onDropToBed,
  onAutoOrient,
  onResetTransform,
}: SlicerTransformHudProps) {
  const { t } = useTranslation("slicer");
  const [scaleUnit, setScaleUnit] = useState<"mm" | "%">("mm");
  const [collapsed, setCollapsed] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth < 640 : false
  );

  if (transformMode === "lay_on_face") return null;

  const effectivePos = livePatch?.position ?? object.position;
  const effectiveRot = livePatch?.rotation ?? object.rotation;
  const effectiveScale = livePatch?.scale ?? object.scale;
  const bounds = computeWorldBounds({
    triangles: object.triangles,
    bbox: object.bbox,
    position: effectivePos,
    rotation: effectiveRot,
    scale: effectiveScale,
    mirror: object.mirror,
  });

  const handleScaleChange = (axisIdx: number, inputVal: number) => {
    const baseDim = Math.max(0.01, object.bbox.size[axisIdx]);
    const nextAxisScale =
      scaleUnit === "%" ? Math.max(0.05, inputVal / 100) : Math.max(0.05, inputVal / baseDim);

    if (uniformScale) {
      const prevAxisScale = Math.max(0.05, Math.abs(object.scale[axisIdx]));
      const ratio = nextAxisScale / prevAxisScale;
      const next: [number, number, number] = [
        round3(Math.max(0.05, Math.abs(object.scale[0]) * ratio)),
        round3(Math.max(0.05, Math.abs(object.scale[1]) * ratio)),
        round3(Math.max(0.05, Math.abs(object.scale[2]) * ratio)),
      ];
      onUpdateObject(object.id, { scale: next });
    } else {
      const next: [number, number, number] = [...object.scale] as [number, number, number];
      next[axisIdx] = round3(nextAxisScale);
      onUpdateObject(object.id, { scale: next });
    }
  };

  return (
    <div
      className="pointer-events-auto absolute left-2 top-2 sm:left-3 sm:top-3 z-10 w-56 sm:w-60 max-w-[calc(100%-1rem)] rounded-lg border border-subtle bg-surface-1/92 p-2.5 shadow-overlay-200 backdrop-blur-sm space-y-2"
      data-testid="slicer-transform-hud"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="text-11 font-semibold text-primary truncate">{object.name}</span>
        <div className="flex items-center gap-1 shrink-0">
          {transformMode === "scale" && !collapsed && (
            <>
              <button
                type="button"
                onClick={onToggleUniformScale}
                title={t("hud.uniformScale")}
                aria-label={t("hud.uniformScale")}
                className={cn(
                  "inline-flex h-5 w-5 items-center justify-center rounded border text-10 transition-colors",
                  uniformScale
                    ? "border-accent-primary/50 bg-accent-primary/15 text-accent-primary"
                    : "border-subtle text-tertiary hover:text-primary"
                )}
              >
                {uniformScale ? <Lock className="h-3 w-3" /> : <Unlock className="h-3 w-3" />}
              </button>
              <button
                type="button"
                onClick={() => setScaleUnit((u) => (u === "mm" ? "%" : "mm"))}
                className="h-5 rounded border border-subtle bg-layer-1 px-1.5 text-10 font-code text-secondary hover:text-primary"
              >
                {scaleUnit}
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => setCollapsed((c) => !c)}
            aria-expanded={!collapsed}
            aria-label={object.name}
            className="sm:hidden inline-flex h-6 w-6 items-center justify-center rounded text-tertiary hover:text-primary hover:bg-layer-transparent-hover"
          >
            {collapsed ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronUp className="h-3.5 w-3.5" />}
          </button>
        </div>
      </div>

      {!collapsed && transformMode === "translate" && (
        <>
          <div className="space-y-1.5">
            {AXES.map((axis, idx) => (
              <AxisInput
                key={axis}
                axis={axis}
                colorClass={AXIS_COLORS[idx]}
                value={round2(effectivePos[idx])}
                step={1}
                suffix="mm"
                onChange={(val) => {
                  const next: [number, number, number] = [...object.position] as [number, number, number];
                  next[idx] = idx === 2 ? Math.max(0, round2(val)) : round2(val);
                  onUpdateObject(object.id, { position: next });
                }}
              />
            ))}
          </div>
          <div className="grid grid-cols-2 gap-1.5 pt-1 border-t border-subtle">
            <button
              type="button"
              onClick={onCenter}
              className="inline-flex items-center justify-center gap-1 rounded-md border border-subtle bg-layer-1 py-1 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            >
              <Crosshair className="h-3 w-3" />
              {t("hud.center")}
            </button>
            <button
              type="button"
              onClick={onDropToBed}
              className="inline-flex items-center justify-center gap-1 rounded-md border border-subtle bg-layer-1 py-1 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            >
              <ArrowDownToLine className="h-3 w-3" />
              {t("hud.dropToBed")}
            </button>
          </div>
        </>
      )}

      {!collapsed && transformMode === "rotate" && (
        <>
          <div className="space-y-1.5">
            {AXES.map((axis, idx) => (
              <div key={axis} className="flex items-center gap-1">
                <span className={cn("w-3 font-code text-11 font-semibold shrink-0", AXIS_COLORS[idx])}>
                  {axis}
                </span>
                <input
                  type="number"
                  step={5}
                  value={round1(effectiveRot[idx] * RAD_TO_DEG)}
                  onChange={(e) => {
                    const n = Number(e.target.value);
                    if (!Number.isFinite(n)) return;
                    const next: [number, number, number] = [...object.rotation] as [number, number, number];
                    next[idx] = Number((n * DEG_TO_RAD).toFixed(4));
                    onUpdateObject(object.id, { rotation: next });
                  }}
                  className="h-6 flex-1 min-w-0 rounded border border-subtle bg-layer-1 px-1.5 text-right text-11 font-code text-primary focus:outline-none focus:border-accent-primary"
                />
                <button
                  type="button"
                  onClick={() => {
                    const next: [number, number, number] = [...object.rotation] as [number, number, number];
                    next[idx] = Number((next[idx] - Math.PI / 2).toFixed(4));
                    onUpdateObject(object.id, { rotation: next });
                  }}
                  className="h-6 rounded border border-subtle bg-layer-1 px-1 text-10 font-code text-secondary hover:text-primary"
                >
                  -90°
                </button>
                <button
                  type="button"
                  onClick={() => {
                    const next: [number, number, number] = [...object.rotation] as [number, number, number];
                    next[idx] = Number((next[idx] + Math.PI / 2).toFixed(4));
                    onUpdateObject(object.id, { rotation: next });
                  }}
                  className="h-6 rounded border border-subtle bg-layer-1 px-1 text-10 font-code text-secondary hover:text-primary"
                >
                  +90°
                </button>
              </div>
            ))}
          </div>
          <div className="grid grid-cols-2 gap-1.5 pt-1 border-t border-subtle">
            <button
              type="button"
              onClick={onAutoOrient}
              className="inline-flex items-center justify-center gap-1 rounded-md border border-subtle bg-layer-1 py-1 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            >
              <Sparkles className="h-3 w-3" />
              {t("hud.autoFlat")}
            </button>
            <button
              type="button"
              onClick={() =>
                onUpdateObject(object.id, {
                  rotation: [0, 0, 0],
                  position: [object.position[0], object.position[1], 0],
                })
              }
              className="inline-flex items-center justify-center gap-1 rounded-md border border-subtle bg-layer-1 py-1 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            >
              <RotateCcw className="h-3 w-3" />
              {t("hud.reset")}
            </button>
          </div>
        </>
      )}

      {!collapsed && transformMode === "scale" && (
        <>
          <div className="space-y-1.5">
            {AXES.map((axis, idx) => (
              <AxisInput
                key={axis}
                axis={axis}
                colorClass={AXIS_COLORS[idx]}
                value={
                  scaleUnit === "%"
                    ? round1(Math.abs(effectiveScale[idx]) * 100)
                    : round2(object.bbox.size[idx] * Math.abs(effectiveScale[idx]))
                }
                step={scaleUnit === "%" ? 5 : 1}
                suffix={scaleUnit}
                onChange={(val) => handleScaleChange(idx, val)}
              />
            ))}
          </div>
          <div className="flex items-center justify-between gap-1.5 pt-1 border-t border-subtle">
            <span className="text-10 font-code text-tertiary truncate">
              {bounds.size.map((v) => v.toFixed(1)).join("×")} mm
            </span>
            <button
              type="button"
              onClick={() => onUpdateObject(object.id, { scale: [1, 1, 1] })}
              className="inline-flex items-center gap-1 rounded-md border border-subtle bg-layer-1 px-2 py-0.5 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary shrink-0"
            >
              <RotateCcw className="h-3 w-3" />
              {t("hud.resetScale")}
            </button>
          </div>
        </>
      )}

      {!collapsed && transformMode === "translate" && (
        <div className="flex justify-end">
          <button
            type="button"
            onClick={onResetTransform}
            className="text-10 text-tertiary hover:text-primary"
          >
            {t("hud.reset")}
          </button>
        </div>
      )}
    </div>
  );
}
