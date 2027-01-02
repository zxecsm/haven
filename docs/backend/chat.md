# 聊天与好友 · 后端逻辑

对应源码：`backend/internal/httpapi/chat_routes.go`、`chat_service.go`、`chat_friends.go`、`chat_groups.go`、`chat_validate.go`、`chat_types.go`、`chat_events.go`、`chat_attachments.go`、`chat_nudge.go`、`chat_repo.go`。

接口字段见 `docs/API.md`。聊天模块包含私聊/文件传输助手、群聊、好友关系、消息收发与撤回、草稿、附件与表情包式「抖一抖」；实时推送通过 `chat` 主题（见 `docs/backend/realtime.md`）。附件上传由上传模块（`purpose=chat`）完成，本模块负责引用校验与垃圾回收。

---

## 一、通用约定

### 1. 会话与消息模型

- 会话类型：`direct`（单聊，含与自己的「文件传输助手」）与 `group`（群聊）。
- 消息类型：`text`、`image`、`file`、`voice`、`system`（系统提示）。系统消息无发送者、不可回复、不可撤回/转发。
- 每个成员在每个会话有一条独立线程（`chat_thread`），记录未读数、最后消息、置顶、清空水位与草稿。
- 消息可见性受两个水位约束：
  - 加入水位：早于成员加入时刻（`rowid <= joined_rowid`）的消息不可见；
  - 清空水位：成员「清空聊天记录」后，仅晚于清空时间（或同时间且 ID 更大）的消息对该成员可见。
- 单聊双方必须为好友；文件传输助手（与自己）豁免好友校验。
- 消息 ID 可由客户端提供 ULID 用作幂等键：已存在且同会话、同发送者、在加入水位之后时直接返回既有消息，否则 409「消息 ID 冲突」。
- 系统默认轮询/推送事件主题为 `chat`，已有好友、群聊变更、消息事件均按成员定向推送（见文末事件一览）。

### 2. 字段与限制（默认值来自配置）

- 文本 1-4000 字符（去首尾空白后校验）；`replyToId` 必须为同会话、非系统且可见的消息。
- 附件（图片/语音/文件）先通过上传模块 `purpose=chat` 创建带引用 `chat`（owner=`用户ID:blobHash`）的 blob，再发消息：
  - `key` 必须是 64 位小写 hex blob hash 且存在；
  - 引用必须归属当前用户（`chatRef` 校验）；
  - 大小受 `Uploads.ChatImage`（默认 20MB）、`ChatVoice`（10MB）、`ChatFile`（10GB）限制；
  - 图片仅 `image/png|jpeg|gif|webp|avif`，语音仅 `audio/webm|ogg|mpeg|wav|mp4`；
  - `name` ≤200（服务端落库时截断到 120 字符）；`duration` 0-3600 秒，越界归零。
- 草稿 0-4000 字符，空草稿等价于删除。
- 好友数量上限 `Limits.Friends.Max`（默认 5000）；好友申请 TTL `Chat.FriendRequestTtlDays`（默认 30 天），终态保留 `Chat.FriendRequestRetentionDays`（默认 90 天）。
- 群成员上限 `Limits.Chat.GroupMembers`（默认 200，上限 1000；群成员列表整表渲染）；建群数量上限 `Limits.Chat.Groups`（0 不限）；群名 1-30 字符；群公告 ≤500；群昵称 ≤32；群头像须为本人上传的常见图片 blob（`<=100` 字段长度）。
- 抖一抖冷却 `Chat.NudgeCooldownSeconds`（默认 30 秒）。

### 3. 后台清理与附件回收

- 每次启动/维护任务执行 `cleanupClearedChatMessages`：对每个会话批量删除「已被所有成员清空水位覆盖」的消息（每批 500 条），回收其附件引用。
- `cleanupExpiredFriendRequests`：超过 TTL 的待处理申请置为 `cancelled`；超过保留期的终态申请物理删除。
- 附件引用回收 `chatDropUnusedAttachments`：仅当 blob hash 不再被任何消息内容或群头像引用时，删除 `chat` 引用记录（blob 由库层延迟清理）。附件消息撤回、删除、清空、群解散、好友删除、群头像更换均会触发。

---

## 二、会话与消息路由（`/api/chat`，均需登录）

