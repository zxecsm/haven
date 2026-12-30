# Haven WebSocket 协议

> 本文件描述当前 Go 后端已经实现的两个 WebSocket 端点：实时事件总线 `/ws` 与 SSH 终端 `/ws/terminal`。
> 因为 OpenAPI 契约测试只允许 `/api/`、`/rest`、`/i/`、`/s/` 前缀，这两个 `/ws` 路径不写入 `api/openapi.yaml`，协议细节以本文件及 `backend/internal/httpapi/realtime_hub.go`、`ssh_terminal.go` 为准。
> 所有消息均为 UTF-8 JSON 文本帧；时间字段为 Unix 毫秒。

---

## 1. 实时事件总线 `/ws`

### 1.1 连接与鉴权

- 端点：`GET /ws`（复用 HTTP 端口；开发环境前端通过 Vite 代理 `/ws` → `http://127.0.0.1:5555`）。
- 握手复用 HTTP 会话 Cookie `sid`（`sessionCookieToken` → `session.resolve`）。
- 升级前检查：
  - 服务正在关闭或 hub 未初始化：返回 `503`。
  - 请求必须携带且仅携带一个 `Origin` 请求头，且与请求来源同源（协议、主机、端口与请求一致）；缺失、多值或不同源返回 `403`。
  - 未登录 / 会话无效：返回 `401`。
  - 会话查询内部错误：返回 `500`。
- 升级后读取上限：单条消息 **64 KiB**（`conn.SetReadLimit(64*1024)`）；接受文本帧与二进制帧，非 JSON 或无法解析为对象的消息静默忽略。
- 每用户最多 **10** 个并发连接。超过时由服务端淘汰该用户最早的连接：先发送 `bye`（`reason: "too many connections"`），再以 WebSocket 关闭码 **1008**（Policy Violation）关闭旧连接。
- 连接与登录会话绑定，心跳同时校验会话是否仍有效、用户是否仍为 active；会话到期或被撤销/账号变更时服务端主动关闭（通常关闭码 **4001**，原因如 `session expired`、`session revoked`、`password changed`、`account disabled`、`account changed` 等）。

### 1.2 客户端消息

所有客户端消息以 `t` 区分类型：

| 消息 | 结构 | 说明 |
| --- | --- | --- |
| 订阅 | `{"t":"sub","topics":["chat","notify"],"seq":123}` | `topics` 数组会按顺序清洗：每项 `trim`，忽略空串、重复项、非字符串以及长度 >128（按 JS 字符串长度）的主题；单条消息最多处理前 20 项；客户端总订阅上限 50 个主题（超出上限的新主题被忽略，已有主题可继续订阅）。`seq` 可选，为有限数字时按主题尝试从历史重放。 |
| 取消订阅 | `{"t":"unsub","topics":["chat"]}` | 移除主题；不返回确认消息。同样受单条最多 20 项、清洗规则约束。 |
| 设备上报 | `{"t":"device","deviceId":"d1","deviceName":"客厅音箱","volume":0.8,"rate":1}` | `deviceId` 缺失或空字符串：清除该连接的设备并广播设备列表。`deviceName` 缺省为 `未命名客户端`；`deviceId`、`deviceName` 截断到 64 字符；`volume` 限制在 `0..1`（默认 0.8），`rate` 限制在 `0.25..4`（默认 1.0）。变更后会向该用户所有连接推送 `music` 主题的 `{"type":"devices","devices":[{"id","name","volume","rate"}]}`（按名称拼音/ID 排序）。 |
| 心跳 | `{"t":"ping","id":"abc"}` | `id` 可为字符串（截断 128 字符）或数字；服务端回 `{"t":"pong","id":...}`；无效 `id` 则省略 `id`。 |

订阅消息处理完成后，服务端会立即再发送一条 `haven` 消息（携带当前完整主题列表），随后才进行历史重放。

### 1.3 服务端消息

