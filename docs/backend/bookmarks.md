# 书签 · 后端逻辑

对应源码：`backend/internal/httpapi/bookmarks.go`、`bookmark_groups.go`、`bookmark_history.go`、
`bookmark_icons.go`、`bookmark_import.go`、`bookmark_meta.go`、`bookmark_repo.go`、`favicon_cache.go`。

接口字段见 `docs/API.md`。书签按用户隔离存放在 SQLite，分为「书签记录」和可嵌套的「分组」两层；
书签有回收站（软删除），分组删除会级联影响其下书签与公开分享。图标文件存入文件库 blob，并通过引用计数管理。
所有 `/api/bookmarks`、`/api/bookmark-groups`、`/api/search/bookmark-history` 路由均要求登录。

---

## 一、通用约定

### 1. 配额与限制

- `Limits.Bookmarks.Count`：书签总数上限（含回收站），默认 20000；
- `Limits.Bookmarks.Groups`：分组总数上限，默认 1000、上限 2000（分组树整表加载）；
- `Limits.Bookmarks.Depth`：分组树最大深度，默认 8；
- 批量接口单次最多 `Limits.Bulk`（默认 5000）个 ID；
- 导入请求体上限 20MB；导出不设专门上限。

### 2. 字段校验

- URL：去空白后 1-2048 字符，仅允许 `http://` / `https://`；拒绝 URL 内嵌账号密码。
- 标题：可选，去空白后最多 200 字符；为空时回退为域名（去掉 `www.` 前缀）。只有请求显式携带 `title`（含空串）时才会重算回退标题（优先用本次的 `url`，否则用原 URL）；只传 `url` 不会改标题。
- 描述：可选，最多 2000 字符。
- 标签：数组最多 20 项、每项去空白后 1-32 字符（超限直接 400）；通过校验后再按空白拆词、去重（拆分后的数量不再限制）。
- 分组名：去空白后 1-64 字符。
- 图标：客户端传入的是 blob hash；必须指向图片 MIME 且已存在（由图标上传/抓取产生的图标预览引用或已有书签引用）。
- ID 均为 ULID；路径 ID 非 ULID 返回 400。

### 3. 排序与并发

- 书签/分组在所属位置使用整数 `sort_order`，新建取当前最大 `sort_order + 1024`（分组为 `max(now, 同级最大+1)`）。
- 更新书签可带 `baseUpdatedAt` 乐观锁；与服务端 `updated_at` 不一致返回 409 `BOOKMARK_CONFLICT`。
- 移动/重排/定位后如有必要会重排同级 `sort_order`（间隔或顺序不满足时按 `(i+1)*1024` 重写）。

### 4. 实时事件

写操作提交后通过 WebSocket `bookmarks` 主题推送 `{type:"bookmarks", kind, ...}`：

- 书签：`bookmark-created`、`bookmark-updated`、`bookmark-trashed`、`bookmark-restored`、`bookmark-purged`、`bookmark-moved`、`bookmark-reordered`、`bookmark-icon`、`bookmarks-imported`；
- 分组：`group-created`、`group-updated`、`group-removed`、`group-reordered`；
- 分组删除导致分享被撤销时另推 `shares` 主题；书签历史推 `search` 主题。

---