### 1. 会话列表与未读

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/conversations` | 会话列表（分页/游标/搜索） |
| GET | `/unread` | 全部未读总数 |
| GET | `/conversations/:id` | 单个会话摘要 |
| POST | `/conversations/:id/read` | 标记会话已读 |
| POST | `/read/batch` | 批量标记已读（`conversationIds`） |
| POST | `/read/all` | 全部会话标记已读 |
| PATCH | `/conversations/:id/pinned` | 置顶/取消置顶 |
| POST | `/conversations/batch/pin` | 批量置顶 |
| POST | `/conversations/batch/mute` | 批量免打扰（好友/群成员分别处理） |

- **列表**：参数 `page`（≥1）、`pageSize`（1-200，默认 200）或 `limit` 覆盖、`q`（≤64，匹配群名/用户名/显示名/备注/群昵称，不含最后消息）、`cursor`。首次调用会为当前用户确保「文件传输助手」会话存在；排序按文件传输助手固定最前、置顶优先、最后消息时间降序、会话 ID 升序；游标绑定 `chat:conversations:<q>`。
- **摘要**：校验成员身份；无线程时自动补建；返回草稿、未读数、最后消息、显示名（备注 > 群昵称 > 显示名 > 用户名）与在线状态（隐身或非好友不显示）。
- **标记已读**：单条返回切换前未读数并推 `conversation-read`；批量只统计本人仍有效的会话并返回 `{read, conversations}`，但推送的 `conversationIds` 是去重后的全部请求 ID（含不存在/非成员的会话）；全部已读汇总当前未读并推 `all-read`。
- **置顶**：文件传输助手不可置顶；单条/批量推 `conversation-pinned`。
- **批量免打扰**：按会话类型分派，群聊更新成员静音、单聊更新好友静音（仅好友）；分别推送 `friend-muted` 与 `group-muted`；返回 `updated` 数量。

### 2. 消息列表、发送、撤回与删除

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/conversations/:id/messages` | 消息列表 |
| POST | `/conversations/:id/messages` | 发送消息（201） |
| POST | `/conversations/:id/messages/recall` | 撤回消息（`ids`） |
| POST | `/conversations/:id/messages/delete` | 删除消息（仅文件传输助手） |
| POST | `/conversations/:id/messages/clear` | 清空聊天记录 |
| POST | `/conversations/:id/messages/forward` | 转发消息到目标会话 |

- **消息列表**：参数 `before`/`beforeId`、`after`/`afterId`、`limit`（1-200，默认 50）、`q`（≤200，仅匹配文本）、`from`/`to`（毫秒时间戳）；带 `after` 时按时间正序返回增量，否则按时间倒序取最近一页再反转为正序。结果始终按加入水位与清空水位过滤。
- **发送**：校验成员身份、单聊好友关系、回复目标与内容/附件，事务内插入消息、删除发送者草稿、更新所有成员线程（他人未读 +1）与会话更新时间。成功后向每位成员推送消息事件，并向其他成员写 `chat` 类站内通知（`dedupeKey=\"chat:<会话ID>\"`，静音或免打扰的接收者附 `payload.silent=true`）。
- **撤回**：仅能撤回本人发送的非系统消息且在自己加入之后；事务内把消息改写为 `type=system`、正文「<名称> 撤回了一条消息」（不保留原附件），重算所有成员线程并返回被撤回消息及回复它们的最新消息；推送 `messages-recalled` 给每位成员；回收不再引用的附件。
- **删除**：仅文件传输助手中可用；删除本人发送的非系统消息并重算线程，返回被删 ID 与更新后的引用回复；推送 `messages-deleted` 并回收附件。
- **清空**：
  - 普通会话：以当前最新可见消息为水位写入线程的 `cleared_at/cleared_id`，预览「聊天记录已清空」，仅清除对本人可见的历史；推送 `conversation-cleared`，并异步清理已被全员清空的消息。
  - 文件传输助手：直接删除该会话全部消息并清空线程；回收附件；推送 `conversation-cleared`。
- **转发**：源消息必须对当前用户可见且非系统消息，按原时间顺序复制到目标会话（重置发送者与时间，保留类型/内容/附件引用）；目标为单聊需好友关系；无可转发消息返回 400。成功后对目标会话其他成员写通知并推送新消息；返回 `{forwarded, messages}`。

### 3. 草稿、抖一抖

- `GET/PATCH /conversations/:id/draft`：校验成员身份；保存时空内容（去空白）删除草稿；返回 `{content, updatedAt}`。
- `POST /conversations/:id/nudge`：仅单聊且对方非自己；要求对方为 active、非隐身且当前在线，否则返回 `{online:false}`；冷却期内返回 `{online:true, limited:true, retryAfterMs}`；成功时向对方发送文本「抖一抖」并通过 `chat` 主题推送 `nudge`（若对方静音则忽略推送）。

