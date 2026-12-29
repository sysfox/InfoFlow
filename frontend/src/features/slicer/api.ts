import { api, buildApiUrl, buildAuthHeaders } from "../../api/client";
import type { SlicerPresetDTO, SlicerWorkerDTO, SlicerWorkerHealthResponse } from "./engine/types";

const enc = encodeURIComponent;

export const slicerApi = {
  listPresets: (wsId: string, params?: { kind?: "printer" | "filament" | "process"; brand?: string }) =>
    api.getData<SlicerPresetDTO[]>(`/api/v1/workspaces/${enc(wsId)}/slicer/presets`, params),

  createPreset: (
    wsId: string,
    payload: {
      kind: "printer" | "filament" | "process";
      brand?: string;
      name: string;
      base_id?: string;
      settings: Record<string, unknown>;
      is_default?: boolean;
    }
  ) => api.postData<SlicerPresetDTO>(`/api/v1/workspaces/${enc(wsId)}/slicer/presets`, payload),

  updatePreset: (
    wsId: string,
    presetId: string,
    payload: {
      brand?: string;
      name?: string;
      base_id?: string;
      settings?: Record<string, unknown>;
      is_default?: boolean;
    }
  ) => api.patchData<SlicerPresetDTO>(`/api/v1/workspaces/${enc(wsId)}/slicer/presets/${enc(presetId)}`, payload),

  deletePreset: (wsId: string, presetId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/slicer/presets/${enc(presetId)}`),

  listWorkers: (wsId: string) =>
    api.getData<SlicerWorkerDTO[]>(`/api/v1/workspaces/${enc(wsId)}/slicer/workers`),

  createWorker: (
    wsId: string,
    payload: {
      name: string;
      mode: "remote_proxy" | "browser_direct";
      endpoint_url: string;
      auth_token?: string;
      is_default?: boolean;
      enabled?: boolean;
    }
  ) => api.postData<SlicerWorkerDTO>(`/api/v1/workspaces/${enc(wsId)}/slicer/workers`, payload),

  updateWorker: (
    wsId: string,
    workerId: string,
    payload: {
      name?: string;
      mode?: "remote_proxy" | "browser_direct";
      endpoint_url?: string;
      auth_token?: string;
      clear_auth_token?: boolean;
      is_default?: boolean;
      enabled?: boolean;
    }
  ) => api.patchData<SlicerWorkerDTO>(`/api/v1/workspaces/${enc(wsId)}/slicer/workers/${enc(workerId)}`, payload),

  deleteWorker: (wsId: string, workerId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/slicer/workers/${enc(workerId)}`),

  checkWorkerHealth: (wsId: string, workerId: string) =>
    api.postData<SlicerWorkerHealthResponse>(
      `/api/v1/workspaces/${enc(wsId)}/slicer/workers/${enc(workerId)}/health`
    ),

  proxySlice: (wsId: string, workerId: string, formData: FormData) =>
    fetch(buildApiUrl(`/api/v1/workspaces/${enc(wsId)}/slicer/workers/${enc(workerId)}/slice`), {
      method: "POST",
      headers: buildAuthHeaders(),
      credentials: "include",
      body: formData,
    }),
};
