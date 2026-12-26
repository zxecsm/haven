package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const reminderSoonMs int64 = 2 * 24 * 60 * 60 * 1000

type reminderPublic struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Note      string `json:"note"`
	DueAt     *int64 `json:"dueAt"`
	RemindAt  *int64 `json:"remindAt"`
	DoneAt    *int64 `json:"doneAt"`
	Pinned    bool   `json:"pinned"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type reminderCounts struct {
	Pending      int64 `json:"pending"`
	Done         int64 `json:"done"`
	PendingDue   int64 `json:"pendingDue"`
	PendingPlain int64 `json:"pendingPlain"`
	PendingSoon  int64 `json:"pendingSoon"`
}

type reminderPageResponse struct {
	Items      []reminderPublic `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

type reminderAffectedResponse struct {
	Affected int `json:"affected"`
}

type reminderClearResponse struct {
	Removed int64 `json:"removed"`
}

type reminderCreateInput struct {
	Title    string
	Note     string
	DueAt    *int64
	RemindAt *int64
	Pinned   bool
}

type reminderOptionalInt64 struct {
	Set   bool
	Value *int64
}

type reminderUpdateInput struct {
	Title    *string
	Note     *string
	DueAt    reminderOptionalInt64
	RemindAt reminderOptionalInt64
	Pinned   *bool
}

type reminderPageOptions struct {
	Cursor string
	Group  string
	Page   *int
}

type reminderPageQuery struct {
	Scope  string
	Group  string
	Limit  int
	Cursor string
	Page   *int
}

type reminderBatchInput struct {
	Action string
	IDs    []string
}

func reminderPendingLimit(s *serverState) int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Reminders.Pending; v > 0 {
			return v
		}
	}
	return 5000
}

func reminderTotalLimit(s *serverState) int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Reminders.Total; v > 0 {
			return v
		}
	}
	return 20000
}

func reminderBulkLimit(s *serverState) int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Bulk; v > 0 {
			return v
		}
	}
	return batch.DefaultBulkLimit
}

func reminderNotificationsMax(s *serverState) int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Notifications.Max; v > 0 {
			return v
		}
	}
	return 1000
}

func reminderToPublic(row *reminderRow) reminderPublic {
	return reminderPublic{
		ID:        row.ID,
		Title:     row.Title,
		Note:      row.Note,
		DueAt:     row.DueAt,
		RemindAt:  row.RemindAt,
		DoneAt:    row.DoneAt,
		Pinned:    row.Pinned == 1,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

func reminderSortTime(row *reminderRow) int64 {
	if row.DueAt != nil {
		return *row.DueAt
	}
	if row.RemindAt != nil {
		return *row.RemindAt
	}
	return reminderMaxSafeInt
}

// reminderEffectiveTime 返回统一生效时间：dueAt 优先，缺失时回退到兼容字段 remindAt。
// 当前前端只维护 dueAt，编辑保存时会清空 remindAt。
func reminderEffectiveTime(dueAt, remindAt *int64) *int64 {
	if dueAt != nil {
		return dueAt
	}
	return remindAt
}

func reminderOptionalIntEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func reminderNormalizeDue(value *int64) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	if *value < 0 {
		return nil, apperr.BadRequest("时间不合法")
	}
	v := *value
	return &v, nil
}

func reminderReadOptionalDate(obj map[string]any, field string) (bool, *int64, error) {
	raw, present := obj[field]
	if !present {
		return false, nil, nil
	}
	if raw == nil {
		return true, nil, nil
	}
	value, err := reminderParseJSONInt(raw, field)
	if err != nil {
		return false, nil, err
	}
	if value < 0 {
		return false, nil, fieldError(field, "数值过小：期望 number >=0")
	}
	return true, &value, nil
}

func reminderParseJSONInt(raw any, field string) (int64, error) {
	var f float64
	switch v := raw.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return 0, invalidTypeError(field, "数字", raw, true)
		}
		f = parsed
	case float64:
		f = v
	case float32:
		f = float64(v)
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case int32:
		f = float64(v)
	default:
		return 0, invalidTypeError(field, "数字", raw, true)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	if math.Trunc(f) != f {
		return 0, invalidTypeError(field, "int", raw, true)
	}
	if f < 0 {
		return 0, fieldError(field, "数值过小：期望 number >=0")
	}
	if f > float64(reminderMaxSafeInt) {
		return 0, fieldError(field, "数值过大：期望 number <=9007199254740991")
	}
	return int64(f), nil
}