---

## 三、群聊路由（`/api/chat/groups`，均需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| POST | `""` | 创建群聊（201） |
| GET | `/users` | 搜索可邀请用户（好友优先分页） |
| GET | `/:id` | 群详情（成员 + 上限） |
| PATCH | `/:id` | 修改群名/公告/头像（仅群主） |
| GET | `/:id/members` | 成员列表（`q` 过滤 ≤32） |
| POST | `/:id/members` | 邀请成员（`userIds` 1..10000，仅群主） |
| PATCH | `/:id/members/me` | 修改自己的群昵称 |
| PATCH | `/:id/members/:userId` | 修改他人群昵称（仅群主） |
| DELETE | `/:id/members/:userId` | 移出成员（仅群主） |
| POST | `/:id/leave` | 退出群聊（群主不可直接退出） |
| POST | `/:id/transfer` | 转让群主 |
| POST | `/:id/dissolve` | 解散群聊（仅群主） |
| PATCH | `/:id/muted` | 自己在该群的免打扰 |
| GET | `/:id/candidates` | 可邀请候选（需成员身份） |

- **创建**：校验建群数上限、成员数、每个受邀者存在/active/为好友；事务内建会话、群主与成员关系、每人的线程；推送 `group-updated` 给全体成员。
- **群资料**：仅群主可改；改名会生成一条系统消息「X 将群名修改为「Y」」；换头像会回收旧头像引用；推送 `group-updated`。
- **邀请**：仅群主；只能邀请好友；已在群内或超出成员上限报错；入群后写系统消息「A、B 加入了群聊」并推 `group-members-changed`。
- **移出**：仅群主且不能移出自己或群主；目标线程与草稿被删除（历史消息仍保留供其回溯可见？不再出现在其列表）；向被移出者推 `group-removed`，群内写系统消息并推 `group-members-changed`。
- **退出**：群主返回 400；删除自身线程与草稿；写系统消息、推 `group-members-changed`，并向退出者推 `group-removed`。
- **转让**：仅群主，目标须为在群成员；更新群主与角色；写系统消息「X 成为了新群主」；推 `group-updated`。
- **解散**：仅群主；事务删除会话数据（成员、消息、线程、草稿等），向所有活跃成员推 `group-removed`；异步回收消息与群头像附件引用。
- **群昵称**：本人可改自己，群主可改他人；更新后推 `group-members-changed`（`updated:[userId]`）。
- **免打扰**：更新成员 `muted` 标志，推 `group-muted`。

---

## 四、好友路由（`/api/chat`，均需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/users/:id` | 用户资料与关系（self/none/pending_in/pending_out/friend） |
| GET | `/friends/search` | 搜索非好友用户（分页/游标，`Cache-Control: no-store`） |
| GET | `/friends/requests` | 待处理申请（incoming/outgoing） |
| POST | `/friends/requests` | 发送好友申请（`userId`，201） |
| POST | `/friends/requests/:id/accept` | 同意申请 |
| POST | `/friends/requests/:id/reject` | 拒绝申请 |
| DELETE | `/friends/requests/:id` | 撤回自己发出的申请 |
| PATCH | `/friends/:userId` | 设置备注（≤32） |
| PATCH | `/friends/:userId/muted` | 设置免打扰 |
| DELETE | `/friends/:userId` | 删除好友 |
| POST | `/friends/batch-delete` | 批量删除好友（`friendIds`） |
| POST | `/friends/batch-mute` | 批量设置免打扰（`friendIds` + `muted`） |

