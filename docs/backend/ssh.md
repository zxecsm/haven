# SSH 与 SFTP · 后端逻辑

对应源码：`backend/internal/httpapi/ssh_routes.go`、`ssh_service.go`、`ssh_types.go`、`ssh_connect.go`、`ssh_quick_service.go`、`ssh_repo.go`、`ssh_terminal.go`、`ssh_sftp.go`、`ssh_sftp_routes.go`、`ssh_sftp_archive.go`、`ssh_sftp_tasks.go`。

接口字段见 `docs/API.md`。本模块包含：主机（终端配置）与分组树、快捷命令、命令历史、导出/导入、SSH 连接测试、
终端 WebSocket（`/ws/terminal`）与 SFTP 文件管理器。所有 REST/WS 入口都要求登录；数据按用户隔离。
模块通过 `ssh` 实时主题推送 `{type:"hosts"|"quick"|"history"}`（见 `realtime.md`）。

---

## 一、通用约定

### 1. 配置项（默认值）

- 数量上限 `Limits.SSH`：`Hosts=1000`、`Groups=200`、`GroupDepth=4`（分组最大嵌套层数）、`QuickGroups=100`、
  `QuickCommandsPerGroup=200`、`QuickCommandsTotal=2000`。`/ssh/tree` 一次拉取全部数据，上限分别收紧为 2000 / 500 / 500 / 200 / 500 / 5000；旧配置超限时加载阶段压到新上限。
- 批量操作单次最多 `Limits.Bulk`（默认 5000）项。
- 连接测试限流 `RateLimits.SSHTestPerMinute`（默认 5 次/分钟/用户），作用于 `/hosts/:id/test` 与 `/test`。
- 运行参数 `SSH`（管理后台「SSH 连接与会话」动态配置）：`ConnectTimeoutSeconds=9`、`TestTimeoutSeconds=12`、`KeepaliveIntervalSeconds=15`、`KeepaliveTimeoutSeconds=10`、`TerminalHeartbeatIntervalSeconds=25`、`TerminalHeartbeatTimeoutSeconds=100`（须大于心跳间隔）、`SFTPIdleTimeoutMinutes=30`、`MaxTerminalSessionsPerUser=20`、`MaxSftpSessionsPerUser=4`；保存后对新建立的连接/会话生效。其中 `sshTerminalHeartbeatIntervalSeconds`、`sshMaxTerminalSessionsPerUser` 通过 `GET /api/users/limits` 同步给前端，用于终端主动探活间隔与终端标签页上限。
- 凭据字段限制：密码/口令 ≤10000 字符，私钥 ≤50000 字符；主机名 ≤255；用户名 ≤100；分组名 ≤64；主标题截断到 100；
  快捷分组/命令标题 ≤64（清理后 1-64）；快捷命令 ≤10000；终端/管理器路径 ≤4096，文件名 ≤255。

### 2. 凭据与安全

- 主机凭据（`password` 或 `privateKey`+`passphrase`）用配置密钥加密后存库，列表/树/更新响应只返回 `hasSecret`；
  仅 `GET /hosts/:id` 解密返回明文凭据。
- 连接目标解析：拒绝包含空白的主机名；IP/域名解析结果若命中内置私网/回环/保留地址拦截规则，只有超管
  （`isSuperadmin=1` 或 `role="superadmin"`）可连接，普通用户返回 400「目标地址不允许访问」；域名解析超时 5 秒。
- 主机密钥 TOFU：首次连接记录 `sha256` 指纹（按用户+小写主机名+端口）；已保存配置连接时首次自动记录，
  未保存配置的临时测试（`/test`）只校验已存在指纹、不新增；指纹不一致直接拒绝连接。
- 凭据只在建立连接时使用；终端会话建立后不保留明文配置。

### 3. 后台与清理

- 修改主机地址/端口且无同用户其它主机引用原地址时，删除该地址的已知主机指纹；删除主机后同样按「无引用才删除」清理。
- 修改连接相关字段（地址/端口/用户名/认证方式/凭据）或删除主机时，立即关闭该主机上该用户的全部终端与 SFTP 会话。
- 终端与 SFTP 会话均绑定登录会话：登录会话失效、被吊销、超时或账号停用时会被关闭；账号级登出/密码变更等钩子
  会按用户/登录会话/保留会话关闭它们。

---

## 二、主机与分组树

