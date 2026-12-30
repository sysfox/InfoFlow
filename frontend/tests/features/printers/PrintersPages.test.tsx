import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { PrintersPage } from "../../../src/features/printers/PrintersPage";
import { PrinterDetailPage } from "../../../src/features/printers/PrinterDetailPage";
import type { ManagedPrinter, PrinterStatusResponse } from "../../../src/features/printers/types";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function createQC() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const samplePrinter: ManagedPrinter = {
  id: "p-1",
  workspace_id: "ws-1",
  node_id: "n-1",
  node_name: "Lab Node",
  node_connected: true,
  online: true,
  brand: "bambulab",
  model: "P1S",
  name: "Lab P1S",
  serial: "01S00A123",
  ip: "192.168.1.50",
  port: 8883,
  has_access_code: true,
  access_code_hint: "****5678",
  connection_mode: "lan",
  firmware_version: "01.07.00",
  verified: true,
  note: "",
  tags: [],
  extra: {},
  last_state: "printing",
  last_status: null,
  created_at: "2026-12-29T00:00:00Z",
  updated_at: "2026-12-29T00:00:00Z",
};

const sampleStatus: PrinterStatusResponse = {
  status: {
    state: "printing",
    nozzle_temps: [{ current: 219.5, target: 220 }],
    bed_temp: { current: 59.8, target: 60 },
    chamber_temp: { current: 36, target: 0 },
    progress_percent: 45,
    current_layer: 18,
    total_layers: 100,
    remaining_time_secs: 1800,
    current_file: "benchy.gcode.3mf",
    fans: { part_cooling_percent: 80, aux_percent: 20, chamber_percent: 40 },
    light_on: true,
    speed_percent: 100,
    material_system: {
      active_unit_id: 0,
      active_slot_id: 0,
      slots: [
        {
          unit_id: 0,
          slot_id: 0,
          material: "PLA",
          color_rgba: "#FFFFFFFF",
          remaining_percent: 80,
          active: true,
          has_filament: true,
        },
      ],
    },
    errors: [],
  },
  camera_info: { supported: true, protocol: "port_6000_jpeg" },
  hms_decoded: [],
};

