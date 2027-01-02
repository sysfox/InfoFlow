import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Activity, Cpu, Download, Trash2 } from "lucide-react";
import { Badge, Button, ConfirmDeleteModal, Input, Modal } from "../../components/ui";
import { slicerApi } from "./api";
import { resolveBrowserDirectOrigin } from "./engine/workerProvider";
import type { ComputeSlicerNodeDTO, SlicerWorkerDTO } from "./engine/types";

interface SlicerWorkerModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  canManage: boolean;
  workers: SlicerWorkerDTO[];
  computeNodes: ComputeSlicerNodeDTO[];
  directTokens: Map<string, string>;
  onSetDirectToken: (workerId: string, token: string) => void;
}

export function SlicerWorkerModal(props: SlicerWorkerModalProps) {
  const { t } = useTranslation(["slicer", "common"]);
  const queryClient = useQueryClient();

  const [name, setName] = useState("");
  const [mode, setMode] = useState<"browser_direct" | "remote_proxy">("browser_direct");
  const [endpointUrl, setEndpointUrl] = useState("http://127.0.0.1:7123");
  const [authToken, setAuthToken] = useState("");
  const [feedback, setFeedback] = useState("");
  const [error, setError] = useState("");
  const [installingId, setInstallingId] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<SlicerWorkerDTO | null>(null);
  const [deleteError, setDeleteError] = useState("");

  const createMutation = useMutation({
    mutationFn: () =>
      slicerApi.createWorker(props.wsId, {
        name: name.trim(),
        mode,
        endpoint_url: endpointUrl.trim(),
        auth_token: authToken.trim() || undefined,
      }),
    onSuccess: (created) => {
      if (mode === "browser_direct" && authToken.trim()) {
        props.onSetDirectToken(created.id, authToken.trim());
      }
      setName("");
      setAuthToken("");
      setError("");
      void queryClient.invalidateQueries({ queryKey: ["slicer-workers", props.wsId] });
    },
    onError: (e: Error) => setError(e.message),
  });

  const deleteMutation = useMutation({
    mutationFn: (workerId: string) => slicerApi.deleteWorker(props.wsId, workerId),
    onSuccess: () => {
      setDeleteTarget(null);
      setDeleteError("");
      void queryClient.invalidateQueries({ queryKey: ["slicer-workers", props.wsId] });
    },
    onError: (e: Error) => setDeleteError(e.message),
  });

  const checkHealth = async (w: SlicerWorkerDTO) => {
    setError("");
    setFeedback("");
    try {
      if (w.mode === "browser_direct") {
        const headers: Record<string, string> = { "X-Requested-With": "InfoFlow" };
        const tok = props.directTokens.get(w.id);
        if (tok) headers.Authorization = `Bearer ${tok}`;
        const resp = await fetch(`${resolveBrowserDirectOrigin(w.endpoint_url)}/health`, { headers });
        const json = (await resp.json()) as { ok?: boolean; version?: string };
        setFeedback(
          json.ok
            ? `${w.name}: online (${json.version || "orcaslicer"})`
            : `${w.name}: offline`
        );
        return;
      }
      const res = await slicerApi.checkWorkerHealth(props.wsId, w.id);
      setFeedback(
        res.ok
          ? `${w.name}: ${res.status} (${res.version || res.engine})`
          : `${w.name}: ${res.status} — ${res.error || ""}`
      );
      void queryClient.invalidateQueries({ queryKey: ["slicer-workers", props.wsId] });
    } catch (e) {
      setError(`${w.name}: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  const checkComputeHealth = async (n: ComputeSlicerNodeDTO) => {
    setError("");
    setFeedback("");
    try {
      const res = await slicerApi.checkComputeNodeHealth(props.wsId, n.id);
      setFeedback(
        res.ok
          ? `${n.display_name || n.name}: ${res.status} (${res.version || res.engine})`
          : `${n.display_name || n.name}: ${res.status} — ${res.error || ""}`
      );
      void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", props.wsId] });
    } catch (e) {
      setError(`${n.display_name || n.name}: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  const installOnCompute = async (n: ComputeSlicerNodeDTO) => {
    setError("");
    setFeedback("");
    setInstallingId(n.id);
    try {
      const res = await slicerApi.installComputeNodeSlicer(props.wsId, n.id, false);
      setFeedback(
        `${n.display_name || n.name}: ${res.state?.message || res.state?.stage || t("workers.installingSlicer")}`
      );
      void queryClient.invalidateQueries({ queryKey: ["slicer-compute-nodes", props.wsId] });
    } catch (e) {
      setError(`${n.display_name || n.name}: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setInstallingId("");
    }
  };

  return (
    <Modal open={props.open} onClose={props.onClose} title={t("workers.title")} size="lg">
      <div className="space-y-4">
        {/* Built-in Compute Nodes OrcaSlicer section */}
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-12 font-semibold text-primary">
              <Cpu className="h-3.5 w-3.5 text-icon-tertiary" />
              <span>{t("workers.computeNodesTitle")}</span>
            </div>
            <Link
              to={`/w/${props.wsId}/compute`}
              onClick={props.onClose}
              className="text-11 text-accent-primary hover:underline"
            >
              {t("workers.manageComputeNodes")}
            </Link>
          </div>
          {props.computeNodes.length === 0 ? (
            <p className="text-12 text-tertiary">{t("workers.computeNodesEmpty")}</p>
          ) : (
            props.computeNodes.map((n) => (
              <div
                key={n.id}
                className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-subtle bg-surface-1 px-3 py-2"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-13 font-medium text-primary truncate">
                      {n.display_name || n.name}
                    </span>
                    <Badge variant={n.connected ? "success" : "neutral"}>
                      {n.connected ? t("engine.computeShort") : t("engine.offlineShort")}
                    </Badge>
                    {n.slicer_available && (
                      <Badge variant="accent">OrcaSlicer {n.slicer_version || ""}</Badge>
                    )}
                  </div>
                  <div className="text-11 font-code text-tertiary truncate">
                    {n.os_name || n.platform} · {n.arch}
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  {props.canManage && n.connected && n.host_allow_slicer && !n.slicer_available && (
                    <Button
                      size="sm"
                      variant="primary"
                      loading={installingId === n.id}
                      onClick={() => void installOnCompute(n)}
                    >
                      <Download className="h-3.5 w-3.5" />
                      {t("workers.installSlicer")}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={!n.connected}
                    onClick={() => void checkComputeHealth(n)}
                  >
                    <Activity className="h-3.5 w-3.5" />
                    {t("workers.testHealth")}
                  </Button>
                </div>
              </div>
            ))
          )}
        </div>

        <div className="border-t border-subtle pt-3">
          <div className="rounded-lg border border-subtle bg-layer-1 p-3 space-y-1">
            <div className="text-11 font-semibold text-secondary">{t("workers.quickStart")}</div>
            <code className="block rounded bg-surface-1 px-2 py-1.5 text-11 font-code text-primary select-all">
              {`INFOFLOW_SLICER_TOKEN=<token> node scripts/orca-worker/server.mjs --port 7123 --cors-origin ${typeof window !== "undefined" ? window.location.origin : "http://localhost:5173"}`}
            </code>
          </div>
        </div>

        {/* Worker list */}
        <div className="space-y-2">
          {props.workers.length === 0 ? (
            <p className="text-12 text-tertiary">{t("workers.empty")}</p>
          ) : (
            props.workers.map((w) => (
              <div key={w.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-subtle bg-surface-1 px-3 py-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-13 font-medium text-primary truncate">{w.name}</span>
                    <Badge variant={w.mode === "browser_direct" ? "accent" : "neutral"}>
                      {w.mode === "browser_direct" ? t("engine.directShort") : t("engine.remoteShort")}
                    </Badge>
                    {w.last_status === "online" && <Badge variant="success">{w.last_version || "online"}</Badge>}
                  </div>
                  <div className="text-11 font-code text-tertiary truncate">
                    {w.endpoint_url}
                    {w.has_auth_token ? ` · ${w.auth_token_hint}` : ""}
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  <Button size="sm" variant="secondary" onClick={() => void checkHealth(w)}>
                    <Activity className="h-3.5 w-3.5" />
                    {t("workers.testHealth")}
                  </Button>
                  {props.canManage && (
                    <Button
                      size="sm"
                      variant="danger"
                      aria-label={t("common:actions.delete")}
                      onClick={() => {
                        setDeleteError("");
                        setDeleteTarget(w);
                      }}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  )}
                </div>
              </div>
            ))
          )}
        </div>

        {/* Create worker form */}
        {props.canManage && (
          <div className="border-t border-subtle pt-3 space-y-2.5">
            <div className="text-12 font-semibold text-primary">{t("workers.addTitle")}</div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <Input
                label={t("workers.name")}
                placeholder="My PC OrcaSlicer"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
              <label className="block space-y-1">
                <span className="text-12 text-secondary">{t("workers.mode")}</span>
                <select
                  value={mode}
                  onChange={(e) => {
                    const m = e.target.value as "browser_direct" | "remote_proxy";
                    setMode(m);
                    if (m === "browser_direct" && !endpointUrl) setEndpointUrl("http://127.0.0.1:7123");
                  }}
                  className="h-9 w-full rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
                >
                  <option value="browser_direct">{t("workers.modeDirect")}</option>
                  <option value="remote_proxy">{t("workers.modeRemote")}</option>
                </select>
              </label>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <Input
                label={t("workers.endpoint")}
                placeholder={mode === "browser_direct" ? "http://127.0.0.1:7123" : "https://slicer.example.com"}
                value={endpointUrl}
                onChange={(e) => setEndpointUrl(e.target.value)}
              />
              <Input
                label={t("workers.token")}
                type="password"
                placeholder={t("workers.tokenPlaceholder")}
                value={authToken}
                onChange={(e) => setAuthToken(e.target.value)}
              />
            </div>
            <div className="flex justify-end">
              <Button
                size="sm"
                variant="primary"
                disabled={createMutation.isPending || !name.trim() || !endpointUrl.trim()}
                onClick={() => createMutation.mutate()}
              >
                {t("workers.addBtn")}
              </Button>
            </div>
          </div>
        )}

        {feedback && <p className="text-12 text-success-primary">{feedback}</p>}
        {error && <p className="text-12 text-danger-primary">{error}</p>}
      </div>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title={t("common:actions.delete")}
        resourceType={t("common:confirmDeleteModal.resourceTypes.worker")}
        resourceName={deleteTarget?.name}
        description={deleteTarget?.endpoint_url ?? ""}
        expectedValue={deleteTarget?.name}
        confirmText={t("common:actions.delete")}
        loading={deleteMutation.isPending}
        error={deleteError}
      />
    </Modal>
  );
}
