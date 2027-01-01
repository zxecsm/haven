<p align="center">
  <img src="./web/src/assets/images/logo-haven.png" width="220" alt="Haven">
</p>

<h1 align="center">Haven</h1>

<p align="center">
  一个安静、趁手的个人门户——你的数字猫窝。<br>
  书签、笔记、待办、文件、音乐、图床、终端和分享都收在同一处；像猫一样，把喜欢的东西一件件叼回窝里。
</p>

<p align="center">
  <a href="api/openapi.yaml">OpenAPI 契约</a> ·
  <a href="docs/API.md">接口文档</a> ·
  <a href="api/realtime.md">WebSocket 协议</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#环境变量">环境变量</a> ·
  <a href="#本地开发">本地开发</a> ·
  <a href="#构建与测试">构建与测试</a> ·
  <a href="#浏览器扩展">浏览器扩展</a>
</p>

## 窝里有什么

- **书签**：分组管理、站点图标与信息抓取、导入导出、分享
- **笔记**：Markdown 编辑、历史记录、笔记分类、FTS5 搜索、回收站、分享
- **待办 / 倒计时**：任务提醒与持久化调度通知
- **文件**：上传下载、在线预览、回收站、文件分享、后台任务、zip/unzip、离线下载
- **图片 / 图床**：图片管理、纯 Go 缩略图、公开直链 `/i/:id`、回收站（上传支持 JPG/PNG/WebP/GIF/BMP，暂不支持 AVIF）
- **音乐**：歌曲、MV、歌单、歌词、收藏、下载、公开音乐搜索、歌单分享、Subsonic 1.16.1 `/rest`
- **终端**：SSH 主机管理、在线终端 `/ws/terminal`、SFTP 传输、快捷命令、known_hosts TOFU
- **聊天 / 通知**：站内聊天/群聊/好友、WebSocket `/ws` 实时通道、外部收信 `/api/s/:token`、外部转发
- **壁纸**：桌面 / 移动端壁纸、随机公开壁纸、回收站
- **移动端窗口切换**：悬浮圆点可拖动贴边，点击打开最近任务卡片（切换 / 单个关闭 / 回到桌面 / 全部关闭），长按圆点回到桌面
- **其他**：全局搜索、用户管理、日志查看、任务中心、PWA 支持

后端为**纯 Go 静态二进制**（Gin + modernc SQLite + 内嵌前端产物），运行时不需要 Node.js、libvips、ffmpeg 或任何系统原生库；前端保留 Vue 3 + Vite 构建。

## 快速开始

Docker Compose（推荐）：

```bash
docker compose up -d --build
```

或直接使用已构建的镜像：

```yaml
services:
  haven:
    image: ghcr.io/zxecsm/haven:latest
    container_name: haven
    restart: unless-stopped
    environment:
      - TZ=Asia/Shanghai
      - HOST=0.0.0.0
      - PORT=5555
      # HTTP 部署时建议设为 false，避免浏览器丢弃 Cookie
      # - COOKIE_SECURE=false
      # 反向代理时按需打开
      # - TRUST_PROXY=1
      # 允许管理员在页面触发服务重启（Docker 会自动拉起）
      - HAVEN_ALLOW_RESTART=1
    ports:
      - '5555:5555'
    volumes:
      - /:/data
```

启动后浏览器访问 `http://localhost:5555`。首次启动会自动创建数据目录、数据库、配置并生成初始管理员；密码打印在控制台（也可通过 `HAVEN_ADMIN_PASSWORD` 指定）。

> 所有应用数据统一位于 `$HAVEN_DATA_DIR/.haven/`：数据库 `.haven/db/`、配置 `.haven/config.json`、
> 日志 `.haven/logs/`、统一文件库 blobs `.haven/library/blobs/`、文件草稿与历史版本正文
> `.haven/file-drafts/`、`.haven/file-revisions/`、缓存/缩略图 `.haven/cache/`、
> 上传临时文件 `.haven/uploads/`、普通用户文件 `.haven/users/<userId>/`。
>
> 超级管理员的文件管理根目录就是 `$HAVEN_DATA_DIR`（默认 `/data`），普通用户只能访问自己的
> `.haven/users/<userId>/`；`.haven` 默认对文件 API 不可访问（含符号链接/junction 解析后的真实路径）。
> 在「设置 → 系统配置」开启“允许文件管理器访问配置目录（.haven）”后，仅超级管理员可以通过文件管理器读写 `.haven`，
> 普通用户、分享与公开接口仍不可访问。
> 容器以 root 运行，便于直接管理挂载目录中的全部文件。
> 注意：Go 版使用全新的 `.haven` 数据布局，不兼容旧 Node 版的 `.h_config` / `.h_trash` 数据目录，升级需重新初始化。

