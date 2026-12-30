# 认证、用户与公共请求处理 · 后端逻辑

对应源码：`backend/internal/httpapi/server.go`、`auth.go`、`user.go`、`session.go`、`passwordless.go`、
`avatar.go`、`settings.go`、`middleware.go`、`body.go`、`validate.go`、`ratelimit.go`、
`login_captcha.go`、`trust.go`、`problem.go`、`config_runtime.go`，以及 `internal/apperr`、`internal/utils/*`。

接口字段见 `docs/API.md`。这里记录登录注册、会话、用户资料、头像、系统设置，以及所有请求共用的处理规则。

---

## 一、公共请求处理（所有路由共用）

### 中间件链（按执行顺序）

1. `RequestID`：校验或生成请求 ID（ULID），回写到响应头、日志与错误响应。
2. `AccessLog`：记录方法、脱敏 URL、状态码、耗时、IP、用户、设备等；静态资源路径且状态码 < 500 的响应不记。
3. `Trust`：根据配置解析客户端真实 IP 与协议（见“可信代理”）。
4. `RequestMetrics`：记录请求指标（管理后台监控使用）。
5. `SecurityHeaders`：附加 `X-Content-Type-Options`、`X-Frame-Options`、Referrer-Policy、CSP、HSTS 等安全响应头；其中全局 CSP 为 `default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https: http:; font-src 'self' data:; media-src 'self' blob:; connect-src 'self' ws: wss:; worker-src 'self' blob:; frame-src 'self' blob:; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'`（保留内联脚本/样式以兼容 SPA 启动脚本与管理员自定义代码）。
6. `Compression`：仅对可压缩类型且响应体达到 1KB 时启用 gzip；媒体流路径、WebSocket 升级请求、不可压缩类型与 1xx/204/304 响应跳过。
7. `Recovery`：捕获 panic，返回 problem+json 500 并记日志。
8. `Error`：把业务错误渲染为 `application/problem+json`（含 `status/title/detail/code/requestId/instance`）；
   框架错误按 413/415/400 映射；未识别错误记日志并返回 500，不泄露内部细节。
9. `BodyParser`：限制请求体大小（JSON 16MB、表单 5MB、文本 64KB）；JSON 必须以 `{`/`[` 开头、使用 `UseNumber`、拒绝尾随内容；multipart 不预解析。例外：`/api/notes*` 跳过全局解析，由笔记模块自带的 JSON 解析器处理（默认 16MB、导入 48MB）；`/api/bookmarks/import` 额外接受 `text/html`、`text/plain` 与 JSON 字符串，限额为 `bmkMaxImportBytes`。
10. `session.attachUser`：解析 `sid` Cookie，把当前用户与会话挂到请求上下文；失败不中断（公开路由仍可访问）。
11. `apiPathLimiter`：对 `/api` 下的请求做全局限流（公开 API 白名单除外），超限返回带 `Retry-After` 的 429。
12. `VerifyOrigin`：对 `/api` 下非 GET/HEAD/OPTIONS 请求校验 `Origin` 与请求来源（协议、主机、端口）完整同源；协议按 TLS / 可信代理的 `X-Forwarded-Proto` 解析。携带会话 Cookie 时缺少 `Origin` 直接拒绝，无 Cookie 的客户端仍可省略；`/api/s/:token` 按精确路由豁免；不匹配返回 403 `CSRF_ORIGIN`。
13. `PublicAPIHeaders`：为 `/api/public*` 设置公开 API 的 CORS 与响应头，`OPTIONS` 直接 204。

- `/api` 未匹配路由统一返回 problem+json 404；非 `/api` 路由交给前端静态资源处理。
- 字符串长度统一按 UTF-16 码元计算；参数类型不符或未知字段策略由 `validate.go` 统一校验并返回字段级错误。

### 可信代理（`TrustProxy`）

