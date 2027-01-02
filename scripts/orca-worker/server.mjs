#!/usr/bin/env node
/**
 * InfoFlow External OrcaSlicer Worker Companion (MIT License, zero dependencies).
 *
 * Wraps an externally installed `orca-slicer` CLI so users can offload full C++
 * slicing (organic tree supports, Arachne walls, STEP import) to their own PC
 * (`browser_direct` on 127.0.0.1) or an external server (`remote_proxy`).
 *
 * Usage:
 *   INFOFLOW_SLICER_TOKEN=<secret> node scripts/orca-worker/server.mjs --port 7123 --cors-origin http://localhost:5173
 *   node scripts/orca-worker/server.mjs --host 0.0.0.0 --port 7123 --token <secret> --orca-bin orca-slicer
 */

import { spawn } from "node:child_process";
import fs from "node:fs/promises";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import crypto from "node:crypto";

const MAX_COMMAND_OUTPUT_BYTES = 256 * 1024;
const HEALTH_CACHE_OK_TTL_MS = 60_000;
const HEALTH_CACHE_ERR_TTL_MS = 15_000;
const UPLOAD_TIMEOUT_MS = 30_000;

function parseArgs(argv) {
  const opts = {
    host: "127.0.0.1",
    port: 7123,
    token: process.env.INFOFLOW_SLICER_TOKEN || "",
    tokenGenerated: false,
    orcaBin: process.env.ORCA_SLICER_BIN || "orca-slicer",
    corsOrigins: (process.env.INFOFLOW_CORS_ORIGIN || "")
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean),
    concurrency: 1,
    timeoutMs: 120_000,
    maxUploadBytes: 100 * 1024 * 1024,
  };
  for (let i = 0; i < argv.length; i++) {
    const k = argv[i];
    const v = argv[i + 1];
    if (k === "--host" && v) {
      opts.host = v;
      i++;
    } else if (k === "--port" && v) {
      const p = Number(v);
      opts.port = Number.isInteger(p) && p >= 1 && p <= 65535 ? p : 7123;
      i++;
    } else if (k === "--token" && v) {
      opts.token = v;
      i++;
    } else if (k === "--orca-bin" && v) {
      opts.orcaBin = v;
      i++;
    } else if (k === "--cors-origin" && v) {
      opts.corsOrigins = v
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      i++;
    } else if (k === "--concurrency" && v) {
      opts.concurrency = Math.max(1, Math.min(8, Number(v) || 1));
      i++;
    }
  }
  if (opts.corsOrigins.includes("*")) {
    throw new Error("Refusing wildcard --cors-origin '*'; specify an explicit origin (e.g. http://localhost:5173).");
  }
  if (!opts.token) {
    opts.token = crypto.randomBytes(32).toString("hex");
    opts.tokenGenerated = true;
  }
  return opts;
}

const OPTS = parseArgs(process.argv.slice(2));
const ALLOWED_CORS_ORIGINS = new Set(OPTS.corsOrigins);
let activeJobs = 0;
let activeUploads = 0;
let healthCache = null;
let healthProbePromise = null;

function isLoopbackBindHost(host) {
  const h = String(host || "").trim().toLowerCase();
  return h === "127.0.0.1" || h === "localhost" || h === "::1" || h === "[::1]";
}

function isAllowedHostHeader(hostHeader, bindHost, port) {
  if (typeof hostHeader !== "string" || hostHeader.length === 0 || hostHeader.length > 255) {
    return false;
  }
  if (/[\s/\\@]/.test(hostHeader)) return false;

  let hostname = "";
  let hostPort = "";
  if (hostHeader.startsWith("[")) {
    const closeIdx = hostHeader.indexOf("]");
    if (closeIdx === -1) return false;
    hostname = hostHeader.slice(1, closeIdx);
    const rest = hostHeader.slice(closeIdx + 1);
    if (rest) {
      if (!rest.startsWith(":")) return false;
      hostPort = rest.slice(1);
    }
  } else {
    const colonIdx = hostHeader.lastIndexOf(":");
    if (colonIdx !== -1) {
      hostname = hostHeader.slice(0, colonIdx);
      hostPort = hostHeader.slice(colonIdx + 1);
    } else {
      hostname = hostHeader;
    }
  }
  if (!hostname) return false;
  if (hostPort && !/^\d{1,5}$/.test(hostPort)) return false;

  if (isLoopbackBindHost(bindHost)) {
    const h = hostname.toLowerCase();
    if (h !== "127.0.0.1" && h !== "localhost" && h !== "::1") {
      return false;
    }
    if (hostPort && Number(hostPort) !== port) {
      return false;
    }
    if (!hostPort && port !== 80) {
      return false;
    }
  }
  return true;
}

