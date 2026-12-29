# InfoFlow 计算节点（Compute Nodes）设计文档

- **状态**：待最终审批（Ready for Approval）
- **日期**：2026-12-29
- **范围**：`agent/`（Rust 跨平台计算节点与共享协议）、`backend/`（数据库迁移、多工作空间绑定、队列调度、流式传输中转、统一 HTTP MCP）、`frontend/`（独立「算力」中心与「节点」分类升级）

---

## 1. 背景与意图（Intent & Why）

InfoFlow 现有的子节点（原版 `infoflow-agent`）面向轻量 Linux 主机与 3D 打印机网关场景（依赖 Linux `/proc`、PTY、`systemctl` 和 3D 打印机局域网协议）。为了支撑团队在高性能工作站 / GPU 服务器（Windows 或 Ubuntu）上运行**强化学习（RL）训练**与 **MATLAB / Simulink 仿真**等重型计算任务，需要正式划分节点类型：

- **`gateway`（网关/运维节点）**：原版 `infoflow-agent` 的正式分类命名，维持现有纯 Linux 静态 musl 构建与 3D 打印机管理、远程运维能力不变。
- **`compute`（计算节点）**：新增的高性能跨平台节点类别，支持 Windows 与 Ubuntu，具备节点级任务排队、环境自动探测与轻量隔离、本地 Web GUI + 系统托盘、多工作空间共享与隔离、大文件按需流式传输，以及面向 AI 工具的统一 HTTP MCP 接口。

核心使用路径：**员工（或 AI via MCP）上传代码/工程压缩包 → 选定算力节点与预设环境 → 填写执行命令提交 → 节点按队列执行并回传实时日志与 GPU 指标 → 任务结束后在网页或 MCP 浏览/预览/流式下载留存在算力机本地的产物，并收到站内通知。**

---

## 2. 目标、非目标与反目标

### 2.1 目标（Goals）
1. 明确区分 `gateway` 与 `compute` 两类节点，现有 `gateway` 节点、授权码、发行版与 3D 打印机功能向后兼容、零回归。
2. 提供独立跨平台 Rust 二进制 `infoflow-compute-agent`（`windows/amd64`、`linux/amd64`、`linux/arm64`），内嵌仅绑定 `127.0.0.1` 的本地 Web GUI 及系统托盘图标（无桌面 Ubuntu 自动降级为无头守护进程 + 本地 Web UI）。
3. 节点安装/启动时自动探测 NVIDIA GPU、MATLAB、Python、Conda/Mamba、`uv`；重型商业软件（如 MATLAB）仅检测登记，轻量 Python 环境支持低复杂度自动创建独立隔离环境（优先 `uv`，回退 `python -m venv`）。
4. 指定节点 + 节点级队列排队（默认并发 1，管理员可调），支持长耗时任务（默认超时 24h，最高 7 天，突破现有 `node_tasks` 的 1 小时上限）、实时流式日志、整棵进程树强杀。
5. 大文件策略：输入压缩包在算力机在线时直接经后端内存管道流式直传至算力机本地缓存（**主服务器零落盘**）；输出产物留存在算力机本地，支持在线文件树浏览、文本/图片预览及按需流式下载（单文件或目录流式 `.zip`），支持管理员配置本地只读公共数据目录，并支持按保留天数/磁盘水位自动 GC。
6. 多工作空间共享与严格隔离：由系统管理员（`users.is_system_admin`）将一台计算节点绑定/共享给多个工作空间；宿主机按工作空间隔离根目录并可选隔离 Python 环境；队列对跨工作空间任务仅返回脱敏占用占位；各工作空间 `owner`/`admin` 在本空间内按节点单独勾选授权 `member`（严格限制在计算任务沙箱内）。
7. 后端统一提供标准 Streamable HTTP MCP 服务端（`/api/v1/mcp`），复用现有 PAT 鉴权与同一套多工作空间/节点成员权限，支持全流程算力任务操作并带节点级开关。
8. 前端侧边栏新增独立一级入口「算力」（与「节点」「3D 打印机」「切片」并列），「节点」页同步支持 `gateway` / `compute` 类型筛选与对应安装引导；任务进入终态（成功/失败/超时）时通过现有 SSE（`realtime.Broker`）向提交人发送站内通知。

### 2.2 非目标（Non-Goals）
- 不做跨节点的全局算力池自动调度（Slurm / Kubernetes 风格自动选机）。
- 不强制 Docker 容器运行（以宿主机原生执行为主，确保 Windows + MATLAB/Simulink 可用）。
- 不自动下载、安装或管理 MATLAB 等商业软件的许可证。
- 不将大体积输出产物全量同步至主服务器磁盘或外部 S3/OSS。
- 本期 GPU 深度指标仅聚焦 NVIDIA（`nvidia-smi`），无 NVIDIA GPU 或未安装驱动时优雅降级为空数组。

### 2.3 反目标（Anti-Goals）
- 不膨胀或破坏现有 `gateway`（`infoflow-agent`）Linux 静态 musl 二进制及 3D 打印机协议栈。
- 绝不跨工作空间泄露任何任务名、命令、提交人、环境变量、日志内容或输出文件。
- 绝不将大压缩包/产物整包读入内存或 Base64 编码塞入 `MaxRPCSize = 16 MiB` 的 WebSocket JSON 帧。
- 绝不允许被授权 `member` 打开宿主机终端、浏览任务目录以外的宿主机文件、取消或下载他人的任务产物。
- 严格保持 MIT 纯净（禁引入 Plane 或 AGPL 依赖），保持中英双语 i18n 对称及极简 UI 风格。

---

## 3. 架构方案对比与选型（Approaches）

| 方案 | 概要 | 权衡 | 结论 |
| :--- | :--- | :--- | :--- |
| **方案 A（已选定）** | 在现有 `agent/` Rust workspace 中抽出 `crates/agent-common` 共享协议与 WS/OTA 基础类型；原版 `infoflow-agent` 保留并归类为 `gateway`；新增独立跨平台二进制 `crates/compute-agent`（`infoflow-compute-agent`）归类为 `compute`；后端复用 `nodes` 主表、WS 控制通道与 OTA 签名体系，扩展多工作空间绑定、计算作业队列、一次性票据 HTTP 流式传输中转与 `/api/v1/mcp`；前端新增独立「算力」中心。 | 现有 Linux 运维节点与 3D 打印机零回归、零体积膨胀；计算节点无历史包袱、跨平台构建与演进清晰；代价是发布流需多维护一个跨平台二进制。 | **采用** |
| **方案 B（弃用）** | 不拆分二进制，在现有 `agent/src/` 中全面引入 `#[cfg(unix)] / #[cfg(windows)]` 条件编译，将计算引擎、GPU 采集、本地 GUI 与托盘全部合并进 `infoflow-agent`。 | 虽少一个二进制名称，但会导致树莓派等轻量 Linux 运维节点体积膨胀，且跨平台改造极易误伤现有 PTY、`systemctl` 与打印机模块。 | 弃用 |
| **方案 C（弃用）** | 脱离 Rust `agent/`，用 Python 或 Go 另起一套独立计算节点客户端。 | Python 存在“用 Python 打包去管理本机 Python”的自举、体积与自更新难题；Go 需重复实现并长期双轨维护 WS 协议、鉴权和 OTA 校验。 | 弃用 |

