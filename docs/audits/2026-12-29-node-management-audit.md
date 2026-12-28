# InfoFlow Sub-Node Management — Security & Functional Audit Report

- **Date**: 2026-12-29
- **Scope**:
  - Master backend: `backend/internal/modules/node/`, `backend/internal/db/migrations/0005_nodes.*`, `backend/internal/httpx/httpx.go`, `backend/internal/telemetry/metrics.go`, `backend/internal/router/router.go`
  - Linux Rust agent: `agent/` (`Cargo.toml`, `src/*.rs`), `deploy/Dockerfile.agent`
  - Guided installer: `scripts/install-agent.sh`, `backend/internal/modules/node/install_agent.sh`
  - Frontend UI: `frontend/src/features/nodes/`, `frontend/src/App.tsx`, `frontend/src/components/layout/AppShell.tsx`, `frontend/src/types/api.ts`
  - Verification harness: `scripts/verify-nodes-e2e.py`

---

## 1. Security Audit

| Domain | Control Verified | Status | Notes |
| :--- | :--- | :--- | :--- |
| **Enrollment & Authorization Codes** | Only SHA-256 hash stored (`node_auth_codes.code_hash`); plaintext returned once; transactional `SELECT ... FOR UPDATE` enforces `max_uses`, expiry, and revocation; per-IP rate limit (10 / 5m) on `POST /api/v1/agent/enroll`; auth code never persisted to agent `config.toml` | PASS | Verified bogus, revoked, and reused single-use codes all rejected with HTTP 403 |
| **Node Credentials** | Per-node opaque token (`ifnd_<32B>`) stored as SHA-256 hash in `nodes.token_hash`; `config.toml` written atomically with mode `0600` inside `0700` dir; revocation disconnects active WS immediately and blocks reconnect | PASS | Verified `stat -c '%a' /etc/infoflow-agent/config.toml` = `600` in Ubuntu 22.04 container |
| **RBAC & Session Isolation** | Workspace `member` read-only, `owner`/`admin` control, `guest` forbidden; global release mutations (`upload`/`delete`/`set_latest`) hardened to `owner` only; `RequireSessionOnly` enforced on auth codes, terminal tickets, power actions, revoke, delete, and release management | PASS | Hardened in Batch 5 |
| **WebSSH PTY Security** | Single-use 30s ticket bound to `(user_id, ws_id, node_id)`; strict `CheckOrigin` CSRF guard on WS upgrade; permission & capability re-verified on connect; max 8 concurrent PTY sessions; idle timeout; `terminal.open`/`close` audit logged | PASS | Replay rejected in E2E |
| **Remote Exec / File / Process / Service Safety** | Exec runs in isolated process group (`setpgid`) with hard timeout (`kill(-pgid, SIGKILL)`) and 256 KiB output cap; file manager rejects null bytes/relative paths, caps transfers at 10 MiB, blocks deleting `/`; process signaling blocks PID <= 1 & self PID; `systemctl` invoked directly (no shell) with strict unit regex `^[a-zA-Z0-9@_.\-]+$` | PASS | Verified timeout kill & `/` delete block in E2E |
| **Agent Local Policy Ceiling** | Local `config.toml` flags (`--no-exec`, `--no-terminal`, `--no-files`, `--no-auto-update`) enforced as an immutable ceiling (`local && master`) | PASS | Hardened in Batch 5 |
| **Alert Webhook SSRF Guard** | Blocks non-`http(s)` schemes and loopback/private/link-local/unspecified IPs; redirects capped at 3 and re-validated via `CheckRedirect`; HMAC-SHA256 payload signing | PASS | Hardened in Batch 5 |
| **Auto-Update Integrity** | Verifies `download_url` shares exact origin with enrolled `master_url` before sending Bearer token; verifies SHA-256 digest; runs `<tmp> --version` smoke test and fails closed on version mismatch; keeps `.bak` backup; atomic rename; systemd restart or in-place `execv` | PASS | Verified `0.1.0 -> 0.2.0` live update & unit tests |
| **Installer Script Safety** | Strict `set -euo pipefail`; root check; arch allowlist (`amd64`/`arm64`); signed 15-min download URL; SHA-256 verification + `--version` smoke test before install; LF line endings verified (`cmp` matches embedded copy) | PASS | Verified on minimal Ubuntu 22.04 without `python3`/`jq` |
| **Frontend XSS Hygiene** | Zero occurrences of `dangerouslySetInnerHTML`, `innerHTML`, `eval(`, `new Function`, or `document.write` in `frontend/src/features/nodes/`; terminal renders safely via `@xterm/xterm`; WS connections closed on unmount | PASS | Static scan clean |

