# InfoFlow 全站接入腾讯云 COS（S3 兼容）+ EdgeOne 实施计划

> **For agentic workers:** Executed via `/swarm` with isolated `workspace:"share"` worktrees, feature-scoped commits, and verifier gates.

**Goal:** Build an extensible `backend/internal/storage` module supporting hot-switchable private Tencent Cloud COS (S3-compatible) + EdgeOne signed downloads, integrate it with attachments/Wiki images, workspace-shared compute bundles, and automatic compute output archiving across Go backend, Rust `compute-agent`, and React frontend.

**Architecture:** Single zero-business-dependency `storage.Service` facade in `backend/internal/storage` backed by pluggable `local` and `s3` drivers (`aws-sdk-go-v2/service/s3`) plus pure-stdlib EdgeOne Type A/D signer. Hot-switching uses an atomic runtime snapshot separating `writeEnabled` from saved read-only S3 credentials, propagated across replicas via Redis Pub/Sub + 30s DB `updated_at` polling. Attachments upload via backend (preserving magic-bytes sniffing) and download via EdgeOne signed URLs; large compute bundles and job outputs upload directly to COS via presigned PUT/multipart URLs.

**Tech Stack:** Go 1.26 (`github.com/aws/aws-sdk-go-v2`, `chi/v5`, `pgx/v5`, `go-redis/v9`), PostgreSQL (`0015_s3_storage`), Rust (`reqwest` rustls-tls stream, `sha2`, `tokio`), React 19 + TypeScript + Vite + Vitest + i18next (`en`/`zh-CN`).

**Spec:** `docs/superpowers/specs/2026-12-30-s3-cos-storage-design.md`

---

## Global Constraints

- Object key layout (top-level domain, NO `business/` layer, no leading `/`):
  - `[{key_prefix}/]attachments/{category}/{workspace_id}/{yyyy}/{mm}/{attachment_id}{ext}` (`category` in `images|docs|models|archives|other`; `.svg`/`.html`/`.xml` forced to `other`)
  - `[{key_prefix}/]compute/bundles/{workspace_id}/{yyyy}/{mm}/{bundle_id}{ext}`
  - `[{key_prefix}/]compute/outputs/{workspace_id}/{yyyy}/{mm}/{job_id}/{rel_path}`
- Auth/security invariants:
  - `/api/v1/admin/storage/*` strictly requires `users.is_system_admin` + `auth.RequireSessionOnly` on mutations/tests.
  - Secrets encrypted at rest with AES-256-GCM (`v1:<base64>`) using domain-separated key `sha256("infoflow-storage-settings:" + cfg.SigningSecret)`.
  - `cdn_auth_mode` strictly allows only `edgeone_type_a | edgeone_type_d | presigned_s3` (NO `none`).
  - SSRF check on custom `endpoint` and `cdn_base_url` (unless `INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT=true`).
  - Disable AWS SDK v2 automatic request/response CRC32 checksum headers (`RequestChecksumCalculationWhenRequired`, `ResponseChecksumValidationWhenRequired`).
  - Rust `compute-agent` disables HTTP redirects on presigned downloads/uploads, verifies bundle SHA-256 before atomic rename, rejects symlinks and path traversal.
- Compatibility invariants:
  - `enabled = false` switches **new writes** back to local; saved credentials keep old S3 objects readable.
  - Block clearing credentials / changing bucket when S3 objects exist unless `force = true`.
  - `s3_stored` bundles are workspace-wide (`node_id` nullable) and excluded from per-node `storage_quota_gb`.
  - `DeleteNode` uses `ON DELETE SET NULL` and preserves archived jobs via `node_name_snapshot`.
  - `workspace.Delete` cleans exact DB keys plus exact fallback prefixes `attachments/{category}/{wsId}/`, `compute/bundles/{wsId}/`, `compute/outputs/{wsId}/` (no `*` wildcards).
  - Older compute agents without `s3_transfer: true` skip auto-archival and fail fast on `s3_stored` bundle dispatch.
- i18n symmetry: every user-visible string in `frontend/src/i18n/locales/en/` and `zh-CN/` stays key-symmetric.
- Commit format: Conventional Commits, one topic per commit, no build artifacts.

## Review Focus

