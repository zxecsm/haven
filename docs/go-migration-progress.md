# Haven Go 重写迁移进度

> 对应计划：`plan/haven-go-rewrite-plan.md`（阶段 0–8）。每完成一个模块/阶段更新本文件并提交。
> 最后更新：2026-12-25

## 当前状态

- 当前阶段：**阶段 2 已完成，可以进入阶段 3**
- 已完成模块：阶段 0/1 全部基础与认证闭环；阶段 2 的笔记分类（递归树/位置/回收站/恢复清理）、笔记（FTS5/LIKE 搜索、树/列表/标签、历史版本、草稿、回收站、批量、Markdown 导入导出 ZIP）、剪贴板、待办提醒（分页游标/摘要/批量/持久化调度器与通知）、书签与书签分组（元信息抓取、SSRF 防护、图标库/缓存/限流、Netscape 导入导出、回收站、历史）、公开 API 基础（Token 轮换、功能开关、鉴权中间件、favicon 磁盘缓存与接口）、后台配置读写（完整配置深合并校验）；OpenAPI 阶段 2 契约与前端生成类型同步
- 旧 `server/`（Node）保持原样，阶段 8 前不删除

## 环境与选型记录

| 项 | 决定/版本 | 说明 |
| --- | --- | --- |
| Go | `1.26.5`（`go.mod` 已写明） | 本机工具链 `go version go1.26.5 windows/amd64` |
| HTTP | `gin-gonic/gin v1.12.0` | 仅使用 `net/http` 兼容处理，不使用会缓存整表单的 `ParseMultipartForm` |
| 日志 | `go.uber.org/zap v1.28.0` + `lumberjack.v2 v2.2.1` | JSON 输出到 stderr 与 `.haven/logs/haven.log`；单文件大小/保留天数来自 `config.json` 的 `logs.maxFileMb`/`logs.retentionDays`（默认 10MB/14 天，最多 60 份历史文件、不压缩） |
| ID | `oklog/ulid/v2 v2.1.2` | 26 位 ULID，单调递增 |
| OpenAPI 生成 | `oapi-codegen/v2 v2.9.0`（go tool 固定版本） | 生成 Go 类型 + 内嵌 spec 到 `backend/internal/httpapi/openapi/openapi.gen.go`；oapi-codegen 不支持 Gin 路由生成，路由手写并用契约测试校验路径/操作一致 |
| 前端类型生成 | `openapi-typescript v7.13.0`（web devDependency） | 生成 `web/src/api/generated/schema.d.ts` |
| 数据根默认值 | `HAVEN_DATA_DIR` 默认 `/data`；`make dev` 设 `./app_data` | 遵循计划「默认 `/data`」，本地开发脚本使用被 `.gitignore` 忽略的 `./app_data` |
| 路径集中管理 | `backend/internal/config/config.go` `Paths` | 全部应用数据在 `$HAVEN_DATA_DIR/.haven/` 下，目录权限 `.haven` 0700、子目录 0700/0750 |
| 配置 | 标准库 `encoding/json` + 环境变量解析 | `config.json` 位于 `.haven/config.json`，原子写回，只读快照 `atomic.Value`；阶段 0 仅含 `allowRegister/customHead/customBody/runtime`，后续阶段向后兼容扩展 |

### 遇到的问题与处理

