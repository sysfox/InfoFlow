# InfoFlow

基于 **Go + PostgreSQL + Redis** 与 **React 19 + Tailwind CSS v4** 构建的极简高能团队协作面板。

- **前后端完全可独立部署**：纯静态 SPA（`frontend/dist/`）+ 无状态 Go API 二进制（无 CGO，`12.53 MB`）。
- **可选单二进制一体化部署**：编译时加入 `-tags embed_ui` 即可通过 `go:embed` 内嵌前端（`14.16 MB`），生产环境零 Node 运行时依赖。
- **低资源占用 + 水平扩容**：PostgreSQL 负责持久存储与全文检索，Redis 负责会话、热点缓存、限流与多副本 SSE Pub/Sub 实时同步。

## 核心功能

- **认证与权限**：首启初始化向导、邮箱/密码（`argon2id`）、可选公开注册开关、Cookie + Bearer 双模式认证、Personal API Token（敏感操作隔离）、工作区/项目双层 RBAC（`owner`/`admin`/`member`/`guest` + `is_private`）。
- **邀请机制**：支持绑定邮箱的单次邀请与可重复公开链接，支持预分配项目，有效邀请支持未登录用户一步完成注册并加入。
- **任务协作**：项目自动初始化 5 组默认状态；支持 **看板（`@dnd-kit` + base-62 分数排序拖拽）**、**列表**、**表格** 三视图、多维筛选、子任务、Markdown 详情抽屉、评论、活动日志与附件（HMAC 签名短期直链 + 防 XSS 嗅探）。
- **规划与文档**：Iterations/Cycles（迭代）、Modules（模块）、嵌套层级 Markdown 文档（工作区级/项目级，支持图片粘贴/上传插入）以及 `Ctrl/Cmd+K` 全局搜索面板（PG `tsvector` + 中文 `ILIKE`）。
- **实时同步**：基于 `fetch` 流式读取的 SSE（支持跨域 Bearer 头），由 Redis Pub/Sub 跨副本广播最小失效事件并按项目权限过滤。
- **子节点管理（类哪吒面板）**：内置 Linux Rust 轻量级后台守护进程（`agent/`，静态 musl ~5.5 MB），支持主节点授权码强制绑定（防伪/防复用/过期吊销）、实时状态遥测与历史图表（CPU/内存/Swap/磁盘/网络速率与总流量/负载/连接数/温度/进程）、交互式 WebSSH PTY 终端、远程命令与批量/Cron 任务、文件管理、进程与 systemd 服务控制、电源管理、TCP/HTTP 服务监控、阈值告警与 HMAC Webhook、带 SHA-256 校验与 `--version` 冒烟测试的原子自动更新、以及一键引导式安装脚本（`/api/v1/agent/install.sh`）。详见 [安全与功能审计报告](docs/audits/2026-12-29-node-management-audit.md)。

## 目录结构

```text
InfoFlow/
├── backend/       # Go 1.26 API 服务（chi/v5, pgx/v5, go-redis/v9）
├── frontend/      # React 19 + Vite + TypeScript + Tailwind CSS v4
├── agent/         # Rust Linux 子节点后台守护程序（tokio, rustls, openpty）
├── .railway/      # Railway IaC 一键编排模板（railway.ts + 使用指南）
├── deploy/        # Dockerfile.backend / Dockerfile.frontend / Dockerfile.agent / docker-compose.yml / nginx.conf
├── Dockerfile     # 根目录一体化镜像（Railway / 容器平台零配置自动识别）
├── vercel.json    # 根目录 Vercel 配置（兼容未设置 Root Directory 的一键导入）
├── release.config.json # 统一发版兼容性基线（minAgentVersion / minServerVersion）
├── CHANGELOG.md   # 版本变更日志
├── scripts/       # build.ps1 / install-agent.sh / version.mjs / changelog.mjs / gen-latest-release.mjs / verify-nodes-e2e.py
└── docs/          # 设计文档、实施计划、审计报告与 RELEASING.md
```

## 快速启动

### 1. Docker Compose（推荐）

