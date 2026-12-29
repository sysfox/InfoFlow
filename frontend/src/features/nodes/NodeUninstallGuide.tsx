import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Check, Copy } from "lucide-react";
import { cn } from "../../components/ui";
import {
  buildNodeUninstallCommands,
  copyText,
  getAgentMasterOrigin,
  type UninstallPlatform,
} from "./utils";

export interface NodeUninstallGuideProps {
  fixedPlatform?: UninstallPlatform;
  defaultPlatform?: UninstallPlatform;
  compact?: boolean;
  origin?: string;
}

const PLATFORMS = [
  { id: "compute-windows", labelKey: "uninstall.platforms.computeWindows" },
  { id: "compute-linux", labelKey: "uninstall.platforms.computeLinux" },
  { id: "gateway-linux", labelKey: "uninstall.platforms.gatewayLinux" },
] as const;

export function NodeUninstallGuide({
  fixedPlatform,
  defaultPlatform = "compute-windows",
  compact = false,
  origin,
}: NodeUninstallGuideProps) {
  const { t } = useTranslation("nodes");
  const [selectedPlatform, setSelectedPlatform] = useState<UninstallPlatform>(defaultPlatform);
  const [copiedKey, setCopiedKey] = useState("");

  const platform = fixedPlatform ?? selectedPlatform;
  const cmds = buildNodeUninstallCommands(origin ?? getAgentMasterOrigin());

  const items =
    platform === "compute-windows"
      ? [
          { key: "win-script", label: t("uninstall.cmds.winScript"), value: cmds.computeWindowsScript },
          { key: "win-purge", label: t("uninstall.cmds.winPurge"), value: cmds.computeWindowsPurge },
        ]
      : platform === "compute-linux"
      ? [
          { key: "linux-user", label: t("uninstall.cmds.linuxUser"), value: cmds.computeLinuxUser },
          { key: "linux-root", label: t("uninstall.cmds.linuxRoot"), value: cmds.computeLinuxRoot },
        ]
      : [
          { key: "gw-linux", label: t("uninstall.cmds.gatewayLinux"), value: cmds.gatewayLinux },
        ];

  const handleCopy = async (key: string, value: string) => {
    await copyText(value);
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(""), 1500);
  };

  return (
    <div className={cn("space-y-3", compact && "space-y-2.5")}>
      {!fixedPlatform && (
        <div
          role="tablist"
          aria-label={t("uninstall.title")}
          className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-surface-2 p-0.5 border border-subtle"
        >
          {PLATFORMS.map((item) => {
            const active = platform === item.id;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setSelectedPlatform(item.id)}
                className={cn(
                  "px-2.5 py-1 text-11 rounded-md font-medium transition-colors whitespace-nowrap",
                  active ? "bg-surface-1 text-primary shadow-sm" : "text-tertiary hover:text-primary"
                )}
              >
                {t(item.labelKey)}
              </button>
            );
          })}
        </div>
      )}

      <div className={cn("space-y-2.5", compact && "space-y-2")}>
        {items.map((item) => {
          const copied = copiedKey === item.key;
          return (
            <div key={item.key} className="space-y-1">
              <div className="flex items-center justify-between gap-2 text-11 text-secondary">
                <span>{item.label}</span>
                <button
                  type="button"
                  onClick={() => void handleCopy(item.key, item.value)}
                  className="inline-flex items-center gap-1 text-accent-primary hover:underline shrink-0"
                >
                  {copied ? (
                    <Check className="h-3 w-3" aria-hidden="true" />
                  ) : (
                    <Copy className="h-3 w-3" aria-hidden="true" />
                  )}
                  {copied ? t("authCodes.copied") : t("authCodes.copy")}
                </button>
              </div>
              <pre className="rounded-lg border border-subtle bg-layer-1 p-2.5 text-11 font-code text-primary overflow-x-auto whitespace-pre-wrap break-all">
                {item.value}
              </pre>
            </div>
          );
        })}
      </div>
    </div>
  );
}
