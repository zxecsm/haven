# 音乐与歌单 · 后端逻辑

对应源码：`backend/internal/httpapi/music_routes.go`、`music_service.go`、`music_playlists.go`、
`music_repo.go`、`music_meta.go`、`music_duration.go`、`music_subsonic.go`、
`subsonic.go`、`subsonic_auth.go`、`subsonic_service.go`、`subsonic_xml.go`、
`shares_music.go`、`shares.go`（分享联动），内容存储复用 blob 库（见 `library.md`）。
Subsonic 兼容 API 单独见 `subsonic.md`。

接口字段见 `docs/API.md`。歌曲支持公开/私有、收藏、封面、歌词、MV、歌单、设备播放状态与远程控制。

---

## 一、通用约定

- `/api/music` 下所有路由要求登录，数据按 `user_id` 隔离；`visibility=public` 的歌曲/歌单对他人可见。
- 可见规则：本人，或 `public` 且未删除；本人已删除歌曲仅本人可访问封面/元数据（不可流式播放）。
- 内容（音频、封面、MV）存 blob 库，分别建立 `music`、`music_cover`、`music_video` 引用；回收站中的歌曲仍占引用与配额，彻底删除后才释放。
- 列表使用游标分页；`pageSize` 默认/上限受配置约束（曲目列表上限 200，`limit` 可覆盖 `pageSize`）；批量 ID 去重后不超过 `Limits.Bulk`（默认 5000）。
- 实时事件主题：`music`（库/播放/远程控制，以及 `type: "playlists"` 的歌单事件、`type: "favorite"` 的收藏事件）、`shares` 等。

---

## 二、曲目路由总览

| 方法 | 路径 | Handler → 服务 | 说明 |
| --- | --- | --- | --- |
| GET | `/api/music/tracks` | `musicHandleTrackList` → `musicList` | 曲目列表 |
| GET | `/api/music/tracks/counts` | `musicHandleTrackCounts` → `musicCounts` | 计数 |
| POST | `/api/music/upload` | `musicHandleUpload` → `musicSaveUpload` | multipart 上传 |
| GET | `/api/music/tracks/:id` | `musicHandleTrackGet` → `musicGet` | 详情（含歌词） |
| PATCH | `/api/music/tracks/:id` | `musicHandleTrackPatch` → `musicUpdate` | 修改元数据 |
| POST | `/api/music/tracks/:id/edit` | `musicHandleTrackEdit` → `musicUpdateWithCover` | multipart 改元数据/封面 |
| PATCH | `/api/music/tracks/:id/favorite` | `musicHandleTrackFavorite` → `musicSetFavorite` | 收藏/取消 |
| DELETE | `/api/music/tracks/:id` | `musicHandleTrackDelete` → `musicRemove` | 软删除 |
| DELETE | `/api/music/tracks/:id/video` | `musicHandleTrackVideoDelete` → `musicRemoveVideo` | 移除 MV |
| POST | `/api/music/tracks/:id/save` | `musicHandleTrackSave` → `musicSavePublicTrack` | 保存公开歌曲到本人库 |
| POST | `/api/music/tracks/batch/favorite` | `musicHandleTrackBatchFavorite` → `musicSetTracksFavorite` | 批量收藏 |
| POST | `/api/music/tracks/batch/visibility` | `musicHandleTrackBatchVisibility` → `musicSetTracksVisibility` | 批量改可见性 |
| POST | `/api/music/tracks/batch/delete` | `musicHandleTrackBatchDelete` → `musicRemoveTracks` | 批量软删除 |
| GET | `/api/music/tracks/trash` | `musicHandleTrackTrash` → `musicTrashTracks` | 回收站列表 |
| POST | `/api/music/tracks/trash/restore` | `musicHandleTrackTrashRestore` → `musicRestoreTracks` | 恢复 |
| POST | `/api/music/tracks/trash/purge` | `musicHandleTrackTrashPurge` → `musicPurgeTracks` | 彻底删除 |
| DELETE | `/api/music/tracks/trash` | `musicHandleTrackTrashEmpty` → `musicEmptyTrackTrash` | 清空回收站 |
| GET | `/api/music/stream/:id` | `musicHandleStreamGet` → `musicAudioFile` | 音频流（支持 Range） |
| GET | `/api/music/cover/:id` | `musicHandleCoverGet` → `musicCoverFile` / `musicCoverThumbnail` | 封面/320 缩略图 |
| GET | `/api/music/video/:id` | `musicHandleVideoGet` → `musicVideoFile` | MV 文件 |
| GET | `/api/music/video-limit` | `musicHandleVideoLimit` → `musicVideoLimit` | MV 大小上限 |
| GET/PUT | `/api/music/playback` | `musicHandlePlaybackGet` / `musicHandlePlaybackPut` | 读取/更新播放状态 |
| GET | `/api/music/devices` | `musicHandleDevices` → `musicDevices` | 在线播放设备 |
| POST | `/api/music/remote` | `musicHandleRemote` → `musicRemote` | 远程控制其他设备 |
| GET/POST/PATCH/DELETE | `/api/music/subsonic` | `musicHandleSubsonicStatus/Rotate/SetEnabled/Remove` | Subsonic 账号管理 |

