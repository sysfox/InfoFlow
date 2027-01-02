import { strFromU8 } from "fflate";
import { parse3mfToPreview, parseGcodeToPreview } from "./gcodeParser";
import { writeGcodeFromBuffers } from "./gcodeWriter";
import { safeUnzip3mf } from "./safeUnzip";
import {
  mergeLayerChunks,
  preparePlateContext,
  slicePlate,
  type LayerChunkResult,
} from "./slicerCore";
import { packageBambu3mf, packageFlashForgeOutput } from "./threemfPackager";
import type { SlicerWorkerRequest, SlicerWorkerResponse } from "./slice.worker";
import type {
  FilamentProfile,
  PlateSliceOutput,
  PrinterProfile,
  ProcessProfile,
  SlicePlateInput,
  SliceProgress,
  SlicerWorkerDTO,
} from "./types";

let activeWorkers: Worker[] = [];
let reqCounter = 0;

function spawnWorker(): Worker {
  return new Worker(new URL("./slice.worker.ts", import.meta.url), {
    type: "module",
  });
}

export function cancelBrowserSlice(): void {
  for (const w of activeWorkers) {
    w.terminate();
  }
  activeWorkers = [];
}

function getWorkerPoolSize(totalLayers: number): number {
  if (totalLayers < 48) return 1;
  const hw = typeof navigator !== "undefined" && navigator.hardwareConcurrency ? navigator.hardwareConcurrency : 2;
  if (hw <= 2) return 1;
  return Math.min(4, Math.max(2, hw - 1));
}

export async function sliceWithBrowserEngine(
  input: SlicePlateInput,
  onProgress?: (p: SliceProgress) => void
): Promise<PlateSliceOutput> {
  if (typeof Worker === "undefined") {
    return slicePlate(input, onProgress);
  }

  cancelBrowserSlice();

  // Fast single-worker path for small plates
  const probeLayersEstimate = input.objects.reduce(
    (max, o) => (o.visible && o.plateIndex === input.plateIndex ? Math.max(max, 60) : max),
    0
  );
  const poolTarget = getWorkerPoolSize(probeLayersEstimate);

  if (poolTarget <= 1) {
    const worker = spawnWorker();
    activeWorkers = [worker];
    const requestId = ++reqCounter;
    return new Promise<PlateSliceOutput>((resolve, reject) => {
      worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
        const msg = ev.data;
        if (msg.requestId !== requestId) return;
        if (msg.type === "progress") {
          onProgress?.(msg.progress);
        } else if (msg.type === "done") {
          activeWorkers = [];
          worker.terminate();
          resolve(msg.result);
        } else if (msg.type === "error") {
          activeWorkers = [];
          worker.terminate();
          reject(new Error(msg.error));
        }
      };
      worker.onerror = (err) => {
        activeWorkers = [];
        worker.terminate();
        reject(new Error(err.message || "Browser slicer worker crashed"));
      };
      const req: SlicerWorkerRequest = { type: "slice", requestId, payload: input };
      worker.postMessage(req);
    });
  }

  // Multi-core parallel slicing pool: prepare geometry once, split layer ranges evenly across workers.
  const ctx = preparePlateContext(input, onProgress);
  const totalLayers = ctx.modelZ.length;
  const workerCount = Math.min(getWorkerPoolSize(totalLayers), totalLayers);

  if (workerCount <= 1) {
    const worker = spawnWorker();
    activeWorkers = [worker];
    const requestId = ++reqCounter;
    return new Promise<PlateSliceOutput>((resolve, reject) => {
      worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
        const msg = ev.data;
        if (msg.requestId !== requestId) return;
        if (msg.type === "progress") {
          onProgress?.(msg.progress);
        } else if (msg.type === "done_range") {
          activeWorkers = [];
          worker.terminate();
          resolve(mergeLayerChunks(ctx, [msg.chunk], input.skipGcode));
        } else if (msg.type === "error") {
          activeWorkers = [];
          worker.terminate();
          reject(new Error(msg.error));
        }
      };
      worker.onerror = (err) => {
        activeWorkers = [];
        worker.terminate();
        reject(new Error(err.message || "Browser slicer worker crashed"));
      };
      const req: SlicerWorkerRequest = {
        type: "slice_range",
        requestId,
        payload: { ctx, startLayer: 0, endLayer: totalLayers },
      };
      worker.postMessage(req);
    });
  }

  const chunkSize = Math.ceil(totalLayers / workerCount);
  const perWorkerDone = new Uint32Array(workerCount);
  const workers: Worker[] = [];
  activeWorkers = workers;

  try {
    const promises = Array.from({ length: workerCount }, (_, wi) => {
      const startLayer = wi * chunkSize;
      const endLayer = Math.min(totalLayers, startLayer + chunkSize);
      if (startLayer >= endLayer) return Promise.resolve<LayerChunkResult | null>(null);

      const worker = spawnWorker();
      workers.push(worker);
      const requestId = ++reqCounter;
      const lookBehind = Math.max(2, input.process.strength.bottomShellLayers + 1);
      const lookAhead = Math.max(6, input.process.strength.topShellLayers + 2);
      const bucketStart = Math.max(0, startLayer - lookBehind);
      const bucketEnd = Math.min(totalLayers, endLayer + lookAhead);
      const scopedCtx = {
        ...ctx,
        preparedObjects: ctx.preparedObjects.map((po) => ({
          ...po,
          buckets: po.buckets.map((b, li) => (li >= bucketStart && li < bucketEnd ? b : [])),
        })),
        supportLayers: ctx.supportLayers.map((sl) =>
          sl.map((layer, li) =>
            li >= startLayer && li < endLayer
              ? layer
              : { regularPolys: [], interfacePolys: [] }
          )
        ),
      };

      return new Promise<LayerChunkResult | null>((resolve, reject) => {
        worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
          const msg = ev.data;
          if (msg.requestId !== requestId) return;
          if (msg.type === "progress") {
            perWorkerDone[wi] = msg.progress.current;
            let sum = 0;
            for (let k = 0; k < workerCount; k++) sum += perWorkerDone[k];
            onProgress?.({
              plateIndex: input.plateIndex,
              stage: "layers",
              current: Math.min(totalLayers, sum),
              total: totalLayers,
            });
          } else if (msg.type === "done_range") {
            perWorkerDone[wi] = endLayer - startLayer;
            worker.terminate();
            resolve(msg.chunk);
          } else if (msg.type === "error") {
            reject(new Error(msg.error));
          }
        };
        worker.onerror = (err) => {
          reject(new Error(err.message || "Browser slicer worker crashed"));
        };
        const req: SlicerWorkerRequest = {
          type: "slice_range",
          requestId,
          payload: { ctx: scopedCtx, startLayer, endLayer },
        };
        worker.postMessage(req);
      });
    });

    const settled = await Promise.all(promises);
    const chunks = settled.filter((c): c is LayerChunkResult => c !== null);
    return mergeLayerChunks(ctx, chunks, input.skipGcode);
  } finally {
    cancelBrowserSlice();
  }
}

