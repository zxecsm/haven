# 提醒 · 后端逻辑

对应源码：`backend/internal/httpapi/reminders.go`、`reminders_repo.go`、`reminders_cursor.go`、`reminders_notify.go`、`reminders_scheduler.go`。

接口字段见 `docs/API.md`。提醒是一次性的绝对时间待办，到期由后台调度器生成站内通知（并可按通知设置外部转发）。

---

## 一、通用约定

- 所有路由前缀 `/api/reminders`，要求登录，数据按 `user_id` 隔离。
- 时间均为 Unix 毫秒；`dueAt` 可空，非空时即生效时间。
- 状态字段：`doneAt` 非空表示已完成；`notifiedAt` 是内部防重复字段（不对外返回）。
- 数量上限：未完成最多 `Limits.Reminders.Pending`（默认 5000），总数最多 `Limits.Reminders.Total`（默认 20000）。
- 用户可见的列表与汇总都只统计本人数据。

---

## 二、列表与汇总

### 列表 `GET /api/reminders`

入口：`handleReminderList` → `reminderParsePageQuery` → `reminderPage`

1. 查询参数：
   - `scope`：`pending`（默认）或 `done`；
   - `group`：仅 `pending` 生效，`due`（有生效时间）或 `plain`（无时间）；
   - 分页二选一：`page`（≥1）或 `cursor`（不能同时传，否则 400 `INVALID_CURSOR`）；
   - `limit`：1-100，默认 50。
2. 游标校验（`cursor`）：
   - 服务端生成的 base64url JSON，含版本、scope、分组、排序键等；
   - 解析失败、版本不对、字段越界统一 400 `INVALID_CURSOR`；
   - 游标 `scope` 必须与请求一致；`pending` 时游标与请求都带 `group` 且不同则报错。
3. 查询与排序：
   - `pending`：`pinned DESC` → 生效时间升序（无时间排在最后）→ 创建时间倒序 → id 升序；
     `group=due` 过滤有时间的，`group=plain` 过滤无时间的。
   - `done`：完成时间倒序 → id 升序（`group` 忽略）。
   - 页码分页用 OFFSET；游标分页用键集条件。页码越界返回空列表（不钳到末页）。
4. 取 `limit + 1` 条判断 `hasMore`；截断后返回 `items`，若还有下一页则用最后一条生成 `nextCursor`；无更多则为 `null`。

### 汇总 `GET /api/reminders/summary`

返回计数：`pending`、`done`、`pendingDue`、`pendingPlain`、`pendingSoon`
（未完成且有生效时间且生效时间 < 当前时间 + 2 天，包含已过期）。

---

## 三、创建、修改与完成

### 创建 `POST /api/reminders`

入口：`handleReminderCreate` → `reminderParseCreateInput` → `reminderCreate`

1. 校验：
   - `title` 必填，去空白后 1-200 字符；`note` 可选 0-2000 字符；
   - `dueAt` 可空，非空时为 0 到 9007199254740991 的整数；
   - `pinned` 可选布尔，默认 false。
2. 在一个事务中：
   1. 统计该用户未完成数与总数；
   2. 未完成数 ≥ `Pending` 或总数 ≥ `Total` → 400；
   3. 插入提醒（新 ULID，`done_at/notified_at` 为空）。
3. 提交后推送 `reminders` 事件（`reminder-created`，带上提醒与最新计数；计数查询失败只记日志），返回 201 与提醒。

### 更新 `PATCH /api/reminders/:id`

入口：`handleReminderUpdate` → `reminderUpdate`

1. 校验路径 ID 为 ULID；请求体只更新出现的字段，规则同创建（日期传 `null` 表示清空）。
2. 事务内：
   1. 按 `id + user_id` 查，找不到 404；
   2. 计算旧的与新的生效时间，判断生效时间是否变化；
   3. 更新字段与 `updated_at`；
   4. **仅当生效时间变化**：清空 `notified_at`，并把该提醒关联的未读 `reminder` 通知标为已读（收集通知 ID）。
3. 推送 `reminders` 事件（`reminder-updated`）；若有通知被标已读，再推送 `notify-read`（带通知 ID 与最新未读总数）。
4. 返回更新后的提醒。
   - 边界：改标题/备注/置顶不会重置通知状态（只有 `dueAt` 变化才会）；旧通知不删除。

### 完成 / 恢复 `POST /api/reminders/:id/toggle`

入口：`handleReminderToggle` → `reminderToggle`

1. 事务内查本人提醒，不存在 404。
2. 当前未完成 → 设为完成（`done_at = now`），并把该提醒的未读通知标为已读。
3. 当前已完成 → 恢复未完成（`done_at = NULL`）：先检查未完成数是否已达 `Pending` 上限，达到则 400；
   恢复**不清空** `notified_at`（已通知过的不重复通知；从未通知过的到期后会正常通知）。