另：`POST /api/files/import-media`（文件管理器，`kind=music`）可批量把目录下音频导入音乐库，详见 `files.md`。

---

## 三、上传与曲目读取

### 上传 `POST /api/music/upload`

入口：`handle` 读取 multipart（音频字段、`lyrics`、`visibility`、`playlistId`）→ `musicSaveUpload`

1. 校验：
   - 非空，大小不超过 `Uploads.Music`（默认 50MB）；
   - 扩展名支持 mp3/flac/wav/ogg/m4a/aac/opus/webm，声明的 MIME 必须为 `audio/*`（为空或其它类型直接返回 400）；
   - `visibility` 默认 `private`，仅识别 `public/private`，其它值静默回退为 `private`；
   - `playlistId` 若提供须为 ULID 且歌单属于本人，否则 404。
2. 存入 blob 库后调用 `musicCreateTrackFromBlob`：
   1. 解析音频标签/内嵌封面/内嵌歌词与时长（支持 WAV/FLAC/MP3/M4A/MP4/OGG/WebM/AAC；解析失败不阻断，时长记 0）；
   2. 去重（同用户 + 同 blob 哈希）：活跃重复直接返回 `duplicate=true`；命中本人回收站则恢复并更新，`restored=true`；
   3. 配额：曲目总数不超过 `Limits.Music.Tracks`（默认 10000）；指定歌单时歌单容量不超过 `Limits.Music.PlaylistTracks`（默认 2000，上限 5000）；
   4. 建立 `music` 引用；内嵌封面 ≤2MB 且合法时存入 blob 并建立 `music_cover` 引用；写曲目行；
   5. 指定歌单时把曲目加入歌单头部。
3. 推送 `music` 库变更与 `playlists` 事件（批量导入时合并推送），返回曲目信息（含 `duplicate/restored`）。
   - 字段上限：标题/歌手/专辑各 200、歌词 200000 字符，超出截断。

### 列表 `GET /api/music/tracks`

- `scope`：`all`（默认，本人与公开曲目）、`mine`、`favorites`。
- `q`（≤100 字符）按标题/歌手/专辑/上传者显示名模糊搜索（多关键词 AND，转义通配符）。
- `sort`：`recent`（默认）/`created`/`title`/`artist`/`album`；`hasVideo` 可过滤有 MV 的曲目。
- 有 `q` 且 `sort=recent`（默认）时按相关度排序：标题 15 > 歌手 6 = 专辑 6 > 上传者 2，匹配层级 完全匹配 100 > 前缀 70 > 包含 35；此时使用偏移游标分页。
- 无 `q` 或显式选择其它排序时保持原排序与游标分页；列表不返回歌词正文。
- 计数接口返回对应范围的数量。

### 详情 `GET /api/music/tracks/:id`

要求可见（本人或公开），返回曲目完整信息与歌词（`includeLyrics`）。

### 流式与文件读取

- `GET /api/music/stream/:id`：
  - 曲目须可见；校验 blob 路径与文件存在；
  - 仅白名单音频 MIME 返回原 MIME，否则回退 `application/octet-stream`；
  - 带 `private, no-cache`、`nosniff`，支持 Range。
- `GET /api/music/video/:id`：
  - 曲目须可见且有 MV；blob MIME 为 `video/webm` 时按 `video/webm` 返回，其余统一按 `video/mp4` 返回（不回退 `application/octet-stream`）；
  - 下载文件名为标题 + 扩展名（`.webm` / `.mp4`），支持 Range 与 `nosniff`。
- `GET /api/music/cover/:id`：
  - 曲目可见，或为本人已删曲目（回收站封面可预览）；
  - `size` 参数若提供只允许 320（否则 400），返回 cover 模式 320px WebP 缩略图，失败回退原图；
  - 带 `private, no-cache`、ETag、`nosniff`。

