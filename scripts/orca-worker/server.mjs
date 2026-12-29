#!/usr/bin/env node
/**
 * InfoFlow External OrcaSlicer Worker Companion (MIT License, zero dependencies).
 *
 * Wraps an externally installed `orca-slicer` CLI so users can offload full C++
 * slicing (organic tree supports, Arachne walls, STEP import) to their own PC
 * (`browser_direct` on 127.0.0.1) or an external server (`remote_proxy`).
 *
 * Usage:
 *   node scripts/orca-worker/server.mjs --port 7123
 *   node scripts/orca-worker/server.mjs --host 0.0.0.0 --port 7123 --token <secret> --orca-bin orca-slicer
 */

import { spawn } from "node:child_process";
import fs from "node:fs/promises";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import crypto from "node:crypto";

function parseArgs(argv) {
  const opts = {
    host: "127.0.0.1",
    port: 7123,
    token: process.env.INFOFLOW_SLICER_TOKEN || "",
    orcaBin: process.env.ORCA_SLICER_BIN || "orca-slicer",
    corsOrigin: process.env.INFOFLOW_CORS_ORIGIN || "*",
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
      opts.port = Number(v) || 7123;
      i++;
    } else if (k === "--token" && v) {
      opts.token = v;
      i++;
    } else if (k === "--orca-bin" && v) {
      opts.orcaBin = v;
      i++;
    } else if (k === "--cors-origin" && v) {
      opts.corsOrigin = v;
      i++;
    } else if (k === "--concurrency" && v) {
      opts.concurrency = Math.max(1, Math.min(8, Number(v) || 1));
      i++;
    }
  }
  return opts;
}

const OPTS = parseArgs(process.argv.slice(2));
let activeJobs = 0;

function setCors(res) {
  res.setHeader("Access-Control-Allow-Origin", OPTS.corsOrigin);
  res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
  res.setHeader("Access-Control-Allow-Headers", "Authorization, Content-Type");
  res.setHeader("Access-Control-Expose-Headers", "Content-Disposition, X-Slice-Stats");
}

function checkAuth(req) {
  if (!OPTS.token) return true;
  const auth = req.headers.authorization || "";
  const expected = `Bearer ${OPTS.token}`;
  const a = Buffer.from(auth);
  const b = Buffer.from(expected);
  if (a.length !== b.length) return false;
  return crypto.timingSafeEqual(a, b);
}

function sendJson(res, status, obj) {
  setCors(res);
  res.statusCode = status;
  res.setHeader("Content-Type", "application/json; charset=utf-8");
  res.end(JSON.stringify(obj));
}

function runCommand(bin, args, timeoutMs) {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, args, {
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: process.platform === "win32",
    });
    let stdout = "";
    let stderr = "";
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
      reject(new Error(`orca-slicer timed out after ${timeoutMs}ms`));
    }, timeoutMs);
    child.stdout.on("data", (d) => {
      stdout += d.toString();
    });
    child.stderr.on("data", (d) => {
      stderr += d.toString();
    });
    child.on("error", (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on("close", (code) => {
      clearTimeout(timer);
      if (code === 0) resolve({ stdout, stderr });
      else reject(new Error(`orca-slicer exited with code ${code}: ${stderr.slice(-400) || stdout.slice(-400)}`));
    });
  });
}

async function readBody(req, maxBytes) {
  const chunks = [];
  let total = 0;
  for await (const chunk of req) {
    total += chunk.length;
    if (total > maxBytes) {
      throw new Error("upload exceeds limit");
    }
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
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
  setCors(res);
  if (req.method === "OPTIONS") {
    res.statusCode = 204;
    res.end();
    return;
  }

  if (!checkAuth(req)) {
    sendJson(res, 401, { error: "unauthorized" });
    return;
  }

  const reqUrl = new URL(req.url || "/", `http://${req.headers.host || "localhost"}`);

  if (req.method === "GET" && reqUrl.pathname === "/health") {
    try {
      const { stdout, stderr } = await runCommand(OPTS.orcaBin, ["--version"], 5000);
      const version = (stdout || stderr).trim().split(/\r?\n/)[0] || "detected";
      sendJson(res, 200, { ok: true, engine: "orcaslicer", version });
    } catch (err) {
      sendJson(res, 200, { ok: false, engine: "orcaslicer", version: "", error: err.message });
    }
    return;
  }

  if (req.method === "POST" && reqUrl.pathname === "/slice") {
    if (activeJobs >= OPTS.concurrency) {
      sendJson(res, 429, { error: "worker busy, try again shortly" });
      return;
    }
    activeJobs++;
    let tmpDir = "";
    try {
      const body = await readBody(req, OPTS.maxUploadBytes);
      const parts = parseMultipart(body, req.headers["content-type"]);
      const filePart = parts.find((p) => p.name === "file" && p.filename);
      if (!filePart) {
        sendJson(res, 400, { error: "missing file field" });
        return;
      }

      const settingsPart = parts.find((p) => p.name === "settings");
      let settings = {};
      if (settingsPart) {
        try {
          settings = JSON.parse(settingsPart.data.toString("utf8"));
        } catch {
          sendJson(res, 400, { error: "invalid settings JSON" });
          return;
        }
      }

      const safeName = filePart.filename.replace(/[^\w.-]+/g, "_") || "model.stl";
      const safeLower = safeName.toLowerCase();
      if (safeLower.endsWith(".step") || safeLower.endsWith(".stp")) {
        sendJson(res, 400, {
          error: "OrcaSlicer CLI does not accept raw STEP files directly; convert STEP to STL/3MF before slicing",
        });
        return;
      }
      tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), "infoflow-orca-"));
      const inputPath = path.join(tmpDir, safeName);
      const outputDir = path.join(tmpDir, "out");
      await fs.mkdir(outputDir, { recursive: true });
      await fs.writeFile(inputPath, filePart.data);

      const { machineJson, processJson, filamentJson } = await writeOrcaProfiles(tmpDir, settings);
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

      res.statusCode = 200;
      res.setHeader("Content-Type", "application/vnd.ms-package.3dmanufacturing-3dmodel+xml");
      res.setHeader("Content-Disposition", `attachment; filename="${safeName.replace(/\.[^.]+$/, "")}.gcode.3mf"`);
      res.setHeader("X-Slice-Stats", JSON.stringify({ engine: "orcaslicer", bytes: resultBytes.length }));
      res.end(resultBytes);
    } catch (err) {
      sendJson(res, 500, { error: err instanceof Error ? err.message : String(err) });
    } finally {
      activeJobs--;
      if (tmpDir) {
        await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
      }
    }
    return;
  }

  sendJson(res, 404, { error: "not found" });
});

server.listen(OPTS.port, OPTS.host, () => {
  console.log(`InfoFlow OrcaSlicer companion listening on http://${OPTS.host}:${OPTS.port} (bin=${OPTS.orcaBin})`);
});
