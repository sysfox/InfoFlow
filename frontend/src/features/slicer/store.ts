import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { autoArrangePlate } from "./engine/arrange";
import { parseMeshFile, serializeSceneObjectsToBinaryStl } from "./engine/meshLoader";
import { disposeStepImportWorker, importStepFileInWorker } from "./engine/stepImportProvider";
import { computeAutoOrientFlatRotation, computeWorldBounds } from "./engine/transformMath";
import {
  BUILTIN_FILAMENT_PROFILES,
  BUILTIN_PRINTER_PROFILES,
  BUILTIN_PROCESS_PROFILES,
  DEFAULT_SLOT_COLORS,
  matchPrinterProfile,
} from "./engine/profiles";
import type {
  BedPlateType,
  ComputeSlicerNodeDTO,
  FilamentProfile,
  PlateSliceOutput,
  PreviewColorMode,
  PrinterProfile,
  ProcessProfile,
  SceneObject,
  SliceProgress,
  SlicerWorkerDTO,
  StepImportProgress,
  TransformMode,
} from "./engine/types";
import {
  cancelBrowserSlice,
  sliceWithBrowserEngine,
  sliceWithComputeNode,
  sliceWithExternalWorker,
} from "./engine/workerProvider";
import { slicerApi } from "./api";
import type { ManagedPrinter } from "../printers/types";

export interface PlateInfo {
  index: number;
  name: string;
}

interface HistorySnapshot {
  objects: SceneObject[];
  plates: PlateInfo[];
  activePlateIndex: number;
}

const MAX_HISTORY = 15;
let objIdSeq = 1;

function nextId(): string {
  return `obj_${Date.now().toString(36)}_${objIdSeq++}`;
}

function isIdentityTransform(obj: SceneObject): boolean {
  const near = (a: number, b: number) => Math.abs(a - b) < 1e-6;
  return (
    near(obj.position[0], 0) &&
    near(obj.position[1], 0) &&
    near(obj.position[2], 0) &&
    near(obj.rotation[0], 0) &&
    near(obj.rotation[1], 0) &&
    near(obj.rotation[2], 0) &&
    near(obj.scale[0], 1) &&
    near(obj.scale[1], 1) &&
    near(obj.scale[2], 1) &&
    !obj.mirror[0] &&
    !obj.mirror[1] &&
    !obj.mirror[2]
  );
}

function prepareOrcaSliceFile(
  visible: SceneObject[],
  rawFilesByObjId: Map<string, File>,
  printer: PrinterProfile
): { file: File; arrange: boolean } {
  if (visible.length === 1) {
    const obj = visible[0];
    const raw = rawFilesByObjId.get(obj.id);
    if (raw) {
      const lower = raw.name.toLowerCase();
      const isMesh = lower.endsWith(".stl") || lower.endsWith(".obj") || lower.endsWith(".3mf");
      if (isMesh && isIdentityTransform(obj)) {
        return { file: raw, arrange: !lower.endsWith(".3mf") };
      }
    }
  }
  const stem = visible[0].sourceFilename || visible[0].name || "plate";
  return {
    file: serializeSceneObjectsToBinaryStl(
      visible,
      stem,
      printer.origin === "center"
        ? undefined
        : {
            width: printer.bedWidth,
            depth: printer.bedDepth,
          }
    ),
    arrange: false,
  };
}

export function cloneProcess(p: ProcessProfile): ProcessProfile {
  return {
    ...p,
    quality: { ...p.quality },
    strength: { ...p.strength },
    speed: { ...p.speed },
    support: { ...p.support },
    others: { ...p.others },
  };
}

