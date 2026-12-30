# 公开分享 · 后端逻辑

对应源码：`backend/internal/httpapi/shares.go`、`shares_public.go`、`shares_service.go`、`shares_music.go`、`shares_repo.go`。

接口字段见 `docs/API.md`。分享是登录用户为「文件/目录、笔记、笔记分类、书签分组、歌单」生成的无状态公开链接，
支持可选的访问密码与过期时间；公开访问端位于 `/api/public/shares`，不要求登录（保存操作除外）。
分享记录采用软撤销（`revoked_at`），由后台维护任务延迟物理清理。

---

## 一、通用约定

### 1. 分享类型与目标

- 创建类型 `kind`：`file`、`note`、`bookmark_group`、`playlist`、`notebook`。
- 文件类创建时自动解析目标：实际为目录则存储为 `dir`，普通文件存储为 `file`；不能分享根目录 `/`。
- 目标必须存在且属于当前用户；文件类目标会解析真实路径，拒绝 `.haven` 内部目录与越出用户根目录的符号链接。
- 列表筛选 `kind=file` 同时匹配 `file`/`dir`；`kinds` 逗号分隔可指定多个（含 `dir`）。

### 2. 字段与配额

- `target` 去空白后 1-2048 字符；
- `expiresHours`：整数，创建/更新时 `1..(24 * MaxExpireDays)`（默认上限 365 天）；`null` 表示永久/清除过期；
- `password`：≤128 字符，非空时至少 4 字符，存储为哈希；
- `allowPrivateTracks`：布尔，仅对歌单分享生效；
- 月度创建配额 `Shares.MonthlyLimit`（默认 100，0 表示不限）；按自然月统计该用户创建的分享数（含已撤销/已过期）；
- 批量撤销 `ids` 1..`Limits.Bulk`（默认 5000），去重。

### 3. 状态与实时事件

- 列表只返回 `revoked_at IS NULL` 的分享；已过期但尚未被清理的任务仍可能出现在列表中。
- 分享增删改、清理以及目标（歌单/书签分组等）变更后，向所属用户推送 `shares` 主题 `{type:"shares"}`。
- 列表响应中的标题为实时标题：笔记/笔记分类/书签分组/歌单被改名后返回新名称，歌单/笔记删除后回退到创建时保存的标题。

### 4. 后台清理

维护任务在启动时执行一次、之后每 24 小时执行 `shareCleanupRevokedShares`：

1. 物理删除「已撤销且创建时间早于本月 1 日」的分享记录；
2. 物理删除「未撤销、已过期且 `expires_at <= now - Retention.RevokedShareDays`（默认 30 天）」的记录；
3. 对受影响用户推送 `shares` 主题刷新列表。

---

## 二、登录端路由（`/api/shares`，需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/api/shares` | 列表（支持类型过滤、页码/游标分页） |
| GET | `/api/shares/limits` | 当前额度与规则（`maxExpireDays`、`monthlyUsed`、`monthlyLimit`、`passwordMinLength`） |
| POST | `/api/shares` | 创建分享 |
| DELETE | `/api/shares/batch` | 批量撤销 |
| PATCH | `/api/shares/:id` | 修改密码/有效期/私密歌曲开关 |
| DELETE | `/api/shares/:id` | 撤销单个分享 |

### 列表 `GET /api/shares`

1. 查询参数：`kind`（单个创建类型）或 `kinds`（逗号分隔，支持 `dir`）；`page`（默认 1）；`pageSize`（默认 20，上限 100）或 `limit` 覆盖；`cursor`（≤4096）。
2. 按 `created_at DESC, id DESC` 排序；游标分页用 `(created_at, id)` 键集，游标绑定类型筛选 scope，不匹配或非法返回 `CURSOR_INVALID`。
3. 返回 `items`、`total`、`page`、`pageSize`、`nextCursor` 以及 `monthly`（本月已用/上限）。

### 创建 `POST /api/shares`

入口：`handleShareCreate` → `parseShareCreateInput` → `shareCreate`

1. 校验 `kind`、`target`、`expiresHours`、`password`、`allowPrivateTracks`。
2. 按类型解析目标并确定标题：
   - 文件/目录：解析真实路径，校验可分享路径；目录记录为 `dir`，标题取末级名称；
   - 笔记：必须存在；标题为空时记「无标题笔记」；
   - 书签分组/歌单/笔记分类：必须属于本人且存在。
