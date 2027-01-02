import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Fan, Flame, Gauge, Lightbulb, Pause, Play, Power, Square, Thermometer } from "lucide-react";
import {
  BAMBU_SPEED_LEVELS,
  formatPrinterDuration,
  normalizePrinterState,
  TEMP_PRESETS,
} from "./constants";
import { PrinterCameraPanel } from "./PrinterCameraPanel";
import { RangeSlider, ToggleChip, ToggleSwitch } from "./PrinterControls";
import type { HmsDecodedAlert, ManagedPrinter, PrinterCameraInfo, PrinterStatus } from "./types";
import { Badge, Button, cn, ConfirmDeleteModal, Input } from "../../components/ui";
import { isSafeHttpUrl } from "../../lib/safeUrl";

interface PrinterOverviewTabProps {
  wsId: string;
  printer: ManagedPrinter;
  status?: PrinterStatus | null;
  cameraInfo?: PrinterCameraInfo | null;
  hmsDecoded?: HmsDecodedAlert[];
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<void>;
}

function resolveBambuSpeedLevel(speedPct?: number | null): number | null {
  if (speedPct === undefined || speedPct === null || speedPct <= 0) return null;
  if (speedPct <= 65) return 1;
  if (speedPct <= 112) return 2;
  if (speedPct <= 145) return 3;
  return 4;
}

