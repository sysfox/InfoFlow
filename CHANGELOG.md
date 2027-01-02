# Changelog

InfoFlow 的所有重要变更均记录于此文件。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [语义化版本（Semantic Versioning）](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.7.0] - 2027-01-02

### Security
- **跨栈 SSRF 与本地能力门控加固**：
  - **C-1**：打印机云代理（Bambu / FlashForge）与 `camera_stream_url` 增加官方域名白名单、禁重定向、保留/IMDS/CGNAT/NAT64 IP 拦截，并在 Rust 网关新增默认关闭的本地能力开关 `allow_printer_control`（既有节点需显式设置 `allow_printer_control = true` 或 `--allow-printer-control` 重新注册）。
  - **H-4 / M-1 / M-16**：OTA 与监控探针双端（Go/Rust）禁用重定向并在建连期钉选 IP 拦截保留地址；`resolvePublicURL` 仅信任 `TrustedProxies` 且安装命令改用 `INFOFLOW_AUTH_CODE` 环境变量；切片器 `browser_direct` 严格限制为无路径前缀的回环源并强制携带 `X-Requested-With: InfoFlow`。
- **认证、PAT Scope、多租户隔离与会话安全**：
  - **H-1**：全量 HTTP 路由与 MCP 工具挂载 PAT 细粒度 `scopes`（`/nodes`、`/printers`、`/slicer`、`/compute`、`/admin` 需显式对应域 scope）。
  - **H-2**：`slicer`、`entitylink`、`pageext`、`mcp` 四处统一补齐 `compute_node_members` 成员级 ACL。
  - **H-3 / M-2 / M-3 / M-4 / M-5**：告警 Webhook HMAC 密钥按工作区域分离并禁重定向；SSE 心跳重验 `api_tokens` 吊销状态与算力 ACL；禁用用户事务内清理会话并防 Redis 并发复活；`OptionalAuth` 与登录/注册/初始化/匿名邀请接收强制 Origin/CSRF 与 JSON `Content-Type` 校验，并限制超大密码输入 DoS。
  - **H-5 / H-6 / H-7 / M-7 ~ M-10 / L-4 / L-5**：收紧 Wiki 重命名（仅限可写未锁定页并透传真实 `ProjectID`）、锁定页公开分享与附件权限、`inbox` `PATCH` 可见性与 Guest 通知过滤、自动化 Webhook 脱敏、Guest 禁看工作量/关注者邮箱/项目内部成员邮箱、共享视图与跨项目关联删除权限、`guest ↔ member` 角色对账及 OKR 私有链接脱敏。
- **边缘节点、安装脚本、伴侣与部署加固**：
  - **H-8 / H-9 / M-12 / M-20**：`install-compute.sh` 禁止 root 写入用户 `~/.config/autostart` 符号链接并校验 PID 身份；`install-agent.sh` 保护自定义 `--config`、校验非符号链接、拒绝 `--auth-code` 命令行明文；`install-compute.ps1` 检查 `icacls` 退出码并按路径过滤进程；全部安装器与子进程剥离 `INFOFLOW_AUTH_CODE`；`orca-worker` 默认强制认证 Token、禁止 `*` CORS 并拦截 `..` 文件名逃逸。
  - **H-10 / H-12 / H-13 / M-13 / M-19**：Bambu FTPS 拦截 CRLF/路径穿越、脱敏 `PASS` 错误并流式落盘至 `0o600` 临时文件（限容量与 TTL）；FlashForge TCP 8899 拦截控制字符；`.3mf` 与 MJPEG 流限制解压/缓冲内存，修复 chunked 解码溢出；`compute-agent` `dispatch_job` 原子校验 `paused` 与并发上限、`clamp_bundle_max_bytes` 钳制本地上限、`process_tree.rs` 持有 Win32 进程句柄防 PID 复用误杀、托管 OrcaSlicer 强制 SHA-256 校验、更新器防降级与 `O_NOFOLLOW` 暂存并修复 `gc.rs` 缓存清理与 `local_gui.rs` 读头超时。
  - **M-6 / M-14 / M-15 / M-17 / M-18 / L-1 / L-10**：备份归档流式处理并拦截非普通文件/符号链接；Nginx 与内嵌 WebUI 补齐 SPA CSP、透传上游 `X-Forwarded-Proto`、Compose 默认绑定 `127.0.0.1`；管理端下载改用 `buildAuthHeaders()`；前端统一 URL 安全校验与 `.3mf` 解压 256 MiB 上限；管理端用户变更补写 `sysaudit`；CI PR 路径过滤补全。

### Added
- **Channels 团队即时沟通全面升级**：
  - 支持 `@mention` 与管理员 `@all` 自动补全、高亮及 ACL 隔离的收件箱通知。
  - 新增幂等 1v1 私聊（DM）API（严格双人 ACL）与侧栏 DM 分区/发起选择器。
  - 支持图片/文件上传、`Ctrl+V` 粘贴截图、拖拽上传及消息图片灯箱预览。
  - 支持频道内消息搜索、`Ctrl+K` 全局检索 ACL 过滤的频道消息，以及消息一键转任务。
