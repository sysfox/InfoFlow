import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Copy, Eye, EyeOff, Plus, RefreshCw, Save, Trash2, X } from "lucide-react";
import { Button, cn, Input } from "../../components/ui";
import { computeWorldBounds } from "./engine/transformMath";
import {
  BUILTIN_FILAMENT_PROFILES,
  BUILTIN_PRINTER_PROFILES,
  BUILTIN_PROCESS_PROFILES,
  DEFAULT_SLOT_COLORS,
  FILAMENT_CATEGORY_ORDER,
  matchFilamentProfile,
  matchPrinterProfile,
} from "./engine/profiles";
import type {
  AdhesionType,
  BedPlateType,
  FilamentProfile,
  InfillPattern,
  PrinterProfile,
  ProcessProfile,
  SceneObject,
  SeamPosition,
  SlicerPresetDTO,
  SupportType,
  WallOrder,
} from "./engine/types";
import type { ManagedPrinter } from "../printers/types";

type ParamTab = "quality" | "strength" | "speed" | "support" | "others";

interface SlicerLeftPanelProps {
  mobileOpen?: boolean;
  onCloseMobile?: () => void;
  canManage: boolean;
  printers: ManagedPrinter[];
  selectedPrinterId: string;
  onSelectWorkspacePrinter: (printerId: string) => void;
  printerProfile: PrinterProfile;
  onChangePrinterProfile: (p: PrinterProfile) => void;
  bedPlateType: BedPlateType;
  onChangeBedPlateType: (t: BedPlateType) => void;
  filaments: FilamentProfile[];
  onChangeFilaments: (next: FilamentProfile[]) => void;
  onSyncAms?: () => void;
  syncingAms?: boolean;
  processProfile: ProcessProfile;
  onChangeProcessProfile: (next: ProcessProfile) => void;
  customPresets: SlicerPresetDTO[];
  onSavePreset: (name: string) => void;
  onSaveFilamentPreset?: (fil: FilamentProfile, name: string) => void;
  onDeletePreset: (id: string) => void;
  onLoadPreset: (preset: SlicerPresetDTO) => void;
  plateObjects: SceneObject[];
  selectedObjectId: string | null;
  onSelectObject: (id: string) => void;
  onUpdateObject: (id: string, patch: Partial<SceneObject>) => void;
  onCloneObject: (id: string) => void;
  onDeleteObject: (id: string) => void;
}

function NumRow({
  label,
  value,
  step = 1,
  min,
  max,
  unit,
  onChange,
}: {
  label: string;
  value: number;
  step?: number;
  min?: number;
  max?: number;
  unit?: string;
  onChange: (v: number) => void;
}) {
  return (
    <label className="flex items-center justify-between gap-2 text-12">
      <span className="text-secondary truncate">{label}</span>
      <div className="flex items-center gap-1 shrink-0">
        <input
          type="number"
          value={value}
          step={step}
          min={min}
          max={max}
          onChange={(e) => {
            const n = Number(e.target.value);
            if (Number.isFinite(n)) onChange(n);
          }}
          className="h-6 w-16 rounded border border-subtle bg-layer-1 px-1.5 text-right text-11 font-code text-primary focus:outline-none focus:border-accent-primary"
        />
        {unit && <span className="text-10 text-tertiary w-7">{unit}</span>}
      </div>
    </label>
  );
}

function resolveSlotSelectValue(fil: FilamentProfile, filamentPresets: SlicerPresetDTO[]): string {
  if (fil.profileId) {
    if (fil.profileId.startsWith("preset:")) {
      const pid = fil.profileId.slice(7);
      if (filamentPresets.some((cp) => cp.id === pid)) return fil.profileId;
    } else if (BUILTIN_FILAMENT_PROFILES.some((b) => b.id === fil.profileId)) {
      return fil.profileId;
    }
  }
  const exact = BUILTIN_FILAMENT_PROFILES.find(
    (b) => b.material === fil.material && b.name === fil.name
  );
  if (exact) return exact.id;
  return matchFilamentProfile(fil.name || fil.material).id;
}

