# 5Hz 实时子节点遥测与打印机状态推送设计

- **日期**：2026-12-30
- **状态**：待确认
- **范围**：Rust Agent（`infoflow-agent`、`infoflow-compute-agent`、`agent-common`）、Go Backend（`node`、`compute`、`router`）、React Frontend（`nodes`、`compute`、`printers`）

## 1. 背景与目标

当前子节点状态展示存在四层瓶颈：
1. **采集/上报频率受限**：网关与算力 Agent 默认 `telemetry_interval_sec = 2`，协议字段为整数秒（下限 `1s`）；网关每次采集全量扫描 `/proc`、`statvfs`、`/sys/class/thermal`；算力节点每次采集重新 spawn `nvidia-smi` 子进程。
2. **后端无实时推送**：`handleAgentTelemetry` 仅更新内存 `hub.SetLatestMetrics`（≥1.5s 写 `nodes.latest_metrics`，≥15s 写 `node_metrics`），不向浏览器推送实时遥测帧。
3. **前端纯慢轮询**：节点列表/详情 `3s`、历史曲线 `10s`、算力节点 `10s`、打印机列表/详情 `4s`（后端还有 `2s` 节流）。
4. **打印机未走事件推流**：`BambuLab` SDK 已有 `watch` channel 主动推送但未往主控转发；`FlashForge` 仅在前端轮询时触发单次 RPC 拉取。

### 目标
- **5Hz（200ms/帧）端到端实时展示**：覆盖网关节点系统指标、算力节点系统/GPU 指标、节点详情曲线图、以及 3D 打印机状态（硬件物理上报率不足 5Hz 时保持链路不节流、收到变化即推）。
- **肉眼可见摆动**：数值使用 `tabular-nums`，进度条采用 `150ms` 短过渡（避免 300ms+ 动画吞掉 200ms 跳动），节点详情页提供 `60s` 纯内存滑动实时曲线。
- **按需提速（零空闲浪费）**：无人观看监控页时保持 `2000ms` 默认低频；有人打开对应页面订阅 SSE 时自动切换至 `200ms`（5Hz），断开后经防抖自动回落。
- **保护 DB、打印机固件与租户隔离**：PostgreSQL 落库周期保持不变；慢浏览器丢旧帧不阻塞后端与 Agent；兼容无 Redis 单机部署；严格遵循工作区/项目 RBAC（拒绝 guest，算力节点按绑定校验）。

### 非目标与反目标
- **非目标**：不改变历史指标表 `node_metrics` 的 `15s` 持久化粒度；不替换现有业务事件 SSE（`/workspaces/{wsId}/events`）。
- **反目标**：禁止靠 `200ms` HTTP 轮询或 `200ms` 写 PostgreSQL 实现；禁止在高频下无节制 spawn `nvidia-smi` 或压垮 FlashForge 局域网固件；禁止修改工作区已有的未提交打印机协议底层逻辑（最小增量改动 `agent/src/printers.rs` 与 `backend/internal/modules/node/printers.go`）。

## 2. 约束

- **向后兼容**：保留 `WelcomePayload.telemetry_interval_sec`（旧 Agent 继续按 2s 工作），新增可选 `telemetry_interval_ms` 与 `telemetry_control` 下行消息。
- **RBAC 与多租户**：新增遥测 SSE 路由使用现有 `authenticator.RequireAuth`，拒绝 `guest`；仅推送调用方工作区有权查看的节点（网关 `workspace_id == wsId`；算力节点遵循 `node_workspace_bindings` 及 `includeDisabled` 规则）与打印机。
- **Redis 降级兼容**：单实例/无 Redis 时纯内存直推；有 Redis 时本地优先，可选跳过跨副本高频广播或仅在需要时支持（本版明确：单副本内存直推为主，保留扩展点）。
- **极简 UI & i18n 对称**：仅新增 `60s`（或 `live`）时间范围标签等必要最小文案，同步维护 `en` 与 `zh-CN` 词典。
- **现有未提交改动保护**：不回退或重写 `agent/crates/bambulab/*`、`agent/crates/flashforge/*` 等正在进行中的协议改动。