---

## 4. 约束条件（Constraints）

1. **后端技术栈与降级**：兼容 Go 1.26（`chi/v5`, `pgx/v5`, `go-redis/v9`）+ PostgreSQL。必须兼容 Redis 缺失/降级（队列、限流、SSE 通知在无 Redis 时均须正常工作）。
2. **传输、反向代理与存储限制**：
   - 兼容主控 WebSocket `MaxRPCSize = 16 MiB` 帧限制；兼容主服务器为小盘云主机、算力机位于内网无公网端口的典型部署模式。
   - **已核查仓库现状**：`deploy/nginx.conf` 当前全局 `client_max_body_size 70m;`，`backend/cmd/infoflow/main.go` 当前 `ReadTimeout: 30 * time.Second`（`WriteTimeout: 0`）。实施时须针对大文件上传/传输路径放宽 Nginx `client_max_body_size` 与代理超时，并通过 `http.NewResponseController(w).SetReadDeadline(...)` 或独立路由超时策略处理大包上传/长流传输。
   - **实时通道限制**：`backend/internal/realtime/realtime.go` 当前 `subChannelBuf = 32`，且 `Event` 不携带消息体或 `TargetUserID`，默认向工作区所有非 guest 成员广播非项目级事件。因此**实时日志流**不能直接复用 `realtime.Broker` 广播，须提供独立的、按任务权限过滤的 SSE 端点（如 `GET /api/v1/workspaces/{wsId}/compute/jobs/{jobId}/logs/stream`）；**任务终态站内通知**须为 `realtime.Event` 扩展可选 `TargetUserID` 过滤（或仅下发最小 `entity_id` 由有权限前端拉取通知摘要），杜绝向无权限成员泄露。
3. **跨平台系统差异与运行形态**：
   - Windows 上 `infoflow-compute-agent` 以**开机自启的当前用户桌面托盘进程**运行（如 `HKCU\...\Run` 或当前用户登录计划任务），原生支持系统托盘图标并直接访问当前用户的 MATLAB 许可证、`%USERPROFILE%` Conda/Python 环境与 GPU，避免 Session 0 服务隔离问题；锁屏不影响任务运行，注销 Windows 账户后停止接单。
   - Windows 上运行中的 `.exe` 受文件锁保护，OTA 自更新必须通过 `.exe.new` + 独立 `--apply-update` 辅助进程延迟替换与重启规避；Windows 第一期提供免签 `.exe` + PowerShell 安装脚本（`install-compute.ps1`）。
   - Windows 上 MATLAB 无界面执行需走 `matlab -batch "..."`，并处理路径分隔符与进程树强杀（Job Object）。
4. **安全与合规铁律（遵循 `AGENTS.md`）**：
   - 全局/跨工作空间操作（节点共享绑定、全局 `compute` 发行版管理、共享 `compute` 节点的生命周期操作 `UpdateNode`/`RevokeNode`/`DeleteNode`/`TriggerNodeUpdate`）强制校验显式 `users.is_system_admin`。
   - 敏感写操作（授权码签发、跨空间绑定变更、成员授权变更、节点运行配置修改）强制 `auth.RequireSessionOnly`（拒绝 PAT）。
   - 所有解压、文件列表、预览、下载路径均须防目录穿越（`..`）、符号链接逃逸、特殊设备文件读取及 Zip Bomb。
   - OTA 更新禁用 HTTP 重定向、限制下载体积、串行化更新、强制 SHA-256 与 HMAC 校验及 `--version` 冒烟测试。
   - 所有新建业务表必须同步登记至 `backend/internal/db/tables.go` 的 `BusinessTables`。
   - 变更型 `Query`/`QueryRow` 必须走 write pool；保持 `rows.Err()` 检查；所有内存 map 与限流器必须有界。

---

## 5. 详细设计

### 5.1 数据库 Schema（Migration `0010_compute_nodes.up.sql` / `.down.sql`）

> 注：仓库当前已有 `0009_slicer.up.sql`，故计算节点迁移编号为 `0010_compute_nodes`。

#### 对现有表的向后兼容扩展
1. **`nodes` 表**：
   - `node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute'))`
   - `compute_config JSONB NOT NULL DEFAULT '{}'::jsonb`（节点级全局配置：如 `global_max_concurrency`、`gc_retention_days`、`gc_disk_high_watermark_pct`、`data_root`、`paused`、`default_timeout_sec`、`max_bundle_mb` 等）
   - `compute_capabilities JSONB NOT NULL DEFAULT '{}'::jsonb`（Agent 上报的硬件与软件探测快照：`gpus[]`、`envs[]`、`os_family`、`has_desktop`、`disk_free_bytes`、`agent_platform` 等）
   - 既有行自动回填为 `node_kind = 'gateway'`。
   - `nodes.workspace_id` 保留为节点创建/首次注册时的主工作空间（兼容既有外键与 `gateway` 查询）；**所有 `compute` 节点的跨工作空间可见性与权限一律以 `node_workspace_bindings` 为准**。
2. **`node_auth_codes` 表**：
   - `node_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (node_kind IN ('gateway', 'compute'))`
3. **`node_releases` 表**：
   - `agent_kind TEXT NOT NULL DEFAULT 'gateway' CHECK (agent_kind IN ('gateway', 'compute'))`
   - 放宽 `os` 约束为 `CHECK (os IN ('linux', 'windows'))`
   - 唯一约束更新为 `UNIQUE (agent_kind, version, os, arch)`
   - 更新索引 `idx_node_releases_latest ON node_releases (agent_kind, os, arch, is_latest, created_at DESC)`
   - 后端 `validateReleaseForNode` 同步校验 `agent_kind`、`os`、`arch` 三者匹配（`gateway` 仅接受 `linux`；`compute` 接受 `linux` 和 `windows`）。
   - **统一发版耦合**：`gateway`（`infoflow-agent`）与 `compute`（`infoflow-compute-agent`）跟随 InfoFlow 统一主版本号与扩展后的 `agent-manifest.json` 同步发版（按 `agent_kind` + `os` + `arch` 索引；如需容纳内嵌 GUI 资源，可适当调高 `AgentMaxBinaryMB`）。
