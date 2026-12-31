# Haven API 参考

> 适用版本：当前仓库代码（2026-12）
>
> 后端为纯 Go 静态二进制（Gin + modernc SQLite），生产环境由同一个服务同时托管内嵌前端和 API；开发环境前端在 `5556`，后端在 `5555`。
> 机器可读契约与请求/响应类型以 [`api/openapi.yaml`](../api/openapi.yaml) 为单一事实来源；WebSocket 协议与事件负载见 [`api/realtime.md`](../api/realtime.md)。本文档保留业务语义、限制与行为说明。

- API Base URL：`http://<host>:5555/api`
- WebSocket：`ws(s)://<host>:5555/ws`（终端：`ws(s)://<host>:5555/ws/terminal`）
- 公开图床：`http://<host>:5555/i/:id`
- 公开分享：`http://<host>:5555/s/:token`
- 应用数据目录：`$HAVEN_DATA_DIR/.haven/`（配置/数据库/日志/统一文件库 blobs/缓存/上传临时/用户文件）

---

## 1. 通用约定

### 1.1 认证

- 登录成功后服务端下发 HttpOnly Cookie：`sid`（`SameSite=Lax`，HTTPS 下自动 `Secure`，默认 7 天）。
- 默认每个用户最多 100 个会话，单会话最长 60 天，均可在管理后台调整。
- 除公开接口外，所有 `/api/*` 接口都需要登录 Cookie。
- 管理员接口还需要 `admin` 或 `superadmin` 角色。
- 浏览器端不需要手动携带 Token，`fetch` 使用 `credentials: 'include'` 即可。
- 部署在 HTTPS 反向代理后面时，请设置 `TRUST_PROXY=1`（单级代理）或直接设置 `COOKIE_SECURE=always`，否则会话 Cookie 可能缺少 `Secure` 标记。
- 脚本 / AI 客户端可以使用个人访问 Token：请求头 `Authorization: Bearer hvn_...`（或 `X-API-Token: hvn_...`）。Token 与浏览器 Cookie 完全独立，不需要 `Origin`，仅可调用白名单内的查询与新增接口（笔记、书签、待办），默认有效期自定义，可在「设置 → 安全 → 访问 Token」管理。配套 Skill 见 [`skills/haven/README.md`](../skills/haven/README.md)。

### 1.2 写操作与 CSRF

- `POST` / `PUT` / `PATCH` / `DELETE` 带 `Origin` 请求头时，必须与当前请求来源（协议、主机、端口）完整同源，否则返回 `403 CSRF_ORIGIN`；协议依据 TLS 与 `TRUST_PROXY` 解析的 `X-Forwarded-Proto` 判断。
- 携带会话 Cookie 的写请求必须提供同源 `Origin`；没有 Cookie 的请求（curl、服务端调用等）仍可省略 `Origin`。
- 公开收信接口 `/api/s/:token` 仅依赖 token，不受 Cookie / Origin 限制。
- WebSocket（`/ws`、`/ws/terminal`）握手必须携带与请求来源完整同源的 `Origin`，非浏览器客户端需显式设置。

### 1.3 错误格式

业务错误遵循 RFC 9457，返回 `application/problem+json`：

```json
{
  "type": "about:blank",
  "title": "请求参数不合法",
  "status": 400,
  "detail": "title：标题不能为空",
  "code": "VALIDATION_FAILED",
  "instance": "/api/notes",
  "requestId": "01J..."
}
```

常见 `code`：

| code                | HTTP | 说明                     |
| ------------------- | ---- | ------------------------ |
| `VALIDATION_FAILED` | 400  | Zod 参数校验失败         |
| `BAD_REQUEST`       | 400  | 请求体格式错误等         |
| `AUTH_REQUIRED`     | 401  | 未登录                   |
| `AUTH_CAPTCHA_REQUIRED` | 401 | 登录风控已触发，或注册/免密登录需要点选文字验证码 |
| `AUTH_CAPTCHA_INVALID`  | 401 | 图片验证码错误、过期或已使用（一次性） |
| `SHARE_CAPTCHA_REQUIRED` | 401 | 该分享密码输错次数达到阈值，解锁需先完成点选文字验证码 |
| `SHARE_CAPTCHA_INVALID`  | 401 | 分享解锁的图片验证码错误、过期或已使用（一次性） |
| `CSRF_ORIGIN`       | 403  | 写操作来源不合法         |
| `FORBIDDEN`         | 403  | 权限不足                 |
| `NOT_FOUND`         | 404  | 资源不存在               |
| `ROUTE_NOT_FOUND`   | 404  | `/api` 下未匹配的接口    |
| `CONFLICT`          | 409  | 资源冲突（如书签乐观锁） |
| `RATE_LIMITED`      | 429  | 触发限流                 |
| `INTERNAL_ERROR`    | 500  | 未捕获的服务端错误       |

> 注意：全局 `/api` 兜底限流（600 次/分钟）的 429 响应仍是旧格式 `{ code: 0, codeText, data: null }`。

### 1.4 限流

| 范围                                        | 默认限制                                     |
| ------------------------------------------- | -------------------------------------------- |
| `/api` 全局（公开 API 功能路由除外）        | 600 次 / 分钟 / IP                           |
| 登录 / 注册                                 | 可配置的尝试次数窗口（默认 30 次 / 30 分钟 / IP，仅失败计数） |
| 图片验证码防护（总开关 `loginCaptchaEnabled`） | 默认开启：注册与免密登录始终需要点选文字验证码；同一账号 15 分钟内密码等凭证失败 5 次后，之后每次 Web 登录（无论 IP）都须先完成验证码，登录成功清除；同一分享密码 15 分钟内输错 5 次后，解锁分享也须先完成验证码，解锁成功清除。失败标记持续到最后一次失败后 30 分钟，阈值/窗口/时长可在管理后台动态调整或整体关闭 |
| 验证码获取 `GET /auth/captcha`              | 按 IP 每分钟最多 30 次（可配置 `rateLimits.authCaptchaPerMinute`） |
| 分享密码解锁                                | 按 `分享 token + IP` 每分钟最多 10 次失败尝试（可配置 `rateLimits.shareUnlockPerMinute`，成功不计） |
| 免密登录请求 `POST /passwordless/request`   | 按 IP 每分钟最多 20 次（所有请求均计数）     |
| 免密登录状态轮询（按账号 + IP）             | 每分钟最多 20 次错误尝试（成功/待批准不计）  |
| 书签元信息抓取 `POST /bookmarks/fetch`      | 20 次 / 分钟 / 用户                          |
| 搜索引擎图标操作（`POST /search/icons`、`/icons/fetch`） | 20 次 / 分钟 / 用户                          |
| 公开 API                                    | 由管理后台配置，默认 60 次 / 分钟，按 Key 或 IP 计算；无效 Key 也按 IP 计数，429 带 `Retry-After` |

### 1.5 分页

列表默认使用游标分页：`limit` + `cursor`，返回 `{ items, total?, nextCursor }`。

- 首次请求不传 `cursor`（或传 `page=1`）；之后把上一页的 `nextCursor` 原样传回。
- `nextCursor` 为 `null` 表示已经到末尾。
- 游标对客户端不透明，不要自行拼接；排序 / 筛选 / 搜索变化后必须从第一页重新开始。
- `limit` 默认值按资源决定，通常最大 200；为兼容旧客户端，多数列表仍接受 `page` / `pageSize`。
- 日志使用 `before` / `after` 时间游标，笔记全文搜索因排名不稳定保留 offset 游标。

时间字段统一为 Unix 毫秒。资源 ID 为 26 位 ULID。

### 1.6 上传

大文件统一使用断点续传接口 `/api/uploads`：

1. `POST /api/uploads` 创建会话，返回 `{ id, offset, size, chunkSize }`
2. `PATCH /api/uploads/:id?offset=N`，`Content-Type: application/octet-stream`
3. `POST /api/uploads/:id/complete` 落盘并返回业务结果；跨设备文件落盘或跨设备聊天附件（上传临时文件与文件库不在同一磁盘）返回 `202 { task }` 转入后台任务，前端轮询任务结果；聊天附件正常同盘时直接硬链接入库并同步返回

分片冲突返回 `409` 并在 `X-Upload-Offset` 中带上服务端当前偏移。取消上传调用 `DELETE /api/uploads/:id`。

各用途大小上限默认值（可在管理后台修改）：

| 用途       | 默认上限 |
| ---------- | -------- |
| 文件管理器 | 10 GB    |
| 资源库     | 10 GB    |
| 聊天图片   | 20 MB    |
| 聊天语音   | 50 MB    |
| 聊天文件   | 10 GB    |
| 图床       | 20 MB    |
| 壁纸       | 20 MB    |
| 头像       | 5 MB     |
| 音乐       | 200 MB   |
| 音乐封面   | 5 MB     |
| 音乐 MV    | 200 MB   |

### 1.7 异步任务

部分耗时操作返回 `202` 和 `{ task: TaskView }`：

```json
{
  "task": {
    "id": "01J...",
    "app": "files",
    "type": "move",
    "title": "移动 3 个项目",
    "status": "queued"
  }
}
```

通过 `GET /api/tasks`、`GET /api/tasks/:id` 查询，或订阅 WebSocket 的 `tasks` 主题。

### 1.8 健康检查

- `GET /api/health`（公开，无需登录）：返回 `{ status: "ok", time }`，用于容器健康检查与可用性探测。

---

## 2. 认证 `/api/auth`

| 方法 | 路径                    | 说明                                                                    | 认证 |
| ---- | ----------------------- | ----------------------------------------------------------------------- | ---- |
| GET  | `/bootstrap`            | 登录页公开配置：`allowRegister`、`customHead`、`customBody` | 公开 |
| GET  | `/captcha`              | 获取自托管点选文字验证码（一次性，2 分钟有效，登录/注册/免密/分享解锁共用；`?theme=dark` 返回深色主题，缺省浅色） | 公开 |
| POST | `/login`                | 账号密码登录，可带 6 位动态码或恢复码；账号被风控标记时需带图片验证码  | 公开 |
| POST | `/register`             | 注册并直接登录；图片验证码开启时始终需要验证码                          | 公开 |
| POST | `/logout`               | 退出当前会话（幂等，返回 204）                                          | 公开 |
| POST | `/passwordless/request` | 发起免密登录，返回随机请求令牌和 2 位匹配数字；图片验证码开启时始终需要验证码 | 公开 |
| POST | `/passwordless/status`  | 轮询免密登录状态                                                        | 公开 |
| POST | `/passwordless/approve` | 已登录设备选择匹配数字批准免密登录（仅一次机会）                        | 登录 |
| POST | `/passwordless/deny`    | 已登录设备拒绝免密登录                                                  | 登录 |

请求体：

- `POST /login`：`{ "username": string, "password": string, "code"?: string, "captchaId"?: string, "captchaPoints"?: [{ "x": number, "y": number }] }`（密码必填，长度 1-128；`code` 为 6 位动态码或一次性恢复码，最长 32 字符；空密码统一返回参数校验错误；`captchaPoints` 最多 8 个，按顺序对应提示文字，坐标为主图原始像素坐标）
- `GET /captcha` 返回 `{ captchaId, masterImage, thumbImage, count, width, height }`：支持可选查询参数 `theme=light|dark`（缺省或未知值按 `light` 处理），`masterImage`（JPEG data URL）为柔和渐变背景主图（浅色主题浅底深字，深色主题深底浅字），`thumbImage`（透明底 PNG data URL）为按顺序点击的对应主题文字提示，`count` 为需依次点击的字数，`width/height` 为主图原始尺寸；验证码为一次性使用、2 分钟有效
- `POST /register`：`{ "username": string, "password": string, "captchaId"?: string, "captchaPoints"?: [{ "x": number, "y": number }] }`（用户名 2-32 位，密码 6-128 位；图片验证码开启时缺少验证码返回 `AUTH_CAPTCHA_REQUIRED`）
- `POST /passwordless/request`：`{ "username": string, "captchaId"?: string, "captchaPoints"?: [{ "x": number, "y": number }] }`（图片验证码开启时始终需要验证码）
- `POST /passwordless/status`：`{ "username": string, "requestId": "<22 位随机令牌>" }`
- `POST /passwordless/approve`：`{ "requestId": "<22 位随机令牌>", "number": "42" }`
- `POST /passwordless/deny`：`{ "requestId": "<22 位随机令牌>" }`

