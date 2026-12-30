import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AiAssistActions } from "./AiAssistActions";
import { AiSettingsPanel } from "./AiSettingsPanel";
import type { AISettingsView, AIStatusView } from "./types";

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function renderWithQuery(ui: React.ReactElement) {
  const client = createQueryClient();
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const SAMPLE_SETTINGS: AISettingsView = {
  enabled: true,
  provider: "openai",
  base_url: "https://api.openai.com/v1",
  model: "gpt-4o-mini",
  has_api_key: true,
  api_key_hint: "sk-...abcd",
  temperature: 0.3,
  max_tokens: 1024,
  timeout_sec: 30,
  allow_issue_assist: true,
  allow_page_assist: true,
  allow_triage_assist: false,
  allow_standup_summary: true,
  updated_by: "u-1",
  updated_at: "2026-01-01T00:00:00Z",
};

const SAMPLE_STATUS: AIStatusView = {
  enabled: true,
  configured: true,
  allow_issue_assist: true,
  allow_page_assist: true,
  allow_triage_assist: false,
  allow_standup_summary: true,
};

describe("ai-assist", () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe("AiSettingsPanel", () => {
    it("renders labeled controls and keeps API key masked as a password field", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: SAMPLE_SETTINGS }));

      renderWithQuery(<AiSettingsPanel />);

      expect(await screen.findByLabelText("Provider")).toHaveValue("openai");
      expect(screen.getByLabelText("Model")).toHaveValue("gpt-4o-mini");
      expect(screen.getByLabelText("Base URL")).toHaveValue("https://api.openai.com/v1");
      expect(screen.getByLabelText("Temperature")).toHaveValue(0.3);
      expect(screen.getByLabelText("Max Tokens")).toHaveValue(1024);
      expect(screen.getByLabelText("Timeout (s)")).toHaveValue(30);

      const apiKeyInput = screen.getByLabelText("API Key");
      expect(apiKeyInput).toHaveAttribute("type", "password");
      expect(apiKeyInput).toHaveAttribute("autocomplete", "new-password");
      expect(apiKeyInput).toHaveValue("");
      expect(screen.getByText("Saved: sk-...abcd")).toBeInTheDocument();
    });

    it("clears existing API key when Clear Key is clicked and saves payload", async () => {
      const user = userEvent.setup();
      let capturedBody: Record<string, unknown> | null = null;
      fetchMock.mockImplementation(async (input, init) => {
        const url = String(input);
        if (url.endsWith("/api/v1/admin/ai-settings") && init?.method === "PATCH") {
          capturedBody = JSON.parse(String(init.body)) as Record<string, unknown>;
          return jsonResponse({
            data: { ...SAMPLE_SETTINGS, has_api_key: false, api_key_hint: "" },
          });
        }
        return jsonResponse({ data: SAMPLE_SETTINGS });
      });

      renderWithQuery(<AiSettingsPanel />);

      await screen.findByLabelText("Provider");
      await user.click(screen.getByRole("button", { name: "Clear Key" }));
      expect(screen.queryByText("Saved: sk-...abcd")).not.toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(await screen.findByText("Saved")).toBeInTheDocument();
      expect(capturedBody).toMatchObject({ clear_api_key: true });
      expect(capturedBody).not.toHaveProperty("api_key");
    });

    it("shows admin required message on 403 and generic error on 500", async () => {
      fetchMock.mockResolvedValueOnce(
        jsonResponse({ error: { code: "FORBIDDEN", message: "Forbidden" } }, 403)
      );
      const { unmount } = renderWithQuery(<AiSettingsPanel />);
      expect(
        await screen.findByText("System administrator privileges are required")
      ).toBeInTheDocument();
      unmount();

      fetchMock.mockImplementation(async () =>
        jsonResponse({ error: { code: "INTERNAL", message: "Boom" } }, 500)
      );
      renderWithQuery(<AiSettingsPanel />);
      expect(
        await screen.findByText("Failed to load AI settings", {}, { timeout: 3000 })
      ).toBeInTheDocument();
    });

    it("shows connection test success and failure messages", async () => {
      const user = userEvent.setup();
      fetchMock
        .mockResolvedValueOnce(jsonResponse({ data: SAMPLE_SETTINGS }))
        .mockResolvedValueOnce(
          jsonResponse({ data: { ok: true, latency_ms: 120, model: "gpt-4o-mini" } })
        )
        .mockResolvedValueOnce(
          jsonResponse({ error: { code: "BAD_GATEWAY", message: "Timeout" } }, 502)
        );

      renderWithQuery(<AiSettingsPanel />);
      await screen.findByLabelText("Provider");

      await user.click(screen.getByRole("button", { name: "Test Connection" }));
      expect(await screen.findByText("Connected (120ms · gpt-4o-mini)")).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Test Connection" }));
      expect(await screen.findByText("Failed: Timeout")).toBeInTheDocument();
    });
  });

  describe("AiAssistActions", () => {
    it("hides or renders unavailable badge when disabled", async () => {
      fetchMock.mockResolvedValueOnce(
        jsonResponse({ data: { ...SAMPLE_STATUS, enabled: false } })
      );
      const { unmount } = renderWithQuery(<AiAssistActions wsId="ws-1" mode="page" />);
      expect(await screen.findByText("AI unavailable")).toBeInTheDocument();
      unmount();

      fetchMock.mockResolvedValueOnce(
        jsonResponse({ data: { ...SAMPLE_STATUS, enabled: false } })
      );
      const { container } = renderWithQuery(
        <AiAssistActions wsId="ws-1" mode="page" hideWhenDisabled />
      );
      await waitFor(() => {
        expect(fetchMock).toHaveBeenCalledTimes(2);
      });
      expect(container).toBeEmptyDOMElement();
    });

    it("summarizes a page and renders key points in a modal", async () => {
      const user = userEvent.setup();
      fetchMock.mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/ai/status")) return jsonResponse({ data: SAMPLE_STATUS });
        return jsonResponse({
          data: { summary: "Short summary text", key_points: ["First point", "Second point"] },
        });
      });

      renderWithQuery(
        <AiAssistActions wsId="ws-1" mode="page" pageId="p-1" title="Doc" content="Body" />
      );

      await user.click(await screen.findByRole("button", { name: "Summarize" }));
      expect(await screen.findByText("Short summary text")).toBeInTheDocument();
      expect(screen.getByText("First point")).toBeInTheDocument();
      expect(screen.getByText("Second point")).toBeInTheDocument();
    });

    it("extracts actions with known and unknown priority fallback and triggers callback", async () => {
      const user = userEvent.setup();
      const onActionSelect = vi.fn();
      fetchMock.mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/ai/status")) return jsonResponse({ data: SAMPLE_STATUS });
        return jsonResponse({
          data: {
            items: [
              { title: "Fix crash", description: "Null check", priority: "high" },
              { title: "Audit logs", description: "", priority: "custom_prio" },
            ],
          },
        });
      });

      renderWithQuery(
        <AiAssistActions
          wsId="ws-1"
          mode="actions"
          projectId="proj-1"
          text="Notes"
          onActionSelect={onActionSelect}
        />
      );

      await user.click(await screen.findByRole("button", { name: "Extract Actions" }));
      expect(await screen.findByText("Fix crash")).toBeInTheDocument();
      expect(screen.getByText("High")).toBeInTheDocument();
      expect(screen.getByText("custom_prio")).toBeInTheDocument();

      const createButtons = screen.getAllByRole("button", { name: "Create" });
      await user.click(createButtons[0]);
      expect(onActionSelect).toHaveBeenCalledWith({
        title: "Fix crash",
        description: "Null check",
        priority: "high",
      });
    });

    it("drafts an update, applies it, and shows error message on failure", async () => {
      const user = userEvent.setup();
      const onDraftApply = vi.fn();
      fetchMock.mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/ai/status")) return jsonResponse({ data: SAMPLE_STATUS });
        return jsonResponse({
          data: { title: "Weekly Update", body: "Shipped v1", health: "on_track" },
        });
      });

      const { unmount } = renderWithQuery(
        <AiAssistActions
          wsId="ws-1"
          mode="update"
          projectId="proj-1"
          onDraftApply={onDraftApply}
        />
      );

      await user.click(await screen.findByRole("button", { name: "Draft Update" }));
      expect(await screen.findByText("Weekly Update")).toBeInTheDocument();
      expect(screen.getByText("On Track")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Apply Draft" }));
      expect(onDraftApply).toHaveBeenCalledWith({
        title: "Weekly Update",
        body: "Shipped v1",
        health: "on_track",
      });
      unmount();

      fetchMock.mockImplementation(async (input) => {
        const url = String(input);
        if (url.endsWith("/ai/status")) return jsonResponse({ data: SAMPLE_STATUS });
        return jsonResponse({ error: { code: "FAIL", message: "Provider down" } }, 500);
      });
      renderWithQuery(<AiAssistActions wsId="ws-1" mode="page" pageId="p-1" />);
      await user.click(await screen.findByRole("button", { name: "Summarize" }));
      expect(await screen.findByText("Provider down")).toBeInTheDocument();
    });
  });
});
