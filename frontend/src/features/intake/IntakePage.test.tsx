import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import { api } from "../../api/client";
import * as intakeApi from "./api";
import { IntakePage } from "./IntakePage";
import { IntakePublicFormPage } from "./IntakePublicFormPage";
import type { IntakeForm, IntakeItem } from "./types";

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const SAMPLE_ITEM: IntakeItem = {
  id: "in-1",
  workspace_id: "ws-1",
  project_id: "p-1",
  form_id: null,
  source: "manual",
  status: "pending",
  title: "Crash on save",
  description: "Repro steps",
  priority: "high",
  reporter_id: null,
  reporter_name: "Bob",
  reporter_email: "bob@example.com",
  issue_id: null,
  duplicate_of_issue_id: null,
  snoozed_until: null,
  reviewed_by: null,
  reviewed_at: null,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const SAMPLE_FORM: IntakeForm = {
  id: "f-1",
  workspace_id: "ws-1",
  project_id: "p-1",
  name: "Bug reports",
  description: "Public bug form",
  is_enabled: true,
  default_state_id: null,
  default_priority: "medium",
  token: "tok-123",
  created_by: null,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

describe("intake helpers", () => {
  it("builds public form URL", () => {
    expect(intakeApi.buildPublicFormUrl({ ...SAMPLE_FORM, public_url: "https://a.test/f" })).toBe(
      "https://a.test/f"
    );
    expect(intakeApi.buildPublicFormUrl(SAMPLE_FORM)).toContain("/intake/tok-123");
    expect(intakeApi.buildPublicFormUrl({ ...SAMPLE_FORM, token: undefined })).toBeNull();
  });
});

describe("IntakePage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders items, accepts one, and shows translated duplicate placeholder", async () => {
    const user = userEvent.setup();
    vi.spyOn(intakeApi, "fetchIntakeItems").mockResolvedValue([SAMPLE_ITEM]);
    const acceptSpy = vi.spyOn(intakeApi, "acceptIntakeItem").mockResolvedValue({
      ...SAMPLE_ITEM,
      status: "accepted",
    });

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/p/p-1/intake"]}>
          <Routes>
            <Route path="/w/:wsId/p/:projId/intake" element={<IntakePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Crash on save")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Decline" })).toHaveAttribute("data-size", "sm");

    await user.click(screen.getByRole("button", { name: "Duplicate" }));
    expect(await screen.findByPlaceholderText("Issue UUID")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    await user.click(screen.getByRole("button", { name: "Accept" }));
    await waitFor(() => expect(acceptSpy).toHaveBeenCalledWith("ws-1", "p-1", "in-1"));
  });

  it("surfaces forms query error in forms modal", async () => {
    const user = userEvent.setup();
    vi.spyOn(api, "getData").mockResolvedValue({ access: { can_write: true } });
    vi.spyOn(intakeApi, "fetchIntakeItems").mockResolvedValue([]);
    vi.spyOn(intakeApi, "fetchIntakeForms").mockRejectedValue(new Error("fail"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/p/p-1/intake"]}>
          <Routes>
            <Route path="/w/:wsId/p/:projId/intake" element={<IntakePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    await user.click(await screen.findByRole("button", { name: "Forms" }));
    const dialog = await screen.findByRole("dialog", { name: "Intake forms" });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Failed to load intake queue");
    expect(within(dialog).getByLabelText("Form name")).toBeInTheDocument();
    const prioritySelect = within(dialog).getByLabelText("Priority");
    expect(prioritySelect).toBeInTheDocument();
    expect(prioritySelect.parentElement).toHaveClass("h-8");
  });

  it("shows only one primary create CTA when pending queue is empty", async () => {
    vi.spyOn(api, "getData").mockResolvedValue({ access: { can_write: true } });
    vi.spyOn(intakeApi, "fetchIntakeItems").mockResolvedValue([]);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/p/p-1/intake"]}>
          <Routes>
            <Route path="/w/:wsId/p/:projId/intake" element={<IntakePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("No intake items")).toBeInTheDocument();
    expect(await screen.findAllByRole("button", { name: "New item" })).toHaveLength(1);
  });

  it("shows load error when intake list fails", async () => {
    vi.spyOn(intakeApi, "fetchIntakeItems").mockRejectedValue(new Error("boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/p/p-1/intake"]}>
          <Routes>
            <Route path="/w/:wsId/p/:projId/intake" element={<IntakePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Failed to load intake queue")).toBeInTheDocument();
  });
});

describe("IntakePublicFormPage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders accessible public form and submits", async () => {
    const user = userEvent.setup();
    vi.spyOn(intakeApi, "fetchPublicIntakeForm").mockResolvedValue({
      name: "Feedback",
      description: "Tell us more",
      default_priority: "medium",
      is_enabled: true,
    });
    const submitSpy = vi.spyOn(intakeApi, "submitPublicIntakeForm").mockResolvedValue(SAMPLE_ITEM);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/intake/tok-123"]}>
          <Routes>
            <Route path="/intake/:token" element={<IntakePublicFormPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Feedback")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Title"), "Need dark mode");
    await user.selectOptions(screen.getByLabelText("Priority"), "high");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitSpy).toHaveBeenCalledWith("tok-123", {
        title: "Need dark mode",
        description: "",
        priority: "high",
        reporter_name: undefined,
        reporter_email: undefined,
      })
    );
    expect(await screen.findByText("Submitted")).toBeInTheDocument();
  });

  it("shows unavailable state on error", async () => {
    vi.spyOn(intakeApi, "fetchPublicIntakeForm").mockRejectedValue(new Error("404"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/intake/bad"]}>
          <Routes>
            <Route path="/intake/:token" element={<IntakePublicFormPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("This intake form is unavailable")).toBeInTheDocument();
  });
});