登录成功返回：

```json
{
  "user": { "id": "01J...", "username": "admin", "displayName": "Admin", "role": "superadmin" },
  "expiresAt": 1765000000000
}
```

`passwordless/request` 返回 `{ requestId, number, expiresAt }`，其中 `requestId` 是 22 位随机请求令牌，用于轮询和审批且不在登录页展示；`number` 显示在登录页。账号不存在、被禁用或未开启免密登录时也返回相同结构的 200 占位响应（不入内存、不占用全局配额、不会推送审批，过期前 `passwordless/status` 返回 `pending`，过期后返回 `expired`），避免泄露账号状态。同一设备（IP + User-Agent）重复发起会复用已有请求；单个账号最多保留 3 个待批准请求，超限时淘汰最旧的在途请求而不是拒绝新请求。

开启免密登录的账号，其已登录设备通过 `auth` 主题收到 `{ kind: "login-request", requestId, choices, ip, userAgent, expiresAt }`，从 `choices` 的 3 个数字中选择后调用 `approve`。选错一次会返回 400（`code: "PASSWORDLESS_MISMATCH"`）并立即作废该请求，需要重新发起。

任一登录方式成功创建会话（密码登录、注册自动登录、免密登录 `passwordless/status` 下发会话）后，同一账号的其他在线连接会在 `auth` 主题收到新设备登录提醒：`{ kind: "login", sessionId, method: "password" | "passwordless" | "register", device: { browser, os, mobile, label }, ip, at }`。新创建的会话本身会被排除；该事件仅实时推送，不写入通知中心。

`passwordless/status` 返回 `{ status: "pending" }`、`{ status: "approved", user, expiresAt }`、`{ status: "expired" }` 或 `{ status: "denied" }`。

---

## 3. 用户 `/api/users`

全部需要登录。

| 方法   | 路径                        | 说明                                                             |
| ------ | --------------------------- | ---------------------------------------------------------------- |
| GET    | `/me`                       | 当前用户信息                                                     |
| GET    | `/limits`                   | 当前运行时限制（批量、SSH、通知、任务、头像/音乐封面/书签与搜索图标等上限） |
| PATCH  | `/me`                       | 修改资料                                                         |
| POST   | `/password`                 | 修改密码                                                         |
| POST   | `/delete-account`           | 注销账号                                                         |
| POST   | `/2fa/setup`                | 生成 TOTP 密钥与二维码，返回 `{ secret, otpauthUrl, qrDataUrl }` |
| POST   | `/2fa/enable`               | 用验证码开启两步验证，返回用户与一次性恢复码                     |
| POST   | `/2fa/disable`              | 验证密码与动态码/恢复码关闭两步验证                              |
| GET    | `/2fa/recovery-codes`       | 查询剩余恢复码数量，返回 `{ remaining }`                        |
| POST   | `/2fa/recovery-codes/regenerate` | 验证密码与动态码/恢复码后重新生成恢复码（旧码全部失效）     |
| GET    | `/sessions`                 | 当前账号的登录设备列表                                           |
| DELETE | `/sessions?exceptCurrent=1` | 吊销其他设备会话                                                 |
| DELETE | `/sessions/batch`           | 批量吊销会话                                                     |
| DELETE | `/sessions/:id`             | 吊销指定会话                                                     |
| GET    | `/tokens`                   | 访问 Token 列表（含上限 `max`）                                  |
| POST   | `/tokens`                   | 创建访问 Token，返回一次性明文                                    |
| DELETE | `/tokens`                   | 清空全部访问 Token                                               |
| DELETE | `/tokens/batch`             | 批量撤销访问 Token                                               |
| DELETE | `/tokens/:id`               | 撤销指定访问 Token                                               |
| POST   | `/avatar`                   | 上传头像（multipart `file`）                                     |
| DELETE | `/avatar`                   | 删除头像                                                         |
| GET    | `/avatar/:userId`           | 读取指定用户头像（默认固定 128px 缩略图，`original=1` 返回原图） |

请求要点：

- `PATCH /me`：`{ username?, displayName?, stealth?, allowRemoteLogin? }`（转发配置请使用通知设置接口）
- `POST /password`：`{ currentPassword, newPassword }`
- `POST /delete-account`：`{ password, code? }`
- `POST /2fa/enable`：`{ code }`，返回 `{ user, recoveryCodes }`；恢复码明文仅在此时返回一次，请立即保存
- `POST /2fa/disable`：`{ password, code }`，`code` 可为 6 位动态码或一次性恢复码
- `POST /2fa/recovery-codes/regenerate`：`{ password, code }`，返回 `{ recoveryCodes }`；旧恢复码全部失效
- 开启或关闭两步验证会保留当前会话，并吊销该用户其它会话与长连接
- 两步验证关闭（含管理员重置、批量重置）时恢复码同步清空
- `DELETE /sessions/batch`：`{ ids: string[] }`
- `POST /tokens`：`{ name, expiresAt? }`（`expiresAt` 为 Unix 毫秒，省略或 `null` 表示永不过期，最多可设 10 年后）；明文 Token 仅在创建响应中返回一次，每个账号默认最多 50 个（`sessions.tokenMaxPerUser` 可动态配置）
- 访问 Token 仅允许调用：笔记 `GET /api/notes*`、`POST /api/notes`、分类 `GET /api/notebooks*`、`POST /api/notebooks`，书签 `GET /api/bookmarks/tree|list|search|/:id`、`POST /api/bookmarks`、`POST /api/bookmark-groups`，待办 `GET /api/reminders`、`GET /api/reminders/summary`、`POST /api/reminders`，以及 `GET /api/users/me`；其余接口返回 403
- `DELETE /tokens/batch`：`{ ids: string[] }`
- 头像上传：`multipart/form-data`，字段 `file`，默认上限 5 MB

---

## 4. 笔记 `/api/notes`

全部需要登录。

| 方法   | 路径                   | 说明                           |
| ------ | ---------------------- | ------------------------------ |
| GET    | `/`                    | 列表 / 搜索                    |
| GET    | `/tree`                | 全量扁平树（文件夹 + 笔记）    |
| GET    | `/tree/children`       | 懒加载某个节点的直接子节点     |
| GET    | `/tree/path/:id`       | 某篇笔记的祖先路径             |
| GET    | `/stats`               | 侧边栏总数：笔记 / 分类 / 回收站 |
| GET    | `/export`              | 导出全部笔记为 ZIP（Markdown） |
| POST   | `/export`              | 导出选中笔记为 ZIP             |
| POST   | `/import`              | 导入 Markdown                  |
| GET    | `/revisions/:id`       | 笔记历史版本详情               |
| GET    | `/:id/draft`           | 读取自动保存草稿               |
| PUT    | `/:id/draft`           | 保存草稿                       |
| DELETE | `/:id/draft`           | 删除草稿                       |
| GET    | `/:id/revisions`       | 历史版本列表                   |
| DELETE | `/:id/revisions`       | 清空历史版本                   |
| GET    | `/trash`               | 回收站（笔记 + 分类）          |
| POST   | `/trash/restore`       | 恢复单篇笔记                   |
| POST   | `/trash/restore-batch` | 批量恢复笔记                   |
| POST   | `/trash/purge`         | 批量彻底删除笔记               |
| DELETE | `/trash/:id`           | 彻底删除单篇笔记               |
| DELETE | `/trash`               | 清空笔记回收站                 |
| POST   | `/batch/delete`        | 批量移入回收站                 |
| POST   | `/batch/move`          | 批量移动到分类                 |
| POST   | `/`                    | 新建笔记                       |
| GET    | `/:id`                 | 笔记详情（含正文）             |
| PATCH  | `/:id/position`        | 拖拽定位                       |
| PATCH  | `/:id`                 | 更新笔记                       |
| DELETE | `/:id`                 | 移入回收站                     |

列表查询：

```text
GET /api/notes?q=关键词&notebookId=01J...&tag=标签&cursor=...&limit=20
```

- 不带 `q`：按手动顺序 / 更新时间游标分页，返回 `{ items: NoteSummary[], nextCursor }`
- 带 `q`：FTS5 全文搜索（bm25，标题权重 5 / 正文 1），1-2 字回退 LIKE 并按相关度排序（标题权重 10 > 正文 4，完全匹配 100 > 前缀 70 > 包含 35），返回 `{ items, nextCursor }`（使用偏移游标 `search:<offset>` 分页，`nextCursor` 为 `null` 表示没有更多）

树查询：

```text
GET /api/notes/tree/children?parentType=root|folder|note&parentId=01J...&cursor=...&limit=50
```

总数统计：

```text
GET /api/notes/stats
→ { "notes": 120, "folders": 8, "trashed": 3 }
```

- `notes`：活跃笔记总数（含子笔记，不含回收站和已删分类里的）
- `folders`：未删除分类总数
- `trashed`：回收站删除根数量（已删笔记根 + 已删分类根）

笔记创建 / 更新：

```json
{
  "title": "标题",
  "content": "Markdown 正文",
  "notebookId": "01J...",
  "parentNoteId": null,
  "tags": ["标签"]
}
```

- `PATCH /:id` 不支持 `baseUpdatedAt` 乐观锁（该字段会被忽略）。
- `PATCH /:id/position`：`{ notebookId?, parentNoteId?, beforeId?, afterId? }`，`beforeId` 与 `afterId` 不能同时传。
- `POST /batch/move`：`{ ids, notebookId }`，返回 `{ moved, notes: NoteSummary[] }`。
- 导入：`{ files: [{ name, content }], notebookId? }`，单次上限由 `limits.bulk` 动态控制（默认 5000）。
- 草稿：`{ title, content, tags }`。

---

## 5. 笔记分类 `/api/notebooks`

全部需要登录。

| 方法   | 路径                                      | 说明                     |
| ------ | ----------------------------------------- | ------------------------ |
| GET    | `/`                                       | 分类列表（扁平）         |
| GET    | `/count`                                  | 分类总数，返回 `{ total }` |
| POST   | `/`                                       | 新建分类                 |
| PATCH  | `/:id/position`                           | 拖拽定位分类             |
| PATCH  | `/:id`                                    | 重命名 / 移动分类        |
| DELETE | `/:id`                                    | 移入回收站               |
| POST   | `/restore-batch`                          | 批量恢复已删除分类       |
| POST   | `/purge`                                  | 批量彻底删除分类及其笔记 |

- 新建：`{ name, parentId? }`
- 更新：`{ name?, parentId?, sortOrder? }`
- `position`：`{ parentId?, beforeId?, afterId? }`，返回 `{ folder, siblings }`（`siblings` 为 `[{ id, sortOrder }]`）
- `restore-batch`：`{ ids }`
- `purge`：`{ ids }`，返回 `{ folders, notes }`

---

## 6. 文件 `/api/files`

全部需要登录。文件路径使用服务端 POSIX 绝对路径。

