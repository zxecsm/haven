# 管理后台 · 后端逻辑

对应源码：`backend/internal/httpapi/admin_config.go`、`admin_overview.go`、`admin_metrics.go`、`admin_restart.go`、`admin_logs.go`、`admin_users.go`、`admin_presence.go`。

接口字段见 `docs/API.md`。本模块包含系统配置读写、公开 API Key 与敏感字段密钥轮换、运行监控、数据库维护、服务重启、日志查询以及用户管理。
所有 `/api/admin` 路由先经过登录与管理员校验，再按接口要求区分超级管理员。

---

## 一、入口与权限

### 1. 路由与权限矩阵

所有路由挂在 `/api/admin` 下，统一经过 `requireAuth()` 与 `requireAdmin()`（未登录 401，非管理员 403）。
超级管理员判定：`PublicUser.role="superadmin"`（数据库 `is_superadmin=1` 或 `role="superadmin"`）。

| 范围 | 方法与路径 | 额外权限 |
| --- | --- | --- |
| 配置 | `GET /config`、`PUT /config` | 管理员 |
| 公开 API | `POST /public-api/rotate` | 超级管理员（处理器内校验） |
| 监控 | `GET /overview`、`/runtime`、`/metrics`、`/resources` | 管理员 |
| 数据库 | `POST /vacuum` | 超级管理员 |
| 服务 | `POST /server/restart` | 超级管理员 |
| 密钥 | `POST /secret-key/rotate` | 超级管理员 |
| 日志 | `GET /logs`、`/logs/stats` | 管理员 |
| 用户 | `GET/POST /users`、`POST /users/batch`、`PATCH /users/:id/status`、`PATCH /users/:id/role`、`POST /users/:id/password`、`POST /users/:id/2fa/reset`、`POST /users/:id/transfer-superadmin`、`GET/DELETE /users/:id/sessions`、`DELETE /users/:id/sessions/:sessionId`、`DELETE /users/:id` | 管理员，部分操作仅超级管理员 |

- 非超级管理员访问受 `requireSuperadmin()` 保护的接口返回 403「只有超级管理员可以访问」。
- `POST /public-api/rotate`、密钥/角色相关校验在处理器内部执行，非超级管理员同样返回 403。
- 用户路由中 `:id` 与 `:sessionId` 必须是 ULID，否则 400；目标用户不存在返回 404「用户不存在」。
- `registerAdminRoutes` / `registerAdminConfigRoutes` 共用幂等保护，同一实例只会注册一套完整路由。

### 2. 用户管理保护规则

- `adminAssertCanManage(actor, target)`：目标为超级管理员 → 403「不能操作超级管理员」；操作者非超级管理员且目标 `role=admin` → 403「管理员不能操作其他管理员」。
- `adminProtectTarget`（停用、删除前使用）：先拒绝操作自己（400「不能对自己执行该操作」），再执行 `adminAssertCanManage`；若目标是管理员或超级管理员且当前启用状态管理员数 ≤1 → 400「至少需要保留一个启用状态的管理员」；停用已停用用户 → 400「该用户已经是停用状态」。
- 角色修改另有规则：仅超级管理员；不能修改超级管理员；不能修改自己；角色只允许 `admin|member`。
- 超级管理员转移接口 `POST /users/:id/transfer-superadmin` 恒返回 403「超级管理员不允许转移」。

### 3. 审计日志

- 用户操作统一由 `adminAudit` 以 warn 级别记录「管理员操作：`<action>`」，附带 `adminId`、`action`、`targetIds` 及附加字段。
- 配置、密钥、公开 API Key、VACUUM、重启等使用各自固定消息写 warn/info 日志，具体见对应操作。

---

## 二、配置与密钥

### 1. 读取配置 `GET /config`

1. 读取当前配置快照并构建 `adminPublicConfig`。
2. 公开 API 部分只返回 `enabled/tokenPrefix/hasToken/allowAnonymous/rateLimitPerMinute/randomWallpaper/favicon`，绝不返回 `tokenHash` 或其他密钥材料。
3. 响应额外包含 `secretKeyId`（当前密钥 ID）。
4. 非超级管理员还会被裁剪隐藏字段：
   - `customHead`、`customBody` 置空；
   - `files.allowConfigDir` 置为 `false`；
   - `publicApi.enabled=false`、`publicApi.tokenPrefix=""`、`publicApi.hasToken=false`（匿名访问、限流和功能开关仍返回）。