- **高效协作与导航增强**：
  - 新增全站可复用 `ImageLightbox`（接入 Wiki、任务附件、频道）；`新建任务` 支持 Bug 模板、粘贴截图与默认关注；任务抽屉将附件前置。
  - Wiki 新增折叠 TOC 大纲与 `.md` 导出；时间线新增「未排期任务」折叠抽屉；新增全局快捷键帮助弹窗（`?`）与 `c` / `j` / `k` 导航。
  - `关联实体` 与 `自动化` 动作改为搜索下拉与选项选择器（告别手填 UUID）；`汇报` 支持 Markdown 复制/导出；邀请页补充邀请人/项目/角色/到期时间与隐私说明及密码显隐切换。
  - 侧栏 `3D 切片` 归入 `基础设施`、统一项目菜单顺序、无硬件时概览页展示任务 KPI、侧栏 `收件箱` 角标与顶栏铃铛实时同步、暗色主按钮提升至 WCAG AA 对比度。
- **运维监控与数据一致性**：`Prometheus` 注入 `RuntimeFunc`；HTTP `p99` 延迟统计剔除 SSE 长连接；新增 `/admin/migrations` 路由与 `/admin/logs` 加载骨架屏；`auth.ProjectAccess.IsArchived` 并在 14 个项目子模块统一拦截归档项目写操作。

### Fixed
- **数据库、并发环与业务逻辑**：`BusinessTables` 补登 `slicer_presets`/`slicer_workers`（防恢复/备库同步级联清空配置）；`0010` 回滚前清理冲突发布记录；`issue`/`page`/`issuerelation` 引入事务 advisory lock 与 `CYCLE` 防并发成环；`myissues` 批量删单清理附件/拦截归档/失效缓存；`cycles/rollover` 路由去重；5 个列表接口将 ACL 下推至 SQL `LIMIT/OFFSET` 前；模板 UTF-8 安全截断与全局模板展示；`alertroute` 落库后再扣冷却并允许绑定算力节点；`intake`/`automation`/`gitlink` 补齐钩子与缓存失效；`channel` 归档只读保护；支持连字符项目标识符（`FE-CORE-42`）；修复 `search` `COUNT(*)` 漏引用参数（`42P18`）与频道检索 `uuid = text` 类型推导错误。
- **前端体验与边界修复**：修复 Channels 权限 UI、Guest 守卫、手机端单栏布局、消息正序与 Markdown 渲染；修复 Guest 项目成员邮箱泄露并增加私有项目 Admin 可见性提示；修复 Guest 假按钮/路由守卫与看板卡片点击；修复 Member `nodes` 403 报错并补充节点/打印机空态引导；修复 `创建迭代`/`创建模块` 弹窗转圈滞留、`汇报` 卡死骨架、白板 URL/重复按钮、切片 `0.0 g` 警告、告警路由只读标签、打印机媒体失败内联错误、切换工作区遥测残留及全站默认状态/优先级/通知汉化与原始 Markdown 剥离。
- **边缘协议稳定性**：Bambu 6000 端口相机出错后重置流、实时遥测断线即推 `offline` 并自动重连；FlashForge TCP 8899 上传出错重置流并校验 `jog` 有限数；`uninstall` 优雅禁用并停止 systemd 单元。

### Tests
- 对齐 `CreateIssueModal` 与 `NodesPage` RBAC 单测、`ws_protocol_integration` 回环探针 SSRF 拦截断言，并补充覆盖全部安全与逻辑修复的 Go/Rust/Vitest 单元测试。

## [0.6.1] - 2026-12-30

### Added
- **远程算力节点全局最大并发配置（全栈）**：
  - **Rust Agent**：新增 `compute.config_update` RPC 处理远程更新 `global_max_concurrency`。
  - **Go 后端**：暴露远程算力节点 `global_max_concurrency` 配置接口。
  - **前端**：统一远程节点 `global_max_concurrency` 配置控件。
- **MCP 算力上传与外部工具接入指南**：
  - **MCP**：支持 base64 zip 上传与预签名输入包上传 URL。
  - **前端**：设置页新增外部工具 MCP 配置指南并包含 zip 上传工具说明。
- **OTA Agent 发布包实时同步进度**：后端暴露实时同步下载进度，前端节点页直接展示下载进度以替代冲突报错。

### Fixed
- **算力任务崩溃诊断与目录安全**：
  - **Rust Agent**：保留崩溃退出码与 Python 日志，并校验保护 `output_subdir`。
  - **Go 后端 / MCP**：拒绝保留的 `output_subdir` 目录名。
- **频道默认 slug 兼容非 ASCII 名称**：创建频道时若未指定 `slug`，默认使用频道 UUID 而非对名称做 ASCII slug 归一化。

### Tests
- **Compute Agent**：修复 `handle_archive_artifacts_emits_progress_and_ack` 测试中本地 mock HTTP 服务端未完整读取请求体即关闭连接导致的偶发失败。
- **E2E**：授权码改为硬删除后，更新 E2E 断言期望 `INVALID_AUTH_CODE`。