| 方法   | 路径                   | 说明                             |
| ------ | ---------------------- | -------------------------------- |
| GET    | `/list`                | 目录列表                         |
| POST   | `/exists`              | 批量检查同名文件                 |
| GET    | `/tree`                | 目录树                           |
| GET    | `/complete`            | 路径补全                         |
| GET    | `/stat`                | 单文件信息                       |
| GET    | `/search/page`         | 分页查询搜索快照                 |
| POST   | `/search/scan`         | 扫描文件搜索快照（命中缓存 200，否则 202 返回任务） |
| GET    | `/text`                | 读取文本                         |
| PUT    | `/text`                | 写入文本                         |
| POST   | `/dir`                 | 新建目录                         |
| POST   | `/file`                | 新建文件                         |
| PATCH  | `/rename`              | 重命名                           |
| POST   | `/move`                | 批量移动（任务）                 |
| POST   | `/copy`                | 批量复制（任务）                 |
| GET    | `/size`                | 同步计算目录大小                 |
| POST   | `/size`                | 目录大小任务（202）              |
| POST   | `/mode`                | 修改权限（超级管理员，任务）     |
| POST   | `/chown`               | 修改所属用户（超级管理员，任务） |
| POST   | `/trash`               | 移入回收站（任务）               |
| DELETE | `/`                    | 直接删除（任务）                 |
| GET    | `/trash`               | 回收站列表                       |
| GET    | `/trash/count`         | 回收站数量（`{ total }`）        |
| POST   | `/trash/restore`       | 恢复单个                         |
| POST   | `/trash/restore-batch` | 批量恢复（任务）                 |
| POST   | `/trash/purge`         | 批量彻底删除（任务）             |
| DELETE | `/trash/:id`           | 彻底删除单个                     |
| DELETE | `/trash`               | 清空回收站（任务）               |
| POST   | `/zip`                 | 压缩（任务）                     |
| POST   | `/unzip`               | 解压（任务）                     |
| POST   | `/offline`             | 离线下载（任务，默认拦截内网，超级管理员除外） |
| GET    | `/favorites`           | 收藏列表                         |
| POST   | `/favorites`           | 切换收藏                         |
| DELETE | `/favorites`           | 清空收藏                         |
| POST   | `/favorites/batch/delete` | 批量删除收藏                  |
| GET    | `/history`             | 最近打开                         |
| POST   | `/history`             | 记录打开                         |
| DELETE | `/history`             | 清空最近打开                     |
| POST   | `/history/batch/delete` | 批量删除最近打开                |
| GET    | `/draft`               | 读取编辑器草稿                   |
| PUT    | `/draft`               | 保存编辑器草稿                   |
| DELETE | `/draft`               | 删除草稿                         |
| GET    | `/revisions`           | 编辑器历史版本                   |
| DELETE | `/revisions`           | 清空历史版本                     |
| POST   | `/revisions/cleanup`   | 清理过期历史版本                 |
| GET    | `/revisions/:id`       | 历史版本详情                     |
| POST   | `/import-media`        | 扫描导入音乐 / 壁纸（任务）      |
| GET    | `/thumb`               | 图片缩略图                       |
| GET    | `/download`            | 下载附件                         |
| GET    | `/raw`                 | 预览 / 原文件                    |

请求要点：

- `GET /list`：`path`、`page`、`pageSize`、`sort=name|size|mtime|ctime`、`dir=asc|desc`、`q`、`showHidden=0|1`
- `POST /exists`：`{ path, names: string[] }`，返回 `{ existing: string[] }`
- `POST /dir`：`{ path, name }`
- `POST /file`：`{ path, name, content? }`
- `PATCH /rename`：`{ path, name }`
- `POST /move` / `/copy`：`{ paths: string[], to: string, conflict: "error" | "overwrite" | "rename" }`
- `POST /mode`：`{ paths, mode: "755", recursive? }`
- `POST /chown`：`{ paths, uid, gid, recursive? }`
- `POST /zip`：`{ paths, dest, name }`
- `POST /unzip`：`{ path, dest? }`
- `POST /offline`：`{ url, path, name? }`
- `POST /search/scan`：`{ path?, deep?, force? }`（默认 `path="/"`、`deep=true`、`force=false`）；命中缓存直接返回 `200 { snapshot }`，否则 `202 { task }`，任务完成后用 `snapshot.id` 分页查询
- `GET /search/page`：`snapshotId`、`q`（必填），`offset?`、`limit?`（1-500，超出按 500 处理）、`sort=name|size|mtime|ctime|relevance`、`dir=asc|desc`、`showHidden=0|1`，返回 `{ items, total, offset, limit, hasMore, snapshot }`
- 文件搜索的 `q` 按名称多关键词 AND 匹配（按空白 / 标点 / 中英文边界拆分）；默认（`sort=name&dir=asc`）按相关度排序，显式指定 `size/mtime/ctime`、`dir=desc` 或 `sort=relevance` 时按指定排序
- `POST /favorites/batch/delete`：`{ ids }`，返回 `{ removed }`
- `DELETE /favorites`：清空收藏，返回 `{ removed }`
- `POST /history/batch/delete`：`{ ids }`，返回 `{ removed }`
- `GET /trash/count`：返回 `{ total }`（文件回收站条目数）
- `POST /import-media`：`{ path, kind: "music" | "wallpaper", recursive, visibility: "private" | "public", wallpaperType: "auto" | "desktop" | "mobile", playlistId?, keepOriginal? }`
- `PUT /text`：`{ path, content }`，文本大小受服务端上限约束
- `GET /thumb?path=...&v=mtime`，`GET /raw?path=...&download=1`，`GET /download?path=...`；三者同时支持 `HEAD`（只返回响应头）

文本读取返回 `{ path, content, mtime, size }`。目录列表返回 `FileListResult`（`path`、`parent`、`entries`、`total`、`page`、`pageSize`、`rev`）。

`POST /import-media` 带 `playlistId` 时，扫描导入的歌曲会按扫描顺序整体放到歌单最前。
`keepOriginal` 默认 `true`，复制导入并保留原文件；设为 `false` 时导入成功后删除原文件（移动导入）。

---

## 7. 分享 `/api/shares`

全部需要登录。

| 方法   | 路径     | 说明                |
| ------ | -------- | ------------------- |
| GET    | `/`      | 分享列表            |
| GET    | `/limits` | 分享限制（`maxExpireDays`、`monthlyUsed`、`monthlyLimit`、`passwordMinLength`） |
| POST   | `/`      | 创建分享            |
| DELETE | `/batch` | 批量撤销            |
| PATCH  | `/:id`   | 修改过期时间 / 密码 |
| DELETE | `/:id`   | 撤销单个分享        |

创建：

```json
{
  "kind": "file | note | bookmark_group | playlist | notebook",
  "target": "文件路径 / 笔记 ID / 分组 ID / 歌单 ID / 分类 ID",
  "expiresHours": 24,
  "password": "可选",
  "allowPrivateTracks": false
}
```

- `expiresHours` 为 `null` 表示永久有效；省略时也按永久有效处理，建议调用方显式传入。
- 访问密码非空时至少 4 个字符。
- `allowPrivateTracks` 只对歌单分享有意义。
- 已过期的分享编辑时必须同时设置新的有效期或改为永久有效，保存后会换发新的 `token`（`url` 变化），旧链接不会重新生效。
- `GET /api/shares/limits` 返回 `maxExpireDays`、`monthlyUsed`、`monthlyLimit`、`passwordMinLength`；月度额度按当月创建数计算，取消或过期不返还。
- 返回 `ShareItem`，包含 `token`、`url`、`hasPassword`、`expiresAt` 等。

### 7.1 公开分享 `/api/public/shares`

无需登录。

| 方法 | 路径                             | 说明                                                     |
| ---- | -------------------------------- | -------------------------------------------------------- |
| GET  | `/:token`                        | 分享详情 / 目录列表（可带 `?path=`、`showHidden=1`、`page`、`pageSize`） |
| POST | `/:token/unlock`                 | 用密码解锁，成功后写入 `haven_share_<token>` Cookie      |
| GET  | `/:token/bookmarks`              | 公开书签分组的分页书签（`page`、`pageSize`）             |
| POST | `/:token/save`                   | 登录后把分享保存到自己的空间                             |
| GET  | `/:token/lyrics/:trackId`        | 公开歌单中某首歌的歌词                                   |
| GET  | `/:token/notebook/children`      | 公开笔记分类的子节点（`folderId?`、`cursor?`）           |
| GET  | `/:token/notebook/notes/:noteId` | 公开笔记正文                                             |
| GET  | `/:token/download`               | 下载文件（`path`、`inline=1`、`v`）                      |
| GET  | `/:token/stream/:trackId`        | 歌单音频流                                               |
| GET  | `/:token/video/:trackId`         | 公开歌单中的 MV 流（支持 Range）                         |
| GET  | `/:token/cover/:trackId`         | 歌单封面                                                 |
| GET  | `/:token/icon/:bookmarkId`       | 书签分组分享中的图标                                     |
| GET  | `/:token/owner/avatar`           | 分享者头像（`v` 为版本参数）                             |

- 有密码的分享可带 `X-Share-Password`，或先调用 `unlock` 获取解锁 Cookie。`POST /:token/unlock` 请求体为 `{ "password": string, "captchaId"?: string, "captchaPoints"?: [{ "x": number, "y": number }] }`；同一分享密码在窗口内输错达到阈值后，解锁需先完成点选文字验证码（返回 `SHARE_CAPTCHA_REQUIRED` / `SHARE_CAPTCHA_INVALID`），此时通过请求头提交密码也需先调用 `unlock` 获取 Cookie。
- `POST /:token/save` 需要登录；歌单创建为自己的私有歌单，书签分组复制到自己的书签，笔记创建为新笔记，文件/文件夹保存到自己的文件库。请求体可带 `trackId` 保存单曲、`bookmarkId` 保存单个书签、`entryPath` 保存分享目录内的单个文件/目录。
- 无密码的文件分享直链允许跨域引用并短时缓存（60 秒）；有密码的分享强制同源、不缓存。
- 文件夹分享中的隐藏文件和目录也属于分享内容，访问者可通过 `showHidden=1` 查看和下载。

---

## 8. 书签 `/api/bookmarks`

全部需要登录。

| 方法   | 路径             | 说明                                           |
| ------ | ---------------- | ---------------------------------------------- |
| GET    | `/tree`          | 分组树 + 计数                                  |
| GET    | `/list`          | 书签分页列表                                   |
| GET    | `/search`        | 搜索书签                                       |
| GET    | `/export`        | 导出浏览器书签 HTML                            |
| POST   | `/fetch`         | 抓取网页标题 / 描述 / 图标（限流 20 次/分钟）  |
| GET    | `/icons/:file`   | 读取图标                                       |
| POST   | `/icon`          | 上传图标（base64）                             |
| POST   | `/import`        | 导入浏览器书签 HTML（`text/html`，最大 20 MB） |
| POST   | `/trash`         | 移入回收站                                     |
| GET    | `/trash`         | 回收站列表                                     |
| GET    | `/trash/count`   | 回收站数量                                     |
| POST   | `/trash/restore` | 批量恢复                                       |
| POST   | `/trash/purge`   | 批量彻底删除                                   |
| DELETE | `/trash`         | 清空回收站                                     |
| DELETE | `/trash/:id`     | 彻底删除单个                                   |
| GET    | `/:id`           | 书签详情                                       |
| POST   | `/`              | 新建书签                                       |
| PATCH  | `/:id/position`  | 拖拽定位 / 移动分组                            |
| GET    | `/:id/icon`      | 按书签 URL 解析图标（302 跳转）                |
| POST   | `/:id/icon`      | 重新抓取图标                                   |
| PATCH  | `/:id`           | 更新书签                                       |
| DELETE | `/:id`           | 移入回收站                                     |
| POST   | `/move`          | 批量移动                                       |
| POST   | `/reorder`       | 批量重排                                       |

