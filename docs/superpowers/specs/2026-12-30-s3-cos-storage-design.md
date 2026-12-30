# InfoFlow 全站接入腾讯云 COS（S3 兼容）+ EdgeOne 设计方案

- **日期**：2026-12-30
- **状态**：待用户最终审批（已完成 Builder Check 审查并补齐全部决议）
- **规模**：项目级（跨 `backend/`、`agent/crates/compute-agent/`、`frontend/`、数据库迁移 `0015`）

---

## 1. 背景与目标

当前 InfoFlow 仅在附件模块（`attachments`）抽象了 `storage.ObjectStore`（仅 `LocalDiskStore` 实现），算力输入包（`compute_bundles`）通过服务端内存零落盘流式转发至节点本地缓存，任务输出产物（`outputs`）仅保存在算力节点本地磁盘。这带来三个问题：

1. 附件/Wiki 图片受限于单机本地盘，不利于容器化与无状态部署。
2. 算力输入包强依赖目标节点在线，清缓存或换节点需重复上传。
3. 算力任务产物随节点清理或下线而不可访问，预览/下载也全走节点 RPC 与后端中转。

### 目标（Goals）
- **覆盖范围**：附件与 Wiki 图片（`attachments`）、算力输入包（`compute_bundles`）、算力输出产物（`outputs`）。
- **存储与分发**：接入**私有读**腾讯云 COS（兼容标准 S3 API，保留自定义 Endpoint / Region / `force_path_style` 以兼容未来切换 R2/MinIO/OSS），下载与预览统一走 **EdgeOne 自定义域名 + 短时效 URL 鉴权**。
- **算力产物自动归档**：任务结束后，由 Rust `compute-agent` 自动将 `outputs/` 全量上传至 COS（受单任务体积上限约束，超限跳过并记录告警/状态）。
- **后台可视化配置与热切换**：系统管理员（`is_system_admin`）在管理界面配置 COS / EdgeOne 参数、测试连接并即时热切换，密钥使用 AES-256-GCM 加密存库。
- **零断链兼容**：数据库记录每条资源的 `storage_backend`（及桶/前缀元数据），热切换后新写入走新配置，历史本地或旧桶数据继续从原位置正常读取；关闭或未配置 S3 时自动回退本地/节点缓存模式。
- **清晰可扩展的对象路径规范**：去掉多余的 `business/` 中间层，顶层直接按域平级划分（`attachments/{category}/...`、`compute/{kind}/...`，预留 `backups/`、`releases/`、`reports/`），支持可选全局 `key_prefix`。
- **独立高可扩展存储模块**：将 S3/COS 客户端、EdgeOne 鉴权签名、路径构建、配置加密、热切换、多副本同步及用量统计钩子封装在独立的 `backend/internal/storage` 模块中；业务模块仅依赖 `storage.Service` 门面，不直接引用 AWS SDK，未来备份、OTA 包、报告等新模块可零侵入接入。
- **算力输入包工作区共享**：COS 模式下的 `compute_bundles` 归属工作区（`node_id` 可空），上传一次即可被该工作区内任意有权限的算力节点复用，且不计入单节点本地磁盘配额 `storage_quota_gb`。
- **删除算力节点保留已归档任务**：`DeleteNode` 时历史任务解除节点外键（`ON DELETE SET NULL`）并保留节点名称快照，已归档到 COS 的产物依然可查、可预览、可下载；删除整个工作区时异步清理该工作区下全部 COS 对象与前缀。

### 非目标（Non-Goals）
- 本期不迁移**系统备份归档**（`INFOFLOW_BACKUP_DIR`）、**Agent OTA 发布包**（`INFOFLOW_AGENT_RELEASES_DIR`）和**诊断报告**（`INFOFLOW_REPORT_DIR`）。
- 本期不迁移 slicer 临时文件或 conda 环境包缓存。
- 本期不替换或删除算力节点现有的 `TransferRegistry` / 本地 RPC 预览链路（非 S3 模式或超过归档上限的任务继续走现有链路）。

### 反目标（Anti-Goals — 即使技术上能跑也算失败）
- 私有工作区文件（尤其是私有附件、算力产物）可通过永久公开链接被未授权访问。
- 长期 COS AK/SK 或 EdgeOne 鉴权密钥下发至浏览器、算力节点或出现在明文日志/API 响应中。
- 热切换至 COS 后导致既有本地附件/图片出现 404，或切换中未完成的上传损坏已有数据。
- 大体积算力包（1 GB）上传或产物归档把后端内存/带宽打满或 OOM。
- 允许普通成员、guest 或 PAT 修改全局存储配置，或允许测试连接接口被滥用为 SSRF 跳板。

---

## 2. 约束

- 遵循 `AGENTS.md` 安全铁律：
  - 全局存储配置变更严格校验 `users.is_system_admin` + `auth.RequireSessionOnly`（拒绝 PAT）+ CSRF/Origin 校验。
  - 自定义 Endpoint / CDN 域名在保存和测试连接时执行 URL 格式校验与 SSRF 防护（禁用危险协议、禁止私网/环回/云元数据地址，除非系统显式允许内网 S3 调试开关）。
  - 附件保持现有 magic-bytes 内容嗅探、主动标签（SVG/HTML/XML）防 XSS 降级为 `application/octet-stream` 与 `attachment`。
  - 前端新增文案同步更新 `en` 与 `zh-CN` i18n，保持 MIT 依赖纯净与极简 UI。
- 依赖控制：
  - Go 后端引入 `github.com/aws/aws-sdk-go-v2`（`config` / `credentials` / `service/s3` / `feature/s3/manager` 或原生 presigner），无重框架。
  - Rust `compute-agent` 复用已有 `reqwest`（`rustls-tls` + `stream`）、`sha2`、`tokio`、`futures-util`，**不引入**重型 AWS Rust SDK。
