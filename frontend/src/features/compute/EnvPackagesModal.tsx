import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { AlertCircle, CheckCircle2, RefreshCw, Search } from "lucide-react";
import { ApiError } from "../../api/client";
import { Badge, Button, Modal } from "../../components/ui";
import { computeApi } from "./api";
import { diffPackages, parseRequirementsText } from "./packages";
import type { ComputeEnvPreset } from "./types";

export interface EnvPackagesModalProps {
  open: boolean;
  onClose: () => void;
  wsId: string;
  nodeId: string;
  env: ComputeEnvPreset | null;
}

export function EnvPackagesModal({
  open,
  onClose,
  wsId,
  nodeId,
  env,
}: EnvPackagesModalProps) {
  const { t } = useTranslation("compute");
  const [filter, setFilter] = useState("");
  const [requirementsInput, setRequirementsInput] = useState("");

  const pkgQuery = useQuery({
    queryKey: ["compute-env-packages", wsId, nodeId, env?.id ?? ""],
    queryFn: () => computeApi.getNodeEnvPackages(wsId, nodeId, env!.id),
    enabled: open && Boolean(wsId && nodeId && env?.id),
    staleTime: 15_000,
    retry: false,
  });

  const data = pkgQuery.data;
  const installedList = useMemo(() => data?.packages ?? [], [data?.packages]);

  const filteredPackages = useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return installedList;
    return installedList.filter(
      (p) => p.name.toLowerCase().includes(q) || p.version.toLowerCase().includes(q)
    );
  }, [installedList, filter]);

  const requestedSpecs = useMemo(
    () => parseRequirementsText(requirementsInput),
    [requirementsInput]
  );

  const diff = useMemo(
    () =>
      requestedSpecs.length > 0 && data
        ? diffPackages(requestedSpecs, installedList, {
            torchCuda: data.torch_cuda,
            hostCudaVersion: data.host_cuda_version,
          })
        : null,
    [requestedSpecs, data, installedList]
  );

  if (!open || !env) return null;

  const isUnsupported =
    pkgQuery.error instanceof ApiError && pkgQuery.error.status === 501;

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`${t("packages.title")} · ${env.name}`}
      size="lg"
      footer={
        <Button variant="primary" onClick={onClose}>
          {t("actions.close")}
        </Button>
      }
    >
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5 text-11">
            {data?.python_version && (
              <Badge variant="neutral" className="font-code">
                Python {data.python_version}
              </Badge>
            )}
            {data && (
              <Badge variant="info">
                {t("packages.count", { count: data.packages.length })}
              </Badge>
            )}
            {data && data.packages.some((p) => p.name.toLowerCase() === "torch") && (
              data.torch_cuda ? (
                <Badge variant="success" className="font-code">
                  Torch CUDA {data.torch_cuda}
                </Badge>
              ) : (
                <Badge variant={data.host_cuda_version ? "warning" : "neutral"} className="font-code">
                  Torch CPU
                </Badge>
              )
            )}
          </div>
          <Button
            size="xs"
            variant="ghost"
            loading={pkgQuery.isFetching}
            onClick={() => void pkgQuery.refetch()}
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            {t("actions.refresh")}
          </Button>
        </div>

        {pkgQuery.isLoading ? (
          <p className="text-12 text-secondary py-6 text-center">{t("packages.loading")}</p>
        ) : pkgQuery.isError ? (
          <div role="alert" className="rounded-lg bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {isUnsupported
              ? t("packages.unsupportedAgent")
              : pkgQuery.error instanceof ApiError
                ? pkgQuery.error.message
                : t("packages.loadFailed")}
          </div>
        ) : (
          <>
            {/* Optional requirements checker */}
            <div className="space-y-2">
              <label
                htmlFor="env-pkg-check-input"
                className="block text-12 font-medium text-secondary"
              >
                {t("packages.checkLabel")}
              </label>
              <textarea
                id="env-pkg-check-input"
                rows={3}
                value={requirementsInput}
                onChange={(e) => setRequirementsInput(e.target.value)}
                placeholder={"torch\nmujoco\ngenesis-world\nrsl-rl-lib>=2.2.4"}
                className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-12 font-code text-primary outline-none transition-colors focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle resize-y"
              />
              {diff && (
                <div className="rounded-lg border border-subtle bg-layer-1 p-2.5 space-y-2">
                  <div className="flex flex-wrap items-center gap-2 text-11">
                    <Badge variant="success">
                      {t("packages.installedCount", { count: diff.installed.length })}
                    </Badge>
                    <Badge variant={diff.pending.length > 0 ? "warning" : "neutral"}>
                      {t("packages.pendingCount", { count: diff.pending.length })}
                    </Badge>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {diff.items.map((item) => (
                      <span
                        key={item.normalized}
                        className={
                          item.status === "installed"
                            ? "inline-flex items-center gap-1 rounded border border-success-subtle bg-success-subtle px-1.5 py-0.5 text-11 font-code text-success-primary"
                            : "inline-flex items-center gap-1 rounded border border-warning-subtle bg-warning-subtle px-1.5 py-0.5 text-11 font-code text-warning-primary"
                        }
                        title={item.raw}
                      >
                        {item.status === "installed" ? (
                          <CheckCircle2 className="h-3 w-3 shrink-0" aria-hidden="true" />
                        ) : (
                          <AlertCircle className="h-3 w-3 shrink-0" aria-hidden="true" />
                        )}
                        <span>{item.name}</span>
                        {item.installedVersion && (
                          <span className="opacity-80">{item.installedVersion}</span>
                        )}
                        {item.note === "cpu_torch" && (
                          <span>({t("packages.cpuTorchTag")})</span>
                        )}
                      </span>
                    ))}
                  </div>
                </div>
              )}
            </div>

            {/* Installed package list */}
            <div className="space-y-2">
              <div className="relative">
                <Search
                  className="h-3.5 w-3.5 text-tertiary absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none"
                  aria-hidden="true"
                />
                <input
                  type="text"
                  aria-label={t("packages.searchPlaceholder")}
                  placeholder={t("packages.searchPlaceholder")}
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  className="w-full h-8 rounded-md border border-subtle bg-surface-1 pl-8 pr-2.5 text-12 text-primary outline-none focus:border-accent-strong"
                />
              </div>

              <div className="rounded-lg border border-subtle bg-layer-1 max-h-[260px] overflow-auto divide-y divide-subtle">
                {filteredPackages.length === 0 ? (
                  <p className="text-12 text-tertiary py-4 text-center">
                    {t("packages.empty")}
                  </p>
                ) : (
                  filteredPackages.map((pkg) => (
                    <div
                      key={pkg.name}
                      className="px-3 py-1.5 flex items-center justify-between gap-2 text-12"
                    >
                      <span className="font-code text-primary truncate">{pkg.name}</span>
                      <span className="font-code text-tertiary shrink-0">{pkg.version}</span>
                    </div>
                  ))
                )}
              </div>
              {data?.truncated && (
                <p className="text-11 text-tertiary">{t("packages.truncated")}</p>
              )}
            </div>
          </>
        )}
      </div>
    </Modal>
  );
}
