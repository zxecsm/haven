<p align="center">
  <img src="./web/src/assets/images/logo-haven.png" width="220" alt="Haven">
</p>

<h1 align="center">Haven</h1>

<p align="center">
  一个集书签管理、创作笔记、任务提醒、终端管理、文件存储下载、音乐播放、<br>
  图片管理、图床、在线聊天和资源分享于一体的多功能个人门户网站。
</p>

<p align="center">
  <a href="docs/API.md">接口文档</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#环境变量">环境变量</a> ·
  <a href="#本地开发">本地开发</a> ·
  <a href="#构建与测试">构建与测试</a> ·
  <a href="#浏览器扩展">浏览器扩展</a> ·
  <a href="#歌词格式">歌词格式</a>
</p>

## 功能

- **书签**：分组管理、站点图标与信息抓取、导入导出、分享
- **笔记**：Markdown 编辑、历史记录、笔记分类、回收站、分享
- **待办 / 倒计时**：任务提醒与消息推送
- **文件**：上传下载、在线预览、回收站、文件分享、后台任务
- **图片 / 图床**：图片管理、缩略图、公开直链、回收站
- **音乐**：歌曲、MV、歌单、歌词、收藏、公开音乐搜索、歌单分享、回收站
- **Subsonic**：把音乐库以 Subsonic 1.16.1 接口开放给 Symfonium、Ultrasonic、Feishin 等客户端
- **终端**：SSH 主机管理、在线终端、SFTP 传输、快捷命令
- **聊天 / 通知**：站内聊天、外部推送、剪贴板同步
- **壁纸**：桌面 / 移动端壁纸、随机公开壁纸、回收站
- **其他**：全局搜索、用户管理、日志查看、任务中心、PWA 支持

## 快速开始

Docker Compose：

```yaml
services:
  haven:
    build: .
    container_name: haven
    restart: unless-stopped
    # network_mode: host
    environment:
      - TZ=Asia/Shanghai
      - HOST=0.0.0.0
      - PORT=5555
      # HTTP 部署时必须为 false，否则浏览器可能不会保存 Cookie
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

启动：

```bash
docker compose up -d --build
```

也可以直接使用已构建的镜像：

```yaml
services:
  haven:
    image: ghcr.io/zxecsm/haven:latest
    container_name: haven
    restart: unless-stopped
    # network_mode: host
    environment:
      - TZ=Asia/Shanghai
      - HOST=0.0.0.0
      - PORT=5555
      # - COOKIE_SECURE=false
      # - TRUST_PROXY=1
      - HAVEN_ALLOW_RESTART=1
    ports:
      - '5555:5555'
    volumes:
      - /:/data
```

启动后浏览器访问 `http://localhost:5555`。首次启动会打印初始管理员用户名和密码。

> `/data` 同时存放数据库、配置、上传文件和文件管理数据。超级管理员的文件管理根目录就是 `/data`，
> 普通用户的数据位于 `/data/.h_config/userFiles/<userId>`。
> 如果需要直接管理宿主机目录，可以把宿主机目录挂载到 `/data`，但请同时注意数据库和配置也在这个目录里。

## 环境变量

