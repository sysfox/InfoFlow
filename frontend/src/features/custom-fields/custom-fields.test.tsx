import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CustomFieldsManager } from "./CustomFieldsManager";
import { IssueCustomFieldsPanel } from "./IssueCustomFieldsPanel";
import type { CustomFieldDef, IssueCustomFieldValue } from "./types";

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function renderWithQuery(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const SAMPLE_DEF: CustomFieldDef = {
  id: "cf-1",
  workspace_id: "ws-1",
  project_id: "proj-1",
  name: "Severity",
  field_key: "severity",
  field_type: "select",
  options: [
    { value: "low", label: "Low" },
    { value: "high", label: "High" },
  ],
  is_required: true,
  position: "a0",
  created_by: "u-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const SAMPLE_VALUES: IssueCustomFieldValue[] = [
  {
    field_id: "cf-select",
    field_key: "severity",
    name: "Severity",
    field_type: "select",
    options: [
      { value: "low", label: "Low" },
      { value: "high", label: "High" },
    ],
    is_required: true,
    position: "a0",
    value: "low",
    updated_by: null,
    updated_at: null,
  },
  {
    field_id: "cf-multi",
    field_key: "tags",
    name: "Tags",
    field_type: "multi_select",
    options: [
      { value: "frontend", label: "Frontend" },
      { value: "backend", label: "Backend" },
    ],
    is_required: false,
    position: "a1",
    value: ["frontend"],
    updated_by: null,
    updated_at: null,
  },
  {
    field_id: "cf-check",
    field_key: "verified",
    name: "Verified",
    field_type: "checkbox",
    options: [],
    is_required: false,
    position: "a2",
    value: false,
    updated_by: null,
    updated_at: null,
  },
];

describe("custom-fields", () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe("CustomFieldsManager", () => {
    it("renders empty state and load error state cleanly", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [] }));
      const { unmount } = renderWithQuery(
        <CustomFieldsManager workspaceId="ws-1" projectId="proj-1" />
      );
      expect(await screen.findByText("No custom fields defined")).toBeInTheDocument();
      unmount();

      fetchMock.mockResolvedValueOnce(
        jsonResponse({ error: { code: "FAIL", message: "Oops" } }, 500)
      );
      renderWithQuery(<CustomFieldsManager workspaceId="ws-1" projectId="proj-1" />);
      expect(await screen.findByText("Failed to load custom fields")).toBeInTheDocument();
    });

    it("creates a select custom field with labeled controls and handles save error inside modal", async () => {
      const user = userEvent.setup();
      let postCalls = 0;
      let capturedBody: Record<string, unknown> | null = null;
      fetchMock.mockImplementation(async (_input, init) => {
        if (init?.method === "POST") {
          postCalls += 1;
          capturedBody = JSON.parse(String(init.body)) as Record<string, unknown>;
          if (postCalls === 1) {
            return jsonResponse({ error: { code: "FAIL", message: "Bad" } }, 500);
          }
          return jsonResponse({ data: SAMPLE_DEF });
        }
        return jsonResponse({ data: [SAMPLE_DEF] });
      });

      renderWithQuery(<CustomFieldsManager workspaceId="ws-1" projectId="proj-1" />);
      expect(await screen.findByText("Severity")).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "New field" }));
      await user.type(screen.getByLabelText("Name"), "Environment");
      await user.selectOptions(screen.getByLabelText("Type"), "select");
      await user.type(screen.getByLabelText("Options (comma-separated)"), "dev, prod");
      await user.click(screen.getByRole("button", { name: "Create field" }));

      expect(await screen.findByText("Operation failed")).toBeInTheDocument();
      expect(capturedBody).toMatchObject({
        name: "Environment",
        field_key: "environment",
        field_type: "select",
        options: [
          { value: "dev", label: "dev" },
          { value: "prod", label: "prod" },
        ],
      });

      await user.click(screen.getByRole("button", { name: "Create field" }));
      await waitFor(() => {
        expect(postCalls).toBe(2);
      });
    });

    it("hides mutation controls in readOnly mode", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [SAMPLE_DEF] }));
      renderWithQuery(
        <CustomFieldsManager workspaceId="ws-1" projectId="proj-1" readOnly />
      );
      expect(await screen.findByText("Severity")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New field" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    });
  });

  describe("IssueCustomFieldsPanel", () => {
    it("returns null when empty and renders error message on query failure", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [] }));
      const { container, unmount } = renderWithQuery(
        <IssueCustomFieldsPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );
      await waitFor(() => {
        expect(fetchMock).toHaveBeenCalledTimes(1);
        expect(container).toBeEmptyDOMElement();
      });
      unmount();

      fetchMock.mockResolvedValueOnce(
        jsonResponse({ error: { code: "FAIL", message: "Oops" } }, 500)
      );
      renderWithQuery(
        <IssueCustomFieldsPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );
      expect(await screen.findByText("Failed to load custom fields")).toBeInTheDocument();
    });

    it("renders labeled controls, tracks dirty edits, and saves values", async () => {
      const user = userEvent.setup();
      let savedValues: Array<{ field_id: string; value: unknown }> | null = null;
      fetchMock.mockImplementation(async (_input, init) => {
        if (init?.method === "PUT") {
          const parsed = JSON.parse(String(init.body)) as {
            values: Array<{ field_id: string; value: unknown }>;
          };
          savedValues = parsed.values;
          return jsonResponse({ data: SAMPLE_VALUES });
        }
        return jsonResponse({ data: SAMPLE_VALUES });
      });

      renderWithQuery(
        <IssueCustomFieldsPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );

      const selectEl = await screen.findByLabelText(/Severity/);
      expect(selectEl).toHaveValue("low");
      expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();

      await user.selectOptions(selectEl, "high");

      const group = screen.getByRole("group", { name: "Tags" });
      expect(group).toBeInTheDocument();
      const backendBtn = screen.getByRole("button", { name: "Backend" });
      expect(backendBtn).toHaveAttribute("aria-pressed", "false");
      await user.click(backendBtn);
      expect(backendBtn).toHaveAttribute("aria-pressed", "true");

      await user.click(screen.getByLabelText("Verified"));

      await user.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => {
        expect(savedValues).toEqual(
          expect.arrayContaining([
            { field_id: "cf-select", value: "high" },
            { field_id: "cf-multi", value: ["frontend", "backend"] },
            { field_id: "cf-check", value: true },
          ])
        );
      });
    });
  });
});