请求要点：

- 列表：`scope=all|ungrouped|group`、`groupId?`、`q?`、`page`、`pageSize`
- 搜索：`q`（最长 100 字）、`limit`（1–200，默认 50）；多关键词按空白 / 标点 / 中英文边界拆分并全部命中，按相关度排序（标题 10 > 标签 8 = URL 8 > 描述 4，完全匹配 > 前缀 > 包含），同分按更新时间倒序
- 创建：`{ url, title?, groupId?, icon?, description?, tags? }`
- 更新：任意字段 + `baseUpdatedAt?`（乐观锁，冲突错误码 `BOOKMARK_CONFLICT`）
- 定位：`{ groupId?, beforeId?, afterId? }`
- 移动：`{ ids, groupId }`
- 重排：`{ ids, groupId }`
- 图标上传：`{ data: base64, mime }`，解码后最大 512 KB
- 导入：请求体直接是书签 HTML 文本
- 抓取（`/fetch`、`/:id/icon`）：默认拦截内网 / 回环 / 元数据地址；只有超级管理员可以抓取内网地址

### 8.1 书签分组 `/api/bookmark-groups`

| 方法   | 路径            | 说明                                 |
| ------ | --------------- | ------------------------------------ |
| POST   | `/`             | 新建分组 `{ name, parentId? }`       |
| POST   | `/reorder`      | 批量重排 `{ ids, parentId }`         |
| POST   | `/batch/delete` | 批量删除 `{ ids }`                   |
| PATCH  | `/:id`          | 重命名 / 移动 `{ name?, parentId? }` |
| DELETE | `/:id`          | 删除分组                             |

---

## 9. 壁纸 `/api/wallpapers`

全部需要登录。

| 方法   | 路径                | 说明                      |
| ------ | ------------------- | ------------------------- |
| GET    | `/`                 | 壁纸列表                  |
| GET    | `/counts`           | 回收站数量                |
| GET    | `/random`           | 随机壁纸                  |
| GET    | `/slots`            | 当前桌面 / 移动端壁纸槽位 |
| PUT    | `/slots/:type`      | 设置槽位（`type=desktop   | mobile`） |
| GET    | `/file/:id`         | 原图                      |
| GET    | `/thumb/:id`        | 缩略图（webp）            |
| POST   | `/batch/favorite`   | 批量收藏                  |
| POST   | `/batch/delete`     | 批量删除（移入回收站）    |
| POST   | `/batch/visibility` | 批量公开 / 私有           |
| GET    | `/trash`            | 回收站列表                |
| POST   | `/trash/restore`    | 恢复                      |
| POST   | `/trash/purge`      | 彻底删除                  |
| DELETE | `/trash`            | 清空回收站                |
| PATCH  | `/:id`              | 修改标题 / 类型 / 可见性  |
| POST   | `/:id/favorite`     | 收藏                      |
| POST   | `/:id/copy`         | 复制到自己名下            |
| DELETE | `/:id`              | 删除（移入回收站）        |
| POST   | `/upload`           | 上传壁纸（multipart）     |

- 列表：`type?`、`scope=mine|public|favorites`、`page`、`pageSize`；`mine` / `public` 按新增时间倒序（最新在前），`favorites` 按收藏时间倒序（最新收藏在前）
- 槽位：`PUT /slots/desktop` / `mobile`，请求体 `{ wallpaperId: string | null }`
- 上传：`multipart/form-data`，字段 `file`、`type`、`title`、`visibility`
- 批量：`{ ids, favorite }` / `{ ids }` / `{ ids, visibility }`
- `/counts` 返回 `{ trash }`：当前用户回收站中的壁纸数量

---

## 10. 音乐 `/api/music`

全部需要登录。

### 10.1 曲目

| 方法   | 路径                       | 说明                               |
| ------ | -------------------------- | ---------------------------------- |
| GET    | `/tracks`                  | 曲目列表                           |
| GET    | `/tracks/counts`           | 我的 / 全部 / 收藏 / MV / 回收站数量 |
| POST   | `/tracks/batch/favorite`   | 批量收藏                           |
| POST   | `/tracks/batch/visibility` | 批量公开 / 私有                    |
| POST   | `/tracks/batch/delete`     | 批量删除（移入歌曲回收站）         |
| GET    | `/tracks/trash`            | 歌曲回收站                         |
| POST   | `/tracks/trash/restore`    | 恢复歌曲                           |
| POST   | `/tracks/trash/purge`      | 彻底删除歌曲                       |
| DELETE | `/tracks/trash`            | 清空歌曲回收站                     |
| GET    | `/tracks/:id`              | 曲目详情                           |
| PATCH  | `/tracks/:id`              | 编辑元信息                         |
| PATCH  | `/tracks/:id/favorite`     | 收藏                               |
| POST   | `/tracks/:id/save`         | 保存公开歌曲到自己的音乐库         |
| DELETE | `/tracks/:id`              | 删除（移入歌曲回收站）             |
| GET    | `/stream/:id`              | 音频流                             |
| GET    | `/cover/:id`               | 封面                               |
| GET    | `/video/:id`               | MV 流（支持 Range）                |
| GET    | `/video-limit`             | MV 上传大小上限，返回 `{ maxBytes }` |
| DELETE | `/tracks/:id/video`        | 删除 MV                            |
| POST   | `/tracks/:id/edit`         | 编辑元信息 + 上传封面（multipart） |
| POST   | `/upload`                  | 上传音频（multipart）              |

- 列表：`q?`、`scope=mine|all|favorites`、`page`、`pageSize`、`sort=recent|created|title|artist|album`、`hasVideo=1`（只返回带 MV 的歌曲）
- 有 `q` 且未显式选择其它排序（默认 `sort=recent`）时按相关度排序（标题 15 > 歌手 6 = 专辑 6 > 上传者 2，完全匹配 > 前缀 > 包含，多关键词全部命中），并改用偏移游标分页；显式排序时保持原行为
- 默认 `sort=recent`（即 `created`）按歌曲创建时间倒序，最新在前
- 编辑：`{ title?, artist?, album?, lyrics?, cover?, visibility? }`
- 批量：`{ ids, favorite }` / `{ ids, visibility }` / `{ ids }`
- 上传字段：`file`、`lyrics?`、`visibility=public|private`、`playlistId?`（仅限自己的歌单，上传/秒传成功后直接加入；重复歌曲也会加入）
- `/tracks/counts` 返回 `{ mine, all, favorites, videos, favoritePlaylists, trashTracks, trashPlaylists }`
- 编辑封面：`multipart/form-data`，字段 `title`、`artist`、`album`、`lyrics`、`visibility`、`cover`
- MV 上传走 `/api/uploads`：`purpose=music-video`、`trackId`，只允许歌曲作者，支持 MP4 / WebM，大小上限由后台上传配置决定；完成后返回更新后的 `MusicTrack`；上传前同样会尝试文件库秒传（`/api/library/instant-upload` 的 `purpose=music-video`，`meta` 为 `{ trackId, name, mime }`）

### 10.2 多端播放

| 方法 | 路径        | 说明                 |
| ---- | ----------- | -------------------- |
| GET  | `/devices`  | 当前账号在线播放设备 |
| GET  | `/playback` | 当前播放状态         |
| PUT  | `/playback` | 上报 / 同步播放状态  |
| POST | `/remote`   | 控制其他设备         |

- `PUT /playback`：`{ trackId?, queue?, position?, playing?, repeat?, shuffle?, deviceId, deviceName?, claim? }`
- 播放队列上限与「单歌单歌曲」一致（默认 2000 首），从歌单播放时同步整个歌单；`GET /playback` 与实时推送返回完整队列
- `POST /remote`：`{ targetDeviceId, fromDeviceId, fromDeviceName?, command }`
- `command` 支持：`play`、`pause`、`toggle`、`next`、`previous`、`sync`、`playTrack`（`trackId`、`queue?`）、`seek`（`position`）、`volume`（`volume`）、`rate`（`rate`，0.25-4）、`repeat`、`shuffle`、`playMode`（`repeat` + `shuffle`）

### 10.3 歌单

| 方法   | 路径                                      | 说明                       |
| ------ | ----------------------------------------- | -------------------------- |
| GET    | `/playlists`                              | 我的歌单                   |
| GET    | `/playlists/public`                       | 公开歌单                   |
| GET    | `/playlists/favorites`                    | 收藏的歌单                 |
| POST   | `/playlists`                              | 新建歌单                   |
| POST   | `/playlists/batch/visibility`             | 批量公开 / 私有            |
| POST   | `/playlists/batch/delete`                 | 批量删除（移入歌单回收站） |
| GET    | `/playlists/trash`                        | 歌单回收站                 |
| POST   | `/playlists/trash/restore`                | 恢复歌单                   |
| POST   | `/playlists/trash/purge`                  | 彻底删除歌单               |
| DELETE | `/playlists/trash`                        | 清空歌单回收站             |
| GET    | `/playlists/:id`                          | 歌单详情 + 曲目            |
| PATCH  | `/playlists/:id`                          | 修改名称 / 可见性          |
| DELETE | `/playlists/:id`                          | 删除（移入歌单回收站）     |
| GET    | `/playlists/:id/tracks`                   | 歌单曲目                   |
| POST   | `/playlists/:id/tracks`                   | 添加单曲 `{ trackId }`     |
| POST   | `/playlists/:id/tracks/batch`             | 批量添加 `{ ids }`         |
| POST   | `/playlists/:id/tracks/batch-remove`      | 批量移除 `{ ids }`         |
| DELETE | `/playlists/:id/tracks/:trackId`          | 移除单曲                   |
| PATCH  | `/playlists/:id/tracks/:trackId/position` | 曲目排序                   |
| PATCH  | `/playlists/:id/tracks/position`          | 批量整体重排 `{ ids }`     |
| PATCH  | `/playlists/:id/position`                 | 歌单排序                   |
| POST   | `/playlists/:id/favorite`                 | 收藏 `{ favorite }`        |
| POST   | `/playlists/:id/copy`                     | 复制 `{ name? }`           |

- 新建：`{ name, visibility? }`
- 更新：`{ name?, visibility? }`
- 排序：`{ beforeId?, afterId? }`，二者不能同时传
- 添加歌曲：新加入的歌曲整体放到歌单最前；批量添加时保持传入顺序，原有歌曲顺序不变

### 10.4 Subsonic 客户端 `/rest`

服务器地址一般填写基础地址 `https://<host>`（多数客户端会自动追加 `/rest`）；如果客户端要求完整接口地址，则填 `https://<host>/rest`。用户名是 Haven 用户名，密码在「设置 → 安全 → Subsonic 音乐服务」生成（只显示一次，忘记后重新生成）。

支持三种认证：

- `p=<明文密码>`
- `p=enc:<密码的 UTF-8 十六进制>`
- `t=md5(<密码> + <salt>)` + `s=<salt>`

同一组 `t` + `s` 可以被客户端缓存并重复使用，服务端不做 salt 唯一性限制。

响应默认 XML，带 `f=json` 时返回 JSON；错误按 Subsonic 约定返回 HTTP 200 + `subsonic-response.status=failed`。

已实现：`ping`、`getLicense`、`getMusicFolders`、`getArtists` / `getArtist`、`getIndexes`、`getAlbumList` / `getAlbumList2` / `getAlbum`、`getMusicDirectory`、`getSong`、`search` / `search2` / `search3`、`getRandomSongs`、`getStarred` / `getStarred2`、`star` / `unstar`、`setRating`、`scrobble`、`getPlaylists` / `getPlaylist` / `createPlaylist` / `updatePlaylist` / `deletePlaylist`、`getLyrics` / `getLyricsBySongId`（声明 OpenSubsonic `songLyrics` 扩展，LRC 时间标签会解析成同步歌词）、`stream`、`download`、`getCoverArt`、`getScanStatus` / `startScan`、`getGenres`、`getSongsByGenre`、`getUser` / `getUsers`。未实现的客户端可选接口返回空结构。