export function SlicerLeftPanel(props: SlicerLeftPanelProps) {
  const { t } = useTranslation("slicer");
  const [scope, setScope] = useState<"global" | "objects">("global");
  const [paramTab, setParamTab] = useState<ParamTab>("quality");
  const [presetName, setPresetName] = useState("");
  const [showSaveRow, setShowSaveRow] = useState(false);
  const [expandedSlotId, setExpandedSlotId] = useState<string | null>(null);
  const [filPresetName, setFilPresetName] = useState("");

  const p = props.processProfile;

  const setQuality = (patch: Partial<ProcessProfile["quality"]>) =>
    props.onChangeProcessProfile({ ...p, quality: { ...p.quality, ...patch } });
  const setStrength = (patch: Partial<ProcessProfile["strength"]>) =>
    props.onChangeProcessProfile({ ...p, strength: { ...p.strength, ...patch } });
  const setSpeed = (patch: Partial<ProcessProfile["speed"]>) =>
    props.onChangeProcessProfile({ ...p, speed: { ...p.speed, ...patch } });
  const setSupport = (patch: Partial<ProcessProfile["support"]>) =>
    props.onChangeProcessProfile({ ...p, support: { ...p.support, ...patch } });
  const setOthers = (patch: Partial<ProcessProfile["others"]>) =>
    props.onChangeProcessProfile({ ...p, others: { ...p.others, ...patch } });

  const processPresets = props.customPresets.filter((cp) => cp.kind === "process");
  const filamentPresets = props.customPresets.filter((cp) => cp.kind === "filament");

  const handleAddSlot = () => {
    if (props.filaments.length >= 16) return;
    const idx = props.filaments.length;
    const base = BUILTIN_FILAMENT_PROFILES[0];
    props.onChangeFilaments([
      ...props.filaments,
      {
        ...base,
        id: `slot_${Date.now()}`,
        profileId: base.id,
        name: base.name,
        color: DEFAULT_SLOT_COLORS[idx % DEFAULT_SLOT_COLORS.length],
      },
    ]);
  };

  const handleRemoveSlot = (idx: number) => {
    if (props.filaments.length <= 1) return;
    const removed = props.filaments[idx];
    if (removed && expandedSlotId === removed.id) setExpandedSlotId(null);
    props.onChangeFilaments(props.filaments.filter((_, i) => i !== idx));
  };

  const updateSlot = (idx: number, patch: Partial<FilamentProfile>) => {
    props.onChangeFilaments(
      props.filaments.map((cur, i) => (i === idx ? { ...cur, ...patch } : cur))
    );
  };

  const handleSelectSlotMaterial = (idx: number, val: string) => {
    if (val.startsWith("preset:")) {
      const presetId = val.slice(7);
      const preset = filamentPresets.find((cp) => cp.id === presetId);
      if (!preset) return;
      const s = preset.settings as Partial<FilamentProfile>;
      const fallback = matchFilamentProfile(s.material || preset.name);
      props.onChangeFilaments(
        props.filaments.map((cur, i) =>
          i === idx
            ? {
                ...fallback,
                ...s,
                id: cur.id,
                profileId: val,
                name: preset.name,
                color: cur.color,
              }
            : cur
        )
      );
      return;
    }
    const base = BUILTIN_FILAMENT_PROFILES.find((f) => f.id === val);
    if (!base) return;
    props.onChangeFilaments(
      props.filaments.map((cur, i) =>
        i === idx ? { ...base, id: cur.id, profileId: base.id, color: cur.color } : cur
      )
    );
  };

  return (
    <div
      className={cn(
        props.mobileOpen
          ? "fixed inset-0 z-40 flex lg:static lg:z-auto lg:h-full"
          : "hidden lg:flex lg:h-full"
      )}
    >
      {props.mobileOpen && props.onCloseMobile && (
        <div
          data-state="open"
          className="if-drawer-backdrop fixed inset-0 bg-backdrop backdrop-blur-[2px] lg:hidden"
          onClick={props.onCloseMobile}
          aria-hidden="true"
        />
      )}
      <aside
        data-state={props.mobileOpen ? "open" : undefined}
        className={cn(
          "relative z-10 w-80 max-w-[88dvw] lg:w-76 shrink-0 border-r border-subtle bg-surface-1 flex flex-col min-h-0 h-full overflow-hidden pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] lg:pt-0 lg:pb-0 shadow-overlay-200 lg:shadow-none",
          props.mobileOpen && "if-drawer-panel-left lg:animate-none"
        )}
      >
        {props.onCloseMobile && (
          <div className="lg:hidden flex items-center justify-between gap-2 px-3 py-2.5 border-b border-subtle shrink-0">
            <span className="text-13 font-semibold text-primary">{t("panel.title")}</span>
            <button
              type="button"
              onClick={props.onCloseMobile}
              aria-label={t("viewport.cancel")}
              className="if-touch-target inline-flex h-9 w-9 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}
        <div className="flex-1 overflow-y-auto overscroll-contain p-3 space-y-4">
        {/* Printer & Plate section */}
        <div className="space-y-2">
          <div className="text-11 font-semibold uppercase tracking-wider text-tertiary">
            {t("panel.printer")}
          </div>

          {props.printers.length > 0 && (
            <select
              aria-label={t("panel.workspacePrinter")}
              value={props.selectedPrinterId}
              onChange={(e) => {
                const pid = e.target.value;
                props.onSelectWorkspacePrinter(pid);
                const found = props.printers.find((pr) => pr.id === pid);
                if (found) {
                  props.onChangePrinterProfile(matchPrinterProfile(found.brand, found.model));
                }
              }}
              className="h-7 w-full rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
            >
              <option value="">{t("panel.choosePrinterProfile")}</option>
              {props.printers.map((pr) => (
                <option key={pr.id} value={pr.id}>
                  {pr.name} ({pr.model || pr.brand})
                </option>
              ))}
            </select>
          )}

          <select
            aria-label={t("panel.printerModel")}
            value={props.printerProfile.id}
            onChange={(e) => {
              const found = BUILTIN_PRINTER_PROFILES.find((pr) => pr.id === e.target.value);
              if (found) props.onChangePrinterProfile(found);
            }}
            className="h-7 w-full rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
          >
            <optgroup label="Bambu Lab">
              {BUILTIN_PRINTER_PROFILES.filter((pr) => pr.brand === "bambulab").map((pr) => (
                <option key={pr.id} value={pr.id}>
                  {pr.name} ({pr.bedWidth}×{pr.bedDepth})
                </option>
              ))}
            </optgroup>
            <optgroup label="FlashForge">
              {BUILTIN_PRINTER_PROFILES.filter((pr) => pr.brand === "flashforge").map((pr) => (
                <option key={pr.id} value={pr.id}>
                  {pr.name} ({pr.bedWidth}×{pr.bedDepth})
                </option>
              ))}
            </optgroup>
          </select>

          <div className="grid grid-cols-2 gap-1.5">
            <select
              aria-label={t("panel.bedPlate")}
              value={props.bedPlateType}
              onChange={(e) => props.onChangeBedPlateType(e.target.value as BedPlateType)}
              className="h-7 rounded-md border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
            >
              <option value="textured_pei">{t("plateTypes.textured_pei")}</option>
              <option value="smooth_pei">{t("plateTypes.smooth_pei")}</option>
              <option value="cool_plate">{t("plateTypes.cool_plate")}</option>
              <option value="engineering">{t("plateTypes.engineering")}</option>
            </select>
            <select
              aria-label={t("panel.nozzle")}
              value={props.printerProfile.nozzleDiameter}
              onChange={(e) =>
                props.onChangePrinterProfile({
                  ...props.printerProfile,
                  nozzleDiameter: Number(e.target.value),
                })
              }
              className="h-7 rounded-md border border-subtle bg-layer-1 px-1.5 text-11 font-code text-primary"
            >
              {[0.2, 0.4, 0.6, 0.8].map((d) => (
                <option key={d} value={d}>
                  Ø {d.toFixed(1)} mm
                </option>
              ))}
            </select>
          </div>
        </div>

        {/* Filaments / AMS / IFS */}
        <div className="space-y-2 border-t border-subtle pt-3">
          <div className="flex items-center justify-between">
            <span className="text-11 font-semibold uppercase tracking-wider text-tertiary">
              {t("panel.filaments")}
            </span>
            <div className="flex items-center gap-1">
              {props.selectedPrinterId && props.onSyncAms && (
                <button
                  type="button"
                  title={t("panel.syncAms")}
                  onClick={props.onSyncAms}
                  className="inline-flex h-5 w-5 items-center justify-center rounded text-tertiary hover:bg-layer-transparent-hover hover:text-primary"
                  aria-label={t("panel.syncAms")}
                >
                  <RefreshCw className={cn("h-3 w-3", props.syncingAms && "animate-spin")} />
                </button>
              )}
              <button
                type="button"
                title={t("panel.addFilament")}
                onClick={handleAddSlot}
                className="inline-flex h-5 w-5 items-center justify-center rounded text-tertiary hover:bg-layer-transparent-hover hover:text-primary"
                aria-label={t("panel.addFilament")}
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>

          <div className="space-y-1.5">
            {props.filaments.map((fil, idx) => {
              const isExpanded = expandedSlotId === fil.id;
              const selectValue = resolveSlotSelectValue(fil, filamentPresets);
              const matchedPresetId =
                fil.profileId && fil.profileId.startsWith("preset:")
                  ? fil.profileId.slice(7)
                  : null;
              const canDeleteFilPreset =
                Boolean(matchedPresetId) &&
                filamentPresets.some((cp) => cp.id === matchedPresetId) &&
                props.canManage;

              return (
                <div
                  key={fil.id}
                  className="rounded-md border border-subtle bg-layer-1 px-1.5 py-1"
                >
                  <div className="flex items-center gap-1.5">
                    <span className="text-10 font-code text-tertiary w-3">{idx + 1}</span>
                    <input
                      type="color"
                      aria-label={`${t("panel.filamentColor")} ${idx + 1}`}
                      value={fil.color}
                      onChange={(e) => updateSlot(idx, { color: e.target.value })}
                      className="h-5 w-5 cursor-pointer rounded border-0 bg-transparent p-0"
                    />
                    <select
                      aria-label={`${t("panel.filamentMaterial")} ${idx + 1}`}
                      value={selectValue}
                      onChange={(e) => handleSelectSlotMaterial(idx, e.target.value)}
                      className="h-6 flex-1 min-w-0 rounded border border-transparent bg-transparent text-11 text-primary focus:border-accent-primary focus:outline-none"
                    >
                      {FILAMENT_CATEGORY_ORDER.map((cat) => (
                        <optgroup key={cat} label={t(`filamentCategories.${cat}`)}>
                          {BUILTIN_FILAMENT_PROFILES.filter((bp) => bp.category === cat).map(
                            (bp) => (
                              <option key={bp.id} value={bp.id}>
                                {bp.name}
                              </option>
                            )
                          )}
                        </optgroup>
                      ))}
                      {filamentPresets.length > 0 && (
                        <optgroup label={t("panel.customPresets")}>
                          {filamentPresets.map((cp) => (
                            <option key={cp.id} value={`preset:${cp.id}`}>
                              {cp.name}
                            </option>
                          ))}
                        </optgroup>
                      )}
                    </select>
                    <button
                      type="button"
                      title={t("filamentParams.editSlot")}
                      aria-label={`${t("filamentParams.editSlot")} ${idx + 1}`}
                      aria-expanded={isExpanded}
                      onClick={() => {
                        setExpandedSlotId(isExpanded ? null : fil.id);
                        setFilPresetName(fil.name);
                      }}
                      className={cn(
                        "rounded px-1 py-0.5 text-10 font-code shrink-0 transition-colors",
                        isExpanded
                          ? "bg-accent-primary/15 text-accent-primary"
                          : "text-tertiary hover:bg-layer-transparent-hover hover:text-primary"
                      )}
                    >
                      {fil.nozzleTemp}°
                    </button>
                    {props.filaments.length > 1 && (
                      <button
                        type="button"
                        aria-label={t("panel.removeFilament")}
                        onClick={() => handleRemoveSlot(idx)}
                        className="text-tertiary hover:text-danger-primary"
                      >
                        <Trash2 className="h-3 w-3" />
                      </button>
                    )}
                  </div>

                  {isExpanded && (
                    <div className="mt-1.5 space-y-1.5 border-t border-subtle pt-2">
                      <label className="flex items-center justify-between gap-2 text-12">
                        <span className="text-secondary truncate">{t("filamentParams.name")}</span>
                        <input
                          type="text"
                          value={fil.name}
                          onChange={(e) => updateSlot(idx, { name: e.target.value })}
                          className="h-6 w-28 rounded border border-subtle bg-surface-1 px-1.5 text-11 text-primary focus:outline-none focus:border-accent-primary"
                        />
                      </label>
                      <label className="flex items-center justify-between gap-2 text-12">
                        <span className="text-secondary truncate">{t("filamentParams.material")}</span>
                        <input
                          type="text"
                          value={fil.material}
                          onChange={(e) => updateSlot(idx, { material: e.target.value })}
                          className="h-6 w-28 rounded border border-subtle bg-surface-1 px-1.5 text-11 font-code text-primary focus:outline-none focus:border-accent-primary"
                        />
                      </label>
                      <NumRow label={t("filamentParams.nozzleTemp")} value={fil.nozzleTemp} step={5} min={150} max={400} unit="°C" onChange={(v) => updateSlot(idx, { nozzleTemp: v })} />
                      <NumRow label={t("filamentParams.nozzleFirst")} value={fil.nozzleTempFirstLayer} step={5} min={150} max={400} unit="°C" onChange={(v) => updateSlot(idx, { nozzleTempFirstLayer: v })} />
                      <NumRow label={t("filamentParams.bedTemp")} value={fil.bedTemp} step={5} min={0} max={150} unit="°C" onChange={(v) => updateSlot(idx, { bedTemp: v })} />
                      <NumRow label={t("filamentParams.bedFirst")} value={fil.bedTempFirstLayer} step={5} min={0} max={150} unit="°C" onChange={(v) => updateSlot(idx, { bedTempFirstLayer: v })} />
                      <NumRow label={t("filamentParams.chamberTemp")} value={fil.chamberTemp} step={5} min={0} max={100} unit="°C" onChange={(v) => updateSlot(idx, { chamberTemp: v })} />
                      <NumRow label={t("filamentParams.flowRatio")} value={fil.flowRatio} step={0.01} min={0.5} max={1.5} onChange={(v) => updateSlot(idx, { flowRatio: v })} />
                      <NumRow label={t("filamentParams.fanMin")} value={fil.fanMinPct} step={5} min={0} max={100} unit="%" onChange={(v) => updateSlot(idx, { fanMinPct: v })} />
                      <NumRow label={t("filamentParams.fanMax")} value={fil.fanMaxPct} step={5} min={0} max={100} unit="%" onChange={(v) => updateSlot(idx, { fanMaxPct: v })} />
                      <NumRow label={t("filamentParams.retraction")} value={fil.retractionMm} step={0.1} min={0} max={10} unit="mm" onChange={(v) => updateSlot(idx, { retractionMm: v })} />
                      <NumRow label={t("filamentParams.retractionSpeed")} value={fil.retractionSpeedMmS} step={5} min={5} max={100} unit="mm/s" onChange={(v) => updateSlot(idx, { retractionSpeedMmS: v })} />
                      <NumRow label={t("filamentParams.density")} value={fil.densityGcm3} step={0.01} min={0.5} max={3.0} unit="g/cm³" onChange={(v) => updateSlot(idx, { densityGcm3: v })} />
                      <NumRow label={t("filamentParams.costPerKg")} value={fil.costPerKg} step={1} min={0} max={500} unit="$/kg" onChange={(v) => updateSlot(idx, { costPerKg: v })} />

                      {props.canManage && props.onSaveFilamentPreset && (
                        <div className="space-y-1 border-t border-subtle pt-1.5">
                          <div className="flex items-center gap-1">
                            <Input
                              placeholder={t("filamentParams.savePreset")}
                              value={filPresetName}
                              onChange={(e) => setFilPresetName(e.target.value)}
                            />
                            <Button
                              size="sm"
                              variant="primary"
                              disabled={!filPresetName.trim()}
                              onClick={() => {
                                props.onSaveFilamentPreset?.(fil, filPresetName.trim());
                                setFilPresetName("");
                              }}
                            >
                              {t("panel.save")}
                            </Button>
                          </div>
                          {canDeleteFilPreset && matchedPresetId && (
                            <button
                              type="button"
                              onClick={() => props.onDeletePreset(matchedPresetId)}
                              className="text-11 text-danger-primary hover:underline"
                            >
                              {t("filamentParams.deletePreset")}
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>

        {/* Global / Objects Toggle */}
        <div className="border-t border-subtle pt-3 space-y-2.5">
          <div className="inline-flex w-full rounded-md border border-subtle bg-layer-1 p-0.5 text-12">
            <button
              type="button"
              onClick={() => setScope("global")}
              className={cn(
                "flex-1 rounded-[5px] py-1 font-medium transition-colors",
                scope === "global" ? "bg-surface-1 text-primary shadow-raised-100" : "text-tertiary hover:text-primary"
              )}
            >
              {t("panel.global")}
            </button>
            <button
              type="button"
              onClick={() => setScope("objects")}
              className={cn(
                "flex-1 rounded-[5px] py-1 font-medium transition-colors",
                scope === "objects" ? "bg-surface-1 text-primary shadow-raised-100" : "text-tertiary hover:text-primary"
              )}
            >
              {t("panel.objects")} ({props.plateObjects.length})
            </button>
          </div>

          {scope === "global" ? (
            <div className="space-y-2.5">
              {/* Process Preset Selector */}
              <div className="flex items-center gap-1">
                <select
                  aria-label={t("panel.processPreset")}
                  value={p.id}
                  onChange={(e) => {
                    const val = e.target.value;
                    const builtin = BUILTIN_PROCESS_PROFILES.find((b) => b.id === val);
                    if (builtin) {
                      props.onChangeProcessProfile(JSON.parse(JSON.stringify(builtin)) as ProcessProfile);
                      return;
                    }
                    const custom = processPresets.find((cp) => cp.id === val);
                    if (custom) props.onLoadPreset(custom);
                  }}
                  className="h-7 flex-1 min-w-0 rounded-md border border-subtle bg-layer-1 px-2 text-11 text-primary"
                >
                  <optgroup label={t("panel.builtinPresets")}>
                    {BUILTIN_PROCESS_PROFILES.map((bp) => (
                      <option key={bp.id} value={bp.id}>
                        {bp.name}
                      </option>
                    ))}
                  </optgroup>
                  {processPresets.length > 0 && (
                    <optgroup label={t("panel.customPresets")}>
                      {processPresets.map((cp) => (
                        <option key={cp.id} value={cp.id}>
                          {cp.name}
                        </option>
                      ))}
                    </optgroup>
                  )}
                </select>
                {props.canManage && (
                  <button
                    type="button"
                    title={t("panel.savePreset")}
                    onClick={() => setShowSaveRow((s) => !s)}
                    className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-subtle text-secondary hover:bg-layer-transparent-hover hover:text-primary"
                    aria-label={t("panel.savePreset")}
                  >
                    <Save className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>

              {showSaveRow && props.canManage && (
                <div className="flex items-center gap-1">
                  <Input
                    placeholder={t("panel.presetNamePlaceholder")}
                    value={presetName}
                    onChange={(e) => setPresetName(e.target.value)}
                  />
                  <Button
                    size="sm"
                    variant="primary"
                    disabled={!presetName.trim()}
                    onClick={() => {
                      props.onSavePreset(presetName.trim());
                      setPresetName("");
                      setShowSaveRow(false);
                    }}
                  >
                    {t("panel.save")}
                  </Button>
                </div>
              )}

              {processPresets.some((cp) => cp.id === p.id) && props.canManage && (
                <button
                  type="button"
                  onClick={() => props.onDeletePreset(p.id)}
                  className="text-11 text-danger-primary hover:underline"
                >
                  {t("panel.deletePreset")}
                </button>
              )}

              {/* Parameter Sub-tabs */}
              <div className="grid grid-cols-5 gap-0.5 rounded-md border border-subtle bg-layer-1 p-0.5 text-10">
                {(["quality", "strength", "speed", "support", "others"] as ParamTab[]).map((tb) => (
                  <button
                    key={tb}
                    type="button"
                    onClick={() => setParamTab(tb)}
                    className={cn(
                      "rounded-[4px] py-1 truncate transition-colors",
                      paramTab === tb ? "bg-surface-1 text-primary shadow-raised-100 font-medium" : "text-tertiary hover:text-primary"
                    )}
                  >
                    {t(`tabs.${tb}`)}
                  </button>
                ))}
              </div>

              <div className="space-y-2 pt-1">
                {paramTab === "quality" && (
                  <>
                    <NumRow label={t("params.layerHeight")} value={p.quality.layerHeight} step={0.02} min={0.04} max={0.6} unit="mm" onChange={(v) => setQuality({ layerHeight: v })} />
                    <NumRow label={t("params.firstLayerHeight")} value={p.quality.firstLayerHeight} step={0.02} min={0.08} max={0.6} unit="mm" onChange={(v) => setQuality({ firstLayerHeight: v })} />
                    <NumRow label={t("params.lineWidth")} value={p.quality.lineWidth} step={0.02} min={0.2} max={1.2} unit="mm" onChange={(v) => setQuality({ lineWidth: v })} />
                    <NumRow label={t("params.outerWallLineWidth")} value={p.quality.outerWallLineWidth} step={0.02} min={0.2} max={1.2} unit="mm" onChange={(v) => setQuality({ outerWallLineWidth: v })} />
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.seamPosition")}</span>
                      <select
                        value={p.quality.seamPosition}
                        onChange={(e) => setQuality({ seamPosition: e.target.value as SeamPosition })}
                        className="h-6 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                      >
                        <option value="aligned">{t("seam.aligned")}</option>
                        <option value="back">{t("seam.back")}</option>
                        <option value="nearest">{t("seam.nearest")}</option>
                        <option value="random">{t("seam.random")}</option>
                      </select>
                    </label>
                  </>
                )}

                {paramTab === "strength" && (
                  <>
                    <NumRow label={t("params.wallLoops")} value={p.strength.wallLoops} step={1} min={1} max={12} onChange={(v) => setStrength({ wallLoops: Math.round(v) })} />
                    <NumRow label={t("params.topShellLayers")} value={p.strength.topShellLayers} step={1} min={0} max={20} onChange={(v) => setStrength({ topShellLayers: Math.round(v) })} />
                    <NumRow label={t("params.bottomShellLayers")} value={p.strength.bottomShellLayers} step={1} min={0} max={20} onChange={(v) => setStrength({ bottomShellLayers: Math.round(v) })} />
                    <NumRow label={t("params.infillDensity")} value={p.strength.infillDensityPct} step={5} min={0} max={100} unit="%" onChange={(v) => setStrength({ infillDensityPct: v })} />
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.infillPattern")}</span>
                      <select
                        value={p.strength.infillPattern}
                        onChange={(e) => setStrength({ infillPattern: e.target.value as InfillPattern })}
                        className="h-6 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                      >
                        <option value="grid">{t("infill.grid")}</option>
                        <option value="rectilinear">{t("infill.rectilinear")}</option>
                        <option value="gyroid">{t("infill.gyroid")}</option>
                        <option value="honeycomb">{t("infill.honeycomb")}</option>
                        <option value="lightning">{t("infill.lightning")}</option>
                      </select>
                    </label>
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.wallOrder")}</span>
                      <select
                        value={p.strength.wallOrder}
                        onChange={(e) => setStrength({ wallOrder: e.target.value as WallOrder })}
                        className="h-6 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                      >
                        <option value="inner_first">{t("wallOrder.inner_first")}</option>
                        <option value="outer_first">{t("wallOrder.outer_first")}</option>
                      </select>
                    </label>
                  </>
                )}

                {paramTab === "speed" && (
                  <>
                    <NumRow label={t("params.outerWallSpeed")} value={p.speed.outerWallMmS} step={10} min={10} max={600} unit="mm/s" onChange={(v) => setSpeed({ outerWallMmS: v })} />
                    <NumRow label={t("params.innerWallSpeed")} value={p.speed.innerWallMmS} step={10} min={10} max={600} unit="mm/s" onChange={(v) => setSpeed({ innerWallMmS: v })} />
                    <NumRow label={t("params.infillSpeed")} value={p.speed.infillMmS} step={10} min={10} max={600} unit="mm/s" onChange={(v) => setSpeed({ infillMmS: v })} />
                    <NumRow label={t("params.topBottomSpeed")} value={p.speed.topBottomMmS} step={10} min={10} max={600} unit="mm/s" onChange={(v) => setSpeed({ topBottomMmS: v })} />
                    <NumRow label={t("params.supportSpeed")} value={p.speed.supportMmS} step={10} min={10} max={600} unit="mm/s" onChange={(v) => setSpeed({ supportMmS: v })} />
                    <NumRow label={t("params.firstLayerSpeed")} value={p.speed.firstLayerMmS} step={5} min={10} max={200} unit="mm/s" onChange={(v) => setSpeed({ firstLayerMmS: v })} />
                    <NumRow label={t("params.travelSpeed")} value={p.speed.travelMmS} step={25} min={50} max={1000} unit="mm/s" onChange={(v) => setSpeed({ travelMmS: v })} />
                    <NumRow label={t("params.defaultAccel")} value={p.speed.defaultAccelMmS2} step={500} min={500} max={30000} unit="mm/s²" onChange={(v) => setSpeed({ defaultAccelMmS2: v })} />
                  </>
                )}

                {paramTab === "support" && (
                  <>
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.enableSupport")}</span>
                      <input
                        type="checkbox"
                        checked={p.support.enabled}
                        onChange={(e) => setSupport({ enabled: e.target.checked })}
                      />
                    </label>
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.supportType")}</span>
                      <select
                        value={p.support.type}
                        onChange={(e) => setSupport({ type: e.target.value as SupportType })}
                        className="h-6 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                      >
                        <option value="tree">{t("support.tree")}</option>
                        <option value="normal">{t("support.normal")}</option>
                      </select>
                    </label>
                    <NumRow label={t("params.overhangAngle")} value={p.support.overhangAngleDeg} step={5} min={15} max={80} unit="°" onChange={(v) => setSupport({ overhangAngleDeg: v })} />
                    <NumRow label={t("params.supportDensity")} value={p.support.densityPct} step={5} min={5} max={60} unit="%" onChange={(v) => setSupport({ densityPct: v })} />
                    <NumRow label={t("params.zGap")} value={p.support.zGapMm} step={0.04} min={0.08} max={0.6} unit="mm" onChange={(v) => setSupport({ zGapMm: v })} />
                    <NumRow label={t("params.xyGap")} value={p.support.xyGapMm} step={0.1} min={0.1} max={2.0} unit="mm" onChange={(v) => setSupport({ xyGapMm: v })} />
                    <NumRow label={t("params.interfaceLayers")} value={p.support.interfaceLayers} step={1} min={0} max={5} onChange={(v) => setSupport({ interfaceLayers: Math.round(v) })} />
                  </>
                )}

                {paramTab === "others" && (
                  <>
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.adhesion")}</span>
                      <select
                        value={p.others.adhesion}
                        onChange={(e) => {
                          const next = e.target.value as AdhesionType;
                          if (next === "none") {
                            setOthers({ adhesion: next, skirtLoops: 0, raftLayers: 0 });
                          } else if (next === "skirt") {
                            setOthers({
                              adhesion: next,
                              skirtLoops: Math.max(1, p.others.skirtLoops),
                              raftLayers: 0,
                            });
                          } else if (next === "brim") {
                            setOthers({
                              adhesion: next,
                              brimWidthMm: Math.max(1, p.others.brimWidthMm),
                              skirtLoops: 0,
                              raftLayers: 0,
                            });
                          } else if (next === "raft") {
                            setOthers({
                              adhesion: next,
                              raftLayers: Math.max(1, p.others.raftLayers),
                              skirtLoops: 0,
                            });
                          }
                        }}
                        className="h-6 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                      >
                        <option value="none">{t("adhesion.none")}</option>
                        <option value="skirt">{t("adhesion.skirt")}</option>
                        <option value="brim">{t("adhesion.brim")}</option>
                        <option value="raft">{t("adhesion.raft")}</option>
                      </select>
                    </label>
                    {p.others.adhesion === "brim" && (
                      <NumRow label={t("params.brimWidth")} value={p.others.brimWidthMm} step={1} min={1} max={20} unit="mm" onChange={(v) => setOthers({ brimWidthMm: v })} />
                    )}
                    {p.others.adhesion === "skirt" && (
                      <>
                        <NumRow label={t("params.skirtLoops")} value={p.others.skirtLoops} step={1} min={1} max={5} onChange={(v) => setOthers({ skirtLoops: Math.round(v) })} />
                        <NumRow label={t("params.skirtDistance")} value={p.others.skirtDistanceMm} step={0.5} min={1} max={15} unit="mm" onChange={(v) => setOthers({ skirtDistanceMm: v })} />
                      </>
                    )}
                    {p.others.adhesion === "raft" && (
                      <NumRow label={t("params.raftLayers")} value={p.others.raftLayers} step={1} min={1} max={5} onChange={(v) => setOthers({ raftLayers: Math.round(v) })} />
                    )}
                    <NumRow label={t("params.zHop")} value={p.others.zHopMm} step={0.1} min={0} max={2} unit="mm" onChange={(v) => setOthers({ zHopMm: v })} />
                    <label className="flex items-center justify-between text-12">
                      <span className="text-secondary">{t("params.wipeTower")}</span>
                      <input
                        type="checkbox"
                        checked={p.others.wipeTowerEnabled}
                        onChange={(e) => setOthers({ wipeTowerEnabled: e.target.checked })}
                      />
                    </label>
                    {p.others.wipeTowerEnabled && (
                      <>
                        <NumRow label={t("params.wipeTowerWidth")} value={p.others.wipeTowerWidthMm} step={5} min={15} max={80} unit="mm" onChange={(v) => setOthers({ wipeTowerWidthMm: v })} />
                        <NumRow label={t("params.flushVolume")} value={p.others.flushVolumeMm3} step={20} min={0} max={800} unit="mm³" onChange={(v) => setOthers({ flushVolumeMm3: v })} />
                      </>
                    )}
                  </>
                )}
              </div>
            </div>
          ) : (
            <div className="space-y-2">
              {props.plateObjects.length === 0 ? (
                <p className="text-12 text-tertiary py-4 text-center">{t("objects.empty")}</p>
              ) : (
                props.plateObjects.map((obj) => {
                  const selected = obj.id === props.selectedObjectId;
                  const dims = computeWorldBounds(obj).size.map((v) => v.toFixed(1));
                  return (
                    <div
                      key={obj.id}
                      onClick={() => props.onSelectObject(obj.id)}
                      className={cn(
                        "rounded-lg border p-2 space-y-2 cursor-pointer transition-colors",
                        selected ? "border-accent-primary bg-accent-primary/5" : "border-subtle bg-layer-1 hover:bg-layer-2/60"
                      )}
                    >
                      <div className="flex items-center justify-between gap-1">
                        <span className="text-12 font-medium text-primary truncate">{obj.name}</span>
                        <div className="flex items-center gap-1 shrink-0">
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              props.onUpdateObject(obj.id, { visible: !obj.visible });
                            }}
                            className="text-tertiary hover:text-primary"
                          >
                            {obj.visible ? <Eye className="h-3.5 w-3.5" /> : <EyeOff className="h-3.5 w-3.5" />}
                          </button>
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              props.onCloneObject(obj.id);
                            }}
                            className="text-tertiary hover:text-primary"
                          >
                            <Copy className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              props.onDeleteObject(obj.id);
                            }}
                            className="text-tertiary hover:text-danger-primary"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>

                      <div className="flex items-center justify-between text-11">
                        <span className="font-code text-tertiary">{dims.join(" × ")} mm</span>
                        <select
                          aria-label={t("objects.filamentSlot")}
                          value={obj.filamentSlot}
                          onClick={(e) => e.stopPropagation()}
                          onChange={(e) => props.onUpdateObject(obj.id, { filamentSlot: Number(e.target.value) })}
                          className="h-5 rounded border border-subtle bg-surface-1 px-1 text-10 text-primary"
                        >
                          {props.filaments.map((f, idx) => (
                            <option key={f.id} value={idx}>
                              #{idx + 1} {f.name || f.material}
                            </option>
                          ))}
                        </select>
                      </div>

                      {selected && (
                        <div className="grid grid-cols-3 gap-1 pt-1 border-t border-subtle" onClick={(e) => e.stopPropagation()}>
                          {(["X", "Y", "Z"] as const).map((axis, ai) => (
                            <label key={axis} className="text-10 text-tertiary">
                              {axis}
                              <input
                                type="number"
                                step={1}
                                value={Number(obj.position[ai].toFixed(1))}
                                onChange={(e) => {
                                  const next: [number, number, number] = [...obj.position] as [number, number, number];
                                  next[ai] = Number(e.target.value) || 0;
                                  props.onUpdateObject(obj.id, { position: next });
                                }}
                                className="mt-0.5 h-6 w-full rounded border border-subtle bg-surface-1 px-1 text-11 font-code text-primary"
                              />
                            </label>
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          )}
        </div>
      </div>
    </aside>
    </div>
  );
}