4. **`node_metrics` 表**：
   - `gpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0`（多卡取最高或平均利用率，同时在 `nodes.latest_metrics` JSONB 中保存 `gpus[]` 数组：index、name、util_percent、mem_used_mb、mem_total_mb、mem_percent、temp_c、power_w）
   - `gpu_mem_percent DOUBLE PRECISION NOT NULL DEFAULT 0`

#### 新增表
1. **`node_workspace_bindings`**（多工作空间共享与隔离策略）
   - `id UUID PRIMARY KEY`
   - `node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE`
   - `workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE`
   - `display_name TEXT NOT NULL DEFAULT ''`（为空时回退使用 `nodes.name`）
   - `enabled BOOLEAN NOT NULL DEFAULT TRUE`
   - `allow_mcp BOOLEAN NOT NULL DEFAULT TRUE`
   - `allow_mcp_submit BOOLEAN NOT NULL DEFAULT TRUE`
   - `max_concurrency INT NOT NULL DEFAULT 1 CHECK (max_concurrency >= 1 AND max_concurrency <= 64)`
   - `storage_quota_gb INT NOT NULL DEFAULT 100 CHECK (storage_quota_gb >= 1 AND storage_quota_gb <= 102400)`
   - `isolate_storage BOOLEAN NOT NULL DEFAULT TRUE`
   - `isolate_python BOOLEAN NOT NULL DEFAULT TRUE`
   - `shared_data_dirs JSONB NOT NULL DEFAULT '[]'::jsonb`（形如 `[{"alias":"rl_datasets","path":"D:/datasets/rl"}]`，由管理员配置、节点本地校验存在且只读注入）
   - `created_by UUID REFERENCES users(id) ON DELETE SET NULL`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - `UNIQUE (node_id, workspace_id)`
   - 索引：`(workspace_id, enabled)`、`(node_id)`。
   - **一致性规则**：`compute` 节点注册时自动在所属工作空间创建首条 `node_workspace_bindings` 记录。

2. **`compute_node_members`**（工作空间内按节点授权成员）
   - `id UUID PRIMARY KEY`
   - `workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE`
   - `node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE`
   - `user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE`
   - `granted_by UUID REFERENCES users(id) ON DELETE SET NULL`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - `UNIQUE (workspace_id, node_id, user_id)`
   - 索引：`(workspace_id, user_id)`、`(workspace_id, node_id)`。

3. **`compute_bundles`**（上传至算力机本地缓存的代码/工程压缩包元数据，主服零落盘）
   - `id UUID PRIMARY KEY`
   - `workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE`
   - `node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE`
   - `uploaded_by UUID REFERENCES users(id) ON DELETE SET NULL`
   - `filename TEXT NOT NULL`
   - `size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0)`
   - `sha256 TEXT NOT NULL`
   - `storage_mode TEXT NOT NULL CHECK (storage_mode IN ('node_cached', 'purged'))`
   - `expires_at TIMESTAMPTZ`（算力机本地缓存过期时间，GC 清理后置为 `purged`）
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - 索引：`(workspace_id, node_id, created_at DESC)`、`(storage_mode, expires_at)`。