凭据管理（需要登录）：

| 方法   | 路径                 | 说明                                       |
| ------ | -------------------- | ------------------------------------------ |
| GET    | `/api/music/subsonic` | 当前状态                                   |
| POST   | `/api/music/subsonic` | 生成 / 重置密码，明文只在该响应里返回一次  |
| PATCH  | `/api/music/subsonic` | `{ enabled: boolean }`                     |
| DELETE | `/api/music/subsonic` | 删除凭据，已配置的客户端立即失效           |

---

## 11. 聊天 `/api/chat`

全部需要登录。单聊（`direct`）与群聊（`group`）统一为「会话（conversation）」模型，消息、草稿、已读、免打扰都挂在会话上；「文件传输助手」是当前用户与自己的单聊（`self: true`）。

### 11.1 会话

| 方法   | 路径                                  | 说明                          |
| ------ | ------------------------------------- | ----------------------------- |
| GET    | `/conversations`                      | 会话列表 / 搜索               |
| GET    | `/conversations/:id`                  | 单个会话                      |
| GET    | `/unread`                             | 未读总数                      |
| GET    | `/conversations/:id/messages`         | 消息列表 / 搜索               |
| POST   | `/conversations/:id/messages`         | 发送消息                      |
| POST   | `/conversations/:id/messages/recall`  | 撤回消息                      |
| POST   | `/conversations/:id/messages/delete`  | 彻底删除消息（仅文件传输助手） |
| POST   | `/conversations/:id/messages/clear`   | 清空会话（仅清空自己的视图）  |
| POST   | `/conversations/:id/messages/forward` | 转发消息                      |
| POST   | `/conversations/:id/read`             | 标记会话已读                  |
| POST   | `/conversations/:id/nudge`            | 抖一抖（仅单聊）              |
| PATCH  | `/conversations/:id/pinned`           | 置顶 / 取消置顶单个会话       |
| GET    | `/conversations/:id/draft`            | 读取草稿                      |
| PATCH  | `/conversations/:id/draft`            | 保存草稿                      |
| POST   | `/read/batch`                         | 批量标记已读                  |
| POST   | `/read/all`                           | 全部已读                      |
| POST   | `/conversations/batch/pin`            | 批量置顶 / 取消置顶           |
| POST   | `/conversations/batch/mute`           | 批量免打扰 / 取消免打扰       |

请求要点：

- 会话列表：`page`、`pageSize`（最大 200）、`limit`、`cursor`、`q`；返回 `items / total / page / pageSize / nextCursor`。排序为：文件传输助手始终在最前，其后是置顶会话（`pinned: true`），其余按最后消息时间倒序；置顶只影响当前用户自己的列表
- 消息列表：`before?`、`beforeId?`、`after?`、`afterId?`、`limit`（最大 200，默认 50）、`q?`、`from?`、`to?`；按 `(created_at, id)` 游标翻页，已清空的历史不会返回
- 发送：`{ type: "text" | "image" | "file" | "voice", text?, key?, name?, duration? }`
- 撤回：`{ ids }`（单次上限为 `limits.bulk`，默认 5000 条）；只能撤回自己的消息，别人的消息跳过并计入 `skipped`。撤回不删除消息行，而是保留原 ID、位置和时间，原地改成 `type: "system"` 的系统提示（内容为 `发送者展示名 撤回了一条消息`），同时清理附件字段和附件引用；响应返回 `{ recalled, skipped, messages }`，实时事件 `messages-recalled` 会带上按查看者解析后的 `messages` 列表
- 删除：`{ ids }`（上限 `limits.bulk`，默认 5000 条），仅文件传输助手（`self: true`）可用，其他会话返回 400；只删除自己发送的非系统消息，不存在的或不可删的跳过并计入 `skipped`。消息行直接从 `chat_message` 删除，不保留撤回提示，同时释放附件引用；响应返回 `{ deleted, skipped, messages, conversation }`（`messages` 为引用被删消息的回复更新，`conversation` 为最新会话预览），实时事件 `messages-deleted` 会带上相同内容
- 转发：`{ toConversationId, ids }`（上限 `limits.bulk`，默认 5000 条）
- 批量已读：`{ conversationIds }`（上限 `limits.bulk`，默认 5000 个）
- 单会话置顶：`{ pinned }`，返回 `{ conversationId, pinned }`，文件传输助手不支持置顶；推送实时事件 `conversation-pinned`
- 批量置顶：`{ conversationIds, pinned }`（上限 `limits.bulk`，默认 5000 个），返回 `{ updated, pinned }`，自动跳过文件传输助手；推送实时事件 `conversation-pinned`
- 批量免打扰：`{ conversationIds, muted }`（上限 `limits.bulk`，默认 5000 个），单聊复用好友免打扰、群聊复用群成员免打扰，文件传输助手会被跳过；返回 `{ updated, muted }`
- 草稿：`{ content }`
- 清空：普通会话只设置当前用户的清空水位并重置其未读、删除草稿，其他成员视图不受影响，也不会向对方或群成员推送事件；当会话内所有当前有效成员的水位都覆盖到某条消息后，该消息及其不再被引用的附件会被后台回收（启动时及每日也会全量回收一次）。文件传输助手只有一个成员，清空会直接删除该会话的全部消息行并释放附件引用，返回的 `clearedAt` 为删除时刻、`clearedId` 为空，同时保留「聊天记录已清空」的会话预览
- 展示名优先级：好友备注 > 群昵称 > 用户昵称（`displayName`）> 用户名；单聊会话名、群消息发送者 / 会话预览 / 通知、系统消息和搜索都按当前查看者应用该优先级
- 抖一抖：单聊有效，群聊返回 400
- 非会话成员访问会话返回 404

### 11.2 群聊

| 方法   | 路径                                    | 说明                 |
| ------ | --------------------------------------- | -------------------- |
| POST   | `/groups`                               | 创建群聊             |
| GET    | `/groups/users`                         | 可选用户搜索         |
| GET    | `/groups/:id`                           | 群详情               |
| PATCH  | `/groups/:id`                           | 修改群资料（群主）   |
| GET    | `/groups/:id/members`                   | 群成员列表           |
| POST   | `/groups/:id/members`                   | 邀请成员             |
| PATCH  | `/groups/:id/members/me`                | 修改自己的群昵称     |
| PATCH  | `/groups/:id/members/:userId`           | 修改成员群昵称       |
| DELETE | `/groups/:id/members/:userId`           | 移除成员（群主）     |
| POST   | `/groups/:id/leave`                     | 退出群聊             |
| POST   | `/groups/:id/transfer`                  | 转让群主             |
| POST   | `/groups/:id/dissolve`                  | 解散群聊（群主）     |
| PATCH  | `/groups/:id/muted`                     | 设置个人群免打扰     |
| GET    | `/groups/:id/candidates`                | 可邀请用户搜索       |

请求要点：

- 创建：`{ name, memberIds?, avatar? }`；创建者为群主；每个用户作为群主拥有的群数量受管理后台 `limits.chat.groups` 限制（默认 0 表示不限制），达到上限时返回 400
- 修改：`{ name?, announcement?, avatar? }`（仅群主可改名称 / 公告 / 头像）
- 邀请：`{ userIds }`（单次最多 10000，且受群成员上限限制）；仅群主可邀请，且只能邀请群主的好友；新成员只能看到加入之后的消息；群成员上限由管理后台 `limits.chat.groupMembers` 动态配置（默认 200，含群主）
- 群昵称：`{ nickname }`（去除首尾空白后最多 32 个字符，留空清除）；活跃成员可改自己的群昵称，群主 / 管理员可改其他成员的群昵称；成员对象含原始 `nickname` 和按查看者解析后的 `displayName`，修改后推 `group-members-changed` 事件
- 转让：`{ userId }`；群主退出前必须先转让或解散
- 详情：`{ conversation, members, maxMembers }`；成员含 `role: "owner" | "admin" | "member"`、`nickname`、`displayName`
- 免打扰：`{ muted }`（仅影响自己）
- 系统消息：邀请、移除、退群、改名、转让会写入 `type: "system"` 消息（成员名使用群昵称优先）
- 选人列表：`/groups/users`（建群，排除自己）和 `/groups/:id/candidates`（邀请，排除自己和当前成员）都支持 `q?`、`page`、`limit`、`cursor`，返回 `items / total / page / pageSize / nextCursor / maxMembers`，与「添加朋友」搜索同款分页；`q` 非空时多关键词全部命中并按相关度排序（用户名 10 > 昵称 8，完全匹配 > 前缀 > 包含），分页使用偏移游标

### 11.3 好友

| 方法   | 路径                           | 说明                |
| ------ | ------------------------------ | ------------------- |
| GET    | `/users/:id`                   | 查看用户资料        |
| GET    | `/friends/search`              | 可添加的用户列表    |
| GET    | `/friends/requests`            | 好友申请列表        |
| POST   | `/friends/requests`            | 发起好友申请        |
| POST   | `/friends/requests/:id/accept` | 接受申请            |
| POST   | `/friends/requests/:id/reject` | 拒绝申请            |
| DELETE | `/friends/requests/:id`        | 取消申请            |
| PATCH  | `/friends/:userId/muted`       | 设置免打扰          |
| PATCH  | `/friends/:userId`             | 设置备注            |
| DELETE | `/friends/:userId`             | 删除好友            |
| POST   | `/friends/batch-delete`        | 批量删除好友        |
| POST   | `/friends/batch-mute`          | 批量免打扰          |

请求要点：

- 可添加的用户：`q?`、`page`、`limit`（排除自己和好友，服务端分页，返回 `items / total / page / pageSize`）
- 用户资料：`GET /users/:id` 返回 `{ id, username, displayName, avatar, online, relation, requestId, self, conversationId }`；聊天头像点开资料卡时使用，`relation` 为 `friend | pending_out | pending_in | none`，`conversationId` 是双方已有的单聊会话（没有则为 `null`）
- 好友申请：`{ userId }`；若对方也发过申请则自动接受，返回 `{ accepted: true, request: null, friend, conversation }`
- 好友申请有效期 30 天：超期未处理的申请自动静默取消（不发送通知），不再出现在申请列表和关系判断中，并允许重新发起申请；已处理（同意 / 拒绝 / 取消）的记录保留 90 天后删除
- 接受申请：`{ friend, conversation }`，同时创建/恢复单聊会话
- 删除好友：解除双方好友关系并删除对应单聊会话（同时推送 `conversation-removed`）并同步清理好友关系
- 批量删除：`{ friendIds }`（上限 `limits.bulk`，默认 5000）
- 免打扰：`{ muted }`；批量免打扰：`{ friendIds, muted }`
- 备注：`{ remark }`
- 群聊不依赖好友关系，好友仅用于单聊与好友管理

### 11.4 附件

| 方法 | 路径            | 说明                          |
| ---- | --------------- | ----------------------------- |
| GET  | `/thumb/:key`   | 聊天图片缩略图                |
| GET  | `/file/:key`    | 聊天附件下载 / 预览           |
| GET  | `/avatar/:key`  | 群头像 / 聊天头像（成员可见） |

- `thumb` / `file` 仅消息所在会话的活跃成员可访问（单聊仍要求好友关系）
- `avatar` 需要是使用该头像的群聊活跃成员或相关会话成员

---

## 12. 通知 `/api/notifications`

全部需要登录。

