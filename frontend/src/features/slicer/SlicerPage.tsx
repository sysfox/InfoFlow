import { useEffect, useMemo, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import { printersApi } from "../printers/api";
import type { Workspace } from "../../types/api";
import { PageSkeleton, Spinner } from "../../components/ui";
import { slicerApi } from "./api";
import { cloneProcess, useSlicerWorkbench } from "./store";
import { SlicerTopBar } from "./SlicerTopBar";
import { SlicerLeftPanel } from "./SlicerLeftPanel";
import { SlicerViewport3D, type CameraViewPreset, type SlicerViewportRef } from "./SlicerViewport3D";
import { SlicerTransformHud } from "./SlicerTransformHud";
import { SlicerContextMenu } from "./SlicerContextMenu";
import { SlicerPreviewOverlay } from "./SlicerPreviewOverlay";
import { SlicerPlateStrip } from "./SlicerPlateStrip";
import { SlicerSendModal } from "./SlicerSendModal";
import { SlicerWorkerModal } from "./SlicerWorkerModal";
import { packagePlateInWorker } from "./engine/workerProvider";
import { computeWorldBounds } from "./engine/transformMath";
import { matchFilamentProfile } from "./engine/profiles";
import type { FilamentProfile, ProcessProfile, SceneObject, SlicerPresetDTO, SlicerWorkerDTO, ComputeSlicerNodeDTO } from "./engine/types";
import type { ManagedPrinter } from "../printers/types";

const EMPTY_PRINTERS: ManagedPrinter[] = [];
const EMPTY_PRESETS: SlicerPresetDTO[] = [];
const EMPTY_WORKERS: SlicerWorkerDTO[] = [];
const EMPTY_COMPUTE_NODES: ComputeSlicerNodeDTO[] = [];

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
  const [mobilePanelOpen, setMobilePanelOpen] = useState(false);

  const [previewLayer, setPreviewLayer] = useState(1);
  const [previewStepRatio, setPreviewStepRatio] = useState(1);
  const [isPlaying, setIsPlaying] = useState(false);
  const [syncingAms, setSyncingAms] = useState(false);
  const [uniformScale, setUniformScale] = useState(true);
  const [liveTransform, setLiveTransform] = useState<{ id: string; patch: Partial<SceneObject> } | null>(null);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number; objectId: string | null } | null>(null);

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
  const printers = printersQuery.data?.data ?? EMPTY_PRINTERS;

  const presetsQuery = useQuery({
    queryKey: ["slicer-presets", wsId],
    queryFn: () => slicerApi.listPresets(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const customPresets = presetsQuery.data ?? EMPTY_PRESETS;

  const workersQuery = useQuery({
    queryKey: ["slicer-workers", wsId],
    queryFn: () => slicerApi.listWorkers(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const workers = workersQuery.data ?? EMPTY_WORKERS;

  const computeNodesQuery = useQuery({
    queryKey: ["slicer-compute-nodes", wsId],
    queryFn: () => slicerApi.listComputeNodes(wsId),
    enabled: Boolean(wsId) && !isGuest,
  });
  const computeNodes = Array.isArray(computeNodesQuery.data) ? computeNodesQuery.data : EMPTY_COMPUTE_NODES;

  const wb = useSlicerWorkbench({ wsId, printers, initialPrinterId, workers, computeNodes });
  const wbRef = useRef(wb);
  wbRef.current = wb;
  const contextMenuRef = useRef(contextMenu);
  contextMenuRef.current = contextMenu;
  const mobilePanelOpenRef = useRef(mobilePanelOpen);
  mobilePanelOpenRef.current = mobilePanelOpen;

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
      const curWb = wbRef.current;
      const k = e.key.toLowerCase();
      if (e.key === "Escape") {
        if (contextMenuRef.current) {
          setContextMenu(null);
        } else if (mobilePanelOpenRef.current) {
          setMobilePanelOpen(false);
        } else if (curWb.transformMode === "lay_on_face") {
          curWb.setTransformMode("translate");
        } else if (curWb.selectedObjectId) {
          curWb.setSelectedObjectId(null);
        }
        return;
      }
      if ((e.metaKey || e.ctrlKey) && k === "z" && !e.shiftKey) {
        e.preventDefault();
        curWb.undo();
      } else if ((e.metaKey || e.ctrlKey) && (k === "y" || (k === "z" && e.shiftKey))) {
        e.preventDefault();
        curWb.redo();
      } else if ((e.metaKey || e.ctrlKey) && k === "d" && curWb.selectedObjectId) {
        e.preventDefault();
        curWb.cloneObject(curWb.selectedObjectId);
      } else if (k === "m") curWb.setTransformMode("translate");
      else if (k === "r") curWb.setTransformMode("rotate");
      else if (k === "s" && !e.metaKey && !e.ctrlKey) curWb.setTransformMode("scale");
      else if (k === "f") curWb.setTransformMode("lay_on_face");
      else if (k === "a" && !e.metaKey && !e.ctrlKey) curWb.arrangeActivePlate();
      else if (k === " " || (k === "c" && !e.metaKey && !e.ctrlKey)) {
        e.preventDefault();
        viewportRef.current?.resetCamera("fit");
      } else if (k === "0") viewportRef.current?.resetCamera("iso");
      else if (k === "1") viewportRef.current?.resetCamera("top");
      else if (k === "2") viewportRef.current?.resetCamera("front");
      else if (k === "3") viewportRef.current?.resetCamera("right");
      else if (k === "4") viewportRef.current?.resetCamera("left");
      else if (k === "5") viewportRef.current?.resetCamera("back");
      else if (k === "6") viewportRef.current?.resetCamera("bottom");
      else if (
        curWb.mode === "prepare" &&
        curWb.selectedObject &&
        (e.key === "ArrowUp" || e.key === "ArrowDown" || e.key === "ArrowLeft" || e.key === "ArrowRight")
      ) {
        e.preventDefault();
        const step = e.shiftKey ? 10 : e.altKey ? 0.1 : 1;
        const dx = e.key === "ArrowLeft" ? -step : e.key === "ArrowRight" ? step : 0;
        const dy = e.key === "ArrowUp" ? step : e.key === "ArrowDown" ? -step : 0;
        const cur = curWb.selectedObject.position;
        curWb.updateObject(curWb.selectedObject.id, {
          position: [Number((cur[0] + dx).toFixed(2)), Number((cur[1] + dy).toFixed(2)), cur[2]],
        });
      } else if (curWb.mode === "preview" && curWb.activeSlice && (e.key === "[" || e.key === "]")) {
        e.preventDefault();
        const maxL = Math.max(1, curWb.activeSlice.stats.layerCount);
        setPreviewLayer((l) => Math.max(1, Math.min(maxL, l + (e.key === "]" ? 1 : -1))));
      } else if ((k === "delete" || k === "backspace") && curWb.selectedObjectId) curWb.deleteObject(curWb.selectedObjectId);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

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

  const saveFilamentPresetMutation = useMutation({
    mutationFn: ({ fil, name }: { fil: FilamentProfile; name: string }) =>
      slicerApi.createPreset(wsId, {
        kind: "filament",
        brand: wb.printerProfile.brand,
        name,
        base_id: fil.profileId || fil.material,
        settings: fil as unknown as Record<string, unknown>,
      }),
    onSuccess: (created, vars) => {
      void queryClient.invalidateQueries({ queryKey: ["slicer-presets", wsId] });
      wb.setFilaments(
        wb.filaments.map((f) =>
          f.id === vars.fil.id ? { ...f, profileId: `preset:${created.id}`, name: created.name } : f
        )
      );
      setFeedback(t("filamentParams.presetSaved", { name: created.name }));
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
          slots.map((slot) => {
            const rawColor = (slot.color_rgba ?? "").replace(/^#/, "");
            const color = rawColor.length >= 6 ? `#${rawColor.slice(0, 6)}` : "#3b82f6";
            const matched = matchFilamentProfile(slot.material);
            const rawNozzle = slot.nozzle_temp_max ?? slot.nozzle_temp_min;
            const nozzleTemp =
              typeof rawNozzle === "number" && Number.isFinite(rawNozzle) && rawNozzle > 0
                ? rawNozzle
                : matched.nozzleTemp;
            const nozzleTempFirstLayer =
              typeof rawNozzle === "number" && Number.isFinite(rawNozzle) && rawNozzle > 0
                ? rawNozzle
                : matched.nozzleTempFirstLayer;
            return {
              ...matched,
              id: `ams_${slot.unit_id}_${slot.slot_id}`,
              profileId: matched.id,
              name: slot.material || matched.name,
              material: slot.material || matched.material,
              color,
              nozzleTemp,
              nozzleTempFirstLayer,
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
    const thumb = await viewportRef.current?.capturePlateThumbnail(wb.printerProfile.thumbnailSpec?.[0]);
    await wb.runSlice(thumb);
  };

  const handleExport = async () => {
    if (!wb.activeSlice) return;
    try {
      const thumb = await viewportRef.current?.capturePlateThumbnail(wb.printerProfile.thumbnailSpec?.[0]);
      const packed = await packagePlateInWorker({
        plate: wb.activeSlice,
        printer: wb.printerProfile,
        filaments: wb.filaments,
        process: wb.processProfile,
        thumbnailPng: thumb,
      });

      const base = wb.activeSlice.objectsMeta[0]?.name || `plate_${wb.activePlateIndex + 1}`;
      const ab = packed.data.buffer.slice(packed.data.byteOffset, packed.data.byteOffset + packed.data.byteLength) as ArrayBuffer;
      const url = URL.createObjectURL(new Blob([ab], { type: packed.mime }));
      const a = document.createElement("a");
      try {
        a.href = url;
        a.download = `${base.replace(/[^\w.-]+/g, "_")}${packed.ext}`;
        document.body.appendChild(a);
        a.click();
      } finally {
        a.remove();
        window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
      }
    } catch (e) {
      setFeedback(e instanceof Error ? e.message : String(e));
    }
  };

  const objectCountByPlate = useMemo(() => {
    const counts: Record<number, number> = {};
    for (const o of wb.objects) counts[o.plateIndex] = (counts[o.plateIndex] ?? 0) + 1;
    return counts;
  }, [wb.objects]);

  if (workspaceQuery.isLoading) {
    return <PageSkeleton variant="split" />;
  }

  if (isGuest) {
    return (
      <div className="p-8 max-w-2xl mx-auto">
        <p className="text-14 text-danger-primary">{t("forbidden")}</p>
      </div>
    );
  }

  return (
    <div className="flex flex-col h-[calc(100dvh-3rem)] min-h-0 bg-canvas overflow-hidden">
      <SlicerTopBar
        wsId={wsId}
        linkedPrinterId={wb.selectedPrinterId || undefined}
        mobilePanelOpen={mobilePanelOpen}
        onToggleMobilePanel={() => setMobilePanelOpen((o) => !o)}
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
        computeNodes={computeNodes}
        activeEngineId={wb.activeEngineId}
        onEngineChange={wb.setActiveEngineId}
        onManageWorkers={() => setWorkersOpen(true)}
        isSlicing={wb.isSlicing}
        isImporting={Boolean(wb.importProgress)}
        hasSlice={Boolean(wb.activeSlice)}
        hasObjects={wb.plateObjects.length > 0}
        onSlice={() => void handleSlice()}
        onCancelSlice={wb.cancelSlice}
        onExport={() => void handleExport()}
        onSendToPrinter={() => setSendOpen(true)}
      />

      <div className="flex flex-1 min-h-0 overflow-hidden">
        <SlicerLeftPanel
          mobileOpen={mobilePanelOpen}
          onCloseMobile={() => setMobilePanelOpen(false)}
          canManage={canManage}
          printers={printers}
          selectedPrinterId={wb.selectedPrinterId}
          onSelectWorkspacePrinter={wb.setSelectedPrinterId}
          printerProfile={wb.printerProfile}
          onChangePrinterProfile={(pr) => {
            wb.setPrinterProfile(pr);
          }}
          bedPlateType={wb.bedPlateType}
          onChangeBedPlateType={wb.setBedPlateType}
          filaments={wb.filaments}
          onChangeFilaments={(next) => {
            wb.setFilaments(next);
          }}
          onSyncAms={() => void handleSyncAms()}
          syncingAms={syncingAms}
          processProfile={wb.processProfile}
          onChangeProcessProfile={(next) => {
            wb.setProcessProfile(next);
          }}
          customPresets={customPresets}
          onSavePreset={(name) => savePresetMutation.mutate(name)}
          onSaveFilamentPreset={(fil, name) => saveFilamentPresetMutation.mutate({ fil, name })}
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
          <div className="relative flex-1 flex flex-col min-w-0 min-h-0">
          <SlicerViewport3D
            ref={viewportRef}
            mode={wb.mode}
            transformMode={wb.transformMode}
            uniformScale={uniformScale}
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
            onExitLayOnFace={() => wb.setTransformMode("translate")}
            onDropFiles={(files) => void handleImportFiles(files)}
            onContextMenu={(info) => setContextMenu(info)}
            onLiveTransform={(id, patch) => {
              if (!patch) setLiveTransform(null);
              else setLiveTransform({ id, patch });
            }}
          />

          {wb.mode === "prepare" && wb.selectedObject && (
            <SlicerTransformHud
              object={wb.selectedObject}
              livePatch={liveTransform?.id === wb.selectedObject.id ? liveTransform.patch : null}
              transformMode={wb.transformMode}
              uniformScale={uniformScale}
              onToggleUniformScale={() => setUniformScale((v) => !v)}
              onUpdateObject={(id, patch) => wb.updateObject(id, patch)}
              onCenter={() => wb.selectedObject && wb.centerObject(wb.selectedObject.id)}
              onDropToBed={() => wb.selectedObject && wb.dropObjectToBed(wb.selectedObject.id)}
              onAutoOrient={() => wb.selectedObject && wb.autoOrientObject(wb.selectedObject.id)}
              onResetTransform={() => wb.selectedObject && wb.resetObjectTransform(wb.selectedObject.id)}
            />
          )}

          {contextMenu && (() => {
            const ctxObj = contextMenu.objectId
              ? wb.plateObjects.find((o) => o.id === contextMenu.objectId) ?? null
              : null;
            return (
              <SlicerContextMenu
                x={contextMenu.x}
                y={contextMenu.y}
                object={ctxObj}
                filaments={wb.filaments}
                onClose={() => setContextMenu(null)}
                onCenter={() => ctxObj && wb.centerObject(ctxObj.id)}
                onDropToBed={() => ctxObj && wb.dropObjectToBed(ctxObj.id)}
                onLayOnFace={() => {
                  if (ctxObj) wb.setSelectedObjectId(ctxObj.id);
                  wb.setTransformMode("lay_on_face");
                }}
                onAutoOrient={() => ctxObj && wb.autoOrientObject(ctxObj.id)}
                onRotate90={(axisIdx) => {
                  if (!ctxObj) return;
                  const nextRot: [number, number, number] = [...ctxObj.rotation] as [number, number, number];
                  nextRot[axisIdx] = Number((nextRot[axisIdx] + Math.PI / 2).toFixed(4));
                  wb.updateObject(ctxObj.id, { rotation: nextRot });
                }}
                onMirror={(axisIdx) => {
                  if (!ctxObj) return;
                  const nextMirror: [boolean, boolean, boolean] = [...ctxObj.mirror] as [boolean, boolean, boolean];
                  nextMirror[axisIdx] = !nextMirror[axisIdx];
                  wb.updateObject(ctxObj.id, { mirror: nextMirror });
                }}
                onSetFilament={(slotIdx) => ctxObj && wb.updateObject(ctxObj.id, { filamentSlot: slotIdx })}
                onClone={() => ctxObj && wb.cloneObject(ctxObj.id)}
                onResetTransform={() => ctxObj && wb.resetObjectTransform(ctxObj.id)}
                onDelete={() => ctxObj && wb.deleteObject(ctxObj.id)}
                onArrange={wb.arrangeActivePlate}
                onFitView={() => viewportRef.current?.resetCamera("fit")}
                onResetView={() => viewportRef.current?.resetCamera("iso")}
                onAddPlate={wb.addPlate}
              />
            );
          })()}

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
          </div>

          {/* Mobile docked bar / Desktop floating bottom-left camera pill & bottom-center plate strip */}
          <div className="flex sm:contents items-center justify-between gap-2 border-t border-subtle bg-surface-1/95 px-2 py-1.5 shrink-0">
            <div
              className="if-scroll-fade-x pointer-events-auto sm:absolute sm:bottom-3 sm:left-3 z-10 inline-flex min-w-0 sm:max-w-[calc(100%-1rem)] overflow-x-auto scrollbar-none items-center gap-0.5 rounded-full border border-subtle sm:border-white/15 bg-layer-1 sm:bg-surface-1/90 px-1 py-0.5 sm:px-1.5 sm:py-1 sm:shadow-overlay-200 backdrop-blur-sm text-11"
              data-testid="slicer-camera-pill"
            >
              {(
                [
                  ["iso", "0"],
                  ["top", "1"],
                  ["front", "2"],
                  ["right", "3"],
                  ["fit", "Space"],
                ] as Array<[CameraViewPreset, string]>
              ).map(([view, shortcut]) => (
                <button
                  key={view}
                  type="button"
                  title={`${t(`camera.${view}` as "camera.iso")} (${shortcut})`}
                  onClick={() => viewportRef.current?.resetCamera(view)}
                  className="shrink-0 h-7 sm:h-auto rounded-full px-2 py-0.5 text-secondary hover:bg-layer-transparent-hover hover:text-primary transition-colors"
                >
                  {t(`camera.${view}` as "camera.iso")}
                </button>
              ))}
            </div>

            <div className="pointer-events-none shrink-0 sm:absolute sm:bottom-3 sm:left-1/2 sm:-translate-x-1/2 z-10 max-w-[calc(100%-1rem)]">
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
          </div>

          {/* STEP import progress overlay */}
          {wb.importProgress && (
            <div
              className="absolute left-1/2 top-4 -translate-x-1/2 z-20 w-80 max-w-[calc(100%-2rem)] rounded-lg border border-subtle bg-surface-1/95 px-3.5 py-2.5 shadow-overlay-200 flex flex-col gap-1.5 text-12 text-primary backdrop-blur-sm"
              data-testid="step-import-progress"
              role="status"
              aria-live="polite"
            >
              <div className="flex items-center gap-2 min-w-0">
                <Spinner size="sm" />
                <span id="step-import-label" className="truncate font-medium text-primary flex-1">
                  {t(`importProgress.${wb.importProgress.stage}` as "importProgress.reading")} ·{" "}
                  {wb.importProgress.filename}
                  {wb.importProgress.fileCount > 1
                    ? ` (${wb.importProgress.fileIndex}/${wb.importProgress.fileCount})`
                    : ""}
                </span>
                <span className="font-code tabular-nums text-11 text-secondary shrink-0">
                  {Math.round(wb.importProgress.percent)}%
                </span>
              </div>
              <progress
                className="if-progress"
                value={Math.round(wb.importProgress.percent)}
                max={100}
                aria-labelledby="step-import-label"
              />
            </div>
          )}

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
            <div
              className={`absolute left-1/2 -translate-x-1/2 z-20 max-w-md rounded-md border border-subtle bg-surface-1/95 px-3 py-1.5 text-12 text-secondary shadow-overlay-200 flex items-center gap-2 ${
                wb.mode === "prepare" && wb.transformMode === "lay_on_face" ? "top-12" : "top-3"
              }`}
            >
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
      <div className="flex items-center justify-between gap-2 border-t border-subtle bg-surface-1 px-3 py-1 text-11 text-tertiary shrink-0">
        <span className="font-code truncate">
          {wb.printerProfile.name} · {wb.printerProfile.bedWidth}×{wb.printerProfile.bedDepth}×{wb.printerProfile.bedHeight} mm
        </span>
        <span className="font-code truncate shrink-0">
          {wb.selectedObject
            ? `${wb.selectedObject.name} · ${computeWorldBounds(wb.selectedObject).size.map((v) => v.toFixed(1)).join("×")} mm`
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
          bedPlateType={wb.bedPlateType}
          captureThumbnail={() =>
            viewportRef.current?.capturePlateThumbnail(wb.printerProfile.thumbnailSpec?.[0]) ??
            Promise.resolve(undefined)
          }
          onSent={(msg) => setFeedback(msg)}
        />
      )}

      <SlicerWorkerModal
        open={workersOpen}
        onClose={() => setWorkersOpen(false)}
        wsId={wsId}
        canManage={canManage}
        workers={workers}
        computeNodes={computeNodes}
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
