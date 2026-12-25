# Go 重写缺陷登记（bugfix-log）

> 记录迁移过程中发现的原 Node 实现缺陷/危险写法，以及 Go 实现中的修复与回归测试。
> 优先级：安全漏洞与数据丢失 > 崩溃/死锁/泄漏/卡死 > 功能正确性 > 性能 > 体验。
> 涉及外部行为变化的修复必须同步更新 OpenAPI / `docs/API.md` / README / 前端 / 扩展。

## 登记模板

| 字段 | 内容 |
| --- | --- |
| 编号 | BUG-000 |
| 发现阶段/模块 | 阶段 X / 模块名 |
| 原文件/函数 | `server/src/...` |
| 问题描述 | 什么问题、触发条件 |
| 影响 | 安全 / 数据 / 功能 / 性能 / 稳定性 |
| 复现方式 | 复现步骤或最小测试用例 |
| Go 修复 | 新实现如何修复 |
| 外部行为变化 | 无 / 有（说明同步更新的文档与前端） |
| 回归测试 | `backend/.../*_test.go` 测试名 |

## 已登记缺陷

| 编号 | 阶段/模块 | 原文件/函数 | 问题 | 影响 | Go 修复 | 外部行为变化 | 回归测试 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| BUG-001 | 阶段 1 / 头像上传 | `server/src/modules/user/avatar.ts` `avatarService.save` | 托管图片允许 AVIF（`MIME_EXT`/检测集合包含 `image/avif`/`avif`），错误文案也只覆盖旧集合；SVG/ICO/HEIC 等未统一按不支持格式拒绝 | 安全/兼容：引入解码器不支持的格式，与计划「托管图片仅支持 JPEG/PNG/GIF/WebP/BMP，AVIF/SVG/ICO/HEIC 返回 400 `UNSUPPORTED_IMAGE_FORMAT`」不一致 | Go 按内容嗅探先拒绝 AVIF/SVG/ICO/HEVC 系列（含 HEIC/HEIF `ftyp` brand），允许集合固定为 JPEG/PNG/GIF/WebP/BMP；不支持格式返回 400 `UNSUPPORTED_IMAGE_FORMAT`，detail 改为 `只支持 PNG/JPG/GIF/WebP/BMP` | 有：AVIF 不再可作为头像上传；错误码/提示文案变更，已同步 OpenAPI `uploadAvatar` 描述；前端无需改动（上传失败直接展示 `ApiError.message`） | `backend/internal/httpapi/stage1_test.go` `TestProfileAvatarAndTwoFactor`、`TestLimitsAndAvatarErrors` |
| BUG-002 | 阶段 1 / 头像缩略图 | `server/src/modules/user/avatar.ts` `avatarService.thumbnail`、`server/src/utils/thumbnail.ts` | 旧实现依赖 sharp/libvips 生成 128px WebP 缩略图（`.webp` + `Content-Type: image/webp`） | 依赖/可移植性：二进制不能做到纯 Go/无 CGO 静态构建；输出格式与计划纯 Go 管线约定不一致 | Go 使用纯 Go 管线 `utils/imageutil.EnsureThumbnail`（解码器支持 JPEG/PNG/GIF/WebP/BMP，EXIF 方向纠正，CatmullRom，128px cover，透明通道输出 PNG），缓存文件名 `<userId>-<updated_at>.png`，响应 `Content-Type: image/png`；缩略图失败（如源图异常）回退原图行为保持 | 有：头像缩略图 URL 由前端使用后端返回的 opaque 路径，无需修改；直接读取接口的 `Content-Type` 从 `image/webp` 变为 `image/png`，已同步 OpenAPI `getUserAvatar`（列 image/png 等）；缓存文件名后缀变化，旧缓存不迁移 | `backend/internal/httpapi/stage1_test.go` `TestProfileAvatarAndTwoFactor`、`backend/internal/utils/imageutil/imageutil_test.go` `TestReadImageMetaAndThumbnail` |

## 已知差异 / 有意改进