### 1. 路由（`/api/ssh`，需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/tree` | 返回全部分组与主机（扁平数组，含排序值） |
| GET | `/export` | 导出主机/快捷命令（JSON 附件） |
| POST | `/import` | 导入配置 |
| POST | `/hosts` | 新建主机（201） |
| GET | `/hosts/:id` | 主机详情（含解密凭据，`Cache-Control: no-store`） |
| PATCH | `/hosts/:id` | 修改主机（部分字段） |
| DELETE | `/hosts/:id` | 删除主机（204） |
| POST | `/hosts/batch/delete` | 批量删除主机 |
| POST | `/hosts/batch/position` | 批量移动/排序主机 |
| POST | `/hosts/:id/known-host/reset` | 清除该主机地址的已知主机指纹 |
| POST | `/hosts/:id/test` | 测试已保存主机连接（限流） |
| POST | `/test` | 直接用表单凭据测试连接（限流，不保存） |
| POST | `/groups` | 新建分组（201） |
| PATCH | `/groups/:id` | 修改分组名称/父级 |
| DELETE | `/groups/:id` | 删除分组（204） |
| POST | `/groups/batch/delete` | 批量删除分组 |
| POST | `/groups/batch/position` | 批量移动/排序分组 |

### 2. 校验

- `:id` 必须为 ULID，否则 400；所有读写按 `user_id` 过滤，非本人资源一律 404/400（分组不存在）。
- 主机字段：`title` 去空白后非空并截断 100；`host` 去空白、非空、无空白、≤255；`username` 去空白、1-100；
  `port` 1-65535（创建缺省 22）；`authType ∈ password|key`；`password`、`privateKey`、`passphrase` 可选字符串按开启字段
  覆盖/保留。创建与更新后整体校验必填有效凭据：密码方式必须有密码，密钥方式必须有私钥；否则 400。
- PATCH 至少提供一个可识别字段；`groupId` 允许 `null`（移到根）或本人分组 ID；`expectedUpdatedAt` 存在时须为正整数，
  与库中 `updatedAt` 不一致返回 409「主机已被其他设备修改，请刷新后重试」。
- 分组名去空白后 1-64（超长截断到 64，仍为空报错）；`parentId` 允许 `null`；分组层级不超过 `GroupDepth`；
  父分组必须为本人分组；不能移到自身或自己的子分组；移动子树时整体高度不能超限。
- 批量位置参数：`ids` 1..Bulk 且每个为 ULID；`beforeId`/`afterId` 互斥，可为 `null`；若锚点本身在被移动集合中则直接视为无操作返回成功。
- 新建主机数量达到 `Hosts` 上限报「终端最多保存 N 个」；新建分组达到 `Groups` 上限报「分组最多 N 个」。

### 3. 步骤与副作用

- **新建主机**：校验字段与分组 → 检查上限/乐观锁 → 必要时解密旧凭据、合并新凭据并重新加密 → 写入并设置 `sortOrder`
  （追加到组末尾）→ 若连接相关字段变化，清理旧地址指纹（无引用时）并关闭该主机已有连接 → 返回公开主机并推 `ssh:{type:"hosts"}`。
- **更新主机**：流程同上，但不重设 `sortOrder`（仅当补丁显式带 `sortOrder` 时才更新，改分组不会自动移到组末尾）。
- **读取树/详情**：树直接按用户列出分组+主机（按各自排序）；详情解密凭据失败返回 400「SSH 凭据解密失败，请重新保存」。
- **删除主机（单/批）**：单条校验存在后删除并清理无引用指纹；批量在事务中要求全部存在（任一不存在回滚并 404），
  删除后逐项清理指纹，提交成功后关闭各主机全部连接；批量返回 `removed` 数。
- **新建/更新分组**：校验父级、环与深度；新分组排在兄弟末尾。修改后子分组随父级移动（只改父引用，不重写子路径）。
- **删除分组（单/批）**：仅删除分组行本身，不做额外级联逻辑：数据库外键会把子分组一并删除（多级子树级联），
  直属与后代分组内主机的 `group_id` 置空（变为根级主机）；批量要求全部存在，否则整体回滚。
- **位置调整（主机/分组）**：去重并校验全部存在 → 校验目标分组/父级 → 以锚点计算插入位置，将「目标组/层级的其余项 + 移动项」
  重新连续编号 `sortOrder`；主机位置可跨组移动（更新 `groupId`）；分组位置可换父级并校验子树深度。锚点不在目标组/层级报错。
