#!/usr/bin/env node
/**
 * Unified version checker & bumper for InfoFlow.
 *
 * Syncs:
 *   - backend/internal/buildinfo/buildinfo.go (Version = "X.Y.Z")
 *   - frontend/package.json                   ("version": "X.Y.Z")
 *   - agent/Cargo.toml                        ([package] version = "X.Y.Z")
 *   - agent/crates/agent-common/Cargo.toml    ([package] version = "X.Y.Z")
 *   - agent/crates/compute-agent/Cargo.toml   ([package] version = "X.Y.Z")
 *   - deploy/Dockerfile.agent                 (ARG AGENT_VERSION=X.Y.Z)
 * Validates:
 *   - release.config.json                     (minAgentVersion, minServerVersion)
 *   - optional --tag vX.Y.Z
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
export const REPO_ROOT = path.resolve(__dirname, '..');

const SEMVER_RE = /^(\d+)\.(\d+)\.(\d+)$/;
const TAG_RE = /^v(\d+)\.(\d+)\.(\d+)$/;
const GO_VER_RE = /^(\s*Version\s*=\s*")([^"]+)(")/m;
const PKG_VER_RE = /^(\s*"version"\s*:\s*")([^"]+)(")/m;
const DOCKER_AGENT_VER_RE = /^(ARG\s+AGENT_VERSION=)(\S+)/m;

export function parseSemver(input) {
  const raw = String(input ?? '').trim();
  const m = SEMVER_RE.exec(raw);
  if (!m) return null;
  const major = Number(m[1]);
  const minor = Number(m[2]);
  const patch = Number(m[3]);
  if (!Number.isSafeInteger(major) || !Number.isSafeInteger(minor) || !Number.isSafeInteger(patch)) {
    return null;
  }
  return { major, minor, patch, text: `${major}.${minor}.${patch}` };
}

function readRepoPaths(rootDir) {
  return {
    goBuildInfoPath: path.join(rootDir, 'backend', 'internal', 'buildinfo', 'buildinfo.go'),
    frontendPkgPath: path.join(rootDir, 'frontend', 'package.json'),
    agentCargoPath: path.join(rootDir, 'agent', 'Cargo.toml'),
    agentCommonCargoPath: path.join(rootDir, 'agent', 'crates', 'agent-common', 'Cargo.toml'),
    computeAgentCargoPath: path.join(rootDir, 'agent', 'crates', 'compute-agent', 'Cargo.toml'),
    agentDockerPath: path.join(rootDir, 'deploy', 'Dockerfile.agent'),
    releaseConfigPath: path.join(rootDir, 'release.config.json'),
  };
}

/**
 * Find and read or replace `version = "..."` strictly inside `[package]` of Cargo.toml
 * so dependency versions in `[dependencies]` or other tables are never touched.
 */
function findCargoPackageVersionMatch(text) {
  const pkgHeaderRe = /^\[package\]\s*(?:#.*)?$/m;
  const headerMatch = pkgHeaderRe.exec(text);
  if (!headerMatch) return null;

  const sectionStart = headerMatch.index + headerMatch[0].length;
  const rest = text.slice(sectionStart);
  const nextSectionMatch = /^\[[^\]]+\]/m.exec(rest);
  const sectionEnd = nextSectionMatch ? sectionStart + nextSectionMatch.index : text.length;
  const section = text.slice(sectionStart, sectionEnd);

  const verRe = /^([ \t]*version[ \t]*=[ \t]*")([^"]+)(")/m;
  const vm = verRe.exec(section);
  if (!vm) return null;

  return {
    version: vm[2],
    start: sectionStart + vm.index,
    end: sectionStart + vm.index + vm[0].length,
    prefix: vm[1],
    suffix: vm[3],
  };
}