1. Empty secret fields in `PATCH /admin/storage/settings` must preserve existing encrypted secrets (only `clear_*` flags wipe them).
2. Active markup types (`.svg`, `.html`, `.xml`) uploaded to COS must carry `Content-Type: application/octet-stream` and `Content-Disposition: attachment` metadata at upload time so EdgeOne cannot execute inline scripts.
3. EdgeOne Type A/D signing must percent-encode UTF-8/space segments while keeping `/` unencoded.
4. `compute_jobs` with `node_id = NULL` (deleted node) must still enforce workspace RBAC and allow archived artifact browsing/downloading without panicking or showing node-action buttons.
5. `archive_artifacts` with file count > `output_max_archive_files` must truncate the WS manifest (`truncated: true`) instead of sending oversized frames, and stale `pending`/`uploading` archives (>2h) must time out to `failed`.

---

## Cross-Layer Contracts

### A. Go `backend/internal/storage` (`storage.Service`)
- `ObjectRef{Backend string, Bucket string, Key string}` (`Backend`: `"local"` or `"s3"`)
- `KeySpec{Domain string, Kind string, ScopeID string, CreatedAt time.Time, ObjectID string, Ext string, RelPath string}`
  - Domains: `DomainAttachments = "attachments"`, `DomainCompute = "compute"`, reserved `DomainBackups = "backups"`, `DomainReleases = "releases"`, `DomainReports = "reports"`.
- `PutOptions{ContentType string, ContentDisposition string, MaxBytes int64, Metadata map[string]string}`
- `PresignOptions{TTL time.Duration, ContentType string, ContentLength int64, ContentDisposition string}`
- `HeadResult{SizeBytes int64, ContentType string, ETag string}`
- `CompletedPart{PartNumber int32, ETag string}`
- `PresignedPart{PartNumber int32, UploadURL string}`
- `UsageProvider` interface: `Name() string`, `CountS3Objects(ctx context.Context, bucket string) (int64, error)`
- `ObjectDriver` interface: `Put`, `Open`, `Head`, `Delete`, `DeletePrefix`, `PresignPut`, `PresignGet`, `CreateMultipartUpload`, `PresignUploadPart`, `CompleteMultipartUpload`, `AbortMultipartUpload`
- `Service` interface (implemented by `*DynamicManager`):
  - `RegisterUsageProvider(p UsageProvider)`
  - `BuildKey(spec KeySpec) (string, error)`
  - `Mode() string` (`"local"` | `"s3"`)
  - `IsWriteS3() bool`
  - `HasReadableS3() bool`
  - `CurrentBucket() string`
  - `CurrentSettings() PublicSettings`
  - `PutObject(ctx context.Context, key string, r io.Reader, opts PutOptions) (ObjectRef, int64, error)`
  - `OpenObject(ctx context.Context, ref ObjectRef) (io.ReadCloser, error)`
  - `HeadObject(ctx context.Context, ref ObjectRef) (HeadResult, error)`
  - `DeleteObject(ctx context.Context, ref ObjectRef) error`
  - `DeletePrefix(ctx context.Context, refPrefix ObjectRef) (int, error)`
  - `PresignUpload(ctx context.Context, key string, opts PresignOptions) (string, time.Time, error)`
  - `CreateMultipart(ctx context.Context, key string, opts PresignOptions) (string, error)`
  - `PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, ttl time.Duration) (string, error)`
  - `CompleteMultipart(ctx context.Context, key, uploadID string, parts []CompletedPart) error`
  - `AbortMultipart(ctx context.Context, key, uploadID string) error`
  - `SignDownloadURL(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error)`
  - `PresignOriginGet(ctx context.Context, ref ObjectRef, opts PresignOptions) (string, time.Time, error)`
  - `TestConnection(ctx context.Context, candidate SettingsInput) (*TestResult, error)`
  - `SaveSettings(ctx context.Context, input SettingsInput, updatedBy *uuid.UUID) (*PublicSettings, error)`
  - `Reload(ctx context.Context) error`
  - `UsageSummary(ctx context.Context) (map[string]int64, error)`
  - `StartSyncLoop(ctx context.Context)` (Redis pub/sub + 30s DB `updated_at` polling)
- Keep existing `ObjectStore` + `LocalDiskStore` + `SignAttachment`/`VerifyAttachmentSignature` intact in `storage.go`.

