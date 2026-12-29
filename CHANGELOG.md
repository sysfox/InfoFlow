# Changelog

InfoFlow 的所有重要变更均记录于此文件。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [语义化版本（Semantic Versioning）](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.1.0] - 2026-12-29

> 首个正式版本（汇总仓库自初始化以来的全部 95 次提交，涵盖核心协作面板、高可用运维、Linux 子节点管理、中英双语国际化、安全加固、自动化测试与统一发版体系）。

### Added
- **后端核心与团队协作 API（Go 1.26）**：
  - 搭建 Go 核心运行时、HTTP 路由与服务入口、PostgreSQL 迁移体系（`0001`–`0007`）、Redis 客户端及 `httpx` 工具层。
  - **认证与权限**：首启初始化向导、邮箱/密码（`argon2id`）、Cookie + Bearer 双模式会话、Personal API Token（PAT 敏感操作隔离）、工作区/项目双层 RBAC（`owner`/`admin`/`member`/`guest` + `is_private`）、实例级系统管理员标识（`users.is_system_admin`）以及单次/可重复公开邀请链接。
  - **项目协作模块**：工作区、项目、自定义状态流与标签、工作项（base-62 分数排序拖拽重排、子任务、评论、活动日志）、迭代（Cycles）、模块（Modules）、嵌套层级 Markdown 文档（Pages）、HMAC 短期签名附件、全局搜索（PG `tsvector` + 中文 `ILIKE`）。
  - **实时同步与无 Redis 优雅降级**：基于 Redis Pub/Sub 的 SSE 实时广播；支持无 Redis 或 Redis 异常场景自动降级为 PostgreSQL 会话、内存限流与本地 SSE 推送。
- **高可用数据库与运维体系**：
  - **双向数据库迁移引擎**：支持 `status`/`up`/`down`/`to`/`history`/`dry-run`、校验和验证、脏状态检测与 CLI 子命令。
  - **双库容灾切换管理器**：支持 `failover` / `read_replica` / `standby_sync` 模式、只读生存模式、备库逻辑同步与手动切换。
  - **备份与恢复引擎**：支持定时、随机抖动、迁移前自动与手动备份，以及归档 SHA-256 校验、下载、恢复与 CLI 子命令。
  - **可观测性与运维接口**：结构化日志统计、HTTP 指标采集与定期运维汇报（支持 Webhook 推送）、`/api/v1/admin/*` 运维接口、全局限流、结构化 Panic 恢复与优雅停机退出。
  - **版本注入与 CLI**：新增 `backend/internal/buildinfo`、`infoflow version`（含 `--version`/`-v`）子命令、启动日志版本输出及 `/api/v1/system/status` `version` 字段。
- **前端 SPA（React 19 + Vite + TypeScript + Tailwind CSS v4 + `@makeplane/propel`）**：
  - 搭建设计 Token、API/SSE 客户端、登录/注册/初始化/邀请接受页及可折叠响应式应用壳（AppShell）。
  - 工作项看板（`@dnd-kit` 拖拽）、列表、表格三视图与详情抽屉；迭代与模块进度追踪；嵌套层级 Markdown 文档编辑器与预览器（支持图片上传/粘贴）；`Ctrl/Cmd+K` 全局命令面板与工作区搜索。
  - 工作区与项目设置（常规、成员与 RBAC、邀请链接、个人资料与安全、PAT 令牌、主题外观）。
  - 类哪吒面板子节点管理仪表盘、实时与历史遥测图表、交互式 WebSSH PTY 终端及远程运维操作界面。
- **中英双语国际化（i18n）**：
  - 接入 `i18next` / `react-i18next` 基础设施与 `en` / `zh-CN` 双语字典，并在设置页提供语言切换器。
  - 完成应用壳、共享 UI、命令面板、认证页、工作区/项目设置、工作项/迭代/模块/文档以及子节点管理与遥测视图的全量国际化。