export function checkVersions({ rootDir = REPO_ROOT, tag = null } = {}) {
  const {
    goBuildInfoPath,
    frontendPkgPath,
    agentCargoPath,
    agentCommonCargoPath,
    computeAgentCargoPath,
    agentDockerPath,
    releaseConfigPath,
  } = readRepoPaths(rootDir);
  const errors = [];

  let canonicalVer = null;

  if (fs.existsSync(goBuildInfoPath)) {
    const goText = fs.readFileSync(goBuildInfoPath, 'utf8');
    const gm = GO_VER_RE.exec(goText);
    const goVer = gm ? gm[2] : null;
    if (!goVer || !parseSemver(goVer)) {
      errors.push(`backend/internal/buildinfo/buildinfo.go Version "${goVer}" is not a valid X.Y.Z semver`);
    } else {
      canonicalVer = goVer;
    }
  } else {
    errors.push('Missing backend/internal/buildinfo/buildinfo.go');
  }

  let frontendVer = null;
  if (fs.existsSync(frontendPkgPath)) {
    const pkgText = fs.readFileSync(frontendPkgPath, 'utf8');
    const parsedPkg = JSON.parse(pkgText);
    frontendVer = parsedPkg?.version ?? null;
    if (!frontendVer || !parseSemver(frontendVer)) {
      errors.push(`frontend/package.json version "${frontendVer}" is not a valid X.Y.Z semver`);
    } else if (canonicalVer && frontendVer !== canonicalVer) {
      errors.push(`frontend/package.json version (${frontendVer}) != backend/internal/buildinfo/buildinfo.go (${canonicalVer})`);
    }
  } else {
    errors.push('Missing frontend/package.json');
  }

  let agentVer = null;
  if (fs.existsSync(agentCargoPath)) {
    const cargoText = fs.readFileSync(agentCargoPath, 'utf8');
    const cm = findCargoPackageVersionMatch(cargoText);
    agentVer = cm ? cm.version : null;
    if (!agentVer || !parseSemver(agentVer)) {
      errors.push(`agent/Cargo.toml [package] version "${agentVer}" is not a valid X.Y.Z semver`);
    } else if (canonicalVer && agentVer !== canonicalVer) {
      errors.push(`agent/Cargo.toml [package] version (${agentVer}) != backend/internal/buildinfo/buildinfo.go (${canonicalVer})`);
    }
  } else {
    errors.push('Missing agent/Cargo.toml');
  }

  let agentCommonVer = null;
  if (fs.existsSync(agentCommonCargoPath)) {
    const cargoText = fs.readFileSync(agentCommonCargoPath, 'utf8');
    const cm = findCargoPackageVersionMatch(cargoText);
    agentCommonVer = cm ? cm.version : null;
    if (!agentCommonVer || !parseSemver(agentCommonVer)) {
      errors.push(`agent/crates/agent-common/Cargo.toml [package] version "${agentCommonVer}" is not a valid X.Y.Z semver`);
    } else if (canonicalVer && agentCommonVer !== canonicalVer) {
      errors.push(`agent/crates/agent-common/Cargo.toml [package] version (${agentCommonVer}) != backend/internal/buildinfo/buildinfo.go (${canonicalVer})`);
    }
  } else {
    errors.push('Missing agent/crates/agent-common/Cargo.toml');
  }

  let computeAgentVer = null;
  if (fs.existsSync(computeAgentCargoPath)) {
    const cargoText = fs.readFileSync(computeAgentCargoPath, 'utf8');
    const cm = findCargoPackageVersionMatch(cargoText);
    computeAgentVer = cm ? cm.version : null;
    if (!computeAgentVer || !parseSemver(computeAgentVer)) {
      errors.push(`agent/crates/compute-agent/Cargo.toml [package] version "${computeAgentVer}" is not a valid X.Y.Z semver`);
    } else if (canonicalVer && computeAgentVer !== canonicalVer) {
      errors.push(`agent/crates/compute-agent/Cargo.toml [package] version (${computeAgentVer}) != backend/internal/buildinfo/buildinfo.go (${canonicalVer})`);
    }
  } else {
    errors.push('Missing agent/crates/compute-agent/Cargo.toml');
  }

  let dockerAgentVer = null;
  if (fs.existsSync(agentDockerPath)) {
    const dockerText = fs.readFileSync(agentDockerPath, 'utf8');
    const dm = DOCKER_AGENT_VER_RE.exec(dockerText);
    dockerAgentVer = dm ? dm[2] : null;
    if (!dockerAgentVer || !parseSemver(dockerAgentVer)) {
      errors.push(`deploy/Dockerfile.agent AGENT_VERSION "${dockerAgentVer}" is not a valid X.Y.Z semver`);
    } else if (canonicalVer && dockerAgentVer !== canonicalVer) {
      errors.push(`deploy/Dockerfile.agent AGENT_VERSION (${dockerAgentVer}) != backend/internal/buildinfo/buildinfo.go (${canonicalVer})`);
    }
  } else {
    errors.push('Missing deploy/Dockerfile.agent');
  }

  let releaseConfig = null;
  if (fs.existsSync(releaseConfigPath)) {
    releaseConfig = JSON.parse(fs.readFileSync(releaseConfigPath, 'utf8'));
    if (!parseSemver(releaseConfig.minAgentVersion)) {
      errors.push(`release.config.json minAgentVersion "${releaseConfig.minAgentVersion}" is invalid semver`);
    }
    if (!parseSemver(releaseConfig.minServerVersion)) {
      errors.push(`release.config.json minServerVersion "${releaseConfig.minServerVersion}" is invalid semver`);
    }
  } else {
    errors.push('Missing release.config.json');
  }

  if (tag !== null) {
    const tagMatch = TAG_RE.exec(String(tag).trim());
    if (!tagMatch) {
      errors.push(`Tag "${tag}" must strictly match vMAJOR.MINOR.PATCH`);
    } else {
      const tagVer = `${tagMatch[1]}.${tagMatch[2]}.${tagMatch[3]}`;
      if (!parseSemver(tagVer)) {
        errors.push(`Tag "${tag}" is not a valid X.Y.Z semver`);
      } else if (canonicalVer && tagVer !== canonicalVer) {
        errors.push(`Tag "${tag}" (${tagVer}) != repository version (${canonicalVer})`);
      }
    }
  }

  return {
    ok: errors.length === 0,
    version: canonicalVer,
    frontendVersion: frontendVer,
    agentVersion: agentVer,
    agentCommonVersion: agentCommonVer,
    computeAgentVersion: computeAgentVer,
    dockerAgentVersion: dockerAgentVer,
    releaseConfig,
    errors,
  };
}