## 3. 方案选型

- **方案 A（已选定）**：**按需 5Hz 专用 SSE 遥测流 + Agent 快慢分层采样 + DB 解耦**。
  - 复用仓库已验证的 `fetch` SSE 模式（鉴权、断线重连、`Content-Type` 校验、直连 `VITE_API_BASE_URL`）。
  - 无需额外 ticket 往返；空闲 2s，观看时按需切到 200ms。
- **方案 B（未选）**：常驻 5Hz 上报 + 浏览器独立 WebSocket 遥测通道。
  - 空闲时持续消耗所有节点上行带宽与 `nvidia-smi`/procfs CPU；且新增 WS 握手与 ticket 维护成本高于收益。
- **方案 C（未选）**：直接把现有前端 `refetchInterval` 改成 `200ms`。
  - 5Hz HTTP 全量查库会迅速压垮连接池和 DB CPU，且无法突破 Agent 整数秒 `1s` 下限。

## 4. 详细设计

### 4.1 协议扩展（`agent-common` & Go `node/types.go`）

1. **`WelcomePayload`**（向后兼容新增可选字段）：
   - `telemetry_interval_ms?: u64`（默认 `2000`，允许范围 `200..=3600000`）
2. **新增主控→Agent 控制消息 `telemetry_control`**：
   ```json
   {
     "type": "telemetry_control",
     "payload": {
       "telemetry_interval_ms": 200,
       "printer_live_targets": [
         {
           "printer_id": "...",
           "brand": "bambulab",
           "ip": "192.168.1.10",
           "port": 8883,
           "serial": "...",
           "access_code": "..."
         }
       ]
     }
   }
   ```
   - `telemetry_interval_ms`：动态调整遥测采集周期（`200..=3600000`）。
   - `printer_live_targets`：仅网关节点消费；当本工作区有前端订阅打印机实时流时下发需要实时推送的打印机目标列表（空列表表示停止主动推送，节省固件与网络负载）。
   - 为避免泄露凭据到日志，Agent 绝不打印 `access_code`。
3. **新增 Agent→主控推送消息 `printer_status`**：
   ```json
   {
     "type": "printer_status",
     "payload": {
       "printer_id": "...",
       "online": true,
       "state": "printing",
       "status": { ... },
       "hms_decoded": [ ... ],
       "ts": "2026-12-30T10:48:00.123Z"
     }
   }
   ```

### 4.2 Agent 侧分层采集（Rust）

#### A. 网关节点（`agent/src/telemetry.rs`、`agent/src/ws_client.rs`、`agent/src/config.rs`）
- 将遥测定时器从 `Duration::from_secs` 改为 `Duration::from_millis`，支持 `telemetry_interval_ms`（下限 `200ms`，默认 `2000ms`），保留 `telemetry_interval_sec` 配置回退。
- `TelemetryCollector` 快慢分层：
  - **快路径（每次 `collect()`，5Hz 时每 200ms）**：`/proc/stat`（CPU%）、`/proc/meminfo`（内存/Swap%）、`/proc/net/dev`（网卡速率/总量）、`/proc/diskstats`（磁盘读写速率）、`/proc/loadavg`、`/proc/uptime`。
  - **慢路径（缓存 TTL `3000ms`，首次立即采集）**：`read_disk_mounts()` + `statvfs`、`count_proc_net_lines()`（TCP/UDP）、`count_processes()`（扫 `/proc` 目录）、`read_temperatures()`。
- 保留 `dt > 0.1` 阈值，200ms 周期下可准确计算网卡与磁盘即时速率。