## 二、路由总览

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/api/bookmarks/tree` | 分组树 + 未分组/全部计数 |
| GET | `/api/bookmarks/list` | 分页/过滤书签 |
| GET | `/api/bookmarks/search` | 关键词搜索书签 |
| GET | `/api/bookmarks/export` | 导出 Netscape HTML |
| POST | `/api/bookmarks/fetch` | 抓取目标网页元数据与图标（限流） |
| GET | `/api/bookmarks/icons/:file` | 读取图标文件 |
| POST | `/api/bookmarks/icon` | 上传图标（base64，限流） |
| POST | `/api/bookmarks/import` | 导入 Netscape HTML |
| GET / POST | `/api/bookmarks/trash` | 回收站分页 / 批量移入回收站 |
| GET | `/api/bookmarks/trash/count` | 回收站数量 |
| POST | `/api/bookmarks/trash/restore` | 批量恢复 |
| POST | `/api/bookmarks/trash/purge` | 批量彻底删除 |
| DELETE | `/api/bookmarks/trash` | 清空回收站 |
| DELETE | `/api/bookmarks/trash/:id` | 彻底删除单条 |
| POST | `/api/bookmarks` | 新建书签 |
| GET | `/api/bookmarks/:id` | 书签详情 |
| PATCH | `/api/bookmarks/:id` | 更新书签 |
| DELETE | `/api/bookmarks/:id` | 移入回收站 |
| POST | `/api/bookmarks/move` | 批量移动分组 |
| POST | `/api/bookmarks/reorder` | 批量重排 |
| PATCH | `/api/bookmarks/:id/position` | 单条定位（before/after） |
| GET | `/api/bookmarks/:id/icon` | 获取书签图标（有效则 302，否则异步抓取） |
| POST | `/api/bookmarks/:id/icon` | 重新抓取并更新图标 |
| POST | `/api/bookmark-groups` | 新建分组 |
| PATCH / DELETE | `/api/bookmark-groups/:id` | 更新 / 递归删除分组 |
| POST | `/api/bookmark-groups/reorder` | 批量重排（可换父级） |
| POST | `/api/bookmark-groups/batch/delete` | 批量递归删除分组 |
| GET / POST / DELETE | `/api/search/bookmark-history` | 搜索历史列表 / 记录 / 清空 |

---

## 三、查询、列表与导出

### 树 `GET /api/bookmarks/tree`

1. 读取该用户全部书签与分组，组装嵌套分组树并返回全部计数、未分组计数。

### 列表 `GET /api/bookmarks/list`

入口：`handleBmkList` → `bmkList`

1. 参数：`scope=all|ungrouped|group`（默认 `all`）；`group` 需 `groupId`；`q` ≤100；`page`/`pageSize`（`pageSize`/`limit` 1-200，默认 60）；`cursor` 与 `page` 可同时传，同时存在时以 `cursor` 为准。
2. 只返回未删除书签（分组删除时书签会进回收站）；`scope=group` 按分组精确过滤。
3. 游标与 `scope` 绑定并编码排序键；无效/不匹配返回 400。
4. 返回 `items`、`total`、`page`、`pageSize`、`nextCursor` 以及全量计数 `counts`；页码超过总页数时钳到末页。

### 搜索 `GET /api/bookmarks/search`

1. `q` 去空白后 1-100 字符；`limit` 默认 50、上限 200。
2. 关键词按空白 / 标点 / 中英文边界拆分（≤5 个），要求全部命中标题、URL、描述或标签。
3. 按相关度排序：字段权重 标题 10 > 标签 8 = URL 8 > 描述 4，匹配层级 完全匹配 100 > 前缀 70 > 包含 35，多关键词累加；同分按更新时间倒序、ID 倒序返回，`limit` 截断。

### 导出 `GET /api/bookmarks/export`

入口：`handleBmkExport` → `bmkExportBookmarks`

1. 读取全部未删除分组与书签，按现有顺序生成 Netscape HTML 书签文件。
2. 图标若存在则读 blob 并以 data URI 嵌入（单图标 ≤128KB，且累计 data URI 长度 ≤8MB，超出部分省略）。
3. 响应为 `bookmarks.html` 附件；不导出回收站内容。

---

## 四、创建、更新与删除

### 新建 `POST /api/bookmarks`

入口：`handleBmkCreate` → `bmkCreate`

1. 校验 URL/标题/描述/标签/分组（分组须存在且属于本人）/图标；检查书签总数配额。
2. 事务内：
   1. 计算目标分组下最大 `sort_order + 1024`；
   2. 插入书签；
   3. 若带图标，`SetRefTx("bookmark_icon", 书签ID, 用户ID, 图标)` 增加 blob 引用，并释放该图标此前作为预览的引用。
3. 提交后推送 `bookmark-created`，返回 201 与书签。

### 更新 `PATCH /api/bookmarks/:id`

入口：`handleBmkUpdate` → `bmkUpdate`

1. 只更新出现的字段；带 `baseUpdatedAt` 时事务内置乐观锁校验，不符回滚并返回 409 `BOOKMARK_CONFLICT`。
2. 校验新分组、图标；若分组变化，将书签排序值重置为目标分组末尾。
3. 图标处理：
   - 新图标非空：`SetRefTx` 更新引用并释放同为预览的引用；
   - 新图标为空且原图标非空：`RemoveRefTx` 移除引用。
4. URL 或标题更新后重算默认标题；提交后推送 `bookmark-updated`。
   - 边界：仅释放引用不立即删 blob，物理清理由库模块延迟处理。

### 删除 / 批量移入回收站

- 单条 `DELETE /api/bookmarks/:id`：软删除本人书签（写 `deleted_at`），推送 `bookmark-trashed`。
- 批量 `POST /api/bookmarks/trash`：`ids` 非空、去重、≤`Bulk`；要求全部存在且属于本人，否则 404 整批失败；只软删除记录，**不**移除图标引用；推送 `bookmark-trashed`。

### 恢复 / 彻底删除 / 清空

- `POST /api/bookmarks/trash/restore`：`ids` 全部必须在回收站，否则 404；可指定 `groupId` 作为恢复目标（须有效），未指定则恢复为未分组；清空 `deleted_at` 并更新排序；推送 `bookmark-restored`（带 `groupId`）。
- `POST /api/bookmarks/trash/purge`：`ids` 全部必须在回收站，否则 404；事务内逐条 `RemoveRefTx` 移除图标引用并物理删除记录；推送 `bookmark-purged`。
- `DELETE /api/bookmarks/trash/:id`：彻底删除单条，移除图标引用并推送 `bookmark-purged`。
- `DELETE /api/bookmarks/trash`：清空本人回收站，逐条移除图标引用后物理删除；推送 `bookmark-purged`。

### 移动 / 重排 / 定位

- `POST /api/bookmarks/move`：`ids` 与目标 `groupId`（可空=未分组）；要求全部存在且分组有效；更新分组并追加到目标组末尾排序；推送 `bookmark-moved`。
- `POST /api/bookmarks/reorder`：按提交的 `ids` 顺序重写排序（`sort_order` 写入 `index`，从 0 起）；可带 `groupId` 把书签改归到目标分组；要求全部存在；推送 `bookmark-reordered`。
- `PATCH /api/bookmarks/:id/position`：用 `beforeId` 或 `afterId` 锚点把书签放到目标分组中；以自己为锚点直接返回当前书签；锚点不存在返回 404，锚点不在目标分组返回 400；若同级间隙不足则整体重排为 `(i+1)*1024`；返回更新后的书签并推送 `bookmark-reordered`。

---

## 五、分组

分组路由前缀 `/api/bookmark-groups`。

### 新建 `POST /api/bookmark-groups`

1. 校验名称 1-64、父级（若指定须属于本人）、分组数量上限、深度不超过 `Depth`。
2. 排序值取 `max(now, 同级最大+1)`；插入后推送 `group-created`。

### 更新 `PATCH /api/bookmark-groups/:id`

1. 可改名称、父级；父级变更须防环、满足深度限制且不超过子树高度允许范围。
2. 更新 `updated_at`，推送 `group-updated`。
3. 若名称变更，调用 `sharePublish(userID)` 刷新该用户公开分享的展示数据。

### 删除 `DELETE /api/bookmark-groups/:id` / 批量 `POST /api/bookmark-groups/batch/delete`

1. 递归收集整棵子树的分组 ID；批量接口要求传入 ID 全部存在，按顶层分组处理。
2. 事务内：
   1. 子树下所有书签软删除（进回收站，**不移除图标引用**）；
   2. 删除分组记录；
   3. 调用 `bmkRevokeShareTargetsTx` 撤销 `kind=bookmark_group` 且目标在子树内的公开分享。
3. 提交后推送 `group-removed`；仅当确有书签被软删时再推 `bookmark-trashed`；若有分享被撤销再推 `shares` 主题。

### 重排 `POST /api/bookmark-groups/reorder`

1. `ids` 去重、≤`Bulk`；可指定新的 `parentID` 将整批移动到目标父级并重写同级排序。
2. 校验父级与深度，推送 `group-reordered`。

---

## 六、图标：上传、抓取与读取

### 上传 `POST /api/bookmarks/icon`

入口：`handleBmkUploadIcon`（图标限流）

1. 接收 `{data, mime}`，`data` 为 base64 data URL 或纯 base64；解码后大小不超过 `Limits.Bookmarks.MaxIconKb`（默认见配置）。
2. 嗅探真实图片类型，仅接受图片；内容写入文件库 blob。
3. 以 `bookmark_icon_preview` 引用（引用 ID 为 `用户ID:hash`）登记为当前用户预览（仅本人可用），成功返回 201 与 `{file}`（blob hash）。
4. 后续创建/更新书签时把该预览引用转为正式书签图标引用。

### 元数据抓取 `POST /api/bookmarks/fetch`

入口：`handleBmkFetch`（元数据限流：按用户/IP，每分钟 `RateLimits.BookmarkMetadataPerMinute`）

1. 校验 URL 并做 SSRF 防护：仅 http/https；解析 DNS 后拒绝私有、回环、链路本地、组播及保留网段；禁用代理；重定向最多 5 次且逐跳校验目标地址；仅超级管理员允许私网地址。
2. 抓取页面（超时取 `Bookmarks.MetadataTimeoutMs`，默认 9000ms；页面上限取 `Bookmarks.MaxPageKb`，默认 1024KB）；要求响应为 HTML 类型（或内容明显为 HTML），否则拒绝。
3. 解析 `<title>`、`og:title`、`og:description`、`twitter:description`、`og:site_name` 及图标候选（`apple-touch-icon`、`icon`、`fluid-icon`、`mask-icon` 等按评分排序），并以 `/favicon.ico` 兜底。
4. 图标抓取超时取 `Bookmarks.IconTimeoutMs`（默认 6000ms）、大小上限 `Bookmarks.MaxIconKb`（默认 512KB）；嗅探为图片（含 SVG，读取端点以严格 CSP 输出）后存入 blob，登记为预览引用，返回元数据与图标 hash。
5. 主机级抓取缓存（按 host + 是否允许私网区分）：成功 30 分钟、失败 60 分钟，最多 2000 条；并发信号量 6，同主机请求合并为单飞；TTL 可配置。
   - 边界：返回的图标只是预览，未绑定书签；未使用的预览引用由文件库延迟清理。

### 读取图标 `GET /api/bookmarks/icons/:file`

1. 校验 `file` 为 blob hash，并确认该 blob 被当前用户的任一书签引用或处于该用户的图标预览引用中，否则 404。
2. 从 blob 读取内容，响应头 `Cache-Control: private, max-age=31536000, immutable`、`X-Content-Type-Options: nosniff` 与严格 CSP；文件缺失返回 404。

### 书签图标入口

- `GET /api/bookmarks/:id/icon`：若书签已有有效图标，302 跳转到 `/api/bookmarks/icons/<hash>`；否则在后台异步触发一次抓取并立即返回 404（响应 `Cache-Control: no-store`）。已有图标的 GET 不计入图标限流。
- 前端书签窗口列表、书签编辑弹窗与搜索窗（书签匹配与最近打开书签）共用该入口：没有本地图标时按需解析，首次 404 会有限重试等待后台抓取完成，仍失败才回退为字母占位。
- `POST /api/bookmarks/:id/icon`：同步强制重新抓取目标站点图标，成功后更新书签图标引用、推送 `bookmark-icon` 并返回更新后的书签；抓取失败返回 404 且保留旧图标（旧图标有效时仍按缓存/重抓逻辑处理）。

---

## 七、导入与导出细节

### 导入 `POST /api/bookmarks/import`

入口：`handleBmkImport`（请求体上限 20MB）

1. 接受 JSON 字符串或 `text/html` 请求体（也兼容 JSON 对象字段 `html`/`content`/`data`/`text` 及 `text/plain`）；解析 Netscape HTML 书签格式。
2. 解析分组层级；超过 `Depth` 的层级被压平/截断到允许深度；非法 URL 跳过并计入 `skipped`。
3. 复用已存在的同名同父分组；同一分组内 URL 去重；创建新分组与书签。解析 HTML 内的 data URI 图标（校验大小与图片类型）存 blob 并在事务内建立引用。
4. 配额预检（书签数、分组数），不足则拒绝；事务内插入并建引用；提交后推送 `bookmarks-imported`。
5. 返回 `{groups, bookmarks, skipped}`。

---

## 八、搜索历史

路由前缀 `/api/search/bookmark-history`，要求登录。

- `GET`：`limit` 默认 20、上限 `Limits.Search.History`；只返回仍存在（未删除）的书签记录，按最近访问时间倒序。
- `POST`：校验目标书签属于本人；按书签 upsert 历史并裁剪到上限；推送 `search` 主题 `bookmark-history`；返回 204。
- `DELETE`：清空本人书签历史，推送 `bookmark-history-cleared`。

---

## 九、失败、回滚与边界

- 所有写操作在事务中完成，任一步失败整体回滚；提交后推送失败不影响已提交结果。
- 回收站机制：分组删除只把书签软删，图标引用保留到彻底删除/清空时才移除。
- 删除分组会撤销相关公开分享；批量删除/恢复要求所有 ID 均符合状态，否则整批 404。
- 元数据抓取含 SSRF 校验、逐跳重定向检查、体积/超时限制；失败结果会缓存 60 分钟。
- 图标 blob 生命周期由引用计数 + 延迟清理任务管理；预览引用未转为正式引用会被回收。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：书签、分组、回收站、图标、导入导出与搜索历史 | — |
| 2027-01-02 | 说明搜索窗书签图标共用按需解析入口 | — |