4. **`compute_jobs`**（计算作业与队列真相源）
   - `id UUID PRIMARY KEY`
   - `workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE`
   - `node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE`
   - `submitted_by UUID REFERENCES users(id) ON DELETE SET NULL`
   - `source TEXT NOT NULL DEFAULT 'web' CHECK (source IN ('web', 'mcp', 'api'))`
   - `name TEXT NOT NULL`
   - `command TEXT NOT NULL`
   - `env_preset TEXT NOT NULL DEFAULT ''`
   - `auto_install_requirements BOOLEAN NOT NULL DEFAULT FALSE`（仅在使用工作空间隔离 Python `venv` 时生效，针对只读宿主机 Conda/Mamba 环境自动忽略）
   - `extra_env JSONB NOT NULL DEFAULT '{}'::jsonb`（禁止覆盖 `INFOFLOW_*` / `PATH` 保留前缀或注入危险键）
   - `bundle_id UUID REFERENCES compute_bundles(id) ON DELETE SET NULL`
   - `working_subdir TEXT NOT NULL DEFAULT ''`
   - `output_subdir TEXT NOT NULL DEFAULT 'outputs'`
   - `status TEXT NOT NULL CHECK (status IN ('queued', 'preparing', 'running', 'cancelling', 'succeeded', 'failed', 'cancelled', 'timeout'))`
   - `priority INT NOT NULL DEFAULT 0`
   - `timeout_sec INT NOT NULL DEFAULT 86400 CHECK (timeout_sec >= 60 AND timeout_sec <= 604800)`（60s ~ 7 天）
   - `exit_code INT`
   - `error_message TEXT NOT NULL DEFAULT ''`
   - `log_tail TEXT NOT NULL DEFAULT ''`（终态保留末尾 64 KiB）
   - `artifacts_purged BOOLEAN NOT NULL DEFAULT FALSE`
   - `artifacts_summary JSONB NOT NULL DEFAULT '{}'::jsonb`（文件数、总字节数、最后扫描时间）
   - `gpu_peak_util DOUBLE PRECISION`
   - `gpu_peak_mem_mb BIGINT`
   - `queued_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - `started_at TIMESTAMPTZ`
   - `finished_at TIMESTAMPTZ`
   - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
   - 索引：
     - 调度索引：`idx_compute_jobs_node_queue ON compute_jobs (node_id, priority DESC, queued_at ASC) WHERE status = 'queued'`
     - 状态统计：`idx_compute_jobs_node_status ON compute_jobs (node_id, status)`
     - 空间列表：`idx_compute_jobs_ws_time ON compute_jobs (workspace_id, created_at DESC)`
     - 提交人筛选：`idx_compute_jobs_submitter ON compute_jobs (workspace_id, submitted_by, created_at DESC)`

以上 4 张新表均登记至 `backend/internal/db/tables.go` 的 `BusinessTables`（按 FK 拓扑序排在 `nodes` 之后）。

---

### 5.2 权限矩阵与多工作空间隔离

| 操作 / 资源 | `system_admin` | 本空间 `owner`/`admin` | 本空间已授权 `member` | 本空间未授权 `member` | `guest` |
| :--- | :---: | :---: | :---: | :---: | :---: |
| 创建/移除跨工作空间节点绑定 | 允许（SessionOnly） | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| `compute` 节点全局生命周期（改全局名/吊销/删除/触发升级） | 允许（SessionOnly） | 拒绝（防止影响其他共享空间） | 拒绝 | 拒绝 | 拒绝 |
| 上传/删除全局 `compute` 发行版 | 允许（SessionOnly，需符合 `requireReleaseAdmin`） | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 管理节点本空间配额/并发/MCP开关/成员授权 | 需兼任本空间管理员（或管理端绑定） | 允许（SessionOnly） | 拒绝 | 拒绝 | 拒绝 |
| 查看节点实时硬件/GPU/环境指标 | 允许（所属空间） | 允许 | 允许 | 不可见 | 不可见 |
| 查看本空间排队/运行中任务列表 | 允许（所属空间） | 允许（全量） | 允许（元信息，详见下） | 不可见 | 不可见 |
| 查看其他工作空间占用的队列项 | 仅管理视图见绑定关系，**作业内容按空间隔离** | 仅见脱敏占位 | 仅见脱敏占位 | 不可见 | 不可见 |
| 提交任务 / 上传输入包 | 随所在空间角色 | 允许 | 允许 | 拒绝 | 拒绝 |
| 查看日志 / 浏览与下载产物 | 随所在空间角色 | 本空间全部任务 | **仅限自己提交的任务** | 拒绝 | 拒绝 |
| 取消任务 / 调整优先级 | 随所在空间角色 | 取消本空间任意任务 & 调优先级 | **仅限取消自己的任务**（不可调优先级） | 拒绝 | 拒绝 |
| 查看 `compute`/`mcp` 审计日志（`node_audit_logs`） | 允许 | 本空间全部（Session/PAT） | **仅限本人产生的记录**（脱敏他人的命令/路径） | 拒绝 | 拒绝 |
| MCP 调用计算任务工具 | 随所在空间角色 + PAT | 允许（受节点 `allow_mcp` 开关控制） | 允许（仅自己任务，受 `allow_mcp`/`allow_mcp_submit` 控制） | 拒绝 | 拒绝 |
| 宿主机终端 / 宿主机文件管理（原 `gateway` 能力） | 仅节点本地显式开启且为 `system_admin` 时可用 | **拒绝**（避免越权访问其他共享空间目录） | **永远拒绝** | **永远拒绝** | **永远拒绝** |

#### 配置真相源与既有 `node_*` 功能边界
- **配置真相源（防冲突/防越权）**：
  - **节点本地 GUI 负责宿主机级硬件与路径配置**（`data_root`、`global_max_concurrency`、`gc_retention_days`、`gc_disk_high_watermark_pct`、`paused`、各工作空间 `shared_data_dirs` 宿主机路径），启动/修改后上报至后端 `nodes.compute_config`（仅作镜像与调度参考）。**Web 端任何工作空间管理员均不可修改宿主机路径 `shared_data_dirs`**，防止任意宿主机目录读取。
  - **后端数据库负责工作空间级策略**（`node_workspace_bindings` 中的 `display_name`、`enabled`、`max_concurrency`、`storage_quota_gb`、`isolate_storage`、`isolate_python`、`allow_mcp`、`allow_mcp_submit`），重连时由后端下发。
- **既有 `node_*` 模块范围**：`node_tasks`、`node_monitors`、`node_printers` 仅针对 `node_kind = 'gateway'` 生效，接口层对 `compute` 节点显式过滤或拒绝；`node_alert_rules` 第一期维持仅对 `gateway` 生效（`compute` 离线与 GPU 监控在「算力」页实时展示，后续如需跨空间告警再按 binding 扩展）。
- **审计日志隐私**：`backend/internal/modules/node/audit.go` 当前允许任意 `RoleMember` 查看全空间审计记录。引入 `compute`/`mcp` 后，查询 `node_audit_logs` 时对 `compute`/`mcp` 类别记录强制过滤：仅 `owner`/`admin` 可见本空间全部，普通 `member` 仅可见 `actor_user_id = 自己` 的记录；且审计 `details` 不记录环境变量值与完整文件内容。
- **存储配额（`storage_quota_gb`）语义**：作为每工作空间的 GC 目标与上传前检查阈值——当某工作空间在节点上的占用超过配额时，GC 优先清理该工作空间最旧已完成任务；若清理完仍因活跃任务或本次新上传而超额，则拒绝新上传并返回 `413 QUOTA_EXCEEDED`。

#### 跨工作空间队列脱敏结构
查询某节点的队列视图时，若队列项属于**其他工作空间**，后端必须只输出以下脱敏字段，绝不包含 `id`、`workspace_id`、`name`、`command`、`submitted_by`、`env_preset` 或任何日志/产物字段：
```json
{
  "is_external": true,
  "status": "running",
  "queue_position": 0,
  "started_at": "2026-12-29T08:15:00Z"
}
```
对**本空间已授权 `member`**，他人提交的本空间任务默认展示队位、状态、提交人昵称和任务名（便于协作协调排队），但**不可**查看其命令、环境变量、日志内容、产物文件或执行取消操作。

---

### 5.3 大文件流式传输协议（零 Base64 / 零主服长存）

为避免 16 MiB WebSocket 帧限制及小盘主服务器被大文件打爆，所有压缩包与产物传输均走**一次性 HMAC 签名票据 + HTTPS 流式直传中转**：

#### A. 输入压缩包上传与直传缓存（主服务器零落盘）
1. 用户通过 `POST /api/v1/workspaces/{wsId}/compute/nodes/{nodeId}/bundles`（`multipart/form-data` 或流式体）上传压缩包（默认上限 1 GiB，可在节点/系统配置中调整）。
2. **在线校验**：若目标算力机离线，直接返回 `503 NODE_OFFLINE`（已缓存的历史 `bundle_id` 仍可用于排队提交任务；新包需等节点上线后上传）。
3. 后端校验工作空间配额与文件大小上限后，在内存中创建有界传输通道（`io.Pipe` + 一次性 HMAC 签名票据，TTL 60 秒，绑定 `bundle_id`、`node_id`、`workspace_id`、`direction='pull'`），经 Agent WS 发送 `compute.bundle_receive`。
4. Agent 主动发起 `GET /api/v1/agent/compute/transfers/{ticket}`，与后端边流式转发边同步计算 `SHA-256`，直接写入 `<workspace_root>/cache/bundles/<sha256>.<ext>`（零落盘于主服务器）。
5. 传输完成且两端 `SHA-256` 校验一致后，后端写入 `compute_bundles (storage_mode='node_cached')` 并返回 `bundle_id`（同空间内相同 `sha256` 可直接复用缓存副本）。
6. 任务进入 `preparing` 阶段时，Agent 从本地缓存安全解压至 `<workspace_root>/jobs/<job_id>/work/`：
   - **安全解压**：严格拒绝绝对路径、`..` 穿越、符号链接/硬链接指向目录外、以及解压总字节数超过配额上限（防 Zip Bomb）。支持 `.zip`、`.tar.gz`/`.tgz`、`.tar`。
7. MCP 的 `inline_files`（≤ 5 MiB）在后端内存中实时打包为 `.zip`，复用完全相同的零落盘流式直传通道写入在线算力机缓存（节点离线同样返回 `NODE_OFFLINE`）。
8. 若传输中途断线或校验失败，Agent 立即删除未完成临时文件，后端不留任何主服残留文件。

#### B. 输出产物浏览、预览与按需流式下载
1. **浏览文件树**：后端经现有 WS RPC 调用 `compute.job_files`（限定 `job_id` 与相对子路径，Agent 强校验 `canonicalize` 后仍位于 `<job_dir>/outputs/` 内），返回文件名、大小、修改时间、是否目录、MIME 建议。
2. **单文件下载 / 预览 / 整目录流式 `.zip` 下载**：
   - 前端或 MCP 发起 `GET /api/v1/workspaces/{wsId}/compute/jobs/{jobId}/artifacts/download?path=...`（或 `/preview`、`/archive`）。
   - 后端校验权限后在内存中注册一个**有界传输通道（`io.Pipe` + 单次 UUID 票据，TTL 60 秒，绑定 `job_id` / `node_id` / `path`）**，通过 WS 向 Agent 发送 `compute.artifact_stream`。
   - Agent 主动发起 `PUT /api/v1/agent/compute/transfers/{ticket}`，流式读取目标文件（或边遍历边压缩 `.zip`）写入 HTTP 请求体。
   - 后端将请求体直接零落盘透传至用户的 HTTP 响应流：
     - **预览端点**仅放行安全白名单：文本/日志/CSV/JSON/Markdown（上限 2 MiB，UTF-8 安全输出）和图片（`.png`/`.jpg`/`.jpeg`/`.webp`，上限 20 MiB），一律附加 `X-Content-Type-Options: nosniff` 与严格 `Content-Security-Policy: sandbox; default-src 'none'`（禁止 HTML/SVG 脚本执行）。
     - **下载端点**强制 `Content-Disposition: attachment` 与 `X-Content-Type-Options: nosniff`。
   - 算力机离线时返回 `503 NODE_OFFLINE`；产物已被 GC 清理时返回 `410 ARTIFACTS_PURGED`。

> 说明：由于主服务器若部署多副本且无共享内存，当前架构默认单主实例（与现有 `hub.go` WebSocket Hub 一致）；后续如扩展多主实例，可在传输票据内记录目标主实例内部地址或回退 Redis 路由。

---

### 5.4 节点级调度、执行引擎、环境探测与隔离（`infoflow-compute-agent`）

#### Rust Workspace 结构拆分
```
agent/
├── Cargo.toml                 # workspace 新增 agent-common 与 compute-agent
├── crates/
│   ├── agent-common/          # 共享 WS Envelope、HostInfo、TelemetrySnapshot、GPU 指标、OTA 校验原语
│   ├── printer-core/          # 原样保留
│   ├── flashforge/            # 原样保留
│   ├── bambulab/              # 原样保留
│   ├── printer-kit/           # 原样保留
│   └── compute-agent/         # 新建：infoflow-compute-agent（Windows + Ubuntu）
│       ├── src/
│       │   ├── main.rs        # CLI: enroll / run / status / version / gui / uninstall / apply-update
│       │   ├── gpu.rs         # nvidia-smi 采集与优雅降级
│       │   ├── env_probe.rs   # MATLAB / Python / Conda / Mamba / uv 自动探测与隔离 venv 创建
│       │   ├── executor.rs    # 任务目录准备、环境变量注入、日志流、Job Object / 进程组强杀
│       │   ├── files.rs       # 安全解压、文件树扫描、流式上传、本地只读数据目录校验、GC
│       │   ├── local_gui.rs   # 127.0.0.1 HTTP + 内嵌纯静态 UI + 本机会话令牌
│       │   ├── tray.rs        # 可选系统托盘（无桌面 Linux 自动静默跳过）
│       │   └── updater.rs     # 跨平台 OTA（Linux 原子替换 / Windows .exe.new 延迟切换）
└── src/                       # 原版 infoflow-agent（gateway），仅复用 agent-common，零行为变更
```

#### 队列调度与状态机
- **队列真相源**：后端 PostgreSQL `compute_jobs`。状态流转：
  - `queued` → `preparing` → `running` → `succeeded | failed | timeout`
  - 取消：`queued` → `cancelled`（直接落库）；`preparing`/`running` → `cancelling` → Agent 杀树确认后 → `cancelled`。
- **调度器触发点**：作业入队、作业终态完成、节点上线/重连、节点并发配置变更时，以及后台每 5s 兜底巡检。
- **原子派发约束**：同一节点内按 `priority DESC, queued_at ASC` 选择候选作业，同时满足：
  1. 节点未处于 `paused`（维护模式）且在线；
  2. 节点当前活跃任务数（`preparing`/`running`/`cancelling`） `< node.compute_config.global_max_concurrency`（默认 1）；
  3. 该作业所属工作空间的活跃任务数 `< binding.max_concurrency`（默认 1）。
- **断线重连对账**：Agent 运行中任务不因 WS 断线而中断；重连后发送 `compute.sync_state` 上报本机当前活跃任务 ID 与已写入日志偏移量，后端自动补齐断线期间状态与尾部日志，不会重复派发。

#### 进程树强杀
- **Windows**：创建 Win32 Job Object，设置 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`，将子进程加入 Job 后再恢复执行；取消或超时时调用 `TerminateJobObject`，确保 MATLAB/Python 多进程子 Worker 全部清理不留孤儿显存占用。
- **Ubuntu**：通过 `setsid`/`setpgid(0, 0)` 启动独立进程组；取消或超时时先发 `SIGTERM` 给 `-pgid` 等待 10 秒宽限，仍未退出则发 `SIGKILL` 给 `-pgid`。