1. `sum.golang.org` 本机 IPv6 连接被重置 → 本地执行使用 `GOPROXY=https://goproxy.cn,direct`、`GOSUMDB="sum.golang.org https://goproxy.cn/sumdb/sum.golang.org"`，`go.mod`/`go.sum` 正常生成，不写入本地网络配置。
2. `openapi-typescript@7.13.0` peer 依赖要求 `typescript@^5.x`，项目使用 TypeScript 6 → 使用 `npm install --legacy-peer-deps` 安装；生成结果与 `vue-tsc` 通过，待上游支持 TS6 后移除该参数。
3. 本机无 `make`/POSIX shell → `Makefile` 按计划交付（CI/Linux 使用），本机门禁逐项执行等价命令并记录如下。
4. `oapi-codegen` 不生成 Gin 绑定 → 采用生成类型 + 内嵌 spec + `gin` 手写路由，契约测试校验 `api/openapi.yaml` 与内嵌 spec 操作集合一致、operationId 唯一、tag 已声明、生成 TS 文件存在。
5. `seed-demo`、`set-superadmin` 子命令入口已在 `cmd/haven/main.go` 声明，阶段 0 执行会以退出码 2 提示「后续阶段实现」；分别计划在阶段 6 与阶段 6 完成，不属于 HTTP 占位接口。
6. OpenAPI 扩充后 `oapi-codegen` 为 `oneOf` 生成代码需要 `github.com/oapi-codegen/runtime v1.10.0` → 已通过 `go mod tidy` 作为直接依赖写入 `backend/go.mod`/`go.sum`（纯 Go，无 CGO）。
7. 阶段 1 前端类型直接引用生成文件：`web/src/types/api.ts` 的 `User`/`UserRole`/`RuntimeLimits`/`ProblemDetails`/`UserSession`，以及 `web/src/api/{auth,user}.ts` 的认证/资料/两步验证/会话响应类型均来自 `web/src/api/generated/schema.d.ts`。
8. 阶段 2 元信息抓取使用 `github.com/PuerkitoBio/goquery v1.14.0`（按计划引入，纯 Go，无 CGO）解析 HTML；SSRF 防护用标准库自定义 `http.Client`（DNS 解析后按 IP 校验并固定拨号、重定向逐跳校验、限制响应大小/超时/重定向次数）实现，不依赖 Node 的 `node-html-parser`/自定义 dns lookup。
9. 阶段 2 前端类型继续引用生成文件：`web/src/types/api.ts` 的笔记/分类/待办/书签/书签分组/站点元信息类型，以及 `web/src/api/clipboard.ts` 的类型改为引用 `schema.d.ts`；现有笔记、书签、待办、剪贴板页面无需修改调用路径即可对接 Go 后端。

## 阶段 0：脚手架、契约基线与工程流程 ✅

- [x] 创建 `backend/` Go 模块 `github.com/zxecsm/haven/backend`，`cmd/haven/main.go`（`serve`/`healthcheck`/`version`），标准库 env + JSON 配置加载，Zap + lumberjack 日志；`CGO_ENABLED=0` 可编译
- [x] `api/openapi.yaml` 骨架：公共组件（`ProblemDetails`、分页参数、统一 7 类错误响应、`User`、`AuthSessionResponse`、`TaskView`、`UploadSession`、`HealthResponse`、`cookieAuth`）与全部模块 tags；当前已实现路径 `GET /api/health`
- [x] `api/oapi-codegen.yaml` 配置 `oapi-codegen` 生成 Go 类型/内嵌 spec；`openapi-typescript` 生成前端类型；`Makefile` 写好 `gen/gen-check/dev/test/lint/web/build/bench/vuln/clean`
- [x] 建立 `docs/go-migration-progress.md`、`docs/bugfix-log.md`
- [x] 性能基准框架：`backend/internal/httpapi/bench_test.go`（`BenchmarkHealth`，`-benchmem`）+ `scripts/loadtest.mjs` 本地压测脚本
- [x] OpenAPI 契约检查测试：`backend/tests/contract_test.go`（YAML 解析/校验、内嵌 spec 与文件操作集合一致、生成前端类型存在）
- [x] 前端 `web/src/api/http.ts` 保留 ofetch 封装与 `ApiError`，`ProblemDetails` 改为引用生成类型 `web/src/api/generated/schema.d.ts`；Vite 代理已指向 `5555`
- [x] 最小 `GET /api/health`（公开，Gin + requestId + 访问日志 + recover + 安全头 + problem+json 错误/404 + SPA 静态托管）

### 阶段 0 验收门禁结果

| 命令 | 结果 |
| --- | --- |
| `go tool oapi-codegen -config ../api/oapi-codegen.yaml ../api/openapi.yaml` + `npx openapi-typescript api/openapi.yaml -o web/src/api/generated/schema.d.ts` | 通过；重复生成无 diff（`make gen-check` 等价逻辑） |
| `gofmt -l .` | 无输出 |
| `go vet ./...` | 通过 |
| `go test ./...` | 通过（config/httpapi/redact/tests 全部 ok） |
| `CGO_ENABLED=0 go build ./cmd/haven` | 通过 |
| `npm --prefix web run typecheck` | 通过（`vue-tsc --noEmit`） |
| `npm --prefix web run build` | 通过，产物复制到 `backend/internal/web/public/` |
| `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/haven.exe ./cmd/haven` | 通过；Windows 二进制含前端约 22.2 MB |
| 运行验证 | `GET /api/health` 返回 `{"status":"ok","time":...}`；`haven.exe healthcheck` 退出码 0；`/api/nope?token=abc` 返回 404 `application/problem+json`（`ROUTE_NOT_FOUND`，instance 已脱敏）；`/` 返回内嵌 SPA 200 |
| 本地基准（`node scripts/loadtest.mjs .../api/health 20 2`） | 4640 请求，0 错误，约 2319 rps，p50 7.25ms / p95 13.88ms / p99 24.9ms（Windows 本机，仅作为阶段 8 对比基线） |