## [0.6.0] - 2026-12-30

### Added
- **五阶段全栈协作套件（Collaboration Suite Phases 1–5）**：
  - **Phase 1 — 核心协作与收件箱**：新增 `0018` 协作核心迁移；支持通知收件箱（`inbox`）、关注者与 `@mention` 提醒、跨项目「我的工作项」（`my-issues`）与批量操作、工作项关联与依赖（`issuerelation`）、子任务清单（`checklist`）、个人/共享保存视图（`savedview`）、待办分流队列与公开收集表单（`intake`），以及键盘导航快捷键。
  - **Phase 2 — 规划、时间与洞察**：新增 `0019` 规划迁移；支持计划/里程碑/OKR/项目更新与山丘图（`planning`）、个人日程与工时记录及团队负载（`timelog` / `planner`）、迭代燃尽图/速率/结转与项目洞察（`insights`），以及工作项时间线（Timeline）、日历（Calendar）与画廊（Gallery）视图。
  - **Phase 3 — 文档增强与协同白板**：新增 `0020` 文档迁移；Wiki 支持 Slash 命令编辑器、双向链接（backlinks）、行内评论、表情回应、版本历史与 diff 对比、模板及公开分享链接（`pageext`）；新增交互式 SVG 协同白板（`whiteboard`）。
  - **Phase 4 — 沟通与自动化**：新增 `0021` 沟通自动化迁移；支持文本频道/讨论串/表情回应（`channel`）、异步站会签到（`checkin`）、轻量级规则引擎与执行日志（`automation`），以及自定义字段定义与工作项字段值（`customfield`）。
  - **Phase 5 — InfoFlow 原生联动与 AI 辅助**：新增 `0022` 迁移；支持节点/打印机/算力实体与工作项双向关联（`entitylink`）、告警自动路由至项目收件箱（`alertroute`）、Git Webhook 集成与提交关联（`gitlink`）、可选外部 OpenAI 兼容协作助手（`aiassist`），并在 MCP 中开放全部协作工具。
- **5Hz 实时遥测流与算力环境包探测（全栈）**：
  - **Rust Agent**：支持分级 5Hz 采样、GPU 实时流与打印机状态推送；新增 `compute.env_packages` RPC 读取归档包依赖清单，并在本地桌面 GUI 支持自定义环境显示名称。
  - **Go 后端**：新增 `TelemetryBroker` SSE 实时流（按需 5Hz 加速）；暴露 `GET envs/packages` 接口；实时遥测 broker 接入 MCP。
  - **前端**：接入 5Hz 节点、算力与打印机实时更新流，在设置与提交任务弹窗中展示已安装与待安装依赖包。
- **系统日志、周期报告与管理员用户管理（全栈）**：
  - 新增数据库迁移 `0023_system_logs_and_reports`、`sysaudit` 结构化日志记录/脱敏/查询模块，以及周期报告指标调度与去重机制。
  - 后端暴露系统日志、周期报告、管理员用户管理及辅助密码重置 API，并将授权码改为硬删除（含历史已吊销记录）；前端新增系统日志查看器、周期报告页面、用户管理与密码重置 UI，并移除授权码吊销操作。
- **工作区/项目 Logo 上传与灵活 Unicode 项目标识符**：前后端支持上传自定义工作区/项目 Logo，并支持灵活的 Unicode 项目标识符校验与重命名。
- **通用 UI 组件与安全策略升级**：
  - 新增可复用 `ConfirmDeleteModal`（支持输入确认与勾选确认并覆盖全部破坏性操作流程）及 `Select` 对齐组件。
  - 全站账号表单强制实施强密码策略；升级全局加载动画徽标与动效。

### Changed
- **统一设置导航外壳**：重构整合前端设置页面至统一导航外壳，接入集成化管理员设置面板，并统一梳理修正中英文国际化文案与术语。
- **打印机控制状态同步**：将前端打印机控制与滑块改造为与实时遥测同步的有状态切换控件。

### Fixed
- **协作套件安全与权限加固**：收件箱工作区级通知排除 `guest`；工作项通知校验活跃用户与项目访问权限；公开收集表单增加限流并校验指派人；文档分享变更强制 `RequireSessionOnly`；反向链接同步限定当前用户；修复 MCP 协作工具参数与白名单校验。
- **3D 打印机与协议对齐**：
  - **Rust Agent**：拓竹（Bambu Lab）MQTT/G-code/3MF/SSDP/云端协议对齐 Bambu Studio `02.09.02.62`；闪铸（FlashForge）HTTP 8898/`uploadGcode`/TCP 8899/UDP 发现与摄像头对齐 Flash Studio，仅对 `>= 1 MiB` 上传发送 `Expect: 100-continue`；后端拒绝非法上传选项 JSON。
  - **前端/Compute Agent**：修复 `G92 E0` 极性、改善 OrcaSlicer 安装报错，远端切片自动排布原始 STL/OBJ，保留 CUDA PyTorch，上报任务峰值 GPU 利用率与显存，支持 `env-op` SSE 断线带序去重重连及 S3 预签名 `Content-Type` 匹配与 XML 错误解析。
