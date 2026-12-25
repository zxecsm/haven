# Haven Go 重写迁移进度

> 对应计划：`plan/haven-go-rewrite-plan.md`（阶段 0–8）。每完成一个模块/阶段更新本文件并提交。
> 最后更新：2026-12-25

## 当前状态

- 当前阶段：**阶段 0 已完成，等待进入阶段 1**
- 已完成模块：健康检查 `/api/health`、配置/日志/路径基础设施、OpenAPI 契约骨架与代码生成、构建/测试/基准框架、文档模板
- 旧 `server/`（Node）保持原样，阶段 8 前不删除

## 环境与选型记录

| 项 | 决定/版本 | 说明 |
| --- | --- | --- |
| Go | `1.26.5`（`go.mod` 已写明） | 本机工具链 `go version go1.26.5 windows/amd64` |
| HTTP | `gin-gonic/gin v1.12.0` | 仅使用 `net/http` 兼容处理，不使用会缓存整表单的 `ParseMultipartForm` |
| 日志 | `go.uber.org/zap v1.28.0` + `lumberjack.v2 v2.2.1` | JSON 输出到 stderr 与 `.haven/logs/haven.log`（10MB 单文件，保留 60 份/14 天） |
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
5. `seed-demo`、`set-superadmin` 子命令入口已在 `cmd/haven/main.go` 声明，阶段 0 执行会以退出码 2 提示「后续阶段实现」；分别计划在阶段 6 与阶段 1/6 完成，不属于 HTTP 占位接口。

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

## 阶段 1：公共基础层与认证闭环（未开始）

- [ ] 配置完整语义（`HAVEN_PUBLIC_DIR`/`COOKIE_SECURE`/`TRUST_PROXY`/`LOG_LEVEL`/`HAVEN_ALLOW_RESTART`/`HAVEN_ADMIN_PASSWORD`）与 config.json 全量配置节
- [ ] 数据库基础设施：`modernc.org/sqlite`、pragma、FTS5 冒烟测试、`pressly/goose/v3` 迁移、初始管理员创建
- [ ] 中间件全集：body 大小限制、compression 跳过媒体、trust proxy 精确解析、限流、Origin 校验、attachUser
- [ ] 工具：ULID、时间、游标分页、Argon2id、token 哈希、AES-256-GCM、TOTP、排序 key、路径安全
- [ ] `/api/auth` 全量（bootstrap/login/logout/register/passwordless/2FA/登录保护/登录通知）
- [ ] `/api/users` 基础、`/api/system`、静态资源 SPA 注入（build meta/customHead/customBody）
- [ ] 前端接入生成类型，登录/刷新/登出/两步验证页面可用

## 阶段 2：内容类 CRUD 模块（未开始）

- [ ] notebooks
- [ ] notes（FTS5、历史版本、草稿、回收站、批量）
- [ ] clipboard
- [ ] reminders（调度器）
- [ ] bookmarks + bookmark-groups（抓取、图标、导入导出、历史）
- [ ] publicapi（Token/开关/鉴权）
- [ ] 前端逐页接入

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

- 先读 `docs/API.md` §1–3、§21.1 与 `server/src/{config,middleware,auth,utils}`、`modules/{auth,user,system}`、对应测试。
- 阶段 1 首个提交：数据库基础设施（modernc sqlite + pragma + FTS5 冒烟 + goose 迁移 + 管理员创建）。
