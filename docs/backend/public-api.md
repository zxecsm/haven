# 公开 API · 后端逻辑

对应源码：`backend/internal/httpapi/publicapi.go`、`publicapi_favicon.go`、`publicapi_wallpapers.go`、`favicon_cache.go`，
以及 `backend/internal/httpapi/wallpapers_service.go`（公开壁纸查询）、`backend/internal/config/config.go`（配置默认值与校验）。

接口字段见 `docs/API.md`。本模块提供无需登录的只读公开接口：网站图标抓取与公开壁纸。
公开分享的公开访问端 `/api/public/shares/*` 属于分享模块，见 `docs/backend/shares.md`；它不在本模块的 API Key 与独立限流之下，但仍会获得下文的公开 API 公共响应头与 `OPTIONS` 处理。

---

## 一、通用行为

### 1. 路由与公共响应头

- 本模块路由注册在 `/api/public` 分组下：`GET /favicon`、`GET /wallpapers/random`、`GET /wallpapers/:id/file`；均为 GET，不要求登录。
- 全局中间件 `PublicAPIHeadersMiddleware` 对所有路径为 `/api/public` 或其子路径的请求（含未匹配路由）设置：
  - `Access-Control-Allow-Origin: *`
  - `Access-Control-Allow-Methods: GET, OPTIONS`
  - `Access-Control-Allow-Headers: Authorization, X-API-Key`
  - `Cross-Origin-Resource-Policy: cross-origin`
  - `X-Robots-Tag: noindex`
  - `Referrer-Policy: no-referrer`
- 若请求方法为 `OPTIONS`，设置上述响应头后直接返回 204 并中止，不进入任何业务处理器。
- 仅有 `/api/public/favicon`、`/api/public/wallpapers` 及 `/api/public/wallpapers/*` 跳过全局 `/api` 兜底限流，改由本模块独立限流器计数；其他 `/api/public*` 路径不享受该豁免。
- 通过功能开关、限流与鉴权后的响应会再次写入同一组公开响应头。

### 2. 配置与功能开关

- 配置项 `PublicAPI` 默认值：`enabled=false`、`tokenHash=""`、`tokenPrefix=""`、`allowAnonymous=false`、`rateLimitPerMinute=60`、`randomWallpaper=true`、`favicon=true`。
- 配置由管理后台热更新（见 `admin.md`）；每次请求读取当前配置快照。
- 每个业务路由先经过功能校验：
  - `GET /favicon` 要求 `enabled=true` 且 `favicon=true`；
  - `GET /wallpapers/random` 与 `GET /wallpapers/:id/file` 都要求 `enabled=true` 且 `randomWallpaper=true`（关闭随机壁纸开关会同时禁用按 ID 读取公开壁纸）。
- 不满足时返回 404「接口不存在」，在限流与鉴权之前返回，不消耗配额。
- `rateLimitPerMinute` 配置范围 1-6000（`config.Validate` 校验）；超出保存配置时校验失败。

### 3. 独立限流

- 三个公开 API 路由共用同一个独立限流器实例，固定 60 秒窗口计数。
- 桶键：
  - 请求携带的 Token 校验有效时，按 `token:<tokenHash>` 计数；同一 Key 的所有调用方共享同一桶。
  - 未携带、携带无效 Token 或 `tokenHash` 为空时，按 `ip:<客户端IP>` 计数；IP 解析遵循全局可信代理规则。
  - 即使 `allowAnonymous=true`，携带有效 Token 时仍使用 Token 桶。
- 处理顺序为：功能开关 → 提取并预校验 Token → 限流 → （关闭匿名时）鉴权 → 业务处理器。
  - 无效 Token 与匿名请求都计入 IP 桶，先限流再拒绝，避免通过暴力尝试 Key 绕过限流。
- 每次尝试都会先自增计数再判断；超过上限返回 429，problem code `PUBLIC_API_RATE_LIMIT`，标题「请求过于频繁」，并设置 `Retry-After`（剩余窗口向上取整秒，最少 1）。
- 桶表维护：
  - 每个键记录计数与 `resetAt = 首次请求时间 + 60s`，窗口过期后下一次请求重新开桶；
  - 桶数量上限 10000；常规清理最多每 60 秒一次，清理所有过期桶；若清理后仍超过上限，按 `resetAt` 升序淘汰到 80%（8000）水位；
  - 桶数量超过上限时后续请求也会触发清理，直到回落到上限内。
- 限流状态仅保存在当前进程内存中，重启清空，多实例不共享。

### 4. Token 提取与鉴权

- Token 提取按优先级取第一个非空来源：
  1. `Authorization` 请求头：前缀 `Bearer `（不区分大小写）后的内容去首尾空白；该头匹配 `Bearer ` 前缀时即使内容为空也不再回退其他来源；
  2. `X-API-Key` 请求头去首尾空白；
  3. 查询参数 `key` 去首尾空白。
