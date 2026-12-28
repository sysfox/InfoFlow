# InfoFlow Core — Design Document

- **Date:** 2026-12-29
- **Branch:** `master` (orphan branch; original Plane history preserved on `plane-master` and `preview`)
- **License:** MIT (clean-room implementation; zero code copied from Plane's AGPL-3.0 codebase)

## 1. Intent & Why

Build **InfoFlow**, a lean, fast, self-hostable team collaboration board inspired by modern issue-tracking workflows (Linear / Plane), rewritten cleanly from scratch so that:

1. **Frontend and backend deploy independently** (pure static SPA + stateless API binary).
2. **Backend can optionally embed the frontend** into a single self-contained binary (`-tags embed_ui`).
3. **Backend resource footprint stays minimal** (Go static binary, target ~15–25 MB RSS idle, zero CGO, no Celery/RabbitMQ/Node runtime in production).
4. **PostgreSQL + Redis** serve as the durable data store and cache/session/Pub/Sub backbone.

## 2. Goals, Non-Goals & Anti-Goals

### Goals (Core Edition)
- Complete core collaboration workflow: **Workspaces → Projects → States & Labels → Issues (Kanban, List, Table views) → Cycles (Sprints) → Modules → Markdown Pages → Comments & Activity Log → Search → Attachments**.
- **Members, Invites & RBAC**: Workspace roles (`owner`, `admin`, `member`, `guest`) and project membership with scoped authorization checks.
- **Auth & API Tokens**: First-run owner bootstrap, email/password login, optional open registration toggle, dual Cookie + Bearer session auth, and Personal API Tokens (`if_pat_...`).
- **Lightweight Realtime**: SSE (`/api/v1/workspaces/:wsId/events`) backed by Redis Pub/Sub so board/issue updates fan out smoothly across one or multiple backend replicas.
- **Dual Deployment**: API-only binary, standalone static `frontend/dist`, and optional embedded-UI single binary.
- **Clean Multi-Agent Development**: Strict module boundaries and atomic commits (one feature per commit).

### Non-Goals (Out of Scope for Core v1)
- Separate `admin` super-console app or unauthenticated public `space` portal.
- Real-time CRDT collaborative text editing (Yjs / Hocuspocus).
- External OAuth/SSO providers, SMTP email server integration (invites generate shareable copyable links in-app).
- Jira/GitHub importers/exporters, webhook delivery workers, advanced analytics/BI dashboards, sub-task dependency Gantt engines.
- Separate background worker queues (Celery/RabbitMQ/Kafka).

### Anti-Goals
- Copying code or assets from Plane (`AGPL-3.0`).
- Requiring Node.js or a heavy JVM/Python runtime in production.
- Shipping a bloated microservice topology for a core collaboration tool.

## 3. Approaches Considered

| Approach | Summary | Trade-offs | Decision |
| :--- | :--- | :--- | :--- |
| **Go + PostgreSQL + Redis** | `Go 1.26` (`chi/v5`, `pgx/v5`, `go-redis/v9`), `-tags embed_ui` for optional `go:embed` SPA | ~15–25 MB RSS idle (small next to PG+Redis's ~80–200 MB), 1–3s compile time, zero-CGO static binary, fastest multi-agent iteration, mature PG/Redis ecosystem | **Chosen** |
| **Rust + PostgreSQL + Redis** | `Rust 1.97` (`axum`, `sqlx`, `redis-rs`), `--features embed-ui` | ~6–12 MB RSS idle and compile-time SQL verification, but 1–3 min cold builds and heavy parallel build disk/CPU overhead | Not chosen (marginal RAM gain vs PG+Redis overhead) |
| **Go/Rust + SQLite** | Single-file SQLite, no external DB/cache | Lowest total ops footprint, but does not match user's explicit preference for PostgreSQL + Redis and multi-instance Pub/Sub scaling | Not chosen (user requested Redis + PG) |

## 4. High-Level Architecture

```text
  [Browser / API Client]
          │
          ├── Mode A (Split):     Nginx / CDN serves frontend/dist  ──(CORS / /api proxy)──┐
          │                                                                                 ▼
          └── Mode B (Embedded):  infoflow (-tags embed_ui) serves SPA + /api/v1 ──► [Go API Server]
                                                                                       ├── PostgreSQL (source of truth + FTS)
                                                                                       ├── Redis (sessions, cache, rate limit, Pub/Sub)
                                                                                       └── Local Disk Storage (pluggable ObjectStore)
```

### Repository Structure

```text
InfoFlow/
├── backend/                     # Go 1.26 module (github.com/infoflow/infoflow/backend)
│   ├── cmd/infoflow/main.go     # CLI/env boot, migrations, HTTP server, graceful shutdown
│   ├── internal/
│   │   ├── config/              # Environment configuration loader & validation
│   │   ├── db/                  # pgxpool + embedded SQL migration runner
│   │   │   └── migrations/      # 0001_init.sql, ... (ordered, immutable)
│   │   ├── redis/               # go-redis/v9 client, cache, rate limiter, Pub/Sub bus
│   │   ├── auth/                # argon2id, session store, PAT, middleware, RBAC helpers
│   │   ├── httpx/               # JSON envelope, error mapping, CORS, CSRF, logging, pagination
│   │   ├── storage/             # ObjectStore interface + local filesystem driver
│   │   ├── realtime/            # SSE broker subscribing to Redis Pub/Sub
│   │   ├── webui/               # embed_disabled.go (!embed_ui) | embed_enabled.go (embed_ui)
│   │   ├── modules/             # One package per domain: model.go, repo.go, service.go, handler.go
│   │   │   ├── system/          # /healthz, /readyz, /api/v1/system/status
│   │   │   ├── auth/            # setup, register, login, logout, me, password change
│   │   │   ├── token/           # Personal API Tokens CRUD
│   │   │   ├── workspace/       # Workspaces, members, invites, accept invite
│   │   │   ├── project/         # Projects, project members, states, labels
│   │   │   ├── issue/           # Issues, filtering, Kanban reorder, comments, activities
│   │   │   ├── cycle/           # Cycles & issue assignment
│   │   │   ├── module/          # Modules & issue assignment
│   │   │   ├── page/            # Markdown Pages (hierarchy via parent_id)
│   │   │   ├── attachment/      # Multipart upload, authenticated download, delete
│   │   │   └── search/          # Unified PostgreSQL search (issues + pages)
│   │   └── router/              # Single HTTP router assembling all modules + optional webui
│   ├── go.mod
│   └── go.sum
├── frontend/                    # React 19 + Vite + TypeScript + Tailwind CSS v4 SPA
│   ├── index.html
│   ├── package.json
│   ├── vite.config.ts           # Dev proxy /api -> http://localhost:8080
│   └── src/
│       ├── api/                 # Typed fetch client, runtime baseURL, SSE client
│       ├── components/          # Reusable UI primitives, layout shell, Command Palette
│       ├── features/            # auth, workspace, project, board, list, table, issue, cycles, modules, pages, settings
│       ├── hooks/               # Auth, realtime invalidation, theme, keyboard shortcuts
│       └── routes/              # React Router v7 client routes
├── deploy/
│   ├── Dockerfile.backend       # Multi-stage (BUILD_EMBED_UI=0|1), CGO_ENABLED=0, alpine/scratch
│   ├── Dockerfile.frontend      # Build frontend/dist -> nginx:alpine
│   ├── docker-compose.yml       # Profiles: dev (pg+redis), split, all-in-one
│   └── nginx.conf               # SPA fallback + optional /api proxy
├── scripts/
│   └── build.ps1                # Helper builds: api, embedded, frontend
├── docs/superpowers/
│   ├── specs/
│   └── plans/
├── .gitignore
├── LICENSE                      # MIT
└── README.md
```

## 5. Data Model (PostgreSQL 16+)

All primary keys are `UUID` generated in Go as **UUIDv7** (time-ordered, B-tree friendly). All timestamps are `TIMESTAMPTZ` in UTC.

### Core Tables
1. **`users`**: `id`, `email` (unique, lowercased), `name`, `password_hash` (`argon2id`), `avatar_color`, `is_active`, `created_at`, `updated_at`.
2. **`workspaces`**: `id`, `name`, `slug` (unique), `description`, `owner_id` (FK users), `created_at`, `updated_at`.
3. **`workspace_members`**: `(workspace_id, user_id)` PK, `role` (`owner|admin|member|guest`), `joined_at`.
4. **`workspace_invites`**: `id`, `workspace_id`, `email` (nullable for reusable open link; required for single-use email invite), `role`, `project_ids` (`UUID[] NOT NULL DEFAULT '{}'`), `token_hash` (unique), `max_uses` (`INT NULL`, `1` for email invites, `NULL` for unlimited open links until expiry), `use_count` (`INT NOT NULL DEFAULT 0`), `invited_by`, `expires_at`, `created_at`.
5. **`api_tokens`**: `id`, `user_id`, `name`, `prefix` (first 10 chars for display), `token_hash` (unique SHA-256), `last_used_at`, `expires_at`, `created_at`.
6. **`projects`**: `id`, `workspace_id`, `name`, `identifier` (uppercase 2–8 chars, unique per workspace, e.g. `INF`), `description`, `icon`, `is_private` (bool default false), `is_archived`, `issue_counter` (int default 0), `created_by`, `created_at`, `updated_at`.
7. **`project_members`**: `(project_id, user_id)` PK, `role` (`admin|member|viewer`), `joined_at`.
8. **`states`**: `id`, `project_id`, `name`, `color`, `state_group` (`backlog|unstarted|started|completed|cancelled`), `position` (text), `is_default` (bool), unique `(project_id, name)`.
   - Auto-seeded on project creation: `Backlog` (`backlog`), `Todo` (`unstarted`, default), `In Progress` (`started`), `Done` (`completed`), `Cancelled` (`cancelled`).
   - Delete rule: forbid deleting the last state in a project (`409 LAST_STATE`). If referenced by issues, require `?target_state_id=<uuid>` to migrate atomically in a transaction; otherwise return `409 STATE_IN_USE`.
9. **`labels`**: `id`, `project_id`, `name`, `color`, unique `(project_id, name)`.
10. **`issues`**: `id`, `workspace_id`, `project_id`, `sequence_id` (int), `identifier` (text, e.g. `INF-12`), `title`, `description` (markdown), `state_id` (FK states), `priority` (`urgent|high|medium|low|none`), `assignee_id` (nullable FK users), `reporter_id` (FK users), `parent_id` (nullable FK issues, `ON DELETE SET NULL`, must match same `project_id`), `position` (text fractional index for ordering within state/column), `start_date` (date nullable), `due_date` (date nullable), `estimate` (smallint nullable), `search_vec` (generated `tsvector`), `created_at`, `updated_at`.
    - Unique `(project_id, sequence_id)` and `(workspace_id, identifier)`.
    - Atomic issue numbering inside transaction: `UPDATE projects SET issue_counter = issue_counter + 1 WHERE id = $1 RETURNING issue_counter, identifier`.
11. **`issue_labels`**: `(issue_id, label_id)` PK.
12. **`issue_comments`**: `id`, `issue_id`, `author_id`, `body` (markdown), `created_at`, `updated_at`.
13. **`issue_activities`**: `id`, `issue_id`, `actor_id`, `action` (text, e.g. `issue.created`, `state.changed`, `assignee.changed`, `priority.changed`, `comment.created`), `field`, `old_value` (jsonb), `new_value` (jsonb), `created_at`.
14. **`cycles`**: `id`, `project_id`, `name`, `description`, `start_date`, `end_date`, `status` (`upcoming|active|completed`), `created_by`, `created_at`, `updated_at`.
15. **`cycle_issues`**: `(cycle_id, issue_id)` PK, `added_at` (M:N allowed to preserve sprint carryover history).
16. **`modules`**: `id`, `project_id`, `name`, `description`, `status` (`planned|in_progress|paused|completed|cancelled`), `lead_id` (nullable FK users), `start_date`, `target_date`, `created_by`, `created_at`, `updated_at`.
17. **`module_issues`**: `(module_id, issue_id)` PK, `added_at`.
18. **`pages`**: `id`, `workspace_id`, `project_id` (nullable for workspace-level pages), `parent_id` (nullable FK pages, `ON DELETE SET NULL`), `title`, `content` (markdown), `is_locked`, `author_id`, `updated_by`, `search_vec` (generated `tsvector`), `created_at`, `updated_at`.
19. **`attachments`**: `id`, `workspace_id`, `project_id` (nullable), `issue_id` (nullable, `ON DELETE SET NULL`), `page_id` (nullable, `ON DELETE SET NULL`), `filename`, `content_type`, `size_bytes`, `storage_key`, `uploaded_by`, `created_at`. Unlinked uploads (`issue_id IS NULL AND page_id IS NULL`) are permitted for inline Markdown paste and linked when saved.

### Fractional Indexing (Kanban Drag-and-Drop)
Use base-62 lexicographical midpoint keys (`position TEXT`) implemented in a small dependency-free helper (`internal/modules/issue/position.go`) with unit tests. Reordering an issue updates **one row** in the common case; if key length exceeds 64 chars, rebalance that column inside a transaction.

### Search Strategy
PostgreSQL `tsvector` with `'simple'` config + `GIN` index for exact/token search, combined with `ILIKE` fallback on `identifier`, `title`, and `description`/`content` so Chinese and mixed CJK/English substrings work reliably without extra extensions.

## 6. Redis Usage & Key Schema

| Purpose | Key Pattern | TTL / Notes |
| :--- | :--- | :--- |
| Sessions | `if:sess:<sha256(token)>` | JSON `{user_id, email, created_at}`, default 7 days (configurable), revoked instantly on logout/password change |
| User session index | `if:user_sess:<user_id>` | Redis Set of session hashes for bulk revocation on password change |
| Metadata cache | `if:cache:proj:<project_id>:meta` | JSON `{project, states, labels}`, 5 min TTL, explicitly invalidated on project/state/label mutations |
| Rate limiting | `if:rl:<bucket>:<key>` | Fixed-window `INCR` + `EXPIRE` (login: 10/min/IP, API: configurable) |
| Realtime events | `if:events:ws:<workspace_id>` | Redis Pub/Sub channel fanning minimal invalidation payloads (`{event_id, type, workspace_id, project_id, entity_id, ts}`) to SSE subscribers |

Every Redis failure during cache reads degrades gracefully to PostgreSQL (logged at `warn`). Auth/rate-limit checks fail closed or return `503` if Redis is unreachable (`/readyz` surfaces Redis health).

### Realtime Scoping & Reconnect Semantics
- Events carry only IDs and event type (never issue titles, descriptions, or member data).
- The SSE broker resolves each subscriber's accessible project IDs (refreshed on `project.*` / `member.*` events) so `guest`s and non-members of private projects never receive events for inaccessible projects.
- On connect or reconnect (including with `Last-Event-ID`), the server emits an initial `event: resync` frame instructing the frontend to refetch active TanStack Query keys. No Redis Streams replay buffer is required in Core v1.

## 7. Security, Auth & RBAC

- **Password hashing**: `argon2id` (`golang.org/x/crypto/argon2`) with per-user random 16-byte salt.
- **Dual authentication**:
  - `infoflow_session` `HttpOnly` cookie (`SameSite=Lax`, `Secure` controlled by `INFOFLOW_COOKIE_SECURE`, optional `Domain` via `INFOFLOW_COOKIE_DOMAIN` for same-site split subdomains like `app.example.com` + `api.example.com`).
  - `Authorization: Bearer <token>` supporting both opaque session tokens (returned in JSON when client sends `X-Auth-Mode: bearer`, for truly cross-site split deployments/CLIs without exposing cookies to JS in default mode) and Personal API Tokens (`if_pat_<random>` stored only as SHA-256 hash).
- **Personal API Token (PAT) privilege boundary**:
  - Auth middleware tags each request principal as `session` or `pat`.
  - PATs inherit the user's normal RBAC permissions on collaboration resources, but are **rejected (`403 SESSION_REQUIRED`)** on sensitive account/workspace administration endpoints: `PATCH /auth/me`, `POST /auth/password`, `POST/DELETE /tokens`, `DELETE /workspaces/:wsId`, `PATCH/DELETE /workspaces/:wsId/members/:userId`, `POST/DELETE /workspaces/:wsId/invites`.
- **CSRF protection**: Cookie-authenticated mutating requests (`POST`, `PUT`, `PATCH`, `DELETE`) verify either `Origin` matches an allowed origin/host or presence of `X-Requested-With: InfoFlow`. Bearer-authenticated requests bypass CSRF.
- **First-run bootstrap & registration**:
  - `GET /api/v1/system/status` reports `{ initialized, registration_open, ui_embedded }`, where `registration_open` comes strictly from `INFOFLOW_ALLOW_REGISTRATION`.
  - `POST /api/v1/auth/setup` acquires a PostgreSQL transaction + advisory lock (`pg_advisory_xact_lock`), succeeds **only if** `users` count is `0`, creates the initial owner user + optional initial workspace, and issues a session.
- **Invite onboarding**:
  - Valid invite tokens allow unauthenticated invitees to preview (`GET /invites/:token`) and register + join atomically (`POST /invites/:token/accept`) even when `INFOFLOW_ALLOW_REGISTRATION=false`.
  - Email-bound invites enforce case-insensitive email match and `max_uses = 1`; open links (`email IS NULL`) are reusable until `expires_at` or deletion. Invites may carry `project_ids` to auto-assign projects upon acceptance (essential for `guest`s).
- **Workspace & Project RBAC matrix**:
  - Workspace `owner`: full control including deleting workspace and managing all roles; implicit `admin` access to all projects (including private ones).
  - Workspace `admin`: manage projects, invites, and non-owner members; implicit `admin` access to all projects (including private ones).
  - Workspace `member`: create projects, read/edit workspace-level pages (`project_id IS NULL`), implicit `member` access to non-private projects (unless overridden by a `project_members` row such as `viewer` or `admin`), and explicit access only to `is_private` projects.
  - Workspace `guest`: **strictly read-only** across explicitly assigned `project_members` projects only; cannot access workspace-level pages or unassigned projects.
  - Project `admin` (who is a workspace `member`): can manage that project's states, labels, settings, and project members; only workspace `owner`/`admin` can delete a project.
  - Deleting or mutating across workspace/project boundaries returns `404` or `403` (never leaks existence).
- **File uploads & attachments**:
  - Core v1 uses `LocalDiskStore` behind the `ObjectStore` interface (multi-replica deployments mount a shared POSIX volume; S3 driver deferred post-v1).
  - Size cap (`INFOFLOW_MAX_UPLOAD_MB`, default 20 MB), server-generated UUID storage keys (never trust client filenames), `Content-Disposition: attachment` for non-image downloads, `X-Content-Type-Options: nosniff`.
  - `GET`/`DELETE /attachments/:attachmentId` enforces **project-level RBAC** when linked to a project/issue/page, or workspace member access (and uploader ownership for delete) when unlinked.
  - Inline Markdown image rendering works across split cross-site deployments via optional short-lived HMAC-signed query tokens (`POST /attachments/:attachmentId/sign` → `?exp=...&sig=...`, signed with `INFOFLOW_SIGNING_SECRET`, auto-generated if unset in single-instance dev).

## 8. API Contract (`/api/v1`)

### Conventions
- Success: `200`/`201` `{ "data": <payload> }`, or `{ "data": [...], "meta": { "total", "limit", "offset" } }` for paginated lists; `204` empty body for deletes where convenient.
- Error: `{ "error": { "code": "UPPER_SNAKE_CASE", "message": "human readable", "details": {} } }`.
- Every endpoint scopes resources by `workspaceId` / `projectId` and verifies membership.

### Endpoints Overview
- **System**: `GET /healthz`, `GET /readyz`, `GET /api/v1/system/status`
- **Auth**: `POST /auth/setup`, `POST /auth/register`, `POST /auth/login`, `POST /auth/logout`, `GET /auth/me`, `PATCH /auth/me`, `POST /auth/password`
- **Tokens**: `GET /tokens`, `POST /tokens`, `DELETE /tokens/:tokenId`
- **Workspaces**: `GET /workspaces`, `POST /workspaces`, `GET /workspaces/:wsId`, `PATCH /workspaces/:wsId`, `DELETE /workspaces/:wsId`
- **Members & Invites**: `GET /workspaces/:wsId/members`, `PATCH /workspaces/:wsId/members/:userId`, `DELETE /workspaces/:wsId/members/:userId`, `GET /workspaces/:wsId/invites`, `POST /workspaces/:wsId/invites`, `DELETE /workspaces/:wsId/invites/:inviteId`, `GET /invites/:token` (public preview), `POST /invites/:token/accept` (supports authenticated accept OR unauthenticated signup+accept)
- **Projects**: `GET /workspaces/:wsId/projects`, `POST /workspaces/:wsId/projects`, `GET /workspaces/:wsId/projects/:projId`, `PATCH /workspaces/:wsId/projects/:projId`, `DELETE /workspaces/:wsId/projects/:projId`
- **Project Members, States & Labels**:
  - `GET/POST /workspaces/:wsId/projects/:projId/members`, `PATCH/DELETE .../members/:userId`
  - `GET/POST /workspaces/:wsId/projects/:projId/states`, `PATCH/DELETE .../states/:stateId`
  - `GET/POST /workspaces/:wsId/projects/:projId/labels`, `PATCH/DELETE .../labels/:labelId`
- **Issues, Comments & Activities**:
  - `GET /workspaces/:wsId/projects/:projId/issues` (filters: `state_id`, `priority`, `assignee_id`, `label_id`, `cycle_id`, `module_id`, `q`, `parent_id`, `sort`, `limit`, `offset`)
  - `POST /workspaces/:wsId/projects/:projId/issues`
  - `GET/PATCH/DELETE /workspaces/:wsId/projects/:projId/issues/:issueId`
  - `POST /workspaces/:wsId/projects/:projId/issues/:issueId/move` (atomic state + fractional `position` reorder)
  - `GET/POST /workspaces/:wsId/projects/:projId/issues/:issueId/comments`, `PATCH/DELETE .../comments/:commentId`
  - `GET /workspaces/:wsId/projects/:projId/issues/:issueId/activities`
- **Cycles**:
  - `GET/POST /workspaces/:wsId/projects/:projId/cycles`
  - `GET/PATCH/DELETE /workspaces/:wsId/projects/:projId/cycles/:cycleId`
  - `POST/DELETE /workspaces/:wsId/projects/:projId/cycles/:cycleId/issues/:issueId`
- **Modules**:
  - `GET/POST /workspaces/:wsId/projects/:projId/modules`
  - `GET/PATCH/DELETE /workspaces/:wsId/projects/:projId/modules/:moduleId`
  - `POST/DELETE /workspaces/:wsId/projects/:projId/modules/:moduleId/issues/:issueId`
- **Pages**:
  - `GET/POST /workspaces/:wsId/pages` (optional `?project_id=`)
  - `GET/PATCH/DELETE /workspaces/:wsId/pages/:pageId`
- **Attachments**:
  - `POST /workspaces/:wsId/attachments` (multipart; optional `project_id`, `issue_id`, `page_id`)
  - `POST /workspaces/:wsId/attachments/:attachmentId/sign` (short-lived HMAC signed URL for cross-site `<img>` tags)
  - `GET /workspaces/:wsId/attachments/:attachmentId` (authenticated or valid signed query download)
  - `DELETE /workspaces/:wsId/attachments/:attachmentId`
- **Search**: `GET /workspaces/:wsId/search?q=<query>&project_id=<optional>`
- **Realtime**: `GET /workspaces/:wsId/events` (SSE stream with heartbeat every 20s and `Last-Event-ID` safe reconnect)

## 9. Frontend Architecture (`frontend/`)

- **UI Port Strategy**: Port **Plane's actual visual design system** (`@makeplane/propel` tokens, light/dark themes keyed by `[data-theme="light"|"dark"]`, `Inter` + `IBM Plex Mono` typography, workspace switcher, collapsible left sidebar, project nav, Kanban/List/Table layouts, peek-overview issue drawer, and Power-K command palette) onto a lean React 19 SPA wired directly to InfoFlow's `/api/v1` backend. (This avoids carrying ~3,900 Django/MobX/Hocuspocus-coupled files while faithfully delivering Plane's look & feel.)
- **Licensing Note**: Because `frontend/` consumes `@makeplane/propel` (`AGPL-3.0-only`), the frontend and embedded-UI combined binaries follow `AGPL-3.0-only` terms; `backend/` and `deploy/` remain a clean-room MIT implementation.
- **Stack**: React 19, Vite 6+, TypeScript (strict), Tailwind CSS v4 + `@makeplane/propel/styles`, React Router v7, TanStack Query v5, `@dnd-kit/core` (Kanban drag-and-drop), `lucide-react`, `cmdk`, `react-markdown` + `remark-gfm`.
- **Zero-Coupling API Configuration**:
  ```ts
  const baseUrl =
    (window as { __INFOFLOW_CONFIG__?: { apiBaseUrl?: string } }).__INFOFLOW_CONFIG__?.apiBaseUrl
    ?? import.meta.env.VITE_API_BASE_URL
    ?? "";
  ```
  - Same-origin (embedded binary or Nginx `/api` proxy): `baseUrl === ""` → requests hit `/api/v1/...`.
  - Cross-origin standalone CDN deployment: set `VITE_API_BASE_URL=https://api.example.com` (or inject `window.__INFOFLOW_CONFIG__` at container boot without rebuilding).
- **Core UI Views**:
  - First-run Setup wizard, Login, Register, Invite accept page.
  - App Shell: collapsible left sidebar (workspace switcher, search trigger `Ctrl/Cmd+K`, project list with Issues / Cycles / Modules / Pages / Settings), compact top bar with view switcher, filters, and New Issue trigger.
  - **Issues**: Kanban Board (column grouping by state, smooth drag-and-drop calling `/move`), List View (grouped by state/priority), Table View (dense sortable grid), plus slide-over Issue Detail Drawer (Markdown edit/preview, labels, assignee, priority, dates, estimate, comments, activity feed, attachments, cycle/module links).
  - **Cycles & Modules**: progress bars (done/total), status filters, add/remove issues.
  - **Pages**: nested tree sidebar + split Markdown editor/preview.
  - **Workspace & Project Settings**: members & invite links, states & labels CRUD, Personal API Tokens, theme toggle (Light / Dark / System).
- **Realtime Sync**: Single `fetch`-based SSE stream per active workspace (supports both cookie and `Authorization: Bearer` headers, reconnects with backoff); refetches active queries on `resync` and invalidates matching TanStack Query keys on domain events.

## 10. Configuration & Deployment Modes

| Env Variable | Default | Purpose |
| :--- | :--- | :--- |
| `INFOFLOW_ADDR` | `:8080` | HTTP listen address |
| `INFOFLOW_DATABASE_URL` | *(required)* | PostgreSQL DSN |
| `INFOFLOW_REDIS_URL` | *(required)* | Redis URL (`redis://...`) |
| `INFOFLOW_CORS_ORIGINS` | `""` | Comma-separated allowed origins for split deployment |
| `INFOFLOW_ALLOW_REGISTRATION` | `false` | Allow public self-registration after initial setup |
| `INFOFLOW_COOKIE_SECURE` | `false` | Set `true` behind HTTPS |
| `INFOFLOW_COOKIE_DOMAIN` | `""` | Optional cookie domain for same-site split subdomains (e.g. `.example.com`) |
| `INFOFLOW_SIGNING_SECRET` | *(random per boot)* | HMAC secret for signed attachment URLs (required to match across replicas) |
| `INFOFLOW_SESSION_TTL` | `168h` | Session lifetime |
| `INFOFLOW_UPLOAD_DIR` | `./data/uploads` | Local attachment directory |
| `INFOFLOW_MAX_UPLOAD_MB` | `20` | Max upload file size |
| `INFOFLOW_SERVE_UI` | `true` | Serve embedded UI when compiled with `-tags embed_ui` (set `false` to disable even in embedded build) |
| `INFOFLOW_LOG_LEVEL` | `info` | `debug|info|warn|error` |

### Build Targets
1. **API-only binary**: `cd backend && go build -trimpath -ldflags="-s -w" -o ../dist/infoflow-api ./cmd/infoflow`
2. **Standalone frontend**: `cd frontend && pnpm build` → `frontend/dist/`
3. **All-in-one binary (optional UI embedded)**: copy `frontend/dist` to `backend/internal/webui/dist` and run `go build -tags embed_ui -trimpath -ldflags="-s -w" -o ../dist/infoflow ./cmd/infoflow`

## 11. Git & Multi-Agent Workflow

- **Branch**: All work commits directly to the clean orphan `master` branch (Plane reference remains untouched on `plane-master` and `preview`).
- **Commit policy**: One logical feature per atomic commit (Conventional Commits: `docs:`, `chore:`, `feat(backend):`, `feat(frontend):`, `test:`, `feat(deploy):`).
- **Parallel agents**: Dispatched per independent package/feature slice (e.g., backend scaffold vs frontend scaffold, independent domain modules with non-overlapping paths), integrated and verified (`go test ./...`, `go vet ./...`, `pnpm typecheck`, `pnpm build`) before each commit.

## 12. Left to the Builder

- Exact visual palette tokens (neutral dark/light slate + crisp accent color), spacing, and empty-state illustrations.
- SQL index names, internal helper naming inside module packages, and fixture details in unit tests.
- Minor UX polish (keyboard shortcut hints, toast wording, skeleton loaders).
