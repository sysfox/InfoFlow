# InfoFlow Web 3D Slicer Workbench — Design Document

- **Date:** 2026-12-29
- **Branch:** `master`
- **License:** MIT

## 1. Intent & Why

InfoFlow already connects to FlashForge and Bambu Lab LAN 3D printers through sub-node agents, allowing users to monitor status, inspect cameras, and upload pre-sliced `.gcode` / `.gx` / `.3mf` files. However, users still had to rely on desktop slicers (Bambu Studio / Orca-Flashforge) to prepare and slice models.

The goal is to provide a **Tier-1 desktop-class web slicing workbench** directly inside InfoFlow (`/w/:wsId/slicer`) under two hard operational constraints:
1. **Constrained server compute:** Both the cloud host and the LAN sub-node agents have very limited CPU and RAM — running C++ OrcaSlicer CLI (1–2 GB baseline, 3–6 GB peak RAM) on either would risk OOM kills.
2. **MIT purity & strict CSP:** InfoFlow must remain MIT-licensed (no AGPL code from Bambu Studio / OrcaSlicer vendored in-repo) and keep the strict production CSP in `vercel.json` (`script-src 'self'; worker-src 'self' blob:`).

## 2. Goals, Non-Goals & Anti-Goals

### Goals
- **Bambu Studio / Orca-Flashforge style workbench:** Prepare / Preview / Device workflow, multi-plate bed management, object transform tools (move, rotate, scale, lay-on-face, mirror, clone, auto-arrange, undo/redo).
- **Zero-server-compute default:** 100% browser-side pure TypeScript/TypedArray slicing engine executed inside a Vite module Web Worker (no WASM, no `eval`).
- **Complete Tier-1 parameter controls:** Built-in profiles for all 13 Bambu Lab models and 12 FlashForge models, filament presets with AMS/IFS slot management, and process settings across Quality, Strength (Grid, Rectilinear, Gyroid, Honeycomb, Lightning infill), Speed, Support (Normal & Tree), and Others (Skirt/Brim/Raft, Z-hop, Wipe Tower).
- **Native printer output:** Packages Bambu Lab `.gcode.3mf` (compatible with InfoFlow's `inspect_3mf`: `Metadata/plate_N.gcode`, `.md5`, `plate_N.png`, `plate_N.json`, `slice_info.config`) and FlashForge `.gcode` / `.gcode.3mf`, with direct upload & start-print through the existing printer API.
- **Pluggable external OrcaSlicer Worker:** Optional workspace-configured external worker supporting both `browser_direct` (user's own `127.0.0.1` companion, zero cloud traffic) and `remote_proxy` (SSRF-protected backend relay to an external server).
- **Lightweight cloud persistence:** Store only custom presets and external worker metadata in PostgreSQL — never heavy 3D meshes or slicing jobs on the cloud server.

### Non-Goals (Out of Scope for v1)
- Surface brush painting (multi-color paint, painted supports, painted seams).
- Planar cut with alignment connectors / dovetails or embossed text editing.
- Browser-native STEP CAD parsing (STEP files are passed through when an external OrcaSlicer worker is selected).

### Anti-Goals
- Running OrcaSlicer CLI or heavy geometry processing on the InfoFlow cloud API or weak LAN Agents.
- Bundling AGPL slicer binaries/source or weakening the production CSP.

## 3. Approaches Considered

| Approach | Summary | Trade-offs | Decision |
| :--- | :--- | :--- | :--- |
| **A. Browser MIT Engine + Optional External OrcaSlicer Worker** | Pure TS Web Worker engine runs by default at zero server cost; clean provider interface allows attaching a local (`browser_direct`) or remote (`remote_proxy`) OrcaSlicer companion for full C++ parity | Zero-deploy browser slicing today + seamless upgrade path for complex organic tree supports, Arachne walls, and STEP import | **Chosen** |
| **B. Browser MIT Engine Only** | Same WebGL workbench and TS worker without external worker protocol | Simplest backend, but caps quality ceiling with no path to native OrcaSlicer parity | Not chosen |
| **C. Mandatory Local Companion App** | Browser UI requires a locally installed OrcaSlicer helper | Full C++ slicing quality, but breaks "open browser, slice, print" on unconfigured PCs/tablets (and is already subsumed by Approach A's `browser_direct` mode) | Not chosen |

## 4. Architecture

```text
  [Browser: React 19 + Three.js WebGL Viewport]
        │
        ├── Default Engine (MIT Pure TS Web Worker, TypedArrays)
        │     STL / OBJ / 3MF ──► 2D Slice / Offset / Infill / Support
        │                     ──► G-code + Preview Buffers + .gcode.3mf
        │
        ├── Optional External Worker (OrcaSlicer CLI Companion)
        │     ├── mode = browser_direct  ──► http://127.0.0.1:7123/slice (zero cloud traffic)
        │     └── mode = remote_proxy    ──► Go API SSRF-safe relay ──► Remote Worker
        │                                       (returns .gcode.3mf / .gcode -> parsed into Preview)
        │
        ├── Lightweight Go API + PostgreSQL (0009_slicer)
        │     └── slicer_presets & slicer_workers (no heavy mesh storage)
        │
        └── Existing Printer Pipeline
              └── printersApi.uploadFile ──► Go API ──► LAN Agent ──► Bambu / FlashForge
```

## 5. Data Model (`0009_slicer`)

1. **`slicer_presets`**: `id`, `workspace_id`, `kind` (`printer` | `filament` | `process`), `brand`, `name`, `base_id`, `settings` (JSONB <= 256 KiB), `is_default`, `created_by`, `created_at`, `updated_at`.
2. **`slicer_workers`**: `id`, `workspace_id`, `name`, `mode` (`remote_proxy` | `browser_direct`), `endpoint_url`, `auth_token_enc` (AES-256-GCM), `auth_token_hint`, `is_default`, `enabled`, `last_status`, `last_version`, `last_checked_at`, `created_by`, `created_at`, `updated_at`.

## 6. API Contract

All endpoints live under `/api/v1/workspaces/{wsId}/slicer/` and require authenticated workspace membership (`guest` forbidden):

- `GET /presets`, `POST /presets`, `PATCH /presets/{presetId}`, `DELETE /presets/{presetId}` (mutations require `owner` or `admin`).
- `GET /workers` (returns `has_auth_token` + `auth_token_hint`, never ciphertext).
- `POST /workers`, `PATCH /workers/{workerId}`, `DELETE /workers/{workerId}` (require `RequireSessionOnly` + `owner`/`admin`).
- `POST /workers/{workerId}/health` (`remote_proxy` only; rejects `browser_direct`).
- `POST /workers/{workerId}/slice` (`remote_proxy` only; 100 MiB cap; streams multipart to worker with Bearer token and returns `.gcode.3mf`/`.gcode` + `X-Slice-Stats`).

## 7. Native 3MF & G-code Packaging Contract

Generated Bambu Lab `.gcode.3mf` archives strictly satisfy `agent/crates/bambulab/src/threemf.rs`:
- `[Content_Types].xml`, `_rels/.rels`, `3D/3dmodel.model`
- `Metadata/plate_${n}.gcode` & `Metadata/plate_${n}.gcode.md5` (RFC 1321 lowercase hex)
- `Metadata/plate_${n}.png` (256x256 PNG thumbnail)
- `Metadata/plate_${n}.json` (`bbox_objects` array with `id`, `name`, `bbox` for object skipping)
- `Metadata/slice_info.config`, `Metadata/project_settings.config`, `Metadata/model_settings.config`

FlashForge output produces `.gcode` with embedded `; thumbnail begin WxH LEN` base64 PNG header (or `.gcode.3mf` for multi-color/3MF-capable models).

## 8. Security & CSP Invariants

- **Strict CSP untouched:** `vercel.json` keeps `script-src 'self'; worker-src 'self' blob:`. Zero WASM, `eval`, or `new Function`.
- **Encrypted tokens at rest:** Worker tokens use AES-256-GCM with domain-separated key derivation (`infoflow-slicer-worker:<secret>`).
- **SSRF & DNS rebinding defense:** `remote_proxy` rejects non-global-unicast IPs (loopback, RFC1918, link-local, CGNAT, multicast, ULA, unspecified), pins `DialContext` to validated IPs, and disables HTTP redirects (`http.ErrUseLastResponse`).
- **Companion isolation:** `scripts/orca-worker/server.mjs` is zero-dependency MIT Node.js code invoking an externally installed `orca-slicer` binary with isolated temp directories and bounded concurrency.