```bash
# 仅开发依赖（PostgreSQL + Redis）
docker compose -f deploy/docker-compose.yml --profile dev up -d

# 前后端分离部署（PG + Redis + API + Nginx 前端）
docker compose -f deploy/docker-compose.yml --profile split up -d --build

# 一体化单容器部署（PG + Redis + 内嵌前端的 Go 单二进制）
docker compose -f deploy/docker-compose.yml --profile all-in-one up -d --build

# 仅更新应用容器，不重启 PostgreSQL / Redis
docker compose -f deploy/docker-compose.yml --profile all-in-one up -d --build --no-deps app
docker compose -f deploy/docker-compose.yml --profile split up -d --build --no-deps backend frontend

# 容器面板（1Panel / Portainer / Coolify / Dokploy）推荐拆分栈部署：
# 基础设施仅部署一次，后续整栈重部署应用时不会连带重启 PostgreSQL / Redis
docker compose -f deploy/docker-compose.infra.yml up -d
docker compose -f deploy/docker-compose.app.yml --profile all-in-one up -d --build
```

### 2. 本地源码构建（Windows PowerShell）

```powershell
# 一键构建 API 二进制、独立前端、以及内嵌前端的单二进制
.\scripts\build.ps1 -Target all

# 或分别构建
.\scripts\build.ps1 -Target api        # -> dist/infoflow-api.exe
.\scripts\build.ps1 -Target frontend   # -> frontend/dist/
.\scripts\build.ps1 -Target embedded   # -> dist/infoflow.exe
```

### 3. 本地开发联调

```powershell
# 终端 1：启动后端（需先启动 PG 与 Redis）
cd backend
$env:INFOFLOW_DATABASE_URL="postgres://infoflow:infoflow@localhost:5432/infoflow?sslmode=disable"
$env:INFOFLOW_REDIS_URL="redis://localhost:6379/0"
$env:INFOFLOW_CORS_ORIGINS="http://localhost:3000"
go run ./cmd/infoflow

# 终端 2：启动前端（Vite 默认将 /api 代理至 127.0.0.1:8080）
cd frontend
pnpm install
pnpm dev
```

首次访问打开 `/setup` 创建初始管理员与工作区即可开始使用。

### 4. Railway 一键部署

仓库根目录已提供一体化 [`Dockerfile`](Dockerfile)（自动识别，无需手动配置路径），并在 [`.railway/railway.ts`](.railway/railway.ts) 提供符合 Railway Infrastructure as Code 规范的完整栈模板（PostgreSQL + Redis + 5 GB Volume + InfoFlow 服务）。

```bash
cd .railway && npm install && cd ..
railway login && railway link
railway config plan && railway config apply
```

后端已自动适配 `PORT`、`DATABASE_URL`、`REDIS_URL`、`RAILWAY_PUBLIC_DOMAIN`、`RAILWAY_VOLUME_MOUNT_PATH` 等环境变量与并发启动重试。详细步骤与 Dashboard 手动导入说明见 [`.railway/README.md`](.railway/README.md)。

### 5. Vercel 部署前端（前后端分离）

仓库同时提供了 [`frontend/vercel.json`](frontend/vercel.json)（推荐，**Root Directory** 设为 `frontend`）与根目录 [`vercel.json`](vercel.json)（兼容默认 `/` 导入），均已配置 Vite 构建、SPA 路由回退、安全响应头与 `/assets/*` 长缓存。

1. 在 Vercel 导入仓库 `sysfox/InfoFlow`，建议将 **Root Directory** 设为 `frontend`（留空也可通过根目录 `vercel.json` 自动构建）。
2. 在 Vercel **Environment Variables** 中添加（参考 [`frontend/.env.example`](frontend/.env.example)）：
   - `VITE_API_BASE_URL`：你的后端公网地址，例如 `https://infoflow-production.up.railway.app`（**末尾无斜杠**）
   - `VITE_AUTH_MODE`（可选）：留空时，检测到跨域 `VITE_API_BASE_URL` 会自动启用 `bearer` 模式（避免浏览器拦截第三方 Cookie），同源自动使用 `cookie`；若同站子域共享 Cookie（已配置 `INFOFLOW_COOKIE_DOMAIN`），可显式设为 `cookie`
