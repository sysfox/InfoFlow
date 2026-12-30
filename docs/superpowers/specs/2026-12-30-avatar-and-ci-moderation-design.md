# 用户头像接入 S3/COS 与腾讯云数据万象（CI）内容安全检测设计文档

- **日期**：2026-12-30
- **状态**：待用户确认（已通过 builder-check 复核）
- **关联设计**：[2026-12-30-s3-cos-storage-design.md](./2026-12-30-s3-cos-storage-design.md)

## 1. 背景与目标

InfoFlow 已完成腾讯云 COS（私有读写）+ EdgeOne（免费版）对象存储接入，覆盖附件/Wiki 图片（`attachments/`）、算力输入包（`compute/bundles/`）和算力输出归档（`compute/outputs/`）。

当前仍缺两块关键能力：
1. **用户图片头像**：目前 `users` 表仅有 `avatar_color` 纯色首字母头像，没有头像图片上传、存储与展示链路。
2. **图片内容安全检测**：用户可上传任意图片作为头像或 Issue/Wiki 附件，缺乏违规内容拦截机制。

### 目标
- 新增完整的用户图片头像能力（上传、替换、删除、跨模块展示、失败回退首字母），复用 `storage.Service`（支持本地存储与 COS/EdgeOne 热切换）。
- 集成**腾讯云 COS 数据万象（CI）图片单次审核**（`sensitive-content-recognition`），覆盖**用户头像**与**附件/Wiki 图片（`category == "images"`）**。
- 在管理后台 `StorageSection` 中提供内容安全热切换配置与连通性测试。
- 注册 `"avatars"` `UsageProvider`，使凭据清空/换桶保护（409 `STORAGE_S3_OBJECTS_EXIST`）覆盖 S3 头像。

### 非目标（Non-Goals）
- 不接入文本内容安全（TMS）、视频/音频审核、文档内容审核。
- 不对历史本地→COS 迁移（`migrate-storage`）或算力输入/输出包执行图片审核。
- 不使用独立 IMS API（因此本地存储模式自动跳过内容审核）。
- 不引入异步审核队列或人工复核后台（同步审核，违规直接删除不落库）。
- 不改变既有 `attachments/`、`compute/` 对象键布局，不引入 `business/` 中间层。

### 反目标（Anti-Goals）
- 不允许未通过审核的图片对外可见或残留于 COS 桶内。
- 不允许因新增头像功能引入前端额外请求瀑布流（不在每行成员/Issue 上单独请求签名接口）。
- 不允许将 SVG、HTML、XML 或伪造 MIME 的文件当作头像上传。
- 不允许在日志中打印 COS AK/SK、预签名 URL 或原始授权头。
- 不允许引入 `github.com/tencentyun/cos-go-sdk-v5` 与现有 `aws-sdk-go-v2` 并存造成双 SDK 与 SSRF transport 重复适配。

## 2. 约束

- 遵循 `d:\D-Project\InfoFlow\AGENTS.md`：MIT 纯净、极简 UI、中英文 i18n key 对称、严格 CSRF/Origin/SSRF 防护、Redis 缺失降级兼容。
- 复用现有腾讯云 COS 存储桶（私有读写）及加密保存的 AK/SK；生产环境 `INFOFLOW_S3_ALLOW_PRIVATE_ENDPOINT` 保持 `false`。
- EdgeOne 免费版继续仅用于 `attachments/` 和 `avatars/` 等小图片签名分发，不用于大文件或算力包。
- 腾讯云数据万象 CI 图片审核官方文档约束：
  - 请求：`GET /<ObjectKey>?ci-process=sensitive-content-recognition&large-image-detect=1[&biz-type=<bizType>]`
  - 响应 XML `<RecognitionResult>`：`Result = 0`（正常）、`Result = 1`（违规敏感）、`Result = 2`（疑似敏感，建议人工复核）。
  - 最小图片分辨率 `20×20`（测试探针须大于等于该尺寸，如 `32×32` PNG）。
  - 需在腾讯云控制台为对应存储桶开启数据万象图片审核能力。

## 3. 实现方案对比（Approaches）

