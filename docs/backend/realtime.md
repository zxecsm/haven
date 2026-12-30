# 实时通道 · 后端逻辑

对应源码：`backend/internal/httpapi/realtime_hub.go`、`push.go`、`presence_notify.go`。

接口字段见 `docs/API.md`。实时通道是一个位于 `/ws` 的 WebSocket 服务：客户端登录后用会话 Cookie 建连，
按主题（topic）订阅事件；服务端各业务模块通过 `pushToUser` / `publish` 系列函数广播数据变更。
终端 SSH WebSocket（`/ws/terminal`）独立实现，见 `docs/backend/ssh.md`。

---

## 一、连接与鉴权

### 1. 入口 `GET /ws`

1. 若实时中心未初始化或正在关闭，返回 503。
2. 校验 `Origin`（必须存在，且协议、主机、端口与请求来源完整一致），否则 403。
3. 从会话 Cookie 解析当前登录会话；无效未登录返回 401，解析异常返回 500。
4. 升级为 WebSocket（读缓冲 4KB、写缓冲 4KB；单条消息读取上限 64KB）。
5. 生成连接 ID（ULID），构建首帧 `haven` 消息并注册到 Hub。

### 2. 连接限制与驱逐

- 单用户最多 `realtimeMaxConnectionsPerUser`（10）条并发连接；超出时淘汰该用户最旧的连接：
  - 向被淘汰连接发送 `{t:\"bye\", reason:\"too many connections\"}` 并以关闭码 1008 关闭；
  - 任意被摘除的连接只要带有设备信息，都会触发该用户的设备列表广播。
- 单连接最多订阅 `realtimeMaxTopicsPerClient`（50）个主题；单条 `sub` 消息最多处理 20 个主题。
- 发送队列容量 256 条、待发缓冲上限 1MB；慢客户端会**丢弃超出部分的新事件但保留连接**（避免突发消息导致重连风暴）。
- 关闭流程：先尝试写 `bye` 帧与关闭帧，250ms 未完成则强制断开；服务端关闭时最多等待 500ms。

### 3. 心跳与会话失效

- Hub 首次有连接时启动心跳循环，默认间隔 30 秒（测试可调）。
- 每个周期对每条连接：
  1. 重新校验会话是否仍存在、所属用户是否 active、是否超过会话有效期或 `Sessions.MaxLifetimeDays`（默认 60 天）；失效则以关闭码 4001 `session expired` 关闭并推 `bye`。
  2. 判断连接是否存活：只有收到 Pong 回调才会把 `alive` 置为 true（读取消息不会更新该标记）；不存活则摘除。
  3. 发送 WebSocket Ping 控制帧；写入失败则摘除。
- 认证/会话层主动踢线：修改密码、吊销会话、禁用/删除账号/重置 2FA/变更角色等会调用 `closeAllUserConnections` 或 `closeOtherUserConnections`，关闭对应实时连接（同样带 `bye` 与 4001 关闭码），也会联动 SSH 终端连接。

---

## 二、协议消息

### 1. 服务端 → 客户端

| `t` | 字段 | 说明 |
| --- | --- | --- |
| `haven` | `connId, serverTime, topics, buildId?` | 建连首帧及每次 `sub` 后的确认，返回当前连接 ID、服务器时间、已订阅主题与当前前端构建 ID |
| `event` | `topic, seq, ts, data` | 主题事件；`seq` 全局递增，`ts` 为毫秒时间 |
| `resync` | `topics` | 回放时发现历史已丢失或 `since` 超范围，要求客户端重新拉取该主题全量状态 |
| `pong` | `id?` | 对客户端 `ping` 的响应，原样回传字符串（≤128）或数值 ID |
| `bye` | `reason` | 关闭前通知原因（连接过多、会话过期、账号变更、服务关闭等） |

### 2. 客户端 → 服务端

JSON 文本帧（非 JSON/非对象静默忽略）：

- `{"t":"sub","topics":[...],"seq":<数字可选>}`：
  1. 规范化主题（去空白、去重、长度 1-128、单条最多 20 个）。
  2. 在不超过 50 个主题上限内加入新主题，回复 `haven` 帧。
  3. 若带有限数值 `seq`，对该消息中的每个主题尝试回放 `seq` 之后的事件（全局每次最多 200 条）。
- `{"t":"unsub","topics":[...]}`：移除指定主题。
- `{"t":"device","deviceId","deviceName","volume","rate"}`：
  - 设置/清除本连接的播放设备信息（`deviceId` 为空表示清除；名称 ≤64，缺省「未命名客户端」；音量钳制到 0-1，倍速钳制到 0.25-4；首次创建缺省 0.8/1.0，同一连接已有设备时缺省沿用旧值）。
  - 变更后向该用户 `music` 主题推送 `{type:\"devices\", devices:[...]}` 汇总（按设备 ID 去重，取最近连接）。
