# InfoFlow Compute Nodes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the cross-platform `compute` sub-node category (`infoflow-compute-agent` for Windows and Ubuntu, while classifying legacy Linux nodes as `gateway`) with multi-workspace sharing and isolation, node-level job queuing, zero-disk streaming bundle/artifact transfers, embedded local Web GUI + desktop tray, unified Streamable HTTP MCP server, and a dedicated frontend Compute Center.

**Architecture:** Extend the existing Rust `agent/` workspace by extracting `crates/agent-common` and adding a separate cross-platform binary `crates/compute-agent` (`infoflow-compute-agent`) so legacy `infoflow-agent` (`gateway`) remains untouched and static musl. Extend InfoFlow's Go 1.26 backend with migration `0010_compute_nodes`, a dedicated `internal/modules/compute` package (bindings, member ACL, PostgreSQL-backed queue scheduler, `io.Pipe` HMAC streaming transfer relay, per-job SSE log hub), and `internal/modules/mcp` Streamable HTTP handler reusing PAT auth. Upgrade the React 19 frontend with a top-level `/w/:wsId/compute` Compute Center and `gateway`/`compute` differentiation in `/w/:wsId/nodes`.

**Tech Stack:** Go 1.26 (`chi/v5`, `pgx/v5`, `go-redis/v9`, `gorilla/websocket`), PostgreSQL, Rust 2021 (`tokio`, `tokio-tungstenite`, `reqwest`, `serde`, `toml`, loopback HTTP server + MIT static UI, `windows-sys`/`libc` for process trees), React 19 + Vite + TypeScript + Tailwind CSS v4 + TanStack Query + `i18next`.

**Spec:** `docs/superpowers/specs/2026-12-29-compute-nodes-design.md`

---

## Global Constraints

- Node taxonomy: `node_kind IN ('gateway', 'compute')`; legacy nodes default to `'gateway'` with zero regression to Linux static musl `infoflow-agent` or 3D printers.
- Database migration number is `0010_compute_nodes.{up,down}.sql` (since `0009_slicer` exists); register all 4 new business tables in `backend/internal/db/tables.go` (`BusinessTables`) in FK-safe order after `nodes`.
- Multi-workspace & RBAC invariants: `users.is_system_admin` required for cross-workspace bindings, global `compute` node lifecycle (`UpdateNode`/`RevokeNode`/`DeleteNode`/`TriggerNodeUpdate`), global `compute` releases, and host terminal/file access (default off); `auth.RequireSessionOnly` required for auth codes, bindings, member ACL mutations, and node config changes; PAT allowed for compute job & MCP endpoints; `node_audit_logs` for `compute`/`mcp` restricted to `owner`/`admin` + actor's own rows; host `shared_data_dirs` paths are read-only from Web UI (managed solely in local GUI).
- Transfer & storage limits: zero master-disk staging for input bundles and output artifacts (`io.Pipe` + single-use HMAC tickets, 60s TTL); default max bundle `1 GiB`; offline node returns `503 NODE_OFFLINE` on new uploads; preview whitelist text `<= 2 MiB`, raster images (PNG/JPG/WebP) `<= 20 MiB` with `X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox; default-src 'none'` (no SVG/HTML inline); MCP `inline_files <= 5 MiB`, text read `<= 256 KiB`, log tail `<= 64 KiB`.
- Job & GC defaults: `default_timeout_sec = 86400` (`60`–`604800`), `global_max_concurrency = 1`, `storage_quota_gb = 100` (per-workspace GC eviction target + `413 QUOTA_EXCEEDED`), `gc_retention_days = 30`, `gc_disk_high_watermark_pct = 85` (evict down to `80%`).
- Cross-platform runtime: Windows runs as auto-start per-user desktop tray process (Win32 Job Object kill, unsigned `.exe` + `install-compute.ps1`, `.exe.new` + `--apply-update` OTA, default `powershell.exe -NoProfile -NonInteractive -Command` with optional `cmd.exe /C`); Ubuntu runs via `systemd` + optional tray (headless auto-skips tray when `DISPLAY`/`WAYLAND_DISPLAY` absent, PGID `SIGTERM` 10s → `SIGKILL -pgid`, `bash -lc`, `install-compute.sh` with LF line endings); local Web GUI bound strictly to `127.0.0.1:19820` + CSPRNG loopback token.
- Lockstep release versioning across `gateway` & `compute` via `scripts/version.mjs` and extended `agent-manifest.json`; Redis-degradation compatibility (no Redis required for queue, SSE logs, or notifications); MIT purity (zero Plane/AGPL references); symmetric `en`/`zh-CN` i18n; minimalist UI.
- Windows PowerShell 5.1 command chaining uses `;` (not `&&`).

## Review Focus

1. **Cross-workspace data leakage (queue / logs / artifacts / audit)**: Workspace B member or admin requesting Workspace A's job ID, SSE log stream, artifact preview/download, or audit log on a shared node must receive `404`/`403`, and foreign queue entries must contain **only** `{is_external: true, status, queue_position, started_at}` — pinned in Tasks 2, 3, and 5.
2. **Malicious archive extraction (Zip-Slip / symlink escape / Zip Bomb)**: An archive containing `../escape`, absolute paths, external symlinks, or decompressed bytes exceeding quota must fail safely without writing outside `<workspace_root>/jobs/<job_id>/work/` and remove partial files — pinned in Task 8.
3. **Host Conda/Mamba pollution & Web host-path injection**: `auto_install_requirements=true` targeting a read-only host Conda/Mamba env must skip `pip install` with a clear log note, and any Web API attempt to mutate `shared_data_dirs` host paths must be rejected (`400`/`403`) — pinned in Tasks 3 and 7.
4. **Offline node & mid-stream transfer aborts**: Uploading a bundle while the node is offline returns `503 NODE_OFFLINE`; aborting client HTTP upload/download mid-stream must close the `io.Pipe`, remove the ticket from the bounded map without goroutine leaks, and delete partial temp files on the agent — pinned in Tasks 4 and 8.
5. **Orphan child processes surviving job cancellation or timeout**: A job spawning nested child processes that is cancelled or times out must terminate the entire process tree (Win32 Job Object / Unix `-pgid`) leaving zero surviving descendants — pinned in Task 8.

---

### Task 1: Database Migration `0010_compute_nodes`, `tables.go` & `realtime.Event.TargetUserID`

**Files:**
- Create: `backend/internal/db/migrations/0010_compute_nodes.up.sql`
- Create: `backend/internal/db/migrations/0010_compute_nodes.down.sql`
- Modify: `backend/internal/db/tables.go:25-70`
- Modify: `backend/internal/realtime/realtime.go:28-38` (and subscriber delivery filter in `ServeSSE`)
- Test: `backend/internal/db/migrate_test.go`
- Test: `backend/internal/realtime/realtime_test.go`

**Interfaces:**
- Produces:
  - Tables: `node_workspace_bindings`, `compute_node_members`, `compute_bundles`, `compute_jobs`
  - Columns added: `nodes.{node_kind, compute_config, compute_capabilities}`, `node_auth_codes.node_kind`, `node_releases.agent_kind` (with `os IN ('linux', 'windows')` and `UNIQUE (agent_kind, version, os, arch)`), `node_metrics.{gpu_percent, gpu_mem_percent}`
  - `realtime.Event.TargetUserID *uuid.UUID` (`json:"target_user_id,omitempty"`)

