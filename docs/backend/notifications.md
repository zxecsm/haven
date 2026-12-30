# 通知中心 · 后端逻辑

对应源码：`backend/internal/httpapi/notifications.go`、`notifications_routes.go`、`notifications_receive.go`、
`notifications_forward.go`、`push.go`、`presence_notify.go`。

接口字段见 `docs/API.md`。通知中心由 SQLite `notification` 表、站内 WebSocket 事件、外部转发 Webhook 与外部收信接口组成；
各业务模块通过 `notificationPush` 写入通知，也可被好友上下线事件触发。

---

## 一、通用约定

### 1. 通知模型

- 每条通知记录归属一个用户，字段包括 `kind`、`title`、`body`、`app`、`payload`（JSON 对象）、`dedupe_key`、`ref_type`、`ref_id`、`read_at`、`created_at`、`updated_at`。
- 通知类型（`kind`）：`chat`、`reminder`、`friend`、`presence`、`task`、`external`，以及各业务模块自行定义的类型（如 `share`、系统通知等）。
- 每用户最多保留 `Limits.Notifications.Max`（默认 1000）条；超出时先删最旧的已读通知，不足再删最旧的未读通知。
- `dedupeKey` 非空时：若存在同用户、同 `dedupeKey` 且未读的通知，则原地更新其内容与 `updated_at`（不新增记录）；否则插入新记录。并发写入由唯一部分索引 `idx_notification_unread_dedupe_unique`（排除空 `dedupeKey`）兜底，冲突后重试合并，保证同一用户同一非空 `dedupeKey` 最多一条未读通知。
- 实时事件主题 `notify`：
  - 新/更新通知：`{notification}`；
  - 状态同步：`{kind:"notify-read"|"notify-remove"|"notify-clear", ids?, unread?}`；`notify-read` 且 `ids` 为空表示全部已读。
- 外部转发仅影响外部请求，失败只记日志，不影响站内通知写入。

- 外部转发运行参数实时读取 `Notifications`（管理后台「通知转发」动态配置）：重试次数 `forwardRetries`（默认 1）、单次请求超时 `forwardTimeoutSeconds`（默认 10 秒）、聊天合并静默窗口 `chatQuietMs`（默认 1000 毫秒）、最长等待 `chatMaxWaitMs`（默认 10000 毫秒，须不小于静默窗口）、全局并发 `maxActive`（默认 20）、单用户并发 `maxActivePerUser`（默认 3，须不大于全局上限）。

### 2. 用户设置存储

通知设置保存在用户记录上（`forward_enabled`、`forward_url`、`forward_method`、`forward_headers`、`forward_body`、`forward_content_type`、`forward_kinds`、`receive_enabled`、`receive_token`）。
每次设置变更后通过 `user` 主题向该用户推送 `account-settings` 事件。

---

## 二、站内通知路由（`/api/notifications`，需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/settings` | 读取转发与收信设置 |
| PUT | `/settings` | 局部更新转发/收信设置 |
| POST | `/settings/receive/rotate` | 重新生成收信 token |
| POST | `/forward/test` | 发送一条测试转发（限流） |
| GET | `""` / `/` | 通知列表（未读优先 + 已读分页） |
| GET | `/unread` | 未读数量 |
| POST | `/read-all` | 全部标为已读 |
| POST | `/read-kind` | 按 `kind` 批量标为已读 |
| POST | `/read-ref` | 按 `kind + refId` 标为已读 |
| POST | `/:id/read` | 单条标为已读（ID 须 ULID） |
| DELETE | `""` / `/` | 清空全部通知 |
| DELETE | `/:id` | 删除单条通知 |

### 设置读取/更新 `GET|PUT /api/notifications/settings`

1. `GET` 返回 `{forward:{enabled,method,url,headers,body,contentType,kinds}, receive:{enabled,token}}`。
   - 默认转发配置：`method=POST`、`contentType=application/json`、`headers={}`、`kinds=["chat","presence","reminder"]`、未开启。
2. `PUT` 接受 `forward`（局部字段）和/或 `receive.enabled`：
   - `forward` 字段校验：
     - `enabled` 布尔；`method` ∈ `GET|POST|PUT|PATCH|DELETE`；`contentType` ∈ `application/json|application/x-www-form-urlencoded|text/plain`；
     - `url` ≤2000；`body` ≤20000；`headers` 对象值均为字符串；`kinds` ≤20 项且 ∈ `chat|reminder|friend|presence|task|external`，自动去重；
     - 字段在已保存配置上合并后整体校验；
     - 开启转发时要求：至少 1 个类型、URL 非空、URL 合法（HTTP/HTTPS，非超管拒绝私网/回环等地址）、不能指向自己的收信地址 `/api/s/<自己的收信token>`；
     - 请求头最多 32 个，名称需符合 HTTP token 规则且不能是 `Host`（会直接 400），值 ≤2000 且不得含 CR/LF；
     - 非 GET 请求体不能为空白；`contentType=application/json` 时请求体必须是合法 JSON。
   - `receive.enabled=true` 时若尚无 token 会自动生成（随机 Token，24 字节级别随机串并校验全局唯一）；`false` 不删除 token。
