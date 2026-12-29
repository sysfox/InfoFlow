import { parse3mfToPreview, parseGcodeToPreview } from "./gcodeParser";
import { slicePlate } from "./slicerCore";
import type { FilamentProfile, PlateSliceOutput, SlicePlateInput, SliceProgress } from "./types";

export type SlicerWorkerRequest =
  | { type: "slice"; requestId: number; payload: SlicePlateInput }
  | {
      type: "parse_gcode";
      requestId: number;
      payload: {
        gcodeText: string;
        filaments: FilamentProfile[];
        bedWidth: number;
        bedDepth: number;
        plateIndex: number;
      };
    }
  | {
      type: "parse_3mf";
      requestId: number;
      payload: {
        bytes: Uint8Array;
        filaments: FilamentProfile[];
        bedWidth: number;
        bedDepth: number;
        plateIndex: number;
      };
    };

export type SlicerWorkerResponse =
  | { type: "progress"; requestId: number; progress: SliceProgress }
  | { type: "done"; requestId: number; result: PlateSliceOutput }
  | { type: "error"; requestId: number; error: string };

const ctx = self as unknown as {
  onmessage: ((ev: MessageEvent<SlicerWorkerRequest>) => void) | null;
  postMessage: (msg: SlicerWorkerResponse, transfer?: Transferable[]) => void;
};

ctx.onmessage = (ev: MessageEvent<SlicerWorkerRequest>) => {
  const msg = ev.data;
  try {
    if (msg.type === "slice") {
      const result = slicePlate(msg.payload, (progress) => {
        ctx.postMessage({ type: "progress", requestId: msg.requestId, progress });
      });
      const transfer: Transferable[] = [
        result.preview.positions.buffer,
        result.preview.lineTypes.buffer,
        result.preview.filamentSlots.buffer,
        result.preview.speeds.buffer,
        result.preview.layerOffsets.buffer,
        result.preview.layerZ.buffer,
      ];
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, transfer);
      return;
    }

    if (msg.type === "parse_gcode") {
      const result = parseGcodeToPreview(
        msg.payload.gcodeText,
        msg.payload.filaments,
        msg.payload.bedWidth,
        msg.payload.bedDepth,
        msg.payload.plateIndex
      );
      const transfer: Transferable[] = [
        result.preview.positions.buffer,
        result.preview.lineTypes.buffer,
        result.preview.filamentSlots.buffer,
        result.preview.speeds.buffer,
        result.preview.layerOffsets.buffer,
        result.preview.layerZ.buffer,
      ];
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, transfer);
      return;
    }

    if (msg.type === "parse_3mf") {
      const result = parse3mfToPreview(
        msg.payload.bytes,
        msg.payload.plateIndex,
        msg.payload.filaments,
        msg.payload.bedWidth,
        msg.payload.bedDepth
      );
      const transfer: Transferable[] = [
        result.preview.positions.buffer,
        result.preview.lineTypes.buffer,
        result.preview.filamentSlots.buffer,
        result.preview.speeds.buffer,
        result.preview.layerOffsets.buffer,
        result.preview.layerZ.buffer,
      ];
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, transfer);
    }
  } catch (err) {
    ctx.postMessage({
      type: "error",
      requestId: msg.requestId,
      error: err instanceof Error ? err.message : String(err),
    });
  }
};
