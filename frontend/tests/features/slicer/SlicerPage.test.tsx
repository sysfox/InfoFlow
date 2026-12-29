import { describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import "../../../src/i18n";
import { SlicerPage } from "../../../src/features/slicer/SlicerPage";
import type { ParsedMeshPart, StepImportStage } from "../../../src/features/slicer/engine/types";

const importStepMock = vi.fn<
  (file: File, onProgress?: (stage: StepImportStage, percent: number) => void) => Promise<ParsedMeshPart[]>
>();

vi.mock("../../../src/features/slicer/engine/stepImportProvider", () => ({
  importStepFileInWorker: (
    file: File,
    onProgress?: (stage: StepImportStage, percent: number) => void
  ) => importStepMock(file, onProgress),
  disposeStepImportWorker: () => {},
}));

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderSlicer(role: "owner" | "admin" | "member" | "guest" = "owner") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const calls: Array<{ url: string; method: string; body?: string }> = [];

  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      calls.push({ url, method, body: typeof init?.body === "string" ? init.body : undefined });

      if (url.endsWith("/api/v1/workspaces/ws1")) {
        return okJson({ id: "ws1", name: "Lab", slug: "lab", role });
      }
      if (url.includes("/printers")) {
        return okJson([
          {
            id: "pr1",
            workspace_id: "ws1",
            node_id: "n1",
            brand: "bambulab",
            model: "P1S",
            name: "Lab P1S",
            node_connected: true,
            last_state: "idle",
          },
        ]);
      }
      if (url.endsWith("/slicer/presets") && method === "GET") {
        return okJson([]);
      }
      if (url.endsWith("/slicer/presets") && method === "POST") {
        return okJson(
          {
            id: "ps1",
            workspace_id: "ws1",
            kind: "process",
            brand: "bambulab",
            name: "Fast PLA",
            base_id: "020_standard",
            settings: {},
            is_default: false,
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          },
          201
        );
      }
      if (url.endsWith("/slicer/compute-nodes") && method === "GET") {
        return okJson([
          {
            id: "cn1",
            name: "rtx-box",
            display_name: "RTX Workstation",
            status: "online",
            connected: true,
            os_name: "windows",
            arch: "amd64",
            platform: "windows",
            paused: false,
            host_allow_slicer: true,
            slicer_available: true,
            slicer_engine: "orcaslicer",
            slicer_version: "2.3.0",
          },
        ]);
      }
      if (url.endsWith("/slicer/workers") && method === "GET") {
        return okJson([
          {
            id: "w1",
            workspace_id: "ws1",
            name: "Local PC",
            mode: "browser_direct",
            endpoint_url: "http://127.0.0.1:7123",
            has_auth_token: false,
            auth_token_hint: "",
            is_default: false,
            enabled: true,
            last_status: "unknown",
            last_version: "",
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          },
        ]);
      }
      return okJson({});
    })
  );

  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/w/ws1/slicer"]}>
        <Routes>
          <Route path="/w/:wsId/slicer" element={<SlicerPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );

  return { calls };
}