3. 在后端环境变量中添加 Vercel 前端域名至 CORS 白名单并启用 HTTPS Cookie：
   - `INFOFLOW_CORS_ORIGINS=https://<your-app>.vercel.app`（多个域名用逗号分隔）
   - `INFOFLOW_COOKIE_SECURE=true`

> **为什么不通过 Vercel `rewrites` 反向代理 `/api/`？** InfoFlow 的实时同步使用长连接 SSE（`/api/v1/workspaces/:wsId/events`），子节点终端使用 WebSocket（`/terminal/ws`）。通过 `VITE_API_BASE_URL` 直连后端可避免 Vercel Serverless/代理超时限制与连接中断。

## 环境变量

| 变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `INFOFLOW_ADDR` | `:8080` | 后端监听地址 |
| `INFOFLOW_DATABASE_URL` | *必填* | PostgreSQL 连接串 |
| `INFOFLOW_REDIS_URL` | `""` | 可选：Redis 连接串（留空或异常时自动降级为 PG 会话 + 内存限流/缓存 + 本地 SSE） |
| `INFOFLOW_CORS_ORIGINS` | `""` | 分离部署跨域白名单（逗号分隔） |
| `INFOFLOW_ALLOW_REGISTRATION` | `false` | 是否开放自助注册（有效邀请始终可用） |
| `INFOFLOW_COOKIE_SECURE` | `false` | HTTPS 环境设为 `true` |
| `INFOFLOW_COOKIE_DOMAIN` | `""` | 同站子域共享 Cookie（如 `.example.com`） |
| `INFOFLOW_SIGNING_SECRET` | 随机生成 | 附件短期签名 URL 密钥（多副本务必保持一致） |
| `INFOFLOW_SESSION_TTL` | `168h` | 会话有效期 |
| `INFOFLOW_UPLOAD_DIR` | `./data/uploads` | 本地附件存储目录 |
| `INFOFLOW_MAX_UPLOAD_MB` | `20` | 单文件上传上限（MB） |
| `INFOFLOW_SERVE_UI` | `true` | 使用 `-tags embed_ui` 编译时是否托管内嵌前端 |
| `INFOFLOW_LOG_LEVEL` | `info` | `debug\|info\|warn\|error` |
| `INFOFLOW_LOG_FILE` | `""` | 可选：同时追加 JSON 日志至本地文件 |
| `INFOFLOW_AUTO_MIGRATE` | `true` | 启动时是否自动执行数据库迁移 |
| `INFOFLOW_SECONDARY_DATABASE_URL` | `""` | 可选：备库 PostgreSQL 连接串（双库防崩盘） |
| `INFOFLOW_DB_MODE` | `failover` | `failover\|read_replica\|standby_sync` |
| `INFOFLOW_DB_AUTO_FAILBACK` | `false` | 主库恢复后是否自动回切（默认关闭防脑裂） |
| `INFOFLOW_DB_SYNC_INTERVAL` | `5m` | `standby_sync` 模式下逻辑同步间隔 |
| `INFOFLOW_BACKUP_ENABLED` | `true` | 是否开启定期备份调度 |
| `INFOFLOW_BACKUP_INTERVAL` | `24h` | 备份基准周期（`0` 关闭定时备份，仍可手动备份） |
| `INFOFLOW_BACKUP_JITTER` | `0` | 可选：不定期随机抖动范围（如 `30m`） |
| `INFOFLOW_BACKUP_RETENTION_COUNT` | `14` | 最多保留备份数（始终保留最新一份） |
| `INFOFLOW_BACKUP_BEFORE_MIGRATE` | `false` | 有待执行迁移时是否先自动备份 |
| `INFOFLOW_REPORT_ENABLED` | `true` | 是否开启定期日志统计与运维汇报 |
| `INFOFLOW_REPORT_INTERVAL` | `1h` | 汇报周期 |
| `INFOFLOW_REPORT_WEBHOOK_URL` | `""` | 可选：汇报 Webhook 推送地址（支持 HMAC-SHA256 签名） |
| `INFOFLOW_RATE_LIMIT_PER_MIN` | `300` | 全局单 IP 每分钟限流（`0` 关闭） |
| `INFOFLOW_AGENT_RELEASES_DIR` | `./data/agent-releases` | 子节点 Rust Agent 二进制发布存储目录 |
| `INFOFLOW_AGENT_MAX_BINARY_MB` | `64` | 单个 Agent 发布包上传上限（MB） |
| `INFOFLOW_PUBLIC_URL` | `""` | 可选：外部访问地址（用于生成一键安装脚本与自动 OTA 下载 URL） |
| `INFOFLOW_UPDATE_BASE_URL` | GitHub Releases `latest/download` | 可选：子节点 Agent OTA 默认发布源/扁平 HTTPS 镜像地址 |
| `INFOFLOW_UPDATE_CHECK_INTERVAL` | `6h` | 可选：子节点 Agent OTA 默认检查间隔 |