5. 只读，无副作用。

### 2. 修改配置 `PUT /config`

1. 解析 JSON 对象，只收集已知顶层键：`allowRegister/files/uploads/sessions/security/shares/logs/notifications/limits/rateLimits/retention/bookmarks/chat/ssh/operations/runtime/customHead/customBody/publicApi`；未知键被忽略，一个已知键都没有时返回 400「至少提供一个配置项」。
2. `publicApi` 中的 `tokenHash`、`tokenPrefix` 会被丢弃，Token 只能通过轮换接口生成。
3. 将补丁深合并到当前配置的 JSON 表示后重新解码为 `FileConfig`；字段类型错误返回 400「参数：配置格式不正确」。
4. 若补丁包含 `runtime.trustProxy`，额外校验其格式：预设词（`off/0/false/no/on/true/yes/all/proxy/loopback/linklocal/uniquelocal`）、0-100 的纯数字，或逗号分隔的 IP/CIDR 列表，不合法返回 400「Trust Proxy 配置不合法」。
5. 调用 `config.Validate()` 做范围与组合校验，失败返回 400「参数：…」。
6. 非超级管理员只允许修改 `shares` 与 `runtime.logLevel`；提交其他键或 `runtime` 中除 `logLevel` 外的字段返回 403「只有超级管理员可以修改日志、配额、限流、安全和上传配置」。
7. 在配置存储中再次合并、校验并原子写回 `config.json`；写盘失败时内存快照不变并返回错误。
8. 保存成功后热更新：`trust.update(runtime.trustProxy)`；若补丁显式包含 `runtime.logLevel`，调用 `logging.SetLevel` 更新进程日志级别。
   - 副作用边界：日志级别更新在配置已落盘后执行；若该步失败，配置已生效但接口返回错误。
9. 以 warn 级别记录「管理员更新系统配置」，附带 `adminId` 与排序后的修改字段名。
10. 返回按当前操作者裁剪后的公开配置（同 `GET /config`）。

配置范围与兼容：

- `config.Validate()` 对所有数值配置项做上下限及字段联动校验，前端输入框使用相同范围。整表拉取、没有虚拟列表的配额上限按默认值 2–5 倍收紧：`limits.notes.folders` 2000、`limits.bookmarks.groups` 2000、`limits.search.engines` 200、`limits.search.history` 1000、`limits.files.favorites` 1000、`limits.files.history` 1000、`limits.ssh.hosts` 2000、`limits.ssh.groups` 500、`limits.ssh.quickGroups` 200、`limits.ssh.quickCommandsPerGroup` 500、`limits.ssh.quickCommandsTotal` 5000、`limits.chat.groupMembers` 1000、`limits.tasks.history` 1000、`limits.music.playlistTracks` 5000；其余服务端分页或虚拟列表的配额保持原上限。上传类中 `uploads.musicVideo` 补上上限 100GB（与其它上传大小上限一致）。
- 加载 `config.json` 时 `clampLegacyLimits` 会把上述收紧字段中超过新上限的旧值压到新上限再校验并写回，避免升级后因旧值超限无法启动；低于下限、类型错误等仍然拒绝启动。通过 `PUT /config` 新保存的值严格按新范围校验。
- 数量类配额是软上限：调低不删除现有数据，超限时只拦截新增/导入/移动，删除到低于上限后恢复；具体各模块行为见 `notes.md`、`bookmarks.md`、`music.md` 等。

### 3. 轮换公开 API Key `POST /public-api/rotate`

1. 校验操作者为超级管理员。
2. 调用 `id.TimedTokenNow("hapi", 24)` 生成 `hapi_<时间戳>_<随机体>` Token；展示提示为 `hapi_<随机体前 6 位>`（`Hint` 不含时间戳）。
3. 计算 Token 明文的 SHA-256 十六进制哈希，更新配置中的 `publicApi.tokenHash` 与 `publicApi.tokenPrefix` 并原子落盘。
4. 以 warn 级别记录「管理员轮换公开接口 Key」，只记录提示前缀，不记录明文。
5. 返回 `{ token, prefix }`；明文 Token 只在此响应出现一次。
6. 旧 Token 在下一次公开 API 请求读取配置快照时立即失效；未配置或轮换失败时不修改原值。

