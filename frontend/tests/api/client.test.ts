import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  api,
  buildApiUrl,
  buildAuthHeaders,
  getApiBaseUrl,
  getAuthMode,
  getBearerToken,
  request,
  setAuthMode,
  setBearerToken,
} from "../../src/api/client";
import { buildWsUrl } from "../../src/features/nodes/api";

function jsonResponse(body: unknown, status = 200, statusText = "OK", headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

describe("API client & auth headers", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  it("defaults to cookie mode on same-origin and does NOT send stale Authorization: Bearer even if localStorage has a token", async () => {
    setBearerToken("stale-token-123");
    expect(getAuthMode()).toBe("cookie");

    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      jsonResponse({ data: { ok: true } })
    );

    const headers = buildAuthHeaders();
    expect(headers.get("X-Requested-With")).toBe("InfoFlow");
    expect(headers.get("Authorization")).toBeNull();
    expect(headers.get("X-Auth-Mode")).toBeNull();

    const result = await api.postData<{ ok: boolean }>("/api/v1/workspaces", { name: "Acme" });
    expect(result).toEqual({ ok: true });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe("/api/v1/workspaces");
    expect(init?.method).toBe("POST");
    expect(init?.credentials).toBe("include");
    const sentHeaders = init?.headers as Headers;
    expect(sentHeaders.get("X-Requested-With")).toBe("InfoFlow");
    expect(sentHeaders.get("Authorization")).toBeNull();
    expect(sentHeaders.get("X-Auth-Mode")).toBeNull();
    expect(sentHeaders.get("Content-Type")).toBe("application/json");
    expect(init?.body).toBe(JSON.stringify({ name: "Acme" }));
  });

  it("auto-selects bearer mode for cross-origin API base URL and attaches Authorization + X-Auth-Mode", async () => {
    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.infoflow.example///" };
    setBearerToken("live-cross-origin-token");

    expect(getApiBaseUrl()).toBe("https://api.infoflow.example");
    expect(getAuthMode()).toBe("bearer");
    expect(buildApiUrl("api/v1/auth/me")).toBe("https://api.infoflow.example/api/v1/auth/me");

    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      jsonResponse({ data: { id: "u-1" } })
    );

    await api.getData<{ id: string }>("/api/v1/auth/me");

    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe("https://api.infoflow.example/api/v1/auth/me");
    const sentHeaders = init?.headers as Headers;
    expect(sentHeaders.get("Authorization")).toBe("Bearer live-cross-origin-token");
    expect(sentHeaders.get("X-Auth-Mode")).toBe("bearer");
    expect(sentHeaders.get("X-Requested-With")).toBe("InfoFlow");
  });

  it("respects explicit runtime authMode override and does not clobber explicit Authorization header", () => {
    window.__INFOFLOW_CONFIG__ = {
      apiBaseUrl: "https://api.infoflow.example",
      authMode: "cookie",
    };
    setBearerToken("stale-token");
    expect(getAuthMode()).toBe("cookie");
    expect(buildAuthHeaders().get("Authorization")).toBeNull();

    window.__INFOFLOW_CONFIG__ = { authMode: "bearer" };
    expect(getAuthMode()).toBe("bearer");
    const customHeaders = buildAuthHeaders({
      Authorization: "Bearer custom-override",
      "X-Requested-With": "CustomClient",
    });
    expect(customHeaders.get("Authorization")).toBe("Bearer custom-override");
    expect(customHeaders.get("X-Requested-With")).toBe("CustomClient");
    expect(customHeaders.get("X-Auth-Mode")).toBe("bearer");
  });

  it("attaches X-Requested-With: InfoFlow on all mutation HTTP methods (POST, PATCH, PUT, DELETE)", async () => {
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async () => new Response(null, { status: 204 }));

    await api.post("/api/v1/items", { a: 1 });
    await api.patch("/api/v1/items/1", { a: 2 });
    await api.put("/api/v1/items/1", { a: 3 });
    await api.delete("/api/v1/items/1", { force: true });

    expect(fetchMock).toHaveBeenCalledTimes(4);
    for (const [idx, expectedMethod] of (["POST", "PATCH", "PUT", "DELETE"] as const).entries()) {
      const [, init] = fetchMock.mock.calls[idx];
      expect(init?.method).toBe(expectedMethod);
      expect((init?.headers as Headers).get("X-Requested-With")).toBe("InfoFlow");
    }
    expect(fetchMock.mock.calls[3][0]).toBe("/api/v1/items/1?force=true");
  });

  it("parses structured { error: { code, message, details } } envelopes into ApiError", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      jsonResponse(
        {
          error: {
            code: "VALIDATION_FAILED",
            message: "Slug is already taken",
            details: { field: "slug" },
          },
        },
        422,
        "Unprocessable Entity"
      )
    );

    let caught: unknown;
    try {
      await api.post("/api/v1/workspaces", { slug: "taken" });
    } catch (err) {
      caught = err;
    }

    expect(caught).toBeInstanceOf(ApiError);
    const apiErr = caught as ApiError;
    expect(apiErr.status).toBe(422);
    expect(apiErr.code).toBe("VALIDATION_FAILED");
    expect(apiErr.message).toBe("Slug is already taken");
    expect(apiErr.details).toEqual({ field: "slug" });
  });

  it("parses flat { message } error envelopes and non-JSON error fallbacks", async () => {
    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse({ message: "Rate limit exceeded" }, 429, "Too Many Requests"))
      .mockResolvedValueOnce(new Response("<html>403</html>", { status: 403, statusText: "Forbidden" }))
      .mockResolvedValueOnce(new Response("", { status: 401, statusText: "" }));

    await expect(api.get("/api/v1/a")).rejects.toMatchObject({
      name: "ApiError",
      status: 429,
      code: "HTTP_ERROR",
      message: "Rate limit exceeded",
    });

    await expect(api.get("/api/v1/b")).rejects.toMatchObject({
      name: "ApiError",
      status: 403,
      code: "FORBIDDEN",
      message: "Forbidden",
    });

    await expect(api.get("/api/v1/c")).rejects.toMatchObject({
      name: "ApiError",
      status: 401,
      code: "UNAUTHORIZED",
      message: "HTTP 401",
    });
  });

  it("clears stored bearer token on 401 only when that exact bearer token was sent", async () => {
    setAuthMode("bearer");
    setBearerToken("expired-token");

    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
      jsonResponse({ error: { code: "UNAUTHORIZED", message: "Token expired" } }, 401)
    );

    await expect(api.get("/api/v1/auth/me")).rejects.toBeInstanceOf(ApiError);
    expect(getBearerToken()).toBeNull();

    // If a newer token is stored while an in-flight request fails with 401, do not wipe the new token
    setBearerToken("old-token");
    vi.spyOn(globalThis, "fetch").mockImplementationOnce(async () => {
      setBearerToken("fresh-token");
      return jsonResponse({ error: { code: "UNAUTHORIZED", message: "Old token expired" } }, 401);
    });

    await expect(api.get("/api/v1/auth/me")).rejects.toBeInstanceOf(ApiError);
    expect(getBearerToken()).toBe("fresh-token");
  });

  it("handles query serialization, FormData uploads, 204 responses, and plain-text responses", async () => {
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(jsonResponse({ data: [{ id: "1" }], meta: { total: 1, limit: 20, offset: 0 } }))
      .mockResolvedValueOnce(jsonResponse({ data: { id: "att-1" } }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(new Response("pong", { status: 200, headers: { "Content-Type": "text/plain" } }));

    const list = await api.getList<{ id: string }>("/api/v1/issues?existing=1", {
      q: "bug",
      empty: "",
      undef: undefined,
      nil: null,
      limit: 50,
    });
    expect(list.data).toHaveLength(1);
    expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/issues?existing=1&q=bug&limit=50");

    const fd = new FormData();
    fd.append("file", new Blob(["hello"]), "a.txt");
    const uploaded = await api.upload<{ id: string }>("/api/v1/upload", fd);
    expect(uploaded).toEqual({ id: "att-1" });
    expect((fetchMock.mock.calls[1][1]?.headers as Headers).get("Content-Type")).toBeNull();
    expect(fetchMock.mock.calls[1][1]?.body).toBe(fd);

    const noContent = await request<void>("/api/v1/empty", { method: "DELETE" });
    expect(noContent).toBeUndefined();

    const textRes = await request<string>("/healthz");
    expect(textRes).toBe("pong");
  });
});

