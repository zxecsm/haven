# 壁纸 · 后端逻辑

对应源码：`backend/internal/httpapi/wallpapers.go`、`wallpapers_service.go`、`thumbnail_sizes.go`、
`publicapi_wallpapers.go`，内容存储复用 blob 库（见 `library.md`）。

接口字段见 `docs/API.md`。壁纸支持桌面/移动两种类型、公开/私有可见性、收藏、用户槽位（当前桌面/移动壁纸）与公开随机接口。

---

## 一、通用约定

- `/api/wallpapers` 下所有路由要求登录，数据按 `user_id` 隔离；但 `visibility=public` 的壁纸对其他人可见。
- 可见性判断：本人，或 `visibility=public` 且未删除。本人已删除（回收站）的壁纸仍可读取原图/缩略图用于预览。
- 类型只有 `desktop` 与 `mobile`。
- 内容按哈希存 blob 库，建立 `wallpaper` 引用；回收站中的壁纸仍占引用与数量配额，彻底删除后才释放。
- 缩略图：固定 480px、WebP、质量 82、`fit=inside`，缓存在 `wallpapers/` 下；失败回退原图。
- 列表使用游标分页；`scope` 默认 `mine`，支持 `mine/public/favorites`，可按 `type` 过滤；游标绑定 scope 与 type。

---

## 二、路由总览

| 方法 | 路径 | Handler → 服务 | 说明 |
| --- | --- | --- | --- |
| GET | `/api/wallpapers` | `handleWallpaperList` → `mediaWallpaperList` | 列表分页 |
| GET | `/api/wallpapers/counts` | `handleWallpaperCounts` → `mediaWallpaperCounts` | 计数 |
| GET | `/api/wallpapers/random` | `handleWallpaperRandom` → `mediaWallpaperRandom` | 随取一张可见壁纸 |
| GET | `/api/wallpapers/slots` | `handleWallpaperSlots` → `mediaWallpaperSlots` | 读取桌面/移动槽位 |
| PUT | `/api/wallpapers/slots/:type` | `handleWallpaperSetSlot` → `mediaWallpaperSetSlot` | 设置/清除槽位 |
| GET | `/api/wallpapers/file/:id` | `handleWallpaperFile` → `mediaWallpaperFile` | 原图 |
| GET | `/api/wallpapers/thumb/:id` | `handleWallpaperThumb` → `mediaWallpaperThumbnail` | 缩略图 |
| POST | `/api/wallpapers/upload` | `handleWallpaperUpload` → `mediaWallpaperSave` | multipart 上传 |
| PATCH | `/api/wallpapers/:id` | `handleWallpaperPatch` → `mediaWallpaperUpdate` | 修改标题/类型/可见性 |
| DELETE | `/api/wallpapers/:id` | `handleWallpaperDelete` → `mediaWallpaperRemove` | 软删除进回收站 |
| POST | `/api/wallpapers/:id/favorite` | `handleWallpaperFavorite` → `mediaWallpaperFavorite` | 收藏/取消 |
| POST | `/api/wallpapers/:id/copy` | `handleWallpaperCopy` → `mediaWallpaperCopy` | 复制到本人库 |
| POST | `/api/wallpapers/batch/favorite` | `handleWallpaperBatchFavorite` → `mediaWallpaperFavoriteMany` | 批量收藏 |
| POST | `/api/wallpapers/batch/delete` | `handleWallpaperBatchDelete` → `mediaWallpaperRemoveMany` | 批量软删 |
| POST | `/api/wallpapers/batch/visibility` | `handleWallpaperBatchVisibility` → `mediaWallpaperSetVisibilityMany` | 批量改可见性 |
| GET | `/api/wallpapers/trash` | `handleWallpaperTrashList` → `mediaWallpaperTrashList` | 回收站列表 |
| POST | `/api/wallpapers/trash/restore` | `handleWallpaperRestore` → `mediaWallpaperRestore` | 批量恢复 |
| POST | `/api/wallpapers/trash/purge` | `handleWallpaperPurge` → `mediaWallpaperPurge` | 批量彻底删除 |
| DELETE | `/api/wallpapers/trash` | `handleWallpaperEmptyTrash` → `mediaWallpaperEmptyTrash` | 清空回收站 |
| GET | `/api/public/wallpapers/random` | `handlePublicAPIWallpaperRandom` → `mediaWallpaperPublicRandom` | 公开随机（免登录） |
| GET | `/api/public/wallpapers/:id/file` | `handlePublicAPIWallpaperFile` → `mediaWallpaperPublicFile` | 公开原图 |