| 方案 | 描述 | 权衡 | 结论 |
| :--- | :--- | :--- | :--- |
| **方案 1（已选）** | **原生轻量 COS V5 签名 REST 客户端**（`backend/internal/storage/ci_moderation.go`） | 仅用 Go 标准库（HMAC-SHA1 + `encoding/xml`）调用 `sensitive-content-recognition`，零新增依赖，直接复用 `storage.Service` 现有 SSRF IP-pinning HTTPClient 与热切换凭据 | **用户已选 A（推荐）** |
| **方案 2** | 引入 `github.com/tencentyun/cos-go-sdk-v5` | 封装现成 XML 结构，但与现有 `aws-sdk-go-v2` 并存两套 SDK，且需额外改造 transport 兼容 SSRF 防护，对单个 GET 审核接口偏重 | 不采用 |

## 4. 详细设计

### 4.1 数据库迁移（`0016_avatar_and_moderation.{up,down}.sql`）

1. **`storage_settings` 新增字段**：
   - `moderation_enabled BOOLEAN NOT NULL DEFAULT FALSE`
   - `moderation_biz_type TEXT NOT NULL DEFAULT ''`（可选，控制台自定义策略标识；仅允许 `[a-zA-Z0-9_-]{0,64}`）
   - `moderation_block_suspect BOOLEAN NOT NULL DEFAULT TRUE`（`Result=2` 疑似时是否拦截）
   - `moderation_fail_open BOOLEAN NOT NULL DEFAULT FALSE`（默认 fail-closed：CI 超时/报错/未开通时拒绝上传）
   - `moderation_timeout_sec INT NOT NULL DEFAULT 5 CHECK (moderation_timeout_sec >= 1 AND moderation_timeout_sec <= 30)`
2. **`users` 新增字段**：
   - `avatar_storage_backend TEXT NOT NULL DEFAULT '' CHECK (avatar_storage_backend IN ('', 'local', 's3'))`
   - `avatar_storage_bucket TEXT NOT NULL DEFAULT ''`
   - `avatar_storage_key TEXT NOT NULL DEFAULT ''`
   - `avatar_content_type TEXT NOT NULL DEFAULT ''`
   - `avatar_updated_at TIMESTAMPTZ`

> 沿用既有 `storage_settings` 单行热切换机制（AES-256-GCM + Redis pub/sub + 30s DB 轮询），不新建表；无需修改 `db/tables.go` 表列表。

### 4.2 对象键规范与安全（`backend/internal/storage`）

- 新增顶层域常量 `DomainAvatars = "avatars"`。
- 对象键格式：`[{key_prefix}/]avatars/{user_id}/{avatar_id}{ext}`
  - 每次上传生成新的 `avatar_id`（UUID），天然规避 EdgeOne CDN 缓存旧头像。
  - 与 `attachments/`、`compute/`、`backups/`、`releases/`、`reports/` 并列，无 `business/` 层。
  - 头像归属全局 `users`，不受工作区删除（`workspace.Delete`）清理影响。
- 新增 `storage.Service` 扩展与方法：
  - `ModerationEnabled() bool`（仅当 `writeEnabled && stored.ModerationEnabled && stored.Provider == ProviderCOS` 时返回 `true`）
  - `ModerateImage(ctx context.Context, ref ObjectRef) (ModerationResult, error)`
  - `TestModeration(ctx context.Context, candidate *SettingsInput) (*ModerationTestResult, error)`
  - `RegisterUsageProvider`：由 `authmod` 注册 `"avatars"`（统计 `users.avatar_storage_backend = 's3'` 且匹配当前桶的数量）。