### 4. 轮换敏感字段加密密钥 `POST /secret-key/rotate`

1. 校验操作者为超级管理员，读取当前 `secretKeys` 作为旧密钥环。
2. 生成新密钥 ID：`key_<时间戳编码>_<8 位十六进制随机数>`；生成 32 字节随机密钥并做无填充 Base64URL 编码。
3. 先把新密钥加入配置中的 `secretKeys.keys`（旧密钥全部保留，`current` 暂不切换），原子落盘。
4. 读取 `ssh_host` 的全部 `(id, secret)` 行，跳过空 `secret`；逐行用旧密钥环解密、用新密钥加密并更新该行。
5. 读取 `music_subsonic_account` 的全部 `(user_id, password_enc)` 行，跳过空值；逐行用旧密钥环解密、用新密钥加密，并同时更新 `updated_at`。
6. 将 `secretKeys` 替换为只含新密钥的映射，并把 `current` 设为新密钥 ID，原子落盘。
7. 若保存后的 `current` 不是新密钥 ID，返回 500 `SECRET_ROTATE_FAILED`「密钥轮换失败」。
8. 以 warn 级别记录「管理员轮换敏感字段加密密钥」，附带 `adminId`、`keyId`、`reencrypted`（重新加密行数）。
9. 返回 `{ keyId, reencrypted }`。

失败与边界：

- 第 3 步之后新密钥已留在密钥环中，`current` 尚未切换；后续任一步失败都会停在当前位置，已重加密的行保持新密钥、其余保持旧密钥，但旧密钥仍可解密。
- 重试会读取包含新密钥的当前密钥环作为“旧密钥”，因此混合状态仍可继续轮换；每次重试都会生成新的密钥 ID。
- 重加密与数据库更新逐行执行，不在同一事务中；不会回滚已经更新的行。
- 密钥轮换会同时影响 SSH 凭据与 Subsonic 账户密码；其他使用 `secretutil` 的配置字段不在本次扫描范围内。

---

## 三、总览与运行监控

### 1. 系统总览 `GET /overview`

1. 计算当前资源快照（内存、CPU 使用率、数据目录磁盘）并读取指标序列；若距上次采样已满 5 秒会追加一个采样点。
2. 读取进程 `runtime.MemStats`，进程 RSS 优先取最新指标采样，缺失时尝试 OS 进程内存，仍失败则用 `Sys`。
3. 采集主机信息（主机名、平台/发行版、内核、架构、CPU 型号、核数、load）与进程信息。
4. 查询应用数据库：文件大小、WAL 大小及 `PRAGMA page_count/page_size/freelist_count`。
5. 汇总用户总数/启用/停用/管理员数、在线用户（实时 Hub 去重）、连接数、会话数、各模块条目与回收站计数、任务状态计数、文件库 blob 数与总字节数、可回收 blob 数与字节数。
6. 附带请求快照、指标序列与日志统计（`adminLogStatsForDir`）。
7. 非超级管理员会被裁剪：`server.dataDir` 置空，`disk.path` 置空（磁盘容量仍返回）。
8. 只读；可选探测失败时相应字段回退为 0 或默认值，核心 SQL 查询失败则返回错误。

指标序列字段：`time/cpu/memory/hostCpu/hostMemory/hostSwap/disk/requests/errors`；`requests`、`errors` 为相邻采样点之间的增量。
进程 `uptime`/`startedAt` 基于包加载时间 `adminProcessStartedAt`（近似服务启动时间）。

### 2. 运行时信息 `GET /runtime`

1. 读取版本、Go 版本、环境名（`NodeEnv` → 环境变量 `NODE_ENV` → `development`）、监听主机/端口、PID。
2. 计算 `uptime`（模块加载至今秒数，向下钳为 0）与 `startedAt`。
3. `restartEnabled` 仅在进程环境开启 `AllowRestart`（存在 `/.dockerenv` 时自动开启）且已注册重启处理函数时为 true。
4. 仅超级管理员响应包含 `dataDir`（优先环境变量，否则使用实际数据目录）。
5. 无副作用。

### 3. 请求与系统指标 `GET /metrics`