阶段 0 结论：验收门禁全部通过。

## 阶段 1：公共基础层与认证闭环 ✅

- [x] 配置完整语义（`HAVEN_PUBLIC_DIR`/`COOKIE_SECURE`/`TRUST_PROXY`/`LOG_LEVEL`/`HAVEN_ALLOW_RESTART`/`HAVEN_ADMIN_PASSWORD`）与 config.json 全量配置节；数据统一位于 `$HAVEN_DATA_DIR/.haven/`
- [x] 数据库基础设施：`modernc.org/sqlite`、WAL/pragma、FTS5 冒烟测试、`pressly/goose/v3` 迁移 + checksum 校验、初始管理员创建（随机密码仅打印凭据卡片）
- [x] 中间件全集：body 大小限制（JSON 16MB / urlencoded 5MB / text 64KB，`/api/notes*` 跳过 JSON 限制）、gzip compression（阈值 1KB，跳过媒体流与 Upgrade）、trust proxy 精确解析（hops/CIDR/loopback、Express `req.ip`/`req.protocol` 语义）、draft-8 限流头（api/login/passwordless-status）、Origin 同源校验、attachUser、访问日志 device/userAgent/真实 IP、panic→problem+json
- [x] 工具：ULID、时间（ms）、游标分页、Argon2id、token 哈希、AES-256-GCM、TOTP（含防重放与 otpauth URL）、排序 key、路径安全、图片嗅探/元数据/纯 Go 缩略图、multipart 流式解析、批量上限；均补充 Go 单测
- [x] `/api/auth` 全量：bootstrap、login/logout、register 开关、loginGuard 递增延迟、会话滑动续期节流与每用户上限、2FA setup/enable/disable、免密登录 request/status/approve/deny（内存 TTL/每用户 3 条/复用/错数字作废）、登录通知推送回调（`PushToUserExceptSession`，排除新会话）
- [x] `/api/users` 全量：me/limits、PATCH me（忽略转发配置）、修改密码踢其他设备、注销账号（2FA/超管/最后管理员保护、目录与头像缩略图清理、连接关闭回调）、登录设备列表/单删/批删/exceptCurrent/全部撤销、头像上传/读取（128px PNG 缩略图失败回退原图）/删除；头像统一走 `library` blob/ref 与 `imageutil`
- [x] `/api/system/settings`：管理员读取、仅超级管理员修改 `allowRegister` 并持久化配置
- [x] 静态资源托管：SPA 回退、`haven-build` meta 注入、`customHead/customBody` 注入与热更新、哈希资源长期缓存/固定文件名 `no-cache`+ETag、缺失 index 提示/503、`WatchWebBuild` 轮询回调
- [x] `cmd/haven`：启动时 Ensure 路径→配置→日志（动态大小/保留天数）→打开 DB→迁移→初始管理员→周期清理过期会话与绝对生命周期会话→注入 batch 上限与 web/httpapi 依赖→退出时关闭 DB
- [x] OpenAPI 扩充阶段 1 全部 `/api/auth`、`/api/users`、`/api/system` 路径与 schema；重新生成 Go/TS 类型；前端 `User`/`RuntimeLimits`/`ProblemDetails`/`UserSession` 与认证/用户 API 类型直接引用生成类型
- [x] 测试：`backend/internal/httpapi/stage1*_test.go` 覆盖登录/会话/限流/CSRF/problem/2FA/免密/头像/通知回调/trust proxy/压缩/recovery/客户端校验；`backend/internal/web/web_test.go` 覆盖构建注入/缓存/热替换；`backend/internal/utils/*` 单测覆盖工具包

### 阶段 1 验收门禁结果

| 命令 | 结果 |
| --- | --- |
| `go tool oapi-codegen -config ../api/oapi-codegen.yaml ../api/openapi.yaml` + `npx openapi-typescript ../api/openapi.yaml -o src/api/generated/schema.d.ts` | 通过；重复生成无 diff |
| `gofmt -l .` | 无输出 |
| `go vet ./...` | 通过 |
| `go test ./...` | 通过（config/db/httpapi/web/utils/tests 全部 ok） |
| `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/haven.exe ./cmd/haven` | 通过 |
| `npm --prefix web run typecheck` | 通过（`vue-tsc --noEmit`） |
| `npm --prefix web run build` | 通过，产物已复制到 `backend/internal/web/public/` |
| 空数据目录首次启动实机验证 | 启动自动创建 `.haven/db/haven.db` 与 `config.json`，创建初始管理员 admin；`/api/health` 200；`/api/auth/login` 200 并下发 Cookie；`/api/users/me` 200；`/` 返回注入 `haven-build` 的前端页面 |