| 项 | 说明 |
| --- | --- |
| 数据目录 | 按重写计划统一切换到 `$HAVEN_DATA_DIR/.haven/`（旧 Node 为 `.h_config/`），不迁移旧数据/配置/哈希/缩略图，也不双写；相关路径集中于 `backend/internal/config.Paths` |
| 两步验证二维码 | Go 使用 `github.com/skip2/go-qrcode` 在服务器端直接生成 240px PNG data URL（深色 `#0a101c`/浅色 `#ffffff`、1 模块静区）；二维码内容与 `otpauth://` URL 格式一致，但 PNG 像素格式/压缩编码细节与 Node `qrcode` 不保证逐字节相同 |
| 中间件细节 | `compression` 按纯 Go gzip 实现（阈值 1KB、跳过媒体流与 Upgrade），不依赖 Node `compression`；`trust proxy` 按 Express/proxy-addr 语义自行解析 hops/CIDR/loopback 与 `X-Forwarded-*`；限流使用进程内固定窗口并输出 draft-8 头（`RateLimit`/`RateLimit-Policy`/429 `Retry-After`） |
| 登录失败保护 | `loginGuard` 与旧实现保持一致（按用户名 30 分钟记录、递增延迟 250ms→3s 上限、最多 10000 条），Go 侧新增单测并确保并发安全 |
| 乐观锁时间戳单调递增 | 笔记/书签更新时若 `nowMs <= existing.updatedAt` 则使用 `existing.updatedAt + 1`，避免 Go 进程内同一毫秒连续请求导致 `baseUpdatedAt` 乐观锁冲突检测失效；旧 Node 实现依赖请求间隔大于 1ms，行为风险登记为修复项，回归测试 `TestStage2FullServerIntegration` |
| 笔记分类排序 | 旧实现用 `localeCompare('zh-CN')` 排序分类名；Go 使用 `utils/sortkey` 拼音键近似，保证相同中文/英文名称顺序稳定；前后端列表顺序回归测试见 `stage2_notes_test.go` |
| 书签元信息抓取 | Go 使用 `goquery` + 标准库自定义 HTTP 客户端实现 SSRF 防护（解析后逐 IP 检验并固定拨号、重定向逐跳校验、响应大小/超时/跳数限制），错误文案与旧实现对齐；不依赖 Node `node-html-parser`/自定义 dns lookup |
| 公开 API favicon 缓存目录 | 按新数据根约定存于 `.haven/cache/favicons/`（旧为 `.h_config/favicons/`），不迁移旧缓存；缓存键/TTL/负缓存/容量清理语义保持一致 |
| 待办调度器与通知 | 阶段 2 调度器已实现持久化 `notified_at` 认领、通知表去重写入与 `pushToUser` 推送，并兼容重启；外部通知转发与 WebSocket hub 推送在阶段 5 接入，剪贴板 `clientConnId` 归属校验也待阶段 5 连接表接入 |
| 文件库哈希 | 阶段 1 最小 library 曾临时使用 SHA-256；阶段 3 按旧协议改为纯 Go BLAKE3 内容寻址（`quickHash`/分块挑战/引用一致），阶段 1/2 头像与书签图标仍通过同一 `StoreBuffer` 写入，测试覆盖兼容；无旧数据迁移 |
| 文件缩略图格式 | 旧 Node 缩略图统一输出 WebP；Go 阶段 3 新增透明检测智能缩略图：有透明像素输出 PNG，否则输出 JPEG（质量 85），缓存位于 `.haven/cache/thumbnails`；HTTP 缩略图接口按实际格式返回 Content-Type，旧 WebP 缓存不迁移 |
| 文件管理器 `.haven` 保护 | 超级管理员根为 `$HAVEN_DATA_DIR`，成员根为 `.haven/users/<userId>`；所有用户（含超级管理员）逻辑路径与真实路径（符号链接/Windows junction）均禁止访问 `.haven`，`files.allowConfigDir` 不再暴露内部目录 |
| 阶段 3 未接入项 | `/api/files/import-media` 依赖音乐/壁纸服务（留待阶段 5 收口）；`/instant-upload` 的 image/wallpaper/music 目标及上传 chat/music-video 目前只写最小 DB/library 数据，完整封面/标签/通知联动在阶段 5 补全；实时任务/通知推送回调已预留 |
| 图床/壁纸/音乐封面缩略图 | 旧 Node 缩略图统一 WebP；Go 使用 `imageutil.EnsureSmartThumbnail` 输出透明 PNG 或不透明 JPEG（质量 85），缓存目录沿用 `.haven/cache/thumbnails/<前缀>` 命名模式但扩展名为 `.png`/`.jpg`；HTTP 响应按实际格式返回 `Content-Type`，旧 WebP 缓存不迁移 |
| 音乐元数据解析 | 旧 Node 使用 `music-metadata`；Go 使用 `github.com/dhowden/tag` 解析 MP3/FLAC/M4A/OGG 标签与封面，WAV 时长用标准库解析；未覆盖的格式标签行为与原库可能存在差异，时长/标题/艺术家/专辑/封面等核心字段保持兼容 |
| Subsonic `/rest` | Go 按旧协议实现 JSON 默认 + XML（`f=xml`）envelope、明文/enc/token+salt 认证与失败锁定；二进制流接口（stream/download/cover/avatar）按实际文件内容或 MIME 白名单返回，Range/Content-Disposition 与错误 HTTP 状态按旧实现保持一致 |
| 分享密码与解锁 Cookie | 沿用 argon2id 密码哈希与 HMAC 签名 Cookie `haven_share_<token>`（HttpOnly/Lax/Path/MaxAge/Secure 语义一致）；解锁限流复用 Go 内存固定窗口并输出 draft-8 头；文件改名/移动/覆盖/删除/回收站/上传覆盖时自动撤销对应路径分享，历史撤销分享由每日维护任务清理 |
| 搜索图标抓取 | Go 复用书签模块 SSRF 安全 HTTP 客户端（解析 IP 校验、固定拨号、逐跳重定向校验、响应大小/超时限制）；超级管理员保留内网抓取豁免；图标存储继续走统一 `library` blob/ref（不建模块独立目录） |
| 聊天附件缩略图 | 旧 Node 聊天缩略图输出 WebP；Go 使用 `imageutil.EnsureSmartThumbnail` 输出透明 PNG / 不透明 JPEG，接口按实际格式返回 `Content-Type`；缓存位于 `.haven/cache/thumbnails/chat`，旧缓存不迁移 |
| 聊天附件引用与回收 | 附件统一走 `library_blob`/`library_ref`（owner_type `chat` 等）；撤回/清空/全员清空/解散/清理只删除对应聊天引用，不物理删除仍被其它资源引用的 blob；缩略图/临时文件不纳入备份 |
| 实时 hub 慢消费者保护 | Go 为每个 WS 连接使用有界发送队列 + 写超时，队列满或写失败即断开该连接，不阻塞其它订阅者；事件只序列化一次再分发；事件历史每主题 500 条、重放总预算 200 条、内存 Map 有界；连接关闭/心跳/会话过期/停用均清理并触发 presence 更新 |
| 终端 WebSocket | Go 使用独立 `/ws/terminal` 连接管理器（gorilla/websocket + x/crypto/ssh + pty），不依赖 Node ssh2；失败/关闭码沿用 4001/4004/4029/1012 语义；同一 key 重连替换旧连接，账号/会话/停机主动关闭并释放资源 |
| SSH 凭据加密 | 统一使用 `utils/secret` v2 AES-256-GCM 信封（keyId + 当前密钥环），管理后台密钥轮换重加密 `ssh_host.secret` 与 `music_subsonic_account.password_enc`；旧 Node 数据不迁移 |
| 通知转发/收信 | Go 复用 SSRF 安全 HTTP 客户端实现转发（超管可内网、普通用户禁内网、始终禁自收信 URL、hop 限制），待转发合批/重试/并发有上限并随关机关闭；外部收信 `/api/s/:token` 不受 Origin 校验且统一 403 防止账号探测 |
| 阶段 6 日志与重启 | 日志查询同时解析旧 pino 格式与 Go zap JSON；`runtime.logLevel` 支持运行时热更新；页面重启在 `HAVEN_ALLOW_RESTART` 开启且 handler 可用时返回 202 并优雅关闭退出（退出码 0 由容器重启），30s 冷却防抖 |
| 阶段 5/6 未覆盖项 | `/api/files/import-media`（扫描文件导入壁纸/音乐）与音乐 MV 播放列表旧联动未在本轮迁移；`tasks` 失败通知仍走既有任务表写入/推送路径，未接入外部转发；Subsonic 账号/终端真实外部主机验证受本机环境限制，使用内嵌 SSH/SFTP 服务器与旧协议测试等价验证 |
| 阶段 7/8 交付 | 旧 `server/` 已删除；`api/openapi.yaml` 与 `api/realtime.md` 为机器契约/WS 协议事实源；新增 `scripts/smoke.mjs` 可执行冒烟与 `TestStage8HundredWSConnectionsBroadcast` 100 连接回归；Dockerfile 改为 Node 构建前端 + Go 静态编译 + distroless nonroot；本机无 Docker/Playwright，镜像构建与浏览器 E2E 需在具备环境补跑（已记录于迁移进度） |