- 头像签名工具（与 `SignAttachment`/`VerifyAttachment` 对称）：
  - `SignAvatar(secret, userID, avatarKey string, exp int64) string`（把 `avatarKey` 纳入 HMAC 输入，确保替换/删除头像后旧签名URL立刻失效）
  - `VerifyAvatar(secret, userID, avatarKey string, exp int64, sig string) bool`
  - `LocalAvatarURLTTL = 24 * time.Hour`（本地签名头像默认 24h 有效，防止静置标签页失效回退首字母；因更换或删除头像会立即变更/清空 DB `avatar_storage_key`，旧签名依然即时失效）
  - `ResolveAvatarURL(ctx context.Context, svc Service, signingSecret string, userID uuid.UUID, backend, bucket, key, contentType string) string`
    - `backend == ""` 或 `key == ""` → 返回 `""`
    - `backend == "s3"` → 调用 `svc.SignDownloadURL`（EdgeOne 签名 URL 或 presigned COS GET 回退，默认 `inline`、`Content-Type` 安全白名单；TTL 沿用 `cdn_url_ttl_sec`）；若签名失败或桶不匹配，记录告警日志并返回 `""`（前端平滑回退首字母头像，不因单用户头像故障导致整个列表 API 500）
    - `backend == "local"` → 返回 `/api/v1/users/{userId}/avatar?exp=<unix>&sig=<hmac>`（有效期 24h，由 `GET /api/v1/users/{userId}/avatar` 校验签名后输出本地文件；若启用了跨源部署，前端用 API Base URL 拼接相对路径）

### 4.3 腾讯云 COS CI 图片审核（`backend/internal/storage/ci_moderation.go`）

1. **COS Host 解析**：
   - 当 `provider == "cos"` 且 `endpoint` 为标准区域域名（如 `https://cos.ap-nanjing.myqcloud.com`）时，构建 `https://<bucket>.cos.<region>.myqcloud.com/<key>`。
   - 当 `endpoint` 已包含 `<bucket>.` 前缀（或自定义 HTTPS 域名）时直接使用，避免重复拼接 `<bucket>.`。
   - 请求仍通过现有 SSRF IP-pinning `HTTPClient` 发起（禁用重定向、受 `AllowPrivateEndpoint` 控制）。
2. **COS XML V5 签名（`q-sign-algorithm=sha1`）**：
   - `q-sign-time` / `q-key-time`：`"<now-60>;<now+300>"`
   - `q-header-list`：`host`
   - `q-url-param-list`：参与签名的参数名小写、字典序排序并用 `;` 连接（例如 `biz-type;ci-process;large-image-detect` 或 `ci-process;large-image-detect`）
   - `ParameterString`：参数名/值均按 RFC 3986（与 `url.QueryEscape` 差异为空间编码 `%20`）规范化。
   - `HttpString = "get\n" + uriPathname + "\n" + paramString + "\n" + "host=" + urlEncode(host) + "\n"`
   - `StringToSign = "sha1\n" + qSignTime + "\n" + sha1Hex(HttpString) + "\n"`
   - `SignKey = hmacSHA1Hex(secretKey, qKeyTime)`
   - `Signature = hmacSHA1Hex(SignKey, StringToSign)`
3. **响应解析与判定**：
   - 限制响应体读取上限 `1 MiB`。
   - 解析 XML `<RecognitionResult>`：`JobId`、`Result`、`Label`、`SubLabel`、`Score`。
   - 非 200 响应解析 `<Error><Code/><Message/></Error>`，返回脱敏错误信息。
   - 判定逻辑：
     - `Result == 0` → `allowed = true`
     - `Result == 1` → `allowed = false`（HTTP `422 CONTENT_MODERATION_REJECTED`）
     - `Result == 2` → 若 `moderation_block_suspect == true` 则拒绝（HTTP `422 CONTENT_MODERATION_REJECTED`）；否则放行并记录 `slog.Warn`
     - 网络/超时/5xx/CI 错误 → 若 `moderation_fail_open == true` 则放行并记录 `slog.Warn`；否则返回 HTTP `503 MODERATION_UNAVAILABLE`
4. **注意**：`PUT` 写入私有 COS 后立即调用 `ModerateImage`；若被拒绝或 fail-closed 报错，**必须立即同步调用 `DeleteObject` 清理该刚上传的对象**（若删除失败记录 `slog.Error` 告警）。
   - 因桶为私有读且 URL 尚未返回给客户端，审核窗口期内不存在外网泄露风险。
