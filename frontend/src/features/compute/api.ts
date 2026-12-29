import { api, ApiError, buildApiUrl, buildAuthHeaders } from "../../api/client";
import type { ApiErrorPayload, DataResponse } from "../../types/api";
import type {
  ArtifactListDTO,
  BundleDTO,
  ComputeEnvPreset,
  ComputeMetricPoint,
  ComputeNodeDTO,
  ComputeNodeMemberDTO,
  CreateCondaEnvRequest,
  EnvOpProgressEvent,
  EnvOpState,
  JobDTO,
  JobLogsDTO,
  LogChunk,
  QueueEntry,
  SubmitJobRequest,
  UpdateWorkspaceBindingRequest,
  WorkspaceBindingDTO,
} from "./types";

const enc = encodeURIComponent;

async function parseFetchApiError(res: Response): Promise<ApiError> {
  const text = await res.text().catch(() => "");
  if (text) {
    try {
      const json = JSON.parse(text) as { error?: ApiErrorPayload; message?: string };
      if (json.error) {
        return new ApiError(res.status, json.error);
      }
      if (json.message) {
        return new ApiError(res.status, { code: "HTTP_ERROR", message: json.message });
      }
    } catch {
      // ignore non-JSON bodies
    }
  }
  return new ApiError(res.status, {
    code: res.status === 401 ? "UNAUTHORIZED" : res.status === 403 ? "FORBIDDEN" : "HTTP_ERROR",
    message: res.statusText || `HTTP ${res.status}`,
  });
}

function parseXHRApiError(xhr: XMLHttpRequest): ApiError {
  const text = typeof xhr.responseText === "string" ? xhr.responseText : "";
  if (text) {
    try {
      const json = JSON.parse(text) as { error?: ApiErrorPayload; message?: string };
      if (json.error) {
        return new ApiError(xhr.status, json.error);
      }
      if (json.message) {
        return new ApiError(xhr.status, { code: "HTTP_ERROR", message: json.message });
      }
    } catch {
      // ignore non-JSON bodies
    }
  }
  return new ApiError(xhr.status, {
    code: xhr.status === 503 ? "NODE_OFFLINE" : "HTTP_ERROR",
    message: xhr.statusText || `HTTP ${xhr.status}`,
  });
}

function triggerBlobDownload(blob: Blob, filename: string): void {
  const objectUrl = URL.createObjectURL(blob);
  const link = document.createElement("a");
  try {
    link.href = objectUrl;
    link.download = filename || "download";
    document.body.appendChild(link);
    link.click();
  } finally {
    link.remove();
    window.setTimeout(() => {
      URL.revokeObjectURL(objectUrl);
    }, 10_000);
  }
}

export interface JobLogStreamOptions {
  wsId: string;
  jobId: string;
  onChunk: (chunk: LogChunk) => void;
  onDone?: (payload: { job_id?: string; status?: string }) => void;
  onStateChange?: (state: "connecting" | "connected" | "disconnected" | "error") => void;
  onError?: (err: Error) => void;
}

export interface EnvOpStreamOptions {
  wsId: string;
  nodeId: string;
  opId: string;
  onEvent: (ev: EnvOpProgressEvent) => void;
  onDone?: (ev: EnvOpProgressEvent) => void;
  onError?: (err: Error) => void;
}