## 环境变量

| 变量                   | 默认值                     | 说明                                                                               |
| ---------------------- | -------------------------- | ---------------------------------------------------------------------------------- |
| `TZ`                   | 系统时区                   | 时区，例如 `Asia/Shanghai`；二进制已内嵌时区数据                                   |
| `NODE_ENV`             | `development`              | `production` 时默认日志级别为 `info`，否则 `debug`；Docker 镜像已设为 `production` |
| `HOST`                 | `::`                       | 监听地址。`::` 同时监听 IPv4 / IPv6；`0.0.0.0` 仅 IPv4；`127.0.0.1` / `::1` 仅本机 |
| `PORT`                 | `5555`                     | 服务端口，修改后 Docker `ports`、Nginx / Caddy 反代、前端开发代理需同步修改        |
| `COOKIE_SECURE`        | `auto`                     | `auto` 按请求协议判断；HTTPS 可设为 `always`/`true`，HTTP 设为 `never`/`false`     |
| `TRUST_PROXY`          | `off`                      | 反向代理下解析真实客户端 IP，详见下方说明                                          |
| `HAVEN_DATA_DIR`       | `app_data`（Docker 为 `/data`） | 数据目录（数据库、配置、文件库、上传等，统一在 `.haven/` 下）                 |
| `HAVEN_ALLOW_RESTART`  | 关闭（Docker Compose 示例开启） | 允许管理员在页面触发服务重启，由 Docker / systemd 自动拉起                    |
| `HAVEN_ADMIN_PASSWORD` | 随机生成                   | 首次启动创建管理员时使用的密码，不填则随机生成并打印到控制台                       |
| `LOG_LEVEL`            | 生产 `info` / 开发 `debug` | 日志级别：`debug` / `info` / `warn` / `error`                                      |

<details>
<summary><b>TRUST_PROXY 说明</b></summary>

| 值                              | 说明                                                |
| ------------------------------- | --------------------------------------------------- |
| 不设置 / `off`                  | 不信任任何代理头，适合直接访问、无反向代理          |
| `1` / `proxy`                   | 信任直连的一层代理，应用端口只对 Nginx / Caddy 开放 |
| `2`、`3` …                      | 信任 N 层代理                                       |
| `192.168.1.20`、`172.17.0.0/16` | 只信任指定代理，多个用逗号分隔                      |

兼容写法：`true` / `all` / `on` / `yes` 等同 `1`，`loopback` 等同 `127.0.0.1,::1`。
Nginx 需设置 `X-Forwarded-For $proxy_add_x_forwarded_for`；Caddy 会自动透传。

</details>

## 本地开发

需要 Go 1.27+ 与 Node.js 24+。所有工程命令统一收在 `scripts/tasks.mjs`，Windows（PowerShell / cmd）与 Linux / macOS 用法一致，无需安装 `make`：

```bash
# 首次：安装前端依赖
npm run setup

# 启动 Go 后端（监听 5555；数据目录默认 ./app_data；修改 Go 代码自动重编译并重启）
npm run dev

# 另开终端启动前端开发服务器（5556，代理 /api 与 /ws 到 5555）
npm run dev:web

# 或者一条命令同时启动前后端（Ctrl+C 一起退出；后端修改后自动重启）
npm run dev:all
```

- `dev` / `dev:all` 监听 `backend/` 下的 Go 源文件与 `go.mod` / `go.sum`，保存后自动编译并重启后端；编译失败会打印错误并保留旧进程，修复保存后自动重试
- 前后端可通过 `HOST`、`PORT` 覆盖监听地址和端口
- 前端开发代理默认指向 `http://127.0.0.1:5555`，后端端口不同时设置 `HAVEN_BACKEND`
- 只想本机访问时设置 `HOST=127.0.0.1`（默认 `::` 会监听所有网卡，Windows 防火墙会首次询问一次网络权限；开发模式二进制固定编译到系统临时目录 `haven-dev/haven-dev(.exe)`，允许一次后后续自动重启不再弹窗）
- 数据目录与日志级别也可用 `HAVEN_DATA_DIR`、`LOG_LEVEL` 覆盖（`dev` 默认 `./app_data` 与 `debug`）
- 在 PowerShell 里覆盖环境变量：`$env:PORT = "5555"; npm run dev`；cmd 里：`set PORT=5555 && npm run dev`
- 后端启动时会读取当前目录下可选的 `.env` 文件（已存在的进程环境变量优先），也支持 `HAVEN_ENV_FILE` 指定路径；模板见 [`.env.example`](.env.example)
- `npm run web` / `npm run dev:web` 启动前端开发服务器，`npm run build:web` 仅构建前端