| 方法   | 路径                       | 说明               |
| ------ | -------------------------- | ------------------ |
| GET    | `/settings`                | 通知设置           |
| PUT    | `/settings`                | 保存通知设置       |
| POST   | `/settings/receive/rotate` | 重置外部收信 Token |
| POST   | `/forward/test`            | 测试转发           |
| GET    | `/`                        | 通知列表           |
| GET    | `/unread`                  | 未读数量           |
| POST   | `/:id/read`                | 标记单条已读       |
| POST   | `/read-all`                | 全部已读           |
| POST   | `/read-kind`               | 按类型已读         |
| POST   | `/read-ref`                | 按业务引用已读     |
| DELETE | `/:id`                     | 删除单条           |
| DELETE | `/`                        | 清空通知           |

请求要点：

- 列表：`limit`、`cursor`
- 设置：`{ forward?: { enabled?, method?, url?, headers?, body?, contentType?, kinds? }, receive?: { enabled? } }`
- 转发地址默认拦截内网 / 回环 / 元数据地址；只有超级管理员可以填写内网地址
- 按类型已读：`{ kind }`
- 按引用已读：`{ kind, refId }`
- 已读 / 删除 / 清空后会通过 WebSocket `notify` 主题向该用户其它在线连接同步通知状态：
  `{ kind: "notify-read", ids?: string[], unread?: number }`（`ids` 缺省表示全部已读）、
  `{ kind: "notify-remove", ids: string[], unread?: number }`、`{ kind: "notify-clear", unread?: number }`

### 12.1 外部收信 `/api/s/:token`

无需登录，`GET` 或 `POST` 均可：

- `text` 必填（请求体 JSON 的 `text` / `message` / `body` / `content`，或查询参数 `text` / `message` / `body`）
- `title` 可选，默认「外部通知」
- `silent=1` 或 `true` 可静默
- 返回 `{ ok: true, id }`
- Token 不存在或未开启时统一返回 `403`，不暴露账号是否存在

---

## 13. 剪贴板 `/api/clipboard`

| 方法 | 路径 | 说明           |
| ---- | ---- | -------------- |
| GET  | `/`  | 读取最新剪贴板 |
| POST | `/`  | 写入剪贴板     |

- 写入：`{ text, source?, clientConnId? }`
- `clientConnId` 是发送端的 WebSocket 连接 ID，用于避免自己收到自己的广播
- 只通过 WebSocket `clipboard` 主题推送给其它在线设备，不写入通知中心
- 返回 `{ text, source, updatedAt }`

---

## 14. 待办 `/api/reminders`

全部需要登录。

| 方法   | 路径          | 说明              |
| ------ | ------------- | ----------------- |
| GET    | `/`           | 待办分页          |
| GET    | `/summary`    | 待办 / 已完成 / 快到期数量 |
| DELETE | `/completed`  | 清空已完成        |
| POST   | `/batch`      | 批量操作          |
| POST   | `/`           | 新建待办          |
| PATCH  | `/:id`        | 更新待办          |
| POST   | `/:id/toggle` | 切换完成状态      |
| DELETE | `/:id`        | 删除待办          |

- 列表：`scope=pending|done`、`group=due|plain`（仅 `scope=pending`）、`limit`、`cursor`、`page`（与 `cursor` 互斥，用于直接跳页）
- 摘要：`{ pending, done, pendingDue, pendingPlain, pendingSoon }`；`pendingSoon` 为已到期或剩余不到 2 天的未完成待办
- 新建 / 更新：`{ title, note?, dueAt?, pinned? }`
- 生效时间统一为 `dueAt`：排序、分页、提醒与通知去重都使用该时间
- 到期通知在生效时间到达后由服务端调度器生成（重启或停机后也会补发逾期未通知项）；只会在生效时间变化时重置通知状态，完成 / 恢复为未完成本身不会重复提醒
- 待办完成、改期或删除时，会同步清理其关联的未读到期通知（完成 / 改期标为已读，删除时移除）并通过 `notify` 主题同步到其它设备
- 批量：`{ action: "complete" | "uncomplete" | "pin" | "unpin" | "delete", ids }`
- 返回 `{ affected }`

---

## 15. 搜索 `/api/search`

全部需要登录。

| 方法   | 路径                | 说明                            |
| ------ | ------------------- | ------------------------------- |
| GET    | `/engines`          | 搜索引擎列表 + 当前引擎 + 数量上限 |
| POST   | `/engines`          | 新建搜索引擎                    |
| PATCH  | `/engines/:id`      | 更新搜索引擎                    |
| DELETE | `/engines/:id`      | 删除搜索引擎                    |
| PUT    | `/current-engine`   | 设置当前引擎                    |
| POST   | `/icons`            | 上传图标（base64，限流 20 次/分钟） |
| POST   | `/icons/fetch`      | 抓取网站图标（限流 20 次/分钟） |
| GET    | `/icons/:file`      | 读取图标                        |
| GET    | `/history`          | 搜索历史                        |
| POST   | `/history`          | 记录搜索                        |
| DELETE | `/history`          | 清空搜索历史                    |
| GET    | `/bookmark-history` | 最近打开的书签                  |
| POST   | `/bookmark-history` | 记录书签打开                    |
| DELETE | `/bookmark-history` | 清空书签历史                    |

- 引擎列表：返回 `{ items, currentEngineId, limits: { engines, history } }`；`history` 同时决定历史保留条数与读取上限
- 引擎：`{ name, letter?, color?, url, icon? }`
- 当前引擎：`{ engineId }`
- 图标上传：`{ data: base64, mime }`
- 图标抓取：`{ url }`，返回 `{ file, preview }`（`preview` 为草稿预览用 data URL）；默认拦截内网 / 回环 / 元数据地址，超级管理员可以抓取内网地址
- 搜索历史：`{ query, engineId?, kind? }`；`kind` 为 `search`（默认，走搜索引擎）或 `url`（直接打开的网址，不关联引擎，历史里显示「直接访问」）；`search` 关键词最长 200 字
- 书签历史：`{ bookmarkId }`
- 历史读取：`GET /history` 默认 50 条，`GET /bookmark-history` 默认 20 条，最大均为配置的 `limits.search.history`；搜索窗口内的历史过滤由前端按相关度（完全匹配 100 / 前缀 70 / 包含 35，多关键词全部命中）排序，同分保持最近使用顺序

---

## 16. 图床 `/api/images`

全部需要登录。

| 方法   | 路径             | 说明                   |
| ------ | ---------------- | ---------------------- |
| GET    | `/`              | 图片列表               |
| GET    | `/counts`        | 图床与回收站数量       |
| GET    | `/thumb/:id`     | 缩略图（webp）         |
| GET    | `/file/:id`      | 本人原图（含回收站）   |
| POST   | `/batch/delete`  | 批量删除（移入回收站） |
| GET    | `/trash`         | 回收站列表             |
| POST   | `/trash/restore` | 恢复                   |
| POST   | `/trash/purge`   | 彻底删除               |
| DELETE | `/trash`         | 清空回收站             |
| DELETE | `/:id`           | 删除（移入回收站）     |
| POST   | `/upload`        | 上传图片（multipart）  |

- 列表：`page`、`pageSize`
- `/counts` 返回 `{ active, trash }`：当前用户活跃图片与回收站图片数量
- 上传：`multipart/form-data`，字段 `file`、`title?`
- 公开访问：`GET /i/:id` 与 `GET /i/:id/thumb`（缩略图），无需登录，长缓存

---

## 17. 资源库 `/api/library`

全部需要登录。资源库是所有上传文件的去重存储层（按内容哈希存储，不做独立条目）。业务删除只释放引用，不删除磁盘文件；文件仅在超级管理员手动调用 `/cleanup` 时移入临时目录。

| 方法 | 路径                  | 说明                              |
| ---- | --------------------- | --------------------------------- |
| POST | `/probe`              | 按大小 + 快速哈希探测是否已有文件 |
| POST | `/challenge/verify`   | 校验分块挑战                      |
| POST | `/instant-upload`     | 秒传到具体业务目标                |
| GET  | `/cleanup-preview`    | 预览可回收的无引用文件（管理员）  |
| POST | `/cleanup`            | 手动清理资源库（管理员，任务）    |
| POST | `/cleanup-trash`      | 彻底删除清理临时目录（管理员）    |
| POST | `/cleanup-thumbnails` | 清理缩略图（管理员，任务）        |

请求要点：

- `probe`：`{ size, quickHash }`
- `challenge/verify`：`{ challengeId, responses: [{ index, hash }] }`
- `cleanup-thumbnails`：`{ scopes: string[] }`，1-6 项，取值 `image-host|chat|music|wallpapers|avatars|files`（兼容旧字段 `scope`）
- `instant-upload`：`{ challengeId, fullHash, purpose, meta? }`
  - `purpose`：`file`、`chat`、`music`、`music-video`、`wallpaper`、`image`、`avatar`、`bookmark-icon`
  - `meta` 随 purpose 变化（如文件为 `{ path, name, conflict? }`，音乐为 `{ filename, visibility?, playlistId? }`，音乐 MV 为 `{ trackId, name, mime }`）

---

## 18. SSH `/api/ssh`

全部需要登录。

### 18.1 主机与分组

| 方法   | 路径                     | 说明                                   |
| ------ | ------------------------ | -------------------------------------- |
| GET    | `/tree`                  | 分组 + 主机树                          |
| GET    | `/export`                | 导出配置（`scope=hosts                 | quick | all`，`includeSecrets=true` 时包含密码、私钥等凭据） |
| POST   | `/import`                | 导入配置（请求体为 `SshExportConfig`） |
| POST   | `/hosts`                 | 新建主机                               |
| GET    | `/hosts/:id`             | 主机详情（含解密后的密码 / 私钥等凭据，`no-store`） |
| PATCH  | `/hosts/:id`             | 更新主机（可传 `expectedUpdatedAt` 做并发冲突校验） |
| DELETE | `/hosts/:id`             | 删除主机（同时断开该主机的终端/SFTP 会话） |
| POST   | `/hosts/:id/known-host/reset` | 重置该主机的信任指纹              |
| POST   | `/hosts/batch/delete`    | 批量删除主机                           |
| POST   | `/hosts/batch/position`  | 批量移动主机                           |
| POST   | `/hosts/:id/test`        | 测试已有主机                           |
| POST   | `/test`                  | 测试未保存的主机配置                   |
| POST   | `/groups`                | 新建分组                               |
| PATCH  | `/groups/:id`            | 更新分组                               |
| DELETE | `/groups/:id`            | 删除分组                               |
| POST   | `/groups/batch/delete`   | 批量删除分组                           |
| POST   | `/groups/batch/position` | 批量移动分组                           |

主机字段：

```json
{
  "title": "主机名",
  "host": "192.168.1.10",
  "port": 22,
  "username": "root",
  "authType": "password | key",
  "password": "可选",
  "privateKey": "可选",
  "passphrase": "可选",
  "groupId": null
}
```

`password` 与 `privateKey` / `passphrase` 可以同时保存，`authType` 表示当前连接使用的认证方式（`password` 只使用密码，`key` 只使用私钥）；切换到已保存凭据的方式无需重新填写凭据。

### 18.2 快捷命令