### B. REST API Endpoints
- Admin Storage (`RequireSystemOwner`, mutations/test also `RequireSessionOnly`):
  - `GET /api/v1/admin/storage/settings` -> `{ settings, effective_mode, signing_secret_persistent, usage: Record<string, number> }`
  - `PATCH /api/v1/admin/storage/settings` -> body `SettingsInput` (with `force?: boolean`, `clear_access_key?: boolean`, `clear_secret_key?: boolean`, `clear_cdn_auth_key?: boolean`) -> `{ settings, effective_mode, signing_secret_persistent, usage }`
  - `POST /api/v1/admin/storage/test` -> body `SettingsInput` -> `{ ok, bucket_reachable, put_head_delete_ok, edgeone_sample_url, latency_ms, error }`
  - `POST /api/v1/admin/storage/migrate-local` -> body `{ dry_run?: boolean, delete_local?: boolean }` -> `{ started, status, total, migrated, skipped, failed, errors }` (and `GET` for status)
- Workspace-shared Compute Bundles:
  - `GET /api/v1/workspaces/{wsId}/compute/bundles` (optional `?node_id=` merges `node_cached` for that node) -> `{ bundles: BundleDTO[], s3_enabled: boolean }`
  - `POST /api/v1/workspaces/{wsId}/compute/bundles/init` -> `{ filename, size_bytes, sha256, content_type? }` -> `{ bundle: BundleDTO, mode: "single"|"multipart", upload_url?, upload_id?, part_size?, parts?: [{part_number, upload_url}], expires_at }`
  - `POST /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}/complete` -> `{ parts?: [{part_number, etag}] }` -> `BundleDTO`
  - `DELETE /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}` -> `{ deleted: true, id }`
- Compute Job Archive Retry:
  - `POST /api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/archive/retry` -> `{ status }`

### C. WebSocket Protocol (Go Server <-> Rust `compute-agent`)
- `compute.capabilities`: add optional boolean `s3_transfer` (`json:"s3_transfer,omitempty"`).
- `compute.job_dispatch`: add optional `bundle_download_url` (`json:"bundle_download_url,omitempty"`), `bundle_sha256`, `bundle_filename`, `max_archive_files`.
- `compute.job_finished`: add optional `artifacts_manifest: [{path, size_bytes, mime_type, sha256}]` and `artifacts_manifest_truncated: bool`.
- Server -> Agent: `compute.archive_artifacts`:
  `{ job_id, batch_index, total_batches, files: [{ rel_path, upload_url, size_bytes, content_type, content_disposition }] }`
- Agent -> Server: `compute.artifacts_archive_progress`:
  `{ job_id, uploaded_files, total_files, uploaded_bytes, total_bytes }`
- Agent -> Server: `compute.archive_artifacts_ack`:
  `{ job_id, batch_index, ok, uploaded_files, error, failed_files: [{ rel_path, error }] }`

---

## Task Breakdown & Swarm Ownership

### Track 1: `storage-core` (Phase 1, Go, `workspace:"share"`)
- **Files**: `backend/go.mod`, `backend/go.sum`, `backend/internal/db/migrations/0015_s3_storage.{up,down}.sql`, `backend/internal/db/tables.go`, `backend/internal/config/config.go`, `backend/internal/storage/*`
- **Deliverables**:
  1. Migration `0015_s3_storage` (up/down) + register `storage_settings` in `db.ApplicationTables` + `INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT` in `config.go`.
  2. Complete `backend/internal/storage` package (`types.go`, `driver.go`, `local_driver.go`, `keys.go`, `edgeone.go`, `s3_store.go`, `settings.go`, `manager.go`, `migrate.go`) with full unit tests (`keys_test.go`, `edgeone_test.go`, `settings_test.go`, `manager_test.go`, `s3_store_test.go`).
  3. Commits:
     - `feat(db): add 0015_s3_storage migration and register storage_settings`
     - `feat(storage): add extensible S3/COS storage module with EdgeOne signer and hot-switch manager`
- **Verify**: `cd backend; go vet ./internal/storage/... ./internal/db/... ./internal/config/...; go test -race -count=1 ./internal/storage/... ./internal/db/... ./internal/config/...`

