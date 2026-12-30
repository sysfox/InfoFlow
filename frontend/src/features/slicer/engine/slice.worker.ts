import { parse3mfToPreview, parseGcodeToPreview } from "./gcodeParser";
import { writeGcodeFromBuffers } from "./gcodeWriter";
import {
  sliceLayerRange,
  slicePlate,
  type LayerChunkResult,
  type PreparedPlateContext,
} from "./slicerCore";
import { packageBambu3mf, packageFlashForgeOutput } from "./threemfPackager";
import type {
  FilamentProfile,
  PlateSliceOutput,
  PrinterProfile,
  ProcessProfile,
  SlicePlateInput,
  SliceProgress,
} from "./types";

export type SlicerWorkerRequest =
  | { type: "slice"; requestId: number; payload: SlicePlateInput }
  | {
      type: "slice_range";
      requestId: number;
      payload: {
        ctx: PreparedPlateContext;
        startLayer: number;
        endLayer: number;
      };
    }
  | {
      type: "package";
      requestId: number;
      payload: {
        plate: PlateSliceOutput;
        printer: PrinterProfile;
        filaments: FilamentProfile[];
        process: ProcessProfile;
        targetBrand?: string;
        thumbnailPng?: Uint8Array;
      };
    }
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
  | { type: "done_range"; requestId: number; chunk: LayerChunkResult }
  | {
      type: "done_package";
      requestId: number;
      data: Uint8Array;
      ext: ".gcode" | ".gcode.3mf";
      mime: string;
      gcode: string;
    }
  | { type: "error"; requestId: number; error: string };

const ctx = self as unknown as {
  onmessage: ((ev: MessageEvent<SlicerWorkerRequest>) => void) | null;
  postMessage: (msg: SlicerWorkerResponse, transfer?: Transferable[]) => void;
};

function previewTransfers(result: PlateSliceOutput): Transferable[] {
  const list: Transferable[] = [
    result.preview.positions.buffer,
    result.preview.lineTypes.buffer,
    result.preview.filamentSlots.buffer,
    result.preview.speeds.buffer,
    result.preview.layerOffsets.buffer,
    result.preview.layerZ.buffer,
  ];
  if (result.preview.layerHeights) list.push(result.preview.layerHeights.buffer);
  if (result.preview.objectIndices) list.push(result.preview.objectIndices.buffer);
  const ext = result.preview as typeof result.preview & { segmentFlags?: Uint8Array };
  if (ext.segmentFlags) list.push(ext.segmentFlags.buffer);
  return list;
}

ctx.onmessage = (ev: MessageEvent<SlicerWorkerRequest>) => {
  const msg = ev.data;
  try {
    if (msg.type === "slice") {
      const result = slicePlate(msg.payload, (progress) => {
        ctx.postMessage({ type: "progress", requestId: msg.requestId, progress });
      });
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, previewTransfers(result));
      return;
    }

    if (msg.type === "slice_range") {
      const chunk = sliceLayerRange(
        msg.payload.ctx,
        msg.payload.startLayer,
        msg.payload.endLayer,
        (progress) => {
          ctx.postMessage({ type: "progress", requestId: msg.requestId, progress });
        }
      );
      const transfer: Transferable[] = [
        chunk.positions.buffer,
        chunk.lineTypes.buffer,
        chunk.filamentSlots.buffer,
        chunk.speeds.buffer,
        chunk.objectIndices.buffer,
        chunk.segmentFlags.buffer,
        chunk.localOffsets.buffer,
      ];
      ctx.postMessage({ type: "done_range", requestId: msg.requestId, chunk }, transfer);
      return;
    }

    if (msg.type === "package") {
      const { plate, printer, filaments, process, targetBrand, thumbnailPng } = msg.payload;
      let gcode = plate.gcode;
      if (!gcode) {
        gcode = writeGcodeFromBuffers({
          preview: plate.preview,
          objectsMeta: plate.objectsMeta,
          printer,
          filaments,
          process,
          estimatedSeconds: plate.stats.estimatedSeconds,
          totalFilamentLengthMm: plate.stats.filamentLengthMm,
          totalFilamentWeightG: plate.stats.filamentWeightG,
          thumbnailPng,
        });
      }
      const hydrated: PlateSliceOutput = { ...plate, gcode };
      const thumbs = new Map<number, Uint8Array>();
      if (thumbnailPng) thumbs.set(plate.plateIndex, thumbnailPng);

      let data: Uint8Array;
      let ext: ".gcode" | ".gcode.3mf" = ".gcode.3mf";
      let mime = "application/vnd.ms-package.3dmanufacturing-3dmodel+xml";
      if ((targetBrand ?? printer.brand) === "flashforge") {
        const out = packageFlashForgeOutput(hydrated, printer, filaments, process, thumbs);
        data = out.data;
        ext = out.filenameExt;
        mime = out.mime;
      } else {
        data = packageBambu3mf([hydrated], printer, filaments, process, thumbs);
      }
      ctx.postMessage(
        { type: "done_package", requestId: msg.requestId, data, ext, mime, gcode },
        [data.buffer]
      );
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
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, previewTransfers(result));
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
      result.rawArchive = undefined;
      ctx.postMessage({ type: "done", requestId: msg.requestId, result }, previewTransfers(result));
    }
  } catch (err) {
    ctx.postMessage({
      type: "error",
      requestId: msg.requestId,
      error: err instanceof Error ? err.message : String(err),
    });
  }
};