- 可配置为关闭、固定跳数、仅回环、IP/CIDR 列表。
- 仅当直连对端属于可信代理时才采信 `X-Forwarded-For` / `X-Forwarded-Proto`；多级转发从右向左取第一个不受信地址。
- 客户端 IP 用于限流与验证码获取限制的键（IPv6 按 /56 归一化）；协议用于判断 Cookie 是否加 `Secure`。

### 错误与安全头

- 业务错误统一为 RFC 7807 风格 JSON，状态码与 `code` 由 `apperr` 决定；校验失败为 400 并带字段说明。
- 可压缩响应延迟决策，避免小响应或不可压缩类型被包一层 gzip。
- 全局 CSP 由 `SecurityHeaders` 统一设置并覆盖 SPA 主文档、API JSON 与静态资源；头像、图床、书签/搜索/分享图标、文件内联 SVG 等敏感内容端点在各自处理函数中用更严格的 CSP 覆盖（如 `default-src 'none'; sandbox` 或 `default-src 'none'; style-src 'unsafe-inline'`）。
- WebSocket（实时通道与 SSH 终端）不走 `/api` 路由组，在 `server.go` 单独注册。

---

## 二、认证路由

全部在 `/api/auth` 下。

### 启动信息 `GET /api/auth/bootstrap`（公开）

返回前端初始化所需配置：`allowRegister`、自定义头部/尾部脚本等（取自 `config.Get()`）。

### 点选验证码 `GET /api/auth/captcha`（公开）

入口：`handleCaptcha` → `captchaService.issueWithTTL`（TTL 取 `Security.CaptchaTtlSeconds`，默认 120 秒）

- 使用自托管 `go-captcha`（click 文字模式），不依赖外部网络；每次返回 `{ captchaId, masterImage, thumbImage, count, width, height }`，图片为 Base64 Data URL，`count` 为需按顺序点击的文字数（当前固定 3），`width/height` 为主图原始像素尺寸，前端据此把点击位置换算为原图坐标。
- 支持随主题切换的明暗两套配色：查询参数 `theme=dark` 时返回深色渐变背景配浅色文字，缺省、`theme=light` 或其它未知值回退浅色主题（保留原兼容行为）；两套生成器共用字体、字形尺寸与点击校验逻辑，仅字色与背景不同；首次请求时（`sync.Once`）才初始化构建器并预渲染背景。
- 视觉样式为 Haven 定制的柔和渐变背景（Go 程序化生成，替代高饱和图库照片）配墨系文字与轻角度旋转，浅色为浅底深字、深色为深底浅字；主图为 JPEG（质量 80），缩略图为透明底 PNG，仅显示当前主题的提示文字，方便叠加在对应主题的弹窗中展示。
- 字池为 75 个常用且结构差异较大的汉字，每次随机不重复抽取 5-6 个，其中 3 个作为点击目标。
- 防机器识别干扰：文字旋转角度扩大至 ±12°~30°；主图在绘制文字后叠加每次随机的贝塞尔曲线、空心圆环与散点噪粒（颜色取自当前主题字色、低透明度叠加，不改变文字位置与点击校验坐标）；缩略图以当前主题字色（`spec.inkColors`）叠加圆与细线背景干扰（数量 3/2，透明度 0.32）。这些干扰只提高简单 OCR 与模板匹配的成本，不能替代限流、失败阈值与短有效期等风控措施。
- 状态仅存进程内存：`captchaId` → 有序目标框（点击顺序），有效期 2 分钟；**一次性使用**，无论校验成功、失败还是过期后再次提交都直接作废。
- 按 IP 限流：`RateLimits.AuthCaptchaPerMinute`（默认 30 次 / 分钟）。
- 响应带 `Cache-Control: no-store`；生成失败返回 500 `CAPTCHA_UNAVAILABLE`。
- 验证码被登录风控、注册、免密登录发起与分享密码解锁共用；`Security.LoginCaptchaEnabled` 是总开关（默认开启），关闭后上述场景均不再要求验证码，相关失败计数也停止累计。

### 登录 `POST /api/auth/login`

入口：`handleLogin` → `login`