5. **探针测试（`TestModeration`）**：
   - 要求已配置有效的 COS 凭据与桶（否则返回 `ok: false`）。
   - 构造一张内存中生成的合法 `32×32` 纯色 PNG，上传到临时键 `[{key_prefix}/]__infoflow_probe__/moderation-<uuid>.png`（确保符合 CI ≥20×20 要求），执行 `ModerateImage`，在 `defer` 中删除临时键，返回 `{ok, result, label, score, latency_ms, error}`。

> **我的工程决定**：`ModerationSettings` 允许在 `storage_settings` 中配置 `moderation_biz_type`，但若为空则不传 `biz-type` 参数（使用数据万象默认策略）。`moderation_enabled` 开启但 `provider != 'cos'` 时，在保存校验阶段直接返回 `400 STORAGE_INVALID_SETTINGS`，避免静默失效。

### 4.4 附件上传接入（`backend/internal/modules/attachment/handler.go`）

- 在 S3 写入路径（`h.svc.IsWriteS3()`）且 **`category == storage.CategoryImages || storage.IsSafeInlineImage(sniffedMIME)`** 时（直接检查 `http.DetectContentType(sniff)` 嗅探结果，防止客户端伪造 `Content-Type: text/plain` 绕过审核）：
  - `PutObject` 成功后检查 `h.svc.ModerationEnabled()`。
  - 若开启，调用 `h.svc.ModerateImage(r.Context(), storedRef)`。
  - 未通过或 fail-closed 报错时，立即 `h.svc.DeleteObject(r.Context(), storedRef)` 并返回对应错误（`422 CONTENT_MODERATION_REJECTED` 或 `503 MODERATION_UNAVAILABLE`），不插入 `attachments` 行。
- 非图片类附件（魔数与分类均非图片）及本地存储模式不触发图片审核。

### 4.5 用户头像接口（`backend/internal/modules/auth` & `router`）

- 新增路由：
  - `POST /api/v1/auth/me/avatar`（**`auth.RequireSessionOnly`**，与 `router.go` 中 `PATCH /api/v1/auth/me` 一致，拒绝 PAT 防止令牌改动头像或触发付费 CI 审核）：
    - multipart 字段 `file`，最大 **2 MiB**（`http.MaxBytesReader` 提前限制）。
    - 读取前 512 字节进行 magic bytes 嗅探（`http.DetectContentType`），**仅允许** `image/png`、`image/jpeg`、`image/gif`、`image/webp`，严格拒绝 SVG/HTML/XML 及声明与魔数不匹配的图片。
    - 扩展名依据嗅探到的 MIME 类型规范化（`.png`/`.jpg`/`.gif`/`.webp`），不信任用户上传文件名后缀。
    - 通过 `storage.Service` 上传新对象（`[{key_prefix}/]avatars/{user_id}/{avatar_id}{ext}`；`Content-Disposition: inline; filename=avatar.<ext>`）；若 `h.svc == nil` 返回 `503 STORAGE_NOT_CONFIGURED`（不回退到不支持嵌套路径 `/` 的旧 `LocalDiskStore`）；若 S3 且 `ModerationEnabled()`，同步执行 CI 审核，拦截/失败则立即删除新对象并返回 422/503，不修改用户表。
    - 审核通过（或未启用）后更新 `users` 表 `avatar_storage_backend/bucket/key/content_type/avatar_updated_at`，返回最新 `User` DTO（含新 `avatar_url`）。
    - DB 更新失败时回滚删除新对象；DB 更新成功后异步删除旧头像对象（忽略 `NotFound`，失败记告警日志）。
  - `DELETE /api/v1/auth/me/avatar`（**`auth.RequireSessionOnly`**）：
    - 清空 `users` 表头像存储字段并返回最新 `User` DTO（`avatar_url: ""`）。
    - 异步删除旧头像对象。
  - `GET /api/v1/users/{userId}/avatar`（公开只读，**强制校验 `?exp=<unix>&sig=<hmac>` 签名**，不依赖 Cookie）：
    - 查询该用户当前 `avatar_storage_*` 字段。
    - 校验 `exp` 未过期且 `VerifyAvatar(signingSecret, userID, key, exp, sig)` 通过，否则返回 `403`。
    - `local` 模式：校验路径安全后经 `storage.Service.OpenObject` 输出文件，`Cache-Control: private, max-age=300`、`X-Content-Type-Options: nosniff`、`Content-Type` 为库内受信任 MIME。
    - `s3` 模式：`302` 重定向至 `SignDownloadURL`。
