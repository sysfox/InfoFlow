import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import enCompute from "../../i18n/locales/en/compute.json";
import zhCompute from "../../i18n/locales/zh-CN/compute.json";
import { ApiError } from "../../api/client";
import { nodesApi } from "../nodes/api";
import { computeApi } from "./api";
import { ArtifactBrowser } from "./ArtifactBrowser";
import { ComputeNodeCard } from "./ComputeNodeCard";
import { ComputeNodeSettingsDrawer } from "./ComputeNodeSettingsDrawer";
import { ComputePage } from "./ComputePage";
import { CondaEnvModal } from "./CondaEnvModal";
import { EnvPackagesModal } from "./EnvPackagesModal";
import { JobDetailDrawer } from "./JobDetailDrawer";
import { SubmitJobModal } from "./SubmitJobModal";
import {
  archiveStatusBadgeVariant,
  bundleStorageBadge,
  canAutoInstallRequirements,
  getJobNodeLabel,
  previewTaskDir,
  type ArtifactEntryDTO,
  type BundleDTO,
  type ComputeNodeDTO,
  type QueueEntry,
} from "./types";

function flattenStrings(obj: unknown, prefix = ""): Record<string, string> {
  const out: Record<string, string> = {};
  if (obj && typeof obj === "object" && !Array.isArray(obj)) {
    for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
      const next = prefix ? `${prefix}.${k}` : k;
      if (typeof v === "string") {
        out[next] = v;
      } else if (v && typeof v === "object" && !Array.isArray(v)) {
        Object.assign(out, flattenStrings(v, next));
      } else {
        throw new Error(`Unexpected leaf type at ${next}: ${typeof v}`);
      }
    }
  }
  return out;
}

function extractPlaceholders(value: string): string[] {
  const matches = value.matchAll(/\{\{\s*([^},\s]+)[^}]*\}\}/g);
  return Array.from(new Set(Array.from(matches, (m) => m[1]))).sort();
}

