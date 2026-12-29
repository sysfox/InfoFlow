import { Pause, Play } from "lucide-react";
import { useTranslation } from "react-i18next";
import { formatPrinterDuration } from "../printers/constants";
import {
  LINE_TYPE_COLORS,
  TOOLPATH_LINE_TYPES,
  type PlateSliceOutput,
  type PreviewColorMode,
} from "./engine/types";
import { cn } from "../../components/ui";

interface SlicerPreviewOverlayProps {
  slice: PlateSliceOutput;
  previewLayer: number;
  previewStepRatio: number;
  colorMode: PreviewColorMode;
  showTravel: boolean;
  isPlaying: boolean;
  onLayerChange: (layer: number) => void;
  onStepChange: (ratio: number) => void;
  onColorModeChange: (m: PreviewColorMode) => void;
  onToggleTravel: () => void;
  onTogglePlay: () => void;
}

export function SlicerPreviewOverlay(props: SlicerPreviewOverlayProps) {
  const { t } = useTranslation("slicer");
  const { slice, previewLayer, previewStepRatio, colorMode, showTravel, isPlaying } = props;
  const layerCount = Math.max(1, slice.stats.layerCount);
  const currentZ = slice.preview.layerZ[Math.min(layerCount - 1, Math.max(0, previewLayer - 1))] ?? 0;

  return (
    <>
      {/* Top-right floating stats & legend card */}
      <div className="pointer-events-auto absolute right-3 top-3 z-10 w-60 rounded-lg border border-subtle bg-surface-1/92 p-3 shadow-overlay-200 backdrop-blur-sm space-y-2.5">
        <div className="grid grid-cols-2 gap-2 text-12">
          <div>
            <div className="text-10 text-tertiary uppercase">{t("preview.time")}</div>
            <div className="font-code font-semibold text-primary">
              {formatPrinterDuration(slice.stats.estimatedSeconds)}
            </div>
          </div>
          <div>
            <div className="text-10 text-tertiary uppercase">{t("preview.weight")}</div>
            <div className="font-code font-semibold text-primary">{slice.stats.filamentWeightG.toFixed(1)} g</div>
          </div>
          <div>
            <div className="text-10 text-tertiary uppercase">{t("preview.layers")}</div>
            <div className="font-code text-primary">{layerCount}</div>
          </div>
          <div>
            <div className="text-10 text-tertiary uppercase">{t("preview.cost")}</div>
            <div className="font-code text-primary">${slice.stats.filamentCost.toFixed(2)}</div>
          </div>
        </div>

        {slice.stats.perFilament.length > 0 && (
          <div className="border-t border-subtle pt-2 space-y-1">
            {slice.stats.perFilament.map((f) => (
              <div key={f.slot} className="flex items-center justify-between text-11">
                <span className="inline-flex items-center gap-1.5 text-secondary truncate">
                  <span className="h-2.5 w-2.5 rounded-full border border-white/20 shrink-0" style={{ backgroundColor: f.color }} />
                  {f.name}
                </span>
                <span className="font-code text-primary">{f.weightG.toFixed(1)}g</span>
              </div>
            ))}
          </div>
        )}

        <div className="border-t border-subtle pt-2 space-y-1.5">
          <div className="inline-flex w-full rounded-md border border-subtle bg-layer-1 p-0.5 text-11">
            {(["line_type", "filament", "speed"] as PreviewColorMode[]).map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => props.onColorModeChange(m)}
                className={cn(
                  "flex-1 rounded-[4px] py-0.5 transition-colors",
                  colorMode === m ? "bg-surface-1 text-primary shadow-raised-100" : "text-tertiary hover:text-primary"
                )}
              >
                {t(`preview.colorMode.${m}` as "preview.colorMode.line_type")}
              </button>
            ))}
          </div>
          <label className="flex items-center gap-1.5 text-11 text-secondary">
            <input type="checkbox" checked={showTravel} onChange={props.onToggleTravel} />
            <span>{t("preview.showTravel")}</span>
          </label>
        </div>

        {colorMode === "line_type" && (
          <div className="border-t border-subtle pt-2 grid grid-cols-2 gap-x-2 gap-y-1 text-10">
            {TOOLPATH_LINE_TYPES.filter((lt) => lt !== "travel" || showTravel).map((lt) => (
              <div key={lt} className="flex items-center gap-1.5 text-secondary truncate">
                <span className="h-2 w-2 rounded-xs shrink-0" style={{ backgroundColor: LINE_TYPE_COLORS[lt] }} />
                <span className="truncate">{t(`preview.lineTypes.${lt}` as "preview.lineTypes.outer_wall")}</span>
              </div>
            ))}
          </div>
        )}

        {slice.stats.warnings.length > 0 && (
          <div className="border-t border-subtle pt-2 space-y-0.5">
            {slice.stats.warnings.map((w, i) => (
              <p key={i} className="text-10 text-warning-primary">{w}</p>
            ))}
          </div>
        )}
      </div>

      {/* Vertical layer slider on right edge */}
      <div className="pointer-events-auto absolute right-3 bottom-16 top-72 z-10 flex flex-col items-center gap-1.5 rounded-lg border border-subtle bg-surface-1/85 px-1.5 py-2 backdrop-blur-sm">
        <span className="text-10 font-code text-primary">{previewLayer}</span>
        <input
          type="range"
          min={1}
          max={layerCount}
          value={previewLayer}
          onChange={(e) => props.onLayerChange(Number(e.target.value))}
          aria-label={t("preview.layerSlider")}
          className="h-full w-4 accent-accent-primary [writing-mode:vertical-lr] [direction:rtl]"
        />
        <span className="text-10 font-code text-tertiary">{currentZ.toFixed(1)}</span>
      </div>

      {/* Bottom intra-layer step slider */}
      <div className="pointer-events-auto absolute bottom-12 left-1/2 -translate-x-1/2 z-10 flex items-center gap-2 rounded-full border border-subtle bg-surface-1/90 px-3 py-1.5 shadow-overlay-200 backdrop-blur-sm w-80 max-w-[90%]">
        <button
          type="button"
          onClick={props.onTogglePlay}
          aria-label={isPlaying ? t("preview.pause") : t("preview.play")}
          className="inline-flex h-6 w-6 items-center justify-center rounded-full bg-layer-2 text-primary hover:bg-layer-3"
        >
          {isPlaying ? <Pause className="h-3 w-3" /> : <Play className="h-3 w-3" />}
        </button>
        <input
          type="range"
          min={0}
          max={100}
          value={Math.round(previewStepRatio * 100)}
          onChange={(e) => props.onStepChange(Number(e.target.value) / 100)}
          aria-label={t("preview.stepSlider")}
          className="flex-1 accent-accent-primary"
        />
        <span className="text-10 font-code text-tertiary w-10 text-right">
          {Math.round(previewStepRatio * 100)}%
        </span>
      </div>
    </>
  );
}