- `auth.Handler` 新增 `.WithStorageService(svc)` / `.WithSigningSecret(secret)`（不引入旧 `LocalDiskStore`，因 `LocalDiskStore.safePath` 拒绝 `/`），注册 `"avatars"` `UsageProvider`。
- `User` struct 新增 `AvatarURL string`（`json:"avatar_url"`，空串或 `omitempty` 视前端约定：保持输出 `avatar_url` 为 `string`，无头像时 `""`）。

### 4.6 跨模块用户 DTO 同步返回 `avatar_url`

以下模块均在查询用户时顺带 `SELECT` `avatar_storage_backend, avatar_storage_bucket, avatar_storage_key, avatar_content_type`，并通过 `storage.ResolveAvatarURL` 填充 `avatar_url`：
- `backend/internal/modules/auth` (`User`)
- `backend/internal/modules/workspace` (成员列表 / 邀请等返回 `avatar_color` 处)
- `backend/internal/modules/project` (项目成员 DTO)
- `backend/internal/modules/issue` (`UserSummary` — assignee/reporter/comment author/activity actor)
- `backend/internal/modules/module` (`LeadSummary`)
- `backend/internal/modules/page` (`Page` author)
- `backend/internal/modules/compute` (`ComputeNodeMemberDTO`)

> **我的工程决定**：`workspace`、`project`、`issue`、`page`、`compute` 已注入 `storage.Service`，仅需补充传入 `signingSecret`（或统一通过 `router.go` 链式 `.WithSigningSecret(cfg.SigningSecret)`）；`module` 需补充 `.WithStorageService(deps.Storage).WithSigningSecret(cfg.SigningSecret)`。同时 `storage.ResolveAvatarURL` 对单个 S3 对象进行本地纯内存 HMAC 签名（EdgeOne Type A/D），微秒级零网络开销；若未配 EdgeOne 走 COS presigned GET 同样为纯本地 SigV4 计算，无网络 I/O。

### 4.7 管理后台接口（`backend/internal/modules/admin/storage.go`）

- 现有 `GET/PATCH /api/v1/admin/storage/settings` 自动携带 5 个 `moderation_*` 字段（继续保持 `is_system_admin` + `RequireSessionOnly`）。
- 新增 `POST /api/v1/admin/storage/test-moderation`（`is_system_admin` + `RequireSessionOnly`）：
  - 支持传入未保存的候选参数（如新 `biz_type`），调用 `TestModeration`，返回 `{ok, result, label, score, latency_ms, error}`。
- `usage` 返回对象中自动新增 `"avatars"` 计数。

### 4.8 前端改造

1. **API Base URL 拼接**：
   - 新增小工具（或复用 `api/client.ts` 现有 URL helper `resolveApiUrl`）：若 `avatar_url` 以 `/` 开头（本地模式相对路径），拼接 `VITE_API_BASE_URL`；若为 `http(s)://`（EdgeOne/COS 绝对 URL），直接使用。
