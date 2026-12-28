package httpapi

import (
	"net/http"
	"testing"
)

func TestFilesSafetyDangerousOverwriteBatchAndRootPermissions(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createDir(e.adminCookie, "/", "A")
	e.createDir(e.adminCookie, "/A", "A")
	e.createFile(e.adminCookie, "/A/A", "keep.txt", "keep")
	e.createFile(e.adminCookie, "/A", "other.txt", "other")
	e.createDir(e.adminCookie, "/", "dest")
	e.createFile(e.adminCookie, "/dest", "a.txt", "old-a")

	runTask := func(path string, body map[string]any) map[string]any {
		t.Helper()
		res := e.jsonReq(http.MethodPost, path, e.adminCookie, body)
		return e.waitTask(e.adminCookie, filesTestStartTask(t, res))
	}
	statExists := func(pathValue string) bool {
		t.Helper()
		res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/stat", map[string]string{"path": pathValue}), e.adminCookie, nil)
		return res.code == http.StatusOK
	}
	readText := func(pathValue string) string {
		t.Helper()
		res := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/text", map[string]string{"path": pathValue}), e.adminCookie, nil)
		if res.code != http.StatusOK {
			t.Fatalf("read text %s: %d %s", pathValue, res.code, res.body)
		}
		content, _ := res.decode(t)["content"].(string)
		return content
	}

	// 目标目录 /A 包含源 /A/A：无论移动还是复制覆盖都必须失败且保留源数据
	for _, action := range []string{"move", "copy"} {
		done := runTask("/api/files/"+action, map[string]any{
			"paths": []string{"/A/A"}, "to": "/", "conflict": "overwrite",
		})
		if done["status"] != "error" {
			t.Fatalf("%s target containing source should fail: %+v", action, done)
		}
		if !statExists("/A/A/keep.txt") || !statExists("/A/other.txt") {
			t.Fatalf("%s should keep original files intact", action)
		}
		if got := readText("/A/A/keep.txt"); got != "keep" {
			t.Fatalf("%s changed source content: %q", action, got)
		}
	}

	// 复制到当前目录且覆盖会命中源自身：必须失败并保留原文件
	done := runTask("/api/files/copy", map[string]any{
		"paths": []string{"/dest/a.txt"}, "to": "/dest", "conflict": "overwrite",
	})
	if done["status"] != "error" {
		t.Fatalf("copy onto self with overwrite should fail: %+v", done)
	}
	if got := readText("/dest/a.txt"); got != "old-a" {
		t.Fatalf("copy onto self changed content: %q", got)
	}

	// 批量路径去重并折叠父子项（含尾斜杠变体）
	e.createDir(e.adminCookie, "/", "out")
	done = runTask("/api/files/copy", map[string]any{
		"paths": []string{"/A/", "/A/A", "/A/A/", "/A"}, "to": "/out", "conflict": "error",
	})
	if done["status"] != "done" {
		t.Fatalf("batch copy with folded paths failed: %+v", done)
	}
	result, _ := done["result"].(map[string]any)
	copied, _ := result["copied"].([]any)
	if len(copied) != 1 || copied[0] != "/out/A" {
		t.Fatalf("batch copy should fold to single parent: %+v", result)
	}
	if got := readText("/out/A/A/keep.txt"); got != "keep" {
		t.Fatalf("copied nested file mismatch: %q", got)
	}

	// 根目录权限/所属禁止修改
	for _, action := range []string{"mode", "chown"} {
		body := map[string]any{"paths": []string{"/", "/"}, "recursive": false}
		if action == "mode" {
			body["mode"] = "644"
		} else {
			body["uid"], body["gid"] = 0, 0
		}
		done := runTask("/api/files/"+action, body)
		if done["status"] != "error" {
			t.Fatalf("root %s should fail: %+v", action, done)
		}
		if !statExists("/A/A/keep.txt") {
			t.Fatalf("root %s should not alter root tree", action)
		}
	}
}