- 加密依赖说明：沿用仓库现有 [slicer/crypto.go](file:///d:/D-Project/InfoFlow/backend/internal/modules/slicer/crypto.go) 的 AES-256-GCM（`v1:<base64>`）模式，使用独立域分离派生密钥 `sha256("infoflow-storage-settings:" + cfg.SigningSecret)`。**约束**：启用 UI 持久化存储密钥时，生产环境必须固定配置 `INFOFLOW_SIGNING_SECRET`，否则进程重启后将无法解密已入库密钥（UI 需给出明显状态提示）。
- `frontend/vercel.json` 当前 CSP 已允许 `img-src ... https: http:` 与 `connect-src ... https: wss: http: ws:`，保持 `script-src 'self' 'wasm-unsafe-eval'` 不放宽。

---

## 3. 架构方案对比（Approaches）

| 维度 | 方案 1：混合直传（**已选定**） | 方案 2：全后端流式代理 | 方案 3：全量浏览器/节点直传 |
| :--- | :--- | :--- | :--- |
| 附件 / Wiki 图片（≤20 MB） | 经后端校验并写入 COS | 经后端写入 COS | 浏览器直传 COS |
| 算力 `bundle`（≤1 GB） | 浏览器预签名直传 COS 源站 | 经后端流式转存 COS | 浏览器预签名直传 COS |
| 算力 `outputs` | Rust Agent 预签名直传 COS 源站 | Agent 经 `TransferRegistry` 推后端再写 COS | Agent 预签名直传 COS |
| 下载 / 预览 | 私有 COS + EdgeOne 鉴权短链 | 私有 COS + EdgeOne 鉴权短链 | 私有 COS + EdgeOne 鉴权短链 |
| 安全控制 | 保留附件实时嗅探；大文件隔离至直传 | 全部经后端最集中 | 附件需回调后二次拉取头部校验 |
| 后端带宽/内存压力 | 低（仅小附件经过后端） | 高（1 GB 上传流量翻倍） | 最低 |
| COS CORS | 仅需针对前端域名放行 PUT/GET/HEAD | 无需配置 | 需要配置 |

**选定方案 1 的原因**：兼顾附件安全校验、大体积算力包零后端瓶颈、以及 EdgeOne 加速下载。

---

## 4. 对象路径规范（Object Key Layout）

所有 S3/COS 对象 Key 去掉多余的 `business/` 层级，**顶层直接按域平级划分**（无前导 `/`），由 `storage/keys.go` 的统一 `BuildKey(KeySpec)` 生成与校验：

```text
[{key_prefix}/]attachments/{category}/{workspace_id}/{yyyy}/{mm}/{attachment_id}{ext}
[{key_prefix}/]compute/bundles/{workspace_id}/{yyyy}/{mm}/{bundle_id}{ext}
[{key_prefix}/]compute/outputs/{workspace_id}/{yyyy}/{mm}/{job_id}/{rel_path}
```

### 4.1 预留未来扩展命名空间（同级对称，本期不实施）
```text
[{key_prefix}/]backups/{yyyy}/{mm}/{backup_id}.tar.gz
[{key_prefix}/]releases/{agent_kind}/{version}/{os}/{arch}/{filename}
[{key_prefix}/]reports/{yyyy}/{mm}/{report_id}.{json|md}
```
未来任意新模块接入只需定义自己的 `{domain}`（如 `backups`、`exports`、`avatars`）并通过 `KeySpec` 调用，无需调整路径层级或生命周期前缀约定。

### 4.2 `attachments/{category}` 分类规则
分类仅由**服务端嗅探后的 `content_type` 和净化后的扩展名**决定，不信任客户端自报分类：

| category | 判定规则（优先按嗅探 MIME，次按小写净化扩展名） |
| :--- | :--- |
| `images` | `image/png`, `image/jpeg`, `image/gif`, `image/webp`（安全可内联图片；SVG 因主动脚本风险归入 `other`） |
| `docs` | `application/pdf`, `text/plain`, `text/markdown`, `text/csv`, `application/json`, `application/msword`, `application/vnd.openxmlformats-officedocument.*`, `application/vnd.ms-*`, 对应扩展名 `.pdf/.doc/.docx/.xls/.xlsx/.ppt/.pptx/.md/.txt/.csv/.rtf/.odt` |
| `models` | `.stl`, `.3mf`, `.obj`, `.step`, `.stp`, `.iges`, `.igs`, `.gcode`, `.bgcode`, `.amf`, `.ply` |
| `archives` | `application/zip`, `application/gzip`, `application/x-tar`, `application/x-7z-compressed`, `application/x-rar-compressed`, 扩展名 `.zip/.tar/.gz/.tgz/.bz2/.xz/.7z/.rar` |
| `other` | 其余全部类型（含 `.svg`、`.html`、`.xml` 及未知二进制） |

### 4.3 安全与编码约定
- `key_prefix`：可选（如 `prod`、`staging`），规范化为去首尾 `/` 的 `[a-zA-Z0-9._/-]`，禁止 `..` 与空段。
- `{workspace_id}`、`{attachment_id}`、`{bundle_id}`、`{job_id}` 均为标准小写 UUID。
- `{yyyy}/{mm}` 取对象创建时间的 UTC 年月。
- `{ext}` 使用现有 `sanitizedExt`（`bundle` 使用 `bundleArchiveExt`），原始中文/特殊字符文件名仅存于数据库 `filename` 字段，通过 `Content-Disposition` 返回。
- `compute/outputs/.../{rel_path}` 的每一段必须通过现有 `validateArtifactPath`（POSIX 相对路径、禁 `..`、禁控制字符、禁反斜杠、禁绝对路径与盘符）。
- 对本地磁盘存量记录（`storage_backend = 'local'`），`storage_key` 仍保持原有扁平 `{uuid}{ext}`，不强制重命名。

---

## 5. 数据库变更（Migration `0015_s3_storage`）

### 5.1 新建全局单例配置表 `storage_settings`
沿用 [0007_agent_ota.up.sql](file:///d:/D-Project/InfoFlow/backend/internal/db/migrations/0007_agent_ota.up.sql) 单例模式，并加入 `db.ApplicationTables`（**不**加入 `BusinessTables`，避免业务数据恢复覆盖运维存储凭证）：

```sql
CREATE TABLE IF NOT EXISTS storage_settings (
    id                      SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled                 BOOLEAN NOT NULL DEFAULT FALSE,
    provider                TEXT NOT NULL DEFAULT 'cos' CHECK (provider IN ('cos', 's3')),
    endpoint                TEXT NOT NULL DEFAULT '',
    region                  TEXT NOT NULL DEFAULT '',
    bucket                  TEXT NOT NULL DEFAULT '',
    key_prefix              TEXT NOT NULL DEFAULT '',
    force_path_style        BOOLEAN NOT NULL DEFAULT FALSE,
    access_key_id_enc       TEXT NOT NULL DEFAULT '',
    secret_access_key_enc   TEXT NOT NULL DEFAULT '',
    cdn_base_url            TEXT NOT NULL DEFAULT '',
    cdn_auth_mode           TEXT NOT NULL DEFAULT 'presigned_s3' CHECK (cdn_auth_mode IN ('edgeone_type_a', 'edgeone_type_d', 'presigned_s3')),
    cdn_auth_key_enc        TEXT NOT NULL DEFAULT '',
    cdn_auth_param          TEXT NOT NULL DEFAULT 'sign',
    cdn_ts_param            TEXT NOT NULL DEFAULT 't',
    cdn_url_ttl_sec         INT NOT NULL DEFAULT 600 CHECK (cdn_url_ttl_sec >= 60 AND cdn_url_ttl_sec <= 86400),
    upload_url_ttl_sec      INT NOT NULL DEFAULT 900 CHECK (upload_url_ttl_sec >= 60 AND upload_url_ttl_sec <= 3600),
    output_archive_enabled  BOOLEAN NOT NULL DEFAULT TRUE,
    output_max_archive_mb   INT NOT NULL DEFAULT 1024 CHECK (output_max_archive_mb >= 1 AND output_max_archive_mb <= 51200),
    output_max_archive_files INT NOT NULL DEFAULT 1000 CHECK (output_max_archive_files >= 1 AND output_max_archive_files <= 10000),
    retention_days          INT NOT NULL DEFAULT 30 CHECK (retention_days >= 0 AND retention_days <= 3650),
    updated_by              UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO storage_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
```

> **说明**：已移除 `'none'` 模式以杜绝私有文件变成公开永久链接。`cdn_auth_mode = 'presigned_s3'` 允许在尚未配好 EdgeOne Key 时直接签发 S3 预签名 GET 作为过渡；腾讯云 COS + EdgeOne 生产环境使用 `edgeone_type_a` 或 `edgeone_type_d`。`retention_days = 0` 表示永不自动过期。`output_max_archive_files`（默认 1000，上限 10000）防止大量零碎小文件撑爆 WebSocket 帧与 Postgres `JSONB`。

### 5.2 现有表扩展（向后兼容，默认值保证既有数据零改动）

```sql
ALTER TABLE attachments
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local' CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_category TEXT NOT NULL DEFAULT 'other',
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '';

ALTER TABLE compute_bundles
    ALTER COLUMN node_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS storage_backend TEXT NOT NULL DEFAULT 'local' CHECK (storage_backend IN ('local', 's3')),
    ADD COLUMN IF NOT EXISTS storage_key TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS upload_status TEXT NOT NULL DEFAULT 'ready' CHECK (upload_status IN ('pending', 'ready', 'failed'));

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_node_id_fkey;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

ALTER TABLE compute_bundles
    DROP CONSTRAINT IF EXISTS compute_bundles_storage_mode_check;
ALTER TABLE compute_bundles
    ADD CONSTRAINT compute_bundles_storage_mode_check CHECK (storage_mode IN ('node_cached', 's3_stored', 'purged'));

CREATE INDEX IF NOT EXISTS idx_compute_bundles_ws_s3
    ON compute_bundles (workspace_id, created_at DESC)
    WHERE storage_mode = 's3_stored' AND upload_status = 'ready';

CREATE INDEX IF NOT EXISTS idx_compute_bundles_s3_expiry
    ON compute_bundles (storage_mode, expires_at)
    WHERE storage_mode = 's3_stored';

ALTER TABLE compute_jobs
    ALTER COLUMN node_id DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS node_name_snapshot TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_storage_backend TEXT NOT NULL DEFAULT 'node' CHECK (artifacts_storage_backend IN ('node', 's3')),
    ADD COLUMN IF NOT EXISTS artifacts_storage_bucket TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_storage_prefix TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_archive_status TEXT NOT NULL DEFAULT 'none' CHECK (artifacts_archive_status IN ('none', 'pending', 'uploading', 'archived', 'skipped_limit', 'failed')),
    ADD COLUMN IF NOT EXISTS artifacts_archive_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS artifacts_manifest JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS artifacts_archived_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS artifacts_expires_at TIMESTAMPTZ;

ALTER TABLE compute_jobs
    DROP CONSTRAINT IF EXISTS compute_jobs_node_id_fkey;
ALTER TABLE compute_jobs
    ADD CONSTRAINT compute_jobs_node_id_fkey
        FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE SET NULL;

-- 仅非空 node_id 参与节点队列索引
DROP INDEX IF EXISTS idx_compute_jobs_node_queue;
CREATE INDEX IF NOT EXISTS idx_compute_jobs_node_queue
    ON compute_jobs (node_id, priority DESC, queued_at ASC)
    WHERE status = 'queued' AND node_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_compute_jobs_artifacts_expiry
    ON compute_jobs (artifacts_storage_backend, artifacts_expires_at)
    WHERE artifacts_storage_backend = 's3' AND artifacts_purged = FALSE;
```

- `compute_bundles.storage_key` 仅在 S3 模式下填充（老记录为空串），`upload_status = 'pending'` 表示已申请预签名上传尚未完成校验，超过上传 TTL 后由后台清扫任务清理。
- `compute_jobs.artifacts_manifest` 记录归档后的文件清单（`[{path, size_bytes, mime_type, sha256}]`），供网页端**零 RPC、零 COS List** 秒开产物列表（节点离线/下线也能浏览目录！）。

---

## 6. 独立可扩展存储模块（`backend/internal/storage/`）

`internal/storage` 保持**零业务依赖**（不 import `attachment`、`compute`、`backup`、`node`），彻底避免循环引用；只有 `storage` 包内部引用 `aws-sdk-go-v2`，所有业务模块均只面向 `storage.Service` 编程。

### 6.1 模块分层与核心接口
- `types.go`：
  - `ObjectRef{Backend, Bucket, Key}`：统一描述一条持久化对象的物理位置，读写删按 `Backend` + `Bucket` 自动路由。
  - `KeySpec{Domain, Kind, ScopeID, CreatedAt, ObjectID, Ext, RelPath}`：统一路径构建入参。
  - `PutOptions{ContentType, ContentDisposition, MaxBytes, Metadata}`、`PresignOptions{TTL, ContentType, ContentLength, ContentDisposition}`。
  - `UsageProvider` 接口：`Name() string` + `CountS3Objects(ctx, bucket) (int64, error)`。各业务模块（本期 `attachments`、`compute_bundles`、`compute_outputs`，未来 `backups`、`releases`、`reports`）向 `Manager` 注册自己的 `UsageProvider`，自动纳入管理后台统计卡片与“存在 S3 对象时禁止清空凭证”保护，**新增接入模块时无需修改 `storage` 或 `admin` 核心代码**。
- `storage.go`：保留现有 `ObjectStore` 接口与 `LocalDiskStore` 实现（保证单测和无 S3 模式零改动）。
- `driver.go`：底层 `ObjectDriver` 接口（`Put` / `Open` / `Head` / `Delete` / `DeletePrefix` / `PresignPut` / `PresignGet` / `CreateMultipartUpload` / `PresignUploadPart` / `CompleteMultipartUpload` / `AbortMultipartUpload`）。本期提供 `local` 与 `s3` 两种 driver；未来如需接入非 S3 协议对象存储只需新增 driver 实现。
- `keys.go`：集中实现 `BuildKey(prefix, spec)`、`ClassifyAttachment`、`NormalizePrefix` 与全路径段安全校验（禁 `..`、空段、控制字符、反斜杠、前导 `/`）。
- `s3_store.go`：基于 `aws-sdk-go-v2/service/s3` 实现 `S3Store`（满足 `ObjectDriver`）：
  - `Put` / `Open` / `Delete` / `Head` / `DeletePrefix`（按前缀批量删除任务产物）
  - `PresignPut`（单文件，可选签名 `ContentLength` 与 `ContentType`）
  - `CreateMultipartUpload` / `PresignUploadPart` / `CompleteMultipartUpload` / `AbortMultipartUpload`
  - `PresignGet`（用于节点拉取 `bundle` 或 `presigned_s3` 回退模式；支持 `ResponseContentDisposition` 与 `ResponseContentType`）
  - **腾讯云 COS 适配要点**：
    - `UsePathStyle = cfg.ForcePathStyle`（COS 默认 `false`，即 virtual-hosted style）。
    - 自定义 `BaseEndpoint`（如 `https://cos.ap-guangzhou.myqcloud.com`）。
    - 关闭 AWS SDK v2 默认自动添加的 CRC32 校验头/不支持的 trailer 选项（`RequestChecksumCalculationWhenRequired`、`ResponseChecksumValidationWhenRequired`），确保与腾讯云 COS 预签名 PUT 完全兼容。
    - 强制单次操作带 `context.WithTimeout` 防止挂起。
- `edgeone.go`：EdgeOne URL 鉴权签名器（纯标准库 `crypto/md5` / `crypto/rand`）：
  - **Type A**：`{cdn_base_url}/{encoded_key}?{sign_param}={ts}-{rand}-{uid}-{md5(path-ts-rand-uid-key)}`
  - **Type D**：`{cdn_base_url}/{encoded_key}?{sign_param}={md5(key+path+tsHex)}&{ts_param}={tsHex}`
  - 统一对 `encoded_key` 的每个路径段执行 RFC 3986 percent-encoding，保留 `/` 分隔符。
  - 若 `cdn_auth_mode` 不为 `edgeone_type_a` / `edgeone_type_d`，回退使用 `S3Store.PresignGet`；禁止 `'none'`。
- `settings.go`：`StorageSettings` 读写（经最小 `SettingsRepo` 接口与 DB 解耦）、AES-256-GCM 加解密、掩码脱敏、`ValidateEndpoint`（防 SSRF + 协议限制）。
- `manager.go`：`DynamicManager` 实现统一对外门面 `storage.Service`（支持**原子热切换 + 多实例同步 + 插件式用量统计**）：
  - `RegisterUsageProvider(p UsageProvider)`：业务模块启动时注册。
  - `BuildKey(spec KeySpec) (string, error)`：自动附带当前生效的 `key_prefix`。
  - `PutObject(ctx, key, r, opts) (ObjectRef, int64, error)`：自动按 `writeEnabled` 写 S3 或本地并返回 `ObjectRef` 落库。
  - `OpenObject(ctx, ref)` / `HeadObject(ctx, ref)` / `DeleteObject(ctx, ref)` / `DeletePrefix(ctx, refPrefix)`：按 `ref.Backend` 与 `ref.Bucket` 自动路由。
  - `PresignUpload(ctx, key, opts)` / `CreateMultipart` / `PresignUploadPart` / `CompleteMultipart` / `AbortMultipart`：统一预签名直传能力（供 `compute` 及未来大文件模块复用）。
  - `SignDownloadURL(ctx, ref, opts)`：自动按配置返回 EdgeOne Type A/D 短链或 S3 预签名 GET；`PresignOriginGet(ctx, ref, opts)`：供算力节点等内部客户端直拉 COS 源站。
  - `TestConnection(ctx, candidate)` / `Reload(ctx)` / `UsageSummary(ctx)`：供管理后台与健康检查调用。
  - 持有 `atomic.Pointer[runtimeSnapshot]`，每个快照明确区分 **写入目标** 与 **只读历史回退客户端**：
    - `writeEnabled bool`（对应 `settings.enabled`）：控制新写入走 S3 还是本地。
    - `s3 *S3Store` / `signer *EdgeOneSigner`：只要数据库中保存了有效的 COS 凭证与 Bucket，**即使管理员将 `enabled` 设为 `false`，仍保留只读 `s3` / `signer` 实例**，保证关闭开关后历史 S3 对象继续可正常读取而不 404！
    - `local *LocalDiskStore`、`updatedAt time.Time`、`epoch uint64`。
  - **多副本热切换传播**（我的决定）：`PATCH /storage/settings` 成功后通过现有 Redis Pub/Sub 广播 `storage_settings_updated` 事件通知其他实例重载；同时每 30 秒轻量轮询一次 `storage_settings.updated_at` 作为 Redis 缺失/降级部署下的兜底。
  - **凭证清空保护**（我的决定）：当库中仍存在 `storage_backend = 's3'` 的附件 / `s3_stored` bundle / `s3` 归档任务时，禁止通过 UI 清空 AK/SK 或更换 Bucket（除非管理员显式传 `force = true` 并二次确认风险）。
  - **历史旧桶读取策略**：每条记录存 `storage_bucket`。若 `record.storage_bucket != current.bucket`，返回明确的 `503 STORAGE_BUCKET_MISMATCH` 提示（并保留 `storage_bucket` 字段以便后续扩展多桶凭证映射或迁移工具）。
  - **环境变量兜底**：保留可选 `INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT`（默认 `false`，供内网测试/MinIO 使用）。

### 6.2 管理后台 API（`/api/v1/admin/storage/*`）
全部挂载在 `RequireSystemOwner(pool)` 下，写操作与敏感测试全部加 `auth.RequireSessionOnly`：
- `GET /api/v1/admin/storage/settings`：返回当前配置（AK/SK/EdgeOne Key 均脱敏为 `****xxxx` + `*_configured: bool`）、当前生效模式（`local` / `s3`）、`signing_secret_persistent: bool`、各端对象统计（本地附件数/S3 附件数/S3 bundle 数/S3 归档任务数）。
- `PATCH /api/v1/admin/storage/settings`：校验并更新配置（密钥字段留空表示保持原值不变，传 `clear_*` 标记才清空），**启用时强制先执行一次轻量连通性检查**（`HeadBucket` 或对探测 Key 执行小对象 `Put` -> `Head` -> `Delete`），通过后写入 DB 并原子热切换。
- `POST /api/v1/admin/storage/test`：使用表单传入的临时配置（密钥留空则复用已保存值）测试 COS 读写删连通性及 EdgeOne 签名 URL 生成（返回耗时、Bucket 可达性、错误摘要；不落库）。
- `POST /api/v1/admin/storage/migrate-local`（可选触发，也提供 CLI 子命令 `infoflow migrate-storage`）：将 `storage_backend = 'local'` 的附件批量幂等迁移至当前 S3，按新路径规范生成 Key，上传并 `Head` 校验大小一致后再更新 DB 行；默认保留本地源文件（可选清理标记），进度可通过轮询或日志查看。

---

## 7. 三大业务模块接入流程

### 7.1 附件与 Wiki 图片（`attachments`）
- **上传（`POST /api/v1/workspaces/{wsId}/attachments`）**：
  1. 维持现有 RBAC 前置校验、体积限制、`sanitizeFilename`、`detectContentType`（前 512 字节嗅探）。
  2. 由 `ClassifyAttachment(contentType, ext)` 计算 `storage_category`。
  3. 从 `StorageManager` 取快照：
     - S3 启用：生成 `attachments/{category}/{wsId}/{yyyy}/{mm}/{attId}{ext}`，后端流式 `Put` 到 COS（写入 `storage_backend='s3'`, `storage_bucket=bucket`, `storage_category=category`）。
     - S3 未启用：写 `LocalDiskStore`（维持扁平 Key 与 `storage_backend='local'`）。
  4. DB 插入失败时立即异步/同步回滚删除已写对象。
- **签名与下载**：
  - `POST .../attachments/{attachmentId}/sign`：
    - `local`：维持现有 HMAC 签名站内 URL。
    - `s3`：返回短时效 **EdgeOne 鉴权 URL**（若 `cdn_auth_mode = 'presigned_s3'` 则返回 S3 预签名 GET；仅安全可内联图片返回 `inline` 语义，非安全类型走站内 `/download` 强制 `attachment` 或在 URL 上附带 `response-content-disposition`）。
    - **安全细节**：EdgeOne 回源私有 COS 时，对非安全图片（如 `.html`/`.svg`/`.xml`）必须在后端 `Download` 端点中转或通过 COS 对象元数据在上传时就设定 `Content-Disposition: attachment` 与 `Content-Type: application/octet-stream`，确保直接访问 EdgeOne URL 也无法触发内联 XSS！
  - `GET .../attachments/{attachmentId}`（`Download`）：
    - 校验签名或登录态 RBAC。
    - `local`：维持现有流式输出。
    - `s3`：签发短时效 EdgeOne 鉴权 URL 并返回 `302 Found`（`Cache-Control: private, no-store`）。
- **删除**：
  - 附件删除以及 issue/page/project/workspace 级联删除时，统一按每条记录的 `(storage_backend, storage_bucket, storage_key)` 路由删除对应存储中的对象。
- **前端兼容性**：
  - Wiki 图片与附件预览本身走 `/sign` 返回的 URL，返回 EdgeOne `https://...` 后 `<img>` 直接从 EdgeOne 加载。

### 7.2 算力输入包（`compute_bundles` — 工作区级共享）
保持兼容现有 `POST .../compute/nodes/{nodeId}/bundles`（S3 未启用时完全走原有 `TransferRegistry` 流式传节点，且 `node_id` 写入对应节点）。

当 S3 启用时，**新增工作区级共享端点**（并可保留节点级路由作为别名转发，内部统一将 `node_id` 置为 `NULL`）：
1. **列出工作区共享包**：`GET /api/v1/workspaces/{wsId}/compute/bundles`
   - 返回当前工作区内所有 `s3_stored` 且 `upload_status = 'ready'` 的共享输入包（以及可选按 `nodeId` 合并查询该节点的 `node_cached` 包，方便 UI 统一选择）。
   - **配额口径**：`queryWorkspaceUsedBytes`（用于校验 `node_workspace_bindings.storage_quota_gb`）**排除** `storage_mode = 's3_stored'` 的 bundle 和 `artifacts_storage_backend = 's3'` 的任务产物（它们不占算力节点本地磁盘）。
2. **初始化上传**：`POST /api/v1/workspaces/{wsId}/compute/bundles/init`（工作区非 guest 且具备算力提交权限的用户均可调用，**无需绑定或等待任何节点在线**）
   - 请求：`{ filename, size_bytes, sha256, content_type }`。
   - 校验：工作区写权限、`sanitizeBundleFilename`（仅 `.zip/.tar.gz/.tgz/.tar`）、`size_bytes <= maxBundleBytes`、有效 64 位 hex `sha256`。
   - 写入 `compute_bundles` 行（`node_id=NULL`, `storage_backend='s3'`, `storage_mode='s3_stored'`, `upload_status='pending'`, `storage_key=compute/bundles/{wsId}/{yyyy}/{mm}/{bundleId}{ext}`, `expires_at=now+retention_days`）。
   - 返回：
     - 若 `size_bytes <= 64 MiB`：`mode: "single"`, `upload_url`（预签名 PUT，锁定 `Content-Length` 与 `Content-Type: application/octet-stream`）, `expires_at`。
     - 若 `size_bytes > 64 MiB`：`mode: "multipart"`, `upload_id`, `part_size`（如 16 MiB）, `parts: [{ part_number, upload_url }]`（前端按分片并发直传，收集 ETag）。
3. **浏览器直传 COS 源站**：使用 `fetch`/`XMLHttpRequest` 带进度条直传。
4. **完成校验**：`POST /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}/complete`
   - 请求：`{ parts?: [{ part_number, etag }] }`。
   - 服务端执行 `CompleteMultipartUpload`（若 multipart）-> `HeadObject` 核对真实 `ContentLength == size_bytes` 且 `<= maxBundleBytes`。
   - 不匹配或超限：立即 `DeleteObject` 并将 `upload_status='failed'`，返回 400/413。
   - 通过：更新 `upload_status='ready'`，返回 `BundleDTO`。
   - **SHA-256 校验时机**（我的决定）：因 COS 分片 ETag 非全文 SHA-256 且关闭了自动 CRC 头，完整 SHA-256 校验在 Rust `compute-agent` 下载入缓存前执行；若不匹配则拒绝解压并回报任务失败。
5. **放弃/删除**：`DELETE /api/v1/workspaces/{wsId}/compute/bundles/{bundleId}`（取消未完成 multipart 并删 COS 对象）。
6. **任务校验与节点拉取**：
   - `validateBundleForJob`：接受（`storage_mode = 'node_cached' AND node_id = $nodeID`）或（`workspace_id = $wsID AND storage_mode = 's3_stored' AND upload_status = 'ready'`）。
   - **老版本 Agent 兼容**（我的决定）：在 `compute.capabilities` 新增 `s3_transfer: bool`。若任务引用 `s3_stored` bundle 而目标节点未声明 `s3_transfer: true`，调度时直接将该任务失败并提示 `"compute-agent version does not support S3 bundles; please upgrade"`，避免老节点误报 `"cached bundle file not found"`。
   - **节点调度（`scheduler.go`）**：若任务关联的 `bundle` 是 `s3_stored`，派发 `job_dispatch` 时后端签发短时效 `S3Store.PresignGet` 下载 URL（`bundle_download_url`）下发给节点。
   - **Rust `compute-agent`**：收到 `bundle_download_url` 后，先检查本地缓存目录中是否已存在同 `bundle_id` 且 SHA-256 匹配的压缩包；命中则直接解压使用；未命中则流式下载到临时文件、校验 SHA-256 与大小上限、原子 rename 入本地缓存再解压。下载或校验失败时回报任务失败（不静默跳过）。
   - **注意**：`bundle_download_url` 仅通过已鉴权的 WSS RPC 下发，禁止写入任务日志或数据库。

### 7.3 算力输出产物（`outputs`）自动全量归档
- **任务结束触发**：
  - 在 `compute-agent` 执行完任务（`succeeded` / `failed` / `timeout`，只要 `outputs/` 非空）且在向服务端发送最终 `job_finished` 之前/之后协同执行：
  - 为避免阻塞任务槽位太久或丢失状态，设计**明确两阶段**：
    1. Agent 扫描 `outputs/`（校验符号链接、禁特殊文件、禁目录穿越），统计 `total_bytes` 与文件列表（`[{rel_path, size_bytes, mime_type, sha256}]`）。
    2. Agent 上报 `job_finished` 时附带 `artifacts_summary` 和 `artifacts_manifest`（若文件数超过 `output_max_archive_files` 则仅上报计数与 `truncated: true`，避免撑爆 WS 帧）；后端先将任务标为终态并记录 `node_name_snapshot`，若当前启用 S3 且 `output_archive_enabled = true`：
       - 若节点未声明 `s3_transfer: true` 能力（老版本 Agent）：跳过归档，保持 `artifacts_archive_status = 'none'`（产物留在节点本地，可继续 RPC 预览/下载）。
       - 若 `total_bytes == 0`：`artifacts_archive_status = 'none'`。
       - 若 `total_bytes > output_max_archive_mb * 1024^2` 或文件数 `> output_max_archive_files`：`artifacts_archive_status = 'skipped_limit'`，写入 `artifacts_archive_error` 提示超限，产物仍保留在节点本地（继续支持原有 RPC 预览/下载）。
       - 若符合上限：后端将 `artifacts_archive_status = 'pending'`，并通过 WSS RPC 向 agent 下发 **`archive_artifacts`** 指令，携带每个文件的 `{rel_path, upload_url, content_type, content_disposition}`（大文件同样支持 multipart URLs 或逐文件分批下发，每批最多 64 个文件）。
    3. Rust `compute-agent` 按预签名 PUT 逐个流式上传文件（并发度 2–4，带指数退避重试 3 次，强制禁用 HTTP 重定向，校验文件大小未在上传途中突变），上传过程中上报进度（`artifacts_archive_progress`），完成后发送 `archive_artifacts_ack`。
    4. 后端收到 `archive_artifacts_ack` 后对关键计数/总字节做 `HeadObject` 抽查或全量校验（文件数量 ≤ 200 时全量 `HeadObject` 核对；超过则核对总和并抽样），全部一致后更新：
       - `artifacts_storage_backend = 's3'`
       - `artifacts_storage_bucket = bucket`
       - `artifacts_storage_prefix = compute/outputs/{wsId}/{yyyy}/{mm}/{jobId}/`
       - `artifacts_manifest = [...]`
       - `artifacts_archive_status = 'archived'`
       - `artifacts_archived_at = NOW()`
       - `artifacts_expires_at = NOW() + retention_days`（若 `retention_days > 0`）
    5. 失败时记录 `artifacts_archive_status = 'failed'` 和错误摘要，支持在前端点“重试归档”（若节点仍在线且本地未清理）。
- **单文件上限 / 安全性**：
  - 上传 `outputs/` 时后端对每个文件签发 `Content-Disposition: attachment`（仅安全图片 `png/jpg/jpeg/webp` 可设为 `inline`）以及正确的 `Content-Type`（活性标签如 `.html`/`.svg`/`.xml` 一律设为 `application/octet-stream`）。
- **网页端列出 / 预览 / 下载**：
  - `GET .../jobs/{jobId}/artifacts`：若 `artifacts_storage_backend = 's3'`，直接从 DB 的 `artifacts_manifest` 过滤目录层级返回（**零 RPC、节点离线也能秒开**）。
  - `GET .../jobs/{jobId}/artifacts/preview`：若为 `s3`，对安全图片返回 EdgeOne 鉴权 URL（`302` 或 JSON URL）；文本类（≤ 2 MiB）经后端从 COS `Open` 并保留现有 `sandbox; default-src 'none'` 响应头返回。
  - `GET .../jobs/{jobId}/artifacts/download`：若为 `s3`，`302` 重定向至 EdgeOne 鉴权短链（带 `attachment`）。
  - `GET .../jobs/{jobId}/artifacts/archive`（整包 ZIP 下载）：若为 `s3` 且节点已离线/已清理，后端按 `artifacts_manifest` 流式从 COS 拉取并实时打包 `zip` 输出（带总体积与并发限制防 OOM）。
  - 任务删除或过期清理：若 `artifacts_storage_backend = 's3'`，调用 `DeletePrefix` 批量删除 `artifacts_storage_prefix` 下所有对象，然后置 `artifacts_purged = TRUE`。

### 7.4 后台定时清扫与级联删除
**定时清扫任务（扩展 `scheduler.go`，每小时执行一次，仅在活跃实例执行）**：
1. 清理 `compute_bundles` 中 `upload_status = 'pending'` 且超过 `upload_url_ttl_sec + 30 分钟` 的记录，中止对应 multipart / 删除残留对象。
2. 清理 `compute_jobs` 中 `artifacts_archive_status IN ('pending', 'uploading')` 且超过 **2 小时**无进度更新的记录，标记为 `failed`（`"artifact archive timed out"`），避免前端永远卡在归档中。
3. 当 `retention_days > 0` 时，清理过期的 `s3_stored` bundle（先删对象，成功再标 `purged`）以及过期的 `s3` 归档任务产物（`DeletePrefix` 后标 `artifacts_purged = TRUE`）。

**删除算力节点与删除工作区**：
- **删除算力节点（`DeleteNode`）**：`compute_jobs.node_id` 与 `compute_bundles.node_id` 均为 `ON DELETE SET NULL`，**保留已归档任务与工作区共享 `s3_stored` bundle**；创建任务时同步写入 `compute_jobs.node_name_snapshot`，删节点后前端仍可正常显示来源节点名、查看日志与下载 COS 产物（仅对 `node_id IS NULL` 的历史任务隐藏“重试归档/节点操作”按钮，ACL 改按 `workspace_id` + 任务提交者/工作区管理员校验）。
- **删除工作区（`workspace.Delete`）**：删除事务提交前收集该工作区全部 S3 附件 Key、S3 bundle Key 与已归档任务前缀（以及按精确前缀 `attachments/{category}/{wsId}/`、`compute/bundles/{wsId}/`、`compute/outputs/{wsId}/` 兜底，不依赖通配符），事务提交后发起可重试异步清理（`Delete` / `DeletePrefix`），杜绝孤儿私有文件。

### 7.5 预签名 URL 安全校验（已与用户确认）
- 上传 URL 默认 TTL 15 分钟，下载/EdgeOne URL 默认 TTL 10 分钟。
- 每个 URL 仅绑定单个 UUID 生成的精确对象 Key 与单一 HTTP 方法。
- `complete` 回调必须通过 `HeadObject` 核对真实体积，超限或不一致立即 `DeleteObject`。
- 建议用户在腾讯云 COS 控制台额外配置：① 仅放行前端域名的 CORS（`PUT`/`GET`/`HEAD`，ExposeHeader `ETag`）；② **未完成分片 1 天自动清理**生命周期规则。

---

## 8. 备份兼容与存量迁移

- **系统备份（[backup.go](file:///d:/D-Project/InfoFlow/backend/internal/backup/backup.go)）**：
  - `BackupIncludeUploads = true` 时保持只打包本地 `UploadDir` 中的文件，避免误把海量 COS 对象拉进备份包。
  - 在备份 manifest JSON 和备份日志/UI 提示中新增说明：当前存在 `N` 个对象托管于外部 S3/COS，备份归档仅包含数据库与本地磁盘附件（COS 数据建议通过腾讯云版本控制/跨区域复制保障）。
  - `storage_settings` 属于 `ApplicationTables`，不包含在 `BusinessTables` 业务恢复中，避免恢复旧快照导致当前存储凭证回退。
- **存量迁移**：
  - 提供幂等迁移器（CLI `infoflow migrate-storage` + 后台手动触发接口），仅搬迁 `attachments` 中 `storage_backend = 'local'` 的行：上传至 `attachments/{category}/...` -> `HeadObject` 核对大小 -> 更新 DB。失败可随时重跑。
  - 既有节点本地 `node_cached` 的 `compute_bundles` 不做强制搬迁（保持按原方式运行，过期自然淘汰）。

---

## 9. 前端改动（`frontend/`）

1. **系统管理员「存储配置」页（[WorkspaceSettingsPage.tsx](file:///d:/D-Project/InfoFlow/frontend/src/features/settings/WorkspaceSettingsPage.tsx)）**：
   - 新增侧边栏分组/标签（仅 `user.is_system_admin === true` 可见，且提示“全局实例级配置”）：
     - 开关：启用 S3/COS 存储（关闭则回退本地/节点缓存）
     - 服务商（腾讯云 COS / 通用 S3）、Endpoint、Region、Bucket、可选 `key_prefix`、`force_path_style`
     - AccessKeyId / SecretAccessKey（脱敏显示，留空保持不变，支持清除）
     - EdgeOne CDN 域名、鉴权模式（`edgeone_type_a` / `edgeone_type_d` / `presigned_s3`）、鉴权密钥（脱敏）、签名参数名、时间戳参数名、下载 URL 有效期、上传 URL 有效期
     - 算力归档策略：自动归档开关、单任务归档上限（MB）、单任务文件数上限（默认 1000）、保留天数（0=永久）
     - 状态卡片：本地/S3 附件数、S3 Bundle 数、S3 归档任务数、`INFOFLOW_SIGNING_SECRET` 是否持久化告警
     - 操作按钮：**测试连接**、**保存并热切换**、**迁移本地附件到 COS**（含进度与失败汇总）
     - 折叠帮助：COS CORS 配置示例与“未完成分片 1 天清理”提示
   - 保持极简 UI 风格，同步补齐 `en/settings.json` 与 `zh-CN/settings.json`。
2. **算力 Bundle 上传（`frontend/src/features/compute/`）**：
   - 检测服务端是否启用 S3（由 `POST .../bundles/init` 返回或节点/配置 capability 接口返回）。
   - S3 启用时走 `init -> 分片/单文件直传 COS（带进度条与取消） -> complete`；未启用时回退原有表单直传后端。
   - Bundle 列表展示存储来源标识（`COS` / `节点缓存` / `上传中`）与过期时间。
3. **算力任务产物列表（`frontend/src/features/compute/`）**：
   - 展示归档状态（`已归档至 COS` / `归档中` / `超限已跳过` / `归档失败` + 重试按钮）。
   - 已归档任务在节点离线时不再禁用产物浏览/预览/下载。

---

## 10. 测试与验证策略

- **后端单测**：
  - `storage/keys_test.go`：分类规则（含 SVG/HTML 强制进 `other`）、前缀规范化、路径穿越拦截。
  - `storage/edgeone_test.go`：Type A / Type D 签名向量测试、中文/空格路径段编码测试。
  - `storage/settings_test.go`：加密/解密、脱敏、留空保持、SSRF 拦截（私网/环回/metadata）。
  - `storage/manager_test.go`：原子热切换并发安全、旧桶不匹配显式报错。
  - `attachment/`：模拟 `S3Store` 验证上传/302 下载/签名/级联删除/local 回退。
  - `compute/`：`bundles/init` + `complete` 校验（超限删除、pending 过期清理）、`archive_artifacts` 状态机（超限跳过、成功写入 manifest、失败重试）、清扫任务。
- **Rust Agent 测试**：
  - `compute-agent`：mock HTTP server 测试预签名 bundle 下载+SHA-256 校验+本地缓存命中；测试 `outputs/` 扫描+预签名 PUT 上传+重试+禁重定向+符号链接拒绝。
- **前端测试**：
  - `typecheck` + `vitest` + `build`：存储设置表单脱敏留空语义、i18n 对称性、bundle 分片直传状态流。
- **多端兼容与级联测试**：
  - `storage/manager_test.go`：验证 `enabled=false` 时历史 S3 对象仍可读、新写入回退 local、多实例 `updated_at` 热重载、存在 S3 对象时拦截清空凭证。
  - `compute/`：验证 `s3_stored` bundle 跨节点复用且不计入单节点 `storage_quota_gb`；验证无 `s3_transfer` 能力的老节点跳过归档/拒绝派发 S3 bundle；验证 `pending`/`uploading` 超时清扫；验证 `DeleteNode` 保留已归档任务与 `node_name_snapshot`；验证 `workspace.Delete` 清理工作区 S3 对象与前缀。
- **静态守卫与迁移测试**：
  - `deploy_config_suite.py`、Go migration up/down 往返测试、`db.ApplicationTables` 一致性测试。

---

## 11. 留给实现阶段（Builder）细化的部分
- `aws-sdk-go-v2` 具体子模块版本锁定（通过 `go get` 引入最新稳定版并提交 `go.sum`）。
- 算力产物 `archive_artifacts` RPC 的分批大小与并发参数微调（默认每批 ≤ 64 个文件、Agent 上传并发 3、单文件重试 3 次）。
- 前端分片上传的并发数（默认 3）与断点重试细节。
- 管理后台「存储配置」区块的具体表单栅格排版（遵循现有 `SettingsComponents.tsx` 风格）。
- `infoflow migrate-storage` CLI 子命令的参数旗标命名（如 `--dry-run`、`--delete-local`、`--concurrency`）。
