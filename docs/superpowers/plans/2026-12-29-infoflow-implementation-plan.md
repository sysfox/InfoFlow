# InfoFlow Core Implementation Plan

**Branch:** `master` (orphan branch; Plane history preserved on `plane-master` and `preview`)  
**Policy:** One logical feature per atomic commit. Parallel subagents operate on disjoint directories and never commit or edit shared router files directly.

## Phase 1 — Foundation (Sequential)
1. `docs: add InfoFlow core design spec` *(done)*
2. `chore: add gitignore, dual license overview, and implementation plan`
3. `feat(backend): scaffold Go core runtime (config, UUIDv7, PG migrations, Redis, httpx, storage, webui embed, system health)`
4. `feat(backend): add auth sessions, argon2id, PAT, RBAC, and SSE realtime broker`

## Phase 2 — Backend Domain Modules (Parallel Subagents → One Commit per Module)
- Subagent A: `backend/internal/modules/auth/` + `backend/internal/modules/token/`
- Subagent B: `backend/internal/modules/workspace/` + `backend/internal/modules/project/`
- Subagent C: `backend/internal/modules/issue/` (with base-62 fractional indexing + unit tests)
- Subagent D: `backend/internal/modules/{cycle,module,page,attachment,search}/`
- Integration commit sequence:
  - `feat(backend): add auth and personal API token modules`
  - `feat(backend): add workspace, invite, project, state, and label modules`
  - `feat(backend): add issues, fractional reorder, comments, and activities`
  - `feat(backend): add cycles, modules, pages, attachments, and search`
  - `feat(backend): wire HTTP router and server entrypoint`

## Phase 3 — Frontend UI Port (Plane Design System via `@makeplane/propel`)
- Wave 3A: `feat(frontend): scaffold SPA with Plane design tokens, API/SSE clients, auth, and app shell`
- Wave 3B (Parallel Subagents):
  - Issues (Kanban drag-and-drop, List, Table, filters, Create Modal, Peek-Overview Drawer with Markdown/comments/activity/attachments)
  - Cycles, Modules, Pages (nested tree + Markdown editor/preview), Power-K Command Palette (`Ctrl/Cmd+K`)
  - Workspace & Project Settings (members, invite links, states/labels with safe migration delete, PATs, profile/password, theme toggle)
- Commits: one per feature slice after `pnpm typecheck` and `pnpm build` pass.

## Phase 4 — Deployment & Verification
- `feat(deploy): add Dockerfiles, docker-compose profiles, nginx config, and build script`
- `docs: add README with deployment modes and quickstart`
- Final verification: `go vet ./...`, `go test ./...`, `pnpm typecheck`, `pnpm build`, API-only binary build, embedded-UI (`-tags embed_ui`) single binary build + size report.