| 消息 | 结构 | 说明 |
| --- | --- | --- |
| 握手 | `{"t":"haven","connId":"<ULID>","serverTime":1700000000000,"topics":[],"buildId":"<构建ID或null>"}` | 连接建立后立即发送；每次 `sub` 后也会再次发送更新后的 `topics`。`connId` 为本次连接的 ULID，可作为剪贴板 `clientConnId` 或 `device` 关联标识；`buildId` 为前端构建 ID，无法获取时为 `null`（键始终存在）。 |
| 事件 | `{"t":"event","topic":"chat","seq":42,"ts":1700000000000,"data":{...}}` | `seq` 是当前进程内跨所有主题单调递增的全局序号；`ts` 为事件时间。 |
| 心跳响应 | `{"t":"pong","id":"abc"}` | 仅响应客户端 `ping`；`id` 保留原类型（字符串/数字），缺失时省略。 |
| 重同步 | `{"t":"resync","topics":["chat"]}` | 请求的 `seq` 已超出该主题历史可重放范围时发送（见 1.4）。 |
| 主动关闭 | `{"t":"bye","reason":"shutdown"}` | 服务端会在优雅关闭前发送（随后发送 WebSocket Close 帧）。 |

### 1.4 历史与重放

- 每个主题最多保留最近 **500** 条历史上限；同一进程内所有主题共享全局 `seq`。
- 只有**广播型**事件（`publish` / `targets == nil` 的事件）进入历史；面向单个用户/连接的事件（`pushToUser`、`pushToUsers`、`publishToUserExcept*`）不写入历史，因此无法断线重放。
- `sub` 带数字 `seq` 时，对本次消息中的每个主题依次重放 `seq` 之后的历史：
  - 重放总预算为 **200** 条事件（跨本次订阅的所有主题共享）。
  - 如果 `seq < 主题第一条历史 seq - 1` 或 `seq > 主题最后一条历史 seq`，该主题发送 `resync`（`topics` 只含该主题）。
  - 主题历史为空时不发送 `resync`，也不重放。
  - 处于重放区间但超过 200 条预算时，只发送前 200 条，剩余不补发。

### 1.5 心跳、缓冲与关闭码

- 服务端心跳周期 **30 秒**：发送 WebSocket 控制帧 `Ping`，并检查上一条 `Pong` 是否到达；未到达则直接断开（不发送 `bye`）。心跳同时校验登录会话有效期与用户 active 状态，以及 `min(session.expiresAt, session.createdAt + maxLifetimeDays)`。
- 前端应用层建议每 25 秒发送 `{"t":"ping","id":...}`，10 秒内未收到任何服务端消息视为链路假死并重连。
- 服务端写超时 **10 秒**；发送队列容量 **256** 条；单连接待发送缓冲上限 **1 MiB**。队列满或缓冲超限时丢弃当前事件并保留连接（客户端应在重连、窗口重新获得焦点/回到前台时补拉全量；定向推送事件无法通过 `seq` 重放）。
- 优雅关闭流程：先发送 `bye` 帧，再发送 Close 帧；若 250ms 内未完成则强制关闭。停机时等待排空最多 500ms，然后强制关闭剩余连接。
- 关闭码：
  - `1000`：客户端正常关闭。
  - `1001`（Going Away）：服务端停机 / hub 已关闭时关闭连接（`bye.reason = "shutdown"` 或关闭原因）。
  - `1008`（Policy Violation）：超过每用户 10 个连接，淘汰最旧连接（`bye.reason = "too many connections"`）。
  - `4001`：会话失效/过期/被吊销、账号变更/停用、2FA 重置、改密等（`bye.reason` 为具体原因，如 `session expired`、`session revoked`）。
  - 普通断线/网络错误/队列满丢弃事件不会关闭连接；底层断开时对端可能看到 `1006` 等异常关闭码。
- Close reason 会截断到最多 123 字节（UTF-8 边界安全）。

### 1.6 主题与事件负载

已知主题（后端实际会推送；前端默认订阅以下 16 个）：

`notify`、`chat`、`auth`、`user`、`music`、`wallpapers`、`images`、`clipboard`、`files`、`tasks`、`notes`、`reminders`、`bookmarks`、`shares`、`ssh`、`search`。

> 主题名本身不做白名单限制（除长度 <=128 外），但只有上述主题有业务事件。