- 全局 `RequestMetricsMiddleware` 统计经过它的全部请求（同一请求幂等，不重复计数）：
  - `total`、`inFlight`，以及 `status2xx/3xx/4xx/5xx` 分类（`>=500` 记 5xx，`>=400` 记 4xx，`>=300` 记 3xx，其余记 2xx）；
  - `errorRate = 5xx / total`；`avgMs`、`p95Ms` 取最近 1000 个请求耗时（排序后取 `floor(n*0.95)` 下标，越界钳制）；`startedAt` 为包加载时间。
- 后台每 5 秒采样一次，`GET /metrics` 或总览访问时若距上次采样已满 5 秒也补采一次；最多保留最近 120 个采样点：
  - 进程 CPU 由进程累计 CPU 时间差分计算（首个采样为 0），内存为 RSS（缺失回退 `MemStats.Sys`）；
  - 主机 CPU、内存、swap、数据目录磁盘已用字节；
  - `requests`/`errors` 为相对上一采样点的增量，负值钳为 0。
- 响应同时包含扁平请求快照字段与 `requests` 对象（同一份快照），以及 `series` 数组。
- 无持久化；限流/统计状态都在进程内存中，重启清零。

### 4. 实时资源 `GET /resources`

1. 实时读取虚拟内存（总量、可用量、swap 总量/剩余）、CPU 使用率与数据目录磁盘用量。
2. 磁盘占比按 `used / (used + free)` 计算（分母为 0 时尽量回退 `UsedPercent`）。
3. 返回 `{ at, totalMem, availableMem, swapTotal, swapFree, cpuUsage, disk }`；探测失败时对应字段为 0 或 `disk=null`。
4. 无副作用。

### 5. 压缩数据库 `POST /vacuum`

1. 统计 `dbFile + dbFile-wal` 的总字节数作为压缩前大小。
2. 执行 `PRAGMA wal_checkpoint(TRUNCATE)`（错误忽略）。
3. 执行 `VACUUM`；失败立即返回错误，后续步骤不执行。
4. 执行 `PRAGMA optimize`（错误忽略）。
5. 再次执行 `PRAGMA wal_checkpoint(TRUNCATE)`（错误忽略）。
6. 重新统计 `dbFile + wal` 字节数，计算 `freedBytes = max(0, before - after)` 与耗时。
7. 以 info 级别记录「数据库 VACUUM 完成」，附带 `adminId`、`freedBytes`、`durationMs`。
8. 返回 `{ beforeBytes, afterBytes, freedBytes, durationMs }`。
9. VACUUM 期间阻塞数据库写入，接口同步等待完成；不记录常规用户操作审计日志。

### 6. 重启服务 `POST /server/restart`

1. 检查 `restartAvailable()`：未开启 `AllowRestart` 或未注册处理器 → 403「当前部署未开启页面重启，请手动重启服务」。
2. 检查全局冷却：距上次成功请求不足 `Operations.RestartCooldownSeconds`（默认 30 秒，可在管理后台「后台与调度」动态修改）→ 409「服务正在重启，请稍后再试」。
3. 记录当前时间到全局冷却计时，写 warn 日志「管理员请求重启服务」（`adminId`）。
4. 调用已注册的重启处理器；默认处理器只安排约 800ms 后向进程发送重启信号，给 202 响应留出写回时间。
5. 返回 202 `{ ok: true, restarting: true }`；实际进程退出与重新拉起由进程管理器完成。

关闭流程：

- 收到重启/终止信号后，`RunShutdownHooks(ctx)` 依次执行已注册钩子（同名覆盖）。
- `ShutdownActiveServers(ctx, timeoutMs)` 遍历已创建的服务实例：关闭实时 Hub（`shutdown`）、关闭 SSH 终端/SFTP 会话（`shutdown`）、关闭通知转发、取消所有排队/运行中任务并等待完成；任一实例任务未在超时内停止则返回 false，由调用方记告警。
- 随后再执行 HTTP 服务优雅关闭。

---

## 四、日志查询与维护

日志来源为 `LogsDir` 下扩展名 `.log` 的文件，解析其中 Zap JSON 行；只返回可解析且含有效时间字段的条目。

### 1. 查询 `GET /logs`

查询参数：

