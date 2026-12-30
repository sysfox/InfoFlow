import { useId, useRef, useState, type KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { Check, ChevronRight, Copy, Plug, Terminal } from "lucide-react";
import { getApiBaseUrl } from "../../../api/client";
import { Badge, Button, cn } from "../../../components/ui";
import { SettingsCard } from "../SettingsComponents";
import { copyToClipboard } from "../constants";

type McpClientId = "claude-code" | "cursor" | "vscode" | "codex" | "antigravity" | "curl";

interface McpClientSpec {
  id: McpClientId;
  label: string;
  configPath?: string;
  altCommandLabel?: string;
  buildSnippet: (endpoint: string) => string;
  buildAltCommand?: (endpoint: string) => string;
}

const MCP_CLIENTS: readonly McpClientSpec[] = [
  {
    id: "claude-code",
    label: "Claude Code",
    buildSnippet: (endpoint) =>
      `claude mcp add --transport http infoflow "${endpoint}" \\\n  --header "Authorization: Bearer $INFOFLOW_TOKEN"`,
  },
  {
    id: "cursor",
    label: "Cursor",
    configPath: ".cursor/mcp.json",
    buildSnippet: (endpoint) =>
      JSON.stringify(
        {
          mcpServers: {
            infoflow: {
              type: "http",
              url: endpoint,
              headers: {
                Authorization: "Bearer ${env:INFOFLOW_TOKEN}",
              },
            },
          },
        },
        null,
        2
      ),
  },
  {
    id: "vscode",
    label: "VS Code",
    configPath: ".vscode/mcp.json",
    buildSnippet: (endpoint) =>
      JSON.stringify(
        {
          inputs: [
            {
              type: "promptString",
              id: "infoflow-token",
              description: "InfoFlow API Token (if_pat_...)",
              password: true,
            },
          ],
          servers: {
            infoflow: {
              type: "http",
              url: endpoint,
              headers: {
                Authorization: "Bearer ${input:infoflow-token}",
              },
            },
          },
        },
        null,
        2
      ),
  },
  {
    id: "codex",
    label: "Codex",
    configPath: "~/.codex/config.toml",
    buildSnippet: (endpoint) =>
      `[mcp_servers.infoflow]\nurl = "${endpoint}"\nbearer_token_env_var = "INFOFLOW_TOKEN"`,
    buildAltCommand: (endpoint) =>
      `codex mcp add infoflow --url "${endpoint}" --bearer-token-env-var INFOFLOW_TOKEN`,
  },
  {
    id: "antigravity",
    label: "Antigravity",
    configPath: "~/.gemini/config/mcp_config.json",
    buildSnippet: (endpoint) =>
      JSON.stringify(
        {
          mcpServers: {
            infoflow: {
              serverUrl: endpoint,
              headers: {
                Authorization: "Bearer <INFOFLOW_TOKEN>",
              },
            },
          },
        },
        null,
        2
      ),
    buildAltCommand: (endpoint) =>
      `agy mcp add --header "Authorization: Bearer $INFOFLOW_TOKEN" infoflow "${endpoint}"`,
  },
  {
    id: "curl",
    label: "cURL",
    buildSnippet: (endpoint) =>
      `curl -sS -X POST "${endpoint}" \\\n  -H "Authorization: Bearer $INFOFLOW_TOKEN" \\\n  -H "Content-Type: application/json" \\\n  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`,
  },
];

const COMPUTE_TOOLS = [
  "list_compute_nodes",
  "get_compute_node_queue",
  "upload_compute_bundle",
  "create_compute_bundle_upload_url",
  "complete_compute_bundle_upload",
  "submit_compute_job",
  "get_compute_job",
  "get_compute_job_logs",
  "cancel_compute_job",
  "list_compute_job_artifacts",
  "read_compute_artifact_text",
  "get_compute_artifact_download_url",
] as const;

const COLLAB_TOOLS = [
  "list_inbox",
  "mark_inbox_read",
  "list_intake",
  "accept_intake",
  "list_my_issues",
  "get_project_insights",
  "list_page_backlinks",
  "list_entity_links",
] as const;

export function resolveMcpEndpointUrl(): string {
  const base = getApiBaseUrl();
  if (base) {
    return `${base}/api/v1/mcp`;
  }
  if (typeof window !== "undefined" && window.location?.origin) {
    return `${window.location.origin}/api/v1/mcp`;
  }
  return "/api/v1/mcp";
}

function InlineCopyButton({
  value,
  label,
  copiedLabel,
  className,
}: {
  value: string;
  label: string;
  copiedLabel: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await copyToClipboard(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  };

  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      onClick={() => void handleCopy()}
      className={cn("h-7 gap-1 px-2 text-11 shrink-0", className)}
    >
      {copied ? (
        <>
          <Check className="h-3.5 w-3.5 text-success-primary" aria-hidden="true" />
          <span>{copiedLabel}</span>
        </>
      ) : (
        <>
          <Copy className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{label}</span>
        </>
      )}
    </Button>
  );
}

export interface McpGuideCardProps {
  workspaceId?: string;
}

export function McpGuideCard({ workspaceId }: McpGuideCardProps) {
  const { t } = useTranslation("settings");
  const baseId = useId();
  const [activeClient, setActiveClient] = useState<McpClientId>("claude-code");
  const tabRefs = useRef<Partial<Record<McpClientId, HTMLButtonElement | null>>>({});

  const endpoint = resolveMcpEndpointUrl();
  const currentClient = MCP_CLIENTS.find((c) => c.id === activeClient) ?? MCP_CLIENTS[0];
  const snippet = currentClient.buildSnippet(endpoint);
  const altCommand = currentClient.buildAltCommand?.(endpoint);
  const totalTools = COMPUTE_TOOLS.length + COLLAB_TOOLS.length;

  const selectClient = (id: McpClientId, focus = false) => {
    setActiveClient(id);
    const el = tabRefs.current[id];
    if (el) {
      el.scrollIntoView?.({ block: "nearest", inline: "nearest" });
      if (focus) el.focus();
    }
  };

  const handleTabKeyDown = (e: KeyboardEvent<HTMLButtonElement>, index: number) => {
    let nextIndex = index;
    if (e.key === "ArrowRight") nextIndex = (index + 1) % MCP_CLIENTS.length;
    else if (e.key === "ArrowLeft") nextIndex = (index - 1 + MCP_CLIENTS.length) % MCP_CLIENTS.length;
    else if (e.key === "Home") nextIndex = 0;
    else if (e.key === "End") nextIndex = MCP_CLIENTS.length - 1;
    else return;
    e.preventDefault();
    selectClient(MCP_CLIENTS[nextIndex].id, true);
  };

  return (
    <div id="mcp-guide" className="scroll-mt-6">
      <SettingsCard
        title={t("mcp.title")}
        actions={
          <Badge variant="neutral" size="sm" className="gap-1 font-code">
            <Plug className="h-3 w-3" aria-hidden="true" />
            <span>Streamable HTTP</span>
          </Badge>
        }
      >
        <div className="space-y-4">
          {/* Endpoint & Workspace ID metadata */}
          <dl className="divide-y divide-subtle rounded-lg border border-subtle bg-layer-1/50">
            <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
              <dt className="flex items-center gap-2 text-12 font-medium text-secondary">
                <span>{t("mcp.endpointLabel")}</span>
                <Badge variant="info" size="sm" className="font-code">
                  POST
                </Badge>
              </dt>
              <dd className="flex min-w-0 max-w-full items-center gap-1.5">
                <code className="truncate font-code text-12 text-primary select-all">
                  {endpoint}
                </code>
                <InlineCopyButton
                  value={endpoint}
                  label={t("common.copy")}
                  copiedLabel={t("common.copied")}
                />
              </dd>
            </div>

            {workspaceId && (
              <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                <dt className="text-12 font-medium text-secondary">{t("mcp.workspaceIdLabel")}</dt>
                <dd className="flex min-w-0 max-w-full items-center gap-1.5">
                  <code className="truncate font-code text-12 text-primary select-all">
                    {workspaceId}
                  </code>
                  <InlineCopyButton
                    value={workspaceId}
                    label={t("common.copy")}
                    copiedLabel={t("common.copied")}
                  />
                </dd>
              </div>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
              <dt className="text-12 font-medium text-secondary">{t("mcp.authHeaderLabel")}</dt>
              <dd className="flex min-w-0 max-w-full items-center gap-1.5">
                <code className="truncate font-code text-12 text-secondary">
                  Authorization: Bearer if_pat_…
                </code>
              </dd>
            </div>
          </dl>

          {/* Client configuration tabs */}
          <div>
            <div
              role="tablist"
              aria-label={t("mcp.clientsAriaLabel")}
              className="flex overflow-x-auto border-b border-subtle scrollbar-none"
            >
              {MCP_CLIENTS.map((client, index) => {
                const selected = client.id === activeClient;
                return (
                  <button
                    key={client.id}
                    ref={(node) => {
                      tabRefs.current[client.id] = node;
                    }}
                    id={`${baseId}-tab-${client.id}`}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    tabIndex={selected ? 0 : -1}
                    onClick={() => selectClient(client.id)}
                    onKeyDown={(e) => handleTabKeyDown(e, index)}
                    className={cn(
                      "relative shrink-0 whitespace-nowrap px-3 py-2 text-12 font-medium transition-colors",
                      "focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-accent-strong",
                      selected
                        ? "text-accent-primary after:absolute after:inset-x-0 after:bottom-0 after:border-b-2 after:border-accent-strong"
                        : "text-secondary hover:text-primary"
                    )}
                  >
                    {client.label}
                  </button>
                );
              })}
            </div>

            <div
              role="tabpanel"
              aria-labelledby={`${baseId}-tab-${currentClient.id}`}
              tabIndex={0}
              className="pt-3 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong rounded-md"
            >
              <div className="overflow-hidden rounded-lg border border-subtle bg-layer-1">
                <div className="flex items-center justify-between gap-2 border-b border-subtle bg-layer-2/60 px-3 py-1.5">
                  <span className="flex min-w-0 items-center gap-1.5 truncate font-code text-11 text-secondary">
                    <Terminal className="h-3 w-3 shrink-0 text-tertiary" aria-hidden="true" />
                    <span className="truncate">{currentClient.configPath ?? currentClient.label}</span>
                  </span>
                  <InlineCopyButton
                    value={snippet}
                    label={t("common.copy")}
                    copiedLabel={t("common.copied")}
                  />
                </div>
                <pre className="overflow-x-auto p-3 font-code text-12 leading-relaxed text-primary">
                  <code>{snippet}</code>
                </pre>
              </div>

              {altCommand && (
                <div className="mt-2.5 overflow-hidden rounded-lg border border-subtle bg-layer-1">
                  <div className="flex items-center justify-between gap-2 border-b border-subtle bg-layer-2/60 px-3 py-1.5">
                    <span className="text-11 font-medium text-secondary">
                      {t("mcp.cliShortcutLabel")}
                    </span>
                    <InlineCopyButton
                      value={altCommand}
                      label={t("common.copy")}
                      copiedLabel={t("common.copied")}
                    />
                  </div>
                  <pre className="overflow-x-auto p-3 font-code text-12 leading-relaxed text-primary">
                    <code>{altCommand}</code>
                  </pre>
                </div>
              )}
            </div>
          </div>

          {/* Collapsible available tools list */}
          <details className="group rounded-lg border border-subtle bg-layer-1/40">
            <summary className="flex cursor-pointer list-none items-center gap-2 px-3 py-2.5 text-13 font-medium text-primary select-none [&::-webkit-details-marker]:hidden">
              <ChevronRight
                className="h-4 w-4 shrink-0 text-tertiary motion-safe:transition-transform group-open:rotate-90"
                aria-hidden="true"
              />
              <span>{t("mcp.toolsSummary", { count: totalTools })}</span>
            </summary>
            <div className="grid gap-4 border-t border-subtle px-3 py-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <p className="text-11 font-medium uppercase tracking-wider text-tertiary">
                  {t("mcp.toolGroups.compute", { count: COMPUTE_TOOLS.length })}
                </p>
                <ul className="space-y-1">
                  {COMPUTE_TOOLS.map((name) => (
                    <li key={name} className="text-12">
                      <code className="font-code text-primary">{name}</code>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="space-y-1.5">
                <p className="text-11 font-medium uppercase tracking-wider text-tertiary">
                  {t("mcp.toolGroups.collab", { count: COLLAB_TOOLS.length })}
                </p>
                <ul className="space-y-1">
                  {COLLAB_TOOLS.map((name) => (
                    <li key={name} className="text-12">
                      <code className="font-code text-primary">{name}</code>
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          </details>
        </div>
      </SettingsCard>
    </div>
  );
}