describe("SlicerPage", () => {
  it("renders graceful WebGL fallback, toggles Global/Objects, saves preset, and opens worker modal", async () => {
    const user = userEvent.setup();
    const { calls } = renderSlicer("owner");

    await waitFor(() => {
      expect(screen.getByTestId("slicer-viewport-fallback")).toBeInTheDocument();
    });

    // Camera view pill is visible with accessible view presets
    expect(screen.getByTestId("slicer-camera-pill")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Iso$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Top$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Front$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Right$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Fit$/i })).toBeInTheDocument();

    // Switch to Objects and back to Global
    await user.click(screen.getByRole("button", { name: /Objects/i }));
    expect(screen.getByText(/No objects on this plate/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^Global$/i }));

    // Save custom preset
    await user.click(screen.getByRole("button", { name: /Save preset/i }));
    await user.type(screen.getByPlaceholderText(/Preset name/i), "Fast PLA");
    await user.click(screen.getByRole("button", { name: /^Save$/i }));

    await waitFor(() => {
      expect(calls.some((c) => c.method === "POST" && c.url.endsWith("/slicer/presets"))).toBe(true);
    });

    // Open Worker modal and verify both built-in compute node and local worker appear
    await user.click(screen.getByRole("button", { name: /Manage Workers/i }));
    expect(await screen.findByText("RTX Workstation")).toBeInTheDocument();
    expect(await screen.findByText("Local PC")).toBeInTheDocument();
    expect(screen.getByText(/server\.mjs/)).toBeInTheDocument();
  });

  it("renders categorized filaments, updates temp badge on switch, and saves custom filament preset", async () => {
    const user = userEvent.setup();
    const { calls } = renderSlicer("owner");

    const slotSelect = (await screen.findByLabelText(/Slot material 1/i)) as HTMLSelectElement;
    const optionTexts = Array.from(slotSelect.options).map((o) => o.textContent);
    expect(optionTexts).toContain("PLA Silk");
    expect(optionTexts).toContain("PETG-CF");
    expect(optionTexts).toContain("PC");
    expect(optionTexts).toContain("TPU 85A");
    expect(optionTexts).toContain("PVA");
    expect(optionTexts).toContain("PPS-CF");

    await user.selectOptions(slotSelect, "pc_basic");
    const editBtn = await screen.findByRole("button", { name: /Edit filament parameters 1/i });
    expect(editBtn).toHaveTextContent("275°");

    await user.click(editBtn);
    const nozzleInput = screen.getByRole("spinbutton", { name: /^Nozzle\s*°C$/i }) as HTMLInputElement;
    await user.clear(nozzleInput);
    await user.type(nozzleInput, "280");
    expect(editBtn).toHaveTextContent("280°");

    const presetInput = screen.getByPlaceholderText(/Save filament preset/i);
    await user.clear(presetInput);
    await user.type(presetInput, "My PC");
    await user.click(screen.getByRole("button", { name: /^Save$/i }));

    await waitFor(() => {
      const post = calls.find((c) => {
        if (c.method !== "POST" || !c.url.endsWith("/slicer/presets") || !c.body) return false;
        const parsed = JSON.parse(c.body) as { kind?: string; name?: string };
        return parsed.kind === "filament" && parsed.name === "My PC";
      });
      expect(post).toBeDefined();
    });
  });

  it("shows a real-time progress bar while importing a STEP file", async () => {
    let resolveStep!: (parts: ParsedMeshPart[]) => void;
    let progressCb: ((stage: StepImportStage, percent: number) => void) | undefined;
    importStepMock.mockImplementationOnce((_file, onProgress) => {
      progressCb = onProgress;
      return new Promise((resolve) => {
        resolveStep = resolve;
      });
    });

    const user = userEvent.setup();
    renderSlicer("owner");
    await waitFor(() => {
      expect(screen.getByTestId("slicer-viewport-fallback")).toBeInTheDocument();
    });

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    const stepFile = new File(["ISO-10303-21;"], "pdb_enclosure_lid.step", { type: "application/step" });
    await user.upload(fileInput, stepFile);

    const card = await screen.findByTestId("step-import-progress");
    expect(card).toHaveTextContent("pdb_enclosure_lid.step");
    const bar = screen.getByRole("progressbar") as HTMLProgressElement;
    expect(bar.max).toBe(100);

    act(() => {
      progressCb?.("tessellating", 64);
    });
    expect(bar.value).toBe(64);
    expect(card).toHaveTextContent("64%");

    act(() => {
      resolveStep([
        {
          name: "pdb_enclosure_lid",
          triangles: new Float32Array([0, 0, 0, 10, 0, 0, 0, 10, 0]),
          normals: new Float32Array([0, 0, 1, 0, 0, 1, 0, 0, 1]),
          bbox: { min: [-5, -5, 0], max: [5, 5, 0], size: [10, 10, 0] },
          triangleCount: 1,
        },
      ]);
    });

    await waitFor(() => {
      expect(screen.queryByTestId("step-import-progress")).not.toBeInTheDocument();
    });
    expect(screen.getAllByText(/pdb_enclosure_lid/i).length).toBeGreaterThanOrEqual(1);
  });

  it("toggles mobile settings panel button aria-expanded state", async () => {
    const user = userEvent.setup();
    renderSlicer("owner");
    await waitFor(() => {
      expect(screen.getByTestId("slicer-viewport-fallback")).toBeInTheDocument();
    });

    const toggleBtn = screen.getByRole("button", { name: /Settings panel/i });
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");
    await user.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");
  });

  it("denies access to workspace guests", async () => {
    renderSlicer("guest");
    expect(await screen.findByText(/unavailable for guest/i)).toBeInTheDocument();
  });
});