#### 实时日志流
- Agent 将合并后的 stdout/stderr（保留流标记，便于前端区分颜色或导出）持续追加至本地 `<job_dir>/logs/output.log`。
- 每 200ms 或累计满 8 KiB 打包通过 WS `compute.job_log` 推送给后端。后端维护**按 `job_id` 隔离的订阅 Hub**（支持独立的 `GET /api/v1/workspaces/{wsId}/compute/jobs/{jobId}/logs/stream` SSE 端点，严格校验提交人或本空间 `owner`/`admin` 权限，不走 `realtime.Broker` 全局广播），确保实时日志不越权、不挤爆 32 条事件缓冲。
- 作业进入终态时，后端截取尾部 64 KiB 持久化到 `compute_jobs.log_tail`。

#### 命令执行 Shell
- **Ubuntu**：默认使用 `bash -lc "<command>"`（回退 `sh -c`）。
- **Windows**：默认使用 `powershell.exe -NoProfile -NonInteractive -Command "<command>"`（可在任务高级选项切换 `cmd.exe /C`）。
- 识别 MATLAB 预设时，若命令未以 `matlab` 开头，统一包装为无界面 `matlab -batch "<command>"` 并处理平台引号转义。

#### 环境探测与低复杂度 Python 隔离
- **启动/定时探测**（并在本地 GUI 支持手动「重新扫描」）：
  - **GPU**：调用 `nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw --format=csv,noheader,nounits`。
  - **MATLAB**：
    - Windows：扫描 `HKLM\SOFTWARE\MathWorks\MATLAB` 及常见路径 `C:\Program Files\MATLAB\R*\bin\matlab.exe` 和 `PATH`。
    - Ubuntu：扫描 `/usr/local/MATLAB/R*/bin/matlab` 和 `PATH`。
    - 执行模板：自动识别 MATLAB 预设后，若命令未以 `matlab` 开头，自动包装为无界面执行 `matlab -batch "<command>"`。
  - **Python / Conda / Mamba / uv**：扫描 `PATH` 及常见 Conda 安装目录（`~/miniconda3`, `~/anaconda3`, `C:\ProgramData\miniconda3`, `%USERPROFILE%\miniconda3` 等）与 `uv`。
