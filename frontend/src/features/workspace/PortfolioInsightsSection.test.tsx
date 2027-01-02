import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import i18n from "../../i18n";
import { api } from "../../api/client";
import { PortfolioInsightsSection, type WorkspaceInsights } from "./PortfolioInsightsSection";

function makeClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

const SAMPLE_INSIGHTS: WorkspaceInsights = {
  project_count: 2,
  open_issue_count: 9,
  completed_issue_count: 6,
  overdue_issue_count: 2,
  total_issue_count: 15,
  pending_intake_count: 3,
  per_project: [
    {
      id: "p-1",
      identifier: "CORE",
      name: "Core Launch",
      is_private: false,
      total_issues: 10,
      open_issues: 6,
      completed_issues: 4,
      overdue_issues: 2,
    },
    {
      id: "p-2",
      identifier: "PLAT",
      name: "Platform Core",
      is_private: true,
      total_issues: 5,
      open_issues: 3,
      completed_issues: 2,
      overdue_issues: 0,
    },
  ],
};

describe("PortfolioInsightsSection", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders KPI strip and per-project health rows with links", async () => {
    vi.spyOn(api, "getData").mockResolvedValue(SAMPLE_INSIGHTS);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter>
          <PortfolioInsightsSection wsId="ws-1" />
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Core Launch")).toBeInTheDocument();
    expect(screen.getByText("Platform Core")).toBeInTheDocument();
    expect(screen.getByText("2 overdue")).toBeInTheDocument();
    expect(screen.getAllByText("40%")).toHaveLength(2);
    expect(screen.getAllByRole("link", { name: "Insights" })[0]).toHaveAttribute(
      "href",
      "/w/ws-1/projects/p-1/insights"
    );
    expect(screen.getAllByRole("link", { name: "Issues" })[0]).toHaveAttribute(
      "href",
      "/w/ws-1/projects/p-1/issues"
    );
  });

  it("renders nothing when disabled (e.g. guest role)", () => {
    const getSpy = vi.spyOn(api, "getData");
    const { container } = render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter>
          <PortfolioInsightsSection wsId="ws-1" enabled={false} />
        </MemoryRouter>
      </QueryClientProvider>
    );
    expect(container.firstChild).toBeNull();
    expect(getSpy).not.toHaveBeenCalled();
  });

  it("shows localized error banner with retry on fetch failure", async () => {
    await i18n.changeLanguage("zh-CN");
    vi.spyOn(api, "getData").mockRejectedValue(new Error("network"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter>
          <PortfolioInsightsSection wsId="ws-1" />
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("加载洞察数据失败")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
  });
});
