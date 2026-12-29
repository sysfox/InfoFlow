declare module "occt-import-js" {
  import type { OcctReadResult } from "./meshLoader";

  export interface OcctImportOptions {
    linearUnit?: "millimeter" | "centimeter" | "meter" | "inch" | "foot";
    linearDeflectionType?: "bounding_box_ratio" | "absolute_value";
    linearDeflection?: number;
    angularDeflection?: number;
  }

  export interface OcctInstance {
    ReadStepFile(buffer: Uint8Array, params?: OcctImportOptions | null): OcctReadResult;
  }

  export interface OcctInitParams {
    wasmBinary?: Uint8Array | ArrayBuffer;
    locateFile?: (path: string, scriptDirectory?: string) => string;
  }

  export default function occtimportjs(params?: OcctInitParams): Promise<OcctInstance>;
}
