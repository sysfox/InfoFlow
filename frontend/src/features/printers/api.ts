import { api, buildApiUrl, buildAuthHeaders } from "../../api/client";
import { buildWsUrl } from "../nodes/api";
import type {
  AmsMapping2Entry,
  CreatePrinterInput,
  DiscoveredPrinter,
  ManagedPrinter,
  MaterialMapping,
  PrinterBrand,
  PrinterFileEntry,
  PrintersListResponse,
  PrinterStatusResponse,
  PrinterUploadResult,
  PrintOptions,
  UpdatePrinterInput,
} from "./types";

const enc = encodeURIComponent;

async function fetchBinaryWithAuth(url: string): Promise<Blob> {
  const res = await fetch(url, {
    method: "GET",
    headers: buildAuthHeaders(),
    credentials: "include",
  });
  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`;
    const text = await res.text().catch(() => "");
    if (text) {
      try {
        const parsed = JSON.parse(text) as { error?: { message?: string }; message?: string };
        message = parsed.error?.message || parsed.message || message;
      } catch {
        // ignore non-JSON
      }
    }
    throw new Error(message);
  }
  return res.blob();
}

export const printersApi = {
  list: (wsId: string, query?: { node_id?: string; brand?: PrinterBrand | ""; q?: string; refresh?: boolean }) =>
    api.get<PrintersListResponse>(`/api/v1/workspaces/${enc(wsId)}/printers`, {
      node_id: query?.node_id,
      brand: query?.brand,
      q: query?.q,
      refresh: query?.refresh ? "1" : undefined,
    }),

  discover: (wsId: string, payload: { node_id: string; timeout_sec?: number; brand?: string }) =>
    api.postData<{ printers: DiscoveredPrinter[] }>(`/api/v1/workspaces/${enc(wsId)}/printers/discover`, payload),

  create: (wsId: string, payload: CreatePrinterInput) =>
    api.postData<ManagedPrinter>(`/api/v1/workspaces/${enc(wsId)}/printers`, payload),

  get: (wsId: string, printerId: string) =>
    api.getData<ManagedPrinter>(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}`),

  update: (wsId: string, printerId: string, payload: UpdatePrinterInput) =>
    api.patchData<ManagedPrinter>(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}`, payload),

  remove: (wsId: string, printerId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}`),

  status: (wsId: string, printerId: string, opts?: { includeRaw?: boolean; forcePushall?: boolean }) =>
    api.getData<PrinterStatusResponse>(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/status`, {
      include_raw: opts?.includeRaw ? "1" : undefined,
      force_pushall: opts?.forcePushall ? "1" : undefined,
    }),

  connect: (wsId: string, printerId: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/connect`),

  disconnect: (wsId: string, printerId: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/disconnect`),

  command: (wsId: string, printerId: string, action: string, params: Record<string, unknown> = {}) =>
    api.postData<Record<string, unknown>>(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/command`, {
      action,
      params,
    }),

  listFiles: (wsId: string, printerId: string, dir = "/") =>
    api.getData<{ dir: string; files: PrinterFileEntry[] }>(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files`,
      { dir }
    ),

  fetchThumbnailBlob: (wsId: string, printerId: string, filename: string) =>
    fetchBinaryWithAuth(
      buildApiUrl(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files/thumbnail?filename=${enc(filename)}`)
    ),

  uploadFile: (
    wsId: string,
    printerId: string,
    file: File,
    opts?: {
      filename?: string;
      options?: PrintOptions;
      materialMappings?: MaterialMapping[];
      amsMapping2?: AmsMapping2Entry[];
    }
  ) => {
    const fd = new FormData();
    fd.append("file", file);
    if (opts?.filename) fd.append("filename", opts.filename);
    if (opts?.options) fd.append("options", JSON.stringify(opts.options));
    if (opts?.materialMappings?.length) fd.append("material_mappings", JSON.stringify(opts.materialMappings));
    if (opts?.amsMapping2?.length) fd.append("ams_mapping2", JSON.stringify(opts.amsMapping2));
    return api.upload<PrinterUploadResult>(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files/upload`,
      fd
    );
  },

  inspect3mf: (wsId: string, printerId: string, file: File) => {
    const fd = new FormData();
    fd.append("file", file);
    fd.append("filename", file.name);
    return api.upload<PrinterUploadResult>(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files/inspect-3mf`,
      fd
    );
  },

  startPrint: (
    wsId: string,
    printerId: string,
    payload: {
      filename: string;
      options?: PrintOptions;
      md5?: string;
      material_mappings?: MaterialMapping[];
      ams_mapping2?: AmsMapping2Entry[];
    }
  ) => api.postData(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files/print`, payload),

  deleteFile: (wsId: string, printerId: string, path: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/files`, { path }),

  downloadTimelapse: async (wsId: string, printerId: string, filename: string) => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/timelapses/download?filename=${enc(filename)}`
    );
    const blob = await fetchBinaryWithAuth(url);
    const objectUrl = URL.createObjectURL(blob);
    const link = document.createElement("a");
    try {
      link.href = objectUrl;
      link.download = filename.split("/").pop() || "timelapse.avi";
      document.body.appendChild(link);
      link.click();
    } finally {
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(objectUrl), 10_000);
    }
  },

  fetchCameraSnapshot: async (
    wsId: string,
    printerId: string
  ): Promise<{ blob?: Blob; unsupported?: boolean; cameraInfo?: Record<string, unknown> }> => {
    const url = buildApiUrl(`/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/camera/snapshot`);
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
    });
    if (!res.ok) {
      let msg = res.statusText || `HTTP ${res.status}`;
      const text = await res.text().catch(() => "");
      if (text) {
        try {
          const parsed = JSON.parse(text) as { error?: { message?: string }; message?: string };
          msg = parsed.error?.message || parsed.message || msg;
        } catch {
          // ignore
        }
      }
      throw new Error(msg);
    }
    const ct = res.headers.get("Content-Type") || "";
    if (ct.includes("application/json")) {
      const json = (await res.json()) as {
        data?: { unsupported_snapshot?: boolean; camera_info?: Record<string, unknown> };
      };
      return {
        unsupported: Boolean(json.data?.unsupported_snapshot),
        cameraInfo: json.data?.camera_info,
      };
    }
    return { blob: await res.blob() };
  },

  createCameraTicket: (wsId: string, printerId: string) =>
    api.postData<{ ticket: string; expires_in: number }>(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/camera/ticket`
    ),

  cameraWsUrl: (wsId: string, printerId: string, ticket: string, fps = 5) =>
    buildWsUrl(
      `/api/v1/workspaces/${enc(wsId)}/printers/${enc(printerId)}/camera/ws?ticket=${enc(ticket)}&fps=${enc(String(fps))}`
    ),

  loadHmsCatalog: (wsId: string, payload: { node_id: string; json_str: string; lang: string }) =>
    api.postData<{ loaded: number; total: number }>(`/api/v1/workspaces/${enc(wsId)}/printers/hms/load`, payload),

  decodeHms: (wsId: string, payload: { node_id: string; ecode?: string; attr?: number; code?: number }) =>
    api.postData<{ alert: { ecode: string; module: string; severity: string; description?: string | null } }>(
      `/api/v1/workspaces/${enc(wsId)}/printers/hms/decode`,
      payload
    ),

  bambuCloud: <T = Record<string, unknown>>(
    wsId: string,
    payload: {
      node_id: string;
      action: string;
      region?: "china" | "global";
      base_url?: string;
      token?: string;
      params?: Record<string, unknown>;
    }
  ) => api.postData<T>(`/api/v1/workspaces/${enc(wsId)}/printers/cloud/bambu`, payload),

  flashforgeCloud: <T = Record<string, unknown>>(
    wsId: string,
    payload: {
      node_id: string;
      action: string;
      base_url?: string;
      token?: string;
      params?: Record<string, unknown>;
    }
  ) => api.postData<T>(`/api/v1/workspaces/${enc(wsId)}/printers/cloud/flashforge`, payload),
};
