# Haven Skill

让其他 AI Agent 工具查询和新增 Haven 的笔记、书签和待办。通过独立的 **访问 Token** 调用 Haven API，不与浏览器 Cookie / 登录设备共享权限。

## 目录

```text
skills/haven/
├── SKILL.md              # Agent 读取的技能说明（frontmatter + 用法与规则）
├── README.md             # 本文件：安装与排错
└── scripts/
    └── haven.mjs         # 命令行封装（Node 24+，无第三方依赖）
```

## 前置条件

1. Haven 已启动（默认 `http://127.0.0.1:5555`），并且运行 Agent 的机器能访问该地址。
2. 运行环境有 Node.js 24+，且能执行 `node`。
3. 在 Haven「**设置 → 安全 → 访问 Token**」创建一个 Token：
   - 填写名称（如「AI 笔记助手」）
   - 选择有效期（7 / 30 / 90 / 365 天、自定义天数或永不过期）
   - 创建后立即复制 `hvn_...` 明文（只显示一次）
   - 每个账号默认最多 50 个 Token（管理员可在后台动态调整），可随时在列表中撤销或批量撤销/清空

Token 只允许调用「查询 + 新增」白名单接口，修改、删除、回收站、文件、管理后台等接口都会返回 `403`。`SKILL.md` 中也要求 Agent 只能通过本目录的脚本操作数据，不得直接读取 SQLite 数据库文件或配置文件绕过接口。

## 环境变量与 `.env`

| 变量 | 说明 | 示例 |
| --- | --- | --- |
| `HAVEN_BASE_URL` | Haven 访问地址，不带结尾斜杠 | `http://127.0.0.1:5555` |
| `HAVEN_TOKEN` | 访问 Token | `hvn_xxxxxxxx...` |
| `HAVEN_ENV_FILE` | 可选，显式指定环境变量文件路径 | `~/.haven.env` |

最方便的方式是使用 `.env` 文件，脚本会自动读取（进程环境变量优先于文件）：

```bash
cp skills/haven/.env.example skills/haven/.env
```

然后编辑 `skills/haven/.env`：

```dotenv
HAVEN_BASE_URL=http://127.0.0.1:5555
HAVEN_TOKEN=hvn_你的访问Token
```

查找顺序：

1. `HAVEN_ENV_FILE` 指定的文件
2. `skills/haven/.env`（推荐）
3. 当前工作目录下的 `.env`
4. `~/.haven.env`

仓库的 `.gitignore` 已忽略 `.env`，不要把真实 Token 提交到仓库。`SKILL.md` 中也已要求 Agent 不得读取、打印或泄露 `.env` 与 Token 内容。

## 安装到常见 Agent 工具

### Claude Code

把整个 `skills/haven` 目录复制到 Claude Code 的 skills 目录（二选一）：

```bash
# 用户级（Windows 对应 %USERPROFILE%\.claude\skills\haven）
mkdir -p ~/.claude/skills
cp -r skills/haven ~/.claude/skills/haven

# 或项目级（在目标项目根目录下）
mkdir -p .claude/skills
cp -r <haven仓库>/skills/haven .claude/skills/haven
```

Claude Code 会读取 `SKILL.md` 的 `name` / `description` 自动决定何时调用。

### Codex / Cursor / Cline / Windsurf 等

- 如果工具支持 `SKILL.md`（Agent Skills 规范）：直接把 `skills/haven` 放进该工具配置的 skills 目录。
- 如果工具只支持自定义指令 / 规则：把 `SKILL.md` 的正文加入项目的规则文件（如 `.cursor/rules/haven.mdc` 或全局自定义指令），并确保 Agent 有终端权限运行 `node`。
- 也可以直接把 `SKILL.md` 提供给 Agent 作为系统提示，并告诉它脚本路径。

### 通用/自研 Agent

只需要在提示词里告诉 Agent：