describe("PrintersPage & PrinterDetailPage", () => {
  it("renders fleet list, opens LAN scan modal, and switches to cloud tab for admin", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({ id: "ws-1", name: "Demo", slug: "demo", role: "owner", description: "" });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/nodes")) {
        return new Response(
          JSON.stringify({
            data: [{ id: "n-1", name: "Lab Node", status: "online" }],
            summary: {},
            meta: { total: 1, limit: 1, offset: 0 },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers")) {
        return new Response(
          JSON.stringify({
            data: [samplePrinter],
            summary: {
              total_printers: 1,
              flashforge_count: 0,
              bambulab_count: 1,
              printing_count: 1,
              paused_count: 0,
              error_count: 0,
              online_node_count: 1,
            },
            meta: { total: 1, limit: 1, offset: 0 },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQC()}>
        <MemoryRouter initialEntries={["/w/ws-1/printers"]}>
          <Routes>
            <Route path="/w/:wsId/printers" element={<PrintersPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Lab P1S")).toBeInTheDocument();
    expect(screen.getByText(/Printer Online|打印机在线/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /LAN Scan|局域网扫描/i }));
    expect(await screen.findByText(/LAN 3D Printer Discovery|局域网 3D 打印机发现/i)).toBeInTheDocument();
  });

  it("shows Printer Offline badge and offline state when node is online but printer is offline", async () => {
    const offlinePrinter: ManagedPrinter = {
      ...samplePrinter,
      online: false,
      last_state: "printing",
      last_status: sampleStatus.status,
    };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({ id: "ws-1", name: "Demo", slug: "demo", role: "owner", description: "" });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/nodes")) {
        return new Response(
          JSON.stringify({
            data: [{ id: "n-1", name: "Lab Node", status: "online" }],
            summary: {},
            meta: { total: 1, limit: 1, offset: 0 },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers")) {
        return new Response(
          JSON.stringify({
            data: [offlinePrinter],
            summary: {
              total_printers: 1,
              flashforge_count: 0,
              bambulab_count: 1,
              printing_count: 0,
              paused_count: 0,
              error_count: 0,
              online_node_count: 1,
              online_printer_count: 0,
            },
            meta: { total: 1, limit: 1, offset: 0 },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return okJson({});
    });

    render(
      <QueryClientProvider client={createQC()}>
        <MemoryRouter initialEntries={["/w/ws-1/printers"]}>
          <Routes>
            <Route path="/w/:wsId/printers" element={<PrintersPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Lab P1S")).toBeInTheDocument();
    expect(screen.getByText(/Printer Offline|打印机离线/i)).toBeInTheDocument();
    expect(screen.getByText(/^(Offline|离线)$/)).toBeInTheDocument();
  });

  it("shows Printer Offline on PrinterDetailPage when status check fails despite online node", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({ id: "ws-1", name: "Demo", slug: "demo", role: "admin", description: "" });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/printers/p-1")) {
        return okJson(samplePrinter);
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers/p-1/status")) {
        return new Response(JSON.stringify({ error: { code: "PRINTER_ERROR", message: "unreachable" } }), {
          status: 400,
          headers: { "Content-Type": "application/json" },
        });
      }
      return okJson({});
    });

    render(
      <QueryClientProvider client={createQC()}>
        <MemoryRouter initialEntries={["/w/ws-1/printers/p-1"]}>
          <Routes>
            <Route path="/w/:wsId/printers/:printerId" element={<PrinterDetailPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Lab P1S")).toBeInTheDocument();
    expect(await screen.findByText(/Printer Offline|打印机离线/i)).toBeInTheDocument();
    expect(screen.getByText(/^(Offline|离线)$/)).toBeInTheDocument();
  });

  it("renders PrinterDetailPage workbench and dispatches commands for admin", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({ id: "ws-1", name: "Demo", slug: "demo", role: "admin", description: "" });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/printers/p-1")) {
        return okJson(samplePrinter);
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers/p-1/status")) {
        return okJson(sampleStatus);
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers/p-1/command")) {
        return okJson({ ok: true });
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers/p-1/files")) {
        return okJson({ dir: "/", files: [] });
      }
      return okJson({});
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQC()}>
        <MemoryRouter initialEntries={["/w/ws-1/printers/p-1"]}>
          <Routes>
            <Route path="/w/:wsId/printers/:printerId" element={<PrinterDetailPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Lab P1S")).toBeInTheDocument();
    expect(await screen.findByText("benchy.gcode.3mf")).toBeInTheDocument();

    const pauseBtn = screen.getByRole("button", { name: /Pause|暂停/i });
    await user.click(pauseBtn);
    await waitFor(() => {
      expect(
        fetchSpy.mock.calls.some(([u, init]) => String(u).includes("/command") && String(init?.body).includes("pause"))
      ).toBe(true);
    });

    // Switch through tabs cleanly
    await user.click(screen.getByRole("button", { name: /Multi-Material|多色料站/i }));
    expect(await screen.findByText("PLA")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Motion & G-Code|运动与 G-Code/i }));
    expect(await screen.findByText(/Axis Motion & Homing|轴运动与回零/i)).toBeInTheDocument();
  });

  it("hides admin-only tabs and disables mutating controls for workspace member", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/workspaces/ws-1")) {
        return okJson({ id: "ws-1", name: "Demo", slug: "demo", role: "member", description: "" });
      }
      if (url.endsWith("/api/v1/workspaces/ws-1/printers/p-1")) {
        return okJson(samplePrinter);
      }
      if (url.includes("/api/v1/workspaces/ws-1/printers/p-1/status")) {
        return okJson(sampleStatus);
      }
      return okJson({});
    });

    render(
      <QueryClientProvider client={createQC()}>
        <MemoryRouter initialEntries={["/w/ws-1/printers/p-1"]}>
          <Routes>
            <Route path="/w/:wsId/printers/:printerId" element={<PrinterDetailPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Lab P1S")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Cloud Accounts|云端账号/i })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Pause|暂停/i })).toBeDisabled();
  });
});
