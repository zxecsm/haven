# Haven 浏览器端到端测试（E2E）

本目录包含 Haven 的 Playwright 端到端测试：浏览器驱动**真实前端**（Vite 开发服务器）访问**真实 Go 后端**，使用独立数据目录和演示数据（`seed-demo`），不会接触日常开发实例（`5555` / `5556`）和仓库里的 `app_data`。

- 依赖：`playwright-core`（仓库根目录 devDependency，不自带浏览器，默认驱动系统 Microsoft Edge）
- 运行环境：Node.js 24+、Go 1.27+、Microsoft Edge（或通过环境变量指定本机 Chrome）
- 测试入口：`npm run e2e` → `e2e/run.mjs`，按模块文件 `01`–`14` 顺序执行
- 输出目录：默认 `<系统临时目录>/haven-e2e/`，每次运行生成 `reports/<时间戳>/report.md`、`results.json` 和各模块截图

## 快速开始

### 1. 安装依赖与构建后端

```bash
# 仓库根目录
npm install
npm run setup

# 构建后端二进制（只需要 Go 编译，不需要先构建前端静态产物）
cd backend
go build -o bin/haven ./cmd/haven    # Windows 下产物为 backend/bin/haven.exe
cd ..
```

### 2. 准备并启动隔离后端（端口 5557）

先启动一次后端，让它在隔离数据目录里初始化数据库和初始管理员（用户名 `admin`），然后执行 `seed-demo` 生成演示数据。

PowerShell：

```powershell
$env:HAVEN_DATA_DIR = "$env:TEMP\haven-e2e\data"
$env:HOST = "127.0.0.1"
$env:PORT = "5557"
$env:HAVEN_ADMIN_PASSWORD = "admin-pass-123"
.\backend\bin\haven.exe serve
```

另开一个终端生成演示数据（后端保持运行即可）：

```powershell
$env:HAVEN_DATA_DIR = "$env:TEMP\haven-e2e\data"
.\backend\bin\haven.exe seed-demo --force
```

Linux / macOS：

```bash
export E2E_ROOT="${TMPDIR:-/tmp}/haven-e2e"
export HAVEN_DATA_DIR="$E2E_ROOT/data"
HAVEN_DATA_DIR="$HAVEN_DATA_DIR" HOST=127.0.0.1 PORT=5557 HAVEN_ADMIN_PASSWORD=admin-pass-123 ./backend/bin/haven serve
# 另一个终端：
HAVEN_DATA_DIR="$E2E_ROOT/data" ./backend/bin/haven seed-demo --force
```

> 演示数据账号密码：`demo_friend_001`、`demo_stranger_001`、`demo_admin_001` 等均为 `demo-pass-1234`；管理员为 `admin` / `admin-pass-123`（由 `HAVEN_ADMIN_PASSWORD` 决定，需与 `e2e/lib.mjs` 中的 `ADMIN` 一致）。

### 3. 启动本地 fake SSH/SFTP 服务（端口 2222）

```bash
npm run e2e:ssh
```

该命令会把 `e2e/sshserver` 编译到 `<E2E_ROOT>/bin/sshserver(.exe)` 并监听 `127.0.0.1:2222`：

- 用户名 / 密码：`test` / `testpass`
- SFTP 根目录映射到 `<E2E_ROOT>/sftp-root`，并预置 `hello.txt`、`docs/readme.md`
- 内置假 shell：支持 `echo`、`whoami`、`hostname`、`uname`、`pwd`、`cd`、`ls`、`cat` 等，用于终端与快捷命令测试
- 可用 `npm run e2e:ssh -- -addr 127.0.0.1:2222` 传额外参数（默认端口与测试一致时无需传）

如果不想用脚本，也可以直接（把 `<E2E_ROOT>` 换成本机实际路径，默认 Linux/macOS 为 `/tmp/haven-e2e`，Windows 为 `%TEMP%\haven-e2e`）：

```bash
cd e2e/sshserver
go run . -addr 127.0.0.1:2222 -root "<E2E_ROOT>/sftp-root"
```

### 4. 启动前端 Vite 开发服务器（端口 5558）

```powershell
# PowerShell
$env:HAVEN_BACKEND = "http://127.0.0.1:5557"
npm --prefix web run dev -- --port 5558 --strictPort --host 127.0.0.1 --bypass-lock
```

```bash
# Linux / macOS
HAVEN_BACKEND=http://127.0.0.1:5557 npm --prefix web run dev -- --port 5558 --strictPort --host 127.0.0.1 --bypass-lock
```

Vite 默认会把 `/api`、`/i/`、`/ws` 代理到 `HAVEN_BACKEND` 指向的后端。

### 5. 运行测试

```bash
npm run e2e              # 全量模块（42 个用例）
npm run e2e -- 11        # 只运行文件名包含 11 的模块
npm run e2e -- 12 13 14  # 运行多个指定模块
```

