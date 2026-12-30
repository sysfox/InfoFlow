import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { WhiteboardCanvas } from "./WhiteboardCanvas";
import { WhiteboardsPage } from "./WhiteboardsPage";
import type { WhiteboardScene, WhiteboardSummary } from "./types";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errJson(code: string, message: string, status = 500): Response {
  return new Response(JSON.stringify({ error: { code, message } }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function wrapRouter(ui: React.ReactElement, route = "/w/ws-1/whiteboards") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/w/:wsId/whiteboards" element={ui} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("WhiteboardCanvas", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("uses dark text only for sticky notes and text-primary for rect shapes while editing", async () => {
    const scene: WhiteboardScene = {
      version: 1,
      elements: [
        {
          id: "sticky-1",
          type: "sticky",
          x: 10,
          y: 10,
          width: 120,
          height: 80,
          text: "Sticky text",
          color: "#fef08a",
        },
        {
          id: "rect-1",
          type: "rect",
          x: 160,
          y: 10,
          width: 120,
          height: 80,
          text: "Rect text",
          color: "var(--border-accent-strong)",
        },
      ],
    };

    render(<WhiteboardCanvas initialScene={scene} />);

    fireEvent.doubleClick(screen.getByText("Sticky text"));
    const stickyInput = screen.getByRole("textbox", { name: "Text" });
    expect(stickyInput).toHaveClass("text-slate-900");
    fireEvent.blur(stickyInput);

    fireEvent.doubleClick(screen.getByText("Rect text"));
    const rectInput = screen.getByRole("textbox", { name: "Text" });
    expect(rectInput).toHaveClass("text-primary");
    expect(rectInput).not.toHaveClass("text-slate-900");
  });

  it("clamps editing foreignObject dimensions to at least 20px", () => {
    const scene: WhiteboardScene = {
      version: 1,
      elements: [
        {
          id: "tiny-1",
          type: "rect",
          x: 0,
          y: 0,
          width: 8,
          height: 6,
          text: "Hi",
          color: "var(--border-accent-strong)",
        },
      ],
    };

    const { container } = render(<WhiteboardCanvas initialScene={scene} />);
    fireEvent.doubleClick(screen.getByText("Hi"));

    const fo = container.querySelector("foreignObject");
    expect(fo).not.toBeNull();
    expect(Number(fo?.getAttribute("width"))).toBeGreaterThanOrEqual(20);
    expect(Number(fo?.getAttribute("height"))).toBeGreaterThanOrEqual(20);
  });

  it("preserves undo/redo history on identical initialScene reference change and tracks text + move edits", async () => {
    const user = userEvent.setup();
    const baseScene: WhiteboardScene = {
      version: 1,
      elements: [
        {
          id: "sticky-1",
          type: "sticky",
          x: 20,
          y: 20,
          width: 140,
          height: 100,
          text: "Initial",
          color: "#fef08a",
        },
      ],
    };

    const { rerender, container } = render(<WhiteboardCanvas initialScene={baseScene} />);

    // Edit text -> blur -> push onto undoStack
    fireEvent.doubleClick(screen.getByText("Initial"));
    const textarea = screen.getByRole("textbox", { name: "Text" });
    fireEvent.change(textarea, { target: { value: "Updated" } });
    fireEvent.blur(textarea);
    expect(screen.getByText("Updated")).toBeInTheDocument();

    // Re-render with a cloned object of identical content — undo must stay enabled
    rerender(
      <WhiteboardCanvas
        initialScene={{
          version: 1,
          elements: [{ ...baseScene.elements[0] }],
        }}
      />
    );
    const undoBtn = screen.getByRole("button", { name: "Undo" });
    expect(undoBtn).toBeEnabled();

    await user.click(undoBtn);
    expect(screen.getByText("Initial")).toBeInTheDocument();

    const redoBtn = screen.getByRole("button", { name: "Redo" });
    await user.click(redoBtn);
    expect(screen.getByText("Updated")).toBeInTheDocument();

    // Move element -> undo restores x position
    const rectEl = container.querySelector("g > rect")!;
    const canvasSvg = rectEl.closest("svg")!;
    fireEvent.pointerDown(rectEl, { clientX: 50, clientY: 50, button: 0 });
    fireEvent.pointerMove(canvasSvg, { clientX: 110, clientY: 80 });
    fireEvent.pointerUp(canvasSvg);
    expect(rectEl.getAttribute("x")).toBe("80");

    await user.click(undoBtn);
    expect(container.querySelector("g > rect")?.getAttribute("x")).toBe("20");

    // Accessible labels for zoom controls
    expect(screen.getByRole("button", { name: "Zoom in" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Zoom out" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reset view" })).toBeInTheDocument();
  });

  it("normalizes legacy seeded elements with type 'rectangle' and fill/stroke fields", () => {
    const legacyScene = {
      elements: [
        {
          id: "el-1",
          type: "rectangle",
          x: 80,
          y: 80,
          width: 180,
          height: 80,
          text: "Issues & Views",
          fill: "#dbeafe",
          stroke: "#2563eb",
        },
        {
          id: "el-2",
          type: "unknown-shape",
          text: "Fallback node",
        },
      ],
    } as unknown as WhiteboardScene;

    const { container } = render(<WhiteboardCanvas initialScene={legacyScene} />);
    expect(screen.getByText("Issues & Views")).toBeInTheDocument();
    expect(screen.getByText("Fallback node")).toBeInTheDocument();

    const rects = container.querySelectorAll("g > rect");
    expect(rects).toHaveLength(2);
    expect(rects[0].getAttribute("stroke")).toBe("#2563eb");
    expect(rects[0].getAttribute("width")).toBe("180");
    expect(rects[1].getAttribute("width")).toBe("160");
    expect(rects[1].getAttribute("height")).toBe("90");
    expect(rects[1].getAttribute("stroke")).toBe("var(--border-accent-strong)");
  });
});

