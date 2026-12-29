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
	// SSH 终端运行参数同样通过运行时限制同步给前端
	sshUpdated := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"ssh": map[string]any{
				"terminalHeartbeatIntervalSeconds": 11,
				"maxTerminalSessionsPerUser":       7,
			},
		},
	})
	if sshUpdated.code != 200 {
		t.Fatalf("update ssh=%d %s", sshUpdated.code, sshUpdated.body)
	}
	userLimits = ts.do(http.MethodGet, "/api/users/limits", requestOptions{cookie: cookie})
	ul = map[string]any{}
	userLimits.json(t, &ul)
	if ul["sshTerminalHeartbeatIntervalSeconds"].(float64) != 11 ||
		ul["sshMaxTerminalSessionsPerUser"].(float64) != 7 {
		t.Fatalf("user limits after ssh update=%+v", ul)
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

func TestAdminConfigDynamicGroupsUpdate(t *testing.T) {
	ts := newTestServer(t, testServerOptions{})
	cookie, _ := ts.login("admin", testAdminPassword)

	res := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"uploads": map[string]any{
				"maxFileSize":  2048 * 1024 * 1024,
				"chunkMinSize": 2 * 1024 * 1024,
				"chunkMaxSize": 8 * 1024 * 1024,
			},
			"files": map[string]any{
				"revisionMaxCount":  5,
				"revisionMaxFileMb": 20,
				"revisionMaxUserMb": 80,
			},
			"limits": map[string]any{
				"files": map[string]any{
					"unzipMaxFiles": 123,
					"unzipMaxGb":    2,
					"unzipMaxRatio": 10,
				},
				"notes": map[string]any{"count": 321},
			},
			"retention": map[string]any{
				"libraryTrashDays":        3,
				"fileTrashOrphanDays":     4,
				"draftOrphanGraceMinutes": 15,
				"staleUploadDays":         2,
				"revokedShareDays":        9,
			},
			"bookmarks": map[string]any{
				"metadataTimeoutMs":       1200,
				"iconTimeoutMs":           900,
				"maxPageKb":               256,
				"maxIconKb":               128,
				"iconCacheSuccessMinutes": 5,
				"iconCacheFailureMinutes": 10,
				"faviconCacheDays":        3,
			},
			"chat": map[string]any{
				"friendRequestTtlDays":        7,
				"friendRequestRetentionDays":  30,
				"nudgeCooldownSeconds":        12,
				"presenceOfflineDelaySeconds": 5,
			},
		},
	})
	if res.code != 200 {
		t.Fatalf("update config=%d %s", res.code, res.body)
	}
	var cfg map[string]any
	res.json(t, &cfg)
	if cfg["uploads"].(map[string]any)["maxFileSize"].(float64) != 2048*1024*1024 ||
		cfg["uploads"].(map[string]any)["chunkMaxSize"].(float64) != 8*1024*1024 {
		t.Fatalf("uploads=%+v", cfg["uploads"])
	}
	files := cfg["files"].(map[string]any)
	if files["revisionMaxCount"].(float64) != 5 || files["revisionMaxUserMb"].(float64) != 80 {
		t.Fatalf("files=%+v", files)
	}
	limits := cfg["limits"].(map[string]any)
	if limits["notes"].(map[string]any)["count"].(float64) != 321 {
		t.Fatalf("limits notes=%+v", limits["notes"])
	}
	lf := limits["files"].(map[string]any)
	if lf["unzipMaxFiles"].(float64) != 123 || lf["unzipMaxGb"].(float64) != 2 || lf["unzipMaxRatio"].(float64) != 10 {
		t.Fatalf("limits files=%+v", lf)
	}
	if lf["favorites"].(float64) != 200 {
		t.Fatalf("limits files lost defaults: %+v", lf)
	}
	retention := cfg["retention"].(map[string]any)
	if retention["draftOrphanGraceMinutes"].(float64) != 15 || retention["revokedShareDays"].(float64) != 9 {
		t.Fatalf("retention=%+v", retention)
	}
	bookmarks := cfg["bookmarks"].(map[string]any)
	if bookmarks["metadataTimeoutMs"].(float64) != 1200 || bookmarks["faviconCacheDays"].(float64) != 3 {
		t.Fatalf("bookmarks=%+v", bookmarks)
	}
	chat := cfg["chat"].(map[string]any)
	if chat["friendRequestTtlDays"].(float64) != 7 || chat["nudgeCooldownSeconds"].(float64) != 12 {
		t.Fatalf("chat=%+v", chat)
	}

	// 非法组合被拒绝
	bad := ts.do(http.MethodPut, "/api/admin/config", requestOptions{
		cookie: cookie,
		body: map[string]any{
			"uploads": map[string]any{"chunkMinSize": 20 * 1024 * 1024, "chunkMaxSize": 4 * 1024 * 1024},
		},
	})
	if bad.code != 400 {
		t.Fatalf("invalid chunk sizes=%d %s", bad.code, bad.body)
	}
}