阶段 1 结论：验收门禁全部通过。外部行为差异（托管头像格式集合、缩略图 PNG）已登记到 `docs/bugfix-log.md` 并同步更新 OpenAPI。

## 阶段 2：内容类 CRUD 模块 ✅

- [x] `notebooks`：递归树/搜索含祖先/计数/创建/更新/位置拖拽/删除（整棵子树进回收站）/批量恢复/彻底删除与层级、数量限制；排序使用 `utils/sortkey` 拼音键近似 JS `localeCompare('zh-CN')`
- [x] `notes`：笔记 CRUD、游标分页（手动顺序 + 更新时间 + ID）、FTS5（trigram）搜索与 1-2 字 LIKE 回退、标签同步、树/懒加载子节点/祖先路径/统计、乐观锁 `NOTE_CONFLICT`、历史版本（保留 20 条）、草稿（含 `baseUpdatedAt` 冲突）、回收站恢复/彻底删除/清空、批量移动/删除（动态 `limits.bulk`）、Markdown 导入与 ZIP 导出（路由级 16MB JSON / 48MB 导入限制，鉴权后解析）；子笔记分类约束与删除清理、超限跳过等不变量按旧测试实现
- [x] `clipboard`：GET/POST、空白保留、单用户仅保留最新一条、空内容 `CLIPBOARD_EMPTY`、大小上限 `CLIPBOARD_TOO_LARGE`（413）、实时推送事件（`fromConnId` 校验将在阶段 5 接入 WebSocket hub 连接表）
- [x] `reminders`：分页（scope/group/limit/cursor/page 跳页）、摘要（pending/done/pendingDue/pendingPlain/pendingSoon 2 天阈值）、CRUD、toggle、批量动作（complete/uncomplete/pin/unpin/delete）、清空已完成、配额限制；持久化调度器（首轮 1s 后每 30s、`notified_at` 去重并写通知/推送，重启不丢调度，超过 24h 过期标记，失败释放认领）
- [x] `bookmarks` + `bookmark-groups`：分组树与计数、书签全量/分组/未分组列表与服务端分页/游标、搜索（标题/URL/标签）、创建/更新（`BOOKMARK_CONFLICT` 乐观锁）/拖拽定位/移动/重排、回收站（搜索游标绑定、批量恢复/彻底删除/清空）、嵌套分组移动自身校验与 8 层限制、分组批量删除级联、浏览器书签 HTML 导入导出（安全实体处理、data URI 图标限制、按实际新增校验上限）、元信息抓取与图标上传/解析/重定向/读取鉴权（库 blob+ref、预览归属、按用户限流 20/20 次/分钟）
- [x] `publicapi` 基础：公开 API 配置（启用/匿名/限流/功能开关）、超级管理员 Token 轮换（`hapi_` 前缀，仅返回一次明文）、Header/401/404/429 鉴权中间件与 CORS/CORP/`X-Robots-Tag` 头、`GET /api/public/favicon`（磁盘缓存 7 天/负缓存 60s/容量上限清理/SSRF 防护/`format=image|json`）；壁纸公开接口待阶段 4 `wallpapers` 模块一并提供（不建空桩）
- [x] 后台配置：`GET/PUT /api/admin/config` 完整配置深合并与范围校验（旧 `limits/rateLimits/uploads/...` 增量更新保留未提交字段）、敏感项角色边界（普通管理员仅 `shares`/`runtime.logLevel`）、普通管理员响应裁剪、`POST /api/admin/public-api/rotate`；日志级别运行时热更新留待阶段 6 统一日志管理接入
- [x] OpenAPI 阶段 2 全部新路径/schema 补齐并生成 Go/TS；`web/src/types/api.ts` 与 `web/src/api/clipboard.ts` 接入生成类型
- [x] 测试：新增 `stage2_*_test.go`、`bookmark_stage2_test.go`、`favicon_cache_test.go` 覆盖笔记/分类不变量、FTS 同步、回收站、草稿/历史、导入导出、批量上限、剪贴板、待办游标/分页/摘要/批量/调度器、书签 CRUD/分组/导入导出/409/SSRF/图标/历史/限流、公开 API 配置/Token/缓存/限流、后台配置角色边界与动态 limits.bulk 集成