- **系统审计、遥测与 UI 修复**：过期运行中的旧周期报告并正确标记更新失败；`sysaudit` 对 `access_key_id` 脱敏并按 UTF-8 rune 安全截断；节点告警节流在尾沿合并触发；修复大量协作视图的表单对齐、下拉框高度、表头裁剪、弹窗遮挡、暗色模式 option tokens 与错误处理。

### Tests & Docs
- 补充协作套件全栈后端/前端单元测试与组件测试（inbox/intake/issue/mcp/channels/checkins/automations/whiteboard/planner/planning/insights/my-issues 等）；新增 5Hz 实时遥测设计文档并修正 Bambu Lab A1 FTPS `/cache` 文档说明。

## [0.5.0] - 2026-12-30

### Added
- **可扩展 S3 / 腾讯云 COS 对象存储与 EdgeOne 签名分发（全栈）**：
  - **后端存储模块与热切换管理接口**：新增独立 `backend/internal/storage` 模块（基于 `aws-sdk-go-v2`，支持自定义 Endpoint / Region / `force_path_style`）、EdgeOne 短时效 URL 鉴权签名、AES-256-GCM 凭据加密与热切换管理器，并新增数据库迁移 `0015_s3_storage`；在 `admin` 模块提供系统管理员专用的存储配置、连通性测试与热切换 API（强制 `is_system_admin`、`RequireSessionOnly`、CSRF/Origin 与 SSRF IP-pinning 防护），支持热切换后历史本地/旧桶资源零断链读取，并在更换存储桶且存在既有对象时返回 `409 STORAGE_S3_OBJECTS_EXIST` 保护。
  - **附件与算力任务集成**：附件与 Wiki 图片（`attachments/{category}/...`）接入 `storage.Service`；算力输入包（`compute/bundles/`）支持工作区共享与直传（`node_id` 可空，不计入单节点本地磁盘配额），算力任务结束后自动将输出产物归档至 `compute/outputs/`；删除算力节点时保留已归档任务并支持按工作区清理对象。
  - **Rust Compute Agent**：支持通过 S3/COS 预签名 URL 下载并缓存算力输入包（强制 SHA-256 校验、禁用重定向并防止认证头泄露），以及任务完成后自动批量上传输出产物并上报进度与回执。
  - **前端**：新增系统管理员 COS / EdgeOne 存储配置面板（`StorageSection`）与双语 `settings` 语言包；算力中心支持 S3 直传输入包与已归档产物视图。
- **用户图片头像与腾讯云数据万象（CI）内容安全检测（全栈）**：
  - 新增数据库迁移 `0016_avatar_and_moderation`；在 `storage` 模块实现头像对象键/签名辅助函数及原生轻量 COS V5 签名 REST 图片审核客户端（`sensitive-content-recognition`，零额外 SDK 依赖，复用现有 SSRF 防护传输层）。
  - 接入头像上传、替换与删除接口并在全部用户 DTO 中暴露签名 `avatar_url`，对用户头像与附件图片（`category == "images"`）执行同步内容安全检测（违规/疑似拦截不落库），注册 `"avatars"` 用量统计钩子并提供内容安全热切换配置与探针测试 API。
  - 前端新增 `Avatar` 组件与个人资料头像上传/删除/首字母回退展示，并在 `StorageSection` 中补充 CI 图片审核开关、策略标识（`biz_type`）与疑似拦截配置。
- **按任务 Conda 环境支持 `conda_pip_packages`**：新增数据库迁移 `0014_compute_conda_pip_packages`，支持在按任务创建 Conda 环境时指定额外 pip 依赖包。
- **Web 3D 切片引擎升级**：升级前端切片几何处理（`geometry2d`）、支撑生成（`supports`）、Worker 并行重叠与 G-code 写入器（`gcodeWriter`），增强预设库（`profiles`）、`.3mf` 打包器（`threemfPackager`）及发送/存储流程。

### Fixed
- **3D 切片兼容性与参数隔离（全栈）**：
  - **Rust Compute Agent**：严格按附着模式（adhesion）隔离 brim/skirt/raft 字段避免陈旧参数泄露，对齐厂商机型规格、多耗材数组与 CLI `--arrange` 参数。
  - **Go 后端**：切片接口转发 `brand`/`model`/`arrange` 并回传算力切片统计信息。
  - **前端**：默认关闭附着模式（`none`），清理远端请求载荷并兼容 `FEATURE` 标签解析。
- **算力与 MCP 修复**：修复 `CondaEnvModal` 在轮询刷新时丢失状态、解析 CUDA UMD 版本并优化节点卡片展示；修复 MCP 工具安全处理可空的算力任务与输入包 `node_id`；对齐前端存储用量键名与后端 provider 一致。
- **拓竹（Bambu Lab）状态机修复**：当实际打印开始后正确将 `PREPARE` 状态提升为 `printing`。

### Tests & Docs
- 新增 S3/COS + EdgeOne 存储与用户头像/CI 图片审核设计文档与实施计划（`docs/superpowers/`）；补齐 `compute-agent` 厂商 CLI 探测与 manifest/平台行为测试。

