import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { PrinterHmsModal } from "./PrinterHmsModal";
import { printersApi } from "./api";
import type { ManagedNode } from "../../types/api";

vi.mock("./api", () => ({
  printersApi: {
    decodeHms: vi.fn(),
    loadHmsCatalog: vi.fn(),
  },
}));

const onlineNode: ManagedNode = {
  id: "node-1",
  workspace_id: "ws-1",
  name: "lab-edge-01",
  status: "online",
} as ManagedNode;

const offlineNode: ManagedNode = {
  id: "node-2",
  workspace_id: "ws-1",
  name: "lab-edge-02",
  status: "offline",
} as ManagedNode;

describe("PrinterHmsModal", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("decodes HMS code for member without exposing catalog load controls", async () => {
    vi.mocked(printersApi.decodeHms).mockResolvedValueOnce({
      alert: { ecode: "HMS_0C00_0200_0001_0001", module: "AMS", severity: "warning", description: "Desiccant wet" },
    });
    const user = userEvent.setup();
    render(
      <PrinterHmsModal open onClose={vi.fn()} wsId="ws-1" nodes={[onlineNode, offlineNode]} canManage={false} />
    );

    expect(screen.queryByRole("button", { name: /load hms/i })).not.toBeInTheDocument();
    await user.type(screen.getByPlaceholderText(/HMS_0C00/i), "HMS_0C00_0200_0001_0001");
    await user.click(screen.getByRole("button", { name: /decode/i }));

    await waitFor(() => {
      expect(printersApi.decodeHms).toHaveBeenCalledWith("ws-1", {
        node_id: "node-1",
        ecode: "HMS_0C00_0200_0001_0001",
      });
    });
    expect(await screen.findByText(/Desiccant wet/)).toBeInTheDocument();
  });

  it("allows admins to load HMS catalog JSON and disables actions when no online node exists", async () => {
    vi.mocked(printersApi.loadHmsCatalog).mockResolvedValueOnce({ loaded: 12, total: 120 });
    const user = userEvent.setup();
    const { rerender } = render(
      <PrinterHmsModal open onClose={vi.fn()} wsId="ws-1" nodes={[onlineNode]} canManage />
    );

    await user.click(screen.getByPlaceholderText(/hms_\*\.json/i));
    await user.paste("{}");
    await user.click(screen.getByRole("button", { name: /load hms/i }));

    await waitFor(() => {
      expect(printersApi.loadHmsCatalog).toHaveBeenCalledWith("ws-1", {
        node_id: "node-1",
        json_str: "{}",
        lang: expect.any(String),
      });
    });
    expect(await screen.findByText(/12.*120/)).toBeInTheDocument();

    rerender(<PrinterHmsModal open onClose={vi.fn()} wsId="ws-1" nodes={[offlineNode]} canManage />);
    expect(screen.getByRole("button", { name: /decode/i })).toBeDisabled();
    expect(screen.getByRole("button", { name: /load hms/i })).toBeDisabled();
  });
});