---

## 三、上传与保存

入口：`handleWallpaperUpload`（multipart，文件及 `title`、`type`、`visibility`）→ `mediaWallpaperSave`

1. 校验：
   - 文件非空，大小不超过 `Uploads.Wallpaper`（默认 20MB）；
   - 声明 MIME 为 `image/*` 或 `application/octet-stream`；通过嗅探拒绝不支持的格式（AVIF/ICO/SVG/HEIC 等）；
   - 读取宽高：必须为正，总像素不超过 8000 万；
   - `type` 指定时必须是 `desktop/mobile`，未指定时按宽高推断；
   - 标题最多 100 字符；`visibility` 默认 `private`，只能是 `public/private`。
2. 去重（按内容哈希）：
   - 本人已有同内容**活跃**壁纸 → 直接返回既有记录（`duplicate=true`），不占新配额；
   - 仅存在于本人回收站 → 恢复该记录并更新元数据（`duplicate=true, restored=true`）；
   - 否则进入下步。
3. 配额：本人壁纸总数（含回收站）达到 `Limits.Wallpapers.Count` 返回 400。
4. 入库：`StoreBuffer` 存 blob → 建 `wallpaper` 引用 → 写入壁纸记录（失败移除引用）→ 推送壁纸库变更事件。
5. 返回壁纸信息（含类型、尺寸、URL 等）。
   - 供媒体导入任务与秒传复用的逻辑相同。

---

## 四、列表、随机、槽位与读取

### 列表与计数

- `GET /api/wallpapers`：
  - `scope=mine`（默认）返回本人未删壁纸；`public` 返回公开且未删壁纸；`favorites` 返回本人收藏且当前仍可见的壁纸；
  - `type` 可选过滤；`page/pageSize` 或游标分页，上限受 `Limits.PageSize` 约束。
  - 收藏列表按收藏时间倒序。
- `GET /api/wallpapers/counts`：只返回回收站数量 `{ trash }`（回收站记录仍计入本人配额）。

### 随机 `GET /api/wallpapers/random`

只从**本人**未删壁纸中按 `type` 随机取一条（不包含他人的公开壁纸）；无记录返回 `200 null`。

### 槽位

- `GET /api/wallpapers/slots`：读取用户当前桌面/移动壁纸槽位；若引用的壁纸已不存在、不可见或类型不符，自动清空对应槽位（该查询本身不推送槽位事件）。
- `PUT /api/wallpapers/slots/:type`：
  1. `type` 只能 `desktop/mobile`；`wallpaperId` 为空表示清除槽位。
  2. 非空时壁纸必须存在、对当前用户可见且类型与槽位一致。
  3. 更新槽位并推送 `user` 事件，返回最新槽位。

### 原图与缩略图

- `GET /file/:id` 与 `/thumb/:id`：
  - `id` 非 ULID 返回 400；记录不存在返回 404；
  - 允许访问本人可见的，以及本人回收站中的壁纸（供回收站预览）；
  - 原图直接输出 blob，支持 Range；缩略图懒生成 480px WebP，失败回退原图；
  - 带私有缓存头与 `nosniff`。

---

## 五、修改、收藏、复制与删除

### 修改 `PATCH /api/wallpapers/:id`

1. 仅本人可改；至少提供一个可改字段：`title`（≤100）、`type`、`visibility`。
2. 更新元数据；若改为私有且被自己槽位使用，槽位随之失效/清空并推送事件。
3. 推送壁纸库变化，返回更新后的壁纸。

### 收藏 `POST /api/wallpapers/:id/favorite`