func reminderParseCreateInput(c *gin.Context) (*reminderCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	titleRaw, _, err := zString(obj, "title", true)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(titleRaw)
	if err := checkStringRange(title, "title", 1, 200, "", ""); err != nil {
		return nil, err
	}
	out := &reminderCreateInput{Title: title}

	noteRaw, hasNote, err := zString(obj, "note", false)
	if err != nil {
		return nil, err
	}
	if hasNote {
		if err := checkStringRange(noteRaw, "note", 0, 2000, "", ""); err != nil {
			return nil, err
		}
		out.Note = noteRaw
	}

	dueSet, dueVal, err := reminderReadOptionalDate(obj, "dueAt")
	if err != nil {
		return nil, err
	}
	if dueSet {
		out.DueAt = dueVal
	}
	remindSet, remindVal, err := reminderReadOptionalDate(obj, "remindAt")
	if err != nil {
		return nil, err
	}
	if remindSet {
		out.RemindAt = remindVal
	}

	pinned, hasPinned, err := zBool(obj, "pinned")
	if err != nil {
		return nil, err
	}
	if hasPinned {
		out.Pinned = pinned
	}
	return out, nil
}

func reminderParseUpdateInput(c *gin.Context) (*reminderUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &reminderUpdateInput{}

	titleRaw, hasTitle, err := zString(obj, "title", false)
	if err != nil {
		return nil, err
	}
	if hasTitle {
		title := strings.TrimSpace(titleRaw)
		if err := checkStringRange(title, "title", 1, 200, "", ""); err != nil {
			return nil, err
		}
		out.Title = &title
	}

	noteRaw, hasNote, err := zString(obj, "note", false)
	if err != nil {
		return nil, err
	}
	if hasNote {
		if err := checkStringRange(noteRaw, "note", 0, 2000, "", ""); err != nil {
			return nil, err
		}
		note := noteRaw
		out.Note = &note
	}

	dueSet, dueVal, err := reminderReadOptionalDate(obj, "dueAt")
	if err != nil {
		return nil, err
	}
	if dueSet {
		out.DueAt = reminderOptionalInt64{Set: true, Value: dueVal}
	}
	remindSet, remindVal, err := reminderReadOptionalDate(obj, "remindAt")
	if err != nil {
		return nil, err
	}
	if remindSet {
		out.RemindAt = reminderOptionalInt64{Set: true, Value: remindVal}
	}

	pinned, hasPinned, err := zBool(obj, "pinned")
	if err != nil {
		return nil, err
	}
	if hasPinned {
		p := pinned
		out.Pinned = &p
	}
	return out, nil
}

