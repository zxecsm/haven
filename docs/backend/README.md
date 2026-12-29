# Haven 后端逻辑文档索引

本目录记录 Haven 后端各模块「每一步实际做了什么」，重点是校验、执行顺序、外部副作用、失败与回滚边界。
接口字段、请求/响应结构与错误码清单以 [`docs/API.md`](../API.md) 为准，这里不重复字段说明；前端交互说明见 [`docs/UI.md`](../UI.md)。

## 阅读约定

- 每个模块一份文档，开头标注对应源码，按编号步骤记录单个操作的行为。
- 所有模块文档使用同一套结构：入口与权限、校验、步骤、副作用、失败/边界、变更记录。
- 变更记录表记录日期、改动摘要与对应提交；初版日期为 `2026-12-29`、提交为 `—`。
- 多处共用的隐藏副作用会显式写出：撤销分享、元数据迁移/清理、实时事件广播、备份/恢复、后台任务、blob 引用与延迟清理。

## 模块索引

| 文档 | 模块 | 主要源码 |
| --- | --- | --- |
| [auth.md](auth.md) | 认证、用户与公共请求处理 | `httpapi/server.go`、`auth.go`、`user.go`、`session.go`、`passwordless.go`、`middleware.go`、`ratelimit.go`、`config_runtime.go` |
| [admin.md](admin.md) | 管理后台：配置、密钥、监控、日志与用户管理 | `httpapi/admin_config.go`、`admin_overview.go`、`admin_metrics.go`、`admin_restart.go`、`admin_logs.go`、`admin_users.go` |
| [bookmarks.md](bookmarks.md) | 书签、书签分组与元数据抓取 | `httpapi/bookmarks.go`、`bookmark_groups.go`、`bookmark_history.go`、`bookmark_icons.go`、`bookmark_import.go`、`bookmark_meta.go`、`favicon_cache.go` |
| [chat.md](chat.md) | 聊天、群聊、好友与附件 | `httpapi/chat_routes.go`、`chat_service.go`、`chat_friends.go`、`chat_groups.go`、`chat_events.go`、`chat_attachments.go` |
| [clipboard.md](clipboard.md) | 剪贴板同步 | `httpapi/clipboard.go` |
| [files.md](files.md) | 文件管理器与上传 | `httpapi/files_*.go`、`uploads*.go`、`files_media_import.go` |
| [images.md](images.md) | 图床（图片托管） | `httpapi/images.go`、`images_service.go`、`thumbnail_sizes.go` |
| [library.md](library.md) | 文件库（Blob 存储）、引用与秒传 | `httpapi/library_routes.go`、`library_instant.go`、`internal/library/*` |
| [music.md](music.md) | 音乐、歌单与音乐分享联动 | `httpapi/music_routes.go`、`music_service.go`、`music_playlists.go`、`music_repo.go`、`music_subsonic.go` |
| [notes.md](notes.md) | 笔记与笔记本 | `httpapi/notes.go`、`notes_repo.go`、`notes_service.go`、`notebooks.go` |
| [notifications.md](notifications.md) | 通知中心、外部转发与收信 | `httpapi/notifications.go`、`notifications_routes.go`、`notifications_receive.go`、`notifications_forward.go` |
| [public-api.md](public-api.md) | 公开 API：favicon 与公开壁纸 | `httpapi/publicapi.go`、`publicapi_favicon.go`、`publicapi_wallpapers.go`、`favicon_cache.go` |
| [realtime.md](realtime.md) | 实时通道 `/ws`、推送与在线状态 | `httpapi/realtime_hub.go`、`push.go`、`presence_notify.go` |
| [reminders.md](reminders.md) | 提醒与到期调度 | `httpapi/reminders.go`、`reminders_repo.go`、`reminders_cursor.go`、`reminders_notify.go`、`reminders_scheduler.go` |
| [search.md](search.md) | 全局搜索入口与搜索历史 | `httpapi/search.go`、`search_service.go`、`search_icons.go` |
| [shares.md](shares.md) | 公开分享与访问端 `/api/public/shares` | `httpapi/shares.go`、`shares_public.go`、`shares_service.go`、`shares_music.go`、`shares_repo.go` |
| [ssh.md](ssh.md) | SSH 主机、终端 WebSocket 与 SFTP | `httpapi/ssh_routes.go`、`ssh_service.go`、`ssh_connect.go`、`ssh_terminal.go`、`ssh_sftp*.go` |
| [subsonic.md](subsonic.md) | Subsonic 兼容 API | `httpapi/subsonic.go`、`subsonic_auth.go`、`subsonic_service.go`、`subsonic_xml.go`、`music_subsonic.go` |
| [tasks.md](tasks.md) | 任务中心：排队、进度、取消与结果 | `httpapi/tasks.go`、`tasks_repo.go`、`tasks_routes.go` |
| [wallpapers.md](wallpapers.md) | 壁纸库、收藏与用户壁纸槽位 | `httpapi/wallpapers.go`、`wallpapers_service.go`、`publicapi_wallpapers.go`、`thumbnail_sizes.go` |

## 跨模块主题速查

- **公共请求处理**：中间件顺序、限流、错误响应、安全头、请求体限制见 [auth.md](auth.md)。
- **实时推送**：`/ws` 鉴权、订阅、事件广播与在线状态见 [realtime.md](realtime.md)；SSH 终端 `/ws/terminal` 独立实现，见 [ssh.md](ssh.md)。
- **Blob 引用与延迟清理**：引用模型、秒传与回收站/隔离区见 [library.md](library.md)；各业务写入/删除时对 blob 的引用副作用见对应模块文档。
- **公开访问的两套体系**：
  - `/api/public/favicon`、`/api/public/wallpapers*` 属于公开 API，受功能开关、API Key 与独立限流控制，见 [public-api.md](public-api.md)。
  - `/api/public/shares*` 属于公开分享，业务逻辑见 [shares.md](shares.md)；会获得公开 API 的 CORS 响应头，但不受公开 API 的 Key 与独立限流控制。
- **后台维护与定时任务**：日志清理与密钥轮换见 [admin.md](admin.md)；提醒调度见 [reminders.md](reminders.md)；文件/上传/分享/文件库的后台清理见 [files.md](files.md)、[shares.md](shares.md)、[library.md](library.md)；通知转发见 [notifications.md](notifications.md)。
- **关闭钩子**：实时 Hub、SSH 会话、通知转发与任务中心的优雅关闭见 [admin.md](admin.md) 与各模块文档。

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：后端模块文档总索引与跨模块主题速查 | — |