- **搜索排序**：`/friends/search`、`/groups/users`、`/groups/:id/candidates` 在 `q` 非空时要求多关键词全部命中用户名 / 昵称，并按相关度排序（用户名 10 > 昵称 8，完全匹配 100 > 前缀 70 > 包含 35），分页使用偏移游标；无关键词时保持原用户名排序与游标分页。
- **申请**：不能加自己；发起时只检查发送方好友数是否达到上限；已是好友 409；若对方已向自己发出未过期申请则直接转为同意（返回 `accepted:true`）；否则创建 `pending` 申请，向目标写 `friend` 站内通知（`dedupeKey=friend-request:<发送者ID>`，会原地覆盖未读）并推 `chat` `friend-request`。
- **同意**：仅收件人可处理且申请未过期；双方均检查好友上限；事务内置申请为 `accepted`、建立双向好友、关闭双方其它待处理申请、创建或复用单聊会话；把申请相关未读通知标为已读；向双方推 `friend-accepted` 并提供会话摘要，向申请人写 `friend-accepted` 通知。
- **拒绝/撤回**：仅收件人/发件人可处理；过期申请会先被置为 `cancelled` 并返回 404；成功后更新状态、写对应 `friend` 通知（`friend-rejected` / `friend-cancelled`），推 `friend-request-rejected` / `friend-request-cancelled`。
- **备注/免打扰**：必须先为好友；备注截断到 32 字符；推送 `friend-remark` / `friend-muted` 给自己。
- **删除好友（单条/批量）**：事务内双向解除好友关系、关闭待处理申请、删除双方单聊会话（含消息/线程/草稿）；回收会话内附件引用；向对方推送 `conversation-removed` 与 `friend-removed`，向其写入「X 已将你从好友中删除」的 `friend` 通知（`dedupeKey=friend-removed:<用户ID>`）；批量返回 `removed` 数。
- **搜索**：仅返回非好友且 active 的用户；`q` 匹配用户名/显示名；游标绑定关键字；返回关系、是否已有待处理申请 ID 与在线状态（非好友不暴露在线）。

---

## 五、附件访问（`/api/chat`，需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/thumb/:key` | 图片缩略图（失败回退原图） |
| GET | `/avatar/:key` | 群头像原图 |
| GET | `/file/:key` | 附件下载/内联（`download=1` 附件，默认内联，`name` 覆盖文件名） |

- 访问权限实时从数据库校验：
  - `/file`、`/thumb`：当前用户仍为某会话成员，且存在一条未撤回的该附件消息在其加入水位与清空水位之后；否则 404。
  - `/avatar`：当前用户仍为使用该头像的群成员；群头像不受个人清空记录影响。
- 响应头：`Cache-Control: private, max-age=31536000, immutable`、`X-Content-Type-Options: nosniff`；群头像 `/avatar` 附加 CSP 沙箱，`/thumb` 不附加，`/file` 仅在内联 SVG 时附加 `Content-Security-Policy: sandbox`；缩略图首次访问时生成（不超过列表尺寸），失败则直接返回原图。

---

## 六、实时事件与通知

- 消息发送/转发：向会话所有活跃成员推 `{conversationId, message}`；系统消息同样推送。
- 撤回：`{kind:\"messages-recalled\", conversationId, ids, messages, unread}`（逐成员定制视角与未读）。
- 删除：仅单聊文件传输助手推 `{kind:\"messages-deleted\", conversationId, ids, messages, conversation}`。
- 清空：`{kind:\"conversation-cleared\", conversationId, clearedAt, clearedId}`。
- 已读/置顶/免打扰/移除/解散等按上文各类 `kind` 推送；好友相关的 `friend-request`、`friend-accepted`、`friend-request-rejected`、`friend-request-cancelled`、`friend-remark`、`friend-muted`、`friend-removed`、`user-profile` 也走 `chat` 主题。
- 站内通知（`kind=chat`）：每条新消息写入未读接收者的通知中心（每人每会话一条，靠 `dedupeKey=chat:<conversationId>` 原地合并）；免打扰或静音的接收者附 `payload.silent=true`（不触发外部转发，前端也不提醒）。
- 在线状态：`presence` 事件由在线状态模块以 `chat` 主题推送（见 `notifications.md`）。

---

## 七、失败与边界

- 所有会话/群/消息接口先校验当前用户是活跃成员，非成员或会话不存在一律 404（不泄露存在性）；好友相关一律校验双方为 active。
- 消息重发幂等：同 ID 且同发送者返回已有消息，不重复写线程/通知/推送；他人占用该 ID 返回 409。
- 撤回只回写占位文本并回收附件引用，不物理删除行；清空只对个人隐藏，物理清理由维护任务完成。
- 置顶/草稿/已读操作对不存在的会话返回 404 或静默忽略（批量接口跳过无效 ID）。
- 删除好友会物理清空单聊消息（含双方），附件无引用后回收；群聊不会因成员退出而删除历史，解散则整群清空。
- 群主不可退出、不可被移出；必须转让或解散。
- 附件访问基于当前成员身份与消息可见性，无永久分享链接。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：会话/消息、撤回删除清空转发、群聊、好友、附件访问与事件通知 | — |
| 2027-01-02 | 补充群成员数量上限 | — |
