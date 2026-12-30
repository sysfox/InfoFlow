import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Layers, Wind } from "lucide-react";
import { normalizeHexColor } from "./constants";
import { OptionSwitchRow, ToggleChip } from "./PrinterControls";
import type { FilamentSlot, ManagedPrinter, PrinterStatus } from "./types";
import { Badge, Button, cn, Input, Modal } from "../../components/ui";

interface PrinterMaterialTabProps {
  printer: ManagedPrinter;
  status?: PrinterStatus | null;
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<void>;
}

export function PrinterMaterialTab({ printer, status, canManage, onCommand }: PrinterMaterialTabProps) {
  const { t } = useTranslation("printers");
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;
  const slots = status?.material_system?.slots ?? [];

  const [editing, setEditing] = useState<FilamentSlot | null>(null);
  const [editMaterial, setEditMaterial] = useState("PLA");
  const [editColor, setEditColor] = useState("FFFFFFFF");
  const [editTrayInfo, setEditTrayInfo] = useState("GFA00");
  const [editMinTemp, setEditMinTemp] = useState("190");
  const [editMaxTemp, setEditMaxTemp] = useState("230");

  // Bambu AMS RFID & Drying
  const [amsId, setAmsId] = useState("0");
  const [startupRead, setStartupRead] = useState(true);
  const [trayRead, setTrayRead] = useState(true);
  const [dryTemp, setDryTemp] = useState("55");
  const [dryHours, setDryHours] = useState("8");
  const [rotateTray, setRotateTray] = useState(true);
  const [amsControlState, setAmsControlState] = useState<"pause" | "resume" | null>(null);
  const [dryingActive, setDryingActive] = useState<boolean | null>(null);

  // FlashForge IPD dual-station raw JSON
  const [ipdPayload, setIpdPayload] = useState("{}");

  function openEdit(s: FilamentSlot) {
    setEditing(s);
    setEditMaterial(s.material || "PLA");
    setEditColor((s.color_rgba || "FFFFFFFF").replace(/^#/, ""));
    setEditMinTemp(String(s.nozzle_temp_min ?? 190));
    setEditMaxTemp(String(s.nozzle_temp_max ?? 230));
  }

  function saveEdit() {
    if (!editing) return;
    if (isBambu) {
      void onCommand("set_ams_filament", {
        ams_id: editing.unit_id,
        tray_id: editing.slot_id,
        tray_info_idx: editTrayInfo,
        tray_type: editMaterial,
        tray_color: editColor.replace(/^#/, ""),
        nozzle_temp_min: Number(editMinTemp) || 190,
        nozzle_temp_max: Number(editMaxTemp) || 230,
      });
    } else {
      void onCommand("ifs_configure_slot", {
        slot_id: editing.slot_id,
        material_name: editMaterial,
        color_hex: editColor.startsWith("#") ? editColor : `#${editColor.slice(0, 6)}`,
      });
    }
    setEditing(null);
  }

  return (
    <div className="space-y-4">
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <div className="flex items-center gap-2">
          <Layers className="h-4 w-4 text-accent-primary" />
          <h3 className="text-14 font-semibold text-primary">{t("material.title")}</h3>
        </div>

        {slots.length === 0 ? (
          <p className="text-12 text-tertiary">{t("material.noSlots")}</p>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
            {slots.map((s) => (
              <div
                key={`${s.unit_id}-${s.slot_id}`}
                className={cn(
                  "rounded-lg border p-3 space-y-2",
                  s.active ? "border-accent-primary bg-accent-subtle/20" : "border-subtle bg-layer-1"
                )}
              >
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <span
                      className="h-5 w-5 rounded-full border border-subtle shrink-0"
                      style={{ backgroundColor: s.has_filament ? normalizeHexColor(s.color_rgba) : "transparent" }}
                    />
                    <span className="text-12 font-code font-medium text-primary">
                      U{s.unit_id} · S{s.slot_id}
                    </span>
                  </div>
                  {s.active ? (
                    <Badge variant="accent">{t("material.activeSlot")}</Badge>
                  ) : !s.has_filament ? (
                    <Badge variant="neutral">{t("material.emptySlot")}</Badge>
                  ) : null}
                </div>
                <div className="text-12 text-secondary">
                  <div className="font-medium text-primary">{s.material || "-"}</div>
                  {s.remaining_percent !== undefined && s.remaining_percent !== null && (
                    <div className="text-11 font-code text-tertiary">{s.remaining_percent}%</div>
                  )}
                  {(s.nozzle_temp_min || s.nozzle_temp_max) && (
                    <div className="text-11 font-code text-tertiary">
                      {s.nozzle_temp_min ?? "-"}-{s.nozzle_temp_max ?? "-"}°C
                    </div>
                  )}
                </div>
                <div className="flex flex-wrap gap-1 pt-1">
                  <Button size="sm" variant="ghost" disabled={disabled} onClick={() => openEdit(s)}>
                    {t("material.editSlot")}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={disabled}
                    onClick={() =>
                      isBambu
                        ? void onCommand("ams_change_filament", {
                            target_tray: s.unit_id * 4 + s.slot_id,
                            curr_temp: 220,
                            tar_temp: s.nozzle_temp_min || 220,
                          })
                        : void onCommand("ifs_load_slot", { slot_id: s.slot_id })
                    }
                  >
                    {t("material.loadSlot")}
                  </Button>
                  {!isBambu && (
                    <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void onCommand("ifs_unload_slot", { slot_id: s.slot_id })}>
                      {t("material.unloadSlot")}
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {isBambu ? (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-14 font-semibold text-primary">{t("material.amsControlTitle")}</h3>
            <div className="flex flex-wrap gap-2">
              <ToggleChip
                active={amsControlState === "pause"}
                tone="warning"
                disabled={disabled}
                onClick={() => {
                  setAmsControlState("pause");
                  void onCommand("ams_control", { param: "pause" });
                }}
              >
                {t("material.amsPause")}
              </ToggleChip>
              <ToggleChip
                active={amsControlState === "resume"}
                tone="accent"
                disabled={disabled}
                onClick={() => {
                  setAmsControlState("resume");
                  void onCommand("ams_control", { param: "resume" });
                }}
              >
                {t("material.amsResume")}
              </ToggleChip>
              <Button size="sm" variant="secondary" disabled={disabled} onClick={() => void onCommand("ams_control", { param: "reset" })}>
                {t("material.amsReset")}
              </Button>
            </div>
            <div className="pt-2 border-t border-subtle space-y-2">
              <Input label={t("material.amsId")} type="number" value={amsId} onChange={(e) => setAmsId(e.target.value)} disabled={disabled} />
              <OptionSwitchRow
                checked={startupRead}
                onChange={setStartupRead}
                disabled={disabled}
                label={t("material.startupRead")}
              />
              <OptionSwitchRow
                checked={trayRead}
                onChange={setTrayRead}
                disabled={disabled}
                label={t("material.trayRead")}
              />
              <Button
                size="sm"
                variant="primary"
                disabled={disabled}
                onClick={() =>
                  void onCommand("ams_user_setting", {
                    ams_id: Number(amsId) || 0,
                    startup_read_option: startupRead,
                    tray_read_option: trayRead,
                  })
                }
              >
                {t("material.applyRfid")}
              </Button>
            </div>
          </div>

          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <div className="flex items-center gap-2">
              <Wind className="h-4 w-4 text-accent-primary" />
              <h3 className="text-14 font-semibold text-primary">{t("material.dryingTitle")}</h3>
            </div>
            <div className="grid grid-cols-3 gap-2">
              <Input label={t("material.amsId")} type="number" value={amsId} onChange={(e) => setAmsId(e.target.value)} disabled={disabled} />
              <Input label={t("material.dryingTemp")} type="number" value={dryTemp} onChange={(e) => setDryTemp(e.target.value)} disabled={disabled} />
              <Input label={t("material.dryingHours")} type="number" value={dryHours} onChange={(e) => setDryHours(e.target.value)} disabled={disabled} />
            </div>
            <OptionSwitchRow
              checked={rotateTray}
              onChange={setRotateTray}
              disabled={disabled}
              label={t("material.rotateTray")}
            />
            <div className="flex gap-2">
              <ToggleChip
                active={dryingActive === true}
                tone="warning"
                disabled={disabled}
                onClick={() => {
                  setDryingActive(true);
                  void onCommand("start_ams_drying", {
                    ams_id: Number(amsId) || 0,
                    temp_c: Number(dryTemp) || 55,
                    hours: Number(dryHours) || 8,
                    rotate_tray: rotateTray,
                  });
                }}
              >
                {t("material.startDrying")}
              </ToggleChip>
              <ToggleChip
                active={dryingActive === false}
                tone="accent"
                disabled={disabled}
                onClick={() => {
                  setDryingActive(false);
                  void onCommand("stop_ams_drying", { ams_id: Number(amsId) || 0 });
                }}
              >
                {t("material.stopDrying")}
              </ToggleChip>
            </div>
          </div>
        </div>
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <h3 className="text-14 font-semibold text-primary">{t("material.ipdTitle")}</h3>
          <textarea
            className="w-full h-24 rounded-md border border-subtle bg-layer-1 p-2 text-12 font-code text-primary"
            placeholder={t("material.ipdPlaceholder")}
            value={ipdPayload}
            onChange={(e) => setIpdPayload(e.target.value)}
            disabled={disabled}
          />
          <div className="flex gap-2">
            <Button
              size="sm"
              variant="secondary"
              disabled={disabled}
              onClick={() => {
                try {
                  void onCommand("ipd_ms_command", JSON.parse(ipdPayload) as Record<string, unknown>);
                } catch {
                  // ignore malformed JSON
                }
              }}
            >
              {t("material.ipdSendCmd")}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={disabled}
              onClick={() => {
                try {
                  void onCommand("ipd_ms_config", JSON.parse(ipdPayload) as Record<string, unknown>);
                } catch {
                  // ignore malformed JSON
                }
              }}
            >
              {t("material.ipdSendCfg")}
            </Button>
          </div>
        </div>
      )}

      {/* Edit Slot Modal */}
      <Modal
        open={Boolean(editing)}
        onClose={() => setEditing(null)}
        title={t("material.editSlot")}
        footer={
          <>
            <Button variant="ghost" onClick={() => setEditing(null)}>
              Cancel
            </Button>
            <Button variant="primary" onClick={saveEdit}>
              {t("material.saveSlot")}
            </Button>
          </>
        }
      >
        <div className="space-y-3">
          <Input label={t("material.materialType")} value={editMaterial} onChange={(e) => setEditMaterial(e.target.value)} />
          <Input label={t("material.colorHex")} value={editColor} onChange={(e) => setEditColor(e.target.value)} />
          {isBambu && (
            <>
              <Input label={t("material.trayInfoIdx")} value={editTrayInfo} onChange={(e) => setEditTrayInfo(e.target.value)} />
              <div className="grid grid-cols-2 gap-2">
                <Input label={t("material.minTemp")} type="number" value={editMinTemp} onChange={(e) => setEditMinTemp(e.target.value)} />
                <Input label={t("material.maxTemp")} type="number" value={editMaxTemp} onChange={(e) => setEditMaxTemp(e.target.value)} />
              </div>
            </>
          )}
        </div>
      </Modal>
    </div>
  );
}