- [ ] **Step 1: Write failing tests**
  - In `backend/internal/db/migrate_test.go`: `TestMigration0010ComputeNodesSchema` verifies `0010_compute_nodes.up.sql` exists, embeds valid DDL for all 4 new tables and columns, and `db.BusinessTables` contains `node_workspace_bindings`, `compute_node_members`, `compute_bundles`, `compute_jobs` strictly after `nodes`.
  - In `backend/internal/realtime/realtime_test.go`: `TestBrokerTargetUserIDFilter` creates two non-guest subscribers (`userA`, `userB`) in the same workspace, publishes `Event{Type: "compute.job.finished", WorkspaceID: wsID, TargetUserID: &userA}`, and asserts `userA` receives it while `userB` does not.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/db/... ./internal/realtime/...`
  Expected: FAIL (`TargetUserID` undefined / `0010_compute_nodes` missing).

- [ ] **Step 3: Implement migration SQL, `tables.go`, and `TargetUserID` filter**
  - Create `0010_compute_nodes.up.sql` matching Spec §5.1 verbatim:
    - `nodes`: `node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute'))`, `compute_config JSONB NOT NULL DEFAULT '{}'::jsonb`, `compute_capabilities JSONB NOT NULL DEFAULT '{}'::jsonb`
    - `node_auth_codes`: `node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute'))`
    - `node_releases`: `agent_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (agent_kind IN ('gateway', 'compute'))`; drop existing `node_releases_os_check` if present and add `CHECK (os IN ('linux', 'windows'))`; replace unique constraint with `UNIQUE (agent_kind, version, os, arch)` and rebuild `idx_node_releases_latest ON node_releases (agent_kind, os, arch, is_latest, created_at DESC)`
    - `node_metrics`: `gpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0`, `gpu_mem_percent DOUBLE PRECISION NOT NULL DEFAULT 0`
    - `node_workspace_bindings` (`id`, `node_id`, `workspace_id`, `display_name`, `enabled`, `allow_mcp`, `allow_mcp_submit`, `max_concurrency` 1..64, `storage_quota_gb` 1..102400, `isolate_storage`, `isolate_python`, `shared_data_dirs JSONB`, `created_by`, timestamps, `UNIQUE (node_id, workspace_id)`)
    - `compute_node_members` (`id`, `workspace_id`, `node_id`, `user_id`, `granted_by`, `created_at`, `UNIQUE (workspace_id, node_id, user_id)`)
    - `compute_bundles` (`id`, `workspace_id`, `node_id`, `uploaded_by`, `filename`, `size_bytes`, `sha256`, `storage_mode CHECK IN ('node_cached', 'purged')`, `expires_at`, `created_at`) — no `staging_path`
    - `compute_jobs` (`id`, `workspace_id`, `node_id`, `submitted_by`, `source CHECK IN ('web','mcp','api')`, `name`, `command`, `env_preset`, `auto_install_requirements BOOLEAN NOT NULL DEFAULT FALSE`, `extra_env JSONB`, `bundle_id`, `working_subdir`, `output_subdir`, `status CHECK IN ('queued','preparing','running','cancelling','succeeded','failed','cancelled','timeout')`, `priority`, `timeout_sec` 60..604800, `exit_code`, `error_message`, `log_tail`, `artifacts_purged`, `artifacts_summary JSONB`, `gpu_peak_util`, `gpu_peak_mem_mb`, `queued_at`, `started_at`, `finished_at`, `created_at`, `updated_at`) + all 4 indexes from Spec §5.1
  - Create symmetric `0010_compute_nodes.down.sql` reversing tables/columns/constraints cleanly.
  - Append the 4 new table names to `BusinessTables` in `backend/internal/db/tables.go` right after `nodes`.
  - Add `TargetUserID *uuid.UUID` to `realtime.Event`, record `userID` on `subscriber`, and skip fanout when `ev.TargetUserID != nil && *ev.TargetUserID != sub.userID` in `backend/internal/realtime/realtime.go`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cd backend; go test -race -count=1 ./internal/db/... ./internal/realtime/...`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/db/migrations/0010_compute_nodes.up.sql backend/internal/db/migrations/0010_compute_nodes.down.sql backend/internal/db/tables.go backend/internal/db/migrate_test.go backend/internal/realtime/realtime.go backend/internal/realtime/realtime_test.go
  git commit -m "feat(backend/db): add compute nodes schema and targeted SSE events"
  ```

---

### Task 2: Node Taxonomy (`gateway`/`compute`), Shared-Node Lifecycle RBAC, Multi-Platform Releases/OTA & Audit Privacy

**Files:**
- Modify: `backend/internal/modules/node/types.go`
- Modify: `backend/internal/modules/node/handler.go`
- Modify: `backend/internal/modules/node/auth_codes.go`
- Modify: `backend/internal/modules/node/agent_ws.go`
- Modify: `backend/internal/modules/node/hub.go`
- Modify: `backend/internal/modules/node/releases.go`
- Modify: `backend/internal/modules/node/tasks.go`
- Modify: `backend/internal/modules/node/monitors.go`
- Modify: `backend/internal/modules/node/alerts.go`
- Modify: `backend/internal/modules/node/printers.go`
- Modify: `backend/internal/modules/node/audit.go`
- Modify: `backend/internal/ota/manifest.go`
- Modify: `backend/internal/ota/service.go`
- Modify: `scripts/gen-latest-release.mjs`
- Test: `backend/internal/modules/node/handler_test.go`
- Test: `backend/internal/modules/node/releases_test.go`
- Test: `backend/internal/ota/ota_test.go`

**Interfaces:**
- Consumes: Task 1 schema columns (`node_kind`, `agent_kind`, `gpu_percent`, `gpu_mem_percent`, `node_workspace_bindings`).
- Produces:
  - Constants: `NodeKindGateway = "gateway"`, `NodeKindCompute = "compute"`
  - Types in `node`: `GPUMetric`, `ComputeEnvPreset`, `ComputeCapabilities`, `ComputeConfig`, `ComputeMessageHandler func(ctx context.Context, nodeID, wsID uuid.UUID, msgType string, payload json.RawMessage)`
  - Methods on `node.Handler`: `WithComputeMessageHandler(fn ComputeMessageHandler) *Handler`, `WithComputeLifecycleHooks(onOnline func(ctx context.Context, nodeID uuid.UUID), onOffline func(ctx context.Context, nodeID uuid.UUID)) *Handler`, `ServeComputeInstallSh(w http.ResponseWriter, r *http.Request)`, `ServeComputeInstallPs1(w http.ResponseWriter, r *http.Request)` (stubbed in Task 2 returning `404` until Task 9 embeds the scripts)
  - Methods on `node.Hub`: `SendEnvelope(nodeID uuid.UUID, env Envelope) error`, `CallRPC(ctx context.Context, nodeID uuid.UUID, op string, payload any, timeout time.Duration) (RPCResponse, error)` (reusing existing hub helpers cleanly)
  - `ota.AgentAsset.AgentKind string` (`json:"agent_kind,omitempty"`)

