import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { RefreshCw, Trash2 } from "lucide-react";
import i18n from "../../i18n";
import { buildWsUrl, nodesApi } from "./api";
import { Button, Badge } from "../../components/ui";

function utf8ToBase64(str: string): string {
  const bytes = new TextEncoder().encode(str);
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin);
}

function base64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return bytes;
}

export function NodeTerminal({
  wsId,
  nodeId,
  nodeName,
  disabled,
}: {
  wsId: string;
  nodeId: string;
  nodeName: string;
  disabled?: boolean;
}) {
  const { t } = useTranslation("nodes");
  const containerRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const socketRef = useRef<WebSocket | null>(null);
  const nodeNameRef = useRef(nodeName);
  nodeNameRef.current = nodeName;
  const [status, setStatus] = useState<"idle" | "connecting" | "connected" | "closed" | "error">("idle");
  const [statusMsg, setStatusMsg] = useState("");
  const [connectSeq, setConnectSeq] = useState(0);

  useEffect(() => {
    if (disabled || !containerRef.current) return;

    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: '"IBM Plex Mono", ui-monospace, SFMono-Regular, Menlo, monospace',
      theme: {
        background: "#0d1117",
        foreground: "#e6edf3",
        cursor: "#58a6ff",
        selectionBackground: "#264f78",
      },
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(containerRef.current);
    fitAddon.fit();
    termRef.current = term;
    fitRef.current = fitAddon;

    let cancelled = false;
    let ws: WebSocket | null = null;

    const connect = async () => {
      setStatus("connecting");
      setStatusMsg(i18n.t("nodes:terminal.requestingTicket"));
      term.writeln(
        `\x1b[36m${i18n.t("nodes:terminal.connectingLine", { name: nodeNameRef.current })}\x1b[0m`
      );
      try {
        const { ticket } = await nodesApi.createTerminalTicket(wsId, nodeId);
        if (cancelled) return;
        const url = buildWsUrl(
          `/api/v1/workspaces/${encodeURIComponent(wsId)}/nodes/${encodeURIComponent(nodeId)}/terminal/ws?ticket=${encodeURIComponent(ticket)}`
        );
        ws = new WebSocket(url);
        socketRef.current = ws;

        ws.onopen = () => {
          if (cancelled) {
            ws?.close();
            return;
          }
          setStatus("connected");
          setStatusMsg("");
          fitAddon.fit();
          ws?.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
          term.focus();
        };

        ws.onmessage = (ev) => {
          if (cancelled) return;
          try {
            const msg = JSON.parse(String(ev.data)) as {
              type: string;
              data?: string;
              exit_code?: number;
              reason?: string;
            };
            if (msg.type === "output" && msg.data) {
              term.write(base64ToBytes(msg.data));
            } else if (msg.type === "exit") {
              term.writeln(
                `\r\n\x1b[33m${i18n.t("nodes:terminal.sessionClosedLine", {
                  code: msg.exit_code ?? 0,
                  reason: msg.reason ?? "",
                })}\x1b[0m`
              );
              setStatus("closed");
              setStatusMsg(msg.reason || `exit ${msg.exit_code ?? 0}`);
            }
          } catch {
            // ignore malformed frame
          }
        };

        ws.onerror = () => {
          if (cancelled) return;
          setStatus("error");
          setStatusMsg(i18n.t("nodes:terminal.wsError"));
        };

        ws.onclose = () => {
          if (cancelled) return;
          setStatus((prev) => (prev === "error" ? prev : "closed"));
        };

        term.onData((data) => {
          if (!cancelled && ws?.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ type: "input", data: utf8ToBase64(data) }));
          }
        });
      } catch (err) {
        if (cancelled) return;
        const message = err instanceof Error ? err.message : i18n.t("nodes:terminal.openFailed");
        setStatus("error");
        setStatusMsg(message);
        term.writeln(`\x1b[31m${i18n.t("nodes:terminal.errorLine", { message })}\x1b[0m`);
      }
    };

    void connect();

    const onResize = () => {
      fitAddon.fit();
      if (socketRef.current?.readyState === WebSocket.OPEN) {
        socketRef.current.send(
          JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows })
        );
      }
    };
    window.addEventListener("resize", onResize);
    const resizeObserver =
      typeof ResizeObserver !== "undefined" && containerRef.current
        ? new ResizeObserver(() => onResize())
        : null;
    if (resizeObserver && containerRef.current) {
      resizeObserver.observe(containerRef.current);
    }

    return () => {
      cancelled = true;
      window.removeEventListener("resize", onResize);
      resizeObserver?.disconnect();
      if (ws) {
        ws.onopen = null;
        ws.onmessage = null;
        ws.onerror = null;
        ws.onclose = null;
        if (ws.readyState === WebSocket.CONNECTING || ws.readyState === WebSocket.OPEN) {
          ws.close();
        }
      }
      socketRef.current = null;
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
    };
  }, [wsId, nodeId, disabled, connectSeq]);

  const sendTerminalInput = (seq: string) => {
    if (socketRef.current?.readyState === WebSocket.OPEN) {
      socketRef.current.send(JSON.stringify({ type: "input", data: utf8ToBase64(seq) }));
    }
    termRef.current?.focus();
  };

  const quickKeys: ReadonlyArray<{ label: string; seq: string }> = [
    { label: "ESC", seq: "\x1b" },
    { label: "TAB", seq: "\t" },
    { label: "^C", seq: "\x03" },
    { label: "^D", seq: "\x04" },
    { label: "↑", seq: "\x1b[A" },
    { label: "↓", seq: "\x1b[B" },
    { label: "←", seq: "\x1b[D" },
    { label: "→", seq: "\x1b[C" },
    { label: "|", seq: "|" },
    { label: "/", seq: "/" },
  ];

  const badgeVariant =
    status === "connected" ? "success" : status === "connecting" ? "warning" : status === "error" ? "danger" : "neutral";

  return (
    <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden flex flex-col">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 border-b border-subtle bg-surface-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className="text-12 font-semibold text-primary truncate">WebSSH · {nodeName}</span>
          <Badge
            variant={badgeVariant}
            dotColor={
              status === "connected" ? "var(--bg-success-primary)" : status === "connecting" ? "var(--bg-warning-primary)" : undefined
            }
          >
            {t(`terminal.status.${status}`)}
          </Badge>
          {statusMsg && <span className="text-11 text-tertiary truncate">{statusMsg}</span>}
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <Button size="sm" variant="ghost" onClick={() => termRef.current?.clear()}>
            <Trash2 className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">{t("terminal.clear")}</span>
          </Button>
          <Button size="sm" variant="secondary" disabled={disabled} onClick={() => setConnectSeq((s) => s + 1)}>
            <RefreshCw className="h-3.5 w-3.5" />
            <span>{t("terminal.reconnect")}</span>
          </Button>
        </div>
      </div>
      {disabled ? (
        <div className="p-8 text-center text-13 text-secondary">
          {t("terminal.unavailable")}
        </div>
      ) : (
        <>
          <div ref={containerRef} className="w-full h-[min(58dvh,520px)] sm:h-[520px] bg-[#0d1117] p-2" />
          <div className="md:hidden flex items-center gap-1 overflow-x-auto scrollbar-none border-t border-subtle bg-surface-2 px-2 py-1.5">
            {quickKeys.map((k) => (
              <button
                key={k.label}
                type="button"
                disabled={status !== "connected"}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => sendTerminalInput(k.seq)}
                className="shrink-0 h-8 min-w-9 px-2 rounded-md border border-subtle bg-surface-1 font-code text-11 font-medium text-primary active:bg-accent-subtle disabled:opacity-40"
              >
                {k.label}
              </button>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
