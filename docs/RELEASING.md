# 发版与子节点 OTA 运维指南（Releasing Guide）

本仓库采用**统一版本号发版策略**（一个 `vMAJOR.MINOR.PATCH` tag 同时构建并发布：主节点 GHCR 多架构容器镜像、前后端二进制/归档产物、以及 Linux Rust 子节点 `infoflow-agent` 静态二进制）。

- **主节点（Master）**：通过 **GHCR 容器镜像**发布与升级（不使用主节点自更新 OTA）。
- **子节点（Sub-Node Agent）**：支持**手动与自动 OTA 更新**（主节点从 GitHub Releases / 自定义镜像源同步校验二进制 → 通过 WebSocket 下发更新 → Agent 校验 SHA-256 与 `--version` 冒烟测试后原子热替换重启）。

---

## 1. 日常发版步骤

1. **同步版本号**（严格三段式 `MAJOR.MINOR.PATCH`）：
   ```bash
   node scripts/version.mjs bump 0.2.0
   ```
   该命令会同步更新以下 6 处：
   - `backend/internal/buildinfo/buildinfo.go`（`Version`）
   - `frontend/package.json`（`version`）
   - `agent/Cargo.toml`（仅 `[package]` 段下的 `version`）
   - `agent/crates/agent-common/Cargo.toml`（仅 `[package]` 段下的 `version`）
   - `agent/crates/compute-agent/Cargo.toml`（仅 `[package]` 段下的 `version`）
   - `deploy/Dockerfile.agent`（`ARG AGENT_VERSION`）

   > 若本次变更涉及**不兼容的 Agent WebSocket 协议或 API 改动**，请同时手动调高根目录 `release.config.json` 中的 `minAgentVersion` 或 `minServerVersion`。普通功能/补丁版本无需改动。

2. **更新 `CHANGELOG.md`**：
   将 `## [Unreleased]` 下的条目归档到 `## [0.2.0] - YYYY-MM-DD`，并更新文末的对比链接。`Release` 工作流会自动提取该段落写入 GitHub Release 正文、`latest-release.json` 及 `agent-manifest.json`。

3. **本地校验并运行测试**：
   ```powershell
   node scripts/version.mjs check
   node --test scripts/version.test.mjs
   python -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v
   cd backend; go vet ./...; go test -race -count=1 ./...; cd ..
   cargo test --manifest-path agent/Cargo.toml
   cd frontend; pnpm typecheck; pnpm test; pnpm build; cd ..
   ```

4. **提交并精确推送单个 tag**：
   ```bash
   git add backend/internal/buildinfo/buildinfo.go frontend/package.json agent/Cargo.toml agent/crates/agent-common/Cargo.toml agent/crates/compute-agent/Cargo.toml deploy/Dockerfile.agent CHANGELOG.md
   git commit -m "chore(release): v0.2.0"
   git tag -a v0.2.0 -m "Release v0.2.0"
   git push origin master v0.2.0
   ```

   > 务必使用 `git push origin master vX.Y.Z` 精确推送单个新 tag。

5. **审核并发布 Draft Release**：
   - GitHub Actions `Release` 工作流会自动运行并产出：
     - **GHCR 多架构主节点镜像**（`linux/amd64` + `linux/arm64`，标签 `vX.Y.Z`、`X.Y`、`latest`）：
       - `ghcr.io/sysfox/infoflow`（一体化单二进制含内嵌前端）
       - `ghcr.io/sysfox/infoflow-backend`（纯 API 后端）
       - `ghcr.io/sysfox/infoflow-frontend`（独立 Nginx 前端）
     - **Draft GitHub Release**（`InfoFlow v0.2.0`），附件包括：
       - `infoflow-v<ver>-{linux,darwin}-{amd64,arm64}.tar.gz`、`infoflow-v<ver>-windows-amd64.zip`（一体化服务端）
       - `infoflow-api-v<ver>-linux-{amd64,arm64}.tar.gz`、`infoflow-api-v<ver>-windows-amd64.zip`（纯 API 后端）
       - `infoflow-frontend-v<ver>.tar.gz`（独立前端 SPA）
       - `infoflow-agent-v<ver>-linux-{amd64,arm64}`（静态 musl Linux Gateway Agent 裸二进制）
       - `infoflow-compute-agent-v<ver>-linux-{amd64,arm64}`（静态 musl Linux Compute Agent 裸二进制）
       - `infoflow-compute-agent-v<ver>-windows-amd64.exe`（Windows Compute Agent 可执行文件）
       - `install-agent.sh`（Gateway Agent 一键安装脚本快照）
       - `install-compute.sh`（Linux Compute Agent 一键安装脚本快照）
       - `install-compute.ps1`（Windows Compute Agent 一键安装脚本快照）
       - `agent-manifest.json`（子节点 OTA 自动发现与校验清单）
       - `latest-release.json`（全量发布资产下载索引）
       - `SHA256SUMS.txt`（全部附件的 SHA-256 校验值）
   - 核对产物与 Release 正文无误后，在 GitHub Release 页面点击 **Publish release** 并勾选 **Set as the latest release**。

