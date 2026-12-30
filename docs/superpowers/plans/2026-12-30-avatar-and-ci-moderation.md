# Avatar Storage & Tencent Cloud CI Image Moderation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add user image avatars backed by `storage.Service` (local/COS+EdgeOne) and integrate Tencent Cloud COS Data Infinite (CI) synchronous image moderation for avatars and image attachments.

**Architecture:** Zero new Go dependencies. Extend `backend/internal/storage` with `DomainAvatars`, HMAC avatar signing (`LocalAvatarURLTTL = 24h`), `ResolveAvatarURL`, and a native COS V5-signed XML REST client for `ci-process=sensitive-content-recognition`. Wire `auth` avatar endpoints (`POST/DELETE /auth/me/avatar` under `RequireSessionOnly`, signed `GET /users/{userId}/avatar`), `attachment` moderation (checking both `category == "images"` and magic-byte sniffed MIME), `admin` `test-moderation` endpoint, cross-module `avatar_url` DTOs, and React UI + symmetric i18n.

**Tech Stack:** Go 1.26 (`chi/v5`, `pgx/v5`, stdlib `crypto/hmac`, `crypto/sha1`, `encoding/xml`, `image/png`), PostgreSQL migration `0016`, React 19 + TypeScript + Vite + Vitest + Tailwind CSS v4 + `i18next`.

**Spec:** [2026-12-30-avatar-and-ci-moderation-design.md](../specs/2026-12-30-avatar-and-ci-moderation-design.md)

## Global Constraints

- Zero new Go or npm dependencies (no `cos-go-sdk-v5`).
- Top-level symmetric object key layout: `[{key_prefix}/]avatars/{user_id}/{avatar_id}{ext}` (no `business/` layer).
- Avatars strictly allow only `image/png`, `image/jpeg`, `image/gif`, `image/webp` verified by magic bytes, max `2 MiB` (`2 << 20`). Reject SVG/HTML/XML and claimed/sniffed mismatches.
- `POST /api/v1/auth/me/avatar` and `DELETE /api/v1/auth/me/avatar` MUST sit inside `auth.RequireSessionOnly` (reject PATs).
- `auth.Handler` uses `storage.Service` exclusively for avatars (never falls back to `LocalDiskStore`, which rejects `/`); return `503 STORAGE_NOT_CONFIGURED` when `svc == nil`.
- Official COS CI `Result` values: `0` = normal (allow), `1` = violation (block), `2` = suspect (block when `moderation_block_suspect == true`).
- Always `DeleteObject` immediately if COS moderation rejects or fail-closes after `PutObject`.
- Test moderation probe PNG MUST be `>= 20x20` (`32x32` generated via stdlib `image/png`).
- Never log AK/SK, presigned URLs, or raw `Authorization` headers.
- Symmetric `en` / `zh-CN` i18n keys; minimal UI with no redundant subtitles/notices.
- Windows PowerShell 5.1 shell: use `;` instead of `&&`.

## Review Focus

1. Client uploads a real PNG/JPEG disguised with `Content-Type: text/plain` to `/attachments` — must still trigger CI moderation because magic-byte sniff detects an inline image.
2. User replaces avatar and an attacker/stale tab fetches old signed local avatar URL — must return `403` because `avatar_storage_key` is included in the HMAC input.
3. User's avatar upload passes magic-byte check but COS CI returns `Result=1` (or `Result=2` with `block_suspect=true`, or 500 with `fail_open=false`) — newly uploaded COS object must be deleted and DB must retain the user's previous avatar unchanged.
4. Admin tries to enable `moderation_enabled=true` while `provider='s3'` (non-COS) — save must return `400 STORAGE_INVALID_SETTINGS`.
5. User has a broken/expired `avatar_url` or S3 bucket mismatch on one member in a workspace/issue list — `ResolveAvatarURL` returns `""` (never 500s the list API), and `<Avatar />` falls back to colored initials and retries cleanly when `src` changes.