function getAllowedCorsOrigin(req) {
  const origin = req.headers.origin;
  if (typeof origin !== "string" || !origin) return null;
  if (ALLOWED_CORS_ORIGINS.has(origin)) return origin;
  return undefined;
}

function setCors(req, res) {
  res.setHeader("Vary", "Origin");
  const allowed = getAllowedCorsOrigin(req);
  if (typeof allowed === "string") {
    res.setHeader("Access-Control-Allow-Origin", allowed);
    res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
    res.setHeader("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Requested-With");
    res.setHeader("Access-Control-Expose-Headers", "Content-Disposition, X-Slice-Stats");
  }
}

function checkAuth(req) {
  if (!OPTS.token) return false;
  const auth = req.headers.authorization || "";
  const expected = `Bearer ${OPTS.token}`;
  const a = Buffer.from(auth);
  const b = Buffer.from(expected);
  if (a.length !== b.length) return false;
  return crypto.timingSafeEqual(a, b);
}

function sendJson(req, res, status, obj) {
  setCors(req, res);
  res.statusCode = status;
  res.setHeader("Content-Type", "application/json; charset=utf-8");
  res.setHeader("X-Content-Type-Options", "nosniff");
  res.end(JSON.stringify(obj));
}

function appendBounded(buf, chunk, maxBytes) {
  const next = buf + chunk;
  if (next.length <= maxBytes) return next;
  return next.slice(next.length - maxBytes);
}

function runCommand(bin, args, timeoutMs, maxOutputBytes = MAX_COMMAND_OUTPUT_BYTES) {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, args, {
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: process.platform === "win32",
    });
    let stdout = "";
    let stderr = "";
    let settled = false;
    const timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      child.kill("SIGKILL");
      reject(new Error(`orca-slicer timed out after ${timeoutMs}ms`));
    }, timeoutMs);
    child.stdout.on("data", (d) => {
      stdout = appendBounded(stdout, d.toString("utf8"), maxOutputBytes);
    });
    child.stderr.on("data", (d) => {
      stderr = appendBounded(stderr, d.toString("utf8"), maxOutputBytes);
    });
    child.on("error", (err) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      reject(err);
    });
    child.on("close", (code) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (code === 0) resolve({ stdout, stderr });
      else reject(new Error(`orca-slicer exited with code ${code}: ${stderr.slice(-400) || stdout.slice(-400)}`));
    });
  });
}