| 方法   | 路径                             | 说明                                             |
| ------ | -------------------------------- | ------------------------------------------------ |
| GET    | `/quick`                         | 快捷命令分组 + 命令                              |
| POST   | `/quick/groups`                  | 新建分组 `{ title }`                             |
| PATCH  | `/quick/groups/:id`              | 重命名分组 `{ title }`                           |
| DELETE | `/quick/groups/:id`              | 删除分组                                         |
| POST   | `/quick/groups/:id/reorder`      | 分组内重排 `{ toId }`                            |
| POST   | `/quick/groups/batch/delete`     | 批量删除分组                                     |
| POST   | `/quick/groups/batch/position`   | 批量移动分组                                     |
| POST   | `/quick/commands`                | 新建命令 `{ groupId, title, command, enter }`    |
| PATCH  | `/quick/commands/:id`            | 更新命令                                         |
| DELETE | `/quick/commands/:id`            | 删除命令                                         |
| POST   | `/quick/commands/:id/reorder`    | 命令重排 `{ groupId, toId }`                     |
| POST   | `/quick/commands/:id/move`       | 移动到分组 `{ groupId }`                         |
| POST   | `/quick/commands/batch/delete`   | 批量删除                                         |
| POST   | `/quick/commands/batch/move`     | 批量移动 `{ ids, groupId }`                      |
| POST   | `/quick/commands/batch/position` | 批量排序 `{ groupId, ids, beforeId?, afterId? }` |

### 18.3 历史与 SFTP

| 方法   | 路径                 | 说明                                                            |
| ------ | -------------------- | --------------------------------------------------------------- |
| GET    | `/history`           | 命令历史                                                        |
| POST   | `/history`           | 追加命令历史 `{ command }`                                      |
| POST   | `/sftp/sessions`     | 创建 SFTP 会话 `{ hostId }`                                     |
| DELETE | `/sftp/sessions/:id` | 关闭会话                                                        |
| GET    | `/sftp/list`         | 列目录（`sessionId`、`path`）                                   |
| POST   | `/sftp/mkdir`        | 新建目录 `{ sessionId, path, name }`                            |
| POST   | `/sftp/create`       | 新建文件 `{ sessionId, path, name }`                            |
| GET    | `/sftp/read`         | 读取文本（`sessionId`、`path`），返回 `mtime`                   |
| POST   | `/sftp/write`        | 原子写入文本 `{ sessionId, path, content, expectedMtime? }`     |
| POST   | `/sftp/rename`       | 重命名 `{ sessionId, path, name }`                              |
| POST   | `/sftp/move`         | 批量移动任务 `{ sessionId, paths, targetDir, conflict? }`        |
| POST   | `/sftp/copy`         | 批量复制任务 `{ sessionId, paths, targetDir, conflict? }`        |
| POST   | `/sftp/mode`         | 批量修改权限任务 `{ sessionId, paths, mode, recursive? }`        |
| POST   | `/sftp/chown`        | 批量修改所属任务 `{ sessionId, paths, uid, gid, recursive? }`    |
| POST   | `/sftp/exists`       | 批量检查同名项 `{ sessionId, path, names }`                      |
| POST   | `/sftp/delete`       | 批量删除任务 `{ sessionId, paths }`                             |
| POST   | `/sftp/zip`          | 压缩任务 `{ sessionId, paths, dest?, name }`                    |
| POST   | `/sftp/unzip`        | 解压任务 `{ sessionId, path, dest? }`                           |
| GET    | `/sftp/download`     | 下载（`sessionId`、`path`）                                     |
| POST   | `/sftp/upload`       | 上传（`sessionId`、`path`、`name`、`conflict?` 查询参数 + multipart `file`，先写临时文件再原子替换） |

---

## 19. 上传 `/api/uploads`

全部需要登录。

| 方法   | 路径            | 说明         |
| ------ | --------------- | ------------ |
| POST   | `/`             | 创建上传会话 |
| GET    | `/:id`          | 查询会话状态 |
| PATCH  | `/:id?offset=N` | 追加分片     |
| POST   | `/:id/complete` | 完成并落盘   |
| DELETE | `/:id`          | 取消上传     |

创建：

```json
{
  "purpose": "file | chat | music-video",
  "name": "文件名",
  "size": 12345,
  "mime": "image/png",
  "kind": "image | voice | file",
  "path": "/目标目录",
  "conflict": "error | overwrite | rename | skip",
  "conversationId": "会话 ID",
  "trackId": "歌曲 ID",
  "duration": 12
}
```

- `purpose=file` 使用 `path` + `conflict`
- `purpose=chat` 使用 `kind`、`conversationId?`、`duration`；带 `conversationId` 时完成后直接创建聊天消息；不带 `conversationId` 时仅返回附件（用于群头像等先上传再 `PATCH /api/chat/groups/:id`）
- `purpose=music-video` 使用 `trackId`，完成后把视频挂到对应歌曲并返回 `MusicTrack`
- `purpose=chat` 正常与文件库同盘时直接硬链接入库并同步返回；仅上传临时文件与文件库跨设备时 `complete` 返回 `202 { task }` 在后台完成复制和消息创建；分片仍通过 `PATCH` 断点续传
- 分片最大 10 GB（协议层），实际业务上限见上传配置

---

## 20. 任务 `/api/tasks`

全部需要登录。

| 方法   | 路径          | 说明                |
| ------ | ------------- | ------------------- |
| GET    | `/`           | 任务列表 + 活跃数量 |
| DELETE | `/finished`   | 清理已结束任务      |
| GET    | `/:id`        | 任务详情（含结果）  |
| POST   | `/:id/cancel` | 取消任务            |
| DELETE | `/:id`        | 删除已结束任务      |

任务状态：`queued`、`running`、`done`、`error`、`cancelled`、`interrupted`。

### 20.1 进度字段

任务上带一组统一计数器，`queued` / `running` 时每 400ms 推送一次：

| 字段 | 说明 |
| ---- | ---- |
| `itemsDone` | 已完成条目数 |
| `itemsTotal` | 条目总数（提交时即确定） |
| `filesDone` | 已处理文件数 |
| `filesTotal` | 文件总数，`null` 表示未知 |
| `bytesDone` | 已处理字节数 |
| `bytesTotal` | 字节总数，`null` 表示未知 |
| `detail` | 当前动作描述（如 `删除 a/b.txt`） |

前端按 `bytesTotal → filesTotal → itemsTotal` 的优先级画百分比；都拿不到总数时退化为
不确定进度条，只显示已处理数量。

### 20.2 删除类任务

`DELETE /api/files`、`DELETE /api/files/trash`、`POST /api/files/trash/purge` 都是
"先隔离改名、再限时预扫描、最后逐文件删除"：

1. 真实目录立刻 `rename` 到 `.haven/trash/files/<userId>/.purge/<ulid>`，原位置瞬间消失，DB 里的记录
   （回收站行、历史版本、草稿）同步删除；
2. 对整个任务做一次有硬预算的预扫描（最多 2 万条 / 1.2 秒），扫得完就给出
   `filesTotal` / `bytesTotal`，扫不完则这两个字段保持 `null`；
3. 后序遍历逐个 `unlink`，实时累加 `filesDone` / `bytesDone`。

任务结果：

```json
{ "removed": 2, "files": 137, "bytes": 48213, "failed": 0 }
```

`removed` / `purged` 是条目数，`files` / `bytes` 是实际释放量，`failed` 是删除失败
的文件数（失败项不会中断任务，残留由启动时的隔离区清理兜底）。

`DELETE /api/files/trash`（清空回收站）同样返回任务，但任务结果只有 `{ "ok": true }`。

跨挂载点（`EXDEV`）改名失败时不做复制，直接原地删除。

---

## 21. 系统与管理

### 21.1 系统设置 `/api/system`

需要登录，且读写都需要管理员权限。

| 方法  | 路径        | 说明                                 |
| ----- | ----------- | ------------------------------------ |
| GET   | `/settings` | 读取 `{ allowRegister }`   |
| PATCH | `/settings` | 修改 `{ allowRegister? }`（仅超级管理员） |

### 21.2 管理后台 `/api/admin`

`adminRoutes.use(requireAuth, requireAdmin)`，部分高风险操作额外要求超级管理员。

| 方法 | 路径                 | 说明                                    | 角色       |
| ---- | -------------------- | --------------------------------------- | ---------- |
| GET  | `/overview`          | 系统总览（CPU、内存、磁盘、请求统计等） | 管理员     |
| GET  | `/metrics`           | 请求与资源指标时间序列                  | 管理员     |
| GET  | `/resources`         | 实时资源快照                            | 管理员     |
| GET  | `/config`            | 读取完整配置                            | 管理员     |
| PUT  | `/config`            | 修改配置                                | 管理员     |
| GET  | `/runtime`           | 运行时信息                              | 管理员     |
| POST | `/server/restart`    | 重启服务                                | 超级管理员 |
| POST | `/secret-key/rotate` | 轮换加密主密钥                          | 超级管理员 |
| POST | `/public-api/rotate` | 轮换公开 API Token                      | 超级管理员 |
| POST | `/vacuum`            | 压缩数据库                              | 超级管理员 |

#### 用户管理 `/api/admin/users`

| 方法   | 路径                       | 说明                                                   |
| ------ | -------------------------- | ------------------------------------------------------ |
| GET    | `/`                        | 用户列表（`q`、`status`、`role`、`page`、`pageSize`）  |
| POST   | `/`                        | 新建用户 `{ username, displayName?, password, role? }` |
| POST   | `/batch`                   | 批量操作 `{ action: "disable"                          | "enable"    | "reset2fa" | "delete", ids }` |
| PATCH  | `/:id/status`              | 启用 / 停用 `{ status }`                               |
| PATCH  | `/:id/role`                | 设置角色 `{ role: "admin"                              | "member" }` |
| POST   | `/:id/transfer-superadmin` | 转让超级管理员（当前实现固定返回 403，不允许转移）     |
| POST   | `/:id/password`            | 重置密码 `{ password }`                                |
| POST   | `/:id/2fa/reset`           | 重置两步验证（同时清空恢复码）                         |
| GET    | `/:id/sessions`            | 用户会话列表                                           |
| DELETE | `/:id/sessions`            | 吊销用户全部会话                                       |
| DELETE | `/:id/sessions/:sessionId` | 吊销指定会话                                           |
| DELETE | `/:id`                     | 删除用户                                               |

#### 日志 `/api/admin/logs`

| 方法 | 路径     | 说明                                                  |
| ---- | -------- | ----------------------------------------------------- |
| GET  | `/`      | 查询日志（`after`、`before`、`levels`、`q`、`limit`） |
| GET  | `/stats` | 日志文件数、大小、1h / 24h 错误数                     |

---

## 22. 公开 API `/api/public`

公开 API 需要在管理后台开启，并配置 Token 与功能开关。

Token 支持以下三种传入方式（优先级：`Authorization` → `X-API-Key` → `key` query）：

```http
Authorization: Bearer <token>
X-API-Key: <token>
```

或者 `?key=<token>`（方便 `<img>`、CSS `background-image` 等无法自定义请求头的场景）。

- 推荐使用 Header；`?key=` 会进入浏览器历史与代理访问日志，存在泄露风险，服务端访问日志和错误响应会对 `key` 做脱敏。
- 如果开启匿名访问，则可以不传 Token。
- 无效或缺失 Token 同样计入按 IP 的限流额度，超过后返回 `429` 并带 `Retry-After`。

| 方法 | 路径                   | 说明                               |
| ---- | ---------------------- | ---------------------------------- |
| GET  | `/wallpapers/random`   | 随机公开壁纸；默认直接返回图片文件 |
| GET  | `/wallpapers/:id/file` | 公开壁纸原图                       |
| GET  | `/favicon`             | 网站图标；默认直接返回图片文件     |

查询参数：

- `GET /wallpapers/random`：
  - `type=desktop|mobile`：壁纸类型，不传则不限。
  - `format=image|json`，默认 `image`。
    - `image`：直接返回图片文件（`Content-Type: image/*`，`Cache-Control: no-store`）。
    - `json`：返回 `{ id, title, type, width, height, size, url }`，`url` 指向图片地址。
- `GET /wallpapers/:id/file`：路径参数 `id` 为公开壁纸 ID（ULID），只允许读取公开壁纸；
  图片使用可重新验证的短缓存（`max-age=300, stale-while-revalidate=60`，并带 `ETag`）。