1. 校验：`username` 1-32 字符，`password` 1-128 字符，`code` 可选 0-32 字符（6 位 TOTP 动态码或一次性恢复码），`captchaId` 可选 0-64 字符，`captchaPoints` 可选 `[{x, y}]`（最多 8 项，坐标 0-10000，为主图原始像素坐标）。
2. 账号维度验证码（`accountGuard`）：**只按小写去空白的用户名**计数（未知账号同样计数，防枚举），与 IP 无关。窗口内失败达到阈值后标记该账号，标记期内每次登录都必须在密码校验**之前**完成点选验证码：
   - 缺少 `captchaId`/`captchaPoints` → 401 `AUTH_CAPTCHA_REQUIRED`（不计密码失败）；
   - 验证码错误、过期或已使用 → 401 `AUTH_CAPTCHA_INVALID`（一次性消耗，不计密码失败、不延长标记）；
   - 通过后继续后续校验，成功登录时清除标记。
   - 参数每次从 `config.Get().Security` 实时读取：`loginCaptchaEnabled`（默认开启，全部验证码场景的总开关）、`loginCaptchaThreshold`（默认 5 次，同时用于分享密码失败阈值）、`loginCaptchaWindowMinutes`（默认 15 分钟窗口）、`loginCaptchaDurationMinutes`（默认标记持续到最后一次失败后 30 分钟）、`captchaTtlSeconds`（默认 120 秒，点选验证码有效期）；不作用于 Subsonic。
   - 前端交互：登录表单保持原样，首次提交被 `AUTH_CAPTCHA_REQUIRED` 拦截后弹出独立的可复用 `CaptchaDialog` 弹窗（不嵌入登录表单）；验证通过后携带 `captchaId` + `captchaPoints` 重试登录，`AUTH_CAPTCHA_INVALID` 在弹窗内提示并自动换一张，其它登录结果关闭弹窗并沿用原提示/2FA 聚焦逻辑。
3. 按用户名查用户；查不到时也执行一次固定假哈希验算（耗时对齐，防账号枚举），记为失败并返回统一错误 `AUTH_INVALID`。
4. 用户状态非 `active`：同样返回统一错误，不暴露账号被禁用。
5. 校验密码（Argon2id）。错误则计失败并返回 401。
6. 已开启 2FA：
   - 未传 `code` → 返回 `AUTH_2FA_REQUIRED`（不计失败），前端据此弹验证码框；
   - 传了 `code` → 6 位数字走 TOTP（SHA1、6 位、30 秒、窗口 ±1）校验一次，同一作用域验证码不可重放；非 6 位数字按恢复码格式校验，命中即消费（一次性）。失败计入账号失败次数并返回 `AUTH_2FA_INVALID`。
   - 未知用户、密码错误、账号非活跃、2FA 校验失败等凭证失败只累计 `accountGuard`（纯用户名），不再叠加按 IP 的登录失败延迟。
7. 成功：清除 `accountGuard` 账号标记 → 创建会话（写 `session` 行、写 `sid` Cookie）→ 记录登录事件/通知在线推送 → 返回用户信息。
   - 额外限流：`/api/auth/login` 与 `/api/auth/register` 共用按 IP 的登录限流器（`Security.LoginMaxAttempts / LoginWindowMinutes`，默认 30 次 / 30 分钟，成功请求不占额度）。

### 注册 `POST /api/auth/register`

入口：`handleRegister` → `register`

1. `allowRegister` 为 false → 403。
2. 校验：`username` 去空白后 2-32 位，仅 `[A-Za-z0-9_]`；`password` 6-128 位；可选 `captchaId`/`captchaPoints` 按统一规则校验。
3. 图片验证码总开关开启时**始终要求验证码**：缺少 → 401 `AUTH_CAPTCHA_REQUIRED`，无效/过期/已用 → 401 `AUTH_CAPTCHA_INVALID`；在查重与 Argon2 哈希之前完成，避免绕过与资源消耗。前端在注册提交被拦截后弹出同一个 `CaptchaDialog`，通过后携带验证码重试。
4. 用户名已存在 → 409；并发注册由数据库唯一约束兜底。
5. 密码 Argon2id 哈希后插入用户：`role=member`、`status=active`、非超管、允许远程登录。
6. 与登录成功一样创建会话、写 Cookie、触发登录通知，返回用户信息。

