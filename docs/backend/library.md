# 文件库（Blob 存储）与秒传 · 后端逻辑

对应源码：`backend/internal/httpapi/library_routes.go`、`library_instant.go`，
以及 `backend/internal/library/`（`library.go`、`blobs.go`、`hash.go`、`challenges.go`、`blobrefs.go`、`cleanup.go` 等）。

接口字段见 `docs/API.md`。这里记录 blob 引用模型、秒传校验与各业务落库目标。

---

## 一、通用约定

### 1. 存储模型

- 所有模块的二进制内容（图片、头像、壁纸、音乐封面/音频、聊天附件、分享图标、文件秒传等）
  统一按**内容哈希**存入 blob 库，业务表只保存哈希并通过引用关联。
- `library_blob`：`hash`（BLAKE3 hex 主键）、`quick_hash`、大小、MIME、创建时间。
- `library_ref`：`owner_type` + `owner_id` 指向某条业务记录，记录 `user_id` 与 blob 哈希。
- 内容文件位于数据目录下的 blob 目录；另有隔离目录（回收站）与各模块共用的缩略图目录。
- blob 的物理删除是延迟的：业务只移除引用，由清理任务在确认无引用且无业务表引用、超过宽限期后移入隔离区并删除。

### 2. 哈希

- 完整哈希：BLAKE3（64 位小写 hex）。
- 快速哈希：`BLAKE3("haven-library-quick-v1:<size>:" + 采样)`；
  文件 ≤192KB 时采样全部内容，否则采样头、中、尾各 64KB。
- 秒传挑战：每块 1MiB，最多取 4 块；块哈希为 `BLAKE3(块内容 + nonce + 块下标)`。

### 3. 引用约定

- `SetRef` 前必须确认 blob 行存在，否则 400。
- `RemoveRef` 只删引用行，不删 blob 文件；若该哈希有模块缩略图（聊天/图床/音乐/壁纸），在 blob 真正清理时一并删除。
- 临时引用类型：
  - `bookmark_icon_preview`：书签/搜索引擎图标预览，24 小时宽限期后清理；
  - `instant_pin`：秒传消费后、业务落库前保护 blob 不被并发清理；
  - 大文件秒传的后台复制还会额外持有临时 pin，任务结束后移除。

---

## 二、秒传流程

所有接口要求登录。

### 探测 `POST /api/library/probe`

入口：`handleLibraryProbe` → `lib.Probe`

1. 校验 `size`：正整数，绝对值不超过 100GB，且不超过当前配置允许的最大上传体积；
   `quickHash` 必须是 64 位 hex。
2. 按 `(quick_hash, size)` 查找最新的 blob 记录；没有记录或物理文件缺失返回 `{match:false}`。
3. 命中时：随机挑选最多 4 个不重复块下标，生成挑战 ID（32 位 hex）与随机 nonce，
   把挑战存入**进程内存**（绑定用户、blob 哈希与大小），返回块大小、块下标等。
4. 挑战 TTL 10 分钟，进程内最多 4096 条（超出淘汰最旧），后台定时器每分钟清理过期项。
   - 边界：挑战不落库，多实例部署时 probe 与后续请求必须落在同一实例；服务重启后全部失效。

### 校验挑战 `POST /api/library/challenge/verify`

入口：`handleLibraryChallengeVerify` → `lib.VerifyChallenge`

1. 校验 `challengeId`（32 位 hex）、`responses`（1-16 项，每项有 `index` 和 64 位 hex `hash`）。
2. 取当前用户的挑战，不存在/已过期/非本人 → 400“校验已过期，请重试”。
3. 请求的下标集合必须与挑战下发的下标完全一致（不能多也不能少）。
4. 服务端读取对应文件块重新计算哈希并小写比对：
   - 不一致：删除挑战，返回 `{passed:false}`；
   - 一致：标记挑战已通过（可重复校验直到消费或过期），返回 `{passed:true}`。

### 秒传入库 `POST /api/library/instant-upload`

入口：`handleLibraryInstantUpload`

1. 校验 `challengeId`（32 位 hex）、`fullHash`（64 位 hex）、`purpose`
   （取值 `file|chat|music|music-video|wallpaper|image|avatar|bookmark-icon`）。
2. 消费挑战：必须已通过且属于当前用户；校验并移除挑战。若 `fullHash` 与挑战对应的 blob 不符或 blob 不存在，
   返回 `{matched:false}`（挑战已消费）。
3. 消费成功时建立临时 pin 引用，整个处理结束后（无论成败）移除。
4. 按 `purpose` 执行对应落库逻辑（见下一节）；成功返回 `{matched:true, result}`，业务错误按错误码返回。

### 各 purpose 落库行为

