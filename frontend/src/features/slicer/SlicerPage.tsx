import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import { printersApi } from "../printers/api";
import type { Workspace } from "../../types/api";
import { Spinner } from "../../components/ui";
import { slicerApi } from "./api";
import { cloneProcess, useSlicerWorkbench } from "./store";
import { SlicerTopBar } from "./SlicerTopBar";
import { SlicerLeftPanel } from "./SlicerLeftPanel";
import { SlicerViewport3D, type SlicerViewportRef } from "./SlicerViewport3D";
import { SlicerPreviewOverlay } from "./SlicerPreviewOverlay";
import { SlicerPlateStrip } from "./SlicerPlateStrip";
import { SlicerSendModal } from "./SlicerSendModal";
import { SlicerWorkerModal } from "./SlicerWorkerModal";
import { packageBambu3mf, packageFlashForgeOutput } from "./engine/threemfPackager";
import type { ProcessProfile, SlicerPresetDTO } from "./engine/types";

export function SlicerPage() {
  const { t } = useTranslation("slicer");
  const { wsId = "" } = useParams<{ wsId: string }>();
  const [searchParams] = useSearchParams();
  const initialPrinterId = searchParams.get("printerId");
  const queryClient = useQueryClient();

  const viewportRef = useRef<SlicerViewportRef>(null);
  const [feedback, setFeedback] = useState("");
  const [sendOpen, setSendOpen] = useState(false);
  const [workersOpen, setWorkersOpen] = useState(false);

  const [previewLayer, setPreviewLayer] = useState(1);
  const [previewStepRatio, setPreviewStepRatio] = useState(1);
  const [isPlaying, setIsPlaying] = useState(false);
  const [syncingAms, setSyncingAms] = useState(false);

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${encodeURIComponent(wsId)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const role = workspaceQuery.data?.role;
  const isGuest = role === "guest";
  const canManage = role === "owner" || role === "admin";

  const printersQuery = useQuery({
    queryKey: ["printers", wsId],
    queryFn: () => printersApi.list(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const printers = printersQuery.data?.data ?? [];

  const presetsQuery = useQuery({
    queryKey: ["slicer-presets", wsId],
    queryFn: () => slicerApi.listPresets(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const customPresets = presetsQuery.data ?? [];

  const workersQuery = useQuery({
    queryKey: ["slicer-workers", wsId],
    queryFn: () => slicerApi.listWorkers(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const workers = workersQuery.data ?? [];

  const wb = useSlicerWorkbench({ wsId, printers, initialPrinterId, workers });

  // Reset preview sliders when a new slice result arrives
  useEffect(() => {
    if (wb.activeSlice) {
      setPreviewLayer(Math.max(1, wb.activeSlice.stats.layerCount));
      setPreviewStepRatio(1);
      setIsPlaying(false);
    }
  }, [wb.activeSlice]);

  // Playback animation loop for preview step slider
  useEffect(() => {
    if (!isPlaying || !wb.activeSlice) return;
    const maxL = Math.max(1, wb.activeSlice.stats.layerCount);
    const id = window.setInterval(() => {
      setPreviewStepRatio((r) => {
        if (r < 0.99) return Math.min(1, r + 0.08);
        setPreviewLayer((l) => {
          if (l >= maxL) {
            setIsPlaying(false);
            return maxL;
          }
          return l + 1;
        });
        return 0.05;
      });
    }, 60);
    return () => window.clearInterval(id);
  }, [isPlaying, wb.activeSlice]);

  // Keyboard shortcuts
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.tagName === "SELECT")) {
        return;
      }
      const k = e.key.toLowerCase();
      if ((e.metaKey || e.ctrlKey) && k === "z" && !e.shiftKey) {
        e.preventDefault();
        wb.undo();
      } else if ((e.metaKey || e.ctrlKey) && (k === "y" || (k === "z" && e.shiftKey))) {
        e.preventDefault();
        wb.redo();
      } else if (k === "m") wb.setTransformMode("translate");
      else if (k === "r") wb.setTransformMode("rotate");
      else if (k === "s" && !e.metaKey && !e.ctrlKey) wb.setTransformMode("scale");
      else if (k === "f") wb.setTransformMode("lay_on_face");
      else if (k === "a" && !e.metaKey && !e.ctrlKey) wb.arrangeActivePlate();
      else if ((k === "delete" || k === "backspace") && wb.selectedObjectId) wb.deleteObject(wb.selectedObjectId);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [wb]);

  const savePresetMutation = useMutation({
    mutationFn: (name: string) =>
      slicerApi.createPreset(wsId, {
        kind: "process",
        brand: wb.printerProfile.brand,
        name,
        base_id: wb.processProfile.id,
        settings: wb.processProfile as unknown as Record<string, unknown>,
      }),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: ["slicer-presets", wsId] });
      wb.setProcessProfile({ ...wb.processProfile, id: created.id, name: created.name });
      setFeedback(t("panel.presetSaved", { name: created.name }));
    },
    onError: (e: Error) => setFeedback(e.message),
  });

  const deletePresetMutation = useMutation({
    mutationFn: (presetId: string) => slicerApi.deletePreset(wsId, presetId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["slicer-presets", wsId] });
    },
    onError: (e: Error) => setFeedback(e.message),
  });

  const handleLoadPreset = (preset: SlicerPresetDTO) => {
    const s = preset.settings as Partial<ProcessProfile>;
    if (s.quality && s.strength && s.speed && s.support && s.others) {
      wb.setProcessProfile(
        cloneProcess({
          id: preset.id,
          name: preset.name,
          quality: s.quality,
          strength: s.strength,
          speed: s.speed,
          support: s.support,
          others: s.others,
        })
      );
    }
  };

  const handleSyncAms = async () => {
    if (!wb.selectedPrinterId) return;
    setSyncingAms(true);
    try {
      const res = await printersApi.status(wsId, wb.selectedPrinterId);
      const slots = (res.status?.material_system?.slots ?? []).filter((s) => s.has_filament);
      if (slots.length > 0) {
        wb.setFilaments(
          slots.map((slot, idx) => {
            const rawColor = (slot.color_rgba ?? "").replace(/^#/, "");
            const color = rawColor.length >= 6 ? `#${rawColor.slice(0, 6)}` : "#3b82f6";
            const nozzleTemp = slot.nozzle_temp_max ?? slot.nozzle_temp_min ?? 220;
            return {
              id: `ams_${slot.unit_id}_${slot.slot_id}`,
              name: slot.material || `Slot ${idx + 1}`,
              material: slot.material || "PLA",
              color,
              nozzleTemp,
              nozzleTempFirstLayer: nozzleTemp,
              bedTemp: 55,
              bedTempFirstLayer: 60,
              chamberTemp: 0,
              densityGcm3: 1.24,
              diameterMm: 1.75,
              flowRatio: 0.98,
              costPerKg: 20,
              fanMinPct: 80,
              fanMaxPct: 100,
              retractionMm: 0.8,
              retractionSpeedMmS: 35,
            };
          })
        );
        setFeedback(t("panel.amsSynced", { count: slots.length }));
      }
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    } finally {
      setSyncingAms(false);
    }
  };

  const handleImportFiles = async (files: File[]) => {
    const warnings = await wb.importFiles(files);
    if (warnings.length > 0) setFeedback(warnings.join(" · "));
  };

  const handleSlice = async () => {
    const thumb = await viewportRef.current?.capturePlateThumbnail();
    await wb.runSlice(thumb);
  };

  const handleExport = async () => {
    if (!wb.activeSlice) return;
    const thumb = await viewportRef.current?.capturePlateThumbnail();
    const thumbs = new Map<number, Uint8Array>();
    if (thumb) thumbs.set(wb.activePlateIndex, thumb);

    let data: Uint8Array;
    let ext = ".gcode.3mf";
    let mime = "application/vnd.ms-package.3dmanufacturing-3dmodel+xml";

    if (wb.activeSlice.rawArchive) {
      data = wb.activeSlice.rawArchive;
    } else if (wb.printerProfile.brand === "flashforge") {
      const out = packageFlashForgeOutput(wb.activeSlice, wb.printerProfile, wb.filaments, wb.processProfile, thumbs);
      data = out.data;
      ext = out.filenameExt;
      mime = out.mime;
    } else {
      data = packageBambu3mf([wb.activeSlice], wb.printerProfile, wb.filaments, wb.processProfile, thumbs);
    }

    const base = wb.activeSlice.objectsMeta[0]?.name || `plate_${wb.activePlateIndex + 1}`;
    const ab = data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer;
    const url = URL.createObjectURL(new Blob([ab], { type: mime }));
    const a = document.createElement("a");
    try {
      a.href = url;
      a.download = `${base.replace(/[^\w.-]+/g, "_")}${ext}`;
      document.body.appendChild(a);
      a.click();
    } finally {
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
    }
  };

  const objectCountByPlate = useMemo(() => {
    const counts: Record<number, number> = {};
    for (const o of wb.objects) counts[o.plateIndex] = (counts[o.plateIndex] ?? 0) + 1;
    return counts;
  }, [wb.objects]);

  if (workspaceQuery.isLoading) {
    return (
      <div className="p-12 flex justify-center">
        <Spinner size="lg" />
      </div>
    );
  }

  if (isGuest) {
    return (
      <div className="p-8 max-w-2xl mx-auto">
        <p className="text-14 text-danger-primary">{t("forbidden")}</p>
      </div>
    );
  }

  return (
    <div className="flex flex-col h-[calc(100vh-3rem)] min-h-[540px] bg-canvas overflow-hidden">
      <SlicerTopBar
        wsId={wsId}
        linkedPrinterId={wb.selectedPrinterId || undefined}
        mode={wb.mode}
        onModeChange={wb.setMode}
        transformMode={wb.transformMode}
        onTransformModeChange={wb.setTransformMode}
        hasSelection={Boolean(wb.selectedObject)}
        canUndo={wb.canUndo}
        canRedo={wb.canRedo}
        showOverhangs={wb.showOverhangs}
        onToggleOverhangs={() => wb.setShowOverhangs((v) => !v)}
        onImportFiles={(files) => void handleImportFiles(files)}
        onMirrorX={() => {
          if (wb.selectedObject) {
            const m = wb.selectedObject.mirror;
            wb.updateObject(wb.selectedObject.id, { mirror: [!m[0], m[1], m[2]] });
          }
        }}
        onClone={() => wb.selectedObject && wb.cloneObject(wb.selectedObject.id)}
        onDelete={() => wb.selectedObject && wb.deleteObject(wb.selectedObject.id)}
        onArrange={wb.arrangeActivePlate}
        onUndo={wb.undo}
        onRedo={wb.redo}
        workers={workers}
        activeEngineId={wb.activeEngineId}
        onEngineChange={wb.setActiveEngineId}
        onManageWorkers={() => setWorkersOpen(true)}
        isSlicing={wb.isSlicing}
        hasSlice={Boolean(wb.activeSlice)}
        hasObjects={wb.plateObjects.length > 0}
        onSlice={() => void handleSlice()}
        onCancelSlice={wb.cancelSlice}
        onExport={() => void handleExport()}
        onSendToPrinter={() => setSendOpen(true)}
      />

      <div className="flex flex-1 min-h-0 overflow-hidden">
        <SlicerLeftPanel
          canManage={canManage}
          printers={printers}
          selectedPrinterId={wb.selectedPrinterId}
          onSelectWorkspacePrinter={wb.setSelectedPrinterId}
          printerProfile={wb.printerProfile}
          onChangePrinterProfile={(pr) => {
            wb.setPrinterProfile(pr);
            wb.invalidatePlateSlice(wb.activePlateIndex);
          }}
          bedPlateType={wb.bedPlateType}
          onChangeBedPlateType={wb.setBedPlateType}
          filaments={wb.filaments}
          onChangeFilaments={(next) => {
            wb.setFilaments(next);
            wb.invalidatePlateSlice(wb.activePlateIndex);
          }}
          onSyncAms={() => void handleSyncAms()}
          syncingAms={syncingAms}
          processProfile={wb.processProfile}
          onChangeProcessProfile={(next) => {
            wb.setProcessProfile(next);
            wb.invalidatePlateSlice(wb.activePlateIndex);
          }}
          customPresets={customPresets}
          onSavePreset={(name) => savePresetMutation.mutate(name)}
          onDeletePreset={(id) => deletePresetMutation.mutate(id)}
          onLoadPreset={handleLoadPreset}
          plateObjects={wb.plateObjects}
          selectedObjectId={wb.selectedObjectId}
          onSelectObject={wb.setSelectedObjectId}
          onUpdateObject={(id, patch) => wb.updateObject(id, patch)}
          onCloneObject={wb.cloneObject}
          onDeleteObject={wb.deleteObject}
        />

        <div className="relative flex-1 flex flex-col min-w-0 min-h-0">
          <SlicerViewport3D
            ref={viewportRef}
            mode={wb.mode}
            transformMode={wb.transformMode}
            printer={wb.printerProfile}
            bedPlateType={wb.bedPlateType}
            objects={wb.plateObjects}
            selectedObjectId={wb.selectedObjectId}
            filaments={wb.filaments}
            activeSlice={wb.activeSlice}
            previewLayer={previewLayer}
            previewStepRatio={previewStepRatio}
            previewColorMode={wb.previewColorMode}
            showTravel={wb.showTravel}
            showOverhangs={wb.showOverhangs}
            onSelectObject={wb.setSelectedObjectId}
            onTransformCommit={(id, patch) => wb.updateObject(id, patch)}
            onDropFiles={(files) => void handleImportFiles(files)}
          />

          {wb.mode === "preview" && wb.activeSlice && (
            <SlicerPreviewOverlay
              slice={wb.activeSlice}
              previewLayer={previewLayer}
              previewStepRatio={previewStepRatio}
              colorMode={wb.previewColorMode}
              showTravel={wb.showTravel}
              isPlaying={isPlaying}
              onLayerChange={setPreviewLayer}
              onStepChange={setPreviewStepRatio}
              onColorModeChange={wb.setPreviewColorMode}
              onToggleTravel={() => wb.setShowTravel((v) => !v)}
              onTogglePlay={() => setIsPlaying((v) => !v)}
            />
          )}

          {/* Bottom-center plate switcher */}
          <div className="pointer-events-none absolute bottom-3 left-1/2 -translate-x-1/2 z-10">
            <SlicerPlateStrip
              plates={wb.plates}
              activePlateIndex={wb.activePlateIndex}
              objectCountByPlate={objectCountByPlate}
              onSelectPlate={(idx) => {
                wb.setActivePlateIndex(idx);
                wb.setSelectedObjectId(null);
              }}
              onAddPlate={wb.addPlate}
              onRemovePlate={wb.removePlate}
            />
          </div>

          {/* Slicing progress overlay */}
          {wb.isSlicing && wb.sliceProgress && (
            <div className="absolute left-1/2 top-4 -translate-x-1/2 z-20 rounded-full border border-subtle bg-surface-1/95 px-4 py-1.5 shadow-overlay-200 flex items-center gap-2 text-12 text-primary">
              <Spinner size="sm" />
              <span>
                {t(`progress.${wb.sliceProgress.stage}` as "progress.layers")}{" "}
                {wb.sliceProgress.current}/{wb.sliceProgress.total}
              </span>
            </div>
          )}

          {/* Error / feedback banner */}
          {(wb.sliceError || feedback) && (
            <div className="absolute left-3 top-3 z-20 max-w-md rounded-md border border-subtle bg-surface-1/95 px-3 py-1.5 text-12 text-secondary shadow-overlay-200 flex items-center gap-2">
              <span className={wb.sliceError ? "text-danger-primary" : "text-primary"}>
                {wb.sliceError || feedback}
              </span>
              <button
                type="button"
                onClick={() => {
                  wb.setSliceError("");
                  setFeedback("");
                }}
                className="text-tertiary hover:text-primary"
              >
                ×
              </button>
            </div>
          )}
        </div>
      </div>

      {/* Bottom status bar */}
      <div className="flex items-center justify-between border-t border-subtle bg-surface-1 px-3 py-1 text-11 text-tertiary shrink-0">
        <span className="font-code">
          {wb.printerProfile.name} · {wb.printerProfile.bedWidth}×{wb.printerProfile.bedDepth}×{wb.printerProfile.bedHeight} mm
        </span>
        <span className="font-code">
          {wb.selectedObject
            ? `${wb.selectedObject.name} · ${(wb.selectedObject.bbox.size[0] * wb.selectedObject.scale[0]).toFixed(1)}×${(wb.selectedObject.bbox.size[1] * wb.selectedObject.scale[1]).toFixed(1)}×${(wb.selectedObject.bbox.size[2] * wb.selectedObject.scale[2]).toFixed(1)} mm · ${wb.selectedObject.triangleCount} tris`
            : `${wb.plateObjects.length} ${t("objects.count")}`}
        </span>
      </div>

      {sendOpen && wb.activeSlice && (
        <SlicerSendModal
          open={sendOpen}
          onClose={() => setSendOpen(false)}
          wsId={wsId}
          printers={printers}
          defaultPrinterId={wb.selectedPrinterId}
          plate={wb.activeSlice}
          printerProfile={wb.printerProfile}
          filaments={wb.filaments}
          processProfile={wb.processProfile}
          captureThumbnail={() => viewportRef.current?.capturePlateThumbnail() ?? Promise.resolve(undefined)}
          onSent={(msg) => setFeedback(msg)}
        />
      )}

      <SlicerWorkerModal
        open={workersOpen}
        onClose={() => setWorkersOpen(false)}
        wsId={wsId}
        canManage={canManage}
        workers={workers}
        directTokens={wb.directWorkerTokens}
        onSetDirectToken={(workerId, tok) =>
          wb.setDirectWorkerTokens((prev) => {
            const next = new Map(prev);
            next.set(workerId, tok);
            return next;
          })
        }
      />
    </div>
  );
}
