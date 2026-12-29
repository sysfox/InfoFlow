import type { StepWorkerRequest, StepWorkerResponse } from "./stepImport.worker";
import type { ParsedMeshPart, StepImportStage } from "./types";

let sharedWorker: Worker | null = null;
let reqSeq = 0;

interface PendingRequest {
  resolve: (parts: ParsedMeshPart[]) => void;
  reject: (err: Error) => void;
  onProgress?: (stage: StepImportStage, percent: number) => void;
}

const pending = new Map<number, PendingRequest>();

function failAllPending(reason: string): void {
  for (const entry of pending.values()) {
    entry.reject(new Error(reason));
  }
  pending.clear();
}

function getWorker(): Worker {
  if (sharedWorker) return sharedWorker;
  const worker = new Worker(new URL("./stepImport.worker.ts", import.meta.url), {
    type: "module",
  });
  worker.onmessage = (ev: MessageEvent<StepWorkerResponse>) => {
    const msg = ev.data;
    const entry = pending.get(msg.requestId);
    if (!entry) return;
    if (msg.type === "progress") {
      entry.onProgress?.(msg.stage, msg.percent);
      return;
    }
    pending.delete(msg.requestId);
    if (msg.type === "done") {
      entry.resolve(msg.parts);
    } else {
      entry.reject(new Error(msg.error));
    }
  };
  worker.onerror = (err) => {
    sharedWorker = null;
    worker.terminate();
    failAllPending(err.message || "STEP import worker crashed");
  };
  sharedWorker = worker;
  return worker;
}

export function disposeStepImportWorker(): void {
  if (sharedWorker) {
    sharedWorker.terminate();
    sharedWorker = null;
  }
  failAllPending("STEP import cancelled");
}

export async function importStepFileInWorker(
  file: File,
  onProgress?: (stage: StepImportStage, percent: number) => void
): Promise<ParsedMeshPart[]> {
  if (typeof Worker === "undefined") {
    throw new Error("STEP import requires Web Worker support in this browser");
  }
  onProgress?.("reading", 5);
  const buffer = await file.arrayBuffer();
  onProgress?.("reading", 12);

  const worker = getWorker();
  const requestId = ++reqSeq;
  return new Promise<ParsedMeshPart[]>((resolve, reject) => {
    pending.set(requestId, { resolve, reject, onProgress });
    const req: StepWorkerRequest = {
      type: "parse_step",
      requestId,
      filename: file.name,
      buffer,
    };
    worker.postMessage(req, [buffer]);
  });
}
