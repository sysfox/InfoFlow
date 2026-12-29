import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button, Input, Modal } from "../../components/ui";
import { DEFAULT_PRINT_OPTIONS } from "../printers/constants";
import { printersApi } from "../printers/api";
import type { ManagedPrinter, PrintOptions } from "../printers/types";
import { packageBambu3mf, packageFlashForgeOutput } from "./engine/threemfPackager";
import type { FilamentProfile, PlateSliceOutput, PrinterProfile, ProcessProfile } from "./engine/types";

interface SlicerSendModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  printers: ManagedPrinter[];
  defaultPrinterId: string;
  plate: PlateSliceOutput;
  printerProfile: PrinterProfile;
  filaments: FilamentProfile[];
  processProfile: ProcessProfile;
  captureThumbnail: () => Promise<Uint8Array | undefined>;
  onSent: (msg: string) => void;
}

export function SlicerSendModal(props: SlicerSendModalProps) {
  const { t } = useTranslation("slicer");
  const onlinePrinters = useMemo(() => props.printers.filter((p) => p.node_connected), [props.printers]);
  const [targetId, setTargetId] = useState<string>(
    props.defaultPrinterId && onlinePrinters.some((p) => p.id === props.defaultPrinterId)
      ? props.defaultPrinterId
      : onlinePrinters[0]?.id ?? ""
  );
  const targetPrinter = props.printers.find((p) => p.id === targetId);
  const defaultExt = targetPrinter?.brand === "bambulab" ? ".gcode.3mf" : props.printerProfile.outputFormat === "gcode.3mf" ? ".gcode.3mf" : ".gcode";
  const baseObjName = props.plate.objectsMeta[0]?.name || `plate_${props.plate.plateIndex + 1}`;
  const [filename, setFilename] = useState<string>(`${baseObjName.replace(/[^\w.-]+/g, "_")}${defaultExt}`);
  const [options, setOptions] = useState<PrintOptions>({
    ...DEFAULT_PRINT_OPTIONS,
    use_material_system: props.plate.stats.perFilament.length > 1,
    start_immediately: true,
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const handleSend = async () => {
    if (!targetId) return;
    setBusy(true);
    setError("");
    try {
      const thumb = await props.captureThumbnail();
      const thumbs = new Map<number, Uint8Array>();
      if (thumb) thumbs.set(props.plate.plateIndex, thumb);

      let bytes: Uint8Array;
      let mime = "application/octet-stream";
      if (props.plate.rawArchive) {
        bytes = props.plate.rawArchive;
      } else if (targetPrinter?.brand === "flashforge") {
        const out = packageFlashForgeOutput(props.plate, props.printerProfile, props.filaments, props.processProfile, thumbs);
        bytes = out.data;
        mime = out.mime;
      } else {
        bytes = packageBambu3mf([props.plate], props.printerProfile, props.filaments, props.processProfile, thumbs);
        mime = "application/vnd.ms-package.3dmanufacturing-3dmodel+xml";
      }

      const finalName = filename.trim() || `plate_${props.plate.plateIndex + 1}${defaultExt}`;
      const ab = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer;
      const file = new File([ab], finalName, { type: mime });
      const materialMapping = props.plate.stats.perFilament.map((f) => f.slot);

      await printersApi.uploadFile(props.wsId, targetId, file, {
        filename: finalName,
        options: {
          ...options,
          material_mapping: materialMapping,
        },
      });
      props.onSent(t("send.success", { name: finalName, printer: targetPrinter?.name ?? "" }));
      props.onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open={props.open} onClose={props.onClose} title={t("send.title")} size="md">
      <div className="space-y-3">
        {onlinePrinters.length === 0 ? (
          <p className="text-12 text-warning-primary">{t("send.noOnlinePrinters")}</p>
        ) : (
          <label className="block space-y-1">
            <span className="text-12 text-secondary">{t("send.targetPrinter")}</span>
            <select
              value={targetId}
              onChange={(e) => setTargetId(e.target.value)}
              className="h-9 w-full rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
            >
              {onlinePrinters.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.brand} · {p.model || p.ip})
                </option>
              ))}
            </select>
          </label>
        )}

        <Input
          label={t("send.filename")}
          value={filename}
          onChange={(e) => setFilename(e.target.value)}
        />

        <div className="grid grid-cols-2 gap-2 text-12">
          {(
            [
              ["bed_leveling", "bedLeveling"],
              ["flow_calibration", "flowCalibration"],
              ["vibration_calibration", "vibrationCalibration"],
              ["first_layer_inspection", "firstLayerInspection"],
              ["timelapse", "timelapse"],
              ["use_material_system", "useMaterialSystem"],
              ["start_immediately", "startImmediately"],
            ] as const
          ).map(([field, key]) => (
            <label key={field} className="flex items-center gap-1.5 text-secondary">
              <input
                type="checkbox"
                checked={options[field]}
                onChange={(e) => setOptions((prev) => ({ ...prev, [field]: e.target.checked }))}
              />
              <span>{t(`send.options.${key}`)}</span>
            </label>
          ))}
        </div>

        {error && <p className="text-12 text-danger-primary">{error}</p>}

        <div className="flex justify-end gap-2 pt-2">
          <Button size="sm" variant="ghost" onClick={props.onClose} disabled={busy}>
            {t("common:cancel", { defaultValue: "Cancel" })}
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={busy || !targetId || onlinePrinters.length === 0}
            onClick={() => void handleSend()}
          >
            {busy ? t("send.sending") : t("send.confirm")}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
