package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

func cr2CreateReminderFor(t *testing.T, env *cr2Env, cookie string, payload map[string]any) map[string]any {
	t.Helper()
	res := env.doAs(http.MethodPost, "/api/reminders", cookie, payload)
	if res.Code != http.StatusCreated {
		t.Fatalf("create reminder status=%d body=%s", res.Code, res.Body)
	}
	return res.mapBody(t)
}

func cr2CreateReminder(t *testing.T, env *cr2Env, payload map[string]any) map[string]any {
	t.Helper()
	return cr2CreateReminderFor(t, env, env.cookie, payload)
}

func cr2CreatedID(t *testing.T, body map[string]any) string {
	t.Helper()
	v, ok := body["id"].(string)
	if !ok || !id.IsUlid(v) {
		t.Fatalf("bad reminder id: %+v", body)
	}
	return v
}

func cr2ReminderNotifiedAt(t *testing.T, env *cr2Env, reminderID string) sql.NullInt64 {
	t.Helper()
	var notified sql.NullInt64
	if err := env.db.SQL.QueryRow("SELECT notified_at FROM reminder WHERE id = ?", reminderID).Scan(&notified); err != nil {
		t.Fatalf("query notified_at: %v", err)
	}
	return notified
}

func cr2LastRemindersPush(t *testing.T, env *cr2Env) map[string]any {
	t.Helper()
	pushes := env.pushesFor("reminders")
	if len(pushes) == 0 {
		t.Fatal("expected reminders push")
	}
	return cr2ToMap(t, pushes[len(pushes)-1].Data)
}