export function bumpVersion(newVersion, { rootDir = REPO_ROOT, dryRun = false } = {}) {
  const parsed = parseSemver(newVersion);
  if (!parsed) {
    throw new Error(`Invalid version "${newVersion}". Expected MAJOR.MINOR.PATCH.`);
  }
  const {
    goBuildInfoPath,
    frontendPkgPath,
    agentCargoPath,
    agentCommonCargoPath,
    computeAgentCargoPath,
    agentDockerPath,
  } = readRepoPaths(rootDir);

  const goText = fs.readFileSync(goBuildInfoPath, 'utf8');
  const gm = GO_VER_RE.exec(goText);
  if (!gm) throw new Error('Could not find Version in backend/internal/buildinfo/buildinfo.go');
  const previousVersion = gm[2];
  const nextGoText = goText.replace(GO_VER_RE, `$1${parsed.text}$3`);

  const pkgText = fs.readFileSync(frontendPkgPath, 'utf8');
  if (!PKG_VER_RE.test(pkgText)) throw new Error('Could not find version in frontend/package.json');
  const nextPkgText = pkgText.replace(PKG_VER_RE, `$1${parsed.text}$3`);

  const cargoText = fs.readFileSync(agentCargoPath, 'utf8');
  const cm = findCargoPackageVersionMatch(cargoText);
  if (!cm) throw new Error('Could not find [package] version in agent/Cargo.toml');
  const nextCargoText =
    cargoText.slice(0, cm.start) + `${cm.prefix}${parsed.text}${cm.suffix}` + cargoText.slice(cm.end);

  const commonCargoText = fs.readFileSync(agentCommonCargoPath, 'utf8');
  const ccm = findCargoPackageVersionMatch(commonCargoText);
  if (!ccm) throw new Error('Could not find [package] version in agent/crates/agent-common/Cargo.toml');
  const nextCommonCargoText =
    commonCargoText.slice(0, ccm.start) + `${ccm.prefix}${parsed.text}${ccm.suffix}` + commonCargoText.slice(ccm.end);

  const computeCargoText = fs.readFileSync(computeAgentCargoPath, 'utf8');
  const cpm = findCargoPackageVersionMatch(computeCargoText);
  if (!cpm) throw new Error('Could not find [package] version in agent/crates/compute-agent/Cargo.toml');
  const nextComputeCargoText =
    computeCargoText.slice(0, cpm.start) + `${cpm.prefix}${parsed.text}${cpm.suffix}` + computeCargoText.slice(cpm.end);

  const dockerText = fs.readFileSync(agentDockerPath, 'utf8');
  if (!DOCKER_AGENT_VER_RE.test(dockerText)) {
    throw new Error('Could not find ARG AGENT_VERSION in deploy/Dockerfile.agent');
  }
  const nextDockerText = dockerText.replace(DOCKER_AGENT_VER_RE, `$1${parsed.text}`);

  if (!dryRun) {
    fs.writeFileSync(goBuildInfoPath, nextGoText, 'utf8');
    fs.writeFileSync(frontendPkgPath, nextPkgText, 'utf8');
    fs.writeFileSync(agentCargoPath, nextCargoText, 'utf8');
    fs.writeFileSync(agentCommonCargoPath, nextCommonCargoText, 'utf8');
    fs.writeFileSync(computeAgentCargoPath, nextComputeCargoText, 'utf8');
    fs.writeFileSync(agentDockerPath, nextDockerText, 'utf8');
  }

  return {
    previousVersion,
    version: parsed.text,
    dryRun,
    updatedFiles: [
      'backend/internal/buildinfo/buildinfo.go',
      'frontend/package.json',
      'agent/Cargo.toml',
      'agent/crates/agent-common/Cargo.toml',
      'agent/crates/compute-agent/Cargo.toml',
      'deploy/Dockerfile.agent',
    ],
  };
}