### Findings Discovered & Remediated

1. **Release Version Validation Bug (`releases.go`)**: `strings.ContainsAny(version, "/\\.. ")` rejected dots (breaking semver `0.1.0`). Replaced with strict regex `^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$` plus `!strings.Contains(version, "..")` and unit tests.
2. **JSON HTML-Escaping of Signed Download URL (`releases.go`, `install_agent.sh`)**: Go's default `json.Encoder` escaped `&` to `\u0026`, breaking the `sed` fallback parser on minimal Ubuntu 22.04 without `python3`/`jq` (HTTP 401). Fixed with `enc.SetEscapeHTML(false)` and added `\u0026` unescape fallback in `install_agent.sh`.
3. **PostgreSQL `int4` Overflow on Large Memory/Traffic (`agent_ws.go`)**: `CASE WHEN $11 > 0` without `::bigint` cast caused `pgx` to infer `int4` and fail on hosts with > 2 GiB RAM (5,141,864,448 B in E2E). Added explicit `::int` / `::bigint` casts in both `handleAgentHello` and `handleAgentTelemetry`.
4. **Webhook Redirect SSRF (`alerts.go`)**: Added `CheckRedirect` re-checking `isBlockedWebhookURL` on every hop (max 3 redirects).
5. **Global Release & Node Delete Privileges (`releases.go`, `router.go`)**: Restricted global release management to `owner` only and added `RequireSessionOnly` on `DELETE /workspaces/{wsId}/nodes/{nodeId}`.
6. **Agent Local Capability Ceiling (`agent/src/ws_client.rs`)**: Ensured Master `welcome`/`config_sync` cannot re-enable capabilities disabled locally in `config.toml`.
7. **Updater Origin Validation & Strict Smoke Test (`agent/src/updater.rs`)**: Enforced `download_url` origin matches `cfg.master_url` before sending credentials, failed closed when `--version` output mismatches target version, and removed unused `dead_code` warning (0 warnings in release build).

### Operational Recommendations for Production

- Always terminate HTTPS/WSS in front of InfoFlow Master (`INFOFLOW_PUBLIC_URL=https://...`, `INFOFLOW_COOKIE_SECURE=true`) so authorization codes, node tokens, WebSSH frames, and agent downloads are encrypted in transit.
- Set a strong, persistent `INFOFLOW_SIGNING_SECRET` across restarts/replicas so signed release HMACs remain consistent.
- Restrict `INFOFLOW_CORS_ORIGINS` strictly to trusted frontend origins.

---

## 2. Functional Audit Matrix

