import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { printersApi } from "./api";
import type { ManagedNode } from "../../types/api";
import { Button, Input, Modal } from "../../components/ui";

interface PrinterHmsModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  nodes: ManagedNode[];
  canManage: boolean;
}

export function PrinterHmsModal({
  open,
  onClose,
  wsId,
  nodes,
  canManage,
}: PrinterHmsModalProps) {
  const { t, i18n } = useTranslation(["printers", "nodes"]);
  const onlineNodes = nodes.filter((n) => n.status === "online");
  const [nodeId, setNodeId] = useState("");
  const [hmsLang, setHmsLang] = useState(() => (i18n.language?.toLowerCase().startsWith("zh") ? "zh-cn" : "en"));
  const [hmsJson, setHmsJson] = useState("");
  const [hmsEcode, setHmsEcode] = useState("");
  const [result, setResult] = useState<unknown>(null);
  const [feedback, setFeedback] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!open) return;
    setNodeId((prev) => (prev && onlineNodes.some((n) => n.id === prev) ? prev : onlineNodes[0]?.id || ""));
    setError("");
    setFeedback("");
  }, [open, nodes]);

  const activeNodeId = nodeId || onlineNodes[0]?.id || "";
  const canSubmit = Boolean(activeNodeId) && !busy;

  async function handleLoad() {
    if (!activeNodeId || !hmsJson.trim()) return;
    setBusy(true);
    setError("");
    setFeedback("");
    try {
      const res = await printersApi.loadHmsCatalog(wsId, {
        node_id: activeNodeId,
        json_str: hmsJson,
        lang: hmsLang.trim() || "en",
      });
      setFeedback(t("printers:advanced.hmsLoaded", { count: res.loaded, total: res.total }));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function handleDecode() {
    if (!activeNodeId || !hmsEcode.trim()) return;
    setBusy(true);
    setError("");
    setFeedback("");
    try {
      const res = await printersApi.decodeHms(wsId, {
        node_id: activeNodeId,
        ecode: hmsEcode.trim(),
      });
      setResult(res.alert);
    } catch (e) {
      setResult(null);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal open={open} onClose={onClose} title={t("printers:advanced.hmsTitle")} size="lg">
      <div className="space-y-4">
        <label className="block space-y-1 text-12 text-secondary">
          <span>{t("printers:discover.selectNode")}</span>
          <select
            className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2 text-13 text-primary"
            value={activeNodeId}
            onChange={(e) => setNodeId(e.target.value)}
          >
            {onlineNodes.length === 0 && <option value="">{t("printers:discover.noOnlineNodes")}</option>}
            {onlineNodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name} ({t(`nodes:fleet.statuses.${n.status}` as "nodes:fleet.statuses.online", { defaultValue: n.status })})
              </option>
            ))}
          </select>
        </label>

        {/* Decode error code (available to workspace members) */}
        <div className="flex items-center gap-2">
          <Input
            placeholder={t("printers:advanced.hmsEcodePlaceholder")}
            value={hmsEcode}
            onChange={(e) => setHmsEcode(e.target.value)}
            aria-label={t("printers:advanced.hmsEcodePlaceholder")}
          />
          <Button
            size="sm"
            variant="primary"
            disabled={!canSubmit || !hmsEcode.trim()}
            onClick={() => void handleDecode()}
          >
            {t("printers:advanced.hmsDecodeBtn")}
          </Button>
        </div>

        {/* Load HMS catalog (owner/admin only) */}
        {canManage && (
          <div className="space-y-2 border-t border-subtle pt-3">
            <div className="flex items-end gap-2">
              <Input
                label={t("printers:advanced.hmsLang")}
                value={hmsLang}
                onChange={(e) => setHmsLang(e.target.value)}
              />
              <Button
                size="sm"
                variant="secondary"
                disabled={!canSubmit || !hmsJson.trim()}
                onClick={() => void handleLoad()}
              >
                {t("printers:advanced.hmsLoadBtn")}
              </Button>
            </div>
            <textarea
              className="w-full h-24 rounded-md border border-subtle bg-layer-1 p-2 text-11 font-code text-primary placeholder:text-tertiary focus:border-accent-primary focus:outline-none"
              placeholder={t("printers:advanced.hmsJsonPlaceholder")}
              value={hmsJson}
              onChange={(e) => setHmsJson(e.target.value)}
            />
          </div>
        )}

        {feedback && <p className="text-12 text-success-primary">{feedback}</p>}
        {error && <p className="text-12 text-danger-primary">{error}</p>}
        {result !== null && (
          <pre className="rounded-md border border-subtle bg-layer-1 p-2.5 text-11 font-code text-primary overflow-x-auto">
            {JSON.stringify(result, null, 2)}
          </pre>
        )}
      </div>
    </Modal>
  );
}
