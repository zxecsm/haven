# 图床（图片托管）· 后端逻辑

对应源码：`backend/internal/httpapi/images.go`、`images_service.go`、`thumbnail_sizes.go`。

接口字段见 `docs/API.md`。图片内容存 blob 库，元数据存 `image_host` 表。

---

## 一、通用约定

- 认证路由前缀 `/api/images`，要求登录，数据按 `user_id` 隔离；
  公开路由前缀 `/i`，无需登录，只允许访问**未删除**的图片。
- 分页：`page` 默认 1；`pageSize` 默认 60，可被 `limit` 覆盖，范围 1-200 且受 `Limits.PageSize` 钳制；
  支持 `cursor`（与排序绑定，伪造/错配返回 `CURSOR_INVALID`）。
  - 列表按创建时间倒序；回收站按删除时间倒序。
- 数据模型：`id`（ULID）、`user_id`、`title`、`path`（blob 哈希）、`mime`、`width`、`height`、`size`、`created_at`、`deleted_at`。
- 所有变更操作完成后推送 `images` 事件（`{type:"library"}`），通知前端刷新。
- 缩略图：列表/缩略图接口使用固定尺寸 320px 的 WebP 智能缩略图，缓存在缩略图目录 `image-host/`；
  `/thumb/:id` 不读取 `size` 查询参数。
- 访问控制响应：认证读取带 `private, immutable` 缓存；公开读取带 `public, max-age=300, stale-while-revalidate=60`
  （缩略图回退原图时为 `public, max-age=60, stale-while-revalidate=30`）、`ETag` 与跨域资源共享头，
  以便删除或恢复后缓存可重新验证失效；均带 `nosniff` 与 Range 支持（`http.ServeContent`）。

---

## 二、路由总览

| 方法 | 路径 | Handler → 服务 | 说明 |
| --- | --- | --- | --- |
| GET | `/api/images`、`/api/images/` | `handleImageList` → `mediaImageList` | 活跃图片分页 |
| GET | `/api/images/counts` | `handleImageCounts` → `mediaImageCounts` | `{active, trash}` |
| GET | `/api/images/file/:id` | `handleImageFile` → `mediaImageFile` | 原图（含回收站中的） |
| GET | `/api/images/thumb/:id` | `handleImageThumb` → `mediaImageThumbnail` | 缩略图，失败回退原图 |
| POST | `/api/images/upload` | `handleImageUpload` → `mediaImageSave` | multipart 上传 |
| DELETE | `/api/images/:id` | `handleImageDelete` → `mediaImageRemove` | 软删除（进回收站） |
| POST | `/api/images/batch/delete` | `handleImageBatchDelete` → `mediaImageRemoveMany` | 批量软删除 |
| GET | `/api/images/trash` | `handleImageTrashList` → `mediaImageTrashList` | 回收站分页 |
| POST | `/api/images/trash/restore` | `handleImageRestore` → `mediaImageRestore` | 恢复 |
| POST | `/api/images/trash/purge` | `handleImagePurge` → `mediaImagePurge` | 彻底删除 |
| DELETE | `/api/images/trash` | `handleImageEmptyTrash` → `mediaImageEmptyTrash` | 清空回收站 |
| GET | `/i/:id` | `handlePublicImage` → `mediaImagePublicFile` | 公开原图 |
| GET | `/i/:id/thumb` | `handlePublicImageThumb` → `mediaImagePublicThumbnail` | 公开缩略图 |

公开 `/i` 路由按 IP 限流（60 秒窗口，上限 `max(120, RateLimits.APIPerMinute)`），并设置 `Cross-Origin-Resource-Policy: cross-origin`。

---

## 三、上传 `POST /api/images/upload`

入口：`handleImageUpload`（multipart，字段 `file` 与可选 `title`）→ `mediaImageSave`

1. 请求解析大小受 `Uploads.ImageHost` 限制；文件为空或超限拒绝。
2. 校验类型与内容：
   1. 声明 MIME 经过去参数、转小写后必须是 `image/*` 或 `application/octet-stream`。
   2. 通过图片头嗅探拒绝 AVIF、ICO、SVG、HEIC/HEIF 等不支持的格式；
      仅支持 PNG/JPG/GIF/WebP/BMP（另根据图床允许列表可能包含其它栅格格式）。
   3. 解析图片宽高失败、宽高非正、宽×高超过 8000 万像素 → 拒绝。
   4. 不允许托管的 MIME → 拒绝。