- `GET /favicon`：
  - `url`（必填）：网址或域名，例如 `https://example.com` 或 `example.com`，最长 2048 字符，仅接受 http / https。
  - `format=image|json`，默认 `image`。
    - `image`：直接返回图片文件（匿名访问开启时 `Cache-Control: public, max-age=604800`，需要 Key 时为 `private, max-age=604800`）。
    - `json`：返回 `{ mime, dataUrl }`（匿名访问开启时 `Cache-Control: public, max-age=3600`，需要 Key 时为 `private, max-age=3600`）。

`/favicon` 的抓取限制：只接受 HTML 页面（`Content-Type` + 正文判断），页面最大 1MB、图标最大 512KB；
图标必须能按文件头识别为 png / jpg / gif / webp / avif / ico / bmp（出于安全考虑不支持 SVG），否则按“没有找到网站图标”返回 404。
图标缓存按主机（含非默认端口）区分；公开抓取只写图标缓存，不写入资源库 blob。

公开 API 响应带 `Access-Control-Allow-Origin: *` 与 `Cross-Origin-Resource-Policy: cross-origin`，
可以被其他站点直接以 `<img>`、`<audio>` 或 `fetch` 引用（helmet 默认的 `same-origin` 会被浏览器以
`ERR_BLOCKED_BY_RESPONSE.NotSameOrigin` 拦掉），并按管理后台配置独立限流（不再叠加全局 `/api` 限流）。
需要 Key 的图片响应标记为 `private`，避免共享缓存绕过鉴权；`/wallpapers/:id/file` 在匿名访问开启时为 `public, max-age=300, stale-while-revalidate=60`，需要 Key 时为 `private, max-age=300, stale-while-revalidate=60`，并带 `ETag` 以便改为私有或删除后重新验证失效。

常见状态码：`401` 未提供 / Key 不正确（关闭匿名访问时）、`404` 功能未开启或没有可返回的图片、
`429` 超过限流（响应头 `Retry-After` 给出建议等待秒数）、`400` 参数不正确。

---

## 23. WebSocket `/ws`

### 23.1 连接

- 地址：`ws(s)://<host>/ws`
- 使用与 HTTP 相同的 `sid` Cookie 认证
- 浏览器连接会校验 `Origin` 与请求来源（协议、主机、端口）完整同源，且 `Origin` 不可缺失
- 每个用户最多 10 个连接，单条消息最大 64 KB
- 服务端每 30 秒心跳检测

### 23.2 客户端消息

```json
{ "t": "sub", "topics": ["notes", "chat"], "seq": 123 }
{ "t": "unsub", "topics": ["notes"] }
{ "t": "device", "deviceId": "xxx", "deviceName": "客厅音箱", "volume": 0.8, "rate": 1 }
{ "t": "ping", "id": 1 }
```

- `sub` 时带 `seq` 可以补发该序号之后的事件；每个主题保留最近 500 条事件，缓冲不足时服务端返回 `resync`。
- `device` 用于音乐多端播放设备注册，传空 `deviceId` 表示注销。

### 23.3 服务端消息

```json
{
  "t": "haven",
  "connId": "xxx",
  "serverTime": 1765000000000,
  "topics": ["notes"],
  "buildId": "a1b2c3d4e5f60718"
}
{ "t": "event", "topic": "notes", "seq": 124, "ts": 1765000000000, "data": {} }
{ "t": "pong", "id": 1 }
{ "t": "resync", "topics": ["notes"] }
{ "t": "bye", "reason": "restart" }
```

- `buildId` 是服务端当前托管的前端构建 ID（`index.html` 哈希）。页面加载的版本与它不一致时，前端会弹窗提示刷新。
- 服务端重启前后端构建变化时，页面重连握手会收到新的 `buildId` 并提示刷新。

### 23.4 事件主题

| topic        | 典型事件                                                                                    |
| ------------ | ------------------------------------------------------------------------------------------- |
| `notes`      | `note-created`、`note-updated`、`note-deleted`、`note-moved`、`notes-reordered`、`folder-*` |
| `chat`       | 新消息、撤回、清空、已读、好友申请 / 变更、群资料 / 成员 / 禁言 / 解散变更、抖一抖、在线状态 |
| `notify`     | 新通知、已读 / 删除 / 清空多端同步、未读数变化                                              |
| `auth`       | 免密登录请求 / 审批结果、新设备登录提醒（仅在线连接）                                       |
| `user`       | 资料、头像、账号设置变更                                                                    |
| `files`      | 文件 / 任务相关变更                                                                         |
| `tasks`      | 任务进度 / 完成                                                                             |
| `bookmarks`  | 书签、分组变更                                                                              |
| `shares`     | 分享变更                                                                                    |
| `wallpapers` | 壁纸库、槽位变更                                                                            |
| `music`      | 曲目、歌单、播放状态、设备列表                                                              |
| `images`     | 图床库变更                                                                                  |
| `reminders`  | 待办变更                                                                                    |
| `ssh`        | 主机、分组、快捷命令、命令历史变更                                                          |
| `clipboard`  | 剪贴板内容同步                                                                              |
| `search`     | 搜索引擎、当前引擎、搜索历史与书签历史变更                                                  |

---

## 24. 核心数据模型

### User

```ts
{
  id: string;
  username: string;
  displayName: string;
  role: 'superadmin' | 'admin' | 'member';
  avatar: string;
  stealth: boolean;
  allowRemoteLogin: boolean;
  twoFactorEnabled: boolean;
  forwardEnabled: boolean;
  forwardUrl: string;
  createdAt: number;
  updatedAt: number;
}
```

### NoteSummary / NoteDetail

```ts
{
  id: string;
  title: string;
  excerpt: string;
  snippet: string | null;
  sortOrder: number;
  notebookId: string | null;
  parentNoteId: string | null;
  tags: string[];
  status: 'active' | 'archived' | 'trashed';
  createdAt: number;
  updatedAt: number;
  rank?: number;

  // NoteDetail 额外字段
  content: string;
}
```

### FileEntry

```ts
{
  name: string;
  path: string;
  kind: 'file' | 'dir';
  size: number;
  mtime: number;
  birthtime: number;
  ctime: number;
  mime: string;
  ext: string;
  isText: boolean;
  mode: string;
  modeText: string;
  uid: number;
  gid: number;
  nlink: number;
  isSymlink: boolean;
  hardLink: boolean;
  linkTarget?: string;
  linkTargetType: 'file' | 'dir' | 'unknown';
  linkExternal: boolean;
  wasSkipped?: boolean;
}
```

### ShareItem

```ts
{
  id: string;
  kind: 'file' | 'dir' | 'note' | 'bookmark_group' | 'playlist' | 'notebook';
  target: string;
  title: string;
  token: string;
  url: string;
  hasPassword: boolean;
  allowPrivateTracks: boolean;
  expiresAt: number | null;
  createdAt: number;
  lastAccessAt: number | null;
  views: number;
  downloads: number;
}
```

### Bookmark / BookmarkGroup

```ts
{
  id: string;
  title: string;
  url: string;
  icon: string;
  description: string;
  tags: string[];
  groupId: string | null;
  sortOrder: number;
  deletedAt: number | null;
  createdAt: number;
  updatedAt: number;
}

{
  id: string;
  name: string;
  parentId: string | null;
  icon: string;
  sortOrder: number;
}
```

### Wallpaper

```ts
{
  id: string;
  title: string;
  type: 'desktop' | 'mobile';
  width: number;
  height: number;
  size: number;
  visibility: 'public' | 'private';
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  favorite: boolean;
  favoriteCount: number;
  createdAt: number;
  updatedAt: number;
  url: string;
  thumbUrl: string;
}
```

### MusicTrack / MusicPlaylist

```ts
{
  id: string;
  title: string;
  artist: string;
  album: string;
  duration: number;
  favorite: boolean;
  visibility: 'public' | 'private';
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  size: number;
  createdAt: number;
  hasLyrics: boolean;
  hasVideo: boolean;
  videoSize: number;
  streamUrl: string;
  videoUrl: string;
  coverUrl: string;
  lyrics?: string;
}

{
  id: string;
  name: string;
  visibility: 'public' | 'private';
  ownerId: string;
  ownerName: string;
  ownerUsername: string;
  trackCount: number;
  favorite: boolean;
  favoriteCount: number;
  coverUrl: string;
  createdAt: number;
  updatedAt: number;
}
```

### ChatMessage / ChatConversation

```ts
{
  id: string;
  conversationId: string;
  fromId: string;
  fromName: string;
  fromAvatar: string;
  type: 'text' | 'image' | 'file' | 'voice' | 'system';
  content: string;
  fileUrl: string;
  thumbUrl: string;
  size: number;
  name: string;
  duration: number;
  createdAt: number;
  mine: boolean;
}

{
  id: string;
  type: 'direct' | 'group';
  name: string;
  displayName: string;
  nickname: string;
  /** 单聊对方在共同群里最近使用过的群昵称；没有则为空 */
  groupNickname: string;
  remark: string;
  username: string;
  avatar: string;
  peerId: string;
  self: boolean;
  online: boolean;
  muted: boolean;
  pinned: boolean;
  unread: number;
  draft: string;
  lastMessage: ChatMessage | null;
  memberCount: number;
  role: 'owner' | 'admin' | 'member' | '';
  announcement: string;
  ownerId: string;
  createdAt: number;
  updatedAt: number;
}
```

- 系统消息的 `fromId` 为 `''`、`fromName` 为 `系统`、`mine` 为 `false`；撤回后的消息也遵循该系统消息结构，`content` 按当前查看者的展示名优先级解析为 `xxx 撤回了一条消息`
- 单聊中 `peerId` 为对方用户 ID；群聊中 `peerId` 为空字符串或 `null`，`name` 为群名
- 群成员 `ChatMember` 额外包含 `nickname`（原始群昵称）和按查看者解析后的 `displayName`

### AppNotification

```ts
{
  id: string;
  kind: string;
  title: string;
  body: string;
  app: string;
  payload: Record<string, unknown>;
  refType: string;
  refId: string;
  readAt: number | null;
  createdAt: number;
  updatedAt: number;
}
```

### Reminder

```ts
{
  id: string;
  title: string;
  note: string;
  dueAt: number | null;
  doneAt: number | null;
  pinned: boolean;
  createdAt: number;
  updatedAt: number;
}
```

### HostedImage

```ts
{
  id: string;
  title: string;
  width: number;
  height: number;
  size: number;
  mime: string;
  createdAt: number;
  url: string;
  thumbUrl: string;
  markdown: string;
  html: string;
}
```

### SshHost / SshGroup / SshQuickCommand

```ts
{
  id: string;
  groupId: string | null;
  title: string;
  host: string;
  port: number;
  username: string;
  authType: 'password' | 'key';
  hasSecret: boolean;
  createdAt: number;
  updatedAt: number;
}

{
  id: string;
  parentId: string | null;
  name: string;
  sortOrder: number;
}

{
  id: string;
  groupId: string;
  title: string;
  command: string;
  enter: boolean;
  sortOrder: number;
}
```

### TaskView

```ts
{
  id: string;
  app: string;
  type: string;
  title: string;
  detail: string;
  status: 'queued' | 'running' | 'done' | 'error' | 'cancelled' | 'interrupted';
  filesDone: number;
  filesTotal: number | null;
  bytesDone: number;
  bytesTotal: number | null;
  itemsDone: number;
  itemsTotal: number | null;
  error: string;
  hasResult: boolean;
  ephemeral: boolean;
  createdAt: number;
  startedAt: number | null;
  finishedAt: number | null;
}
```

### AdminUser

```ts
User & {
  status: 'active' | 'disabled';
  sessionCount: number;
  lastSeenAt: number | null;
  online: boolean;
}
```