## [0.4.4] - 2026-12-30

### Added
- **算力节点新建环境支持 GPU 版 PyTorch 替换（全栈）**：
  - 支持在新建公用/任务 Conda 环境及按任务 Conda 环境时开启 GPU 版 `torch`（CUDA）替换与安装；Compute Agent 探测宿主机驱动 `cuda_version` 并支持 `auto` 自动匹配或手动指定 `cu128`/`cu126`/`cu124`/`cu121`/`cu118` 官方 PyTorch wheel 源，自动规范化 `torch`/`pytorch`/`torchvision`/`torchaudio`、同步重装 ABI 匹配组件并验证 `torch.version.cuda`。
  - 后端新增数据库迁移 `0013_compute_torch_gpu`、白名单校验与 MCP Schema 支持；前端补充双语配置控件与重跑回填。
- **基础设施与应用 Compose 栈拆分及 Redis 持久化加固**：新增 `deploy/docker-compose.infra.yml` 与 `deploy/docker-compose.app.yml`，支持容器面板将数据库/Redis 基础设施栈与应用升级栈分离部署，并加固 Redis 持久化配置与静态部署守卫测试（`deploy_config_suite.py`）。
- **3D 打印机实时在线检测与断线感知（全栈）**：
  - **Rust Agent**：拓竹（Bambu Lab）MQTT 客户端与闪铸（FlashForge）TCP/HTTP 客户端支持实时检测打印机断线并在主机不可达时快速失败，新增集成测试 `printers_integration.rs`。
  - **Go 后端**：实时计算打印机在线状态并持久化离线状态转换，补充对应单元测试（`printers_test.go`）。
  - **前端**：在打印机列表、详情页与节点详情页将原有节点在线徽章替换为打印机实时在线状态指示，并同步更新中英文 `printers` 语言包与回归测试。

### Fixed
- **算力节点本地环境深度扫描与自动同步**：
  - Compute Agent 扩展读取 Windows 实时注册表 `PATH`、`~/.conda/environments.txt`、`~/.condarc`（`envs_dirs`）、Windows 卸载与 PEP 514 Python 注册表及 `conda info --envs --json`，准确发现自定义路径 Conda/Mamba、Python 与 `uv`（并过滤托管及临时任务目录）；新增 60 秒非易失能力指纹巡检并自动上报变更。
  - 后端在能力变化时向绑定工作区广播 `compute.node.updated` 并同步落库手动扫描结果；前端新建公用环境完成后立即合并显示并保持选中。
- **瞬态数据库故障下的认证弹性恢复**：后端在会话查询遇到瞬态数据库错误时返回 `503` 而非误判 `401`（`backend/internal/auth/auth.go`）；前端认证守卫针对瞬态错误自动重试，避免直接登出跳转登录页（`frontend/src/hooks/useAuth.tsx`、`frontend/src/App.tsx`）。

## [0.4.3] - 2026-12-30

### Added
- **算力节点任务目录隔离、环境只读开关与交互式 Conda 管理（全栈）**：
  - **Rust Compute Agent**：支持按任务目录（`task_dir`）组织工作空间与垃圾回收（`gc.rs`），支持环境只读覆盖配置，新增 `conda_ops.rs` 支持交互式 Conda 环境创建与流式日志上报，并在本地桌面 GUI 与遥测中同步暴露状态。
  - **Go 后端**：新增数据库迁移 `0012_compute_env_and_task_dir`，提供 `task_dir` 存储字段、远程环境只读开关 API、流式 Conda 操作接口（`envs.go`）及 MCP 工具联动（并补充 `envs_test.go`）。
  - **前端算力中心**：新增 `CondaEnvModal` 交互式 Conda 环境创建弹窗、节点设置抽屉中的远程环境只读开关，以及任务提交弹窗中的按任务 Conda 环境配置与中英文 `compute` 语言包。
- **前端动效、骨架屏与全站响应式/移动端体验优化**：
  - **UI 基础组件**：新增动效 tokens、骨架屏（`Skeleton`）、路线进度条（`RouteProgressBar`）与动画版 `Modal` / `Drawer` 原语。
  - **布局与全模块适配**：优化 `AppShell` 移动端抽屉与顶部导航、`CommandPalette`、`AuthLayout`、`WorkspaceOverview`、工作项（看板/列表/表格/详情抽屉）、Wiki 文档、迭代、模块、节点与 WebSSH 终端、算力中心、3D 打印机与设置页的移动端视口、安全区域、触控交互及加载状态。
  - **3D 切片工作台**：优化切片工具栏、侧边面板、底盘条、预览叠层与移动端触控变换 HUD。

### Fixed
- **OrcaSlicer 自定义 G-code 占位符与耗材物理属性兼容**：在 Compute Agent（`slicer.rs`）与伴生 Worker（`scripts/orca-worker/server.mjs`）中将 InfoFlow 自定义 G-code 占位符转换为 OrcaSlicer 兼容占位符，并在生成耗材 profile 时补充耗材物理属性字段。
- **前端 G-code 解析器增强**：修复 `gcodeParser.ts` 以兼容 OrcaSlicer 无空格层标记、圆弧指令（`G2`/`G3`）及时间注释解析，并新增单元测试 `gcodeParser.test.ts`。

