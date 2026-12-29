import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAuthMode, setBearerToken } from "../../src/api/client";
import { nodesApi } from "../../src/features/nodes/api";

describe("nodesApi", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  describe("downloadFile", () => {
    it("URI-encodes wsId, nodeId, and path, attaches auth headers, triggers download, and defers URL.revokeObjectURL by 10s", async () => {
      vi.useFakeTimers();
      setAuthMode("bearer");
      setBearerToken("node-dl-token");

      const blobData = new Blob(["log-line-1\n"], { type: "text/plain" });
      const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
        new Response(blobData, { status: 200, headers: { "Content-Type": "application/octet-stream" } })
      );
      const createObjectUrlSpy = vi
        .spyOn(URL, "createObjectURL")
        .mockReturnValue("blob:http://localhost/file-123");
      const revokeObjectUrlSpy = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});

      let clickedHref = "";
      let clickedDownload = "";
      let wasConnectedDuringClick = false;
      const clickSpy = vi
        .spyOn(HTMLAnchorElement.prototype, "click")
        .mockImplementation(function (this: HTMLAnchorElement) {
          clickedHref = this.href;
          clickedDownload = this.download;
          wasConnectedDuringClick = document.body.contains(this);
        });

      await nodesApi.downloadFile("ws/1", "node#2", "/var/log/app #1?v=2&raw=true.log", "app.log");

      expect(fetchMock).toHaveBeenCalledTimes(1);
      const [url, init] = fetchMock.mock.calls[0];
      expect(url).toBe(
        "/api/v1/workspaces/ws%2F1/nodes/node%232/files/download?path=%2Fvar%2Flog%2Fapp%20%231%3Fv%3D2%26raw%3Dtrue.log"
      );
      expect(init?.credentials).toBe("include");
      const headers = init?.headers as Headers;
      expect(headers.get("Authorization")).toBe("Bearer node-dl-token");
      expect(headers.get("X-Requested-With")).toBe("InfoFlow");

      expect(createObjectUrlSpy).toHaveBeenCalledTimes(1);
      expect(clickSpy).toHaveBeenCalledTimes(1);
      expect(wasConnectedDuringClick).toBe(true);
      expect(clickedHref).toBe("blob:http://localhost/file-123");
      expect(clickedDownload).toBe("app.log");
      // Anchor must be removed immediately in finally
      expect(document.body.querySelectorAll("a")).toHaveLength(0);

      // Blob URL must NOT be revoked synchronously before browser finishes consuming it
      expect(revokeObjectUrlSpy).not.toHaveBeenCalled();

      vi.advanceTimersByTime(9_999);
      expect(revokeObjectUrlSpy).not.toHaveBeenCalled();

      vi.advanceTimersByTime(1);
      expect(revokeObjectUrlSpy).toHaveBeenCalledTimes(1);
      expect(revokeObjectUrlSpy).toHaveBeenCalledWith("blob:http://localhost/file-123");
    });

    it("falls back to 'download' filename and still cleans up & defers revokeObjectURL if click throws", async () => {
      vi.useFakeTimers();

      vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
        new Response(new Blob(["abc"]), { status: 200 })
      );
      vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:http://localhost/throw-case");
      const revokeSpy = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});

      let seenDownloadAttr = "";
      vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
        this: HTMLAnchorElement
      ) {
        seenDownloadAttr = this.download;
        throw new Error("simulated click failure");
      });

      await expect(nodesApi.downloadFile("ws-1", "node-1", "/tmp/a.bin", "")).rejects.toThrow(
        "simulated click failure"
      );

      expect(seenDownloadAttr).toBe("download");
      expect(document.body.querySelectorAll("a")).toHaveLength(0);
      expect(revokeSpy).not.toHaveBeenCalled();

      vi.advanceTimersByTime(10_000);
      expect(revokeSpy).toHaveBeenCalledWith("blob:http://localhost/throw-case");
    });

    it("parses { error: { message } }, flat { message }, and statusText fallback errors on non-OK responses", async () => {
      const createSpy = vi.spyOn(URL, "createObjectURL");

      vi.spyOn(globalThis, "fetch")
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ error: { code: "FORBIDDEN", message: "Path escapes allowed root" } }), {
            status: 403,
            statusText: "Forbidden",
            headers: { "Content-Type": "application/json" },
          })
        )
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ message: "File too large" }), {
            status: 413,
            statusText: "Payload Too Large",
            headers: { "Content-Type": "application/json" },
          })
        )
        .mockResolvedValueOnce(
          new Response("plain error body", {
            status: 502,
            statusText: "Bad Gateway",
          })
        );

      await expect(nodesApi.downloadFile("ws-1", "n-1", "/etc/shadow", "shadow")).rejects.toThrow(
        "Path escapes allowed root"
      );
      await expect(nodesApi.downloadFile("ws-1", "n-1", "/huge.iso", "huge.iso")).rejects.toThrow(
        "File too large"
      );
      await expect(nodesApi.downloadFile("ws-1", "n-1", "/tmp/x", "x")).rejects.toThrow(
        "Bad Gateway"
      );
      expect(createSpy).not.toHaveBeenCalled();
    });
  });

  describe("URL encoding across node endpoints", () => {
    it("URI-encodes workspace, node, service, task, monitor, alert, and release IDs", async () => {
      const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
        new Response(JSON.stringify({ data: {} }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      );

      const ws = "ws/a b";
      const node = "node/1?x";

      await nodesApi.getNode(ws, node);
      await nodesApi.createTerminalTicket(ws, node);
      await nodesApi.controlService(ws, node, "nginx@prod.service", "re start");
      await nodesApi.signalProcess(ws, node, 1234, "SIGTERM");
      await nodesApi.revokeAuthCode(ws, "code/1#a");
      await nodesApi.deleteTask(ws, "task/1");
      await nodesApi.deleteMonitor(ws, "mon/1");
      await nodesApi.resolveAlertEvent(ws, "evt/1");
      await nodesApi.setLatestRelease(ws, "rel/v1.0");
      await nodesApi.deleteRelease(ws, "rel/v1.0");

      const calledUrls = fetchMock.mock.calls.map(([u]) => String(u));
      expect(calledUrls).toEqual([
        "/api/v1/workspaces/ws%2Fa%20b/nodes/node%2F1%3Fx",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/node%2F1%3Fx/terminal/ticket",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/node%2F1%3Fx/services/nginx%40prod.service/re%20start",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/node%2F1%3Fx/processes/1234/signal",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/auth-codes/code%2F1%23a",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/tasks/task%2F1",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/monitors/mon%2F1",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/alerts/events/evt%2F1/resolve",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/releases/rel%2Fv1.0/latest",
        "/api/v1/workspaces/ws%2Fa%20b/nodes/releases/rel%2Fv1.0",
      ]);

      expect(nodesApi.downloadFileUrl(ws, node, "/a b/c#d")).toBe(
        "/api/v1/workspaces/ws%2Fa%20b/nodes/node%2F1%3Fx/files/download?path=%2Fa%20b%2Fc%23d"
      );
    });

    it("encodes path in uploadFile FormData payload and uses encoded node URL", async () => {
      const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(
        new Response(JSON.stringify({ data: { ok: true } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      );

      const file = new File(["payload"], "conf.yml", { type: "text/yaml" });
      await nodesApi.uploadFile("ws/1", "node/2", "/etc/app/conf.yml", file);

      const [url, init] = fetchMock.mock.calls[0];
      expect(url).toBe("/api/v1/workspaces/ws%2F1/nodes/node%2F2/files/upload");
      expect(init?.body).toBeInstanceOf(FormData);
      const fd = init?.body as FormData;
      expect(fd.get("path")).toBe("/etc/app/conf.yml");
      expect(fd.get("file")).toBe(file);
    });
  });
});