## 构建与测试

```bash
npm run gen          # 重新生成 OpenAPI Go/TS 类型（生成文件需提交）
npm run gen:check    # 重新生成并校验生成文件与提交一致
npm run test         # go test ./...
npm run lint         # gofmt -l / go vet ./... / 前端 typecheck
npm run build:web    # 仅构建前端，产物在 web/dist
npm run build        # 构建前端 → 复制到 backend/internal/web/public → 静态编译 backend/bin/haven(.exe)
npm run smoke        # 冒烟测试（需先启动后端；首次启动设置 HAVEN_ADMIN_PASSWORD=admin-pass-123 或传入 ADMIN_PASSWORD）
npm run e2e          # 浏览器端到端测试（需按 e2e/README.md 启动隔离的 5557/5558/2222 测试服务）
npm run e2e:ssh      # 启动 E2E 使用的本地 fake SSH/SFTP 服务（127.0.0.1:2222）
npm run seed:demo    # 运行已构建二进制的 seed-demo（可选 -- --force）
npm run bench        # Go benchmark（-benchmem）
npm run vuln         # govulncheck ./...（未安装时跳过）
npm run clean        # 清理 backend/bin 与 web/dist
```

Linux / macOS 上也可以继续用 `make <target>`（`make dev`、`make test`、`make build` 等），Makefile 只是转发到同一份脚本，目标名与 `npm run` 一一对应（`dev:web` 对应 `make dev-web`，`dev:all` 对应 `make dev-all`，`gen:check` 对应 `make gen-check`）。

浏览器端到端测试（Playwright 驱动真实前端 + 真实后端 + 本地 fake SSH/SFTP）的完整启动步骤、环境变量与模块说明见 [`e2e/README.md`](e2e/README.md)。测试使用独立数据目录与 `5557` / `5558` / `2222` 端口，不会接触 `5555` / `5556` 开发实例和仓库 `app_data`。

手动执行底层命令的方式保持不变：

```bash
# 生成 OpenAPI Go/TS 类型（需要 backend/go.mod 中的 go tool oapi-codegen）
cd backend && go tool oapi-codegen -config ../api/oapi-codegen.yaml ../api/openapi.yaml
cd ../web && npx openapi-typescript ../api/openapi.yaml -o src/api/generated/schema.d.ts

# 前端
npm --prefix web run typecheck
npm --prefix web run build          # 产物在 web/dist；复制到 backend/internal/web/public 后会被内嵌进二进制

# 后端测试与静态构建
cd backend
go test ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/haven ./cmd/haven

# 子命令
./bin/haven serve
./bin/haven healthcheck
./bin/haven version
./bin/haven set-superadmin <username>
./bin/haven reset-2fa <username> [--yes]   # 丢失验证器时清空该用户两步验证与恢复码，并删除其全部会话
./bin/haven seed-demo [--force]
```

`seed-demo` 会在当前数据目录里生成一套覆盖主要功能的测试数据（守卫标记 `.haven/demo-seed.json`）：演示管理员/好友/陌生人、`test-data` 文件目录、笔记/书签/图床/壁纸/音乐（MV/歌单/Subsonic）/聊天与群聊/通知/SSH/分享/搜索/任务/会话/日志等。重复执行使用 `--force` 清理上次演示数据后重建。测试用户密码为 `demo-pass-1234`，带密码分享密码为 `share-pass-1234`。

容器镜像使用多阶段构建：Node 仅用于构建 `web/dist`，Go 阶段 `CGO_ENABLED=0 -trimpath -ldflags "-s -w"` 静态编译并内嵌前端，运行阶段为 `gcr.io/distroless/static-debian12`（以 root 运行，便于管理挂载目录中的全部文件），健康检查使用二进制内置 `haven healthcheck`。基础镜像可通过 `--build-arg NODE_IMAGE=... / GO_IMAGE=... / RUNTIME_IMAGE=...` 覆盖，升级 Go 版本时同步修改 `backend/go.mod` 的 `go` 指令与 `Dockerfile` 的 `GO_IMAGE`（CI 会自动校验两者一致）。