事件 `data` 负载说明（均为对象；未列出的字段以接口响应模型为准）：

- `notify`：`{"notification": Notification}`，结构同 `GET /api/notifications` 的 `Notification`；任务失败通知也走此结构。
- `chat`：聊天/好友/群组实时事件，按 `kind` 区分（无 `kind` 时为新消息事件）：
  - 新消息：`{"conversationId":"...","message": ChatMessage}`（`message.mine` 按接收者计算）。
  - `messages-recalled`：`{"kind":"messages-recalled","conversationId":"...","ids":[...],"messages":[...ChatMessage]}`。
  - `messages-deleted`：`{"kind":"messages-deleted","conversationId":"...","ids":[...],"messages":[...ChatMessage],"conversation": ChatConversation}`（仅文件传输助手，`messages` 为引用被删消息的回复更新）。
  - `conversation-cleared`：`{"kind":"conversation-cleared","conversationId":"...","clearedAt":123,"clearedId":"..."}`（`clearedId` 为清空边界消息 ID，清空全部时不带或为空串）。
  - `conversation-read`：`{"kind":"conversation-read","conversationId":"..."}` 或 `{"kind":"conversation-read","conversationIds":[...]}`。
  - `all-read`：`{"kind":"all-read"}`。
  - `conversation-pinned`：`{"kind":"conversation-pinned","conversationId"?:...,"conversationIds":[...],"pinned":bool}`。
  - `conversation-removed`：`{"kind":"conversation-removed","conversationId":"...","peerId":"..."}`，批量时为 `conversationIds`/`peerIds`。
  - `friend-request`：`{"kind":"friend-request","request": FriendRequest}`。
  - `friend-accepted`：`{"kind":"friend-accepted","friend": ChatUser,"conversation": ChatConversation}`。
  - `friend-request-rejected` / `friend-request-cancelled`：`{"kind":"...","requestId":"..."}`。
  - `friend-remark`：`{"kind":"friend-remark","friendId":"...","remark":"..."}`。
  - `friend-muted`：`{"kind":"friend-muted","friendId"?:...,"friendIds"?:[...],"muted":bool}`。
  - `friend-removed`：`{"kind":"friend-removed","friendId"?:...,"friendIds"?:[...]}`。
  - `group-updated`：`{"kind":"group-updated","conversationId":"..."}`。
  - `group-members-changed`：`{"kind":"group-members-changed","conversationId":"...","added":[...],"removed":[...],"updated"?:[...]}`。
  - `group-muted`：`{"kind":"group-muted","conversationId":"...","muted":bool}`。
  - `group-removed`：`{"kind":"group-removed","conversationId":"..."}`。
  - `nudge`：`{"kind":"nudge","conversationId":"...","peerId":"..."}`。
  - `presence`：`{"kind":"presence","userId":"...","online":bool}`。
  - `user-profile`：`{"kind":"user-profile","user":{"id","username","displayName","avatar","updatedAt"}}`。
- `auth`：
  - `{"kind":"login","sessionId":"...","method":"password|register|passwordless","device":{"browser","os","mobile","label"},"ip":"...","at":123}`（推给该用户的其他登录会话，不含本次会话）。
  - `{"kind":"login-request","requestId":"...","choices":[...],"ip":"...","userAgent":"...","expiresAt":123}`（免密登录待批准请求）。
- `user`：
  - `{"kind":"account-settings","settings":{"stealth","allowRemoteLogin","forwardEnabled","forwardUrl","twoFactorEnabled"}}`。
  - `{"kind":"wallpaper-slots","slots":{"desktop":Wallpaper|null,"mobile":Wallpaper|null}}`。