- `after`、`before`：毫秒时间戳，必须为 ≥0 的整数；过滤条件为条目时间严格大于 `after`、严格小于 `before`。
- `levels`：逗号分隔的级别字符串，原值总长 ≤100；去除空白项后与条目归一化级别精确匹配（查询值不做大小写或别名归一化，需使用小写标准级别名）。
- `q`：去除首尾空白后 ≤200 字符；对消息、级别、方法、URL、请求 ID、用户、设备、UA、状态码、耗时和 `data` 的 JSON 文本做忽略大小写包含匹配。
- `limit`：1-200，默认 100。

读取与翻页：

1. 列出所有 `.log` 文件并按 mtime 降序处理。
2. 存在 `after` 视为实时尾部模式：每个文件最多读最后 512KB（跳过截断产生的首行残片）；无 `after` 且无 `before` 时每个文件最多读最后 1MB；指定了 `before` 且非实时模式时在剩余 16MB 扫描预算内读取文件，单文件超过剩余预算时只读文件头部并把 `hasMore` 置为 true。
3. 累计扫描字节达到 16MB 时停止并把 `hasMore` 置为 true；尾部读取因文件超过读取上限被截断时也置 `hasMore`。
4. 逐行解析 JSON：忽略空行、非 JSON、无有效时间的行；时间支持毫秒数字、数字字符串及若干 ISO8601/RFC3339 格式。
5. 归一化字段：级别数字/字符串映射为 `trace/debug/info/warn/error/fatal/silent`（`warning→warn`、`dpanic/panic→error`，未知值回退 `info`）；请求 ID/方法/URL/状态码/耗时优先取顶层，缺失时回退 `req`/`res` 内字段。
6. 构建 `data`：剔除用于标准展示的顶层字段与 `req/res/err/pid` 等键，保留其余非空字段；合入 `req.query`、`req.params`、IP（`req.ip`/`req.remoteAddress`/顶层 `ip`）与压缩后的 `err`（`type/message/code/stack`）。
7. 消息处理：`request completed`、`request errored`、`request aborted` 三类消息改用错误消息展示；普通日志消息为空时也回退为错误消息。
8. 过滤并按时间降序稳定排序，最多保留 `limit+1` 条用于判断是否还有更多。
9. 返回 `items`、`hasMore`、`nextBefore`：`nextBefore` 为当前返回条目中的最旧时间；若 `hasMore` 但当前页为空，则取本次扫描到的最旧条目时间；若仍无条目则将 `hasMore` 置为 false。
10. 翻页时将 `nextBefore` 作为下一次的 `before`；边界为严格小于，同一毫秒的多条日志在翻页边界可能被截断。

### 2. 日志统计 `GET /logs/stats`

1. 统计 `LogsDir` 下全部 `.log` 文件数量与总大小（不论修改时间）。
2. 仅扫描 mtime 在最近 24 小时内的文件；每个文件读取前检查累计已扫描字节是否已达 16MB 预算，达到即停止（单文件可能使累计略超预算）。
3. 归一化后级别为 `error` 或 `fatal` 的条目，按时间分别计入最近 1 小时与最近 24 小时错误数。
4. 返回 `{ files, size, errors1h, errors24h }`；只读。

### 3. 日志清理 `CleanupLogs`

- 由 `cmd/haven` 在启动时执行一次，并每 24 小时执行一次。
- `retentionDays <= 0` 时按 14 天处理。
- 删除 `LogsDir` 中 mtime 早于保留天数的 `.log` 文件，返回删除数量；其他文件不处理。

---

## 五、用户管理

### 1. 用户列表 `GET /users`

1. 校验查询参数：
   - `q` 去空白后 ≤100 字符，按用户名/显示名做转义后的 `LIKE` 包含匹配；
   - `status ∈ active|disabled`；
   - `role ∈ superadmin|admin|member`；`admin` 仅匹配非超级管理员的管理员，`member` 仅匹配 `role=member`；
   - `page` ≥1 默认 1；`pageSize` 1-100 默认 20；`limit` 1-100，存在时覆盖 `pageSize`；
   - `cursor` ≤4096 字符。
