import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Cpu, Save, Settings, ShieldCheck, Wrench } from "lucide-react";
import { printersApi } from "./api";
import { BAMBU_MODELS, CALIBRATION_FLAGS, FLASHFORGE_MODELS, XCAM_MODULES } from "./constants";
import type { ManagedPrinter } from "./types";
import { Button, Input } from "../../components/ui";

interface PrinterAdvancedTabProps {
  wsId: string;
  printer: ManagedPrinter;
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<Record<string, unknown> | void>;
  onFeedback: (msg: string) => void;
}

export function PrinterAdvancedTab({
  wsId,
  printer,
  canManage,
  onCommand,
  onFeedback,
}: PrinterAdvancedTabProps) {
  const { t } = useTranslation("printers");
  const queryClient = useQueryClient();
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;

  // Calibration & PA (Bambu)
  const [caliMask, setCaliMask] = useState(0);
  const [nozzleDiam, setNozzleDiam] = useState("0.4");
  const [nozzleType, setNozzleType] = useState("hardened_steel");
  const [kValue, setKValue] = useState("0.025");
  const [nCoef, setNCoef] = useState("1.4");
  const [filamentId, setFilamentId] = useState("GFA00");
  const [trayId, setTrayId] = useState("0");
  const [caliIdx, setCaliIdx] = useState("0");

  // XCam sensitivity
  const [xcamSens, setXcamSens] = useState<"low" | "medium" | "high">("medium");

  // Runtime Options
  const [autoRecovery, setAutoRecovery] = useState(true);
  const [tangleDetect, setTangleDetect] = useState(true);
  const [soundEnable, setSoundEnable] = useState(true);
  const [autoSwitch, setAutoSwitch] = useState(true);
  const [airPurification, setAirPurification] = useState(false);

  // FlashForge auto-shutdown & diagnostics
  const [autoShutdown, setAutoShutdown] = useState(false);
  const [shutdownDelay, setShutdownDelay] = useState("10");
  const [feedbackId, setFeedbackId] = useState("");
  const [rawCmd, setRawCmd] = useState("");
  const [rawArgs, setRawArgs] = useState("{}");

  // Bambu firmware
  const [fwModule, setFwModule] = useState("ota");
  const [fwVersion, setFwVersion] = useState("");
  const [diagOutput, setDiagOutput] = useState<unknown>(null);

  // HMS catalog & decoder
  const [hmsLang, setHmsLang] = useState("zh-cn");
  const [hmsJson, setHmsJson] = useState("");
  const [hmsEcode, setHmsEcode] = useState("");
  const [hmsResult, setHmsResult] = useState<unknown>(null);

  // Connection settings
  const [editName, setEditName] = useState(printer.name);
  const [editModel, setEditModel] = useState(printer.model);
  const [editIp, setEditIp] = useState(printer.ip);
  const [editPort, setEditPort] = useState(printer.port ? String(printer.port) : "");
  const [editSerial, setEditSerial] = useState(printer.serial);
  const [editAccessCode, setEditAccessCode] = useState("");
  const [editNote, setEditNote] = useState(printer.note);
  const [savingSettings, setSavingSettings] = useState(false);

  const modelOptions = isBambu ? BAMBU_MODELS : FLASHFORGE_MODELS;

  const toggleBit = (bit: number) => setCaliMask((prev) => prev ^ bit);

  async function runDiag(action: string, params?: Record<string, unknown>) {
    const res = await onCommand(action, params);
    if (res) setDiagOutput(res);
  }

  async function handleLoadHms() {
    try {
      const res = await printersApi.loadHmsCatalog(wsId, {
        node_id: printer.node_id,
        json_str: hmsJson,
        lang: hmsLang,
      });
      onFeedback(t("advanced.hmsLoaded", { count: res.loaded, total: res.total }));
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    }
  }

  async function handleDecodeHms() {
    try {
      const res = await printersApi.decodeHms(wsId, {
        node_id: printer.node_id,
        ecode: hmsEcode.trim(),
      });
      setHmsResult(res.alert);
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    }
  }

  async function handleSaveSettings() {
    setSavingSettings(true);
    try {
      await printersApi.update(wsId, printer.id, {
        name: editName.trim() || undefined,
        model: editModel || undefined,
        ip: editIp.trim() || undefined,
        port: editPort ? Number(editPort) : undefined,
        serial: editSerial.trim() || undefined,
        access_code: editAccessCode.trim() || undefined,
        note: editNote,
      });
      setEditAccessCode("");
      void queryClient.invalidateQueries({ queryKey: ["printer", wsId, printer.id] });
      void queryClient.invalidateQueries({ queryKey: ["printers", wsId] });
      onFeedback(t("overview.commandOk", { action: "save_settings" }));
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setSavingSettings(false);
    }
  }

  return (
    <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
      {/* Calibration & PA */}
      {isBambu && (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Wrench className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("advanced.calibrationTitle")}</h3>
          </div>
          <div className="grid grid-cols-2 gap-2 text-12">
            {CALIBRATION_FLAGS.map((f) => (
              <label key={f.key} className="flex items-center gap-1.5 text-secondary">
                <input
                  type="checkbox"
                  checked={(caliMask & f.bit) !== 0}
                  disabled={disabled}
                  onChange={() => toggleBit(f.bit)}
                />
                <span>{t(`advanced.${f.key}`)}</span>
              </label>
            ))}
          </div>
          <Button size="sm" variant="primary" disabled={disabled || caliMask === 0} onClick={() => void onCommand("run_calibration", { option_bitmask: caliMask })}>
            {t("advanced.runCalibration")}
          </Button>
          <div className="pt-3 border-t border-subtle grid grid-cols-2 sm:grid-cols-3 gap-2">
            <Input label={t("advanced.nozzleDiameter")} value={nozzleDiam} onChange={(e) => setNozzleDiam(e.target.value)} disabled={disabled} />
            <Input label={t("advanced.kValue")} value={kValue} onChange={(e) => setKValue(e.target.value)} disabled={disabled} />
            <Input label={t("advanced.nCoef")} value={nCoef} onChange={(e) => setNCoef(e.target.value)} disabled={disabled} />
            <Input label={t("advanced.filamentId")} value={filamentId} onChange={(e) => setFilamentId(e.target.value)} disabled={disabled} />
            <Input label={t("advanced.trayId")} type="number" value={trayId} onChange={(e) => setTrayId(e.target.value)} disabled={disabled} />
            <Input label={t("advanced.caliIdx")} type="number" value={caliIdx} onChange={(e) => setCaliIdx(e.target.value)} disabled={disabled} />
          </div>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("extrusion_cali_get", { nozzle_diameter: Number(nozzleDiam) || 0.4 })}>
              {t("advanced.extCaliGet")}
            </Button>
            <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("extrusion_cali_sel", { tray_id: Number(trayId) || 0, cali_idx: Number(caliIdx) || 0 })}>
              {t("advanced.extCaliSel")}
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={disabled}
              onClick={() =>
                void onCommand("extrusion_cali_set", {
                  k_value: Number(kValue) || 0.025,
                  n_coef: Number(nCoef) || 1.4,
                  filament_id: filamentId,
                  nozzle_diameter: Number(nozzleDiam) || 0.4,
                  tray_id: Number(trayId) || 0,
                })
              }
            >
              {t("advanced.extCaliSet")}
            </Button>
          </div>
        </div>
      )}

      {/* AI / Detection */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("advanced.aiTitle")}</h3>
          </div>
          {isBambu && (
            <select
              className="h-7 rounded border border-subtle bg-layer-1 px-2 text-11 text-primary"
              value={xcamSens}
              disabled={disabled}
              onChange={(e) => setXcamSens(e.target.value as "low" | "medium" | "high")}
            >
              <option value="low">{t("advanced.sensLow")}</option>
              <option value="medium">{t("advanced.sensMedium")}</option>
              <option value="high">{t("advanced.sensHigh")}</option>
            </select>
          )}
        </div>

        {isBambu ? (
          <div className="space-y-1.5 text-12">
            {XCAM_MODULES.map((m) => (
              <div key={m.id} className="flex items-center justify-between rounded bg-layer-1 px-2.5 py-1.5">
                <span className="text-primary">{t(`advanced.${m.key}`)}</span>
                <div className="flex gap-1">
                  <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("xcam_control", { module_name: m.id, enable: true, sensitivity: xcamSens })}>
                    {t("advanced.enable")}
                  </Button>
                  <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("xcam_control", { module_name: m.id, enable: false })}>
                    {t("advanced.disable")}
                  </Button>
                </div>
              </div>
            ))}
          </div>
        ) : (
          <div className="space-y-2 text-12">
            <div className="flex items-center justify-between rounded bg-layer-1 px-2.5 py-2">
              <span className="text-primary">{t("advanced.ffFirstLayer")}</span>
              <div className="flex gap-1">
                <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("set_first_layer_detect", { open: true })}>
                  {t("advanced.enable")}
                </Button>
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("set_first_layer_detect", { open: false })}>
                  {t("advanced.disable")}
                </Button>
              </div>
            </div>
            <div className="flex items-center justify-between rounded bg-layer-1 px-2.5 py-2">
              <span className="text-primary">{t("advanced.ffPlateDetect")}</span>
              <div className="flex gap-1">
                <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("set_plate_detect", { open: true })}>
                  {t("advanced.enable")}
                </Button>
                <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("set_plate_detect", { open: false })}>
                  {t("advanced.disable")}
                </Button>
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Runtime Options & Nozzle */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <div className="flex items-center gap-2">
          <Cpu className="h-4 w-4 text-accent-primary" />
          <h3 className="text-14 font-semibold text-primary">{t("advanced.optionsTitle")}</h3>
        </div>
        {isBambu ? (
          <>
            <div className="grid grid-cols-2 gap-2 text-12">
              <label className="flex items-center gap-1.5 text-secondary">
                <input type="checkbox" checked={autoRecovery} onChange={(e) => setAutoRecovery(e.target.checked)} disabled={disabled} />
                <span>{t("advanced.autoRecovery")}</span>
              </label>
              <label className="flex items-center gap-1.5 text-secondary">
                <input type="checkbox" checked={tangleDetect} onChange={(e) => setTangleDetect(e.target.checked)} disabled={disabled} />
                <span>{t("advanced.tangleDetect")}</span>
              </label>
              <label className="flex items-center gap-1.5 text-secondary">
                <input type="checkbox" checked={soundEnable} onChange={(e) => setSoundEnable(e.target.checked)} disabled={disabled} />
                <span>{t("advanced.soundEnable")}</span>
              </label>
              <label className="flex items-center gap-1.5 text-secondary">
                <input type="checkbox" checked={autoSwitch} onChange={(e) => setAutoSwitch(e.target.checked)} disabled={disabled} />
                <span>{t("advanced.autoSwitch")}</span>
              </label>
              <label className="flex items-center gap-1.5 text-secondary">
                <input type="checkbox" checked={airPurification} onChange={(e) => setAirPurification(e.target.checked)} disabled={disabled} />
                <span>{t("advanced.airPurification")}</span>
              </label>
            </div>
            <Button
              size="sm"
              variant="primary"
              disabled={disabled}
              onClick={() =>
                void onCommand("set_print_options", {
                  auto_recovery_step_loss: autoRecovery,
                  filament_tangle_detect: tangleDetect,
                  sound_enable: soundEnable,
                  auto_switch_filament: autoSwitch,
                  air_purification: airPurification,
                })
              }
            >
              {t("advanced.applyOptions")}
            </Button>

            <div className="pt-3 border-t border-subtle space-y-2">
              <div className="text-12 font-medium text-secondary">{t("advanced.nozzleAccessoryTitle")}</div>
              <div className="grid grid-cols-2 gap-2">
                <Input label={t("advanced.nozzleDiameter")} value={nozzleDiam} onChange={(e) => setNozzleDiam(e.target.value)} disabled={disabled} />
                <Input label={t("advanced.nozzleType")} value={nozzleType} onChange={(e) => setNozzleType(e.target.value)} disabled={disabled} />
              </div>
              <Button
                size="sm"
                variant="secondary"
                disabled={disabled}
                onClick={() =>
                  void onCommand("set_nozzle_accessory", {
                    diameter_mm: Number(nozzleDiam) || 0.4,
                    nozzle_type: nozzleType,
                  })
                }
              >
                {t("advanced.applyNozzle")}
              </Button>
            </div>
          </>
        ) : (
          <div className="space-y-2">
            <label className="flex items-center gap-2 text-12 text-secondary">
              <input type="checkbox" checked={autoShutdown} onChange={(e) => setAutoShutdown(e.target.checked)} disabled={disabled} />
              <span>{t("advanced.autoShutdown")}</span>
            </label>
            <Input label={t("advanced.shutdownDelayMin")} type="number" value={shutdownDelay} onChange={(e) => setShutdownDelay(e.target.value)} disabled={disabled} />
            <Button
              size="sm"
              variant="primary"
              disabled={disabled}
              onClick={() =>
                void onCommand("set_auto_shutdown", {
                  enabled: autoShutdown,
                  delay_minutes: Number(shutdownDelay) || 10,
                })
              }
            >
              {t("advanced.applyShutdown")}
            </Button>
          </div>
        )}
      </div>

      {/* Firmware & Diagnostics */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <h3 className="text-14 font-semibold text-primary">{t("advanced.firmwareTitle")}</h3>
        {isBambu ? (
          <div className="space-y-2">
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("advanced.fwModule")} value={fwModule} onChange={(e) => setFwModule(e.target.value)} disabled={disabled} />
              <Input label={t("advanced.fwVersion")} value={fwVersion} onChange={(e) => setFwVersion(e.target.value)} disabled={disabled} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void runDiag("get_version")}>
                {t("advanced.getVersion")}
              </Button>
              <Button size="sm" variant="primary" disabled={disabled || !fwVersion} onClick={() => void runDiag("confirm_upgrade", { module: fwModule, version: fwVersion })}>
                {t("advanced.confirmUpgrade")}
              </Button>
              <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void runDiag("confirm_consistency")}>
                {t("advanced.confirmConsistency")}
              </Button>
            </div>
          </div>
        ) : (
          <div className="space-y-2">
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void runDiag("product_info")}>
                {t("advanced.productInfo")}
              </Button>
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void runDiag("query_firmware_update")}>
                {t("advanced.queryFfUpdate")}
              </Button>
            </div>
            <div className="flex items-end gap-2">
              <div className="flex-1">
                <Input label={t("advanced.feedbackId")} value={feedbackId} onChange={(e) => setFeedbackId(e.target.value)} disabled={disabled} />
              </div>
              <Button size="sm" variant="ghost" disabled={disabled || !feedbackId} onClick={() => void runDiag("trigger_log_upload", { feedback_id: feedbackId })}>
                {t("advanced.uploadLogs")}
              </Button>
            </div>
            <div className="pt-2 border-t border-subtle space-y-2">
              <Input label={t("advanced.rawControlCmd")} value={rawCmd} onChange={(e) => setRawCmd(e.target.value)} disabled={disabled} />
              <textarea
                className="w-full h-16 rounded border border-subtle bg-layer-1 p-2 text-11 font-code text-primary"
                placeholder={t("advanced.rawControlArgs")}
                value={rawArgs}
                onChange={(e) => setRawArgs(e.target.value)}
                disabled={disabled}
              />
              <Button
                size="sm"
                variant="secondary"
                disabled={disabled || !rawCmd}
                onClick={() => {
                  try {
                    void runDiag("raw_control", { cmd: rawCmd, args: JSON.parse(rawArgs) as Record<string, unknown> });
                  } catch {
                    onFeedback("Invalid JSON args");
                  }
                }}
              >
                {t("advanced.sendRawControl")}
              </Button>
            </div>
          </div>
        )}
        {diagOutput !== null && (
          <pre className="max-h-40 overflow-auto rounded bg-layer-1 p-2 text-11 font-code text-primary">
            {JSON.stringify(diagOutput, null, 2)}
          </pre>
        )}
      </div>

      {/* HMS Catalog & Decoder */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <h3 className="text-14 font-semibold text-primary">{t("advanced.hmsTitle")}</h3>
        <div className="flex items-end gap-2">
          <Input label={t("advanced.hmsLang")} value={hmsLang} onChange={(e) => setHmsLang(e.target.value)} disabled={!canManage} />
          <Button size="sm" variant="secondary" disabled={!canManage || !printer.node_connected || !hmsJson.trim()} onClick={() => void handleLoadHms()}>
            {t("advanced.hmsLoadBtn")}
          </Button>
        </div>
        <textarea
          className="w-full h-24 rounded border border-subtle bg-layer-1 p-2 text-11 font-code text-primary"
          placeholder={t("advanced.hmsJsonPlaceholder")}
          value={hmsJson}
          onChange={(e) => setHmsJson(e.target.value)}
          disabled={!canManage}
        />
        <div className="flex items-center gap-2">
          <Input
            placeholder={t("advanced.hmsEcodePlaceholder")}
            value={hmsEcode}
            onChange={(e) => setHmsEcode(e.target.value)}
          />
          <Button size="sm" variant="primary" disabled={!printer.node_connected || !hmsEcode.trim()} onClick={() => void handleDecodeHms()}>
            {t("advanced.hmsDecodeBtn")}
          </Button>
        </div>
        {hmsResult !== null && (
          <pre className="rounded bg-layer-1 p-2 text-11 font-code text-primary">{JSON.stringify(hmsResult, null, 2)}</pre>
        )}
      </div>

      {/* Connection Settings */}
      {canManage && (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Settings className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("advanced.settingsTitle")}</h3>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <Input label={t("pair.nameField")} value={editName} onChange={(e) => setEditName(e.target.value)} />
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("pair.modelField")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
                value={editModel}
                onChange={(e) => setEditModel(e.target.value)}
              >
                <option value="">{t("pair.autoDetect")}</option>
                {modelOptions.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.label}
                  </option>
                ))}
              </select>
            </label>
            <Input label={t("pair.ipField")} value={editIp} onChange={(e) => setEditIp(e.target.value)} />
            <Input label={t("pair.portField")} type="number" value={editPort} onChange={(e) => setEditPort(e.target.value)} />
            <Input label={t("pair.serialField")} value={editSerial} onChange={(e) => setEditSerial(e.target.value)} />
            <Input label={t("advanced.accessCodeReplace")} type="password" value={editAccessCode} onChange={(e) => setEditAccessCode(e.target.value)} />
          </div>
          <Input label={t("pair.noteField")} value={editNote} onChange={(e) => setEditNote(e.target.value)} />
          <Button size="sm" variant="primary" loading={savingSettings} onClick={() => void handleSaveSettings()}>
            <Save className="h-3.5 w-3.5" />
            {t("advanced.saveSettings")}
          </Button>
        </div>
      )}
    </div>
  );
}
