import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Cloud, RefreshCw } from "lucide-react";
import { printersApi } from "./api";
import { FLASHFORGE_CLOUD_ENDPOINTS } from "./constants";
import type { ManagedNode } from "../../types/api";
import type { BambuCloudDevice, PrinterBrand } from "./types";
import { Button, Input, cn } from "../../components/ui";

interface PrinterCloudPanelProps {
  wsId: string;
  nodes: ManagedNode[];
  defaultNodeId?: string;
  defaultBrand?: PrinterBrand;
  onImportDevice?: (input: { brand: PrinterBrand; serial: string; name: string; accessCode?: string; model?: string; nodeId: string }) => void;
}

export function PrinterCloudPanel({
  wsId,
  nodes,
  defaultNodeId,
  defaultBrand = "bambulab",
  onImportDevice,
}: PrinterCloudPanelProps) {
  const { t } = useTranslation("printers");
  const onlineNodes = nodes.filter((n) => n.status === "online");
  const [brand, setBrand] = useState<PrinterBrand>(defaultBrand);
  const [nodeId, setNodeId] = useState<string>(defaultNodeId || onlineNodes[0]?.id || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [output, setOutput] = useState<unknown>(null);

  // Bambu Cloud state
  const [bambuRegion, setBambuRegion] = useState<"china" | "global">("china");
  const [bambuToken, setBambuToken] = useState("");
  const [bambuAccount, setBambuAccount] = useState("");
  const [bambuPassword, setBambuPassword] = useState("");
  const [bambuCode, setBambuCode] = useState("");
  const [bambuDevices, setBambuDevices] = useState<BambuCloudDevice[]>([]);

  // FlashForge Cloud state
  const [ffEndpoint, setFfEndpoint] = useState<string>(FLASHFORGE_CLOUD_ENDPOINTS[0].url);
  const [ffToken, setFfToken] = useState("");
  const [ffRefreshToken, setFfRefreshToken] = useState("");
  const [ffClientId, setFfClientId] = useState("flash-studio");
  const [ffAccount, setFfAccount] = useState("");
  const [ffPassword, setFfPassword] = useState("");
  const [ffCaptcha, setFfCaptcha] = useState("");

  // Shared bind/device action fields
  const [deviceId, setDeviceId] = useState("");
  const [deviceName, setDeviceName] = useState("");
  const [bindCode, setBindCode] = useState("");

  // Custom JSON action runner
  const [customAction, setCustomAction] = useState("cloud_mqtt_config");
  const [customParams, setCustomParams] = useState("{}");

  const activeNodeId = nodeId || onlineNodes[0]?.id || "";

  async function runBambu(action: string, params: Record<string, unknown> = {}) {
    if (!activeNodeId) {
      setError(t("discover.noOnlineNodes"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const res = await printersApi.bambuCloud<Record<string, unknown>>(wsId, {
        node_id: activeNodeId,
        action,
        region: bambuRegion,
        token: bambuToken || undefined,
        params,
      });
      setOutput(res);
      if (typeof res?.accessToken === "string" && res.accessToken) {
        setBambuToken(res.accessToken);
      }
      if (action === "get_bound_devices" && Array.isArray(res?.devices)) {
        setBambuDevices(res.devices as BambuCloudDevice[]);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function runFF(action: string, params: Record<string, unknown> = {}) {
    if (!activeNodeId) {
      setError(t("discover.noOnlineNodes"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const res = await printersApi.flashforgeCloud<Record<string, unknown>>(wsId, {
        node_id: activeNodeId,
        action,
        base_url: ffEndpoint,
        token: ffToken || undefined,
        params,
      });
      setOutput(res);
      if (typeof res?.access_token === "string" && res.access_token) {
        setFfToken(res.access_token);
      }
      if (typeof res?.refresh_token === "string" && res.refresh_token) {
        setFfRefreshToken(res.refresh_token);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-subtle bg-surface-1 p-4">
        <div className="flex items-center gap-2">
          <Cloud className="h-4 w-4 text-accent-primary" />
          <div className="inline-flex rounded-lg border border-subtle bg-layer-1 p-0.5">
            <button
              type="button"
              onClick={() => setBrand("bambulab")}
              className={cn(
                "px-3 py-1 text-12 font-medium rounded-md transition-colors",
                brand === "bambulab" ? "bg-surface-1 text-primary shadow-sm" : "text-secondary hover:text-primary"
              )}
            >
              {t("cloud.bambuTitle")}
            </button>
            <button
              type="button"
              onClick={() => setBrand("flashforge")}
              className={cn(
                "px-3 py-1 text-12 font-medium rounded-md transition-colors",
                brand === "flashforge" ? "bg-surface-1 text-primary shadow-sm" : "text-secondary hover:text-primary"
              )}
            >
              {t("cloud.flashforgeTitle")}
            </button>
          </div>
        </div>

        <label className="flex items-center gap-2 text-12 text-secondary">
          <span>{t("cloud.subNode")}</span>
          <select
            className="h-8 rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary"
            value={activeNodeId}
            onChange={(e) => setNodeId(e.target.value)}
          >
            {onlineNodes.length === 0 && <option value="">{t("discover.noOnlineNodes")}</option>}
            {onlineNodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
              </option>
            ))}
          </select>
        </label>
      </div>

      {error && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle/30 px-3 py-2 text-12 text-danger-primary">
          {error}
        </div>
      )}

      {brand === "bambulab" ? (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-14 font-semibold text-primary">{t("cloud.bambuTitle")}</h3>
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("cloud.region")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
                value={bambuRegion}
                onChange={(e) => setBambuRegion(e.target.value as "china" | "global")}
              >
                <option value="china">{t("cloud.regionChina")}</option>
                <option value="global">{t("cloud.regionGlobal")}</option>
              </select>
            </label>
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.account")} value={bambuAccount} onChange={(e) => setBambuAccount(e.target.value)} />
              <Input label={t("cloud.password")} type="password" value={bambuPassword} onChange={(e) => setBambuPassword(e.target.value)} />
            </div>
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.captcha")} value={bambuCode} onChange={(e) => setBambuCode(e.target.value)} />
              <Input label={t("cloud.accessToken")} type="password" value={bambuToken} onChange={(e) => setBambuToken(e.target.value)} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="primary" disabled={busy || !bambuAccount} onClick={() => void runBambu("login", { account: bambuAccount, password: bambuPassword })}>
                {t("cloud.loginBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuCode} onClick={() => void runBambu("verify_code", { account: bambuAccount, code: bambuCode })}>
                {t("cloud.verifyBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("get_bound_devices")}>
                {t("cloud.devicesBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("list_tasks", { limit: 20 })}>
                {t("cloud.tasksBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("list_projects")}>
                {t("cloud.projectsBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("get_slicer_settings")}>
                {t("cloud.slicerBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("get_user_uid")}>
                {t("cloud.uidBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken} onClick={() => void runBambu("get_device_versions")}>
                {t("cloud.versionsBtn")}
              </Button>
            </div>
          </div>

          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-14 font-semibold text-primary">{t("cloud.bindBtn")}</h3>
            <Input label={t("cloud.deviceId")} value={deviceId} onChange={(e) => setDeviceId(e.target.value)} />
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.deviceName")} value={deviceName} onChange={(e) => setDeviceName(e.target.value)} />
              <Input label={t("cloud.bindCode")} value={bindCode} onChange={(e) => setBindCode(e.target.value)} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="primary" disabled={busy || !bambuToken || !deviceId || !bindCode} onClick={() => void runBambu("bind_device_with_pin", { device_id: deviceId, device_name: deviceName || deviceId, bind_code: bindCode })}>
                {t("cloud.bindBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken || !deviceId || !deviceName} onClick={() => void runBambu("rename_device", { dev_id: deviceId, new_name: deviceName })}>
                {t("cloud.renameBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !bambuToken || !deviceId} onClick={() => void runBambu("get_ttcode", { dev_id: deviceId })}>
                {t("cloud.ttcodeBtn")}
              </Button>
              <Button size="sm" variant="danger" disabled={busy || !bambuToken || !deviceId} onClick={() => void runBambu("unbind_device", { dev_id: deviceId })}>
                {t("cloud.unbindBtn")}
              </Button>
            </div>

            {bambuDevices.length > 0 && (
              <div className="pt-2 border-t border-subtle space-y-1.5">
                {bambuDevices.map((d) => (
                  <div key={d.dev_id} className="flex items-center justify-between rounded-lg bg-layer-1 px-2.5 py-1.5 text-12">
                    <div className="min-w-0">
                      <span className="font-medium text-primary">{d.name || d.dev_id}</span>
                      <span className="ml-2 font-code text-tertiary">{d.dev_id}</span>
                    </div>
                    {onImportDevice && (
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() =>
                          onImportDevice({
                            brand: "bambulab",
                            serial: d.dev_id,
                            name: d.name || d.dev_id,
                            accessCode: d.dev_access_code,
                            model: d.dev_model_name,
                            nodeId: activeNodeId,
                          })
                        }
                      >
                        {t("cloud.importToLan")}
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-14 font-semibold text-primary">{t("cloud.flashforgeTitle")}</h3>
            <label className="block space-y-1 text-12 text-secondary">
              <span>{t("cloud.endpoint")}</span>
              <select
                className="w-full h-9 rounded-md border border-subtle bg-layer-1 px-2.5 text-13 text-primary"
                value={ffEndpoint}
                onChange={(e) => setFfEndpoint(e.target.value)}
              >
                {FLASHFORGE_CLOUD_ENDPOINTS.map((ep) => (
                  <option key={ep.url} value={ep.url}>
                    {ep.label}
                  </option>
                ))}
              </select>
            </label>
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.clientId")} value={ffClientId} onChange={(e) => setFfClientId(e.target.value)} />
              <Input label={t("cloud.account")} value={ffAccount} onChange={(e) => setFfAccount(e.target.value)} />
            </div>
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.password")} type="password" value={ffPassword} onChange={(e) => setFfPassword(e.target.value)} />
              <Input label={t("cloud.captcha")} value={ffCaptcha} onChange={(e) => setFfCaptcha(e.target.value)} />
            </div>
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.accessToken")} type="password" value={ffToken} onChange={(e) => setFfToken(e.target.value)} />
              <Input label={t("cloud.refreshToken")} type="password" value={ffRefreshToken} onChange={(e) => setFfRefreshToken(e.target.value)} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="primary" disabled={busy || !ffAccount} onClick={() => void runFF("oauth_password_login", { client_id: ffClientId, username: ffAccount, password: ffPassword })}>
                {t("cloud.loginBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffAccount} onClick={() => void runFF("send_mobile_captcha", { account: ffAccount })}>
                {t("cloud.sendCaptchaBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffCaptcha} onClick={() => void runFF("oauth_captcha_login", { client_id: ffClientId, username: ffAccount, captcha: ffCaptcha })}>
                {t("cloud.captchaLoginBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffRefreshToken} onClick={() => void runFF("oauth_refresh_token", { client_id: ffClientId, refresh_token: ffRefreshToken })}>
                {t("cloud.refreshBtn")}
              </Button>
            </div>
          </div>

          <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
            <h3 className="text-14 font-semibold text-primary">{t("cloud.bindBtn")}</h3>
            <Input label={t("cloud.deviceId")} value={deviceId} onChange={(e) => setDeviceId(e.target.value)} />
            <div className="grid grid-cols-2 gap-2">
              <Input label={t("cloud.deviceName")} value={deviceName} onChange={(e) => setDeviceName(e.target.value)} />
              <Input label={t("cloud.bindCode")} value={bindCode} onChange={(e) => setBindCode(e.target.value)} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="primary" disabled={busy || !ffToken || !deviceId || !bindCode} onClick={() => void runFF("bind_device", { serial_number: deviceId, check_code: bindCode, device_name: deviceName || deviceId })}>
                {t("cloud.bindBtn")}
              </Button>
              <Button size="sm" variant="danger" disabled={busy || !ffToken || !deviceId} onClick={() => void runFF("unbind_device", { device_id: deviceId })}>
                {t("cloud.unbindBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("list_devices")}>
                {t("cloud.devicesBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("device_details")}>
                {t("cloud.detailsBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken || !deviceId} onClick={() => void runFF("list_local_files", { device_id: deviceId })}>
                {t("cloud.localFilesBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken || !deviceId} onClick={() => void runFF("list_timelapse_videos", { device_id: deviceId, page_size: 20 })}>
                {t("cloud.timelapseBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("mqtt_config")}>
                {t("cloud.mqttBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("list_print_history")}>
                {t("cloud.historyBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("get_upload_config")}>
                {t("cloud.uploadCfgBtn")}
              </Button>
              <Button size="sm" variant="secondary" disabled={busy || !ffToken} onClick={() => void runFF("check_software_update")}>
                {t("cloud.updateCheckBtn")}
              </Button>
            </div>
          </div>
        </div>
      )}

      <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
        <h3 className="text-14 font-semibold text-primary">{t("cloud.customTitle")}</h3>
        <div className="grid grid-cols-1 md:grid-cols-3 gap-2 items-end">
          <Input
            label={t("cloud.customAction")}
            value={customAction}
            onChange={(e) => setCustomAction(e.target.value)}
            placeholder={brand === "bambulab" ? "create_project / cloud_mqtt_config" : "create_command / start_local_job / batch_timelapse / create_cloud_slicer_job"}
          />
          <div className="md:col-span-2">
            <Input
              label={t("cloud.customParams")}
              value={customParams}
              onChange={(e) => setCustomParams(e.target.value)}
              placeholder='{"key":"value"}'
            />
          </div>
        </div>
        <Button
          size="sm"
          variant="secondary"
          disabled={busy || !customAction.trim()}
          onClick={() => {
            try {
              const parsed = JSON.parse(customParams || "{}") as Record<string, unknown>;
              if (brand === "bambulab") {
                void runBambu(customAction.trim(), parsed);
              } else {
                void runFF(customAction.trim(), parsed);
              }
            } catch {
              setError("Invalid JSON params");
            }
          }}
        >
          {t("cloud.customRunBtn")}
        </Button>
      </div>

      {output !== null && (
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-12 font-medium text-secondary">{t("cloud.outputTitle")}</span>
            {busy && <RefreshCw className="h-3.5 w-3.5 animate-spin text-tertiary" />}
          </div>
          <pre className="max-h-80 overflow-auto rounded-lg bg-layer-1 p-3 text-11 font-code text-primary">
            {JSON.stringify(output, null, 2)}
          </pre>
        </div>
      )}
    </div>
  );
}