#### B. 算力节点（`agent/crates/compute-agent/src/gpu.rs`、`telemetry.rs`、`ws_client.rs`、`config.rs`）
- 定时器改为毫秒级（`200..=3600000`），**复用单个 `ComputeTelemetryCollector` 实例**（不再每 tick `::new()`），并在后台 `spawn_blocking` 中缓存磁盘空间（TTL `3000ms`）。
- **GPU 常驻流式采样器**（`GpuSampler`）：
  - 当采样间隔 ≤ `1000ms`（如 5Hz）时，启动常驻子进程 `nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw --format=csv,noheader,nounits --loop-ms=<interval>`（Windows 下带 `CREATE_NO_WINDOW`），后台线程逐行解析并写入 `Arc<Mutex<Vec<GpuMetric>>>`。
  - 按 `nvidia-smi` 输出每组 GPU 行（`index` 回到 `0` 或达到已知卡数）原子替换快照，确保多卡不闪断。
  - 若间隔切回慢速（> `1000ms`）或连接断开，立即杀掉子进程并回收句柄，绝不泄漏僵尸进程。
  - 若本机无 `nvidia-smi` 或 `--loop-ms` 失败，自动退避（`5s`）并回退为低频单次调用，不阻塞主遥测。

#### C. 网关节点打印机实时推送（`agent/src/printers.rs`）
- `PrinterHub` 新增 `set_live_targets(targets: Vec<PrinterTarget>)`，按 `printer_id` 增删后台实时任务（配置指纹未变则复用已有任务，断开或 `close_all()` 时全部中止）。
- **BambuLab**：复用现有 `get_or_create_session` 并确保 `connect()`；订阅 `bl.mqtt().subscribe_state()`。监听 `rx.changed()`，收到新状态立即通过节流器（最小间隔 `200ms`）发出 `printer_status`；避免无意义空包刷屏。
- **FlashForge**：串行非重入后台拉取（绝不并发堆积请求）。目标间隔 `250ms`（4–5Hz 上限）；单次 RPC 超时设为 `2s`；若失败或单次耗时过长，自适应退避（`耗时 * 1.5` 或失败指数退避至 `5s`），恢复后回到快频率。
- **状态变化与错误**：若拉取连续失败 3 次（或断开），上报 `online: false, state: "offline"`（节流，不刷屏）。

### 4.3 后端实时分发、按需提速与 SSE（Go）

#### A. `TelemetryBroker`（新建 `backend/internal/modules/node/telemetry_stream.go`）
- 管理工作区级实时订阅者（按 `wsID` 分组）与节点级订阅引用计数：
  - `scope` 查询参数支持 `all`（默认，或逗号分隔 `nodes,compute,printers`）与可选 `node_id` 过滤（节点详情页只需单节点流）。
  - 严格 RBAC：校验调用方工作区角色为 `owner`/`admin`/`member`（拒绝 `guest`）；对于 `compute` 节点，启动订阅时及周期性校验 `node_workspace_bindings` 可见性（复用 `canViewDisabledComputeBindings` 与绑定的 `enabled` 状态）。
- **非阻塞 latest-wins 推送（关键）**：
  - 每个订阅者维护一个 `map[string]json.RawMessage`（key 如 `node:<id>`、`printer:<id>`）+ `sync.Mutex` + 容量为 `1` 的 `notifyCh`。
  - 收到遥测时只覆盖最新值并 `select { case sub.notifyCh <- struct{}{}: default: }`，**永远不阻塞 Agent WebSocket 读取循环**；写 SSE 的 goroutine 唤醒后批量取走当前待发快照，打包成 `event: telemetry`（支持合并多条更新，降低 syscall 和浏览器渲染次数）。
  - 额外携带 `seq` 和 `ts`，每 `20s` 发送 `: ping\n\n` 保活并重新校验会话/成员资格（与 `realtime.Broker` 一致，防止被禁用/移除用户持续收流）。