describe("buildWsUrl", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
  });

  it("converts same-origin http window.location to ws:// and normalizes leading slash", () => {
    const origin = new URL(window.location.origin);
    const expectedProto = origin.protocol === "https:" ? "wss:" : "ws:";
    const expectedBase = `${expectedProto}//${origin.host}`;

    expect(buildWsUrl("/api/v1/workspaces/ws-1/nodes/n-1/terminal/ws?ticket=abc")).toBe(
      `${expectedBase}/api/v1/workspaces/ws-1/nodes/n-1/terminal/ws?ticket=abc`
    );
    expect(buildWsUrl("api/v1/terminal/ws")).toBe(`${expectedBase}/api/v1/terminal/ws`);
  });

  it("converts cross-origin http:// API base URL to ws://", () => {
    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "http://api.internal:8080/" };
    expect(buildWsUrl("/api/v1/nodes/n-1/terminal/ws?ticket=t1")).toBe(
      "ws://api.internal:8080/api/v1/nodes/n-1/terminal/ws?ticket=t1"
    );
  });

  it("converts cross-origin https:// API base URL to wss:// and preserves base path", () => {
    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.infoflow.example/backend/" };
    expect(buildWsUrl("/api/v1/workspaces/ws/nodes/n/terminal/ws?ticket=xyz")).toBe(
      "wss://api.infoflow.example/backend/api/v1/workspaces/ws/nodes/n/terminal/ws?ticket=xyz"
    );
  });
});