export const computeApi = {
  listNodes: (wsId: string) =>
    api.getList<ComputeNodeDTO>(`/api/v1/workspaces/${enc(wsId)}/compute/nodes`),

  getNode: (wsId: string, nodeId: string) =>
    api.getData<ComputeNodeDTO>(`/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}`),

  updateBinding: (wsId: string, nodeId: string, payload: UpdateWorkspaceBindingRequest) =>
    api.patchData<WorkspaceBindingDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/binding`,
      payload
    ),

  listNodeMembers: (wsId: string, nodeId: string) =>
    api.getList<ComputeNodeMemberDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/members`
    ),

  grantNodeMember: (wsId: string, nodeId: string, userId: string) =>
    api.postData<ComputeNodeMemberDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/members`,
      { user_id: userId }
    ),

  revokeNodeMember: (wsId: string, nodeId: string, userId: string) =>
    api.delete(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/members/${enc(userId)}`
    ),

  getNodeQueue: (wsId: string, nodeId: string) =>
    api.getList<QueueEntry>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/queue`
    ),

  listBundles: (wsId: string, nodeId: string) =>
    api.getList<BundleDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/bundles`
    ),

  uploadBundle: (
    wsId: string,
    nodeId: string,
    file: File,
    onProgress?: (percent: number) => void,
    signal?: AbortSignal
  ): Promise<BundleDTO> => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/bundles`
    );
    const headers = buildAuthHeaders({ "X-Bundle-Size": String(file.size) });
    const formData = new FormData();
    formData.append("file", file);

    return new Promise<BundleDTO>((resolve, reject) => {
      if (signal?.aborted) {
        reject(new DOMException("Upload aborted", "AbortError"));
        return;
      }

      const xhr = new XMLHttpRequest();
      xhr.open("POST", url, true);
      xhr.withCredentials = true;
      headers.forEach((value, key) => {
        if (key.toLowerCase() !== "content-type") {
          xhr.setRequestHeader(key, value);
        }
      });

      const onAbort = () => xhr.abort();
      signal?.addEventListener("abort", onAbort, { once: true });

      const cleanup = () => {
        signal?.removeEventListener("abort", onAbort);
      };

      if (xhr.upload && onProgress) {
        xhr.upload.onprogress = (ev) => {
          if (ev.lengthComputable && ev.total > 0) {
            onProgress(Math.min(100, Math.round((ev.loaded / ev.total) * 100)));
          }
        };
      }

      xhr.onload = () => {
        cleanup();
        if (xhr.status >= 200 && xhr.status < 300) {
          try {
            const parsed = JSON.parse(xhr.responseText) as DataResponse<BundleDTO>;
            onProgress?.(100);
            resolve(parsed.data);
          } catch {
            reject(
              new ApiError(xhr.status, {
                code: "INVALID_RESPONSE",
                message: "Invalid upload response",
              })
            );
          }
          return;
        }
        reject(parseXHRApiError(xhr));
      };

      xhr.onerror = () => {
        cleanup();
        reject(
          new ApiError(0, {
            code: "NETWORK_ERROR",
            message: "Network error during bundle upload",
          })
        );
      };

      xhr.onabort = () => {
        cleanup();
        reject(new DOMException("Upload aborted", "AbortError"));
      };

      xhr.send(formData);
    });
  },

  listJobs: (
    wsId: string,
    query?: { node_id?: string; status?: string; mine?: boolean; limit?: number; offset?: number }
  ) =>
    api.getList<JobDTO>(`/api/v1/workspaces/${enc(wsId)}/compute/jobs`, query),

  submitJob: (wsId: string, nodeId: string, payload: SubmitJobRequest) =>
    api.postData<JobDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/jobs`,
      payload
    ),

  getJob: (wsId: string, jobId: string) =>
    api.getData<JobDTO>(`/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}`),

  cancelJob: (wsId: string, jobId: string) =>
    api.postData<JobDTO>(`/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/cancel`),

  updateJobPriority: (wsId: string, jobId: string, priority: number) =>
    api.patchData<JobDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/priority`,
      { priority }
    ),

  getJobLogs: (wsId: string, jobId: string, query?: { tail_lines?: number; max_bytes?: number }) =>
    api.getData<JobLogsDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/logs`,
      query
    ),

  subscribeJobLogs: (options: JobLogStreamOptions): (() => void) => {
    const { wsId, jobId, onChunk, onDone, onStateChange, onError } = options;
    let disposed = false;
    let finished = false;
    let controller: AbortController | null = null;
    let reconnectTimer: number | null = null;
    let attempt = 0;

    const clearTimer = () => {
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
      }
    };

    const scheduleReconnect = () => {
      if (disposed || finished) return;
      onStateChange?.("disconnected");
      const delay = Math.min(1000 * 2 ** attempt, 15_000);
      attempt += 1;
      clearTimer();
      reconnectTimer = window.setTimeout(() => {
        void connect();
      }, delay);
    };

    const dispatch = (eventName: string, data: string) => {
      if (!data) return;
      if (eventName === "done") {
        finished = true;
        try {
          onDone?.(JSON.parse(data) as { job_id?: string; status?: string });
        } catch {
          onDone?.({});
        }
        return;
      }
      if (eventName === "log" || eventName === "message" || !eventName) {
        try {
          onChunk(JSON.parse(data) as LogChunk);
        } catch {
          // ignore malformed SSE chunk
        }
      }
    };

    const connect = async () => {
      if (disposed || finished) return;
      controller?.abort();
      controller = new AbortController();
      onStateChange?.("connecting");

      try {
        const res = await fetch(
          buildApiUrl(
            `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/logs/stream`
          ),
          {
            method: "GET",
            headers: buildAuthHeaders({
              Accept: "text/event-stream",
              "Cache-Control": "no-cache",
            }),
            credentials: "include",
            signal: controller.signal,
          }
        );

        if (!res.ok || !res.body) {
          const err = await parseFetchApiError(res);
          if (res.status === 401 || res.status === 403 || res.status === 404) {
            onStateChange?.("error");
            onError?.(err);
            return;
          }
          scheduleReconnect();
          return;
        }

        const contentType = (res.headers.get("content-type") || "").toLowerCase();
        if (!contentType.includes("text/event-stream")) {
          void res.body.cancel().catch(() => {});
          onStateChange?.("error");
          onError?.(
            new ApiError(502, {
              code: "INVALID_STREAM_TYPE",
              message: `Expected text/event-stream, got ${contentType || "unknown"}`,
            })
          );
          return;
        }

        attempt = 0;
        onStateChange?.("connected");

        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        let eventName = "";
        let dataLines: string[] = [];

        while (!disposed && !finished) {
          const { done, value } = await reader.read();
          if (done) break;

          buffer += decoder.decode(value, { stream: true });
          const lines = buffer.split(/\r?\n/);
          buffer = lines.pop() ?? "";

          for (const line of lines) {
            if (line === "") {
              if (dataLines.length > 0 || eventName) {
                dispatch(eventName, dataLines.join("\n"));
              }
              eventName = "";
              dataLines = [];
              continue;
            }
            if (line.startsWith(":")) continue;

            const colonIndex = line.indexOf(":");
            const field = colonIndex === -1 ? line : line.slice(0, colonIndex);
            let val = colonIndex === -1 ? "" : line.slice(colonIndex + 1);
            if (val.startsWith(" ")) val = val.slice(1);

            if (field === "event") eventName = val;
            else if (field === "data") dataLines.push(val);
          }
        }

        if (!disposed && !finished) {
          scheduleReconnect();
        }
      } catch (err) {
        if (disposed || finished || (err instanceof DOMException && err.name === "AbortError")) {
          return;
        }
        scheduleReconnect();
      }
    };

    void connect();

    return () => {
      disposed = true;
      clearTimer();
      controller?.abort();
      controller = null;
    };
  },

  listArtifacts: (wsId: string, jobId: string, path = "") =>
    api.getData<ArtifactListDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/artifacts`,
      path ? { path } : undefined
    ),

  fetchArtifactPreview: async (
    wsId: string,
    jobId: string,
    relPath: string,
    signal?: AbortSignal
  ): Promise<
    | { kind: "text"; text: string; contentType: string }
    | { kind: "image"; blob: Blob; contentType: string }
  > => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/artifacts/preview?path=${enc(relPath)}`
    );
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
      signal,
    });
    if (!res.ok) {
      throw await parseFetchApiError(res);
    }
    const contentType = (res.headers.get("content-type") || "").toLowerCase();
    if (contentType.startsWith("image/")) {
      return { kind: "image", blob: await res.blob(), contentType };
    }
    return { kind: "text", text: await res.text(), contentType };
  },

  downloadArtifact: async (
    wsId: string,
    jobId: string,
    relPath: string,
    fallbackName: string
  ): Promise<void> => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/artifacts/download?path=${enc(relPath)}`
    );
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
    });
    if (!res.ok) {
      throw await parseFetchApiError(res);
    }
    triggerBlobDownload(await res.blob(), fallbackName || "artifact");
  },

  downloadArtifactArchive: async (
    wsId: string,
    jobId: string,
    relPath: string,
    fallbackName: string
  ): Promise<void> => {
    const qs = relPath ? `?path=${enc(relPath)}` : "";
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/artifacts/archive${qs}`
    );
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
    });
    if (!res.ok) {
      throw await parseFetchApiError(res);
    }
    triggerBlobDownload(await res.blob(), fallbackName || `job-${jobId.slice(0, 8)}-artifacts.zip`);
  },

  getNodeMetrics: (
    wsId: string,
    nodeId: string,
    range: "15m" | "1h" | "6h" | "24h" | "7d" = "1h"
  ) =>
    api.getData<ComputeMetricPoint[]>(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/metrics`,
      { range }
    ),

  setNodeEnvsReadOnly: (
    wsId: string,
    nodeId: string,
    payload: { overrides?: Record<string, boolean>; set_all_readonly?: boolean }
  ) =>
    api.patchData<{ envs: ComputeEnvPreset[]; env_read_only_overrides: Record<string, boolean> }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/read-only`,
      payload
    ),

  rescanNodeEnvs: (wsId: string, nodeId: string) =>
    api.postData<{ envs: ComputeEnvPreset[]; conda_available: boolean; conda_bin: string }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/rescan`
    ),

  createCondaEnv: (wsId: string, nodeId: string, payload: CreateCondaEnvRequest) =>
    api.postData<EnvOpState>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/conda`,
      payload
    ),

  deleteCondaEnv: (wsId: string, nodeId: string, envId: string) =>
    api.delete(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/conda/${enc(envId)}`
    ),

  getEnvOp: (wsId: string, nodeId: string, opId: string) =>
    api.getData<EnvOpState>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/operations/${enc(opId)}`
    ),

  cancelEnvOp: (wsId: string, nodeId: string, opId: string) =>
    api.postData<{ ok?: boolean; cancelled?: boolean }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/operations/${enc(opId)}/cancel`
    ),

  subscribeEnvOp: (options: EnvOpStreamOptions): (() => void) => {
    const { wsId, nodeId, opId, onEvent, onDone, onError } = options;
    let disposed = false;
    let finished = false;
    const controller = new AbortController();

    const connect = async () => {
      try {
        const res = await fetch(
          buildApiUrl(
            `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/operations/${enc(opId)}/stream`
          ),
          {
            method: "GET",
            headers: buildAuthHeaders({
              Accept: "text/event-stream",
              "Cache-Control": "no-cache",
            }),
            credentials: "include",
            signal: controller.signal,
          }
        );
        if (!res.ok || !res.body) {
          onError?.(await parseFetchApiError(res));
          return;
        }
        const contentType = (res.headers.get("content-type") || "").toLowerCase();
        if (!contentType.includes("text/event-stream")) {
          void res.body.cancel().catch(() => {});
          onError?.(
            new ApiError(502, {
              code: "INVALID_STREAM_TYPE",
              message: `Expected text/event-stream, got ${contentType || "unknown"}`,
            })
          );
          return;
        }
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        let eventName = "";
        let dataLines: string[] = [];

        const dispatch = (name: string, data: string) => {
          if (!data) return;
          try {
            const parsed = JSON.parse(data) as EnvOpProgressEvent;
            if (name === "done") {
              finished = true;
              onDone?.(parsed);
            } else {
              onEvent(parsed);
            }
          } catch {
            // ignore malformed event
          }
        };

        while (!disposed && !finished) {
          const { done, value } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const lines = buffer.split(/\r?\n/);
          buffer = lines.pop() ?? "";
          for (const line of lines) {
            if (line === "") {
              if (dataLines.length > 0 || eventName) {
                dispatch(eventName, dataLines.join("\n"));
              }
              eventName = "";
              dataLines = [];
              continue;
            }
            if (line.startsWith(":")) continue;
            const idx = line.indexOf(":");
            const field = idx === -1 ? line : line.slice(0, idx);
            let val = idx === -1 ? "" : line.slice(idx + 1);
            if (val.startsWith(" ")) val = val.slice(1);
            if (field === "event") eventName = val;
            else if (field === "data") dataLines.push(val);
          }
        }
      } catch (err) {
        if (disposed || finished || (err instanceof DOMException && err.name === "AbortError")) {
          return;
        }
        onError?.(err instanceof Error ? err : new Error("stream error"));
      }
    };

    void connect();
    return () => {
      disposed = true;
      controller.abort();
    };
  },
};