### Changed
- **依赖维护**：迁移更新 `renovate.json` 配置。

## [0.4.2] - 2026-12-29

### Added
- **浏览器端 STEP 模型解析与导入进度条**：
  - 在 3D 切片工作台引入 `occt-import-js`（OpenCASCADE WebAssembly），通过独立按需加载的 Web Worker 在浏览器内直接将 `.step` / `.stp` 三角化为可渲染、可变换、可切片的 3D 网格（主包零体积膨胀）。
  - 导入 `.step` / `.stp` 时顶部居中展示语义化 `<progress>` 实时进度条（覆盖读取文件、加载 CAD 内核、三角化解析与生成网格阶段），并在提交至计算节点或外部 OrcaSlicer Worker 切片前自动导出为二进制 `.stl`（正确应用旋转、缩放与奇数镜像绕序修正）。
  - 补充中英文双语 `importProgress` 文案与单元测试（`meshLoader.test.ts`、`SlicerPage.test.tsx`）；Vercel CSP `script-src` 最小化放行 `'wasm-unsafe-eval'` 并同步更新静态部署守卫。

### Fixed
- **OrcaSlicer CLI 切片兼容修复（Compute Agent 与伴生 Worker）**：
  - 拦截并明确拒绝直接向 OrcaSlicer CLI 传递原始 `.step` / `.stp` 文件，解决 `Unknown file format: input file must have .stl, .obj, or .amf(.xml) extension.` 报错。
  - 按工作台打印机、工艺与耗材参数自动生成 `machine.json`、`process.json` 与 `filament.json`（强制确保 `layer_change_gcode` 包含 `G92 E0`），通过 `--load-settings`、`--load-filaments` 与 `--arrange 1` 调用 OrcaSlicer CLI，修复缺失重置挤出机指令导致的退出码 `-51` 错误。
  - 修复 `--export-3mf` 与 `--outputdir` 同时传完整路径时的路径拼接错误（改为仅传文件名 `plate_1.gcode.3mf`）。
- **Windows 被控端启动与子进程无黑窗加固**：
  - `detect_orcaslicer` 改为优先读取 `managed-manifest.json` 并在 Windows 上彻底禁止启动 `orca-slicer.exe --version`（OrcaSlicer 2.x 不支持该参数且 GUI 子系统可能闪窗）。
  - 在 Windows 上使用原生 Win32 `CreateProcessW`（`CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` + `STARTF_USESHOWWINDOW` / `SW_HIDE` + Job Object）隐藏执行 OrcaSlicer CLI；在伴生 Worker 中补充 `windowsHide: true`。
  - 启动与托盘菜单打开本地 Web GUI 改用 Win32 `ShellExecuteW`，彻底移除 `cmd /C start` 调用；为 `executor.rs` 的 `pip`/`uv` 安装命令补充 `CREATE_NO_WINDOW`，并为后台探测命令统一关闭 stdin。

## [0.4.1] - 2026-12-29

### Added
- **算力节点托管 OrcaSlicer 引擎全栈集成**：
  - **Rust Compute Agent**：集成受管 OrcaSlicer 引擎与自动安装器，通过协议、本地 GUI 与遥测上报安装和运行状态。
  - **Go 后端**：新增数据库迁移 `0011_compute_slicer`，支持算力节点 OrcaSlicer 任务中继、自动安装触发与工作区绑定开关。
  - **前端算力与切片工作台**：在算力节点卡片与设置抽屉中新增 OrcaSlicer 开关，在 3D 切片工作台与 Worker 弹窗中接入算力节点后端及中英文国际化文案。
- **3D 打印机实时舰队状态与 SSE 同步**：启用打印舰队实时状态轮询、已取消状态（`cancelled`）UI 展示及实时 SSE 事件同步，并补全双语 `printers` 语言包。
- **3D 切片耗材库与预设管理**：扩展耗材库、自动匹配、温度校验与 G-code 生成逻辑，新增分类耗材选择器、行内编辑器与自定义预设管理。
- **节点安装与卸载体验增强**：
  - **后端与 Agent**：新增工作区级发布包下载地址接口与 GUI 子系统 PowerShell 安装脚本支持；`infoflow-compute-agent` 支持无控制台自安装、单实例互斥与后台无缝交接。
  - **前端**：在授权码与版本发布视图中新增算力节点安装器下载入口，并在节点管理界面集成节点卸载命令指引。

### Fixed
- **前端 3D 切片内存泄漏与性能修复**：修复 `SlicerViewport3D` 中 `requestAnimationFrame` 递归分叉（fork bomb）导致的内存暴涨，清理切片 Worker、网格/G-code 解析器及打印机文件/摄像头面板的资源泄漏，并补充回归测试 `viewportMemory.test.ts`。
- **拓竹（Bambu Lab）打印与切片兼容修复**：
  - 修复 `A1` 与 `A1 mini` 打印机配置匹配（改为精确优先匹配并补充单元测试），对齐 `.gcode.3mf` 打包、缩略图尺寸与 A1 打印床范围限制。
  - 修复 `project_file` 指令下发、FTPS 连接顺序与 RPC 日志；将用户取消的打印任务正确映射为 `cancelled` 状态，保留 `FAILED` 告警并过滤占位文件。