## 子节点快速接入（Linux）

1. 在主节点进入 **Nodes → Releases**，点击 **同步版本包** 从 GitHub Releases / 自定义镜像源自动拉取校验好的 `infoflow-agent`（也可手动上传通过 `deploy/Dockerfile.agent` 构建的静态 musl 二进制），并可按需开启自动同步与自动推送 OTA 更新。
2. 进入 **Nodes → Auth Codes & Install** 创建授权码（支持限制使用次数与有效期，仅展示一次明文）。
3. 在目标 Linux 主机执行引导式一键安装脚本（也可追加 `--master`/`--auth-code`/`--yes` 无交互安装，或 `--upgrade`/`--status`/`--uninstall`）：

```bash
curl -fsSL https://your-infoflow.example.com/api/v1/agent/install.sh | sudo bash
```

## 发版与镜像升级

主节点通过 GHCR 多架构镜像（`ghcr.io/sysfox/infoflow`、`infoflow-backend`、`infoflow-frontend`）发布，子节点 Agent 支持手动与自动 OTA 更新。完整的版本同步、自动化发版流水线、试跑与镜像源配置请参阅 [发版与子节点 OTA 运维指南](docs/RELEASING.md) 与 [CHANGELOG.md](CHANGELOG.md)。

## 运维与高可用 CLI / API

```powershell
# 数据库双向迁移与回滚
infoflow migrate status
infoflow migrate dry-run --direction up
infoflow migrate up
infoflow migrate down --steps 1
infoflow migrate to 0001_init

# 双库状态与手动逻辑同步
infoflow db status
infoflow db sync

# 系统备份、校验与恢复（支持定时 + 不定期抖动 + 手动）
infoflow backup create --note "before release"
infoflow backup list
infoflow backup verify ./data/backups/infoflow-backup-xxx.tar.gz
infoflow backup restore --yes ./data/backups/infoflow-backup-xxx.tar.gz

# 立即生成日志与性能统计汇报
infoflow report generate --format markdown
```

系统拥有者（`owner`）可通过 `/api/v1/admin/*`（变更操作仅限交互式会话）进行集中运维：
- `GET /overview`、`GET /migrations`、`GET /db/status`、`POST /db/failover`、`POST /db/sync`
- `GET /backups`、`POST /backups`、`POST /backups/{backupId}/verify`、`GET /backups/{backupId}/download`、`DELETE /backups/{backupId}`
- `GET /metrics/live`、`GET /reports`、`GET /reports/{reportId}?format=markdown`、`POST /reports/generate`

前端独立部署时可通过构建变量 `VITE_API_BASE_URL`（及可选 `VITE_AUTH_MODE=cookie|bearer`）或在 `index.html` 中注入 `window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.example.com", authMode: "bearer" }` 指定后端地址；同源部署（反向代理或单二进制内嵌）留空即可。跨域地址未显式指定 `authMode` 时会自动启用 `bearer` 模式。

## 分支说明与开源协议

- **`master`**：InfoFlow 主分支。
- **协议**：本项目整体遵循 **MIT** 协议，详见 [LICENSE](LICENSE)。