3. 更新用户记录并广播 `user` 主题 `account-settings`，随后返回最新设置。

### 轮换收信 token `POST /api/notifications/settings/receive/rotate`

1. 生成新的唯一 token 并更新到用户记录，广播 `user` 主题；旧 token 立即失效，返回 `{token}`。

### 转发测试 `POST /api/notifications/forward/test`

入口：`handleNotifForwardTest`（限流：按用户/IP 每分钟 `RateLimits.ForwardTestPerMinute`，默认 5）

1. 请求体按未嵌套的转发配置字段解析，测试时无条件按启用处理（覆盖为 `enabled=true`）；在传入值上直接校验（不与已保存配置合并）。
2. 构造固定的测试通知（`kind=test`，标题「测试通知」，正文「猫从 Haven 探出头：这是一条测试消息」，`payload.test=true`）。
3. 同步调用转发逻辑，重试次数取 `Notifications.ForwardRetries`（默认 1），返回 `{ok,status,durationMs,response,attempts}`；网络错误也作为失败结果返回而非 500。
   - 测试不会写入通知中心，也不会被打包成聊天合批。

### 通知列表 `GET /api/notifications`

入口：`handleNotifList` → `notifList`

1. 参数：`limit` 1-100，默认 30；`cursor` ≤160。
2. 初始页先取未读（按 `updated_at DESC, id DESC`），未读不足一页再续读取已读；游标格式为 `unread:<updatedAt>:<id>` 或 `read:<updatedAt>:<id>`；游标非法时按初始页处理（不报错）。
3. 返回 `items`、`unread`（当前总未读数）、`hasMore`、`nextCursor`（无更多为 `null`）。
4. 已读标记、删除、清空成功且有变化时推送对应的 `notify` 同步事件（附带最新未读数）。

### 已读与删除

- `POST /:id/read`：仅将本人该条未读标为已读，返回 `{updated}`（0 或 1）；`id` 非 ULID 返回 400。
- `POST /read-all`：将本人全部未读标为已读，返回 `{updated}`；有变化推送 `notify-read`（`ids` 省略）。
- `POST /read-kind`：请求体 `{kind}`（1-32 字符），返回命中数量；推送带命中 ID 的 `notify-read`。
- `POST /read-ref`：请求体 `{kind, refId}`（`refId` 1-64 字符），返回命中数量；推送带命中 ID 的 `notify-read`。
- `DELETE /:id`：删除本人单条通知，返回 204；有变化推送 `notify-remove`。
- `DELETE ""` / `DELETE /`：清空本人全部通知，返回 204；有变化推送 `notify-clear`。

---

## 三、通知写入管线（`notificationPush`）

入口：`notificationPush(input)` / `notificationPushWithOptions(input, forwardHop)`

1. 数据库不可用时静默返回空通知；否则序列化 `payload`（失败时使用 `{}`）。
2. 若提供 `dedupeKey`，查找本人该 key 的未读记录：
   - 找到：更新其 `kind/title/body/app/payload/ref/updated_at`；
   - 未找到：插入新记录（新 ULID、`read_at=null`、`created_at=updated_at=now`）。
3. 推送 `notify` 事件（`notification` 字段为公开通知）。
4. 仅新建记录时执行裁剪到 `Limits.Notifications.Max`。
5. 读取用户记录，满足外部转发条件时调用 `forwardNotification`（异步/合批，失败不影响返回）。
6. 返回公开通知。业务侧既有调用多忽略错误。

---

## 四、外部收信接口（`/api/s/:token`）

源码：`notifications_receive.go`，对所有 HTTP 方法开放（`Any`）。

1. token 必须匹配 `^[A-Za-z0-9_-]{16,128}$`，否则 400。
2. 按 `receive_token` 查找用户；用户需存在、状态 `active` 且开启收信，否则 403「收信接口未开启」。
3. 若请求头带自身转发标记（随机生成的私有头，值为当前用户 token 的 HMAC）则直接返回 `{ok:true, ignored:true}`，避免转发回环。
4. 限流：按 token 每分钟最多 60 次，超限 429 `RATE_LIMITED`。
5. 跳数：从 `x-haven-forward-hop` 解析当前跳数；`>= maxForwardHops`（3）时返回 `{ok:true, ignored:true}`。
6. 解析正文：
   - 字符串：直接作为文本；
   - JSON 对象：按 JS `??` 语义取第一个「存在且非 null」的 `text`/`message`/`body`/`content`（即使为空串或非字符串也会停止回退，再转成字符串），以及 `title`、`silent`（布尔）；
   - 空时回退查询参数 `text`/`message`/`body`，标题回退 `title`，`silent=1|true`。
