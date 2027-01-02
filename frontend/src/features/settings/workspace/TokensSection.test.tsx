import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import i18n from "../../../i18n";
import { TokensSection } from "./TokensSection";
import type { TokenRow } from "../constants";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

describe("TokensSection scopes", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders scope badges for scoped and legacy tokens", async () => {
    const tokens: TokenRow[] = [
      {
        id: "t-1",
        name: "Legacy CI",
        prefix: "if_pat_legac",
        last_used_at: null,
        expires_at: null,
        created_at: "2027-01-01T00:00:00Z",
      },
      {
        id: "t-2",
        name: "Node Reader",
        prefix: "if_pat_nodes",
        scopes: ["read", "nodes"],
        last_used_at: null,
        expires_at: null,
        created_at: "2027-01-02T00:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockResolvedValue(okJson(tokens));
    render(wrap(<TokensSection />));

    expect(await screen.findByText("Legacy CI")).toBeInTheDocument();
    const table = within(screen.getByRole("table"));
    expect(table.getByText("Full access (*)")).toBeInTheDocument();
    expect(table.getByText("Read")).toBeInTheDocument();
    expect(table.getByText("Nodes")).toBeInTheDocument();
  });

  it("submits selected granular scopes and validates empty selection", async () => {
    let submittedBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      if ((init?.method ?? "GET") === "GET") return okJson([]);
      submittedBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return okJson(
        {
          token: "if_pat_secret_123",
          item: {
            id: "t-new",
            name: String(submittedBody.name),
            prefix: "if_pat_secre",
            scopes: submittedBody.scopes,
            last_used_at: null,
            expires_at: null,
            created_at: "2027-01-02T00:00:00Z",
          },
        },
        201
      );
    });

    const user = userEvent.setup();
    render(wrap(<TokensSection />));

    await user.click((await screen.findAllByRole("button", { name: /New token/i }))[0]);
    await user.type(screen.getByLabelText(/Token name/i), "CI Reader");

    // Unchecking Full access (*) with no other scope selected shows validation error.
    await user.click(screen.getByLabelText("Full access (*)"));
    await user.click(screen.getByRole("button", { name: /Create token/i }));
    expect(await screen.findByText("Select at least one scope.")).toBeInTheDocument();

    // Selecting granular scopes clears error and submits them.
    await user.click(screen.getByLabelText("Read"));
    await user.click(screen.getByLabelText("Compute"));
    await user.click(screen.getByRole("button", { name: /Create token/i }));

    await waitFor(() => {
      expect(submittedBody).toMatchObject({
        name: "CI Reader",
        scopes: ["read", "compute"],
      });
    });
  });
});
