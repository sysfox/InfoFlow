import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Camera, Copy, Download, Play, Square, Video } from "lucide-react";
import { printersApi } from "./api";
import { TriStateToggle } from "./PrinterControls";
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
  const [ffStreamOn, setFfStreamOn] = useState<boolean | null>(null);

  const wsRef = useRef<WebSocket | null>(null);
  const blobUrlRef = useRef<string>("");
  const mountedRef = useRef(true);
  const streamSeqRef = useRef(0);
  const copyTimerRef = useRef<number | null>(null);

  const cleanupWs = () => {
    streamSeqRef.current += 1;
    if (wsRef.current) {
      const ws = wsRef.current;
      wsRef.current = null;
      ws.onopen = null;
      ws.onmessage = null;
      ws.onerror = null;
      ws.onclose = null;
      if (ws.readyState === WebSocket.CONNECTING || ws.readyState === WebSocket.OPEN) {
        ws.close();
      }
    }
    if (mountedRef.current) {
      setStreaming(false);
      setConnecting(false);
    }
  };

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      cleanupWs();
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      if (blobUrlRef.current) {
        URL.revokeObjectURL(blobUrlRef.current);
        blobUrlRef.current = "";
      }
    };
  }, [wsId, printer.id]);

  async function startStream() {
    cleanupWs();
    const seq = streamSeqRef.current;
    setError("");
    setConnecting(true);
    try {
      const { ticket } = await printersApi.createCameraTicket(wsId, printer.id);
      if (!mountedRef.current || seq !== streamSeqRef.current) return;
      const url = printersApi.cameraWsUrl(wsId, printer.id, ticket, fps);
      const ws = new WebSocket(url);
      wsRef.current = ws;

      ws.onopen = () => {
        if (!mountedRef.current || seq !== streamSeqRef.current) {
          ws.close();
          return;
        }
        setConnecting(false);
        setStreaming(true);
      };
      ws.onmessage = (ev) => {
        if (!mountedRef.current || seq !== streamSeqRef.current) return;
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
        if (!mountedRef.current || seq !== streamSeqRef.current) return;
        setError(t("camera.error", { message: "WebSocket error" }));
        cleanupWs();
      };
      ws.onclose = () => {
        if (!mountedRef.current || seq !== streamSeqRef.current) return;
        setStreaming(false);
        setConnecting(false);
      };
    } catch (e) {
      if (!mountedRef.current || seq !== streamSeqRef.current) return;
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
        const url = URL.createObjectURL(res.blob);
        if (!mountedRef.current) {
          URL.revokeObjectURL(url);
          return;
        }
        if (blobUrlRef.current) URL.revokeObjectURL(blobUrlRef.current);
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
      if (!mountedRef.current) return;
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        if (mountedRef.current) setCopied(false);
      }, 2000);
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
            <img
              src={frameSrc}
              alt={printer.name}
              className="h-full w-full object-contain"
              onError={() => {
                setFrameSrc("");
                setError(t("camera.error", { message: "failed to decode frame" }));
              }}
            />
          ) : (
            <span className="text-12 text-tertiary">
              {connecting ? t("camera.connecting") : t("camera.idle")}
            </span>
          )}
        </div>
      )}

      {isFlashForge && canManage && printer.node_connected && (
        <div className="flex items-center justify-between gap-2 rounded-lg border border-subtle bg-layer-1 px-3 py-2 text-12">
          <span className="text-secondary">{t("camera.title")}</span>
          <TriStateToggle
            value={ffStreamOn}
            onLabel={t("camera.ffStreamOn")}
            offLabel={t("camera.ffStreamOff")}
            label={t("camera.title")}
            onChange={(next) => {
              setFfStreamOn(next);
              void onCommand("set_camera_stream", { open: next });
            }}
          />
        </div>
      )}

      {error && <p className="text-12 text-danger-primary">{error}</p>}
    </div>
  );
}