测试失败时退出码为 1，报告仍会正常生成；全部通过时退出码为 0。全量运行约需 5–8 分钟。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `HAVEN_E2E_BASE` | `http://127.0.0.1:5558` | 前端地址（浏览器访问、API 登录走这个地址） |
| `HAVEN_E2E_API` | `http://127.0.0.1:5557` | 后端直连地址（测试夹具的 API 客户端、公开资源断言使用） |
| `HAVEN_E2E_ROOT` | `<系统临时目录>/haven-e2e` | 运行数据根目录：`fixtures/`、`sftp-root/`、`reports/` 都在其下 |
| `HAVEN_E2E_CHANNEL` | `msedge` | `playwright-core` 启动的浏览器 channel，可设为 `chrome` 等本机已安装浏览器 |
| `HAVEN_E2E_HEADED` | 未设置 | 设为 `1` 时以有头模式运行，便于观察 |
| `HAVEN_E2E_DEBUG` | 未设置 | 设为 `1` 时每个失败/有日志的用例会打印浏览器 issue 摘要 |

`e2e/lib.mjs` 中 `E2E_ROOT`、`FIXTURES`、`BASE`、`API_BASE` 都从上述环境变量派生；测试生成的临时图片/音频均在 `FIXTURES` 下，报告在 `E2E_ROOT/reports/<时间戳>/`。

## 报告与失败排查

每次运行会创建：

```text
<HAVEN_E2E_ROOT>/reports/<时间戳>/
  report.md           # 汇总：模块通过数、每个用例 PASS/FAIL、错误与截图
  results.json        # 完整结果：error/stack/unexpected issues/截图路径
  <module>/           # 各模块的通过截图、失败截图（FAIL-*.png）
```

- 每个用例使用独立浏览器上下文；用例失败时自动保存 `FAIL-<用例名>-<序号>.png`
- 收集 `pageerror`、`console.error`、`requestfailed`、HTTP 5xx 等浏览器异常；已知的预期 4xx（如登录失败、未登录 `/api/users/me`、书签图标抓取失败）会在 `unexpectedIssues` 中忽略
- 测试数据均带 `E2E` 前缀并在 `finally` 中清理；设置/管理控制台测试会恢复被修改的配置
- 注意：`12-settings` 会生成/轮换一次测试实例的公开接口 API Key（配置恢复后 `hasToken` 保留为 `true`），仅影响隔离数据目录

## 模块列表

| 模块 | 覆盖内容 |
| --- | --- |
| `01-auth-desktop` | 登录/登出、登录页拦截、启动器、快捷键打开应用、窗口拖动/最大化/双击标题栏/置顶/最小化/刷新 |
| `02-notes` | 笔记树、编辑/分屏/预览、新建笔记与文件夹、回收站恢复 |
| `03-reminders` | 待办筛选、快速添加、置顶、完成/恢复 |
| `04-bookmarks` | 书签分组与卡片、搜索、回收站、新建/编辑/导出/恢复/彻底删除 |
| `05-files` | 文件管理器新建、上传、在线编辑、重命名、回收站与目录清理 |
| `06-images` | 图床网格、原图预览、上传结果、删除/恢复/批量删除/彻底删除 |
| `07-wallpapers` | 壁纸分类/范围、收藏、历史上传、应用、删除与回收站 |
| `08-music` | 音乐列表视图、播放/历史、收藏、上传编辑、歌单、回收站 |
| `09-shares` | 分享列表/筛选/复制、创建/编辑/取消、公开分享页与密码解锁 |
| `10-search` | 搜索记录、关键词匹配、分栏、网址识别、搜索引擎管理与图标上传 |
| `11-chat` | 会话/消息、搜索、好友申请、发起群聊与修改群昵称弹窗、群管理、附件、转发、实时同步 |
| `12-settings` | 资料/头像、桌面固定、通知转发与收信、临时用户安全（密码/2FA/设备/Subsonic/注销）、管理控制台各标签页、系统设置、公开接口管理、转发失败结果 |
| `13-ssh` | 主机与分组 CRUD、测试连接、错误凭据、终端日志/历史/快捷键、快捷命令、SFTP 浏览/上传/新建/编辑/重命名/复制/下载/搜索/删除 |
| `14-public` | `/ui` 组件预览、`/addbmk` 快速添加书签与错误态、404 页面、`/i/:id` 图床公开直链、`/api/public` 壁纸与 API Key 鉴权 |

## 约定与限制

- 测试端口固定为后端 `5557`、前端 `5558`、fake SSH `2222`；请避免与日常开发实例 `5555` / `5556` 混用
- 测试假定隔离后端已执行 `seed-demo`，并存在 `admin`（密码 `admin-pass-123`）与演示用户；若演示数据结构变化，请使用全新数据目录或 `seed-demo --force` 重建
- 修改前端代码后 Vite 会自动热更新；修改后端 Go 代码后需要重新编译并重启隔离后端
- 依赖仅增加 `playwright-core`（根 `package.json` devDependencies），不需要执行 `playwright install` 下载浏览器
- 如需清空测试数据，停止服务后删除 `<HAVEN_E2E_ROOT>` 目录即可；仓库中的 `e2e/` 只提交测试源码、fake SSH 源码与文档，不提交运行产物
