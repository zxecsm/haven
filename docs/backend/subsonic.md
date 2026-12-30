# Subsonic 兼容 API · 后端逻辑

对应源码：`backend/internal/httpapi/subsonic.go`、`subsonic_auth.go`、`subsonic_service.go`、`subsonic_xml.go`、`music_subsonic.go`。

接口细节（参数/响应结构）属 Subsonic 协议，字段见 `docs/API.md`。这里记录认证、各方法的实际行为与与音乐库的映射。

---

## 一、入口与通用约定

- 路由挂在 `/rest/:method`（兼容 `:method.view` 后缀），支持任意 HTTP 方法；`OPTIONS` 直接 204。
- 方法名统一转小写并去掉 `.view`。参数合并 query 与 body（键小写，重复参数取最后一个）。
- 输出格式：`f=json` 返回 JSON，否则（含缺省）返回 XML。
- 除二进制端点外，业务错误也以 HTTP 200 返回 Subsonic envelope，`status="failed"` 并带错误码：
  - 0 通用、10 缺少参数、40 认证失败/被锁、43 参数冲突、50 未授权、70 未找到；
  - 内部 `apperr` 映射：404→70，403→50，其他文案写入 message。
- 响应带 CORS、`Cross-Origin-Resource-Policy: cross-origin`、`X-Robots-Tag: noindex`、`Referrer-Policy: no-referrer`。
- 权限模型：登录用户只能看到自己的与公开（`public`）的曲目/歌单；不允许转码、扫描、评分、scrobble 等写操作（空实现）。

---

## 二、认证

### 账号准备（普通会话接口）

`/api/music/subsonic`（要求登录）：

- `GET`：返回是否启用、是否已有密码、用户名、服务路径（不返回密码）。
- `POST`：生成随机密码（18 字节随机值的 36 位 hex），加密存库并启用；明文只在此次响应返回。
- `PATCH`：启停账号；未生成过密码时，启用与禁用均返回 404（先设置密码）。
- `DELETE`：删除 Subsonic 账号。

### 请求认证

1. 参数 `u` 用户名必填。
2. 密码两种方式二选一：
   - `p`：明文密码，或 `enc:` + 十六进制密文；
   - `t` + `s`：`t = md5(真实密码 + salt)` 的小写十六进制。
   - 两者同时提供 → 错误码 43；都缺 → 错误码 10；`salt` 为空或超过 128 字符失败；比较使用常量时间。
3. 用户须为活跃状态，且存在已启用的 Subsonic 账号。
4. 防爆破：进程内按 10 分钟窗口统计失败次数（成功登录清空对应计数，重启后清零），同时按两个维度锁定并返回错误码 40：
   - 单 IP + 小写用户名：20 次；
   - 账号维度（跨 IP 累计）：60 次，用于拦截分布式 IP 撞库。
5. **匿名特例**：`getcoverart` 在未提供 `p`/`t` 时允许匿名，但只能取公开且未删除曲目的封面；其他方法必须认证。
6. **限流与并发控制**（独立于全局 `/api` 限流，配置项在 `rateLimits`）：
   - `/rest` 所有请求按客户端 IP 兜底限流：`subsonicPerIpPerMinute`（默认 600 次/分钟）；
   - 匿名 `getcoverart` 额外按 IP 限流：`subsonicAnonymousCoverPerMinute`（默认 120 次/分钟），超限返回真实 HTTP 429 + `Retry-After`；
   - 认证请求（含带认证参数的二进制端点）按用户限流：`subsonicAuthenticatedPerMinute`（默认 600 次/分钟），超限返回 HTTP 429；
   - `stream` / `download` 限制同时传输的连接数：全局 `subsonicStreamConcurrency`（默认 32）、单用户 `subsonicStreamPerUserConcurrency`（默认 6）、单 IP `subsonicStreamPerIPConcurrency`（默认 6）；超限返回 HTTP 429；连接结束（含中断）后释放名额。
   - 限流器与失败计数均在进程内，无需共享存储；单实例重启后计数清零。

---

## 三、查询端点

### 基础信息

- `ping`：认证通过返回空 envelope。
- `getlicense`：返回静态有效许可。
- `getmusicfolders`：返回单个音乐库目录（id `-1`）。
- `getscanstatus` / `startscan`：固定返回 `scanning=false` 和当前可见曲目数；**不实际扫描文件系统**。
- `getuser` / `getusers`：返回当前用户；`adminRole` 与 `settingsRole` 按实际角色计算（管理员/超级管理员为 true，普通用户为 false）；下载/上传/管理歌单/取封面权限为 true，其余写权限与 scrobble 为 false。
- `getopensubsonicextensions`：仅声明歌词扩展（`songLyrics` v1）。

### 索引与浏览

- `getartists`、`getindexes`：按歌手聚合可见曲目，按名称首字符分索引（数字/字母大写，其余归 `#`）。
- `getartist?id=ar-...`：返回歌手及其专辑（最多 10000 个）。
- `getalbum?id=al-...`：返回专辑及其歌曲（按创建时间升序，只含查看者可见曲目）。
- `getmusicdirectory?id=`：
  - 缺省、空值或 `-1`/`1` → 歌手列表；
  - `ar-` → 该歌手的专辑；
  - `al-` → 该专辑的曲目；
  - 其他 → 70。