func reminderParseBatchInput(c *gin.Context, bulkLimit int) (*reminderBatchInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	actionVal, ok := obj["action"].(string)
	if !ok || (actionVal != "complete" && actionVal != "uncomplete" && actionVal != "pin" && actionVal != "unpin" && actionVal != "delete") {
		return nil, fieldError("action", `无效选项：期望以下之一 "complete"|"uncomplete"|"pin"|"unpin"|"delete"`)
	}

	rawIDs, present := obj["ids"]
	if !present {
		return nil, invalidTypeError("ids", "数组", nil, false)
	}
	arr, ok := rawIDs.([]any)
	if !ok {
		return nil, invalidTypeError("ids", "数组", rawIDs, true)
	}
	if len(arr) < 1 {
		return nil, fieldError("ids", "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("ids.%d", i)
		s, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(field, "string", item, true)
		}
		if !id.IsUlid(s) {
			return nil, fieldError(field, "ID 格式不正确")
		}
		ids = append(ids, s)
	}
	if bulkLimit <= 0 {
		bulkLimit = batch.DefaultBulkLimit
	}
	if len(ids) > bulkLimit {
		return nil, fieldError("ids", fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return &reminderBatchInput{Action: actionVal, IDs: ids}, nil
}

func reminderCoerceQueryNumber(values []string, field string) (float64, error) {
	if len(values) != 1 {
		return 0, fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	trimmed := strings.TrimSpace(values[0])
	if trimmed == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(f) {
		return 0, fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	if math.IsInf(f, 0) {
		return 0, fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	return f, nil
}

func reminderParsePageQuery(c *gin.Context) (*reminderPageQuery, error) {
	values := c.Request.URL.Query()
	out := &reminderPageQuery{Scope: "pending", Limit: 50}

	if vals, ok := values["scope"]; ok {
		if len(vals) != 1 || (vals[0] != "pending" && vals[0] != "done") {
			return nil, fieldError("scope", `无效选项：期望以下之一 "pending"|"done"`)
		}
		out.Scope = vals[0]
	}
	if vals, ok := values["group"]; ok {
		if len(vals) != 1 || (vals[0] != "due" && vals[0] != "plain") {
			return nil, fieldError("group", `无效选项：期望以下之一 "due"|"plain"`)
		}
		out.Group = vals[0]
	}
	if vals, ok := values["limit"]; ok {
		n, err := reminderCoerceQueryNumber(vals, "limit")
		if err != nil {
			return nil, err
		}
		if math.Trunc(n) != n {
			return nil, fieldError("limit", "无效输入：期望 int，实际接收 数字")
		}
		if n < 1 {
			return nil, fieldError("limit", "数值过小：期望 number >=1")
		}
		if n > 100 {
			return nil, fieldError("limit", "数值过大：期望 number <=100")
		}
		out.Limit = int(n)
	}
	if vals, ok := values["cursor"]; ok {
		if len(vals) != 1 {
			return nil, fieldError("cursor", "无效输入：期望 string，实际接收 数组")
		}
		if err := checkStringRange(vals[0], "cursor", 0, 2048, "", ""); err != nil {
			return nil, err
		}
		out.Cursor = vals[0]
	}
	if vals, ok := values["page"]; ok {
		n, err := reminderCoerceQueryNumber(vals, "page")
		if err != nil {
			return nil, err
		}
		if math.Trunc(n) != n {
			return nil, fieldError("page", "无效输入：期望 int，实际接收 数字")
		}
		if n < 1 {
			return nil, fieldError("page", "数值过小：期望 number >=1")
		}
		if n > float64(math.MaxInt) {
			return nil, fieldError("page", "数值过大：期望 number <=9007199254740991")
		}
		page := int(n)
		out.Page = &page
	}
	return out, nil
}

func reminderPageSize(limit int) int {
	if limit == 0 {
		return 50
	}
	if limit > 100 {
		return 100
	}
	if limit < 1 {
		return 1
	}
	return limit
}

func (s *serverState) publishReminderChange(ctx context.Context, userID string, payload map[string]any) {
	counts, err := reminderLoadCounts(ctx, s.db.SQL, userID, timeutil.NowMs())
	if err != nil {
		// 统计失败时不带 counts，避免前端把计数覆盖成 0
		if s.logger != nil {
			s.logger.Warn("提醒统计失败", zap.Error(err))
		}
	} else {
		payload["counts"] = counts
	}
	s.pushToUser(userID, "reminders", payload)
}

func (s *serverState) reminderPage(ctx context.Context, userID, scope string, limit int, opts reminderPageOptions) (*reminderPageResponse, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	size := reminderPageSize(limit)
	if opts.Cursor != "" && opts.Page != nil {
		return nil, reminderCursorMismatchError("cursor 与 page 不能同时使用")
	}
	var cursor *reminderDecodedCursor
	if opts.Cursor != "" {
		decoded, err := reminderDecodeCursor(opts.Cursor)
		if err != nil {
			return nil, err
		}
		cursor = decoded
	}
	group := ""
	if scope == "pending" {
		group = opts.Group
	}
	if cursor != nil && cursor.Scope != scope {
		return nil, reminderCursorMismatchError("分页游标与列表不匹配")
	}
	if cursor != nil && cursor.Scope == "pending" && group != "" && cursor.Group != "" && cursor.Group != group {
		return nil, reminderCursorMismatchError("分页游标与视图不匹配")
	}

	offset := 0
	if cursor == nil && opts.Page != nil {
		page := *opts.Page
		if page < 1 {
			page = 1
		}
		offset = (page - 1) * size
	}

	var (
		rows []*reminderRow
		err  error
	)
	if scope == "pending" {
		rows, err = reminderListPendingPage(ctx, s.db.SQL, userID, cursor, size+1, group, offset)
	} else {
		rows, err = reminderListDonePage(ctx, s.db.SQL, userID, cursor, size+1, offset)
	}
	if err != nil {
		return nil, err
	}
	hasMore := len(rows) > size
	pageRows := rows
	if hasMore {
		pageRows = rows[:size]
	}
	items := make([]reminderPublic, 0, len(pageRows))
	for _, row := range pageRows {
		items = append(items, reminderToPublic(row))
	}
	var nextCursor *string
	if hasMore && len(pageRows) > 0 {
		last := pageRows[len(pageRows)-1]
		var encoded string
		if scope == "pending" {
			encoded, err = reminderEncodePendingCursor(group, last.Pinned, reminderSortTime(last), last.CreatedAt, last.ID)
		} else {
			doneAt := int64(0)
			if last.DoneAt != nil {
				doneAt = *last.DoneAt
			}
			encoded, err = reminderEncodeDoneCursor(doneAt, last.ID)
		}
		if err != nil {
			return nil, err
		}
		nextCursor = &encoded
	}
	return &reminderPageResponse{Items: items, NextCursor: nextCursor}, nil
}

func (s *serverState) reminderSummary(ctx context.Context, userID string) (*reminderCounts, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	counts, err := reminderLoadCounts(ctx, s.db.SQL, userID, timeutil.NowMs())
	if err != nil {
		return nil, err
	}
	return &counts, nil
}

func (s *serverState) reminderClearDone(ctx context.Context, userID string) (int64, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return 0, errors.New("database unavailable")
	}
	var (
		removed     int64
		notifRemove []string
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		notifRemove, err = reminderDeleteNotificationsForDone(ctx, tx, userID)
		if err != nil {
			return err
		}
		removed, err = reminderClearDoneRows(ctx, tx, userID)
		return err
	})
	if err != nil {
		return 0, err
	}
	counts, err := reminderLoadCounts(ctx, s.db.SQL, userID, timeutil.NowMs())
	if err != nil {
		return 0, err
	}
	s.pushToUser(userID, "reminders", map[string]any{
		"kind":    "reminder-cleared",
		"removed": removed,
		"counts":  counts,
	})
	if len(notifRemove) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-remove", notifRemove)
	}
	return removed, nil
}

func reminderDedupeIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, v := range ids {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func (s *serverState) reminderBatch(ctx context.Context, userID, action string, ids []string) (int, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return 0, errors.New("database unavailable")
	}
	unique := reminderDedupeIDs(ids)
	if len(unique) == 0 {
		return 0, nil
	}
	limit := reminderBulkLimit(s)
	if len(unique) > limit {
		return 0, apperr.BadRequest(fmt.Sprintf("一次最多操作 %d 条", limit))
	}
	now := timeutil.NowMs()
	var (
		rows          []*reminderRow
		includeDoneAt bool
		doneAtValue   *int64
		includePinned bool
		pinnedValue   bool
		notifRead     []string
		notifRemove   []string
	)
	affectedReminderIDs := func() []string {
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		switch action {
		case "complete":
			rows, err = reminderCompleteMany(ctx, tx, userID, unique, now)
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				notifRead, err = reminderMarkUnreadNotificationsRead(ctx, tx, userID, affectedReminderIDs(), now)
				if err != nil {
					return err
				}
			}
			includeDoneAt = true
			v := now
			doneAtValue = &v
			return nil
		case "uncomplete":
			restoring, err := reminderCountDoneOwned(ctx, tx, userID, unique)
			if err != nil {
				return err
			}
			current, err := reminderLoadCounts(ctx, tx, userID, now)
			if err != nil {
				return err
			}
			pendingLimit := reminderPendingLimit(s)
			if restoring > 0 && current.Pending+restoring > int64(pendingLimit) {
				return apperr.BadRequest(fmt.Sprintf("未完成待办已达上限（%d 条），无法恢复 %d 条待办", pendingLimit, restoring))
			}
			rows, err = reminderUncompleteMany(ctx, tx, userID, unique, now)
			if err != nil {
				return err
			}
			includeDoneAt = true
			doneAtValue = nil
			return nil
		case "pin":
			rows, err = reminderPinMany(ctx, tx, userID, unique, true, now)
			if err != nil {
				return err
			}
			includePinned = true
			pinnedValue = true
			return nil
		case "unpin":
			rows, err = reminderPinMany(ctx, tx, userID, unique, false, now)
			if err != nil {
				return err
			}
			includePinned = true
			pinnedValue = false
			return nil
		default:
			rows, err = reminderRemoveMany(ctx, tx, userID, unique)
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				notifRemove, err = reminderDeleteNotificationsFor(ctx, tx, userID, affectedReminderIDs())
				if err != nil {
					return err
				}
			}
			return nil
		}
	})
	if err != nil {
		return 0, err
	}
	if len(rows) > 0 {
		affectedIDs := affectedReminderIDs()
		payload := map[string]any{
			"kind":   "reminder-bulk",
			"action": action,
			"ids":    affectedIDs,
		}
		if includeDoneAt {
			if doneAtValue == nil {
				payload["doneAt"] = nil
			} else {
				payload["doneAt"] = *doneAtValue
			}
		}
		if includePinned {
			payload["pinned"] = pinnedValue
		}
		s.publishReminderChange(ctx, userID, payload)
	}
	if len(notifRead) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-read", notifRead)
	}
	if len(notifRemove) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-remove", notifRemove)
	}
	return len(rows), nil
}