func TestStage2RemindersCRUDAndValidation(t *testing.T) {
	env := cr2NewEnv(t, nil)

	unauth := env.doAs(http.MethodGet, "/api/reminders", "", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth list status=%d", unauth.Code)
	}
	unauthCreate := env.doAs(http.MethodPost, "/api/reminders", "", map[string]any{"title": "x"})
	if unauthCreate.Code != http.StatusUnauthorized {
		t.Fatalf("unauth create status=%d", unauthCreate.Code)
	}

	now := time.Now().UnixMilli()
	due := now + 3_600_000
	created := cr2CreateReminder(t, env, map[string]any{
		"title":  "  写测试  ",
		"note":   "  备注  ",
		"dueAt":  due,
		"pinned": true,
	})
	reminderID := cr2CreatedID(t, created)
	if created["title"] != "写测试" || created["note"] != "备注" {
		t.Fatalf("created not trimmed=%+v", created)
	}
	if cr2Num(t, created["dueAt"]) != due || created["doneAt"] != nil {
		t.Fatalf("created times=%+v", created)
	}
	if created["pinned"] != true {
		t.Fatalf("created pinned=%+v", created)
	}
	if _, ok := created["kind"]; ok {
		t.Fatalf("created should not include kind: %+v", created)
	}
	if cr2Num(t, created["createdAt"]) <= 0 || cr2Num(t, created["updatedAt"]) <= 0 {
		t.Fatalf("created timestamps=%+v", created)
	}

	createdPush := cr2LastRemindersPush(t, env)
	if createdPush["kind"] != "reminder-created" {
		t.Fatalf("created push=%+v", createdPush)
	}
	counts, ok := createdPush["counts"].(map[string]any)
	if !ok || cr2Num(t, counts["pending"]) != 1 || cr2Num(t, counts["pendingDue"]) != 1 {
		t.Fatalf("created push counts=%+v", createdPush)
	}

	// zod 校验语义
	validationCases := []struct {
		name   string
		body   map[string]any
		detail string
	}{
		{"missing title", map[string]any{}, "title：无效输入：期望 string，实际接收 undefined"},
		{"blank title", map[string]any{"title": "   "}, "title：数值过小：期望 string >=1 字符"},
		{"long title", map[string]any{"title": strings.Repeat("a", 201)}, "title：数值过大：期望 string <=200 字符"},
		{"long note", map[string]any{"title": "x", "note": strings.Repeat("a", 2001)}, "note：数值过大：期望 string <=2000 字符"},
		{"negative due", map[string]any{"title": "x", "dueAt": -1}, "dueAt：数值过小：期望 number >=0"},
		{"float due", map[string]any{"title": "x", "dueAt": 1.5}, "dueAt：无效输入：期望 int，实际接收 数字"},
		{"string due", map[string]any{"title": "x", "dueAt": "1"}, "dueAt：无效输入：期望 数字，实际接收 string"},
	}
	for _, tc := range validationCases {
		res := env.do(http.MethodPost, "/api/reminders", tc.body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", tc.name, res.Code, res.Body)
		}
		p := res.problem(t)
		if p.Code != "VALIDATION_FAILED" || p.Detail != tc.detail {
			t.Fatalf("%s problem=%+v want detail=%q", tc.name, p, tc.detail)
		}
	}

	toggled := env.do(http.MethodPost, "/api/reminders/"+reminderID+"/toggle", nil)
	if toggled.Code != http.StatusOK {
		t.Fatalf("toggle status=%d body=%s", toggled.Code, toggled.Body)
	}
	toggledBody := toggled.mapBody(t)
	if cr2Num(t, toggledBody["doneAt"]) <= 0 {
		t.Fatalf("toggle doneAt=%+v", toggledBody)
	}

	pendingList := env.do(http.MethodGet, "/api/reminders?scope=pending", nil).mapBody(t)
	if items, ok := pendingList["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("pending after toggle=%+v", pendingList)
	}
	doneList := env.do(http.MethodGet, "/api/reminders?scope=done", nil).mapBody(t)
	if items, ok := doneList["items"].([]any); !ok || len(items) != 1 {
		t.Fatalf("done after toggle=%+v", doneList)
	}

	edited := env.do(http.MethodPatch, "/api/reminders/"+reminderID, map[string]any{
		"title":  "  写更多测试  ",
		"note":   "",
		"pinned": false,
	})
	if edited.Code != http.StatusOK {
		t.Fatalf("edit status=%d body=%s", edited.Code, edited.Body)
	}
	editedBody := edited.mapBody(t)
	if editedBody["title"] != "写更多测试" || editedBody["note"] != "" || editedBody["pinned"] != false {
		t.Fatalf("edited=%+v", editedBody)
	}
	if cr2Num(t, editedBody["doneAt"]) <= 0 {
		t.Fatalf("edit should keep doneAt=%+v", editedBody)
	}
	editedPush := cr2LastRemindersPush(t, env)
	if editedPush["kind"] != "reminder-updated" {
		t.Fatalf("edit push=%+v", editedPush)
	}

	// 恢复未完成
	restored := env.do(http.MethodPost, "/api/reminders/"+reminderID+"/toggle", nil)
	if restored.Code != http.StatusOK {
		t.Fatalf("restore status=%d body=%s", restored.Code, restored.Body)
	}
	if restored.mapBody(t)["doneAt"] != nil {
		t.Fatalf("restore should clear doneAt: %s", restored.Body)
	}

	// 参数/不存在错误
	badID := env.do(http.MethodPatch, "/api/reminders/not-a-ulid", map[string]any{"title": "x"})
	if badID.Code != http.StatusBadRequest {
		t.Fatalf("bad id status=%d", badID.Code)
	}
	if p := badID.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "参数：ID 格式不正确" {
		t.Fatalf("bad id problem=%+v", p)
	}
	missingID := env.do(http.MethodPatch, "/api/reminders/"+id.New(), map[string]any{"title": "x"})
	if missingID.Code != http.StatusNotFound {
		t.Fatalf("missing patch status=%d", missingID.Code)
	}
	if p := missingID.problem(t); p.Code != "NOT_FOUND" || p.Detail != "提醒不存在" {
		t.Fatalf("missing patch problem=%+v", p)
	}
	missingToggle := env.do(http.MethodPost, "/api/reminders/"+id.New()+"/toggle", nil)
	if missingToggle.Code != http.StatusNotFound {
		t.Fatalf("missing toggle status=%d", missingToggle.Code)
	}

	// 用户隔离
	_, peerCookie := env.newUser("cr2rem_peer")
	peerCreate := cr2CreateReminderFor(t, env, peerCookie, map[string]any{"title": "peer-reminder"})
	peerID := cr2CreatedID(t, peerCreate)
	peerDeleteDefault := env.do(http.MethodDelete, "/api/reminders/"+peerID, nil)
	if peerDeleteDefault.Code != http.StatusNotFound {
		t.Fatalf("default delete peer reminder=%d", peerDeleteDefault.Code)
	}
	if items := env.doAs(http.MethodGet, "/api/reminders", peerCookie, nil).mapBody(t)["items"].([]any); len(items) != 1 {
		t.Fatalf("peer reminder list=%+v", items)
	}

	del := env.do(http.MethodDelete, "/api/reminders/"+reminderID, nil)
	if del.Code != http.StatusNoContent || len(del.Body) != 0 {
		t.Fatalf("delete status=%d body=%s", del.Code, del.Body)
	}
	if items := env.do(http.MethodGet, "/api/reminders?scope=all", nil); items.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope status=%d", items.Code)
	}
	delPush := cr2LastRemindersPush(t, env)
	if delPush["kind"] != "reminder-deleted" {
		t.Fatalf("delete push=%+v", delPush)
	}
	again := env.do(http.MethodDelete, "/api/reminders/"+reminderID, nil)
	if again.Code != http.StatusNotFound {
		t.Fatalf("delete again status=%d", again.Code)
	}
}