---

## 四、编辑、收藏、保存与删除

### 修改元数据 `PATCH /api/music/tracks/:id`

1. 仅本人可改（否则 403）；至少提供一个字段：标题、歌手、专辑、歌词、封面、可见性（收藏走 `/tracks/:id/favorite`）。
2. 长度校验同上；重算排序字段；可见性变化会影响其他用户的播放队列并可访问性，推送更新。
3. 封面替换走 `cover` 字段（须是本人已有 `music_cover` 引用的合法 blob 哈希）。

### 带封面编辑 `POST /api/music/tracks/:id/edit`

multipart：可同时改元数据并上传新封面；封面 ≤ `Uploads.MusicCover`（默认 5MB）、`image/*` 且嗅探合法；
写新 blob、更新 `music_cover` 引用并释放旧引用，其余逻辑同 PATCH。

### 收藏

- 单曲 `PATCH /api/music/tracks/:id/favorite`：曲目须可见；收藏前检查收藏数量上限
  `Limits.Music.Favorites`（默认 2000）；写收藏记录并推事件；取消收藏移除记录。
- 批量 `POST /api/music/tracks/batch/favorite`：先校验全部曲目可见与配额，再单事务写入，任一失败整批回滚。

### 保存公开曲目 `POST /api/music/tracks/:id/save`

1. 只允许保存**他人公开**的曲目（自己的或非公开返回 404）。
2. 若本人已有同内容活跃曲目或回收站记录：复用/恢复（恢复时设为私有），返回原 ID。
3. 否则检查曲目配额，为音频/封面/MV 分别建引用并创建一份私有副本（不复制收藏、歌单关系）。
4. 推送 `music` 库变更。

### 删除

- `DELETE /api/music/tracks/:id`：仅本人，软删除（`deleted_at`）；同时从所有用户播放队列移除并推送播放状态变化。
- 批量删除：去重、限数量；**所有 ID** 必须存在且属于本人，否则整批失败（不跳过）。
- 回收站：
  - 列表只含本人已删的曲目；
  - 恢复要求全部 ID 存在且为本人已删，否则 404；
  - 彻底删除/清空：删除记录，移除 `music/music_cover/music_video` 引用，并清理各用户播放队列中的引用；blob 由清理任务回收。
- 移除 MV `DELETE /api/music/tracks/:id/video`：仅本人且当前有 MV；清空 MV 字段并移除 `music_video` 引用。

---

## 五、歌单

路由都在 `/api/music/playlists` 下，要求登录。

### 列表

- `GET /api/music/playlists`：本人未删歌单，按 `sort_order, created_at, id`；游标分页，默认 100/上限 500。
- `GET /api/music/playlists/public`：公开且非自己的歌单，支持 `q`；按收藏数/收藏标志/更新时间排序；默认 20/上限 100。
- `GET /api/music/playlists/favorites`：本人收藏且当前仍可见（公开或本人）的歌单，上限 500。
- `GET /api/music/playlists/trash`：本人已删歌单。
- 歌单的曲目数按当前查看者可见的曲目统计，因此同一歌单不同用户看到的数量可能不同；
  歌单封面取首曲封面。

### 创建与修改

- 创建 `POST /api/music/playlists`：名称去空白后 1-100 字符；`visibility` 默认 `private`；排序值 `max + 1024`；检查数量上限 `Limits.Music.Playlists`（默认 500）；推事件并返回 201。
- 详情 `GET /api/music/playlists/:id`：须公开或本人；只返回查看者可见的曲目。
- 修改 `PATCH /api/music/playlists/:id`：仅本人；可改名称（1-100）与可见性；改名/可见性变化会刷新已发布分享的内容。
- 删除 `DELETE /api/music/playlists/:id`：仅本人，软删除；同时撤销指向该歌单的全部分享（推 `shares` 与 `playlists` 事件）。
- 批量可见性/批量删除：逐项处理，非本人/不存在项跳过并返回统计（与曲目批量不同）。
- 回收站：恢复要求全部存在且为本人已删，否则 404；彻底删除/清空会删歌单及其曲目关联，不删曲目本身。

### 曲目管理

- 添加单曲：歌单属于本人、曲目对本人可访问；已存在则跳过；检查容量上限；插到歌单最前；更新歌单时间并推事件。
- 批量添加：去重、限批量；校验全部曲目可访问与容量（已存在曲目不重复占容量），事务执行，任一失败回滚。
- 移除单曲/批量：校验歌单归属，删除关联并更新歌单时间。
- 排序：
  - 支持单曲“移到某曲目前/后”、批量重排、歌单自身排序（相对于另一歌单）；
  - 排序值按 1024 间隔分配，间隙不足时压缩/重新分配；
  - 所有调整更新歌单更新时间并推送事件。