- 校验方式：对提供的 Token 计算 SHA-256 十六进制摘要，与配置中的 `tokenHash` 做常量时间比较；任一方为空或长度不一致均视为无效。
- 当 `allowAnonymous=false` 时，限流后依次校验：
  - `tokenHash` 为空 → 401，code `PUBLIC_API_AUTH`，标题「公开接口尚未配置 API Key」；
  - 未提供 Token → 401，code `PUBLIC_API_AUTH`，标题「需要 API Key」；
  - Token 不匹配 → 401，code `PUBLIC_API_AUTH`，标题「API Key 不正确」。
- 当 `allowAnonymous=true` 时跳过上述 401 校验，没有 Token 或 Token 错误也可访问；但错误 Token 仍按 IP 桶限流。
- Token 轮换由管理后台执行，保存后下一次请求即按新哈希校验，旧 Token 立即失效。
- 缓存范围 `cacheScope`：`allowAnonymous=true` 时为 `public`，否则为 `private`；用于公开 API 的 `Cache-Control`，避免需要 Key 的资源被共享缓存绕过鉴权。

---

## 二、网站图标 `GET /favicon`

### 1. 参数校验

- `url` 必填且查询参数中只能出现一次；去首尾空白后长度 1-2048；缺失或重复返回 400。
- `format` 可选，只能出现一次，取值 `image`（默认）或 `json`；非法值返回 400。
- 上述校验在功能开关与限流/鉴权之后进行。

### 2. URL 规范化与安全限制

1. 去首尾空白；识别 `scheme://` 形式的协议前缀（不区分大小写）。
2. 无协议前缀且以 `/` 或 `.` 开头 → 400「url 需要是完整网址或域名，例如 https://example.com」。
3. 无协议前缀时自动补 `https://`；有协议前缀时保持原协议，但随后只接受 `http`/`https`。
4. 通过 `bmkParseHTTPURL` 校验并规范化：拒绝非 http/https、URL 内账号密码、缺少主机名；主机名做小写与 IDNA 规范化，去掉默认端口（http 80 / https 443）并规范化路径点段。
5. 无原始协议前缀时要求规范化后的主机名包含 `.`，否则返回同一 400。
6. 私网访问阻断：拒绝 `localhost`、`.localhost` 与命中内置拦截规则的 IP 字面量；后续抓取（含重定向与 DNS 解析）继续以“禁止私网”模式校验目标地址，命中时返回 400「目标地址不允许访问」。
7. 抓取复用书签元数据抓取链路（页面与图标大小上限、超时、仅 HTML 等规则见 `bookmarks.md`）；公开图标抓取传 `SkipIconStore=true`，只取原始图标数据，不写入共享资源库 blob。

### 3. 缓存与并发

- 缓存目录为 `<CacheDir>/favicons`；缓存键为小写后的 `host`（含非默认端口），文件名使用该键的 SHA-256 摘要。
- 图标缓存文件为 `.img`，失败标记为 `.miss`。
- 图标 TTL 取书签配置 `bookmarks.faviconCacheDays`（默认 7 天）；单图标大小上限取 `bookmarks.maxIconKb`（默认 512KB）；失败标记 TTL 固定 60 秒。
- 读取图标缓存时会校验文件大小、过期时间并按内容嗅探图片 MIME；损坏、过期、大小非法或嗅探为 SVG 的缓存文件会被删除并视为未命中。
- 命中图标缓存直接使用缓存的字节和嗅探出的 MIME，不访问外网。
- 若存在 60 秒内的 `.miss` 标记，直接返回 404「暂时没有找到网站图标，请稍后重试」。
- 未命中时按 `缓存目录 + host` 做进程内 singleflight 合并：同一主机的并发请求只有一个发起抓取，其余等待同一结果；完成后移除合并项。
- 外网抓取使用全局信号量限制同时最多 8 个抓取任务；等待 singleflight 的请求不占用抓取名额。
- 抓取使用后台 `context.Background()`，不随请求取消而中止；客户端断开后请求处理器仍会等待抓取结束或超时。

### 4. 抓取结果处理

1. 抓取页面并解析图标候选；页面或单个候选图标失败按书签抓取规则处理，候选全部失败时视为没有图标。
2. 抓取到但无图标数据、MIME 为空或 MIME 为 `image/svg+xml` → 写入 `.miss`，返回 404「没有找到网站图标」。
3. 抓取返回业务错误且 HTTP 状态 `<500` → 写入 `.miss` 并把该错误返回当前请求；之后 60 秒内同一主机直接返回 404「暂时没有找到网站图标，请稍后重试」。
4. 抓取返回 `>=500` 错误 → 不写入 `.miss`，直接返回错误。
5. 成功时先写临时文件再原子重命名覆盖 `.img`，并删除同主机的 `.miss`；缓存写入失败被忽略，仍返回本次抓取到的图标。
6. 每次写入 `.img` 或 `.miss` 后尝试调度缓存清扫；清扫为异步执行，全局最多每 10 分钟触发一次。
7. 清扫规则：删除过期或大小非法的 `.img`（仅检查 mtime、空文件与大小上限，不嗅探内容）、超过 60 秒的 `.miss`；图标按 mtime 从旧到新淘汰，使图标文件数 ≤1000、图标总字节 ≤64MB；失败标记保留最近 ≤1000 个。

