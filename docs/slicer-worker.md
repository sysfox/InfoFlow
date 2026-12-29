# External OrcaSlicer Worker Companion

InfoFlow's Web 3D Slicer runs **100% in the browser by default** using a pure-TypeScript MIT engine inside a Web Worker — requiring zero cloud or LAN Agent compute.

When you want full C++ **OrcaSlicer** parity (organic tree supports, Arachne variable-width walls, or direct `.step`/`.stp` CAD slicing), you can optionally attach an external OrcaSlicer companion running on your own PC or a dedicated server.

InfoFlow remains MIT-pure: the companion (`scripts/orca-worker/server.mjs`) is a zero-dependency Node.js wrapper that invokes an **externally installed** `orca-slicer` binary.

## Option 1: Browser Direct (`127.0.0.1` on Your PC)

Recommended when both your browser and OrcaSlicer are on the same desktop. Zero traffic goes through the InfoFlow cloud server.

```bash
node scripts/orca-worker/server.mjs --port 7123 --orca-bin orca-slicer
```

Then in InfoFlow Slicer:
1. Open **Manage Workers** (gear icon next to the engine selector).
2. Add a worker with mode **Browser Direct (127.0.0.1)** and endpoint `http://127.0.0.1:7123`.
3. Click **Check**, then select it from the engine dropdown.

## Option 2: Remote Server (`remote_proxy`)

Use when a dedicated high-RAM Linux host serves your team over HTTPS:

```bash
INFOFLOW_SLICER_TOKEN="<strong-random-token>" \
  node scripts/orca-worker/server.mjs --host 0.0.0.0 --port 7123 --concurrency 1
```

Place it behind a TLS reverse proxy on a public hostname (InfoFlow enforces SSRF protection blocking private/loopback IPs for `remote_proxy` workers) and register it in **Manage Workers** with mode **Remote Server (Proxy)** and the same Bearer token.

## Requirements

- Node.js `>= 20`
- Externally installed OrcaSlicer CLI (`orca-slicer` in `PATH`, or pass `--orca-bin /path/to/orca-slicer`)
- Recommended RAM per concurrent slice job: `2–4 GB`