- [ ] **Step 1: Write failing tests**
  - `TestValidateReleaseForNodeTaxonomy` in `releases_test.go`: asserts `gateway` rejects `windows` and `compute` releases; `compute` accepts `linux/amd64`, `linux/arm64`, `windows/amd64` and rejects `gateway` releases.
  - `TestComputeNodeGlobalLifecycleRequiresSystemAdmin` in `handler_test.go`: asserts non-`system_admin` workspace `owner` gets `403` on `UpdateNode`, `RevokeNode`, `DeleteNode`, `TriggerNodeUpdate` for `node_kind = 'compute'`, and `403` on host terminal/file ops for `compute` unless `is_system_admin`.
  - `TestAuditLogsHideComputeDetailsFromOtherMembers` in `handler_test.go`: inserts `compute.job.submit` and `mcp.tool_call` rows for `userA` and `userB`; asserts `RoleMember` (`userA`) sees only `userA`'s rows while `RoleAdmin` sees both (Review Focus #1).
  - `TestAgentManifestParsesComputeAssets` in `ota_test.go`: asserts `agent-manifest.json` with keys `gateway-linux-amd64` and `compute-windows-amd64` (plus legacy `linux-amd64` defaulting to `gateway`) parses cleanly.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/modules/node/... ./internal/ota/...`
  Expected: FAIL.

- [ ] **Step 3: Implement taxonomy, RBAC, hooks, OTA, and manifest extensions**
  - `types.go`: add `NodeKindGateway`/`NodeKindCompute`, `GPUMetric`, `ComputeEnvPreset`, `ComputeCapabilities`, `ComputeConfig`, add `GPUs []GPUMetric` to `TelemetrySnapshot`, `NodeKind`/`ComputeConfig`/`ComputeCapabilities` to `NodeDTO`, `NodeKind` to `NodeAuthCodeDTO`, `AgentKind` to `NodeReleaseDTO`, and `ComputeMessageHandler`.
  - `auth_codes.go`: accept optional `node_kind` (default `'gateway'`), persist it, return `install-compute.sh` / `install-compute.ps1` commands for `'compute'`; on `Enroll`, copy `node_kind` onto `nodes` and, when `'compute'`, insert initial `node_workspace_bindings` row inside the same transaction (with `allow_remote_exec = false, allow_terminal = false, allow_file_manage = false`).
  - `handler.go`: support `?kind=gateway|compute` filter in `ListNodes`; enforce `is_system_admin` on `UpdateNode`, `RevokeNode`, `DeleteNode`, `TriggerNodeUpdate` for `compute` nodes; block `CreateTerminalTicket`, `ExecCommand`, `PowerAction`, and host `files/*` endpoints for `compute` nodes unless `is_system_admin` AND explicitly enabled on the node.
  - `agent_ws.go`: persist `gpu_percent`/`gpu_mem_percent` in `node_metrics`, forward `compute.*` frames to `computeMsgHandler`, invoke `onComputeOnline`/`onComputeOffline` hooks.
  - `releases.go`: filter by `agent_kind`, update `validateReleaseForNode(rel, dto)` to check `agent_kind`, `os`, `arch`; raise max binary size ceiling default to support embedded GUI (e.g., configurable, default `128` MiB for `compute` or existing `AgentMaxBinaryMB` override).
  - `tasks.go`, `monitors.go`, `alerts.go`, `printers.go`: enforce `node_kind = 'gateway'` in queries/target validation so legacy modules ignore `compute` nodes cleanly.
  - `audit.go`: restrict `action LIKE 'compute.%' OR action LIKE 'mcp.%'` rows in `ListAuditLogs` to `owner`/`admin` or `actor_user_id = p.UserID`.
  - `ota/manifest.go` & `ota/service.go`: add `AgentKind` (default `'gateway'` for legacy keys without prefix) and match `(agent_kind, os, arch)` during sync.
  - `scripts/gen-latest-release.mjs`: add `AGENT_ASSET_MATCHERS` for `compute-linux-amd64`, `compute-linux-arm64`, `compute-windows-amd64` matching `infoflow-compute-agent-v...` and tagging `agent_kind: 'compute'` (and `'gateway'` for `infoflow-agent-v...`).

- [ ] **Step 4: Run tests to verify pass**
  Run: `cd backend; go test -race -count=1 ./internal/modules/node/... ./internal/ota/...`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/modules/node/ backend/internal/ota/ scripts/gen-latest-release.mjs
  git commit -m "feat(backend/node): add gateway/compute taxonomy, multi-platform OTA, and audit isolation"
  ```

---

### Task 3: Compute Backend Core — Multi-Workspace Bindings, Member ACL, Masked Queue & Quota Policy

**Files:**
- Create: `backend/internal/modules/compute/types.go`
- Create: `backend/internal/modules/compute/handler.go`
- Create: `backend/internal/modules/compute/bindings.go`
- Create: `backend/internal/modules/compute/members.go`
- Test: `backend/internal/modules/compute/bindings_test.go`

**Interfaces:**
- Consumes: `node.Hub`, `realtime.Broker`, `db.Manager`, `auth.RequireWorkspaceRole`, `auth.IsInstanceOwner`.
- Produces:
  - `type ComputeAccess struct { WorkspaceRole string; IsSystemAdmin bool; IsAdmin bool; CanSubmit bool; AllowMCP bool; AllowMCPSubmit bool; Binding WorkspaceBindingDTO }`
  - `func NewHandler(dbMgr *db.Manager, hub *node.Hub, broker *realtime.Broker, opts Options) *Handler`
  - `func (h *Handler) AuthorizeComputeAccess(ctx context.Context, wsID, nodeID, userID uuid.UUID, requireAdmin bool) (ComputeAccess, error)`
  - HTTP handlers: `ListNodeBindings`, `UpsertNodeBinding`, `DeleteNodeBinding` (sysadmin, SessionOnly), `UpdateWorkspaceBinding` (ws owner/admin, SessionOnly), `ListNodeMembers`, `GrantNodeMember`, `RevokeNodeMember` (ws owner/admin, SessionOnly), `ListComputeNodes`, `GetComputeNode`, `GetNodeQueue`

- [ ] **Step 1: Write failing tests in `backend/internal/modules/compute/bindings_test.go`**
  - `TestMaskedQueueHidesForeignWorkspaceFields` (Review Focus #1): serializes queue entries for foreign workspace and asserts JSON contains **exactly** `is_external`, `status`, `queue_position`, `started_at` — zero `id`, `workspace_id`, `name`, `command`, `submitted_by`, or `env_preset`.
  - `TestSameWorkspaceMemberQueueRedactsCommandAndEnv`: asserts a `member` viewing another member's job in the same workspace sees `name`/`status`/`submitter_name`/`queue_position` but empty `command` and `extra_env`.
  - `TestUpdateWorkspaceBindingRejectsSharedDataDirs` (Review Focus #3): asserts Web request JSON containing `shared_data_dirs` returns `400 SHARED_DATA_DIRS_READONLY`.
  - `TestAuthorizeComputeAccessMatrix`: verifies `guest` → `403`, unbound workspace → `404`, unauthorized `member` → `403`, authorized `member` → `CanSubmit=true, IsAdmin=false`, workspace `admin` → `IsAdmin=true`.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/modules/compute/...`
  Expected: FAIL (package does not exist).

- [ ] **Step 3: Implement `types.go`, `handler.go`, `bindings.go`, and `members.go`**
  - Enforce `users.is_system_admin` on `ListNodeBindings`/`UpsertNodeBinding`/`DeleteNodeBinding`.
  - Reject any `shared_data_dirs` field in Web `UpsertNodeBinding` / `UpdateWorkspaceBinding` (`httpx.BadRequest("SHARED_DATA_DIRS_READONLY", "shared_data_dirs can only be configured in the node local GUI")`).
  - Use `DisallowUnknownFields` or explicit DTO structs without `shared_data_dirs` mutation support.
  - Validate `max_concurrency` (1..64), `storage_quota_gb` (1..102400).
  - Write `node_audit_logs` on binding and member grant/revoke actions (`compute.binding.upsert`, `compute.binding.delete`, `compute.member.grant`, `compute.member.revoke`).
  - Ensure all queries check `rows.Err()`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cd backend; go test -race -count=1 ./internal/modules/compute/...`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/modules/compute/types.go backend/internal/modules/compute/handler.go backend/internal/modules/compute/bindings.go backend/internal/modules/compute/members.go backend/internal/modules/compute/bindings_test.go
  git commit -m "feat(backend/compute): add multi-workspace bindings, member ACL, and masked queue"
  ```

---

### Task 4: Zero-Disk Streaming Transfer Relay (`io.Pipe` + HMAC), Job CRUD, Queue Scheduler & Proxy Limits

**Files:**
- Create: `backend/internal/modules/compute/transfers.go`
- Create: `backend/internal/modules/compute/jobs.go`
- Create: `backend/internal/modules/compute/scheduler.go`
- Modify: `deploy/nginx.conf`
- Modify: `backend/cmd/infoflow/main.go` (route deadline comment/handling on streaming endpoints)
- Test: `backend/internal/modules/compute/transfers_test.go`
- Test: `backend/internal/modules/compute/scheduler_test.go`

**Interfaces:**
- Consumes: Task 2 `node.Hub.SendEnvelope` & `ComputeMessageHandler`, Task 3 `AuthorizeComputeAccess` & `Handler`.
- Produces:
  - `type TransferRegistry struct { ... }` with `NewTransferRegistry(secret string, maxEntries int) *TransferRegistry`, `CreatePullTicket(meta TransferMeta, r io.ReadCloser) (ticket string, expiresAt time.Time, err error)`, `CreatePushTicket(meta TransferMeta, w io.WriteCloser) (ticket string, expiresAt time.Time, err error)`, `ServeAgentTransfer(w http.ResponseWriter, r *http.Request)` (`GET` pull for bundles, `PUT` push for artifacts), `CleanupExpired()`
  - `func (h *Handler) StreamBundleFromReader(ctx context.Context, wsID, nodeID, userID uuid.UUID, filename string, sizeHint int64, r io.Reader) (BundleDTO, error)` (shared by `UploadBundle` and MCP `inline_files`)
  - `func (h *Handler) StartScheduler(ctx context.Context)` & `func (h *Handler) TryDispatchNode(ctx context.Context, nodeID uuid.UUID) error`
  - `func (h *Handler) HandleAgentMessage(ctx context.Context, nodeID, wsID uuid.UUID, msgType string, payload json.RawMessage)`
  - HTTP handlers: `UploadBundle`, `ListBundles`, `SubmitJob`, `ListJobs`, `GetJob`, `CancelJob`, `UpdateJobPriority`, `ServeAgentTransfer`

- [ ] **Step 1: Write failing tests**
  - `transfers_test.go`:
    - `TestUploadBundleOfflineReturns503` (Review Focus #4): offline node returns `503 NODE_OFFLINE`.
    - `TestTransferRegistryPullAndAbortCleansUp` (Review Focus #4): verifies HMAC ticket is single-use, invalid/expired ticket returns `403`/`404`, and cancelling reader/client context closes `io.Pipe`, deletes the entry from `TransferRegistry`, and finishes with zero leaked goroutines.
    - `TestTransferRegistryPushStreamsDirectly`: verifies `PUT` body flows straight to `io.Pipe` reader with zero temp files created.
  - `scheduler_test.go`:
    - `TestSchedulerRespectsGlobalAndWorkspaceConcurrency`: asserts candidate selection honors `paused`, `global_max_concurrency`, `binding.max_concurrency`, and `priority DESC, queued_at ASC`.
    - `TestSubmitJobValidatesEnvAndTimeout`: rejects `timeout_sec < 60 || > 604800`, rejects `extra_env` keys overriding `INFOFLOW_*` or `PATH`.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/modules/compute/...`
  Expected: FAIL.

- [ ] **Step 3: Implement `transfers.go`, `jobs.go`, `scheduler.go`, and Nginx/deadline config**
  - Enforce bounded map capacity (`maxEntries`, e.g., `256`) and 60s TTL sweep in `TransferRegistry`.
  - In `UploadBundle` / `StreamBundleFromReader`: reject offline node (`503 NODE_OFFLINE`), size > `max_bundle_mb` (default 1 GiB) or workspace quota exceeded (`413 QUOTA_EXCEEDED`); create `io.Pipe` + HMAC pull ticket; send WS `compute.bundle_receive`; stream request body to agent while hashing `SHA-256`; on agent ACK hash match persist `compute_bundles (storage_mode='node_cached')`.
  - Use `http.NewResponseController(w).SetReadDeadline(time.Time{})` (or per-upload generous deadline) on bundle upload and agent transfer handlers so `main.go`'s `ReadTimeout: 30s` does not kill large streams.
  - In `deploy/nginx.conf`: add scoped `location ~ ^/api/v1/(workspaces/[^/]+/compute/nodes/[^/]+/bundles|agent/compute/transfers/)` with `client_max_body_size 1100m; proxy_request_buffering off; proxy_buffering off; proxy_read_timeout 3600s; proxy_send_timeout 3600s;` while preserving existing `70m` default on all other routes.
  - Implement `CancelJob` (`queued -> cancelled` directly; `preparing/running -> cancelling` + WS `compute.job_cancel`), `HandleAgentMessage` (`compute.job_ack`, `compute.job_finished` persisting 64 KiB `log_tail` + publishing `realtime.Event{Type: "compute.job.finished", WorkspaceID: wsID, EntityID: &jobID, TargetUserID: submittedBy}`, `compute.sync_state` reconciling running jobs without re-dispatch, `compute.gc_report` setting `artifacts_purged = true` / `storage_mode = 'purged'`, `compute.capabilities` updating `nodes.compute_capabilities`).
  - `StartScheduler` runs a 5s sweep ticker with `TryDispatchNode` using atomic `UPDATE ... SET status = 'preparing'` guarded by active counts.

- [ ] **Step 4: Run tests and deploy config guard**
  Run: `cd backend; go test -race -count=1 ./internal/modules/compute/...; cd ..; python3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/modules/compute/transfers.go backend/internal/modules/compute/jobs.go backend/internal/modules/compute/scheduler.go backend/internal/modules/compute/transfers_test.go backend/internal/modules/compute/scheduler_test.go deploy/nginx.conf
  git commit -m "feat(backend/compute): add zero-disk streaming transfers, job CRUD, and scheduler"
  ```

---

### Task 5: Live Log SSE Hub, Artifact Browse/Preview/Download & Router Wiring

**Files:**
- Create: `backend/internal/modules/compute/logs.go`
- Create: `backend/internal/modules/compute/artifacts.go`
- Modify: `backend/internal/router/router.go`
- Modify: `backend/cmd/infoflow/main.go`
- Test: `backend/internal/modules/compute/logs_artifacts_test.go`

**Interfaces:**
- Consumes: Task 3 `AuthorizeComputeAccess`, Task 4 `TransferRegistry` & `HandleAgentMessage`.
- Produces:
  - `type LogHub struct { ... }` with `Publish(jobID uuid.UUID, chunk LogChunk)`, `Subscribe(jobID uuid.UUID) (ch <-chan LogChunk, unsubscribe func())` (bounded per-job ring/channel, drops oldest gracefully with overflow marker)
  - HTTP handlers on `compute.Handler`: `GetJobLogs`, `StreamJobLogsSSE`, `ListArtifacts`, `PreviewArtifact`, `DownloadArtifact`, `DownloadArtifactArchive`, `ServeSignedArtifactDownload`, `ReadArtifactText(ctx, wsID, jobID, userID, path, maxBytes) (string, error)`, `SignArtifactDownloadURL(wsID, jobID, userID uuid.UUID, relPath string) (string, time.Time, error)` (last two reused by MCP)
  - Router wires `Deps.Compute *compute.Handler` and `Deps.MCP *mcp.Handler` (Task 6)

- [ ] **Step 1: Write failing tests in `backend/internal/modules/compute/logs_artifacts_test.go`**
  - `TestStreamJobLogsRejectsForeignWorkspaceAndOtherMember` (Review Focus #1): asserts Workspace B admin and Workspace A non-submitter `member` get `404`/`403` on `/logs/stream` and `/artifacts/*`.
  - `TestPreviewArtifactBlocksSVGAndHTML`: asserts `.svg` and `.html` return `415 UNSUPPORTED_PREVIEW_TYPE`; `.png` and `.log` pass with `X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox; default-src 'none'`; text `> 2 MiB` returns `413`.
  - `TestArtifactPurgedReturns410AndOfflineReturns503`: asserts `artifacts_purged=true` returns `410 ARTIFACTS_PURGED`; offline node returns `503 NODE_OFFLINE`.
  - `TestLogHubDropsGracefullyUnderSlowConsumer`: pushes 200 chunks to slow subscriber without blocking or panicking.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/modules/compute/...`
  Expected: FAIL.

- [ ] **Step 3: Implement `logs.go`, `artifacts.go`, and wire `router.go` + `main.go`**
  - `logs.go`: `GetJobLogs` (supports `tail_lines` / `max_bytes <= 64 KiB` from `log_tail` or RPC `compute.job_log_tail`); `StreamJobLogsSSE` checks submitter or workspace `owner`/`admin`, sends `Content-Type: text/event-stream`, keepalive `: ping`, flushes chunks from `LogHub`, stops on `job.finished` or client cancel.
  - `artifacts.go`: validate relative `path` (reject `..`, leading `/`, backslashes normalizing escape, NUL bytes). `ListArtifacts` calls WS RPC `compute.job_files`. `PreviewArtifact` enforces strict whitelist (`.txt`, `.log`, `.csv`, `.json`, `.md`, `.yaml`, `.yml`, `.toml` <= 2 MiB; `.png`, `.jpg`, `.jpeg`, `.webp` <= 20 MiB) and security headers. `DownloadArtifact` & `DownloadArtifactArchive` stream via `TransferRegistry.CreatePushTicket` + WS `compute.artifact_stream` with `Content-Disposition: attachment` and `X-Content-Type-Options: nosniff`.
  - `router.go`: mount `/api/v1/agent/compute/transfers/{ticket}` (`GET`/`PUT`), `/api/v1/agent/install-compute.sh`, `/api/v1/agent/install-compute.ps1`, `/api/v1/workspaces/{wsId}/compute/...` (authenticated; `SessionOnly` on bindings/members/settings mutations; PAT allowed on nodes/queue/bundles/jobs/logs/artifacts), and `/api/v1/workspaces/{wsId}/nodes/{nodeId}/bindings` (`SessionOnly` + `RequireSystemOwner`).
  - `main.go`: instantiate `computeH`, wire `nodeH.WithComputeMessageHandler(computeH.HandleAgentMessage)` & `WithComputeLifecycleHooks(...)`, start `computeH.StartScheduler(ctx)`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cd backend; go vet ./...; go test -race -count=1 ./internal/modules/compute/... ./internal/router/...`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/modules/compute/logs.go backend/internal/modules/compute/artifacts.go backend/internal/modules/compute/logs_artifacts_test.go backend/internal/router/router.go backend/cmd/infoflow/main.go
  git commit -m "feat(backend/compute): add live log SSE, artifact preview/download, and router wiring"
  ```

---

### Task 6: Unified Streamable HTTP MCP Server (`/api/v1/mcp`)

**Files:**
- Create: `backend/internal/modules/mcp/server.go`
- Create: `backend/internal/modules/mcp/tools.go`
- Modify: `backend/internal/router/router.go`
- Modify: `backend/cmd/infoflow/main.go`
- Test: `backend/internal/modules/mcp/server_test.go`

**Interfaces:**
- Consumes: `compute.Handler` (`AuthorizeComputeAccess`, `ListComputeNodes`, `GetNodeQueue`, `StreamBundleFromReader`, `SubmitJob`, `GetJob`, `GetJobLogs`, `CancelJob`, `ListArtifacts`, `ReadArtifactText`, signed download URL helper), `auth.Authenticator` (PAT Bearer).
- Produces:
  - `func NewHandler(dbMgr *db.Manager, computeH *compute.Handler, signingSecret, publicURL string) *Handler`
  - `POST /api/v1/mcp` implementing JSON-RPC 2.0 MCP methods: `initialize`, `notifications/initialized`, `tools/list`, `tools/call`
  - Exact 9 tools: `list_compute_nodes`, `get_compute_node_queue`, `submit_compute_job`, `get_compute_job`, `get_compute_job_logs`, `cancel_compute_job`, `list_compute_job_artifacts`, `read_compute_artifact_text`, `get_compute_artifact_download_url`

- [ ] **Step 1: Write failing tests in `backend/internal/modules/mcp/server_test.go`**
  - `TestMCPInitializeAndListTools`: verifies `tools/list` returns exactly the 9 compute tools and zero terminal/host-file tools.
  - `TestMCPPermissionsRespectAllowMCPFlags`: verifies `allow_mcp=false` blocks all tools; `allow_mcp_submit=false` blocks `submit_compute_job` while allowing read tools; `guest` is rejected; unauthorized `member` is rejected.
  - `TestMCPSubmitInlineFilesEnforces5MiBLimit`: verifies `inline_files` > `5 MiB` fails with `-32602` invalid params and valid files pack to in-memory `.zip` and pass `source="mcp"` and `auto_install_requirements`.
  - `TestMCPReadArtifactCaps256KiBAndAuditLogsSourceMCP`: verifies byte cap and `node_audit_logs` entry includes `source="mcp"`.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cd backend; go test -race -count=1 ./internal/modules/mcp/...`
  Expected: FAIL.

- [ ] **Step 3: Implement `server.go`, `tools.go`, and mount `/api/v1/mcp`**
  - Require authenticated principal (Bearer PAT or session) with active non-disabled user check via existing middleware; support `application/json` responses on `POST /api/v1/mcp`.
  - Implement 4-layer permission check before every tool call and record `node_audit_logs` with `details.source = "mcp"`.
  - Implement in-memory `.zip` packing for `inline_files` (`<= 5 MiB`, rejecting `..` or absolute paths inside `inline_files[*].path`) streamed via `computeH.StreamBundleFromReader`.
  - Mount `POST /api/v1/mcp` inside authenticated routes in `router.go` and add short-lived HMAC signed artifact download URL endpoint (`GET /api/v1/compute/artifacts/dl/{ticket}`) for `get_compute_artifact_download_url`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cd backend; go test -race -count=1 ./internal/modules/mcp/... ./internal/router/...`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add backend/internal/modules/mcp/ backend/internal/router/router.go backend/cmd/infoflow/main.go
  git commit -m "feat(backend/mcp): add Streamable HTTP MCP server for compute jobs"
  ```

---

### Task 7: Rust Workspace Refactor (`agent-common`) & `infoflow-compute-agent` Core (GPU, Env Probe, Isolated `venv`)

**Files:**
- Create: `agent/crates/agent-common/Cargo.toml`
- Create: `agent/crates/agent-common/src/lib.rs`
- Create: `agent/crates/agent-common/src/protocol.rs`
- Create: `agent/crates/compute-agent/Cargo.toml`
- Create: `agent/crates/compute-agent/src/lib.rs`
- Create: `agent/crates/compute-agent/src/main.rs`
- Create: `agent/crates/compute-agent/src/config.rs`
- Create: `agent/crates/compute-agent/src/enroll.rs`
- Create: `agent/crates/compute-agent/src/telemetry.rs`
- Create: `agent/crates/compute-agent/src/gpu.rs`
- Create: `agent/crates/compute-agent/src/env_probe.rs`
- Create: `agent/crates/compute-agent/src/ws_client.rs`
- Modify: `agent/Cargo.toml`
- Modify: `agent/src/protocol.rs` (re-export shared types from `agent-common`)
- Modify: `scripts/version.mjs` & `scripts/version.test.mjs` (sync `agent/crates/compute-agent/Cargo.toml` in lockstep)

**Interfaces:**
- Produces:
  - `agent_common::protocol::{Envelope, WelcomePayload, HostInfo, DiskMount, TempReading, GpuMetric, TelemetrySnapshot, ComputeEnvPreset, ComputeCapabilities, RpcRequest, RpcResponse}`
  - `compute_agent::gpu::probe_nvidia_gpus() -> Vec<GpuMetric>` (parses `nvidia-smi` CSV, returns empty vec when missing)
  - `compute_agent::env_probe::{detect_environments() -> Vec<ComputeEnvPreset>, ensure_workspace_venv(ws_root: &Path) -> Result<PathBuf>, should_auto_install_requirements(preset: &ComputeEnvPreset, flag: bool) -> (bool, Option<&'static str>)}`
  - `infoflow-compute-agent` CLI subcommands: `version`, `enroll`, `run`, `status`, `gui`, `uninstall`, `apply-update`

- [ ] **Step 1: Write failing unit tests**
  - In `agent/crates/compute-agent/src/gpu.rs`: `parses_nvidia_smi_csv_and_handles_missing` verifies multi-GPU CSV parsing (including `[N/A]` power draw) and empty fallback.
  - In `agent/crates/compute-agent/src/env_probe.rs`: `skips_auto_install_on_readonly_host_conda` (Review Focus #3) asserts `should_auto_install_requirements` returns `(false, Some(...))` for host Conda/Mamba preset and `(true, None)` for workspace isolated `venv`.
  - In `scripts/version.test.mjs`: extend check test to assert `agent/crates/compute-agent/Cargo.toml` matches `agent/Cargo.toml`.

- [ ] **Step 2: Run tests to verify failure**
  Run: `node --test scripts/version.test.mjs; cargo test --manifest-path agent/Cargo.toml --workspace`
  Expected: FAIL (missing crates / version mismatch).

- [ ] **Step 3: Create `agent-common` & `compute-agent` core, update `agent/Cargo.toml` & `version.mjs`**
  - Extract shared wire types into `agent/crates/agent-common` and re-export them from `agent/src/protocol.rs` with zero behavioral changes to `infoflow-agent` (`gateway`).
  - Add `crates/agent-common` and `crates/compute-agent` to `agent/Cargo.toml` workspace members.
  - Implement `config.rs` (default `data_root`, `gui_port = 19820`, CSPRNG `gui_token`, `shared_data_dirs`, `global_max_concurrency = 1`, `gc_retention_days = 30`, `gc_disk_high_watermark_pct = 85`).
  - Implement `enroll.rs` (`node_kind = "compute"`, `INFOFLOW_AUTH_CODE` env var support, zero plaintext code logging).
  - Implement `telemetry.rs` (cross-platform CPU/RAM/disk/uptime + `gpu::probe_nvidia_gpus()`).
  - Implement `env_probe.rs`: probe MATLAB (`HKLM\SOFTWARE\MathWorks\MATLAB` + `C:\Program Files\MATLAB\R*\bin\matlab.exe` on Windows; `/usr/local/MATLAB/R*/bin/matlab` on Ubuntu; `PATH`), Python, Conda/Mamba (`~/miniconda3`, `~/anaconda3`, `C:\ProgramData\miniconda3`, `%USERPROFILE%\miniconda3`), `uv`; `ensure_workspace_venv` prefers `uv venv`, falls back to `python3 -m venv` / `py -3 -m venv`; mark host Conda/Mamba envs `readonly: true`.
  - Implement `ws_client.rs` (reconnect loop, `compute.capabilities` report, heartbeat/telemetry, dispatch hook to executor).
  - Update `scripts/version.mjs` to check and bump `agent/crates/compute-agent/Cargo.toml` alongside `agent/Cargo.toml`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cargo test --manifest-path agent/Cargo.toml --workspace; node scripts/version.mjs check; node --test scripts/version.test.mjs`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add agent/Cargo.toml agent/src/protocol.rs agent/crates/agent-common/ agent/crates/compute-agent/Cargo.toml agent/crates/compute-agent/src/lib.rs agent/crates/compute-agent/src/main.rs agent/crates/compute-agent/src/config.rs agent/crates/compute-agent/src/enroll.rs agent/crates/compute-agent/src/telemetry.rs agent/crates/compute-agent/src/gpu.rs agent/crates/compute-agent/src/env_probe.rs agent/crates/compute-agent/src/ws_client.rs scripts/version.mjs scripts/version.test.mjs
  git commit -m "feat(agent/compute): extract agent-common and scaffold compute-agent core with GPU/env probing"
  ```

---

### Task 8: `infoflow-compute-agent` Execution Engine, Safe Transfer/Unpack, Process-Tree Kill, GC & Cross-Platform OTA

**Files:**
- Create: `agent/crates/compute-agent/src/executor.rs`
- Create: `agent/crates/compute-agent/src/process_tree.rs`
- Create: `agent/crates/compute-agent/src/files.rs`
- Create: `agent/crates/compute-agent/src/gc.rs`
- Create: `agent/crates/compute-agent/src/updater.rs`
- Modify: `agent/crates/compute-agent/src/lib.rs` & `src/ws_client.rs`

**Interfaces:**
- Consumes: Task 7 `config`, `env_probe`, `ws_client`.
- Produces:
  - `files::safe_extract_archive(archive_path: &Path, dest_dir: &Path, max_bytes: u64) -> Result<()>`
  - `files::download_bundle_streaming(url: &str, expected_sha256: &str, dest_file: &Path, max_bytes: u64) -> Result<()>`
  - `files::list_job_outputs(outputs_dir: &Path, rel_subpath: &str) -> Result<Vec<ArtifactEntry>>`
  - `files::stream_artifact_upload(url: &str, outputs_dir: &Path, rel_path: &str, as_zip: bool) -> Result<()>`
  - `process_tree::spawn_and_track(...)` & `kill_tree(handle)` (Win32 Job Object on Windows; `setpgid`/`SIGTERM` 10s/`SIGKILL -pgid` on Unix)
  - `executor::JobExecutor` handling `compute.job_dispatch`, `compute.job_cancel`, `compute.sync_state`, log file write + 200ms/8KiB WS flush, `matlab -batch` wrapping, env var injection (`INFOFLOW_JOB_ID`, `INFOFLOW_WORKSPACE_ID`, `INFOFLOW_JOB_DIR`, `INFOFLOW_OUTPUT_DIR`, `INFOFLOW_SHARED_<ALIAS>`)
  - `gc::run_gc_pass(data_root: &Path, cfg: &GcPolicy, active_job_ids: &HashSet<String>) -> Vec<GcReport>`
  - `updater::apply_update_helper(target_exe: &Path, staged_exe: &Path, wait_pid: u32) -> Result<()>`

- [ ] **Step 1: Write failing tests**
  - `files::tests::rejects_zip_slip_absolute_symlink_and_zip_bomb` (Review Focus #2): constructs archives with `../evil.txt`, `/etc/evil`, external symlink entry, and oversized payload; asserts extraction returns error and writes zero files outside `dest_dir`.
  - `files::tests::aborted_download_removes_partial_temp_file` (Review Focus #4): serves truncated stream from local test listener; asserts error and `.part` temp file deleted.
  - `files::tests::list_and_upload_reject_path_traversal`: asserts `../secret` fails canonical root check.
  - `process_tree::tests::kill_tree_terminates_nested_descendants` (Review Focus #5): spawns shell → child sleeper writing its PID to a file → calls `kill_tree` → asserts child PID is no longer alive.
  - `gc::tests::never_deletes_active_jobs_and_evicts_oldest_finished`: asserts active job dir survives while oldest finished job is purged when exceeding retention days or quota.
  - `executor::tests::wraps_matlab_and_injects_shared_env`: verifies `matlab -batch "..."`, `INFOFLOW_SHARED_<ALIAS>`, and Windows `powershell`/`cmd` shell command construction.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cargo test --manifest-path agent/Cargo.toml -p infoflow-compute-agent`
  Expected: FAIL.