- **按需提速控制器（引用计数 + 防抖回落）**：
  - 当某个工作区有 ≥1 个 `nodes` 或 `compute` 订阅者（或指定 `node_id` 订阅者）时，将对应在线节点的期望间隔切到 `200ms`，立即发送 `telemetry_control`。
  - 当某个工作区有 ≥1 个 `printers` 订阅者时，汇总该工作区在线网关节点下有 IP 的打印机目标（解密凭据），发送 `telemetry_control` 的 `printer_live_targets`。
  - **防抖回落**：最后一个订阅者断开后，延迟 `3s` 再恢复 `telemetry_interval_ms: 2000` 与清空 `printer_live_targets`，避免页面跳转或刷新时的抖动。
  - **节点重连/打印机增删改**：新连接的节点或打印机配置变更时，立即根据当前活跃订阅状态重新同步 `telemetry_control`。
  - 注意：`compute` 节点跨工作区共享时，取所有绑定工作区订阅者中**最小**的期望间隔（`min(intervalMs)`），互不干扰。

#### B. Agent WS 接入与落库解耦（`backend/internal/modules/node/agent_ws.go`）
- `handleAgentTelemetry`：
  - `h.hub.SetLatestMetrics(a.ID, snap)`（每帧更新内存）。
  - 立即向 `h.telemetry.PublishNodeTelemetry(a.ID, a.WorkspaceID, a.NodeKind, snap)` 投递（对于 `compute` 节点，按其活跃绑定工作区 fan-out；非阻塞）。
  - `UPDATE nodes SET latest_metrics = ...` 保持 `>= 1500ms` 节流不变。
  - `INSERT INTO node_metrics` 保持 `>= 15s`（`MetricsPersistInterval`）节流不变。
  - 告警评估 `onTelemetry` 节流为 `>= 1000ms` 执行一次，避免 5Hz 下无意义加锁和频繁触发告警状态机。
- `AgentWS` 新增 `case "printer_status":`：
  - 校验仅网关节点允许上报。
  - 校验该 `printer_id` 确实归属 `ac.NodeID` 和 `ac.WorkspaceID`（防越权伪造其他工作区打印机状态，查小型内存/短 TTL 缓存或 DB 一次核验）。
  - 更新内存最新状态并立即推送到 `h.telemetry.PublishPrinterStatus(...)`。
  - `UPDATE node_printers` 落库节流：仅在 `state` 变化或距上次落库 `>= 2s` 时写入 PostgreSQL；仅在 `state` 变化时发原有 `printer.updated` 业务事件。
- 新增路由（挂载在 `router.go` 现有受保护工作区路由下，兼容 Cookie/Bearer 且带严格响应头）：
  - `GET /api/v1/workspaces/{wsId}/telemetry/stream`（`Content-Type: text/event-stream`, `Cache-Control: no-cache`, `X-Accel-Buffering: no`）

### 4.4 前端实时接入与丝滑渲染（React + TypeScript）

#### A. SSE 客户端与 Hook
- 新建 `frontend/src/api/telemetryStream.ts`（复用 `sse.ts` 的 `buildApiUrl`、`buildAuthHeaders`、`Content-Type` 校验与指数退避重连模式）。
- 新建 `frontend/src/hooks/useTelemetryStream.ts`：
  - 参数：`{ wsId, enabled, scope, nodeId? }`。
  - 通过 `requestAnimationFrame`（或 200ms 节流合并）将收到的快照写入局部状态（`nodesMap`、`printersMap`、`connected`、`liveSeries`），避免单帧多个节点同时到达造成重复 render。
  - 提供 `useNodeLiveMetrics` / `usePrinterLiveStatus` 便捷读取。
  - **兜底机制**：SSE 处于 `connected` 时，将原 HTTP 列表/详情轮询放宽为 `30s`（或 `false` + 仅在断流时启用 `3s/4s/10s` 回退），保证既有元数据和汇总字段不断更。

#### B. 页面接入与视觉摆动
- **`NodesPage.tsx`（FleetTab）**：
  - 接入 `scope: "nodes"` 实时流；卡片与表格的 CPU/MEM/DSK/NET/Uptime 优先读取实时快照；顶部 KPI（平均 CPU/MEM、总上下行网速）同步按实时快照即时重算。
  - `MiniBar` 过渡改为 `transition-[width] duration-150 ease-linear`，数值加 `tabular-nums`。
