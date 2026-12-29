import occtimportjs, { type OcctInstance } from "occt-import-js";
import wasmUrl from "occt-import-js/dist/occt-import-js.wasm?url";
import { buildPartsFromOcctResult } from "./meshLoader";
import type { ParsedMeshPart, StepImportStage } from "./types";

export interface StepWorkerRequest {
  type: "parse_step";
  requestId: number;
  filename: string;
  buffer: ArrayBuffer;
}

export type StepWorkerResponse =
  | { type: "progress"; requestId: number; stage: StepImportStage; percent: number }
  | { type: "done"; requestId: number; parts: ParsedMeshPart[] }
  | { type: "error"; requestId: number; error: string };

const ctx = self as unknown as {
  onmessage: ((ev: MessageEvent<StepWorkerRequest>) => void) | null;
  postMessage: (msg: StepWorkerResponse, transfer?: Transferable[]) => void;
};

let cachedOcct: OcctInstance | null = null;
let loadingPromise: Promise<OcctInstance> | null = null;

async function fetchWasmWithProgress(
  url: string,
  onProgress: (percent: number) => void
): Promise<Uint8Array> {
  const resp = await fetch(url);
  if (!resp.ok) {
    throw new Error(`Failed to load CAD kernel (HTTP ${resp.status})`);
  }

  const contentLength = Number(resp.headers.get("Content-Length") || 0);
  if (!resp.body) {
    const ab = await resp.arrayBuffer();
    onProgress(48);
    return new Uint8Array(ab);
  }

  const reader = resp.body.getReader();
  const chunks: Uint8Array[] = [];
  let received = 0;
  let lastReported = 15;

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    if (value) {
      chunks.push(value);
      received += value.byteLength;
      if (contentLength > 0) {
        const pct = Math.min(48, 15 + Math.round((received / contentLength) * 33));
        if (pct > lastReported) {
          lastReported = pct;
          onProgress(pct);
        }
      } else {
        const pct = Math.min(46, lastReported + 3);
        if (pct > lastReported) {
          lastReported = pct;
          onProgress(pct);
        }
      }
    }
  }

  const merged = new Uint8Array(received);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  onProgress(48);
  return merged;
}

async function getOcctInstance(
  onProgress: (percent: number) => void
): Promise<OcctInstance> {
  if (cachedOcct) return cachedOcct;
  if (loadingPromise) return loadingPromise;

  const resolvedUrl = new URL(wasmUrl, self.location.origin).href;
  loadingPromise = (async () => {
    const wasmBinary = await fetchWasmWithProgress(resolvedUrl, onProgress);
    const instance = await occtimportjs({
      wasmBinary,
      locateFile: (path: string) => {
        if (path.endsWith(".wasm")) return resolvedUrl;
        return path;
      },
    });
    cachedOcct = instance;
    return instance;
  })();

  try {
    return await loadingPromise;
  } catch (err) {
    loadingPromise = null;
    throw err;
  }
}

ctx.onmessage = async (ev: MessageEvent<StepWorkerRequest>) => {
  const msg = ev.data;
  if (msg.type !== "parse_step") return;

  const { requestId, filename, buffer } = msg;
  const emit = (stage: StepImportStage, percent: number) => {
    ctx.postMessage({ type: "progress", requestId, stage, percent });
  };

  try {
    if (!cachedOcct) {
      emit("loading_kernel", 15);
      await getOcctInstance((pct) => emit("loading_kernel", pct));
      emit("loading_kernel", 52);
    } else {
      emit("tessellating", 52);
    }

    emit("tessellating", 60);
    const occt = cachedOcct!;
    const result = occt.ReadStepFile(new Uint8Array(buffer), {
      linearUnit: "millimeter",
      linearDeflectionType: "bounding_box_ratio",
      linearDeflection: 0.001,
      angularDeflection: 0.5,
    });

    emit("building", 85);
    const parts = buildPartsFromOcctResult(result, filename);
    emit("building", 100);

    const transfers: Transferable[] = [];
    for (const part of parts) {
      transfers.push(part.triangles.buffer, part.normals.buffer);
    }
    ctx.postMessage({ type: "done", requestId, parts }, transfers);
  } catch (err) {
    ctx.postMessage({
      type: "error",
      requestId,
      error: err instanceof Error ? err.message : String(err),
    });
  }
};