- [ ] **Step 3: Implement `files.rs`, `process_tree.rs`, `executor.rs`, `gc.rs`, and `updater.rs`**
  - Strictly disable redirects, enforce size cap, SHA-256 + HMAC verification, and `--version` smoke test in `updater.rs`.
  - Linux OTA: atomic `rename` + restart signal. Windows OTA: download `.exe.new`, spawn `--apply-update --target <exe> --staged <.new> --pid <self>` helper, wait exit, backup `.old`, swap, relaunch tray process (rollback from `.old` if launch fails).
  - Never delete or touch `queued`/`preparing`/`running`/`cancelling` dirs in `gc.rs`; emit `compute.gc_report` after purging.
  - Wire `compute.bundle_receive`, `compute.artifact_stream`, `compute.job_files`, `compute.job_log_tail`, `compute.job_dispatch`, `compute.job_cancel` in `ws_client.rs`.

- [ ] **Step 4: Run tests to verify pass**
  Run: `cargo test --manifest-path agent/Cargo.toml --workspace`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add agent/crates/compute-agent/src/executor.rs agent/crates/compute-agent/src/process_tree.rs agent/crates/compute-agent/src/files.rs agent/crates/compute-agent/src/gc.rs agent/crates/compute-agent/src/updater.rs agent/crates/compute-agent/src/lib.rs agent/crates/compute-agent/src/ws_client.rs
  git commit -m "feat(agent/compute): add executor, safe transfers, process-tree kill, GC, and OTA"
  ```

---

### Task 9: Embedded Local Web GUI (`127.0.0.1:19820`), System Tray & Install Scripts

**Files:**
- Create: `agent/crates/compute-agent/src/local_gui.rs`
- Create: `agent/crates/compute-agent/src/tray.rs`
- Create: `agent/crates/compute-agent/assets/index.html`
- Create: `agent/crates/compute-agent/assets/style.css`
- Create: `agent/crates/compute-agent/assets/app.js`
- Create: `scripts/install-compute.sh` (LF line endings!)
- Create: `scripts/install-compute.ps1`
- Modify: `agent/crates/compute-agent/src/main.rs`
- Modify: `backend/internal/modules/node/releases.go` (embed/serve `install-compute.sh` & `install-compute.ps1`, keeping `install_agent.sh` untouched)

**Interfaces:**
- Consumes: Task 7 `config`, `env_probe`, `gpu`, `enroll`; Task 8 `executor`, `gc`, `updater`.
- Produces:
  - Loopback-only HTTP server on `127.0.0.1:<port>` (default `19820`, auto-increment on busy port) with CSPRNG token auth + Host/Origin loopback check
  - Embedded MIT static UI (zero external CDNs): Overview/GPU/Pause/Kill, Environments (rescan + workspace isolated `venv` create/reset), Storage & Policy (`data_root`, `global_max_concurrency`, `shared_data_dirs`, GC, Enroll), Logs & Version
  - `tray::maybe_start_tray(...)` (Windows + desktop Ubuntu; silent no-op when Linux lacks `DISPLAY`/`WAYLAND_DISPLAY`)
  - Installer endpoints: `GET /api/v1/agent/install-compute.sh` and `GET /api/v1/agent/install-compute.ps1`

- [ ] **Step 1: Write failing tests**
  - In `local_gui.rs`: `rejects_missing_token_and_non_loopback_origin` asserts requests without `X-InfoFlow-Local-Token` (or `?token=` session cookie exchange) get `401` and foreign `Origin: https://evil.example` gets `403`.
  - In `tray.rs`: `skips_tray_on_headless_linux` verifies headless detection returns `false` when neither `DISPLAY` nor `WAYLAND_DISPLAY` is set.

