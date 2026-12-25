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