export async function packagePlateInWorker(opts: {
  plate: PlateSliceOutput;
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  targetBrand?: string;
  thumbnailPng?: Uint8Array;
}): Promise<{ data: Uint8Array; ext: ".gcode" | ".gcode.3mf"; mime: string; gcode: string }> {
  const { plate, printer, filaments, process, targetBrand, thumbnailPng } = opts;

  const wantGcode =
    (targetBrand ?? printer.brand) === "flashforge" && printer.outputFormat === "gcode";

  if (plate.rawArchive && !wantGcode) {
    return {
      data: plate.rawArchive,
      ext: ".gcode.3mf",
      mime: "application/vnd.ms-package.3dmanufacturing-3dmodel+xml",
      gcode: plate.gcode,
    };
  }

  let effectivePlate = plate;
  if (plate.rawArchive && wantGcode && !plate.gcode) {
    const archive = safeUnzip3mf(plate.rawArchive);
    const targetName = `Metadata/plate_${plate.plateIndex + 1}.gcode`;
    const key =
      Object.keys(archive).find((k) => k === targetName) ??
      Object.keys(archive)
        .filter((k) => k.startsWith("Metadata/plate_") && k.endsWith(".gcode"))
        .sort()[0];
    if (!key) {
      throw new Error("No sliced plate G-code found inside .3mf archive");
    }
    effectivePlate = {
      ...plate,
      gcode: strFromU8(archive[key]),
      rawArchive: undefined,
    };
  }

  if (typeof Worker === "undefined") {
    const gcode =
      effectivePlate.gcode ||
      writeGcodeFromBuffers({
        preview: effectivePlate.preview,
        objectsMeta: effectivePlate.objectsMeta,
        printer,
        filaments,
        process,
        estimatedSeconds: effectivePlate.stats.estimatedSeconds,
        totalFilamentLengthMm: effectivePlate.stats.filamentLengthMm,
        totalFilamentWeightG: effectivePlate.stats.filamentWeightG,
        thumbnailPng,
      });
    const hydrated: PlateSliceOutput = { ...effectivePlate, gcode };
    const thumbs = new Map<number, Uint8Array>();
    if (thumbnailPng) thumbs.set(effectivePlate.plateIndex, thumbnailPng);
    if ((targetBrand ?? printer.brand) === "flashforge") {
      const out = packageFlashForgeOutput(hydrated, printer, filaments, process, thumbs);
      return { data: out.data, ext: out.filenameExt, mime: out.mime, gcode };
    }
    return {
      data: packageBambu3mf([hydrated], printer, filaments, process, thumbs),
      ext: ".gcode.3mf",
      mime: "application/vnd.ms-package.3dmanufacturing-3dmodel+xml",
      gcode,
    };
  }

  const worker = spawnWorker();
  const requestId = ++reqCounter;
  return new Promise((resolve, reject) => {
    worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
      const msg = ev.data;
      if (msg.requestId !== requestId) return;
      worker.terminate();
      if (msg.type === "done_package") {
        resolve({ data: msg.data, ext: msg.ext, mime: msg.mime, gcode: msg.gcode });
      } else if (msg.type === "error") {
        reject(new Error(msg.error));
      }
    };
    worker.onerror = (err) => {
      worker.terminate();
      reject(new Error(err.message || "Packaging worker failed"));
    };
    // Clone typed arrays so we don't detach buffers still rendered in the 3D preview!
    const extPrev = effectivePlate.preview as typeof effectivePlate.preview & { segmentFlags?: Uint8Array };
    const safePlate: PlateSliceOutput = {
      ...effectivePlate,
      preview: {
        positions: effectivePlate.preview.positions.slice(),
        lineTypes: effectivePlate.preview.lineTypes.slice(),
        filamentSlots: effectivePlate.preview.filamentSlots.slice(),
        speeds: effectivePlate.preview.speeds.slice(),
        layerOffsets: effectivePlate.preview.layerOffsets.slice(),
        layerZ: effectivePlate.preview.layerZ.slice(),
        layerHeights: effectivePlate.preview.layerHeights?.slice(),
        objectIndices: effectivePlate.preview.objectIndices?.slice(),
        ...(extPrev.segmentFlags ? { segmentFlags: extPrev.segmentFlags.slice() } : {}),
      } as typeof effectivePlate.preview,
    };
    const req: SlicerWorkerRequest = {
      type: "package",
      requestId,
      payload: { plate: safePlate, printer, filaments, process, targetBrand, thumbnailPng },
    };
    const transfer: Transferable[] = [
      safePlate.preview.positions.buffer,
      safePlate.preview.lineTypes.buffer,
      safePlate.preview.filamentSlots.buffer,
      safePlate.preview.speeds.buffer,
      safePlate.preview.layerOffsets.buffer,
      safePlate.preview.layerZ.buffer,
    ];
    if (safePlate.preview.layerHeights) transfer.push(safePlate.preview.layerHeights.buffer);
    if (safePlate.preview.objectIndices) transfer.push(safePlate.preview.objectIndices.buffer);
    const safeExt = safePlate.preview as typeof safePlate.preview & { segmentFlags?: Uint8Array };
    if (safeExt.segmentFlags) transfer.push(safeExt.segmentFlags.buffer);
    worker.postMessage(req, transfer);
  });
}