- **子节点网络与发布包下载加固**：为 Agent WebSocket 连接添加 Happy Eyeballs IPv4/IPv6 回退；加固后端缓存发布包下载路径解析与滚动部署回退逻辑。

## [0.4.0] - 2026-12-29

### Added
- **跨平台算力子节点（Compute Nodes & `infoflow-compute-agent`）**：
  - **Rust Agent**：拆分共享协议与 OTA 校验 crate `agent-common` 并新增跨平台 `infoflow-compute-agent`（Windows / Linux），支持 GPU 与 Python/Conda/MATLAB 环境探测、进程树强杀（Windows Job Object / Unix PGID）、零落盘流式传输、磁盘 GC、双击图形化安装向导与开机自启、严格绑定 `127.0.0.1` 的本地桌面 Web GUI（含趋势图、GPU 图表与更新中心）与系统托盘，以及远程/手动/离线 OTA 更新。
  - **Go 后端**：新增数据库迁移 `0010_compute_nodes`、`gateway`/`compute` 节点分类与多平台 OTA 同步、多工作区共享绑定与成员 ACL、脱敏队列视图、零落盘 HMAC 流式传输中继、实时日志 SSE（带 `LogHub` 上限保护）以及面向算力任务的 Streamable HTTP MCP 服务端。
  - **前端与安装器**：新增算力中心（Compute Center）、节点详情/设置抽屉中的远程与手动更新控制、双平台安装脚本（`scripts/install-compute.sh`、`scripts/install-compute.ps1`）与 Windows 图形化双击安装指引。
- **Web 3D 切片工作台（MIT 纯前端引擎）**：
  - **前端切片引擎**：新增浏览器端纯 TypeScript MIT 3D 切片引擎（基于扁平 TypedArray 流水线、2D 扫描线填充与并行 Web Worker 池）、按需渲染与 GPU 缓存的 3D 视口、中心枢轴变换 HUD、右键菜单、贴面/自动朝向及相机控制。
  - **后端与外部 Worker**：新增数据库迁移 `0009_slicer`、切片预设管理与防 SSRF 外部 Worker 代理 API；新增零依赖 OrcaSlicer 伴生 Worker（`scripts/orca-worker/server.mjs`）及设计与使用文档（`docs/slicer-worker.md`）。

### Changed
- **子节点更新中心重构**：重写 `NodeUpdateCenter` 为单按钮操作并如实展示 OTA 状态与错误信息，完善相关安全与回归测试。
- **界面与布局精简**：移除右上角冗余实时状态指示器；将 3D 切片入口移至工作区侧边栏分组；对齐算力中心与节点详情页面样式，补全中英文 `compute` / `slicer` 国际化字典；精简本地桌面 Web GUI 宽屏 Bento 布局。
- **发版流水线扩展**：扩展 `.github/workflows/release.yml`、`scripts/gen-latest-release.mjs`、`scripts/version.test.mjs` 与 `docs/RELEASING.md`，支持构建并打包 `infoflow-compute-agent`（`linux/amd64`、`linux/arm64`、`windows/amd64.exe`）及双平台算力安装脚本。

### Fixed
- **OTA 与节点管理**：修复远端 OTA 检查始终执行并停止将同步失败误报为“已是最新”的问题；修复 `normalizeReleaseOs` 将 `darwin` 误判为 `windows` 的问题；修复 OTA 回退查询、主机能力守卫、OS 规范化以及注册接口接受可选 `node_kind` 提示的问题。
- **Compute Agent 跨平台稳定性**：修复 Windows 进程输出 UTF-8/ACP 解码、Unix 主机处理 Windows 反斜杠路径、Python 预设去重 / MATLAB 2026b / 自定义 Conda 根目录探测、Windows 安装脚本与更新器保留 `.exe` 后缀以及 Windows 替换重启遥测问题。
- **后端 CORS 与算力安全加固**：CORS 允许 `Cache-Control`（跨域 SSE）与 `X-Bundle-Size`（算力包上传）；修复算力模块配额错误码、`bigint` 溢出、写库路由（绑定/成员/前置条件读取）、`LogHub` 容量上限与 EOF 后分片忽略、MCP 文本/日志截断与工作区角色校验。
- **前端算力交互**：修复环境预设标签重复显示版本号的问题，以及 `SubmitJobModal` 与设置抽屉在轮询刷新时丢失状态的问题。

## [0.3.1] - 2026-12-29

### Fixed
- **Rust Agent 闪铸打印机 `/detail` 反序列化兼容**：修复闪铸固件 `5.2.1` 返回浮点 `"printSpeedAdjust": 0.0` 时触发 `invalid type: floating point '0.0', expected u32` 导致无法校验绑定和获取状态的问题，新增 `deserialize_opt_u32` 反序列化器与回归测试。

