import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Fan, Lightbulb, Pause, Play, Square, Thermometer } from "lucide-react";
import {
  BAMBU_SPEED_LEVELS,
  formatPrinterDuration,
  normalizePrinterState,
  stateBadgeVariant,
  TEMP_PRESETS,
} from "./constants";
import { PrinterCameraPanel } from "./PrinterCameraPanel";
import type { HmsDecodedAlert, ManagedPrinter, PrinterCameraInfo, PrinterStatus } from "./types";
import { Badge, Button, cn, Input } from "../../components/ui";

interface PrinterOverviewTabProps {
  wsId: string;
  printer: ManagedPrinter;
  status?: PrinterStatus | null;
  cameraInfo?: PrinterCameraInfo | null;
  hmsDecoded?: HmsDecodedAlert[];
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<void>;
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
  const { t } = useTranslation("printers");
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;

  const [nozzle0Input, setNozzle0Input] = useState("220");
  const [nozzle1Input, setNozzle1Input] = useState("220");
  const [bedInput, setBedInput] = useState("60");
  const [chamberInput, setChamberInput] = useState("45");
  const [ffSpeedPct, setFfSpeedPct] = useState("100");
  const [zOffsetInput, setZOffsetInput] = useState("0.05");
  const [skipIdsInput, setSkipIdsInput] = useState("");
  const [fanPart, setFanPart] = useState(0);
  const [fanAux, setFanAux] = useState(0);
  const [fanChamber, setFanChamber] = useState(0);

