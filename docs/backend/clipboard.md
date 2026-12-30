# 剪贴板同步 · 后端逻辑

对应源码：`backend/internal/httpapi/clipboard.go`。

接口字段见 `docs/API.md`。剪贴板为每个用户保存一条最新文本，通过 WebSocket 实时同步到该用户的其他在线连接。
所有 `/api/clipboard` 路由均要求登录。

---

## 一、读取 `GET /api/clipboard`

入口：`handleClipboardGet` → `clipboardGet`

1. 按 `user_id` 查询单行 `clipboard` 表。
2. 无记录时返回空对象（`text/source` 为空、`updatedAt` 为 0），不报错。
3. 返回 `{text, source, updatedAt}`。

---

## 二、保存并同步 `POST /api/clipboard`

入口：`handleClipboardPost` → `clipboardParseInput` → `clipboardSave`

1. 校验请求体：
   - `text` 必填字符串，原样保存（**不**去空白、**不**截断）；空字符串返回 400 `CLIPBOARD_EMPTY`；
   - `text` 按 UTF-8 字节数计，超过 `Limits.Clipboard.MaxMb`（默认 2MB）返回 413 `CLIPBOARD_TOO_LARGE`；
   - `source` 可选，去空白后 0-80 字符；默认空；
   - `clientConnId` 可选，去空白后 0-64 字符，用于标识发起方连接。
2. 以 `user_id` 为键 upsert：`text`、`source`、`updated_at = now`（毫秒）。
3. 连接 ID 校验：仅当 `clientConnId` 确实是当前用户的活跃 WebSocket 连接 ID 时才信任，否则置空（防止伪造连接 ID 干扰推送）。
4. 向该用户除发起连接外的其他连接推送 `clipboard` 主题事件：
   `{type:"clipboard", text, source, updatedAt, fromConnId}`。
5. 返回 `{text, source, updatedAt}`。

---

## 三、失败与边界

- 数据库不可用返回内部错误；不存在部分写入或回滚场景（单条 upsert）。
- 无内容时不删除旧剪贴板；读取空记录返回空结构而非 404。
- 推送为尽力而为，推送失败不影响保存结果；仅当提供了且校验通过的 `clientConnId` 时才排除发起连接；未提供或校验失败时（`fromConnId` 为空）会推给该用户的全部连接（包括发起连接）。

---

## 变更记录

| 日期 | 改动 | 提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：剪贴板读取、保存、体积限制与跨连接推送 | — |
