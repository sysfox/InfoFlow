#!/usr/bin/env node
/**
 * Generate latest-release.json and agent-manifest.json describing packaged
 * InfoFlow server binaries, frontend bundle, installer script, and Linux
 * Rust agent binaries with exact byte sizes and SHA-256 digests.
 */
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { extractChangelogSection } from './changelog.mjs';

const __filename = fileURLToPath(import.meta.url);

const SERVER_ASSET_MATCHERS = [
  { key: 'embedded-linux-amd64', re: /^infoflow-v.+-linux-amd64\.tar\.gz$/i },
  { key: 'embedded-linux-arm64', re: /^infoflow-v.+-linux-arm64\.tar\.gz$/i },
  { key: 'embedded-darwin-amd64', re: /^infoflow-v.+-darwin-amd64\.tar\.gz$/i },
  { key: 'embedded-darwin-arm64', re: /^infoflow-v.+-darwin-arm64\.tar\.gz$/i },
  { key: 'embedded-windows-amd64', re: /^infoflow-v.+-windows-amd64\.zip$/i },
  { key: 'api-linux-amd64', re: /^infoflow-api-v.+-linux-amd64\.tar\.gz$/i },
  { key: 'api-linux-arm64', re: /^infoflow-api-v.+-linux-arm64\.tar\.gz$/i },
  { key: 'api-windows-amd64', re: /^infoflow-api-v.+-windows-amd64\.zip$/i },
  { key: 'frontend', re: /^infoflow-frontend-v.+\.tar\.gz$/i },
  { key: 'install-agent', re: /^install-agent\.sh$/i },
  { key: 'install-compute-sh', re: /^install-compute\.sh$/i },
  { key: 'install-compute-ps1', re: /^install-compute\.ps1$/i },
];

const AGENT_ASSET_MATCHERS = [
  { key: 'linux-amd64', agent_kind: 'gateway', os: 'linux', arch: 'amd64', re: /^infoflow-agent-v.+-linux-amd64$/i },
  { key: 'linux-arm64', agent_kind: 'gateway', os: 'linux', arch: 'arm64', re: /^infoflow-agent-v.+-linux-arm64$/i },
  { key: 'compute-linux-amd64', agent_kind: 'compute', os: 'linux', arch: 'amd64', re: /^infoflow-compute-agent-v.+-linux-amd64$/i },
  { key: 'compute-linux-arm64', agent_kind: 'compute', os: 'linux', arch: 'arm64', re: /^infoflow-compute-agent-v.+-linux-arm64$/i },
  { key: 'compute-windows-amd64', agent_kind: 'compute', os: 'windows', arch: 'amd64', re: /^infoflow-compute-agent-v.+-windows-amd64(?:\.exe)?$/i },
];

function computeFileMeta(dir, base) {
  const fullPath = path.join(dir, base);
  const buf = fs.readFileSync(fullPath);
  const sha256 = crypto.createHash('sha256').update(buf).digest('hex');
  return { size_bytes: buf.byteLength, sha256 };
}

export function buildLatestReleaseManifest({
  version,
  repo = 'sysfox/InfoFlow',
  dir = null,
  files = [],
  releaseDate = new Date().toISOString().slice(0, 10),
  releaseNotes = '',
  releaseConfig = null,
}) {
  const cleanVer = String(version ?? '').trim().replace(/^v/i, '');
  const tag = `v${cleanVer}`;
  const baseUrl = `https://github.com/${repo}/releases/download/${tag}`;
  const assets = {};

  for (const fileName of files) {
    const base = path.basename(fileName);
    for (const m of SERVER_ASSET_MATCHERS) {
      if (m.re.test(base) && !assets[m.key]) {
        const entry = {
          file: base,
          url: `${baseUrl}/${base}`,
        };
        if (dir && fs.existsSync(path.join(dir, base))) {
          const meta = computeFileMeta(dir, base);
          entry.size_bytes = meta.size_bytes;
          entry.sha256 = meta.sha256;
        }
        assets[m.key] = entry;
      }
    }
  }

  return {
    version: cleanVer,
    tag,
    releaseDate,
    minAgentVersion: releaseConfig?.minAgentVersion ?? '',
    minServerVersion: releaseConfig?.minServerVersion ?? '',
    releaseNotes: String(releaseNotes ?? '').trim(),
    assets,
  };
}