### Track 2: `rust-agent` (Phase 1, Rust, `workspace:"share"`)
- **Files**: `agent/crates/compute-agent/src/{files.rs, executor.rs, ws_client.rs, config.rs, lib.rs}` (+ `agent/crates/agent-common/src/protocol.rs` if shared structs live there), Rust tests.
- **Deliverables**:
  1. Advertise `s3_transfer: true` in `compute.capabilities`.
  2. Handle `bundle_download_url` in `compute.job_dispatch`: cache lookup by `(workspace_id, bundle_id)` + SHA-256 verification; if miss, stream download via `reqwest` (redirects disabled, size cap, SHA-256 check, atomic rename into cache) then extract.
  3. On `job_finished`, scan `outputs/` (reject symlinks, special files, traversal), compute manifest capped at `max_archive_files` (setting `artifacts_manifest_truncated: true` if exceeded).
  4. Handle `compute.archive_artifacts`: upload files via presigned PUT (concurrency 3, retry 3x exponential backoff, redirects disabled, verify file size unchanged during read), emit `compute.artifacts_archive_progress` and `compute.archive_artifacts_ack`.
  5. Commit: `feat(compute-agent): support S3 presigned bundle downloads and artifact auto-archiving`
- **Verify**: `cargo test --manifest-path agent/Cargo.toml --workspace`

### Track 3: `frontend-s3` (Phase 1, React/TS, `workspace:"share"`)
- **Files**: `frontend/src/types/api.ts`, `frontend/src/features/settings/workspace/StorageSection.tsx`, `frontend/src/features/settings/WorkspaceSettingsPage.tsx`, `frontend/src/features/compute/{api.ts, types.ts, SubmitJobModal.tsx, JobDetailDrawer.tsx, ArtifactBrowser.tsx, ComputeNodeCard.tsx}`, `frontend/src/i18n/locales/{en,zh-CN}/{settings,compute}.json`, tests.
- **Deliverables**:
  1. System-admin `StorageSection` tab in `WorkspaceSettingsPage` (visible only when `is_system_admin === true`), matching `SettingsComponents.tsx` minimal style: provider/endpoint/region/bucket/key_prefix/force_path_style, masked secrets (blank keeps existing, clear toggle), EdgeOne domain + auth mode (`edgeone_type_a|edgeone_type_d|presigned_s3`) + TTLs, compute archive toggles/limits/retention, live usage stats, `signing_secret_persistent` warning, Test / Save & Hot-Switch / Migrate Local Attachments controls, collapsible COS CORS & lifecycle tip.
  2. Compute direct bundle upload helper (`init` -> XHR PUT single or concurrent 3-part multipart with progress & cancel -> `complete`, fallback to legacy upload when `s3_enabled = false`), shared workspace bundle selector, storage badges (`COS` / `node_cached` / `pending`).
  3. Job detail & `ArtifactBrowser` archive status badge (`archived` / `pending` / `uploading` / `skipped_limit` / `failed` + Retry button), allow browsing/downloading archived S3 outputs when node is offline or deleted (`node_id === null`, displaying `node_name_snapshot`).
  4. Symmetric `en`/`zh-CN` i18n keys.
  5. Commits:
     - `feat(frontend/settings): add system-admin COS/EdgeOne storage configuration panel`
     - `feat(frontend/compute): support S3 direct bundle uploads and archived artifact views`
- **Verify**: `cd frontend; pnpm typecheck; pnpm test; pnpm build`

