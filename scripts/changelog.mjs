#!/usr/bin/env node
/**
 * Extract a version section from CHANGELOG.md and format GitHub Release notes
 * with CHANGELOG update content, compatibility baseline, Agent info, container
 * image tags, SHA256 checksums, and license notes.
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);

export function extractChangelogSection(markdown, version) {
  const cleanVer = String(version ?? '').trim().replace(/^v/i, '');
  if (!cleanVer) return '';
  const escaped = cleanVer.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const lines = String(markdown ?? '').replace(/\r\n/g, '\n').split('\n');
  const headingRe = new RegExp(`^##\\s+\\[?v?${escaped}\\]?(?:\\s|$|\\s*-)`, 'i');

  let startIdx = -1;
  for (let i = 0; i < lines.length; i++) {
    if (headingRe.test(lines[i])) {
      startIdx = i + 1;
      break;
    }
  }
  if (startIdx < 0) return '';

  let endIdx = lines.length;
  for (let i = startIdx; i < lines.length; i++) {
    if (/^##\s+/.test(lines[i]) || /^\[[^\]]+\]:\s+https?:\/\//.test(lines[i])) {
      endIdx = i;
      break;
    }
  }
  return lines.slice(startIdx, endIdx).join('\n').trim();
}

export function buildReleaseBody({
  version,
  changelogSection = '',
  sha256Sums = '',
  agentManifest = null,
  releaseConfig = null,
  dockerRegistry = '',
} = {}) {
  const cleanVer = String(version ?? '').trim().replace(/^v/i, '');
  const parts = [];

  parts.push(`## 更新内容 (v${cleanVer})`);
  if (changelogSection && changelogSection.trim()) {
    parts.push(changelogSection.trim());
  } else {
    parts.push(`发布 InfoFlow v${cleanVer}（未在 \`CHANGELOG.md\` 中找到对应版本段落，完整提交记录请参见下方对比链接）。`);
  }

  const minAgent = releaseConfig?.minAgentVersion ?? agentManifest?.minAgentVersion ?? '';
  const minServer = releaseConfig?.minServerVersion ?? agentManifest?.minServerVersion ?? '';
  if (minAgent || minServer) {
    parts.push('');
    parts.push('## 兼容性基线');
    if (minAgent) parts.push(`- **最低子节点 Agent 版本**: \`v${minAgent}\``);
    if (minServer) parts.push(`- **最低主节点 Server 版本**: \`v${minServer}\``);
  }

  const agentAssets = agentManifest?.assets && typeof agentManifest.assets === 'object'
    ? Object.entries(agentManifest.assets)
    : [];
  if (agentAssets.length > 0) {
    parts.push('');
    parts.push('## 子节点 Agent 信息');
    parts.push('| 平台 | 文件 | 大小 (Bytes) | SHA-256 |');
    parts.push('| :--- | :--- | ---: | :--- |');
    for (const [key, entry] of agentAssets) {
      const sizeStr = Number.isFinite(entry.size_bytes) ? entry.size_bytes.toLocaleString('en-US') : '-';
      const sha = entry.sha256 ? `\`${entry.sha256}\`` : '-';
      parts.push(`| \`${key}\` | \`${entry.file}\` | ${sizeStr} | ${sha} |`);
    }
  }

  const reg = String(dockerRegistry ?? '').trim().replace(/\/+$/, '');
  if (reg) {
    parts.push('');
    parts.push('## 容器镜像');
    parts.push('```bash');
    parts.push(`docker pull ${reg}/infoflow:v${cleanVer}`);
    parts.push(`docker pull ${reg}/infoflow-backend:v${cleanVer}`);
    parts.push(`docker pull ${reg}/infoflow-frontend:v${cleanVer}`);
    parts.push('```');
  }

  if (sha256Sums && sha256Sums.trim()) {
    parts.push('');
    parts.push('## SHA256 校验值');
    parts.push('```text');
    parts.push(sha256Sums.trim());
    parts.push('```');
    parts.push('');
    parts.push('> 完整校验文件见附件 `SHA256SUMS.txt`。校验示例：`sha256sum -c SHA256SUMS.txt` 或 PowerShell `Get-FileHash <file> -Algorithm SHA256`。');
  }

  parts.push('');
  parts.push('## 开源协议提示');
  parts.push('- 纯 API 后端（`infoflow-api-*`）与 Linux 子节点 Agent（`infoflow-agent-*`）遵循 **MIT** 协议。');
  parts.push('- 独立前端（`infoflow-frontend-*`）与内嵌前端的一体化单二进制（`infoflow-v*`）因使用 `@makeplane/propel` 设计系统，前端部分遵循 **AGPL-3.0-only** 协议。');

  return `${parts.join('\n')}\n`;
}

function runCli(argv) {
  const cmd = argv[0];
  const args = {};
  for (let i = 1; i < argv.length; i++) {
    const key = argv[i];
    if (key.startsWith('--') && i + 1 < argv.length && !argv[i + 1].startsWith('--')) {
      args[key.slice(2)] = argv[++i];
    }
  }

  if (cmd === 'extract') {
    const file = args.file || 'CHANGELOG.md';
    const version = args.version;
    if (!version) throw new Error('--version is required');
    const md = fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : '';
    const section = extractChangelogSection(md, version);
    if (args.out) {
      fs.writeFileSync(args.out, section ? `${section}\n` : '', 'utf8');
    } else {
      process.stdout.write(section ? `${section}\n` : '');
    }
    return;
  }

  if (cmd === 'build-body') {
    const version = args.version;
    if (!version) throw new Error('--version is required');
    const changelogFile = args.changelog || 'CHANGELOG.md';
    const md = fs.existsSync(changelogFile) ? fs.readFileSync(changelogFile, 'utf8') : '';
    const changelogSection = extractChangelogSection(md, version);
    const sha256Sums = args.sha256 && fs.existsSync(args.sha256) ? fs.readFileSync(args.sha256, 'utf8') : '';
    const agentManifestPath = args['agent-manifest'];
    const agentManifest = agentManifestPath && fs.existsSync(agentManifestPath)
      ? JSON.parse(fs.readFileSync(agentManifestPath, 'utf8'))
      : null;
    const configPath = args.config || 'release.config.json';
    const releaseConfig = fs.existsSync(configPath)
      ? JSON.parse(fs.readFileSync(configPath, 'utf8'))
      : null;
    const dockerRegistry = args['docker-registry'] || '';
    const body = buildReleaseBody({
      version,
      changelogSection,
      sha256Sums,
      agentManifest,
      releaseConfig,
      dockerRegistry,
    });
    if (args.out) {
      fs.writeFileSync(args.out, body, 'utf8');
    } else {
      process.stdout.write(body);
    }
    return;
  }

  console.error(
    'Usage: node scripts/changelog.mjs <extract|build-body> --version <X.Y.Z> ' +
    '[--file|--changelog CHANGELOG.md] [--sha256 SHA256SUMS.txt] ' +
    '[--agent-manifest agent-manifest.json] [--config release.config.json] ' +
    '[--docker-registry ghcr.io/owner] [--out path]'
  );
  process.exit(1);
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  try {
    runCli(process.argv.slice(2));
  } catch (err) {
    console.error(`[ERROR] ${err.message}`);
    process.exit(1);
  }
}
