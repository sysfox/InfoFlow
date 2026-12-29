# InfoFlow Automated Testing Suite

InfoFlow uses a **6-layer isolated test architecture** covering static deployment/security invariants, Go backend unit & integration suites, Rust sub-node agent tests, React/TypeScript frontend tests, and full-stack black-box HTTP/SSE/Security E2E regression tests.

---

## Test Layers Overview

| Layer | Suite | Scope | External Deps |
| :--- | :--- | :--- | :--- |
| **1. Deploy & Config Guard** | `tests/e2e/deploy_config_suite.py` | Installer byte-identity & LF line endings, `INFOFLOW_AUTH_CODE` env handling, no recursive `rm -rf`, fail-closed SHA-256 checks, `deploy/entrypoint.sh` POSIX safety, production Compose loopback/password hardening, Vercel strict CSP (`script-src 'self'`) & `/theme-init.js` exclusion, `.gitignore` hygiene | Python 3 stdlib only |
| **2. Backend Go Unit** | `backend/internal/...` | Pure Go unit & race-detector tests across auth, RBAC, httpx, realtime broker, backup, telemetry, and domain modules | Go 1.26+ |
| **3. Backend Go Integration** | `backend/tests/integration/...` (`-tags=integration`) | Real PostgreSQL 16 + Redis 7 migration, session revocation, RBAC, transaction concurrency, and API integration tests | Isolated `deps` Compose profile |
| **4. Rust Sub-Node Agent** | `agent/Cargo.toml` | Agent protocol, config, security policy, enrollment, and updater unit/integration tests | Rust / Cargo |
| **5. Frontend Typecheck & Unit** | `frontend/` | `pnpm typecheck`, Vitest unit/component tests (`pnpm test` / `pnpm test:coverage`), and production bundle check (`pnpm build`) | Node 24 + pnpm 11 |
| **6. Full-Stack Black-Box E2E** | `tests/e2e/api_security_suite.py` | Live containerized PostgreSQL + Redis + Go Backend + Nginx Frontend: health/readiness, security headers, single-use `/auth/setup`, session revocation, CSRF, PAT `RequireSessionOnly`, multi-tenant RBAC/IDOR, full PM journey (Workspace -> Project -> States/Labels -> Issues/Cycles/Modules/Pages/Attachments/Search), live SSE & guest event ACL filtering, SSRF webhook protection, backup path traversal rejection, and Nginx SPA/API reverse-proxy | Python 3 stdlib + Docker (`fullstack` profile) |

---

## Isolation Design

`tests/docker-compose.test.yml` is completely isolated from local developer stacks (`deploy/docker-compose.yml`):

- **Dedicated Compose project**: `infoflow-test` (overridable via `-ProjectName` / `--project-name`).
- **Non-conflicting loopback ports** (bound strictly to `127.0.0.1`, never conflicting with `5432/6379/8080/3000`):
  - `postgres-test`: `127.0.0.1:15432` -> `5432` (`postgres:16-alpine`, RAM-backed `tmpfs: [/var/lib/postgresql/data]`)
  - `redis-test`: `127.0.0.1:16379` -> `6379` (`redis:7-alpine`, persistence disabled, `--requirepass infoflow_test_redis_pw`)
  - `backend-test`: `127.0.0.1:18080` -> `8080` (network alias `backend` for Nginx upstream, `INFOFLOW_COOKIE_SECURE=false`, `INFOFLOW_RATE_LIMIT_PER_MIN=5000`)
  - `frontend-test`: `127.0.0.1:13000` -> `80` (Nginx SPA + `/api/` reverse proxy to `backend:8080`)
- **Compose Profiles**:
  - `deps`: `postgres-test` + `redis-test` (for Layer 3 Go integration tests)
  - `agent-e2e`: `postgres-test` + `redis-test` + `backend-test`
  - `fullstack`: `postgres-test` + `redis-test` + `backend-test` + `frontend-test` (for Layer 6 E2E)
- **Guaranteed Cleanup**: Both `tests/run-all.ps1` (`try / finally`) and `tests/run-all.sh` (`trap cleanup EXIT INT TERM`) tear down all test containers and volumes automatically unless `-KeepContainers` / `--keep-containers` is specified. In `all` mode, the database is reset between `integration` and `e2e` so E2E always verifies first-run `/api/v1/auth/setup` on a clean instance.

---

## Quickstart Commands

### Windows (PowerShell 5.1+)

```powershell
# Fast default: Layer 1 (deploy/config) + Layer 2 (Go unit) + Layer 4 (Rust) + Layer 5 (Frontend)
.\tests\run-all.ps1

# Unit mode with coverage reports
.\tests\run-all.ps1 -Mode unit -Coverage

# Override Go (-p) and Cargo (-j) worker parallelism (default: 4)
.\tests\run-all.ps1 -Mode unit -Parallel 2

# Layer 3: Backend Go integration tests (auto-starts & tears down Postgres + Redis)
.\tests\run-all.ps1 -Mode integration

# Layer 6: Full-stack containerized E2E suite
.\tests\run-all.ps1 -Mode e2e

# Reuse already-built Docker images for rapid E2E iteration
.\tests\run-all.ps1 -Mode e2e -SkipBuild

# Everything end-to-end
.\tests\run-all.ps1 -Mode all
```

### Linux / macOS (Bash)