### Track 4: `backend-attach-admin` (Phase 2 — after `storage-core` merged to `master`, `workspace:"share"`)
- **Files**: `backend/internal/modules/attachment/*`, `backend/internal/modules/admin/{storage.go, handler.go}`, `backend/internal/modules/{issue,page,project,workspace}/handler.go`, `backend/internal/backup/backup.go`, `backend/internal/router/router.go`, `backend/cmd/infoflow/main.go`.
- **Deliverables**:
  1. Attachment module uses `storage.Service`: category classification (`attachments/{category}/...`), upload sets safe `Content-Type` / `Content-Disposition` metadata for active markup types, `Sign` returns EdgeOne URL (or legacy HMAC for `local`), `Download` 302-redirects S3 records, `Delete` and issue/page/project/workspace cascades route per `(storage_backend, storage_bucket, storage_key)`.
  2. `workspace.Delete` collects pre-delete S3 attachment keys, S3 bundle keys, S3 job prefixes, plus exact fallback prefixes (`attachments/{category}/{wsId}/`, `compute/bundles/{wsId}/`, `compute/outputs/{wsId}/`) and deletes asynchronously with retries after commit.
  3. Admin storage API (`/api/v1/admin/storage/{settings,test,migrate-local}`) with `RequireSystemOwner` + `RequireSessionOnly` on mutations/tests, plus `infoflow migrate-storage` CLI subcommand (`--dry-run`, `--delete-local`, `--concurrency`).
  4. `backup.go` keeps local `UploadDir` archive behavior and adds explicit manifest note/count when external S3 objects exist.
  5. Wire `storage.DynamicManager` (with Redis Pub/Sub + 30s polling + `UsageProvider` registrations) in `main.go` and register all new routes (including compute S3 bundle & retry routes) in `router.go`.
  6. Commits:
     - `feat(attachment): integrate storage.Service with category keys and EdgeOne signing`
     - `feat(admin/storage): add hot-switchable storage settings API, migration, and backup notice`
- **Verify**: `cd backend; go vet ./...; go test -race -count=1 ./internal/modules/attachment/... ./internal/modules/admin/... ./internal/backup/... ./internal/router/...`

### Track 5: `backend-compute` (Phase 2 — parallel with Track 4 after `storage-core` merged, `workspace:"share"`)
- **Files**: `backend/internal/modules/node/types.go` (`ComputeCapabilities.S3Transfer`), `backend/internal/modules/node/handler.go` (if `DeleteNode` needs `node_name_snapshot` check), `backend/internal/modules/compute/*` (`handler.go`, `types.go`, `transfers.go`, `jobs.go`, `scheduler.go`, `artifacts.go`, `s3_bundles.go`, `s3_archive.go` + tests).
- **Deliverables**:
  1. Register `compute_bundles` and `compute_outputs` `UsageProvider`s.
  2. Workspace-shared S3 bundle endpoints (`ListWorkspaceBundles`, `InitS3Bundle`, `CompleteS3Bundle`, `DeleteS3Bundle`), `queryWorkspaceUsedBytes` excluding `s3_stored` bundles & `s3` archived outputs.
  3. `validateBundleForJob` accepts `s3_stored` (`upload_status = 'ready'`) workspace-wide; `scheduler.go` rejects dispatch to agents lacking `s3_transfer: true` with upgrade error and signs `bundle_download_url` (`PresignOriginGet`) for capable agents.
  4. `archive_artifacts` two-phase flow: handle `job_finished` manifest/limits/capability gate, dispatch batched presigned PUT commands, handle `artifacts_archive_progress` & `archive_artifacts_ack` with `HeadObject` verification, `RetryArtifactArchive` endpoint.
  5. Manifest-backed `ListArtifacts` (zero RPC), S3-backed `PreviewArtifact` (EdgeOne redirect for images, backend-proxied `sandbox` CSP for text <= 2 MiB), `DownloadArtifact` (EdgeOne 302 attachment), `DownloadArtifactArchive` (stream zip from COS when node offline/deleted).
  6. Hourly sweeper: expire stale `pending` bundles (`upload_url_ttl_sec + 30m`), fail stale `pending`/`uploading` archives (>2h), delete expired `s3_stored` bundles & `s3` archived outputs when `retention_days > 0`.
  7. Handle nullable `node_id` cleanly across `compute` queries/DTOs/RBAC (`node_name_snapshot` preserved after `DeleteNode`).
  8. Commit: `feat(compute): add workspace-shared S3 bundles and automatic output archiving`
- **Verify**: `cd backend; go vet ./internal/modules/compute/... ./internal/modules/node/...; go test -race -count=1 ./internal/modules/compute/... ./internal/modules/node/...`

### Track 6: `verifier` (Independent QA, `workspace:"inherit"`)
- Reviews diffs from each track against the spec, `AGENTS.md`, and cross-layer contracts (Go <-> Rust <-> Frontend field names, i18n key symmetry, SSRF/CSRF/PAT guards).
- Runs full verification gates once merged to `master`:
  - `cd backend; go vet ./...; go test -race -count=1 ./...`
  - `cargo test --manifest-path agent/Cargo.toml --workspace`
  - `cd frontend; pnpm typecheck; pnpm test; pnpm build`
  - `python3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v`