7. 文本去空白后不能为空，截断到 4000；标题默认「外部通知」，截断到 200。
8. 以 `kind=external`、`app=""`、`payload={external:true, source:"api"}`（静默时附加 `silent:true`）、`refType=external` 写入通知（携带当前 forwardHop，供后续转发继续累加）。
9. 成功返回 `{ok:true, id}`。

---

## 五、外部转发（Webhook）

源码：`notifications_forward.go`。

### 1. 触发与选择

- 仅当用户 `forward_enabled=1`、URL 非空、`kind` 在 `forward_kinds` 中、`payload.silent` 不为 true、用户状态 `active` 时触发。
- 通知自身的 `ForwardHop` 达到 3 时不再转发。
- 聊天通知按「用户 + 会话」合并：静默 1 秒（最长等待 10 秒）后发送；最多保留最近 10 行，单行压缩空白后截断到 120 字符；多条合并为「收到 N 条新消息：」正文并附 `payload.messageCount`、`payload.messages`。其他类型立即异步发送。
- 并发槽位：全局最多 20 个、单用户最多 3 个；占用不到时跳过本次转发。

### 2. 模板渲染

- 可用占位符：`{{event}}`、`{{title}}`、`{{text}}`、`{{body}}`、`{{kind}}`、`{{app}}`、`{{time}}`、`{{refType}}`、`{{refId}}`、`{{hop}}`、`{{payload.xxx}}`（支持嵌套路径）。
- 事件名映射：`chat→chat.message`、`reminder→reminder.due`、`friend→friend.event`、`presence→presence.change`、`task→task.event`、`external→external.receive`。
- URL 中的占位符会做 URI 编码；请求体若为 JSON 会递归渲染字符串值，渲染后重新序列化；非 JSON 直接文本替换。
- 自动附加 `x-haven-event`（若用户未自定义）、私有自转发标记头与 `x-haven-forward-hop`（当前 hop+1）；移除用户配置中可能覆盖这两个内部头的项；请求头值渲染后去除 CR/LF 并截断到 2000，若未自定义 `Content-Type` 则按配置补充。
- `GET` 方法不发送请求体，将请求体转为查询参数追加到 URL（JSON 对象展开字段，表单原样解析，否则以 `text=` 附带）。
- 发送前再次校验 URL（含私网限制，仅超管允许私网）并拒绝指向自己的收信地址。

### 3. 发送与重试

- 超时 10 秒，最多跟随 3 次重定向（307/308 保留方法与请求体，301/302/303 转 GET）；跨源的 307/308 且方法非 GET/HEAD 时不跟随，直接按 3xx 结果返回；响应最多读取 1000 字节（支持 gzip）。
- 重试次数取 `Notifications.ForwardRetries`（默认 1），总尝试次数最多 6（1+5）；仅对网络错误、HTTP 429、5xx 重试，间隔 400ms×第几次；其他 4xx/3xx/2xx 立即结束。
- 成功判定：2xx。结果对象含 `ok/status/durationMs/response/attempts`；网络错误映射为 `status=0` 与响应文本。
- 关闭服务时会取消未触发的聊天合批与进行中的转发上下文。

---

## 六、在线状态通知（`presence_notify.go`）

1. 监听账号级在线状态变化（有任一连接在线为在线）。
2. 用户上线时：若此前有待确认的离线定时器则取消；若从未记录为在线则立即对好友广播上线通知。
3. 用户离线时：延迟 `Chat.PresenceOfflineDelaySeconds`（默认 15 秒）后才确认；期间重新上线则取消定时器；确认时若仍在线则忽略。
4. `notifyPresence` 跳过非 active 与隐身（`Stealth=1`）用户；查询其全部活跃好友：
   - 对每个好友写入 `kind=presence` 通知：标题为好友备注（无备注用显示名）加「上线了/离线了」，`app=chat`，`payload={conversationId,peerId,online,avatar}`，若好友对该用户设置了免打扰则附加 `silent=true`；
   - `dedupeKey="presence:"+用户ID`，同一好友的连续上线/离线未读通知会原地合并；
   - 同时向该好友推送 `chat` 主题 `{kind:"presence", userId, online}`，供在线状态指示刷新。
5. 站内通知随后按用户转发配置决定是否外发（presence 类型默认包含在转发类型中，静默通知不外发）。

---

## 七、失败与边界

- 通知写入/裁剪/转发失败均不影响主业务操作；数据库不可用时相关接口返回内部错误。
- 转发配置在更新时才做完整合并校验；直接调用「转发测试」不会保存配置。
- 外部收信接口仅支持 token 鉴权、按 token 限流与固定 3 跳防回环；token 轮换会立即让旧地址返回 403（若不再匹配）。
- 通知列表游标非法时静默回退到第一页，而非返回 400。
- 已读/删除/清空对不存在或他人记录不报错，按影响行数返回 0 或 204。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：通知模型与列表、设置、外部收信、Webhook 转发、在线状态通知 | — |
