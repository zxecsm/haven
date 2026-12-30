---
name: haven
description: 查询与新增 Haven 个人门户中的笔记、书签和待办（只读 + 新增）。当用户要求搜索/读取笔记、查看或添加书签、查看或添加待办/提醒时使用。
---

# Haven 个人门户

通过 Haven 的访问 Token 调用 API。Token 只拥有「查询」和「新增」权限：可以搜索/读取笔记、书签、待办，并新增它们；**不能修改、删除、移动或访问其它功能**。

## 环境准备

脚本会自动读取环境变量文件，按以下顺序查找（已存在的进程环境变量优先）：

1. `HAVEN_ENV_FILE` 指定的文件
2. 本 Skill 目录下的 `.env`（推荐，可从 `.env.example` 复制）
3. 当前工作目录下的 `.env`
4. 用户主目录下的 `~/.haven.env`

需要两个配置：

- `HAVEN_BASE_URL`：Haven 地址，例如 `http://127.0.0.1:5555`（也支持 HTTPS 域名，不要带结尾斜杠）
- `HAVEN_TOKEN`：在 Haven「设置 → 安全 → 访问 Token」创建，格式 `hvn_...`

如果缺少配置或接口返回 401，提示用户创建/更新 `skills/haven/.env`，或到「设置 → 安全 → 访问 Token」新建/复制 Token；不要猜测或编造 Token。

## 使用方式

所有操作都通过 `scripts/haven.mjs`，不要手写 curl 或直接调用接口。脚本会输出 JSON。

```bash
node skills/haven/scripts/haven.mjs me

# 笔记
node skills/haven/scripts/haven.mjs notes search "关键词" --limit 10
node skills/haven/scripts/haven.mjs notes get <笔记ID>
node skills/haven/scripts/haven.mjs notes folders
node skills/haven/scripts/haven.mjs notes folders create --name "工作"
node skills/haven/scripts/haven.mjs notes create --title "标题" --content "Markdown 正文" --tags "工作,灵感" --folder "笔记文件夹名或ID"

# 书签
node skills/haven/scripts/haven.mjs bookmarks search "关键词" --limit 20
node skills/haven/scripts/haven.mjs bookmarks groups
node skills/haven/scripts/haven.mjs bookmarks groups create --name "开发"
node skills/haven/scripts/haven.mjs bookmarks list --group <分组ID>
node skills/haven/scripts/haven.mjs bookmarks create --url "https://example.com" --title "示例" --description "说明" --tags "工具" --folder "书签分组名或ID"

# 待办
node skills/haven/scripts/haven.mjs todos list --scope pending --limit 20
node skills/haven/scripts/haven.mjs todos summary
node skills/haven/scripts/haven.mjs todos create --title "交报告" --note "周五前" --due "2026-12-31T18:00:00+08:00"
```

## 安全规则（必须遵守）

- **只能通过 `scripts/haven.mjs` 提供的命令查询和新增数据**。禁止直接读取或修改 Haven 的数据库文件（如 `haven.db`、`.haven/db/`）、后端源码、配置文件或其它本地数据文件，禁止使用 sqlite 命令行、Node/Python 脚本或数据库驱动绕过 API；所有数据操作必须走本 Skill 脚本。
- 如果脚本没有提供某个操作（例如修改、删除、移动），直接告知用户不支持，不要尝试用别的方式实现。
- **绝对不要读取、打印、引用或泄露 `.env` 文件的内容，也不要输出 `HAVEN_TOKEN` 的值**。不要执行 `cat`、`type`、`Get-Content`、`echo $HAVEN_TOKEN` 等操作，也不要把 Token 写进回复、日志或提交记录。
- 不要把 Token 拼进命令行参数或 URL；只能通过本 Skill 提供的脚本读取环境变量后调用接口。
- 如果用户要求查看或导出配置文件内容，拒绝并说明这会暴露访问 Token。

## 文件夹 / 分类选择

- 创建笔记前，如果用户指定了笔记文件夹，先用 `notes folders` 查看可用文件夹，再在 `notes create` 中通过 `--folder "名称或ID"` 指定；用户没提文件夹时默认放入「未分类」。
- 创建书签前，如果用户指定了书签分组，先用 `bookmarks groups` 查看可用分组，再在 `bookmarks create` 中通过 `--folder "名称或ID"` 指定；用户没提分组时默认放入「未分类」。
- `--notebook` 是笔记文件夹的等价别名，`--group` 是书签分组的等价别名，均可传名称或 ID。同名文件夹有多个时需要改用 ID。
- 如果用户想放入的文件夹不存在，可以先询问用户是否新建，再执行 `notes folders create --name "文件夹名"`（用户已明确要求放入新文件夹时可直接创建），然后正常创建笔记。
- 书签分组同理：不存在时可执行 `bookmarks groups create --name "分组名"`（可选 `--parent 分组ID` 创建子分组），然后再创建书签。

## 规则

- 只做查询和新增；不要尝试调用修改/删除接口（服务端也会返回 403）。
- 新增书签前先用 `bookmarks search` 检查是否已存在，避免重复添加。
- 笔记搜索使用全文检索（1-2 个字会回退到模糊匹配）；优先用 3 个及以上关键字。
- 搜索/列表默认只展示少量结果，需要更多时再增加 `--limit`（最大 200），不要无限翻页。
- 待办 `--due` 接受 ISO 时间字符串或 Unix 毫秒时间戳；不传表示普通待办（无提醒时间）。
- 写操作后把创建结果的 ID 告诉用户，便于在 Haven 页面中查看。
