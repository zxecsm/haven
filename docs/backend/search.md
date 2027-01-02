# 全局搜索入口（搜索引擎与搜索历史）· 后端逻辑

对应源码：`backend/internal/httpapi/search.go`、`search_service.go`、`search_icons.go`
（图标存储与抓取复用 `bookmark_icons.go` / `bookmark_meta.go` 与 `internal/library` blob 库。）

接口字段见 `docs/API.md`。这里的 `/api/search` 是**用户自定义搜索引擎 + 搜索历史**管理，不包含跨模块内容聚合搜索。

---

## 一、通用约定

- 所有路由都在 `/api/search` 下，要求登录；数据按 `user_id` 隔离。
- 同一用户的写操作（建/改/删引擎、设当前、写历史）通过按用户的内存锁串行执行。
- 数量上限来自配置 `Limits.Search`：`Engines`（默认 20，上限 200）、`History`（默认 100，上限 1000）；搜索窗会一次拉全量引擎与历史并在前端过滤。
- 每次成功写操作通过实时通道推送 `search` 主题事件，供多端同步：
  `engines`（含列表与当前引擎）、`current-engine`、`history`、`history-cleared`。
- 图标不直接存在引擎表里，`icon` 字段存 blob 库的内容哈希（64 位小写 hex）。
  用户上传/抓取图标时先建一个临时引用 `bookmark_icon_preview`（所有权 `userId:hash`），
  保存引擎时才转成正式引用 `search_engine_icon`；未被引用的预览由清理任务回收。
- 图标上传/抓取接口共用限流：每用户（或 IP）60 秒内最多 `RateLimits.SearchIconPerMinute` 次（默认 20）。

---

## 二、搜索引擎

### 列表 `GET /api/search/engines`

入口：`handleSearchEngines` → `searchEngines`

1. 读取当前用户的全部引擎，按 `sort_order`、`created_at`、`id` 排序。
2. 懒初始化：如果一个引擎都没有，创建一个默认引擎 Bing
   （字母 `B`、颜色 `#0aa1e0`、地址 `https://www.bing.com/search?q={query}`），并设为当前。
3. 读取当前引擎偏好；为空或指向已不存在的引擎时，回退为列表中第一个并写回偏好。
4. 返回引擎列表、`currentEngineId` 与 `limits: { engines, history }`。
   - 副作用：仅首次访问或偏好失效时写库；不推送事件。

### 新建 `POST /api/search/engines`

入口：`handleSearchCreateEngine` → `searchCreateEngine`

1. 校验：
   - `name` 必填，去首尾空白后 1-40 字符（超过 40 直接 400「名称过长」）；
   - `letter` 可选，去空白后 0-3 字符（超过直接 400）；`color` 可选，`#RRGGBB` 格式；`url` 必填 1-2048 字符；`icon` 可选 ≤80 字符。
2. 地址校验：把模板中的 `{query}` / `%s` 替换成示例词 `haven` 后按 HTTP(S) URL 解析，不合法则报错；保存原始模板。
3. 规范化：`letter` 为空取名称首字符（仍为空用 `?`）；`color` 非法回退默认色。
4. 在用户锁中开事务：
   1. 数量检查：已有引擎数 ≥ `Engines` 上限（最少按 1）返回 400。
   2. 插入引擎，`sort_order = 当前最大值 + 1024`。
   3. 有 `icon` 时建立正式引用 `search_engine_icon`，并删除该用户的预览引用 `bookmark_icon_preview`。
   4. 如果用户还没有当前引擎偏好，把新引擎设为当前。
5. 推送 `engines` 事件，返回 201 和新引擎。

### 修改 `PATCH /api/search/engines/:id`

入口：`handleSearchUpdateEngine` → `searchUpdateEngine`

1. 校验：至少提供 `name/letter/color/url/icon` 之一或 `expectedUpdatedAt`，否则 400；
   字段规则同新建。`expectedUpdatedAt` 为正数时做乐观并发校验。
2. 在用户锁中开事务：
   1. 按 `id + user_id` 查引擎，不存在返回 404。
   2. `expectedUpdatedAt > 0` 且与当前 `updated_at` 不同 → 409 `SEARCH_ENGINE_CONFLICT`。
   3. 只更新请求中出现的字段；`name` 或 `letter` 变化时重算字母；`color` 非法值回退默认色。
   4. `icon` 变化时：清掉旧图标正式引用；有新值则建立新引用并清理对应预览引用。
3. 推送 `engines`，返回更新后的引擎。

### 删除 `DELETE /api/search/engines/:id`

入口：`handleSearchDeleteEngine` → `searchDeleteEngine`