| Feature | Implementation | Verified |
| :--- | :--- | :--- |
| Linux Rust background daemon | `agent/` (5.5 MB static-pie musl binary, runs on Alpine/Debian/Ubuntu) | Unit tests (10/10) + Docker E2E |
| Mandatory master auth-code binding | `node_auth_codes` + `POST /api/v1/agent/enroll` + `infoflow-agent enroll` | Docker E2E (bogus/revoked/reused blocked) |
| Nezha-style live telemetry | CPU %, RAM, Swap, Disk mounts, Disk R/W, Net RX/TX speed & totals, Load 1/5/15, TCP/UDP conns, procs, uptime, temps | Docker E2E + `node_metrics` history |
| WebSSH PTY terminal | Real Linux `openpty` + `TIOCSWINSZ` + `@xterm/xterm` + single-use WS ticket | Docker E2E (echo + ticket replay blocked) |
| Remote command & batch/cron tasks | Isolated process group, timeout kill, ad-hoc batch exec, 5-field cron & `@every` scheduler | Docker E2E (`exec` + timeout) + Go tests |
| Remote file manager | List, read, edit/write, upload, download, mkdir, rename, delete (`/` protected) | Docker E2E |
| Process & systemd service manager | `/proc` listing, safe signals (`TERM`/`KILL`/`HUP`), `systemctl` unit control | Docker E2E (process list) + Rust unit tests |
| Power / lifecycle controls | `restart_agent`, `reboot`, `shutdown`, `uninstall` | Code + `RequireSessionOnly` + audit log |
| Service monitors | TCP & HTTP(S) probes pushed dynamically to online agents; 24h uptime & latency stats | Docker E2E (`master:8080`) |
| Alert rules & events | `offline`, `cpu`, `memory`, `disk`, `load1`, `net_traffic` with sustain/cooldown & signed webhook | Docker E2E (`memory > 0` firing) |
| Verified atomic auto-update | Release registry, SHA-256 + HMAC, `--version` smoke test, atomic swap + `.bak`, systemd restart or in-place `execv` | Docker E2E (`0.1.0 -> 0.2.0`) |
| One-click guided Linux installer | Interactive wizard + headless flags, arch detection, systemd/container daemon fallback, `--upgrade`/`--status`/`--uninstall` | Docker E2E on Ubuntu 22.04 |
| Audit logs & revocation | `node_audit_logs` covering enroll/exec/terminal/file/update/power/auth-code events + immediate WS kick | Docker E2E (21 entries + revoke disconnect) |

---

## 3. Verification Transcript

- **Backend tests**: `go test ./...` — **PASS** (all packages green, including `internal/modules/node`).
- **Rust tests** (in `infoflow-rust-builder` Alpine musl): `cargo test --all-targets` — **10 passed; 0 failed; 0 warnings**.
- **Rust release binaries**:
  - `infoflow-agent-0.1.0`: `5.5M`, `ELF 64-bit LSB pie executable, x86-64, static-pie linked, stripped`
  - `infoflow-agent-0.2.0`: `5.5M`, `ELF 64-bit LSB pie executable, x86-64, static-pie linked, stripped`
- **Frontend**: `pnpm typecheck` (`tsc --noEmit`) and `pnpm build` — **EXIT 0**.
- **Install script**: `bash -n`, LF line-ending check, and embedded copy byte-identity (`cmp -s`) — **OK**.
- **Docker E2E** (`postgres:16-alpine` + `e2e-master` Alpine + `e2e-node` Ubuntu 22.04.5 LTS + `e2e-driver` Python 3):

```text
[PASS] master setup — ws_id=01a2bddf-be75-7e58-8c48-d6f0d3305b75
[PASS] release upload — v0.1.0=01a2bddf v0.2.0=01a2bddf
[PASS] auth code security — bogus & revoked codes rejected; single-use code created
[PASS] install + enroll + telemetry — node_id=01a2bddf ver=0.1.0 os=Ubuntu 22.04.5 LTS cpu=24c mem=5141864448B
[PASS] single-use auth code enforced — reuse rejected with HTTP 403
[PASS] metrics history persisted — samples=1
[PASS] remote exec — exit=0 duration=1ms
[PASS] remote exec timeout — sleep 10 terminated at 2s
[PASS] WebSSH PTY + ticket single-use — PTY echoed marker; replay rejected
[PASS] remote file manager — write/list/read/delete verified; root delete blocked
[PASS] process list — count=3 (infoflow-agent present)
[PASS] service monitor — TCP master:8080 latency=0ms
[PASS] alert rule firing — event=Node docker-node-1 triggered alert 'E2E Mem Check': memory is 25.60 (threshold gt 0.00)
[PASS] atomic auto-update — 0.1.0 -> 0.2.0 verified, smoke-tested, re-execed, and reconnected online
[PASS] audit logs — verified 21 audit entries
[PASS] node revocation — live WebSocket disconnected and status=revoked

ALL 12 DOCKER E2E VERIFICATION CHECKS PASSED!
```

Master `WARN`/`ERROR` log check during full E2E run: **0 entries**.