- 全部写操作成功后推 `ssh` `{type:"hosts"}`；读取不推送。

### 4. 连接测试

- `/hosts/:id/test`：按本人主机解析配置 → 解析地址与安全策略 → 9 秒超时拨号（整体 12 秒上下文）→ 成功后立即关闭连接；
  返回「连接成功」，失败统一映射为 400「连接失败：…」。
- `/test`：用创建级字段校验 + 必填凭据校验，不写库；解析地址后拨号测试，客户端提供的主机名用于指纹匹配但**不记住**新指纹
  （若已有指纹则严格比对）；成功不产生持久化数据。

---

## 三、导出与导入

- **导出** `GET /export?scope=hosts|quick|all&includeSecrets=true|false`（`scope` 默认 `all`，`includeSecrets` 为字符串
  `"true"|"false"` 默认 false）：返回 `{format:"haven-ssh", version:1, exportedAt, hosts?, quickCommands?}`。
  - `hosts` 部分包含分组（名称、完整路径、排序）和主机（含分组路径、排序，是否带明文凭据由参数决定；解密失败的凭据留空）。
  - `quickCommands` 部分包含分组及其命令（标题、内容、enter、排序）。
  - 响应头 `Content-Disposition: attachment; filename="haven-ssh-<scope>-<UTC日期>.json"`、`Cache-Control: no-store`。
- **导入** `POST /import`：
  1. 校验 `format="haven-ssh"`、`version=1`（其它 400）、可选 `exportedAt`；`hosts.groups`、`hosts.items`、
     `quickCommands.groups`、每组 `commands` 数组均受 Bulk 上限；字段逐个校验并带路径前缀错误。
  2. 对分组路径（`path` 或单 `name`、主机 `groupPath`）去空白，路径深度不得超过 `GroupDepth`，按浅到深排序后在单个事务中
     逐段查找/创建缺失分组（路径相同即复用，名称截断 64）；记录 `groupsCreated`。
  3. 主机按 `title+host+port+username` 去重：缺有效凭据（密码方式无密码或密钥方式无私钥）或已存在则计入 `hostsSkipped`；
     校验字段/数量上限后加密保存并挂到 `groupPath` 对应分组（找不到则挂根）；记录 `hostsImported`。
  4. 快捷命令按分组标题匹配或新建（受 `QuickGroups` 上限）；每条按 `分组+标题+内容` 去重（重复计入 `commandsSkipped`），
     校验总数与每组上限后追加；记录 `quickGroupsCreated`/`commandsImported`。
  5. 任一步失败整体回滚并返回错误。
  6. 成功后推 `ssh` 的 `hosts` 与 `quick` 事件，返回导入统计。导入不保留原 `sortOrder`（按追加顺序重排），也不导入 SSH 历史。

---

## 四、快捷命令与历史