export function PrinterOverviewTab({
  wsId,
  printer,
  status,
  cameraInfo,
  hmsDecoded = [],
  canManage,
  onCommand,
}: PrinterOverviewTabProps) {
  const { t } = useTranslation(["printers", "common"]);
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;

  const [nozzle0Input, setNozzle0Input] = useState("220");
  const [nozzle1Input, setNozzle1Input] = useState("220");
  const [bedInput, setBedInput] = useState("60");
  const [chamberInput, setChamberInput] = useState("45");
  const [ffSpeedDraft, setFfSpeedDraft] = useState<number | null>(null);
  const [zOffsetInput, setZOffsetInput] = useState("0.05");
  const [skipIdsInput, setSkipIdsInput] = useState("");
  const [fanPartDraft, setFanPartDraft] = useState<number | null>(null);
  const [fanAuxDraft, setFanAuxDraft] = useState<number | null>(null);
  const [fanChamberDraft, setFanChamberDraft] = useState<number | null>(null);
  const [lightOverride, setLightOverride] = useState<boolean | null>(null);
  const [lightFlashing, setLightFlashing] = useState(false);
  const [speedLevelOverride, setSpeedLevelOverride] = useState<number | null>(null);
  const [circulationMode, setCirculationMode] = useState<"internal" | "external" | null>(null);
  const [clearFanOn, setClearFanOn] = useState<boolean | null>(null);
  const [cancelJobOpen, setCancelJobOpen] = useState(false);

  useEffect(() => {
    setFanPartDraft(null);
    setFanAuxDraft(null);
    setFanChamberDraft(null);
    setFfSpeedDraft(null);
    setLightOverride(null);
    setLightFlashing(false);
    setSpeedLevelOverride(null);
    setCirculationMode(null);
    setClearFanOn(null);
  }, [printer.id]);

  // Clear local optimistic overrides once matching telemetry arrives
  useEffect(() => {
    if (lightOverride !== null && status?.light_on === lightOverride) {
      setLightOverride(null);
    }
  }, [status?.light_on, lightOverride]);

  useEffect(() => {
    if (speedLevelOverride !== null && resolveBambuSpeedLevel(status?.speed_percent) === speedLevelOverride) {
      setSpeedLevelOverride(null);
    }
  }, [status?.speed_percent, speedLevelOverride]);

  const pct = status?.progress_percent ?? 0;
  const stateKey = normalizePrinterState(status?.state);
  const isPrinting = stateKey === "printing";
  const isPaused = stateKey === "paused";
  const nozzle0 = status?.nozzle_temps?.[0];
  const nozzle1 = status?.nozzle_temps?.[1];
  const lightOn = lightOverride ?? Boolean(status?.light_on);
  const lightKnown = lightOverride !== null || typeof status?.light_on === "boolean";
  const liveSpeedPct = status?.speed_percent ?? null;
  const activeSpeedLevel = speedLevelOverride ?? resolveBambuSpeedLevel(liveSpeedPct);
  const ffSpeedValue = ffSpeedDraft ?? (liveSpeedPct && liveSpeedPct > 0 ? liveSpeedPct : 100);
  const ffSpeedDirty = ffSpeedDraft !== null && ffSpeedDraft !== liveSpeedPct;

  const handleSkipObjects = () => {
    const ids = skipIdsInput
      .split(/[,\s]+/)
      .map((s) => Number(s.trim()))
      .filter((n) => Number.isInteger(n) && n >= 0);
    if (ids.length === 0) return;
    void onCommand("skip_objects", { obj_ids: ids });
  };

  return (
    <div className="grid grid-cols-1 xl:grid-cols-3 gap-4">
      {/* Left column: Camera + Job */}
      <div className="xl:col-span-2 space-y-4">
        <PrinterCameraPanel
          wsId={wsId}
          printer={printer}
          cameraInfo={cameraInfo}
          canManage={canManage}
          onCommand={onCommand}
        />

        {/* Print Job Card */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-14 font-semibold text-primary">{t("overview.jobTitle")}</h3>
            <div className="flex flex-wrap items-center gap-2">
              <ToggleChip
                active={isPaused}
                tone="warning"
                disabled={disabled}
                icon={<Pause className="h-3.5 w-3.5" />}
                onClick={() => void onCommand("pause")}
              >
                {t("overview.pause")}
              </ToggleChip>
              <ToggleChip
                active={isPrinting}
                tone="accent"
                disabled={disabled}
                icon={<Play className="h-3.5 w-3.5" />}
                onClick={() => void onCommand("resume")}
              >
                {t("overview.resume")}
              </ToggleChip>
              <Button
                size="sm"
                variant="danger"
                disabled={disabled}
                onClick={() => setCancelJobOpen(true)}
              >
                <Square className="h-3.5 w-3.5" />
                {t("overview.cancel")}
              </Button>
              {!isBambu && (
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("clear_status")}>
                  {t("overview.clearStatus")}
                </Button>
              )}
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-center justify-between text-12 text-secondary">
              <span className="truncate font-medium text-primary">{status?.current_file || t("overview.noFile")}</span>
              <span className="font-code tabular-nums">{pct.toFixed(1)}%</span>
            </div>
            <div className="h-2 rounded-full bg-layer-2 overflow-hidden">
              <div
                className={cn(
                  "h-full rounded-full transition-[width] duration-150 ease-linear",
                  isPaused ? "bg-warning-primary" : "bg-accent-primary"
                )}
                style={{ width: `${Math.min(100, pct)}%` }}
              />
            </div>
            <div className="flex flex-wrap items-center justify-between text-11 text-tertiary gap-2">
              <span>
                {status?.total_layers
                  ? t("overview.layerProgress", {
                      current: status.current_layer ?? 0,
                      total: status.total_layers,
                    })
                  : "-"}
              </span>
              <span>{t("overview.eta", { time: formatPrinterDuration(status?.remaining_time_secs) })}</span>
            </div>
          </div>

          {/* Speed & Z-offset / Skip Objects */}
          <div className="pt-3 border-t border-subtle grid grid-cols-1 md:grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 text-12 font-medium text-secondary">
                  <Gauge className="h-3.5 w-3.5 text-tertiary" />
                  {t("overview.speedTitle")}
                </span>
                <span className="font-code text-11 tabular-nums text-primary">
                  {liveSpeedPct !== null ? `${liveSpeedPct}%` : "-"}
                </span>
              </div>
              {isBambu ? (
                <div role="group" aria-label={t("overview.speedTitle")} className="flex flex-wrap gap-1.5">
                  {BAMBU_SPEED_LEVELS.map((sp) => (
                    <ToggleChip
                      key={sp.level}
                      active={activeSpeedLevel === sp.level}
                      disabled={disabled}
                      onClick={() => {
                        setSpeedLevelOverride(sp.level);
                        void onCommand("set_speed_level", { level: sp.level });
                      }}
                    >
                      {t(
                        `overview.speed${sp.key.charAt(0).toUpperCase()}${sp.key.slice(1)}` as "overview.speedStandard"
                      )}
                    </ToggleChip>
                  ))}
                </div>
              ) : (
                <div className="flex items-center gap-2">
                  <RangeSlider
                    min={10}
                    max={300}
                    value={ffSpeedValue}
                    disabled={disabled}
                    ariaLabel={t("overview.speedTitle")}
                    onChange={(v) => setFfSpeedDraft(v)}
                    onCommit={(v) => {
                      setFfSpeedDraft(v);
                      void onCommand("set_speed_adjust", { percent: v });
                    }}
                  />
                  <input
                    type="number"
                    min={10}
                    max={300}
                    className="w-16 h-8 rounded border border-subtle bg-layer-1 px-2 text-12 font-code text-primary tabular-nums"
                    value={ffSpeedValue}
                    onChange={(e) => setFfSpeedDraft(Number(e.target.value) || 100)}
                    disabled={disabled}
                  />
                  <Button
                    size="sm"
                    variant={ffSpeedDirty ? "primary" : "secondary"}
                    disabled={disabled}
                    onClick={() => {
                      void onCommand("set_speed_adjust", { percent: ffSpeedValue });
                      setFfSpeedDraft(null);
                    }}
                  >
                    {t("overview.setTemp")}
                  </Button>
                </div>
              )}
            </div>

            {isBambu ? (
              <div className="space-y-1.5">
                <span className="text-12 font-medium text-secondary">{t("overview.skipObjectsTitle")}</span>
                <div className="flex items-center gap-2">
                  <Input
                    placeholder={t("overview.skipObjectsPlaceholder")}
                    value={skipIdsInput}
                    onChange={(e) => setSkipIdsInput(e.target.value)}
                    disabled={disabled}
                  />
                  <Button size="sm" variant="secondary" disabled={disabled} onClick={handleSkipObjects}>
                    {t("overview.skipObjectsBtn")}
                  </Button>
                </div>
              </div>
            ) : (
              <div className="space-y-1.5">
                <span className="text-12 font-medium text-secondary">{t("overview.zOffsetLabel")}</span>
                <div className="flex flex-wrap items-center gap-1.5">
                  {[-0.1, -0.05, 0.05, 0.1].map((d) => (
                    <Button
                      key={d}
                      size="sm"
                      variant="ghost"
                      disabled={disabled}
                      onClick={() => void onCommand("set_z_offset", { delta_mm: d })}
                    >
                      {d > 0 ? `+${d}` : d}
                    </Button>
                  ))}
                  <input
                    type="number"
                    step="0.01"
                    className="w-20 h-8 rounded border border-subtle bg-layer-1 px-2 text-12 font-code text-primary"
                    value={zOffsetInput}
                    onChange={(e) => setZOffsetInput(e.target.value)}
                    disabled={disabled}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={disabled}
                    onClick={() => void onCommand("set_z_offset", { delta_mm: Number(zOffsetInput) || 0 })}
                  >
                    {t("overview.applyZOffset")}
                  </Button>
                </div>
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Right column: Temps + Lights/Fans + Alerts */}
      <div className="space-y-4">
        {/* Temperatures */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Thermometer className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("overview.tempsTitle")}</h3>
          </div>

          <TempRow
            label={t("overview.nozzleLabel", { index: 0 })}
            current={nozzle0?.current}
            target={nozzle0?.target}
            inputVal={nozzle0Input}
            setInputVal={setNozzle0Input}
            disabled={disabled}
            setLabel={t("overview.setTemp")}
            heatingLabel={t("overview.heating")}
            activeLabel={t("overview.targetActive")}
            idleLabel={t("overview.idle")}
            onLabel={t("overview.heaterOn")}
            offLabel={t("overview.heaterOff")}
            onSet={(v) => void onCommand("set_nozzle_temp", { extruder_index: 0, temp_c: v })}
          />
          {nozzle1 && (
            <TempRow
              label={t("overview.nozzleLabel", { index: 1 })}
              current={nozzle1.current}
              target={nozzle1.target}
              inputVal={nozzle1Input}
              setInputVal={setNozzle1Input}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              heatingLabel={t("overview.heating")}
              activeLabel={t("overview.targetActive")}
              idleLabel={t("overview.idle")}
              onLabel={t("overview.heaterOn")}
              offLabel={t("overview.heaterOff")}
              onSet={(v) => void onCommand("set_nozzle_temp", { extruder_index: 1, temp_c: v })}
            />
          )}
          <TempRow
            label={t("overview.bedLabel")}
            current={status?.bed_temp?.current}
            target={status?.bed_temp?.target}
            inputVal={bedInput}
            setInputVal={setBedInput}
            disabled={disabled}
            setLabel={t("overview.setTemp")}
            heatingLabel={t("overview.heating")}
            activeLabel={t("overview.targetActive")}
            idleLabel={t("overview.idle")}
            onLabel={t("overview.heaterOn")}
            offLabel={t("overview.heaterOff")}
            onSet={(v) => void onCommand("set_bed_temp", { temp_c: v })}
          />
          <TempRow
            label={t("overview.chamberLabel")}
            current={status?.chamber_temp?.current}
            target={status?.chamber_temp?.target}
            inputVal={chamberInput}
            setInputVal={setChamberInput}
            disabled={disabled}
            setLabel={t("overview.setTemp")}
            heatingLabel={t("overview.heating")}
            activeLabel={t("overview.targetActive")}
            idleLabel={t("overview.idle")}
            onLabel={t("overview.heaterOn")}
            offLabel={t("overview.heaterOff")}
            onSet={(v) => void onCommand("set_chamber_temp", { temp_c: v })}
          />

          <div className="pt-2 border-t border-subtle space-y-1.5">
            <span className="text-11 text-tertiary">{t("overview.presetsLabel")}</span>
            <div role="group" aria-label={t("overview.presetsLabel")} className="flex flex-wrap gap-1.5">
              {TEMP_PRESETS.map((p) => {
                const matches =
                  nozzle0 !== undefined &&
                  status?.bed_temp !== undefined &&
                  Math.round(nozzle0.target) === p.nozzle &&
                  Math.round(status.bed_temp.target) === p.bed;
                return (
                  <ToggleChip
                    key={p.id}
                    active={matches}
                    tone={p.id === "cooldown" ? "accent" : "warning"}
                    disabled={disabled}
                    onClick={() => {
                      void onCommand("set_nozzle_temp", { extruder_index: 0, temp_c: p.nozzle });
                      void onCommand("set_bed_temp", { temp_c: p.bed });
                    }}
                  >
                    {p.label}
                  </ToggleChip>
                );
              })}
            </div>
          </div>
        </div>

        {/* Lighting & Fans */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Lightbulb className={cn("h-4 w-4", lightOn ? "text-warning-primary" : "text-accent-primary")} />
            <h3 className="text-14 font-semibold text-primary">{t("overview.lightAndFansTitle")}</h3>
          </div>

          <div
            className={cn(
              "flex items-center justify-between gap-2 rounded-lg border px-3 py-2 transition-colors",
              lightOn ? "border-warning-subtle bg-warning-subtle/30" : "border-subtle bg-layer-1"
            )}
          >
            <div className="flex items-center gap-2 min-w-0">
              <Lightbulb className={cn("h-4 w-4 shrink-0", lightOn ? "text-warning-primary" : "text-tertiary")} />
              <span className="text-12 font-medium text-primary truncate">{t("overview.chamberLight")}</span>
              <Badge variant={lightOn ? "warning" : "neutral"}>
                {lightFlashing
                  ? t("overview.lightFlash")
                  : lightKnown
                    ? lightOn
                      ? t("overview.lightOn")
                      : t("overview.lightOff")
                    : "-"}
              </Badge>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              {isBambu && (
                <ToggleChip
                  active={lightFlashing}
                  tone="warning"
                  disabled={disabled}
                  onClick={() => {
                    const nextFlash = !lightFlashing;
                    setLightFlashing(nextFlash);
                    if (nextFlash) {
                      setLightOverride(true);
                      void onCommand("ledctrl", { node: "chamber_light", mode: "flashing" });
                    } else {
                      void onCommand("set_light", { on: lightOn });
                    }
                  }}
                >
                  {t("overview.lightFlash")}
                </ToggleChip>
              )}
              <ToggleSwitch
                checked={lightOn}
                tone="warning"
                disabled={disabled}
                label={t("overview.lightToggle")}
                onChange={(next) => {
                  setLightFlashing(false);
                  setLightOverride(next);
                  void onCommand("set_light", { on: next });
                }}
              />
            </div>
          </div>

          <div className="pt-2 border-t border-subtle space-y-2.5">
            <FanRow
              label={t("overview.fanPart")}
              current={status?.fans?.part_cooling_percent}
              draft={fanPartDraft}
              setDraft={setFanPartDraft}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              toggleLabel={t("overview.fanToggle", { label: t("overview.fanPart") })}
              pendingLabel={t("overview.pending")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "part_cooling", percent: pct })}
            />
            <FanRow
              label={t("overview.fanAux")}
              current={status?.fans?.aux_percent}
              draft={fanAuxDraft}
              setDraft={setFanAuxDraft}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              toggleLabel={t("overview.fanToggle", { label: t("overview.fanAux") })}
              pendingLabel={t("overview.pending")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "auxiliary", percent: pct })}
            />
            <FanRow
              label={t("overview.fanChamber")}
              current={status?.fans?.chamber_percent}
              draft={fanChamberDraft}
              setDraft={setFanChamberDraft}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              toggleLabel={t("overview.fanToggle", { label: t("overview.fanChamber") })}
              pendingLabel={t("overview.pending")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "chamber", percent: pct })}
            />
            {!isBambu && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                <ToggleChip
                  active={circulationMode === "internal"}
                  disabled={disabled}
                  onClick={() => {
                    const next = circulationMode === "internal" ? null : "internal";
                    setCirculationMode(next);
                    void onCommand("set_circulation", { internal_open: next === "internal", external_open: false });
                  }}
                >
                  {t("overview.fanInternal")}
                </ToggleChip>
                <ToggleChip
                  active={circulationMode === "external"}
                  disabled={disabled}
                  onClick={() => {
                    const next = circulationMode === "external" ? null : "external";
                    setCirculationMode(next);
                    void onCommand("set_circulation", { internal_open: false, external_open: next === "external" });
                  }}
                >
                  {t("overview.fanExternal")}
                </ToggleChip>
                <ToggleChip
                  active={Boolean(clearFanOn)}
                  disabled={disabled}
                  onClick={() => {
                    const next = !clearFanOn;
                    setClearFanOn(next);
                    void onCommand("set_clear_fan", { open: next });
                  }}
                >
                  {t("overview.clearFan")}
                </ToggleChip>
              </div>
            )}
          </div>
        </div>

        {/* Alerts & HMS */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2.5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <AlertTriangle className="h-4 w-4 text-warning-primary" />
              <h3 className="text-14 font-semibold text-primary">{t("overview.alertsTitle")}</h3>
            </div>
            {!isBambu && (status?.errors?.length ?? 0) > 0 && (
              <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("clear_error_code")}>
                {t("overview.clearError")}
              </Button>
            )}
          </div>
          {hmsDecoded.length === 0 && (status?.errors?.length ?? 0) === 0 ? (
            <p className="text-12 text-tertiary">{t("overview.noAlerts")}</p>
          ) : (
            <div className="space-y-1.5">
              {hmsDecoded.map((h, i) => (
                <div key={`${h.ecode}-${i}`} className="rounded-lg border border-warning-subtle bg-warning-subtle/20 p-2 text-12">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-code font-medium text-primary">{h.ecode}</span>
                    <Badge variant={h.severity === "fatal" || h.severity === "serious" ? "danger" : "warning"}>
                      {h.severity}
                    </Badge>
                  </div>
                  <div className="text-secondary mt-0.5">{h.description || h.module}</div>
                </div>
              ))}
              {(status?.errors ?? [])
                .filter((e) => !hmsDecoded.some((h) => h.ecode === e.code))
                .map((e, i) => (
                  <div key={`${e.code}-${i}`} className="rounded-lg border border-warning-subtle bg-warning-subtle/20 p-2 text-12">
                    <span className="font-code font-medium text-primary">{e.code}</span>
                    {e.message && <p className="text-secondary mt-0.5">{e.message}</p>}
                    {e.url && isSafeHttpUrl(e.url) && (
                      <a href={e.url} target="_blank" rel="noreferrer" className="text-accent-primary hover:underline text-11">
                        {e.url}
                      </a>
                    )}
                  </div>
                ))}
            </div>
          )}
        </div>
      </div>

      <ConfirmDeleteModal
        open={cancelJobOpen}
        onClose={() => setCancelJobOpen(false)}
        onConfirm={() => {
          setCancelJobOpen(false);
          void onCommand("cancel");
        }}
        title={t("overview.cancel")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.job")}
        resourceName={status?.current_file || printer.name}
        description={t("overview.confirmCancel")}
        severity="warning"
        requireAck
        confirmText={t("overview.cancel")}
      />
    </div>
  );
}