- `{"t":"ping","id":...}`：立即返回 `pong`。

### 3. 主题历史与回放

- 只有**广播主题**（`publish`，目标为全体订阅者）会写入内存历史环形缓冲：每主题保留最近 500 条事件。
- 定向推送（`pushToUser*`，按用户目标过滤）**不写入历史**，不可回放。
- 回放规则：客户端给出 `seq`；若该主题历史为空则不回放；若 `seq` 落在历史范围之外（小于最早 `seq-1` 或大于最新 `seq`），返回 `resync`；否则按序补发所有 `seq > since` 的事件，受总条数预算 200 限制。
- 历史仅存于进程内存，重启后清空。

---

## 三、主题与事件一览

主题为字符串（如 `chat`、`notify`、`files`、`notes`、`music`、`ssh`、`shares`、`tasks` 等）；业务模块通过 `pushToUser`、`pushToUsers`、`pushToUserExceptConn`、`pushToUserExceptSession` 定向推送，或 `publish` 广播。

- 推送辅助统一走 `pushToUser`（同时调用注入的外部回调 `Deps.PushToUser` 与 Hub 广播）；`pushToUserExceptConn` 用于排除发起请求的连接（如剪贴板同步）；`pushToUserExceptSession` 用于排除触发操作的会话。
- 各模块的具体事件 `data` 结构由对应文档描述；实时层只保证信封格式（`t/topic/seq/ts/data`）与订阅过滤。
- 典型使用：`shares`（分享列表变化，`{type:\"shares\"}`）、`notify`（通知新增/已读/删除/清空）、`files`、`notes`、`bookmarks`、`music`、`ssh`、`tasks`、`search`、`user`（账号设置/壁纸槽位）、`auth`（无密码登录请求）、`wallpapers`、`images`、`reminders`、`chat`。

---

## 四、账号在线状态与好友通知

### 1. 在线判定

- 用户在线 = 当前至少存在 1 条已注册的实时连接。
- 首条连接建立（`addClient`）时若该用户此前无连接，触发一次 `online=true` 的在线状态钩子；最后一条连接摘除（主动断开、心跳失败、被踢）时触发 `online=false`。服务关闭期间的摘除**不触发**状态钩子。
- 摘除连接时若该连接携带设备信息，会广播该用户的 `music` 设备列表更新。
- 在线状态钩子由在线状态通知模块注册（`initPresenceNotifications`，幂等）。

### 2. 好友上线/离线通知（`presence_notify.go`）

1. 收到 `online=true`：
   - 若该用户处于待确认的离线防抖中，取消定时器并直接返回（不重复通知）；
   - 若此前已记录为在线，忽略；
   - 否则标记为在线并立即通知所有好友。
2. 收到 `online=false`：
   - 重置同用户已有定时器，延迟 `Chat.PresenceOfflineDelaySeconds`（默认 15 秒）后确认；
   - 定时到期时若用户仍在线则忽略；否则清空在线记录并通知所有好友离线。
3. 通知发送（上线与离线相同）：
   - 跳过非 active 与隐身（`Stealth=1`）用户；
   - 遍历其全部 active 好友，读取好友对该用户的备注与免打扰标记；
   - 计算双方单聊会话 ID（若有），为每个好友写入 `kind=presence` 站内通知：
     - 标题为「备注（无则显示名/用户名） 上线了/离线了」，`app=chat`；
     - `payload={conversationId, peerId, online, avatar}`，好友免打扰时附加 `silent=true`；
     - `dedupeKey=\"presence:<用户ID>\"`，好友未读时原地更新；
   - 同时向该好友 `chat` 主题推送 `{kind:\"presence\", userId, online}`。
4. 通知中心外部转发会按用户转发配置处理（见 `notifications.md`；静默通知不外发）。

---

## 五、失败与边界

- `/ws` 建连失败不影响 REST 接口；Hub 未初始化时所有推送安全空操作。
- 订阅/退订、消息格式错误、非法主题或超上限均静默忽略，不断开连接（`sub` 只回复当前有效主题）。
- 定向推送只发给订阅了该主题且满足目标/排除条件的连接；广播主题才进入历史。
- 广播事件遇到序列化失败会以 `data=null` 发送。
- 服务关闭时：标记关闭、停止心跳、向全部连接发送 `bye`+关闭帧并等待有限时间后强断；关闭后新连接返回 503。
- 在线通知依赖数据库迁移/用户状态检查，失败仅丢弃该次通知并记录调试日志，不阻塞连接流程。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：WebSocket 建连鉴权、协议消息、主题历史回放、连接限制、心跳会话失效、在线状态与好友上下线通知 | — |