### 1. 路由（`/api/ssh`，需登录）

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/quick` | 全部快捷分组（含命令） |
| POST | `/quick/groups` | 新建快捷分组（201） |
| PATCH | `/quick/groups/:id` | 重命名 |
| DELETE | `/quick/groups/:id` | 删除分组（204） |
| POST | `/quick/groups/:id/reorder` | 将分组移动到 `toId` 位置 |
| POST | `/quick/groups/batch/delete` | 批量删除分组 |
| POST | `/quick/groups/batch/position` | 批量排序（`ids` + `beforeId/afterId`） |
| POST | `/quick/commands` | 新建命令（201） |
| PATCH | `/quick/commands/:id` | 修改分组/标题/命令/enter（至少一项） |
| DELETE | `/quick/commands/:id` | 删除命令（204） |
| POST | `/quick/commands/:id/reorder` | 同组内按 `toId` 重排 |
| POST | `/quick/commands/:id/move` | 移动到 `groupId` 末尾 |
| POST | `/quick/commands/batch/delete` | 批量删除命令 |
| POST | `/quick/commands/batch/move` | 批量移动到 `groupId` |
| POST | `/quick/commands/batch/position` | 组内批量排序 |
| GET | `/history` | 最近最多 200 条命令历史 |
| POST | `/history` | 追加一条历史并返回最新列表 |

### 2. 校验与行为

- 分组标题去空白后 1-64（超长截断）；命令内容保留原文（1-10000 字符，正常创建/更新与导入均拒绝超长）且去空白后不能为空；`enter` 默认 false。
- 分组创建/导入不超过 `QuickGroups`；命令创建/移动不超过 `QuickCommandsTotal` 与 `QuickCommandsPerGroup`；
  移动命令到同组为无操作；批量移动只统计跨组项并校验总容量；所有 ID 必须属于本人。
- 重排/位置调整：用锚点插入后对可见序列从 0 连续重写 `sortOrder`；锚点不存在或命令不在同组报错，锚点被选中集合包含时无操作。
- 删除快捷分组仅删分组行，其下命令由数据库外键级联删除；批量删除要求全部存在，否则整体回滚。
- 每次快捷命令/分组写操作（含重排、移动、批量）成功后推 `ssh:{type:"quick"}`。
- 历史：`POST /history` 去空白后非空才写入，否则直接返回现有历史；写入后裁剪到最近 200 条；返回结果并推
  `ssh:{type:"history", items}`。`GET /history` 按新到旧返回字符串数组。

---

## 五、终端 WebSocket（`GET /ws/terminal`）

### 1. 连接

- 入口位于根引擎（非 `/api` 组），无鉴权中间件；`registerTerminalWS` 启动心跳协程。
- 建连顺序：
  1. 服务关闭中直接 503；`Origin` 必须存在且协议、主机、端口与请求来源完整一致，否则 403。
  2. 读取会话 Cookie 并解析登录会话（超时 10 秒）；无效则升级后发送失败帧并以代码 4001 `session invalid` 关闭。
  3. 每用户每分钟最多 240 次升级尝试，超出以 4029 `too many requests` 关闭；之后才读取 URL 参数：`hostId` 必填（缺失以 WS 失败帧返回 4004「缺少主机参数」），`key`（可选，`^[A-Za-z0-9_-]{1,128}$`）用于同一客户端槽位的重连替换，不合法则忽略。
  4. 每用户最多同时 20 个终端，超出 4029 `too many sessions`（提示重试）；同一 `key` 允许短暂占用第 21 槽等新会话就绪后再替换旧会话，若新会话失败旧会话不受影响。
  5. 解析本人主机连接配置（校验私网策略）并再次确认登录会话仍有效；失败发送各自错误帧（4004 host not found / 4001 session invalid）。
  6. 升级 WebSocket（单消息上限 256KB），注册会话并按登录会话当前截止时间设置过期定时器。
  7. 并发拨号 SSH：9 秒超时，打开会话、请求 `xterm-256color` PTY（初始 80×24）并启动 Shell；成功后发送 `{t:"ready"}`，
     且若带 `key` 则替换并关闭同 key 旧会话（4009 `session replaced`）。失败发送 `{t:"error", message:"SSH 连接失败：…"}` 并 1011 关闭。

### 2. 协议

- 服务端帧：`ready`、`data`（`{t:"data", data}`，stdout/stderr 合并为文本）、`ping`（控制帧 Ping 之外的应用层心跳）、
  `pong`、`error`（`message`）、`close`（`reason`，随后按关闭码关闭）。
- 客户端 JSON 帧：
  - `{t:"input", data}`：写入 Shell 标准输入；
  - `{t:"resize", cols, rows}`：列钳制 20-500、行 5-200（非法值回落 80×24），并调整远端 PTY；
  - `{t:"ping"}`：回 `{t:"pong"}`。
- 发往 SSH 输出按增量 UTF-8 解码，避免切分多字节字符；输入内容原样写入 Shell。

### 3. 心跳、过期与关闭

- 每 25 秒扫描：若距上次读活动/收到 Pong 超过 100 秒则强制断开；否则重新校验并刷新登录会话截止时间（会话失效关闭 4001），
  发送 WS Ping 控制帧与应用层 `{t:"ping"}`；写失败即清理。
- 登录会话截止时间取「会话自身过期时间」与「创建时间 + 会话最大有效期（默认 60 天）」较早者；定时到期重新查询，
  会话已失效或用户非 active 时以 4001 `session expired` 关闭。
- 主动关闭原因：主机被改/删（被移出或删除主机时 4004 `host not found`）、账号/登录会话失效或其它会话被踢（4001）、
  key 被新连接替换（4009）、服务关闭（1012 `shutdown`）、SSH 断开或 Shell 退出（1000，`close` 帧）。
- 清理时释放会话槽位、关闭 stdin/shell/SSH 连接、停止定时器；终端不落库、不记录输入输出。

---

## 六、SFTP 文件管理器

### 1. 会话生命周期

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| POST | `/sftp/sessions` | 建立 SFTP 会话（201，返回 `{id, home}`） |
| DELETE | `/sftp/sessions/:id` | 关闭会话（204） |
| GET | `/sftp/list` | 列目录（`sessionId`、可选 `path` 默认 `/`） |
| POST | `/sftp/mkdir` | 新建目录 |
| POST | `/sftp/create` | 新建空文件（201） |
| GET | `/sftp/read` | 读取小文本文件 |
| POST | `/sftp/write` | 保存文本文件（乐观锁 `expectedMtime`） |
| POST | `/sftp/rename` | 重命名/同目录改名 |
| POST | `/sftp/move` | 批量移动（任务） |
| POST | `/sftp/copy` | 批量复制（任务） |
| POST | `/sftp/mode` | 批量 chmod（任务） |
| POST | `/sftp/chown` | 批量 chown（任务） |
| POST | `/sftp/exists` | 检查若干文件名是否存在 |
| POST | `/sftp/delete` | 批量删除（任务） |
| POST | `/sftp/zip` | 压缩为 zip（任务） |
| POST | `/sftp/unzip` | 解压 zip（任务） |
| GET | `/sftp/download` | 下载文件（流式） |
| POST | `/sftp/upload` | multipart 上传单个文件 |

- **创建会话**：要求本人 `hostId`；每用户最多 4 个会话——达到上限时先淘汰该用户空闲超过 60 秒的最旧会话，
  仍超限返回 400「SFTP 会话过多，请先关闭旧文件管理器」。解析连接配置/地址与登录会话有效期，12 秒内拨号并建立 SFTP
  子系统（就绪等待 9 秒）；成功返回会话 ID 与由 `realpath(".")` 得到的 `home`（失败回落 `/`）。
- 会话绑定发起时的登录会话 ID 与过期时间，到期即关闭；空闲 30 分钟自动关闭，但有大文件传输/任务进行中会重新计时；
  主机被修改/删除、登录会话失效、账号级强制下线会关闭对应会话。关闭时先取消该会话运行中的任务并最多等待 5 秒让任务清理
  未完成目标，再断开 SFTP/SSH 连接。
- `sessionId` 在所有接口中必须为 ULID；不存在、不属于当前用户或已过期返回 404「SFTP 会话不存在或已过期」；
  登录会话失效返回 401「登录状态已失效，请重新登录」。

### 2. 路径、读取与写入

- 路径统一规范化为绝对 POSIX 路径（补 `/`、`path.Clean`、去尾斜杠）；列目录为根时保持 `/`。
- 文件名校验：去空白后 1-255 字节/字符，不得为 `.`/`..`、不得含 `/`、`\`、`\0`，不得以 `.haven-ow-` 开头或以
  `.haven-*.tmp` 命名（内部临时产物）；列目录会隐藏这些内部产物及 `.`/`..`。
- 列目录：每项返回名称、真实类型（`file`/`dir`/`symlink`）、类型、大小、毫秒 mtime、权限位（3 位八进制+可读文本）、
  UID/GID；目录与符号链接大小置 0；符号链接会解析前 200 个并补充 `linkTarget`、`linkTargetType`、`linkBroken` 以及目标
  类型/大小（相对链接按所在目录解析，解析失败标坏链）。
- 读取 `/read`：必须是普通可读非目录且大小 ≤1,000,000 字节；过大或前 8KB 判定为二进制（NUL 或大量控制字符）时
  只返回 `{type:"other"}`；文本返回 `{type:"text", data, mtime}`。
- 写入 `/write`：正文 0-1,000,000 字符；目标必须存在且非目录；`expectedMtime` 与当前 `mtime`（毫秒）不一致返回 409
  「文件已被其他操作修改，请重新打开后再保存」；采用临时文件+覆盖替换的原子写入，尽量保留原权限；返回新 `mtime`。
- 新建目录/文件：同名已存在（含符号链接）返回 409「同名文件或目录已存在」；新建文件内容为空。
- 重命名：目标为根目录拒绝；仅改当前目录内的名称；大小写不敏感服务端仅改大小写时通过临时名验证是否与另一个独立条目冲突，
  失败会尽量恢复原名；同大小写等价于无操作成功。
- 下载：目标必须为非目录；响应 `application/octet-stream` + `Content-Disposition: attachment; filename*=UTF-8''<转义名>`
  + `Content-Length`，期间标记会话活动。
- 上传：查询参数 `sessionId`、`path`（目标目录）、`name`、`conflict ∈ skip|rename|overwrite`（默认 `rename`）；
  只取 multipart 中第一个文件字段，其余字段丢弃；`skip` 遇同名直接成功返回 `skipped:true`；`rename` 按「name (2).ext」生成唯一名；
  `overwrite` 若目标是目录返回 409。先写临时文件再原子重命名（覆盖时保留旧权限位并处理不支持原子覆盖的服务端），
  失败/取消清理临时文件；返回最终 `name`。

### 3. 异步任务

- 批量操作（删除、移动、复制、权限、属主、压缩、解压）先同步校验参数、会话、根目录限制与目标目录（移动/复制/压缩的目标目录、解压目标父目录），
  通过后才启动后台任务（`app:"ssh"`，带 `sessionId`，返回 202 `{task}`，进度/取消/结果见 `tasks.md`）。操作会占用会话活动计数，任务期间阻止空闲回收；
  任务取消或会话关闭会中止并清理半成品。
- 批量路径先规范化去重，并折叠「父目录已包含的子路径」（只操作最外层），保持首次出现顺序；`paths` 1..Bulk；
  单条路径 1-4096 字符。
- **公共校验**：根目录禁止删除/移动/复制/压缩/改权限/改属主；移动/复制目标目录必须存在且为目录；上述根目录与目标目录校验在提交任务前同步执行并返回 4xx；
  `conflict ∈ error|rename|overwrite`（移动/复制默认 `error`），语义同文件管理器；比较路径时同时解析符号链接，
  防止把目录移动/复制到自身或其子目录；覆盖时若目标目录包含源路径也被拒绝。
- **删除**：递归删除目录/文件/符号链接（符号链接删除链接本身）；返回已删除路径列表。
- **移动**：优先原子重命名，服务端不支持重命名/跨设备时回退为「复制后删除源」；目标写入失败自动清理；若新目标已写入
  但清理源失败返回带 `PartialSuccess` 的部分成功错误，保留新目标、不删除；返回已移动目标。
- **复制**：递归复制目录/文件/符号链接（复制链接目标文本）；不支持的场景回退逐文件传输；任一项失败会删除当前未完成
  的目标，已完成项保留；返回已复制目标。
- **权限/属主**：`mode` 必须为 3 位八进制且 ≤0777，`uid`/`gid` 0-4294967295（0 表示保留原值/服务端语义），支持
  `recursive`；根目录返回 403；逐项成功路径累积返回。
- **压缩**：`dest` 默认 `/`，`name` 1-200 且不是内部产物名（自动补 `.zip`）；目标目录必须存在；压缩开始时先建临时 zip，
  跳过内部临时产物；同名顶层条目自动加 ` (2)` 等后缀避免重复路径；空目录写入目录条目；符号链接保存链接目标；
  完成后用唯一名称重命名，冲突时最多重试生成唯一名 100 次；失败删除临时文件；返回最终 `path`。
- **解压**：仅支持 `.zip` 普通文件；`dest` 缺省为压缩包同级以文件名（去 `.zip`）命名的目录，可指定目标路径（父目录必须存在、
  名称合法）；使用唯一目录名创建目标（冲突自动加后缀，最多 100 次），任一步失败递归删除整个目标目录。校验压缩包条目数
  `Limits.Files.UnzipMaxFiles`（默认 20000）、声明总解压体积 `UnzipMaxGb`（20GB）与压缩比 `UnzipMaxRatio`（200，含
  余量常数）；拒绝绝对路径/`..`/非法或内部产物文件名、重复条目、设备/管道等特殊文件；逐项创建目录与排他写入文件，返回
  解压目录信息。

### 4. 失败与边界

- 不支持删除/覆盖根目录；所有文件操作直接作用于远端服务器，不经本地落盘（上传/下载为流式）。
- 远端错误原样/经映射转为 HTTP 错误；批处理任务中途失败会保留已完成项并在结果/任务错误中体现。
- 重命名、写入、上传采用临时文件策略；Haven 自产的临时文件在列目录与压缩时被隐藏/跳过，避免用户误操作。
- 会话总数、会话有效期与空闲回收共同限制长时间占用；单用户 4 个 SFTP 会话、20 个终端会话。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：主机/分组树、凭据加密与 TOFU、导入导出、快捷命令与历史、终端 WebSocket、SFTP 会话与异步文件任务 | — |
| 2027-01-02 | 补充 SSH 列表整表加载对应的数量上限 | — |