```bash
# Fast default: all unit & static guard layers
./tests/run-all.sh

# Unit mode with coverage
./tests/run-all.sh --mode unit --coverage

# Optionally bound Go (-p) and Cargo (-j) parallelism
./tests/run-all.sh --mode unit --parallel 4

# Backend Go integration tests
./tests/run-all.sh --mode integration

# Full-stack containerized E2E suite
./tests/run-all.sh --mode e2e

# Everything end-to-end
./tests/run-all.sh --mode all
```

---

## Running Individual Layers Directly

```bash
# 1. Static deploy/config guard suite
python3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v

# 2. Backend Go unit tests
cd backend && go test -race -count=1 ./...

# 3. Backend Go integration tests
docker compose -p infoflow-test -f tests/docker-compose.test.yml --profile deps up -d --wait
cd backend && \
  INFOFLOW_TEST_DATABASE_URL="postgres://infoflow_test:infoflow_test_pw@127.0.0.1:15432/infoflow_test?sslmode=disable" \
  INFOFLOW_TEST_REDIS_URL="redis://:infoflow_test_redis_pw@127.0.0.1:16379/0" \
  go test -tags=integration -race -count=1 -v ./tests/integration/...
docker compose -p infoflow-test -f tests/docker-compose.test.yml --profile deps down -v --remove-orphans

# 4. Rust agent tests
cargo test --manifest-path agent/Cargo.toml

# 5. Frontend tests
cd frontend && pnpm typecheck && pnpm test && pnpm build

# 6. Full-stack E2E suite
docker compose -p infoflow-test -f tests/docker-compose.test.yml --profile fullstack up -d --build --wait
INFOFLOW_TEST_URL=http://127.0.0.1:18080 \
INFOFLOW_FRONTEND_URL=http://127.0.0.1:13000 \
INFOFLOW_REQUIRE_FRONTEND=1 \
  python3 -m unittest discover -s tests/e2e -p "api_security_suite.py" -v
docker compose -p infoflow-test -f tests/docker-compose.test.yml --profile fullstack down -v --remove-orphans
```

---

## Environment Variables

| Variable | Default | Used By |
| :--- | :--- | :--- |
| `INFOFLOW_TEST_DATABASE_URL` | `postgres://infoflow_test:infoflow_test_pw@127.0.0.1:15432/infoflow_test?sslmode=disable` | Backend Go integration tests |
| `INFOFLOW_TEST_REDIS_URL` | `redis://:infoflow_test_redis_pw@127.0.0.1:16379/0` | Backend Go integration tests |
| `INFOFLOW_TEST_URL` | `http://127.0.0.1:18080` | `tests/e2e/api_security_suite.py` |
| `INFOFLOW_FRONTEND_URL` | `http://127.0.0.1:13000` | `tests/e2e/api_security_suite.py` |
| `INFOFLOW_REQUIRE_FRONTEND` | `0` (`1` in runners/CI) | Fails instead of skipping if frontend URL is unreachable |
| `INFOFLOW_TEST_PG_PORT` | `15432` | `tests/docker-compose.test.yml` & runners |
| `INFOFLOW_TEST_REDIS_PORT` | `16379` | `tests/docker-compose.test.yml` & runners |
| `INFOFLOW_TEST_API_PORT` | `18080` | `tests/docker-compose.test.yml` & runners |
| `INFOFLOW_TEST_WEB_PORT` | `13000` | `tests/docker-compose.test.yml` & runners |
| `INFOFLOW_TEST_PROJECT` | `infoflow-test` | `tests/run-all.sh` Compose project name |
| `INFOFLOW_TEST_PARALLEL` | `4` (`run-all.ps1`) / unset (`run-all.sh`) | Bounds Go (`-p`) and Cargo (`-j`) test workers (overridden by `-Parallel` / `--parallel`) |

---

## GitHub Actions CI Pipeline

`.github/workflows/ci-tests.yml` starts with a lightweight `changes` gate job: pushes to `master` / `main` and manual dispatches run the full suite, while pull requests only run jobs matching their changed paths (and Renovate PRs skip the heavy `fullstack-e2e` job, which still runs on merge to `master`):

1. **`changes`**: Detects event type, Renovate PRs, and changed paths via the GitHub API to fan out only affected jobs (fails open on API errors or 3000+ changed files).
2. **`version-check`**: Unified version alignment check (`scripts/version.mjs check`) + release script unit tests (`scripts/version.test.mjs`).
3. **`deploy-config-guard`**: Static guard suite + Docker Compose config validation across all profiles + shell syntax checks (`bash -n` / `sh -n`).
4. **`backend-unit`**: `go vet` + `go test -race -count=1` with coverage profile upload.
5. **`backend-integration`**: Ephemeral GitHub Actions `postgres:16-alpine` + `redis:7-alpine` service containers running `go test -tags=integration -race -count=1 -v ./tests/integration/...`.
6. **`agent-tests`**: `cargo test --manifest-path agent/Cargo.toml --workspace` with Cargo cache.
7. **`frontend-tests`**: `pnpm install --frozen-lockfile`, `pnpm typecheck`, `pnpm test:coverage`, and `pnpm build`.
8. **`fullstack-e2e`**: Builds and boots the `fullstack` profile of `tests/docker-compose.test.yml`, runs `tests/e2e/api_security_suite.py`, dumps backend logs on failure, and always cleans up with `down -v --remove-orphans` (skipped for Renovate PRs).