3. 校验有效期（不超过 `Limits.Shares.MaxExpireDays`）与密码规则；生成随机 token 与密码哈希。
4. 事务内检查月度配额（达到上限返回 400），插入 `share` 记录（`expiresAt = now + expiresHours*3600000`）。
5. 推送 `shares` 主题，返回 201 与分享视图（`url` 为 `/s/<token>`）。
   - 边界：`expiresHours` 未传为永久；传 `null` 等同于不设置。

### 更新 `PATCH /api/shares/:id`

入口：`handleShareUpdate` → `parseShareUpdateInput` → `shareUpdate`

1. 校验 ID 属于本人；只处理出现的字段。
2. 密码：传入非空时校验长度并更新哈希；传空字符串清除密码；未传保持不变。
3. 有效期：传 `null` 改为永久；传整数按当前时间重新计算；若分享原本已过期且更新后仍处于过期状态则 400；若已过期且改为有效/永久则**换发新 token**，旧链接不会重新生效。
4. `allowPrivateTracks` 仅对 `kind=playlist` 生效。
5. 更新后推送 `shares` 主题并返回最新视图。
   - 边界：改密码不会使已签发的解锁 Cookie 继续有效（Cookie HMAC 绑定 `passwordHash`）。

### 撤销 `DELETE /api/shares/:id` / 批量 `DELETE /api/shares/batch`

- 单条：将本人未撤销的分享置 `revoked_at = now`；不存在或已撤销返回 404；推送 `shares`。
- 批量：单事务逐条软撤销，忽略不存在/已撤销的 ID；返回 `{revoked}` 为实际命中数；有变更才推送 `shares`。

---

## 三、公开访问端（`/api/public/shares`）

### 通用中间件与鉴权

- 所有公开分享路由移除 CORS 响应头并设置 `Cross-Origin-Resource-Policy: same-origin`；JSON 响应设置 `Cache-Control: no-store`、`X-Robots-Tag: noindex`。
- 解锁限流：按 `token:IP` 每分钟 `RateLimits.ShareUnlockPerMinute`（默认 10）次，**仅失败计数**（`skipSuccessful`）；GET 且无 `X-Share-Password` 请求头时跳过限流检查。
- 密码校验：`shareResolve` 校验 token 存在、未过期、所属用户为 active 状态，否则 404；需要密码时依次接受 `X-Share-Password` 请求头或解锁 Cookie `haven_share_<token>`（HMAC-SHA256(secret, token + ":" + passwordHash) 编码，HttpOnly、SameSite=Lax、Path 限定到该分享路径、12 小时有效；未配置密钥时不签发也不认可 Cookie）。
  - 解锁 Cookie 使用独立配置项 `shareUnlockSecret`（32-256 字符，默认随机生成，空值启动时自动补齐）签名，不随 `secretKeys.keys` 加密密钥环轮换，避免轮换加密主密钥后访客被要求重新输入分享密码。
  - 校验解锁 Cookie 时依次尝试 `shareUnlockSecret` 与旧版本使用过的 `secretKeys.keys` 兼容密钥列表，命中任一即视为有效；新签发的 Cookie 始终只使用 `shareUnlockSecret`。
- 密码错误返回 401 `SHARE_PASSWORD`。成功以密码访问视图后服务端会种下解锁 Cookie。
- 分享密码风控（`shareGuard`）：按分享 token（区分大小写）累计密码错误次数，与 `Security.LoginCaptchaEnabled` 总开关和登录验证码共用阈值/窗口/时长（默认 15 分钟内输错 5 次后标记，标记持续到最后一次失败后 30 分钟，解锁成功清除）。标记期内：
  - `POST /:token/unlock` 请求体需额外携带 `captchaId`/`captchaPoints`；缺少 → 401 `SHARE_CAPTCHA_REQUIRED`，错误/过期/已用 → 401 `SHARE_CAPTCHA_INVALID`（验证码一次性消耗，不计密码失败）；
  - 通过验证码后密码仍错误则继续累计失败并返回 `SHARE_PASSWORD`；正确则清除标记并种 Cookie；
  - 通过 `X-Share-Password` 请求头访问其它公开接口时同样需要先完成验证码，但请求头无法携带验证码，因此返回 `SHARE_CAPTCHA_REQUIRED`，应改用 `unlock` 获取 Cookie。
- 公开视图响应会记录 `views + 1` 与 `last_access_at`（目录仅在第 1 页无子路径无游标时计一次）；下载会记录 `downloads + 1`。
- 媒体/头像缓存头：有密码 `private, no-store`，无密码 `private, no-cache`；公开文件下载无密码时允许 `Access-Control-Allow-Origin: *` 与 `public, max-age=60`，有密码则禁止跨域且不缓存。

