import { unzipSync, type Unzipped } from "fflate";

export const MAX_3MF_ENTRY_BYTES = 256 * 1024 * 1024;
export const MAX_3MF_TOTAL_BYTES = 256 * 1024 * 1024;

export function safeUnzip3mf(
  data: Uint8Array,
  limits: { maxEntryBytes?: number; maxTotalBytes?: number } = {}
): Unzipped {
  const maxEntry = limits.maxEntryBytes ?? MAX_3MF_ENTRY_BYTES;
  const maxTotal = limits.maxTotalBytes ?? MAX_3MF_TOTAL_BYTES;
  let total = 0;
  return unzipSync(data, {
    filter(file) {
      const size = file.originalSize ?? 0;
      if (size > maxEntry) {
        throw new Error(`3MF entry "${file.name}" exceeds maximum uncompressed size`);
      }
      total += size;
      if (total > maxTotal) {
        throw new Error("3MF archive exceeds maximum total uncompressed size");
      }
      return true;
    },
  });
}