func TestStage2RemindersPaginationGroupsPage(t *testing.T) {
	env := cr2NewEnv(t, nil)
	base := time.Now().UnixMilli() + 60_000
	dueLater := cr2CreateReminder(t, env, map[string]any{"title": "稍后", "dueAt": base + 2000})
	pinnedSoon := cr2CreateReminder(t, env, map[string]any{"title": "置顶", "dueAt": base + 1000, "pinned": true})
	noDue := cr2CreateReminder(t, env, map[string]any{"title": "无时间"})
	dueLatest := cr2CreateReminder(t, env, map[string]any{"title": "最晚", "dueAt": base + 3000})
	earlier := cr2CreateReminder(t, env, map[string]any{"title": "更早", "dueAt": base + 500})
	_ = dueLater
	_ = pinnedSoon
	_ = dueLatest
	_ = noDue
	_ = earlier

	first := env.do(http.MethodGet, "/api/reminders?scope=pending&limit=2", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("first page status=%d body=%s", first.Code, first.Body)
	}
	firstBody := first.mapBody(t)
	firstItems := firstBody["items"].([]any)
	if len(firstItems) != 2 {
		t.Fatalf("first items=%+v", firstBody)
	}
	if firstItems[0].(map[string]any)["title"] != "置顶" || firstItems[1].(map[string]any)["title"] != "更早" {
		t.Fatalf("first order=%+v", firstItems)
	}
	firstCursor, ok := firstBody["nextCursor"].(string)
	if !ok || firstCursor == "" {
		t.Fatalf("missing nextCursor=%+v", firstBody)
	}

	second := env.do(http.MethodGet, "/api/reminders?scope=pending&limit=2&cursor="+firstCursor, nil)
	secondBody := second.mapBody(t)
	secondItems := secondBody["items"].([]any)
	if len(secondItems) != 2 || secondItems[0].(map[string]any)["title"] != "稍后" || secondItems[1].(map[string]any)["title"] != "最晚" {
		t.Fatalf("second page=%+v", secondBody)
	}
	secondCursor, ok := secondBody["nextCursor"].(string)
	if !ok || secondCursor == "" {
		t.Fatalf("second cursor=%+v", secondBody)
	}
	third := env.do(http.MethodGet, "/api/reminders?scope=pending&limit=2&cursor="+secondCursor, nil)
	thirdBody := third.mapBody(t)
	thirdItems := thirdBody["items"].([]any)
	if len(thirdItems) != 1 || thirdItems[0].(map[string]any)["title"] != "无时间" || thirdBody["nextCursor"] != nil {
		t.Fatalf("third page=%+v", thirdBody)
	}

	// 游标跨 scope / 与 page 冲突 / 非法游标
	scopeMismatch := env.do(http.MethodGet, "/api/reminders?scope=done&limit=2&cursor="+firstCursor, nil)
	if scopeMismatch.Code != http.StatusBadRequest {
		t.Fatalf("scope mismatch status=%d", scopeMismatch.Code)
	}
	if p := scopeMismatch.problem(t); p.Code != "INVALID_CURSOR" || p.Detail != "分页游标与列表不匹配" {
		t.Fatalf("scope mismatch problem=%+v", p)
	}
	conflict := env.do(http.MethodGet, "/api/reminders?scope=pending&limit=2&cursor="+firstCursor+"&page=1", nil)
	if conflict.Code != http.StatusBadRequest {
		t.Fatalf("cursor+page status=%d", conflict.Code)
	}
	if p := conflict.problem(t); p.Code != "INVALID_CURSOR" || p.Detail != "cursor 与 page 不能同时使用" {
		t.Fatalf("cursor+page problem=%+v", p)
	}
	badCursor := env.do(http.MethodGet, "/api/reminders?scope=pending&cursor=not-a-cursor", nil)
	if badCursor.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor status=%d", badCursor.Code)
	}
	if p := badCursor.problem(t); p.Code != "INVALID_CURSOR" || p.Detail != "分页游标无效，请刷新后重试" {
		t.Fatalf("bad cursor problem=%+v", p)
	}

	// 分组视图
	dueFirst := env.do(http.MethodGet, "/api/reminders?scope=pending&group=due&limit=1", nil)
	dueFirstBody := dueFirst.mapBody(t)
	dueFirstItems := dueFirstBody["items"].([]any)
	if len(dueFirstItems) != 1 || dueFirstItems[0].(map[string]any)["dueAt"] == nil {
		t.Fatalf("due first=%+v", dueFirstBody)
	}
	dueCursor, _ := dueFirstBody["nextCursor"].(string)
	if dueCursor == "" {
		t.Fatalf("due nextCursor missing=%+v", dueFirstBody)
	}
	dueSecond := env.do(http.MethodGet, "/api/reminders?scope=pending&group=due&limit=1&cursor="+dueCursor, nil)
	dueSecondItems := dueSecond.mapBody(t)["items"].([]any)
	if len(dueSecondItems) != 1 || dueSecondItems[0].(map[string]any)["id"] == dueFirstItems[0].(map[string]any)["id"] {
		t.Fatalf("due second=%+v", dueSecond.Body)
	}
	plain := env.do(http.MethodGet, "/api/reminders?scope=pending&group=plain&limit=50", nil)
	plainItems := plain.mapBody(t)["items"].([]any)
	if len(plainItems) != 1 {
		t.Fatalf("plain items=%+v", plainItems)
	}
	plainItem := plainItems[0].(map[string]any)
	if plainItem["dueAt"] != nil {
		t.Fatalf("plain item has time=%+v", plainItem)
	}
	groupMismatch := env.do(http.MethodGet, "/api/reminders?scope=pending&group=plain&cursor="+dueCursor, nil)
	if groupMismatch.Code != http.StatusBadRequest {
		t.Fatalf("group mismatch status=%d", groupMismatch.Code)
	}
	if p := groupMismatch.problem(t); p.Code != "INVALID_CURSOR" || p.Detail != "分页游标与视图不匹配" {
		t.Fatalf("group mismatch problem=%+v", p)
	}

	pageOne := env.do(http.MethodGet, "/api/reminders?scope=pending&group=due&limit=1&page=1", nil)
	pageTwo := env.do(http.MethodGet, "/api/reminders?scope=pending&group=due&limit=1&page=2", nil)
	pageOneItems := pageOne.mapBody(t)["items"].([]any)
	pageTwoItems := pageTwo.mapBody(t)["items"].([]any)
	if len(pageOneItems) != 1 || len(pageTwoItems) != 1 {
		t.Fatalf("page results=%s / %s", pageOne.Body, pageTwo.Body)
	}
	if pageOneItems[0].(map[string]any)["id"] != dueFirstItems[0].(map[string]any)["id"] {
		t.Fatalf("page1 mismatch: %+v vs %+v", pageOneItems, dueFirstItems)
	}
	if pageTwoItems[0].(map[string]any)["id"] == pageOneItems[0].(map[string]any)["id"] {
		t.Fatalf("page2 same as page1: %+v", pageTwoItems)
	}

	// 查询参数校验
	for _, target := range []string{
		"/api/reminders?scope=bad",
		"/api/reminders?group=bad",
		"/api/reminders?limit=0",
		"/api/reminders?limit=101",
		"/api/reminders?limit=abc",
		"/api/reminders?limit=1.5",
		"/api/reminders?page=0",
		"/api/reminders?cursor=" + strings.Repeat("a", 2049),
	} {
		res := env.do(http.MethodGet, target, nil)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("query %s status=%d body=%s", target, res.Code, res.Body)
		}
		if p := res.problem(t); p.Code != "VALIDATION_FAILED" {
			t.Fatalf("query %s problem=%+v", target, p)
		}
	}
}