### 5. 响应

- `format=json`：
  - 设置 `Cache-Control: <cacheScope>, max-age=3600`；
  - 返回 `{ mime, dataUrl }`，`dataUrl` 为 `data:<mime>;base64,<标准 Base64>`。
- `format=image`（默认）：
  - 设置 `Cache-Control: <cacheScope>, max-age=604800`；
  - 设置 `X-Content-Type-Options: nosniff` 与 `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'`；
  - `Content-Type` 为嗅探/缓存的图标 MIME，状态 200 并直接写出二进制数据。
- 失败边界：参数错误 400；URL 被安全规则拒绝 400；无图标或命中失败缓存 404；限流 429；关闭匿名且 Key 缺失/错误 401。抓取缓存的写失败不会导致响应失败。

---

## 三、公开壁纸

### 1. 随机公开壁纸 `GET /wallpapers/random`

1. 校验 `type`（可选，取查询参数第一个值）：只能是 `desktop` 或 `mobile`，否则 400。
2. 校验 `format`（可选，取第一个值）：只能是 `image`（默认）或 `json`，否则 400。
3. 从数据库随机取一条 `visibility='public'` 且 `deleted_at IS NULL` 的壁纸；指定 `type` 时附加类型过滤；使用 `ORDER BY RANDOM() LIMIT 1`。
4. 没有结果返回 404「还没有公开壁纸」。
5. `format=image`：以上述随机结果的 ID 再走一次公开壁纸文件查询并直接流式返回文件；设置 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`，内容类型按 blob 嗅探，缺失回退 `image/jpeg`。
   - 若随机选中后文件已删除/不可读，返回 404「壁纸不存在」，不会重试抽取其他壁纸。
6. `format=json`：设置 `Cache-Control: no-store`，返回 `{ id, title, type, width, height, size, url }`，其中 `url` 固定为 `/api/public/wallpapers/<id>/file`；不包含所有者、可见性、收藏、时间等私有字段。
   - JSON 路径不打开也不校验 blob 文件是否存在。

### 2. 公开壁纸原图 `GET /wallpapers/:id/file`

1. 校验路径参数 `id` 为 ULID，否则返回 400「壁纸 ID 不正确」。
2. 按 ID 查询 `deleted_at IS NULL` 的壁纸；不存在、`visibility` 不是 `public`，或 `path` 不是合法 blob 哈希时统一返回 404「壁纸不存在」。
3. 解析 blob 路径并按内容嗅探 MIME；嗅探失败依次回退到 `library_blob` 记录的 MIME，仍为空时使用 `image/jpeg`。
4. 打开文件失败返回 404「壁纸不存在」。
5. 设置 `Cache-Control: <cacheScope>, max-age=300, stale-while-revalidate=60`、`ETag` 与 `X-Content-Type-Options: nosniff`，通过 `http.ServeContent` 流式返回文件（支持 Range 与基于修改时间的条件请求）。壁纸可能被改为私有或删除，因此使用可重新验证的短缓存而不是 `immutable`。
6. 只允许读取公开且未删除的壁纸；私有壁纸即使知道 ID 也返回 404。

---

## 四、失败与边界汇总

- 功能关闭（总开关或对应功能开关）统一在限流与鉴权之前返回 404「接口不存在」，不泄露 Key 配置状态，也不消耗配额。
- 独立限流在鉴权之前；无效 Key 与匿名请求按 IP 共用配额，有效 Key 按 Token 哈希共用配额，三个公开接口共用同一个限流器。
- `Retry-After` 始终为向上取整的秒数且至少 1；限流桶只在本进程内存中维护，不跨实例共享。
- 关闭匿名访问时，带缓存的公开响应（favicon 与公开壁纸原图）都标记 `Cache-Control: private`；开启匿名时为 `public`。随机壁纸接口固定 `no-store`，不受缓存范围影响。
- favicon 抓取不写资源库 blob；失败缓存会改变后续请求的错误：首次可能返回具体 4xx 错误（如「目标不是网页」），60 秒内同一主机变为 404「暂时没有找到网站图标，请稍后重试」。
- favicon 抓取不随客户端断开取消，并发上限与 singleflight 均为进程级；缓存清理最多每 10 分钟调度一次且不阻塞响应。
- 公开壁纸 `format=json` 只读数据库，不校验文件可读；`format=image` 与 `/wallpapers/:id/file` 在文件不可读时返回 404。
- 公开 API 自身不做写操作、不广播实时事件、不产生通知或后台业务任务；唯一写入副作用是 favicon 磁盘缓存及清扫。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：公共响应头与 OPTIONS、功能开关、独立限流与 API Key 鉴权、favicon 抓取缓存并发、公开壁纸随机与文件读取 | — |