4. 更新 `updated_at`；推送 `reminders` 事件，有通知状态变化再推 `notify-read`；返回提醒。

### 删除 `DELETE /api/reminders/:id`

入口：`handleReminderDelete` → `reminderRemove`

1. 事务内查本人提醒（不存在 404）→ 删除提醒 → 删除所有关联该提醒的通知（含已读）。
2. 推送 `reminders`（`reminder-deleted`）；若有通知被删，推送 `notify-remove`。
3. 返回 204。

### 清空已完成 `DELETE /api/reminders/completed`

入口：`handleReminderClearCompleted` → `reminderClearDone`

1. 事务内删除该用户所有已完成提醒关联的通知，再删除所有已完成提醒，返回删除数与被删通知 ID。
2. 提交后重新统计计数并推送 `reminders`（`reminder-cleared`）与 `notify-remove`；返回 `{removed}`。
   - 边界：若提交后统计计数失败会返回错误，但删除已经生效。

### 批量操作 `POST /api/reminders/batch`

入口：`handleReminderBatch` → `reminderBatch`

1. 校验：`action` 为 `complete|uncomplete|pin|unpin|delete`；`ids` 非空、每项为 ULID、数量不超过 `Limits.Bulk`（默认 5000）；服务层去重。
2. 单事务按动作处理，全部限定 `user_id`；不存在或不属于本人的 ID 静默忽略：
   - `complete`：只更新尚未完成的，置完成时间并对实际命中的提醒把未读通知标已读（**不做**重新完成时的数量检查）；
   - `uncomplete`：先统计本次会恢复的数量，若未完成数 + 恢复数超过 `Pending` 上限则整批 400 回滚；再恢复，不清 `notified_at`；
   - `pin` / `unpin`：设置置顶标记；
   - `delete`：删除命中的提醒及其全部通知（含已读）。
3. 推送 `reminders`（`reminder-bulk`，带实际命中的 ID 与计数），按需推送 `notify-read` / `notify-remove`。
4. 返回 `{affected}`。
   - 边界：单条 toggle 与批量 complete/uncomplete 的配额检查并不完全对称（批量 complete 不检查上限）。

---

## 四、到期调度器

对应源码：`reminders_scheduler.go`

- 启动：仅在生产后台上下文存在时随服务启动；首次延迟 1 秒执行，之后每 30 秒轮询一次。
- 每轮最多处理 20 批 × 100 条 = 2000 条到期提醒，剩余留到下一轮。
- 到期条件：未完成、`notified_at` 为空、有效时间非空且 ≤ 当前时间，按有效时间升序。
- 单条处理流程：
  1. 计算有效时间，空则跳过；
  2. **原子抢占**：`UPDATE ... SET notified_at = now WHERE id=? AND notified_at IS NULL AND done_at IS NULL AND 有效时间 = 旧有效时间`；
     若影响行数为 0（期间被完成、改期或已被其他实例抢占）则跳过；
  3. 再次校验抢占到的提醒有效时间仍 ≤ 当前时间，否则把 `notified_at` 还原并跳过；
  4. 生成通知（失败则还原 `notified_at` 记日志，下轮重试；成功则置已通知）。
- 通知内容：`kind=reminder`，标题为提醒标题，正文为备注（空则“待办已到期”），
  `payload` 带提醒 ID 与时间字段（`reminderId`、`dueAt`、`createdAt`），`dedupeKey = reminder:<提醒ID>:<有效时间>`；
  - 统一通知路径：按用户 + 去重键合并未读、推送实时 `notify` 事件、按上限裁剪、按设置外部转发；
- 不提供周期/重复规则：每条提醒只触发一次；改期会清 `notified_at` 从而可再次触发；
  时区换算完全由前端负责，后端只比较毫秒时间戳。
- 多实例部署时依赖数据库原子抢占去重，没有分布式单例锁。

---

## 五、配置与内存状态

- 无提醒专用内存缓存；提醒、通知均在数据库。
- 配置项：
  - `Limits.Reminders.Pending`（默认 5000）、`Limits.Reminders.Total`（默认 20000）；
  - `Limits.Bulk`（默认 5000）；
  - `Limits.Notifications.Max`（默认 1000，统一通知上限）；
  - `Operations.ReminderSchedulerIntervalSeconds`（默认 30 秒，管理后台「后台与调度」动态配置，下一轮调度按新值执行）；
  - 提醒相关外部转发默认开启（转发类型默认包含 reminder）。
- 调度器每轮逐条推送，失败只还原状态等下一轮，不阻塞其他提醒。

---

## 变更记录

| 日期 | 改动 | 对应提交 |
| --- | --- | --- |
| 2026-12-29 | 初版：整理提醒 CRUD、批量、游标分页与到期调度 | — |