| 变量                   | 默认值                     | 说明                                                                               |
| ---------------------- | -------------------------- | ---------------------------------------------------------------------------------- |
| `TZ`                   | 系统时区                   | 时区，例如 `Asia/Shanghai`                                                         |
| `HOST`                 | `::`                       | 监听地址。`::` 同时监听 IPv4 / IPv6；`0.0.0.0` 仅 IPv4；`127.0.0.1` / `::1` 仅本机 |
| `PORT`                 | `5555`                     | 服务端口，修改后 Docker `ports`、Nginx / Caddy 反代、前端开发代理需同步修改        |
| `UV_THREADPOOL_SIZE`   | `4`                        | libuv 线程池大小，文件、图片处理并发高时可调大                                     |
| `COOKIE_SECURE`        | `auto`                     | `auto` 按请求协议判断；HTTPS 可设为 `true`，HTTP 显式设为 `false`                  |
| `TRUST_PROXY`          | `off`                      | 反向代理下解析真实客户端 IP，详见下方说明                                          |
| `HAVEN_DATA_DIR`       | `app_data`                 | 数据目录（数据库、配置、上传文件）                                                 |
| `HAVEN_PUBLIC_DIR`     | `public`                   | 前端构建产物目录                                                                   |
| `HAVEN_ALLOW_RESTART`  | Docker 内自动开启          | 允许管理员在页面触发服务重启，通常配合 Docker / systemd / PM2                      |
| `HAVEN_ADMIN_PASSWORD` | 随机生成                   | 首次启动创建管理员时使用的密码，不填则随机生成并打印到控制台                       |
| `LOG_LEVEL`            | 生产 `info` / 开发 `debug` | 日志级别：`trace` / `debug` / `info` / `warn` / `error`                            |
| `NODE_ENV`             | `development`              | `development` 或 `production`                                                      |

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

需要 Node.js 24+。

### 安装依赖

在仓库根目录执行一次，会同时安装根目录、`server`、`web` 的依赖：

```bash
npm run setup
```

### 启动

```bash
npm run server   # 后端，默认监听 0.0.0.0:5555，启动时打印所有可访问地址
npm run web      # 前端开发模式，默认 http://localhost:5556
```

- 前后端都监听所有网卡，手机和同一局域网的设备可直接访问
- 后端可通过 `HOST`、`PORT` 覆盖监听地址和端口
- 前端开发代理默认指向 `http://127.0.0.1:5555`，后端端口不同时设置 `HAVEN_BACKEND`
- 只想本机访问时设置 `HOST=127.0.0.1`

可复制 `server/.env.example` 为 `server/.env` 后按需修改。

## 构建与测试

```bash
npm run build          # 构建前端，产物在 web/dist
npm run build:server   # 构建后端，产物在 server/dist
npm run typecheck      # 前后端类型检查
npm run test           # 后端测试
npm run seed:demo      # 生成覆盖全功能的测试数据（默认只执行一次）
npm run format         # Prettier 格式化
```

`seed:demo` 会在当前数据目录里生成一套体积较大的全功能测试数据：`demo_friend_*` / `demo_stranger_*` 用户、`virtual-list-demo` 文件目录，以及笔记（分类/子笔记/历史版本/草稿）、书签、图床、壁纸、音乐（MV/歌单/Subsonic）、单聊与群聊（附件/草稿/撤回）、好友申请、待办、通知、SSH 配置与快捷命令、分享（全部类型/密码/过期）、搜索记录、任务、剪贴板、会话和日志等。重复执行使用 `npm run seed:demo -- --force`，会先清理上一次生成的演示数据再重新生成。演示用户密码为 `demo-pass-1234`，带密码分享的密码为 `share-pass-1234`。

生产环境推荐直接使用 Docker 镜像，Docker 会同时构建前端和后端。

## Nginx 反向代理

SFTP 上传和文件下载需要流式转发，建议关闭 Nginx 的请求体和响应缓冲；
SSH 终端走 WebSocket，还需要转发 `Upgrade` 头，并把空闲超时放宽：

```nginx
# 放在 http 块内，WebSocket 升级时保持 Connection: upgrade
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name haven.example.com;
    client_max_body_size 0;        # 不限制上传大小，按需改成 10g 等

    location / {
        proxy_pass http://127.0.0.1:5555;                            # 后端地址，随 PORT 修改
        proxy_http_version 1.1;                                       # 流式转发的前提，必须 1.1
        proxy_set_header Host $host;                                  # 透传域名
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;  # 真实客户端 IP
        proxy_set_header Upgrade $http_upgrade;                       # WebSocket 升级
        proxy_set_header Connection $connection_upgrade;              # WebSocket 升级

        proxy_request_buffering off;   # 关键：请求体不缓冲，边收边转发
        proxy_buffering off;           # 响应不缓冲，下载立即开始
        proxy_read_timeout 3600s;      # 读超时，大文件/慢网络需放宽
        proxy_send_timeout 3600s;      # 写超时，上传大文件需放宽
    }
}
```