export function buildAgentManifest({
  version,
  repo = 'sysfox/InfoFlow',
  dir = null,
  files = [],
  releaseDate = new Date().toISOString().slice(0, 10),
  releaseNotes = '',
  releaseConfig = null,
}) {
  const cleanVer = String(version ?? '').trim().replace(/^v/i, '');
  const tag = `v${cleanVer}`;
  const baseUrl = `https://github.com/${repo}/releases/download/${tag}`;
  const assets = {};

  for (const fileName of files) {
    const base = path.basename(fileName);
    for (const m of AGENT_ASSET_MATCHERS) {
      if (m.re.test(base) && !assets[m.key]) {
        const entry = {
          agent_kind: m.agent_kind,
          os: m.os,
          arch: m.arch,
          file: base,
          url: `${baseUrl}/${base}`,
          size_bytes: 0,
          sha256: '',
        };
        if (dir && fs.existsSync(path.join(dir, base))) {
          const meta = computeFileMeta(dir, base);
          entry.size_bytes = meta.size_bytes;
          entry.sha256 = meta.sha256;
        }
        assets[m.key] = entry;
      }
    }
  }

  return {
    version: cleanVer,
    tag,
    releaseDate,
    minAgentVersion: releaseConfig?.minAgentVersion ?? '',
    minServerVersion: releaseConfig?.minServerVersion ?? '',
    releaseNotes: String(releaseNotes ?? '').trim(),
    assets,
  };
}

function runCli(argv) {
  const args = {};
  for (let i = 0; i < argv.length; i++) {
    const key = argv[i];
    if (key.startsWith('--') && i + 1 < argv.length && !argv[i + 1].startsWith('--')) {
      args[key.slice(2)] = argv[++i];
    }
  }
  const version = args.version;
  const dir = args.dir;
  const repo = args.repo || 'sysfox/InfoFlow';
  const out = args.out || (dir ? path.join(dir, 'latest-release.json') : 'latest-release.json');
  const agentOut = args['agent-out'] || (dir ? path.join(dir, 'agent-manifest.json') : 'agent-manifest.json');
  const changelogFile = args.changelog || 'CHANGELOG.md';
  const configFile = args.config || 'release.config.json';

  if (!version || !dir) {
    throw new Error(
      'Usage: node scripts/gen-latest-release.mjs --version <X.Y.Z> --dir <dist-all> ' +
      '[--repo owner/name] [--changelog CHANGELOG.md] [--config release.config.json] ' +
      '[--out latest-release.json] [--agent-out agent-manifest.json]'
    );
  }

  const files = fs.readdirSync(dir).filter((name) => {
    const st = fs.statSync(path.join(dir, name));
    return st.isFile();
  }).sort();

  const md = fs.existsSync(changelogFile) ? fs.readFileSync(changelogFile, 'utf8') : '';
  const releaseNotes = extractChangelogSection(md, version);
  const releaseConfig = fs.existsSync(configFile)
    ? JSON.parse(fs.readFileSync(configFile, 'utf8'))
    : null;

  const latestManifest = buildLatestReleaseManifest({
    version,
    repo,
    dir,
    files,
    releaseNotes,
    releaseConfig,
  });
  const agentManifest = buildAgentManifest({
    version,
    repo,
    dir,
    files,
    releaseNotes,
    releaseConfig,
  });

  fs.mkdirSync(path.dirname(path.resolve(out)), { recursive: true });
  fs.writeFileSync(out, `${JSON.stringify(latestManifest, null, 2)}\n`, 'utf8');
  fs.mkdirSync(path.dirname(path.resolve(agentOut)), { recursive: true });
  fs.writeFileSync(agentOut, `${JSON.stringify(agentManifest, null, 2)}\n`, 'utf8');

  console.log(
    `[MANIFESTS OK] ${out} (${Object.keys(latestManifest.assets).length} assets), ` +
    `${agentOut} (${Object.keys(agentManifest.assets).length} agent assets)`
  );
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  try {
    runCli(process.argv.slice(2));
  } catch (err) {
    console.error(`[ERROR] ${err.message}`);
    process.exit(1);
  }
}