- **宿主机目录布局（`data_root` 可在本地 GUI 配置，如 `D:\InfoFlowCompute` 或 `/var/lib/infoflow-compute`）**：
  ```text
  <data_root>/
  ├── workspaces/
  │   └── <workspace_id>/
  │       ├── envs/default-venv/    # isolate_python=true 时按空间隔离的 Python 环境
  │       ├── cache/bundles/        # 按 sha256 短时缓存的输入包
  │       └── jobs/<job_id>/
  │           ├── work/             # 压缩包解压目录（任务 cwd 默认在此）
  │           ├── outputs/          # 默认输出目录
  │           └── logs/output.log   # 完整执行日志
  └── shared_envs/                # 非隔离模式共享轻量环境
  ```
- **低复杂度 Python 隔离（兼容宿主机只读 Conda/PyTorch）**：
  - 当工作空间启用 `isolate_python = true` 时，默认使用该工作空间自己的隔离环境 `<workspace_root>/envs/default-venv/`（若不存在，节点优先用 `uv venv` 一键/按需创建，无 `uv` 则回退系统 `python3 -m venv` / `py -3 -m venv`）。
  - **允许只读选用宿主机 Conda/Mamba 环境**：任务提交时仍可显式选择节点已探测到的宿主机 Conda/Mamba 环境作为**只读** `env_preset`（方便强化学习直接复用预装的 PyTorch+CUDA，免去每个工作空间重复下载数 GB 依赖）。
  - **可选自动安装依赖**：当 `auto_install_requirements = true` 且任务工作目录存在 `requirements.txt` 时，Agent **仅在目标为工作空间隔离 `venv` 时**执行 `uv pip install -r requirements.txt`（回退 `pip install`）；若目标为共享只读宿主机 Conda/Mamba 环境，则跳过/拒绝自动安装并在日志中明确提示，防止污染宿主机环境。
- **任务注入环境变量**：
  - `INFOFLOW_JOB_ID`
  - `INFOFLOW_WORKSPACE_ID`
  - `INFOFLOW_JOB_DIR`（`<job_dir>/work`）
  - `INFOFLOW_OUTPUT_DIR`（`<job_dir>/outputs`）
  - `INFOFLOW_SHARED_<ALIAS>`（来自管理员为该工作空间配置的只读公共数据目录）

#### 本地 GC 策略
- 后台定时（每小时及任务完成触发磁盘检查）清理已完成（`succeeded`/`failed`/`cancelled`/`timeout`）的任务目录：
  1. 超过 `gc_retention_days`（默认 30 天）的旧任务；
  2. 当 `data_root` 所在磁盘使用率高于 `gc_disk_high_watermark_pct`（默认 85%）时，按 `finished_at ASC` 逐个删除最旧已完成任务，直到回落至 `watermark - 5%`。
- 永不清理 `queued`/`preparing`/`running`/`cancelling` 任务；删除后通过 WS 通知后端标记 `compute_jobs.artifacts_purged = true`。

#### 跨平台 OTA 自更新
- 复用后端现有 `/api/v1/agent/releases/latest` 与 `/api/v1/agent/releases/{id}/download`（按 `agent_kind=compute` + `os` + `arch` 匹配，随 InfoFlow 统一版本号与扩展 `agent-manifest.json` 同步发版）。
- 第一期 Agent 端 OTA 严格保留同源校验、禁重定向、大小限制、SHA-256 完整性校验、`--version` 冒烟测试与并发锁（HMAC 对称密钥仅保留在主控端，非对称 Ed25519 签名验证作为后续增强计划）。
- **Linux**：原子 `rename` 替换二进制并触发 `systemd` 重启（或 `exec` 自重启）。
- **Windows**：下载校验为 `infoflow-compute-agent.exe.new`，由 `--apply-update` 辅助子进程等待当前用户托盘进程退出后完成覆盖替换并重新拉起托盘进程，同时保留 `.old` 备份供启动失败回滚（第一期为免签 `.exe`）。

---

### 5.5 计算节点本地 GUI 与系统托盘

