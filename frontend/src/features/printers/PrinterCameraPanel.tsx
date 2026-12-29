import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Camera, Copy, Download, Play, Square, Video } from "lucide-react";
import { printersApi } from "./api";
import type { ManagedPrinter, PrinterCameraInfo } from "./types";
import { Button } from "../../components/ui";

interface PrinterCameraPanelProps {
  wsId: string;
  printer: ManagedPrinter;
  cameraInfo?: PrinterCameraInfo | null;
  canManage: boolean;
  onCommand: (action: string, params?: Record<string, unknown>) => Promise<void>;
}

export function PrinterCameraPanel({
  wsId,
  printer,
  cameraInfo,
  canManage,
  onCommand,
}: PrinterCameraPanelProps) {
  const { t } = useTranslation("printers");
  const isRtsps = cameraInfo?.protocol === "rtsps_322";
  const isFlashForge = printer.brand === "flashforge";

  const [streaming, setStreaming] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [fps, setFps] = useState(5);
  const [frameSrc, setFrameSrc] = useState<string>("");
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);

  const wsRef = useRef<WebSocket | null>(null);
  const blobUrlRef = useRef<string>("");

  const cleanupWs = () => {
    if (wsRef.current) {
      wsRef.current.close();
      wsRef.current = null;
    }
    setStreaming(false);
    setConnecting(false);
  };

  useEffect(() => {
    return () => {
      cleanupWs();
      if (blobUrlRef.current) {
        URL.revokeObjectURL(blobUrlRef.current);
        blobUrlRef.current = "";
      }
    };
  }, [wsId, printer.id]);

  async function startStream() {
    cleanupWs();
    setError("");
    setConnecting(true);
    try {
      const { ticket } = await printersApi.createCameraTicket(wsId, printer.id);
      const url = printersApi.cameraWsUrl(wsId, printer.id, ticket, fps);
      const ws = new WebSocket(url);
      wsRef.current = ws;

      ws.onopen = () => {
        setConnecting(false);
        setStreaming(true);
      };
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(String(ev.data)) as { type?: string; jpeg_b64?: string; reason?: string };
          if (msg.type === "frame" && msg.jpeg_b64) {
            if (blobUrlRef.current) {
              URL.revokeObjectURL(blobUrlRef.current);
              blobUrlRef.current = "";
            }
            setFrameSrc(`data:image/jpeg;base64,${msg.jpeg_b64}`);
          } else if (msg.type === "exit") {
            if (msg.reason) setError(t("camera.error", { message: msg.reason }));
            cleanupWs();
          }
        } catch {
          // ignore malformed frame
        }
      };
      ws.onerror = () => {
        setError(t("camera.error", { message: "WebSocket error" }));
        cleanupWs();
      };
      ws.onclose = () => {
        setStreaming(false);
        setConnecting(false);
      };
    } catch (e) {
      setError(t("camera.error", { message: e instanceof Error ? e.message : String(e) }));
      setConnecting(false);
    }
  }

  async function takeSnapshot() {
    setError("");
    try {
      const res = await printersApi.fetchCameraSnapshot(wsId, printer.id);
      if (res.unsupported) {
        setError(t("camera.rtspsHint"));
        return;
      }
      if (res.blob) {
        if (blobUrlRef.current) URL.revokeObjectURL(blobUrlRef.current);
        const url = URL.createObjectURL(res.blob);
        blobUrlRef.current = url;
        setFrameSrc(url);
      }
    } catch (e) {
      setError(t("camera.error", { message: e instanceof Error ? e.message : String(e) }));
    }
  }

  function downloadCurrentFrame() {
    if (!frameSrc) return;
    const a = document.createElement("a");
    a.href = frameSrc;
    a.download = `${printer.name || printer.id}-snapshot.jpg`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  function copyRtspsUrl() {
    const url = cameraInfo?.rtsps_url;
    if (!url || !navigator.clipboard) return;
    void navigator.clipboard.writeText(url).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    });
  }

  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Video className="h-4 w-4 text-accent-primary" />
          <h3 className="text-14 font-semibold text-primary">{t("camera.title")}</h3>
        </div>
        {!isRtsps && (
          <div className="flex flex-wrap items-center gap-2">
            <label className="flex items-center gap-1 text-11 text-secondary">
              <span>{t("camera.fps")}</span>
              <select
                className="h-7 rounded border border-subtle bg-layer-1 px-1.5 text-11 text-primary"
                value={fps}
                disabled={streaming}
                onChange={(e) => setFps(Number(e.target.value))}
              >
                {[1, 3, 5, 8].map((v) => (
                  <option key={v} value={v}>
                    {v}
                  </option>
                ))}
              </select>
            </label>
            {streaming ? (
              <Button size="sm" variant="danger" onClick={cleanupWs}>
                <Square className="h-3.5 w-3.5" />
                {t("camera.stop")}
              </Button>
            ) : (
              <Button
                size="sm"
                variant="primary"
                disabled={!printer.node_connected || connecting}
                onClick={() => void startStream()}
              >
                <Play className="h-3.5 w-3.5" />
                {connecting ? t("camera.connecting") : t("camera.start")}
              </Button>
            )}
            <Button size="sm" variant="secondary" disabled={!printer.node_connected} onClick={() => void takeSnapshot()}>
              <Camera className="h-3.5 w-3.5" />
              {t("camera.snapshot")}
            </Button>
            {frameSrc && (
              <Button size="sm" variant="ghost" onClick={downloadCurrentFrame}>
                <Download className="h-3.5 w-3.5" />
                {t("camera.download")}
              </Button>
            )}
          </div>
        )}
      </div>

      {isRtsps ? (
        <div className="rounded-lg border border-subtle bg-layer-1 p-4 space-y-2">
          <div className="text-13 font-medium text-primary">{t("camera.rtspsTitle")}</div>
          <p className="text-12 text-secondary">{t("camera.rtspsHint")}</p>
          {cameraInfo?.rtsps_url && (
            <div className="flex items-center gap-2">
              <code className="flex-1 truncate rounded border border-subtle bg-surface-1 px-2.5 py-1.5 text-11 font-code text-primary">
                {cameraInfo.rtsps_url}
              </code>
              <Button size="sm" variant="secondary" onClick={copyRtspsUrl}>
                <Copy className="h-3.5 w-3.5" />
                {copied ? t("camera.copied") : t("camera.copyUrl")}
              </Button>
            </div>
          )}
        </div>
      ) : (
        <div className="relative aspect-video w-full overflow-hidden rounded-lg border border-subtle bg-layer-1 flex items-center justify-center">
          {frameSrc ? (
            <img src={frameSrc} alt={printer.name} className="h-full w-full object-contain" />
          ) : (
            <span className="text-12 text-tertiary">
              {connecting ? t("camera.connecting") : t("camera.idle")}
            </span>
          )}
        </div>
      )}

      {isFlashForge && canManage && printer.node_connected && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="ghost" onClick={() => void onCommand("set_camera_stream", { open: true })}>
            {t("camera.ffStreamOn")}
          </Button>
          <Button size="sm" variant="ghost" onClick={() => void onCommand("set_camera_stream", { open: false })}>
            {t("camera.ffStreamOff")}
          </Button>
        </div>
      )}

      {error && <p className="text-12 text-danger-primary">{error}</p>}
    </div>
  );
}