### 公开路由总览

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/:token` | 分享主视图（按类型返回不同内容） |
| POST | `/:token/unlock` | 提交 `{password, captchaId?, captchaPoints?}` 解锁并返回主视图、种 Cookie |
| GET | `/:token/owner/avatar` | 分享者头像缩略图 |
| GET | `/:token/notebook/children` | 分享笔记分类下的懒加载树 |
| GET | `/:token/notebook/notes/:noteId` | 分享分类内单篇笔记 |
| GET | `/:token/bookmarks` | 分享书签分组内的书签分页 |
| GET | `/:token/icon/:bookmarkId` | 分享书签图标 |
| GET | `/:token/download` | 文件/目录内文件下载 |
| GET | `/:token/lyrics/:trackId` | 分享歌单内歌词 |
| GET | `/:token/stream/:trackId` | 音频流 |
| GET | `/:token/video/:trackId` | MV 视频流 |
| GET | `/:token/cover/:trackId` | 歌曲封面（可带 `size` 取缩略图） |
| POST | `/:token/save` | 保存到当前登录用户的空间（**需登录**） |

### 主视图 `GET /:token` 与 `POST /:token/unlock`

- 支持查询参数：`path`（目录内相对路径，≤2048）、`page`（≥1）、`pageSize`/`limit`（1-200，默认 100）、`cursor`、`showHidden=0|1`。
- 文件分享：校验文件仍存在且可分享；返回基础信息 + `path=""`、空 `entries`。
- 目录分享：分页列出分享根或其子目录；每项转换为相对分享根的 `relPath`；越界/越出分享根返回 404；`showHidden` 控制是否显示隐藏项。
- 笔记：返回笔记标题、Markdown 正文、标签、更新时间。
- 笔记分类：返回分类信息（`id/name/updatedAt`）。
- 书签分组：返回分组本身、整棵子分组列表与书签总数（书签明细分页由 `/bookmarks` 提供）。
- 歌单：返回歌单信息与曲目列表；若 `allowPrivateTracks` 为 false，则只列出 `visibility='public'` 的歌曲；为 true 时也列出歌单主的私有歌曲。
- 解锁接口要求请求体 `password`（≤128），触发分享密码风控时还需 `captchaId`/`captchaPoints`；校验通过后以默认分页返回主视图并种解锁 Cookie。前端在解锁被 `SHARE_CAPTCHA_REQUIRED` 拦截后弹出可复用的 `CaptchaDialog`，验证通过后携带验证码重试。
- 响应基础字段：`share`（类型、实时标题、创建/过期时间、是否设密码）、`owner`（显示名、用户名、头像 URL）、`viewerIsOwner`。

### 笔记分类 / 书签分组 / 歌单子接口

- **笔记树** `GET /:token/notebook/children`：参数 `folderId`（可选 ULID，可为分类 ID 或笔记 ID）、`cursor`；不带 `folderId` 时列出分享根分类；若指定分类必须是分享子树的节点，若指定笔记必须其自身及祖先都属于分享子树（防止脏数据越界）；返回懒加载子节点。
- **单篇笔记** `GET /:token/notebook/notes/:noteId`：笔记必须属于分享分类子树；返回笔记详情。需要密码且未解锁时返回 401。
- **书签分页** `GET /:token/bookmarks`：`page` 默认 1，`pageSize`/`limit` 1-200 默认 50，`cursor`；聚合分享分组整棵子树内未删除书签，按 `sort_order ASC, updated_at DESC, id DESC` 排序；游标绑定 `public:bookmarks:<shareId>`；返回图标 URL。
- **书签图标** `GET /:token/icon/:bookmarkId`：书签必须属于分享分组子树且图标为 blob hash；返回图片（`private, max-age=86400`、`nosniff`、CSP）。
- **歌词/音频/视频/封面**：
  - 曲目必须是分享歌单内且对当前分享可见（遵循 `allowPrivateTracks`）；
  - 歌词返回 `{lyrics}`；音频为原文件流；视频仅当存在 MV；封面可用 `size` 生成缩略图，失败回退原图；
  - 需要密码且未解锁返回 401；媒体响应遵循上述缓存头。

### 文件下载 `GET /:token/download`

1. 参数：`path`（目录分享必传，文件分享不得传，否则 400）、`inline=1`（可选，内联而非附件）。
2. 校验分享类型为 `file`/`dir`、密码/解锁状态、目录分享路径在分享根内且目标为普通文件（不是目录/符号链接越界）。
3. 成功记一次下载计数，返回文件流；文件名取目标末级名称；响应 `nosniff` 与按是否设密码区分的 CORS/缓存头。

### 保存到自己的空间 `POST /:token/save`

入口：`handlePublicShareSave` → `parseShareSaveInput` → `shareSaveShared`

1. 路由要求登录；请求体字段均可选：`name`（0-100）、`destPath`/`entryPath`（≤2048）、`bookmarkId`、`groupId`、`notebookId`、`trackId`、`playlistId`（必须 ULID）。
2. 校验分享存在/未过期、密码/解锁状态；**不能保存自己的分享**（400）。
3. 按分享类型分派：

#### 保存笔记
- 将笔记标题、正文、标签复制为当前用户的新笔记；`notebookId` 可选指定目标分类（须属于当前用户）否则为未分类；受笔记配额约束。
- 不支持保存「笔记分类」分享（`shareSaveShared` 未处理 `notebook`，返回 404）。

#### 保存书签分组
- 传 `bookmarkId`：只复制该单个书签（必须属于分享子树、未删除）；图标仅在为图片 MIME 时保留引用；`groupId` 可选指定目标分组。
- 未传 `bookmarkId`：复制整棵分组子树到 `groupId`（可为空=顶层）；根分组重名时自动加后缀（如 `名称（2）`）；校验目标父分组、子树深度与书签/分组配额；跳过不合法 URL 与非法图标；在事务中创建分组和书签并建立图标 blob 引用；事件推送 `bookmarks-imported`。
- 返回 `{kind:"bookmark"|"bookmarks", ...}`。

#### 保存歌单
- 传 `trackId`：只能保存分享歌单内可见的单曲；可选 `playlistId` 追加到已有歌单（须属于当前用户）；按文件路径复用已有曲目或克隆曲目；校验歌单曲目数与曲库配额；返回 `{kind:"track", track}`。
- 未传 `trackId`：复制整个歌单；`name` 可选（默认 `原名称（分享）`），`playlistId` 可选合并进已有歌单；校验新歌单/曲目配额与单歌单歌曲上限；返回 `{kind:"playlist", playlist}`。
- 保存过程会推送音乐库/歌单的变更事件。

#### 保存文件/目录
- `destPath` 为当前用户文件空间目标目录，默认 `/`；文件分享忽略 `entryPath`；目录分享可用 `entryPath` 指定子树内的单个文件或目录，不传则保存整个分享根。
- 校验目标目录属于当前用户、源路径仍在分享范围内、`.haven` 禁止。
- 单文件同步复制：目标同名时自动重命名（`名称 (2)`）；文件 >8MB 或目录整体复制转为后台任务（返回 `{kind:"task", task}`）；目录复制跳过符号链接与顶层 `.haven`，目录本身重名也自动编号，返回任务对象由任务系统异步显示进度。
- 文件复制完成后标记目标用户文件变更并推 `files` 更新。

---

## 四、撤销、过期与副作用

- 分享撤销只写 `revoked_at`，公开端立即因 `revoked_at` 条件不可见（`shareResolve` 不返回已撤销记录）。
- 过期分享公开访问返回 404；在保留期后由每日任务物理删除。
- 文件重命名、移动、覆盖、删除等操作会调用 `fileRevokeShares`：查找该用户所有活跃的 `file`/`dir` 分享，命中目标路径本身或子路径即自动软撤销（Windows/macOS 路径比较忽略大小写），并生成一条 `share` 类站内通知：「分享已自动取消」；推送 `shares` 主题。
- 删除书签分组子树会撤销指向子树分组的分享；歌单删除/变更、Subsonic 相关变更也会触发 `shares` 主题刷新。
- 公开端对目标本身已被删除的情况返回 404；对历史分享密码，重新设置/清除密码会使旧解锁 Cookie 失效。

---

## 五、失败与边界

- 所有创建/更新/撤销操作仅影响本人分享；跨用户 ID 一律 404。
- 公开端所有路由对不存在的 token 返回 404，不区分「已撤销/已过期/不存在」。
- 密码尝试仅失败计数；带正确 `X-Share-Password` 的请求不会消耗配额。
- 保存操作不改变原分享的访问/下载计数；保存文件类操作中同步路径输出 `{kind:"file",result:{kind,path,name}}`，无法同步完成时返回任务对象。
- 歌单/书签复制与笔记/音乐保存均检查配额，超限整批失败并回滚。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：分享创建/更新/撤销、公开访问与解锁、五类内容保存、文件分享自动撤销与清理 | — |
| 2026-12-29 | 分享密码解锁失败达到阈值后要求点选文字验证码（`shareGuard`、`SHARE_CAPTCHA_REQUIRED`/`SHARE_CAPTCHA_INVALID`） | — |
