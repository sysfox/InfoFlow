import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { buildReleaseBody, extractChangelogSection } from './changelog.mjs';
import { buildAgentManifest, buildLatestReleaseManifest } from './gen-latest-release.mjs';
import { bumpVersion, checkVersions, parseSemver } from './version.mjs';

function makeTempRepo(version = '0.1.0', overrides = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'infoflow-ver-test-'));
  fs.mkdirSync(path.join(dir, 'backend', 'internal', 'buildinfo'), { recursive: true });
  fs.mkdirSync(path.join(dir, 'frontend'), { recursive: true });
  fs.mkdirSync(path.join(dir, 'agent', 'crates', 'agent-common'), { recursive: true });
  fs.mkdirSync(path.join(dir, 'agent', 'crates', 'compute-agent'), { recursive: true });
  fs.mkdirSync(path.join(dir, 'deploy'), { recursive: true });

  fs.writeFileSync(
    path.join(dir, 'backend', 'internal', 'buildinfo', 'buildinfo.go'),
    `package buildinfo\n\nvar (\n\tVersion = "${overrides.goVersion ?? version}"\n\tCommit = "dev"\n)\n`,
    'utf8'
  );
  fs.writeFileSync(
    path.join(dir, 'frontend', 'package.json'),
    `${JSON.stringify({ name: 'infoflow-frontend', version: overrides.frontendVersion ?? version, dependencies: { react: '^19.0.0' } }, null, 2)}\n`,
    'utf8'
  );
  fs.writeFileSync(
    path.join(dir, 'agent', 'Cargo.toml'),
    `[package]\nname = "infoflow-agent"\nversion = "${overrides.agentVersion ?? version}"\nedition = "2021"\n\n[dependencies]\nserde = { version = "1.0.0", features = ["derive"] }\n`,
    'utf8'
  );
  fs.writeFileSync(
    path.join(dir, 'agent', 'crates', 'agent-common', 'Cargo.toml'),
    `[package]\nname = "agent-common"\nversion = "${overrides.agentCommonVersion ?? version}"\nedition = "2021"\n`,
    'utf8'
  );
  fs.writeFileSync(
    path.join(dir, 'agent', 'crates', 'compute-agent', 'Cargo.toml'),
    `[package]\nname = "infoflow-compute-agent"\nversion = "${overrides.computeAgentVersion ?? version}"\nedition = "2021"\n`,
    'utf8'
  );
  fs.writeFileSync(
    path.join(dir, 'deploy', 'Dockerfile.agent'),
    `FROM alpine:3.21 AS builder\nARG AGENT_VERSION=${overrides.dockerVersion ?? version}\nENV INFOFLOW_AGENT_VERSION=\${AGENT_VERSION}\n`,
    'utf8'
  );
  if (overrides.releaseConfig !== false) {
    fs.writeFileSync(
      path.join(dir, 'release.config.json'),
      `${JSON.stringify(overrides.releaseConfig ?? { minAgentVersion: '0.1.0', minServerVersion: '0.1.0' }, null, 2)}\n`,
      'utf8'
    );
  }
  return dir;
}

test('parseSemver accepts strict X.Y.Z only', () => {
  assert.deepEqual(parseSemver('0.1.0'), { major: 0, minor: 1, patch: 0, text: '0.1.0' });
  assert.deepEqual(parseSemver('12.345.6'), { major: 12, minor: 345, patch: 6, text: '12.345.6' });
  assert.equal(parseSemver('v0.1.0'), null);
  assert.equal(parseSemver('0.1.0-rc.1'), null);
  assert.equal(parseSemver('0.1'), null);
  assert.equal(parseSemver(''), null);
});