---

### Task 1: DB Migration `0016` & `backend/internal/storage` (Avatar Keys, Signing, COS CI Moderation)

**Owner:** `storage-core`

**Files:**
- Create: `backend/internal/db/migrations/0016_avatar_and_moderation.up.sql`
- Create: `backend/internal/db/migrations/0016_avatar_and_moderation.down.sql`
- Create: `backend/internal/storage/avatar.go`
- Create: `backend/internal/storage/avatar_test.go`
- Create: `backend/internal/storage/ci_moderation.go`
- Create: `backend/internal/storage/ci_moderation_test.go`
- Modify: `backend/internal/storage/types.go`
- Modify: `backend/internal/storage/keys.go`
- Modify: `backend/internal/storage/settings.go`
- Modify: `backend/internal/storage/manager.go`
- Test: `backend/internal/db/migrate_test.go`

**Interfaces:**
- Produces in package `storage`:
  - `DomainAvatars = "avatars"`
  - `LocalAvatarURLTTL = 24 * time.Hour`
  - `ErrModerationRejected` (`422`, `CONTENT_MODERATION_REJECTED`)
  - `ErrModerationUnavailable` (`503`, `MODERATION_UNAVAILABLE`)
  - `ModerationResult{Allowed bool, Result int, Label string, SubLabel string, Score int, JobID string, Skipped bool}`
  - `ModerationTestResult{OK bool, Result int, Label string, Score int, LatencyMS int64, Error string}`
  - `StoredSettings` + `PublicSettings` + `SettingsInput` fields: `ModerationEnabled`, `ModerationBizType`, `ModerationBlockSuspect`, `ModerationFailOpen`, `ModerationTimeoutSec`
  - `Service` new methods:
    - `ModerationEnabled() bool`
    - `ModerateImage(ctx context.Context, ref ObjectRef) (ModerationResult, error)`
    - `TestModeration(ctx context.Context, candidate *SettingsInput) (*ModerationTestResult, error)`
  - Package helpers:
    - `BuildKey(prefix, KeySpec{Domain: DomainAvatars, ScopeID: userID, ObjectID: avatarID, Ext: ext})` → `[{prefix}/]avatars/{user_id}/{avatar_id}{ext}`
    - `SignAvatar(secret, userID, avatarKey string, exp int64) string`
    - `VerifyAvatar(secret, userID, avatarKey string, exp int64, sig string) bool`
    - `ResolveAvatarURL(ctx context.Context, svc Service, signingSecret string, userID uuid.UUID, backend, bucket, key, contentType string) string`
    - `BuildCOSAuthHeader(secretID, secretKey, method, uriPathname string, queryParams map[string]string, host string, now time.Time) string`

- [ ] **Step 1: Add migration `0016_avatar_and_moderation.{up,down}.sql`** with 5 `storage_settings` columns (`moderation_enabled`, `moderation_biz_type`, `moderation_block_suspect`, `moderation_fail_open`, `moderation_timeout_sec`) and 5 `users` columns (`avatar_storage_backend`, `avatar_storage_bucket`, `avatar_storage_key`, `avatar_content_type`, `avatar_updated_at`). Add assertion in `db/migrate_test.go`.
- [ ] **Step 2: Write unit tests** in `avatar_test.go` and `ci_moderation_test.go` covering:
  - `BuildKey` for `DomainAvatars` (with/without prefix, UUID validation, extension validation).
  - `SignAvatar` / `VerifyAvatar` (valid, expired, wrong key after rotation, tampered sig).
  - `ResolveAvatarURL` (empty, `local` 24h TTL path, `s3` signed EdgeOne/presign URL, `s3` bucket mismatch returns `""`).
  - COS V5 `BuildCOSAuthHeader` deterministic vector test (including `ci-process`, `large-image-detect`, `biz-type` sorting).
  - CI XML parsing (`Result=0` allow, `Result=1` reject 422, `Result=2` block vs allow per `ModerationBlockSuspect`, `<Error>` XML fail-closed 503 vs fail-open warn+allow, >1 MiB body capped).
  - `TestModeration` uploads a `>= 20x20` (`32x32`) PNG, calls CI endpoint, deletes temp key on both success and failure.
  - Settings validation: `moderation_enabled=true` with `provider="s3"` returns `400 STORAGE_INVALID_SETTINGS`; invalid `moderation_biz_type` or `moderation_timeout_sec` outside `[1,30]` returns `400`.