### Changed
- **依赖升级**：升级前端 `@tanstack/react-query` 至 `5.109.0`；升级后端 Go 模块依赖并适配 `pgx.Rows` mock。

## [0.3.0] - 2026-12-29

### Added
- **子节点一键更新与实时进度**：精简子节点 OTA 更新流程，支持自动同步与实时进度展示。
- **协作规范文档**：新增 `AGENTS.md`，提炼项目架构、安全红线、UI/i18n 规范、提交格式与分层验证命令。

### Changed
- **MIT 许可证纯净重构**：移除 `@makeplane/propel` 依赖，替换为本地 MIT 设计 Token（`frontend/src/styles/tokens.css`）；清理文档、脚本与源码中的 Plane、Propel 及 AGPL 引用。
- **前端极简文案重构**：精简核心视图、认证页、项目协作页、设置页、子节点与打印机页面中的冗余副标题、长描述与提示文案。

### Fixed
- **Rust Agent 打印机局域网发现**：修复拓竹（Bambu Lab）与闪铸（FlashForge）在多网卡主机上的局域网发现问题。

## [0.2.0] - 2026-12-29

### Added
- **局域网 3D 打印机管理全栈集成（闪铸 FlashForge & 拓竹 Bambu Lab）**：
  - **Rust Agent (`infoflow-agent`)**：引入 `printer-core`、`flashforge`、`bambulab`、`printer-kit` 协议 crate 至 `agent/crates/`；新增 `PrinterHub`（`agent/src/printers.rs`），支持持久会话池（保持 Bambu MQTTS 8883 增量 Shadow State）、UDP `19000` / SSDP `2021` 局域网发现、配对验证、全量打印/温控/灯光/风扇/运动/G-Code/AMS/IFS/校准/AI 检测/固件控制、分片文件上传与 `.3mf` 元数据解析、延时摄影分片下载、MJPEG `8080` 与 Port `6000` TLS-JPEG 抓拍及 WebSocket 实时推流、HMS 错误库导入解码以及 Bambu/FlashForge 云端 API 代理。新增集成测试 `agent/tests/printers_integration.rs`。
  - **Go 后端**：新增数据库迁移 `0008_printers`（注册 `node_printers` 表）；新增 AES-256-GCM 凭据加密与掩码（`printers_crypto.go`）、完整的 3D 打印机控制面 REST API（`printers.go`）、带单次 `ifct_` 票据鉴权与非阻塞丢帧保护的摄像头 WebSocket 桥接（`printers_camera.go`）及单元测试（`printers_test.go`）。
  - **前端 Web 工作台**：新增 `PrintersPage` 设备总览/局域网扫描/配对弹窗、`PrinterDetailPage` 6 大交互工作台标签页（总览监控与实时摄像头、运动与 G-Code、多色料站 AMS/IFS/烘干、文件与 `.3mf`/延时摄影、校准/PA/AI/HMS/连接设置、云端账号面板含自定义 JSON 动作执行器），接入侧边栏导航、路由及 `NodeDetailPage` 打印机标签页。
  - **国际化与测试**：新增完整中英文双语 `printers` 语言包（`en` / `zh-CN`），通过严格 key 与占位符一致性校验；新增 `printers-api.test.ts` 与 `PrintersPages.test.tsx`。

### Changed
- **构建与发版性能优化**：
  - 所有 Dockerfile 构建阶段改用 `--platform=$BUILDPLATFORM` 原生交叉编译（消除 Go、Node/Vite 在 `arm64` 构建时的 QEMU 模拟开销），并添加 BuildKit `pnpm` / `gomod` / `gobuild` / `cargo` 缓存挂载。
  - `deploy/Dockerfile.backend` 仅在 `BUILD_EMBED_UI=1` 时启用 `corepack`/pnpm；`deploy/Dockerfile.agent` 同步拷贝 `agent/crates/` 并启用 Cargo 缓存挂载。
  - `.github/workflows/release.yml` 重构为并行矩阵：`build-docker` 三镜像并行构建推送、`build-agent` `amd64`/`arm64` 双架构并行交叉编译（`key: agent-${{ matrix.arch }}` 隔离缓存）、`build-backend` 4 并发交叉编译；`.github/workflows/ci-tests.yml` 改为运行 `cargo test --workspace`。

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
- **前端 SPA（React 19 + Vite + TypeScript + Tailwind CSS v4）**：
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

[Unreleased]: https://github.com/sysfox/InfoFlow/compare/v0.6.0...HEAD
[0.6.0]: https://github.com/sysfox/InfoFlow/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/sysfox/InfoFlow/compare/v0.4.4...v0.5.0
[0.4.4]: https://github.com/sysfox/InfoFlow/compare/v0.4.3...v0.4.4
[0.4.3]: https://github.com/sysfox/InfoFlow/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/sysfox/InfoFlow/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/sysfox/InfoFlow/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/sysfox/InfoFlow/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/sysfox/InfoFlow/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/sysfox/InfoFlow/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/sysfox/InfoFlow/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/sysfox/InfoFlow/releases/tag/v0.1.0
