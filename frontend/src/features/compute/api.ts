import { api, ApiError, buildApiUrl, buildAuthHeaders } from "../../api/client";
import type { ApiErrorPayload, DataResponse } from "../../types/api";
import type {
  ArtifactListDTO,
  BundleDTO,
  CompleteBundlePart,
  CompleteBundleRequest,
  ComputeEnvPreset,
  ComputeMetricPoint,
  ComputeNodeDTO,
  ComputeNodeMemberDTO,
  CreateCondaEnvRequest,
  EnvOpProgressEvent,
  EnvOpState,
  EnvPackagesDTO,
  InitBundleRequest,
  InitBundleResponse,
  JobDTO,
  JobLogsDTO,
  LogChunk,
  QueueEntry,
  SubmitJobRequest,
  UpdateWorkspaceBindingRequest,
  WorkspaceBindingDTO,
  WorkspaceBundlesResponse,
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

export const DEFAULT_MULTIPART_PART_SIZE = 16 * 1024 * 1024;
export const MULTIPART_CONCURRENCY = 3;

export async function computeFileSha256Hex(file: Blob): Promise<string> {
  const buffer = await file.arrayBuffer();
  const digest = await crypto.subtle.digest("SHA-256", buffer);
  const bytes = new Uint8Array(digest);
  let hex = "";
  for (let i = 0; i < bytes.length; i += 1) {
    hex += bytes[i].toString(16).padStart(2, "0");
  }
  return hex;
}

export function inferBundleContentType(filename: string): string {
  const lower = filename.trim().toLowerCase();
  if (lower.endsWith(".tar.gz") || lower.endsWith(".tgz")) return "application/gzip";
  if (lower.endsWith(".tar")) return "application/x-tar";
  if (lower.endsWith(".zip")) return "application/zip";
  return "application/octet-stream";
}

function parseS3ErrorMessage(xhr: XMLHttpRequest): string {
  const text = typeof xhr.responseText === "string" ? xhr.responseText : "";
  if (text) {
    const codeMatch = text.match(/<Code>\s*([^<]+?)\s*<\/Code>/i);
    const msgMatch = text.match(/<Message>\s*([^<]+?)\s*<\/Message>/i);
    if (codeMatch && msgMatch) {
      return `${codeMatch[1]}: ${msgMatch[1]}`;
    }
    if (msgMatch) return msgMatch[1];
    if (codeMatch) return codeMatch[1];
  }
  return xhr.statusText || `Direct upload failed (HTTP ${xhr.status})`;
}

function xhrPutPresigned(
  url: string,
  body: Blob,
  contentType?: string,
  onProgress?: (loaded: number) => void,
  signal?: AbortSignal
): Promise<{ etag: string }> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException("Upload aborted", "AbortError"));
      return;
    }

    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url, true);
    xhr.withCredentials = false;
    if (contentType) {
      xhr.setRequestHeader("Content-Type", contentType);
    }

    const onAbort = () => xhr.abort();
    signal?.addEventListener("abort", onAbort, { once: true });

    const cleanup = () => {
      signal?.removeEventListener("abort", onAbort);
    };

    if (xhr.upload && onProgress) {
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable) {
          onProgress(ev.loaded);
        }
      };
    }

    xhr.onload = () => {
      cleanup();
      if (xhr.status >= 200 && xhr.status < 300) {
        onProgress?.(body.size);
        const etag = xhr.getResponseHeader("ETag") || xhr.getResponseHeader("etag") || "";
        resolve({ etag });
        return;
      }
      reject(
        new ApiError(xhr.status, {
          code: "UPLOAD_FAILED",
          message: parseS3ErrorMessage(xhr),
        })
      );
    };

    xhr.onerror = () => {
      cleanup();
      reject(
        new ApiError(0, {
          code: "NETWORK_ERROR",
          message: "Network error during direct object upload",
        })
      );
    };

    xhr.onabort = () => {
      cleanup();
      reject(new DOMException("Upload aborted", "AbortError"));
    };

    xhr.send(body);
  });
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
  onStateChange?: (state: "connecting" | "connected" | "reconnecting" | "error") => void;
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

  updateNodeConfig: (
    wsId: string,
    nodeId: string,
    payload: { global_max_concurrency: number }
  ) =>
    api.patchData<{ global_max_concurrency: number }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/config`,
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

  listWorkspaceBundles: (wsId: string, nodeId?: string) =>
    api.getData<WorkspaceBundlesResponse>(
      `/api/v1/workspaces/${enc(wsId)}/compute/bundles`,
      nodeId ? { node_id: nodeId } : undefined
    ),

  initS3Bundle: (wsId: string, payload: InitBundleRequest) =>
    api.postData<InitBundleResponse>(
      `/api/v1/workspaces/${enc(wsId)}/compute/bundles/init`,
      payload
    ),

  completeS3Bundle: (wsId: string, bundleId: string, payload?: CompleteBundleRequest) =>
    api.postData<BundleDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/bundles/${enc(bundleId)}/complete`,
      payload ?? {}
    ),

  deleteWorkspaceBundle: (wsId: string, bundleId: string) =>
    api.delete<{ deleted: boolean; id: string }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/bundles/${enc(bundleId)}`
    ),

  retryArtifactArchive: (wsId: string, jobId: string) =>
    api.postData<{ status: string }>(
      `/api/v1/workspaces/${enc(wsId)}/compute/jobs/${enc(jobId)}/artifacts/archive/retry`
    ),

  uploadBundleDirect: async (
    wsId: string,
    file: File,
    options?: {
      onProgress?: (percent: number) => void;
      onStage?: (stage: "hashing" | "uploading" | "completing") => void;
      signal?: AbortSignal;
      sha256?: string;
      concurrency?: number;
    }
  ): Promise<BundleDTO> => {
    const { onProgress, onStage, signal, concurrency = MULTIPART_CONCURRENCY } = options ?? {};
    if (signal?.aborted) {
      throw new DOMException("Upload aborted", "AbortError");
    }

    onStage?.("hashing");
    const sha256 = options?.sha256 ?? (await computeFileSha256Hex(file));
    if (signal?.aborted) {
      throw new DOMException("Upload aborted", "AbortError");
    }

    const requestedContentType = inferBundleContentType(file.name);
    const initRes = await computeApi.initS3Bundle(wsId, {
      filename: file.name,
      size_bytes: file.size,
      sha256,
      content_type: requestedContentType,
    });

    const bundleId = initRes.bundle.id;
    const totalBytes = Math.max(file.size, 1);

    try {
      onStage?.("uploading");
      if (initRes.mode === "single") {
        if (!initRes.upload_url) {
          throw new ApiError(502, {
            code: "INVALID_RESPONSE",
            message: "Missing presigned upload URL",
          });
        }
        const uploadContentType = initRes.content_type?.trim() || requestedContentType;
        await xhrPutPresigned(
          initRes.upload_url,
          file,
          uploadContentType,
          (loaded) => {
            onProgress?.(Math.min(100, Math.round((loaded / totalBytes) * 100)));
          },
          signal
        );
        onStage?.("completing");
        const completed = await computeApi.completeS3Bundle(wsId, bundleId, {});
        onProgress?.(100);
        return completed;
      }

      const parts = initRes.parts ?? [];
      if (parts.length === 0) {
        throw new ApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Missing multipart upload URLs",
        });
      }
      const partSize = initRes.part_size && initRes.part_size > 0
        ? initRes.part_size
        : DEFAULT_MULTIPART_PART_SIZE;

      const partLoaded = new Map<number, number>();
      const completedParts: CompleteBundlePart[] = [];
      let nextIdx = 0;
      const workerCount = Math.max(1, Math.min(concurrency, parts.length));

      const reportAggregate = () => {
        if (!onProgress) return;
        let sum = 0;
        for (const v of partLoaded.values()) sum += v;
        onProgress(Math.min(100, Math.round((sum / totalBytes) * 100)));
      };

      const runWorker = async () => {
        while (nextIdx < parts.length) {
          if (signal?.aborted) {
            throw new DOMException("Upload aborted", "AbortError");
          }
          const idx = nextIdx;
          nextIdx += 1;
          const part = parts[idx];
          const start = (part.part_number - 1) * partSize;
          const end = Math.min(file.size, start + partSize);
          const slice = file.slice(start, end);
          const { etag } = await xhrPutPresigned(
            part.upload_url,
            slice,
            undefined,
            (loaded) => {
              partLoaded.set(part.part_number, loaded);
              reportAggregate();
            },
            signal
          );
          completedParts.push({ part_number: part.part_number, etag });
        }
      };

      const workers = Array.from({ length: workerCount }, () => runWorker());
      await Promise.all(workers);

      completedParts.sort((a, b) => a.part_number - b.part_number);
      onStage?.("completing");
      const completed = await computeApi.completeS3Bundle(wsId, bundleId, {
        ...(initRes.upload_id ? { upload_id: initRes.upload_id } : {}),
        parts: completedParts,
      });
      onProgress?.(100);
      return completed;
    } catch (err) {
      void computeApi.deleteWorkspaceBundle(wsId, bundleId).catch(() => {});
      throw err;
    }
  },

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

  getNodeEnvPackages: (
    wsId: string,
    nodeId: string,
    envId: string,
    options?: { bundleId?: string; workingSubdir?: string }
  ) => {
    const params = new URLSearchParams({ env_id: envId });
    if (options?.bundleId) params.set("bundle_id", options.bundleId);
    if (options?.workingSubdir) params.set("working_subdir", options.workingSubdir);
    return api.getData<EnvPackagesDTO>(
      `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/packages?${params.toString()}`
    );
  },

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
    const { wsId, nodeId, opId, onEvent, onDone, onError, onStateChange } = options;
    let disposed = false;
    let finished = false;
    let controller: AbortController | null = null;
    let retryTimer: ReturnType<typeof setTimeout> | null = null;
    let attempt = 0;
    let lastSeq = 0;
    let seenLegacyCount = 0;

    const clearTimer = () => {
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
        retryTimer = null;
      }
    };

    const scheduleReconnect = () => {
      if (disposed || finished) return;
      clearTimer();
      attempt += 1;
      const delayMs = Math.min(10_000, 1000 * Math.pow(2, attempt - 1));
      onStateChange?.("reconnecting");
      retryTimer = setTimeout(() => {
        retryTimer = null;
        void connect();
      }, delayMs);
    };

    const connect = async () => {
      if (disposed || finished) return;
      controller?.abort();
      controller = new AbortController();
      onStateChange?.(attempt === 0 ? "connecting" : "reconnecting");

      try {
        const qs = lastSeq > 0 ? `?since_seq=${enc(String(lastSeq))}` : "";
        const res = await fetch(
          buildApiUrl(
            `/api/v1/workspaces/${enc(wsId)}/compute/nodes/${enc(nodeId)}/envs/operations/${enc(opId)}/stream${qs}`
          ),
          {
            method: "GET",
            headers: buildAuthHeaders({
              Accept: "text/event-stream",
              "Cache-Control": "no-cache",
              ...(lastSeq > 0 ? { "Last-Event-ID": String(lastSeq) } : {}),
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
        let eventId = "";
        let dataLines: string[] = [];
        let legacyIdx = 0;

        const dispatch = (name: string, idRaw: string, data: string) => {
          if (!data || finished) return;
          try {
            const parsed = JSON.parse(data) as EnvOpProgressEvent;
            const parsedId = Number(idRaw);
            const evSeq =
              typeof parsed.seq === "number" && Number.isFinite(parsed.seq) && parsed.seq > 0
                ? parsed.seq
                : Number.isFinite(parsedId) && parsedId > 0
                  ? parsedId
                  : 0;

            if (name === "done") {
              if (evSeq > lastSeq) lastSeq = evSeq;
              finished = true;
              onDone?.(parsed);
              return;
            }

            if (evSeq > 0) {
              if (evSeq <= lastSeq) return;
              lastSeq = evSeq;
            } else {
              const curIdx = legacyIdx++;
              if (curIdx < seenLegacyCount) return;
              seenLegacyCount = curIdx + 1;
            }

            onEvent(parsed);
            if (parsed.done && !finished) {
              finished = true;
              onDone?.(parsed);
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
                dispatch(eventName, eventId, dataLines.join("\n"));
              }
              eventName = "";
              eventId = "";
              dataLines = [];
              continue;
            }
            if (line.startsWith(":")) continue;
            const idx = line.indexOf(":");
            const field = idx === -1 ? line : line.slice(0, idx);
            let val = idx === -1 ? "" : line.slice(idx + 1);
            if (val.startsWith(" ")) val = val.slice(1);
            if (field === "event") eventName = val;
            else if (field === "id") eventId = val;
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
    };
  },
};