请求体 `favorite: bool`。

1. 要求壁纸对当前用户可见。
2. 收藏：
   - 若收藏的是他人公开壁纸，先在事务中把它复制到本人库（副本默认 `private`，受数量配额约束），收藏指向自己的副本，不修改他人记录；
   - 写收藏记录并更新收藏时间；
   - 推收藏/库事件。
3. 取消收藏：移除本人收藏记录（不要求壁纸仍可见），推送事件。

### 复制 `POST /api/wallpapers/:id/copy`

1. 来源壁纸必须对当前用户可见。
2. 若本人已有同内容副本：类型一致则直接返回已有记录；类型不同则对齐类型后返回；均带 `duplicate/restored` 标记。
3. 否则在事务中创建本人私有副本：检查配额、建立 `wallpaper` 引用、写记录；推送库与槽位事件。

### 删除 `DELETE /api/wallpapers/:id`

1. 仅本人；把 `deleted_at` 置为当前时间（软删除）。
2. 若用户槽位引用了它，同步清空槽位并推 `user` 事件。
3. 推壁纸库事件，返回成功。

### 批量接口

请求体均为 `ids` 数组，去重后数量不超过 `Limits.Bulk`。

- `batch/favorite`：逐条走收藏/复制逻辑，单事务执行，任一失败整体回滚。
- `batch/delete`：只处理本人且活跃的 ID，其余跳过；返回成功与跳过统计；对被删项同步清槽位。
- `batch/visibility`：只处理本人活跃记录，跳过不存在/非本人；修改可见性并推送事件。

---

## 六、回收站

- **列表** `GET /api/wallpapers/trash`：本人已软删记录，按删除时间倒序游标分页。
- **恢复** `POST /api/wallpapers/trash/restore`：
  - `ids` 去重并限批量；必须全部存在且属于本人（不存在/非本人整批 404）；活跃记录会被忽略（只恢复已删记录，不报错）；
  - 清空 `deleted_at`，推送库与槽位相关通知。
- **彻底删除** `POST /api/wallpapers/trash/purge`：
  - 只处理本人已删记录；不存在、非本人或活跃项直接跳过，其余照常删除并返回数量；
  - 删除业务记录并移除 `wallpaper` 引用，blob 由 blob 清理任务回收；推送事件。
- **清空** `DELETE /api/wallpapers/trash`：删除本人全部已删记录并移除引用。

---

## 七、公开 API

- 受公开 API 开关与限流 `PublicAPI.RateLimitPerMinute`（默认 60）约束。
- `GET /api/public/wallpapers/random`：
  - 只从 `visibility=public` 且未删的壁纸中随机；
  - 无可公开壁纸返回 404；
  - 支持 `type`（桌面/移动）与 `format=image|json`：
    - `format=image` 直接返回图片，`Cache-Control: no-store`；
    - `format=json` 返回 id/标题/类型/尺寸/大小/文件地址等，`no-store`。
- `GET /api/public/wallpapers/:id/file`：
  - 只允许公开且未删壁纸；ID 须 ULID、hash 合法；
  - 返回原图，带可重新验证的短缓存（`public, max-age=300, stale-while-revalidate=60`；需要 Key 时为 `private`）与 `ETag`、跨域头，
    避免改为私有或删除后缓存长期残留；MIME 缺失回退 JPEG。

---

## 八、配置、缓存与后台

- 配置：`Uploads.Wallpaper`（默认 20MB）、`Limits.Wallpapers.Count`（默认 10000）、
  `Limits.PageSize`、`Limits.Bulk`、`PublicAPI` 相关开关与限流。
- 缩略图按需生成并落盘，可通过文件库“清理缩略图（`wallpapers` 作用域）”清除后重建。
- 无独立后台任务；壁纸所在 blob 引用失效后的回收由文件库清理任务处理（见 `library.md`）。
- 媒体导入 `POST /api/files/import-media`（`kind=wallpaper`）的批量入库流程见 `files.md` / `music.md` 的媒体导入部分。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理壁纸上传、收藏、槽位、回收站与公开接口逻辑 | — |
