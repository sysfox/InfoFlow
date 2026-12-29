# Changelog

All notable changes to InfoFlow will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Unified automated release pipeline (`scripts/version.mjs`, `scripts/changelog.mjs`, `scripts/gen-latest-release.mjs`, `release.config.json`, `.github/workflows/release.yml`, and `docs/RELEASING.md`), publishing Master multi-arch images to GHCR and Draft GitHub Releases.
- Build-time version injection via `backend/internal/buildinfo`, CLI `--version`/`version` subcommand, and `/api/v1/system/status` `version` field.
- Sub-node (`infoflow-agent`) manual and automatic OTA updates (`backend/internal/ota`, database migration `0007_agent_ota`, release source sync & auto-dispatch APIs, SemVer downgrade guard in Rust agent, and `Nodes → Releases` OTA panel).

## [0.1.0] - 2026-12-29

### Added
- Initial InfoFlow release: Go API backend, React 19 + `@makeplane/propel` frontend, embedded single-binary mode (`-tags embed_ui`), dual-DB failover & backup/restore ops, and Linux Rust sub-node agent (`infoflow-agent`).

[Unreleased]: https://github.com/sysfox/InfoFlow/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/sysfox/InfoFlow/releases/tag/v0.1.0