### 收藏与复制

- `POST /api/music/playlists/:id/favorite`：歌单须公开或本人；收藏数不超过 `Limits.Music.FavoritePlaylists`（默认 2000）；写收藏并推事件。
- `POST /api/music/playlists/:id/copy`：
  1. 来源须公开或本人；默认名称“原名（副本）”，副本始终为私有；
  2. 检查歌单数量上限与源歌单曲目数是否超出容量；
  3. 只复制当前用户可见的曲目，不复制收藏关系；
  4. 若用于分享保存到已有目标歌单，则复用目标中已有同内容曲目并跳过重复。

---

## 六、播放状态、设备与远程控制

### 播放状态 `GET/PUT /api/music/playback`

- 每用户一条播放状态：当前设备、当前曲目、播放队列、进度、是否播放、随机/循环模式、更新时间。
- `PUT` 校验：
  - `deviceId` 必填且 1-64 字符；`deviceName` 可选且 ≤64 字符（省略时沿用旧值或为空）；
  - `trackId` 若给出必须当前可访问；
  - `queue` 每项为 ULID，去重后只保留当前用户可访问的曲目，数量不超过 `Limits.Music.PlaylistTracks`（默认 2000）；
  - `position` 在 0-86400 秒；`repeat` 为 `off/all/one`（默认 `all`）；`shuffle` 布尔；无当前曲目时 `playing` 无效。
- 不同设备之间按“当前设备归属”策略处理（另一设备接管或返回当前状态）。
- 写入后推送 `music` 的 `playback` 事件，实现多端同步与远程控制；远程命令也通过该通道下发。
- `GET` 返回当前状态；超过 120 秒未更新的状态不视为正在播放；队列中已不可访问的曲目会被过滤。

### 设备与远程控制

- `GET /api/music/devices`：返回最近活跃的设备列表。
- `POST /api/music/remote`：
  1. 校验目标设备在线（否则 409）、不能控制自己（400）、发起设备在线（409）；
  2. `command` 仅允许 `play/pause/toggle/next/previous/sync/playTrack/seek/volume/rate/repeat/shuffle/playMode`；
  3. `playTrack` 额外校验曲目可访问与队列上限；
  4. 推送远程控制事件。

---

## 七、与分享、MV 上传、Subsonic 的衔接

- **分享中的音乐**（`shares_music.go`）：
  - 分享的歌单只向查看者展示其可见的曲目（公开或自己的）；受密码/权限保护的分享需先解锁；
  - 保存分享曲目时按内容哈希复用本人已有/回收站曲目，检查配额与目标歌单容量；
  - 复制分享歌单时同样处理已有同路径曲目，避免重复占容量。
- **MV 上传**：不走 `/api/music` 上传，而走通用分片上传的 `purpose=music-video`（或秒传同 purpose）：
  校验扩展名 mp4/m4v/webm、MIME 与真实文件头一致、大小不超过 `Uploads.MusicVideo`（默认 200MB，可配置范围 1MB–100GB），
  曲目必须属于本人，完成后建立 `music_video` 引用。详见 `files.md` 上传与 `library.md` 秒传。
- **Subsonic**：另见 `subsonic.md`。

---

## 八、配置、缓存与后台

- 配置：
  - 上传：`Uploads.Music` 50MB、`Uploads.MusicCover` 5MB、`Uploads.MusicVideo` 200MB（上限 100GB）；
  - 配额：`Limits.Music.Tracks` 10000、`Playlists` 500、`PlaylistTracks` 2000（上限 5000，歌单详情整表加载且增删排序整批传输）、`Favorites` 2000、`FavoritePlaylists` 2000；
  - 通用：`Limits.Bulk` 5000、`Limits.PageSize` 200；
  - 媒体导入：`Limits.Files.ScanFiles`、`ScanErrors`。
- 封面缩略图懒生成并落盘（固定 320px），可由文件库清理缩略图（`music` 作用域）清除。
- 无音乐专属后台任务；blob 引用失效后的回收与分享撤销由公共维护任务处理（见 `library.md`、`shares.md`）。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理曲目、歌单、播放状态、远程控制与分享衔接 | — |
| 2027-01-02 | 歌单曲目上限收紧为 5000，补充配额范围说明 | — |