> **安全试跑**：如需在打 tag 前验证完整打包与清单生成链路，可在 GitHub Actions 页面手动触发 `Release` 工作流并保持 `dry_run = true`。

---

## 2. 主节点升级（GHCR）

```bash
docker pull ghcr.io/sysfox/infoflow:v0.2.0
# 单文件 Compose：仅更新应用容器，避免连带重启 PostgreSQL / Redis
docker compose -f deploy/docker-compose.yml --profile all-in-one up -d --no-deps app
# 容器面板（1Panel / Portainer / Coolify / Dokploy）：拆分部署 infra 与 app 两个栈，
# 基础设施（deploy/docker-compose.infra.yml）只需部署一次，日常仅重部署应用栈（deploy/docker-compose.app.yml）
docker compose -f deploy/docker-compose.app.yml --profile all-in-one up -d
```

所有发布镜像、二进制产物、独立前端与 Linux Agent 均遵循 **MIT** 协议。

---

## 3. 子节点 Agent 手动 / 自动 OTA 机制

### 管理员入口
实例系统管理员进入 **Nodes → Releases** 即可使用「云端 Agent OTA 与自动更新」面板（也可通过 `/api/v1/admin/agent-ota/*` 调用）：

- **手动同步与下发**：
  - 点击 **检查更新**：拉取 `{update_base_url}/agent-manifest.json` 并展示远端最新版本与可用架构。
  - 点击 **同步版本包**：下载 `linux/amd64` 与 `linux/arm64` 静态二进制，严格校验字节数上限、精确 `size_bytes` 与 **SHA-256** 后写入主节点 `node_releases` 并设为 `latest`（若同版本已存在且 SHA-256 一致则幂等跳过；若 SHA-256 不一致则拒绝覆盖）。
  - 点击 **同步并更新在线节点**：同步完成后，向所有在线且开启 `auto_update`、当前版本严格低于最新版的节点下发更新指令（SemVer 防降级）。
  - 仍保留手动上传本地二进制包与单节点/批量触发更新功能。

- **自动 OTA 策略**（持久化于数据库 `agent_ota_settings` 表）：
  - **定时检查新版本**（`auto_check_enabled` + `check_interval_minutes`，默认每 `360` 分钟）
  - **自动同步新 Agent 版本包**（`auto_sync_releases`，默认开启）
  - **自动推送更新至在线/重连节点**（`auto_update_nodes`，默认关闭）：开启后，主节点同步到新版本时会自动推送给在线节点，离线节点在下次重连上报 `hello` 时也会自动补推升级。
  - **Agent 端周期自检**：`infoflow-agent` 也会按本地 `auto_update_check_sec` 定期向主节点 `/api/v1/agent/releases/latest` 查询，仅在远端版本严格高于本地版本时才自动更新。

### 安全校验链（Fail-Closed）
1. 主节点从发布源下载时校验 HTTPS（除非显式开启 `INFOFLOW_UPDATE_ALLOW_INSECURE_HTTP=true`）、禁用凭据 URL、拦截内网/回环 IP（SSRF 防护）、校验跳转域名（仅允许同源或 GitHub 官方 Release 域名）、严格校验 `size_bytes` 与 `SHA-256`。
2. Agent 收到更新指令或自检更新时，校验同源下载地址、`Content-Length`/`size_bytes`、`SHA-256`，并对临时二进制执行 `--version` 冒烟测试（严格断言等于 `infoflow-agent <version>`）后才原子替换并重启。
3. **本地上限原则**：节点本地 `/etc/infoflow-agent/config.toml` 中若配置了 `auto_update = false`，主节点无法远程覆盖强制升级。

### 注意事项
- 自动推送更新需要主节点配置 **`INFOFLOW_PUBLIC_URL`**（例如 `https://infoflow.example.com`），否则主节点无法构造有效的签名下载地址，会跳过自动推送。

---

## 4. 自定义镜像源（`update_base_url`）

若服务器访问 GitHub Releases 较慢，可在 **Nodes → Releases** 的策略设置中填入与 GitHub `releases/latest/download/` **目录结构完全一致的扁平 HTTPS 目录地址**（或设置环境变量 `INFOFLOW_UPDATE_BASE_URL`）：

```text
https://mirror.example.com/sysfox/InfoFlow/releases/latest/download
```

启用后，主节点会统一从该扁平目录拉取 `agent-manifest.json`、`infoflow-agent-v<ver>-linux-amd64` 与 `infoflow-agent-v<ver>-linux-arm64`，不会回退直连 GitHub。