func TestStage2RemindersSummaryAndClearCompleted(t *testing.T) {
	env := cr2NewEnv(t, nil)
	now := time.Now().UnixMilli()
	plain := cr2CreateReminder(t, env, map[string]any{"title": "无期限"})
	soon := cr2CreateReminder(t, env, map[string]any{"title": "快到", "dueAt": now + 3_600_000})
	far := cr2CreateReminder(t, env, map[string]any{"title": "还早", "dueAt": now + 7*24*3600*1000})
	_ = plain

	summaryRes := env.do(http.MethodGet, "/api/reminders/summary", nil)
	if summaryRes.Code != http.StatusOK {
		t.Fatalf("summary status=%d body=%s", summaryRes.Code, summaryRes.Body)
	}
	summary := summaryRes.mapBody(t)
	if cr2Num(t, summary["pending"]) != 3 || cr2Num(t, summary["done"]) != 0 ||
		cr2Num(t, summary["pendingDue"]) != 2 || cr2Num(t, summary["pendingPlain"]) != 1 ||
		cr2Num(t, summary["pendingSoon"]) != 1 {
		t.Fatalf("summary=%+v", summary)
	}

	// 完成 soon + far 后清空已完成
	env.do(http.MethodPost, "/api/reminders/"+cr2CreatedID(t, soon)+"/toggle", nil)
	env.do(http.MethodPost, "/api/reminders/"+cr2CreatedID(t, far)+"/toggle", nil)
	cleared := env.do(http.MethodDelete, "/api/reminders/completed", nil)
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear completed status=%d body=%s", cleared.Code, cleared.Body)
	}
	if cr2Num(t, cleared.mapBody(t)["removed"]) != 2 {
		t.Fatalf("clear removed=%s", cleared.Body)
	}
	after := env.do(http.MethodGet, "/api/reminders/summary", nil).mapBody(t)
	if cr2Num(t, after["pending"]) != 1 || cr2Num(t, after["done"]) != 0 {
		t.Fatalf("summary after clear=%+v", after)
	}
	clearPush := cr2LastRemindersPush(t, env)
	if clearPush["kind"] != "reminder-cleared" || cr2Num(t, clearPush["removed"]) != 2 {
		t.Fatalf("clear push=%+v", clearPush)
	}
	again := env.do(http.MethodDelete, "/api/reminders/completed", nil)
	if cr2Num(t, again.mapBody(t)["removed"]) != 0 {
		t.Fatalf("clear again=%s", again.Body)
	}
}

