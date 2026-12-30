import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Bell, BellOff } from "lucide-react";
import { api } from "../../../api/client";
import { Button, cn } from "../../../components/ui";

type TFn = (key: string, opts?: Record<string, unknown>) => string;

function useIssueExtT(): TFn {
  const { t } = useTranslation("issueExt" as never);
  return t as unknown as TFn;
}

interface WatchResponse {
  watching?: boolean;
  is_watching?: boolean;
}

const watchKey = (wsId: string, projId: string, issueId: string) =>
  ["issue-watch", wsId, projId, issueId] as const;

export interface IssueWatchButtonProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  className?: string;
}

export function IssueWatchButton({
  workspaceId,
  projectId,
  issueId,
  className,
}: IssueWatchButtonProps) {
  const t = useIssueExtT();
  const queryClient = useQueryClient();
  const path = `/api/v1/workspaces/${workspaceId}/projects/${projectId}/issues/${issueId}/watch`;

  const watchQuery = useQuery({
    queryKey: watchKey(workspaceId, projectId, issueId),
    queryFn: async () => {
      const res = await api.getData<WatchResponse>(path);
      return Boolean(res?.watching ?? res?.is_watching);
    },
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  const isWatching = Boolean(watchQuery.data);

  const toggleMutation = useMutation({
    mutationFn: async () => {
      if (isWatching) {
        await api.delete<void>(path);
        return false;
      }
      await api.post<unknown>(path, {});
      return true;
    },
    onSuccess: (next) => {
      queryClient.setQueryData(watchKey(workspaceId, projectId, issueId), next);
    },
  });

  return (
    <Button
      variant={isWatching ? "secondary" : "ghost"}
      size="sm"
      loading={watchQuery.isLoading || toggleMutation.isPending}
      onClick={() => toggleMutation.mutate()}
      aria-pressed={isWatching}
      className={cn(isWatching && "border-accent-subtle bg-accent-subtle text-accent-primary", className)}
    >
      {isWatching ? <Bell className="h-3.5 w-3.5" /> : <BellOff className="h-3.5 w-3.5" />}
      <span>{isWatching ? t("watch.watching") : t("watch.watch")}</span>
    </Button>
  );
}