- [ ] **Step 2: Run tests to verify failure**
  Run: `cargo test --manifest-path agent/Cargo.toml -p infoflow-compute-agent`
  Expected: FAIL.

- [ ] **Step 3: Implement `local_gui.rs`, `tray.rs`, embedded static assets, and install scripts**
  - Serve static HTML/CSS/JS via `include_str!` (zero external CDN URLs, clean minimalist MIT layout).
  - Bind strictly to `127.0.0.1` (`Ipv4Addr::LOCALHOST`).
  - `scripts/install-compute.sh` (LF only, `chmod` safe, no destructive ops on custom `--config`, installs `systemd` unit + optional desktop autostart, reads `INFOFLOW_AUTH_CODE` from env).
  - `scripts/install-compute.ps1` (downloads `infoflow-compute-agent-v...-windows-amd64.exe`, notes SmartScreen prompt for unsigned binary, registers `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` autostart, reads `INFOFLOW_AUTH_CODE` from env).

- [ ] **Step 4: Run verification**
  Run: `cargo test --manifest-path agent/Cargo.toml --workspace; bash -n scripts/install-compute.sh`
  Also verify PowerShell syntax with: `[System.Management.Automation.Language.Parser]::ParseFile('d:\D-Project\InfoFlow\scripts\install-compute.ps1', [ref]$null, [ref]$errs); if ($errs) { throw $errs }`
  Expected: PASS with zero errors.

