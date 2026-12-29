import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { subscribeWorkspaceEvents } from "../api/sse";
import type { RealtimeEvent } from "../types/api";

export type RealtimeStatus = "idle" | "connecting" | "connected" | "disconnected";

export interface UseRealtimeOptions {
  onComputeJobFinished?: (event: RealtimeEvent) => void;
}

export function useRealtime(
  workspaceId?: string | null,
  options?: UseRealtimeOptions
): { status: RealtimeStatus } {
  const queryClient = useQueryClient();
  const [status, setStatus] = useState<RealtimeStatus>(workspaceId ? "connecting" : "idle");
  const onComputeJobFinishedRef = useRef(options?.onComputeJobFinished);
  onComputeJobFinishedRef.current = options?.onComputeJobFinished;

  useEffect(() => {
    if (!workspaceId) {
      setStatus("idle");
      return;
    }

    const invalidateByEvent = (ev: RealtimeEvent) => {
      const { type, project_id: projId, entity_id: entityId } = ev;

      if (type.startsWith("workspace.")) {
        void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
        void queryClient.invalidateQueries({ queryKey: ["workspace", workspaceId] });
      }
      if (type.startsWith("member.")) {
        void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
        void queryClient.invalidateQueries({ queryKey: ["workspace", workspaceId] });
        void queryClient.invalidateQueries({ queryKey: ["workspace-members", workspaceId] });
        void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, projId] });
          void queryClient.invalidateQueries({ queryKey: ["project-members", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["project-members", workspaceId] });
        }
      }
      if (type.startsWith("project.")) {
        void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, projId] });
          void queryClient.invalidateQueries({ queryKey: ["states", workspaceId, projId] });
          void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["states", workspaceId] });
          void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId] });
        }
      }
      if (type.startsWith("state.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["states", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["states", workspaceId] });
        }
      }
      if (type.startsWith("label.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["labels", workspaceId] });
        }
      }
      if (type.startsWith("issue.") || type.startsWith("comment.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId] });
        }
        if (entityId) {
          void queryClient.invalidateQueries({ queryKey: ["issue", workspaceId, entityId] });
          void queryClient.invalidateQueries({ queryKey: ["issue-comments", workspaceId, entityId] });
          void queryClient.invalidateQueries({ queryKey: ["issue-activities", workspaceId, entityId] });
        }
      }
      if (type.startsWith("cycle.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["cycles", workspaceId, projId] });
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["cycles", workspaceId] });
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId] });
        }
      }
      if (type.startsWith("module.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["modules", workspaceId, projId] });
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["modules", workspaceId] });
          void queryClient.invalidateQueries({ queryKey: ["issues", workspaceId] });
        }
      }
      if (type.startsWith("page.")) {
        void queryClient.invalidateQueries({ queryKey: ["pages", workspaceId] });
      }
      if (type.startsWith("node.")) {
        void queryClient.invalidateQueries({ queryKey: ["nodes", workspaceId] });
        if (entityId) {
          void queryClient.invalidateQueries({ queryKey: ["node", workspaceId, entityId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["node", workspaceId] });
        }
        void queryClient.invalidateQueries({ queryKey: ["node-alert-events", workspaceId] });
        if (type === "node.enrolled") {
          void queryClient.invalidateQueries({ queryKey: ["node-auth-codes", workspaceId] });
        }
        if (type === "node.online" || type === "node.offline") {
          void queryClient.invalidateQueries({ queryKey: ["printers", workspaceId] });
          void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", workspaceId] });
        }
      }
      if (type.startsWith("printer.")) {
        void queryClient.invalidateQueries({ queryKey: ["printers", workspaceId] });
        if (entityId) {
          void queryClient.invalidateQueries({ queryKey: ["printer", workspaceId, entityId] });
          void queryClient.invalidateQueries({ queryKey: ["printer-status", workspaceId, entityId] });
        }
      }
      if (type.startsWith("compute.")) {
        void queryClient.invalidateQueries({ queryKey: ["compute-nodes", workspaceId] });
        void queryClient.invalidateQueries({ queryKey: ["compute-jobs", workspaceId] });
        void queryClient.invalidateQueries({ queryKey: ["compute-queue", workspaceId] });
        void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", workspaceId] });
        if (type === "compute.job.finished") {
          if (entityId) {
            void queryClient.invalidateQueries({
              queryKey: ["compute-job", workspaceId, entityId],
            });
          }
          onComputeJobFinishedRef.current?.(ev);
        }
      }
    };

    const unsubscribe = subscribeWorkspaceEvents({
      workspaceId,
      onStateChange: setStatus,
      onResync: () => {
        void queryClient.refetchQueries({ type: "active" });
      },
      onUpdate: invalidateByEvent,
    });

    return () => {
      unsubscribe();
    };
  }, [workspaceId, queryClient]);

  return { status };
}