1. 在用户锁中开事务：
   1. 数量检查：只剩一个引擎时返回 400（至少保留一个）。
   2. 查归属，不存在返回 404；带 `expectedUpdatedAt` 且不匹配返回 409。
   3. 删除引擎行并移除其图标正式引用（blob 本体留给清理任务回收）。
   4. 如果删的是当前引擎（或偏好为空），把偏好改成剩余列表的第一个；无剩余则清空。
2. 推送 `engines`，返回 204。

### 设为当前 `PUT /api/search/current-engine`

入口：`handleSearchSetCurrentEngine` → `searchSetCurrentEngine`

1. `engineId` 必须是合法 ULID 且属于当前用户，否则 404。
2. 更新偏好记录。
3. 推送 `current-engine`，返回 `{engineId}`。

---

## 三、搜索引擎图标

### 上传 `POST /api/search/icons`

入口：`handleSearchUploadIcon` → `searchUploadIcon`

1. 解析 base64 图标数据与 MIME；空数据 400。
2. 大小不超过 `Bookmarks.MaxIconKb`。
3. 调用 `bmkSaveIconBuffer` 校验图片格式并存入 blob 库。
4. 为当前用户建立预览引用 `bookmark_icon_preview`。
5. 返回 201 `{file: 哈希}`；之后创建/修改引擎时把该哈希作为 `icon` 传入即可转正。

### 抓取网站图标 `POST /api/search/icons/fetch`

入口：`handleSearchFetchIcon` → `searchFetchIcon`

1. `url` 必填 1-2048 字符；把地址模板转成示例 URL 后取出主机名。
2. 判断是否允许访问内网/私有地址（由用户权限/配置决定），调用 `bmkFetchHostIcon` 抓取网站图标并存入 blob 库；
   未抓到返回 404“没有获取到网站图标，可以手动上传”。
3. 建立预览引用。
4. 读取图标内容，返回 `{file, preview: "data:<mime>;base64,..."}`（MIME 缺失回退 `image/png`）。

### 读取图标 `GET /api/search/icons/:file`

入口：`handleSearchServeIcon`

1. 校验 `file` 是合法 blob 哈希，否则 400。
2. 只允许读取当前用户**已保存引擎**正在使用的图标（必须存在 `search_engine.icon = file` 且属于本人），
   预览引用不可直接读取；否则 404。
3. 读取 blob 返回图片，带长期缓存头（`private, max-age=31536000, immutable`）、`nosniff` 与限制型 CSP。

---

## 四、搜索历史

### 记录 `POST /api/search/history`

入口：`handleSearchHistoryRecord` → `searchRecordHistory`

1. 校验输入：
   - `query` 必填，去空白后 1-2048 字符；
   - `engineId` 可选 ULID；`kind` 默认 `search`，只能是 `search` 或 `url`；
   - `kind=search` 时 query 按 200 字符截断，截断后为空报错。
2. `kind=url`：把 query 解析并规范化成 URL，以规范化结果作为记录内容，不关联引擎。
3. `kind=search`：
   - 引擎优先级：请求指定且属于本人 → 当前偏好引擎 → 没有就触发一次懒初始化得到默认引擎 → 仍无则 400。
4. 写入历史：按 `(user_id, query)` 去重，存在则更新引擎信息与时间，不存在则插入。
5. 裁剪：只保留最近 `History` 条（按搜索时间倒序）。
6. 推送 `history`（若触发了懒初始化还会推 `engines`），返回 204。

> 搜索窗口会对本地过滤后的历史查询按相关度排序（完全匹配 100 / 前缀 70 / 包含 35，多关键词全部命中），同分保持最近使用顺序。

### 列表 `GET /api/search/history`

入口：`handleSearchHistoryList` → `searchHistory`

1. 拒绝重复的 `query` 查询参数。
2. `limit` 默认 50，必须在 1 到 `History` 上限之间。
3. 按时间倒序返回 `{items}`（含 `id/query/engineId/engineName/kind/time`）。

### 清空 `DELETE /api/search/history`

入口：`handleSearchHistoryClear` → `searchClearHistory`

删除当前用户全部历史，推送 `history-cleared`，返回 204。

---

## 五、后台与配置

- 预览引用与未被引擎引用的 blob 由 blob 库清理任务按宽限期回收（见 `library.md`）。
- 配置：`Limits.Search.Engines`、`Limits.Search.History`、`RateLimits.SearchIconPerMinute`、
  `Bookmarks.MaxIconKb`。
- 图标抓取的 SSRF 防护复用书签模块的私有地址判断与抓取器（详见 `bookmarks.md`）。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理搜索引擎、图标与搜索历史后端逻辑 | — |
| 2027-01-02 | 补充搜索引擎与搜索历史的配置上限 | — |
