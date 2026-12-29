import { parse3mfToPreview, parseGcodeToPreview } from "./gcodeParser";
import { slicePlate } from "./slicerCore";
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

let activeWorker: Worker | null = null;
let reqCounter = 0;

export function cancelBrowserSlice(): void {
  if (activeWorker) {
    activeWorker.terminate();
    activeWorker = null;
  }
}

export function sliceWithBrowserEngine(
  input: SlicePlateInput,
  onProgress?: (p: SliceProgress) => void
): Promise<PlateSliceOutput> {
  // Fallback cleanly if Worker constructor is unavailable (e.g. unit test environments)
  if (typeof Worker === "undefined") {
    return Promise.resolve(slicePlate(input, onProgress));
  }

  cancelBrowserSlice();
  const worker = new Worker(new URL("./slice.worker.ts", import.meta.url), {
    type: "module",
  });
  activeWorker = worker;
  const requestId = ++reqCounter;

  return new Promise<PlateSliceOutput>((resolve, reject) => {
    worker.onmessage = (ev: MessageEvent<SlicerWorkerResponse>) => {
      const msg = ev.data;
      if (msg.requestId !== requestId) return;
      if (msg.type === "progress") {
        onProgress?.(msg.progress);
      } else if (msg.type === "done") {
        if (activeWorker === worker) activeWorker = null;
        worker.terminate();
        resolve(msg.result);
      } else if (msg.type === "error") {
        if (activeWorker === worker) activeWorker = null;
        worker.terminate();
        reject(new Error(msg.error));
      }
    };
    worker.onerror = (err) => {
      if (activeWorker === worker) activeWorker = null;
      worker.terminate();
      reject(new Error(err.message || "Browser slicer worker crashed"));
    };

    const req: SlicerWorkerRequest = {
      type: "slice",
      requestId,
      payload: input,
    };
    worker.postMessage(req);
  });
}

export async function sliceWithExternalWorker(opts: {
  worker: SlicerWorkerDTO;
  wsId: string;
  file: File;
  printer: PrinterProfile;
  filaments: FilamentProfile[];
  process: ProcessProfile;
  plateIndex: number;
  proxySliceFn: (wsId: string, workerId: string, fd: FormData) => Promise<Response>;
  directToken?: string;
}): Promise<PlateSliceOutput> {
  const { worker, wsId, file, printer, filaments, process, plateIndex, proxySliceFn, directToken } = opts;

  const fd = new FormData();
  fd.append("file", file, file.name);
  fd.append("brand", printer.brand);
  fd.append("model", printer.modelId);
  fd.append(
    "settings",
    JSON.stringify({
      printer,
      filaments,
      process,
      plateIndex,
    })
  );

  let resp: Response;
  if (worker.mode === "browser_direct") {
    const headers: Record<string, string> = {};
    if (directToken) headers.Authorization = `Bearer ${directToken}`;
    const url = `${worker.endpoint_url.replace(/\/+$/, "")}/slice`;
    resp = await fetch(url, { method: "POST", body: fd, headers });
  } else {
    resp = await proxySliceFn(wsId, worker.id, fd);
  }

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

  if (cd.includes(".3mf") || ct.includes("3dmanufacturing") || (buf.length >= 2 && buf[0] === 0x50 && buf[1] === 0x4b)) {
    return parse3mfToPreview(buf, plateIndex, filaments, printer.bedWidth, printer.bedDepth);
  }

  const text = new TextDecoder("utf-8").decode(buf);
  return parseGcodeToPreview(text, filaments, printer.bedWidth, printer.bedDepth, plateIndex);
}
