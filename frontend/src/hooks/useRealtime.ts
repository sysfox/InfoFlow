import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { subscribeWorkspaceEvents } from "../api/sse";
import type { RealtimeEvent } from "../types/api";

export type RealtimeStatus = "idle" | "connecting" | "connected" | "disconnected";

export function useRealtime(workspaceId?: string | null): { status: RealtimeStatus } {
  const queryClient = useQueryClient();
  const [status, setStatus] = useState<RealtimeStatus>(workspaceId ? "connecting" : "idle");

  useEffect(() => {
    if (!workspaceId) {
      setStatus("idle");
      return;
    }

    const invalidateByEvent = (ev: RealtimeEvent) => {
      const { type, project_id: projId, entity_id: entityId } = ev;

      if (type.startsWith("workspace.") || type.startsWith("member.")) {
        void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
        void queryClient.invalidateQueries({ queryKey: ["workspace", workspaceId] });
      }
      if (type.startsWith("project.")) {
        void queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] });
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["project", workspaceId, projId] });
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
        } else {
          void queryClient.invalidateQueries({ queryKey: ["cycles", workspaceId] });
        }
      }
      if (type.startsWith("module.")) {
        if (projId) {
          void queryClient.invalidateQueries({ queryKey: ["modules", workspaceId, projId] });
        } else {
          void queryClient.invalidateQueries({ queryKey: ["modules", workspaceId] });
        }
      }
      if (type.startsWith("page.")) {
        void queryClient.invalidateQueries({ queryKey: ["pages", workspaceId] });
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