async function getHealthStatus() {
  const now = Date.now();
  if (healthCache && now < healthCache.expiresAt) {
    return healthCache.payload;
  }
  if (!healthProbePromise) {
    healthProbePromise = (async () => {
      try {
        const { stdout, stderr } = await runCommand(OPTS.orcaBin, ["--version"], 5000, 16 * 1024);
        const version = (stdout || stderr).trim().split(/\r?\n/)[0] || "detected";
        const payload = { ok: true, engine: "orcaslicer", version };
        healthCache = { payload, expiresAt: Date.now() + HEALTH_CACHE_OK_TTL_MS };
        return payload;
      } catch (err) {
        const payload = { ok: false, engine: "orcaslicer", version: "", error: err instanceof Error ? err.message : String(err) };
        healthCache = { payload, expiresAt: Date.now() + HEALTH_CACHE_ERR_TTL_MS };
        return payload;
      } finally {
        healthProbePromise = null;
      }
    })();
  }
  return healthProbePromise;
}

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function readBody(req, maxBytes, timeoutMs = UPLOAD_TIMEOUT_MS) {
  const chunks = [];
  let total = 0;
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    req.destroy(new HttpError(408, "upload timed out"));
  }, timeoutMs);
  try {
    for await (const chunk of req) {
      total += chunk.length;
      if (total > maxBytes) {
        throw new HttpError(413, "upload exceeds limit");
      }
      chunks.push(chunk);
    }
    return Buffer.concat(chunks);
  } catch (err) {
    if (timedOut) throw new HttpError(408, "upload timed out");
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

function sanitizeUploadFilename(rawName) {
  if (typeof rawName !== "string" || !rawName) return null;
  if (/[\0\r\n]/.test(rawName)) return null;
  const parts = rawName.split(/[/\\]/);
  const base = parts[parts.length - 1];
  if (!base || base === "." || base === "..") return null;
  const cleaned = base.replace(/[^\w.-]+/g, "_");
  if (!cleaned || cleaned === "." || cleaned === ".." || /^\.+$/.test(cleaned)) {
    return null;
  }
  return cleaned;
}

/**
 * Minimal RFC 7578 multipart/form-data parser for zero-dependency companion operation.
 */
function parseMultipart(bodyBuf, contentType) {
  const m = /boundary=(?:"([^"]+)"|([^;\s]+))/i.exec(contentType || "");
  if (!m) throw new Error("missing multipart boundary");
  const boundary = Buffer.from(`--${m[1] || m[2]}`);
  const parts = [];
  let start = bodyBuf.indexOf(boundary);
  while (start !== -1) {
    start += boundary.length;
    if (bodyBuf.slice(start, start + 2).toString() === "--") break;
    if (bodyBuf.slice(start, start + 2).toString() === "\r\n") start += 2;
    const next = bodyBuf.indexOf(boundary, start);
    if (next === -1) break;
    let partBuf = bodyBuf.slice(start, next);
    if (partBuf.slice(-2).toString() === "\r\n") partBuf = partBuf.slice(0, -2);
    const headerEnd = partBuf.indexOf(Buffer.from("\r\n\r\n"));
    if (headerEnd === -1) {
      start = next;
      continue;
    }
    const headersText = partBuf.slice(0, headerEnd).toString("utf8");
    const data = partBuf.slice(headerEnd + 4);
    const nameMatch = /name="([^"]+)"/i.exec(headersText);
    const fileMatch = /filename="([^"]*)"/i.exec(headersText);
    parts.push({
      name: nameMatch ? nameMatch[1] : "",
      filename: fileMatch ? path.basename(fileMatch[1]) : undefined,
      data,
    });
    start = next;
  }
  return parts;
}

function formatNum(v) {
  return Math.abs(v - Math.round(v)) < 1e-9 ? String(Math.round(v)) : String(Number(v.toFixed(4)));
}

function translateGcodeForOrca(template, vars) {
  let out = template;
  for (const [key, val] of Object.entries(vars)) {
    out = out.replaceAll(`{${key}}`, String(val));
  }
  return out;
}