func TestStage2RemindersBatchAndBulkLimit(t *testing.T) {
	env := cr2NewEnv(t, nil)
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		created := cr2CreateReminder(t, env, map[string]any{
			"title": fmt.Sprintf("批量 %d", i),
			"dueAt": time.Now().UnixMilli() + 60_000 + int64(i),
		})
		ids = append(ids, cr2CreatedID(t, created))
	}

	completed := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "complete",
		"ids":    []string{ids[0], ids[1], ids[0]},
	})
	if completed.Code != http.StatusOK || cr2Num(t, completed.mapBody(t)["affected"]) != 2 {
		t.Fatalf("batch complete=%d %s", completed.Code, completed.Body)
	}
	completePush := cr2LastRemindersPush(t, env)
	if completePush["kind"] != "reminder-bulk" || completePush["action"] != "complete" || cr2Num(t, completePush["doneAt"]) <= 0 {
		t.Fatalf("complete push=%+v", completePush)
	}
	doneList := env.do(http.MethodGet, "/api/reminders?scope=done", nil).mapBody(t)
	if items := doneList["items"].([]any); len(items) != 2 {
		t.Fatalf("done items=%+v", doneList)
	}

	// uncomplete 不改变生效时间，应保留 notified_at，并在事件中携带 doneAt: null
	if _, err := env.db.SQL.Exec("UPDATE reminder SET notified_at = 12345 WHERE id = ?", ids[0]); err != nil {
		t.Fatal(err)
	}
	uncompleted := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "uncomplete",
		"ids":    []string{ids[0], ids[1]},
	})
	if uncompleted.Code != http.StatusOK || cr2Num(t, uncompleted.mapBody(t)["affected"]) != 2 {
		t.Fatalf("batch uncomplete=%d %s", uncompleted.Code, uncompleted.Body)
	}
	if notified := cr2ReminderNotifiedAt(t, env, ids[0]); !notified.Valid || notified.Int64 != 12345 {
		t.Fatalf("uncomplete should keep notified_at: %+v", notified)
	}
	uncompletePush := cr2LastRemindersPush(t, env)
	if uncompletePush["action"] != "uncomplete" {
		t.Fatalf("uncomplete push=%+v", uncompletePush)
	}
	if v, exists := uncompletePush["doneAt"]; !exists || v != nil {
		t.Fatalf("uncomplete push doneAt should be null: %+v", uncompletePush)
	}

	pinned := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "pin",
		"ids":    []string{ids[0], ids[2]},
	})
	if pinned.Code != http.StatusOK || cr2Num(t, pinned.mapBody(t)["affected"]) != 2 {
		t.Fatalf("batch pin=%d %s", pinned.Code, pinned.Body)
	}
	pinPush := cr2LastRemindersPush(t, env)
	if pinPush["pinned"] != true {
		t.Fatalf("pin push=%+v", pinPush)
	}
	unpinned := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "unpin",
		"ids":    []string{ids[0]},
	})
	if unpinned.Code != http.StatusOK || cr2Num(t, unpinned.mapBody(t)["affected"]) != 1 {
		t.Fatalf("batch unpin=%d %s", unpinned.Code, unpinned.Body)
	}
	if up := cr2LastRemindersPush(t, env); up["pinned"] != false {
		t.Fatalf("unpin push=%+v", up)
	}

	removed := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "delete",
		"ids":    ids,
	})
	if removed.Code != http.StatusOK || cr2Num(t, removed.mapBody(t)["affected"]) != 3 {
		t.Fatalf("batch delete=%d %s", removed.Code, removed.Body)
	}
	if items := env.do(http.MethodGet, "/api/reminders", nil).mapBody(t)["items"].([]any); len(items) != 0 {
		t.Fatalf("after delete items=%+v", items)
	}

	// 批量参数校验
	badAction := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{"action": "bad", "ids": []string{id.New()}})
	if badAction.Code != http.StatusBadRequest {
		t.Fatalf("bad action status=%d", badAction.Code)
	}
	if p := badAction.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != `action：无效选项：期望以下之一 "complete"|"uncomplete"|"pin"|"unpin"|"delete"` {
		t.Fatalf("bad action problem=%+v", p)
	}
	emptyIDs := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{"action": "delete", "ids": []string{}})
	if p := emptyIDs.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "ids：数值过小：期望 array >=1 项" {
		t.Fatalf("empty ids problem=%+v", p)
	}
	badID := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{"action": "delete", "ids": []string{"bad"}})
	if p := badID.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "ids.0：ID 格式不正确" {
		t.Fatalf("bad batch id problem=%+v", p)
	}

	if _, err := env.store.Update(func(cfg *config.FileConfig) error {
		cfg.Limits.Bulk = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tooMany := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "delete",
		"ids":    []string{id.New(), id.New(), id.New()},
	})
	if tooMany.Code != http.StatusBadRequest {
		t.Fatalf("too many ids status=%d", tooMany.Code)
	}
	if p := tooMany.problem(t); p.Code != "VALIDATION_FAILED" || p.Detail != "ids：一次最多操作 2 项" {
		t.Fatalf("too many ids problem=%+v", p)
	}
}

func TestStage2RemindersLimitsAndRestore(t *testing.T) {
	env := cr2NewEnv(t, func(cfg *config.FileConfig) error {
		cfg.Limits.Reminders.Pending = 1
		cfg.Limits.Reminders.Total = 2
		return nil
	})
	doneItem := cr2CreateReminder(t, env, map[string]any{"title": "已完成"})
	doneID := cr2CreatedID(t, doneItem)
	env.do(http.MethodPost, "/api/reminders/"+doneID+"/toggle", nil)
	activeItem := cr2CreateReminder(t, env, map[string]any{"title": "未完成"})
	activeID := cr2CreatedID(t, activeItem)

	createLimited := env.do(http.MethodPost, "/api/reminders", map[string]any{"title": "超限"})
	if createLimited.Code != http.StatusBadRequest {
		t.Fatalf("pending limit status=%d body=%s", createLimited.Code, createLimited.Body)
	}
	if p := createLimited.problem(t); p.Code != "BAD_REQUEST" || p.Detail != "未完成待办已达上限（1 条），请先完成或删除部分待办" {
		t.Fatalf("pending limit problem=%+v", p)
	}

	restoreToggle := env.do(http.MethodPost, "/api/reminders/"+doneID+"/toggle", nil)
	if restoreToggle.Code != http.StatusBadRequest {
		t.Fatalf("restore toggle status=%d", restoreToggle.Code)
	}
	if p := restoreToggle.problem(t); p.Code != "BAD_REQUEST" || p.Detail != "未完成待办已达上限（1 条），请先完成或删除部分待办" {
		t.Fatalf("restore toggle problem=%+v", p)
	}
	restoreBatch := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "uncomplete",
		"ids":    []string{doneID},
	})
	if restoreBatch.Code != http.StatusBadRequest {
		t.Fatalf("restore batch status=%d", restoreBatch.Code)
	}
	if p := restoreBatch.problem(t); p.Code != "BAD_REQUEST" || p.Detail != "未完成待办已达上限（1 条），无法恢复 1 条待办" {
		t.Fatalf("restore batch problem=%+v", p)
	}

	// 全部完成后再创建触发总数上限
	env.do(http.MethodPost, "/api/reminders/"+activeID+"/toggle", nil)
	totalLimited := env.do(http.MethodPost, "/api/reminders", map[string]any{"title": "总数超限"})
	if totalLimited.Code != http.StatusBadRequest {
		t.Fatalf("total limit status=%d body=%s", totalLimited.Code, totalLimited.Body)
	}
	if p := totalLimited.problem(t); p.Code != "BAD_REQUEST" || p.Detail != "待办总数已达上限（2 条），请先清空已完成待办" {
		t.Fatalf("total limit problem=%+v", p)
	}
}