test('checkVersions passes when aligned and matching tag', () => {
  const dir = makeTempRepo('0.2.3');
  try {
    const res = checkVersions({ rootDir: dir, tag: 'v0.2.3' });
    assert.equal(res.ok, true);
    assert.equal(res.version, '0.2.3');
    assert.equal(res.errors.length, 0);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('checkVersions catches mismatches, bad tags, and missing config', () => {
  const dir = makeTempRepo('0.2.0', {
    frontendVersion: '0.1.9',
    agentVersion: '0.2.1',
    agentCommonVersion: '0.1.8',
    computeAgentVersion: '0.2.2',
    dockerVersion: '0.1.0',
    releaseConfig: false,
  });
  try {
    const res = checkVersions({ rootDir: dir, tag: 'v0.3.0-beta.1' });
    assert.equal(res.ok, false);
    assert.ok(res.errors.some((e) => e.includes('frontend/package.json')));
    assert.ok(res.errors.some((e) => e.includes('agent/Cargo.toml')));
    assert.ok(res.errors.some((e) => e.includes('agent/crates/agent-common/Cargo.toml')));
    assert.ok(res.errors.some((e) => e.includes('agent/crates/compute-agent/Cargo.toml')));
    assert.ok(res.errors.some((e) => e.includes('deploy/Dockerfile.agent')));
    assert.ok(res.errors.some((e) => e.includes('release.config.json')));
    assert.ok(res.errors.some((e) => e.includes('strictly match')));
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('bumpVersion updates all 6 targets without touching Cargo dependencies and respects dryRun', () => {
  const dir = makeTempRepo('0.1.0');
  try {
    bumpVersion('1.4.2', { rootDir: dir, dryRun: true });
    assert.equal(checkVersions({ rootDir: dir }).version, '0.1.0');

    const res = bumpVersion('1.4.2', { rootDir: dir });
    assert.equal(res.previousVersion, '0.1.0');
    assert.equal(res.version, '1.4.2');
    assert.equal(res.updatedFiles.length, 6);

    const checked = checkVersions({ rootDir: dir, tag: 'v1.4.2' });
    assert.equal(checked.ok, true);

    const cargoText = fs.readFileSync(path.join(dir, 'agent', 'Cargo.toml'), 'utf8');
    assert.match(cargoText, /version = "1\.4\.2"/);
    assert.match(cargoText, /serde = \{ version = "1\.0\.0"/);
    const computeCargoText = fs.readFileSync(path.join(dir, 'agent', 'crates', 'compute-agent', 'Cargo.toml'), 'utf8');
    assert.match(computeCargoText, /version = "1\.4\.2"/);

    assert.throws(() => bumpVersion('v1.4.3', { rootDir: dir }), /Invalid version/);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('extractChangelogSection and buildReleaseBody format complete release notes', () => {
  const md = `# Changelog

## [Unreleased]

- Future item

## [0.2.0] - 2026-12-29

### Added
- Automated release pipeline
- Master & Agent OTA updates

## [0.1.0] - 2026-12-01

- Initial release

[Unreleased]: https://github.com/sysfox/InfoFlow/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/sysfox/InfoFlow/compare/v0.1.0...v0.2.0
`;
  const section = extractChangelogSection(md, 'v0.2.0');
  assert.match(section, /Automated release pipeline/);
  assert.doesNotMatch(section, /Future item/);
  assert.doesNotMatch(section, /Initial release/);

  const body = buildReleaseBody({
    version: '0.2.0',
    changelogSection: section,
    sha256Sums: 'abc123  infoflow-v0.2.0-linux-amd64.tar.gz',
    releaseConfig: { minAgentVersion: '0.1.0', minServerVersion: '0.1.0' },
    agentManifest: {
      assets: {
        'linux-amd64': {
          file: 'infoflow-agent-v0.2.0-linux-amd64',
          size_bytes: 5432100,
          sha256: 'deadbeef'.repeat(8),
        },
      },
    },
    dockerRegistry: 'ghcr.io/sysfox',
  });
  assert.match(body, /## 更新内容 \(v0\.2\.0\)/);
  assert.match(body, /## 兼容性基线/);
  assert.match(body, /infoflow-agent-v0\.2\.0-linux-amd64/);
  assert.match(body, /5,432,100/);
  assert.match(body, /ghcr\.io\/sysfox\/infoflow:v0\.2\.0/);
  assert.match(body, /\*\*MIT\*\*/);
  assert.match(body, /abc123  infoflow-v0\.2\.0-linux-amd64\.tar\.gz/);
});

test('buildLatestReleaseManifest and buildAgentManifest compute sizes and SHA-256', () => {
  const distDir = fs.mkdtempSync(path.join(os.tmpdir(), 'infoflow-dist-test-'));
  try {
    const sampleFiles = {
      'infoflow-v0.2.0-linux-amd64.tar.gz': Buffer.from('embedded-linux-amd64'),
      'infoflow-v0.2.0-windows-amd64.zip': Buffer.from('embedded-win-amd64'),
      'infoflow-api-v0.2.0-linux-amd64.tar.gz': Buffer.from('api-linux-amd64'),
      'infoflow-frontend-v0.2.0.tar.gz': Buffer.from('frontend-spa'),
      'install-agent.sh': Buffer.from('#!/usr/bin/env bash\n'),
      'install-compute.sh': Buffer.from('#!/usr/bin/env bash\n# compute\n'),
      'install-compute.ps1': Buffer.from('# compute windows installer\n'),
      'infoflow-agent-v0.2.0-linux-amd64': Buffer.from('agent-amd64-elf'),
      'infoflow-agent-v0.2.0-linux-arm64': Buffer.from('agent-arm64-elf'),
      'infoflow-compute-agent-v0.2.0-linux-amd64': Buffer.from('compute-agent-amd64-elf'),
      'infoflow-compute-agent-v0.2.0-linux-arm64': Buffer.from('compute-agent-arm64-elf'),
      'infoflow-compute-agent-v0.2.0-windows-amd64.exe': Buffer.from('compute-agent-win-amd64-pe'),
    };
    for (const [name, data] of Object.entries(sampleFiles)) {
      fs.writeFileSync(path.join(distDir, name), data);
    }
    const files = Object.keys(sampleFiles);
    const cfg = { minAgentVersion: '0.1.0', minServerVersion: '0.1.0' };

    const latest = buildLatestReleaseManifest({
      version: '0.2.0',
      repo: 'sysfox/InfoFlow',
      dir: distDir,
      files,
      releaseDate: '2026-12-29',
      releaseNotes: 'Notes',
      releaseConfig: cfg,
    });
    assert.equal(latest.version, '0.2.0');
    assert.equal(latest.tag, 'v0.2.0');
    assert.equal(latest.assets['embedded-linux-amd64'].file, 'infoflow-v0.2.0-linux-amd64.tar.gz');
    assert.equal(latest.assets['embedded-linux-amd64'].size_bytes, sampleFiles['infoflow-v0.2.0-linux-amd64.tar.gz'].byteLength);
    const expectedSha = crypto.createHash('sha256').update(sampleFiles['infoflow-v0.2.0-linux-amd64.tar.gz']).digest('hex');
    assert.equal(latest.assets['embedded-linux-amd64'].sha256, expectedSha);
    assert.equal(latest.assets['api-linux-amd64'].file, 'infoflow-api-v0.2.0-linux-amd64.tar.gz');
    assert.equal(latest.assets['frontend'].file, 'infoflow-frontend-v0.2.0.tar.gz');
    assert.equal(latest.assets['install-agent'].file, 'install-agent.sh');
    assert.equal(latest.assets['install-compute-sh'].file, 'install-compute.sh');
    assert.equal(latest.assets['install-compute-ps1'].file, 'install-compute.ps1');

    const agent = buildAgentManifest({
      version: '0.2.0',
      repo: 'sysfox/InfoFlow',
      dir: distDir,
      files,
      releaseDate: '2026-12-29',
      releaseNotes: 'Notes',
      releaseConfig: cfg,
    });
    assert.equal(Object.keys(agent.assets).length, 5);
    assert.equal(agent.assets['linux-amd64'].arch, 'amd64');
    assert.equal(agent.assets['linux-arm64'].arch, 'arm64');
    assert.equal(agent.assets['compute-linux-amd64'].agent_kind, 'compute');
    assert.equal(agent.assets['compute-linux-amd64'].os, 'linux');
    assert.equal(agent.assets['compute-linux-amd64'].arch, 'amd64');
    assert.equal(agent.assets['compute-linux-arm64'].agent_kind, 'compute');
    assert.equal(agent.assets['compute-linux-arm64'].os, 'linux');
    assert.equal(agent.assets['compute-linux-arm64'].arch, 'arm64');
    assert.equal(agent.assets['compute-windows-amd64'].agent_kind, 'compute');
    assert.equal(agent.assets['compute-windows-amd64'].os, 'windows');
    assert.equal(agent.assets['compute-windows-amd64'].arch, 'amd64');
    const expectedAgentSha = crypto.createHash('sha256').update(sampleFiles['infoflow-agent-v0.2.0-linux-amd64']).digest('hex');
    assert.equal(agent.assets['linux-amd64'].sha256, expectedAgentSha);
    const expectedComputeWinSha = crypto.createHash('sha256').update(sampleFiles['infoflow-compute-agent-v0.2.0-windows-amd64.exe']).digest('hex');
    assert.equal(agent.assets['compute-windows-amd64'].sha256, expectedComputeWinSha);
  } finally {
    fs.rmSync(distDir, { recursive: true, force: true });
  }
});
