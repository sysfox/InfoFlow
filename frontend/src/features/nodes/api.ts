import { api, ApiError, buildApiUrl, buildAuthHeaders, getApiBaseUrl } from "../../api/client";
import type {
  AgentOTASettings,
  AgentOTAStatus,
  AgentOTASyncResult,
  DataResponse,
  FleetSummary,
  ListMeta,
  ManagedNode,
  NodeAlertEvent,
  NodeAlertRule,
  NodeAuditLog,
  NodeAuthCode,
  NodeAuthCodeCreateResult,
  NodeBatchUpdateItem,
  NodeKind,
  NodeMetricPoint,
  NodeMonitor,
  NodeMonitorResult,
  NodeRelease,
  NodeTask,
  NodeTaskRun,
  NodeTriggerUpdateResult,
  NodeWorkspaceBinding,
  RemoteFileEntry,
  RemoteFileReadResult,
  RemoteProcess,
  RemoteService,
} from "../../types/api";

export interface NodesListResponse {
  data: ManagedNode[];
  summary: FleetSummary;
  meta: ListMeta;
}

export function buildWsUrl(path: string): string {
  const normalizedPath = path.startsWith("/") ? path : `/${path}`;
  const base = getApiBaseUrl();
  const resolved = new URL(`${base}${normalizedPath}`, window.location.origin);
  if (resolved.protocol === "https:") {
    resolved.protocol = "wss:";
  } else if (resolved.protocol === "http:") {
    resolved.protocol = "ws:";
  }
  return resolved.toString();
}

const enc = encodeURIComponent;