- `getsong?id=tr-...`：单曲详情。
- ID 编码：曲目 `tr-<ULID>`、歌单 `pl-<ULID>`、歌手 `ar-<hex(歌手)>`、专辑 `al-<hex(歌手)>-<hex(专辑)>`；非法或查不到返回 70。

### 列表与搜索

- `getalbumlist` / `getalbumlist2`：
  - `type` 支持按名称、歌手、随机、收藏、常听、最新等；按年份/流派返回空；
  - `size` 默认 10、范围 1-500；`offset` 0-100000。
- `search` / `search2` / `search3`：
  - `query` 为空返回空结果；
  - `songCount/albumCount/artistCount` 默认 20、范围 0-500；`offset` 0-100000；
  - 按可见性和模糊匹配查询曲目/专辑/歌手（不同版本返回字段形状略有差异）。
- `getrandomsongs`：`size` 默认 10、范围 1-500，从可见曲目中随机。
- `getstarred` / `getstarred2`：返回当前用户收藏且可见的曲目（及派生出的专辑、歌手）。

### 歌单、歌词与曲目字段

- `getplaylists`：只返回本人歌单，按排序值/创建时间。
- `getplaylist?id=pl-...`：歌单须本人或公开；只返回查看者可见曲目；数量与总时长按可见曲目计算。
- `getlyrics`：参数需至少含 `id` 或 `artist+title`；最多在 200 首候选中找歌词；无歌词返回 70；
  只返回歌词原文（不解析 LRC、无同步结构）。
- `getlyricsbysongid`：按曲目 ID 取歌词，解析 LRC（时间标签与 `offset`），`lyricsList.structuredLyrics` 带 `synced` 与每行 `start`。
- 曲目响应字段：标题/歌手/专辑（缺省补默认文案）、时长秒、大小、相对路径 `歌手/专辑/标题.扩展名`、类型 music、封面 ID（有封面用曲目 ID，否则用专辑 ID）、码率估算、创建/收藏时间、编码后的专辑/歌手 ID。

### 可见性与过滤

- 只包含未删除曲目；非本人视角下公开或本人可见。
- 支持按收藏、歌手、专辑、关键词过滤；排序默认创建时间倒序。
- 专辑以“歌手+专辑”分组，歌手按歌手字符串分组；封面取组内任一有封面曲目。

---

## 四、写端点

| 方法 | 行为 |
| --- | --- |
| `star` / `unstar` | 从 `id/albumId/artistId` 收集曲目（专辑/艺人各最多 200 首），逐条更新收藏；单条失败忽略 |
| `createplaylist` | 带 `playlistId` 且属于本人时可改名/改可见性并追加歌曲；否则必须有 `name`，新建私有歌单（`public=true` 则公开）；检查歌单数量上限；曲目加入队首；推送事件 |
| `updateplaylist` | `playlistId` 必须为本人歌单；可改名/公开性；`songIdToAdd` 去重、限批量并检查容量后插入最前；`songIndexToRemove` 按当前可见顺序反向删除；改名时刷新分享内容；推送事件 |
| `deleteplaylist` | `id` 必须为本人歌单：软删除，并撤销指向该歌单的全部分享，推送事件 |

---

## 五、二进制端点

- `stream` / `download`（`id=tr-...`）：
  - 曲目必须对当前认证用户可见；文件哈希合法且物理文件存在，否则返回真实 HTTP 404；
  - 仅白名单音频 MIME 返回真实 MIME，否则 `application/octet-stream`；
  - 支持 Range；带 `nosniff` 与长期私有缓存头；
  - `download` 带附件下载头，文件名为标题 + 扩展名；`stream` 为内联。
- `getcoverart`：可传曲目/专辑/歌手/歌单 ID，内部找到对应首个有封面的曲目；
  封面不存在时按二进制端点错误返回真实 HTTP 404（响应体为错误消息文本，而非 HTTP 200 的 envelope）；匿名访问时仅允许公开曲目的封面。
- `getavatar`：只能读取当前认证用户自己的头像（用户名大小写不敏感匹配）；无头像返回错误。

---

## 六、空实现 / 占位端点

以下方法经过认证后返回空对象或固定结构，不改变任何数据：

`setrating`、`scrobble`、`getgenres`、`getsongsbygenre`、`getnowplaying`、`getplayqueue`、`saveplayqueue`、
`getbookmarks`、`createbookmark`、`deletebookmark`、`getartistinfo`/`getartistinfo2`、`getalbuminfo`/`getalbuminfo2`、
`getsimilarsongs`/`getsimilarsongs2`、`gettopsongs`、`getpodcasts`、`getnewestpodcasts`、`getinternetradiostations`、
`getchatmessages`、`getvideos`、`getcaptions`、`getshares`、`createshare`、`updateshare`、`deleteshare`、
`gettranscodedecision`、`jukeboxcontrol`。

未知方法返回通用错误（code 0）并附 `Unknown method: <method>`。

---

## 七、数据来源与限制

- 曲目、封面、歌单全部来自音乐模块（见 `music.md`）；不单独建缓存或索引库，每次查询直连数据库。
- 播放进度（`saveplayqueue`）不持久化。
- 无转码、无扫描器、无 Subsonic 专属后台任务。
- 账号密码使用应用层加密存储；明文只在轮换响应中出现一次。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理 Subsonic 认证、查询、写操作与二进制端点 | — |
