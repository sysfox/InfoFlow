import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import * as checkinsApi from "./api";
import { CheckinsPage } from "./CheckinsPage";
import type { CheckinDateGroup, CheckinItem } from "./types";

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const SAMPLE_CHECKIN: CheckinItem = {
  id: "ck-1",
  workspace_id: "ws-1",
  project_id: null,
  title: "Daily standup",
  prompt: "What is next?",
  schedule_cron: "0 9 * * 1-5",
  participant_ids: [],
  is_enabled: true,
  created_by: "u-1",
  response_count: 1,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const SAMPLE_GROUPS: CheckinDateGroup[] = [
  {
    response_date: "2026-12-30",
    responses: [
      {
        id: "r-1",
        checkin_id: "ck-1",
        user_id: "u-1",
        author: { id: "u-1", name: "Alice", email: "a@example.com", avatar_color: "#222" },
        response_date: "2026-12-30",
        body: "Shipped PR",
        mood: "good",
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
      },
    ],
  },
];

describe("CheckinsPage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders check-ins and submits a response with mood", async () => {
    const user = userEvent.setup();
    vi.spyOn(checkinsApi, "fetchCheckins").mockResolvedValue([SAMPLE_CHECKIN]);
    vi.spyOn(checkinsApi, "fetchCheckinResponses").mockResolvedValue(SAMPLE_GROUPS);
    const submitSpy = vi.spyOn(checkinsApi, "upsertCheckinResponse").mockResolvedValue(
      SAMPLE_GROUPS[0].responses[0]
    );

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/checkins"]}>
          <Routes>
            <Route path="/w/:wsId/checkins" element={<CheckinsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Shipped PR")).toBeInTheDocument();
    expect(screen.getByLabelText("Date")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Great" }));
    await user.type(screen.getByLabelText("Share your update..."), "All tests green");
    await user.click(screen.getByRole("button", { name: "Submit response" }));

    await waitFor(() =>
      expect(submitSpy).toHaveBeenCalledWith(
        "ws-1",
        "ck-1",
        expect.objectContaining({ body: "All tests green", mood: "great" })
      )
    );
  });

  it("shows error state when check-ins fail to load", async () => {
    vi.spyOn(checkinsApi, "fetchCheckins").mockRejectedValue(new Error("boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/checkins"]}>
          <Routes>
            <Route path="/w/:wsId/checkins" element={<CheckinsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load check-ins");
  });

  it("shows error state when responses fail to load", async () => {
    vi.spyOn(checkinsApi, "fetchCheckins").mockResolvedValue([SAMPLE_CHECKIN]);
    vi.spyOn(checkinsApi, "fetchCheckinResponses").mockRejectedValue(new Error("resp fail"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/checkins"]}>
          <Routes>
            <Route path="/w/:wsId/checkins" element={<CheckinsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Failed to load check-ins")).toBeInTheDocument();
  });
});
