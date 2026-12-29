import { Plus, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "../../components/ui";
import type { PlateInfo } from "./store";

interface SlicerPlateStripProps {
  plates: PlateInfo[];
  activePlateIndex: number;
  objectCountByPlate: Record<number, number>;
  onSelectPlate: (idx: number) => void;
  onAddPlate: () => void;
  onRemovePlate: (idx: number) => void;
}

export function SlicerPlateStrip({
  plates,
  activePlateIndex,
  objectCountByPlate,
  onSelectPlate,
  onAddPlate,
  onRemovePlate,
}: SlicerPlateStripProps) {
  const { t } = useTranslation("slicer");

  return (
    <div className="pointer-events-auto inline-flex items-center gap-1 rounded-full border border-subtle sm:border-white/15 bg-layer-1 sm:bg-surface-1/90 px-1.5 sm:px-2 py-0.5 sm:py-1 sm:shadow-overlay-200 backdrop-blur-sm overflow-x-auto scrollbar-none max-w-full">
      {plates.map((plate) => {
        const active = plate.index === activePlateIndex;
        const count = objectCountByPlate[plate.index] ?? 0;
        return (
          <div
            key={plate.index}
            className={cn(
              "inline-flex items-center gap-1 rounded-full h-7 sm:h-auto px-2 sm:px-2.5 py-0.5 text-12 transition-colors shrink-0 whitespace-nowrap",
              active ? "bg-accent-primary text-white" : "text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            )}
          >
            <button type="button" onClick={() => onSelectPlate(plate.index)} className="inline-flex items-center gap-1.5">
              <span>{t("plates.label", { n: plate.index + 1 })}</span>
              {count > 0 && (
                <span className={cn("rounded-full px-1.5 text-10 font-code", active ? "bg-white/25" : "bg-layer-2")}>
                  {count}
                </span>
              )}
            </button>
            {plates.length > 1 && (
              <button
                type="button"
                aria-label={t("plates.remove", { n: plate.index + 1 })}
                onClick={(e) => {
                  e.stopPropagation();
                  onRemovePlate(plate.index);
                }}
                className={cn("ml-0.5 rounded-full p-0.5 hover:bg-black/20", active ? "text-white/80" : "text-tertiary")}
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>
        );
      })}
      <button
        type="button"
        aria-label={t("plates.add")}
        onClick={onAddPlate}
        className="inline-flex h-7 w-7 sm:h-6 sm:w-6 shrink-0 items-center justify-center rounded-full text-secondary hover:bg-layer-transparent-hover hover:text-primary"
      >
        <Plus className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}