describe("WhiteboardsPage", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("shows error state when list fails and handles detail error without infinite spinner", async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("ERR", "boom", 500));

    render(wrapRouter(<WhiteboardsPage />));
    expect(await screen.findByText("Failed to load whiteboards")).toBeInTheDocument();

    const board: WhiteboardSummary = {
      id: "wb-1",
      workspace_id: "ws-1",
      project_id: null,
      page_id: null,
      title: "Architecture",
      thumbnail_url: "",
      created_by: null,
      updated_by: null,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };

    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(okJson([board]))
      .mockResolvedValueOnce(errJson("ERR", "detail failed", 500));

    await user.click(screen.getByRole("button", { name: "Retry" }));
    const boardBtn = await screen.findByRole("button", { name: /Architecture/ });
    await user.click(boardBtn);

    expect(await screen.findByText("Failed to load whiteboards")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("shows error alert when deleting a whiteboard fails", async () => {
    const user = userEvent.setup();
    const board: WhiteboardSummary = {
      id: "wb-1",
      workspace_id: "ws-1",
      project_id: null,
      page_id: null,
      title: "Sprint Board",
      thumbnail_url: "",
      created_by: null,
      updated_by: null,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };

    vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(okJson([board]))
      .mockResolvedValueOnce(errJson("ERR", "delete failed", 500));

    render(wrapRouter(<WhiteboardsPage />));
    await screen.findByText("Sprint Board");

    await user.click(screen.getByRole("button", { name: "Delete" }));
    const confirmInput = await screen.findByRole("textbox");
    await user.type(confirmInput, "Sprint Board");
    const confirmButtons = screen.getAllByRole("button", { name: "Delete" });
    await user.click(confirmButtons[confirmButtons.length - 1]);
    expect((await screen.findAllByRole("alert"))[0]).toHaveTextContent("Failed to save whiteboard");
  });
});
