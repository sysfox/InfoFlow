import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "../../../i18n";
import { McpGuideCard, resolveMcpEndpointUrl } from "./McpGuideCard";

describe("McpGuideCard", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    delete window.__INFOFLOW_CONFIG__;
  });

  afterEach(() => {
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  it("resolves MCP endpoint URL from runtime config or window origin", () => {
    expect(resolveMcpEndpointUrl()).toBe(`${window.location.origin}/api/v1/mcp`);

    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.infoflow.example.com/" };
    expect(resolveMcpEndpointUrl()).toBe("https://api.infoflow.example.com/api/v1/mcp");
  });

  it("renders endpoint, workspace id, client tabs, and collapsible tools list", async () => {
    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.example.com" };
    const user = userEvent.setup();

    render(<McpGuideCard workspaceId="ws-1234-5678" />);

    expect(screen.getByText("MCP integration")).toBeInTheDocument();
    expect(screen.getByText("https://api.example.com/api/v1/mcp")).toBeInTheDocument();
    expect(screen.getByText("ws-1234-5678")).toBeInTheDocument();

    // Default tab is Claude Code
    const tablist = screen.getByRole("tablist", { name: "MCP client configuration" });
    expect(within(tablist).getByRole("tab", { name: "Claude Code" })).toHaveAttribute(
      "aria-selected",
      "true"
    );
    expect(screen.getByRole("tabpanel")).toHaveTextContent("claude mcp add --transport http infoflow");

    // Keyboard navigation moves selection to Cursor
    const claudeTab = within(tablist).getByRole("tab", { name: "Claude Code" });
    claudeTab.focus();
    await user.keyboard("{ArrowRight}");
    expect(within(tablist).getByRole("tab", { name: "Cursor" })).toHaveAttribute(
      "aria-selected",
      "true"
    );
    expect(screen.getByRole("tabpanel")).toHaveTextContent(".cursor/mcp.json");
    expect(screen.getByRole("tabpanel")).toHaveTextContent("${env:INFOFLOW_TOKEN}");

    // Switch to VS Code, Codex, Antigravity, cURL
    await user.click(within(tablist).getByRole("tab", { name: "VS Code" }));
    expect(screen.getByRole("tabpanel")).toHaveTextContent("${input:infoflow-token}");

    await user.click(within(tablist).getByRole("tab", { name: "Codex" }));
    expect(screen.getByRole("tabpanel")).toHaveTextContent('bearer_token_env_var = "INFOFLOW_TOKEN"');
    expect(screen.getByRole("tabpanel")).toHaveTextContent("codex mcp add infoflow");

    await user.click(within(tablist).getByRole("tab", { name: "Antigravity" }));
    expect(screen.getByRole("tabpanel")).toHaveTextContent('"serverUrl": "https://api.example.com/api/v1/mcp"');
    expect(screen.getByRole("tabpanel")).toHaveTextContent("agy mcp add");

    await user.click(within(tablist).getByRole("tab", { name: "cURL" }));
    expect(screen.getByRole("tabpanel")).toHaveTextContent('"method":"tools/list"');

    // Expand tools summary and verify all 20 tools are listed
    await user.click(screen.getByText("Available tools (20)"));
    for (const toolName of [
      "list_compute_nodes",
      "get_compute_node_queue",
      "upload_compute_bundle",
      "create_compute_bundle_upload_url",
      "complete_compute_bundle_upload",
      "submit_compute_job",
      "get_compute_job",
      "get_compute_job_logs",
      "cancel_compute_job",
      "list_compute_job_artifacts",
      "read_compute_artifact_text",
      "get_compute_artifact_download_url",
      "list_inbox",
      "mark_inbox_read",
      "list_intake",
      "accept_intake",
      "list_my_issues",
      "get_project_insights",
      "list_page_backlinks",
      "list_entity_links",
    ]) {
      expect(screen.getByText(toolName)).toBeInTheDocument();
    }
  });

  it("renders Chinese translations when language is zh-CN", async () => {
    await i18n.changeLanguage("zh-CN");
    render(<McpGuideCard workspaceId="ws-zh" />);

    expect(screen.getByText("MCP 接入指引")).toBeInTheDocument();
    expect(screen.getByText("服务端点")).toBeInTheDocument();
    expect(screen.getByText("工作区 ID")).toBeInTheDocument();
    expect(screen.getByText("可用工具（20）")).toBeInTheDocument();
  });
});