### 登出 `POST /api/auth/logout`

读取 `sid` Cookie → 按 token 哈希删除会话行并关闭该会话的实时/SSH 长连接 → 清除 Cookie，返回 204；无需已登录，无会话也返回成功。

### 密码哈希

- Argon2id：内存 19456KiB、迭代 2、并行 1，16 字节随机盐，32 字节密钥；
- 只存编码后的哈希字符串，不存明文；假哈希用于账号枚举保护。

---

## 三、会话与权限

### 会话生命周期（`session.go`）

- Cookie 名 `sid`，值为随机 32 字节 base64url token；服务端只存 token 的 SHA-256 哈希。
- Cookie 属性：`HttpOnly`、`SameSite=Lax`、`Path=/`；`Secure` 由 `Runtime.CookieSecure` 决定（`always` / `never` / `auto` 看请求是否 TLS 或受信代理的 `X-Forwarded-Proto=https`）。
- 有效期：滑动 TTL（默认 7 天，距上次活动超过 1 小时才续期写库），绝对上限 `MaxLifetimeDays`（默认 60 天，不可续）。
- 每用户最多 `MaxPerUser`（默认 100）个会话；创建新会话时超出则裁剪最旧会话，并关闭该会话的实时连接、SSH 连接等长连接。
- 每次请求解析会话时都会检查：会话未过期、未超绝对期限、用户仍存在且 `status=active`；任何不满足都会删除该会话并拒绝。
- 权限中间件：`requireAuth`（未登录 401）、`requireAdmin`（`role=admin` 或超管，否则 403）、`requireSuperadmin`（`is_superadmin=1`）。
- 被禁用用户、改密后其他会话、管理员踢下线、删除账号等都会通过删会话行请求立即失效，并主动断开对应长连接。

### 会话管理接口（均需登录，只能操作自己的会话）

| 方法 | 路径 | 行为 |
| --- | --- | --- |
| GET | `/api/users/sessions` | 列出未超绝对期限的会话；当前会话置顶，其余按最近活动倒序；返回设备、IP、时间与 `current` 标记 |
| DELETE | `/api/users/sessions/:id` | 校验 ULID 与归属后删除该会话并断开其长连接；若删的是当前会话则清 Cookie |
| DELETE | `/api/users/sessions/batch` | `ids` 去重、1..`Limits.Bulk` 项；事务内只删除自己的会话，提交后逐条断开 |
| DELETE | `/api/users/sessions` | `?exceptCurrent=1` 保留当前会话删除其余；否则删除全部，并清 Cookie |

---

## 四、用户资料、密码与 2FA

所有路由在 `/api/users` 下，均需登录。

### 当前用户 `GET /api/users/me`

返回当前用户公开信息、角色、配额/功能开关等；`GET /api/users/limits` 返回运行时上限（如任务历史条数、批量上限等）。

### 修改资料 `PATCH /api/users/me`

1. 至少提供一个字段：`username`（2-32、规则同注册）、`displayName`（去空白后 1-32，按 UTF-16 截断）、`stealth`、`allowRemoteLogin`。
2. 校验用户名不与他人冲突。
3. 更新用户行，返回公开用户信息。
4. 推送资料更新事件给好友及自己（`chat/user-profile`）；若改了隐身/远程登录设置，额外推送账号设置事件。

### 修改密码 `POST /api/users/password`

1. 校验 `currentPassword` 1-128、`newPassword` 6-128。
2. 当前密码错误或新旧密码相同 → 拒绝。
3. 写入新哈希，删除除当前会话外的全部会话，并断开这些会话的长连接；当前会话保持有效。