- **Linux 子节点管理与手动/自动 OTA（`infoflow-agent`）**：
  - 实现轻量级 Rust Linux 后台守护进程与静态 musl 构建镜像（`deploy/Dockerfile.agent`，支持 `linux/amd64`、`linux/arm64`）。
  - 主节点侧实现节点数据模型、WebSocket Hub、授权码强制绑定、引导式一键安装脚本接口（`/api/v1/agent/install.sh`）、实时遥测上报与历史存储。
  - 提供远程命令执行与批量/Cron 定时任务、交互式 WebSSH PTY 终端、远程文件管理、进程与 `systemd` 服务控制、电源操作、TCP/HTTP 服务探测、阈值告警规则/事件与 Webhook 通知、审计日志。
  - 建立完整的子节点手动/自动 OTA 更新机制（迁移 `0007_agent_ota`、`backend/internal/ota`、`/api/v1/workspaces/{wsId}/nodes/releases/{ota,sync}`、`/api/v1/admin/agent-ota/*` 及 `Nodes → Releases` 云端 OTA 面板）：支持从 GitHub Releases 或自定义扁平 HTTPS 镜像源拉取 `agent-manifest.json`、校验并导入二进制、一键同步并更新在线节点、定时自动检查/同步以及离线节点重连自动补推。
- **统一自动化发版与多平台部署**：
  - 建立单一来源版本同步与校验工具链（`release.config.json`、`scripts/version.mjs`、`scripts/changelog.mjs`、`scripts/gen-latest-release.mjs`、`scripts/version.test.mjs`、`docs/RELEASING.md`）。
  - 新增 `.github/workflows/release.yml`：推送 `vX.Y.Z` tag 自动构建并推送多架构主节点镜像至 **GHCR**（`ghcr.io/sysfox/infoflow`、`infoflow-backend`、`infoflow-frontend`），同时产出多平台一体化与纯 API 服务端归档、独立前端包、静态 musl Agent 裸二进制、`install-agent.sh`、`latest-release.json`、`agent-manifest.json`、`SHA256SUMS.txt` 及 Draft GitHub Release（支持 `workflow_dispatch` `dry_run` 试跑）。
  - 提供根目录零配置一体化 `Dockerfile`、`deploy/Dockerfile.{backend,frontend,agent}`、`deploy/docker-compose.yml`（`dev`/`split`/`all-in-one`/`ha`）、Nginx 配置、`scripts/build.ps1`、Railway IaC（`.railway/`）、Vercel 部署配置（含跨域 Bearer/Cookie 自适应认证）、`renovate.json`、`README.md` 及设计/实施/安全审计文档。

### Changed
- 重构 Rust Agent 暴露库目标（`agent/src/lib.rs`），支持独立集成测试套件。
- 新增 `.dockerignore`，扩展 `.gitignore` 忽略 Rust 构建产物与测试报告输出，调大 Nginx 文件上传体积上限。
- 升级 `Dockerfile`、`deploy/Dockerfile.backend` 与 `scripts/build.ps1`，接入编译期 `-ldflags` 版本注入与 OCI 镜像标准标签。

### Security
- **实例与认证权限加固**：强制使用 `users.is_system_admin` 校验实例级管理员与全局 Agent 版本变更操作；活跃会话实时拒绝被禁用用户并防止已吊销会话复活；加固首启 Setup DoS、预初始化注册与活跃用户守卫、登录时序防护、协议感知 `Origin` 校验及 `OptionalAuth` 变更接口 CSRF 校验。
- **协作与运维权限加固**：阻止 `guest`/`viewer` 编辑评论，并在移除/降级工作区拥有者时自动重新指派 `workspaces.owner_id`；`VerifyBackup` 限制为交互式会话；加固 `ResolveBackupPath`、`VerifyArchive`、错误处理与响应头。
- **网络、部署与 CSP 加固**：仅信任 `INFOFLOW_TRUSTED_PROXIES` 传入的 `X-Forwarded-For`；限制内存限流器容量并修复 Redis 6 `ExpireNX`；消除告警 Webhook DNS rebinding 与内网/保留 IP SSRF，并强制执行离线告警冷却时间；Vercel 配置强制严格 `Content-Security-Policy`（外置 `theme-init.js`，零内联脚本）；锁定 Compose 中数据库与 Redis 端口至 `127.0.0.1` 并强制配置密码。
- **子节点与安装器安全**：校验 WebSSH PTY 节点归属、协议感知 `Origin`、关闭凭据吊销竞态并解耦浏览器 WS 广播；`PowerAction` 强制校验远程执行权限；加固 `ControlService`/`DownloadFile`/`UploadFile` 及发布包架构/Multipart/响应头/签名校验；一键安装脚本改为通过 `INFOFLOW_AUTH_CODE` 环境变量传递授权码，校验 `--config` 路径，防止对自定义目录执行破坏性 `rm -rf`/`chmod`，并强制 fail-closed SHA-256 与协议限制。
- **Rust Agent 与 OTA 防护（Fail-Closed）**：Agent 端强制执行本地 `config.toml` 能力上限（覆盖 WS 更新、RPC 电源操作与活跃 PTY）；拦截路径穿越、符号链接根目录删除、特殊文件 OOM 与临时文件竞态；防止 `systemctl` 参数注入并校验 PID 边界；主节点 OTA 强制校验 HTTPS、禁用凭据 URL、拦截内网 SSRF、限定跳转域名并严格核对 `size_bytes`/`SHA-256`；Agent 更新器禁用 HTTP 重定向、限制下载大小、串行化并发更新、执行精确 `--version` 冒烟测试并增加 SemVer 防降级保护。