- [ ] **Step 3: Implement** `avatar.go`, `ci_moderation.go`, and updates to `types.go`, `keys.go`, `settings.go`, `manager.go` (reusing `DynamicManager`'s SSRF-safe HTTPClient, atomic snapshot, and keeping `storage.go` untouched).
- [ ] **Step 4: Run** `cd backend; go test -race -count=1 ./internal/db/... ./internal/storage/...` → PASS.
- [ ] **Step 5: Report `[done]`** on board (coordinator commits Task 1 separately).

---

### Task 2: `auth` Avatars, `attachment` Moderation, `admin` Test Endpoint, `router` Wiring

**Owner:** `backend-attach-admin` (starts after Task 1 `[done]`)

**Files:**
- Modify: `backend/internal/modules/auth/handler.go` (add `.WithStorageService`, `.WithSigningSecret`, `"avatars"` UsageProvider, `User.AvatarURL`, `UploadAvatar`, `DeleteAvatar`, `ServeAvatar`)
- Create: `backend/internal/modules/auth/avatar.go`
- Create: `backend/internal/modules/auth/avatar_test.go`
- Modify: `backend/internal/modules/attachment/handler.go` (trigger CI moderation when S3 & `(category == CategoryImages || IsSafeInlineImage(sniffedMIME))`)
- Modify: `backend/internal/modules/attachment/handler_test.go` (add moderation pass/reject/fail-closed/fail-open/spoofed-MIME tests)
- Modify: `backend/internal/modules/admin/storage.go` (add `TestModeration` handler)
- Modify: `backend/internal/modules/admin/storage_test.go` (auth + PAT rejection + non-COS validation + `avatars` usage)
- Modify: `backend/internal/router/router.go` (mount `POST/DELETE /api/v1/auth/me/avatar` under `RequireSessionOnly`, `GET /api/v1/users/{userId}/avatar` public signed, `POST /api/v1/admin/storage/test-moderation` under system-admin + `RequireSessionOnly`, wire `StorageService` + `SigningSecret`)

**Interfaces:**
- Consumes: Task 1's `storage.Service` methods, `DomainAvatars`, `SignAvatar`, `VerifyAvatar`, `ResolveAvatarURL`, `ErrModerationRejected`, `ErrModerationUnavailable`.
- Produces:
  - `POST /api/v1/auth/me/avatar` (`RequireSessionOnly`, max `2 MiB`, multipart `file`) → `200 User` with `avatar_url`
  - `DELETE /api/v1/auth/me/avatar` (`RequireSessionOnly`) → `200 User` with `avatar_url: ""`
  - `GET /api/v1/users/{userId}/avatar?exp=<unix>&sig=<hmac>` → `200` image (local) or `302` (S3) or `403`
  - `POST /api/v1/admin/storage/test-moderation` (`RequireSessionOnly` + `is_system_admin`) → `200 ModerationTestResult`

- [ ] **Step 1: Write unit tests** covering avatar upload (valid PNG/JPEG/WEBP/GIF, reject SVG/HTML/spoofed MIME/>2 MiB, `svc == nil` returns 503, moderation reject deletes object & preserves old avatar, replace deletes old object, delete clears DB & removes object), `ServeAvatar` signature checks (valid, expired, tampered, rotated key returns 403), `attachment` moderation (normal, reject deletes object + 422, fail-closed 503, fail-open allow, PNG disguised as `text/plain` still moderated), and `admin` `test-moderation` RBAC/PAT rejection.
- [ ] **Step 2: Implement** `auth/avatar.go`, `auth/handler.go`, `attachment/handler.go`, `admin/storage.go`, and `router/router.go` wiring (also pass `.WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)` to `workspace`, `project`, `issue`, `module`, `page`, `compute` in `router.go` matching Task 3's setter signatures — coordinate exact setter name `.WithSigningSecret(secret string)`!).
- [ ] **Step 3: Run** `cd backend; go test -race -count=1 ./internal/modules/auth/... ./internal/modules/attachment/... ./internal/modules/admin/... ./internal/router/...` → PASS.
- [ ] **Step 4: Report `[done]`** on board (coordinator commits Task 2).

---

### Task 3: Cross-Module User DTO `avatar_url` Population

**Owner:** `backend-compute` (starts after Task 1 `[done]`)

**Files:**
- Modify: `backend/internal/modules/workspace/handler.go` (+ tests)
- Modify: `backend/internal/modules/project/handler.go` (+ tests)
- Modify: `backend/internal/modules/issue/types.go`, `backend/internal/modules/issue/handler.go` (+ any comment/activity SQL files returning `avatar_color`, + tests)
- Modify: `backend/internal/modules/module/handler.go` (+ tests)
- Modify: `backend/internal/modules/page/handler.go` (+ tests)
- Modify: `backend/internal/modules/compute/types.go`, `backend/internal/modules/compute/members.go`, `backend/internal/modules/compute/handler.go` (+ tests)

**Interfaces:**
- Consumes: `storage.ResolveAvatarURL(ctx, h.svc, h.signingSecret, userID, backend, bucket, key, contentType)`.
- Produces:
  - Consistent `.WithSigningSecret(secret string)` setter on `workspace.Handler`, `project.Handler`, `issue.Handler`, `module.Handler`, `page.Handler`, `compute.Handler` (and `.WithStorageService(svc storage.Service)` on `module.Handler`).
  - `avatar_url` JSON field (`string`, `omitempty` if empty or always string — match `auth.User` `avatar_url` `string`, empty `""` when unset) on every user summary/member/author/lead DTO returned by those modules.

- [ ] **Step 1: Add `.WithSigningSecret` (+ `.WithStorageService` on `module`) and update every SQL query selecting `avatar_color`** to also select `avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type` and populate `AvatarURL` via `storage.ResolveAvatarURL`.
- [ ] **Step 2: Add/update unit tests** verifying `avatar_url` is returned as empty string when unset and properly populated via `storage.ResolveAvatarURL` when set, without breaking existing tests.
- [ ] **Step 3: Run** `cd backend; go test -race -p 2 -count=1 ./internal/modules/workspace/... ./internal/modules/project/... ./internal/modules/issue/... ./internal/modules/module/... ./internal/modules/page/... ./internal/modules/compute/...` → PASS.
- [ ] **Step 4: Report `[done]`** on board.

---

### Task 4: Frontend Avatar Component, Profile Upload, Storage Moderation UI & i18n

**Owner:** `frontend-s3` (starts immediately in parallel with Task 1!)

**Files:**
- Modify: `frontend/src/types/api.ts` (`User`, `WorkspaceMember`, `ProjectMember`, `StorageSettings`, `StorageSettingsInput`, `ModerationTestResult`)
- Modify: `frontend/src/features/issues/types.ts`, `frontend/src/features/compute/types.ts` (add `avatar_url?: string`)
- Modify: `frontend/src/components/ui/Avatar.tsx` (add `src?: string | null`, resolve relative `/` paths via `buildApiUrl`, `failedSrc === src` fallback reset)
- Create: `frontend/src/components/ui/Avatar.test.tsx`
- Modify: `frontend/src/features/settings/workspace/ProfileSection.tsx` (upload/remove avatar controls, 2 MiB + MIME client validation, moderation error handling)
- Create: `frontend/src/features/settings/workspace/ProfileSection.test.tsx`
- Modify: `frontend/src/features/settings/workspace/StorageSection.tsx` (add Tencent Cloud CI moderation sub-section + test button + `"avatars"` in `KNOWN_USAGE_KEYS`)
- Modify: `frontend/src/features/settings/workspace/StorageSection.test.tsx`
- Modify cross-page `<Avatar ... />` call sites to pass `src={...avatar_url}`:
  - `frontend/src/components/layout/AppShell.tsx`
  - `frontend/src/features/issues/TableView.tsx`
  - `frontend/src/features/issues/ListView.tsx`
  - `frontend/src/features/issues/KanbanView.tsx`
  - `frontend/src/features/issues/IssueDetailDrawer.tsx`
  - `frontend/src/features/issues/issueMeta.tsx`
  - `frontend/src/features/modules/ModulesPage.tsx`
  - `frontend/src/features/pages/PagesPage.tsx`
  - `frontend/src/features/settings/workspace/MembersSection.tsx`
  - `frontend/src/features/settings/project/ProjectMembersSection.tsx`
  - `frontend/src/features/compute/ComputeNodeSettingsDrawer.tsx`
- Modify: `frontend/src/i18n/locales/en/settings.json` & `frontend/src/i18n/locales/zh-CN/settings.json`

- [ ] **Step 1: Update types and `<Avatar />`** with `src?: string | null` + `buildApiUrl` for relative `/api/...` URLs + `failedSrc === src` fallback.
- [ ] **Step 2: Update `ProfileSection.tsx`** with compact upload/remove buttons (hidden file input `accept="image/png,image/jpeg,image/webp,image/gif"`), `POST /api/v1/auth/me/avatar` & `DELETE /api/v1/auth/me/avatar`, `CONTENT_MODERATION_REJECTED` / `MODERATION_UNAVAILABLE` i18n messages, query cache updates.
- [ ] **Step 3: Update `StorageSection.tsx`** with CI moderation fields (`moderation_enabled`, `moderation_biz_type`, `moderation_block_suspect`, `moderation_fail_open`, `moderation_timeout_sec`), `POST /api/v1/admin/storage/test-moderation` button/result display, and `"avatars"` in `KNOWN_USAGE_KEYS`.
- [ ] **Step 4: Wire `src={...avatar_url}`** across all 11 caller components + symmetric `en`/`zh-CN` i18n keys.
- [ ] **Step 5: Write tests** (`Avatar.test.tsx`, `ProfileSection.test.tsx`, extend `StorageSection.test.tsx`).
- [ ] **Step 6: Run** `cd frontend; pnpm typecheck; pnpm test; pnpm build` → PASS.
- [ ] **Step 7: Report `[done]`** on board.

---

### Task 5: Full Verification & Sequential Feature Commits

**Owner:** `verifier` + `coordinator`

- [ ] `verifier` audits diffs across Tasks 1–4 against spec & `AGENTS.md` (zero new deps, `RequireSessionOnly`, magic-byte moderation check, `DeleteObject` on reject, symmetric i18n, zero hardcoded secrets).
- [ ] `verifier` runs:
  - `cd backend; go vet ./...; go test -race -p 2 -count=1 ./...; go build ./cmd/infoflow/...`
  - `cd frontend; pnpm typecheck; pnpm test; pnpm build`
  - `py -3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v`
- [ ] `coordinator` commits cleanly in separate conventional commits:
  1. `docs(storage): add avatar and COS CI moderation design spec and plan`
  2. `feat(storage): add avatar key/signing helpers and COS CI image moderation`
  3. `feat(auth,attachment,admin): wire avatar endpoints, CI image moderation, and probe API`
  4. `feat(api): expose signed avatar_url across user DTOs`
  5. `feat(frontend): add avatar upload/display and COS CI moderation settings UI`