async function parse3mfOrGcodeInWorker(
  is3mf: boolean,
  bytes: Uint8Array,
  filaments: FilamentProfile[],
  bedWidth: number,
  bedDepth: number,
  plateIndex: number
): Promise<PlateSliceOutput> {
  if (typeof Worker === "undefined") {
    return is3mf
      ? parse3mfToPreview(bytes, plateIndex, filaments, bedWidth, bedDepth)
      : parseGcodeToPreview(new TextDecoder("utf-8").decode(bytes), filaments, bedWidth, bedDepth, plateIndex);
  }
  const worker = spawnWorker();
  const requestId = ++reqCounter;
  return new Promise<PlateSliceOutput>((resolve, reject) => {
    worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
      const msg = ev.data;
      if (msg.requestId !== requestId) return;
      worker.terminate();
      if (msg.type === "done") {
        if (is3mf) msg.result.rawArchive = bytes;
        resolve(msg.result);
      } else if (msg.type === "error") {
        reject(new Error(msg.error));
      }
    };
    worker.onerror = (err) => {
      worker.terminate();
      reject(new Error(err.message || "Parser worker failed"));
    };
    if (is3mf) {
      const copy = bytes.slice();
      const req: SlicerWorkerRequest = {
        type: "parse_3mf",
        requestId,
        payload: { bytes: copy, filaments, bedWidth, bedDepth, plateIndex },
      };
      worker.postMessage(req, [copy.buffer]);
    } else {
      const req: SlicerWorkerRequest = {
        type: "parse_gcode",
        requestId,
        payload: {
          gcodeText: new TextDecoder("utf-8").decode(bytes),
          filaments,
          bedWidth,
          bedDepth,
          plateIndex,
        },
      };
      worker.postMessage(req);
    }
  });
}