1. 读取 `SKILL.md` 了解可用命令与规则；
2. 通过 `node skills/haven/scripts/haven.mjs <命令>` 调用；
3. 确保进程环境变量中存在 `HAVEN_BASE_URL` 和 `HAVEN_TOKEN`。

## 命令参考

```bash
node skills/haven/scripts/haven.mjs me
node skills/haven/scripts/haven.mjs notes search "关键词" [--limit 20]
node skills/haven/scripts/haven.mjs notes get <笔记ID>
node skills/haven/scripts/haven.mjs notes folders
node skills/haven/scripts/haven.mjs notes folders create --name "工作"
node skills/haven/scripts/haven.mjs notes create --title "标题" [--content "Markdown"] [--tags "a,b"] [--folder "笔记文件夹名或ID"]

node skills/haven/scripts/haven.mjs bookmarks search "关键词" [--limit 20]
node skills/haven/scripts/haven.mjs bookmarks groups
node skills/haven/scripts/haven.mjs bookmarks groups create --name "开发" [--parent <父分组ID>]
node skills/haven/scripts/haven.mjs bookmarks list [--group <分组ID>] [--page 1] [--limit 50]
node skills/haven/scripts/haven.mjs bookmarks create --url "https://..." [--title "标题"] [--description "说明"] [--tags "a,b"] [--folder "书签分组名或ID"]

node skills/haven/scripts/haven.mjs todos list [--scope pending|done] [--limit 20]
node skills/haven/scripts/haven.mjs todos summary
node skills/haven/scripts/haven.mjs todos create --title "标题" [--note "备注"] [--due "2026-12-31T18:00:00+08:00"]
```

- 所有命令输出格式化 JSON。
- 创建笔记 / 书签时，`--folder`（别名 `--notebook` / `--group`）可传文件夹名或 ID；传名称时脚本会自动查找对应 ID，找不到会列出当前可用文件夹。不传则放入「未分类」。
- 待办 `--due` 支持 ISO 时间字符串或 Unix 毫秒时间戳；不传表示普通待办（无提醒时间）。
- 搜索/列表的 `--limit` 最大为 200。

## 服务端接口对照

| 命令 | 接口 |
| --- | --- |
| `me` | `GET /api/users/me` |
| `notes search` | `GET /api/notes?q=&limit=` |
| `notes get` | `GET /api/notes/:id` |
| `notes folders` | `GET /api/notebooks` |
| `notes create` | `POST /api/notes` |
| `bookmarks search` | `GET /api/bookmarks/search?q=&limit=` |
| `bookmarks groups` | `GET /api/bookmarks/tree` |
| `bookmarks groups create` | `POST /api/bookmark-groups` |
| `bookmarks list` | `GET /api/bookmarks/list` |
| `bookmarks create` | `POST /api/bookmarks` |
| `todos list` | `GET /api/reminders?scope=&limit=` |
| `todos summary` | `GET /api/reminders/summary` |
| `todos create` | `POST /api/reminders` |

认证使用 `Authorization: Bearer <token>`，不需要 Cookie，也不需要 `Origin` 头。

## 排错

| 现象 | 处理 |
| --- | --- |
| 提示缺少 `HAVEN_TOKEN` | 确认 `skills/haven/.env` 已从 `.env.example` 复制并填写 Token，或检查 `HAVEN_ENV_FILE` 路径 |
| `401 AUTH_REQUIRED` / Token 无效或已过期 | 在「设置 → 安全 → 访问 Token」确认 Token 未过期、未撤销，或重新创建一个 |
| `403 FORBIDDEN` | 该接口不在 Token 白名单内；Token 只支持笔记 / 书签 / 待办的查询与新增 |
| `409 TOKEN_LIMIT` | 当前账号 Token 数量达到管理员配置的上限（默认 50 个），先在设置页撤销不用的 Token |
| 无法连接 Haven | 确认 `HAVEN_BASE_URL` 正确、Haven 已启动、Agent 所在机器能访问该地址 |
| 中文/特殊字符参数出错 | 用引号包住参数，例如 `notes search "部署 笔记"` |
