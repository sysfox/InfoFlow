import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowDown, ArrowLeft, ArrowRight, ArrowUp, Home, Send, Terminal } from "lucide-react";
import type { ManagedPrinter } from "./types";
import { Button, cn, Input } from "../../components/ui";

interface PrinterMotionTabProps {
  printer: ManagedPrinter;
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<Record<string, unknown> | void>;
}

const STEPS = [0.1, 1, 10, 50];
const MACROS = ["M105", "M114", "M115", "G28", "M84"];
const DEFAULT_E_FEEDRATE = 300;
const MAX_E_FEEDRATE = 900;
const MIN_E_FEEDRATE = 60;

export function resolveJogFeedrate(axis: "X" | "Y" | "Z" | "E", rawFeedrate: string | number): number {
  const parsed = Number(rawFeedrate);
  if (axis === "E") {
    if (!Number.isFinite(parsed) || parsed <= 0) return DEFAULT_E_FEEDRATE;
    if (parsed > MAX_E_FEEDRATE) return DEFAULT_E_FEEDRATE;
    return Math.max(MIN_E_FEEDRATE, parsed);
  }
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 3000;
}

export function PrinterMotionTab({ printer, canManage, onCommand }: PrinterMotionTabProps) {
  const { t } = useTranslation("printers");
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;

  const [step, setStep] = useState(10);
  const [feedrate, setFeedrate] = useState("3000");
  const [filTemp, setFilTemp] = useState("220");
  const [filLen, setFilLen] = useState("50");
  const [trayIdx, setTrayIdx] = useState("0");
  const [gcodeInput, setGcodeInput] = useState("");
  const [logs, setLogs] = useState<Array<{ cmd: string; resp: string; ts: string }>>([]);

  const jog = (axis: "X" | "Y" | "Z" | "E", dir: number) =>
    void onCommand("jog", {
      axis,
      distance_mm: step * dir,
      feedrate_mm_per_min: resolveJogFeedrate(axis, feedrate),
    });

  async function sendGcode(cmdOverride?: string) {
    const cmd = (cmdOverride ?? gcodeInput).trim();
    if (!cmd) return;
    const res = await onCommand("send_gcode", { gcode: cmd });
    const respText =
      res && typeof res === "object" && "response" in res ? String(res.response || "OK") : "OK";
    setLogs((prev) => [{ cmd, resp: respText, ts: new Date().toLocaleTimeString() }, ...prev].slice(0, 50));
    if (!cmdOverride) setGcodeInput("");
  }

  return (
    <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
      {/* Jog & Homing */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-4">
        <h3 className="text-14 font-semibold text-primary">{t("motion.jogTitle")}</h3>

        <div className="flex flex-wrap items-center gap-3">
          <div className="space-y-1">
            <span className="text-11 text-tertiary">{t("motion.stepLabel")}</span>
            <div role="group" aria-label={t("motion.stepLabel")} className="flex gap-1.5">
              {STEPS.map((s) => (
                <button
                  key={s}
                  type="button"
                  aria-pressed={step === s}
                  onClick={() => setStep(s)}
                  className={cn(
                    "if-touch-target min-w-10 h-9 sm:h-8 sm:min-w-0 px-2.5 py-1 rounded text-12 font-code border transition-colors",
                    step === s
                      ? "border-accent-primary bg-accent-subtle text-accent-primary font-semibold"
                      : "border-subtle bg-layer-1 text-secondary hover:text-primary"
                  )}
                >
                  {s}
                </button>
              ))}
            </div>
          </div>
          <div className="w-36">
            <Input
              label={t("motion.feedrateLabel")}
              type="number"
              value={feedrate}
              onChange={(e) => setFeedrate(e.target.value)}
              disabled={disabled}
            />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-center justify-items-center py-2">
          {/* XY Pad */}
          <div className="w-full max-w-[260px] sm:max-w-none sm:col-span-2 grid grid-cols-3 gap-2">
            <div />
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("Y", 1)}>
              <ArrowUp className="h-4 w-4" /> +Y
            </Button>
            <div />
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("X", -1)}>
              <ArrowLeft className="h-4 w-4" /> -X
            </Button>
            <Button size="sm" variant="primary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => void onCommand("home", { axes: [] })}>
              <Home className="h-4 w-4" />
            </Button>
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("X", 1)}>
              +X <ArrowRight className="h-4 w-4" />
            </Button>
            <div />
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("Y", -1)}>
              <ArrowDown className="h-4 w-4" /> -Y
            </Button>
            <div />
          </div>

          {/* Z & E */}
          <div className="grid grid-cols-2 sm:flex sm:flex-col gap-2 w-full">
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("Z", 1)}>
              +Z
            </Button>
            <Button size="sm" variant="secondary" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("Z", -1)}>
              -Z
            </Button>
            <Button size="sm" variant="ghost" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("E", 1)}>
              {t("motion.extrude")} (+E)
            </Button>
            <Button size="sm" variant="ghost" className="min-h-10 sm:min-h-0" disabled={disabled} onClick={() => jog("E", -1)}>
              {t("motion.retract")} (-E)
            </Button>
          </div>
        </div>

        <div className="flex flex-wrap gap-2 pt-2 border-t border-subtle">
          <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("home", { axes: [] })}>
            {t("motion.homeAll")}
          </Button>
          <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("home", { axes: ["X"] })}>
            {t("motion.homeX")}
          </Button>
          <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("home", { axes: ["Y"] })}>
            {t("motion.homeY")}
          </Button>
          <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("home", { axes: ["Z"] })}>
            {t("motion.homeZ")}
          </Button>
        </div>
      </div>

      {/* Filament & G-code */}
      <div className="space-y-4">
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <h3 className="text-14 font-semibold text-primary">{t("motion.filamentTitle")}</h3>
          {isBambu ? (
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("motion.trayIndex")} type="number" value={trayIdx} onChange={(e) => setTrayIdx(e.target.value)} disabled={disabled} />
              <Input label={t("motion.tempC")} type="number" value={filTemp} onChange={(e) => setFilTemp(e.target.value)} disabled={disabled} />
              <Button
                size="sm"
                variant="primary"
                disabled={disabled}
                onClick={() =>
                  void onCommand("ams_change_filament", {
                    target_tray: Number(trayIdx) || 0,
                    curr_temp: Number(filTemp) || 220,
                    tar_temp: Number(filTemp) || 220,
                  })
                }
              >
                {t("motion.changeFilamentBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("unload_filament")}>
                {t("motion.unloadBtn")}
              </Button>
            </div>
          ) : (
            <div className="space-y-2">
              <div className="grid grid-cols-2 gap-2">
                <Input label={t("motion.tempC")} type="number" value={filTemp} onChange={(e) => setFilTemp(e.target.value)} disabled={disabled} />
                <Input label={t("motion.lengthMm")} type="number" value={filLen} onChange={(e) => setFilLen(e.target.value)} disabled={disabled} />
              </div>
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="primary"
                  disabled={disabled}
                  onClick={() => void onCommand("load_filament", { temp_c: Number(filTemp) || 220, length_mm: Number(filLen) || 50 })}
                >
                  {t("motion.loadBtn")}
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={disabled}
                  onClick={() => void onCommand("unload_filament", { temp_c: Number(filTemp) || 220, length_mm: Number(filLen) || 50 })}
                >
                  {t("motion.unloadBtn")}
                </Button>
              </div>
            </div>
          )}
        </div>

        {/* Raw G-Code Console */}
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <Terminal className="h-4 w-4 text-accent-primary" />
              <h3 className="text-14 font-semibold text-primary">{t("motion.gcodeTitle")}</h3>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setLogs([])}>
              {t("motion.clearLog")}
            </Button>
          </div>
          <div className="flex gap-2">
            <Input
              placeholder={t("motion.gcodePlaceholder")}
              value={gcodeInput}
              disabled={disabled}
              onChange={(e) => setGcodeInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") void sendGcode();
              }}
            />
            <Button size="sm" variant="primary" disabled={disabled || !gcodeInput.trim()} onClick={() => void sendGcode()}>
              <Send className="h-3.5 w-3.5" />
              {t("motion.sendGcode")}
            </Button>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {MACROS.map((m) => (
              <Button key={m} size="sm" variant="ghost" disabled={disabled} onClick={() => void sendGcode(m)}>
                {m}
              </Button>
            ))}
          </div>
          <div className="max-h-56 overflow-y-auto rounded-lg border border-subtle bg-layer-1 p-2.5 font-code text-11 space-y-1.5">
            {logs.length === 0 ? (
              <span className="text-tertiary">{t("motion.gcodeOutputEmpty")}</span>
            ) : (
              logs.map((entry, idx) => (
                <div key={idx} className="border-b border-subtle/50 pb-1 last:border-b-0">
                  <div className="text-accent-primary">
                    [{entry.ts}] &gt; {entry.cmd}
                  </div>
                  <div className="text-secondary whitespace-pre-wrap">{entry.resp}</div>
                </div>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