- [ ] **Step 5: Commit**
  ```bash
  git add agent/crates/compute-agent/src/local_gui.rs agent/crates/compute-agent/src/tray.rs agent/crates/compute-agent/src/main.rs agent/crates/compute-agent/assets/ scripts/install-compute.sh scripts/install-compute.ps1 backend/internal/modules/node/releases.go
  git commit -m "feat(agent/compute): add loopback local Web GUI, desktop tray, and install scripts"
  ```

---

### Task 10: Frontend Nodes Page Upgrade (`Gateway`/`Compute` Taxonomy, Dual-Platform Install & Bindings)

**Files:**
- Modify: `frontend/src/types/api.ts`
- Modify: `frontend/src/features/nodes/api.ts`
- Modify: `frontend/src/features/nodes/NodesPage.tsx`
- Modify: `frontend/src/features/nodes/NodeDetailPage.tsx`
- Modify: `frontend/src/i18n/locales/en/nodes.json`
- Modify: `frontend/src/i18n/locales/zh-CN/nodes.json`

**Interfaces:**
- Consumes: Task 2 backend `node_kind`, `agent_kind`, `compute_config`, `compute_capabilities`, `gpus`; Task 3 system-admin bindings endpoints.
- Produces: updated `ManagedNode`, `NodeAuthCode`, `NodeRelease`, `GPUMetric`, `NodeWorkspaceBinding` TypeScript interfaces and `nodesApi` methods (`listBindings`, `upsertBinding`, `deleteBinding`).