func (s *serverState) reminderCreate(ctx context.Context, userID string, input *reminderCreateInput) (*reminderPublic, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	title := truncateString(strings.TrimSpace(input.Title), 200)
	if title == "" {
		return nil, apperr.BadRequest("标题不能为空")
	}
	now := timeutil.NowMs()
	dueAt, err := reminderNormalizeDue(input.DueAt)
	if err != nil {
		return nil, err
	}
	remindAt, err := reminderNormalizeDue(input.RemindAt)
	if err != nil {
		return nil, err
	}
	note := truncateString(strings.TrimSpace(input.Note), 2000)
	pendingLimit := reminderPendingLimit(s)
	totalLimit := reminderTotalLimit(s)
	var row *reminderRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		current, err := reminderLoadCounts(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		if current.Pending >= int64(pendingLimit) {
			return apperr.BadRequest(fmt.Sprintf("未完成待办已达上限（%d 条），请先完成或删除部分待办", pendingLimit))
		}
		if current.Pending+current.Done >= int64(totalLimit) {
			return apperr.BadRequest(fmt.Sprintf("待办总数已达上限（%d 条），请先清空已完成待办", totalLimit))
		}
		row, err = reminderCreateRow(ctx, tx, reminderCreateRowInput{
			ID:       id.New(),
			UserID:   userID,
			Title:    title,
			Note:     note,
			DueAt:    dueAt,
			RemindAt: remindAt,
			Pinned:   input.Pinned,
			Now:      now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	created := reminderToPublic(row)
	s.publishReminderChange(ctx, userID, map[string]any{
		"kind":     "reminder-created",
		"reminder": created,
	})
	return &created, nil
}

func (s *serverState) reminderUpdate(ctx context.Context, userID, reminderID string, input *reminderUpdateInput) (*reminderPublic, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	dueSet := input.DueAt.Set
	var dueAt *int64
	if dueSet {
		v, err := reminderNormalizeDue(input.DueAt.Value)
		if err != nil {
			return nil, err
		}
		dueAt = v
	}
	remindSet := input.RemindAt.Set
	var remindAt *int64
	if remindSet {
		v, err := reminderNormalizeDue(input.RemindAt.Value)
		if err != nil {
			return nil, err
		}
		remindAt = v
	}

	now := timeutil.NowMs()
	var (
		row       *reminderRow
		notifRead []string
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := reminderFindOwned(ctx, tx, userID, reminderID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("提醒不存在")
		}

		var title *string
		if input.Title != nil {
			t := truncateString(strings.TrimSpace(*input.Title), 200)
			if t == "" {
				t = existing.Title
			}
			title = &t
		}
		var note *string
		if input.Note != nil {
			n := truncateString(strings.TrimSpace(*input.Note), 2000)
			note = &n
		}

		previousEffective := reminderEffectiveTime(existing.DueAt, existing.RemindAt)
		nextDue := existing.DueAt
		if dueSet {
			nextDue = dueAt
		}
		nextRemind := existing.RemindAt
		if remindSet {
			nextRemind = remindAt
		}
		timeChanged := !reminderOptionalIntEqual(previousEffective, reminderEffectiveTime(nextDue, nextRemind))

		patch := reminderRowPatch{
			Title:       title,
			Note:        note,
			DueAt:       dueAt,
			DueAtSet:    dueSet,
			RemindAt:    remindAt,
			RemindAtSet: remindSet,
			Pinned:      input.Pinned,
		}
		if timeChanged {
			patch.NotifiedAtSet = true
			patch.NotifiedAt = nil
		}
		row, err = reminderUpdateRow(ctx, tx, userID, reminderID, patch, now)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.NotFound("提醒不存在")
		}
		if timeChanged {
			// 改期后旧的到期通知不再有效，清理其未读状态
			notifRead, err = reminderMarkUnreadNotificationsRead(ctx, tx, userID, []string{reminderID}, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	updated := reminderToPublic(row)
	s.publishReminderChange(ctx, userID, map[string]any{
		"kind":     "reminder-updated",
		"reminder": updated,
	})
	if len(notifRead) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-read", notifRead)
	}
	return &updated, nil
}

func (s *serverState) reminderToggle(ctx context.Context, userID, reminderID string) (*reminderPublic, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	now := timeutil.NowMs()
	var (
		row       *reminderRow
		notifRead []string
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := reminderFindOwned(ctx, tx, userID, reminderID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("提醒不存在")
		}
		completing := existing.DoneAt == nil
		if !completing {
			current, err := reminderLoadCounts(ctx, tx, userID, now)
			if err != nil {
				return err
			}
			pendingLimit := reminderPendingLimit(s)
			if current.Pending >= int64(pendingLimit) {
				return apperr.BadRequest(fmt.Sprintf("未完成待办已达上限（%d 条），请先完成或删除部分待办", pendingLimit))
			}
		}
		patch := reminderRowPatch{DoneAtSet: true}
		if completing {
			patch.DoneAt = &now
		} else {
			// 恢复未完成不改变生效时间，保留 notified_at，避免每次恢复都重复通知；
			// 若此前从未通知过（如到期前已完成），notified_at 仍为空，到期后会正常通知。
			patch.DoneAt = nil
		}
		row, err = reminderUpdateRow(ctx, tx, userID, reminderID, patch, now)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.NotFound("提醒不存在")
		}
		if completing {
			notifRead, err = reminderMarkUnreadNotificationsRead(ctx, tx, userID, []string{reminderID}, now)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	updated := reminderToPublic(row)
	s.publishReminderChange(ctx, userID, map[string]any{
		"kind":     "reminder-updated",
		"reminder": updated,
	})
	if len(notifRead) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-read", notifRead)
	}
	return &updated, nil
}

func (s *serverState) reminderRemove(ctx context.Context, userID, reminderID string) error {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return errors.New("database unavailable")
	}
	var notifRemove []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := reminderFindOwned(ctx, tx, userID, reminderID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("提醒不存在")
		}
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM reminder WHERE user_id = ? AND id = ?", userID, reminderID,
		); err != nil {
			return err
		}
		notifRemove, err = reminderDeleteNotificationsFor(ctx, tx, userID, []string{reminderID})
		return err
	})
	if err != nil {
		return err
	}
	s.publishReminderChange(ctx, userID, map[string]any{
		"kind": "reminder-deleted",
		"ids":  []string{reminderID},
	})
	if len(notifRemove) > 0 {
		s.pushNotificationSync(ctx, userID, "notify-remove", notifRemove)
	}
	return nil
}

