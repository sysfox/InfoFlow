import { api, buildApiUrl, buildAuthHeaders, getApiBaseUrl } from "../../api/client";
import type {
  FleetSummary,
  ListMeta,
  ManagedNode,
  NodeAlertEvent,
  NodeAlertRule,
  NodeAuditLog,
  NodeAuthCode,
  NodeAuthCodeCreateResult,
  NodeMetricPoint,
  NodeMonitor,
  NodeMonitorResult,
  NodeRelease,
  NodeTask,
  NodeTaskRun,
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
  const base = getApiBaseUrl();
  if (base) {
    const wsBase = base.replace(/^https:\/\//i, "wss://").replace(/^http:\/\//i, "ws://");
    return `${wsBase}${path.startsWith("/") ? path : `/${path}`}`;
  }
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}${path.startsWith("/") ? path : `/${path}`}`;
}

export const nodesApi = {
  listNodes: (wsId: string, query?: { q?: string; group?: string; status?: string }) =>
    api.get<NodesListResponse>(`/api/v1/workspaces/${wsId}/nodes`, query),
  getNode: (wsId: string, nodeId: string) =>
    api.getData<ManagedNode>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}`),
  updateNode: (
    wsId: string,
    nodeId: string,
    payload: Partial<
      Pick<
        ManagedNode,
        "name" | "node_group" | "note" | "tags" | "auto_update" | "allow_remote_exec" | "allow_terminal" | "allow_file_manage"
      >
    >
  ) => api.patchData<ManagedNode>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}`, payload),
  revokeNode: (wsId: string, nodeId: string) =>
    api.post(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/revoke`),
  deleteNode: (wsId: string, nodeId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/${nodeId}`),
  getMetrics: (wsId: string, nodeId: string, range: "15m" | "1h" | "6h" | "24h" | "7d") =>
    api.getData<NodeMetricPoint[]>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/metrics`, { range }),

  // Auth codes
  listAuthCodes: (wsId: string) =>
    api.getList<NodeAuthCode>(`/api/v1/workspaces/${wsId}/nodes/auth-codes`),
  createAuthCode: (
    wsId: string,
    payload: { label: string; node_group: string; max_uses: number; expires_in_hours: number }
  ) => api.postData<NodeAuthCodeCreateResult>(`/api/v1/workspaces/${wsId}/nodes/auth-codes`, payload),
  revokeAuthCode: (wsId: string, codeId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/auth-codes/${codeId}`),

  // Terminal ticket
  createTerminalTicket: (wsId: string, nodeId: string) =>
    api.postData<{ ticket: string; expires_in: number }>(
      `/api/v1/workspaces/${wsId}/nodes/${nodeId}/terminal/ticket`
    ),

  // Exec & Batch
  execCommand: (
    wsId: string,
    nodeId: string,
    payload: { command: string; working_dir?: string; timeout_sec?: number }
  ) => api.postData<NodeTaskRun>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/exec`, payload),
  batchExec: (
    wsId: string,
    payload: { node_ids?: string[]; node_group?: string; command: string; working_dir?: string; timeout_sec?: number }
  ) => api.postData<NodeTaskRun[]>(`/api/v1/workspaces/${wsId}/nodes/exec/batch`, payload),

  // Tasks & Runs
  listTasks: (wsId: string) => api.getList<NodeTask>(`/api/v1/workspaces/${wsId}/nodes/tasks`),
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
  ) => api.postData<NodeTask>(`/api/v1/workspaces/${wsId}/nodes/tasks`, payload),
  updateTask: (wsId: string, taskId: string, payload: Partial<NodeTask>) =>
    api.patchData<NodeTask>(`/api/v1/workspaces/${wsId}/nodes/tasks/${taskId}`, payload),
  deleteTask: (wsId: string, taskId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/tasks/${taskId}`),
  runTaskNow: (wsId: string, taskId: string) =>
    api.postData<NodeTaskRun[]>(`/api/v1/workspaces/${wsId}/nodes/tasks/${taskId}/run`),
  listTaskRuns: (wsId: string, query?: { node_id?: string; limit?: number; offset?: number }) =>
    api.getList<NodeTaskRun>(`/api/v1/workspaces/${wsId}/nodes/tasks/runs`, query),

  // Files
  listFiles: (wsId: string, nodeId: string, path: string) =>
    api.getData<{ path: string; entries: RemoteFileEntry[] }>(
      `/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/list`,
      { path }
    ),
  readFile: (wsId: string, nodeId: string, path: string) =>
    api.getData<RemoteFileReadResult>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/read`, { path }),
  writeFile: (wsId: string, nodeId: string, payload: { path: string; content: string; mode_octal?: string }) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/write`, payload),
  uploadFile: (wsId: string, nodeId: string, path: string, file: File) => {
    const fd = new FormData();
    fd.append("path", path);
    fd.append("file", file);
    return api.upload(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/upload`, fd);
  },
  downloadFileUrl: (wsId: string, nodeId: string, path: string) =>
    buildApiUrl(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/download?path=${encodeURIComponent(path)}`),
  downloadFile: async (wsId: string, nodeId: string, path: string, fallbackName: string) => {
    const url = buildApiUrl(
      `/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/download?path=${encodeURIComponent(path)}`
    );
    const res = await fetch(url, {
      method: "GET",
      headers: buildAuthHeaders(),
      credentials: "include",
    });
    if (!res.ok) {
      throw new Error(res.statusText || `HTTP ${res.status}`);
    }
    const blob = await res.blob();
    const objectUrl = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = objectUrl;
    link.download = fallbackName || "download";
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(objectUrl);
  },
  mkdirFile: (wsId: string, nodeId: string, path: string) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/mkdir`, { path }),
  renameFile: (wsId: string, nodeId: string, from: string, to: string) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/rename`, { from, to }),
  deleteFile: (wsId: string, nodeId: string, path: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/files/delete`, { path }),

  // Processes & Services
  listProcesses: (wsId: string, nodeId: string) =>
    api.getData<RemoteProcess[]>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/processes`),
  signalProcess: (wsId: string, nodeId: string, pid: number, signal: string) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/processes/${pid}/signal`, { signal }),
  listServices: (wsId: string, nodeId: string) =>
    api.getData<RemoteService[]>(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/services`),
  controlService: (wsId: string, nodeId: string, name: string, action: string) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/services/${encodeURIComponent(name)}/${action}`),
  powerAction: (wsId: string, nodeId: string, action: "restart_agent" | "reboot" | "shutdown" | "uninstall") =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/power`, { action }),

  // Monitors
  listMonitors: (wsId: string) => api.getList<NodeMonitor>(`/api/v1/workspaces/${wsId}/nodes/monitors`),
  createMonitor: (
    wsId: string,
    payload: { name: string; monitor_type: "tcp" | "http"; target: string; interval_sec: number; timeout_sec: number }
  ) => api.postData<NodeMonitor>(`/api/v1/workspaces/${wsId}/nodes/monitors`, payload),
  deleteMonitor: (wsId: string, monitorId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/monitors/${monitorId}`),
  getMonitorResults: (wsId: string, monitorId: string) =>
    api.getData<NodeMonitorResult[]>(`/api/v1/workspaces/${wsId}/nodes/monitors/${monitorId}/results`),

  // Alerts
  listAlertRules: (wsId: string) =>
    api.getList<NodeAlertRule>(`/api/v1/workspaces/${wsId}/nodes/alerts/rules`),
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
  ) => api.postData<NodeAlertRule>(`/api/v1/workspaces/${wsId}/nodes/alerts/rules`, payload),
  deleteAlertRule: (wsId: string, ruleId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/alerts/rules/${ruleId}`),
  listAlertEvents: (wsId: string) =>
    api.getList<NodeAlertEvent>(`/api/v1/workspaces/${wsId}/nodes/alerts/events`),
  resolveAlertEvent: (wsId: string, eventId: string) =>
    api.post(`/api/v1/workspaces/${wsId}/nodes/alerts/events/${eventId}/resolve`),

  // Releases & Auto-Update
  listReleases: (wsId: string) => api.getList<NodeRelease>(`/api/v1/workspaces/${wsId}/nodes/releases`),
  uploadRelease: (wsId: string, formData: FormData) =>
    api.upload<NodeRelease>(`/api/v1/workspaces/${wsId}/nodes/releases`, formData),
  deleteRelease: (wsId: string, releaseId: string) =>
    api.delete(`/api/v1/workspaces/${wsId}/nodes/releases/${releaseId}`),
  setLatestRelease: (wsId: string, releaseId: string) =>
    api.post(`/api/v1/workspaces/${wsId}/nodes/releases/${releaseId}/latest`),
  triggerUpdate: (wsId: string, nodeId: string, releaseId?: string) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/${nodeId}/update`, releaseId ? { release_id: releaseId } : {}),
  batchUpdate: (wsId: string, payload?: { node_ids?: string[]; node_group?: string; release_id?: string }) =>
    api.postData(`/api/v1/workspaces/${wsId}/nodes/update/batch`, payload ?? {}),

  // Audit logs
  listAuditLogs: (wsId: string, query?: { node_id?: string; action?: string; limit?: number; offset?: number }) =>
    api.getList<NodeAuditLog>(`/api/v1/workspaces/${wsId}/nodes/audit-logs`, query),
};