2. **`Avatar` 组件（[Avatar.tsx](file:///d:/D-Project/InfoFlow/frontend/src/components/ui/Avatar.tsx)）**：
   - 新增可选属性 `src?: string | null`。
   - 当 `src` 非空且未加载失败时渲染 `<img src={resolvedSrc} alt={name || ...} className="h-full w-full object-cover" onError={() => setFailedSrc(src)} />`。
   - 使用 `failedSrc === src` 状态（替换 URL 后自动重试，不永久锁死在 fallback）。
   - 无 `src` 或加载失败时平滑回退到现有 `avatar_color` + 首字母。
3. **个人资料设置（[ProfileSection.tsx](file:///d:/D-Project/InfoFlow/frontend/src/features/settings/workspace/ProfileSection.tsx)）**：
   - 在现有头像预览旁增加简洁的「上传头像」/「移除头像」操作（隐藏 `<input type="file" accept="image/png,image/jpeg,image/webp,image/gif" />`）。
   - 上传前前端校验 ≤2 MB 和 MIME 类型，错误提示（包括 `CONTENT_MODERATION_REJECTED`、`MODERATION_UNAVAILABLE`）走 `i18n` 明确文案。
   - 成功后更新 `authQueryKeys.me` 并 invalidate `workspace-members` / `project-members` / `issues` 等查询缓存。
4. **跨页面透传 `src={...avatar_url}`**：
   - `AppShell.tsx`、`TableView.tsx`、`ListView.tsx`、`KanbanView.tsx`、`IssueDetailDrawer.tsx`、`ModulesPage.tsx`、`PagesPage.tsx`、`MembersSection.tsx`、`ProjectMembersSection.tsx`、`ComputeNodeSettingsDrawer.tsx`、`issueMeta.tsx`。
5. **存储管理面板（`StorageSection.tsx`）**：
   - 新增「内容安全检测（腾讯云数据万象 CI）」子区块：
     - `moderation_enabled` 开关（非 COS 或未启用 S3 时禁用或提示）
     - `moderation_biz_type`（可选输入）
     - `moderation_block_suspect` 开关（拦截疑似内容）
     - `moderation_fail_open` 开关（审核异常时放行）
     - `moderation_timeout_sec`（1–30s）
     - 「测试内容审核」按钮调用 `/api/v1/admin/storage/test-moderation` 并展示结果/延迟/错误。
   - `KNOWN_USAGE_KEYS` 增加 `"avatars"`。
6. **i18n 对称更新**：
   - 同步更新 `frontend/src/i18n/locales/{en,zh-CN}/{settings,common}.json`。

## 5. 测试策略

- **Backend 单元测试**：
  - `storage`: `BuildKey`（`DomainAvatars`）、`SignAvatar`/`VerifyAvatar`、`ResolveAvatarURL`（s3/local/mismatch/empty）、COS V5 签名计算向量验证、CI XML 解析（`Result=0/1/2`、`<Error>` 响应、1 MiB 截断）、fail-closed/fail-open、疑似拦截开关、上传拦截触发 `DeleteObject`、`TestModeration` 使用 `32×32` PNG 并清理探针。
  - `auth`: 头像上传（合法 png/jpeg/webp/gif、拒 svg/伪造 MIME/超 2MB）、审核拦截拒绝且不改 DB、替换头像删旧对象、删除头像、`GET /users/{id}/avatar` 签名校验（过期/篡改/替换后旧签名失效返回 403）。
  - `attachment`: S3 模式下图片触发审核（正常通过、拦截删对象返回 422、CI 故障按 fail-closed/fail-open 处理、伪造 `Content-Type: text/plain` 的真实 PNG 同样触发审核），非图片附件不触发审核。
  - `admin/storage`: `moderation_*` 保存校验（非 COS 开启返回 400）、`test-moderation` 权限（非系统管理员/PAT 拒绝）、`"avatars"` usage 统计与 `force=true` 保护。
- **Frontend 测试**：
  - `Avatar.test.tsx`：有 `src` 渲染 `<img>`、加载失败回退首字母、切换 `src` 重新尝试渲染。
  - `ProfileSection.test.tsx`：上传/移除头像及审核拒绝文案。
  - `StorageSection.test.tsx`：内容安全配置项、`avatars` usage 显示、测试审核按钮交互。
- **实机验证（用户腾讯云真实桶）**：
  - 提示用户在腾讯云控制台开启数据万象图片审核（默认开通即送体验额度）。
  - 使用本地运行实例实测：头像上传（COS + EdgeOne 200）、附件图片审核、探针接口 `test-moderation`。

## 6. 留给实施者的细节（Left to the Builder）

- 具体的 `storage.Service` 内部锁/结构体拆分与测试用例组织。
- `32×32` 测试探针 PNG 可用 Go 标准库 `image` + `image/png` 运行时生成（零二进制硬编码）。
- 前端 `Avatar` 上传按钮的紧凑排版与 lucide 图标选择（保持极简无冗余提示）。
- `workspace`、`project`、`issue`、`page`、`module`、`compute` 各处 SQL 字段顺序与 scan 细节。
