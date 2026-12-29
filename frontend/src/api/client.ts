import type { ApiErrorPayload, DataResponse, ListResponse } from "../types/api";

const BEARER_TOKEN_KEY = "infoflow-bearer-token";
const AUTH_MODE_KEY = "infoflow-auth-mode";

export class ApiError extends Error {
  status: number;
  code: string;
  details?: Record<string, unknown>;

  constructor(status: number, payload: ApiErrorPayload) {
    super(payload.message || `Request failed with status ${status}`);
    this.name = "ApiError";
    this.status = status;
    this.code = payload.code || "HTTP_ERROR";
    this.details = payload.details;
  }
}

export function getApiBaseUrl(): string {
  const raw =
    (typeof window !== "undefined" ? window.__INFOFLOW_CONFIG__?.apiBaseUrl : undefined) ??
    import.meta.env.VITE_API_BASE_URL ??
    "";
  return raw.trim().replace(/\/+$/, "");
}

function isCrossOriginApiBase(baseUrl: string): boolean {
  if (!baseUrl || typeof window === "undefined") return false;
  try {
    return new URL(baseUrl, window.location.origin).origin !== window.location.origin;
  } catch {
    return false;
  }
}

export function buildApiUrl(path: string): string {
  const normalizedPath = path.startsWith("/") ? path : `/${path}`;
  return `${getApiBaseUrl()}${normalizedPath}`;
}

export function getBearerToken(): string | null {
  try {
    return localStorage.getItem(BEARER_TOKEN_KEY);
  } catch {
    return null;
  }
}

export function setBearerToken(token: string | null): void {
  try {
    if (token) {
      localStorage.setItem(BEARER_TOKEN_KEY, token);
    } else {
      localStorage.removeItem(BEARER_TOKEN_KEY);
    }
  } catch {
    // ignore storage errors
  }
}

export function getAuthMode(): "cookie" | "bearer" {
  if (typeof window !== "undefined" && window.__INFOFLOW_CONFIG__?.authMode) {
    return window.__INFOFLOW_CONFIG__.authMode;
  }
  try {
    const stored = localStorage.getItem(AUTH_MODE_KEY);
    if (stored === "bearer" || stored === "cookie") return stored;
  } catch {
    // ignore storage errors
  }
  const envMode = import.meta.env.VITE_AUTH_MODE?.trim().toLowerCase();
  if (envMode === "bearer" || envMode === "cookie") {
    return envMode;
  }
  return isCrossOriginApiBase(getApiBaseUrl()) ? "bearer" : "cookie";
}

export function setAuthMode(mode: "cookie" | "bearer"): void {
  try {
    localStorage.setItem(AUTH_MODE_KEY, mode);
  } catch {
    // ignore storage errors
  }
}

export function buildAuthHeaders(extra?: HeadersInit): Headers {
  const headers = new Headers(extra);
  if (!headers.has("X-Requested-With")) {
    headers.set("X-Requested-With", "InfoFlow");
  }
  if (getAuthMode() === "bearer") {
    const token = getBearerToken();
    if (token && !headers.has("Authorization")) {
      headers.set("Authorization", `Bearer ${token}`);
    }
    if (!headers.has("X-Auth-Mode")) {
      headers.set("X-Auth-Mode", "bearer");
    }
  }
  return headers;
}

export interface RequestOptions extends Omit<RequestInit, "body"> {
  body?: unknown;
  query?: Record<string, string | number | boolean | undefined | null>;
}

function appendQuery(path: string, query?: RequestOptions["query"]): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined && value !== null && value !== "") {
      params.set(key, String(value));
    }
  }
  const qs = params.toString();
  if (!qs) return path;
  return path.includes("?") ? `${path}&${qs}` : `${path}?${qs}`;
}

async function parseErrorResponse(res: Response): Promise<ApiError> {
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
      // fall through
    }
  }
  return new ApiError(res.status, {
    code: res.status === 401 ? "UNAUTHORIZED" : res.status === 403 ? "FORBIDDEN" : "HTTP_ERROR",
    message: res.statusText || `HTTP ${res.status}`,
  });
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { body, query, headers: rawHeaders, ...rest } = options;
  const url = buildApiUrl(appendQuery(path, query));
  const hasExplicitAuth = new Headers(rawHeaders).has("Authorization");
  const sentBearerToken =
    getAuthMode() === "bearer" && !hasExplicitAuth ? getBearerToken() : null;
  const headers = buildAuthHeaders(rawHeaders);

  let encodedBody: BodyInit | undefined;
  if (body instanceof FormData || body instanceof Blob || typeof body === "string") {
    encodedBody = body;
  } else if (body !== undefined) {
    if (!headers.has("Content-Type")) {
      headers.set("Content-Type", "application/json");
    }
    encodedBody = JSON.stringify(body);
  }

  const res = await fetch(url, {
    ...rest,
    headers,
    body: encodedBody,
    credentials: "include",
  });

  if (!res.ok) {
    if (res.status === 401 && sentBearerToken && getBearerToken() === sentBearerToken) {
      setBearerToken(null);
    }
    throw await parseErrorResponse(res);
  }

  if (res.status === 204 || res.headers.get("Content-Length") === "0") {
    return undefined as T;
  }

  const contentType = res.headers.get("Content-Type") || "";
  if (contentType.includes("application/json")) {
    return (await res.json()) as T;
  }
  return (await res.text()) as T;
}

export const api = {
  get<T>(path: string, query?: RequestOptions["query"], init?: Omit<RequestOptions, "query" | "method">) {
    return request<T>(path, { ...init, method: "GET", query });
  },
  getData<T>(path: string, query?: RequestOptions["query"], init?: Omit<RequestOptions, "query" | "method">) {
    return request<DataResponse<T>>(path, { ...init, method: "GET", query }).then((r) => r.data);
  },
  getList<T>(path: string, query?: RequestOptions["query"], init?: Omit<RequestOptions, "query" | "method">) {
    return request<ListResponse<T>>(path, { ...init, method: "GET", query });
  },
  post<T>(path: string, body?: unknown, init?: Omit<RequestOptions, "body" | "method">) {
    return request<T>(path, { ...init, method: "POST", body });
  },
  postData<T>(path: string, body?: unknown, init?: Omit<RequestOptions, "body" | "method">) {
    return request<DataResponse<T>>(path, { ...init, method: "POST", body }).then((r) => r.data);
  },
  patch<T>(path: string, body?: unknown, init?: Omit<RequestOptions, "body" | "method">) {
    return request<T>(path, { ...init, method: "PATCH", body });
  },
  patchData<T>(path: string, body?: unknown, init?: Omit<RequestOptions, "body" | "method">) {
    return request<DataResponse<T>>(path, { ...init, method: "PATCH", body }).then((r) => r.data);
  },
  put<T>(path: string, body?: unknown, init?: Omit<RequestOptions, "body" | "method">) {
    return request<T>(path, { ...init, method: "PUT", body });
  },
  delete<T = void>(path: string, query?: RequestOptions["query"], init?: Omit<RequestOptions, "query" | "method">) {
    return request<T>(path, { ...init, method: "DELETE", query });
  },
  upload<T>(path: string, formData: FormData, init?: Omit<RequestOptions, "body" | "method">) {
    return request<DataResponse<T>>(path, { ...init, method: "POST", body: formData }).then((r) => r.data);
  },
};