3. 去重（同一用户按内容完整哈希）：
   - 已存在**活跃**记录 → 直接返回既有图片，`duplicate=true`、`restored=false`，不重复占配额。
   - 仅存在于回收站 → 恢复该记录（清 `deleted_at`）并更新标题/MIME/宽高/大小，`duplicate=true`、`restored=true`。
   - 都不存在 → 进入第 4 步。
4. 数量配额：统计该用户全部记录（**含回收站**），达到 `Limits.Images.Count` 返回 400。
5. 入库：
   1. `StoreBuffer` 存入 blob 库（内容寻址，已存在则复用）；
   2. 生成图片 ULID，建立 `image` 引用；
   3. 再次做配额检查（并发保护，失败移除引用）；
   4. 插入 `image_host`；插入失败则移除引用；若因并发唯一冲突失败则再查一次活跃重复并返回它。
6. 标题：去空白后按 120 字符截断；HTTP 上传时为空则使用原始文件名（服务层直接收到空标题时才由 ULID 后缀加扩展名兜底）。
7. 推送 `images` 事件，返回 201 及图片信息（含 `id/title/width/height/size/mime/createdAt/url/thumbUrl/markdown/html`）。
   Markdown/HTML 中的标题会做转义。

---

## 四、列表、计数与读取

- **列表** `GET /api/images`：返回活跃图（`deleted_at IS NULL`）分页；每项包含公开结构。
- **回收站列表** `GET /api/images/trash`：只返回 `deleted_at IS NOT NULL`，按删除时间倒序分页。
- **计数** `GET /api/images/counts`：返回活跃与回收站数量。
- **原图/缩略图**：
  - 认证接口 `file/:id`、`thumb/:id` 允许访问本人**含回收站**的图片；非本人或不存在返回 404。
  - 缩略图生成/读取失败时回退发送原图。
  - 公开接口只允许活跃图片；`id` 格式不合法或已删除/不存在统一返回 404，不泄露存在性。

---

## 五、删除与回收站

### 单个删除 `DELETE /api/images/:id`

1. 查找本人**活跃**图片，不存在返回 404。
2. 把 `deleted_at` 置为当前时间（软删除，物理内容保留）。
3. 推送 `images` 事件，返回 204。

### 批量删除 `POST /api/images/batch/delete`

1. `ids` 为 ULID 数组，至少 1 项，不超过 `Limits.Bulk`；去重。
2. 事务中只更新属于本人且仍活跃的 ID（软删除），其余跳过（非本人/已删不报错）。
3. 推送 `images`，返回 `{removed}`（实际更新数）。

### 恢复 `POST /api/images/trash/restore`

1. `ids` 去重并做批量上限校验。
2. 事务中按本人查询这批 ID（含回收站）；只要有一个 ID 不存在/不属于本人，整批返回 404，不做部分恢复。
3. 把其中处于已删除状态的记录清空 `deleted_at`（活跃记录保持活跃）。
4. 推送 `images`，返回 `{restored}`。

### 彻底删除 `POST /api/images/trash/purge`

1. `ids` 去重并做批量上限校验。
2. 事务中只删除属于本人、处于回收站且命中 ID 的记录，返回被删行。
3. 对每行移除 `image` 引用（失败忽略；blob 物理删除交给 blob 库清理任务，缩略图随之回收）。
4. 推送 `images`，返回 `{purged}`。

### 清空回收站 `DELETE /api/images/trash`

1. 事务删除该用户所有处于回收站的记录并返回被删行。
2. 逐个移除 `image` 引用。
3. 推送 `images`，返回 `{purged}`。

---

## 六、配置与后台

- 上传上限：`Uploads.ImageHost`；数量上限：`Limits.Images.Count`；批量上限：`Limits.Bulk`；
  分页上限：`Limits.PageSize`；公开接口限流：`RateLimits.APIPerMinute`。
- 配额**包含回收站**：不彻底删除/清空回收站就无法上传超过上限的数量。
- blob 与缩略图的实际清理由 blob 库维护任务完成（见 `library.md`）；
  `POST /api/library/cleanup-thumbnails` 可手动清理 `image-host` 缩略图。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理图床上传、去重、回收站与公开访问逻辑 | — |