function okJson(payload: unknown, status = 200): Response {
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

const SAMPLE_NODE: ComputeNodeDTO = {
  id: "node-1",
  workspace_id: "ws-1",
  name: "gpu-box-1",
  display_name: "GPU Box 1",
  node_kind: "compute",
  status: "online",
  connected: true,
  hostname: "gpu-box-1",
  os_name: "Ubuntu",
  os_version: "24.04",
  arch: "amd64",
  platform: "linux",
  cpu_model: "AMD EPYC",
  cpu_cores: 32,
  mem_total_bytes: 128 * 1024 * 1024 * 1024,
  disk_total_bytes: 1024 * 1024 * 1024 * 1024,
  agent_version: "0.3.1",
  compute_config: {
    global_max_concurrency: 2,
    paused: false,
  },
  compute_capabilities: {
    os_family: "linux",
    gpus: [
      {
        index: 0,
        name: "NVIDIA RTX 4090",
        util_percent: 42,
        mem_used_mb: 8192,
        mem_total_mb: 24576,
        mem_percent: 33,
        temp_c: 58,
        power_w: 220,
      },
    ],
    envs: [
      {
        id: "venv-ws",
        kind: "venv",
        name: "Workspace Python",
        version: "3.12",
        read_only: false,
        is_default: true,
      },
      {
        id: "conda-rl",
        kind: "conda",
        name: "host-rl-torch",
        version: "3.11",
        read_only: true,
      },
      {
        id: "matlab-2024b",
        kind: "matlab",
        name: "MATLAB",
        version: "R2024b",
        read_only: true,
      },
    ],
  },
  binding: {
    id: "bind-1",
    node_id: "node-1",
    workspace_id: "ws-1",
    display_name: "GPU Box 1",
    enabled: true,
    allow_mcp: true,
    allow_mcp_submit: true,
    max_concurrency: 1,
    storage_quota_gb: 100,
    isolate_storage: true,
    isolate_python: true,
    shared_data_dirs: [{ alias: "rl_datasets", path: "/data/rl" }],
    created_at: "2026-12-29T00:00:00Z",
    updated_at: "2026-12-29T00:00:00Z",
  },
  running_jobs: 1,
  queued_jobs: 1,
  is_admin: true,
  can_submit: true,
};

describe("Compute Center", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("keeps en/compute.json and zh-CN/compute.json key sets and placeholders symmetric", () => {
    const enMap = flattenStrings(enCompute);
    const zhMap = flattenStrings(zhCompute);

    const enKeys = Object.keys(enMap).sort();
    const zhKeys = Object.keys(zhMap).sort();
    expect(zhKeys).toEqual(enKeys);

    for (const key of enKeys) {
      expect(enMap[key].trim().length, `empty en key: ${key}`).toBeGreaterThan(0);
      expect(zhMap[key].trim().length, `empty zh-CN key: ${key}`).toBeGreaterThan(0);
      expect(extractPlaceholders(zhMap[key]), `placeholder mismatch: ${key}`).toEqual(
        extractPlaceholders(enMap[key])
      );
    }
  });

  it("renders masked placeholder for foreign queue entries with no leakable fields", async () => {
    const foreignWithExtraNoise = {
      is_external: true,
      status: "running",
      queue_position: 0,
      started_at: "2026-12-29T08:00:00Z",
      // Even if unexpected fields existed, UI must never render them:
      name: "TOP_SECRET_OTHER_WS_JOB",
      command: "python secret_exploit.py",
      submitter_name: "EvilUser",
      env_preset: "secret-env",
    } as unknown as QueueEntry;

    const localEntry: QueueEntry = {
      is_external: false,
      id: "job-local-1",
      workspace_id: "ws-1",
      node_id: "node-1",
      submitter_name: "Alice",
      source: "web",
      name: "ppo-train-v1",
      command: "python train.py",
      env_preset: "venv-ws",
      auto_install_requirements: false,
      extra_env: {},
      working_subdir: "",
      output_subdir: "outputs",
      status: "queued",
      priority: 0,
      timeout_sec: 86400,
      queue_position: 1,
      queued_at: "2026-12-29T08:05:00Z",
      started_at: null,
      created_at: "2026-12-29T08:05:00Z",
      is_mine: true,
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/compute/nodes/node-1/queue")) {
        return okJson({
          data: [foreignWithExtraNoise, localEntry],
          meta: { total: 2, limit: 50, offset: 0 },
        });
      }
      if (url.includes("/compute/nodes")) {
        return okJson({
          data: [SAMPLE_NODE],
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/compute"]}>
          <Routes>
            <Route path="/w/:wsId/compute" element={<ComputePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    const foreignRow = await screen.findByTestId("foreign-queue-row");
    expect(within(foreignRow).getByText("Other workspace job")).toBeInTheDocument();
    expect(within(foreignRow).getByText("Running")).toBeInTheDocument();
    expect(screen.queryByText("TOP_SECRET_OTHER_WS_JOB")).not.toBeInTheDocument();
    expect(screen.queryByText("python secret_exploit.py")).not.toBeInTheDocument();
    expect(screen.queryByText("EvilUser")).not.toBeInTheDocument();
    expect(screen.queryByText("secret-env")).not.toBeInTheDocument();

    expect(await screen.findByRole("button", { name: "ppo-train-v1" })).toBeInTheDocument();
  });

  it("disables auto_install_requirements on read-only host Conda/Mamba and enables it on isolated venv", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
        />
      </QueryClientProvider>
    );

    // Open Advanced options section
    await user.click(await screen.findByRole("button", { name: "Advanced" }));

    const checkbox = screen.getByLabelText("Auto-install requirements.txt") as HTMLInputElement;
    // Default preset is isolated workspace venv -> enabled
    expect(checkbox).not.toBeDisabled();
    await user.click(checkbox);
    expect(checkbox.checked).toBe(true);

    // Switch to read-only host Conda/Mamba preset -> disabled & unchecked with hint
    const envSelect = screen.getByLabelText("Environment preset");
    await user.selectOptions(envSelect, "conda-rl");

    expect(checkbox).toBeDisabled();
    expect(checkbox.checked).toBe(false);
    expect(
      screen.getByText("Disabled for read-only host Conda/Mamba environments.")
    ).toBeInTheDocument();

    // Switch back to isolated workspace venv -> enabled again
    await user.selectOptions(envSelect, "venv-ws");
    expect(checkbox).not.toBeDisabled();
  });

  it("offers inline preview only for .log/.png and download-only for .pt/.svg in ArtifactBrowser", async () => {
    const entries: ArtifactEntryDTO[] = [
      {
        name: "train.log",
        path: "train.log",
        size_bytes: 2048,
        is_dir: false,
        mod_time: "2026-12-29T09:00:00Z",
      },
      {
        name: "reward_curve.png",
        path: "reward_curve.png",
        size_bytes: 40960,
        is_dir: false,
        mod_time: "2026-12-29T09:00:00Z",
      },
      {
        name: "policy.pt",
        path: "policy.pt",
        size_bytes: 1024 * 1024 * 12,
        is_dir: false,
        mod_time: "2026-12-29T09:00:00Z",
      },
      {
        name: "diagram.svg",
        path: "diagram.svg",
        size_bytes: 8192,
        is_dir: false,
        mod_time: "2026-12-29T09:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/artifacts")) {
        return okJson({
          data: {
            job_id: "job-1",
            path: "",
            entries,
          },
        });
      }
      return okJson({ data: [] });
    });

    render(
      <QueryClientProvider client={createQueryClient()}>
        <ArtifactBrowser
          wsId="ws-1"
          jobId="job-1"
          artifactsPurged={false}
          nodeOnline={true}
        />
      </QueryClientProvider>
    );

    const logRow = (await screen.findByText("train.log")).closest("tr")!;
    const pngRow = screen.getByText("reward_curve.png").closest("tr")!;
    const ptRow = screen.getByText("policy.pt").closest("tr")!;
    const svgRow = screen.getByText("diagram.svg").closest("tr")!;

    expect(within(logRow).getByRole("button", { name: "Preview" })).toBeInTheDocument();
    expect(within(logRow).getByRole("button", { name: "Download" })).toBeInTheDocument();

    expect(within(pngRow).getByRole("button", { name: "Preview" })).toBeInTheDocument();
    expect(within(pngRow).getByRole("button", { name: "Download" })).toBeInTheDocument();

    expect(within(ptRow).queryByRole("button", { name: "Preview" })).not.toBeInTheDocument();
    expect(within(ptRow).getByText("Download only")).toBeInTheDocument();
    expect(within(ptRow).getByRole("button", { name: "Download" })).toBeInTheDocument();

    expect(within(svgRow).queryByRole("button", { name: "Preview" })).not.toBeInTheDocument();
    expect(within(svgRow).getByText("Download only")).toBeInTheDocument();
    expect(within(svgRow).getByRole("button", { name: "Download" })).toBeInTheDocument();
  });

  it("allows auto-install requirements only for writable venv/python/conda presets", () => {
    expect(canAutoInstallRequirements(null)).toBe(false);
    expect(canAutoInstallRequirements(undefined)).toBe(false);
    expect(
      canAutoInstallRequirements({ id: "venv", kind: "venv", name: "venv", read_only: false })
    ).toBe(true);
    expect(
      canAutoInstallRequirements({ id: "venv-ro", kind: "venv", name: "venv", read_only: true })
    ).toBe(false);
    expect(
      canAutoInstallRequirements({ id: "py", kind: "python", name: "System Python", read_only: true })
    ).toBe(false);
    expect(
      canAutoInstallRequirements({ id: "py-rw", kind: "python", name: "System Python", read_only: false })
    ).toBe(true);
    expect(
      canAutoInstallRequirements({ id: "uv", kind: "uv", name: "uv", read_only: false })
    ).toBe(false);
    expect(
      canAutoInstallRequirements({ id: "conda", kind: "conda", name: "Conda", read_only: true })
    ).toBe(false);
    expect(
      canAutoInstallRequirements({ id: "conda-rw", kind: "conda", name: "Conda", read_only: false })
    ).toBe(true);
  });

  it("surfaces real bundle upload error on submit instead of stale uploadError state", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );
    vi.spyOn(computeApi, "uploadBundle").mockRejectedValueOnce(
      new ApiError(413, {
        code: "QUOTA_EXCEEDED",
        message: "workspace storage quota exceeded on this compute node",
      })
    );

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
        />
      </QueryClientProvider>
    );

    await user.type(await screen.findByLabelText("Job name"), "quota-test");
    await user.type(screen.getByLabelText("Command"), "python train.py");
    const fileInput = screen.getByLabelText("Select .zip / .tar.gz / .tgz / .tar");
    await user.upload(fileInput, new File(["abc"], "code.zip", { type: "application/zip" }));

    await user.click(screen.getByRole("button", { name: "Submit" }));

    const alerts = await screen.findAllByRole("alert");
    expect(
      alerts.some((el) =>
        el.textContent?.includes("workspace storage quota exceeded on this compute node")
      )
    ).toBe(true);
    expect(
      alerts.every((el) => el.textContent?.trim() !== "Upload failed")
    ).toBe(true);
  });

  it("preserves SubmitJobModal form state and bundle across nodes refetch during and after upload", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    let resolveUpload!: (bundle: BundleDTO) => void;
    const uploadPromise = new Promise<BundleDTO>((resolve) => {
      resolveUpload = resolve;
    });
    vi.spyOn(computeApi, "uploadBundle").mockReturnValueOnce(uploadPromise);

    const submitSpy = vi.spyOn(computeApi, "submitJob").mockResolvedValueOnce({
      id: "job-submitted-1",
      workspace_id: "ws-1",
      node_id: "node-1",
      source: "web",
      name: "train-job",
      command: "python train.py",
      env_preset: "conda-rl",
      auto_install_requirements: false,
      extra_env: { FOO: "bar" },
      working_subdir: "",
      output_subdir: "outputs",
      status: "queued",
      priority: 0,
      timeout_sec: 86400,
      error_message: "",
      log_tail: "",
      artifacts_summary: {},
      queued_at: "2026-12-29T09:00:00Z",
      created_at: "2026-12-29T09:00:00Z",
      updated_at: "2026-12-29T09:00:00Z",
      is_mine: true,
      artifacts_purged: false,
    });

    const qc = createQueryClient();
    const user = userEvent.setup();
    const onClose = vi.fn();
    const onSubmitted = vi.fn();

    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <SubmitJobModal
          open={true}
          onClose={onClose}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
          onSubmitted={onSubmitted}
        />
      </QueryClientProvider>
    );

    // Fill out form fields including env preset, advanced toggle, and extra env
    await user.type(await screen.findByLabelText("Job name"), "train-job");
    await user.selectOptions(screen.getByLabelText("Environment preset"), "conda-rl");
    await user.type(screen.getByLabelText("Command"), "python train.py");
    await user.click(screen.getByRole("button", { name: "Advanced" }));
    await user.click(screen.getByRole("button", { name: "Add variable" }));
    await user.type(screen.getByPlaceholderText("KEY"), "FOO");
    await user.type(screen.getByPlaceholderText("VALUE"), "bar");

    // Start bundle upload
    const fileInput = screen.getByLabelText("Select .zip / .tar.gz / .tgz / .tar");
    await user.upload(fileInput, new File(["zip-bytes"], "exp.zip", { type: "application/zip" }));
    expect(await screen.findByText("exp.zip")).toBeInTheDocument();

    // Simulate refetchOnWindowFocus / 10s polling with fresh nodes array DURING upload
    const refreshedNodeDuringUpload: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      running_jobs: 2,
    };
    rerender(
      <QueryClientProvider client={qc}>
        <SubmitJobModal
          open={true}
          onClose={onClose}
          wsId="ws-1"
          nodes={[refreshedNodeDuringUpload]}
          initialNodeId="node-1"
          onSubmitted={onSubmitted}
        />
      </QueryClientProvider>
    );

    expect(screen.getByLabelText("Job name")).toHaveValue("train-job");
    expect(screen.getByLabelText("Command")).toHaveValue("python train.py");
    expect(screen.getByLabelText("Environment preset")).toHaveValue("conda-rl");
    expect(screen.getByText("exp.zip")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("KEY")).toHaveValue("FOO");
    expect(screen.getByPlaceholderText("VALUE")).toHaveValue("bar");
    expect(screen.getByRole("button", { name: "Advanced" })).toHaveAttribute("aria-expanded", "true");

    // Complete upload
    resolveUpload({
      id: "bundle-42",
      workspace_id: "ws-1",
      node_id: "node-1",
      filename: "exp.zip",
      size_bytes: 9,
      sha256: "abcdef0123456789",
      storage_mode: "node_cached",
      created_at: "2026-12-29T09:00:00Z",
    });
    expect(await screen.findByText("Ready")).toBeInTheDocument();

    // Simulate another nodes refetch AFTER upload completes
    const refreshedNodeAfterUpload: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      queued_jobs: 3,
    };
    rerender(
      <QueryClientProvider client={qc}>
        <SubmitJobModal
          open={true}
          onClose={onClose}
          wsId="ws-1"
          nodes={[refreshedNodeAfterUpload]}
          initialNodeId="node-1"
          onSubmitted={onSubmitted}
        />
      </QueryClientProvider>
    );

    expect(screen.getByText("exp.zip")).toBeInTheDocument();
    expect(screen.getByText("Ready")).toBeInTheDocument();
    expect(screen.getByLabelText("Job name")).toHaveValue("train-job");
    expect(screen.getByLabelText("Command")).toHaveValue("python train.py");
    expect(screen.getByLabelText("Environment preset")).toHaveValue("conda-rl");
    expect(screen.getByPlaceholderText("KEY")).toHaveValue("FOO");
    expect(screen.getByPlaceholderText("VALUE")).toHaveValue("bar");

    // Submit and verify bundle_id + preserved fields are sent
    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(submitSpy).toHaveBeenCalledTimes(1));
    expect(submitSpy).toHaveBeenCalledWith(
      "ws-1",
      "node-1",
      expect.objectContaining({
        name: "train-job",
        command: "python train.py",
        env_preset: "conda-rl",
        extra_env: { FOO: "bar" },
        bundle_id: "bundle-42",
      })
    );
    expect(onSubmitted).toHaveBeenCalledWith("job-submitted-1");
  });

  it("ignores empty file picker cancel and re-uploads after clearing same filename", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    const uploadSpy = vi.spyOn(computeApi, "uploadBundle").mockImplementation(async (_ws, _n, file) => ({
      id: `bundle-${uploadSpy.mock.calls.length}`,
      workspace_id: "ws-1",
      node_id: "node-1",
      filename: file.name,
      size_bytes: file.size,
      sha256: "1234567890abcdef",
      storage_mode: "node_cached",
      created_at: "2026-12-29T09:00:00Z",
    }));

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
        />
      </QueryClientProvider>
    );

    const fileInput = screen.getByLabelText("Select .zip / .tar.gz / .tgz / .tar") as HTMLInputElement;
    await user.upload(fileInput, new File(["first"], "same.zip", { type: "application/zip" }));
    expect(await screen.findByText("Ready")).toBeInTheDocument();
    expect(screen.getByText("same.zip")).toBeInTheDocument();
    expect(uploadSpy).toHaveBeenCalledTimes(1);

    // Simulate OS file picker cancel (onChange with empty FileList)
    fireEvent.change(fileInput, { target: { files: [] } });
    expect(screen.getByText("same.zip")).toBeInTheDocument();
    expect(screen.getByText("Ready")).toBeInTheDocument();
    expect(uploadSpy).toHaveBeenCalledTimes(1);

    // Clear selected file and re-select the exact same filename
    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(screen.queryByText("same.zip")).not.toBeInTheDocument();

    await user.upload(fileInput, new File(["second"], "same.zip", { type: "application/zip" }));
    await waitFor(() => expect(uploadSpy).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("same.zip")).toBeInTheDocument();
    expect(await screen.findByText("Ready")).toBeInTheDocument();
  });

  it("preserves unsaved ComputeNodeSettingsDrawer edits when node object refreshes with same id", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    const qc = createQueryClient();
    const user = userEvent.setup();

    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={SAMPLE_NODE}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    const nameInput = await screen.findByLabelText("Display name");
    const concInput = screen.getByLabelText("Max concurrency");
    const enabledCb = screen.getByLabelText("Enabled for workspace") as HTMLInputElement;

    await user.clear(nameInput);
    await user.type(nameInput, "Renamed Unsaved");
    await user.clear(concInput);
    await user.type(concInput, "4");
    await user.click(enabledCb);

    expect(nameInput).toHaveValue("Renamed Unsaved");
    expect(concInput).toHaveValue(4);
    expect(enabledCb.checked).toBe(false);

    // Simulate 10s polling returning a fresh node object with same id
    const refreshedNode: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      agent_version: "0.3.2",
      binding: {
        ...SAMPLE_NODE.binding,
        display_name: "Server Name",
        max_concurrency: 1,
        enabled: true,
      },
    };
    rerender(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={refreshedNode}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(screen.getByLabelText("Display name")).toHaveValue("Renamed Unsaved");
    expect(screen.getByLabelText("Max concurrency")).toHaveValue(4);
    expect((screen.getByLabelText("Enabled for workspace") as HTMLInputElement).checked).toBe(false);
  });

  it("renders agent version and update badge on ComputeNodeCard", () => {
    const updatableNode: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      agent_version: "0.3.1",
      available_version: "0.3.2",
      compute_capabilities: {
        ...SAMPLE_NODE.compute_capabilities,
        envs: [
          {
            id: "matlab-2026b",
            kind: "matlab",
            name: "MATLAB R2026b",
            version: "R2026b",
            read_only: true,
          },
        ],
      },
    };
    render(
      <ComputeNodeCard
        node={updatableNode}
        onSubmit={vi.fn()}
      />
    );
    expect(screen.getByText(/v0\.3\.1/)).toBeInTheDocument();
    expect(screen.getByText("Update to v0.3.2")).toBeInTheDocument();
    expect(screen.getByText("MATLAB R2026b")).toBeInTheDocument();
    expect(screen.queryByText("MATLAB R2026b R2026b")).not.toBeInTheDocument();
  });

  it("supports remote Check & Update and manual compatible release push in ComputeNodeSettingsDrawer for system admin", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );
    vi.spyOn(nodesApi, "listReleases").mockResolvedValue({
      data: [
        {
          id: "rel-cp-linux-amd64",
          agent_kind: "compute",
          version: "0.3.2",
          os: "linux",
          arch: "amd64",
          filename: "infoflow-compute-agent-0.3.2-linux-amd64",
          sha256: "aaaa1111bbbb2222",
          signature: "",
          size_bytes: 1024,
          release_notes: "",
          is_latest: true,
          created_at: "2026-12-29T00:00:00Z",
        },
        {
          id: "rel-cp-win-amd64",
          agent_kind: "compute",
          version: "0.3.9",
          os: "windows",
          arch: "amd64",
          filename: "infoflow-compute-agent-0.3.9-windows-amd64.exe",
          sha256: "cccc3333dddd4444",
          signature: "",
          size_bytes: 1024,
          release_notes: "",
          is_latest: true,
          created_at: "2026-12-29T00:00:00Z",
        },
        {
          id: "rel-gw-linux-amd64",
          agent_kind: "gateway",
          version: "0.3.8",
          os: "linux",
          arch: "amd64",
          filename: "infoflow-agent-0.3.8-linux-amd64",
          sha256: "eeee5555ffff6666",
          signature: "",
          size_bytes: 1024,
          release_notes: "",
          is_latest: true,
          created_at: "2026-12-29T00:00:00Z",
        },
      ],
      meta: { total: 3, limit: 50, offset: 0 },
    });

    const triggerSpy = vi.spyOn(nodesApi, "triggerUpdate").mockResolvedValue({
      status: "dispatched",
      node_id: "node-1",
      release_id: "rel-cp-linux-amd64",
      version: "0.3.2",
    });

    const adminNode: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      auto_update: true,
      available_version: "0.3.2",
      is_system_admin: true,
    };

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={adminNode}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Auto-update on")).toBeInTheDocument();
    expect(screen.getByText(/v0\.3\.1/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Release center" })).toHaveAttribute(
      "href",
      "/w/ws-1/nodes?tab=releases"
    );

    // Only compatible compute linux/amd64 release should appear in select
    const select = await screen.findByLabelText("Push release");
    expect(within(select).getByRole("option", { name: /v0\.3\.2/ })).toBeInTheDocument();
    expect(within(select).queryByRole("option", { name: /v0\.3\.9/ })).not.toBeInTheDocument();
    expect(within(select).queryByRole("option", { name: /v0\.3\.8/ })).not.toBeInTheDocument();

    // Trigger remote Check & Update
    await user.click(screen.getByRole("button", { name: "Check & Update" }));
    await waitFor(() =>
      expect(triggerSpy).toHaveBeenCalledWith("ws-1", "node-1", { sync_if_needed: true })
    );

    // Trigger manual Push Release
    await user.click(screen.getByRole("button", { name: "Push" }));
    await waitFor(() =>
      expect(triggerSpy).toHaveBeenCalledWith("ws-1", "node-1", {
        release_id: "rel-cp-linux-amd64",
        sync_if_needed: false,
      })
    );
  });

  it("exposes OS-matched uninstall guide in ComputeNodeSettingsDrawer", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    const winNode: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      id: "node-win-1",
      platform: "windows",
      os_name: "Windows 11",
      arch: "amd64",
    };

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={winNode}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    const summary = await screen.findByText("Uninstall node");
    await user.click(summary);

    expect(await screen.findByText(/install-compute\.ps1/)).toBeInTheDocument();
    expect(screen.getByText(/InfoFlowComputeAgent/)).toBeInTheDocument();
  });

  it("toggles allow_slicer and saves it in ComputeNodeSettingsDrawer", async () => {
    let savedBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/binding") && method === "PATCH") {
        savedBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return okJson({ data: { ...SAMPLE_NODE.binding, allow_slicer: true } });
      }
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={{
              ...SAMPLE_NODE,
              binding: { ...SAMPLE_NODE.binding, allow_slicer: false },
            }}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    const checkbox = await screen.findByLabelText(/Allow as OrcaSlicer engine/i);
    expect(checkbox).not.toBeChecked();
    await user.click(checkbox);
    expect(checkbox).toBeChecked();
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(savedBody).not.toBeNull();
      expect(savedBody?.allow_slicer).toBe(true);
    });
  });

  it("allows auto-install on writable conda and blocks read-only conda", () => {
    expect(
      canAutoInstallRequirements({
        id: "conda:shared:rl",
        kind: "conda",
        name: "Conda (rl)",
        read_only: false,
        managed: true,
      })
    ).toBe(true);
    expect(
      canAutoInstallRequirements({
        id: "conda:rl",
        kind: "conda",
        name: "Conda (rl)",
        read_only: true,
      })
    ).toBe(false);
  });

  it("toggles environment read-only state remotely in ComputeNodeSettingsDrawer", async () => {
    let roBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/envs/read-only") && method === "PATCH") {
        roBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return okJson({ data: { envs: [], env_read_only_overrides: { "conda-rl": false } } });
      }
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <MemoryRouter>
          <ComputeNodeSettingsDrawer
            open={true}
            onClose={vi.fn()}
            wsId="ws-1"
            node={{
              ...SAMPLE_NODE,
              compute_capabilities: {
                ...SAMPLE_NODE.compute_capabilities,
                conda_available: true,
              },
            }}
          />
        </MemoryRouter>
      </QueryClientProvider>
    );

    const toggleBtn = await screen.findByRole("button", { name: "host-rl-torch Read-only" });
    await user.click(toggleBtn);
    await waitFor(() => {
      expect(roBody).toEqual({ overrides: { "conda-rl": false } });
    });
  });

  it("submits a job in per_task Conda mode with task dir preview", async () => {
    let submitBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/jobs") && method === "POST") {
        submitBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return okJson({
          data: {
            id: "job-new-1",
            workspace_id: "ws-1",
            node_id: "node-1",
            source: "web",
            name: "ppo-iso",
            command: "python train.py",
            env_preset: "",
            auto_install_requirements: false,
            extra_env: {},
            working_subdir: "",
            output_subdir: "outputs",
            task_dir: "task/2026-12-30/ppo-iso-job-new-1",
            conda_env_mode: "per_task",
            conda_python_version: "3.12",
            status: "queued",
            priority: 0,
            timeout_sec: 86400,
            error_message: "",
            log_tail: "",
            artifacts_purged: false,
            artifacts_summary: {},
            queued_at: "2026-12-30T00:00:00Z",
            created_at: "2026-12-30T00:00:00Z",
            updated_at: "2026-12-30T00:00:00Z",
            is_mine: true,
          },
        });
      }
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[
            {
              ...SAMPLE_NODE,
              compute_config: { ...SAMPLE_NODE.compute_config, data_root: "/data" },
              compute_capabilities: {
                ...SAMPLE_NODE.compute_capabilities,
                conda_available: true,
              },
            },
          ]}
        />
      </QueryClientProvider>
    );

    await user.type(screen.getByLabelText("Job name"), "ppo-iso");
    await user.click(screen.getByRole("button", { name: "Per-task Conda env" }));
    expect(screen.getByText(/\/data\/task\/\d{4}-\d{2}-\d{2}\/ppo-iso-<uuid>/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "3.12" }));
    await user.type(screen.getByLabelText(/Conda packages/i), "numpy torch");
    await user.type(screen.getByLabelText(/Pip packages/i), "torch genesis-world==1.4.5");
    await user.click(screen.getByLabelText(/Replace torch with GPU version/i));
    await user.click(screen.getByRole("button", { name: "cu124" }));
    await user.type(screen.getByLabelText("Command"), "python train.py");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() => {
      expect(submitBody).not.toBeNull();
      expect(submitBody?.conda_env_mode).toBe("per_task");
      expect(submitBody?.conda_python_version).toBe("3.12");
      expect(submitBody?.conda_packages).toEqual(["numpy", "torch"]);
      expect(submitBody?.conda_pip_packages).toEqual(["torch", "genesis-world==1.4.5"]);
      expect(submitBody?.conda_torch_gpu).toBe("cu124");
    });
  });

  it("shows detected CUDA tag and submits torch_gpu in CondaEnvModal", async () => {
    const createSpy = vi.spyOn(computeApi, "createCondaEnv").mockResolvedValue({
      operation_id: "op-1",
      workspace_id: "ws-1",
      node_id: "node-1",
      created_by: "user-1",
      mode: "shared",
      name: "rl-gpu",
      python_version: "3.11",
      target_dir: "envs/conda/rl-gpu",
      stage: "validating",
      progress_pct: 5,
      done: false,
      updated_at: "2026-12-30T00:00:00Z",
    });
    vi.spyOn(computeApi, "subscribeEnvOp").mockReturnValue(() => {});

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <CondaEnvModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          node={{
            ...SAMPLE_NODE,
            compute_capabilities: {
              ...SAMPLE_NODE.compute_capabilities,
              conda_available: true,
              cuda_version: "12.6",
            },
          }}
        />
      </QueryClientProvider>
    );

    expect(screen.getByText("CUDA 12.6")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Environment name"), "rl-gpu");
    await user.type(screen.getByLabelText(/Conda packages/i), "pytorch numpy");
    await user.click(screen.getByLabelText(/Replace torch with GPU version/i));
    expect(screen.getByRole("button", { name: "Auto (cu126)" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledWith(
        "ws-1",
        "node-1",
        expect.objectContaining({
          mode: "shared",
          name: "rl-gpu",
          python_version: "3.11",
          conda_packages: ["pytorch", "numpy"],
          torch_gpu: "auto",
        })
      );
    });
  });

  it("keeps newly created shared Conda env immediately visible and selected in SubmitJobModal", async () => {
    const newPreset = {
      id: "conda:shared:fresh-gpu",
      kind: "conda",
      name: "Conda (fresh-gpu)",
      version: "Python 3.11.10",
      path: "/data/envs/conda/fresh-gpu/bin/python",
      read_only: false,
      managed: true,
    };

    vi.spyOn(computeApi, "createCondaEnv").mockResolvedValue({
      operation_id: "op-fresh-1",
      workspace_id: "ws-1",
      node_id: "node-1",
      created_by: "user-1",
      mode: "shared",
      name: "fresh-gpu",
      python_version: "3.11",
      target_dir: "envs/conda/fresh-gpu",
      stage: "validating",
      progress_pct: 5,
      done: false,
      updated_at: "2026-12-30T00:00:00Z",
    });
    vi.spyOn(computeApi, "subscribeEnvOp").mockImplementation(({ onDone }) => {
      window.setTimeout(() => {
        onDone?.({
          operation_id: "op-fresh-1",
          stage: "succeeded",
          progress_pct: 100,
          env_preset: newPreset,
          done: true,
          ts: "2026-12-30T00:00:05Z",
        });
      }, 0);
      return () => {};
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } })
    );

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[
            {
              ...SAMPLE_NODE,
              compute_capabilities: {
                ...SAMPLE_NODE.compute_capabilities,
                conda_available: true,
              },
            },
          ]}
        />
      </QueryClientProvider>
    );

    await user.click(screen.getByRole("button", { name: "New shared env" }));
    await user.type(screen.getByLabelText("Environment name"), "fresh-gpu");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() => {
      const envSelect = screen.getByLabelText("Environment preset") as HTMLSelectElement;
      expect(envSelect.value).toBe("conda:shared:fresh-gpu");
      expect(
        within(envSelect).getByRole("option", { name: /Conda \(fresh-gpu\)/ })
      ).toBeInTheDocument();
    });
  });

  it("preserves CondaEnvModal inputs, progress logs, and SSE stream across node refetches and formats Windows paths", async () => {
    expect(previewTaskDir("E:\\InfoFlow\\", "rl exp")).toMatch(
      /^E:\\InfoFlow\\task\\\d{4}-\d{2}-\d{2}\\rl-exp-<uuid>$/
    );

    const unsubSpy = vi.fn();
    let emitEvent: ((ev: {
      operation_id: string;
      stage: string;
      progress_pct: number;
      log_chunk?: string;
      done: boolean;
      ts: string;
    }) => void) | undefined;

    vi.spyOn(computeApi, "createCondaEnv").mockResolvedValue({
      operation_id: "op-poll-1",
      workspace_id: "ws-1",
      node_id: "node-1",
      created_by: "user-1",
      mode: "shared",
      name: "genesis-gpu-test",
      python_version: "3.11",
      target_dir: "envs/conda/genesis-gpu-test",
      stage: "validating",
      progress_pct: 5,
      done: false,
      updated_at: "2026-12-30T03:00:00Z",
    });
    vi.spyOn(computeApi, "subscribeEnvOp").mockImplementation(({ onEvent }) => {
      emitEvent = onEvent;
      return unsubSpy;
    });

    const nodeV1: ComputeNodeDTO = {
      ...SAMPLE_NODE,
      compute_config: { ...SAMPLE_NODE.compute_config, data_root: "E:\\InfoFlow" },
      compute_capabilities: {
        ...SAMPLE_NODE.compute_capabilities,
        conda_available: true,
        cuda_version: "13.5",
      },
    };
    const qc = createQueryClient();
    const user = userEvent.setup();
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <CondaEnvModal open={true} onClose={vi.fn()} wsId="ws-1" node={nodeV1} />
      </QueryClientProvider>
    );

    await user.type(screen.getByLabelText("Environment name"), "genesis-gpu-test");
    await user.type(screen.getByLabelText(/Pip packages/i), "torch genesis-world==1.4.5");
    await user.click(screen.getByLabelText(/Replace torch with GPU version/i));
    expect(screen.getByText("E:\\InfoFlow\\envs\\conda\\genesis-gpu-test")).toBeInTheDocument();

    // Simulate background GET /compute/nodes poll producing a new object reference with same id.
    rerender(
      <QueryClientProvider client={qc}>
        <CondaEnvModal open={true} onClose={vi.fn()} wsId="ws-1" node={{ ...nodeV1 }} />
      </QueryClientProvider>
    );

    expect(screen.getByLabelText("Environment name")).toHaveValue("genesis-gpu-test");
    expect(screen.getByLabelText(/Pip packages/i)).toHaveValue("torch genesis-world==1.4.5");
    expect(screen.getByLabelText(/Replace torch with GPU version/i)).toBeChecked();

    // Submit and emit SSE progress, then refetch node again — progress & logs must persist without unsubscribing.
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(emitEvent).toBeDefined());
    emitEvent?.({
      operation_id: "op-poll-1",
      stage: "solving",
      progress_pct: 30,
      log_chunk: "[env] target: E:\\InfoFlow\\envs\\conda\\genesis-gpu-test\n",
      done: false,
      ts: "2026-12-30T03:00:02Z",
    });

    rerender(
      <QueryClientProvider client={qc}>
        <CondaEnvModal open={true} onClose={vi.fn()} wsId="ws-1" node={{ ...nodeV1 }} />
      </QueryClientProvider>
    );

    expect(await screen.findByText(/target: E:\\InfoFlow\\envs\\conda\\genesis-gpu-test/)).toBeInTheDocument();
    expect(screen.getByText("30%")).toBeInTheDocument();
    expect(unsubSpy).not.toHaveBeenCalled();
  });

  it("avoids nested interactive controls and hides OrcaSlicer badge when unavailable on ComputeNodeCard", async () => {
    const onSelect = vi.fn();
    const onSubmit = vi.fn();
    const onOpenSettings = vi.fn();
    const user = userEvent.setup();

    const { container } = render(
      <QueryClientProvider client={createQueryClient()}>
        <ComputeNodeCard
          node={{
            ...SAMPLE_NODE,
            binding: { ...SAMPLE_NODE.binding, allow_slicer: true },
            compute_capabilities: {
              ...SAMPLE_NODE.compute_capabilities,
              slicer: { available: false },
            },
          }}
          onSelect={onSelect}
          onSubmit={onSubmit}
          onOpenSettings={onOpenSettings}
        />
      </QueryClientProvider>
    );

    expect(container.querySelector('[role="button"] button')).toBeNull();
    expect(screen.queryByText("OrcaSlicer")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "GPU Box 1" }));
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSubmit).not.toHaveBeenCalled();
    expect(onOpenSettings).not.toHaveBeenCalled();
  });

  it("maps S3 bundle storage badges, archive status variants, and nullable node labels", () => {
    expect(
      bundleStorageBadge({ storage_mode: "s3_stored", upload_status: "ready" })
    ).toEqual({ variant: "accent", labelKey: "submit.bundleBadgeCos" });
    expect(
      bundleStorageBadge({ storage_mode: "node_cached", upload_status: "ready" })
    ).toEqual({ variant: "neutral", labelKey: "submit.bundleBadgeNodeCached" });
    expect(
      bundleStorageBadge({ storage_mode: "s3_stored", upload_status: "pending" })
    ).toEqual({ variant: "info", labelKey: "submit.bundleBadgePending" });
    expect(
      bundleStorageBadge({ storage_mode: "s3_stored", upload_status: "failed" })
    ).toEqual({ variant: "danger", labelKey: "submit.bundleBadgeFailed" });

    expect(archiveStatusBadgeVariant("archived")).toBe("success");
    expect(archiveStatusBadgeVariant("pending")).toBe("info");
    expect(archiveStatusBadgeVariant("uploading")).toBe("info");
    expect(archiveStatusBadgeVariant("skipped_limit")).toBe("warning");
    expect(archiveStatusBadgeVariant("failed")).toBe("danger");

    expect(
      getJobNodeLabel({ node_id: null, node_name_snapshot: "deleted-gpu-01" })
    ).toBe("deleted-gpu-01");
    expect(getJobNodeLabel({ node_id: null })).toBe("-");
  });

  it("uploads workspace-shared S3 bundle via direct single PUT when s3_enabled is true", async () => {
    const putUrls: string[] = [];
    const sentHeaders: Record<string, string>[] = [];
    const origXHR = globalThis.XMLHttpRequest;

    class MockXHR {
      status = 200;
      statusText = "OK";
      responseText = "";
      withCredentials = true;
      upload: { onprogress: ((ev: ProgressEvent) => void) | null } = { onprogress: null };
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      onabort: (() => void) | null = null;
      headers: Record<string, string> = {};
      open(_method: string, url: string) {
        putUrls.push(url);
      }
      setRequestHeader(k: string, v: string) {
        this.headers[k] = v;
      }
      getResponseHeader(name: string) {
        return name.toLowerCase() === "etag" ? '"etag-single"' : null;
      }
      abort() {
        this.onabort?.();
      }
      send() {
        expect(this.withCredentials).toBe(false);
        sentHeaders.push({ ...this.headers });
        this.upload.onprogress?.({ lengthComputable: true, loaded: 10, total: 10 } as ProgressEvent);
        this.onload?.();
      }
    }
    vi.stubGlobal("XMLHttpRequest", MockXHR as unknown as typeof XMLHttpRequest);

    const initSpy = vi.spyOn(computeApi, "initS3Bundle").mockResolvedValueOnce({
      bundle: {
        id: "b-s3-1",
        workspace_id: "ws-1",
        node_id: null,
        filename: "train.zip",
        size_bytes: 5,
        sha256: "a".repeat(64),
        storage_backend: "s3",
        storage_mode: "s3_stored",
        upload_status: "pending",
        created_at: "2026-12-30T00:00:00Z",
      },
      mode: "single",
      content_type: "application/zip",
      upload_url: "https://cos.example.com/presigned-put",
      expires_at: "2026-12-30T00:15:00Z",
    });
    const completeSpy = vi.spyOn(computeApi, "completeS3Bundle").mockResolvedValueOnce({
      id: "b-s3-1",
      workspace_id: "ws-1",
      node_id: null,
      filename: "train.zip",
      size_bytes: 5,
      sha256: "a".repeat(64),
      storage_backend: "s3",
      storage_mode: "s3_stored",
      upload_status: "ready",
      created_at: "2026-12-30T00:00:00Z",
    });

    try {
      const progress: number[] = [];
      const res = await computeApi.uploadBundleDirect(
        "ws-1",
        new File(["hello"], "train.zip", { type: "application/zip" }),
        { sha256: "a".repeat(64), onProgress: (pct) => progress.push(pct) }
      );
      expect(initSpy).toHaveBeenCalledWith("ws-1", {
        filename: "train.zip",
        size_bytes: 5,
        sha256: "a".repeat(64),
        content_type: "application/zip",
      });
      expect(putUrls).toEqual(["https://cos.example.com/presigned-put"]);
      expect(sentHeaders).toEqual([{ "Content-Type": "application/zip" }]);
      expect(completeSpy).toHaveBeenCalledWith("ws-1", "b-s3-1", {});
      expect(res.storage_mode).toBe("s3_stored");
      expect(progress[progress.length - 1]).toBe(100);
    } finally {
      vi.stubGlobal("XMLHttpRequest", origXHR);
    }
  });

  it("falls back to inferred Content-Type and surfaces S3 XML errors on direct PUT failure", async () => {
    const sentHeaders: Record<string, string>[] = [];
    const origXHR = globalThis.XMLHttpRequest;

    class MockErrorXHR {
      status = 403;
      statusText = "Forbidden";
      responseText =
        "<Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match.</Message></Error>";
      withCredentials = true;
      upload: { onprogress: ((ev: ProgressEvent) => void) | null } = { onprogress: null };
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      onabort: (() => void) | null = null;
      headers: Record<string, string> = {};
      open() {}
      setRequestHeader(k: string, v: string) {
        this.headers[k] = v;
      }
      getResponseHeader() {
        return null;
      }
      abort() {
        this.onabort?.();
      }
      send() {
        sentHeaders.push({ ...this.headers });
        this.onload?.();
      }
    }
    vi.stubGlobal("XMLHttpRequest", MockErrorXHR as unknown as typeof XMLHttpRequest);

    vi.spyOn(computeApi, "initS3Bundle").mockResolvedValueOnce({
      bundle: {
        id: "b-s3-err",
        workspace_id: "ws-1",
        node_id: null,
        filename: "code.tar.gz",
        size_bytes: 5,
        sha256: "c".repeat(64),
        storage_backend: "s3",
        storage_mode: "s3_stored",
        upload_status: "pending",
        created_at: "2026-12-30T00:00:00Z",
      },
      mode: "single",
      upload_url: "https://cos.example.com/presigned-put",
      expires_at: "2026-12-30T00:15:00Z",
    });
    const deleteSpy = vi.spyOn(computeApi, "deleteWorkspaceBundle").mockResolvedValueOnce({
      deleted: true,
      id: "b-s3-err",
    });

    try {
      await expect(
        computeApi.uploadBundleDirect(
          "ws-1",
          new File(["hello"], "code.tar.gz", { type: "application/octet-stream" }),
          { sha256: "c".repeat(64) }
        )
      ).rejects.toThrow("SignatureDoesNotMatch: The request signature we calculated does not match.");
      expect(sentHeaders).toEqual([{ "Content-Type": "application/gzip" }]);
      expect(deleteSpy).toHaveBeenCalledWith("ws-1", "b-s3-err");
    } finally {
      vi.stubGlobal("XMLHttpRequest", origXHR);
    }
  });

  it("uploads multipart S3 bundle with bounded concurrency of 3 and completes with sorted ETags", async () => {
    const origXHR = globalThis.XMLHttpRequest;
    let inFlight = 0;
    let maxInFlight = 0;

    class MockMultipartXHR {
      status = 200;
      statusText = "OK";
      withCredentials = true;
      upload: { onprogress: ((ev: ProgressEvent) => void) | null } = { onprogress: null };
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      onabort: (() => void) | null = null;
      partNum = 0;
      open(_method: string, url: string) {
        const m = url.match(/part=(\d+)/);
        this.partNum = m ? Number(m[1]) : 0;
      }
      setRequestHeader() {}
      getResponseHeader(name: string) {
        return name.toLowerCase() === "etag" ? `"etag-${this.partNum}"` : null;
      }
      abort() {
        this.onabort?.();
      }
      send() {
        inFlight += 1;
        if (inFlight > maxInFlight) maxInFlight = inFlight;
        setTimeout(() => {
          inFlight -= 1;
          this.onload?.();
        }, 10);
      }
    }
    vi.stubGlobal("XMLHttpRequest", MockMultipartXHR as unknown as typeof XMLHttpRequest);

    vi.spyOn(computeApi, "initS3Bundle").mockResolvedValueOnce({
      bundle: {
        id: "b-mp-1",
        workspace_id: "ws-1",
        node_id: null,
        filename: "big.tar.gz",
        size_bytes: 50,
        sha256: "b".repeat(64),
        storage_backend: "s3",
        storage_mode: "s3_stored",
        upload_status: "pending",
        created_at: "2026-12-30T00:00:00Z",
      },
      mode: "multipart",
      upload_id: "u-1",
      part_size: 10,
      parts: [1, 2, 3, 4, 5].map((n) => ({
        part_number: n,
        upload_url: `https://cos.example.com/mp?part=${n}`,
      })),
      expires_at: "2026-12-30T00:15:00Z",
    });
    const completeSpy = vi.spyOn(computeApi, "completeS3Bundle").mockResolvedValueOnce({
      id: "b-mp-1",
      workspace_id: "ws-1",
      node_id: null,
      filename: "big.tar.gz",
      size_bytes: 50,
      sha256: "b".repeat(64),
      storage_backend: "s3",
      storage_mode: "s3_stored",
      upload_status: "ready",
      created_at: "2026-12-30T00:00:00Z",
    });

    try {
      await computeApi.uploadBundleDirect(
        "ws-1",
        new File(["x".repeat(50)], "big.tar.gz", { type: "application/gzip" }),
        { sha256: "b".repeat(64) }
      );
      expect(maxInFlight).toBeLessThanOrEqual(3);
      expect(maxInFlight).toBeGreaterThanOrEqual(2);
      expect(completeSpy).toHaveBeenCalledWith("ws-1", "b-mp-1", {
        upload_id: "u-1",
        parts: [1, 2, 3, 4, 5].map((n) => ({ part_number: n, etag: `"etag-${n}"` })),
      });
    } finally {
      vi.stubGlobal("XMLHttpRequest", origXHR);
    }
  });

  it("allows browsing archived S3 outputs when node is offline or deleted and shows retry when failed & online", async () => {
    const entries: ArtifactEntryDTO[] = [
      {
        name: "result.json",
        path: "result.json",
        size_bytes: 128,
        is_dir: false,
      },
    ];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/artifacts")) {
        return okJson({ data: { job_id: "job-arch", path: "", entries } });
      }
      return okJson({ data: [] });
    });

    const { rerender } = render(
      <QueryClientProvider client={createQueryClient()}>
        <ArtifactBrowser
          wsId="ws-1"
          jobId="job-arch"
          artifactsPurged={false}
          nodeOnline={false}
          nodeDeleted={true}
          artifactsStorageBackend="s3"
          artifactsArchiveStatus="archived"
          onRetryArchive={vi.fn()}
        />
      </QueryClientProvider>
    );

    expect(await screen.findByText("Archived to COS")).toBeInTheDocument();
    expect(await screen.findByText("result.json")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry archive" })).not.toBeInTheDocument();

    const onRetry = vi.fn();
    const user = userEvent.setup();
    rerender(
      <QueryClientProvider client={createQueryClient()}>
        <ArtifactBrowser
          wsId="ws-1"
          jobId="job-fail"
          artifactsPurged={false}
          nodeOnline={true}
          nodeDeleted={false}
          artifactsStorageBackend="node"
          artifactsArchiveStatus="failed"
          artifactsArchiveError="upload timeout"
          onRetryArchive={onRetry}
        />
      </QueryClientProvider>
    );

    expect(await screen.findByText("Archive failed")).toBeInTheDocument();
    expect(screen.getByText("upload timeout")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry archive" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("lists workspace-shared S3 bundles with badges and warns when node lacks s3_transfer", async () => {
    vi.spyOn(computeApi, "listWorkspaceBundles").mockResolvedValue({
      s3_enabled: true,
      bundles: [
        {
          id: "b-cos-1",
          workspace_id: "ws-1",
          node_id: null,
          filename: "shared-code.zip",
          size_bytes: 2048,
          sha256: "1234567890abcdef",
          storage_mode: "s3_stored",
          upload_status: "ready",
          created_at: "2026-12-30T00:00:00Z",
        },
        {
          id: "b-pend-1",
          workspace_id: "ws-1",
          node_id: null,
          filename: "uploading.zip",
          size_bytes: 1024,
          sha256: "fedcba0987654321",
          storage_mode: "s3_stored",
          upload_status: "pending",
          created_at: "2026-12-30T00:00:00Z",
        },
      ],
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
        />
      </QueryClientProvider>
    );

    await user.click(screen.getByRole("button", { name: "Cached bundle" }));
    const select = await screen.findByLabelText("Cached bundle");
    expect(await within(select).findByText(/\[COS\] shared-code\.zip/)).toBeInTheDocument();
    const pendingOpt = within(select).getByText(/\[Pending\] uploading\.zip/) as HTMLOptionElement;
    expect(pendingOpt.disabled).toBe(true);

    await user.selectOptions(select, "b-cos-1");
    expect(
      await screen.findByText("This node's agent does not support S3 bundles; please upgrade.")
    ).toBeInTheDocument();
  });

  it("displays node_name_snapshot in JobDetailDrawer when node_id is null", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/compute/jobs/job-deleted-node/artifacts")) {
        return okJson({
          data: {
            job_id: "job-deleted-node",
            path: "",
            entries: [{ name: "weights.pt", path: "weights.pt", size_bytes: 512, is_dir: false }],
          },
        });
      }
      if (url.includes("/compute/jobs/job-deleted-node")) {
        return okJson({
          data: {
            id: "job-deleted-node",
            workspace_id: "ws-1",
            node_id: null,
            node_name_snapshot: "retired-a100-node",
            source: "web",
            name: "archived-run",
            command: "python eval.py",
            env_preset: "venv-ws",
            auto_install_requirements: false,
            extra_env: {},
            working_subdir: "",
            output_subdir: "outputs",
            status: "succeeded",
            priority: 0,
            timeout_sec: 3600,
            error_message: "",
            log_tail: "done",
            artifacts_purged: false,
            artifacts_summary: {},
            artifacts_storage_backend: "s3",
            artifacts_archive_status: "archived",
            queued_at: "2026-12-30T00:00:00Z",
            created_at: "2026-12-30T00:00:00Z",
            updated_at: "2026-12-30T00:05:00Z",
            is_mine: true,
          },
        });
      }
      return okJson({ data: [] });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <JobDetailDrawer
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          jobId="job-deleted-node"
          nodes={[SAMPLE_NODE]}
          isAdmin={true}
        />
      </QueryClientProvider>
    );

    expect(await screen.findByText(/retired-a100-node/)).toBeInTheDocument();
    expect(screen.getByText("Archived to COS")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Artifacts" }));
    expect(await screen.findByText("weights.pt")).toBeInTheDocument();
  });

  it("reconnects subscribeEnvOp with since_seq and deduplicates replayed events", async () => {
    vi.useFakeTimers();
    const seenUrls: string[] = [];
    const seenChunks: string[] = [];
    const seenStates: string[] = [];
    const onDone = vi.fn();
    const onError = vi.fn();
    const encoder = new TextEncoder();

    let call = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      call += 1;
      seenUrls.push(String(input));
      if (call === 1) {
        // First connection sends seq=1 then closes unexpectedly without done.
        const stream = new ReadableStream({
          start(controller) {
            controller.enqueue(
              encoder.encode(
                'id: 1\nevent: progress\ndata: {"seq":1,"operation_id":"op-1","stage":"solving","progress_pct":30,"log_chunk":"chunk-1\\n","done":false,"ts":"2026-12-30T00:00:01Z"}\n\n'
              )
            );
            controller.close();
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { "Content-Type": "text/event-stream; charset=utf-8" },
        });
      }
      if (call === 2) {
        // Simulate transient network error.
        throw new TypeError("network error");
      }
      // Third connection replays seq=1 (must be deduped) and sends seq=2 + done.
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(
            encoder.encode(
              'id: 1\nevent: progress\ndata: {"seq":1,"operation_id":"op-1","stage":"solving","progress_pct":30,"log_chunk":"chunk-1\\n","done":false,"ts":"2026-12-30T00:00:01Z"}\n\n' +
                'id: 2\nevent: progress\ndata: {"seq":2,"operation_id":"op-1","stage":"succeeded","progress_pct":100,"log_chunk":"chunk-2\\n","done":true,"ts":"2026-12-30T00:00:02Z"}\n\n' +
                'id: 2\nevent: done\ndata: {"seq":2,"operation_id":"op-1","stage":"succeeded","progress_pct":100,"done":true,"ts":"2026-12-30T00:00:02Z"}\n\n'
            )
          );
          controller.close();
        },
      });
      return new Response(stream, {
        status: 200,
        headers: { "Content-Type": "text/event-stream; charset=utf-8" },
      });
    });

    const unsub = computeApi.subscribeEnvOp({
      wsId: "ws-1",
      nodeId: "node-1",
      opId: "op-1",
      onEvent: (ev) => {
        if (ev.log_chunk) seenChunks.push(ev.log_chunk);
      },
      onDone,
      onError,
      onStateChange: (s) => seenStates.push(s),
    });

    try {
      await vi.runAllTimersAsync();
      expect(seenUrls.length).toBe(3);
      expect(seenUrls[0]).not.toContain("since_seq=");
      expect(seenUrls[1]).toContain("since_seq=1");
      expect(seenUrls[2]).toContain("since_seq=1");
      expect(seenChunks).toEqual(["chunk-1\n", "chunk-2\n"]);
      expect(onDone).toHaveBeenCalledTimes(1);
      expect(onError).not.toHaveBeenCalled();
      expect(seenStates).toContain("reconnecting");
    } finally {
      unsub();
      vi.useRealTimers();
    }
  });

  it("shows installed and pending packages in EnvPackagesModal", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      if (String(input).includes("/envs/packages")) {
        return okJson({
          data: {
            env_id: "conda:shared:mujoco-gpu",
            env_name: "Conda (mujoco-gpu)",
            python_version: "3.11.18",
            torch_cuda: "12.8",
            cuda_available: true,
            host_cuda_version: "13.4",
            packages: [
              { name: "torch", version: "2.11.0+cu128" },
              { name: "mujoco", version: "4.2.0" },
            ],
            truncated: false,
          },
        });
      }
      return okJson({ data: [] });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <EnvPackagesModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodeId="node-1"
          env={{
            id: "conda:shared:mujoco-gpu",
            kind: "conda",
            name: "Conda (mujoco-gpu)",
            read_only: false,
          }}
        />
      </QueryClientProvider>
    );

    expect(await screen.findByText("Python 3.11.18")).toBeInTheDocument();
    expect(screen.getByText("Torch CUDA 12.8")).toBeInTheDocument();
    expect(screen.getByText("mujoco")).toBeInTheDocument();

    await user.type(
      screen.getByLabelText("Check requirements (one per line)"),
      "mujoco\ngenesis-world\nrsl-rl-lib>=2.2.4"
    );
    expect(screen.getByText("Installed 1")).toBeInTheDocument();
    expect(screen.getByText("To install 2")).toBeInTheDocument();
  });

  it("shows bundle dependency diff badges in SubmitJobModal when cached bundle is selected", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/bundles")) {
        return okJson({
          data: [
            {
              id: "b-flip",
              filename: "ff-dog-rl-flip.zip",
              size_bytes: 8414901,
              sha256: "225050bb",
              storage_mode: "node_cached",
              upload_status: "ready",
              created_at: "2026-12-30T00:00:00Z",
            },
          ],
          meta: { total: 1, limit: 50, offset: 0 },
        });
      }
      if (url.includes("/envs/packages")) {
        return okJson({
          data: {
            env_id: "conda-rl",
            env_name: "host-rl-torch",
            python_version: "3.11.18",
            torch_cuda: null,
            cuda_available: false,
            host_cuda_version: "13.4",
            packages: [
              { name: "genesis-world", version: "1.4.5" },
              { name: "torch", version: "2.11.0+cpu" },
            ],
            requirements_source: "requirements.txt",
            requirements_text: "genesis-world\ntorch\nmujoco\n",
          },
        });
      }
      return okJson({ data: [], meta: { total: 0, limit: 50, offset: 0 } });
    });

    const user = userEvent.setup();
    render(
      <QueryClientProvider client={createQueryClient()}>
        <SubmitJobModal
          open={true}
          onClose={vi.fn()}
          wsId="ws-1"
          nodes={[SAMPLE_NODE]}
          initialNodeId="node-1"
        />
      </QueryClientProvider>
    );

    await user.click(screen.getByRole("button", { name: "Cached bundle" }));
    const cachedSelect = await screen.findByLabelText("Cached bundle");
    await user.selectOptions(cachedSelect, "b-flip");
    await user.selectOptions(screen.getByLabelText("Environment preset"), "conda-rl");

    expect(await screen.findByText("Installed 1")).toBeInTheDocument();
    expect(screen.getByText("To install 2")).toBeInTheDocument();
    await user.click(screen.getByText("Installed 1"));
    expect(screen.getByText("(CPU → CUDA)")).toBeInTheDocument();
  });
});
