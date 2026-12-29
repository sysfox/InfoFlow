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
    const child = spawn(bin, args, { stdio: ["ignore", "pipe", "pipe"] });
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
      tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), "infoflow-orca-"));
      const inputPath = path.join(tmpDir, safeName);
      const outputDir = path.join(tmpDir, "out");
      await fs.mkdir(outputDir, { recursive: true });
      await fs.writeFile(inputPath, filePart.data);

      const out3mf = path.join(outputDir, "plate_1.gcode.3mf");
      const cliArgs = [
        "--slice",
        "0",
        "--export-3mf",
        out3mf,
        "--outputdir",
        outputDir,
        ...buildCliOverrideArgs(settings),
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