export function useSlicerWorkbench(opts: {
  wsId: string;
  printers: ManagedPrinter[];
  initialPrinterId?: string | null;
  workers: SlicerWorkerDTO[];
  computeNodes: ComputeSlicerNodeDTO[];
}) {
  const { wsId, printers, initialPrinterId, workers, computeNodes } = opts;

  const [mode, setMode] = useState<"prepare" | "preview">("prepare");
  const [transformMode, setTransformMode] = useState<TransformMode>("translate");
  const [selectedPrinterId, setSelectedPrinterId] = useState<string>(initialPrinterId ?? "");
  const [printerProfileState, setPrinterProfileState] = useState<PrinterProfile>(() =>
    BUILTIN_PRINTER_PROFILES.find((p) => p.modelId === "P1S") ?? BUILTIN_PRINTER_PROFILES[0]
  );
  const [bedPlateTypeState, setBedPlateTypeState] = useState<BedPlateType>("textured_pei");

  const [filamentsState, setFilamentsState] = useState<FilamentProfile[]>(() => [
    {
      ...BUILTIN_FILAMENT_PROFILES[0],
      id: "slot_0",
      profileId: BUILTIN_FILAMENT_PROFILES[0].id,
      color: DEFAULT_SLOT_COLORS[0],
    },
    {
      ...BUILTIN_FILAMENT_PROFILES[0],
      id: "slot_1",
      profileId: BUILTIN_FILAMENT_PROFILES[0].id,
      name: "PLA White",
      color: DEFAULT_SLOT_COLORS[1],
    },
  ]);

  const [processProfileState, setProcessProfileState] = useState<ProcessProfile>(() =>
    cloneProcess(BUILTIN_PROCESS_PROFILES[3])
  );

  const printerProfile = printerProfileState;
  const bedPlateType = bedPlateTypeState;
  const filaments = filamentsState;
  const processProfile = processProfileState;

  const [plates, setPlates] = useState<PlateInfo[]>([{ index: 0, name: "Plate 1" }]);
  const [activePlateIndex, setActivePlateIndex] = useState<number>(0);
  const [objects, setObjects] = useState<SceneObject[]>([]);
  const [selectedObjectId, setSelectedObjectId] = useState<string | null>(null);
  const [rawFilesByObjId, setRawFilesByObjId] = useState<Map<string, File>>(() => new Map());

  const [past, setPast] = useState<HistorySnapshot[]>([]);
  const [future, setFuture] = useState<HistorySnapshot[]>([]);

  const [activeEngineId, setActiveEngineId] = useState<string>("browser");
  const [directWorkerTokens, setDirectWorkerTokens] = useState<Map<string, string>>(() => new Map());

  const [isSlicing, setIsSlicing] = useState(false);
  const [sliceProgress, setSliceProgress] = useState<SliceProgress | null>(null);
  const [importProgress, setImportProgress] = useState<StepImportProgress | null>(null);
  const [sliceResults, setSliceResults] = useState<Map<number, PlateSliceOutput>>(() => new Map());
  const [sliceError, setSliceError] = useState<string>("");

  const [previewColorMode, setPreviewColorMode] = useState<PreviewColorMode>("line_type");
  const [showTravel, setShowTravel] = useState(false);
  const [showOverhangs, setShowOverhangs] = useState(false);

  useEffect(() => {
    return () => {
      cancelBrowserSlice();
      disposeStepImportWorker();
    };
  }, []);

  useEffect(() => {
    setRawFilesByObjId((prev) => {
      if (prev.size === 0) return prev;
      const keep = new Set<string>();
      for (const o of objects) keep.add(o.id);
      for (const snap of past) {
        for (const o of snap.objects) keep.add(o.id);
      }
      for (const snap of future) {
        for (const o of snap.objects) keep.add(o.id);
      }
      let pruned = false;
      const next = new Map(prev);
      for (const id of prev.keys()) {
        if (!keep.has(id)) {
          next.delete(id);
          pruned = true;
        }
      }
      return pruned ? next : prev;
    });
  }, [objects, past, future]);

  const initAppliedRef = useRef(false);
  useEffect(() => {
    if (initAppliedRef.current || !initialPrinterId || printers.length === 0) return;
    const found = printers.find((p) => p.id === initialPrinterId);
    if (found) {
      initAppliedRef.current = true;
      setSelectedPrinterId(found.id);
      setPrinterProfileState(matchPrinterProfile(found.brand, found.model));
    }
  }, [initialPrinterId, printers]);

  const snapshot = useCallback((): HistorySnapshot => ({
    objects: objects.map((o) => ({
      ...o,
      position: [...o.position] as [number, number, number],
      rotation: [...o.rotation] as [number, number, number],
      scale: [...o.scale] as [number, number, number],
      mirror: [...o.mirror] as [boolean, boolean, boolean],
    })),
    plates: plates.map((p) => ({ ...p })),
    activePlateIndex,
  }), [objects, plates, activePlateIndex]);

  const pushHistory = useCallback(() => {
    const snap = snapshot();
    setPast((prev) => [...prev.slice(-(MAX_HISTORY - 1)), snap]);
    setFuture([]);
  }, [snapshot]);

  const undo = useCallback(() => {
    setPast((prev) => {
      if (prev.length === 0) return prev;
      const last = prev[prev.length - 1];
      setFuture((f) => [snapshot(), ...f.slice(0, MAX_HISTORY - 1)]);
      setObjects(last.objects);
      setPlates(last.plates);
      setActivePlateIndex(last.activePlateIndex);
      return prev.slice(0, -1);
    });
  }, [snapshot]);

  const redo = useCallback(() => {
    setFuture((prev) => {
      if (prev.length === 0) return prev;
      const next = prev[0];
      setPast((p) => [...p.slice(-(MAX_HISTORY - 1)), snapshot()]);
      setObjects(next.objects);
      setPlates(next.plates);
      setActivePlateIndex(next.activePlateIndex);
      return prev.slice(1);
    });
  }, [snapshot]);

  const plateObjects = useMemo(
    () => objects.filter((o) => o.plateIndex === activePlateIndex),
    [objects, activePlateIndex]
  );

  const selectedObject = useMemo(
    () => objects.find((o) => o.id === selectedObjectId) ?? null,
    [objects, selectedObjectId]
  );

  const activeComputeNode = useMemo(
    () =>
      activeEngineId.startsWith("compute:")
        ? computeNodes.find((n) => n.id === activeEngineId.slice("compute:".length)) ?? null
        : null,
    [activeEngineId, computeNodes]
  );

  const activeWorker = useMemo(
    () =>
      activeEngineId === "browser" || activeEngineId.startsWith("compute:")
        ? null
        : workers.find((w) => w.id === activeEngineId) ?? null,
    [activeEngineId, workers]
  );

  const activeSlice = sliceResults.get(activePlateIndex) ?? null;

  const invalidatePlateSlice = useCallback((plateIdx: number) => {
    setSliceResults((prev) => {
      if (!prev.has(plateIdx)) return prev;
      const next = new Map(prev);
      next.delete(plateIdx);
      return next;
    });
  }, []);

  const invalidateAllSlices = useCallback(() => {
    setSliceResults((prev) => (prev.size === 0 ? prev : new Map()));
  }, []);

  const setPrinterProfile = useCallback(
    (next: PrinterProfile | ((prev: PrinterProfile) => PrinterProfile)) => {
      setPrinterProfileState(next);
      invalidateAllSlices();
    },
    [invalidateAllSlices]
  );

  const setBedPlateType = useCallback(
    (next: BedPlateType | ((prev: BedPlateType) => BedPlateType)) => {
      setBedPlateTypeState(next);
      invalidateAllSlices();
    },
    [invalidateAllSlices]
  );

  const setFilaments = useCallback(
    (next: FilamentProfile[] | ((prev: FilamentProfile[]) => FilamentProfile[])) => {
      setFilamentsState(next);
      invalidateAllSlices();
    },
    [invalidateAllSlices]
  );

  const setProcessProfile = useCallback(
    (next: ProcessProfile | ((prev: ProcessProfile) => ProcessProfile)) => {
      setProcessProfileState(next);
      invalidateAllSlices();
    },
    [invalidateAllSlices]
  );

  const importFiles = useCallback(async (fileList: File[]): Promise<string[]> => {
    const warnings: string[] = [];
    const added: SceneObject[] = [];
    const newRaw = new Map(rawFilesByObjId);
    const stepFiles = fileList.filter((f) => {
      const l = f.name.toLowerCase();
      return l.endsWith(".step") || l.endsWith(".stp");
    });
    let stepIdx = 0;

    try {
      for (const file of fileList) {
        const lower = file.name.toLowerCase();
        if (lower.endsWith(".step") || lower.endsWith(".stp")) {
          stepIdx++;
          const currentIdx = stepIdx;
          const totalSteps = stepFiles.length;
          try {
            setImportProgress({
              filename: file.name,
              stage: "reading",
              percent: 5,
              fileIndex: currentIdx,
              fileCount: totalSteps,
            });
            const parts = await importStepFileInWorker(file, (stage, percent) => {
              setImportProgress({
                filename: file.name,
                stage,
                percent,
                fileIndex: currentIdx,
                fileCount: totalSteps,
              });
            });
            for (const part of parts) {
              const id = nextId();
              added.push({
                ...part,
                id,
                objectNumericId: objIdSeq,
                plateIndex: activePlateIndex,
                filamentSlot: 0,
                visible: true,
                position: [0, 0, 0],
                rotation: [0, 0, 0],
                scale: [1, 1, 1],
                mirror: [false, false, false],
                sourceFilename: file.name,
              });
            }
          } catch (e) {
            warnings.push(`${file.name}: ${e instanceof Error ? e.message : String(e)}`);
          }
          continue;
        }

        if (!lower.endsWith(".stl") && !lower.endsWith(".obj") && !lower.endsWith(".3mf")) {
          warnings.push(`Unsupported file: ${file.name}`);
          continue;
        }

        try {
          const buffer = await file.arrayBuffer();
          const parts = parseMeshFile(file.name, buffer);
          for (const part of parts) {
            const id = nextId();
            added.push({
              ...part,
              id,
              objectNumericId: objIdSeq,
              plateIndex: activePlateIndex,
              filamentSlot: 0,
              visible: true,
              position: [0, 0, 0],
              rotation: [0, 0, 0],
              scale: [1, 1, 1],
              mirror: [false, false, false],
              sourceFilename: file.name,
            });
            newRaw.set(id, file);
          }
        } catch (e) {
          warnings.push(`${file.name}: ${e instanceof Error ? e.message : String(e)}`);
        }
      }
    } finally {
      setImportProgress(null);
    }

    if (added.length > 0) {
      pushHistory();
      setRawFilesByObjId(newRaw);
      setObjects((prev) => {
        const merged = [...prev, ...added];
        const onPlate = merged.filter((o) => o.plateIndex === activePlateIndex);
        if (onPlate.length > 1) {
          const arr = autoArrangePlate(
            onPlate.map((o) => {
              const sz = computeWorldBounds(o).size;
              return {
                id: o.id,
                width: sz[0],
                depth: sz[1],
              };
            }),
            printerProfile.bedWidth,
            printerProfile.bedDepth
          );
          return merged.map((o) =>
            arr.positions[o.id] ? { ...o, position: [arr.positions[o.id][0], arr.positions[o.id][1], o.position[2]] } : o
          );
        }
        return merged;
      });
      setSelectedObjectId(added[added.length - 1].id);
      invalidatePlateSlice(activePlateIndex);
    }

    return warnings;
  }, [activePlateIndex, invalidatePlateSlice, printerProfile.bedDepth, printerProfile.bedWidth, pushHistory, rawFilesByObjId]);

  const updateObject = useCallback(
    (id: string, patch: Partial<SceneObject>, recordHistory = true) => {
      if (recordHistory) pushHistory();
      setObjects((prev) =>
        prev.map((o) => {
          if (o.id !== id) return o;
          invalidatePlateSlice(o.plateIndex);
          if (patch.plateIndex !== undefined) invalidatePlateSlice(patch.plateIndex);
          return { ...o, ...patch };
        })
      );
    },
    [invalidatePlateSlice, pushHistory]
  );

  const deleteObject = useCallback(
    (id: string) => {
      pushHistory();
      setObjects((prev) => {
        const target = prev.find((o) => o.id === id);
        if (target) invalidatePlateSlice(target.plateIndex);
        return prev.filter((o) => o.id !== id);
      });
      setSelectedObjectId((curr) => (curr === id ? null : curr));
    },
    [invalidatePlateSlice, pushHistory]
  );

  const cloneObject = useCallback(
    (id: string) => {
      const target = objects.find((o) => o.id === id);
      if (!target) return;
      pushHistory();
      const targetSize = computeWorldBounds(target).size;
      const copy: SceneObject = {
        ...target,
        id: nextId(),
        objectNumericId: objIdSeq,
        name: `${target.name} copy`,
        position: [target.position[0] + targetSize[0] + 8, target.position[1], target.position[2]],
        rotation: [...target.rotation] as [number, number, number],
        scale: [...target.scale] as [number, number, number],
        mirror: [...target.mirror] as [boolean, boolean, boolean],
      };
      const raw = rawFilesByObjId.get(target.id);
      if (raw) {
        setRawFilesByObjId((m) => {
          const nm = new Map(m);
          nm.set(copy.id, raw);
          return nm;
        });
      }
      setObjects((prev) => [...prev, copy]);
      setSelectedObjectId(copy.id);
      invalidatePlateSlice(target.plateIndex);
    },
    [invalidatePlateSlice, objects, pushHistory, rawFilesByObjId]
  );

  const arrangeActivePlate = useCallback(() => {
    const onPlate = objects.filter((o) => o.plateIndex === activePlateIndex && o.visible);
    if (onPlate.length === 0) return;
    pushHistory();
    const res = autoArrangePlate(
      onPlate.map((o) => {
        const sz = computeWorldBounds(o).size;
        return {
          id: o.id,
          width: sz[0],
          depth: sz[1],
        };
      }),
      printerProfile.bedWidth,
      printerProfile.bedDepth
    );
    setObjects((prev) =>
      prev.map((o) =>
        res.positions[o.id] ? { ...o, position: [res.positions[o.id][0], res.positions[o.id][1], 0] } : o
      )
    );
    invalidatePlateSlice(activePlateIndex);
  }, [activePlateIndex, invalidatePlateSlice, objects, printerProfile.bedDepth, printerProfile.bedWidth, pushHistory]);

  const centerObject = useCallback(
    (id: string) => {
      const target = objects.find((o) => o.id === id);
      if (!target) return;
      updateObject(id, { position: [0, 0, target.position[2]] });
    },
    [objects, updateObject]
  );

  const dropObjectToBed = useCallback(
    (id: string) => {
      const target = objects.find((o) => o.id === id);
      if (!target) return;
      updateObject(id, { position: [target.position[0], target.position[1], 0] });
    },
    [objects, updateObject]
  );

  const resetObjectTransform = useCallback(
    (id: string) => {
      const target = objects.find((o) => o.id === id);
      if (!target) return;
      updateObject(id, {
        position: [0, 0, 0],
        rotation: [0, 0, 0],
        scale: [1, 1, 1],
        mirror: [false, false, false],
      });
    },
    [objects, updateObject]
  );

  const autoOrientObject = useCallback(
    (id: string) => {
      const target = objects.find((o) => o.id === id);
      if (!target) return;
      const rot = computeAutoOrientFlatRotation(target.triangles, target.normals);
      updateObject(id, {
        rotation: rot,
        position: [target.position[0], target.position[1], 0],
      });
    },
    [objects, updateObject]
  );

  const addPlate = useCallback(() => {
    pushHistory();
    const nextIdx = plates.reduce((m, p) => Math.max(m, p.index), -1) + 1;
    setPlates((prev) => [...prev, { index: nextIdx, name: `Plate ${nextIdx + 1}` }]);
    setActivePlateIndex(nextIdx);
    setSelectedObjectId(null);
  }, [plates, pushHistory]);

  const removePlate = useCallback(
    (idx: number) => {
      if (plates.length <= 1) return;
      pushHistory();
      const remaining = plates.filter((p) => p.index !== idx);
      setPlates(remaining);
      setObjects((prev) => prev.filter((o) => o.plateIndex !== idx));
      invalidatePlateSlice(idx);
      if (activePlateIndex === idx) {
        setActivePlateIndex(remaining[0].index);
        setSelectedObjectId(null);
      }
    },
    [activePlateIndex, invalidatePlateSlice, plates, pushHistory]
  );

  const runSlice = useCallback(
    async (thumbnailPng?: Uint8Array) => {
      const visible = objects.filter((o) => o.plateIndex === activePlateIndex && o.visible);
      if (visible.length === 0) {
        setSliceError("No visible objects on current plate");
        return null;
      }
      setSliceError("");
      setIsSlicing(true);
      setSliceProgress({ plateIndex: activePlateIndex, stage: "prepare", current: 0, total: 1 });

      try {
        let output: PlateSliceOutput;
        if (activeComputeNode) {
          const { file: uploadFile, arrange } = prepareOrcaSliceFile(
            visible,
            rawFilesByObjId,
            printerProfile
          );
          output = await sliceWithComputeNode({
            nodeId: activeComputeNode.id,
            wsId,
            file: uploadFile,
            printer: printerProfile,
            filaments,
            process: processProfile,
            plateIndex: activePlateIndex,
            arrange,
            computeSliceFn: slicerApi.sliceWithComputeNode,
          });
        } else if (activeWorker) {
          const { file: uploadFile, arrange } = prepareOrcaSliceFile(
            visible,
            rawFilesByObjId,
            printerProfile
          );
          output = await sliceWithExternalWorker({
            worker: activeWorker,
            wsId,
            file: uploadFile,
            printer: printerProfile,
            filaments,
            process: processProfile,
            plateIndex: activePlateIndex,
            arrange,
            proxySliceFn: slicerApi.proxySlice,
            directToken: directWorkerTokens.get(activeWorker.id),
          });
        } else {
          output = await sliceWithBrowserEngine(
            {
              plateIndex: activePlateIndex,
              objects: visible.map((o) => ({
                id: o.id,
                objectNumericId: o.objectNumericId,
                name: o.name,
                plateIndex: o.plateIndex,
                filamentSlot: o.filamentSlot,
                visible: o.visible,
                position: o.position,
                rotation: o.rotation,
                scale: o.scale,
                mirror: o.mirror,
                triangles: o.triangles,
                normals: o.normals,
              })),
              printer: printerProfile,
              filaments,
              process: processProfile,
              bedPlateType,
              thumbnailPng,
              skipGcode: true,
            },
            (progress) => setSliceProgress(progress)
          );
        }

        const taggedOutput: PlateSliceOutput = {
          ...output,
          bedPlateType,
        };
        setSliceResults((prev) => {
          const next = new Map(prev);
          next.set(activePlateIndex, taggedOutput);
          return next;
        });
        setMode("preview");
        return taggedOutput;
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        setSliceError(msg);
        return null;
      } finally {
        setIsSlicing(false);
        setSliceProgress(null);
      }
    },
    [activeComputeNode, activePlateIndex, activeWorker, bedPlateType, directWorkerTokens, filaments, objects, printerProfile, processProfile, rawFilesByObjId, wsId]
  );

  const cancelSlice = useCallback(() => {
    cancelBrowserSlice();
    setIsSlicing(false);
    setSliceProgress(null);
  }, []);

  return {
    mode,
    setMode,
    transformMode,
    setTransformMode,
    selectedPrinterId,
    setSelectedPrinterId,
    printerProfile,
    setPrinterProfile,
    bedPlateType,
    setBedPlateType,
    filaments,
    setFilaments,
    processProfile,
    setProcessProfile,
    plates,
    activePlateIndex,
    setActivePlateIndex,
    objects,
    plateObjects,
    selectedObjectId,
    setSelectedObjectId,
    selectedObject,
    activeEngineId,
    setActiveEngineId,
    activeWorker,
    activeComputeNode,
    directWorkerTokens,
    setDirectWorkerTokens,
    isSlicing,
    sliceProgress,
    importProgress,
    sliceResults,
    activeSlice,
    sliceError,
    setSliceError,
    previewColorMode,
    setPreviewColorMode,
    showTravel,
    setShowTravel,
    showOverhangs,
    setShowOverhangs,
    canUndo: past.length > 0,
    canRedo: future.length > 0,
    undo,
    redo,
    importFiles,
    updateObject,
    deleteObject,
    cloneObject,
    arrangeActivePlate,
    centerObject,
    dropObjectToBed,
    resetObjectTransform,
    autoOrientObject,
    addPlate,
    removePlate,
    runSlice,
    cancelSlice,
    invalidatePlateSlice,
    invalidateAllSlices,
  };
}
