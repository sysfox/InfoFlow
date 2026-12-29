import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { nodesApi } from "./api";
import { isUpdateInProgress } from "./utils";
import type {
  AgentOTAStatus,
  FleetSummary,
  ManagedNode,
  NodeBatchUpdateItem,
} from "../../types/api";

export function parseStrictSemver(raw?: string | null): [number, number, number] | null {
  const clean = (raw ?? "").trim().replace(/^[vV]/, "");
  if (!clean) return null;
  const parts = clean.split(".");
  if (parts.length !== 3) return null;
  const nums: number[] = [];
  for (const part of parts) {
    if (!/^\d+$/.test(part)) return null;
    nums.push(Number.parseInt(part, 10));
  }
  return [nums[0], nums[1], nums[2]];
}

export function compareSemver(a?: string | null, b?: string | null): number | null {
  const sa = parseStrictSemver(a);
  const sb = parseStrictSemver(b);
  if (!sa || !sb) return null;
  for (let i = 0; i < 3; i++) {
    if (sa[i] !== sb[i]) return sa[i] < sb[i] ? -1 : 1;
  }
  return 0;
}

export type FleetUpdatePhase =
  | "no_online"
  | "updating"
  | "available"
  | "error"
  | "up_to_date"
  | "unchecked";

export interface FleetUpdateState {
  phase: FleetUpdatePhase;
  onlineCount: number;
  outdatedCount: number;
  updatingCount: number;
  failedCount: number;
  targetVersion: string;
  remoteVersion: string;
  serverVersion: string;
  lastCheckedAt: string | null;
  checkError: string;
  checkFailed: boolean;
  remoteBehindServer: boolean;
}

export function deriveFleetUpdateState({
  nodes,
  summary,
  otaStatus,
  lastError,
}: {
  nodes: ManagedNode[];
  summary?: FleetSummary;
  otaStatus?: AgentOTAStatus;
  lastError?: string | null;
}): FleetUpdateState {
  const onlineNodes = nodes.filter((n) => n.status === "online");
  const updatingNodes = onlineNodes.filter((n) => isUpdateInProgress(n.update_status));
  const outdatedNodes = onlineNodes.filter(
    (n) => Boolean(n.available_version) && !isUpdateInProgress(n.update_status)
  );
  const failedNodes = onlineNodes.filter((n) => n.update_status?.stage === "failed");

  // Only treat an actual remote manifest version as remoteVersion.
  // Never fall back to local cached latest_agent_version.
  const remoteVersion = (
    otaStatus?.remote_manifest?.version ||
    summary?.remote_agent_version ||
    ""
  ).trim();
  const serverVersion = (otaStatus?.server_version || summary?.server_version || "").trim();
  const lastCheckedAt = otaStatus?.last_checked_at || summary?.ota_last_checked_at || null;
  const checkError = (otaStatus?.last_check_error || "").trim();
  const checkFailed = Boolean(checkError) || Boolean(summary?.ota_check_failed);

  const targetVersion = (
    outdatedNodes[0]?.available_version ||
    remoteVersion ||
    ""
  ).trim();

  const cmp = compareSemver(serverVersion, remoteVersion);
  const remoteBehindServer = cmp !== null && cmp > 0;

  let phase: FleetUpdatePhase;
  if (onlineNodes.length === 0) {
    phase = "no_online";
  } else if (updatingNodes.length > 0) {
    phase = "updating";
  } else if (outdatedNodes.length > 0) {
    phase = "available";
  } else if (Boolean(lastError) || checkFailed || failedNodes.length > 0) {
    phase = "error";
  } else if (Boolean(lastCheckedAt) || Boolean(remoteVersion)) {
    phase = "up_to_date";
  } else {
    phase = "unchecked";
  }

  return {
    phase,
    onlineCount: onlineNodes.length,
    outdatedCount: outdatedNodes.length,
    updatingCount: updatingNodes.length,
    failedCount: failedNodes.length,
    targetVersion,
    remoteVersion,
    serverVersion,
    lastCheckedAt,
    checkError,
    checkFailed,
    remoteBehindServer,
  };
}

function errorText(err: unknown): string {
  return err instanceof Error && err.message ? err.message : "Unknown error";
}

export function useFleetUpdate(wsId: string) {
  const qc = useQueryClient();
  const [results, setResults] = useState<NodeBatchUpdateItem[]>([]);
  const [error, setError] = useState<string | null>(null);

  const invalidate = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ["nodes", wsId] }),
      qc.invalidateQueries({ queryKey: ["node-releases", wsId] }),
      qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] }),
    ]);

  const mutation = useMutation({
    mutationFn: () => nodesApi.batchUpdate(wsId, { sync_if_needed: true }),
    onMutate: () => {
      setError(null);
    },
    onSuccess: (res) => {
      setResults(Array.isArray(res) ? res : []);
      setError(null);
    },
    onError: (err) => {
      setResults([]);
      setError(errorText(err));
    },
    onSettled: async () => {
      await invalidate();
    },
  });

  return {
    run: () => mutation.mutate(),
    pending: mutation.isPending,
    results,
    error,
    dismiss: () => {
      setResults([]);
      setError(null);
    },
  };
}

export interface SingleNodeUpdateFeedback {
  kind: "dispatched" | "up_to_date" | "error";
  version?: string;
  synced?: boolean;
  message?: string;
}

export function useSingleNodeUpdate(wsId: string, nodeId: string) {
  const qc = useQueryClient();
  const [feedback, setFeedback] = useState<SingleNodeUpdateFeedback | null>(null);

  const invalidate = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ["node", wsId, nodeId] }),
      qc.invalidateQueries({ queryKey: ["nodes", wsId] }),
      qc.invalidateQueries({ queryKey: ["node-releases", wsId] }),
      qc.invalidateQueries({ queryKey: ["node-releases-ota", wsId] }),
    ]);

  const mutation = useMutation({
    mutationFn: () => nodesApi.triggerUpdate(wsId, nodeId, { sync_if_needed: true }),
    onMutate: () => {
      setFeedback(null);
    },
    onSuccess: (res) => {
      if (res.status === "up_to_date") {
        setFeedback({ kind: "up_to_date", version: res.version });
      } else {
        setFeedback({
          kind: "dispatched",
          version: res.version,
          synced: Boolean(res.synced_version),
        });
      }
    },
    onError: (err) => {
      setFeedback({ kind: "error", message: errorText(err) });
    },
    onSettled: async () => {
      await invalidate();
    },
  });

  return {
    run: () => mutation.mutate(),
    pending: mutation.isPending,
    feedback,
    dismiss: () => setFeedback(null),
  };
}