export const nodesApi = {
  listNodes: (wsId: string, query?: { q?: string; group?: string; status?: string; kind?: NodeKind | string }) =>
    api.get<NodesListResponse>(`/api/v1/workspaces/${enc(wsId)}/nodes`, query),
  getNode: (wsId: string, nodeId: string) =>
    api.getData<ManagedNode>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}`),
  updateNode: (
    wsId: string,
    nodeId: string,
    payload: Partial<
      Pick<
        ManagedNode,
        "name" | "node_group" | "note" | "tags" | "auto_update" | "allow_remote_exec" | "allow_terminal" | "allow_file_manage"
      >
    >
  ) => api.patchData<ManagedNode>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}`, payload),
  revokeNode: (wsId: string, nodeId: string) =>
    api.post(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/revoke`),
  deleteNode: (wsId: string, nodeId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}`),
  getMetrics: (wsId: string, nodeId: string, range: "15m" | "1h" | "6h" | "24h" | "7d") =>
    api.getData<NodeMetricPoint[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/metrics`, { range }),

  // Auth codes
  listAuthCodes: (wsId: string) =>
    api.getList<NodeAuthCode>(`/api/v1/workspaces/${enc(wsId)}/nodes/auth-codes`),
  createAuthCode: (
    wsId: string,
    payload: { label: string; node_group: string; node_kind?: NodeKind; max_uses: number; expires_in_hours: number }
  ) => api.postData<NodeAuthCodeCreateResult>(`/api/v1/workspaces/${enc(wsId)}/nodes/auth-codes`, payload),
  revokeAuthCode: (wsId: string, codeId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/auth-codes/${enc(codeId)}`),

  // Terminal ticket
  createTerminalTicket: (wsId: string, nodeId: string) =>
    api.postData<{ ticket: string; expires_in: number }>(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/terminal/ticket`
    ),

  // Exec & Batch
  execCommand: (
    wsId: string,
    nodeId: string,
    payload: { command: string; working_dir?: string; timeout_sec?: number }
  ) => api.postData<NodeTaskRun>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/exec`, payload),
  batchExec: (
    wsId: string,
    payload: { node_ids?: string[]; node_group?: string; command: string; working_dir?: string; timeout_sec?: number }
  ) => api.postData<NodeTaskRun[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/exec/batch`, payload),

  // Tasks & Runs
  listTasks: (wsId: string) => api.getList<NodeTask>(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks`),
  createTask: (
    wsId: string,
    payload: {
      name: string;
      command: string;
      working_dir?: string;
      timeout_sec?: number;
      cron_expr?: string;
      target_node_ids?: string[];
      target_group?: string;
      enabled?: boolean;
    }
  ) => api.postData<NodeTask>(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks`, payload),
  updateTask: (wsId: string, taskId: string, payload: Partial<NodeTask>) =>
    api.patchData<NodeTask>(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks/${enc(taskId)}`, payload),
  deleteTask: (wsId: string, taskId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks/${enc(taskId)}`),
  runTaskNow: (wsId: string, taskId: string) =>
    api.postData<NodeTaskRun[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks/${enc(taskId)}/run`),
  listTaskRuns: (wsId: string, query?: { node_id?: string; limit?: number; offset?: number }) =>
    api.getList<NodeTaskRun>(`/api/v1/workspaces/${enc(wsId)}/nodes/tasks/runs`, query),

  // Files
  listFiles: (wsId: string, nodeId: string, path: string) =>
    api.getData<{ path: string; entries: RemoteFileEntry[] }>(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/list`,
      { path }
    ),
  readFile: (wsId: string, nodeId: string, path: string) =>
    api.getData<RemoteFileReadResult>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/read`, { path }),
  writeFile: (wsId: string, nodeId: string, payload: { path: string; content: string; mode_octal?: string }) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/write`, payload),
  uploadFile: (wsId: string, nodeId: string, path: string, file: File) => {
    const fd = new FormData();
    fd.append("path", path);
    fd.append("file", file);
    return api.upload(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/upload`, fd);
  },
  downloadFileUrl: (wsId: string, nodeId: string, path: string) =>
    buildApiUrl(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/download?path=${enc(path)}`),
  downloadFile: async (wsId: string, nodeId: string, path: string, fallbackName: string) => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/download?path=${enc(path)}`
    );
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
    });
    if (!res.ok) {
      let message = res.statusText || `HTTP ${res.status}`;
      const text = await res.text().catch(() => "");
      if (text) {
        try {
          const parsed = JSON.parse(text) as { error?: { message?: string }; message?: string };
          if (parsed.error?.message) {
            message = parsed.error.message;
          } else if (parsed.message) {
            message = parsed.message;
          }
        } catch {
          // ignore non-JSON error bodies
        }
      }
      throw new Error(message);
    }
    const blob = await res.blob();
    const objectUrl = URL.createObjectURL(blob);
    const link = document.createElement("a");
    try {
      link.href = objectUrl;
      link.download = fallbackName || "download";
      document.body.appendChild(link);
      link.click();
    } finally {
      link.remove();
      window.setTimeout(() => {
        URL.revokeObjectURL(objectUrl);
      }, 10_000);
    }
  },
  mkdirFile: (wsId: string, nodeId: string, path: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/mkdir`, { path }),
  renameFile: (wsId: string, nodeId: string, from: string, to: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/rename`, { from, to }),
  deleteFile: (wsId: string, nodeId: string, path: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/files/delete`, { path }),

  // Processes & Services
  listProcesses: (wsId: string, nodeId: string) =>
    api.getData<RemoteProcess[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/processes`),
  signalProcess: (wsId: string, nodeId: string, pid: number, signal: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/processes/${enc(String(pid))}/signal`, { signal }),
  listServices: (wsId: string, nodeId: string) =>
    api.getData<RemoteService[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/services`),
  controlService: (wsId: string, nodeId: string, name: string, action: string) =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/services/${enc(name)}/${enc(action)}`),
  powerAction: (wsId: string, nodeId: string, action: "restart_agent" | "reboot" | "shutdown" | "uninstall") =>
    api.postData(`/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/power`, { action }),

  // Monitors
  listMonitors: (wsId: string) => api.getList<NodeMonitor>(`/api/v1/workspaces/${enc(wsId)}/nodes/monitors`),
  createMonitor: (
    wsId: string,
    payload: { name: string; monitor_type: "tcp" | "http"; target: string; interval_sec: number; timeout_sec: number }
  ) => api.postData<NodeMonitor>(`/api/v1/workspaces/${enc(wsId)}/nodes/monitors`, payload),
  deleteMonitor: (wsId: string, monitorId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/monitors/${enc(monitorId)}`),
  getMonitorResults: (wsId: string, monitorId: string) =>
    api.getData<NodeMonitorResult[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/monitors/${enc(monitorId)}/results`),

  // Alerts
  listAlertRules: (wsId: string) =>
    api.getList<NodeAlertRule>(`/api/v1/workspaces/${enc(wsId)}/nodes/alerts/rules`),
  createAlertRule: (
    wsId: string,
    payload: {
      name: string;
      metric: NodeAlertRule["metric"];
      operator: NodeAlertRule["operator"];
      threshold: number;
      duration_sec: number;
      cooldown_sec: number;
      webhook_url?: string;
    }
  ) => api.postData<NodeAlertRule>(`/api/v1/workspaces/${enc(wsId)}/nodes/alerts/rules`, payload),
  deleteAlertRule: (wsId: string, ruleId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/alerts/rules/${enc(ruleId)}`),
  listAlertEvents: (wsId: string) =>
    api.getList<NodeAlertEvent>(`/api/v1/workspaces/${enc(wsId)}/nodes/alerts/events`),
  resolveAlertEvent: (wsId: string, eventId: string) =>
    api.post(`/api/v1/workspaces/${enc(wsId)}/nodes/alerts/events/${enc(eventId)}/resolve`),

  // Releases & Auto-Update
  listReleases: (wsId: string, query?: { agent_kind?: NodeKind | string }) =>
    api.getList<NodeRelease>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases`, query),
  getReleaseDownloadUrl: async (
    wsId: string,
    releaseId: string,
    fallback?: Pick<NodeRelease, "agent_kind" | "os" | "arch">
  ): Promise<{ release: NodeRelease; download_url: string; download_path?: string }> => {
    try {
      return await api.getData<{
        release: NodeRelease;
        download_url: string;
        download_path?: string;
      }>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/${enc(releaseId)}/download-url`);
    } catch (err) {
      if (
        fallback &&
        err instanceof ApiError &&
        err.status === 404 &&
        err.code === "HTTP_ERROR"
      ) {
        const latest = await api.getData<{
          release: NodeRelease;
          download_url: string;
          download_path?: string;
        }>("/api/v1/agent/releases/latest", {
          agent_kind: fallback.agent_kind ?? "gateway",
          os: fallback.os,
          arch: fallback.arch,
        });
        if (latest.release?.id === releaseId) {
          return latest;
        }
      }
      throw err;
    }
  },
  uploadRelease: (wsId: string, formData: FormData) =>
    api.upload<NodeRelease>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases`, formData),
  deleteRelease: (wsId: string, releaseId: string) =>
    api.delete(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/${enc(releaseId)}`),
  setLatestRelease: (wsId: string, releaseId: string) =>
    api.post(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/${enc(releaseId)}/latest`),
  getOTAStatus: (wsId: string) =>
    api.getData<AgentOTAStatus>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/ota`),
  updateOTASettings: (
    wsId: string,
    payload: {
      update_base_url?: string;
      auto_check_enabled?: boolean;
      check_interval_minutes?: number;
      auto_sync_releases?: boolean;
      auto_update_nodes?: boolean;
    }
  ) => api.patchData<AgentOTASettings>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/ota/settings`, payload),
  checkOTA: (wsId: string) =>
    api.postData<AgentOTAStatus>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/ota/check`),
  syncReleases: (wsId: string, dispatchOnline = false) =>
    api.postData<AgentOTASyncResult>(`/api/v1/workspaces/${enc(wsId)}/nodes/releases/sync`, { dispatch_online: dispatchOnline }),
  triggerUpdate: (
    wsId: string,
    nodeId: string,
    options?: string | { release_id?: string; sync_if_needed?: boolean }
  ) => {
    const payload = typeof options === "string" ? { release_id: options } : options ?? {};
    return api.postData<NodeTriggerUpdateResult>(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/update`,
      payload
    );
  },
  batchUpdate: (
    wsId: string,
    payload?: { node_ids?: string[]; node_group?: string; release_id?: string; sync_if_needed?: boolean }
  ) => api.postData<NodeBatchUpdateItem[]>(`/api/v1/workspaces/${enc(wsId)}/nodes/update/batch`, payload ?? {}),

  // Cross-workspace compute node bindings (system admin + SessionOnly)
  listBindings: (wsId: string, nodeId: string) =>
    api.getList<NodeWorkspaceBinding>(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/bindings`
    ),
  upsertBinding: (
    wsId: string,
    nodeId: string,
    payload: {
      workspace_id: string;
      display_name?: string;
      enabled?: boolean;
      allow_mcp?: boolean;
      allow_mcp_submit?: boolean;
      max_concurrency?: number;
      storage_quota_gb?: number;
      isolate_storage?: boolean;
      isolate_python?: boolean;
    }
  ) =>
    api
      .put<DataResponse<NodeWorkspaceBinding>>(
        `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/bindings/${enc(payload.workspace_id)}`,
        payload
      )
      .then((r) => r.data),
  deleteBinding: (wsId: string, nodeId: string, targetWsId: string) =>
    api.delete(
      `/api/v1/workspaces/${enc(wsId)}/nodes/${enc(nodeId)}/bindings/${enc(targetWsId)}`
    ),

  // Audit logs
  listAuditLogs: (wsId: string, query?: { node_id?: string; action?: string; limit?: number; offset?: number }) =>
    api.getList<NodeAuditLog>(`/api/v1/workspaces/${enc(wsId)}/nodes/audit-logs`, query),
};
