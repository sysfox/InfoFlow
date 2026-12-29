# Railway 部署与 Infrastructure as Code 模板

InfoFlow 已同时适配两种 Railway 部署方式：

1. **GitHub 仓库一键自动识别（单服务一体化）**：仓库根目录提供 [`Dockerfile`](../Dockerfile)（默认 `BUILD_EMBED_UI=1`，内嵌 React 前端 + Go API 单二进制）。在 Railway 导入 `sysfox/InfoFlow` 即可自动识别并构建，无需手动填写 Dockerfile 路径或构建参数。
2. **Railway Infrastructure as Code（完整栈一键编排）**：使用 Railway 官方现行 GA 规范 [`.railway/railway.ts`](./railway.ts)（**替代已弃用且将于 `2027-01-01` 停止读取的 `railway.json` / `railway.toml`**），一次声明：
   - 托管 **PostgreSQL**（`postgres`）
   - 托管 **Redis**（`redis`）
   - 持久化 **Volume**（`infoflow-data`，5 GB，挂载于 `/app/data`，统一存放附件、备份、汇报和 Agent 发布包）
   - **InfoFlow** 主服务（自动连接内网 `DATABASE_URL` / `REDIS_URL`，自动生成并密封 `INFOFLOW_SIGNING_SECRET`，配置 `/healthz` 健康检查与重启策略）

> **说明**：Railway 已弃用旧版 Config as Code（`railway.json` / `railway.toml`），新服务无法再启用，且将于 `2027-01-01` 彻底停止读取。因此本项目统一采用 `.railway/railway.ts` + 根目录 `Dockerfile`。

## 方式 A：Railway CLI 一键创建完整栈（推荐）

要求：Railway CLI `>= 5.42.1`（安装参考 [docs.railway.com/cli](https://docs.railway.com/cli)）。

```bash
# 1. 安装 IaC SDK（仅需在 .railway 目录安装，不污染仓库根目录）
cd .railway && npm install && cd ..

# 2. 登录并关联（或新建）Railway 项目
railway login
railway link

# 3. 预览变更
railway config plan

# 4. 应用配置并部署完整栈
railway config apply
```

部署完成后，在 Railway 控制台打开 `infoflow` 服务的 **Settings → Networking → Public Networking → Generate Domain** 生成公网 HTTPS 域名，然后访问 `https://<your-domain>/setup` 完成首次初始化。

- **自动适配的环境变量**：后端已内置以下 Railway 运行时环境变量回退（显式设置 `INFOFLOW_*` 时以显式值为准）：
  - `PORT` → `INFOFLOW_ADDR`（监听 `:$PORT`）
  - `DATABASE_URL` → `INFOFLOW_DATABASE_URL`
  - `REDIS_URL` → `INFOFLOW_REDIS_URL`
  - `RAILWAY_PUBLIC_DOMAIN` → `INFOFLOW_PUBLIC_URL`（自动补全 `https://`，用于子节点安装脚本与自动更新地址）
  - `RAILWAY_VOLUME_MOUNT_PATH` → 附件/备份/汇报/Agent 发布包的默认存储根目录
  - `RAILWAY_ENVIRONMENT` / `RAILWAY_PUBLIC_DOMAIN` 存在时 `INFOFLOW_COOKIE_SECURE` 默认启用 `true`
- **持久化卷权限**：Railway Volume 默认以 `root:root` 挂载；根目录 [`Dockerfile`](../Dockerfile) 通过 [`deploy/entrypoint.sh`](../deploy/entrypoint.sh) 在启动时自动创建并授权数据子目录，然后通过 `su-exec` 降权为非 root 用户 `infoflow`（UID 10001）运行主进程，无需手动设置 `RAILWAY_RUN_UID=0`。
- **并发启动等待**：Railway 不支持 `depends_on`，后端启动时内置 `INFOFLOW_DB_STARTUP_WAIT`（默认 `30s`）指数退避重试，等待 PostgreSQL 就绪。

## 方式 B：Dashboard 直接导入 GitHub 仓库

1. 打开 [railway.com/new](https://railway.com/new) → **Deploy from GitHub repo** → 选择 `sysfox/InfoFlow`。
2. 在同一项目中点击 **+ New → Database → Add PostgreSQL**（可选再添加 **Redis**）。
3. 为 `infoflow` 服务挂载一个 **Volume**，挂载路径填 `/app/data`。
4. 在 `infoflow` 服务的 **Variables** 中添加引用变量：
   - `DATABASE_URL=${{Postgres.DATABASE_URL}}`
   - `REDIS_URL=${{Redis.REDIS_URL}}`（如已添加 Redis）
   - `INFOFLOW_SIGNING_SECRET=<随机 64 位十六进制密钥>`
5. 在 **Settings → Networking** 点击 **Generate Domain**，访问 `/setup` 初始化管理员与工作区。

## 发布为公开一键部署按钮

在 Railway 项目控制台进入 **Settings → Generate Template from Project** 创建并发布模板后，可将生成的模板链接填入 `README.md`：

```markdown
[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/<YOUR_TEMPLATE_CODE>)
```

## 可选：前后端分离部署

若需将前端与后端拆分为两个独立 Railway 服务，可在各自服务的 **Settings** 中分别指定 `RAILWAY_DOCKERFILE_PATH=deploy/Dockerfile.backend` 与 `RAILWAY_DOCKERFILE_PATH=deploy/Dockerfile.frontend`（参考 [`deploy/docker-compose.yml`](../deploy/docker-compose.yml)）。