2. 计算总数与全库汇总 `summary`（总数/启用/停用/管理员数/在线数）；`summary` 不受筛选条件影响。
3. 在线用户 ID 取自实时 Hub 并去重，用于每个条目的 `online`。
4. 非游标模式按创建时间倒序、ID 倒序分页查询，条目附带 `sessionCount` 与最近会话 `lastSeenAt`；若 `page*limit < total` 且结果非空，则基于最后一条的 `(createdAt,id)` 生成 `nextCursor`。
5. 游标模式先解码游标，scope 必须匹配 `admin:users:<q>:<status>:<role>` 且内容有效，否则 400 `CURSOR_INVALID`「分页游标无效」；按 `(createdAt,id)` 游标之后取 `limit+1` 条，多出时截断并生成下一游标，返回的 `page` 固定为 1。
6. 返回 `{ items, total, page, pageSize, nextCursor, summary }`。

### 2. 创建用户 `POST /users`

1. 校验：`username` 去空白后 2-32 字符且符合用户名规则；`password` 6-128 字符；`displayName` 可省略，去空白后 0-32 字符；`role` 可省略或 `admin|member`（默认 `member`）。
2. 校验操作者存在；再次校验用户名规则并检查用户名唯一，冲突返回 409「用户名已被占用」。
3. 非超级管理员创建 `admin` → 403「只有超级管理员可以创建管理员」。
4. 对密码做哈希；`displayName` 为空时回退为用户名，截断到 32 字符。
5. 创建用户记录（默认启用状态）。
6. 记录 `adminAudit("user.create", targetId, role)`。
7. 返回 201 与用户条目（`sessionCount=0`、无最近登录、离线）。

### 3. 启用/停用 `PATCH /users/:id/status`

1. body 校验 `status ∈ active|disabled`。
2. 读取操作者与目标用户；停用走 `adminProtectTarget(...,"disable")`，启用只走 `adminAssertCanManage`。
3. 更新用户状态。
4. 仅停用时执行附加动作：删除该用户全部登录会话；`closeAllUserConnections(target,"account disabled")` 关闭实时、SSH 等长连接；取消该用户所有排队/运行中任务（不等待完成）。
5. 启用不做会话或任务恢复。
6. 记录 `user.enable` 或 `user.disable` 审计，返回 `{ ok: true }`。

### 4. 重置密码 `POST /users/:id/password`

1. 校验 `password` 6-128 字符；读取操作者与目标用户并执行 `adminAssertCanManage`。
2. 计算新密码哈希并更新用户密码哈希。
3. 删除该用户全部登录会话。
4. `closeAllUserConnections(target,"password reset")` 关闭全部实时与 SSH 长连接。
5. 记录 `user.password.reset` 审计，返回 `{ ok: true }`。
6. 非事务：若更新哈希后删除会话失败，密码已改但旧会话可能仍存在。

### 5. 重置两步验证 `POST /users/:id/2fa/reset`

1. 读取操作者与目标用户并执行 `adminAssertCanManage`。
2. 清空 TOTP secret 与恢复码并关闭两步验证（`SetTwoFactor` 关闭时同步清理恢复码；批量 `reset2fa` 行为相同）。
3. 删除该用户全部登录会话，`closeAllUserConnections(target,"2fa reset")` 关闭长连接。
4. 记录 `user.2fa.reset` 审计，返回 `{ ok: true }`。

### 6. 会话管理

- `GET /users/:id/sessions`：`adminAssertCanManage` 后复用会话列表逻辑，返回目标用户全部会话（`{ items }`）。
- `DELETE /users/:id/sessions`：`adminAssertCanManage` 后吊销目标用户全部会话，返回 `{ revoked }`，记录 `user.session.revoke-all`（附 `revoked`）。
- `DELETE /users/:id/sessions/:sessionId`：校验两个参数均为 ULID；`adminAssertCanManage` 后吊销指定会话并校验会话属于目标用户；成功返回 204，记录 `user.session.revoke`（附 `sessionId`）。

### 7. 修改角色 `PATCH /users/:id/role`

1. 校验 body `role ∈ admin|member`。
2. 操作者必须是超级管理员，否则 403「只有超级管理员可以修改角色」。
3. 读取目标：目标为超级管理员 → 403「不能修改超级管理员的角色」；目标是自己 → 400「不能修改自己的角色」。
4. 仅当目标当前角色与新角色不同才更新数据库并记录 `user.role` 审计（附新角色）；若降为 `member`，还删除该用户全部会话并 `closeAllUserConnections(target,"role changed")`（不取消后台任务）。
5. 角色未变化时不写库、不记审计。
6. 返回最新用户条目（含会话数、最近登录与在线状态）。

### 8. 删除用户 `DELETE /users/:id`