### 阶段 2 验收门禁结果

| 命令 | 结果 |
| --- | --- |
| `go tool oapi-codegen` + `npx openapi-typescript` | 通过；阶段 2 契约合法且生成成功 |
| `gofmt -l .` | 无输出 |
| `go vet ./...` | 通过 |
| `go test ./...` | 通过（config/db/httpapi/web/utils/tests 全部 ok） |
| `npm --prefix web run typecheck` | 通过 |
| `npm --prefix web run build` | 通过，产物已复制到 `backend/internal/web/public/` |
| `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/haven.exe ./cmd/haven` | 通过（约 30.1 MB） |
| 实机启动验证 | `/api/notes` 创建 201、FTS 搜索命中、`/api/clipboard` 200、`/api/reminders` 201、`/api/bookmark-groups`/`/api/bookmarks` 201、`/api/bookmarks/tree` 200 |

阶段 2 结论：验收门禁全部通过。

## 阶段 3：统一文件库、文件、上传、任务与缩略图核心（未开始）

- [ ] libraryService（blob/ref/GC/秒传）
- [ ] 文件 CRUD + `.haven` 保护 + 回收站
- [ ] `/api/uploads` 断点续传
- [ ] 任务中心（worker pool、取消、重启恢复、WS tasks 事件）
- [ ] 压缩包 zip/unzip 与安全限制
- [ ] 纯 Go 缩略图/图片元数据与格式能力暴露
- [ ] 前端文件/上传/任务页面

## 阶段 4：媒体、分享与搜索（未开始）

- [ ] images（图床、`/i/:id`）
- [ ] wallpapers
- [ ] library 完整功能
- [ ] music + subsonic `/rest`
- [ ] shares（公开分享、`/s/:token`）
- [ ] search
- [ ] 前端页面接入

## 阶段 5：实时通道、聊天与通知（未开始）

- [ ] 实时 hub `/ws` 与协议
- [ ] presence
- [ ] notifications + 外部收信 `/api/s/:token` + 转发
- [ ] chat（会话/消息/附件/群聊/好友/昵称）
- [ ] 前端实时 store/聊天/通知

## 阶段 6：SSH/终端与管理后台（未开始）

- [ ] ssh 主机/分组/快捷命令/凭据加密
- [ ] sftp
- [ ] 终端 WS
- [ ] 管理后台（用户/日志/设置/指标/重启）
- [ ] publicapi 收尾、`seed-demo`/`set-superadmin` 子命令
- [ ] 前端 SSH/终端/管理后台页面

## 阶段 7：前端整体适配与端到端回归（未开始）

- [ ] `web/src/api/*` 全部对齐生成类型
- [ ] 全页面回归清单
- [ ] `expand/` 扩展同步
- [ ] Playwright 冒烟
- [ ] 文档/README 更新

## 阶段 8：打包、CI、清理与切换（未开始）

- [ ] 多阶段 Dockerfile（distroless/static，无 Node/libvips/CGO）
- [ ] 启停清理、定时任务
- [ ] CI 更新（Go test/lint、前端、契约检查、镜像）
- [ ] 删除旧 `server/` 与 Node 配置
- [ ] 最终验收与性能复测

## 性能基准记录

| 日期 | 场景 | 结果 | 备注 |
| --- | --- | --- | --- |
| 2026-12-25 | `GET /api/health` 20 并发 2s | 2319 rps，p95 13.88ms，0 错误 | Windows 本机，阶段 0 基线 |

## 下次开始前

- 阶段 3 参考 `docs/API.md` §6、§19–20 与 `server/src/modules/{files,uploads,tasks}`、`server/src/utils/{thumbnail,imageMeta,multipart,fs}`、`server/src/realtime/protocol.ts`（任务事件）及对应测试。
- 阶段 3 需扩展 `internal/library` 为完整 libraryService（GC、秒传、清理、缩略图缓存）并接入文件/上传/任务/媒体基础服务；注意阶段 2 已通过 `library_blob`/`library_ref` 写入头像与书签图标，保持表结构兼容。
- 阶段 5 预留：实时 hub 接入 `httpapi.Deps` 推送/关闭连接/连接校验回调（剪贴板 `clientConnId` 验证、登录通知、待办通知推送与构建变化通知）；阶段 4 补全公开 API 壁纸接口；阶段 6 接日志级别热更新与完整管理后台。
