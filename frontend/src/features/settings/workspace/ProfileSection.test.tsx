import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import i18n from "../../../i18n";
import { AuthProvider } from "../../../hooks/useAuth";
import type { User } from "../../../types/api";
import { ProfileSection } from "./ProfileSection";

function okJson(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeUser(overrides?: Partial<User>): User {
  return {
    id: "u-1",
    email: "alice@example.com",
    name: "Alice",
    avatar_color: "#3f76ff",
    avatar_url: "",
    is_active: true,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    ...overrides,
  };
}

function renderWithAuth(user: User) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  vi.spyOn(globalThis, "fetch").mockImplementationOnce(async () =>
    okJson({
      data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
    })
  );
  vi.spyOn(globalThis, "fetch").mockImplementationOnce(async () => okJson({ data: user }));
  return render(
    <QueryClientProvider client={qc}>
      <AuthProvider>
        <ProfileSection />
      </AuthProvider>
    </QueryClientProvider>
  );
}

describe("ProfileSection avatar upload & moderation", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("uploads a valid PNG avatar and shows remove button after update", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/me/avatar") && init?.method === "POST") {
        return okJson({
          data: makeUser({ avatar_url: "https://cdn.example.com/avatars/u-1/new.png" }),
        });
      }
      if (url.includes("/api/v1/auth/me/avatar") && init?.method === "DELETE") {
        return okJson({ data: makeUser({ avatar_url: "" }) });
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: makeUser() });
      }
      return okJson({ data: {} });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <ProfileSection />
        </AuthProvider>
      </QueryClientProvider>
    );

    const fileInput = (await screen.findByLabelText("Upload avatar")) as HTMLInputElement;
    const png = new File([new Uint8Array([137, 80, 78, 71])], "pic.png", { type: "image/png" });
    await user.upload(fileInput, png);

    expect(await screen.findByText("Avatar updated.")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Alice" })).toHaveAttribute(
      "src",
      "https://cdn.example.com/avatars/u-1/new.png"
    );

    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(await screen.findByText("Avatar removed.")).toBeInTheDocument();
    expect(
      fetchSpy.mock.calls.some(
        ([u, i]) => String(u).includes("/api/v1/auth/me/avatar") && i?.method === "DELETE"
      )
    ).toBe(true);
  });

  it("rejects disallowed MIME types and files over 2 MB on the client", async () => {
    renderWithAuth(makeUser());

    const fileInput = (await screen.findByLabelText("Upload avatar")) as HTMLInputElement;
    fireEvent.change(fileInput, {
      target: { files: [new File(["<svg/>"], "x.svg", { type: "image/svg+xml" })] },
    });
    expect(
      await screen.findByText("Only PNG, JPEG, WebP, or GIF images are allowed.")
    ).toBeInTheDocument();

    const oversized = new File([new Uint8Array(2 * 1024 * 1024 + 1)], "huge.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [oversized] } });
    expect(await screen.findByText("Avatar image must be 2 MB or smaller.")).toBeInTheDocument();
  });

  it("maps CONTENT_MODERATION_REJECTED and MODERATION_UNAVAILABLE errors to i18n copy", async () => {
    let callCount = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.includes("/api/v1/system/status")) {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false },
        });
      }
      if (url.includes("/api/v1/auth/me/avatar") && init?.method === "POST") {
        callCount += 1;
        if (callCount === 1) {
          return okJson(
            { error: { code: "CONTENT_MODERATION_REJECTED", message: "blocked" } },
            422
          );
        }
        return okJson(
          { error: { code: "MODERATION_UNAVAILABLE", message: "timeout" } },
          503
        );
      }
      if (url.includes("/api/v1/auth/me")) {
        return okJson({ data: makeUser() });
      }
      return okJson({ data: {} });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <ProfileSection />
        </AuthProvider>
      </QueryClientProvider>
    );

    const fileInput = (await screen.findByLabelText("Upload avatar")) as HTMLInputElement;
    const png = new File([new Uint8Array([137, 80, 78, 71])], "pic.png", { type: "image/png" });
    await user.upload(fileInput, png);
    expect(
      await screen.findByText("Avatar rejected by content moderation.")
    ).toBeInTheDocument();

    await user.upload(fileInput, png);
    await waitFor(() =>
      expect(
        screen.getByText("Content moderation service is temporarily unavailable.")
      ).toBeInTheDocument()
    );
  });
});