1. 读取操作者与目标并执行 `adminProtectTarget(...,"delete")`。
2. `adminDeleteUserAccount` 清理流程：
   1. 目标不是超级管理员时先把状态置为 `disabled`。
   2. 删除目标全部登录会话。
   3. `closeAllUserConnections(target,"account deleted")` 关闭实时与 SSH 长连接。
   4. 清理该用户的上传哈希缓存。
   5. 取消该用户全部排队/运行中任务并最多等待 3 秒；超时只记 warn 日志，不中止删除。
   6. 删除用户表记录。
   7. 删除 `ssh_known_host` 中该用户的全部主机指纹；失败只记 warn。
   8. 清理孤儿群聊/会话：找出没有任何未离开成员的会话，收集其头像以及非文本/系统消息内容作为候选附件；在事务中删除这些会话（消息随会话级联），然后对每个是合法 blob 哈希且仍未被任何会话头像或非文本消息内容引用的 key，调用 `lib.RemoveRefByBlob(ctx,"chat",key)`。
   9. 删除本地目录：`uploads/<userId>`、回收站文件目录 `<userId>`；非超级管理员额外删除普通用户文件根目录 `<userId>`（超级管理员不删 `UserFilesRoot`）。目录删除失败只记 warn。
   10. 清理文件缩略图与头像缩略图（优先调用 library，缺失时删除本地缩略图目录）。
3. 记录 `user.delete` 审计，成功返回 204。
4. 失败与边界：
   - 删除非原子：任一步失败不会回滚之前的停用、会话删除、长连接关闭、任务取消等副作用。
   - 若孤儿会话清理失败，用户行已删除但本地目录与缩略图清理不会执行。
   - 删除用户只主动清理上述表/目录；其他模块的业务数据及其 blob 引用不会在此流程中遍历回收。

### 9. 批量操作 `POST /users/batch`

1. 校验 body：`action ∈ disable|enable|reset2fa|delete`；`ids` 为数组，长度 1..`Limits.Bulk`（配置 ≤0 时回退默认 5000），每个元素必须是 ULID。
2. 校验操作者存在；对 `ids` 按首次出现顺序去重。
3. 逐项执行，单项失败不中断后续：
   - `disable` / `enable`：复用状态修改逻辑（同样执行保护规则、会话/连接/任务清理与单项审计）。
   - `reset2fa`：校验管理权限后清空 2FA、删除会话、关闭长连接、记录单项审计。
   - `delete`：执行保护规则与完整删除用户流程，并记录单项审计。
4. 成功项计入 `updated`；失败项写入 `skipped:[{ id, reason }]`，`reason` 取业务错误的 `detail`/`title`，没有时取错误文本。
5. 额外记录批量审计 `user.batch.<action>`，`targetIds` 为请求中的原始 `ids`（去重前），附 `updated` 与 `skipped` 数量。
6. 返回 `{ updated, skipped }`；HTTP 状态始终 200，整体不原子、无回滚。

---

## 六、失败与边界汇总

- 所有后台路由依赖登录会话与管理员角色；非超级管理员看不到自定义代码、配置目录开关及公开 API 的启用/Token 信息。
- 配置保存为原子写盘；但 `logging.SetLevel` 热更新在保存之后，失败会造成“已保存但响应报错”。
- 公开 API Token 轮换后旧 Token 立即失效；密钥轮换非事务且支持中断后重试。
- 用户删除、批量操作、密码/2FA 重置均非事务，失败可能留下部分完成状态。
- 监控指标、请求统计与公开 API 限流桶均在内存中，进程重启后重置；多实例之间不共享。
- 日志查询有 16MB 扫描上限与尾部读取上限，超出时通过 `hasMore`/`nextBefore` 向前翻页；`before` 模式可能读取整份日志但仍受 16MB 总量限制。
- 删除用户不主动清理其他业务模块数据与 blob 引用；仅清理用户会话、SSH 指纹、孤儿聊天会话附件引用及上传/文件/缩略图本地目录。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：权限矩阵与审计、配置与密钥轮换、总览/运行时/指标/资源、VACUUM、重启与关闭钩子、日志查询统计清理、用户与批量管理 | — |
| 2027-01-02 | 补充动态配置范围说明、整表渲染配额上限收紧、旧配置压限迁移与 `uploads.musicVideo` 上限 | — |