- `proxy_request_buffering off` 必须配合 `proxy_http_version 1.1`
- 反向代理时按需设置 `TRUST_PROXY`（见 [环境变量](#环境变量)）
- Haven 会每 25 秒给终端发一次心跳；如果仍出现空闲约 60 秒断开，优先检查
  Nginx / Cloudflare Tunnel / 负载均衡的空闲超时是否小于 60 秒，并把 `/ws/terminal`
  的 `proxy_read_timeout` 调大

## Caddy 反向代理

Caddy 会自动申请和续期 HTTPS 证书，并默认透传 `X-Forwarded-For`：

```caddyfile
haven.example.com {
    # 不需要压缩时删掉 @compressible 和 encode 两段
    @compressible {
        not path /api/files* /api/music* /api/uploads* /api/ssh* /rest/stream* /rest/download*
    }
    encode @compressible zstd gzip

    reverse_proxy 127.0.0.1:5555 {
        # 不缓冲响应，下载/流式接口立即开始
        flush_interval -1
    }
}
```

- Caddy 默认不缓冲请求体，大文件上传可以直接流式转发
- 如需限制上传大小，可在 `reverse_proxy` 前加 `request_body { max_size 10GB }`
- 反向代理时按需设置 `TRUST_PROXY=1`（见 [环境变量](#环境变量)））

## 接口

完整接口文档见 **[docs/API.md](docs/API.md)**。

| 接口                                    | 说明                                                                                     |
| --------------------------------------- | ---------------------------------------------------------------------------------------- |
| `GET /api/public/wallpapers/random`     | 随机公开壁纸，默认直接返回图片（`type=desktop\|mobile`、`format=image\|json\|redirect`） |
| `GET /api/public/wallpapers/:id/file`   | 公开壁纸原图                                                                             |
| `GET /api/public/favicon`               | 获取网站图标，默认直接返回图片（`url`、`format=image\|json`）                            |
| `GET /api/s/:token`                     | 接收外部推送消息（`text`、`title?`、`silent?`）                                          |
| `POST /api/s/:token`                    | 接收外部推送消息，body：`{"text": "消息内容"}`                                           |
| `GET /addbmk#<encodeURIComponent(url)>` | 快速添加书签页面                                                                         |

公开 API 需要在管理后台开启，并配置 Token 与功能开关。支持三种传入方式：

```http
Authorization: Bearer <token>
X-API-Key: <token>
GET /api/public/...?key=<token>
```

外部推送 token 可在「设置 → 通知 → 外部收信」中开启或轮换。

> 以上地址默认端口为 `5555`，修改 `PORT` 后请替换。

## 浏览器扩展

把当前页面一键保存为 Haven 书签。

源码在 [`expand`](expand) 目录（Manifest V3）。

1. 打开扩展管理页：`chrome://extensions` 或 `edge://extensions`
2. 打开「开发者模式」
3. 点击「加载已解压的扩展程序」，选择仓库中的 `expand` 目录
4. 点击工具栏中的 **Save to Haven** 图标，填写 API 地址：

   ```text
   http://192.168.1.10:5555/addbmk#{{}}
   ```

   `{{}}` 会被替换为当前页面的 URL；地址和端口请按实际部署修改

5. 打开任意网页，点击扩展图标 →「保存当前页面」（需先在浏览器登录 Haven）

> 扩展需要先在浏览器登录 Haven；Haven 不在本机时不要使用 `localhost`。
> 地址中的端口需与 `PORT` 保持一致。

## 歌词格式

```text
[00:00.00]歌词
[00:00.00]翻译
```

同一时间戳下的第一行作为原文，其余行作为翻译显示。

## License

ISC