func reminderParseParamID(c *gin.Context) (string, error) {
	param := c.Param("id")
	if !id.IsUlid(param) {
		return "", fieldError("", "ID 格式不正确")
	}
	return param, nil
}

func (s *serverState) handleReminderList(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	query, err := reminderParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.reminderPage(c.Request.Context(), user.ID, query.Scope, query.Limit, reminderPageOptions{
		Cursor: query.Cursor,
		Group:  query.Group,
		Page:   query.Page,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleReminderSummary(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	result, err := s.reminderSummary(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleReminderClearCompleted(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	removed, err := s.reminderClearDone(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, reminderClearResponse{Removed: removed})
}

func (s *serverState) handleReminderBatch(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	input, err := reminderParseBatchInput(c, reminderBulkLimit(s))
	if err != nil {
		abortWithError(c, err)
		return
	}
	affected, err := s.reminderBatch(c.Request.Context(), user.ID, input.Action, input.IDs)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, reminderAffectedResponse{Affected: affected})
}

func (s *serverState) handleReminderCreate(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	input, err := reminderParseCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	created, err := s.reminderCreate(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (s *serverState) handleReminderUpdate(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	reminderID, err := reminderParseParamID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := reminderParseUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	updated, err := s.reminderUpdate(c.Request.Context(), user.ID, reminderID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (s *serverState) handleReminderToggle(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	reminderID, err := reminderParseParamID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	updated, err := s.reminderToggle(c.Request.Context(), user.ID, reminderID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (s *serverState) handleReminderDelete(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	reminderID, err := reminderParseParamID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.reminderRemove(c.Request.Context(), user.ID, reminderID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) registerReminderRoutes(api *gin.RouterGroup) {
	reminders := api.Group("/reminders", s.session.requireAuth())
	reminders.GET("", s.handleReminderList)
	reminders.GET("/summary", s.handleReminderSummary)
	reminders.DELETE("/completed", s.handleReminderClearCompleted)
	reminders.POST("/batch", s.handleReminderBatch)
	reminders.POST("", s.handleReminderCreate)
	reminders.PATCH("/:id", s.handleReminderUpdate)
	reminders.POST("/:id/toggle", s.handleReminderToggle)
	reminders.DELETE("/:id", s.handleReminderDelete)
}