- **访问方式**：单二进制内嵌纯静态 Web 资源（无外部 CDN），默认监听 **`127.0.0.1:19820`**（端口冲突时支持配置文件指定或自动递增）。
- **安全机制**：首次访问或托盘点击「打开管理界面」时自动附带本机随机生成的 CSPRNG token（持久化在仅当前用户/管理员可读的配置目录），校验 `Origin`/`Host` 仅限 loopback，防止同机恶意网页 CSRF 或任意进程操控。
- **系统托盘与运行形态**：
  - **Windows**：作为**开机自启的当前用户桌面托盘进程**运行（如 `HKCU\...\Run` / 启动目录 / 用户会话计划任务），锁屏不影响已提交任务，注销 Windows 账户后停止接单。
  - **Ubuntu**：支持 `systemd` 后台常驻，桌面环境可启用托盘自启；无桌面环境（Linux 无 `DISPLAY` 与 `WAYLAND_DISPLAY`）时自动静默跳过托盘，以无头模式运行，管理员可通过 SSH 端口转发 `ssh -L 19820:127.0.0.1:19820 <host>` 打开同一管理界面。
  - 托盘图标状态（绿=在线空闲、蓝=任务运行中、灰=离线/暂停）；菜单：打开本地管理页、暂停/恢复接收新任务、打开数据与日志目录、查看版本与更新、退出。
- **本地 GUI 页面功能**：
  1. **状态总览**：连接主控状态、在线工作空间绑定概览、CPU/内存/磁盘/NVIDIA GPU 实时指标、运行中任务与本机暂停/紧急强杀按钮。
  2. **环境管理**：展示自动探测到的 MATLAB、Python、Conda/Mamba、`uv` 与 GPU 信息，支持「重新扫描」、查看/一键创建/重建各工作空间的隔离 Python 环境。
  3. **目录与策略**：配置 `data_root`、全局并发上限、各工作空间本地只读公共数据目录映射（alias → local path）、GC 保留天数与磁盘高水位、注册/更换主控地址与授权码（注册时使用 `INFOFLOW_AUTH_CODE` 环境变量语义或本地表单加密保存，不落明文日志）。
  4. **日志与更新**：查看 Agent 近期运行日志与当前/可用版本。

---

### 5.6 后端统一 HTTP MCP 服务（`/api/v1/mcp`）

- **协议**：标准 MCP Streamable HTTP（JSON-RPC 2.0 over HTTP POST），支持 SSE/JSON 响应。
- **鉴权与审计**：复用 InfoFlow 现有个人访问令牌 `Authorization: Bearer <PAT>`；所有工具调用均执行四层校验：
  1. 用户有效且未被禁用；
  2. 是目标工作区成员（`owner`/`admin`/`member`，拒绝 `guest`）；
  3. 目标节点已绑定该工作空间且 `enabled = true`、`allow_mcp = true`（写操作另校验 `allow_mcp_submit = true`）；
  4. 若是普通 `member`，必须在 `compute_node_members` 中被显式授权该节点，且操作他人任务时拒绝读取日志/产物或取消。
  - 审计记录写入 `node_audit_logs`（带 `source = "mcp"`）。
- **暴露的 MCP Tools（9 个工具，严格锁在算力任务沙箱内，不提供宿主机终端/跨空间接口）**：
  1. `list_compute_nodes(workspace_id)`：列出当前用户有权限的计算节点、在线状态、GPU 指标、已探测环境预设与队列深度。
  2. `get_compute_node_queue(workspace_id, node_id)`：查看节点队列（跨空间任务严格脱敏）。
  3. `submit_compute_job(workspace_id, node_id, name, command, env_preset?, auto_install_requirements?, bundle_id?, inline_files?, working_subdir?, output_subdir?, timeout_sec?, extra_env?)`：
     - 支持传入已上传缓存的 `bundle_id` 复用代码包；
     - 或传入 `inline_files: [{path, content}]`（总大小上限 **5 MiB**，后端内存中打包为 `.zip` 并经同一零落盘通道直传在线算力机缓存，节点离线则返回 `NODE_OFFLINE`）；
     - `auto_install_requirements` 仅在目标为工作空间隔离 `venv` 时生效（只读宿主机 Conda/Mamba 环境自动忽略）；
     - 标记 `source = 'mcp'`。
  4. `get_compute_job(workspace_id, job_id)`：查询任务状态、排队位置、退出码、耗时、GPU 峰值与产物摘要。
  5. `get_compute_job_logs(workspace_id, job_id, tail_lines?)`：读取实时或终态日志（单次返回上限 64 KiB 尾部文本）。
  6. `cancel_compute_job(workspace_id, job_id)`：取消任务（仅本人任务或管理员）。
  7. `list_compute_job_artifacts(workspace_id, job_id, path?)`：浏览任务输出目录文件树。
  8. `read_compute_artifact_text(workspace_id, job_id, path, max_bytes?)`：直接读取输出目录内的文本/日志/CSV/JSON 结果（上限 256 KiB）供 AI 分析。
  9. `get_compute_artifact_download_url(workspace_id, job_id, path?)`：返回短时签名下载链接供用户点击下载大产物或整包 `.zip`。

---

### 5.7 前端算力中心与节点页升级

#### 侧边栏与路由
- 左侧边栏新增独立一级入口 **「算力」**（`/w/:wsId/compute`），位置紧邻「节点」「3D 打印机」「切片」。
- **可见性**：对工作区 `owner`/`admin` 及**至少被授权 1 台计算节点**的 `member` 可见；对 `guest` 隐藏。
- 严格遵循极简 UI 风格与中英双语 i18n 对称（同步更新 `frontend/src/i18n/locales/en/` 与 `zh-CN/`）。

#### 「算力」中心页面（`frontend/src/features/compute/`）
1. **节点概览区**：卡片展示每台可用计算节点的在线状态、OS 图标（Windows / Ubuntu）、GPU 型号与实时显存/利用率条、可用环境预设徽章（如 `MATLAB R2024b`、`Python venv`）、当前运行/排队数、快捷「提交任务」按钮。
2. **提交任务抽屉/弹窗**：
   - 选择节点、环境预设（区分工作空间隔离 `venv` 与只读宿主机 Conda/Mamba/MATLAB，含快捷命令模板：MATLAB batch / Python 脚本）；
   - 上传压缩包（节点在线时流式直传至算力机缓存，显示进度条与大小上限）或选择复用本节点近期已缓存历史代码包；
   - 填写任务名称、执行命令、工作子目录、输出子目录、超时时间（默认 24h，最高 7d）；
   - 可折叠的高级选项：环境变量键值对、可选开关「自动安装 `requirements.txt`（仅隔离 Python 环境生效）」、Windows Shell 选择（`powershell` / `cmd`）。
