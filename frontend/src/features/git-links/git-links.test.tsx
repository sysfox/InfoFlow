import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { GitIntegrationsPanel } from "./GitIntegrationsPanel";
import { IssueGitLinksPanel } from "./IssueGitLinksPanel";
import type { CreatedGitIntegration, GitIntegration, IssueGitLink } from "./types";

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

const SAMPLE_INTEGRATION: GitIntegration = {
  id: "git-1",
  workspace_id: "ws-1",
  project_id: "proj-1",
  provider: "github",
  repo_full_name: "acme/infoflow",
  has_webhook_secret: true,
  is_enabled: true,
  auto_link_issues: true,
  auto_transition_state_id: null,
  created_by: "u-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const CREATED_INTEGRATION: CreatedGitIntegration = {
  ...SAMPLE_INTEGRATION,
  id: "git-2",
  repo_full_name: "acme/new-repo",
  webhook_url: "https://example.com/webhooks/git/2",
  webhook_secret: "whsec_secret123",
};

describe("git-links", () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    fetchMock.mockReset();
    vi.stubGlobal("fetch", fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  describe("GitIntegrationsPanel", () => {
    it("renders empty state and load error state cleanly", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [] }));
      const { unmount } = renderWithQuery(
        <GitIntegrationsPanel workspaceId="ws-1" projectId="proj-1" />
      );
      expect(await screen.findByText("No Git integrations yet")).toBeInTheDocument();
      unmount();

      fetchMock.mockResolvedValueOnce(
        jsonResponse({ error: { code: "FAIL", message: "Oops" } }, 500)
      );
      renderWithQuery(<GitIntegrationsPanel workspaceId="ws-1" projectId="proj-1" />);
      expect(await screen.findByText("Failed to load data")).toBeInTheDocument();
    });

    it("creates an integration using labeled controls and shows one-time webhook secret", async () => {
      const user = userEvent.setup();
      fetchMock.mockImplementation(async (_input, init) => {
        if (init?.method === "POST") {
          return jsonResponse({ data: CREATED_INTEGRATION });
        }
        return jsonResponse({ data: [SAMPLE_INTEGRATION] });
      });

      renderWithQuery(<GitIntegrationsPanel workspaceId="ws-1" projectId="proj-1" />);
      expect(await screen.findByText("acme/infoflow")).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Add integration" }));
      await user.selectOptions(screen.getByLabelText("Provider"), "gitlab");
      await user.type(screen.getByLabelText("Repository (owner/repo)"), "acme/new-repo");
      await user.click(screen.getByRole("button", { name: "Create integration" }));

      expect(await screen.findByText("Webhook secret (shown once)")).toBeInTheDocument();
      expect(screen.getByLabelText("Webhook URL")).toHaveValue(
        "https://example.com/webhooks/git/2"
      );
      expect(screen.getByLabelText("Secret")).toHaveValue("whsec_secret123");
      expect(screen.getAllByRole("button", { name: "Copy" })).toHaveLength(2);
    });

    it("hides mutation controls in readOnly mode", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [SAMPLE_INTEGRATION] }));
      renderWithQuery(
        <GitIntegrationsPanel workspaceId="ws-1" projectId="proj-1" readOnly />
      );
      expect(await screen.findByText("acme/infoflow")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Add integration" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    });
  });

  describe("IssueGitLinksPanel", () => {
    it("renders empty state and load error state cleanly", async () => {
      fetchMock.mockResolvedValueOnce(jsonResponse({ data: [] }));
      const { unmount } = renderWithQuery(
        <IssueGitLinksPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );
      expect(await screen.findByText("No Git links yet")).toBeInTheDocument();
      unmount();

      fetchMock.mockResolvedValueOnce(
        jsonResponse({ error: { code: "FAIL", message: "Oops" } }, 500)
      );
      renderWithQuery(
        <IssueGitLinksPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );
      expect(await screen.findByText("Failed to load data")).toBeInTheDocument();
    });

    it("only renders safe http/https anchor URLs and blocks unsafe schemes", async () => {
      const links: IssueGitLink[] = [
        {
          id: "l-https",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "pr",
          ref_id: "#1",
          title: "Safe HTTPS PR",
          url: "https://github.com/acme/repo/pull/1",
          status: "open",
          author_name: "alice",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "l-http",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "commit",
          ref_id: "abc123",
          title: "Safe HTTP Commit",
          url: "http://git.internal/commit/abc123",
          status: "",
          author_name: "bob",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "l-js",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "pr",
          ref_id: "#2",
          title: "JS XSS Attempt",
          url: "javascript:alert(1)",
          status: "",
          author_name: "mallory",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "l-data",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "pr",
          ref_id: "#3",
          title: "Data URI Attempt",
          url: "data:text/html,<script>alert(1)</script>",
          status: "",
          author_name: "mallory",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "l-file",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "branch",
          ref_id: "feat/x",
          title: "File URI Attempt",
          url: "file:///etc/passwd",
          status: "",
          author_name: "mallory",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "l-bad",
          workspace_id: "ws-1",
          issue_id: "i-1",
          integration_id: null,
          kind: "commit",
          ref_id: "deadbeef",
          title: "Malformed URL",
          url: "not-a-valid-url",
          status: "",
          author_name: "eve",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ];

      fetchMock.mockResolvedValueOnce(jsonResponse({ data: links }));
      renderWithQuery(
        <IssueGitLinksPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );

      const httpsLink = await screen.findByRole("link", { name: "Safe HTTPS PR" });
      expect(httpsLink).toHaveAttribute("href", "https://github.com/acme/repo/pull/1");
      expect(httpsLink).toHaveAttribute("target", "_blank");
      expect(httpsLink).toHaveAttribute("rel", "noopener noreferrer");

      const httpLink = screen.getByRole("link", { name: "Safe HTTP Commit" });
      expect(httpLink).toHaveAttribute("href", "http://git.internal/commit/abc123");

      // Unsafe/malformed rows still show text, never an anchor tag
      expect(screen.getByText("JS XSS Attempt")).toBeInTheDocument();
      expect(screen.getByText("Data URI Attempt")).toBeInTheDocument();
      expect(screen.getByText("File URI Attempt")).toBeInTheDocument();
      expect(screen.getByText("Malformed URL")).toBeInTheDocument();
      expect(screen.queryAllByRole("link")).toHaveLength(2);
    });

    it("adds a new git link using labeled controls", async () => {
      const user = userEvent.setup();
      let capturedBody: Record<string, unknown> | null = null;
      fetchMock.mockImplementation(async (_input, init) => {
        if (init?.method === "POST") {
          capturedBody = JSON.parse(String(init.body)) as Record<string, unknown>;
          return jsonResponse({
            data: {
              id: "l-new",
              workspace_id: "ws-1",
              issue_id: "i-1",
              integration_id: null,
              ...capturedBody,
              status: "",
              author_name: "",
              created_at: "2026-01-01T00:00:00Z",
              updated_at: "2026-01-01T00:00:00Z",
            },
          });
        }
        return jsonResponse({ data: [] });
      });

      renderWithQuery(
        <IssueGitLinksPanel workspaceId="ws-1" projectId="proj-1" issueId="i-1" />
      );
      await screen.findByText("No Git links yet");

      await user.click(screen.getByRole("button", { name: "Link Git ref" }));
      await user.selectOptions(screen.getByLabelText("Kind"), "commit");
      await user.type(screen.getByLabelText("Ref / SHA / PR#"), "abc1234");
      await user.type(screen.getByLabelText("Title"), "Fix typo");
      await user.type(screen.getByLabelText("URL"), "https://github.com/acme/repo/commit/abc1234");
      await user.click(screen.getByRole("button", { name: "Add" }));

      await waitFor(() => {
        expect(capturedBody).toEqual({
          kind: "commit",
          ref_id: "abc1234",
          title: "Fix typo",
          url: "https://github.com/acme/repo/commit/abc1234",
        });
      });
    });
  });
});
