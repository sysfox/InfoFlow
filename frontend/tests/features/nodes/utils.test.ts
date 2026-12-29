import { afterEach, describe, expect, it, vi } from "vitest";
import {
  buildNodeUninstallCommands,
  copyText,
  formatBytes,
  formatSpeed,
  formatTimeAgo,
  formatUptime,
  normalizeReleaseOs,
  usageBarColor,
} from "../../../src/features/nodes/utils";

describe("nodes utils", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("formats byte sizes and speeds across units", () => {
    expect(formatBytes(undefined)).toBe("0 B");
    expect(formatBytes(null)).toBe("0 B");
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(-50)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1024)).toBe("1.0 KB");
    expect(formatBytes(150 * 1024)).toBe("150 KB");
    expect(formatBytes(2.5 * 1024 * 1024)).toBe("2.5 MB");
    expect(formatBytes(10 * 1024 * 1024 * 1024)).toBe("10.0 GB");

    expect(formatSpeed(0)).toBe("0 B/s");
    expect(formatSpeed(2048)).toBe("2.0 KB/s");
  });

  it("formats uptime across minutes, hours, and days", () => {
    expect(formatUptime(undefined)).toBe("-");
    expect(formatUptime(0)).toBe("-");
    expect(formatUptime(120)).toBe("2m");
    expect(formatUptime(3660)).toBe("1h 1m");
    expect(formatUptime(90000)).toBe("1d 1h");
  });

  it("formats relative timestamps accurately", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-06-01T12:00:00Z"));

    expect(formatTimeAgo(null)).toBe("Never");
    expect(formatTimeAgo("2026-06-01T11:59:58Z")).toBe("Just now");
    expect(formatTimeAgo("2026-06-01T11:59:30Z")).toBe("30s ago");
    expect(formatTimeAgo("2026-06-01T11:45:00Z")).toBe("15m ago");
    expect(formatTimeAgo("2026-06-01T09:00:00Z")).toBe("3h ago");
    expect(formatTimeAgo("2026-05-30T12:00:00Z")).toBe("2d ago");
  });

  it("returns appropriate usage bar severity classes", () => {
    expect(usageBarColor(20)).toBe("bg-accent-primary");
    expect(usageBarColor(65)).toBe("bg-warning-primary");
    expect(usageBarColor(84.9)).toBe("bg-warning-primary");
    expect(usageBarColor(85)).toBe("bg-danger-primary");
  });

  it("copies text using navigator.clipboard when available and falls back to execCommand", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });

    await copyText("secret-code");
    expect(writeText).toHaveBeenCalledWith("secret-code");

    // Fallback when navigator.clipboard is unavailable
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: undefined,
    });
    const execMock = vi.fn().mockReturnValue(true);
    document.execCommand = execMock;

    await copyText("fallback-code");
    expect(execMock).toHaveBeenCalledWith("copy");
    expect(document.querySelectorAll("textarea")).toHaveLength(0);
  });

  it("normalizes release OS without misclassifying darwin as windows", () => {
    expect(normalizeReleaseOs("compute", "windows", "Windows 11")).toBe("windows");
    expect(normalizeReleaseOs("compute", "win32", "")).toBe("windows");
    expect(normalizeReleaseOs("compute", "win", "")).toBe("windows");
    expect(normalizeReleaseOs("compute", "darwin", "macOS")).toBe("linux");
    expect(normalizeReleaseOs("compute", "linux", "Ubuntu 24.04")).toBe("linux");
    expect(normalizeReleaseOs("gateway", "windows", "Windows")).toBe("linux");
  });

  it("builds node uninstall commands for compute Windows/Linux and gateway Linux", () => {
    const cmds = buildNodeUninstallCommands("https://infoflow.example.com/");
    expect(cmds.computeWindowsScript).toBe(
      "$s = irm https://infoflow.example.com/api/v1/agent/install-compute.ps1; & ([scriptblock]::Create($s)) -Uninstall"
    );
    expect(cmds.computeWindowsPurge).toContain("InfoFlowComputeAgent");
    expect(cmds.computeWindowsPurge).toContain("InfoFlowCompute");
    expect(cmds.computeLinuxUser).toBe(
      "curl -fsSL https://infoflow.example.com/api/v1/agent/install-compute.sh | bash -s -- --uninstall"
    );
    expect(cmds.computeLinuxRoot).toBe(
      "curl -fsSL https://infoflow.example.com/api/v1/agent/install-compute.sh | sudo bash -s -- --uninstall"
    );
    expect(cmds.gatewayLinux).toBe(
      "curl -fsSL https://infoflow.example.com/api/v1/agent/install.sh | sudo bash -s -- --uninstall"
    );
  });
});