### 两步验证（TOTP）

| 方法 | 路径 | 行为 |
| --- | --- | --- |
| POST | `/api/users/2fa/setup` | 校验当前未开启且密码正确；生成 20 字节随机 secret（Base32），以“未启用”状态落库；返回 secret、`otpauth://` 地址与二维码 Data URL |
| POST | `/api/users/2fa/enable` | 要求已有未启用 secret 且未开启；`code` 为 6 位数字并 TOTP 校验一次（防重放）；生成 10 个一次性恢复码（仅返回一次明文，数据库只存 SHA-256 哈希）；成功后置为已启用、保留当前会话并吊销其它会话与长连接，推送账号设置事件；返回 `{ user, recoveryCodes }` |
| POST | `/api/users/2fa/disable` | 要求当前已开启、密码正确，且 `code` 为 6 位 TOTP 或一次性恢复码（恢复码通过即消费）；成功后清空 secret 与全部恢复码并关闭，保留当前会话并吊销其它会话与长连接，推送账号设置事件 |
| GET | `/api/users/2fa/recovery-codes` | 要求已开启；返回剩余恢复码数量 `{ remaining }` |
| POST | `/api/users/2fa/recovery-codes/regenerate` | 要求已开启、密码正确，且 `code` 为 6 位 TOTP 或旧恢复码（若是旧恢复码则先消费）；生成 10 个新恢复码并替换全部旧码，明文仅返回一次 `{ recoveryCodes }` |

- 开启后登录必须带 `code`，可为 6 位动态码或一次性恢复码；关闭需密码与动态码/恢复码。
- 恢复码格式为 10 个、每个 16 位 Base32 字符（展示为 `XXXX-XXXX-XXXX-XXXX`），校验时忽略分隔符与大小写并计算 SHA-256 哈希；每个恢复码只能成功使用一次。
- 管理员重置、批量 `reset2fa` 与 CLI `haven reset-2fa <username> [--yes]` 作为丢失验证器的兜底，关闭 2FA 时同步清理恢复码并删除全部会话。
- 验证码防重放按 `用户 + 作用域 + 验证码` 记录；TOTP 作用域包括登录 `login`、开启 `2fa-enable`、关闭 `2fa-disable`、重新生成恢复码 `2fa-recovery-regenerate`、注销账号 `account-delete`。

### 注销账号 `POST /api/users/delete-account`

1. 校验密码；开启 2FA 时必须同时提供 6 位 `code` 并通过 TOTP 校验（作用域 `account-delete`）。
2. 超管禁止注销；若目标用户是管理员，要求至少还剩一个其他活跃管理员，否则拒绝。
3. 执行删除：
   1. 用户状态置为 `disabled`；
   2. 删除该用户全部会话并断开长连接；
   3. 清理该用户的上传哈希缓存等内存状态；
   4. 取消该用户的后台任务，最多等待 3 秒；
   5. 删除用户行，再显式删除该用户的 SSH known hosts（清理失败仅记 warn）；
   6. 清理因删除用户而失去全部成员的会话及其附件引用（自助注销时失败仅记 warn；管理员删除时失败会返回错误）；
   7. 删除该用户的账号文件目录（上传、回收站、文件管理器用户目录等）；
   8. 清除 Cookie，记录警告日志。
4. 返回 204。

---

## 五、无密码登录（设备批准）

状态全部存在**进程内存**中，服务重启即失效。上限：TTL 2 分钟、单用户最多 3 个待批准请求、全局 10000 个。

| 方法 | 路径 | 权限 | 作用 |
| --- | --- | --- | --- |
| POST | `/api/auth/passwordless/request` | 公开 | 发起登录请求 |
| POST | `/api/auth/passwordless/status` | 公开 | 轮询结果，批准成功后建立会话 |
| POST | `/api/auth/passwordless/approve` | 需登录 | 在已登录设备上批准 |
| POST | `/api/auth/passwordless/deny` | 需登录 | 拒绝 |