## Nginx 反向代理

SFTP 上传和文件下载需要流式转发，建议关闭 Nginx 的请求体和响应缓冲；
SSH 终端走 WebSocket（`/ws/terminal`，实时通道 `/ws`），还需要转发 `Upgrade` 头，并把空闲超时放宽：

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name haven.example.com;
    client_max_body_size 0;

    location / {
        proxy_pass http://127.0.0.1:5555;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;

        proxy_request_buffering off;
        proxy_buffering off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

- 反向代理时按需设置 `TRUST_PROXY`（见 [环境变量](#环境变量)）
- 终端 WS 每 25 秒心跳；若约 60 秒断开，请检查代理空闲超时并把 `/ws/terminal` 的 `proxy_read_timeout` 调大

## Caddy 反向代理

```caddyfile
haven.example.com {
    @compressible {
        not path /api/files* /api/music* /api/uploads* /api/ssh* /rest/stream* /rest/download*
    }
    encode @compressible zstd gzip

    reverse_proxy 127.0.0.1:5555 {
        flush_interval -1
    }
}
```

## 接口

- OpenAPI 契约（单一事实来源）：[`api/openapi.yaml`](api/openapi.yaml)
- 接口说明：[`docs/API.md`](docs/API.md)
- WebSocket 协议与事件负载：[`api/realtime.md`](api/realtime.md)

| 接口                                    | 说明                                                                                     |
| --------------------------------------- | ---------------------------------------------------------------------------------------- |
| `GET /api/public/wallpapers/random`     | 随机公开壁纸，默认直接返回图片（`type=desktop\|mobile`、`format=image\|json`）           |
| `GET /api/public/wallpapers/:id/file`   | 公开壁纸原图                                                                             |
| `GET /api/public/favicon`               | 获取网站图标，默认直接返回图片（`url`、`format=image\|json`）                            |
| `GET/POST /api/s/:token`                | 接收外部推送消息（`text`、`title?`、`silent?`）                                          |
| `GET /i/:id`                            | 公开图床直链                                                                             |
| `GET /s/:token`                         | 公开分享页                                                                               |
| `GET /rest/*`                           | Subsonic 兼容接口                                                                        |
| `WS /ws`、`WS /ws/terminal`             | 实时事件通道 / SSH 终端                                                                  |

公开 API 需要在管理后台开启并配置 Token 与功能开关，支持 `Authorization: Bearer <token>`、`X-API-Key: <token>`，以及 `?key=<token>` 查询参数（便于 `<img>` 直接引用，但会进入浏览器历史和代理日志，推荐优先使用 Header）。外部收信 Token 可在「设置 → 通知 → 外部收信」开启或轮换。

## AI 访问与 Skill（笔记 / 书签 / 待办）

Haven 提供了独立的**访问 Token** 和配套 Skill，其他 AI Agent 工具（Claude Code、Codex、Cursor、Cline 等）可以借助它查询和新增笔记、书签和待办，而不必共享浏览器登录 Cookie，也不会获得修改、删除或管理接口的权限。

### 1. 创建访问 Token

登录 Haven 后打开「**设置 → 安全 → 访问 Token**」：

- 点击「新建 Token」，填写名称并选择有效期（7 / 30 / 90 / 365 天、自定义天数或永不过期）。
- 明文 Token 格式为 `hvn_...`，**只在创建时显示一次**，请立即复制保存。
- 列表中展示每个 Token 的名称、前缀、最近使用、创建与过期时间，支持单个撤销、批量撤销和清空；点击 Token 行可打开属性弹窗查看权限范围、创建 / 最近使用 / 过期时间等完整信息。
- 每个账号默认最多创建 50 个 Token，管理员可在「系统 → 系统设置 → 会话与登录安全」中调整上限；撤销或过期后立即失效。
- Token 权限固定为「查询 + 新增笔记 / 书签 / 待办」，服务端会拒绝其它接口（403）。

### 2. 配置 Skill 到其他 Agent 工具

Skill 源码位于 [`skills/haven`](skills/haven)，核心是 [`SKILL.md`](skills/haven/SKILL.md) 和 [`scripts/haven.mjs`](skills/haven/scripts/haven.mjs)（Node 24+，无第三方依赖）。完整安装、用法和排错说明见 [`skills/haven/README.md`](skills/haven/README.md)。

安装方式（任选其一）：

```bash
# Claude Code：安装到用户级 skills 目录（Windows 路径为 %USERPROFILE%\.claude\skills\haven）
cp -r skills/haven ~/.claude/skills/haven

# 或安装到某个项目
mkdir -p <你的项目>/.claude/skills && cp -r skills/haven <你的项目>/.claude/skills/haven
```

其他 Agent 工具如果支持 `SKILL.md` 规范，直接把整个 `skills/haven` 目录放进它的 skills 目录即可；不支持 Skill 规范的工具，把 `skills/haven/SKILL.md` 作为自定义指令/规则引入，并允许它通过终端运行 `node skills/haven/scripts/haven.mjs`。

然后在运行 Agent 的环境中设置环境变量，或直接使用 `.env` 文件（推荐）：

```bash
cp skills/haven/.env.example skills/haven/.env
# 编辑 skills/haven/.env 填入 HAVEN_BASE_URL 与 HAVEN_TOKEN
```

`.env` 查找顺序：`HAVEN_ENV_FILE` 指定的文件 → `skills/haven/.env` → 当前目录 `.env` → `~/.haven.env`；已存在的进程环境变量优先。Skill 说明中已明确要求 Agent 不得读取、打印或泄露 `.env` 与 Token 内容。也可以直接设置：

```bash
HAVEN_BASE_URL=http://127.0.0.1:5555
HAVEN_TOKEN=hvn_你的访问Token
```

### 3. 使用示例

```bash
node skills/haven/scripts/haven.mjs me
node skills/haven/scripts/haven.mjs notes search "部署笔记" --limit 10
node skills/haven/scripts/haven.mjs notes folders create --name "工作"
node skills/haven/scripts/haven.mjs notes create --title "周会记录" --content "..." --tags "工作" --folder "工作"
node skills/haven/scripts/haven.mjs bookmarks search "Go 文档"
node skills/haven/scripts/haven.mjs bookmarks groups create --name "开发"
node skills/haven/scripts/haven.mjs bookmarks create --url "https://go.dev/doc/" --title "Go 文档" --folder "开发"
node skills/haven/scripts/haven.mjs todos list --scope pending
node skills/haven/scripts/haven.mjs todos create --title "交报告" --due "2026-12-31T18:00:00+08:00"
```

也可以直接用自然语言让 Agent 调用，例如：

- “帮我搜一下笔记里关于 Docker 部署的记录”
- “把 https://go.dev/doc/ 加到书签里，标题叫 Go 文档”
- “给我新建一个待办：周五前交报告”
- “看看我有哪些待办快到期了”

### 4. 接口约定

- 请求头：`Authorization: Bearer hvn_...`（也支持 `X-API-Token: hvn_...`），与浏览器 Cookie 完全独立，不需要 `Origin`。
- 允许的接口：笔记与笔记文件夹、书签与书签分组、待办的查询与新增，以及 `GET /api/users/me`。
- 其余接口（修改、删除、回收站、管理后台等）一律返回 `403`。
- Skill 规则要求 Agent 只能通过 `scripts/haven.mjs` 查询和新增数据，不得直接读取数据库文件或配置绕过接口。
- 响应错误为 `application/problem+json`，脚本会原样输出可读的错误信息；Token 无效或过期返回 `401`。
- 详细接口说明见 [`docs/API.md`](docs/API.md)。

## 浏览器扩展

源码在 [`expand`](expand) 目录（Manifest V3），接口地址与现有后端兼容；若修改公开接口请同步检查扩展保存书签流程。

安装与使用：

1. 打开 Chrome / Edge 的 `chrome://extensions`（Edge 为 `edge://extensions`），开启“开发者模式”。
2. 点击“加载已解压的扩展程序”，选择仓库中的 `expand` 目录。
3. 先在 Haven 页面登录，然后点击扩展图标保存当前页书签，或打开扩展配置 API 地址。
4. 扩展中 `{{}}` 占位符会替换为当前页面 URL 等信息，格式示例：`http://192.168.1.10:5555/addbmk#{{url}}`（按扩展界面提示填写）。

## 歌词格式

```text
[00:00.00]歌词
[00:00.00]翻译
```

同一时间戳下的第一行作为原文，其余行作为翻译显示。

## License

ISC
