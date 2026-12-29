# AGENTS.md

基于项目历史提炼的协作规范。改代码前先读相关目录，改完按对应层级验证。

## 1. 架构与目录

- `backend/` — Go 1.26 API（`chi/v5`, `pgx/v5`, `go-redis/v9`），可选 `-tags embed_ui` 单二进制内嵌前端。
- `frontend/` — React 19 + Vite + TypeScript + Tailwind CSS v4（`pnpm`），MIT 本地 design tokens（`src/styles/tokens.css`）。
- `agent/` — Rust workspace（Linux 子节点守护进程 + vendored 3D 打印机协议 crates），静态 musl 构建，保留 lib target 供集成测试。
- `deploy/` & `Dockerfile` & `vercel.json` & `.railway/` — 部署与反向代理配置。
- `scripts/` — 构建、版本同步、变更日志、Agent 安装脚本（`install-agent.sh` 须保持 LF 行尾）。
- `tests/` — 6 层隔离测试（`deploy_config_suite.py` / Go unit / Go integration / Rust / Frontend / `api_security_suite.py`）。

## 2. 铁律（来自历史修复）

### 认证、权限与隔离
- 实例管理员校验只认显式 `users.is_system_admin`；变更全局 Agent 发布等高危操作必须校验系统管理员。
- 活跃会话必须拒绝已禁用用户，禁止复活已吊销会话；`Setup` 仅允许首次初始化且防并发 DoS；登录防时序泄露。
- 所有写操作遵循 CSRF / scheme-aware `Origin` 校验（含 `OptionalAuth` 与 `TerminalWS`）；敏感运维接口（备份校验/恢复等）强制 `RequireSessionOnly`（拒绝 PAT）。
- 严格多租户/工作区/项目 RBAC：阻止 guest/viewer 修改评论；移除/降级 owner 时重分配 `workspaces.owner_id`；SSE 与通知必须过滤 guest 无权事件。
- 前端切号/登出时清理 Query Cache（保持 `auth.me` observer），cookie 模式勿发送过期 bearer token，校验登录 redirect，及时关闭 `CONNECTING` 态 WebSSH。

### 数据库、网络与弹性
- 变更型 `Query`/`QueryRow` 必须路由至 write pool；保留 `rows.Err()` 检查；`BIGSERIAL` 迁移注意序列重置；迁移检查保持只读。
- 必须兼容 Redis 缺失/降级（PG 会话回退 + 内存限流 + 本地 SSE）与双库故障切换；`X-Forwarded-For` 仅信任配置的代理；限流器与内存 map 必须有界。
- Webhook 与外部请求必须防 DNS rebinding 与内网/保留 IP SSRF，告警带冷却去重。
- 生产 Compose 端口绑定 `127.0.0.1` 并强制认证；Vercel 保持严格 CSP（`script-src 'self'`），前端直连后端 `VITE_API_BASE_URL` 而非 rewrite 代理 SSE/WS。

### Agent、文件系统与安装器
- 文件/备份/附件路径严防目录穿越、符号链接根删除、特殊文件 OOM 与临时文件竞态；删除或覆盖前先校验路径边界。
- Agent 更新器禁用 HTTP 重定向、限制下载体积、串行化并发更新、强制 SHA-256 与 `--version` 冒烟测试；`systemctl` 防止选项注入，校验 PID 范围，阻塞操作 offload；PTY 杜绝 FD double-close 与槽位泄漏。
- 远程 `power`/`exec`/`PTY`/WS update 受本地 capability 上限约束；授权码通过 `INFOFLOW_AUTH_CODE` 环境变量传递，禁止命令行明文暴露。
- `install-agent.sh` 禁止对自定义 `--config` 执行破坏性 `rm -rf`/`chmod`。

### 许可证、前端与 UI 文案
- **MIT 纯净**：禁止重新引入 Plane、`@makeplane/propel` 或任何 AGPL 依赖与引用。
- **极简 UI**：遵循近期重构风格，不添加冗余的副标题、长描述、提示语或重复 notice；界面自解释。
- **i18n 对称**：所有用户可见文案走 `i18next`，同步更新 `frontend/src/i18n/locales/en/` 与 `zh-CN/`，保持 key 完全一致。
- **前端细节**：SSE 校验 `Content-Type` 并在断流/重连时 resync；文件下载正确解析 JSON 错误并延迟释放 blob URL；附件与 Wiki 图片保持 canonical URL 并在删除时清理文件。

## 3. 提交、版本与交付

- **提交格式**：Conventional Commits — `<type>(<scope>): <imperative summary>`，如 `fix(agent/printers): ...`、`refactor(frontend/settings): ...`、`feat(backend/printers): ...`。
- **单主题提交**：按模块或层次拆分（如 agent / backend / frontend / ci / docs），不混入无关重构或构建产物（`target/`、`tests/reports/` 等）。
- **版本对齐**：修改版本号或发版逻辑时同步维护 `release.config.json` 与 `CHANGELOG.md`，并通过 `node scripts/version.mjs check`。
- **默认分支**：`master`。

## 4. 验证命令

按改动范围运行最小必要集合；跨层改动使用统一脚本（`.\tests\run-all.ps1` / `./tests/run-all.sh`）。

| 范围 | 命令 |
| :--- | :--- |
| 版本与脚本 | `node scripts/version.mjs check && node --test scripts/version.test.mjs` |
| 部署/安全静态守卫 | `python3 -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v` |
| Shell 语法 | `sh -n deploy/entrypoint.sh && bash -n scripts/install-agent.sh && bash -n tests/run-all.sh` |
| 后端单测 | `cd backend && go vet ./... && go test -race -count=1 ./...` |
| 后端集成 | `.\tests\run-all.ps1 -Mode integration`（或 `./tests/run-all.sh --mode integration`） |
| Rust Agent | `cargo test --manifest-path agent/Cargo.toml --workspace` |
| 前端 | `cd frontend && pnpm typecheck && pnpm test && pnpm build` |
| 全栈 E2E | `.\tests\run-all.ps1 -Mode e2e`（需 Docker；复用镜像加 `-SkipBuild`） |

> Windows PowerShell 5.1 中用 `;` 串联命令，不要使用 `&&`。