func TestStage2RemindersSchedulerProcessAndReset(t *testing.T) {
	env := cr2NewEnv(t, nil)
	now := time.Now().UnixMilli()
	dueVal := now - 1000
	dueReminder := cr2CreateReminder(t, env, map[string]any{
		"title": "到点提醒",
		"note":  "备注内容",
		"dueAt": dueVal,
	})
	dueID := cr2CreatedID(t, dueReminder)
	staleReminder := cr2CreateReminder(t, env, map[string]any{
		"title": "过期太久",
		"dueAt": now - 25*3600*1000,
	})
	staleID := cr2CreatedID(t, staleReminder)
	futureReminder := cr2CreateReminder(t, env, map[string]any{
		"title": "截止未到",
		"dueAt": now + 3_600_000,
	})
	noTime := cr2CreateReminder(t, env, map[string]any{"title": "无时间"})
	noNote := cr2CreateReminder(t, env, map[string]any{
		"title": "无备注",
		"dueAt": now - 200,
	})
	noNoteID := cr2CreatedID(t, noNote)

	// 保证 noNote 也在 now 之前到期（now 捕获于创建之前，设置 dueAt=now-200 已经到期）
	// 逾期超过 24 小时的待办也会补发一次到期通知，不再静默丢弃
	sent := env.state.processDueReminders(now)
	if sent != 3 {
		t.Fatalf("first process sent=%d want 3", sent)
	}
	if again := env.state.processDueReminders(now); again != 0 {
		t.Fatalf("second process sent=%d want 0", again)
	}

	for _, c := range []struct {
		id       string
		notified bool
	}{
		{dueID, true},
		{staleID, true},
		{cr2CreatedID(t, noTime), false},
		{cr2CreatedID(t, futureReminder), false},
		{noNoteID, true},
	} {
		n := cr2ReminderNotifiedAt(t, env, c.id)
		if n.Valid != c.notified {
			t.Fatalf("reminder %s notified=%+v want valid=%v", c.id, n, c.notified)
		}
	}

	var (
		kind, title, body, app, payload, dedupeKey, refType, refID string
		readAt                                                     sql.NullInt64
		createdAt, updatedAt                                       int64
	)
	if err := env.db.SQL.QueryRow(`SELECT kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at
		FROM notification WHERE ref_id = ?`, dueID).Scan(&kind, &title, &body, &app, &payload, &dedupeKey, &refType, &refID, &readAt, &createdAt, &updatedAt); err != nil {
		t.Fatalf("query notification: %v", err)
	}
	if kind != "reminder" || title != "到点提醒" || body != "备注内容" || app != "reminders" ||
		refType != "reminder" || refID != dueID || readAt.Valid || createdAt <= 0 || updatedAt <= 0 {
		t.Fatalf("notification row mismatch: kind=%q title=%q body=%q app=%q refType=%q refID=%q readAt=%+v", kind, title, body, app, refType, refID, readAt)
	}
	wantDedupe := fmt.Sprintf("reminder:%s:%d", dueID, dueVal)
	if dedupeKey != wantDedupe {
		t.Fatalf("dedupeKey=%q want %q", dedupeKey, wantDedupe)
	}
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err != nil {
		t.Fatalf("payload json: %v (%s)", err, payload)
	}
	var dueCreatedAt int64
	if err := env.db.SQL.QueryRow("SELECT created_at FROM reminder WHERE id = ?", dueID).Scan(&dueCreatedAt); err != nil {
		t.Fatal(err)
	}
	if payloadMap["reminderId"] != dueID || cr2Num(t, payloadMap["dueAt"]) != dueVal || cr2Num(t, payloadMap["createdAt"]) != dueCreatedAt {
		t.Fatalf("payload=%+v", payloadMap)
	}

	var noNoteBody string
	if err := env.db.SQL.QueryRow("SELECT body FROM notification WHERE ref_id = ?", noNoteID).Scan(&noNoteBody); err != nil {
		t.Fatal(err)
	}
	if noNoteBody != "待办已到期" {
		t.Fatalf("default body=%q", noNoteBody)
	}
	var staleNoticeCount int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", staleID).Scan(&staleNoticeCount); err != nil {
		t.Fatal(err)
	}
	if staleNoticeCount != 1 {
		t.Fatalf("stale reminder should still create one notification: %d", staleNoticeCount)
	}
	var futureCount int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", cr2CreatedID(t, futureReminder)).Scan(&futureCount); err != nil {
		t.Fatal(err)
	}
	if futureCount != 0 {
		t.Fatalf("future due reminder should not notify: %d", futureCount)
	}

	notifyPushes := env.pushesFor("notify")
	if len(notifyPushes) != 3 {
		t.Fatalf("notify pushes=%d want 3", len(notifyPushes))
	}
	foundDuePush := false
	for _, push := range notifyPushes {
		notifyMap := cr2ToMap(t, push.Data)
		notification, ok := notifyMap["notification"].(map[string]any)
		if !ok || notification["kind"] != "reminder" {
			t.Fatalf("notify push=%+v", notifyMap)
		}
		if notification["refId"] == dueID {
			foundDuePush = true
		}
	}
	if !foundDuePush {
		t.Fatalf("missing notify push for due reminder %s", dueID)
	}

	// 编辑：仅生效时间不变时保留 notified_at
	unchanged := env.do(http.MethodPatch, "/api/reminders/"+dueID, map[string]any{
		"dueAt": dueVal,
		"title": "改名",
	})
	if unchanged.Code != http.StatusOK {
		t.Fatalf("patch unchanged status=%d body=%s", unchanged.Code, unchanged.Body)
	}
	if n := cr2ReminderNotifiedAt(t, env, dueID); !n.Valid {
		t.Fatalf("unchanged effective time should keep notified_at: %+v", n)
	}
	changed := env.do(http.MethodPatch, "/api/reminders/"+dueID, map[string]any{"dueAt": dueVal - 1000})
	if changed.Code != http.StatusOK {
		t.Fatalf("patch changed status=%d body=%s", changed.Code, changed.Body)
	}
	if n := cr2ReminderNotifiedAt(t, env, dueID); n.Valid {
		t.Fatalf("changed effective time should reset notified_at: %+v", n)
	}
	if sentAgain := env.state.processDueReminders(now); sentAgain < 1 {
		t.Fatalf("changed reminder should notify again, sent=%d", sentAgain)
	}
	var dueNoticeCount int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", dueID).Scan(&dueNoticeCount); err != nil {
		t.Fatal(err)
	}
	if dueNoticeCount != 2 {
		t.Fatalf("due reminder should have 2 notifications, got %d", dueNoticeCount)
	}

	// 恢复未完成不改变生效时间，保留 notified_at，避免每次恢复都重复通知（单条 toggle 与批量 uncomplete）
	env.do(http.MethodPost, "/api/reminders/"+dueID+"/toggle", nil)
	restored := env.do(http.MethodPost, "/api/reminders/"+dueID+"/toggle", nil)
	if restored.Code != http.StatusOK {
		t.Fatalf("restore status=%d", restored.Code)
	}
	if n := cr2ReminderNotifiedAt(t, env, dueID); !n.Valid {
		t.Fatalf("toggle restore should keep notified_at: %+v", n)
	}
	if sentAgain := env.state.processDueReminders(now); sentAgain != 0 {
		t.Fatalf("restore should not re-notify, sent=%d", sentAgain)
	}
	env.do(http.MethodPost, "/api/reminders/"+dueID+"/toggle", nil)
	batchRestore := env.do(http.MethodPost, "/api/reminders/batch", map[string]any{
		"action": "uncomplete",
		"ids":    []string{dueID},
	})
	if batchRestore.Code != http.StatusOK {
		t.Fatalf("batch restore status=%d body=%s", batchRestore.Code, batchRestore.Body)
	}
	if n := cr2ReminderNotifiedAt(t, env, dueID); !n.Valid {
		t.Fatalf("batch uncomplete should keep notified_at: %+v", n)
	}
	if sentAgain := env.state.processDueReminders(now); sentAgain != 0 {
		t.Fatalf("batch restore should not re-notify, sent=%d", sentAgain)
	}
	if del := env.do(http.MethodDelete, "/api/reminders/"+dueID, nil); del.Code != http.StatusNoContent {
		t.Fatalf("delete due reminder status=%d", del.Code)
	}

	// 模拟重启：新 state 共享同一数据库，已通知的不会重复发送
	other := newServerState(Deps{
		Env:    env.state.env,
		Paths:  env.paths,
		Config: env.store,
		DB:     env.db,
	})
	if sentAfterRestart := other.processDueReminders(now); sentAfterRestart != 0 {
		t.Fatalf("simulated restart sent=%d want 0", sentAfterRestart)
	}
}

