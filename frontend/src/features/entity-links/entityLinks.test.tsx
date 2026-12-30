import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import i18n from "../../i18n";
import { EntityLinkedIssuesSection } from "./EntityLinkedIssuesSection";
import { IssueEntityLinksPanel } from "./IssueEntityLinksPanel";
import type { EntityLink, LinkedIssueSummary } from "./types";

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

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function wrap(ui: React.ReactElement) {
  return <QueryClientProvider client={makeQueryClient()}>{ui}</QueryClientProvider>;
}

const VALID_UUID = "11111111-2222-3333-4444-555555555555";

describe("EntityLinkedIssuesSection", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("guards against non-array API payloads without throwing", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(okJson({ unexpected: true }));

    render(wrap(<EntityLinkedIssuesSection wsId="ws-1" entityType="printer" entityId="p-1" />));

    expect(await screen.findByText("No linked issues")).toBeInTheDocument();
  });

  it("renders linked issues and calls onOpenIssue when clicked", async () => {
    const item: LinkedIssueSummary = {
      link_id: "lnk-1",
      issue_id: "iss-1",
      project_id: "proj-1",
      identifier: "IF-42",
      title: "Fix bed leveling timeout",
      priority: "high",
      state_name: "In Progress",
      state_color: "#3b82f6",
      state_group: "started",
      label: "",
      created_at: "2026-12-01T00:00:00Z",
    };
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(okJson([item]));

    const onOpenIssue = vi.fn();
    const user = userEvent.setup();

    render(
      wrap(
        <EntityLinkedIssuesSection
          wsId="ws-1"
          entityType="printer"
          entityId="p-1"
          onOpenIssue={onOpenIssue}
        />
      )
    );

    const btn = await screen.findByRole("button", { name: /IF-42.*Fix bed leveling timeout/ });
    expect(screen.getByText("In Progress")).toBeInTheDocument();
    expect(screen.getByText("High")).toBeInTheDocument();

    await user.click(btn);
    expect(onOpenIssue).toHaveBeenCalledWith("proj-1", "iss-1", item);
  });

  it("renders load error when API request fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "boom", 500));

    render(wrap(<EntityLinkedIssuesSection wsId="ws-1" entityType="node" entityId="n-1" />));

    expect(await screen.findByText("Failed to load links")).toBeInTheDocument();
  });
});

describe("IssueEntityLinksPanel", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("validates UUID before creating a link and supports creating and unlinking", async () => {
    const created: EntityLink = {
      id: "link-1",
      workspace_id: "ws-1",
      project_id: "proj-1",
      issue_id: "iss-1",
      entity_type: "node",
      entity_id: VALID_UUID,
      label: "Primary GPU",
      metadata: {},
      created_by: "u-1",
      created_at: "2026-12-01T00:00:00Z",
      live: {
        exists: true,
        name: "gpu-01",
        status: "online",
        summary: "RTX 4090",
      },
    };

    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      const method = init?.method ?? "GET";
      if (method === "GET") return okJson([]);
      if (method === "POST") return okJson(created, 201);
      if (method === "DELETE") return okJson({ deleted: true, id: "link-1" });
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const user = userEvent.setup();
    render(wrap(<IssueEntityLinksPanel wsId="ws-1" projId="proj-1" issueId="iss-1" />));

    expect(await screen.findByText("No linked entities")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Link Entity" }));
    await user.type(screen.getByLabelText("Entity ID"), "not-a-uuid");
    await user.click(screen.getByRole("button", { name: "Link" }));
    expect(screen.getByText("Enter a valid UUID")).toBeInTheDocument();

    const idInput = screen.getByLabelText("Entity ID");
    await user.clear(idInput);
    await user.type(idInput, VALID_UUID);
    await user.type(screen.getByLabelText("Label"), "Primary GPU");
    await user.click(screen.getByRole("button", { name: "Link" }));

    expect(await screen.findByText("gpu-01")).toBeInTheDocument();
    expect(screen.getByText("online")).toBeInTheDocument();
    expect(screen.getByText("RTX 4090")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Unlink" }));
    await waitFor(() => expect(screen.queryByText("gpu-01")).not.toBeInTheDocument());
    expect(fetchSpy).toHaveBeenCalledWith(
      expect.stringContaining("/entity-links/link-1"),
      expect.objectContaining({ method: "DELETE" })
    );
  });

  it("hides write actions when canWrite is false and renders deleted badge for missing entity", async () => {
    const link: EntityLink = {
      id: "link-2",
      workspace_id: "ws-1",
      project_id: "proj-1",
      issue_id: "iss-1",
      entity_type: "page",
      entity_id: VALID_UUID,
      label: "Old Spec",
      metadata: {},
      created_by: "u-1",
      created_at: "2026-12-01T00:00:00Z",
      live: { exists: false },
    };
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(okJson([link]));

    render(
      wrap(<IssueEntityLinksPanel wsId="ws-1" projId="proj-1" issueId="iss-1" canWrite={false} />)
    );

    expect(await screen.findByText("Old Spec")).toBeInTheDocument();
    expect(screen.getByText("Deleted")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link Entity" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Unlink" })).not.toBeInTheDocument();
  });

  it("renders error message when loading links fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "db down", 500));

    render(wrap(<IssueEntityLinksPanel wsId="ws-1" projId="proj-1" issueId="iss-1" />));

    expect(await screen.findByText("Failed to load links")).toBeInTheDocument();
  });
});