- `clipboard`：`{"text":"...","source":"...","updatedAt":123,"fromConnId":"..."}`；保存时若提供并验证了 `clientConnId`，则该来源连接不会收到推送。
- `files`：秒传后台落盘结果：`{"type":"file-ready","path":"...","name":"...","size":123,"entry": FileEntry}` 或 `{"type":"file-copy-failed","path":"...","name":"...","message":"..."}`。
- `tasks`：`{"task": TaskView}`（任务创建/进度/状态变化，按节流频率推送）。
- `notes`：
  - `{"kind":"note-created","note": NoteSummary}`；`{"kind":"note-updated","note": NoteSummary,"changed":[字段名...]}`。
  - `{"kind":"note-reordered","ids":[...],"notebookId":...,"parentNoteId":...,"sortOrder":...}`。
  - `{"kind":"note-deleted|note-restored|note-purged","ids":[...]}`。
  - `{"kind":"note-moved","ids":[...],"notebookId":...,"notes":[NoteSummary...]}`。
  - `{"kind":"trash-emptied"}`；`{"kind":"notes-imported","notebookId":...,"count":n}`。
  - `{"kind":"folder-created","folder": Notebook}`；`{"kind":"folder-updated","folder": Notebook,"previousParentId":...,"siblings"?:[{"id","sortOrder"}]}`。
  - `{"kind":"folder-deleted","ids":[...],"rootId":"..."}`；`{"kind":"folder-restored|folder-purged","ids":[...]}`。
- `reminders`：`{"kind":"reminder-created|reminder-updated","reminder": Reminder,"counts": ReminderCounts}`、`{"kind":"reminder-deleted","ids":[...],"counts":...}`、`{"kind":"reminder-cleared","removed":n,"counts":...}`、`{"kind":"reminder-bulk","action":"complete|uncomplete|pin|unpin|delete","ids":[...],"doneAt"?,"pinned"?,"counts":...}`。所有事件都附带最新 `counts`。
- `bookmarks`：`{"kind":"bookmark-created|bookmark-updated","bookmark": Bookmark}`、`{"kind":"bookmark-trashed|bookmark-restored|bookmark-purged","ids":[...]}`、`{"kind":"bookmark-moved","ids":[...],"groupId":...}`、`{"kind":"bookmark-reordered","ids"?:[...],"bookmark"?:Bookmark,"groupId":...}`、`{"kind":"bookmark-icon","id":"...","icon":"..."}`、`{"kind":"group-created|group-updated","group": BookmarkGroup,...}`、`{"kind":"group-removed","ids":[...]}`、`{"kind":"group-reordered","ids":[...],"parentId":...}`、`{"kind":"bookmarks-imported","groups":n,"bookmarks":n,"skipped":n}`。
- `shares`：`{"type":"shares"}`（分享列表变化，客户端重新拉取）。
- `search`：`{"kind":"engines","items":[SearchEngine...],"currentEngineId":...}`、`{"kind":"history","item": SearchHistoryEntry}`、`{"kind":"current-engine","engineId":"..."}`、`{"kind":"history-cleared"}`、`{"kind":"bookmark-history","item": BookmarkHistoryEntry}`、`{"kind":"bookmark-history-cleared"}`。同一用户的搜索事件按变更顺序串行推送；定向推送不进入历史，断线或丢弃后由客户端全量补拉。
- `music`：`{"type":"library"}`、`{"type":"playlists","userId":"..."}`、`{"type":"favorite","ids":[...],"favorite":bool}`、`{"type":"playback","state": MusicPlaybackState}`、`{"type":"devices","devices":[...]}`、`{"type":"remote","targetDeviceId":"...","from":{"id","name"},"command":{...}}`（`command` 为 `MusicRemoteCommand`，含 `playTrack` 时的 `queue`/`queueTracks`）。
- `images` / `wallpapers`：`{"type":"library"}`（相应资源库变化，客户端重新拉取）。
- `ssh`：`{"type":"hosts"}` 或 `{"type":"quick"}`（SSH 主机树 / 快捷命令变化）。
- 其它未列主题：可能是任意 JSON 对象，按对应业务约定处理。

---

## 2. SSH 终端 `/ws/terminal`

### 2.1 连接与鉴权