func TestStage2ReminderSchedulerIntervalAndNilSafety(t *testing.T) {
	var nilState serverState
	stopNil := nilState.startReminderScheduler(context.Background())
	stopNil()
	stopNil()

	emptyState := newServerState(Deps{})
	stopEmpty := emptyState.startReminderScheduler(context.Background())
	stopEmpty()

	env := cr2NewEnv(t, nil)
	rem := cr2CreateReminder(t, env, map[string]any{
		"title": "间隔调度",
		"dueAt": time.Now().UnixMilli() - 1000,
	})
	reminderID := cr2CreatedID(t, rem)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := env.state.startReminderSchedulerWithInterval(ctx, 10*time.Millisecond, 0)
	defer stop()

	deadline := time.Now().Add(2 * time.Second)
	for {
		n := cr2ReminderNotifiedAt(t, env, reminderID)
		if n.Valid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduler did not mark reminder notified in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var count int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", reminderID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("interval scheduler notifications=%d want 1", count)
	}
	stop()
	stop()
}

func TestStage2ReminderClaimRejectsStaleSnapshot(t *testing.T) {
	env := cr2NewEnv(t, nil)
	now := time.Now().UnixMilli()
	created := cr2CreateReminder(t, env, map[string]any{"title": "改期竞态", "dueAt": now - 1000})
	reminderID := cr2CreatedID(t, created)

	rows, err := reminderListDue(context.Background(), env.db.SQL, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != reminderID {
		t.Fatalf("due rows=%+v", rows)
	}
	effectiveAt, ok := reminderEffectiveMs(rows[0])
	if !ok {
		t.Fatal("missing effective time")
	}

	// 生效时间已变化时抢占必须失败，且不能写入 notified_at
	claimed, err := reminderClaimNotification(context.Background(), env.db.SQL, reminderID, effectiveAt+1, now)
	if err != nil {
		t.Fatal(err)
	}
	if claimed != nil {
		t.Fatalf("stale snapshot should not be claimed: %+v", claimed)
	}
	if n := cr2ReminderNotifiedAt(t, env, reminderID); n.Valid {
		t.Fatalf("rejected claim should not set notified_at: %+v", n)
	}

	// 生效时间一致时正常抢占并返回最新行
	claimed, err = reminderClaimNotification(context.Background(), env.db.SQL, reminderID, effectiveAt, now)
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimed.ID != reminderID {
		t.Fatalf("matching snapshot claim=%+v", claimed)
	}
	if n := cr2ReminderNotifiedAt(t, env, reminderID); !n.Valid || n.Int64 != now {
		t.Fatalf("claim should set notified_at=%d got %+v", now, n)
	}
}

func TestStage2ReminderNotificationCleanupAndSync(t *testing.T) {
	env := cr2NewEnv(t, nil)
	now := time.Now().UnixMilli()
	created := cr2CreateReminder(t, env, map[string]any{"title": "通知清理", "dueAt": now - 1000})
	reminderID := cr2CreatedID(t, created)
	if sent := env.state.processDueReminders(now); sent != 1 {
		t.Fatalf("process sent=%d", sent)
	}
	var notifID string
	if err := env.db.SQL.QueryRow("SELECT id FROM notification WHERE ref_id = ?", reminderID).Scan(&notifID); err != nil {
		t.Fatal(err)
	}

	lastNotifySync := func() map[string]any {
		t.Helper()
		pushes := env.pushesFor("notify")
		for i := len(pushes) - 1; i >= 0; i-- {
			m := cr2ToMap(t, pushes[i].Data)
			if kind, _ := m["kind"].(string); strings.HasPrefix(kind, "notify-") {
				return m
			}
		}
		t.Fatal("expected notify sync push")
		return nil
	}

	// 完成待办：未读到期通知应标为已读并推送 notify-read
	if res := env.do(http.MethodPost, "/api/reminders/"+reminderID+"/toggle", nil); res.Code != http.StatusOK {
		t.Fatalf("complete status=%d body=%s", res.Code, res.Body)
	}
	var readAt sql.NullInt64
	if err := env.db.SQL.QueryRow("SELECT read_at FROM notification WHERE id = ?", notifID).Scan(&readAt); err != nil {
		t.Fatal(err)
	}
	if !readAt.Valid {
		t.Fatalf("completed reminder notification should be read")
	}
	if sync := lastNotifySync(); sync["kind"] != "notify-read" || cr2Num(t, sync["unread"]) != 0 {
		t.Fatalf("complete sync=%+v", sync)
	}

	// 恢复待办并改期：清理新产生的未读通知
	if res := env.do(http.MethodPost, "/api/reminders/"+reminderID+"/toggle", nil); res.Code != http.StatusOK {
		t.Fatalf("restore status=%d", res.Code)
	}
	if err := env.db.SQL.QueryRow("SELECT id FROM notification WHERE ref_id = ?", reminderID).Scan(&notifID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.SQL.Exec("UPDATE notification SET read_at = NULL WHERE id = ?", notifID); err != nil {
		t.Fatal(err)
	}
	if res := env.do(http.MethodPatch, "/api/reminders/"+reminderID, map[string]any{"dueAt": now + 3_600_000}); res.Code != http.StatusOK {
		t.Fatalf("reschedule status=%d body=%s", res.Code, res.Body)
	}
	if err := env.db.SQL.QueryRow("SELECT read_at FROM notification WHERE id = ?", notifID).Scan(&readAt); err != nil {
		t.Fatal(err)
	}
	if !readAt.Valid {
		t.Fatalf("rescheduled reminder old notification should be read")
	}
	if sync := lastNotifySync(); sync["kind"] != "notify-read" {
		t.Fatalf("reschedule sync=%+v", sync)
	}

	// 删除待办：关联通知整体删除并推送 notify-remove
	if res := env.do(http.MethodDelete, "/api/reminders/"+reminderID, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", res.Code, res.Body)
	}
	var remaining int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE id = ?", notifID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("deleted reminder notifications remaining=%d", remaining)
	}
	if sync := lastNotifySync(); sync["kind"] != "notify-remove" {
		t.Fatalf("delete sync=%+v", sync)
	}
}

func TestStage2ReminderSchedulerClaimNotificationAtomic(t *testing.T) {
	env := cr2NewEnv(t, nil)
	now := time.Now().UnixMilli()
	created := cr2CreateReminder(t, env, map[string]any{"title": "原子通知", "dueAt": now - 1000})
	reminderID := cr2CreatedID(t, created)
	if _, err := env.db.SQL.Exec(`CREATE TRIGGER fail_notification_insert
		BEFORE INSERT ON notification
		BEGIN
			SELECT RAISE(FAIL, 'notification insert failed');
		END`); err != nil {
		t.Fatal(err)
	}
	if sent := env.state.processDueReminders(now); sent != 0 {
		t.Fatalf("failed notification insert should not count as sent: %d", sent)
	}
	if n := cr2ReminderNotifiedAt(t, env, reminderID); n.Valid {
		t.Fatalf("claim must roll back when notification write fails: %+v", n)
	}
	var count int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", reminderID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("notification rows=%d want 0", count)
	}
	if _, err := env.db.SQL.Exec("DROP TRIGGER fail_notification_insert"); err != nil {
		t.Fatal(err)
	}
	if sent := env.state.processDueReminders(now); sent != 1 {
		t.Fatalf("retry sent=%d want 1", sent)
	}
	if n := cr2ReminderNotifiedAt(t, env, reminderID); !n.Valid {
		t.Fatalf("retry should persist notified_at: %+v", n)
	}
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM notification WHERE ref_id = ?", reminderID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("notification rows=%d want 1", count)
	}
}