  const stateKey = normalizePrinterState(status?.state ?? printer.last_state);
  const pct = status?.progress_percent ?? 0;
  const nozzle0 = status?.nozzle_temps?.[0];
  const nozzle1 = status?.nozzle_temps?.[1];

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
            <div className="flex items-center gap-2 min-w-0">
              <h3 className="text-14 font-semibold text-primary">{t("overview.jobTitle")}</h3>
              <Badge variant={stateBadgeVariant(stateKey)}>
                {t(`states.${stateKey}` as "states.idle", { defaultValue: stateKey })}
              </Badge>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("pause")}>
                <Pause className="h-3.5 w-3.5" />
                {t("overview.pause")}
              </Button>
              <Button size="sm" variant="primary" disabled={disabled} onClick={() => void onCommand("resume")}>
                <Play className="h-3.5 w-3.5" />
                {t("overview.resume")}
              </Button>
              <Button
                size="sm"
                variant="danger"
                disabled={disabled}
                onClick={() => {
                  if (window.confirm(t("overview.confirmCancel"))) {
                    void onCommand("cancel");
                  }
                }}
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
              <span className="font-code">{pct.toFixed(1)}%</span>
            </div>
            <div className="h-2 rounded-full bg-layer-2 overflow-hidden">
              <div className="h-full bg-accent-primary rounded-full transition-all" style={{ width: `${Math.min(100, pct)}%` }} />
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
              <span className="text-12 font-medium text-secondary">{t("overview.speedTitle")}</span>
              {isBambu ? (
                <div className="flex flex-wrap gap-1.5">
                  {BAMBU_SPEED_LEVELS.map((sp) => (
                    <Button
                      key={sp.level}
                      size="sm"
                      variant="secondary"
                      disabled={disabled}
                      onClick={() => void onCommand("set_speed_level", { level: sp.level })}
                    >
                      {t(
                        `overview.speed${sp.key.charAt(0).toUpperCase()}${sp.key.slice(1)}` as "overview.speedStandard"
                      )}
                    </Button>
                  ))}
                </div>
              ) : (
                <div className="flex items-center gap-2">
                  <Input
                    type="number"
                    min={10}
                    max={300}
                    value={ffSpeedPct}
                    onChange={(e) => setFfSpeedPct(e.target.value)}
                    disabled={disabled}
                  />
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={disabled}
                    onClick={() => void onCommand("set_speed_adjust", { percent: Number(ffSpeedPct) || 100 })}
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
            onSet={(v) => void onCommand("set_chamber_temp", { temp_c: v })}
          />

          <div className="pt-2 border-t border-subtle space-y-1.5">
            <span className="text-11 text-tertiary">{t("overview.presetsLabel")}</span>
            <div className="flex flex-wrap gap-1.5">
              {TEMP_PRESETS.map((p) => (
                <Button
                  key={p.id}
                  size="sm"
                  variant="ghost"
                  disabled={disabled}
                  onClick={() => {
                    void onCommand("set_nozzle_temp", { extruder_index: 0, temp_c: p.nozzle });
                    void onCommand("set_bed_temp", { temp_c: p.bed });
                  }}
                >
                  {p.label}
                </Button>
              ))}
            </div>
          </div>
        </div>

        {/* Lighting & Fans */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Lightbulb className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("overview.lightAndFansTitle")}</h3>
          </div>

          <div className="flex items-center justify-between gap-2">
            <span className="text-12 text-secondary">{t("overview.chamberLight")}</span>
            <div className="flex gap-1">
              <Button size="sm" variant={status?.light_on ? "primary" : "secondary"} disabled={disabled} onClick={() => void onCommand("set_light", { on: true })}>
                {t("overview.lightOn")}
              </Button>
              <Button size="sm" variant={status?.light_on === false ? "primary" : "secondary"} disabled={disabled} onClick={() => void onCommand("set_light", { on: false })}>
                {t("overview.lightOff")}
              </Button>
              {isBambu && (
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("ledctrl", { node: "chamber_light", mode: "flashing" })}>
                  {t("overview.lightFlash")}
                </Button>
              )}
            </div>
          </div>

          <div className="pt-2 border-t border-subtle space-y-2">
            <FanRow
              label={t("overview.fanPart")}
              current={status?.fans?.part_cooling_percent}
              value={fanPart}
              setValue={setFanPart}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "part_cooling", percent: pct })}
            />
            <FanRow
              label={t("overview.fanAux")}
              current={status?.fans?.aux_percent}
              value={fanAux}
              setValue={setFanAux}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "auxiliary", percent: pct })}
            />
            <FanRow
              label={t("overview.fanChamber")}
              current={status?.fans?.chamber_percent}
              value={fanChamber}
              setValue={setFanChamber}
              disabled={disabled}
              setLabel={t("overview.setTemp")}
              onApply={(pct) => void onCommand("set_fan_speed", { target: "chamber", percent: pct })}
            />
            {!isBambu && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("set_circulation", { internal_open: true, external_open: false })}>
                  {t("overview.fanInternal")}
                </Button>
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("set_circulation", { internal_open: false, external_open: true })}>
                  {t("overview.fanExternal")}
                </Button>
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("set_clear_fan", { open: true })}>
                  {t("overview.clearFan")}
                </Button>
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
                    {e.url && (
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
  onSet,
}: {
  label: string;
  current?: number;
  target?: number;
  inputVal: string;
  setInputVal: (v: string) => void;
  disabled: boolean;
  setLabel: string;
  onSet: (val: number) => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 text-12">
      <div className="min-w-0">
        <div className="text-secondary">{label}</div>
        <div className="font-code text-primary">
          {current !== undefined ? `${current.toFixed(1)}°C` : "-"} / {target !== undefined ? `${target.toFixed(0)}°C` : "-"}
        </div>
      </div>
      <div className="flex items-center gap-1.5">
        <input
          type="number"
          className="w-16 h-8 rounded border border-subtle bg-layer-1 px-2 text-12 font-code text-primary"
          value={inputVal}
          onChange={(e) => setInputVal(e.target.value)}
          disabled={disabled}
        />
        <Button size="sm" variant="secondary" disabled={disabled} onClick={() => onSet(Number(inputVal) || 0)}>
          {setLabel}
        </Button>
      </div>
    </div>
  );
}

function FanRow({
  label,
  current,
  value,
  setValue,
  disabled,
  setLabel,
  onApply,
}: {
  label: string;
  current?: number | null;
  value: number;
  setValue: (v: number) => void;
  disabled: boolean;
  setLabel: string;
  onApply: (pct: number) => void;
}) {
  return (
    <div className="flex flex-wrap sm:flex-nowrap items-center gap-2 text-12">
      <div className="flex items-center gap-1.5 min-w-0 w-24 shrink-0">
        <Fan className={cn("h-3.5 w-3.5 text-tertiary shrink-0", (current ?? 0) > 0 && "text-accent-primary")} />
        <span className="truncate text-secondary">{label}</span>
      </div>
      <div className="flex items-center gap-2 flex-1 min-w-[140px]">
        <input
          type="range"
          min={0}
          max={100}
          value={value}
          onChange={(e) => setValue(Number(e.target.value))}
          disabled={disabled}
          className="flex-1 min-w-[80px]"
        />
        <span className="w-9 text-right font-code text-primary shrink-0">{value}%</span>
        <Button size="sm" variant="ghost" disabled={disabled} onClick={() => onApply(value)}>
          {setLabel}
        </Button>
      </div>
    </div>
  );
}
