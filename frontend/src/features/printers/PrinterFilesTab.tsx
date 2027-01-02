import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Download, Eye, FileBox, Play, RefreshCw, Trash2, Upload } from "lucide-react";
import { printersApi } from "./api";
import { DEFAULT_PRINT_OPTIONS } from "./constants";
import { OptionSwitchRow } from "./PrinterControls";
import type { AmsMapping2Entry, ManagedPrinter, PrinterFileEntry, PrintOptions, ThreeMfMetadata } from "./types";
import { Button, cn, ConfirmDeleteModal, Input, Modal, Spinner } from "../../components/ui";

interface PrinterFilesTabProps {
  wsId: string;
  printer: ManagedPrinter;
  canManage: boolean;
  onFeedback: (msg: string) => void;
}

export function PrinterFilesTab({ wsId, printer, canManage, onFeedback }: PrinterFilesTabProps) {
  const { t } = useTranslation(["printers", "common"]);
  const queryClient = useQueryClient();
  const isBambu = printer.brand === "bambulab";
  const disabled = !canManage || !printer.node_connected;

  const [dir, setDir] = useState("/");
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [options, setOptions] = useState<PrintOptions>({ ...DEFAULT_PRINT_OPTIONS });
  const [mappingStr, setMappingStr] = useState("");
  const [dualMappingJson, setDualMappingJson] = useState("");
  const [busy, setBusy] = useState(false);
  const [inspected, setInspected] = useState<ThreeMfMetadata | null>(null);

  const [thumbModal, setThumbModal] = useState<{ name: string; src: string } | null>(null);
  const [printTarget, setPrintTarget] = useState<PrinterFileEntry | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<PrinterFileEntry | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const thumbUrlRef = useRef<string | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (thumbUrlRef.current) {
        URL.revokeObjectURL(thumbUrlRef.current);
        thumbUrlRef.current = null;
      }
    };
  }, []);

  const filesQuery = useQuery({
    queryKey: ["printer-files", wsId, printer.id, dir],
    queryFn: () => printersApi.listFiles(wsId, printer.id, dir),
    enabled: Boolean(wsId && printer.id && printer.node_connected),
  });

  function buildPrintOptions(startImmediately: boolean): PrintOptions {
    const material_mapping = mappingStr
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
      .map((s) => Number(s))
      .filter((n) => Number.isInteger(n) && n >= 0);
    return {
      ...options,
      material_mapping,
      start_immediately: startImmediately,
    };
  }

  function parseDualMapping(): { ok: true; value?: AmsMapping2Entry[] } | { ok: false; error: string } {
    if (!dualMappingJson.trim()) return { ok: true, value: undefined };
    try {
      const parsed = JSON.parse(dualMappingJson) as unknown;
      if (!Array.isArray(parsed)) {
        return { ok: false, error: "Invalid ams_mapping2 JSON: expected an array" };
      }
      return { ok: true, value: parsed as AmsMapping2Entry[] };
    } catch {
      return { ok: false, error: "Invalid ams_mapping2 JSON" };
    }
  }

  async function handleInspect() {
    if (!selectedFile) return;
    setBusy(true);
    try {
      const res = await printersApi.inspect3mf(wsId, printer.id, selectedFile);
      setInspected(res.threemf ?? null);
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function handleUpload(startImmediately: boolean) {
    if (!selectedFile) return;
    const dualMapping = parseDualMapping();
    if (!dualMapping.ok) {
      onFeedback(dualMapping.error);
      return;
    }
    setBusy(true);
    try {
      const res = await printersApi.uploadFile(wsId, printer.id, selectedFile, {
        filename: selectedFile.name,
        options: buildPrintOptions(startImmediately),
        amsMapping2: dualMapping.value,
      });
      if (res.threemf) setInspected(res.threemf);
      onFeedback(t("printers:files.uploadSuccess", { name: res.filename, bytes: res.size_bytes }));
      void queryClient.invalidateQueries({ queryKey: ["printer-files", wsId, printer.id] });
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function handlePreview(entry: PrinterFileEntry) {
    try {
      const blob = await printersApi.fetchThumbnailBlob(wsId, printer.id, entry.path || entry.name);
      const url = URL.createObjectURL(blob);
      if (!mountedRef.current) {
        URL.revokeObjectURL(url);
        return;
      }
      if (thumbUrlRef.current) {
        URL.revokeObjectURL(thumbUrlRef.current);
      }
      thumbUrlRef.current = url;
      setThumbModal({ name: entry.name, src: url });
    } catch (e) {
      if (!mountedRef.current) return;
      onFeedback(e instanceof Error ? e.message : String(e));
    }
  }

  async function handleStartPrint() {
    if (!printTarget) return;
    const dualMapping = parseDualMapping();
    if (!dualMapping.ok) {
      onFeedback(dualMapping.error);
      return;
    }
    setBusy(true);
    try {
      await printersApi.startPrint(wsId, printer.id, {
        filename: printTarget.path || printTarget.name,
        options: buildPrintOptions(true),
        ams_mapping2: dualMapping.value,
      });
      onFeedback(t("printers:overview.commandOk", { action: `print ${printTarget.name}` }));
      setPrintTarget(null);
    } catch (e) {
      onFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function confirmDeleteFile() {
    if (!deleteTarget) return;
    setDeleting(true);
    setDeleteError("");
    try {
      await printersApi.deleteFile(wsId, printer.id, deleteTarget.path || deleteTarget.name);
      void queryClient.invalidateQueries({ queryKey: ["printer-files", wsId, printer.id, dir] });
      setDeleteTarget(null);
    } catch (e) {
      setDeleteError(e instanceof Error ? e.message : String(e));
    } finally {
      setDeleting(false);
    }
  }

  const files = filesQuery.data?.files ?? [];

  return (
    <div className="space-y-4">
      {/* Upload & .3MF Inspector */}
      {canManage && (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <div className="flex items-center gap-2">
            <Upload className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("printers:files.uploadTitle")}</h3>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="file"
              accept=".gcode,.gx,.3mf"
              disabled={disabled || busy}
              onChange={(e) => {
                setSelectedFile(e.target.files?.[0] ?? null);
                setInspected(null);
              }}
              className="w-full sm:w-auto max-w-full text-12 text-secondary"
            />
            {selectedFile && selectedFile.name.toLowerCase().endsWith(".3mf") && (
              <Button size="sm" variant="secondary" disabled={disabled || busy} onClick={() => void handleInspect()}>
                {busy ? t("printers:files.inspecting") : t("printers:files.inspectBtn")}
              </Button>
            )}
            <Button size="sm" variant="secondary" disabled={disabled || busy || !selectedFile} onClick={() => void handleUpload(false)}>
              {busy ? t("printers:files.uploading") : t("printers:files.uploadBtn")}
            </Button>
            <Button size="sm" variant="primary" disabled={disabled || busy || !selectedFile} onClick={() => void handleUpload(true)}>
              {t("printers:files.uploadAndPrintBtn")}
            </Button>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2 text-12">
            {(
              [
                ["bed_leveling", "bedLeveling"],
                ["flow_calibration", "flowCalibration"],
                ["vibration_calibration", "vibrationCalibration"],
                ["first_layer_inspection", "firstLayerInspection"],
                ["timelapse", "timelapse"],
                ["use_material_system", "useMaterialSystem"],
              ] as const
            ).map(([field, key]) => (
              <OptionSwitchRow
                key={field}
                checked={options[field]}
                disabled={disabled}
                label={t(`printers:files.${key}`)}
                onChange={(checked) => setOptions((prev) => ({ ...prev, [field]: checked }))}
              />
            ))}
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
            <Input
              label={t("printers:files.materialMappingLabel")}
              placeholder="0,1"
              value={mappingStr}
              onChange={(e) => setMappingStr(e.target.value)}
              disabled={disabled}
            />
            {isBambu && (
              <Input
                label={t("printers:files.dualMappingLabel")}
                placeholder='[{"ams_id":0,"slot_id":0}]'
                value={dualMappingJson}
                onChange={(e) => setDualMappingJson(e.target.value)}
                disabled={disabled}
              />
            )}
          </div>

          {inspected && (
            <div className="rounded-lg border border-subtle bg-layer-1 p-3 flex flex-wrap gap-4 items-start">
              {inspected.thumbnail_png_b64 && (
                <img
                  src={`data:image/png;base64,${inspected.thumbnail_png_b64}`}
                  alt="3MF preview"
                  className="h-24 w-24 rounded border border-subtle object-contain bg-surface-1"
                  onError={() => {
                    setInspected((prev) => (prev ? { ...prev, thumbnail_png_b64: undefined } : null));
                    onFeedback(t("printers:files.thumbnailError"));
                  }}
                />
              )}
              <div className="text-12 space-y-1 min-w-0">
                <div>
                  <span className="text-tertiary">{t("printers:files.md5Label")}: </span>
                  <code className="font-code text-primary">{inspected.md5_hex}</code>
                </div>
                <div>
                  <span className="text-tertiary">{t("printers:files.platesLabel")}: </span>
                  <span className="font-code text-primary">{inspected.plates.join(", ") || "-"}</span>
                </div>
                <div>
                  <span className="text-tertiary">{t("printers:files.objectsLabel")}: </span>
                  <span className="text-primary">
                    {inspected.object_ids.map((o) => `${o.id}:${o.name}`).join(", ") || "-"}
                  </span>
                </div>
              </div>
            </div>
          )}
        </div>
      )}

      {/* File List */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <FileBox className="h-4 w-4 text-accent-primary" />
            <h3 className="text-14 font-semibold text-primary">{t("printers:files.title")}</h3>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {isBambu && (
              <div role="group" aria-label={t("printers:files.title")} className="inline-flex rounded-lg border border-subtle bg-layer-1 p-0.5 text-12">
                {(
                  [
                    ["/", "dirRoot"],
                    ["/cache", "dirCache"],
                    ["/timelapse", "dirTimelapse"],
                  ] as const
                ).map(([d, key]) => (
                  <button
                    key={d}
                    type="button"
                    aria-pressed={dir === d}
                    onClick={() => setDir(d)}
                    className={cn(
                      "px-2.5 py-1 rounded transition-colors",
                      dir === d ? "bg-surface-1 text-primary font-medium shadow-sm" : "text-secondary hover:text-primary"
                    )}
                  >
                    {t(`printers:files.${key}`)}
                  </button>
                ))}
              </div>
            )}
            <Button size="sm" variant="ghost" disabled={!printer.node_connected} onClick={() => void filesQuery.refetch()}>
              <RefreshCw className={cn("h-3.5 w-3.5", filesQuery.isFetching && "animate-spin")} />
              {t("printers:files.refresh")}
            </Button>
          </div>
        </div>

        {filesQuery.isLoading ? (
          <div className="py-8 flex justify-center">
            <Spinner size="md" />
          </div>
        ) : files.length === 0 ? (
          <p className="text-12 text-tertiary">{t("printers:files.emptyFiles")}</p>
        ) : (
          <div className="divide-y divide-subtle border border-subtle rounded-lg overflow-hidden">
            {files.map((f) => (
              <div key={f.path || f.name} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-12 bg-surface-1 hover:bg-layer-1">
                <div className="min-w-0">
                  <div className="font-medium text-primary truncate">{f.name}</div>
                  <div className="text-11 font-code text-tertiary truncate">
                    {f.path}
                    {f.size_bytes ? ` · ${(f.size_bytes / 1024).toFixed(1)} KB` : ""}
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  {dir === "/timelapse" ? (
                    <Button size="sm" variant="secondary" onClick={() => void printersApi.downloadTimelapse(wsId, printer.id, f.name)}>
                      <Download className="h-3.5 w-3.5" />
                      {t("printers:files.downloadTimelapse")}
                    </Button>
                  ) : (
                    <>
                      <Button size="sm" variant="ghost" onClick={() => void handlePreview(f)}>
                        <Eye className="h-3.5 w-3.5" />
                        {t("printers:files.thumbnail")}
                      </Button>
                      {canManage && (
                        <Button size="sm" variant="primary" disabled={disabled} onClick={() => setPrintTarget(f)}>
                          <Play className="h-3.5 w-3.5" />
                          {t("printers:files.startPrint")}
                        </Button>
                      )}
                    </>
                  )}
                  {canManage && isBambu && (
                    <Button
                      size="sm"
                      variant="danger"
                      disabled={disabled}
                      onClick={() => {
                        setDeleteError("");
                        setDeleteTarget(f);
                      }}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Thumbnail Modal */}
      <Modal
        open={Boolean(thumbModal)}
        onClose={() => {
          if (thumbUrlRef.current) {
            URL.revokeObjectURL(thumbUrlRef.current);
            thumbUrlRef.current = null;
          }
          setThumbModal(null);
        }}
        title={thumbModal?.name || ""}
      >
        {thumbModal && (
          <img
            src={thumbModal.src}
            alt={thumbModal.name}
            className="w-full max-h-96 object-contain rounded-lg bg-layer-1"
            onError={() => {
              if (thumbUrlRef.current) {
                URL.revokeObjectURL(thumbUrlRef.current);
                thumbUrlRef.current = null;
              }
              setThumbModal(null);
              onFeedback(t("printers:files.thumbnailError"));
            }}
          />
        )}
      </Modal>

      {/* Start Print Modal */}
      <Modal
        open={Boolean(printTarget)}
        onClose={() => setPrintTarget(null)}
        title={t("printers:files.printModalTitle", { name: printTarget?.name ?? "" })}
        footer={
          <>
            <Button variant="ghost" onClick={() => setPrintTarget(null)}>
              {t("common:actions.cancel")}
            </Button>
            <Button variant="primary" loading={busy} onClick={() => void handleStartPrint()}>
              {t("printers:files.confirmStartPrint")}
            </Button>
          </>
        }
      >
        <div className="space-y-3 text-12">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            {(
              [
                ["bed_leveling", "bedLeveling"],
                ["flow_calibration", "flowCalibration"],
                ["vibration_calibration", "vibrationCalibration"],
                ["first_layer_inspection", "firstLayerInspection"],
                ["timelapse", "timelapse"],
                ["use_material_system", "useMaterialSystem"],
              ] as const
            ).map(([field, key]) => (
              <OptionSwitchRow
                key={field}
                checked={options[field]}
                label={t(`printers:files.${key}`)}
                onChange={(checked) => setOptions((prev) => ({ ...prev, [field]: checked }))}
              />
            ))}
          </div>
          <Input label={t("printers:files.materialMappingLabel")} value={mappingStr} onChange={(e) => setMappingStr(e.target.value)} />
        </div>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDeleteFile()}
        title={t("printers:files.deleteFile")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.file")}
        resourceName={deleteTarget?.name}
        description={t("printers:files.confirmDelete", { name: deleteTarget?.name ?? "" })}
        expectedValue={deleteTarget?.name}
        confirmText={t("printers:files.deleteFile")}
        loading={deleting}
        error={deleteError}
      />
    </div>
  );
}