async function writeOrcaProfiles(tmpDir, settings) {
  const printer = settings?.printer ?? {};
  const bedW = formatNum(Number(printer.bedWidth) >= 50 && Number(printer.bedWidth) <= 1000 ? Number(printer.bedWidth) : 256);
  const bedD = formatNum(Number(printer.bedDepth) >= 50 && Number(printer.bedDepth) <= 1000 ? Number(printer.bedDepth) : 256);
  const bedH = formatNum(Number(printer.bedHeight) >= 50 && Number(printer.bedHeight) <= 1000 ? Number(printer.bedHeight) : 256);
  const nozzleD = formatNum(Number(printer.nozzleDiameter) >= 0.1 && Number(printer.nozzleDiameter) <= 2 ? Number(printer.nozzleDiameter) : 0.4);

  const fil0 = Array.isArray(settings?.filaments) ? settings.filaments[0] : undefined;
  const rawMat = typeof fil0?.material === "string" ? fil0.material.trim() : "";
  const mat = rawMat && rawMat.length <= 32 && !/[\r\n{}\[\]]/.test(rawMat) ? rawMat : "PLA";
  const nt = Number.isFinite(Number(fil0?.nozzleTemp)) && Number(fil0.nozzleTemp) >= 150 ? formatNum(Number(fil0.nozzleTemp)) : "220";
  const ntf = Number.isFinite(Number(fil0?.nozzleTempFirstLayer)) && Number(fil0.nozzleTempFirstLayer) >= 150 ? formatNum(Number(fil0.nozzleTempFirstLayer)) : nt;
  const bt = Number.isFinite(Number(fil0?.bedTemp)) && Number(fil0.bedTemp) >= 0 ? formatNum(Number(fil0.bedTemp)) : "60";
  const btf = Number.isFinite(Number(fil0?.bedTempFirstLayer)) && Number(fil0.bedTempFirstLayer) >= 0 ? formatNum(Number(fil0.bedTempFirstLayer)) : bt;
  const ctNum = Number(fil0?.chamberTemp);
  const ct = Number.isFinite(ctNum) && ctNum >= 0 && ctNum <= 150 ? formatNum(ctNum) : "0";
  const densNum = Number(fil0?.densityGcm3);
  const filDensity = Number.isFinite(densNum) && densNum >= 0.1 && densNum <= 20 ? formatNum(densNum) : "1.24";
  const diamNum = Number(fil0?.diameterMm);
  const filDiameter = Number.isFinite(diamNum) && diamNum >= 0.5 && diamNum <= 5 ? formatNum(diamNum) : "1.75";
  const costNum = Number(fil0?.costPerKg);
  const filCost = Number.isFinite(costNum) && costNum >= 0 && costNum <= 10000 ? formatNum(costNum) : "20";
  const flowNum = Number(fil0?.flowRatio);
  const filFlowRatio = Number.isFinite(flowNum) && flowNum >= 0.5 && flowNum <= 2 ? formatNum(flowNum) : "0.98";

  const gcodeVars = {
    first_layer_bed_temp: btf,
    bed_temp: bt,
    first_layer_nozzle_temp: ntf,
    nozzle_temp: nt,
    chamber_temp: ct,
    bed_width: bedW,
    bed_depth: bedD,
    bed_height: bedH,
    filament_type: mat,
    layer_count: "[total_layer_count]",
    layer_num: "[layer_num]",
    previous_extruder: "[previous_extruder]",
    next_extruder: "[next_extruder]",
  };

  const layerChangeGcodeRaw =
    typeof printer.layerChangeGcode === "string" && /G92\s+E0/i.test(printer.layerChangeGcode)
      ? printer.layerChangeGcode.trim()
      : "G92 E0";
  const machineStartGcodeRaw =
    typeof printer.startGcode === "string" && printer.startGcode.trim() ? printer.startGcode.trim() : "G28\nG92 E0";
  const machineEndGcodeRaw =
    typeof printer.endGcode === "string" && printer.endGcode.trim() ? printer.endGcode.trim() : "M104 S0\nM140 S0";

  const machineJson = path.join(tmpDir, "machine.json");
  const processJson = path.join(tmpDir, "process.json");
  const filamentJson = path.join(tmpDir, "filament.json");

  await fs.writeFile(
    machineJson,
    JSON.stringify({
      type: "machine",
      name: "InfoFlow Machine",
      from: "User",
      printable_area: ["0x0", `${bedW}x0`, `${bedW}x${bedD}`, `0x${bedD}`],
      printable_height: bedH,
      nozzle_diameter: [nozzleD],
      gcode_flavor: "marlin2",
      use_relative_e_distances: "1",
      layer_change_gcode: translateGcodeForOrca(layerChangeGcodeRaw, gcodeVars),
      machine_start_gcode: translateGcodeForOrca(machineStartGcodeRaw, gcodeVars),
      machine_end_gcode: translateGcodeForOrca(machineEndGcodeRaw, gcodeVars),
    })
  );

  const proc = settings?.process ?? {};
  const lh = Number(proc.quality?.layerHeight);
  const layerHeight = Number.isFinite(lh) && lh >= 0.04 && lh <= 1.2 ? lh : 0.2;
  const flh = Number(proc.quality?.firstLayerHeight);
  const firstLayerHeight = Number.isFinite(flh) && flh >= 0.04 && flh <= 1.2 ? flh : layerHeight;
  const inf = Number(proc.strength?.infillDensityPct);
  const infillPct = Number.isFinite(inf) && inf >= 0 && inf <= 100 ? inf : 15;
  const wl = Number(proc.strength?.wallLoops);
  const wallLoops = Number.isFinite(wl) && wl >= 1 && wl <= 20 ? Math.round(wl) : 2;
  await fs.writeFile(
    processJson,
    JSON.stringify({
      type: "process",
      name: "InfoFlow Process",
      from: "User",
      layer_height: formatNum(layerHeight),
      initial_layer_print_height: formatNum(firstLayerHeight),
      sparse_infill_density: `${formatNum(infillPct)}%`,
      wall_loops: String(wallLoops),
      enable_support: proc.support?.enabled ? "1" : "0",
      support_type: String(proc.support?.type || "").toLowerCase() === "tree" ? "tree(auto)" : "normal(auto)",
    })
  );

  await fs.writeFile(
    filamentJson,
    JSON.stringify({
      type: "filament",
      name: "InfoFlow Filament",
      from: "User",
      filament_type: [mat],
      filament_density: [filDensity],
      filament_diameter: [filDiameter],
      filament_cost: [filCost],
      filament_flow_ratio: [filFlowRatio],
      nozzle_temperature: [nt],
      nozzle_temperature_initial_layer: [ntf],
      hot_plate_temp: [bt],
      hot_plate_temp_initial_layer: [btf],
      textured_plate_temp: [bt],
      textured_plate_temp_initial_layer: [btf],
      cool_plate_temp: [bt],
      cool_plate_temp_initial_layer: [btf],
      eng_plate_temp: [bt],
      eng_plate_temp_initial_layer: [btf],
    })
  );

  return { machineJson, processJson, filamentJson };
}