- **`NodeDetailPage.tsx`**：
  - 接入 `scope: "nodes", nodeId` 实时流，顶部状态栏与磁盘/挂载信息实时跳动。
  - 时间范围选择器增加 **`60s`**（默认显示或作为实时入口），维护前端内存最多 `300` 点（`60s × 5Hz`）滑动窗口；切到 `15m/1h/6h/24h/7d` 时，在 DB 历史点末尾动态拼接实时尾部点。
  - `MetricChart.tsx` 支持 `tabular-nums` 最新值显示，关闭或缩短路径重绘延迟，呈现连续流动的波形。
- **`ComputePage.tsx` & `ComputeNodeCard.tsx`**：
  - 接入 `scope: "compute"` 实时流；CPU/MEM/GPU 利用率/显存/温度/功耗实时跳动；`MiniBar` 使用 `duration-150 ease-linear`。
- **`PrintersPage.tsx` & `PrinterDetailPage.tsx`**：
  - 接入 `scope: "printers"` 实时流；喷嘴/热床/腔温、进度、层数、风扇、在线状态实时更新。
  - 在 `PrintersPage` 中，SSE 连接正常时关闭 `?refresh=1` 高频轮询（退为 30s 兜底刷新）。
  - `PrinterOverviewTab` 进度条过渡改为 `duration-150 ease-linear`。

#### C. i18n
- 同步更新 `frontend/src/i18n/locales/en/` 与 `zh-CN/`（若新增 `60s` 按钮或极简 `Live` 状态标识）。

## 5. 我做的工程默认决策（请核对）

1. **默认曲线视图**：在 `NodeDetailPage` 的时间范围中新增 `60s` 并将默认选中保持为 `60s`（纯内存 5Hz 滑动窗口，打开即可见曲线实时滚动），用户仍可切回 `15m`/`1h`/`6h`/`24h`/`7d`。
2. **FlashForge 保护**：目标轮询 `250ms`，但保留单飞串行 + 耗时/错误自适应退避，防止老固件卡死。
3. **跨副本策略**：本版遥测流基于单主控实例内存直推，不把 5Hz 遥测写入 Redis Pub/Sub（避免 Redis 带宽放大）；Redis 缺失时完全正常工作。
4. **回落防抖**：最后一个前端订阅者关闭后，`3s` 内若无新订阅再把 Agent 降回 `2000ms`。
5. **告警评估节流**：后端 `onTelemetry` 告警评估保持 ≥ `1s` 一次，不随 5Hz 放大。

## 6. 验证计划

1. **Rust 单测**：
   - `agent`：快慢分层采集缓存命中与速率计算、`telemetry_control` 解析与 200ms 钳位、网关 `PrinterHub::set_live_targets` 生命周期与 Bambu/FlashForge 节流/退避测试。
   - `compute-agent`：`GpuSampler` 多卡流式解析与退出清理、`telemetry_interval_ms` 动态调整测试。
   - 命令：`cargo test --manifest-path agent/Cargo.toml --workspace`
2. **Go 单测与竞态测试**：
   - `TelemetryBroker`：RBAC 拒绝 guest、compute 绑定隔离、latest-wins 慢客户端不阻塞、订阅引用计数提速与 3s 防抖回落、printer 归属校验与落库节流、`telemetry` 告警评估节流。
   - 命令：`cd backend; go vet ./...; go test -race -count=1 ./...`
3. **前端测试与构建**：
   - `useTelemetryStream` 合并/重连/断流回退测试、`MetricChart` `60s` 滑动窗口测试、`NodesPage` 既有测试兼容。
   - 命令：`cd frontend; pnpm typecheck; pnpm test; pnpm build`
4. **手工/联调验证**：
   - 检查 `git diff` 确认未破坏工作区原有未提交打印机协议改动。
   - 验证打开节点详情/列表/算力/打印机页时 Agent 收到 `telemetry_interval_ms: 200` 且浏览器每秒收到约 5 帧 `event: telemetry`；关闭页面 3s 后 Agent 恢复 `2000ms`。