### 发起 `request`

入口：`handlePasswordlessRequest` → `request`

1. 校验 `username` 1-32；可选 `captchaId`/`captchaPoints` 按统一规则校验。
2. 图片验证码总开关开启时**始终要求验证码**：缺少 → 401 `AUTH_CAPTCHA_REQUIRED`，无效/过期/已用 → 401 `AUTH_CAPTCHA_INVALID`；在查库与占位逻辑之前完成，未知账号同样需要验证码。前端点击免密登录被拦截后弹出 `CaptchaDialog`，通过后携带验证码重试。
3. 清理过期请求；全局待处理数 ≥10000 → 429。
4. 若用户不存在、非活跃或不允许远程登录：返回一个结构相同的“占位”请求（由到期时间与 HMAC 生成的无状态 22 位 requestId、随机数字、过期时间），但不入内存、不占用全局配额、不推送；之后用该 ID 查询过期前返回 pending、过期后返回 expired（防账号枚举）。
5. 有效用户：同一 IP+UA+账号已有未过期 pending 时复用；否则生成 1 个正确数字（混在 3 个候选中），保存请求并推送 `auth/login-request` 给该用户所有在线设备；单用户超过 3 个时淘汰最旧。
6. 限流：按 IP 计数，成功请求也占额度。

### 轮询 `status`

1. 校验用户名与 22 位 base64url 的 `requestId`。
2. 清理过期项后查询：
   - 不存在/过期 → `{status:"expired"}`；
   - 待批准 → `{status:"pending"}`；
   - 已批准 → 创建会话、写 Cookie、记录登录方式为无密码、删除请求，返回 `{status:"approved", user}`；
   - 已拒绝 → 返回 `{status:"denied"}` 并删除请求。
3. 限流：按“用户名 + IP”，成功请求不占额度。

### 批准 / 拒绝

- 批准：需登录，`requestId` 22 位、`number` 为两位数字；只能批准自己的请求；过期删除并报错；
  数字不匹配直接**作废**该请求并返回 `PASSWORDLESS_MISMATCH`（防枚举）；匹配则标记为已批准，等发起端轮询取会话。
- 拒绝：只能拒绝自己的请求，标记为已拒绝。
- 路由另有两类限流：发起按 IP、状态轮询按用户名+IP，窗口/次数取 `RateLimits.AuthPasswordlessPerMinute`。

---

## 六、头像

| 方法 | 路径 | 权限 | 行为 |
| --- | --- | --- | --- |
| POST | `/api/users/avatar` | 需登录 | 上传头像（multipart 单文件） |
| DELETE | `/api/users/avatar` | 需登录 | 移除头像 |
| GET | `/api/users/avatar/:userId` | 需登录 | 读取头像（默认 128px 缩略图，`?original=1|true` 返回原图） |

### 上传

1. 大小不超过 `Uploads.Avatar`（默认 5MB），空文件拒绝。
2. 拒绝 AVIF、ICO、SVG、HEIC 等不支持的格式；读取图片元信息，宽高必须为正，像素总数不超过 4000 万（防解压炸弹）。
3. 通过 MIME/嗅探白名单（PNG/JPG/GIF/WebP/BMP）确定扩展名；声明 MIME 若提供须与内容嗅探结果一致（`application/octet-stream` 或缺省按嗅探结果），存入 blob 库并建立 `avatar` 引用。
4. 更新用户头像哈希；清理该用户旧的缩略图缓存（按用户目录）；广播资料更新。

### 删除

旧头像若是 blob 哈希则移除 `avatar` 引用（物理文件交给清理任务），清空用户头像字段，清理缩略图缓存，广播资料更新。

### 读取

- 默认生成并缓存 128px、cover 模式、质量 85 的智能缩略图；生成或读取失败回退原图。
- 响应头：`Cache-Control: private, max-age=86400`、`nosniff`、`Content-Security-Policy: sandbox`。
- 用户无头像或文件不存在返回 404；头像接口不公开，必须登录。

