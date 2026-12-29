import { describe, expect, it, vi } from "vitest";
import { printersApi } from "../../src/features/printers/api";

describe("printersApi", () => {
  it("builds list, status, command, and camera WS URLs accurately", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      new Response(JSON.stringify({ data: [], summary: {}, meta: { total: 0, limit: 0, offset: 0 } }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      })
    );

    await printersApi.list("ws-1", { node_id: "n-1", brand: "bambulab", q: "p1s" });
    expect(String(fetchSpy.mock.calls[0][0])).toContain(
      "/api/v1/workspaces/ws-1/printers?node_id=n-1&brand=bambulab&q=p1s"
    );

    await printersApi.status("ws-1", "p-1", { includeRaw: true, forcePushall: true });
    expect(String(fetchSpy.mock.calls[1][0])).toContain(
      "/api/v1/workspaces/ws-1/printers/p-1/status?include_raw=1&force_pushall=1"
    );

    await printersApi.command("ws-1", "p-1", "set_light", { on: true });
    expect(String(fetchSpy.mock.calls[2][0])).toContain("/api/v1/workspaces/ws-1/printers/p-1/command");
    expect(fetchSpy.mock.calls[2][1]?.method).toBe("POST");
    expect(fetchSpy.mock.calls[2][1]?.body).toBe(JSON.stringify({ action: "set_light", params: { on: true } }));

    const wsUrl = printersApi.cameraWsUrl("ws-1", "p-1", "ifct_tok", 5);
    expect(wsUrl).toMatch(/^wss?:\/\/.*\/api\/v1\/workspaces\/ws-1\/printers\/p-1\/camera\/ws\?ticket=ifct_tok&fps=5$/);
  });

  it("uploads multipart file and inspects 3mf via FormData", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      new Response(JSON.stringify({ data: { filename: "benchy.3mf", size_bytes: 123 } }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      })
    );

    const file = new File(["demo"], "benchy.3mf", { type: "application/octet-stream" });
    await printersApi.inspect3mf("ws-1", "p-1", file);
    expect(String(fetchSpy.mock.calls[0][0])).toContain("/files/inspect-3mf");
    expect(fetchSpy.mock.calls[0][1]?.body).toBeInstanceOf(FormData);

    await printersApi.uploadFile("ws-1", "p-1", file, {
      options: {
        bed_leveling: true,
        flow_calibration: false,
        vibration_calibration: false,
        first_layer_inspection: false,
        timelapse: true,
        use_material_system: false,
        material_mapping: [],
        start_immediately: false,
      },
    });
    expect(String(fetchSpy.mock.calls[1][0])).toContain("/files/upload");
    expect(fetchSpy.mock.calls[1][1]?.body).toBeInstanceOf(FormData);
  });
});