| purpose | 关键校验 | 行为 |
| --- | --- | --- |
| `file` | `meta.name` 必填且过严格名称校验；`meta.path` 默认 `/`；`size ≤ Uploads.FileManager`；冲突策略默认 `rename` | 见下 |
| `image` | 读 blob，`size ≤ Uploads.ImageHost`；`meta.title` 可选 ≤120 | 调用图床保存（内容已存在时去重）；推 `images` 事件 |
| `avatar` | 读 blob，`size ≤ Uploads.Avatar` 且非空 | 保存为当前用户头像（写引用、更新用户头像、清旧头像缩略图、广播资料） |
| `wallpaper` | `meta.type` 必填 `desktop/mobile`；`title ≤100`；`visibility` 默认 `private`；`size ≤ Uploads.Wallpaper` | 保存壁纸；推壁纸库事件 |
| `bookmark-icon` | blob MIME 必须 `image/`；大小 ≤512KB；图片嗅探合法（支持 SVG，读取端点以严格 CSP 输出） | 建立图标预览引用，返回 `{file}` |
| `chat` | `meta.kind` 为 `image/voice/file`；名称必填；可带 `conversationId`、`replyToId`、`duration`；按 kind 校大小与格式 | 建立聊天附件引用与附件描述；带会话 ID 时直接调用发消息，发消息失败则移除引用 |
| `music` | `meta.filename` 必填 1-255；体积非空且 ≤ `Uploads.Music`；`visibility`、`playlistId` 可选 | 创建音乐曲目（可同时加入歌单/公开发布） |
| `music-video` | `meta.trackId` 必填 ULID 且属于本人；`name` 必填；校验 MV 体积；服务端探测内容 MIME，与扩展名推导类型不一致报错 | 给指定曲目挂载 MV |

**`purpose=file` 细节**

1. 目标目录必须存在、在可访问范围内，名称与根目录保留名校验通过。
2. 同名处理：
   - `error` → 409；
   - `skip` → 直接返回已存在的条目（`wasSkipped=true`）；
   - `rename` → 自动取唯一名 `名 (n)`；
   - `overwrite` → 目标是目录则 409，否则走备份式覆盖。
3. 小文件（<64MiB）同步落盘：从 blob 写入用户临时文件再独占放置（覆盖时走隐藏备份+回滚）；
   成功时若覆盖则先撤销目标旧分享、删除目标旧元数据，再标文件变更（`files-changed`）。
4. 大文件（≥64MiB）：再建一个后台复制 pin，立即返回 `{pending:true, path, name, size, taskId?}`；
   在后台任务（无法建任务则 goroutine）中重新检查冲突并流式复制，带进度；
   完成推 `files` 的 `file-ready`，失败推 `file-copy-failed`；结束后移除后台 pin。
   - 后台复制期间再次发生同名冲突时按规则报错，不静默覆盖。

---

## 三、清理维护（仅超级管理员）

### 可回收空间预览 `GET /api/library/cleanup-preview`

入口：`handleLibraryCleanupPreview` → `ReclaimableStatsContext`

统计“创建超过 10 分钟、没有任何引用且不被任何业务表字段引用”的 blob 数量与总字节数，不删除任何文件。

### 回收空间 `POST /api/library/cleanup`（后台任务）

入口：`handleLibraryCleanup` → `SweepLibrary` + 文件草稿/历史正文孤儿清理

全局互斥执行，步骤：

1. **对账隔离区**：扫描隔离目录，若某 blob 在 `library_blob` 仍有记录但正式路径缺失，从隔离区移回（修复崩溃窗口）。
2. **清理失效引用**：按各 owner_type 的业务表规则删除指向已不存在业务对象的 `library_ref`；
   预览/秒传 pin 等临时引用超过 24 小时直接清理；其余引用有 10 分钟宽限期。
3. **回收孤儿 blob**：
   1. 取超过 10 分钟且没有引用记录的 blob，逐个再次确认无引用、无业务表引用；
   2. 移入隔离区；源文件不存在则直接删记录及缩略图；
   3. 移入后再次检查，若刚被并发引用则移回；
   4. 删除数据库记录（外键阻止则跳过），删除关联缩略图。
4. **清理磁盘孤儿**：清理 blob 目录中没有数据库记录且超过 10 分钟的残留文件（移入隔离区）。
5. **剪枝空目录**：删除超过宽限期的空目录（跳过符号链接，不删根）。
6. 返回清理统计（`removedRefs`、`removedBlobs`、`movedBytes`（移入隔离区、尚未真正释放的字节，真正释放要等 `/cleanup-trash`）、`orphanFiles`、`missingFiles`、`removedDirs` 等）；
   任务完成后继续调用 `fileContentCleanupOrphans` 清理无引用的文件草稿/历史版本正文，并合并结果。

### 清空隔离区 `POST /api/library/cleanup-trash`（后台任务）

入口：`handleLibraryCleanupTrash` → `EmptyLibraryTrash`

互斥遍历隔离目录，统计并删除所有文件/子目录，最后删掉隔离根目录，返回删除数量与释放字节。

### 清理缩略图 `POST /api/library/cleanup-thumbnails`（后台任务）

入口：`handleLibraryCleanupThumbnails` → `CleanupThumbnails`

1. `scopes` 必填 1-6 项，取值 `image-host|chat|music|wallpapers|avatars|files`。
2. 分别清理对应模块的缩略图目录；`files` 清理其余用户文件缩略图目录。
3. 返回删除文件数、释放字节与清理的 scope 列表。

---

## 四、后台任务与配置

- 自动维护：`CleanupOrphanRefs` 在启动与每小时执行；`ReconcileLibraryTrash`、`PruneLibraryTrash` 在启动与每天执行；空目录剪枝与无引用 blob 移入隔离区只在超级管理员手动 `POST /api/library/cleanup` 中执行；挑战清理每分钟执行。
- 配置项：
  - 各模块 `Uploads.*` 上限；
  - `Retention.LibraryTrashDays`（隔离区保留天数，默认 7）；
  - 清理统一受 `libraryMaintenanceMu` 互斥锁保护；
  - 秒传上限由各上传上限的最大值决定（无配置时路由硬上限 100GB；probe 自身硬上限 100GB）。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理 blob 引用、秒传各目标与清理维护逻辑 | — |