- [ ] **Step 1: Write failing test**
  - Add/extend test in `frontend/src/features/nodes/NodesPage.test.tsx`: asserts `All` / `Gateway` / `Compute` filter pills filter cards correctly, Auth Code creation modal switches between Linux `gateway` script and Windows PowerShell + Ubuntu Bash `compute` guidance (with SmartScreen & `127.0.0.1:19820` local GUI hint).

- [ ] **Step 2: Run frontend tests to verify failure**
  Run: `cd frontend; pnpm test`
  Expected: FAIL.

- [ ] **Step 3: Implement types, API client, UI upgrades, and symmetric i18n**
  - Add `All / Gateway / Compute` filter and badges in `NodesPage`.
  - Add `node_kind` selector in Auth Code modal + `agent_kind` (`gateway`/`compute`) & `os` (`linux`/`windows`) columns/filter in Releases tab.
  - Add `Shared Workspaces` binding management panel in `NodeDetailPage` visible only to `is_system_admin` on `compute` nodes (read-only display of `shared_data_dirs` configured locally).
  - Keep UI minimalist and update `en/nodes.json` and `zh-CN/nodes.json` with identical key sets.

- [ ] **Step 4: Run frontend checks**
  Run: `cd frontend; pnpm typecheck; pnpm test; pnpm build`
  Expected: PASS.