function buildCliOverrideArgs(settings) {
  const args = [];
  const proc = settings?.process;
  if (!proc) return args;
  if (proc.quality?.layerHeight) args.push(`--layer-height=${Number(proc.quality.layerHeight)}`);
  if (proc.strength?.infillDensityPct !== undefined) {
    args.push(`--sparse-infill-density=${Number(proc.strength.infillDensityPct)}%`);
  }
  if (proc.strength?.wallLoops !== undefined) {
    args.push(`--wall-loops=${Math.round(Number(proc.strength.wallLoops))}`);
  }
  if (proc.support?.enabled !== undefined) {
    args.push(`--enable-support=${proc.support.enabled ? 1 : 0}`);
  }
  return args;
}

const server = http.createServer(async (req, res) => {
  if (!isAllowedHostHeader(req.headers.host, OPTS.host, OPTS.port)) {
    sendJson(req, res, 403, { error: "invalid host header" });
    return;
  }

  const corsOrigin = getAllowedCorsOrigin(req);
  if (corsOrigin === undefined) {
    sendJson(req, res, 403, { error: "origin not allowed" });
    return;
  }

  setCors(req, res);
  if (req.method === "OPTIONS") {
    res.statusCode = 204;
    res.end();
    return;
  }

  if (!checkAuth(req)) {
    sendJson(req, res, 401, { error: "unauthorized" });
    return;
  }

  let reqUrl;
  try {
    reqUrl = new URL(req.url || "/", `http://${req.headers.host}`);
  } catch {
    sendJson(req, res, 400, { error: "invalid request url" });
    return;
  }

  if (req.method === "GET" && reqUrl.pathname === "/health") {
    const health = await getHealthStatus();
    sendJson(req, res, 200, health);
    return;
  }

  if (req.method === "POST" && reqUrl.pathname === "/slice") {
    if (activeJobs >= OPTS.concurrency) {
      sendJson(req, res, 429, { error: "worker busy, try again shortly" });
      return;
    }
    const contentType = String(req.headers["content-type"] || "");
    if (!/^multipart\/form-data\b/i.test(contentType)) {
      sendJson(req, res, 400, { error: "expected multipart/form-data" });
      return;
    }
    const maxUploads = Math.max(2, OPTS.concurrency * 2);
    if (activeUploads >= maxUploads) {
      sendJson(req, res, 429, { error: "too many concurrent uploads, try again shortly" });
      return;
    }

    let body;
    activeUploads++;
    try {
      body = await readBody(req, OPTS.maxUploadBytes, UPLOAD_TIMEOUT_MS);
    } catch (err) {
      const status = err instanceof HttpError ? err.status : 400;
      sendJson(req, res, status, { error: err instanceof Error ? err.message : String(err) });
      return;
    } finally {
      activeUploads--;
    }

    let parts;
    try {
      parts = parseMultipart(body, contentType);
    } catch (err) {
      sendJson(req, res, 400, { error: err instanceof Error ? err.message : String(err) });
      return;
    }

    const filePart = parts.find((p) => p.name === "file" && p.filename);
    if (!filePart) {
      sendJson(req, res, 400, { error: "missing file field" });
      return;
    }

    const settingsPart = parts.find((p) => p.name === "settings");
    let settings = {};
    if (settingsPart) {
      try {
        settings = JSON.parse(settingsPart.data.toString("utf8"));
      } catch {
        sendJson(req, res, 400, { error: "invalid settings JSON" });
        return;
      }
    }

    const safeName = sanitizeUploadFilename(filePart.filename);
    if (!safeName) {
      sendJson(req, res, 400, { error: "invalid uploaded filename" });
      return;
    }
    const safeLower = safeName.toLowerCase();
    if (safeLower.endsWith(".step") || safeLower.endsWith(".stp")) {
      sendJson(req, res, 400, {
        error: "OrcaSlicer CLI does not accept raw STEP files directly; convert STEP to STL/3MF before slicing",
      });
      return;
    }

    if (activeJobs >= OPTS.concurrency) {
      sendJson(req, res, 429, { error: "worker busy, try again shortly" });
      return;
    }

    activeJobs++;
    let tmpDir = "";
    try {
      tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), "infoflow-orca-"));
      const resolvedTmp = path.resolve(tmpDir);
      const inputPath = path.join(resolvedTmp, `input_${safeName}`);
      if (!path.resolve(inputPath).startsWith(resolvedTmp + path.sep)) {
        sendJson(req, res, 400, { error: "invalid uploaded filename" });
        return;
      }
      const outputDir = path.join(resolvedTmp, "out");
      await fs.mkdir(outputDir, { recursive: true });
      await fs.writeFile(inputPath, filePart.data);

      const { machineJson, processJson, filamentJson } = await writeOrcaProfiles(resolvedTmp, settings);
      const exportName = "plate_1.gcode.3mf";
      const out3mf = path.join(outputDir, exportName);
      const cliArgs = [
        "--slice",
        "0",
        "--arrange",
        "1",
        "--load-settings",
        `${machineJson};${processJson}`,
        "--load-filaments",
        filamentJson,
        "--export-3mf",
        exportName,
        "--outputdir",
        outputDir,
        inputPath,
      ];

      await runCommand(OPTS.orcaBin, cliArgs, OPTS.timeoutMs);
      const resultBytes = await fs.readFile(out3mf);

      const downloadBase = safeName.replace(/\.[^.]+$/, "").replace(/["\\\r\n]/g, "_") || "model";
      res.statusCode = 200;
      res.setHeader("Content-Type", "application/vnd.ms-package.3dmanufacturing-3dmodel+xml");
      res.setHeader("X-Content-Type-Options", "nosniff");
      res.setHeader("Content-Disposition", `attachment; filename="${downloadBase}.gcode.3mf"`);
      res.setHeader("X-Slice-Stats", JSON.stringify({ engine: "orcaslicer", bytes: resultBytes.length }));
      res.end(resultBytes);
    } catch (err) {
      sendJson(req, res, 500, { error: err instanceof Error ? err.message : String(err) });
    } finally {
      activeJobs--;
      if (tmpDir) {
        await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
      }
    }
    return;
  }

  sendJson(req, res, 404, { error: "not found" });
});

server.headersTimeout = 15_000;
server.requestTimeout = 180_000;
server.keepAliveTimeout = 5_000;

server.listen(OPTS.port, OPTS.host, () => {
  console.log(`InfoFlow OrcaSlicer companion listening on http://${OPTS.host}:${OPTS.port} (bin=${OPTS.orcaBin})`);
  if (OPTS.tokenGenerated) {
    console.log(`Generated auth token (set INFOFLOW_SLICER_TOKEN or --token to reuse): ${OPTS.token}`);
  }
  if (ALLOWED_CORS_ORIGINS.size === 0) {
    console.log("CORS disabled by default (pass --cors-origin <origin> to allow browser_direct requests).");
  }
});