3. **队列与任务列表 / 详情抽屉**：
   - 节点队列视图清晰区分本空间任务与跨空间脱敏占用占位；
   - 任务详情包含：状态时间线、实时流式日志终端（支持自动滚屏与暂停）、GPU/CPU/显存监控小曲线、取消任务按钮；
   - **产物浏览器**：目录树 + 在线预览（文本/日志/CSV/JSON 与 `.png`/`.jpg`/`.webp` 仿真图表）+ 单文件或整包 `.zip` 流式下载。
4. **节点设置与授权抽屉（仅 `owner`/`admin` 可见）**：
   - 勾选授权本工作空间的哪些 `member` 使用该节点；
   - 调整本空间在该节点上的 `max_concurrency`、`allow_mcp`、`allow_mcp_submit`、`display_name`；
   - 查看节点只读公共数据目录别名（如 `INFOFLOW_SHARED_RL_DATASETS`）。

#### 现有「节点」页升级（`frontend/src/features/nodes/`）
- 增加节点类型徽章与筛选器：`全部` / `Gateway` / `Compute`（原版 Linux 节点统一标记为 `Gateway`）。
- 授权码创建弹窗支持选择 `node_kind`（`gateway` / `compute`）：
  - `gateway`：沿用现有 Linux 一键安装命令；
  - `compute`：展示 Windows PowerShell 安装引导（`GET /api/v1/agent/install-compute.ps1`，提示免签 `.exe` 首次可能触发 SmartScreen）、Ubuntu Bash 安装引导（`GET /api/v1/agent/install-compute.sh`）以及本地 Web GUI 访问提示。
- 系统管理员（`is_system_admin`）在 `compute` 节点详情中可见 **「共享工作空间绑定」** 管理面板（添加/启用/禁用/调整隔离选项/移除工作空间绑定）。
- 发行版管理页（`releases` tab）支持区分 `gateway` 与 `compute` 及 `linux` / `windows` 平台。

#### 站内实时通知
- InfoFlow 当前没有独立的持久化 `notifications` 数据库表；`realtime.Broker` 默认向工作区所有非 guest 成员广播事件，因此须为 `realtime.Event` 增加可选 `TargetUserID *uuid.UUID`（在 SSE 下发时按接收者精确过滤，仅发给提交人）。任务进入 `succeeded` / `failed` / `timeout` 后推送 `compute.job.finished`（仅含 `entity_id = job_id` 与最小状态信息），前端全局 SSE 监听器弹出简洁的站内 Toast 提醒并支持一键跳转任务详情。（若后续产品引入全局通知中心表，可直接复用该事件源。）

---

### 5.8 留给实现者决定的事项 & AI 补充的默认工程决策

#### 留给实现者（规划与编码阶段）决定的事项
- Rust 内部具体依赖选型（如托盘库、zip/tar 解析库、Win32 API 绑定 crate、内嵌静态资源方式），须确保 MIT/Apache-2.0 兼容且能交叉/原生编译 Windows amd64 + Ubuntu amd64/arm64。
- 后端模块组织方式（独立 `backend/internal/modules/compute` + `backend/internal/modules/mcp` 或在 `node` 内按文件拆分）。
- 前端组件目录拆分、图表复用组件（可复用 `nodes/MetricChart.tsx`）、i18n namespace 与 key 命名。
- 分阶段实施里程碑与 6 层验证测试方案（含 Windows 进程树与跨工作空间隔离越权测试）。

#### 本次设计中由 AI 补充的默认工程决策（供审阅核对）
以下参数未在对话中逐一指定，已按工程最佳实践给出默认值，如需修改请直接告知：
1. **队列真相源**：后端 PostgreSQL 为唯一调度真相源，Agent 无状态化执行并在重连后对账（避免断线丢队列）。
2. **大文件传输方式**：输入包与输出产物全部使用一次性 HMAC 签名票据 + 内存管道零落盘 HTTPS 流式直传（**主服务器零落盘**），不走 Base64 WebSocket 帧；上传新输入包要求目标算力机在线（已缓存包可离线引用）。
3. **任务超时**：默认 `24h`（86400s），可配范围 `60s` ~ `7d`（604800s）。
4. **输入压缩包大小上限**：默认 `1 GiB`（可在配置中调整）。
5. **本地产物 GC**：默认保留 `30` 天，或 `data_root` 所在磁盘使用率达到 `85%` 时按最旧已完成任务清理至 `80%`。
6. **MCP `inline_files` 上限**：`5 MiB`，文本产物直读上限 `256 KiB`，日志尾部读取上限 `64 KiB`。
7. **本地 Web GUI 默认端口**：`127.0.0.1:19820`，强制本机随机会话令牌防 CSRF。
8. **预览白名单**：文本/日志/CSV/JSON/MD 上限 `2 MiB`，位图图片（PNG/JPG/WebP）上限 `20 MiB`，禁 SVG/HTML 内联预览以防 XSS。
9. **鉴权边界**：敏感管理写操作（授权码、跨空间绑定、成员授权、节点配置）强制 `RequireSessionOnly`；任务与 MCP 读写允许 PAT。
10. **同空间普通成员可见性**：被授权 `member` 可看到同空间队列里他人的任务名、提交人昵称和状态（便于协调排队），但不可看他人命令、环境变量、日志、产物或取消他人任务。
11. **站内通知实现**：为 `realtime.Event` 增加可选 `TargetUserID` 定向过滤，复用现有 SSE 推送 `compute.job.finished` 前端 Toast；实时日志走独立按任务鉴权的 SSE 端点。
12. **公共只读数据目录映射**：由本地 GUI 配置目录别名到宿主机绝对路径（Web 端不可写），节点通过环境变量 `INFOFLOW_SHARED_<ALIAS>` 注入任务，避免重复上传超大数据集。
13. **共享 `compute` 节点全局权限与审计隔离**：`compute` 节点的全局生命周期操作（改全局名/吊销/删除/触发升级）与宿主机终端/文件管理（默认关闭）仅限 `system_admin`；`node_audit_logs` 中 `compute`/`mcp` 记录仅对 `owner`/`admin` 及操作本人可见。
14. **`storage_quota_gb` 执行语义**：先作为每工作空间 GC 目标清理最旧已完成任务，若仍超额则拒绝新上传并返回 `413 QUOTA_EXCEEDED`。
15. **执行 Shell 与既有 `node_*` 边界**：Ubuntu 默认 `bash -lc`、Windows 默认 `powershell.exe -NoProfile -NonInteractive -Command`（可选 `cmd.exe /C`）；现有 `node_tasks`/`node_monitors`/`node_printers`/`node_alert_rules` 第一期仅面向 `gateway` 节点。
