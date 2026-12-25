package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestAdminConfigRuntimeLimitsAndBulkBoundary(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	cookie, _ := ts.login("admin", testAdminPassword)

	initial := ts.do(http.MethodGet, "/api/admin/config", requestOptions{cookie: cookie})
	var initialCfg map[string]any
	initial.json(t, &initialCfg)
	if initialCfg["limits"].(map[string]any)["bulk"].(float64) != 5000 {
		t.Fatalf("initial bulk=%v", initialCfg["limits"])
	}
	// 非法范围 400
	for _, bulk := range []int{0, 1000001} {
		bad := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
			cookie: cookie,
			body:   map[string]any{"limits": map[string]any{"bulk": bulk}},
		})
		if bad.code != 400 {
			t.Fatalf("invalid bulk %d status=%d %s", bulk, bad.code, bad.body)
		}
	}
	// 嵌套更新只改提交字段
	updated := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"limits": map[string]any{
				"bulk":          2,
				"clipboard":     map[string]any{"maxMb": 3},
				"notifications": map[string]any{"max": 321},
				"tasks":         map[string]any{"history": 45},
			},
		},
	})
	if updated.code != 200 {
		t.Fatalf("update limits=%d %s", updated.code, updated.body)
	}
	var updBody map[string]any
	updated.json(t, &updBody)
	limits := updBody["limits"].(map[string]any)
	if limits["bulk"].(float64) != 2 || limits["clipboard"].(map[string]any)["maxMb"].(float64) != 3 {
		t.Fatalf("limits after update=%+v", limits)
	}
	if limits["notes"].(map[string]any)["count"].(float64) != 10000 {
		t.Fatalf("nested notes limits lost: %+v", limits["notes"])
	}
	// /api/users/limits 立即反映新值
	userLimits := ts.do(http.MethodGet, "/api/users/limits", requestOptions{cookie: cookie})
	var ul map[string]any
	userLimits.json(t, &ul)
	if ul["bulk"].(float64) != 2 || ul["clipboardMaxMb"].(float64) != 3 ||
		ul["notificationsMax"].(float64) != 321 || ul["tasksHistory"].(float64) != 45 {
		t.Fatalf("user limits=%+v", ul)
	}

	// 创建 3 篇笔记：bulk=2 时批量删除被拒绝
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res := ts.do(http.MethodPost, "/api/notes", requestOptions{
			cookie: cookie,
			body:   map[string]any{"title": "批量测试", "content": "x"},
		})
		if res.code != 201 {
			t.Fatalf("create note %d=%d %s", i, res.code, res.body)
		}
		var note map[string]any
		res.json(t, &note)
		ids = append(ids, note["id"].(string))
	}
	denied := ts.do(http.MethodPost, "/api/notes/batch/delete", requestOptions{
		cookie: cookie,
		body:   map[string]any{"ids": ids},
	})
	if denied.code != 400 || !strings.Contains(denied.problem(t).Detail, "一次最多操作 2 项") {
		t.Fatalf("bulk denied=%d %s", denied.code, denied.body)
	}
	// 调大后同一请求立即可用
	if res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body:   map[string]any{"limits": map[string]any{"bulk": 3}},
	}); res.code != 200 {
		t.Fatalf("raise bulk=%d %s", res.code, res.body)
	}
	deleted := ts.do(http.MethodPost, "/api/notes/batch/delete", requestOptions{
		cookie: cookie,
		body:   map[string]any{"ids": ids},
	})
	if deleted.code != 200 {
		t.Fatalf("bulk delete=%d %s", deleted.code, deleted.body)
	}
	if !strings.Contains(string(deleted.body), `"removed":3`) {
		t.Fatalf("bulk delete body=%s", deleted.body)
	}
}