### Fixed
- **数据库与后端**：将变更型 `Query`/`QueryRow` 路由至写库连接池，修复连接池并发竞态，同步/恢复后重置 `BIGSERIAL` 序列，并保持迁移检查严格只读；修复工作项/文档父子循环引用、项目缓存与移动位置问题，并清理已删除附件文件；修复节点定时任务更新与调度器、钳制监控与遥测时间戳、补齐 `rows.Err()` 检查、转义 `ILIKE` 并分离远程执行审计上下文；对 `guest` 隐藏工作区/节点 SSE 事件，断线重连后自动重同步、复核会话并发出 `workspace.deleted` 事件。
- **Rust Agent**：消除 PTY 文件描述符双重关闭未定义行为、槽位泄漏、`fork` 风险与阻塞写入；修复 WS 会话关闭时 `out_tx` 持有者释放问题；加固 `save_atomic` 原子写入、WS 退避重连/保活/RPC 错误回复、监控器剪枝、命令执行超时管道收集、`/proc` 挂载点转义解析及 Windows 测试兼容性。
- **前端与部署**：Cookie 模式下不再发送陈旧 Bearer Token，切换认证状态时清理查询缓存并在登出时保留 `auth.me` 观察者，校验登录重定向并防止路由循环，在 Setup 页展示系统状态错误并同步初始化状态；修复 `InviteAcceptPage` 契约、Wiki 图片规范化 URL 与 `PagesPage` 实时草稿冲突保护及异步编辑器水合测试；在 `CONNECTING` 阶段正确关闭 WebSSH Socket 并加固 `buildWsUrl`，优化 `downloadFile` 的 JSON 错误解析与 Blob 释放时机，加固 SSE `Content-Type` 校验/缓存失效与 UI RBAC 门禁；修复看板跨列拖拽、表格筛选刷新、弹窗状态重置与分页提示；修复 Nginx、Railway `entrypoint.sh`、Dockerfiles、`.dockerignore` 与 E2E 脚本 HTTPS WS 支持，并修复 `ReleasesTab` 中 `otaStatus?.settings?.effective_base_url` 空值防护。

### Tests & CI
- **后端**：补齐各模块、`router`、`webui`、`buildinfo` 与 `ota` 单元测试，以及独立的 PostgreSQL 与 Redis 集成测试套件。
- **Rust Agent**：补齐单元测试与独立的 CLI、WebSocket 协议、文件安全及更新器集成测试套件。
- **前端**：搭建独立 Vitest + Testing Library 测试环境，覆盖 API 客户端、SSE、认证、实时同步、组件与安全回归测试，以及中英语言包一致性、语言切换与格式化测试。
- **基础设施、E2E 与 CI**：新增隔离测试 Docker Compose 栈、黑盒 HTTP/SSE/安全 E2E 回归套件、静态部署与配置守卫（`tests/e2e/deploy_config_suite.py`）与跨平台统一测试入口 `tests/run-all.{sh,ps1}`；GitHub Actions CI 配置有界并发、保留标准输出、执行 `go vet`、`version-check` 门禁并在 `master` 触发。

[Unreleased]: https://github.com/sysfox/InfoFlow/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/sysfox/InfoFlow/releases/tag/v0.1.0