function runCli(argv) {
  const cmd = argv[0];
  if (cmd === 'check') {
    let tag = null;
    for (let i = 1; i < argv.length; i++) {
      if (argv[i] === '--tag' && argv[i + 1]) tag = argv[++i];
    }
    const res = checkVersions({ tag });
    if (!res.ok) {
      console.error('[VERSION CHECK FAILED]');
      for (const err of res.errors) console.error(`  - ${err}`);
      process.exit(1);
    }
    console.log(
      `[VERSION OK] version=${res.version} ` +
      `minAgent=${res.releaseConfig.minAgentVersion} minServer=${res.releaseConfig.minServerVersion}` +
      (tag ? ` tag=${tag}` : '')
    );
    return;
  }

  if (cmd === 'bump') {
    const newVer = argv[1];
    const dryRun = argv.includes('--dry-run');
    if (!newVer) {
      console.error('Usage: node scripts/version.mjs bump <X.Y.Z> [--dry-run]');
      process.exit(1);
    }
    const res = bumpVersion(newVer, { dryRun });
    const mode = dryRun ? 'DRY-RUN' : 'UPDATED';
    console.log(`[VERSION ${mode}] ${res.previousVersion} -> ${res.version}`);
    for (const f of res.updatedFiles) console.log(`  - ${f}`);
    return;
  }

  console.error('Usage: node scripts/version.mjs <check [--tag vX.Y.Z] | bump <X.Y.Z> [--dry-run]>');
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