async function handleSliceResponse(
  resp: Response,
  filaments: FilamentProfile[],
  printer: PrinterProfile,
  plateIndex: number
): Promise<PlateSliceOutput> {
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`;
    const text = await resp.text().catch(() => "");
    if (text) {
      try {
        const parsed = JSON.parse(text) as { error?: { message?: string } | string; message?: string };
        msg =
          typeof parsed.error === "string"
            ? parsed.error
            : parsed.error?.message || parsed.message || msg;
      } catch {
        msg = text.slice(0, 200);
      }
    }
    throw new Error(msg);
  }

  const ct = (resp.headers.get("Content-Type") || "").toLowerCase();
  const cd = (resp.headers.get("Content-Disposition") || "").toLowerCase();
  const buf = new Uint8Array(await resp.arrayBuffer());
  const is3mf =
    cd.includes(".3mf") ||
    ct.includes("3dmanufacturing") ||
    (buf.length >= 2 && buf[0] === 0x50 && buf[1] === 0x4b);

  return parse3mfOrGcodeInWorker(is3mf, buf, filaments, printer.bedWidth, printer.bedDepth, plateIndex);
}

function sanitizeProcessForRemote(process: ProcessProfile): ProcessProfile {
  const others = { ...process.others };
  switch (others.adhesion) {
    case "none":
      others.brimWidthMm = 0;
      others.skirtLoops = 0;
      others.raftLayers = 0;
      break;
    case "skirt":
      others.brimWidthMm = 0;
      others.raftLayers = 0;
      break;
    case "brim":
      others.skirtLoops = 0;
      others.raftLayers = 0;
      break;
    case "raft":
      others.brimWidthMm = 0;
      others.skirtLoops = 0;
      break;
  }
  return { ...process, others };
}

export function resolveBrowserDirectOrigin(endpointUrl: string): string {
  let u: URL;
  try {
    u = new URL(endpointUrl.trim());
  } catch {
    throw new Error("Invalid browser_direct endpoint");
  }
  const host = u.hostname.toLowerCase();
  if (
    u.protocol !== "http:" ||
    (host !== "127.0.0.1" && host !== "localhost") ||
    !u.port ||
    u.username ||
    u.password ||
    u.search ||
    u.hash ||
    u.pathname.replace(/\/+$/, "") !== ""
  ) {
    throw new Error("browser_direct endpoint must be http://127.0.0.1:<port> or http://localhost:<port>");
  }
  return u.origin;
}

export async function sliceWithExternalWorker(opts: {
  worker: SlicerWorkerDTO;
  wsId: string;
  file: File;
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  plateIndex: number;
  arrange?: boolean;
  proxySliceFn: (wsId: string, workerId: string, fd: FormData) => Promise<Response>;
  directToken?: string;
}): Promise<PlateSliceOutput> {
  const { worker, wsId, file, printer, filaments, process, plateIndex, arrange, proxySliceFn, directToken } = opts;
  const safeProcess = sanitizeProcessForRemote(process);

  const fd = new FormData();
  fd.append("file", file, file.name);
  fd.append("brand", printer.brand);
  fd.append("model", printer.modelId);
  if (typeof arrange === "boolean") fd.append("arrange", String(arrange));
  fd.append("settings", JSON.stringify({ printer, filaments, process: safeProcess, plateIndex }));

  let resp: Response;
  if (worker.mode === "browser_direct") {
    const headers: Record<string, string> = { "X-Requested-With": "InfoFlow" };
    if (directToken) headers.Authorization = `Bearer ${directToken}`;
    const url = `${resolveBrowserDirectOrigin(worker.endpoint_url)}/slice`;
    resp = await fetch(url, { method: "POST", body: fd, headers });
  } else {
    resp = await proxySliceFn(wsId, worker.id, fd);
  }

  return handleSliceResponse(resp, filaments, printer, plateIndex);
}

export async function sliceWithComputeNode(opts: {
  nodeId: string;
  wsId: string;
  file: File;
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  plateIndex: number;
  arrange?: boolean;
  computeSliceFn: (wsId: string, nodeId: string, fd: FormData) => Promise<Response>;
}): Promise<PlateSliceOutput> {
  const { nodeId, wsId, file, printer, filaments, process, plateIndex, arrange, computeSliceFn } = opts;
  const safeProcess = sanitizeProcessForRemote(process);

  const fd = new FormData();
  fd.append("file", file, file.name);
  fd.append("brand", printer.brand);
  fd.append("model", printer.modelId);
  if (typeof arrange === "boolean") fd.append("arrange", String(arrange));
  fd.append("settings", JSON.stringify({ printer, filaments, process: safeProcess, plateIndex }));

  const resp = await computeSliceFn(wsId, nodeId, fd);
  return handleSliceResponse(resp, filaments, printer, plateIndex);
}