- [ ] **Step 5: Commit**
  ```bash
  git add frontend/src/types/api.ts frontend/src/features/nodes/ frontend/src/i18n/locales/en/nodes.json frontend/src/i18n/locales/zh-CN/nodes.json
  git commit -m "feat(frontend/nodes): add gateway/compute taxonomy, dual-platform install, and shared bindings"
  ```

---

### Task 11: Frontend Compute Center (`/w/:wsId/compute`), Live Logs, Artifact Preview, Member ACL & Full Verification

**Files:**
- Create: `frontend/src/features/compute/index.ts`
- Create: `frontend/src/features/compute/types.ts`
- Create: `frontend/src/features/compute/api.ts`
- Create: `frontend/src/features/compute/ComputePage.tsx`
- Create: `frontend/src/features/compute/ComputeNodeCard.tsx`
- Create: `frontend/src/features/compute/SubmitJobModal.tsx`
- Create: `frontend/src/features/compute/JobDetailDrawer.tsx`
- Create: `frontend/src/features/compute/ArtifactBrowser.tsx`
- Create: `frontend/src/features/compute/ComputeNodeSettingsDrawer.tsx`
- Create: `frontend/src/features/compute/ComputePage.test.tsx`
- Create: `frontend/src/i18n/locales/en/compute.json`
- Create: `frontend/src/i18n/locales/zh-CN/compute.json`
- Modify: `frontend/src/i18n/index.ts`
- Modify: `frontend/src/i18n/types.ts`
- Modify: `frontend/src/i18n/locales/en/common.json`
- Modify: `frontend/src/i18n/locales/zh-CN/common.json`
- Modify: `frontend/src/App.tsx`
- Modify: `frontend/src/components/layout/AppShell.tsx`
- Modify: `frontend/src/hooks/useRealtime.ts`

**Interfaces:**
- Consumes: Tasks 3–5 backend `/api/v1/workspaces/{wsId}/compute/...` REST & SSE endpoints + `compute.job.finished` targeted SSE event.
- Produces: lazy-loaded `/w/:wsId/compute` route, top-level sidebar nav item (`nav.compute`, hidden from `guest` and unauthorized `member`s), global toast handler for `compute.job.finished`.

- [ ] **Step 1: Write failing test in `frontend/src/features/compute/ComputePage.test.tsx`**
  - Verifies foreign queue entries render a masked placeholder (`Other workspace job`) with no leakable fields.
  - Verifies `SubmitJobModal` disables `auto_install_requirements` checkbox (or shows read-only hint) when a read-only host Conda/Mamba preset is selected, and enables it for workspace isolated `venv`.
  - Verifies `ArtifactBrowser` offers inline preview for `.log`/`.png` and download-only for `.pt`/`.svg`.
  - Verifies `en/compute.json` and `zh-CN/compute.json` have identical nested key sets.

- [ ] **Step 2: Run frontend test to verify failure**
  Run: `cd frontend; pnpm test`
  Expected: FAIL.

- [ ] **Step 3: Implement Compute Center components, i18n, routing, sidebar, and SSE toast**
  - Reuse `nodes/MetricChart.tsx` for GPU/CPU mini charts inside `JobDetailDrawer`.
  - `SubmitJobModal`: bundle upload with XHR/progress bar (shows `NODE_OFFLINE` cleanly if offline) OR cached bundle reuse dropdown, env preset picker (`isolated venv` vs `read-only host Conda/Mamba` vs `MATLAB`), quick command snippets, timeout (`60s`–`7d`, default `24h`), collapsible advanced options (`extra_env`, `auto_install_requirements`, Windows shell `powershell`/`cmd`).
  - `JobDetailDrawer`: SSE live log reader (`EventSource` or `fetch` stream with `Content-Type` validation, auto-scroll toggle, cancel button), artifact file tree (`ArtifactBrowser`) with text/raster preview and streaming download/zip export (parsing JSON errors cleanly and delaying blob URL revocation).
  - `ComputeNodeSettingsDrawer` (workspace `owner`/`admin` only): member grant/revoke checklist, `display_name`, `max_concurrency`, `allow_mcp`, `allow_mcp_submit`, read-only display of `INFOFLOW_SHARED_<ALIAS>` mappings.
  - `AppShell.tsx`: show「算力」/ "Compute" nav link for `owner`/`admin` and `member` when `listComputeNodes` returns >= 1 authorized node; hide for `guest`.
  - `useRealtime.ts`: handle `compute.job.finished` targeted event with a concise minimalist toast linking to `/w/${wsId}/compute?job=${entityId}`.

- [ ] **Step 4: Run full multi-layer verification suite**
  - `node scripts/version.mjs check; node --test scripts/version.test.mjs`
  - `python3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v`
  - `bash -n deploy/entrypoint.sh; bash -n scripts/install-agent.sh; bash -n scripts/install-compute.sh; bash -n tests/run-all.sh`
  - `cd backend; go vet ./...; go test -race -count=1 ./...`
  - `cargo test --manifest-path agent/Cargo.toml --workspace`
  - `cd frontend; pnpm typecheck; pnpm test; pnpm build`
  Expected: ALL PASS with zero errors.

- [ ] **Step 5: Commit**
  ```bash
  git add frontend/src/features/compute/ frontend/src/i18n/ frontend/src/App.tsx frontend/src/components/layout/AppShell.tsx frontend/src/hooks/useRealtime.ts
  git commit -m "feat(frontend/compute): add Compute Center, live log SSE, artifact preview, and notifications"
  ```