---

## 七、系统设置

| 方法 | 路径 | 权限 | 行为 |
| --- | --- | --- | --- |
| GET | `/api/system/settings` | 管理员 | 返回 `{allowRegister}` |
| PATCH | `/api/system/settings` | 管理员；改 `allowRegister` 仅超管 | 修改 `allowRegister` 并写配置存储 |

- 设置写入后立即生效（注册接口每次实时读取 `config.Get()`）。
- 管理员改配置的操作会记录到管理员日志（见 `admin.md`）。

---

## 八、限流、内存状态与配置

### 限流器

- 固定窗口、进程内分桶；桶数超过 10000 时顺带清理过期桶；配置变化时可重建。
- 支持 `skipSuccessful`：响应状态 <400 时退回本次计数。
- 响应超限统一 429，带 `RateLimit` / `RateLimit-Policy`（Draft-8）与 `Retry-After`。
- 具体限流：全局 `/api` 按分钟；登录/注册按 IP；验证码获取按 IP（`RateLimits.AuthCaptchaPerMinute`，默认 30 次/分钟）；无密码发起按 IP、状态轮询按用户名+IP；各业务模块另有自己的限流（图标、分享解锁等）。登录失败不再叠加按用户名+IP 的递增延迟，凭证防护统一由账号级验证码承担。

### 进程内状态（重启丢失）

- 限流桶、账号级验证码失败记录与标记（按用户名，最多 1 万条，闲置 24 小时且标记过期后清理）、分享密码验证码失败记录与标记（按分享 token，最多 1 万条，同样清理）、登录/注册/免密/分享解锁共用的验证码签发记录（`captchaId` → 有序目标框，2 分钟过期，最多 5000 条）、无密码待批准请求、TOTP 已用验证码防重放缓存、指标样本、实时连接表、各模块并发锁/文件快照/上传哈希缓存。

### 主要配置（默认值）

| 配置组 | 默认值 |
| --- | --- |
| 注册 | `allowRegister=false` |
| 会话 | TTL 7 天、每用户 100 个、最长 60 天 |
| 安全 | 登录窗口 30 分钟、最多 30 次；图片验证码总开关默认开启，注册与免密登录始终要求验证码；账号登录与分享密码解锁均在 15 分钟内失败 5 次后触发验证码，标记持续到最后一次失败后 30 分钟 |
| 上传 | 头像 5MB；分块最小 4MB / 最大 50MB；单文件全局上限 10GB |
| 保留期 | 文件库隔离区 7 天、回收站游离项 7 天、草稿/历史孤儿 60 分钟、过期上传 7 天、撤销分享 30 天 |
| 运行时 | 日志级别、CookieSecure（auto/always/never）、TrustProxy |
| 其他 | 各模块 `Limits.*` 配额、`RateLimits.*`、`Files` 修订配额等 |

运行时配置（`config_runtime.go`）读取时对非法/非正值回退默认，并对相关项做互相钳制（如分块上下限、分页大小）。

### 后台维护入口

- 启动与每隔一段时间执行：清理过期上传与临时文件、回收站对账、隔离区清理、草稿/版本孤儿清理、失效引用/撤销分享清理、在线状态检查等（各模块明细见对应文档）。
- 管理后台可触发热重启/配置热生效等操作，见 `admin.md`。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理认证、会话、用户、头像、系统设置与公共请求处理 | — |
| 2026-12-29 | 新增账号级点选文字验证码（`GET /api/auth/captcha`、`accountGuard`、登录接口 `captchaId/captchaPoints` 与后台动态配置） | — |
| 2026-12-29 | 扩展验证码到注册（始终）、免密登录发起（始终）与分享密码解锁（失败达阈值），移除按用户名+IP 的登录失败延迟（`loginGuard`），保留各接口 IP 限流 | — |
| 2026-12-29 | 验证码支持 `theme` 查询参数，新增深色主题背景与浅色字色，前端弹窗随明暗主题请求对应配色 | — |