function TempRow({
  label,
  current,
  target,
  inputVal,
  setInputVal,
  disabled,
  setLabel,
  heatingLabel,
  activeLabel,
  idleLabel,
  onLabel,
  offLabel,
  onSet,
}: {
  label: string;
  current?: number;
  target?: number;
  inputVal: string;
  setInputVal: (v: string) => void;
  disabled: boolean;
  setLabel: string;
  heatingLabel: string;
  activeLabel: string;
  idleLabel: string;
  onLabel: string;
  offLabel: string;
  onSet: (val: number) => void;
}) {
  const isTargetOn = target !== undefined && target > 0;
  const isHeating = isTargetOn && current !== undefined && current < target - 2;
  const progressPct =
    isTargetOn && current !== undefined && target > 0
      ? Math.min(100, Math.max(0, (current / target) * 100))
      : 0;
  const parsedInput = Number(inputVal) || 0;
  const isDirty = target !== undefined && Math.round(parsedInput) !== Math.round(target);

  return (
    <div
      className={cn(
        "rounded-lg border px-2.5 py-2 space-y-1.5 text-12 transition-colors",
        isTargetOn ? "border-warning-subtle bg-warning-subtle/20" : "border-subtle bg-layer-1"
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <div className="flex items-center gap-1.5">
            <Flame className={cn("h-3.5 w-3.5 shrink-0", isHeating ? "text-warning-primary" : isTargetOn ? "text-accent-primary" : "text-tertiary")} />
            <span className="font-medium text-primary truncate">{label}</span>
            <Badge variant={isHeating ? "warning" : isTargetOn ? "accent" : "neutral"}>
              {isHeating ? heatingLabel : isTargetOn ? activeLabel : idleLabel}
            </Badge>
          </div>
          <div className="font-code text-primary tabular-nums">
            {current !== undefined ? `${current.toFixed(1)}°C` : "-"}
            <span className="text-tertiary"> / {target !== undefined ? `${target.toFixed(0)}°C` : "-"}</span>
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <input
            type="number"
            aria-label={label}
            className="w-16 h-8 rounded border border-subtle bg-surface-1 px-2 text-12 font-code text-primary tabular-nums"
            value={inputVal}
            onChange={(e) => setInputVal(e.target.value)}
            disabled={disabled}
          />
          <Button size="sm" variant={isDirty ? "primary" : "secondary"} disabled={disabled} onClick={() => onSet(parsedInput)}>
            {setLabel}
          </Button>
          <ToggleChip
            active={isTargetOn}
            tone="warning"
            disabled={disabled}
            title={isTargetOn ? offLabel : onLabel}
            icon={<Power className="h-3 w-3" />}
            onClick={() => onSet(isTargetOn ? 0 : parsedInput || 60)}
          >
            {isTargetOn ? offLabel : onLabel}
          </ToggleChip>
        </div>
      </div>
      {isTargetOn && (
        <div className="h-1 rounded-full bg-layer-2 overflow-hidden">
          <div
            className={cn(
              "h-full rounded-full transition-[width] duration-200",
              isHeating ? "bg-warning-primary" : "bg-accent-primary"
            )}
            style={{ width: `${progressPct}%` }}
          />
        </div>
      )}
    </div>
  );
}

function FanRow({
  label,
  current,
  draft,
  setDraft,
  disabled,
  setLabel,
  toggleLabel,
  pendingLabel,
  onApply,
}: {
  label: string;
  current?: number | null;
  draft: number | null;
  setDraft: (v: number | null) => void;
  disabled: boolean;
  setLabel: string;
  toggleLabel: string;
  pendingLabel: string;
  onApply: (pct: number) => void;
}) {
  const lastNonZeroRef = useRef<number>(100);
  const livePct = current ?? null;
  if (livePct !== null && livePct > 0) {
    lastNonZeroRef.current = livePct;
  }

  const displayValue = draft ?? livePct ?? 0;
  const isOn = displayValue > 0;
  const isDirty = draft !== null && livePct !== null && draft !== livePct;

  useEffect(() => {
    if (draft !== null && livePct !== null && Math.abs(draft - livePct) <= 1) {
      setDraft(null);
    }
  }, [livePct, draft, setDraft]);

  return (
    <div
      className={cn(
        "rounded-lg border px-2.5 py-2 space-y-2 text-12 transition-colors",
        isOn ? "border-accent-subtle bg-accent-subtle/20" : "border-subtle bg-layer-1"
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <Fan
            className={cn(
              "h-3.5 w-3.5 shrink-0",
              isOn ? "text-accent-primary motion-safe:animate-spin" : "text-tertiary"
            )}
          />
          <span className="truncate font-medium text-primary">{label}</span>
          <span className="font-code text-11 tabular-nums text-secondary">
            {livePct !== null ? `${livePct}%` : "-"}
          </span>
          {isDirty && <Badge variant="warning">{pendingLabel}</Badge>}
        </div>
        <ToggleSwitch
          size="sm"
          checked={isOn}
          disabled={disabled}
          label={toggleLabel}
          onChange={(next) => {
            const target = next ? Math.max(25, lastNonZeroRef.current || 100) : 0;
            setDraft(target);
            onApply(target);
          }}
        />
      </div>
      <div className="flex items-center gap-2">
        <RangeSlider
          min={0}
          max={100}
          value={displayValue}
          disabled={disabled}
          ariaLabel={label}
          onChange={(v) => setDraft(v)}
          onCommit={(v) => {
            setDraft(v);
            onApply(v);
          }}
        />
        <span className="w-10 text-right font-code tabular-nums text-primary shrink-0">{displayValue}%</span>
        <Button
          size="sm"
          variant={isDirty ? "primary" : "ghost"}
          disabled={disabled}
          onClick={() => onApply(displayValue)}
        >
          {setLabel}
        </Button>
      </div>
    </div>
  );
}