- 端点：`GET /ws/terminal?hostId=<ULID>&key=<可选>`。
- 必须同源：请求必须携带且仅携带一个 `Origin` 请求头，且与请求来源同源；缺失、多值或不同源在升级前返回 `403`。
- 鉴权复用 Cookie `sid`；未登录/会话无效时**仍会完成 WebSocket 升级**，随后发送错误帧并以 **4001** 关闭。服务停机中在升级前返回 `503`。
- `hostId` 缺失或主机配置解析失败：升级后发送错误帧并以 **4004** 关闭。
- `key` 可选，格式 `^[A-Za-z0-9_-]{1,128}$`（不匹配则忽略）。同一用户使用相同 `key` 再次连接会立即关闭旧终端连接（不发送 `bye`）。
- 限制：
  - 每用户最多同时 **20** 个终端会话，超出以 **4029** 关闭。
  - 升级尝试每用户每分钟最多 **240** 次，超出以 **4029** 关闭。
  - 读取上限 **256 KiB**。
  - 写超时 **10 秒**；心跳周期 **25 秒**（同时发送 WebSocket 控制帧 Ping 与 JSON `{"t":"ping"}`）；超过 **100 秒**无任何客户端消息/Pong 判定失联并直接关闭。
  - 终端生命周期与登录会话有效期绑定，会话到期/被吊销/账号变更时关闭连接（**4001** 及具体 reason）。服务端关闭（`shutdown`）时发送 Close 帧 **1012**，reason 为 `shutdown`（不发送 JSON `close` 帧）。

### 2.2 客户端消息

| 消息 | 结构 | 说明 |
| --- | --- | --- |
| 输入 | `{"t":"input","data":"ls\r"}` | 写入 SSH 标准输入（`data` 必须为字符串；SSH 尚未就绪时丢弃）。 |
| 调整终端 | `{"t":"resize","cols":120,"rows":40}` | `cols` 限制在 `20..500`（默认 80），`rows` 限制在 `5..200`（默认 24）；非数字/0 使用默认值。SSH 就绪前会记住尺寸，就绪后 `WindowChange`。 |
| 心跳 | `{"t":"ping"}` | 服务端回 `{"t":"pong"}`。 |

无效 JSON 或非对象消息被忽略。

### 2.3 服务端消息

| 消息 | 结构 | 说明 |
| --- | --- | --- |
| 就绪 | `{"t":"ready"}` | SSH 连接、PTY（`xterm-256color`）和 Shell 创建完成后发送，之后开始转发输出。 |
| 输出 | `{"t":"data","data":"..."}` | SSH stdout/stderr 的 UTF-8 文本（跨分片解码，非法字节安全替换）。 |
| 心跳 | `{"t":"ping"}` | 每 25 秒发送一次，同时伴随 WebSocket 控制帧 Ping。 |
| 心跳响应 | `{"t":"pong"}` | 响应客户端 `{"t":"ping"}`。 |
| 关闭通知 | `{"t":"close","reason":"session expired"}` | 在发送 Close 帧之前发送（`reason` 同关闭原因，如 `session expired`、`session invalid`、`ssh closed`、`shell exited`、账号/会话变更原因；服务端 `shutdown` 时不发送此帧）。 |
| 错误 | `{"t":"error","code":4001,"message":"...","retryable":false}` | 升级前/连接阶段失败时发送（`failUpgrade`）；`code` 为重试相关关闭码，`retryable` 表示是否可重试。SSH 建连后启动 Shell 失败时发送 `{"t":"error","message":"..."}` 后以 **1011** 关闭（无 `code`/`retryable`）。 |

### 2.4 关闭码

| 关闭码 | 含义 | 典型 reason |
| --- | --- | --- |
| `1000` | SSH 连接关闭或 Shell 正常退出 | `ssh closed` / `shell exited` |
| `1011` | SSH 连接/PTY/Shell 创建失败（`failSession`） | `terminal error` |
| `1012` | 服务端重启/停机 | `shutdown` |
| `4001` | 登录会话无效/过期/被撤销、账号变更，或终端会话过期 | `session invalid` / `session expired` / 具体吊销原因 |
| `4004` | 主机不存在或缺少 `hostId` | `host not found` |
| `4029` | 升级过于频繁或并发终端数超过 20 | `too many requests` / `too many sessions` |

Close reason 会按 UTF-8 边界截断到最多 120 字节。
